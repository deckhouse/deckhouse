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

package operations

import (
	"testing"

	"github.com/stretchr/testify/require"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"

	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
)

func TestNodeCreationPolicy_SequentialAndEnvOverride(t *testing.T) {
	t.Setenv("DHCTL_PARALLEL_CLOUD_PERMANENT_NODES_BOOTSTRAP", "")

	cfg := &config.MetaConfig{InfraProvider: &v1alpha1.InfraProvider{Spec: v1alpha1.InfraProviderSpec{
		Cluster: &v1alpha1.ClusterSpec{NodeCreationPolicy: v1alpha1.NodeCreationPolicySequential},
	}}}
	require.True(t, IsSequentialNodesBootstrap(cfg), "provider.yaml Sequential applies to additional Terraform nodes")

	cfg.InfraProvider.Spec.Cluster.NodeCreationPolicy = v1alpha1.NodeCreationPolicyParallel
	require.False(t, IsSequentialNodesBootstrap(cfg))

	cfg.ProviderName = "vcd"
	require.False(t, IsSequentialNodesBootstrap(cfg), "an explicit Parallel policy overrides the VCD compatibility fallback")

	t.Setenv("DHCTL_PARALLEL_CLOUD_PERMANENT_NODES_BOOTSTRAP", "false")
	require.True(t, IsSequentialNodesBootstrap(cfg), "the environment override keeps priority over provider.yaml")

	t.Setenv("DHCTL_PARALLEL_CLOUD_PERMANENT_NODES_BOOTSTRAP", "")

	cfg.InfraProvider.Spec.Cluster.NodeCreationPolicy = ""
	require.False(t, IsSequentialNodesBootstrap(cfg), "a descriptor without a policy disables the VCD compatibility fallback")

	cfg.InfraProvider.Spec.Cluster = nil
	require.False(t, IsSequentialNodesBootstrap(cfg), "a descriptor without cluster settings disables the VCD compatibility fallback")

	cfg.InfraProvider = nil
	require.True(t, IsSequentialNodesBootstrap(cfg), "VCD remains sequential without a descriptor")
}
