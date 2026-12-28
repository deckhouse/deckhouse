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

package bootstrapsecrets

import (
	"path/filepath"
	"testing"

	infrav1alpha1 "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	deckhousev1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	"github.com/deckhouse/node-controller/internal/bootstrap"
	"github.com/deckhouse/node-controller/internal/cloudprovider"
	nodecommon "github.com/deckhouse/node-controller/internal/common"
	"github.com/deckhouse/node-controller/internal/controller/nodegroup/bashiblecontext"
	ngcommon "github.com/deckhouse/node-controller/internal/controller/nodegroup/common"
	"github.com/deckhouse/node-controller/internal/controller/nodegroup/derived_status"
)

// ReadKubernetesCA returns "" on any failed read, and an empty CA renders a
// valid-looking Secret whose node cannot verify the apiserver. The same class of
// silent failure as the cluster UUID, and gated next to it.
func TestBuildInputRejectsAnUnreadableKubernetesCA(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: nodecommon.KubeSystemNamespace, Name: clusterUUIDConfigMapName},
		Data:       map[string]string{clusterUUIDKey: testClusterUUID},
	}).Build()
	svc := &bashiblecontext.Service{Client: c, RootCAFile: filepath.Join(t.TempDir(), "absent.crt")}

	_, err := BuildInput(t.Context(), svc, derived_status.ResolvedNodeGroup{Name: "worker"}, cloudprovider.Registration{}, "token")

	require.ErrorContains(t, err, "kubernetes CA is empty")
}

// The clusterUUID and the two names are the fixture and the golden of the helm
// template test (template_tests/module_test.go:46,801): proof the hash mirrored
// from capi still agrees with the names helm computed for the same inputs.
const (
	helmClusterUUID     = "f49dd1c3-a63a-4565-a06c-625e35587eab"
	helmZoneASecretName = "worker-02320933"
	helmZoneBSecretName = "worker-6bdb5b0d"
)

func TestBuildInputProviderBootstrapNetworks(t *testing.T) {
	const (
		providerName = "custom"
		networksPath = "candi/cloud-providers/custom/bashible/bootstrap-networks.sh.tpl"
	)

	tests := []struct {
		name       string
		ref        *infrav1alpha1.SecretReference
		objects    []client.Object
		expContent string
		expError   string
	}{
		{
			name: "explicit Secret in cloud provider namespace",
			ref:  &infrav1alpha1.SecretReference{Namespace: "d8-cloud-provider-custom", Name: "bashible"},
			objects: []client.Object{
				bashibleSecret("d8-cloud-provider-custom", "bashible", []byte("from cloud provider Secret")),
			},
			expContent: "from cloud provider Secret",
		},
		{
			name: "explicit Secret in infra provider namespace",
			ref:  &infrav1alpha1.SecretReference{Namespace: "d8-infra-provider-custom", Name: "bashible"},
			objects: []client.Object{
				bashibleSecret("d8-infra-provider-custom", "bashible", []byte("from infra provider Secret")),
			},
			expContent: "from infra provider Secret",
		},
		{
			name:     "explicit Secret in untrusted namespace",
			ref:      &infrav1alpha1.SecretReference{Namespace: "kube-system", Name: "bashible"},
			expError: "not trusted for provider",
		},
		{
			name:     "missing explicit Secret",
			ref:      &infrav1alpha1.SecretReference{Namespace: "d8-cloud-provider-custom", Name: "missing"},
			expError: "get provider Secret d8-cloud-provider-custom/missing",
		},
		{
			name: "explicit Secret without networks key clears baked and legacy templates",
			ref:  &infrav1alpha1.SecretReference{Namespace: "d8-cloud-provider-custom", Name: "bashible"},
			objects: []client.Object{
				bashibleSecret("d8-cloud-provider-custom", "bashible", nil),
				legacyBootstrapSecret("legacy", providerName, []byte("from legacy Secret")),
			},
			expContent: "",
		},
		{
			name: "legacy kube-system Secret fallback",
			objects: []client.Object{
				legacyBootstrapSecret("legacy", providerName, []byte("from legacy Secret")),
			},
			expContent: "from legacy Secret",
		},
		{
			name: "duplicate legacy Secrets",
			objects: []client.Object{
				legacyBootstrapSecret("legacy-a", providerName, []byte("first")),
				legacyBootstrapSecret("legacy-b", providerName, []byte("second")),
			},
			expError: "duplicate bootstrap Secrets for provider custom",
		},
		{
			name:       "ConfigMap fallback",
			expContent: "baked",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := buildInputService(t, tc.objects...)

			providerDocument := &infrav1alpha1.InfraProvider{
				ObjectMeta: metav1.ObjectMeta{Name: providerName},
				Spec: infrav1alpha1.InfraProviderSpec{Machines: infrav1alpha1.MachinesSpec{
					Bashible: &infrav1alpha1.BashibleSpec{SecretRef: tc.ref},
				}},
			}
			if tc.ref == nil {
				providerDocument.Spec.Machines.Bashible = nil
			}

			registration := cloudprovider.Registration{
				Type:     providerName,
				Snapshot: &cloudprovider.ValidatedSnapshot{Provider: providerDocument},
			}

			in, err := BuildInput(t.Context(), svc, derived_status.ResolvedNodeGroup{Name: "worker"}, registration, "token")
			if tc.expError != "" {
				require.ErrorContains(t, err, tc.expError)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.expContent, in.Files.Get(networksPath))
		})
	}
}

