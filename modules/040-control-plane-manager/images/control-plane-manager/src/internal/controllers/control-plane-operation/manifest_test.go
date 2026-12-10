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

package controlplaneoperation

import (
	"bytes"
	"os"
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/yaml"

	cp "control-plane-manager/api/v1alpha1"
	"control-plane-manager/internal/constants"
)

func TestKubeAPIServerEtcdEndpoints(t *testing.T) {
	const (
		server   = "kube-apiserver"
		nodeIP   = "192.0.2.1"
		local    = "https://" + nodeIP + ":2379"
		loopback = "https://127.0.0.1:2379"
		peer2    = "https://192.0.2.2:2379"
		peer3    = "https://192.0.2.3:2379"
		pair     = loopback + "," + local
		checksum = "original-checksum"
	)
	command := func(endpoints string) []string {
		cmd := []string{server, "--etcd-servers-overrides=/events#" + pair}
		if endpoints != "" {
			cmd = append(cmd, "--etcd-servers="+endpoints)
		}
		return append(cmd, "--secure-port=6443")
	}
	for _, tc := range []struct {
		name, container, ip, input, want string
	}{
		{"single master", server, nodeIP, pair, loopback},
		{"three masters", server, nodeIP, peer2 + "," + pair + "," + peer3, peer2 + "," + loopback + "," + peer3},
		{"missing local endpoint", server, nodeIP, loopback + "," + peer2, loopback + "," + peer2},
		{"missing loopback", server, nodeIP, local + "," + peer2, local + "," + peer2},
		{"loopback alone", server, nodeIP, loopback, loopback},
		{"loopback identity", server, "127.0.0.1", loopback, loopback},
		{"empty identity", server, "", pair, pair},
		{"missing container", "sidecar", nodeIP, pair, pair},
		{"missing flag", server, nodeIP, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var pod corev1.Pod
			pod.Annotations = map[string]string{constants.ConfigChecksumAnnotationKey: checksum}
			pod.Spec.Containers = []corev1.Container{{Name: tc.container, Command: command(tc.input)}}
			input, err := yaml.Marshal(&pod)
			if err != nil {
				t.Fatal(err)
			}
			// A YAML round trip would drop this comment even if all fields matched.
			input = append(input, "# preserve formatting\n"...)
			component := cp.OperationComponentKubeAPIServer
			node := NodeIdentity{AdvertiseIP: tc.ip}
			got, err := applyComponentOverrides(component, input, node)
			if err != nil {
				t.Fatal(err)
			}
			if tc.input == tc.want && !bytes.Equal(input, got) {
				t.Fatal("no-op changed manifest bytes")
			}
			var result corev1.Pod
			if err := yaml.Unmarshal(got, &result); err != nil {
				t.Fatal(err)
			}
			if gotCmd, wantCmd := result.Spec.Containers[0].Command, command(tc.want); !slices.Equal(gotCmd, wantCmd) {
				t.Errorf("command = %q, want %q", gotCmd, wantCmd)
			}
			if gotChecksum := result.Annotations[constants.ConfigChecksumAnnotationKey]; gotChecksum != checksum {
				t.Errorf("config checksum = %q, want %q", gotChecksum, checksum)
			}
			again, err := applyComponentOverrides(component, got, node)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(again, got) {
				t.Fatal("second pass changed manifest bytes")
			}
		})
	}
}

func TestKubeAPIServerRepeatedRender(t *testing.T) {
	const template = `spec:
  containers:
  - name: kube-apiserver
    command:
    - kube-apiserver
    - --etcd-servers=https://127.0.0.1:2379,https://$MY_IP:2379
`
	component := cp.OperationComponentKubeAPIServer
	node := NodeIdentity{AdvertiseIP: "192.0.2.1"}
	t.Setenv("MY_IP", node.AdvertiseIP)
	data := map[string][]byte{component.SecretKey(): []byte(template)}
	dir := t.TempDir()
	for _, wantChanged := range []bool{true, false} {
		result, err := writeStaticPodManifestIfChanged(component, data, checksumAnnotations{ConfigChecksum: "original-checksum"}, dir, node)
		if err != nil {
			t.Fatal(err)
		}
		if result.Changed != wantChanged {
			t.Fatalf("Changed = %t, want %t", result.Changed, wantChanged)
		}
		manifest, err := os.ReadFile(result.Path)
		if err != nil {
			t.Fatal(err)
		}
		var pod corev1.Pod
		if err := yaml.Unmarshal(manifest, &pod); err != nil {
			t.Fatal(err)
		}
		if want := []string{"kube-apiserver", "--etcd-servers=https://127.0.0.1:2379"}; !slices.Equal(pod.Spec.Containers[0].Command, want) {
			t.Fatalf("command = %q, want %q", pod.Spec.Containers[0].Command, want)
		}
	}
}
