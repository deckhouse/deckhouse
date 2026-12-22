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
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"unicode"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"

	registryimagev1alpha1 "github.com/deckhouse/deckhouse/go_lib/registry/apis/registry.deckhouse.io/v1alpha1"
)

const (
	// releaseChannelRepository is where the platform keeps its release channel and version
	// metadata tags under the platform's own repository: `<repository>/release-channel:<tag>`.
	releaseChannelRepository = "release-channel"

	// moduleReleaseSubrepo is the sub-repository under each module where its release channel
	// and version metadata tags live: `<source>/<module>/release:<tag>`.
	moduleReleaseSubrepo = "release"

	// channelListConcurrency bounds concurrent `tags/list` requests across module release
	// repositories when enumerating a catalogue.
	channelListConcurrency = 8

	// headConcurrency bounds concurrent `HEAD` requests when DeclareSet resolves tag references
	// to digests.
	headConcurrency = 16
)

// releaseChannels are the Deckhouse release channel tag names.
//
// Filtered explicitly rather than copying every tag of a release repository: an upstream
// registry carries hundreds of historical version tags and development tags alongside the
// channels, while a cluster needs the channel pointers and the versions it keeps.
var releaseChannels = map[string]struct{}{
	"alpha":        {},
	"beta":         {},
	"early-access": {},
	"stable":       {},
	"rock-solid":   {},
	"lts":          {},
}

// IsReleaseChannel reports whether tag names a Deckhouse release channel.
func IsReleaseChannel(tag string) bool {
	_, ok := releaseChannels[tag]
	return ok
}

// ChannelTag turns a Deckhouse release channel name as Kubernetes API objects spell it
// (`Alpha`, `Beta`, `EarlyAccess`, `Stable`, `RockSolid`, `LTS`) into the kebab-case registry
// tag (`alpha`, `beta`, `early-access`, `stable`, `rock-solid`, `lts`). Already-kebab-cased
// values are kept as-is.
func ChannelTag(channel string) string {
	trimmed := strings.TrimSpace(channel)
	if trimmed == "" {
		return ""
	}
	switch strings.ToLower(trimmed) {
	case "alpha":
		return "alpha"
	case "beta":
		return "beta"
	case "earlyaccess", "early-access":
		return "early-access"
	case "stable":
		return "stable"
	case "rocksolid", "rock-solid":
		return "rock-solid"
	case "lts":
		return "lts"
	}

	var out strings.Builder
	runes := []rune(trimmed)
	for i, r := range runes {
		if unicode.IsUpper(r) {
			if i > 0 && runes[i-1] != '-' && (unicode.IsLower(runes[i-1]) ||
				(i+1 < len(runes) && unicode.IsLower(runes[i+1]))) {
				out.WriteByte('-')
			}
			out.WriteRune(unicode.ToLower(r))
		} else {
			out.WriteRune(r)
		}
	}
	return out.String()
}

// ReleaseChannelHint names a release-channel tag the cluster's API already confirmed exists
// on the leader — a ModuleSource status entry with a valid checksum and its Module's configured
// releaseChannel.
//
// Used when DeclareSet reads a replica's own local store: a follower whose disk does not yet
// hold `modules/<name>/release` gets 404 when listing its own store, and without the hint would
// omit that repository from its declared set and report itself complete without the channel tag.
type ReleaseChannelHint struct {
	// StorePath is the repository path relative to the store's repository root, e.g.
	// `modules/console/release` or `module-sources/flant/console/release`.
	StorePath string

	// Tag is the kebab-case channel tag, e.g. `beta`.
	Tag string
}

// PlatformReleaseChannels enumerates the release-channel tags (all channels present at source)
// and kept platform version tags of `<repository>/release-channel`.
//
// Absent repositories (404) are silently skipped — a dev or PR cluster may have none — and a
// registry that refuses tag listing degrades through unavailable rather than blocking fills.
func PlatformReleaseChannels(
	ctx context.Context, source Registry, versions []string, unavailable func(error),
) ([]name.Reference, error) {
	return platformReleaseChannels(ctx, source, versions, unavailable, nil)
}

