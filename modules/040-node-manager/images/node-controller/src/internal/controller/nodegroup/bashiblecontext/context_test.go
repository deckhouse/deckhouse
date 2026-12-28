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

package bashiblecontext

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/node-controller/internal/cloudprovider"
	providermock "github.com/deckhouse/node-controller/internal/cloudprovider/mock"
)

var mandatoryInputKeys = []string{
	"deckhouse", "podSubnetNodeCIDRPrefix", "clusterDomain", "clusterDNSAddress",
	"clusterUUID", "bootstrapTokens", "apiserverEndpoints", "clusterMasterEndpoints",
	"packagesProxy", "allowedBundles", "nodeGroups",
}

func TestBuild_MandatoryFieldsAlwaysPresent(t *testing.T) {
	// Empty cluster: only the mandatory (unconditional) keys must appear. The process has a
	// service-account CA, as a CI runner pod does, and the service must not read it.
	hostCAFiles := RootCAFiles
	RootCAFiles = []string{filepath.Join("testdata", "ca.crt")}
	t.Cleanup(func() { RootCAFiles = hostCAFiles })
	s := newService(t, endpointSlice([]string{"10.0.0.1"}, "https", 6443))
	input, err := s.Build(context.Background(), Globals{}, nil, testRegistry(t, s))
	require.NoError(t, err)

	for _, k := range mandatoryInputKeys {
		assert.Contains(t, input, k, "mandatory input.yaml key %q must be present", k)
	}

	// Optional blocks gated off when their source is absent.
	assert.NotContains(t, input, "cloudProviders")
	assert.NotContains(t, input, "proxy")
	assert.NotContains(t, input, "apiserverProxyCerts")
	assert.NotContains(t, input, "kubernetesCA")
	assert.NotContains(t, input, "nodeStatusUpdateFrequency")
	assert.NotContains(t, input, "allowedKubeletFeatureGates")

	// Defaults mirror the template.
	deckhouse := input["deckhouse"].(map[string]interface{})
	assert.Equal(t, "unknown", deckhouse["channel"])
	assert.Equal(t, "00000000-0000-0000-0000-000000000000", input["clusterUUID"])
	assert.Equal(t, allowedBundles, input["allowedBundles"])
}

func TestBuild_OptionalBlocksPopulated(t *testing.T) {
	s := newService(t,
		providermock.DefaultRegistration(map[string][]byte{"type": []byte(`"yandex"`)}),
		secret(kubeSystemNS, apiProxyCertSecretName, map[string][]byte{"crt": []byte("C"), "key": []byte("K")}),
		secret(kubeSystemNS, controlPlaneArgsSecretName, map[string][]byte{
			"arguments.json":    []byte(`{"nodeMonitorGracePeriod":40}`),
			"featureGates.json": []byte(`{"kubelet":["X"]}`),
		}),
		secret(cloudInstanceManagerNS, PackagesProxyTokenSecretName, map[string][]byte{"token": []byte("tok")}),
		endpointSlice([]string{"10.0.0.1"}, "https", 6443),
	)

	globals := Globals{
		DeckhouseChannel: "stable",
		DeckhouseVersion: "v1.2.3",
		ClusterUUID:      "uuid-1",
		Proxy:            map[string]interface{}{"httpProxy": "http://p"},
	}
	nodeGroups := []map[string]interface{}{{"name": "worker", "nodeType": "CloudEphemeral"}}
	input, err := s.Build(context.Background(), globals, nodeGroups, testRegistry(t, s))
	require.NoError(t, err)

	assert.Equal(t, []map[string]interface{}{{"type": "yandex"}}, input["cloudProviders"])
	assert.Equal(t, map[string]interface{}{"httpProxy": "http://p"}, input["proxy"])
	assert.Equal(t, map[string]interface{}{"crt": "C", "key": "K"}, input["apiserverProxyCerts"])
	assert.Equal(t, float64(10), input["nodeStatusUpdateFrequency"])
	assert.Equal(t, []string{"X"}, input["allowedKubeletFeatureGates"])
	assert.Equal(t, map[string]interface{}{"token": "tok"}, input["packagesProxy"])
	assert.Equal(t, nodeGroups, input["nodeGroups"])

	deckhouse := input["deckhouse"].(map[string]interface{})
	assert.Equal(t, "stable", deckhouse["channel"])
	assert.Equal(t, "v1.2.3", deckhouse["version"])
	assert.Equal(t, "uuid-1", input["clusterUUID"])
}

func TestMarshal_RoundTrips(t *testing.T) {
	s := newService(t, endpointSlice([]string{"10.0.0.1"}, "https", 6443))
	input, err := s.Build(context.Background(), Globals{ClusterUUID: "u"}, nil, testRegistry(t, s))
	require.NoError(t, err)

	raw, err := Marshal(input)
	require.NoError(t, err)
	assert.NotEmpty(t, raw)
	assert.Contains(t, string(raw), "clusterUUID: u")
}

