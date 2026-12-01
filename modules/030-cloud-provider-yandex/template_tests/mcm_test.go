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

package template_tests

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/machineclass"
	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/providertest/fixture"
	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/providertest/mcm"
)

// yandexMCMSuite is the mcm suite of the module.
func yandexMCMSuite() mcm.Suite {
	return mcm.Suite{
		Module: fixture.Module{Provider: "yandex"},
	}
}

func TestMachineClass(t *testing.T) {
	mcm.Run(t, yandexMCMSuite())
}

func yandexRenderContext() map[string]any {
	return map[string]any{
		"Chart": map[string]any{"Name": "node-manager"},
		"Values": map[string]any{
			"global": map[string]any{
				"discovery": map[string]any{"clusterUUID": "aaaa-bbbb"},
			},
			"nodeManager": map[string]any{
				"internal": map[string]any{
					"cloudProvider": map[string]any{
						"type": "yandex",
						"yandex": map[string]any{
							"region": "ru-central1",
							"instanceClassDefaults": map[string]any{
								"imageID": "img-default",
							},
							"zoneToSubnetIdMap": map[string]any{
								"ru-central1-a": "subnet-a",
							},
							"shouldAssignPublicIPAddress": false,
							"labels":                      map[string]any{"team": "platform"},
							"sshKey":                      "ssh-rsa AAAA",
							"nodeNetworkCIDR":             "10.0.0.0/16",
						},
					},
				},
			},
		},
		"nodeGroup": map[string]any{
			"name": "worker",
			"instanceClass": map[string]any{
				"cores":  float64(4),
				"memory": float64(8192),
			},
		},
		"zoneName": "ru-central1-a",
	}
}
func TestRenderMachineClass_YandexByteParity(t *testing.T) {
	mc := yandexMCMSuite().RenderTemplate(t, yandexRenderContext())

	assert.Equal(t, "YandexMachineClass", mc["kind"])

	spec := mc["spec"].(map[string]any)
	assert.Equal(t, "ru-central1", spec["regionID"])
	assert.Equal(t, "ru-central1-a", spec["zoneID"])
	assert.Equal(t, "standard-v3", spec["platformID"], "platformID default")

	res := spec["resourcesSpec"].(map[string]any)
	assert.EqualValues(t, 4, res["cores"])
	assert.EqualValues(t, 100, res["coreFraction"], "coreFraction default")
	assert.EqualValues(t, 8192*1024*1024, res["memory"], "memory MiB→bytes via mul")

	boot := spec["bootDiskSpec"].(map[string]any)
	assert.EqualValues(t, 50*1024*1024*1024, boot["size"], "disk default 50GiB→bytes")
	assert.Equal(t, "img-default", boot["imageID"], "imageID falls back to cloudProvider default")

	nifs := spec["networkInterfaceSpecs"].([]any)
	nif := nifs[0].(map[string]any)
	assert.Equal(t, "subnet-a", nif["subnetID"], "subnet resolved from zoneToSubnetIdMap")
	assert.Equal(t, false, nif["assignPublicIPAddress"], "falls back to shouldAssignPublicIPAddress")

	labels := spec["labels"].(map[string]any)
	assert.Equal(t, "platform", labels["team"], "cloudProvider labels merged in")

	meta := spec["metadata"].(map[string]any)
	assert.Equal(t, "user:ssh-rsa AAAA", meta["ssh-keys"])
	assert.Equal(t, "10.0.0.0/16", meta["node-network-cidr"])
}

