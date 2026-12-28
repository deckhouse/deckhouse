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

package core

import (
	"errors"
	"testing"

	patchablevalues "github.com/deckhouse/module-sdk/pkg/patchable-values"
	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	kubeclient "github.com/flant/kube-client/client"
	"github.com/flant/shell-operator/pkg/kube/object_patch"
	"github.com/stretchr/testify/require"
	certificatesv1 "k8s.io/api/certificates/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"

	"github.com/deckhouse/deckhouse/go_lib/dependency"
	"github.com/deckhouse/deckhouse/pkg/log"
)

type kubeconfigPatchCollector struct {
	*object_patch.PatchCollector
	createOrUpdateCalled bool
}

func (c *kubeconfigPatchCollector) CreateOrUpdate(object any) {
	c.createOrUpdateCalled = true
	c.PatchCollector.CreateOrUpdate(object)
}

func TestGenerateCAPIKubeconfigWithExistingNamespace(t *testing.T) {
	tests := []struct {
		name       string
		internal   map[string]any
		wantSecret string
	}{
		{
			name: "CAPI",
			internal: map[string]any{
				"capiControllerManagerEnabled": true,
				"cloudProvider":                map[string]any{"capiClusterName": "cloud"},
			},
			wantSecret: "cloud-kubeconfig",
		},
		{
			name:       "CAPS",
			internal:   map[string]any{"capsControllerManagerEnabled": true},
			wantSecret: "static-kubeconfig",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := fake.NewSimpleClientset(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: clusterAPINamespace}})

			client.PrependReactor("create", "namespaces", func(k8stesting.Action) (bool, runtime.Object, error) {
				return true, nil, errors.New("admission webhook denied Namespace creation")
			})

			client.PrependReactor("update", "certificatesigningrequests", func(action k8stesting.Action) (bool, runtime.Object, error) {
				csr := action.(k8stesting.UpdateAction).GetObject().(*certificatesv1.CertificateSigningRequest)
				csr.Status.Certificate = []byte("test certificate")

				return false, nil, nil
			})

			dc := &dependency.MockedContainer{K8sClient: &kubeclient.Client{Interface: client}}

			values, err := patchablevalues.NewPatchableValues(map[string]any{
				"nodeManager": map[string]any{"internal": tt.internal},
			})
			if err != nil {
				t.Fatal(err)
			}

			patches := &kubeconfigPatchCollector{PatchCollector: object_patch.NewPatchCollector()}
			input := &go_hook.HookInput{Values: values, Logger: log.NewNop(), PatchCollector: patches}

			if err := handleCreateCAPIStaticKubeconfig(t.Context(), input, dc); err != nil {
				t.Fatal(err)
			}

			for _, action := range client.Actions() {
				if action.Matches("create", "namespaces") || action.Matches("create", "serviceaccounts") {
					t.Errorf("unexpected creation of %s", action.GetResource().Resource)
				}
			}

			if !patches.createOrUpdateCalled {
				t.Fatal("expected CreateOrUpdate")
			}

			ops := patches.Operations()
			if len(ops) != 1 {
				t.Fatalf("got %d operations, want 1", len(ops))
			}

			want := "Create object v1/Secret/d8-cloud-instance-manager/" + tt.wantSecret
			if got := ops[0].Description(); got != want {
				t.Errorf("got %q, want %q", got, want)
			}
		})
	}
}

func TestCAPIKubeconfigRequestsForInfraProvider(t *testing.T) {
	values, err := patchablevalues.NewPatchableValues(map[string]any{
		"nodeManager": map[string]any{"internal": map[string]any{
			"capiControllerManagerEnabled": true,
			"capsControllerManagerEnabled": true,
			"cloudProvider":                map[string]any{"capiClusterName": "provider-cluster"},
		}},
	})
	require.NoError(t, err)

	provider := &v1alpha1.InfraProvider{
		ObjectMeta: metav1.ObjectMeta{Name: "yandex", Generation: 1},
		Status: v1alpha1.InfraProviderStatus{Conditions: []metav1.Condition{{
			Type: v1alpha1.ConditionAccepted, Status: metav1.ConditionTrue, ObservedGeneration: 1,
		}}},
	}

	requests := capiKubeconfigRequests(&go_hook.HookInput{Values: values}, provider)
	require.Equal(t, []string{
		"provider-cluster",
		clusterAPIStaticClusterName,
	}, requests)

	provider.Status.Conditions[0].ObservedGeneration = 0
	require.Equal(t, []string{
		clusterAPIStaticClusterName,
	}, capiKubeconfigRequests(&go_hook.HookInput{Values: values}, provider))
}
