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

package gc

import (
	"context"
	"fmt"
	"sort"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/deckhouse/registry-syncer/internal/fill"
)

// releaseGVK is the resource the cluster records its own versions in.
//
// Read as unstructured rather than through the typed API of the Deckhouse controller: this
// binary needs two strings out of it, and taking a dependency on that module's types to get
// them would tie a component of the data plane to the release machinery's Go API.
var releaseGVK = schema.GroupVersionKind{
	Group:   "deckhouse.io",
	Version: "v1alpha1",
	Kind:    "DeckhouseReleaseList",
}

// Phases a release can be in. These three matter here: what the cluster runs, what it ran before,
// and what it is about to run.
const (
	phaseDeployed   = "Deployed"
	phaseSuperseded = "Superseded"
	phasePending    = "Pending"
)

// FromCluster reads what the cluster is running.
//
// The deployed release is the one the collector judges everything against, and the most
// recent superseded one is kept so that a rollback does not have to re-download the release
// it rolls back to.
//
// Returns an error rather than a partial answer when nothing is deployed. The collector needs
// that version to justify any deletion at all, and an empty answer would read as "keep
// nothing".
func FromCluster(ctx context.Context, c client.Client) (Releases, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(releaseGVK)

	if err := c.List(ctx, list); err != nil {
		return Releases{}, fmt.Errorf("listing the cluster's releases: %w", err)
	}

	var releases Releases
	for i := range list.Items {
		item := &list.Items[i]

		version, found, err := unstructured.NestedString(item.Object, "spec", "version")
		if err != nil || !found || version == "" {
			continue
		}
		phase, _, _ := unstructured.NestedString(item.Object, "status", "phase")

		switch phase {
		case phaseDeployed:
			releases.Deployed = version
		case phasePending:
			releases.Pending = append(releases.Pending, version)
		case phaseSuperseded:
			// The most recent of them, which is not the same as the last one listed: the API
			// returns them in name order, and names are versions as strings — where v1.9.0
			// sorts after v1.10.0.
			if newer, err := isNewer(normalize(version), normalize(releases.Previous)); releases.Previous == "" || (err == nil && newer) {
				releases.Previous = version
			}
		}
	}

	// By version, oldest first, for the same reason as Previous above: as strings v1.10.0 sorts before
	// v1.9.0. One that is not a version goes last, in name order among its kind.
	sort.SliceStable(releases.Pending, func(i, j int) bool {
		_, errI := parse(normalize(releases.Pending[i]))
		_, errJ := parse(normalize(releases.Pending[j]))
		switch {
		case errI != nil && errJ != nil:
			return releases.Pending[i] < releases.Pending[j]
		case errI != nil || errJ != nil:
			return errJ != nil
		}
		newer, _ := isNewer(normalize(releases.Pending[j]), normalize(releases.Pending[i]))
		return newer
	})

	if releases.Deployed == "" {
		// No release object says what the cluster runs, so the cluster itself is asked.
		//
		// A release object is not the only way a cluster can be running a version, and treating
		// it as one leaves whole clusters with neither a fill nor a collection: on a cluster
		// installed from a development or pull-request image no DeckhouseRelease is ever
		// deployed, so this function would fail on every pass, the store would hold nothing
		// and the followers would have nothing to replicate. The cache was empty by
		// construction, on the one axis — a cache with an upstream — the module exists to serve.
		//
		// What is read instead is the image the cluster is actually running, and that is the
		// same answer by a shorter route: the version is only ever used to find the installer
		// image that declares the image set, exactly as `d8 mirror pull` finds it, and the
		// running image names its own installer. Nothing about the set changes — the same
		// images, discovered from the same file in the same image.
		version, err := runningVersion(ctx, c)
		if err != nil {
			return releases, fmt.Errorf(
				"no release is deployed, and the running version could not be read either, "+
					"so there is nothing to judge the store against: %w", err)
		}
		releases.Deployed = version
	}
	return releases, nil
}

// deploymentGVK is how the running version is read, without depending on the release machinery.
var deploymentGVK = schema.GroupVersionKind{
	Group:   "apps",
	Version: "v1",
	Kind:    "Deployment",
}

