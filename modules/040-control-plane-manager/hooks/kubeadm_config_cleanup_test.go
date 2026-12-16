/*
Copyright 2021 Flant JSC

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

/*

User-stories:
1. If ConfigMap kubeadm-config exists in kube-system namespace, hook will delete them.

*/

package hooks

import (
	"testing"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	. "github.com/deckhouse/deckhouse/testing/hooks"
)

func TestFilterKubeadmConfigUID(t *testing.T) {
	for _, tc := range []struct {
		name, uid, version, data string
	}{
		{"initial object", "first", "1", "original"},
		{"updated object", "first", "2", "updated"},
		{"recreated object", "second", "3", "original"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			obj := &unstructured.Unstructured{Object: map[string]any{
				"metadata": map[string]any{
					"namespace":       "kube-system",
					"name":            "kubeadm-config",
					"uid":             tc.uid,
					"resourceVersion": tc.version,
				},
				"data": map[string]any{"ClusterConfiguration": tc.data},
			}}
			result, err := filterKubeadmConfigUID(obj)
			require.NoError(t, err)
			require.Equal(t, tc.uid, result)
		})
	}
}

var _ = Describe("Modules :: control-plane-manager :: hooks :: kubeadm_config_cleanup ::", func() {
	const (
		initValuesString       = `{"controlPlaneManager":{"internal": {}, "apiserver": {"authn": {}, "authz": {}}}}`
		initConfigValuesString = `{"controlPlaneManager":{"apiserver": {"auditPolicyEnabled": false}}}`
		stateA                 = `
apiVersion: v1
kind: ConfigMap
metadata:
  name: kubeadm-config
  namespace: kube-system
data:
  foo: bar
`
	)

	f := HookExecutionConfigInit(initValuesString, initConfigValuesString)

	Context("Empty cluster", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(``))
			f.RunHook()
		})

		It("Must be executed successfully", func() {
			Expect(f).To(ExecuteSuccessfully())
		})

	})

	Context("Cluster started with stateA ConfigMap", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(stateA))
			f.RunHook()
		})

		It("ConfigMap kubeadm-config from namespace kube-system must be removed", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.KubernetesResource("ConfigMap", "kube-system", "kubeadm-config").Exists()).To(BeFalse())
		})
	})

})