// An empty cluster DNS address would render "clusterDNS:\n- " into every node's kubelet
// config, so the context must not be published at all until the address is discoverable.
func TestWriteSecret_RefusesWithoutClusterDNS(t *testing.T) {
	s := newService(t,
		configMap(kubeSystemNS, clusterUUIDConfigMapName, map[string]string{clusterUUIDKey: "uuid-1"}),
		endpointSlice([]string{"10.0.0.1"}, "https", 6443),
	)

	err := s.WriteSecret(t.Context(), []map[string]interface{}{{"name": "worker"}}, testRegistry(t, s))
	require.ErrorContains(t, err, "cluster DNS address not discovered")

	got := &corev1.Secret{}
	getErr := s.Client.Get(t.Context(), types.NamespacedName{Namespace: secretNamespace, Name: secretName}, got)
	require.True(t, apierrors.IsNotFound(getErr), "no context Secret must be written")
}

func TestWriteSecret_UpsertsInputYAML(t *testing.T) {
	s := newService(t,
		configMap(kubeSystemNS, clusterUUIDConfigMapName, map[string]string{clusterUUIDKey: "uuid-1"}),
		configMap(versionInfoCMNS, versionInfoCMName, map[string]string{
			"data.json": `{"channel":"stable","version":"v1.2.3","edition":"EE"}`,
		}),
		endpointSlice([]string{"10.0.0.1"}, "https", 6443),
		kubeDNSService("10.222.0.10"),
		clusterConfigurationSecret("cluster.local"),
	)
	nodeGroups := []map[string]interface{}{{"name": "worker", "nodeType": "CloudEphemeral"}}

	require.NoError(t, s.WriteSecret(t.Context(), nodeGroups, testRegistry(t, s)))

	got := &corev1.Secret{}
	require.NoError(t, s.Client.Get(context.Background(),
		types.NamespacedName{Namespace: secretNamespace, Name: secretName}, got))

	assert.Equal(t, "deckhouse", got.Labels["heritage"])
	assert.Equal(t, "node-manager", got.Labels["module"])
	assert.Equal(t, "bashible-apiserver", got.Labels["app"])

	var parsed map[string]interface{}
	require.NoError(t, yaml.Unmarshal(got.Data[secretInputKey], &parsed))
	assert.Equal(t, "uuid-1", parsed["clusterUUID"])
	deckhouse := parsed["deckhouse"].(map[string]interface{})
	assert.Equal(t, "v1.2.3", deckhouse["version"])
	ngs := parsed["nodeGroups"].([]interface{})
	require.Len(t, ngs, 1)

	// Second write (update path) must succeed and overwrite the payload.
	cm := &corev1.ConfigMap{}
	require.NoError(t, s.Client.Get(context.Background(),
		types.NamespacedName{Namespace: kubeSystemNS, Name: clusterUUIDConfigMapName}, cm))
	cm.Data[clusterUUIDKey] = "uuid-2"
	require.NoError(t, s.Client.Update(context.Background(), cm))
	require.NoError(t, s.WriteSecret(context.Background(), nil, testRegistry(t, s)))
	require.NoError(t, s.Client.Get(context.Background(),
		types.NamespacedName{Namespace: secretNamespace, Name: secretName}, got))
	require.NoError(t, yaml.Unmarshal(got.Data[secretInputKey], &parsed))
	assert.Equal(t, "uuid-2", parsed["clusterUUID"])
}

func TestBuild_InfraProviderContextContainsNoSecretParameters(t *testing.T) {
	const marker = "do-not-expose-parameters-yaml"

	registration := cloudprovider.Registration{
		Type: "yandex", FromInfraProvider: true,
		Data: map[string]any{
			"type":            "yandex",
			"parameters.yaml": "password: " + marker,
			"yandex":          map[string]any{"serviceAccountJSON": marker},
		},
	}
	catalog := cloudprovider.NewCatalog([]cloudprovider.Registration{registration}, registration)
	input, err := newService(t, endpointSlice([]string{"10.0.0.1"}, "https", 6443)).Build(t.Context(), Globals{}, []map[string]any{{
		"name": "worker", "cloudProviderType": "yandex",
	}}, catalog)
	require.NoError(t, err)

	raw, err := yaml.Marshal(input)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), marker)

	providers := input["cloudProviders"].([]map[string]any)
	assert.Equal(t, "yandex", providers[0]["type"])
	assert.Equal(t, "yandex", input["cloudProvider"].(map[string]any)["type"])
	assert.Equal(t, "yandex", input["nodeGroups"].([]map[string]any)[0]["cloudProviderType"])
}
