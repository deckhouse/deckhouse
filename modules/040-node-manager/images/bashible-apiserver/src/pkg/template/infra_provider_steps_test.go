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

package template

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	kubeclient "github.com/flant/kube-client/client"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/cache"
)

func TestInfraProviderStepsSecretReferences(t *testing.T) {
	tests := []struct {
		name     string
		provider *unstructured.Unstructured
		secret   *corev1.Secret
	}{
		{
			name: "explicit secret reference",
			provider: testInfraProvider("aws", map[string]any{
				"secretRef": map[string]any{
					"namespace": "d8-cloud-provider-aws",
					"name":      "custom-steps",
				},
			}),
			secret: testInfraProviderStepsSecret("d8-cloud-provider-aws", "custom-steps"),
		},
		{
			name:     "default secret reference",
			provider: testInfraProvider("aws", map[string]any{}),
			secret:   testInfraProviderStepsSecret("d8-cloud-provider-aws", "d8-cloud-provider-aws-bashible"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			kubeClient := newInfraProviderTestClient()
			createInfraProviderTestSecret(t, kubeClient, tt.secret)

			storage := newInfraProviderTestStorage()

			storage.upsertInfraProviderStepsSecret(t.Context(), tt.provider, kubeClient)

			scripts, found, err := storage.cloudProviderStepsFor("aws")
			require.NoError(t, err)
			require.True(t, found)
			require.Equal(t, map[string][]byte{
				"001_step.sh.tpl": []byte("step"),
			}, scripts)
			requireInfraProviderNotification(t, storage)
		})
	}
}

func TestInfraProviderStepsTrustedNamespaces(t *testing.T) {
	tests := []struct {
		name        string
		namespace   string
		expectError bool
	}{
		{
			name:      "cloud provider namespace",
			namespace: "d8-cloud-provider-aws",
		},
		{
			name:      "infra provider namespace",
			namespace: "d8-infra-provider-aws",
		},
		{
			name:        "kube-system",
			namespace:   "kube-system",
			expectError: true,
		},
		{
			name:        "default",
			namespace:   "default",
			expectError: true,
		},
		{
			name:        "another provider namespace",
			namespace:   "d8-cloud-provider-other",
			expectError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			kubeClient := newInfraProviderTestClient()
			createInfraProviderTestSecret(t, kubeClient, testInfraProviderStepsSecret(tt.namespace, "steps"))

			storage := newInfraProviderTestStorage()
			provider := testInfraProvider("aws", map[string]any{
				"secretRef": map[string]any{
					"namespace": tt.namespace,
					"name":      "steps",
				},
			})

			storage.upsertInfraProviderStepsSecret(t.Context(), provider, kubeClient)

			scripts, found, err := storage.cloudProviderStepsFor("aws")
			require.True(t, found)

			if tt.expectError {
				require.ErrorContains(t, err, "untrusted namespace")
				require.Nil(t, scripts)
			} else {
				require.NoError(t, err)
				require.Equal(t, []byte("step"), scripts["001_step.sh.tpl"])
			}

			requireInfraProviderNotification(t, storage)
		})
	}
}

func TestInfraProviderStepsSecretGetErrorDoesNotFallBack(t *testing.T) {
	storage := newInfraProviderTestStorage()
	storage.cloudProviderStepSecrets["legacy"] = cloudProviderStepsSecret{
		provider: "aws",
		data: map[string][]byte{
			"001_legacy.sh.tpl": []byte("legacy"),
		},
	}

	storage.upsertInfraProviderStepsSecret(
		t.Context(),
		testInfraProvider("aws", map[string]any{}),
		newInfraProviderTestClient(),
	)

	scripts, found, err := storage.cloudProviderStepsFor("aws")
	require.Error(t, err)
	require.True(t, found)
	require.Nil(t, scripts)
	requireInfraProviderNotification(t, storage)
}