func platformReleaseChannels(
	ctx context.Context, source Registry, versions []string, unavailable func(error), attribute Attribute,
) ([]name.Reference, error) {
	registry, err := parseRegistry(source)
	if err != nil {
		return nil, err
	}
	repository := registry.Repo(source.Repository, releaseChannelRepository)

	selected := discoverReleaseTags(ctx, repository, source.Options, stringSet(versions), unavailable)
	if len(selected) == 0 {
		return nil, nil
	}

	references := make([]name.Reference, 0, len(selected))
	for _, tag := range selected {
		reference := repository.Tag(tag)
		references = append(references, reference)
		attribute.call(reference, platformReleaseChannelOwner(tag))
	}
	return references, nil
}

func platformReleaseChannelOwner(tag string) registryimagev1alpha1.ImageOwner {
	return registryimagev1alpha1.ImageOwner{
		Kind:     registryimagev1alpha1.OwnerRelease,
		Module:   "deckhouse",
		Image:    releaseChannelRepository,
		Versions: []string{tag},
	}
}

func moduleReleaseChannelOwner(module, source, tag string) registryimagev1alpha1.ImageOwner {
	return registryimagev1alpha1.ImageOwner{
		Kind:     registryimagev1alpha1.OwnerCatalogue,
		Module:   module,
		Image:    moduleReleaseSubrepo,
		Versions: []string{tag},
		Source:   source,
	}
}

type releaseListTarget struct {
	repository name.Repository
	options    []remote.Option
	moduleName string
	sourceName string
	versions   map[string]struct{}
}

// ModuleReleaseChannels enumerates the release-channel tags (all channels present at source)
// and kept version tags of `<module>/release` for every module offered by the platform's
// catalogue and by the catalogues of the cluster's other ModuleSources, plus any kept module in
// modules (so a source that refused catalogue listing still gets its installed modules' channels).
func ModuleReleaseChannels(
	ctx context.Context, source Registry, platformCatalogue []string,
	sourceCatalogues map[string][]string, modules []ModuleRef, unavailable func(error),
) ([]name.Reference, error) {
	return moduleReleaseChannels(ctx, source, platformCatalogue, sourceCatalogues, modules, unavailable, nil)
}

func moduleReleaseChannels(
	ctx context.Context, source Registry, platformCatalogue []string,
	sourceCatalogues map[string][]string, modules []ModuleRef, unavailable func(error), attribute Attribute,
) ([]name.Reference, error) {
	registry, err := parseRegistry(source)
	if err != nil {
		return nil, err
	}

	var targets []releaseListTarget
	targetIndex := map[string]int{}
	addTarget := func(repo name.Repository, options []remote.Option, moduleName, sourceName, version string) {
		key := repo.String()
		if idx, exists := targetIndex[key]; exists {
			if version != "" {
				targets[idx].versions[version] = struct{}{}
			}
			return
		}
		versions := map[string]struct{}{}
		if version != "" {
			versions[version] = struct{}{}
		}
		targetIndex[key] = len(targets)
		targets = append(targets, releaseListTarget{
			repository: repo,
			options:    options,
			moduleName: moduleName,
			sourceName: sourceName,
			versions:   versions,
		})
	}

	// Platform modules from the catalogue.
	for _, modName := range platformCatalogue {
		if modName == "" {
			continue
		}
		repo := registry.Repo(source.Repository, modulesRepository, modName, moduleReleaseSubrepo)
		addTarget(repo, source.Options, modName, "", "")
	}

	// Non-platform ModuleSource origins (one per source, matching sourceCatalogues).
	sourceFrom := map[string]Registry{}
	for _, module := range modules {
		if module.Name == "" {
			continue
		}
		if module.FromPlatform() {
			repo := registry.Repo(source.Repository, modulesRepository, module.Name, moduleReleaseSubrepo)
			addTarget(repo, source.Options, module.Name, "", module.Version)
			continue
		}

		from, seen := sourceFrom[module.Source.Name]
		if !seen {
			from = source
			from.Repository = strings.Trim(source.Repository, "/") + "/" + SourceStorePath(module.Source.Name)
			if module.Origin != nil {
				from = *module.Origin
			}
			sourceFrom[module.Source.Name] = from
		}
		fromRegistry, err := parseRegistry(from)
		if err != nil {
			return nil, fmt.Errorf("module %s: %w", module.Name, err)
		}
		repo := fromRegistry.Repo(strings.Trim(from.Repository, "/"), module.Name, moduleReleaseSubrepo)
		addTarget(repo, from.Options, module.Name, module.Source.Name, module.Version)

		// A follower replicating a ModuleSource on the platform's own path also needs its
		// release tags under the platform's path, matching AlsoUnderPlatform.
		if module.Origin == nil && module.AlsoUnderPlatform {
			platformRepo := registry.Repo(source.Repository, modulesRepository, module.Name, moduleReleaseSubrepo)
			addTarget(platformRepo, source.Options, module.Name, "", module.Version)
		}
	}

	// Catalogue modules of every other ModuleSource.
	sourceNames := make([]string, 0, len(sourceCatalogues))
	for name := range sourceCatalogues {
		sourceNames = append(sourceNames, name)
	}
	sort.Strings(sourceNames)
	for _, srcName := range sourceNames {
		from, ok := sourceFrom[srcName]
		if !ok {
			continue
		}
		fromRegistry, err := parseRegistry(from)
		if err != nil {
			return nil, err
		}
		for _, modName := range sourceCatalogues[srcName] {
			if modName == "" {
				continue
			}
			repo := fromRegistry.Repo(strings.Trim(from.Repository, "/"), modName, moduleReleaseSubrepo)
			addTarget(repo, from.Options, modName, srcName, "")
		}
	}

	if len(targets) == 0 {
		return nil, nil
	}

	// List release repositories concurrently with bounded parallelism so a catalogue of dozens
	// of modules does not serialize dozens of round trips.
	type result struct {
		tags []string
	}
	results := make([]result, len(targets))

	var (
		wg          sync.WaitGroup
		unavailMu   sync.Mutex
		sem         = make(chan struct{}, channelListConcurrency)
		safeUnavail func(error)
	)
	if unavailable != nil {
		safeUnavail = func(err error) {
			unavailMu.Lock()
			defer unavailMu.Unlock()
			unavailable(err)
		}
	}

	for i, target := range targets {
		wg.Add(1)
		go func(idx int, t releaseListTarget) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			results[idx] = result{tags: discoverReleaseTags(ctx, t.repository, t.options, t.versions, safeUnavail)}
		}(i, target)
	}
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	var references []name.Reference
	for i, target := range targets {
		for _, tag := range results[i].tags {
			reference := target.repository.Tag(tag)
			references = append(references, reference)
			attribute.call(reference, moduleReleaseChannelOwner(target.moduleName, target.sourceName, tag))
		}
	}
	return references, nil
}

