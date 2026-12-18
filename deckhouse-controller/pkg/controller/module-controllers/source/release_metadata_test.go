// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package source

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/controller/module-controllers/downloader"
	moduletypes "github.com/deckhouse/deckhouse/deckhouse-controller/pkg/controller/moduleloader/types"
)

func TestReleaseMetadataCache(t *testing.T) {
	const checksum = "sha256:aaa"

	var cache releaseMetadataCache

	_, ok := cache.get("source", "module", checksum)
	require.False(t, ok, "an empty cache must not return metadata")

	definition := &moduletypes.Definition{Name: "module", Weight: 900}
	downloaded := &downloader.ModuleDownloadResult{Checksum: checksum, ModuleVersion: "v1.2.3", ModuleDefinition: definition}
	cache.set("source", "module", downloaded)

	// the scan wipes the checksum of the metadata it has just downloaded when the fetch of releases fails
	downloaded.Checksum = ""

	_, ok = cache.get("source", "module", "sha256:bbb")
	assert.False(t, ok, "metadata of another checksum must not be reused")

	_, ok = cache.get("source", "module", "")
	assert.False(t, ok, "metadata must not be reused without a probed checksum")

	_, ok = cache.get("other-source", "module", checksum)
	assert.False(t, ok, "metadata of another source must not be reused")

	meta, ok := cache.get("source", "module", checksum)
	require.True(t, ok, "changes of the downloaded metadata must not reach the cache")
	assert.Equal(t, "v1.2.3", meta.ModuleVersion)
	assert.Same(t, definition, meta.ModuleDefinition)

	// the fetch of releases replaces the definition with the one of the target version
	meta.Checksum = ""
	meta.ModuleDefinition = &moduletypes.Definition{Name: "module", Weight: 100}

	meta, ok = cache.get("source", "module", checksum)
	require.True(t, ok, "changes of the returned metadata must not reach the cache")
	assert.Same(t, definition, meta.ModuleDefinition)

	cache.forget("source")

	_, ok = cache.get("source", "module", checksum)
	assert.False(t, ok, "metadata of a forgotten source must not be reused")
}
