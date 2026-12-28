// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package config

import (
	"context"
	"encoding/base64"
	"testing"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	fakediscovery "k8s.io/client-go/discovery/fake"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/client"
)

type staleDiscoveryKubeClient struct {
	client.KubeClient
	stale         []*metav1.APIResourceList
	fresh         []*metav1.APIResourceList
	invalidations int
}

func (c *staleDiscoveryKubeClient) APIResourceList(string) ([]*metav1.APIResourceList, error) {
	if c.invalidations == 0 {
		return c.stale, nil
	}

	return c.fresh, nil
}

func (c *staleDiscoveryKubeClient) InvalidateDiscoveryCache() {
	c.invalidations++
}

func TestExactInstanceClassGVR_InvalidatesStaleDiscoveryAndRetries(t *testing.T) {
	gvr := schema.GroupVersionResource{Group: "infrastructure.example.io", Version: "v1beta1", Resource: "machineflavors"}
	base := client.NewFakeKubernetesClientWithListGVR(map[schema.GroupVersionResource]string{gvr: "ExternalMachineFlavorList"})
	discovery := &staleDiscoveryKubeClient{
		KubeClient: base.KubeClient,
		stale: []*metav1.APIResourceList{{
			GroupVersion: gvr.GroupVersion().String(),
			APIResources: []metav1.APIResource{},
		}},
		fresh: []*metav1.APIResourceList{{
			GroupVersion: gvr.GroupVersion().String(),
			APIResources: []metav1.APIResource{{
				Name: gvr.Resource, Kind: "ExternalMachineFlavor", Verbs: metav1.Verbs{"get", "list"},
			}},
		}},
	}
	kubeCl := &client.KubernetesClient{KubeClient: discovery}
	class := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": gvr.GroupVersion().String(),
		"kind":       "ExternalMachineFlavor",
		"metadata":   map[string]any{"name": "worker"},
	}}
	_, err := kubeCl.Dynamic().Resource(gvr).Create(t.Context(), class, metav1.CreateOptions{})
	require.NoError(t, err)

	provider := testInfraProvider("external")
	provider.Spec.Machines.InstanceClass = v1alpha1.InstanceClassSpec{
		APIVersion: gvr.GroupVersion().String(),
		Kind:       "ExternalMachineFlavor",
	}
	classes, err := fetchInstanceClassesFromCluster(t.Context(), kubeCl, "external", provider)
	require.NoError(t, err)
	require.Contains(t, classes, "worker")
	require.Equal(t, 1, discovery.invalidations)
}

func TestFetchCredentialSecretsFromCluster_ScopedToProviderNamespace(t *testing.T) {
	kubeCl := client.NewFakeKubernetesClient()

	// Seed credential Secrets in two different provider namespaces plus an
	// unrelated namespace with the same Secret type. The fetcher must
	// return only the Secrets from the requested provider's namespace.
	for _, ns := range []string{"d8-cloud-provider-aws", "d8-cloud-provider-dvp", "kube-system"} {
		s := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "cloud-credentials", Namespace: ns},
			Type:       CloudProviderCredentialsSecretType,
			Data:       map[string][]byte{"key": []byte(ns)},
		}
		_, err := kubeCl.CoreV1().Secrets(ns).Create(t.Context(), s, metav1.CreateOptions{})
		require.NoError(t, err)
	}

	got, err := fetchCredentialSecretsFromCluster(context.Background(), kubeCl, "dvp")
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Contains(t, got, "d8-cloud-provider-dvp/cloud-credentials")
	require.NotContains(t, got, "d8-cloud-provider-aws/cloud-credentials")
	require.NotContains(t, got, "kube-system/cloud-credentials")
}

func TestFetchCredentialSecretsFromCluster_EmptyProviderReturnsNil(t *testing.T) {
	kubeCl := client.NewFakeKubernetesClient()
	got, err := fetchCredentialSecretsFromCluster(context.Background(), kubeCl, "")
	require.NoError(t, err)
	require.Nil(t, got)
}