// singleModuleReleaseChannels enumerates release-channel tags and the given module's version
// tag for one module, used by OptionalParts for pending module updates.
func singleModuleReleaseChannels(
	ctx context.Context, source Registry, module ModuleRef, unavailable func(error),
) ([]name.Reference, error) {
	if module.Name == "" {
		return nil, nil
	}
	var (
		repo    name.Repository
		options []remote.Option
	)
	if module.Origin != nil {
		originRegistry, err := parseRegistry(*module.Origin)
		if err != nil {
			return nil, fmt.Errorf("module %s: %w", module.Name, err)
		}
		repo = originRegistry.Repo(strings.Trim(module.Origin.Repository, "/"), module.Name, moduleReleaseSubrepo)
		options = module.Origin.Options
	} else {
		registry, err := parseRegistry(source)
		if err != nil {
			return nil, err
		}
		repo = registry.Repo(source.Repository, module.StorePath(), moduleReleaseSubrepo)
		options = source.Options
	}

	selected := discoverReleaseTags(ctx, repo, options, stringSet([]string{module.Version}), unavailable)
	refs := make([]name.Reference, 0, len(selected))
	for _, tag := range selected {
		refs = append(refs, repo.Tag(tag))
	}
	if module.Origin == nil && module.AlsoUnderPlatform {
		registry, err := parseRegistry(source)
		if err != nil {
			return nil, err
		}
		platformRepo := registry.Repo(source.Repository, modulesRepository, module.Name, moduleReleaseSubrepo)
		for _, tag := range discoverReleaseTags(ctx, platformRepo, source.Options, stringSet([]string{module.Version}), unavailable) {
			refs = append(refs, platformRepo.Tag(tag))
		}
	}
	return refs, nil
}

