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
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	registryimagev1alpha1 "github.com/deckhouse/deckhouse/go_lib/registry/apis/registry.deckhouse.io/v1alpha1"

	"github.com/deckhouse/registry-syncer/internal/storetest"
)

// TestTheSetSaysWhatDeclaresEachImage: the keys of images_digests.json — the module and the image —
// are what lists the cache by component, and the set is read once for both.
func TestTheSetSaysWhatDeclaresEachImage(t *testing.T) {
	source := startRegistry(t)
	source.Repository = "system/deckhouse"

	controller := pushByDigest(t, source, "system/deckhouse")
	shared := pushByDigest(t, source, "system/deckhouse")
	for _, version := range []string{"v1.70.1", "v1.71.0"} {
		pushInstaller(t, source, "system/deckhouse:"+version, map[string]any{
			platformDigestsFile: map[string]map[string]string{
				"registry":   {"controller": controller.String()},
				"deckhouse":  {"webhook": shared.String()},
				"monitoring": {"exporter": shared.String()},
			},
		})
	}
	moduleImage := pushByDigest(t, source, "system/deckhouse/modules/foo")
	pushInstaller(t, source, "system/deckhouse/modules/foo:v1.2.0", map[string]any{
		moduleDigestsFile: map[string]string{"app": moduleImage.String()},
	})

	declared, err := DeclareSet(t.Context(), source, []string{"v1.70.1", "v1.71.0"},
		[]ModuleRef{{Name: "foo", Version: "v1.2.0"}})
	require.NoError(t, err)

	assert.Equal(t, []registryimagev1alpha1.ImageOwner{{
		Kind: registryimagev1alpha1.OwnerPlatform, Module: "registry", Image: "controller",
		Versions: []string{"v1.70.1", "v1.71.0"},
	}}, declared.Owners[controller.String()], "one image of two releases is one owner with two versions")

	assert.Equal(t, []registryimagev1alpha1.ImageOwner{
		{Kind: registryimagev1alpha1.OwnerPlatform, Module: "deckhouse", Image: "webhook", Versions: []string{"v1.70.1", "v1.71.0"}},
		{Kind: registryimagev1alpha1.OwnerPlatform, Module: "monitoring", Image: "exporter", Versions: []string{"v1.70.1", "v1.71.0"}},
	}, declared.Owners[shared.String()], "a digest two modules use names both")

	assert.Equal(t, []registryimagev1alpha1.ImageOwner{{
		Kind: registryimagev1alpha1.OwnerModule, Module: "foo", Image: "app", Versions: []string{"v1.2.0"},
	}}, declared.Owners[moduleImage.String()])

	// Every digest of the set has an owner, the release images and the module package included.
	for digest := range declared.Digests {
		assert.NotEmpty(t, declared.Owners[digest], digest)
	}
	digests, err := DeclaredDigests(t.Context(), source, []string{"v1.70.1", "v1.71.0"},
		[]ModuleRef{{Name: "foo", Version: "v1.2.0"}})
	require.NoError(t, err)
	assert.Equal(t, digests, declared.Digests, "the same set, with or without its owners")
}

func TestTakeCountsAnImageWithABrokenBlobAsNotHeld(t *testing.T) {
	const (
		scope  = "system/deckhouse"
		config = "sha256:aaaa111111111111111111111111111111111111111111111111111111111111"
		layer  = "sha256:bbbb222222222222222222222222222222222222222222222222222222222222"
	)
	root := store(t)
	blob(t, root, config, []byte(`{}`))
	blob(t, root, layer, []byte("layer"))
	manifest := imageManifest(config, layer)
	blob(t, root, digestOne, manifest)
	revisionLink(t, root, scope, digestOne)
	layerLink(t, root, scope, config)
	layerLink(t, root, scope, layer)
	declared := map[string]struct{}{digestOne: {}}

	survey, err := Take(root, scope, declared, nil, nil, nil)
	require.NoError(t, err)
	assert.EqualValues(t, 1, survey.Declared)

	survey, err = Take(root, scope, declared, nil, nil, map[string]bool{layer: true})
	require.NoError(t, err)
	assert.Zero(t, survey.Declared, "a broken blob serves content every client refuses")

	affected, err := CorruptedOfSet(root, declared, map[string]bool{layer: true})
	require.NoError(t, err)
	assert.Equal(t, 1, affected)
	affected, err = CorruptedOfSet(root, declared, map[string]bool{digestThree: true})
	require.NoError(t, err)
	assert.Zero(t, affected, "a broken blob no image of the set names does not count")
}

