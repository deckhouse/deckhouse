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

// gcpMCMSuite is the mcm suite of the module.
func gcpMCMSuite() mcm.Suite {
	return mcm.Suite{
		Module: fixture.Module{Provider: "gcp"},
	}
}

func TestMachineClass(t *testing.T) {
	mcm.Run(t, gcpMCMSuite())
}

func TestRenderMachineClass_GCPByteParity(t *testing.T) {
	mc := gcpMCMSuite().RenderTemplate(t, gcpRenderContext())

	assert.Equal(t, "GCPMachineClass", mc["kind"])

	spec := mc["spec"].(map[string]any)
	assert.Equal(t, "europe-west1", spec["region"])
	assert.Equal(t, "europe-west1-b", spec["zone"])
	assert.Equal(t, "n1-standard-4", spec["machineType"])

	disks := spec["disks"].([]any)
	boot := disks[0].(map[string]any)
	assert.EqualValues(t, 30, boot["sizeGb"], "sizeGb falls back to cloudProvider default")
	assert.Equal(t, "pd-ssd", boot["type"])
	assert.Equal(t, "img-default", boot["image"])

	sas := spec["serviceAccounts"].([]any)
	sa := sas[0].(map[string]any)
	assert.Equal(t, "sa@project.iam.gserviceaccount.com", sa["email"],
		"client_email extracted via fromJson from serviceAccountJSON")

	nifs := spec["networkInterfaces"].([]any)
	nif := nifs[0].(map[string]any)
	assert.Equal(t, "kube-net", nif["network"])
	assert.Equal(t, "kube-subnet", nif["subnetwork"])
	assert.Equal(t, true, nif["disableExternalIP"])
}
func TestRenderMachineClass_GCPFullObject(t *testing.T) {
	gcpMCMSuite().AssertRenderedMachineClass(t, gcpRenderContext(), `{
		"apiVersion": "machine.sapcloud.io/v1alpha1",
		"kind": "GCPMachineClass",
		"metadata": {
			"labels": { "heritage": "deckhouse", "module": "node-manager" },
			"name": "worker-560dfd0c",
			"namespace": "d8-cloud-instance-manager"
		},
		"spec": {
			"canIpForward": true,
			"disks": [ {
				"autoDelete": true,
				"boot": true,
				"image": "img-default",
				"sizeGb": 30,
				"type": "pd-ssd"
			} ],
			"labels": { "team": "platform" },
			"machineType": "n1-standard-4",
			"metadata": [ { "key": "ssh-keys", "value": "user:ssh-rsa AAAA" } ],
			"networkInterfaces": [ {
				"disableExternalIP": true,
				"network": "kube-net",
				"subnetwork": "kube-subnet"
			} ],
			"region": "europe-west1",
			"scheduling": {
				"automaticRestart": true,
				"onHostMaintenance": "MIGRATE",
				"preemptible": false
			},
			"secretRef": { "name": "worker-560dfd0c", "namespace": "d8-cloud-instance-manager" },
			"serviceAccounts": [ {
				"email": "sa@project.iam.gserviceaccount.com",
				"scopes": [ "https://www.googleapis.com/auth/cloud-platform" ]
			} ],
			"tags": [
				"kubernetes-io-cluster-deckhouse-10413e1053ddd87840224411ac5e71",
				"kubernetes-io-role-deckhouse-worker-europe-west1-b",
				"tag-a"
			],
			"zone": "europe-west1-b"
		}
	}`)
}

// TestRenderChecksum_GCPHelmEraGoldens pins the exact checksums the helm implementation produced.
// They are literals on purpose: a change in how the blob is marshalled would move both sides of a
// recomputed assertion together and stay green, while these constants cannot move with the code.
//
// Important! The checksum names the MCM MachineClass, which is immutable: a changed checksum
// renames it, which rolls the MachineDeployment and recreates every VM in it.
func TestRenderChecksum_GCPHelmEraGoldens(t *testing.T) {
	instanceClass := map[string]any{
		"flavorName":  "m1.large",
		"imageName":   "ubuntu-18-04-cloud-amd64",
		"machineType": "mymachinetype",
		"preemptible": true,
		"diskType":    "superdisk",
		"diskSizeGb":  float64(42),
	}

	cases := []struct {
		name            string
		manualRolloutID string
		want            string
	}{
		{name: "gcp", want: "a9e6ed184c6eab25aa7e47d3d4c7e5647fee9fa5bc2d35eb0232eab45749d3ae"},
		{
			name:            "gcp with manual rollout ID",
			manualRolloutID: "test",
			want:            "48aa95710a1ea40e5dc26d36a8a0b2d461a85e4fc47953e94a84cef64a4060ca",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := machineclass.RenderChecksum(gcpMCMSuite().ChecksumTemplate(t),
				mcm.BuildChecksumElement(instanceClass, tc.manualRolloutID), nil)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got,
				"checksum drifted from the helm implementation — this renames the machine template and rolls every node")
		})
	}
}

// TestRenderChecksum_GCPDefaultDiskSizeExcluded pins the truthiness gate the MCM checksum has always
// had: an explicit default diskSizeGb=50 hashes exactly like a missing one, while diskType stays.
func TestRenderChecksum_GCPDefaultDiskSizeExcluded(t *testing.T) {
	templateContent := gcpMCMSuite().ChecksumTemplate(t)

	blob := mcm.BuildChecksumElement(map[string]any{
		"machineType": "n1-standard-4",
		"image":       "img-1",
		"diskSizeGb":  float64(50),
		"diskType":    "pd-ssd",
		"preemptible": true,
	}, "r2")

	got, err := machineclass.RenderChecksum(templateContent, blob, nil)
	require.NoError(t, err)

	want := mcm.ExpectedChecksum(t, map[string]any{
		"machineType":     "n1-standard-4",
		"image":           "img-1",
		"diskType":        "pd-ssd",
		"preemptible":     true,
		"manualRolloutID": "r2",
	})
	assert.Len(t, got, 64, "sha256sum output is 64 hex chars")
	assert.Equal(t, want, got)
}
