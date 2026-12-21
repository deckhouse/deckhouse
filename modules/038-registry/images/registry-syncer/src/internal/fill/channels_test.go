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
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/deckhouse/registry-syncer/internal/storetest"
)

func TestChannelTagConversion(t *testing.T) {
	cases := map[string]string{
		"Alpha":        "alpha",
		"Beta":         "beta",
		"EarlyAccess":  "early-access",
		"Stable":       "stable",
		"RockSolid":    "rock-solid",
		"LTS":          "lts",
		"early-access": "early-access",
		"rock-solid":   "rock-solid",
		"":             "",
	}
	for input, want := range cases {
		assert.Equal(t, want, ChannelTag(input), input)
	}
}

// TestReleaseDiscoverIncludesAllReleaseChannels verifies that platform release-channel tags and
// module release tags (all channels present at the source plus kept versions) are discovered for
// every module in the catalogue, while historical versions and dev tags are left out and missing
// release repositories (404) do not fail discovery.
func TestReleaseDiscoverIncludesAllReleaseChannels(t *testing.T) {
	source := startRegistry(t)
	source.Repository = "deckhouse/ee"

	platformImg := pushByDigest(t, source, "deckhouse/ee")
	pushInstaller(t, source, "deckhouse/ee:v1.78.7", map[string]any{
		platformDigestsFile: map[string]map[string]string{"deckhouse": {"deckhouse": platformImg.String()}},
	})
	pushInstaller(t, source, "deckhouse/ee:v1.78.6", map[string]any{
		platformDigestsFile: map[string]map[string]string{"deckhouse": {"deckhouse": platformImg.String()}},
	})

	// Platform release-channel: all channels + kept versions + historical/dev tags that must be excluded.
	for _, tag := range []string{"alpha", "beta", "early-access", "stable", "rock-solid", "lts", "v1.78.7", "v1.78.6", "v1.50.0", "pr999"} {
		pushImage(t, source, "deckhouse/ee/release-channel:"+tag)
	}

	// Module catalogue: installed module, available-only module, and a module with no /release repo.
	pushImage(t, source, "deckhouse/ee/modules:console")
	pushImage(t, source, "deckhouse/ee/modules:upmeter")
	pushImage(t, source, "deckhouse/ee/modules:no-release-repo")

	consoleImg := pushByDigest(t, source, "deckhouse/ee/modules/console")
	pushInstaller(t, source, "deckhouse/ee/modules/console:v1.76.0", map[string]any{
		moduleDigestsFile: map[string]string{"web": consoleImg.String()},
	})
	for _, tag := range []string{"beta", "stable", "early-access", "v1.76.0", "v0.9.0"} {
		pushImage(t, source, "deckhouse/ee/modules/console/release:"+tag)
	}
	for _, tag := range []string{"beta", "rock-solid", "v1.1.0"} {
		pushImage(t, source, "deckhouse/ee/modules/upmeter/release:"+tag)
	}

	puller, err := remote.NewPuller(source.Options...)
	require.NoError(t, err)

	refs, err := Release{
		Versions: []string{"v1.78.7", "v1.78.6"},
		Modules:  []ModuleRef{{Name: "console", Version: "v1.76.0"}},
	}.Discover(t.Context(), source, puller)
	require.NoError(t, err)

	listed := make([]string, 0, len(refs))
	for _, ref := range refs {
		listed = append(listed, ref.String())
	}

	// Platform release-channel: all 6 channels + both kept versions, no historical/dev tags.
	for _, tag := range []string{"alpha", "beta", "early-access", "stable", "rock-solid", "lts", "v1.78.7", "v1.78.6"} {
		assert.Contains(t, listed, source.Address+"/deckhouse/ee/release-channel:"+tag)
	}
	assert.NotContains(t, listed, source.Address+"/deckhouse/ee/release-channel:v1.50.0")
	assert.NotContains(t, listed, source.Address+"/deckhouse/ee/release-channel:pr999")

	// Installed module: all present channels + kept version, no historical version.
	for _, tag := range []string{"beta", "stable", "early-access", "v1.76.0"} {
		assert.Contains(t, listed, source.Address+"/deckhouse/ee/modules/console/release:"+tag)
	}
	assert.NotContains(t, listed, source.Address+"/deckhouse/ee/modules/console/release:v0.9.0")

	// Available-only catalogue module: all present channels, no unrelated version tag.
	for _, tag := range []string{"beta", "rock-solid"} {
		assert.Contains(t, listed, source.Address+"/deckhouse/ee/modules/upmeter/release:"+tag)
	}
	assert.NotContains(t, listed, source.Address+"/deckhouse/ee/modules/upmeter/release:v1.1.0")
}