// runningVersion returns the version tag of the Deckhouse image the cluster is running.
//
// The tag and not a digest, because what it is for is naming the installer image beside it —
// `install:<tag>` — whose digests file declares the image set. A deployment pinned to a digest
// alone therefore cannot answer, and says so rather than guessing: the set would be unknown, and
// an unknown set must not become the justification for deleting anything.
func runningVersion(ctx context.Context, c client.Client) (string, error) {
	deployment := &unstructured.Unstructured{}
	deployment.SetGroupVersionKind(deploymentGVK)

	key := client.ObjectKey{Namespace: "d8-system", Name: "deckhouse"}
	if err := c.Get(ctx, key, deployment); err != nil {
		return "", fmt.Errorf("reading the deckhouse deployment: %w", err)
	}

	containers, found, err := unstructured.NestedSlice(
		deployment.Object, "spec", "template", "spec", "containers")
	if err != nil || !found || len(containers) == 0 {
		return "", fmt.Errorf("the deckhouse deployment declares no containers")
	}

	for _, entry := range containers {
		container, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		name, _, _ := unstructured.NestedString(container, "name")
		if name != "deckhouse" {
			continue
		}

		image, _, _ := unstructured.NestedString(container, "image")
		tag, ok := imageTag(image)
		if !ok {
			return "", fmt.Errorf(
				"the running image %q names no tag, so the installer that declares its image set "+
					"cannot be found", image)
		}
		return tag, nil
	}

	return "", fmt.Errorf("the deckhouse deployment has no container named deckhouse")
}

// imageTag takes the tag out of an image reference.
//
// Written out because the two colons in a reference mean different things: the one in
// `registry:5001` is a port and the one after the last slash is the tag. A reference pinned by
// digest has no tag at all, and neither has one that relies on the implicit `latest` — both are
// refused rather than turned into something to look up.
func imageTag(image string) (string, bool) {
	if image == "" {
		return "", false
	}

	lastSlash := strings.LastIndex(image, "/")
	remainder := image[lastSlash+1:]

	if index := strings.Index(remainder, "@"); index >= 0 {
		// Digest-pinned; a tag may still precede the digest.
		remainder = remainder[:index]
	}

	colon := strings.LastIndex(remainder, ":")
	if colon <= 0 || colon == len(remainder)-1 {
		return "", false
	}
	return remainder[colon+1:], true
}

// moduleReleaseGVK is where the cluster records which modules it keeps and at which versions.
//
// Read unstructured for the same reason as the platform's releases: two strings are needed out of it,
// and taking a dependency on the release machinery's Go types to get them would tie a data-plane
// component to that API.
var moduleReleaseGVK = schema.GroupVersionKind{
	Group:   "deckhouse.io",
	Version: "v1alpha1",
	Kind:    "ModuleReleaseList",
}

// moduleSourceGVK is where each module release's origin is described: the registry its package and
// images are pulled from, with the credentials to pull them.
var moduleSourceGVK = schema.GroupVersionKind{
	Group:   "deckhouse.io",
	Version: "v1alpha1",
	Kind:    "ModuleSourceList",
}

// moduleSourceLabel is the label a module release names its source by.
const moduleSourceLabel = "source"

// ModulesFromCluster reads which modules the cluster keeps, so that the images they consist of can be
// counted as part of what the cluster needs.
//
// Deployed only. A module release that is pending or superseded is not what the cluster runs, and
// including it would raise the bar for completeness by images no pod refers to — the mirror image of
// the failure this exists to prevent, and just as effective at making air-gap unreachable.
//
// Whatever ModuleSource a module came from. The operator installed it, so the cluster needs it, and
// after the move to air-gap the store is the only place left to get it from. Each module carries what
// its source says about where it lives, which is what decides where a fill reads it — see
// fill.ResolveOrigins. Sources that cannot be read are an error, like the releases: a module left
// without its source is looked for under the platform's path, and a collection that did not find it
// there kept none of its images. A release that names a source the cluster does not have says so in
// fill.ModuleRef.MissingSource.
//
// An absent CRD is not an error but an empty answer: a cluster can legitimately have no modules beyond
// the platform's own, and on such a cluster nothing about the previous behaviour changes.
//
// And the modules run through a ModulePullOverride, at its tag — see overriddenModules.
func ModulesFromCluster(ctx context.Context, c client.Client) ([]fill.ModuleRef, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(moduleReleaseGVK)

	if err := c.List(ctx, list); err != nil {
		if meta.IsNoMatchError(err) || apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("listing the modules the cluster keeps: %w", err)
	}

	sources, err := moduleSources(ctx, c)
	if err != nil {
		return nil, err
	}

	var modules []fill.ModuleRef
	for i := range list.Items {
		item := &list.Items[i]

		// Pending as well as deployed, for the reason Releases.Pending gives: a module update has to
		// reach every replica before it is applied, not after.
		phase, _, _ := unstructured.NestedString(item.Object, "status", "phase")
		if phase != phaseDeployed && phase != phasePending {
			continue
		}

		name, _, err := unstructured.NestedString(item.Object, "spec", "moduleName")
		if err != nil || name == "" {
			continue
		}
		version, _, err := unstructured.NestedString(item.Object, "spec", "version")
		if err != nil || version == "" {
			continue
		}

		// Versions are recorded without the leading "v" in the object and with it in the registry,
		// which is where these are about to be looked for.
		label := item.GetLabels()[moduleSourceLabel]
		source, known := sources[label]
		module := fill.ModuleRef{
			Name:    name,
			Version: registryTag(version),
			Source:  source,
			Pending: phase == phasePending,
		}
		if label != "" && !known {
			module.MissingSource = label
		}
		modules = append(modules, module)
	}

	overridden, err := overriddenModules(ctx, c, sources)
	if err != nil {
		return nil, err
	}
	return append(modules, overridden...), nil
}