func TestSecretToMap_StringDataForUTF8(t *testing.T) {
	s := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "d8-x"},
		Type:       CloudProviderCredentialsSecretType,
		Data:       map[string][]byte{"token": []byte("hello-world")},
	}

	got := secretToMap(s)
	stringData, ok := got["stringData"].(map[string]string)
	require.True(t, ok)
	require.Equal(t, "hello-world", stringData["token"])
	require.Nil(t, got["data"])
}

func TestSecretToMap_BinaryGoesToDataAsBase64(t *testing.T) {
	raw := []byte{0xff, 0xfe, 0x00, 0x01}
	s := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "d8-x"},
		Type:       CloudProviderCredentialsSecretType,
		Data:       map[string][]byte{"key": raw},
	}

	got := secretToMap(s)
	data, ok := got["data"].(map[string]string)
	require.True(t, ok)
	require.Equal(t, base64.StdEncoding.EncodeToString(raw), data["key"])
	if sd, ok := got["stringData"].(map[string]string); ok {
		require.NotContains(t, sd, "key")
	}
}

func TestCloudProviderVarsDescriptorAcceptsLegacyYandexManifest(t *testing.T) {
	provider := testInfraProvider("yandex")
	vars, err := parseResourcesYAML(`apiVersion: deckhouse.io/v1alpha1
kind: YandexInstanceClass
metadata:
  name: worker
---
apiVersion: deckhouse.io/v1beta1
kind: YandexInstanceClass
metadata:
  name: wrong-version
---
apiVersion: infrastructure.example.io/v1alpha1
kind: YandexInstanceClass
metadata:
  name: wrong-group
`, provider)
	require.NoError(t, err)
	require.Len(t, vars.InstanceClasses, 1)
	require.Equal(t, "deckhouse.io/v1alpha1", vars.InstanceClasses["worker"]["apiVersion"])
}

func TestCloudProviderVarsDescriptorFallsBackToLegacyYandexEndpoint(t *testing.T) {
	stable := schema.GroupVersionResource{Group: "deckhouse.io", Version: "v1", Resource: "yandexinstanceclasses"}
	legacy := schema.GroupVersionResource{Group: "deckhouse.io", Version: "v1alpha1", Resource: "yandexinstanceclasses"}
	kubeCl := client.NewFakeKubernetesClientWithListGVR(map[schema.GroupVersionResource]string{
		stable: "YandexInstanceClassList",
		legacy: "YandexInstanceClassList",
	})

	discovery := kubeCl.Discovery().(*fakediscovery.FakeDiscovery)
	for _, gvr := range []schema.GroupVersionResource{stable, legacy} {
		discovery.Resources = append(discovery.Resources, &metav1.APIResourceList{
			GroupVersion: gvr.GroupVersion().String(),
			APIResources: []metav1.APIResource{{Name: gvr.Resource, Kind: "YandexInstanceClass", Verbs: metav1.Verbs{"list"}}},
		})
	}

	class := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": legacy.GroupVersion().String(),
		"kind":       "YandexInstanceClass",
		"metadata":   map[string]any{"name": "worker"},
	}}
	_, err := kubeCl.Dynamic().Resource(legacy).Create(t.Context(), class, metav1.CreateOptions{})
	require.NoError(t, err)

	dynamic := kubeCl.Dynamic().(*dynamicfake.FakeDynamicClient)
	dynamic.PrependReactor("list", stable.Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.GetResource() == stable {
			return true, nil, apierrors.NewNotFound(stable.GroupResource(), "")
		}

		return false, nil, nil
	})

	classes, err := fetchInstanceClassesFromCluster(t.Context(), kubeCl, "yandex", testInfraProvider("yandex"))
	require.NoError(t, err)
	require.Equal(t, "deckhouse.io/v1alpha1", classes["worker"]["apiVersion"])
}
