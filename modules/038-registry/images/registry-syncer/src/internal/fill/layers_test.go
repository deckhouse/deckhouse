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
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/deckhouse/registry-syncer/internal/storetest"
)

// TestASplitDigestIsOneByTheOCIGrammar: what distribution accepts as a digest is a directory name, and
// what it refuses is not looked for on the disk — an algorithm of `.` or `..` least of all, which a
// manifest stored through the pull-through can name.
func TestASplitDigestIsOneByTheOCIGrammar(t *testing.T) {
	for _, digest := range []string{
		digestOne,
		"sha512:ab",
		"sha256+b64u:dGVzdC12YWx1ZQ==",
		"multihash+base58:Qm0123456789abcdef",
	} {
		algorithm, encoded, ok := SplitDigest(digest)
		if assert.True(t, ok, digest) {
			assert.Equal(t, digest, algorithm+":"+encoded)
		}
	}

	for _, digest := range []string{
		"..:abcd", ".:abcd", "-:abcd", "sha256.:abcd", ".sha256:abcd", "sha..256:abcd",
		"sha256:a", "sha256:../ab", "sha256:a/b", ":abcd", "abcd", "SHA256:abcd",
	} {
		_, _, ok := SplitDigest(digest)
		assert.False(t, ok, digest)
	}
}

// TestALinkPathStaysUnderItsRepository: a dot segment, in the repository or as the algorithm, would have
// the link looked for under another repository or outside the repositories tree.
func TestALinkPathStaysUnderItsRepository(t *testing.T) {
	root := store(t)

	for _, manifest := range []bool{false, true} {
		_, ok := LinkPath(root, "system/deckhouse", "..:abcd", manifest)
		assert.False(t, ok, "an algorithm of `..`, manifest %v", manifest)
	}
	// Joined as given, the first leaves the repositories tree and the last names another repository. No
	// registry spells a repository with a dot segment, so none is taken for one.
	for _, repository := range []string{"system/../../../etc", "system/./deckhouse", "system/deckhouse/.."} {
		_, ok := LinkPath(root, repository, digestOne, false)
		assert.False(t, ok, repository)
	}

	under := filepath.Join(root, "docker", "registry", "v2", "repositories", "system", "deckhouse") +
		string(filepath.Separator)
	for _, repository := range []string{"system/deckhouse", "/system//deckhouse/"} {
		path, ok := LinkPath(root, repository, digestOne, true)
		require.True(t, ok, "an empty segment stays in the repository: %s", repository)
		assert.True(t, strings.HasPrefix(path, under), path)
	}
}

// TestALayerNamedLikeAPathIsNotHeld: a manifest the pull-through stored can name a layer `..:<hex>`.
// Read as a digest, its link and its content were looked for a directory off the layout — files
// distribution never writes, and that, put there, made the image read as held.
func TestALayerNamedLikeAPathIsNotHeld(t *testing.T) {
	const (
		repository = "system/deckhouse"
		traversing = "..:abcd"
	)
	root := store(t)
	config := storetest.Blob(t, root, []byte(`{}`))
	storetest.Layer(t, root, repository, config)
	manifest := storetest.Blob(t, root, imageManifest(config, traversing))
	storetest.Revision(t, root, repository, manifest)

	v2 := filepath.Join(root, "docker", "registry", "v2")
	require.NoError(t, writeFile(filepath.Join(v2, "ab", "abcd", "data"), []byte("layer")))
	require.NoError(t, writeFile(filepath.Join(v2, "repositories", repository, "abcd", "link"), []byte(traversing)))

	held, err := newBlobs(root).heldIn(repository, manifest, 0)
	require.NoError(t, err)
	assert.False(t, held)
}