func TestInfraProviderStepsPrecedenceAndFallback(t *testing.T) {
	kubeClient := newInfraProviderTestClient()
	createInfraProviderTestSecret(t, kubeClient, testInfraProviderStepsSecret(
		"d8-cloud-provider-aws",
		"d8-cloud-provider-aws-bashible",
	))

	storage := newInfraProviderTestStorage()
	storage.cloudProviderStepSecrets["legacy"] = cloudProviderStepsSecret{
		provider: "aws",
		data: map[string][]byte{
			"002_legacy.sh.tpl": []byte("legacy"),
		},
	}
	storage.systemScripts = map[string]map[string][]byte{
		"all:": {
			"001_common.sh.tpl": []byte("common"),
		},
		"all:aws": {
			"001_common.sh.tpl": []byte("common"),
			"002_legacy.sh.tpl": []byte("image legacy"),
		},
	}
	provider := testInfraProvider("aws", map[string]any{})

	scripts, found, err := storage.cloudProviderStepsFor("aws")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, []byte("legacy"), scripts["002_legacy.sh.tpl"])

	storage.upsertInfraProviderStepsSecret(t.Context(), provider, kubeClient)
	requireInfraProviderNotification(t, storage)

	scripts, found, err = storage.cloudProviderStepsFor("aws")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, map[string][]byte{
		"001_step.sh.tpl": []byte("step"),
	}, scripts)

	steps, err := storage.renderSystemScripts("all", "aws", map[string]any{})
	require.NoError(t, err)
	require.Equal(t, map[string]string{
		"001_common.sh": "common",
		"001_step.sh":   "step",
	}, steps)

	providerWithoutBashible := testInfraProvider("aws", nil)
	storage.upsertInfraProviderStepsSecret(t.Context(), providerWithoutBashible, kubeClient)
	requireInfraProviderNotification(t, storage)
	scripts, found, err = storage.cloudProviderStepsFor("aws")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, []byte("legacy"), scripts["002_legacy.sh.tpl"])

	storage.upsertInfraProviderStepsSecret(t.Context(), provider, kubeClient)
	requireInfraProviderNotification(t, storage)
	storage.deleteInfraProviderStepsSecret("aws")
	requireInfraProviderNotification(t, storage)
	scripts, found, err = storage.cloudProviderStepsFor("aws")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, []byte("legacy"), scripts["002_legacy.sh.tpl"])

	storage.deleteInfraProviderStepsSecret("aws")
	requireNoInfraProviderNotification(t, storage)
}

func TestSubscribeOnInfraProviderStepsDoesNotBlockWhenListIsForbidden(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	kubeClient := newInfraProviderTestClient()
	dynamicClient := kubeClient.Dynamic().(*dynamicfake.FakeDynamicClient)
	var available atomic.Bool
	listForbidden := make(chan struct{}, 1)
	dynamicClient.PrependReactor("list", "infraproviders", func(clienttesting.Action) (bool, runtime.Object, error) {
		if available.Load() {
			return false, nil, nil
		}

		select {
		case listForbidden <- struct{}{}:
		default:
		}

		return true, nil, apierrors.NewForbidden(infraProviderGVR.GroupResource(), "", nil)
	})

	storage := newInfraProviderTestStorage()
	storage.cloudProviderStepSecrets["legacy"] = cloudProviderStepsSecret{provider: "aws", data: map[string][]byte{"002_legacy.sh.tpl": []byte("legacy")}}
	createInfraProviderTestSecret(t, kubeClient, testInfraProviderStepsSecret("d8-cloud-provider-aws", "d8-cloud-provider-aws-bashible"))
	_, err := dynamicClient.Resource(infraProviderGVR).Create(ctx, testInfraProvider("aws", map[string]any{}), metav1.CreateOptions{})
	require.NoError(t, err)

	returned := make(chan struct{})
	go func() {
		storage.subscribeOnInfraProviderSteps(ctx, newInfraProviderInformerFactory(kubeClient, 0), kubeClient)
		close(returned)
	}()

	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("optional InfraProvider informer blocked startup")
	}

	scripts, found, err := storage.cloudProviderStepsFor("aws")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, []byte("legacy"), scripts["002_legacy.sh.tpl"])

	select {
	case <-listForbidden:
	case <-time.After(time.Second):
		t.Fatal("informer did not attempt to list InfraProviders")
	}

	available.Store(true)

	select {
	case <-storage.OnCloudProviderStepsChanged():
	case <-time.After(10 * time.Second):
		t.Fatal("InfraProvider steps did not activate after the API became available")
	}

	scripts, found, err = storage.cloudProviderStepsFor("aws")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, []byte("step"), scripts["001_step.sh.tpl"])
}

