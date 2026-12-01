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

package cloudprovider

import (
	"maps"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/go_lib/machinetemplate"
)

func machineTemplateTestData() RenderData {
	return RenderData{
		Provider: map[string]any{"region": "region-one"},
		Cluster: machinetemplate.ClusterFacts{
			Name: "openstack", Namespace: capiNamespace, UUID: "uuid", PodSubnet: "10.111.0.0/16",
		},
		Prefix:        "prod",
		ControlPlane:  []ControlPlaneEndpoint{{Host: "192.0.2.10", Port: 6443}},
		InstanceClass: map[string]any{"flavor": "m1.large"},
		Zone:          "zone-a",
		NodeGroupName: "worker",
	}
}

func TestMachineTemplateContextExposesOnlyContractRoots(t *testing.T) {
	context, err := (&MachineTemplate{}).renderContext(machineTemplateTestData()).ToMap()
	require.NoError(t, err)
	assert.Equal(t, []string{"cluster", "instanceClass", "nodeGroup", "provider", "zone"}, sortedKeys(context))
}

func sortedKeys(values map[string]any) []string {
	keys := slices.Collect(maps.Keys(values))
	slices.Sort(keys)
	return keys
}
