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

// azureMCMSuite is the mcm suite of the module.
func azureMCMSuite() mcm.Suite {
	return mcm.Suite{
		Module: fixture.Module{Provider: "azure"},
	}
}

func TestMachineClass(t *testing.T) {
	mcm.Run(t, azureMCMSuite())
}

func TestRenderMachineClass_AzureByteParity(t *testing.T) {
	mc := azureMCMSuite().RenderTemplate(t, azureRenderContext())

	assert.Equal(t, "AzureMachineClass", mc["kind"])

	spec := mc["spec"].(map[string]any)
	assert.Equal(t, "westeurope", spec["location"])
	assert.Equal(t, "kube-rg", spec["resourceGroup"])

	subnet := spec["subnetInfo"].(map[string]any)
	assert.Equal(t, "kube-vnet", subnet["vnetName"])
	assert.Equal(t, "kube-subnet", subnet["subnetName"])

	tags := spec["tags"].(map[string]any)
	assert.Equal(t, "prod", tags["env"], "additionalTags merged via mergeOverwrite")
	assert.Equal(t, "1", tags["kubernetes.io-cluster-aaaa-bbbb"])

	props := spec["properties"].(map[string]any)
	assert.Equal(t, "Standard_D4s_v3", props["hardwareProfile"].(map[string]any)["vmSize"])

	storage := props["storageProfile"].(map[string]any)
	assert.Equal(t, "Canonical:0001:22_04-lts:latest",
		storage["imageReference"].(map[string]any)["urn"], "urn falls back to cloudProvider")
	osDisk := storage["osDisk"].(map[string]any)
	assert.Equal(t, "Premium_LRS", osDisk["managedDisk"].(map[string]any)["storageAccountType"])
	assert.EqualValues(t, 50, osDisk["diskSizeGB"], "diskSizeGb default 50")

	net := props["networkProfile"].(map[string]any)
	assert.Equal(t, true, net["acceleratedNetworking"], "dig default true when unset")
	// zone is rendered unquoted ({{ .zoneName }}), so YAML parses "1" as a number
	assert.EqualValues(t, 1, props["zone"])
}
func TestRenderMachineClass_AzureFullObject(t *testing.T) {
	azureMCMSuite().AssertRenderedMachineClass(t, azureRenderContext(), `{
		"apiVersion": "machine.sapcloud.io/v1alpha1",
		"kind": "AzureMachineClass",
		"metadata": {
			"labels": { "heritage": "deckhouse", "module": "node-manager" },
			"name": "worker-83a30ed3",
			"namespace": "d8-cloud-instance-manager"
		},
		"spec": {
			"location": "westeurope",
			"properties": {
				"hardwareProfile": { "vmSize": "Standard_D4s_v3" },
				"networkProfile": { "acceleratedNetworking": true },
				"osProfile": {
					"adminUsername": "azureuser",
					"linuxConfiguration": {
						"disablePasswordAuthentication": true,
						"ssh": {
							"publicKeys": {
								"keyData": "ssh-rsa AAAA",
								"path": "/home/azureuser/.ssh/authorized_keys"
							}
						}
					}
				},
				"storageProfile": {
					"imageReference": { "urn": "Canonical:0001:22_04-lts:latest" },
					"osDisk": {
						"caching": "ReadWrite",
						"createOption": "FromImage",
						"diskSizeGB": 50,
						"managedDisk": { "storageAccountType": "Premium_LRS" }
					}
				},
				"zone": 1
			},
			"resourceGroup": "kube-rg",
			"secretRef": { "name": "worker-83a30ed3", "namespace": "d8-cloud-instance-manager" },
			"subnetInfo": { "subnetName": "kube-subnet", "vnetName": "kube-vnet" },
			"tags": {
				"env": "prod",
				"kubernetes.io-cluster-aaaa-bbbb": "1",
				"kubernetes.io-role-worker-1": "1"
			}
		}
	}`)
}

// TestRenderChecksum_AzureHelmEraGoldens pins the exact checksum the helm implementation produced.
// It is a literal on purpose: a change in how the blob is marshalled would move both sides of a
// recomputed assertion together and stay green, while this constant cannot move with the code.
//
// Important! The checksum names the MCM MachineClass, which is immutable: a changed checksum
// renames it, which rolls the MachineDeployment and recreates every VM in it.
func TestRenderChecksum_AzureHelmEraGoldens(t *testing.T) {
	got, err := machineclass.RenderChecksum(azureMCMSuite().ChecksumTemplate(t),
		mcm.BuildChecksumElement(map[string]any{
			"flavorName":  "m1.large",
			"imageName":   "ubuntu-18-04-cloud-amd64",
			"machineType": "mymachinetype",
			"preemptible": true,
			"diskType":    "superdisk",
			"diskSizeGb":  float64(42),
		}, ""), nil)
	require.NoError(t, err)

	assert.Equal(t, "22501f2cc926a805859128046cf1b739f224eda731be0a7f93e0715c0b5ff1d3", got,
		"checksum drifted from the helm implementation — this renames the machine template and rolls every node")
}

// TestRenderChecksum_AzureDiskSizeSourcedFromDiskSize pins the quirk the MCM checksum has always
// had: the non-default branch of diskSizeGb hashes .diskSize, not .diskSizeGb, and
// acceleratedNetworking=false is kept while the default true is dropped.
func TestRenderChecksum_AzureDiskSizeSourcedFromDiskSize(t *testing.T) {
	templateContent := azureMCMSuite().ChecksumTemplate(t)

	blob := mcm.BuildChecksumElement(map[string]any{
		"machineSize":           "Standard_D4",
		"urn":                   "urn-1",
		"diskSizeGb":            float64(100),
		"diskSize":              float64(99),
		"diskType":              "Premium_LRS",
		"acceleratedNetworking": false,
	}, "r3")

	got, err := machineclass.RenderChecksum(templateContent, blob, nil)
	require.NoError(t, err)

	want := mcm.ExpectedChecksum(t, map[string]any{
		"machineSize":           "Standard_D4",
		"urn":                   "urn-1",
		"diskSizeGb":            float64(99),
		"diskType":              "Premium_LRS",
		"acceleratedNetworking": false,
		"manualRolloutID":       "r3",
	})
	assert.Len(t, got, 64, "sha256sum output is 64 hex chars")
	assert.Equal(t, want, got)
}
