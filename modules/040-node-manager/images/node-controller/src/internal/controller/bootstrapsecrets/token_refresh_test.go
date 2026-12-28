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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	nodecommon "github.com/deckhouse/node-controller/internal/common"
	ngcommon "github.com/deckhouse/node-controller/internal/controller/nodegroup/common"
	"github.com/deckhouse/node-controller/internal/register"
)

func TestRefreshExistingTokensSurvivesRestartWithoutRerendering(t *testing.T) {
	const ngName = "worker"

	manualName := manualSecretPrefix + ngName
	capiName := ngName + "-zone"
	manual := tokenRefreshSecret(manualName, ngName, map[string][]byte{
		"cloud-config":       []byte("#cloud-config\nwrite_files:\n- path: /var/lib/bashible/bootstrap-token\n  content: expired\n"),
		"bootstrap.sh":       []byte("cat > /var/lib/bashible/bootstrap-token <<\"EOF\"\nexpired\nEOF\n"),
		"apiserverEndpoints": []byte("unchanged"),
	})
	capi := tokenRefreshSecret(capiName, ngName, map[string][]byte{
		"value":  []byte("#cloud-config\nwrite_files:\n- path: /config/nodeconfig.yaml\n  content: |\n    spec:\n      kubelet:\n        bootstrapToken: expired\n"),
		"format": []byte("cloud-config"),
	})
	mcm := tokenRefreshSecret(ngName+"-mcm", ngName, map[string][]byte{"userData": []byte("<<BOOTSTRAP_TOKEN>>")})
	md := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "cluster.x-k8s.io/v1beta2", "kind": "MachineDeployment",
		"metadata": map[string]any{
			"name": ngName + "-zone", "namespace": nodecommon.MachineNamespace,
			"labels": map[string]any{ngcommon.MachineDeploymentNodeGroupLabel: ngName},
		},
		"spec": map[string]any{"template": map[string]any{"spec": map[string]any{
			"bootstrap": map[string]any{"dataSecretName": capiName},
		}}},
	}}

	reconciler := newTokenRefreshReconciler(t, manual, capi, mcm, md)
	require.NoError(t, reconciler.refreshExistingTokens(t.Context(), ngName, "dh-test-secret-0123456789abcdef"))

	restarted := newTokenRefreshReconciler(t)
	restarted.Client = reconciler.Client
	restarted.apiReader = reconciler.Client
	require.NoError(t, restarted.refreshExistingTokens(t.Context(), ngName, "dh-test-secret-0123456789abcdef0"))

	for _, name := range []string{manualName, capiName} {
		secret := &corev1.Secret{}
		require.NoError(t, restarted.Client.Get(t.Context(), types.NamespacedName{Namespace: nodecommon.MachineNamespace, Name: name}, secret))

		for _, key := range []string{"value", "cloud-config", "bootstrap.sh"} {
			if payload := secret.Data[key]; payload != nil {
				assert.Contains(t, string(payload), "dh-test-secret-0123456789abcdef0")
				assert.NotContains(t, string(payload), "expired")
			}
		}
	}

	manualAfter := &corev1.Secret{}
	require.NoError(t, restarted.Client.Get(t.Context(), types.NamespacedName{Namespace: nodecommon.MachineNamespace, Name: manualName}, manualAfter))
	assert.Equal(t, []byte("unchanged"), manualAfter.Data["apiserverEndpoints"])

	mcmAfter := &corev1.Secret{}
	require.NoError(t, restarted.Client.Get(t.Context(), types.NamespacedName{Namespace: nodecommon.MachineNamespace, Name: mcm.Name}, mcmAfter))
	assert.Equal(t, []byte("<<BOOTSTRAP_TOKEN>>"), mcmAfter.Data["userData"])
}

func newTokenRefreshReconciler(t *testing.T, objects ...runtime.Object) *Reconciler {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	client := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(objects...).Build()

	return &Reconciler{Base: register.Base{Client: client}, apiReader: client}
}

func tokenRefreshSecret(name, ngName string, data map[string][]byte) *corev1.Secret {
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
		Namespace: nodecommon.MachineNamespace, Name: name,
		Labels: map[string]string{ngcommon.MachineDeploymentNodeGroupLabel: ngName},
	}, Data: data}
}
