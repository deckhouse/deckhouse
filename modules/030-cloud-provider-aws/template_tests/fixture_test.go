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

// awsChecksumValues and awsRenderContext are the input the mcm suite runs on.
func awsChecksumValues(imdsv2 bool) map[string]any {
	return map[string]any{
		"aws": map[string]any{
			"imdsv2": imdsv2,
		},
	}
}

func awsRenderContext() map[string]any {
	return map[string]any{
		"Chart": map[string]any{"Name": "node-manager"},
		"Values": map[string]any{
			"global": map[string]any{
				"discovery": map[string]any{
					"clusterUUID": "aaaa-bbbb",
				},
			},
			"nodeManager": map[string]any{
				"internal": map[string]any{
					"cloudProvider": map[string]any{
						"type": "aws",
						"aws": map[string]any{
							"region":  "eu-central-1",
							"keyName": "kube-key",
							"instances": map[string]any{
								"ami":                      "ami-default",
								"iamProfileName":           "node-profile",
								"associatePublicIPAddress": true,
								"additionalSecurityGroups": []any{"sg-base"},
							},
							"internal": map[string]any{
								"zoneToSubnetIdMap": map[string]any{
									"eu-central-1a": "subnet-aaa",
								},
							},
							"tags": map[string]any{"env": "prod"},
						},
					},
				},
			},
		},
		"nodeGroup": map[string]any{
			"name": "worker",
			"instanceClass": map[string]any{
				"instanceType":             "m5.large",
				"additionalSecurityGroups": []any{"sg-extra"},
			},
		},
		"zoneName": "eu-central-1a",
	}
}