// TestCopierRoutesExternalSourceModuleReleaseChannels verifies that a fill from an upstream and an
// external ModuleSource copies release-channel tags for both installed and catalogue-only modules
// of the external source into `module-sources/<source>/<module>/release`.
func TestCopierRoutesExternalSourceModuleReleaseChannels(t *testing.T) {
	upstream := startRegistry(t)
	upstream.Repository = "deckhouse/ee"
	vendor := startRegistry(t)
	destination := startRegistry(t)
	destination.Repository = "system/deckhouse"

	platformImg := pushByDigest(t, upstream, "deckhouse/ee")
	pushInstaller(t, upstream, "deckhouse/ee:v1.78.7", map[string]any{
		platformDigestsFile: map[string]map[string]string{"deckhouse": {"deckhouse": platformImg.String()}},
	})
	pushImage(t, upstream, "deckhouse/ee/release-channel:beta")

	// External ModuleSource offers two modules; only one is installed.
	pushImage(t, vendor, "catalog/modules:installed-mod")
	pushImage(t, vendor, "catalog/modules:available-mod")
	vendorImg := pushByDigest(t, vendor, "catalog/modules/installed-mod")
	pushInstaller(t, vendor, "catalog/modules/installed-mod:v2.0.0", map[string]any{
		moduleDigestsFile: map[string]string{"app": vendorImg.String()},
	})
	installedBeta := pushImage(t, vendor, "catalog/modules/installed-mod/release:beta")
	installedVer := pushImage(t, vendor, "catalog/modules/installed-mod/release:v2.0.0")
	availableStable := pushImage(t, vendor, "catalog/modules/available-mod/release:stable")

	modules := []ModuleRef{{
		Name:    "installed-mod",
		Version: "v2.0.0",
		Source: ModuleSource{
			Name:       "vendor",
			Repository: vendor.Address + "/catalog/modules",
			Scheme:     "HTTP",
		},
	}}
	resolved, err := ResolveOrigins(modules, upstream, destination)
	require.NoError(t, err)

	copier := &Copier{
		Source:      upstream,
		Destination: destination,
		Routes:      Routes(resolved, destination),
		Discover:    Release{Versions: []string{"v1.78.7"}, Modules: resolved},
	}
	report, err := copier.Run(t.Context())
	require.NoError(t, err)
	assert.True(t, report.Complete(), "failed: %v", report.Failed)

	got, err := digestOf(t, destination, "system/deckhouse/release-channel:beta")
	require.NoError(t, err)
	assert.NotEmpty(t, got)

	got, err = digestOf(t, destination, "system/deckhouse/module-sources/vendor/installed-mod/release:beta")
	require.NoError(t, err)
	assert.Equal(t, installedBeta, got)

	got, err = digestOf(t, destination, "system/deckhouse/module-sources/vendor/installed-mod/release:v2.0.0")
	require.NoError(t, err)
	assert.Equal(t, installedVer, got)

	got, err = digestOf(t, destination, "system/deckhouse/module-sources/vendor/available-mod/release:stable")
	require.NoError(t, err)
	assert.Equal(t, availableStable, got)
}

