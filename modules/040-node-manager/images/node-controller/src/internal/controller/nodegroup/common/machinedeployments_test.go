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

package common

import "testing"

// The expected names are literals, not the function's output: they are what the per-call-site
// copies the function replaced produced, and what the existing MachineDeployments, MachineClasses
// and Secrets in clusters are called. A different value renames all of them and rolls every node.
func TestMachineDeploymentName(t *testing.T) {
	const clusterUUID = "11111111-2222-3333-4444-555555555555"

	cases := []struct {
		name                   string
		prefix, ng, uuid, zone string
		wantSuffix, wantMDName string
	}{
		{"with a prefix", "dev", "worker", clusterUUID, "ru-central1-a", "worker-e4df8f92", "dev-worker-e4df8f92"},
		{"without a prefix", "", "worker", clusterUUID, "ru-central1-a", "worker-e4df8f92", "worker-e4df8f92"},
		{"another zone, another name", "dev", "worker", clusterUUID, "ru-central1-b", "worker-0b2c6a63", "dev-worker-0b2c6a63"},
		{"prefix and group with dashes", "prod-k8s", "gpu-a100", "aaaa-bbbb", "eu-central-1a", "gpu-a100-5d62b9b2", "prod-k8s-gpu-a100-5d62b9b2"},
		// The name helm rendered for the machine-class Secret before node-controller took it over
		// (capi/mcm_cloud_test.go helmZoneSecretName).
		{"helm's machine-class Secret", "", "worker", "f49dd1c3-a63a-4565-a06c-625e35587eab", "zonea", "worker-02320933", "worker-02320933"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := MachineDeploymentSuffix(tc.ng, tc.uuid, tc.zone); got != tc.wantSuffix {
				t.Fatalf("MachineDeploymentSuffix(%q, %q, %q) = %q, want %q", tc.ng, tc.uuid, tc.zone, got, tc.wantSuffix)
			}
			if got := MachineDeploymentName(tc.prefix, tc.ng, tc.uuid, tc.zone); got != tc.wantMDName {
				t.Fatalf("MachineDeploymentName(%q, %q, %q, %q) = %q, want %q", tc.prefix, tc.ng, tc.uuid, tc.zone, got, tc.wantMDName)
			}
		})
	}
}
