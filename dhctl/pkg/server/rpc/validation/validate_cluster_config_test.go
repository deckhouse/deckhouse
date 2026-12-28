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

package validation

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app/options"
	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
	pb "github.com/deckhouse/deckhouse/dhctl/pkg/server/pb/dhctl"
)

func TestStatelessRPCValidateClusterConfig_ExternalProviderStructuralOnly(t *testing.T) {
	const configTemplate = `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
cloud:
  provider: %s
  prefix: cmdr-test
podSubnetCIDR: 10.111.0.0/16
serviceSubnetCIDR: 10.222.0.0/16
kubernetesVersion: "Automatic"
clusterDomain: "cluster.local"
`

	globalOptions := &options.GlobalOptions{CandiDir: t.TempDir(), ModulesDir: t.TempDir(), DownloadDir: t.TempDir()}
	store := config.NewIsolatedSchemaStore(globalOptions)
	require.NoError(t, store.UploadByPath("../../../../../candi/openapi/cluster_configuration.yaml"))
	service := New(store, globalOptions)

	for _, tc := range []struct {
		name     string
		provider string
		wantErr  bool
	}{
		{name: "valid external provider", provider: "Selectel"},
		{name: "malformed provider", provider: `"123 bad"`, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := service.ValidateClusterConfig(t.Context(), &pb.ValidateClusterConfigRequest{
				Config: fmt.Sprintf(configTemplate, tc.provider),
				Opts:   &pb.ValidateOptions{CommanderMode: true},
			})
			require.NoError(t, err)

			if tc.wantErr {
				require.NotEmpty(t, resp.Err)
				return
			}

			require.Empty(t, resp.Err)
			require.Contains(t, resp.ClusterConfig, "Selectel")
		})
	}
}