func TestSubscribeOnInfraProviderStepsRefetchesSecretOnResourceVersionUpdate(t *testing.T) {
	ctx := t.Context()
	kubeClient := newInfraProviderTestClient()
	provider := testInfraProvider("aws", map[string]any{})
	provider.SetResourceVersion("1")
	provider.SetGeneration(7)
	provider.SetAnnotations(map[string]string{
		"infra-provider.deckhouse.io/release-revision": "1",
	})
	_, err := kubeClient.Dynamic().Resource(infraProviderGVR).Create(ctx, provider, metav1.CreateOptions{})
	require.NoError(t, err)

	secret := testInfraProviderStepsSecret("d8-cloud-provider-aws", "d8-cloud-provider-aws-bashible")
	createInfraProviderTestSecret(t, kubeClient, secret)

	storage := newInfraProviderTestStorage()
	storage.subscribeOnInfraProviderSteps(ctx, newInfraProviderInformerFactory(kubeClient, 0), kubeClient)

	select {
	case <-storage.OnCloudProviderStepsChanged():
	case <-time.After(time.Second):
		t.Fatal("initial InfraProvider steps did not load")
	}

	scripts, found, err := storage.cloudProviderStepsFor("aws")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, []byte("step"), scripts["001_step.sh.tpl"])

	secret.Data = map[string][]byte{
		"002_updated.sh.tpl": []byte("updated"),
	}
	_, err = kubeClient.CoreV1().Secrets(secret.Namespace).Update(ctx, secret, metav1.UpdateOptions{})
	require.NoError(t, err)

	updatedProvider := provider.DeepCopy()
	updatedProvider.SetResourceVersion("2")
	updatedProvider.SetAnnotations(map[string]string{
		"infra-provider.deckhouse.io/release-revision": "2",
	})
	_, err = kubeClient.Dynamic().Resource(infraProviderGVR).Update(ctx, updatedProvider, metav1.UpdateOptions{})
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		scripts, found, err := storage.cloudProviderStepsFor("aws")
		return err == nil && found && string(scripts["002_updated.sh.tpl"]) == "updated"
	}, time.Second, 10*time.Millisecond)
	requireInfraProviderNotification(t, storage)

	err = kubeClient.Dynamic().Resource(infraProviderGVR).Delete(ctx, provider.GetName(), metav1.DeleteOptions{})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		_, found, err := storage.cloudProviderStepsFor("aws")
		return err == nil && !found
	}, time.Second, 10*time.Millisecond)
}

func TestDeletedInfraProvider(t *testing.T) {
	provider := testInfraProvider("aws", nil)

	t.Run("direct object", func(t *testing.T) {
		result, ok := deletedInfraProvider(provider)
		require.True(t, ok)
		require.Same(t, provider, result)
	})

	t.Run("tombstone", func(t *testing.T) {
		result, ok := deletedInfraProvider(cache.DeletedFinalStateUnknown{Obj: provider})
		require.True(t, ok)
		require.Same(t, provider, result)
	})

	t.Run("unexpected object", func(t *testing.T) {
		result, ok := deletedInfraProvider("not an InfraProvider")
		require.False(t, ok)
		require.Nil(t, result)
	})
}

func TestNodeGroupConfigurationCannotOverrideInfraProviderSteps(t *testing.T) {
	storage := newInfraProviderTestStorage()
	storage.systemScripts = map[string]map[string][]byte{
		"all:": {
			"001_common.sh.tpl": []byte("common"),
		},
	}
	storage.infraProviderStepSecrets["aws"] = infraProviderStepsSecret{
		data: map[string][]byte{
			"002_provider.sh.tpl": []byte("provider"),
		},
	}
	storage.nodeGroupConfigurations = map[string][]*nodeConfigurationScript{
		"*:worker": {
			{
				Name:    "002_provider.sh.tpl",
				Bundle:  []string{"*"},
				Content: "user replacement",
			},
			{
				Name:    "003_user.sh.tpl",
				Bundle:  []string{"*"},
				Content: "user",
			},
		},
	}

	steps, err := storage.Render("all", "aws", map[string]any{}, "worker")
	require.NoError(t, err)
	require.Equal(t, map[string]string{
		"001_common.sh":   "common",
		"002_provider.sh": "provider",
		"003_user.sh":     "\nuser",
	}, steps)
}