// TestTheSetSaysWhereTheStoreIsToHoldEachImage: the repository of every reference that declares a
// digest — the platform's own, a module's StorePath, which for a module of another source is under
// module-sources — and both for a digest two of them declare. A module of a source on the platform's path
// is expected under the platform's path as well, and its package is not. What Take judges "held" in.
func TestTheSetSaysWhereTheStoreIsToHoldEachImage(t *testing.T) {
	source := startRegistry(t)
	source.Repository = "system/deckhouse"

	platform := pushByDigest(t, source, "system/deckhouse")
	shared := pushByDigest(t, source, "system/deckhouse")
	pushInstaller(t, source, "system/deckhouse:v1.70.1", map[string]any{
		platformDigestsFile: map[string]map[string]string{"registry": {"controller": platform.String(), "base": shared.String()}},
	})
	own := pushByDigest(t, source, "system/deckhouse/modules/foo")
	pushInstaller(t, source, "system/deckhouse/modules/foo:v1.2.0", map[string]any{
		moduleDigestsFile: map[string]string{"app": own.String(), "base": shared.String()},
	})
	flant := pushByDigest(t, source, "system/deckhouse/module-sources/flant/bar")
	pushInstaller(t, source, "system/deckhouse/module-sources/flant/bar:v0.1.0", map[string]any{
		moduleDigestsFile: map[string]string{"app": flant.String()},
	})
	onPlatformPath := pushByDigest(t, source, "system/deckhouse/module-sources/dev/console")
	pushInstaller(t, source, "system/deckhouse/module-sources/dev/console:v1.0.0", map[string]any{
		moduleDigestsFile: map[string]string{"web": onPlatformPath.String()},
	})

	declared, err := DeclareSet(t.Context(), source, []string{"v1.70.1"}, []ModuleRef{
		{Name: "foo", Version: "v1.2.0"},
		{Name: "bar", Version: "v0.1.0", Source: ModuleSource{Name: "flant"}},
		{Name: "console", Version: "v1.0.0", Source: ModuleSource{Name: "dev"}, AlsoUnderPlatform: true},
	})
	require.NoError(t, err)

	assert.Equal(t, []string{"system/deckhouse"}, declared.Repositories[platform.String()])
	assert.Equal(t, []string{"system/deckhouse", "system/deckhouse/modules/foo"}, declared.Repositories[shared.String()],
		"a node pulls it from both, so both are to hold it")
	assert.Equal(t, []string{"system/deckhouse/modules/foo"}, declared.Repositories[own.String()])
	assert.Equal(t, []string{"system/deckhouse/module-sources/flant/bar"}, declared.Repositories[flant.String()])
	assert.Equal(t, []string{"system/deckhouse/module-sources/dev/console", "system/deckhouse/modules/console"},
		declared.Repositories[onPlatformPath.String()],
		"a source on the platform's path: its pods pull from the platform's path, and it is read from its own")

	tag, err := name.NewTag(source.Address+"/system/deckhouse/module-sources/dev/console:v1.0.0", name.Insecure)
	require.NoError(t, err)
	packaged, err := remote.Head(tag)
	require.NoError(t, err)
	assert.Equal(t, []string{"system/deckhouse/module-sources/dev/console"}, declared.Repositories[packaged.Digest.String()],
		"the package is read from the source's path alone")

	for digest := range declared.Digests {
		assert.NotEmpty(t, declared.Repositories[digest], digest)
	}
}

// TestAnImageIsHeldOnlyWhereTheSetExpectsIt: a source on the platform's path is expected under its own
// path and under the platform's — see ModuleRef.AlsoUnderPlatform. Whole under its own and short of a
// layer link under the platform's, its image is not held: a node pulls it from the platform's path, and
// the store answers for that layer from the upstream, or with the upstream gone not at all.
func TestAnImageIsHeldOnlyWhereTheSetExpectsIt(t *testing.T) {
	const (
		scope    = "system/deckhouse"
		ownPath  = "system/deckhouse/module-sources/dev/console"
		platform = "system/deckhouse/modules/console"
	)
	root := store(t)
	image, blobs := storetest.Image(t, root, ownPath, "base", "web")
	storetest.Revision(t, root, platform, image)
	for _, blob := range blobs[:len(blobs)-1] {
		storetest.Layer(t, root, platform, blob)
	}
	declared := map[string]struct{}{image: {}}
	both := map[string][]string{image: {ownPath, platform}}

	survey, err := Take(root, scope, declared, both, nil, nil)
	require.NoError(t, err)
	assert.Zero(t, survey.Declared, "short of a layer link where the pods pull from")

	sample, err := Sample(root, scope, "", []string{image}, both)
	require.NoError(t, err)
	assert.Equal(t, SampleResult{ReleaseHeld: true, Checked: 1, Missing: 1}, sample)

	// Expected under the source's path alone, as the set placed it before its modules were marked, the
	// same store counted it held.
	survey, err = Take(root, scope, declared, map[string][]string{image: {ownPath}}, nil, nil)
	require.NoError(t, err)
	assert.EqualValues(t, 1, survey.Declared)
}