// TestReleaseOptionalPartsIncludePendingReleaseChannels verifies that pending platform and module
// updates copy their release-channel metadata ahead of deployment.
func TestReleaseOptionalPartsIncludePendingReleaseChannels(t *testing.T) {
	source := startRegistry(t)
	source.Repository = "system/deckhouse"

	img := pushByDigest(t, source, "system/deckhouse")
	pushInstaller(t, source, "system/deckhouse:v1.78.7", map[string]any{
		platformDigestsFile: map[string]map[string]string{"deckhouse": {"deckhouse": img.String()}},
	})
	pushInstaller(t, source, "system/deckhouse:v1.79.0", map[string]any{
		platformDigestsFile: map[string]map[string]string{"deckhouse": {"deckhouse": img.String()}},
	})
	pushImage(t, source, "system/deckhouse/release-channel:beta")
	pushImage(t, source, "system/deckhouse/release-channel:v1.79.0")

	pushInstaller(t, source, "system/deckhouse/modules/console:v1.77.0", map[string]any{
		moduleDigestsFile: map[string]string{},
	})
	pushImage(t, source, "system/deckhouse/modules/console/release:beta")
	pushImage(t, source, "system/deckhouse/modules/console/release:v1.77.0")

	puller, err := remote.NewPuller(source.Options...)
	require.NoError(t, err)

	parts := Release{
		Versions: []string{"v1.78.7"},
		Pending:  []string{"v1.79.0"},
		Modules:  []ModuleRef{{Name: "console", Version: "v1.77.0", Pending: true}},
	}.OptionalParts(t.Context(), source, puller, nil)
	require.Len(t, parts, 2)

	var platformRefs, moduleRefs []string
	for _, ref := range parts[0].References {
		platformRefs = append(platformRefs, ref.String())
	}
	for _, ref := range parts[1].References {
		moduleRefs = append(moduleRefs, ref.String())
	}
	assert.Contains(t, platformRefs, source.Address+"/system/deckhouse/release-channel:beta")
	assert.Contains(t, platformRefs, source.Address+"/system/deckhouse/release-channel:v1.79.0")
	assert.Contains(t, moduleRefs, source.Address+"/system/deckhouse/modules/console/release:beta")
	assert.Contains(t, moduleRefs, source.Address+"/system/deckhouse/modules/console/release:v1.77.0")
}

// TestTakeWithTagsCatchesMissingChannelTagSharingDigest verifies that a missing release-channel
// tag is caught even when another tag in the same repository (e.g. the version tag) already links
// the exact same manifest digest on disk.
func TestTakeWithTagsCatchesMissingChannelTagSharingDigest(t *testing.T) {
	const (
		scope       = "system/deckhouse"
		releaseRepo = "system/deckhouse/modules/console/release"
		config      = "sha256:aaaa111111111111111111111111111111111111111111111111111111111111"
		layer       = "sha256:bbbb222222222222222222222222222222222222222222222222222222222222"
	)
	root := store(t)
	blob(t, root, config, []byte(`{}`))
	blob(t, root, layer, []byte("release-meta"))
	manifest := imageManifest(config, layer)
	blob(t, root, digestOne, manifest)
	revisionLink(t, root, releaseRepo, digestOne)
	layerLink(t, root, releaseRepo, config)
	layerLink(t, root, releaseRepo, layer)
	// Only the version tag is linked; `beta` (same digest) is missing.
	storetest.Tag(t, root, releaseRepo, "v1.76.0", digestOne)

	declared := map[string]struct{}{digestOne: {}}
	where := map[string][]string{digestOne: {releaseRepo}}
	wantedTags := []HeldTag{
		{Repository: releaseRepo, Tag: "v1.76.0"},
		{Repository: releaseRepo, Tag: "beta"},
	}

	survey, err := TakeWithTags(root, scope, declared, where, wantedTags, nil)
	require.NoError(t, err)
	assert.EqualValues(t, 1, survey.Declared, "the manifest digest itself is present")
	assert.Equal(t, []string{releaseRepo + ":beta"}, survey.MissingTags,
		"the missing channel tag must still fail completeness")

	// Once `beta` is linked too, nothing is missing.
	storetest.Tag(t, root, releaseRepo, "beta", digestOne)
	survey, err = TakeWithTags(root, scope, declared, where, wantedTags, nil)
	require.NoError(t, err)
	assert.Empty(t, survey.MissingTags)
}