func newInfraProviderTestClient() kubeclient.Client {
	return kubeclient.NewFake(map[schema.GroupVersionResource]string{
		infraProviderGVR: "InfraProviderList",
	})
}

func newInfraProviderTestStorage() *StepsStorage {
	return &StepsStorage{
		infraProviderStepSecrets:  make(map[string]infraProviderStepsSecret),
		cloudProviderStepSecrets:  make(map[string]cloudProviderStepsSecret),
		cloudProviderStepsChanged: make(chan struct{}, 1),
	}
}

func testInfraProvider(name string, bashible map[string]any) *unstructured.Unstructured {
	machines := map[string]any{}
	if bashible != nil {
		machines["bashible"] = bashible
	}

	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "deckhouse.io/v1alpha1",
		"kind":       "InfraProvider",
		"metadata": map[string]any{
			"name": name,
		},
		"spec": map[string]any{
			"machines": machines,
		},
	}}
}

func testInfraProviderStepsSecret(namespace, name string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace,
			Name:      name,
		},
		Data: map[string][]byte{
			"001_step.sh.tpl":           []byte("step"),
			"bootstrap-networks.sh.tpl": []byte("must be excluded"),
			"ignored.txt":               []byte("must be excluded"),
		},
	}
}

func createInfraProviderTestSecret(t *testing.T, kubeClient kubeclient.Client, secret *corev1.Secret) {
	t.Helper()
	_, err := kubeClient.CoreV1().Secrets(secret.Namespace).Create(t.Context(), secret, metav1.CreateOptions{})
	require.NoError(t, err)
}

func requireInfraProviderNotification(t *testing.T, storage *StepsStorage) {
	t.Helper()

	select {
	case <-storage.cloudProviderStepsChanged:
	default:
		t.Fatal("expected cloud-provider steps change notification")
	}
}

func requireNoInfraProviderNotification(t *testing.T, storage *StepsStorage) {
	t.Helper()

	select {
	case <-storage.cloudProviderStepsChanged:
		t.Fatal("unexpected cloud-provider steps change notification")
	default:
	}
}

func TestInfraProviderStepsRecoverAfterSecretCreatedAndOnResync(t *testing.T) {
	kubeClient := newInfraProviderTestClient()
	storage := newInfraProviderTestStorage()
	storage.infraProviderClient = kubeClient
	storage.infraProviderCtx = t.Context()

	provider := testInfraProvider("selectel", map[string]any{})

	// InfraProvider arrives before its Secret exists -> initial GET fails.
	storage.upsertInfraProviderStepsSecret(t.Context(), provider, kubeClient)
	requireInfraProviderNotification(t, storage)

	_, found, err := storage.cloudProviderStepsFor("selectel")
	require.True(t, found)
	require.Error(t, err)

	// Secret is created afterwards without touching InfraProvider RV -> next render recovers on demand.
	secret := testInfraProviderStepsSecret("d8-cloud-provider-selectel", "d8-cloud-provider-selectel-bashible")
	createInfraProviderTestSecret(t, kubeClient, secret)

	scripts, found, err := storage.cloudProviderStepsFor("selectel")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, map[string][]byte{"001_step.sh.tpl": []byte("step")}, scripts)
	requireInfraProviderNotification(t, storage)

	// Unchanged resync does not emit a spurious notification.
	storage.upsertInfraProviderStepsSecret(t.Context(), provider, kubeClient)
	requireNoInfraProviderNotification(t, storage)

	// Secret updated in place + resync (same InfraProvider RV) refreshes cached scripts and notifies.
	secret.Data["001_step.sh.tpl"] = []byte("step-v2")
	_, err = kubeClient.CoreV1().Secrets(secret.Namespace).Update(t.Context(), secret, metav1.UpdateOptions{})
	require.NoError(t, err)

	storage.upsertInfraProviderStepsSecret(t.Context(), provider, kubeClient)
	requireInfraProviderNotification(t, storage)

	scripts, found, err = storage.cloudProviderStepsFor("selectel")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, map[string][]byte{"001_step.sh.tpl": []byte("step-v2")}, scripts)
}