// modulePullOverrideGVK is how a module is run at a tag of the operator's choosing instead of at a
// release: the module named like the object runs the package `spec.imageTag` of its source.
var modulePullOverrideGVK = schema.GroupVersionKind{
	Group:   "deckhouse.io",
	Version: "v1alpha2",
	Kind:    "ModulePullOverrideList",
}

// moduleGVK is where a module records the ModuleSource it is installed from, `properties.source`.
var moduleGVK = schema.GroupVersionKind{
	Group:   "deckhouse.io",
	Version: "v1alpha1",
	Kind:    "ModuleList",
}

// overriddenModules is the modules the cluster runs through a ModulePullOverride.
//
// Such a module has no release at the tag it runs, so the releases alone leave it out: its images are
// then neither filled nor kept, and a collection deletes them under the pods running them. In an
// air-gapped cluster the next restart of such a pod is a module that cannot start.
//
// Only an override that has deployed something, `status.imageDigest`: the controller clears it when the
// module is disabled, and leaves it empty for an embedded module or one it could not find. The tag is
// kept as written — it is the operator's (`main`, `mr123`, `v1.0.2`), not a release version. The source
// is the module's own, as the override controller reads it; v1alpha2 overrides do not name one.
func overriddenModules(
	ctx context.Context, c client.Client, sources map[string]fill.ModuleSource,
) ([]fill.ModuleRef, error) {
	overrides := &unstructured.UnstructuredList{}
	overrides.SetGroupVersionKind(modulePullOverrideGVK)
	if err := c.List(ctx, overrides); err != nil {
		if meta.IsNoMatchError(err) || apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("listing the module pull overrides: %w", err)
	}
	if len(overrides.Items) == 0 {
		return nil, nil
	}

	// Read like the sources: a module whose source could not be read is looked for under the platform's
	// path, and its images, not found there, would be taken for garbage.
	installed := &unstructured.UnstructuredList{}
	installed.SetGroupVersionKind(moduleGVK)
	if err := c.List(ctx, installed); err != nil {
		return nil, fmt.Errorf("listing the modules for the sources of their overrides: %w", err)
	}
	sourceOf := make(map[string]string, len(installed.Items))
	for i := range installed.Items {
		source, _, _ := unstructured.NestedString(installed.Items[i].Object, "properties", "source")
		sourceOf[installed.Items[i].GetName()] = source
	}

	var modules []fill.ModuleRef
	for i := range overrides.Items {
		item := &overrides.Items[i]
		tag, _, _ := unstructured.NestedString(item.Object, "spec", "imageTag")
		digest, _, _ := unstructured.NestedString(item.Object, "status", "imageDigest")
		if tag == "" || digest == "" {
			continue
		}

		label := sourceOf[item.GetName()]
		source, known := sources[label]
		module := fill.ModuleRef{Name: item.GetName(), Version: tag, Source: source}
		if label != "" && !known {
			module.MissingSource = label
		}
		modules = append(modules, module)
	}
	return modules, nil
}

// CatalogueFromCluster is what every ModuleSource says it offers, as "<source>/<module>", sorted.
//
// The module catalogue is part of the set — it is how an air-gapped cluster learns which modules it
// can install — and a `d8 mirror push` of a new module changes it on the leader alone. Read from the
// API rather than from a registry so that every replica computes the same answer: the sources list
// what they found in the store the platform reads, which is the leader's. An absent CRD is an empty
// catalogue.
func CatalogueFromCluster(ctx context.Context, c client.Client) ([]string, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(moduleSourceGVK)
	if err := c.List(ctx, list); err != nil {
		if meta.IsNoMatchError(err) || apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("listing the module sources: %w", err)
	}

	var catalogue []string
	for i := range list.Items {
		item := &list.Items[i]
		modules, _, _ := unstructured.NestedSlice(item.Object, "status", "modules")
		for _, module := range modules {
			fields, ok := module.(map[string]any)
			if !ok {
				continue
			}
			if name, _ := fields["name"].(string); name != "" {
				catalogue = append(catalogue, item.GetName()+"/"+name)
			}
		}
	}
	sort.Strings(catalogue)
	return catalogue, nil
}

