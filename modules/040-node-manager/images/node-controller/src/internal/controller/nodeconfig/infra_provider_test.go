// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package nodeconfig

import (
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/event"

	infrav1alpha1 "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
)

func TestInfraProviderWatchPassesOnlySpecChanges(t *testing.T) {
	oldProvider := &infrav1alpha1.InfraProvider{ObjectMeta: metav1.ObjectMeta{Name: "yandex", Generation: 1, ResourceVersion: "1"}}
	newProvider := oldProvider.DeepCopy()
	newProvider.ResourceVersion = "2"
	newProvider.Status.ObservedGeneration = 1
	require.False(t, infraProviderChanged(event.UpdateEvent{ObjectOld: oldProvider, ObjectNew: newProvider}))

	newProvider.Status.ObservedParametersRV = "parameters-rv-2"
	require.True(t, infraProviderChanged(event.UpdateEvent{ObjectOld: oldProvider, ObjectNew: newProvider}), "parameters RV requeues on configSource changes")
	newProvider.Status.ObservedParametersRV = ""
	newProvider.Status.ObservedDependenciesDigest = "digest-2"
	require.True(t, infraProviderChanged(event.UpdateEvent{ObjectOld: oldProvider, ObjectNew: newProvider}))
	newProvider.Status.ObservedDependenciesDigest = ""

	newProvider.Generation = 2
	newProvider.Spec.Cluster = &infrav1alpha1.ClusterSpec{NodeNetwork: infrav1alpha1.FieldSpec{Field: "nodeNetworkCIDR"}}
	require.True(t, infraProviderChanged(event.UpdateEvent{ObjectOld: oldProvider, ObjectNew: newProvider}))
}

func TestProviderModuleConfigWatchPassesOnlyProviderSpecChanges(t *testing.T) {
	moduleConfig := func(name string, generation int64, resourceVersion string) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "deckhouse.io/v1alpha1", "kind": "ModuleConfig",
			"metadata": map[string]any{"name": name, "generation": generation, "resourceVersion": resourceVersion},
		}}
	}

	require.False(t, providerModuleConfigChanged(event.UpdateEvent{
		ObjectOld: moduleConfig("node-manager", 1, "1"), ObjectNew: moduleConfig("node-manager", 2, "2"),
	}))
	require.False(t, providerModuleConfigChanged(event.UpdateEvent{
		ObjectOld: moduleConfig("cloud-provider-yandex", 1, "1"), ObjectNew: moduleConfig("cloud-provider-yandex", 1, "2"),
	}))
	require.True(t, providerModuleConfigChanged(event.UpdateEvent{
		ObjectOld: moduleConfig("cloud-provider-yandex", 1, "1"), ObjectNew: moduleConfig("cloud-provider-yandex", 2, "2"),
	}))
}