func TestInfraProviderStepsModuleDowngradedFallsBackToLegacy(t *testing.T) {
	kubeClient := newInfraProviderTestClient()
	storage := newInfraProviderTestStorage()
	storage.infraProviderClient = kubeClient
	storage.infraProviderCtx = t.Context()

	storage.upsertCloudProviderStepsSecret(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "d8-cloud-provider-selectel-bashible-steps",
			Namespace: "kube-system",
			Labels: map[string]string{
				cloudProviderNameLabel:     "selectel",
				cloudProviderBashibleLabel: "steps",
			},
		},
		Data: map[string][]byte{
			"001_legacy.sh.tpl": []byte("legacy-step"),
		},
	})

	provider := testInfraProvider("selectel", map[string]any{})
	provider.Object["status"] = map[string]any{
		"conditions": []any{
			map[string]any{
				"type":   "Accepted",
				"status": "False",
				"reason": "ModuleDowngraded",
			},
		},
	}

	// Secret does not exist (simulating rollback pruning), but ModuleDowngraded restores legacy fallback.
	storage.upsertInfraProviderStepsSecret(t.Context(), provider, kubeClient)

	scripts, found, err := storage.cloudProviderStepsFor("selectel")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, map[string][]byte{"001_legacy.sh.tpl": []byte("legacy-step")}, scripts)
}

func TestExtractBashibleStepScriptsAcceptsOnlyNumberedSteps(t *testing.T) {
	scripts := extractBashibleStepScripts(map[string][]byte{
		"000_prepare.sh.tpl":        []byte("prepare"),
		"099_finish.sh.tpl":         []byte("finish"),
		"bootstrap-networks.sh.tpl": []byte("bootstrap"),
		"network-helper.sh.tpl":     []byte("helper"),
		"README.md":                 []byte("docs"),
	})

	require.Equal(t, map[string][]byte{
		"000_prepare.sh.tpl": []byte("prepare"),
		"099_finish.sh.tpl":  []byte("finish"),
	}, scripts)
}

func TestRetryInfraProviderStepsSecretDoesNotResurrectDeletedProvider(t *testing.T) {
	kubeClient := newInfraProviderTestClient()
	storage := newInfraProviderTestStorage()
	storage.infraProviderClient = kubeClient
	storage.infraProviderCtx = t.Context()

	provider := testInfraProvider("selectel", map[string]any{})
	storage.upsertInfraProviderStepsSecret(t.Context(), provider, kubeClient)

	storage.m.RLock()
	initialSeq := storage.infraProviderStepSecrets["selectel"].seq
	storage.m.RUnlock()

	// Secret appears, but concurrently the InfraProvider CR is deleted before the retry writes back.
	createInfraProviderTestSecret(t, kubeClient, testInfraProviderStepsSecret("d8-cloud-provider-selectel", "d8-cloud-provider-selectel-bashible"))
	storage.deleteInfraProviderStepsSecret("selectel")

	scripts, stillPresent, err := storage.retryInfraProviderStepsSecret("selectel", "d8-cloud-provider-selectel", "d8-cloud-provider-selectel-bashible", initialSeq)
	require.NoError(t, err)
	require.False(t, stillPresent)
	require.Nil(t, scripts)

	_, found, err := storage.cloudProviderStepsFor("selectel")
	require.NoError(t, err)
	require.False(t, found)
}

func TestInfraProviderStepsRetryableErrorFallsBackToLegacyWhenPresent(t *testing.T) {
	kubeClient := newInfraProviderTestClient()
	storage := newInfraProviderTestStorage()
	storage.infraProviderClient = kubeClient
	storage.infraProviderCtx = t.Context()

	storage.upsertCloudProviderStepsSecret(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "d8-cloud-provider-aws-bashible-steps",
			Namespace: "kube-system",
			Labels: map[string]string{
				"cloud-provider.deckhouse.io/bashible": "steps",
				"cloud-provider.deckhouse.io/name":     "aws",
			},
		},
		Data: map[string][]byte{
			"001_legacy.sh.tpl": []byte("legacy-step"),
		},
	})

	// InfraProvider exists, but its bashible Secret is not created yet (NotFound -> retryable).
	provider := testInfraProvider("aws", map[string]any{})
	storage.upsertInfraProviderStepsSecret(t.Context(), provider, kubeClient)

	scripts, found, err := storage.cloudProviderStepsFor("aws")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, map[string][]byte{"001_legacy.sh.tpl": []byte("legacy-step")}, scripts)
}