func buildInputService(t *testing.T, objects ...client.Object) *bashiblecontext.Service {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, discoveryv1.AddToScheme(scheme))

	https := "https"
	port := int32(6443)
	baseObjects := []client.Object{
		&corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Namespace: nodecommon.KubeSystemNamespace, Name: clusterUUIDConfigMapName},
			Data:       map[string]string{clusterUUIDKey: testClusterUUID},
		},
		&corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Namespace: nodecommon.MachineNamespace, Name: bootstrap.TemplatesConfigMapName},
			Data: map[string]string{
				"lib.sh.tpl":                       "library",
				"bootstrap-networks-custom.sh.tpl": "baked",
			},
			BinaryData: map[string][]byte{"minget": []byte("minget")},
		},
		&corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Namespace: nodecommon.MachineNamespace, Name: bootstrap.ImagesDigestsConfigMapName},
			Data:       map[string]string{imagesDigestsKey: `{"registrypackages":{}}`},
		},
		&discoveryv1.EndpointSlice{
			ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "kubernetes"},
			Endpoints:  []discoveryv1.Endpoint{{Addresses: []string{"10.0.0.1"}}},
			Ports:      []discoveryv1.EndpointPort{{Name: &https, Port: &port}},
		},
	}
	baseObjects = append(baseObjects, objects...)
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(baseObjects...).Build()

	return &bashiblecontext.Service{Client: c, Reader: c, RootCAFile: filepath.Join("testdata", "ca.crt")}
}

func bashibleSecret(namespace, name string, networks []byte) *corev1.Secret {
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
	if networks != nil {
		secret.Data = map[string][]byte{infrav1alpha1.SecretKeyBootstrapNetworks: networks}
	}

	return secret
}

func legacyBootstrapSecret(name, provider string, networks []byte) *corev1.Secret {
	secret := bashibleSecret(nodecommon.KubeSystemNamespace, name, networks)
	secret.Labels = map[string]string{
		"cloud-provider.deckhouse.io/bashible": "bootstrap",
		"cloud-provider.deckhouse.io/name":     provider,
	}

	return secret
}

func TestCAPISecretNamesMatchTheHelmNames(t *testing.T) {
	r := newReconciler(t)

	names, err := r.capiSecretNames(t.Context(), nodeGroup("worker"), []string{"zonea", "zoneb"}, helmClusterUUID)

	require.NoError(t, err)
	assert.ElementsMatch(t, []string{helmZoneASecretName, helmZoneBSecretName}, names)
}

// A MachineDeployment created before the per-zone naming keeps its checksum-named
// Secret forever: dataSecretName lives in spec.template, so changing it replaces
// every node of the group. Its token has to keep being refreshed all the same.
func TestCAPISecretNamesKeepTheNameAnExistingMachineDeploymentCarries(t *testing.T) {
	r := newReconciler(t, machineDeployment("myprefix-worker-02320933", "worker", "worker-legacy-checksum"))

	names, err := r.capiSecretNames(t.Context(), nodeGroup("worker"), []string{"zonea"}, helmClusterUUID)

	require.NoError(t, err)
	assert.ElementsMatch(t, []string{helmZoneASecretName, "worker-legacy-checksum"}, names)
}

// An immutable group's MachineDeployment references a NodeBootstrapConfig instead
// of a data Secret, so it contributes no name.
func TestCAPISecretNamesSkipAMachineDeploymentWithoutDataSecret(t *testing.T) {
	r := newReconciler(t, machineDeployment("myprefix-worker-02320933", "worker", ""))

	names, err := r.capiSecretNames(t.Context(), nodeGroup("worker"), []string{"zonea"}, helmClusterUUID)

	require.NoError(t, err)
	assert.Equal(t, []string{helmZoneASecretName}, names)
}

func newReconciler(t *testing.T, objs ...*unstructured.Unstructured) *Reconciler {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, deckhousev1.AddToScheme(scheme))

	builder := fake.NewClientBuilder().WithScheme(scheme)
	for _, obj := range objs {
		builder = builder.WithObjects(obj)
	}
	r := &Reconciler{}
	r.Client = builder.Build()
	return r
}

func nodeGroup(name string) *deckhousev1.NodeGroup {
	return &deckhousev1.NodeGroup{ObjectMeta: metav1.ObjectMeta{Name: name}}
}

// machineDeployment builds a CAPI MachineDeployment; an empty dataSecretName
// stands for an immutable group, whose bootstrap is a configRef instead.
func machineDeployment(name, ngName, dataSecretName string) *unstructured.Unstructured {
	bootstrap := map[string]any{"configRef": map[string]any{"name": ngName}}
	if dataSecretName != "" {
		bootstrap = map[string]any{"dataSecretName": dataSecretName}
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "cluster.x-k8s.io/v1beta2",
		"kind":       "MachineDeployment",
		"metadata": map[string]any{
			"name":      name,
			"namespace": nodecommon.MachineNamespace,
			"labels":    map[string]any{ngcommon.MachineDeploymentNodeGroupLabel: ngName},
		},
		"spec": map[string]any{"template": map[string]any{"spec": map[string]any{"bootstrap": bootstrap}}},
	}}
}
