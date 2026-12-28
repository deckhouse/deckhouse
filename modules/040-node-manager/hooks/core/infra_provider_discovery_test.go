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

package core

import (
	"os"
	"testing"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/crd"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	fakediscovery "k8s.io/client-go/discovery/fake"
	clienttesting "k8s.io/client-go/testing"
	"sigs.k8s.io/yaml"
)

func TestInfraProviderStateZeroIsNotAbsent(t *testing.T) {
	require.NotEqual(t, infraProviderAbsent, infraProviderReadState(0))
}

func TestProviderParametersSecretFilterOmitsCredentials(t *testing.T) {
	secret := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "Secret",
		"metadata": map[string]any{
			"name":      "d8-cloud-provider-yandex-parameters",
			"namespace": "d8-cloud-provider-yandex",
		},
		"data": map[string]any{
			"parameters.yaml": "dGVzdC12YWx1ZQ==",
			"credentials":     "dGVzdC12YWx1ZQ==",
			"capiClusterName": "dGVzdC12YWx1ZQ==",
			"zones.yaml":      "dGVzdC12YWx1ZQ==",
			"mcmParams.yaml":  "dGVzdC12YWx1ZQ==",
		},
	}}

	result, err := applyProviderParametersSecretFilter(secret)
	require.NoError(t, err)

	filtered, ok := result.(providerParametersSecret)
	require.True(t, ok)
	require.Equal(t, "d8-cloud-provider-yandex", filtered.Namespace)
	require.Equal(t, "d8-cloud-provider-yandex-parameters", filtered.Name)
	require.Equal(t, map[string][]byte{
		"capiClusterName": []byte("test-value"),
		"zones.yaml":      []byte("test-value"),
		"mcmParams.yaml":  []byte("test-value"),
	}, filtered.Data)
	require.NotContains(t, filtered.Data, "parameters.yaml")
	require.NotContains(t, filtered.Data, "credentials")
}

func TestResolveInstanceClassResourceUsesDiscoveredPlural(t *testing.T) {
	discovery := &fakediscovery.FakeDiscovery{Fake: &clienttesting.Fake{}}
	discovery.Resources = []*metav1.APIResourceList{{
		GroupVersion: "infrastructure.example.io/v1",
		APIResources: []metav1.APIResource{{Name: "unusualclasses", Kind: "CustomInstanceClass"}},
	}}

	resource, err := resolveInstanceClassResource(discovery, "infrastructure.example.io/v1", "CustomInstanceClass")
	require.NoError(t, err)
	require.Equal(t, "unusualclasses", resource)

	_, err = resolveInstanceClassResource(discovery, "infrastructure.example.io/v1", "MissingInstanceClass")
	require.ErrorContains(t, err, "MissingInstanceClass")
}

func stripDescriptions(v any) any {
	switch val := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, item := range val {
			if k == "description" {
				continue
			}
			out[k] = stripDescriptions(item)
		}
		return out
	case []any:
		out := make([]any, len(val))
		for i, item := range val {
			out[i] = stripDescriptions(item)
		}
		return out
	default:
		return v
	}
}

func TestInfraProviderCRDMatchesLib(t *testing.T) {
	manifestBytes, err := os.ReadFile("../../crds/infraprovider.yaml")
	require.NoError(t, err)

	var manifest, libCRD map[string]any
	require.NoError(t, yaml.Unmarshal(manifestBytes, &manifest))
	require.NoError(t, yaml.Unmarshal(crd.YAML(), &libCRD))

	require.Equal(t, libCRD["apiVersion"], manifest["apiVersion"])
	require.Equal(t, libCRD["kind"], manifest["kind"])
	require.Equal(t, stripDescriptions(libCRD["spec"]), stripDescriptions(manifest["spec"]))
}
