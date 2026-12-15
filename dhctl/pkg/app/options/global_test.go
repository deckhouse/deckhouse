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

package options_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app/options"
	"github.com/deckhouse/deckhouse/dhctl/pkg/tests"
)

func TestSetPathsModuleConfigCRDPath(t *testing.T) {
	o := options.GlobalOptions{}
	options.SetPaths("/some/root", &o)

	require.Equal(t, "/some/root/deckhouse/crds/module-config.yaml", o.ModuleConfigCRDPath)
}

func TestDefaultModuleConfigCRDPath(t *testing.T) {
	require.Equal(t, "/deckhouse/crds/module-config.yaml", options.DefaultModuleConfigCRDPath)
}

func TestConvergerSkipsModuleConfigCRDPath(t *testing.T) {
	require.Contains(t, options.ConvergerPodsSpiCheckPaths, options.DefaultModuleConfigCRDPath)
}

const testCandiDigest = "sha256:3333333333333333333333333333333333333333333333333333333333333333"

// The package directory holds no install tree, so candi has to be downloaded, and the paths must
// point at the directory of exactly the candi digest this installer names.
func TestResolveAndApplyPathsRootsAtTheCandiDigest(t *testing.T) {
	tests.StubImagesDigests(t, `{"common": {"candi": "`+testCandiDigest+`"}}`)

	opts := &options.GlobalOptions{DownloadDir: "/tmp/dl"}
	options.ResolveAndApplyPaths(opts)

	require.True(t, opts.EnsureCandiAvailable)
	require.Equal(t, "/tmp/dl/candi@"+testCandiDigest+"/deckhouse", opts.DeckhouseDir)
	require.Equal(t, "/tmp/dl/candi@"+testCandiDigest+"/deckhouse/candi", opts.CandiDir)
}

// Without a candi digest nothing can be unpacked, and the paths stay where they were.
func TestResolveAndApplyPathsWithoutCandiDigest(t *testing.T) {
	tests.StubImagesDigests(t, `{"something": {"app": "sha256:x"}}`)

	opts := &options.GlobalOptions{DownloadDir: "/tmp/dl"}
	options.ResolveAndApplyPaths(opts)

	require.Equal(t, "/tmp/dl/deckhouse", opts.DeckhouseDir)
}