// discoverReleaseTags returns the release-channel tags and wanted version tags that repository
// holds.
//
// It prefers a single `tags/list` call (cheap when a repository fits in one page) and falls back
// to probing the bounded set of channel tags and wanted versions with HEAD whenever `tags/list`
// fails with anything other than 404. That covers two real-world cases:
//   - go-containerregistry refuses pagination Link headers on RFC1918 / loopback HTTPS endpoints
//     (`pagination URL scheme "https" does not match registry scheme "http"`), which hits every
//     module release repository with >100 historical version tags on a cluster's own storage nodes;
//   - pull-scoped registries that forbid `tags/list` (403) while still permitting manifest HEAD.
func discoverReleaseTags(
	ctx context.Context, repository name.Repository, baseOptions []remote.Option,
	versions map[string]struct{}, unavailable func(error),
) []string {
	options := append(append([]remote.Option{}, baseOptions...), remote.WithContext(ctx))
	tags, err := remote.List(repository, options...)
	if err == nil {
		return selectReleaseTags(tags, versions)
	}
	if absentAtSource(err) {
		return nil
	}

	return probeReleaseTags(ctx, repository, baseOptions, versions, err, unavailable)
}

func probeReleaseTags(
	ctx context.Context, repository name.Repository, baseOptions []remote.Option,
	versions map[string]struct{}, listErr error, unavailable func(error),
) []string {
	puller, err := remote.NewPuller(baseOptions...)
	if err != nil {
		if unavailable != nil {
			unavailable(fmt.Errorf("listing %s (%v); building probe client: %w", repository, listErr, err))
		}
		return nil
	}

	candidates := candidateReleaseTags(versions)
	var (
		found    []string
		probeErr error
	)
	for _, tag := range candidates {
		if ctx.Err() != nil {
			return nil
		}
		_, err := puller.Head(ctx, repository.Tag(tag))
		if err == nil {
			found = append(found, tag)
			continue
		}
		if absentAtSource(err) {
			continue
		}
		if probeErr == nil {
			probeErr = fmt.Errorf("probing %s:%s: %w", repository, tag, err)
		}
	}
	if probeErr != nil && unavailable != nil {
		unavailable(fmt.Errorf("listing %s (%v); %w", repository, listErr, probeErr))
	}
	return found
}

func candidateReleaseTags(versions map[string]struct{}) []string {
	seen := make(map[string]struct{}, len(releaseChannels)+len(versions))
	candidates := make([]string, 0, len(releaseChannels)+len(versions))
	for ch := range releaseChannels {
		seen[ch] = struct{}{}
		candidates = append(candidates, ch)
	}
	for v := range versions {
		if v == "" {
			continue
		}
		if _, exists := seen[v]; exists {
			continue
		}
		seen[v] = struct{}{}
		candidates = append(candidates, v)
	}
	sort.Strings(candidates)
	return candidates
}

// selectReleaseTags picks every release-channel tag and every explicitly wanted version tag
// present in tags, deduplicated and sorted.
func selectReleaseTags(tags []string, versions map[string]struct{}) []string {
	seen := make(map[string]struct{})
	var selected []string
	for _, tag := range tags {
		if tag == "" {
			continue
		}
		if _, wanted := versions[tag]; !wanted && !IsReleaseChannel(tag) {
			continue
		}
		if _, already := seen[tag]; already {
			continue
		}
		seen[tag] = struct{}{}
		selected = append(selected, tag)
	}
	sort.Strings(selected)
	return selected
}

func stringSet(values []string) map[string]struct{} {
	set := make(map[string]struct{}, len(values))
	for _, value := range values {
		if value != "" {
			set[value] = struct{}{}
		}
	}
	return set
}

// hintOwner attributes a ReleaseChannelHint to its platform or module catalogue owner.
func hintOwner(hint ReleaseChannelHint) registryimagev1alpha1.ImageOwner {
	path := strings.Trim(hint.StorePath, "/")
	if path == releaseChannelRepository {
		return platformReleaseChannelOwner(hint.Tag)
	}
	trimmed := strings.TrimSuffix(path, "/"+moduleReleaseSubrepo)
	if rest, ok := strings.CutPrefix(trimmed, modulesRepository+"/"); ok {
		return moduleReleaseChannelOwner(rest, "", hint.Tag)
	}
	if rest, ok := strings.CutPrefix(trimmed, moduleSourcesRepository+"/"); ok {
		source, mod, found := strings.Cut(rest, "/")
		if found {
			return moduleReleaseChannelOwner(mod, source, hint.Tag)
		}
	}
	return moduleReleaseChannelOwner(trimmed, "", hint.Tag)
}
