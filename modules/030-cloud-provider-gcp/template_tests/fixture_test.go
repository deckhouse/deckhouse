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

// gcpRenderContext is the input the mcm suite runs on.
func gcpRenderContext() map[string]any {
	return map[string]any{
		"Chart": map[string]any{"Name": "node-manager"},
		"Values": map[string]any{
			"global": map[string]any{
				"discovery": map[string]any{"clusterUUID": "aaaa-bbbb"},
			},
			"nodeManager": map[string]any{
				"internal": map[string]any{
					"cloudProvider": map[string]any{
						"type": "gcp",
						"gcp": map[string]any{
							"region":             "europe-west1",
							"diskSizeGb":         float64(30),
							"diskType":           "pd-ssd",
							"image":              "img-default",
							"serviceAccountJSON": `{"client_email":"sa@project.iam.gserviceaccount.com"}`,
							"networkName":        "kube-net",
							"subnetworkName":     "kube-subnet",
							"disableExternalIP":  true,
							"labels":             map[string]any{"team": "platform"},
							"sshKey":             "ssh-rsa AAAA",
							"networkTags":        []any{"tag-a"},
						},
					},
				},
			},
		},
		"nodeGroup": map[string]any{
			"name": "worker",
			"instanceClass": map[string]any{
				"machineType": "n1-standard-4",
			},
		},
		"zoneName": "europe-west1-b",
	}
}