// TestRenderChecksum_YandexHelmEraGoldens pins the exact checksums the helm implementation
// produced. They are literals on purpose: a change in how the blob is marshalled would move both
// sides of a recomputed assertion together and stay green, while these constants cannot move with
// the code.
//
// Important! The checksum names the MCM MachineClass, which is immutable: a changed checksum
// renames it, which rolls the MachineDeployment and recreates every VM in it.
func TestRenderChecksum_YandexHelmEraGoldens(t *testing.T) {
	instanceClass := map[string]any{
		"flavorName":            "m1.large",
		"imageName":             "ubuntu-18-04-cloud-amd64",
		"platformID":            "myplaid",
		"cores":                 float64(42),
		"coreFraction":          float64(50),
		"memory":                float64(42),
		"gpus":                  float64(2),
		"imageID":               "myimageid",
		"preemptible":           true,
		"diskType":              "ssd",
		"diskSizeGB":            float64(42),
		"assignPublicIPAddress": true,
		"mainSubnet":            "mymainsubnet",
		"additionalSubnets":     []any{"aaa", "bbb"},
		"additionalLabels":      map[string]any{"my": "label"},
	}

	cases := []struct {
		name            string
		manualRolloutID string
		want            string
	}{
		{name: "yandex", want: "e8f505559b08cf2de57171d574feae2b258c66d9adf83808fc173e70cb006c47"},
		{
			name:            "yandex with manual rollout ID",
			manualRolloutID: "test",
			want:            "d0de381052e706a0e28a9b2cfde60ed2e29854900549ef253d1283d1673a6625",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := machineclass.RenderChecksum(yandexMCMSuite().ChecksumTemplate(t),
				mcm.BuildChecksumElement(instanceClass, tc.manualRolloutID), nil)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got,
				"checksum drifted from the helm implementation — this renames the machine template and rolls every node")
		})
	}
}

// TestRenderChecksum_YandexDefaultDiskSizeExcluded pins the truthiness gate the MCM checksum has
// always had: an explicit default diskSizeGB=50 hashes exactly like a missing one.
func TestRenderChecksum_YandexDefaultDiskSizeExcluded(t *testing.T) {
	templateContent := yandexMCMSuite().ChecksumTemplate(t)

	blob := mcm.BuildChecksumElement(map[string]any{
		"platformID":   "standard-v3",
		"cores":        float64(4),
		"coreFraction": float64(100),
		"memory":       float64(8589934592),
		"diskType":     "network-ssd",
		"diskSizeGB":   float64(50),
		"imageID":      "img-abc",
	}, "r1")

	got, err := machineclass.RenderChecksum(templateContent, blob, nil)
	require.NoError(t, err)

	want := mcm.ExpectedChecksum(t, map[string]any{
		"platformID":      "standard-v3",
		"cores":           float64(4),
		"coreFraction":    float64(100),
		"memory":          float64(8589934592),
		"diskType":        "network-ssd",
		"imageID":         "img-abc",
		"manualRolloutID": "r1",
	})
	assert.Len(t, got, 64, "sha256sum output is 64 hex chars")
	assert.Equal(t, want, got)
}

// TestChecksumNumbersMustBeFloat64 pins the contract that makes the template safe: the blob decodes
// instanceClass through json.Unmarshal into interface{}, so every number is float64 — the same type
// helm's values carried. The template compares diskSizeGB against a float literal, and Go templates
// refuse to compare int64 with float64. The failure is loud rather than silent, which is what keeps
// a decode change from quietly producing a different checksum and rolling every node.
func TestChecksumNumbersMustBeFloat64(t *testing.T) {
	templateContent := yandexMCMSuite().ChecksumTemplate(t)

	instanceClass := func(disk any) map[string]any {
		return map[string]any{
			"platformID": "standard-v3", "cores": float64(4), "memory": float64(8),
			"diskType": "network-ssd", "imageID": "img", "diskSizeGB": disk,
		}
	}

	atDefault, err := machineclass.RenderChecksum(templateContent, mcm.BuildChecksumElement(instanceClass(float64(50)), ""), nil)
	require.NoError(t, err)
	aboveDefault, err := machineclass.RenderChecksum(templateContent, mcm.BuildChecksumElement(instanceClass(float64(60)), ""), nil)
	require.NoError(t, err)
	assert.NotEqual(t, atDefault, aboveDefault, "the default-size branch must be observable")

	_, err = machineclass.RenderChecksum(templateContent, mcm.BuildChecksumElement(instanceClass(int64(50)), ""), nil)
	require.Error(t, err, "an int64 must fail loudly instead of silently changing the checksum")
	assert.Contains(t, err.Error(), "incompatible types for comparison")
}
