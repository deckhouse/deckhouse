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
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
	"github.com/deckhouse/deckhouse/dhctl/pkg/tests"
)

func TestPrepareBootstrapUsesDefaultClusterMasterEndpoints(t *testing.T) {
	opts := tests.GlobalOptions(t)
	t.Chdir(filepath.Dir(opts.CandiDir))
	metaConfig, err := config.ParseConfigFromData(t.Context(), clusterConfig+initConfig, config.DummyValidatorProvider(), opts)
	require.NoError(t, err)
	mingetPath := filepath.Join(t.TempDir(), "minget")
	require.NoError(t, os.WriteFile(mingetPath, []byte("test-minget"), 0o600))
	t.Setenv("DHCTL_MINGET_PATH", mingetPath)
	metaConfig.Images = map[string]map[string]any{"registrypackages": platformPackages(t)}

	templateController := NewTemplateController("")
	defer templateController.Close()

	err = PrepareBootstrap(t.Context(), templateController, "127.0.0.1", metaConfig, opts)
	require.NoError(t, err)

	renderedBootstrap, err := os.ReadFile(filepath.Join(templateController.TmpDir, "bootstrap", "01-bootstrap-prerequisites.sh"))
	require.NoError(t, err)

	content := string(renderedBootstrap)
	// minget goes in gzipped: the same script is the cloud-init user data of cloud nodes, which EC2 caps.
	encoded := regexp.MustCompile(`echo -n '([^']*)' \| base64 -d \| gzip -dc > "\$path"`).FindStringSubmatch(content)
	require.Len(t, encoded, 2, "bb-minget-install must unpack minget with base64 -d | gzip -dc")
	gzipped, err := base64.StdEncoding.DecodeString(encoded[1])
	require.NoError(t, err)
	zr, err := gzip.NewReader(bytes.NewReader(gzipped))
	require.NoError(t, err)
	unpacked, err := io.ReadAll(zr)
	require.NoError(t, err)
	require.Equal(t, "test-minget", string(unpacked))
	require.NotContains(t, content, `local minget_b64=`)
	require.NotContains(t, content, `export MINGET_B64=`)
	require.Contains(t, content, `PACKAGES_PROXY_BOOTSTRAP_CLUSTER_UUID=""`)
	require.Contains(t, content, fmt.Sprintf(`export PACKAGES_PROXY_BOOTSTRAP_ADDRESSES="127.0.0.1:%d"`, testRPPBootstrapServerPort))
	require.NotContains(t, content, "PACKAGES_PROXY_KUBE_APISERVER_ENDPOINTS")
	require.Contains(t, content, `export PACKAGES_PROXY_ADDRESSES="http://127.0.0.1:5444"`)
}
