/*
Copyright 2026 Flant JSC

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

	http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package fill

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"

	registryimagev1alpha1 "github.com/deckhouse/deckhouse/go_lib/registry/apis/registry.deckhouse.io/v1alpha1"
)

// modulesRepository is where a module's package lives under the platform's own repository:
// `<repository>/modules/<name>`, tagged with the module's version.
const modulesRepository = "modules"

// moduleSourcesRepository is where the store keeps the modules of every other ModuleSource: under
// `<repository>/module-sources/<source>/<name>`, with the source's catalogue as the tags of
// `<repository>/module-sources/<source>`.
//
// A path of their own, and not the platform's `modules`. While an upstream is configured the store
// is a pull-through cache of it, and the platform's path is the upstream's: every tag asked for
// there is fetched from the upstream and recorded over whatever the store held. A module another
// source ships under a name the platform also has — and most names are shared — was copied in, and
// the next read put the upstream's build back over it; the store could never hold what the cluster
// runs. Nothing in the upstream lives under this path, so nothing overwrites it.
const moduleSourcesRepository = "module-sources"

// platformSource is the ModuleSource the platform installs for its own modules.
const platformSource = "deckhouse"

// moduleDigestsFile is how a module package declares the images it consists of.
//
// The same file the controller reads to decide what a module runs
// (deckhouse-controller/internal/packages/loader, `digestsFile`), and it is flat — image name to
// digest — where the platform's own account of its set is nested by module. That difference is the
// only reason this is not the same parser.
const moduleDigestsFile = "images_digests.json"

// ModuleRef is a module the cluster keeps, at the version it keeps.
type ModuleRef struct {
	Name    string
	Version string

	// Source is the ModuleSource the cluster installs the module from. Empty when its release names
	// none, or one the cluster does not have — see MissingSource.
	Source ModuleSource

	// MissingSource is the ModuleSource the module's release names when the cluster has no such
	// source. The module is then taken for the platform's and looked for under the platform's path,
	// which is only a guess: what a fill copied while the source still existed is under its own.
	MissingSource string

	// Origin is where the module is read from when that is not the copy's own source: a module of
	// another ModuleSource is fetched from that source's registry, with its credentials. Nil means the
	// copy's source, under its `modules` repository. Wherever it is read from, the store keeps it
	// under its own `modules/<name>` — see ResolveOrigins.
	Origin *Registry

	// Pending marks a version the cluster is about to update the module to rather than one it runs.
	// Copied ahead of time, but not part of what completeness is judged on: a pending release can
	// name a package its source does not hold yet, and that must not keep every replica copying.
	// See Release.Optional.
	Pending bool

	// AlsoUnderPlatform marks a module of a ModuleSource on the platform's own `modules` path — the
	// upstream's, or the store's — see MarkPlatformPath. Its pods name their images on that path, and
	// the node agent serves it from the store's `modules/<name>`, not from the source's own path. The
	// leader's fill writes both, see Copier.targets; a follower, which reads from its leader and resolves
	// no origins, copies the images to both by this mark. Without them a follower that takes over while
	// the upstream is unreachable has none of the module's images where the nodes ask for them. The set
	// expects them under both as well — see Declared.Repositories — so a replica short of them under the
	// platform's path is not complete, however whole the source's path is.
	AlsoUnderPlatform bool
}

// FromPlatform tells a module of the platform's own source, which the store keeps under the
// platform's path. A module whose source is not known is taken for one: that is where it was kept
// before sources were looked at.
func (m ModuleRef) FromPlatform() bool {
	return m.Source.Name == "" || m.Source.Name == platformSource
}

// Unplaced tells a module whose release names another ModuleSource the cluster does not have. Where
// the store keeps it is then unknown, and its package missing from the platform's path is no proof
// that nothing of it is in the store.
func (m ModuleRef) Unplaced() bool {
	return m.MissingSource != "" && m.MissingSource != platformSource
}

// StorePath is where the store keeps the module, relative to the store's own repository.
//
// A function of the source's name alone, so that every reader agrees without knowing the upstream:
// the leader filling, a follower replicating, a count of the set, a collection — and an air-gapped
// cluster, which has no upstream to compare anything with.
func (m ModuleRef) StorePath() string {
	if m.FromPlatform() {
		return modulesRepository + "/" + m.Name
	}
	return SourceStorePath(m.Source.Name) + "/" + m.Name
}

// SourceStorePath is where the store keeps a ModuleSource's modules and, as its tags, its catalogue.
func SourceStorePath(source string) string {
	return moduleSourcesRepository + "/" + source
}

// ModuleSource is what a ModuleSource says about where its modules are.
type ModuleSource struct {
	// Name of the ModuleSource object.
	Name string

	// Repository is `spec.registry.repo`: the repository its modules live under, one per name.
	Repository string

	// DockerCfg is `spec.registry.dockerCfg`, base64 of a Docker config.
	DockerCfg string

	// CA is `spec.registry.ca`.
	CA string

	// Scheme is `spec.registry.scheme`, HTTP or HTTPS.
	Scheme string
}

// ModuleReferences enumerates what the modules a cluster keeps consist of.
//
// A release declares the platform's images and nothing else, while the modules a cluster runs are
// packaged and declared separately — so a store judged complete on the platform's set alone can be
// missing every one of them, and "complete" is the answer that authorizes cutting the cluster off from
// its upstream.
//
// Read out of each module's own package, for the same reason the platform's set is read out of the
// image the cluster runs: it is an account the module gives of itself, so nothing is inferred from
// what a registry happens to hold and nothing has to be permitted beyond pulling what the cluster
// already pulls.
//
// A module whose package cannot be read is an error rather than a module quietly left out, which
// would lower the bar for completeness by exactly the images nobody could account for.
func ModuleReferences(
	ctx context.Context, source Registry, puller *remote.Puller, modules []ModuleRef,
) ([]name.Reference, error) {
	return moduleReferences(ctx, source, puller, modules, nil)
}

// moduleReferences is ModuleReferences that also tells attribute which module and image each
// reference is. A nil attribute is told nothing.
func moduleReferences(
	ctx context.Context, source Registry, puller *remote.Puller, modules []ModuleRef, attribute Attribute,
) ([]name.Reference, error) {
	if len(modules) == 0 {
		return nil, nil
	}

	registry, err := parseRegistry(source)
	if err != nil {
		return nil, err
	}

	seen := make(map[string]struct{})
	var references []name.Reference
	add := func(reference name.Reference) {
		if _, already := seen[reference.String()]; already {
			return
		}
		seen[reference.String()] = struct{}{}
		references = append(references, reference)
	}

	pullers := map[*Registry]*remote.Puller{}

	for _, module := range modules {
		if module.Name == "" || module.Version == "" {
			continue
		}

		repository := registry.Repo(source.Repository, module.StorePath())
		from := puller
		if origin := module.Origin; origin != nil {
			originRegistry, err := parseRegistry(*origin)
			if err != nil {
				return nil, fmt.Errorf("module %s: %w", module.Name, err)
			}
			repository = originRegistry.Repo(origin.Repository, module.Name)
			if from = pullers[origin]; from == nil {
				if from, err = remote.NewPuller(origin.Options...); err != nil {
					return nil, fmt.Errorf("building the client for module %s: %w", module.Name, err)
				}
				pullers[origin] = from
			}
		}

		// The package itself, by tag: it is an image like any other, and a cluster that cannot pull it
		// cannot reinstall the module.
		packaged := repository.Tag(module.Version)
		add(packaged)
		attribute.call(packaged, moduleOwner(module, ""))

		images, err := moduleImageSet(ctx, from, packaged)
		if absentAtSource(err) {
			// Not there yet — a leader still filling, a follower's own store before its first pass.
			// The package stays in the set, so a store without it is incomplete; what it consists of
			// is read once it arrives. Failing here instead failed the whole set, and with it every
			// count and every replication of everything else.
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("reading the image set of module %s: %w", module.Name, err)
		}

		// The images only, and not the package: the nodes pull a module's images, by digest, and its
		// package is read from the source's own path. Only for a module read from the store: one read from
		// its origin lands on both paths through the leader's routes.
		alsoUnder, platformPath := name.Repository{}, module.Origin == nil && module.AlsoUnderPlatform
		if platformPath {
			alsoUnder = registry.Repo(source.Repository, modulesRepository+"/"+module.Name)
		}

		for _, image := range images {
			parsed, err := v1.NewHash(image.digest)
			if err != nil {
				return nil, fmt.Errorf("module %s declares %q, which is not a digest: %w",
					module.Name, image.digest, err)
			}
			reference := repository.Digest(parsed.String())
			add(reference)
			attribute.call(reference, moduleOwner(module, image.name))
			if platformPath {
				reference := alsoUnder.Digest(parsed.String())
				add(reference)
				attribute.call(reference, moduleOwner(module, image.name))
			}
		}
	}

	return references, nil
}

// moduleOwner is a module as the owner of one of its images, or of its package when image is empty.
func moduleOwner(module ModuleRef, image string) registryimagev1alpha1.ImageOwner {
	return registryimagev1alpha1.ImageOwner{
		Kind:     registryimagev1alpha1.OwnerModule,
		Module:   module.Name,
		Image:    image,
		Versions: []string{module.Version},
		Source:   module.Source.Name,
	}
}

// namedDigest is one image a package declares: its name and its digest.
type namedDigest struct {
	name, digest string
}

// moduleImageSet reads the images a module package declares.
func moduleImageSet(
	ctx context.Context, puller *remote.Puller, reference name.Reference,
) ([]namedDigest, error) {
	descriptor, err := puller.Get(ctx, reference)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", reference, err)
	}
	image, err := descriptor.Image()
	if err != nil {
		return nil, fmt.Errorf("opening %s: %w", reference, err)
	}

	images, err := readModuleImages(mutate.Extract(image))
	if err != nil {
		return nil, fmt.Errorf("reading the image set out of %s: %w", reference, err)
	}

	return images, nil
}

// readModuleDigests pulls the digest map out of a flattened module package.
//
// An absent or empty file is not an error: a module can legitimately consist of no images of its own —
// several do, being nothing but templates and hooks that run in the platform's own image.
func readModuleDigests(content io.ReadCloser) ([]string, error) {
	images, err := readModuleImages(content)
	if err != nil {
		return nil, err
	}
	digests := make([]string, 0, len(images))
	for _, image := range images {
		digests = append(digests, image.digest)
	}
	return digests, nil
}

// readModuleImages is readModuleDigests with the name of each image kept, sorted by name.
func readModuleImages(content io.ReadCloser) ([]namedDigest, error) {
	defer func() { _ = content.Close() }()

	var raw []byte

	reader := tar.NewReader(content)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("reading the package filesystem: %w", err)
		}
		if header.Name != moduleDigestsFile {
			continue
		}
		if raw, err = io.ReadAll(reader); err != nil {
			return nil, fmt.Errorf("reading %s: %w", moduleDigestsFile, err)
		}
	}

	if len(raw) == 0 {
		return nil, nil
	}

	var byImage map[string]string
	if err := json.Unmarshal(raw, &byImage); err != nil {
		return nil, fmt.Errorf("decoding %s: %w", moduleDigestsFile, err)
	}

	images := make([]namedDigest, 0, len(byImage))
	for image, digest := range byImage {
		if digest != "" {
			images = append(images, namedDigest{name: image, digest: digest})
		}
	}
	sort.Slice(images, func(i, j int) bool { return images[i].name < images[j].name })

	return images, nil
}

// ModuleCatalogue enumerates the tags of the modules repository itself — one per module the source
// offers, whether or not the cluster keeps it.
//
// This is how the platform learns what it can install: `GET /v2/<repository>/modules/tags/list`
// returns the module names as tags, and `ModuleSource` reads exactly that. A pull-through cache never
// holds it, because a tag listing leaves nothing behind — so a store filled by proxying can pull
// everything the cluster already runs while enumerating nothing. Copying the catalogue costs one OCI
// manifest per module, and it belongs in the declared set so that a store missing it is not judged
// complete.
//
// A tag listing of ONE repository and not `_catalog`, which the fill deliberately avoids: enumerating
// a registry's repositories is a privilege of its own that a pull-scoped license is refused for,
// while `tags/list` is part of pulling that repository. A source that refuses even that is NOT an
// error here — failing would stop such a cluster from ever completing a fill, which is worse than an
// air-gap without a catalogue — so the caller is told and can log the reason.
func ModuleCatalogue(
	ctx context.Context, source Registry, unavailable func(error),
) ([]name.Reference, error) {
	return moduleCatalogue(ctx, source, unavailable, nil)
}

func moduleCatalogue(
	ctx context.Context, source Registry, unavailable func(error), attribute Attribute,
) ([]name.Reference, error) {
	registry, err := parseRegistry(source)
	if err != nil {
		return nil, err
	}
	repository := registry.Repo(source.Repository, modulesRepository)

	// Options first, then the context: the variadic list is the source's own, and appending
	// WithContext to it must not write into its backing array — `ListWithContext` is deprecated in
	// favour of exactly this.
	options := append(append([]remote.Option{}, source.Options...), remote.WithContext(ctx))

	tags, err := remote.List(repository, options...)
	if err != nil {
		if unavailable != nil {
			unavailable(fmt.Errorf("listing %s: %w", repository, err))
		}
		return nil, nil
	}

	references := make([]name.Reference, 0, len(tags))
	for _, tag := range tags {
		if tag == "" {
			continue
		}
		reference := repository.Tag(tag)
		references = append(references, reference)
		attribute.call(reference, catalogueOwner(tag, ""))
	}
	return references, nil
}

// catalogueOwner is an entry of a catalogue of modules: the module it offers, and the source.
func catalogueOwner(module, source string) registryimagev1alpha1.ImageOwner {
	return registryimagev1alpha1.ImageOwner{Kind: registryimagev1alpha1.OwnerCatalogue, Module: module, Source: source}
}

// SourceCatalogues enumerates the catalogue of every other ModuleSource the cluster installs modules
// from: the modules the source offers, one tag each, which is what a ModuleSource reads to know what
// it can install. Without it a source repointed at the store after the move to air-gap would list
// nothing, and nothing could be installed or updated from it.
//
// Read where the source's modules are read — its own registry, the upstream, or the store — and, like
// the platform's catalogue, a listing that is refused is a degradation reported to the caller rather
// than a failure.
func SourceCatalogues(
	ctx context.Context, source Registry, modules []ModuleRef, unavailable func(error),
) ([]name.Reference, error) {
	return sourceCatalogues(ctx, source, modules, unavailable, nil)
}

func sourceCatalogues(
	ctx context.Context, source Registry, modules []ModuleRef, unavailable func(error), attribute Attribute,
) ([]name.Reference, error) {
	references, _, err := sourceCataloguesListed(ctx, source, modules, unavailable, attribute)
	return references, err
}

func sourceCataloguesListed(
	ctx context.Context, source Registry, modules []ModuleRef, unavailable func(error), attribute Attribute,
) ([]name.Reference, map[string][]string, error) {
	seen := map[string]bool{}
	bySource := map[string][]string{}
	var references []name.Reference
	for _, module := range modules {
		if module.FromPlatform() || seen[module.Source.Name] {
			continue
		}
		seen[module.Source.Name] = true

		from := source
		from.Repository = strings.Trim(source.Repository, "/") + "/" + SourceStorePath(module.Source.Name)
		if module.Origin != nil {
			from = *module.Origin
		}
		registry, err := parseRegistry(from)
		if err != nil {
			return nil, nil, err
		}
		repository := registry.Repo(strings.Trim(from.Repository, "/"))

		options := append(append([]remote.Option{}, from.Options...), remote.WithContext(ctx))
		tags, err := remote.List(repository, options...)
		if err != nil {
			if unavailable != nil {
				unavailable(fmt.Errorf("listing the modules of source %s at %s: %w", module.Source.Name, repository, err))
			}
			continue
		}
		for _, tag := range tags {
			if tag != "" {
				reference := repository.Tag(tag)
				references = append(references, reference)
				bySource[module.Source.Name] = append(bySource[module.Source.Name], tag)
				attribute.call(reference, catalogueOwner(tag, module.Source.Name))
			}
		}
	}
	return references, bySource, nil
}