// TestDeclareSetWithHintsMarksAbsentReleaseChannelMissing verifies that a follower whose own disk
// does not hold `modules/console/release` still sees the hinted channel tag as missing.
func TestDeclareSetWithHintsMarksAbsentReleaseChannelMissing(t *testing.T) {
	source := startRegistry(t)
	source.Repository = "system/deckhouse"

	platformImg := pushByDigest(t, source, "system/deckhouse")
	pushInstaller(t, source, "system/deckhouse:v1.78.7", map[string]any{
		platformDigestsFile: map[string]map[string]string{"deckhouse": {"deckhouse": platformImg.String()}},
	})
	pushInstaller(t, source, "system/deckhouse/modules/console:v1.76.0", map[string]any{
		moduleDigestsFile: map[string]string{},
	})

	declared, err := DeclareSetWithHints(
		context.Background(),
		source,
		[]string{"v1.78.7"},
		[]ModuleRef{{Name: "console", Version: "v1.76.0"}},
		[]ReleaseChannelHint{{StorePath: "modules/console/release", Tag: "beta"}},
	)
	require.NoError(t, err)

	missingKey := missingPrefix + source.Address + "/system/deckhouse/modules/console/release:beta"
	assert.Contains(t, declared.Digests, missingKey, "absent hinted channel tag must be tracked as missing")
	assert.Contains(t, declared.Tags, HeldTag{
		Repository: "system/deckhouse/modules/console/release",
		Tag:        "beta",
	})
	for digest := range declared.Digests {
		assert.NotEmpty(t, declared.Owners[digest], digest)
	}
}

// TestDiscoverReleaseTagsFallsBackToHeadWhenListFails reproduces the real-cluster failure seen on
// RFC1918/loopback HTTPS storage replicas when a module's `release` repository has >100 tags and
// go-containerregistry rejects the `https` pagination Link header against its inferred `http`
// registry scheme (and also covers registries refusing `tags/list` with 403).
func TestDiscoverReleaseTagsFallsBackToHeadWhenListFails(t *testing.T) {
	backend := registry.New()
	var blockList bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if blockList && strings.HasSuffix(r.URL.Path, "/release/tags/list") {
			// Simulate a paginated HTTPS Link header rejected by go-containerregistry on HTTP scheme.
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Link", `</v2/system/deckhouse/modules/console/release/tags/list?last=v1&n=100>; rel="next"`)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		backend.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	parsed, err := url.Parse(srv.URL)
	require.NoError(t, err)
	source := Registry{Address: parsed.Host, Repository: "system/deckhouse", Insecure: true}

	pushImage(t, source, "system/deckhouse/modules:console")
	pushImage(t, source, "system/deckhouse/modules/console/release:beta")
	pushImage(t, source, "system/deckhouse/modules/console/release:stable")
	pushImage(t, source, "system/deckhouse/modules/console/release:v1.76.0")
	pushImage(t, source, "system/deckhouse/modules/console/release:v0.5.0")

	blockList = true
	var warned error
	refs, err := ModuleReleaseChannels(
		t.Context(),
		source,
		[]string{"console"},
		nil,
		[]ModuleRef{{Name: "console", Version: "v1.76.0"}},
		func(e error) { warned = e },
	)
	require.NoError(t, err)
	assert.NoError(t, warned, "successful HEAD fallback must not report degradation")

	listed := make([]string, 0, len(refs))
	for _, ref := range refs {
		listed = append(listed, ref.String())
	}
	assert.ElementsMatch(t, []string{
		source.Address + "/system/deckhouse/modules/console/release:beta",
		source.Address + "/system/deckhouse/modules/console/release:stable",
		source.Address + "/system/deckhouse/modules/console/release:v1.76.0",
	}, listed)
}
