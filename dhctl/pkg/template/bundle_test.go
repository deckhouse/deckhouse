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

package template

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app/options"
)

func TestPrepareBashibleBundleProviderSteps(t *testing.T) {
	tests := []struct {
		name              string
		nestedBundle      bool
		useProviderBundle bool
		wantMarker        string
	}{
		{name: "flat provider bundle takes precedence over candi", useProviderBundle: true, wantMarker: "bundle"},
		{name: "nested candi provider bundle", nestedBundle: true, useProviderBundle: true, wantMarker: "bundle"},
		{name: "empty provider bundle falls back to candi", wantMarker: "candi"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			candiDir := t.TempDir()
			localBashibleDir := filepath.Join(candiDir, "cloud-providers", "testcloud", "bashible")
			localNetworksPath := filepath.Join(localBashibleDir, "bootstrap-networks.sh.tpl")
			writeTemplateTestFile(t, localNetworksPath, "candi-networks")

			localStepsDir := filepath.Join(localBashibleDir, "common-steps")
			writeTemplateTestFile(t, filepath.Join(localStepsDir, "all", "provider-all.sh.tpl"), "candi-all")
			writeTemplateTestFile(t, filepath.Join(localStepsDir, "cluster-bootstrap", "provider-cluster-bootstrap.sh.tpl"), "candi-cluster-bootstrap")
			writeTemplateTestFile(t, filepath.Join(candiDir, "bashible", "common-steps", "all", "deckhouse.sh.tpl"), "deckhouse-all")
			writeTemplateTestFile(t, filepath.Join(candiDir, "bashible", "common-steps", "cluster-bootstrap", "networks.sh.tpl"),
				`{{ $path := .nodeGroup.cloudProviderBootstrapNetworksPath | default .localNetworksPath }}{{ tpl (.Files.Get $path) . }}`)

			providerBundleDir := ""
			if tt.useProviderBundle {
				providerBundleDir = t.TempDir()

				bundleCandiDir := providerBundleDir
				if tt.nestedBundle {
					bundleCandiDir = filepath.Join(providerBundleDir, "candi")
				}

				writeTemplateTestFile(t, filepath.Join(bundleCandiDir, "provider.yaml"), "name: testcloud\n")
				bundleBashibleDir := filepath.Join(bundleCandiDir, "bashible")
				writeTemplateTestFile(t, filepath.Join(bundleBashibleDir, "bootstrap-networks.sh.tpl"), "bundle-networks")

				bundleStepsDir := filepath.Join(bundleBashibleDir, "common-steps")
				writeTemplateTestFile(t, filepath.Join(bundleStepsDir, "all", "provider-all.sh.tpl"), "bundle-all")
				writeTemplateTestFile(t, filepath.Join(bundleStepsDir, "cluster-bootstrap", "provider-cluster-bootstrap.sh.tpl"), "bundle-cluster-bootstrap")
			}

			templateController := NewTemplateController(t.TempDir())
			t.Cleanup(templateController.Close)

			err := PrepareBashibleBundle(
				t.Context(),
				templateController,
				map[string]any{"nodeGroup": map[string]any{}, "localNetworksPath": localNetworksPath},
				"testcloud",
				providerBundleDir,
				"",
				&options.GlobalOptions{CandiDir: candiDir},
			)
			require.NoError(t, err)

			bundleStepsDir := filepath.Join(templateController.TmpDir, "var", "lib", "bashible", "bundle_steps")
			providerAll, err := os.ReadFile(filepath.Join(bundleStepsDir, "provider-all.sh"))
			require.NoError(t, err)
			require.Equal(t, tt.wantMarker+"-all", string(providerAll))

			providerClusterBootstrap, err := os.ReadFile(filepath.Join(bundleStepsDir, "provider-cluster-bootstrap.sh"))
			require.NoError(t, err)
			require.Equal(t, tt.wantMarker+"-cluster-bootstrap", string(providerClusterBootstrap))

			deckhouseAll, err := os.ReadFile(filepath.Join(bundleStepsDir, "deckhouse.sh"))
			require.NoError(t, err)
			require.Equal(t, "deckhouse-all", string(deckhouseAll))

			networks, err := os.ReadFile(filepath.Join(bundleStepsDir, "networks.sh"))
			require.NoError(t, err)
			require.Equal(t, tt.wantMarker+"-networks", string(networks))
		})
	}
}

func TestResolveProviderBashibleDirWithoutProvider(t *testing.T) {
	require.Empty(t, resolveProviderBashibleDir(t.TempDir(), "", ""))
}

func writeTemplateTestFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}
