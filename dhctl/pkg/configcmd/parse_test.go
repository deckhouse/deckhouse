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

package configcmd

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app/options"
	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
	"github.com/deckhouse/deckhouse/dhctl/pkg/config/digests"
	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructureprovider/providerdir"
	"github.com/deckhouse/deckhouse/dhctl/pkg/tests"
)

// A lone dash as --file reads stdin, as kingpin read it: an empty value.
func TestParseFileDashReadsStdin(t *testing.T) {
	commands := map[string]func(*cobra.Command, *options.Options){
		"cluster-configuration": DefineCommandParseClusterConfiguration,
		"cloud-discovery-data":  DefineCommandParseCloudDiscoveryData,
	}
	for name, define := range commands {
		for _, args := range [][]string{{"-f", "-"}, {"--file", "-"}} {
			t.Run(name+" "+strings.Join(args, " "), func(t *testing.T) {
				cmd := &cobra.Command{Use: name, SilenceUsage: true, SilenceErrors: true}
				define(cmd, options.New())

				stdin := strings.NewReader("apiVersion: deckhouse.io/v1\nkind: Unknown\n")
				cmd.SetIn(stdin)
				cmd.SetOut(io.Discard)
				cmd.SetArgs(args)

				// The document is of no known kind: whether that fails is up to the command.
				if err := cmd.Execute(); err != nil {
					require.NotContains(t, err.Error(), "open -")
				}

				require.Zero(t, stdin.Len(), "stdin is read")
			})
		}
	}
}

func TestParseClusterConfigurationStdinLoadsProviderBundle(t *testing.T) {
	const digest = "sha256:0000000000000000000000000000000000000000000000000000000000000001"
	opts := options.New()
	opts.Global.CandiDir = t.TempDir()
	opts.Global.ModulesDir = t.TempDir()
	opts.Global.DownloadDir = t.TempDir()
	candiDir := tests.RequireCandiDir(t)
	schemaStore := config.NewSchemaStore(&opts.Global)
	for _, schema := range []string{"cluster_configuration.yaml", "init_configuration.yaml"} {
		require.NoError(t, schemaStore.UploadByPath(filepath.Join(candiDir, "openapi", schema)))
	}
	require.False(t, config.IsInternalCloudProviderBundle("vcd", &opts.Global))

	digestsFile := filepath.Join(t.TempDir(), "images_digests.json")
	require.NoError(t, os.WriteFile(digestsFile, []byte(`{"cloudProviderVcd":{"terraformManager":"`+digest+`"}}`), 0o600))
	t.Setenv(digests.ImagesDigestsFileEnv, digestsFile)

	bundleDir := providerdir.DigestDir(opts.Global.DownloadDir, "vcd", digest)
	schemaPath := providerdir.SchemaPath(bundleDir)
	require.NoError(t, os.MkdirAll(filepath.Dir(schemaPath), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(bundleDir, "provider.yaml"), []byte(`apiVersion: deckhouse.io/v1alpha1
kind: InfraProvider
metadata:
  name: vcd
spec:
  configuration:
    clusterConfiguration:
      kind: BundledVCDConfiguration
  machines:
    instanceClass:
      kind: VCDInstanceClass
`), 0o600))
	require.NoError(t, os.WriteFile(schemaPath, []byte(`kind: BundledVCDConfiguration
apiVersions:
- apiVersion: deckhouse.io/v1
  openAPISpec:
    type: object
    additionalProperties: true
`), 0o600))

	cmd := &cobra.Command{Use: "cluster-configuration", SilenceUsage: true, SilenceErrors: true}
	DefineCommandParseClusterConfiguration(cmd, opts)
	cmd.SetArgs([]string{"--file", "-", "--output", "json"})
	cmd.SetIn(strings.NewReader(`apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
cloud:
  provider: VCD
  prefix: test
kubernetesVersion: "1.33"
podSubnetCIDR: 10.222.0.0/16
serviceSubnetCIDR: 10.111.0.0/16
clusterDomain: cluster.local
---
apiVersion: deckhouse.io/v1
kind: BundledVCDConfiguration
layout: Standard
masterNodeGroup: {}
provider: {}
`))

	var output bytes.Buffer
	cmd.SetOut(&output)
	require.NoError(t, cmd.ExecuteContext(t.Context()))
	require.Contains(t, output.String(), "BundledVCDConfiguration")
	require.True(t, schemaStore.ProviderSchemasLoaded("vcd", digest))
}