// ChannelHintsFromCluster returns the active module release-channel tags that ModuleSource status
// has already verified exist on the leader (non-empty checksum, no error, not overridden), paired
// with each module's configured release channel from `Module.properties.releaseChannel`.
//
// Scoped to the platform source (`deckhouse`) and the non-platform sources present in keptModules
// — the exact sources whose catalogues Discover enumerates — so a source with no installed modules
// cannot demand tags that no fill or replication copies.
//
// Used when DeclareSet inspects a replica's own local store: a follower missing `modules/<m>/release`
// on disk gets 404 from listing its own store, and these hints ensure it cannot report itself
// complete until those channel tags are replicated.
func ChannelHintsFromCluster(
	ctx context.Context, c client.Client, keptModules []fill.ModuleRef,
) ([]fill.ReleaseChannelHint, error) {
	sources := &unstructured.UnstructuredList{}
	sources.SetGroupVersionKind(moduleSourceGVK)
	if err := c.List(ctx, sources); err != nil {
		if meta.IsNoMatchError(err) || apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("listing the module sources: %w", err)
	}
	if len(sources.Items) == 0 {
		return nil, nil
	}

	activeSources := map[string]bool{"": true, "deckhouse": true}
	for _, module := range keptModules {
		if !module.Pending && !module.FromPlatform() {
			activeSources[module.Source.Name] = true
		}
	}

	modules := &unstructured.UnstructuredList{}
	modules.SetGroupVersionKind(moduleGVK)
	if err := c.List(ctx, modules); err != nil {
		if meta.IsNoMatchError(err) || apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("listing the modules for their release channels: %w", err)
	}

	channelOf := make(map[string]string, len(modules.Items))
	for i := range modules.Items {
		ch, _, _ := unstructured.NestedString(modules.Items[i].Object, "properties", "releaseChannel")
		if tag := fill.ChannelTag(ch); tag != "" {
			channelOf[modules.Items[i].GetName()] = tag
		}
	}

	seen := map[fill.ReleaseChannelHint]struct{}{}
	var hints []fill.ReleaseChannelHint
	for i := range sources.Items {
		item := &sources.Items[i]
		srcName := item.GetName()
		if !activeSources[srcName] {
			continue
		}
		available, _, _ := unstructured.NestedSlice(item.Object, "status", "modules")
		for _, entry := range available {
			fields, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			modName, _ := fields["name"].(string)
			checksum, _ := fields["checksum"].(string)
			errMsg, _ := fields["error"].(string)
			overridden, _ := fields["overridden"].(bool)
			if modName == "" || checksum == "" || errMsg != "" || overridden {
				continue
			}
			tag := channelOf[modName]
			if tag == "" {
				continue
			}
			var storePath string
			if srcName == "" || srcName == "deckhouse" {
				storePath = "modules/" + modName + "/release"
			} else {
				storePath = fill.SourceStorePath(srcName) + "/" + modName + "/release"
			}
			hint := fill.ReleaseChannelHint{StorePath: storePath, Tag: tag}
			if _, exists := seen[hint]; !exists {
				seen[hint] = struct{}{}
				hints = append(hints, hint)
			}
		}
	}
	sort.Slice(hints, func(i, j int) bool {
		if hints[i].StorePath != hints[j].StorePath {
			return hints[i].StorePath < hints[j].StorePath
		}
		return hints[i].Tag < hints[j].Tag
	})
	return hints, nil
}

// moduleSources reads what every ModuleSource says about where its modules are, by name. An absent
// CRD is no sources at all.
func moduleSources(ctx context.Context, c client.Client) (map[string]fill.ModuleSource, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(moduleSourceGVK)
	if err := c.List(ctx, list); err != nil {
		if meta.IsNoMatchError(err) || apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("listing the module sources: %w", err)
	}

	sources := make(map[string]fill.ModuleSource, len(list.Items))
	for i := range list.Items {
		item := &list.Items[i]
		field := func(name string) string {
			value, _, _ := unstructured.NestedString(item.Object, "spec", "registry", name)
			return value
		}
		sources[item.GetName()] = fill.ModuleSource{
			Name:       item.GetName(),
			Repository: field("repo"),
			DockerCfg:  field("dockerCfg"),
			CA:         field("ca"),
			Scheme:     field("scheme"),
		}
	}
	return sources, nil
}

// registryTag is the module version as the registry tags it.
func registryTag(version string) string {
	if strings.HasPrefix(version, "v") {
		return version
	}
	return "v" + version
}
