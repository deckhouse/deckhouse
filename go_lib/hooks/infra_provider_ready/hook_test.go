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

package infra_provider_ready

import (
	"encoding/json"
	"testing"

	sdkpatchablevalues "github.com/deckhouse/module-sdk/pkg/patchable-values"
	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/kube-client/fake"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	k8sdynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/deckhouse/deckhouse/go_lib/dependency"
)

func TestApplyInfraProviderReady(t *testing.T) {
	cluster := fake.NewFakeCluster(fake.ClusterVersionV135)
	cluster.RegisterCRD("deckhouse.io", "v1alpha1", "InfraProvider", false)

	provider := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "deckhouse.io/v1alpha1",
		"kind":       "InfraProvider",
		"metadata": map[string]any{
			"name":       "test",
			"generation": int64(7),
		},
	}}
	_, err := cluster.Client.Dynamic().Resource(infraProviderReadyGVR).Create(t.Context(), provider, metav1.CreateOptions{})
	require.NoError(t, err)

	var (
		patch        []byte
		fieldManager string
		subresource  string
	)

	cluster.Client.Dynamic().(*k8sdynamicfake.FakeDynamicClient).PrependReactor("patch", "infraproviders", func(action k8stesting.Action) (bool, runtime.Object, error) {
		patchAction := action.(k8stesting.PatchAction)
		options := action.(interface {
			GetPatchOptions() metav1.PatchOptions
		}).GetPatchOptions()
		patch = patchAction.GetPatch()
		fieldManager = options.FieldManager
		subresource = action.GetSubresource()

		return true, &unstructured.Unstructured{}, nil
	})

	values, err := sdkpatchablevalues.NewPatchableValues(map[string]any{
		"global": map[string]any{
			"discovery": map[string]any{"apiVersions": []any{"deckhouse.io/v1alpha1/InfraProvider"}},
		},
	})
	require.NoError(t, err)

	input := &go_hook.HookInput{
		Values: values,
		Snapshots: go_hook.Snapshots{
			infraProviderReadyParameterSnapshotName: {&go_hook.Wrapped{
				Wrapped: infraProviderReadyParametersSnapshot{ResourceVersion: "42"},
			}},
		},
	}
	dc := dependency.NewMockedContainer()
	dc.K8sClient = cluster.Client

	err = applyInfraProviderReady("test")(t.Context(), input, dc)
	require.NoError(t, err)
	require.Equal(t, "infra-provider-test", fieldManager)
	require.Equal(t, "status", subresource)

	var statusPatch struct {
		Status struct {
			ObservedParametersRV string             `json:"observedParametersRV"`
			Conditions           []metav1.Condition `json:"conditions"`
		} `json:"status"`
	}
	require.NoError(t, json.Unmarshal(patch, &statusPatch))
	require.Equal(t, "42", statusPatch.Status.ObservedParametersRV)
	require.Len(t, statusPatch.Status.Conditions, 1)
	require.Equal(t, "Ready", statusPatch.Status.Conditions[0].Type)
	require.Equal(t, metav1.ConditionTrue, statusPatch.Status.Conditions[0].Status)
	require.Equal(t, int64(7), statusPatch.Status.Conditions[0].ObservedGeneration)
}
