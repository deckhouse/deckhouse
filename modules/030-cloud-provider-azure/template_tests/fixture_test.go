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

// azureRenderContext is the input the mcm suite runs on.
func azureRenderContext() map[string]any {
	return map[string]any{
		"Chart": map[string]any{"Name": "node-manager"},
		"Values": map[string]any{
			"global": map[string]any{
				"discovery": map[string]any{"clusterUUID": "aaaa-bbbb"},
			},
			"nodeManager": map[string]any{
				"internal": map[string]any{
					"cloudProvider": map[string]any{
						"type": "azure",
						"azure": map[string]any{
							"location":          "westeurope",
							"resourceGroupName": "kube-rg",
							"vnetName":          "kube-vnet",
							"subnetName":        "kube-subnet",
							"additionalTags":    map[string]any{"env": "prod"},
							"urn":               "Canonical:0001:22_04-lts:latest",
							"diskType":          "Premium_LRS",
							"sshPublicKey":      "ssh-rsa AAAA",
						},
					},
				},
			},
		},
		"nodeGroup": map[string]any{
			"name": "worker",
			"instanceClass": map[string]any{
				"machineSize": "Standard_D4s_v3",
			},
		},
		"zoneName": "1",
	}
}
