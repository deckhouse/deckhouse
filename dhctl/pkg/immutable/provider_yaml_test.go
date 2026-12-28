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

package immutable

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"

	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
)

func TestPreflightAndImmutable_UseProviderYAMLPaths(t *testing.T) {
	meta := &config.MetaConfig{
		ClusterType:  config.CloudClusterType,
		ProviderName: "external",
		Layout:       "WithNATInstance",
		ProviderClusterConfig: map[string]json.RawMessage{
			"withNATInstance": json.RawMessage(`{"customCIDR":"192.168.10.0/24"}`),
		},
		InfraProvider: &v1alpha1.InfraProvider{Spec: v1alpha1.InfraProviderSpec{Cluster: &v1alpha1.ClusterSpec{
			NodeNetwork: v1alpha1.FieldSpec{Field: "customCIDR", Section: v1alpha1.SectionLayout},
		}}},
	}

	cidrs, err := clusterInternalNetworkCIDRs(meta)
	require.NoError(t, err)
	require.Equal(t, []string{"192.168.10.0/24"}, cidrs)
}
