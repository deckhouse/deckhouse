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

package derived_status

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/deckhouse/go_lib/k8sversions"
	v1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
)

func bashibleNodeGroupChecksum(t *testing.T, nodeGroupValues map[string]interface{}) string {
	t.Helper()

	// JSON round-trip deep-copy so stripping does not mutate the caller's nodeGroupValues.
	raw, err := json.Marshal(nodeGroupValues)
	require.NoError(t, err)
	var cpy map[string]interface{}
	require.NoError(t, json.Unmarshal(raw, &cpy))

	if ci, ok := cpy["cloudInstances"].(map[string]interface{}); ok {
		delete(ci, "maxPerZone")
		delete(ci, "maxSurgePerZone")
		delete(ci, "maxUnavailablePerZone")
		delete(ci, "minPerZone")
		delete(ci, "zones")
	}

	y, err := yaml.Marshal(cpy)
	require.NoError(t, err)
	sum := sha256.Sum256(y)
	return hex.EncodeToString(sum[:])
}

func buildCloudResolvedMap(t *testing.T, kubernetesVersion string, minPerZone, maxPerZone float64, zones []string) map[string]interface{} {
	t.Helper()
	return resolvedMap(ResolveInput{
		Name:     "worker",
		NodeType: v1.NodeTypeCloudEphemeral,
		Spec: specFrom(map[string]interface{}{
			"nodeType": "CloudEphemeral",
			"cloudInstances": map[string]interface{}{
				"classReference": map[string]interface{}{"kind": "D8TestInstanceClass", "name": "worker"},
				"minPerZone":     minPerZone,
				"maxPerZone":     maxPerZone,
			},
			"kubelet": kubeletDefaults(),
		}),
		CloudProcessed: true,
	}, Result{
		Engine:            "None",
		KubernetesVersion: kubernetesVersion,
		CRIType:           "Containerd",
		Zones:             zones,
		InstanceClass:     nil,
		SerializedLabels:  "node-role.kubernetes.io/worker=,node.deckhouse.io/group=worker,node.deckhouse.io/type=CloudEphemeral",
		SerializedTaints:  "",
		UpdateEpoch:       "1",
	})
}

func TestBashibleChecksum_UpscaleInvariance(t *testing.T) {
	minor := k8sversions.Default().MajorMinor
	small := buildCloudResolvedMap(t, minor, 1, 3, []string{"a", "b"})
	large := buildCloudResolvedMap(t, minor, 5, 10, []string{"a", "b", "c"})

	assert.Equal(t,
		bashibleNodeGroupChecksum(t, small),
		bashibleNodeGroupChecksum(t, large),
		"scaling counters and zones are stripped before hashing, so they must not change the checksum",
	)
}

func TestBashibleChecksum_MeaningfulFieldChanges(t *testing.T) {
	versions := k8sversions.All()
	require.GreaterOrEqual(t, len(versions), 2)
	before := buildCloudResolvedMap(t, versions[0].MajorMinor, 1, 3, []string{"a", "b"})
	after := buildCloudResolvedMap(t, versions[1].MajorMinor, 1, 3, []string{"a", "b"})

	assert.NotEqual(t,
		bashibleNodeGroupChecksum(t, before),
		bashibleNodeGroupChecksum(t, after),
		"a non-stripped field (kubernetesVersion) must change the checksum",
	)
}

func TestBashibleChecksum_GoldenParity(t *testing.T) {
	nodeGroupValues := resolvedMap(ResolveInput{
		Name:     "proper1",
		NodeType: v1.NodeTypeCloudEphemeral,
		Spec: specFrom(map[string]interface{}{
			"nodeType": "CloudEphemeral",
			"cloudInstances": map[string]interface{}{
				"classReference": map[string]interface{}{"kind": "D8TestInstanceClass", "name": "proper1"},
			},
			"kubelet": kubeletDefaults(),
		}),
		CloudProcessed: true,
	}, Result{
		Engine:            "None",
		KubernetesVersion: "1.33",
		CRIType:           "Containerd",
		Zones:             []string{"a", "b", "c"},
		InstanceClass:     nil,
		SerializedLabels:  "node-role.kubernetes.io/proper1=,node.deckhouse.io/group=proper1,node.deckhouse.io/type=CloudEphemeral",
		SerializedTaints:  "",
		UpdateEpoch:       "222",
	})

	const goldenJSON = `{
		"nodeType": "CloudEphemeral",
		"cloudInstances": {
			"classReference": { "kind": "D8TestInstanceClass", "name": "proper1" },
			"zones": ["a", "b", "c"]
		},
		"instanceClass": null,
		"kubelet": {
			"containerLogMaxSize": "50Mi",
			"containerLogMaxFiles": 4,
			"resourceReservation": { "mode": "Auto" },
			"topologyManager": {}
		},
		"serializedLabels": "node-role.kubernetes.io/proper1=,node.deckhouse.io/group=proper1,node.deckhouse.io/type=CloudEphemeral",
		"serializedTaints": "",
		"manualRolloutID": "",
		"kubernetesVersion": "1.33",
		"cri": { "type": "Containerd" },
		"engine": "None",
		"name": "proper1",
		"updateEpoch": "222"
	}`
	var golden map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(goldenJSON), &golden))

	assert.Equal(t,
		bashibleNodeGroupChecksum(t, golden),
		bashibleNodeGroupChecksum(t, nodeGroupValues),
		"the resolved NodeGroup must reproduce the get_crds element's bashible checksum",
	)
}
