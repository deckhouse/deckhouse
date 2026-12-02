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

package providercheck

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-logr/logr"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"user-authn-controller/internal/controller"
)

func TestReconcile_PendingThenSucceeded(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 13, 12, 0, 0, 0, time.UTC)
	httpFake := newFakeHTTP()
	httpFake.set(dexDiscoveryURL, http.StatusOK, `{"issuer":"https://dex.d8-user-authn"}`)
	httpFake.set("https://api.github.com/meta", http.StatusOK, `{}`)

	provider := githubProvider("github", 3)
	check := newCheck("github", "github")
	r := newTestReconciler(t, now, httpFake, &fakeLDAP{}, provider, check)

	res, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: types.NamespacedName{Name: "github"}})
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if res.RequeueAfter != recheckInterval {
		t.Fatalf("RequeueAfter = %s, want %s", res.RequeueAfter, recheckInterval)
	}

	got := getCheck(t, r, "github")
	if got.Status.Phase != DexProviderCheckPhaseSucceeded {
		t.Fatalf("phase = %q, want Succeeded", got.Status.Phase)
	}
	if got.Status.ObservedDexProviderGeneration != 3 {
		t.Fatalf("observed generation = %d, want 3", got.Status.ObservedDexProviderGeneration)
	}
	if got.Status.CompletedAt == nil || !got.Status.CompletedAt.Time.Equal(now) {
		t.Fatalf("completedAt = %v, want %s", got.Status.CompletedAt, now)
	}
	assertStep(t, got, "providerExists", stepSucceeded)
	assertStep(t, got, "providerEnabled", stepSucceeded)
	assertStep(t, got, "dexReady", stepSucceeded)
	assertStep(t, got, "githubAPI", stepSucceeded)
	assertStep(t, got, "githubCredentials", stepSkipped)

	calls := httpFake.callCount()
	res, err = r.Reconcile(t.Context(), reconcile.Request{NamespacedName: types.NamespacedName{Name: "github"}})
	if err != nil {
		t.Fatalf("second Reconcile: %v", err)
	}
	if res.RequeueAfter != recheckInterval {
		t.Fatalf("second RequeueAfter = %s, want %s", res.RequeueAfter, recheckInterval)
	}
	if httpFake.callCount() != calls {
		t.Fatalf("second reconcile re-ran probes: calls %d -> %d", calls, httpFake.callCount())
	}
}

func TestReconcile_FailedProbe(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 13, 12, 0, 0, 0, time.UTC)
	httpFake := newFakeHTTP()
	httpFake.setErr(dexDiscoveryURL, errors.New("connection refused"))
	httpFake.set("https://api.github.com/meta", http.StatusOK, `{}`)

	r := newTestReconciler(t, now, httpFake, &fakeLDAP{}, githubProvider("github", 1), newCheck("github", "github"))
	res, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: types.NamespacedName{Name: "github"}})
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if res.RequeueAfter != recheckInterval {
		t.Fatalf("RequeueAfter = %s, want %s", res.RequeueAfter, recheckInterval)
	}

	got := getCheck(t, r, "github")
	if got.Status.Phase != DexProviderCheckPhaseFailed {
		t.Fatalf("phase = %q, want Failed", got.Status.Phase)
	}
	assertStep(t, got, "dexReady", stepFailed)
	if !strings.Contains(got.Status.Message, "Dex discovery is not reachable") {
		t.Fatalf("message = %q", got.Status.Message)
	}
}

func TestReconcile_SkipSteps(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 13, 12, 0, 0, 0, time.UTC)
	httpFake := newFakeHTTP()
	httpFake.set(dexDiscoveryURL, http.StatusOK, `{"issuer":"https://dex.d8-user-authn"}`)

	provider := ldapProvider("ldap", 1, map[string]any{
		"host":          "ldap.example.com",
		"insecureNoSSL": true,
	})
	r := newTestReconciler(t, now, httpFake, &fakeLDAP{}, provider, newCheck("ldap", "ldap"))
	if _, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: types.NamespacedName{Name: "ldap"}}); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}

	got := getCheck(t, r, "ldap")
	if got.Status.Phase != DexProviderCheckPhaseSucceeded {
		t.Fatalf("phase = %q, want Succeeded; checks=%v", got.Status.Phase, got.Status.Checks)
	}
	assertStep(t, got, "ldapCertificate", stepSkipped)
	assertStep(t, got, "ldapBind", stepSkipped)
	assertStep(t, got, "ldapKerberosKeytab", stepSkipped)
	assertStep(t, got, "ldapCABundle", stepSkipped)
}

func TestReconcile_AcknowledgedWarnings(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 13, 12, 0, 0, 0, time.UTC)
	httpFake := newFakeHTTP()
	httpFake.set(dexDiscoveryURL, http.StatusOK, `{"issuer":"https://dex.d8-user-authn"}`)

	tests := []struct {
		name   string
		annots map[string]string
		want   string
	}{
		{name: "unacknowledged stays warning", want: stepWarning},
		{
			name:   "named step acknowledged",
			annots: map[string]string{acknowledgedWarningsAnnotation: "ldapCertificate"},
			want:   stepSucceeded,
		},
		{
			name:   "wildcard acknowledges all",
			annots: map[string]string{acknowledgedWarningsAnnotation: "*"},
			want:   stepSucceeded,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			provider := ldapProvider("ldap", 1, map[string]any{
				"host":               "ldap.example.com",
				"insecureSkipVerify": true,
			})
			if tt.annots != nil {
				provider.SetAnnotations(tt.annots)
			}
			httpLocal := newFakeHTTP()
			httpLocal.set(dexDiscoveryURL, http.StatusOK, `{"issuer":"https://dex.d8-user-authn"}`)
			r := newTestReconciler(t, now, httpLocal, &fakeLDAP{hasTLS: true}, provider, newCheck("ldap", "ldap"))
			if _, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: types.NamespacedName{Name: "ldap"}}); err != nil {
				t.Fatalf("Reconcile: %v", err)
			}
			got := getCheck(t, r, "ldap")
			assertStep(t, got, "ldapCertificate", tt.want)
			if tt.want == stepSucceeded {
				step := stepByName(got, "ldapCertificate")
				if !strings.Contains(step.Message, "acknowledged via annotation") {
					t.Fatalf("acknowledged message missing: %q", step.Message)
				}
			}
		})
	}
}

func TestReconcile_DeletesOrphanAndDuplicate(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 13, 12, 0, 0, 0, time.UTC)
	httpFake := newFakeHTTP()

	t.Run("orphan when provider is missing", func(t *testing.T) {
		t.Parallel()
		r := newTestReconciler(t, now, httpFake, &fakeLDAP{}, newCheck("gone", "gone"))
		if _, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: types.NamespacedName{Name: "gone"}}); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		err := r.client.Get(t.Context(), types.NamespacedName{Name: "gone"}, &DexProviderCheck{})
		if !apierrors.IsNotFound(err) {
			t.Fatalf("want NotFound, got %v", err)
		}
	})

	t.Run("duplicate non-canonical name", func(t *testing.T) {
		t.Parallel()
		r := newTestReconciler(t, now, httpFake, &fakeLDAP{}, githubProvider("github", 1), newCheck("old-random", "github"))
		if _, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: types.NamespacedName{Name: "old-random"}}); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		err := r.client.Get(t.Context(), types.NamespacedName{Name: "old-random"}, &DexProviderCheck{})
		if !apierrors.IsNotFound(err) {
			t.Fatalf("want NotFound, got %v", err)
		}
	})
}

func TestReconcile_HonorsCanceledContext(t *testing.T) {
	t.Parallel()

	r := newTestReconciler(t, time.Now(), newFakeHTTP(), &fakeLDAP{})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: types.NamespacedName{Name: "x"}})
	if err == nil {
		t.Fatal("Reconcile with canceled context: want error")
	}
}

func TestReconcile_CancelsInFlightProbe(t *testing.T) {
	t.Parallel()

	httpFake := newFakeHTTP()
	httpFake.delay = time.Hour
	httpFake.set(dexDiscoveryURL, http.StatusOK, `{"issuer":"https://dex.d8-user-authn"}`)

	r := newTestReconciler(t, time.Now(), httpFake, &fakeLDAP{}, githubProvider("github", 1), newCheck("github", "github"))
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()

	_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: types.NamespacedName{Name: "github"}})
	if err == nil {
		t.Fatal("Reconcile with canceled probe: want error")
	}

	got := getCheck(t, r, "github")
	if got.Status.Phase != DexProviderCheckPhasePending {
		t.Fatalf("phase after cancel = %q, want Pending", got.Status.Phase)
	}
}

func TestReconcile_DisabledProviderFails(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 13, 12, 0, 0, 0, time.UTC)
	provider := githubProvider("github", 42)
	_ = unstructured.SetNestedField(provider.Object, false, "spec", "enabled")
	r := newTestReconciler(t, now, newFakeHTTP(), &fakeLDAP{}, provider, newCheck("github", "github"))
	if _, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: types.NamespacedName{Name: "github"}}); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	got := getCheck(t, r, "github")
	if got.Status.Phase != DexProviderCheckPhaseFailed {
		t.Fatalf("phase = %q, want Failed", got.Status.Phase)
	}
	if got.Status.ObservedDexProviderGeneration != 42 {
		t.Fatalf("observed generation = %d, want 42", got.Status.ObservedDexProviderGeneration)
	}
	assertStep(t, got, "providerEnabled", stepFailed)
}

func TestReconcile_StatusOmitsSecrets(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 13, 12, 0, 0, 0, time.UTC)
	httpFake := newFakeHTTP()
	httpFake.set(dexDiscoveryURL, http.StatusOK, `{"issuer":"https://dex.d8-user-authn"}`)
	httpFake.set("https://github.com/login/oauth/access_token", http.StatusUnauthorized, `{"error":"invalid_client"}`)
	httpFake.set("https://api.github.com/meta", http.StatusOK, `{}`)

	provider := githubProvider("github", 1)
	_ = unstructured.SetNestedField(provider.Object, "super-secret-xyz", "spec", "github", "clientSecret")
	r := newTestReconciler(t, now, httpFake, &fakeLDAP{}, provider, newCheck("github", "github"))
	if _, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: types.NamespacedName{Name: "github"}}); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	got := getCheck(t, r, "github")
	raw, err := json.Marshal(got.Status)
	if err != nil {
		t.Fatalf("marshal status: %v", err)
	}
	if strings.Contains(string(raw), "super-secret-xyz") {
		t.Fatalf("status leaked client secret: %s", raw)
	}
}

func newTestReconciler(t *testing.T, now time.Time, httpFake HTTPFactory, ldapFake LDAPDialer, objs ...client.Object) *Reconciler {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := AddToScheme(scheme); err != nil {
		t.Fatalf("add scheme: %v", err)
	}
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithRESTMapper(newTestMapper()).
		WithStatusSubresource(&DexProviderCheck{}).
		WithObjects(objs...).
		Build()
	return New(c, c, logr.Discard(), httpFake, ldapFake, func() time.Time { return now })
}

func newTestMapper() meta.RESTMapper {
	m := meta.NewDefaultRESTMapper([]schema.GroupVersion{
		{Group: "deckhouse.io", Version: "v1"},
		{Group: "", Version: "v1"},
	})
	m.Add(controller.DexProviderGVK, meta.RESTScopeRoot)
	m.Add(controller.TokenExchangeProviderGVK, meta.RESTScopeRoot)
	m.Add(dexProviderCheckGV.WithKind(dexProviderCheckKind), meta.RESTScopeRoot)
	m.Add(schema.GroupVersionKind{Group: "", Version: "v1", Kind: "Secret"}, meta.RESTScopeNamespace)
	return m
}

func newCheck(name, providerName string) *DexProviderCheck {
	return &DexProviderCheck{
		TypeMeta: metav1.TypeMeta{
			APIVersion: dexProviderAPIVersion,
			Kind:       dexProviderCheckKind,
		},
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:       DexProviderCheckSpec{ProviderName: providerName},
	}
}

func githubProvider(name string, generation int64) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": dexProviderAPIVersion,
		"kind":       dexProviderKind,
		"metadata":   map[string]any{"name": name},
		"spec": map[string]any{
			"type": "Github",
			"github": map[string]any{
				"clientID": "client",
			},
		},
	}}
	u.SetGroupVersionKind(controller.DexProviderGVK)
	u.SetGeneration(generation)
	return u
}

func ldapProvider(name string, generation int64, ldap map[string]any) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": dexProviderAPIVersion,
		"kind":       dexProviderKind,
		"metadata":   map[string]any{"name": name},
		"spec": map[string]any{
			"type": "LDAP",
			"ldap": ldap,
		},
	}}
	u.SetGroupVersionKind(controller.DexProviderGVK)
	u.SetGeneration(generation)
	return u
}

func getCheck(t *testing.T, r *Reconciler, name string) *DexProviderCheck {
	t.Helper()
	got := &DexProviderCheck{}
	if err := r.client.Get(t.Context(), types.NamespacedName{Name: name}, got); err != nil {
		t.Fatalf("get check: %v", err)
	}
	return got
}

func stepByName(check *DexProviderCheck, name string) DexProviderCheckStepStatus {
	for _, step := range check.Status.Checks {
		if step.Name == name {
			return step
		}
	}
	return DexProviderCheckStepStatus{}
}

func assertStep(t *testing.T, check *DexProviderCheck, name, wantStatus string) {
	t.Helper()
	step := stepByName(check, name)
	if step.Name == "" {
		t.Fatalf("missing step %q in %#v", name, check.Status.Checks)
	}
	if step.Status != wantStatus {
		t.Fatalf("step %q status = %q, want %q (message=%q)", name, step.Status, wantStatus, step.Message)
	}
}

func TestReconcile_CreatesSystemCheckForEnabledDexProvider(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 13, 12, 0, 0, 0, time.UTC)
	httpFake := newFakeHTTP()
	httpFake.set(dexDiscoveryURL, http.StatusOK, `{"issuer":"https://dex.d8-user-authn"}`)
	httpFake.set("https://api.github.com/meta", http.StatusOK, `{}`)
	r := newTestReconciler(t, now, httpFake, &fakeLDAP{}, githubProvider("github", 2))

	res, err := r.Reconcile(t.Context(), request("github"))
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if res.RequeueAfter != 0 {
		t.Fatalf("a new provider waited %s for its check", res.RequeueAfter)
	}
	got := getCheck(t, r, "github")
	want := DexProviderCheckSpec{ProviderName: "github", ProviderKind: dexProviderKind, InitiatorType: initiatorSystem}
	if got.Spec != want {
		t.Fatalf("spec = %+v, want %+v", got.Spec, want)
	}

	// The create event runs the check.
	if _, err := r.Reconcile(t.Context(), request("github")); err != nil {
		t.Fatalf("second Reconcile: %v", err)
	}
	got = getCheck(t, r, "github")
	if got.Status.Phase != DexProviderCheckPhaseSucceeded || got.Status.ObservedDexProviderGeneration != 2 {
		t.Fatalf("status = %+v, want Succeeded at generation 2", got.Status)
	}
}

func TestReconcile_DisabledDexProvider(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 13, 12, 0, 0, 0, time.UTC)
	disabled := func() *unstructured.Unstructured {
		provider := githubProvider("github", 1)
		_ = unstructured.SetNestedField(provider.Object, false, "spec", "enabled")
		return provider
	}

	t.Run("no check is created", func(t *testing.T) {
		t.Parallel()
		r := newTestReconciler(t, now, newFakeHTTP(), &fakeLDAP{}, disabled())
		if _, err := r.Reconcile(t.Context(), request("github")); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		assertNoCheck(t, r, "github")
	})

	t.Run("the System check is deleted", func(t *testing.T) {
		t.Parallel()
		check := newCheck("github", "github")
		check.Spec.InitiatorType = initiatorSystem
		r := newTestReconciler(t, now, newFakeHTTP(), &fakeLDAP{}, disabled(), check)
		if _, err := r.Reconcile(t.Context(), request("github")); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		assertNoCheck(t, r, "github")
	})

	for _, initiator := range []string{"Admin", ""} {
		t.Run("a check with initiator "+initiator+" fails at providerEnabled", func(t *testing.T) {
			t.Parallel()
			check := newCheck("github", "github")
			check.Spec.InitiatorType = initiator
			r := newTestReconciler(t, now, newFakeHTTP(), &fakeLDAP{}, disabled(), check)
			if _, err := r.Reconcile(t.Context(), request("github")); err != nil {
				t.Fatalf("Reconcile: %v", err)
			}
			got := getCheck(t, r, "github")
			if got.Status.Phase != DexProviderCheckPhaseFailed {
				t.Fatalf("phase = %q, want Failed", got.Status.Phase)
			}
			assertStep(t, got, "providerEnabled", stepFailed)
		})
	}
}

// TestReconcile_RecreateDelay covers the "Check connection" action of the web UI: it deletes the
// check and creates it anew, retrying a conflict for two seconds only.
func TestReconcile_RecreateDelay(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, 8, 13, 12, 0, 0, 0, time.UTC)

	t.Run("a deleted check is created again after the delay", func(t *testing.T) {
		t.Parallel()
		clock := &testClock{now: start}
		r := newTestReconciler(t, start, newFakeHTTP(), &fakeLDAP{}, githubProvider("github", 1))
		r.now = clock.Now
		r.deleted.record("github", start)

		clock.set(start.Add(time.Second))
		res, err := r.Reconcile(t.Context(), request("github"))
		if err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		if res.RequeueAfter != recreateDelay-time.Second {
			t.Fatalf("RequeueAfter = %s, want %s", res.RequeueAfter, recreateDelay-time.Second)
		}
		assertNoCheck(t, r, "github")

		clock.set(start.Add(recreateDelay))
		if _, err := r.Reconcile(t.Context(), request("github")); err != nil {
			t.Fatalf("Reconcile after the delay: %v", err)
		}
		if got := getCheck(t, r, "github"); got.Spec.InitiatorType != initiatorSystem {
			t.Fatalf("initiator = %q, want System", got.Spec.InitiatorType)
		}
	})

	t.Run("a check created within the delay is kept as it is", func(t *testing.T) {
		t.Parallel()
		httpFake := newFakeHTTP()
		httpFake.set(dexDiscoveryURL, http.StatusOK, `{"issuer":"https://dex.d8-user-authn"}`)
		httpFake.set("https://api.github.com/meta", http.StatusOK, `{}`)
		r := newTestReconciler(t, start, httpFake, &fakeLDAP{}, githubProvider("github", 1))
		r.deleted.record("github", start)
		if _, err := r.Reconcile(t.Context(), request("github")); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}

		admin := newCheck("github", "github")
		admin.Spec.InitiatorType = "Admin"
		if err := r.client.Create(t.Context(), admin); err != nil {
			t.Fatalf("create the check of the web UI: %v", err)
		}
		if _, err := r.Reconcile(t.Context(), request("github")); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		got := getCheck(t, r, "github")
		if got.Spec.InitiatorType != "Admin" || got.Status.Phase != DexProviderCheckPhaseSucceeded {
			t.Fatalf("check = %+v %+v, want the Admin check run", got.Spec, got.Status)
		}
		if wait := r.deleted.remaining("github", start); wait != 0 {
			t.Fatalf("the deletion is still remembered for %s after the check came back", wait)
		}
	})
}

func TestReconcile_CreateConflictKeepsTheExistingCheck(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 13, 12, 0, 0, 0, time.UTC)
	admin := newCheck("github", "github")
	admin.Spec.InitiatorType = "Admin"

	scheme := runtime.NewScheme()
	if err := AddToScheme(scheme); err != nil {
		t.Fatalf("add scheme: %v", err)
	}
	// The cache has not seen the check that the web UI has just created.
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithRESTMapper(newTestMapper()).
		WithStatusSubresource(&DexProviderCheck{}).
		WithObjects(githubProvider("github", 1), admin).
		WithInterceptorFuncs(interceptor.Funcs{
			Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if _, ok := obj.(*DexProviderCheck); ok {
					return apierrors.NewNotFound(schema.GroupResource{Group: "deckhouse.io", Resource: "dexproviderchecks"}, key.Name)
				}
				return cl.Get(ctx, key, obj, opts...)
			},
		}).
		Build()
	r := New(c, c, logr.Discard(), newFakeHTTP(), &fakeLDAP{}, func() time.Time { return now })

	if _, err := r.Reconcile(t.Context(), request("github")); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	list := &DexProviderCheckList{}
	if err := c.List(t.Context(), list); err != nil || len(list.Items) != 1 {
		t.Fatalf("checks = %v, err %v; want the one of the web UI", list.Items, err)
	}
	if got := list.Items[0].Spec.InitiatorType; got != "Admin" {
		t.Fatalf("initiator = %q, want Admin", got)
	}
}

func TestReconcile_TokenExchangeProvider(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 13, 12, 0, 0, 0, time.UTC)
	checkName := tokenExchangeCheckName("ci")

	t.Run("the System check is created and run", func(t *testing.T) {
		t.Parallel()
		httpFake := newFakeHTTP()
		httpFake.set(dexDiscoveryURL, http.StatusOK, `{"issuer":"https://dex.d8-user-authn"}`)
		r := newTestReconciler(t, now, httpFake, &fakeLDAP{}, pinnedTokenExchangeProvider("ci", 3, readyCondition(3)))

		if _, err := r.Reconcile(t.Context(), request(checkName)); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		got := getCheck(t, r, checkName)
		want := DexProviderCheckSpec{ProviderName: "ci", ProviderKind: providerKindTokenExchange, InitiatorType: initiatorSystem}
		if got.Spec != want {
			t.Fatalf("spec = %+v, want %+v", got.Spec, want)
		}

		if _, err := r.Reconcile(t.Context(), request(checkName)); err != nil {
			t.Fatalf("second Reconcile: %v", err)
		}
		got = getCheck(t, r, checkName)
		if got.Status.Phase != DexProviderCheckPhaseSucceeded || got.Status.ObservedDexProviderGeneration != 3 {
			t.Fatalf("status = %+v, want Succeeded at generation 3", got.Status)
		}
		assertStep(t, got, "providerExists", stepSucceeded)
		assertStep(t, got, stepTokenExchangeReady, stepSucceeded)
		assertStep(t, got, "dexReady", stepSucceeded)
		assertStep(t, got, stepTokenExchangeDiscovery, stepSkipped)
		if step := stepByName(got, "providerEnabled"); step.Name != "" {
			t.Fatalf("a TokenExchangeProvider has no providerEnabled step, got %+v", step)
		}
	})

	t.Run("a provider being deleted gets no check and loses its check", func(t *testing.T) {
		t.Parallel()
		deleting := pinnedTokenExchangeProvider("ci", 3, readyCondition(3))
		deleting.SetDeletionTimestamp(&metav1.Time{Time: now})
		deleting.SetFinalizers([]string{"user-authn.deckhouse.io/token-exchange-provider"})

		r := newTestReconciler(t, now, newFakeHTTP(), &fakeLDAP{}, deleting)
		if _, err := r.Reconcile(t.Context(), request(checkName)); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		assertNoCheck(t, r, checkName)

		r = newTestReconciler(t, now, newFakeHTTP(), &fakeLDAP{}, deleting.DeepCopy(), newTokenExchangeCheck("ci"))
		if _, err := r.Reconcile(t.Context(), request(checkName)); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		assertNoCheck(t, r, checkName)
	})

	t.Run("a deleted provider loses its check", func(t *testing.T) {
		t.Parallel()
		r := newTestReconciler(t, now, newFakeHTTP(), &fakeLDAP{}, newTokenExchangeCheck("ci"))
		if _, err := r.Reconcile(t.Context(), request(checkName)); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		assertNoCheck(t, r, checkName)
	})

	t.Run("a check named without the prefix is deleted", func(t *testing.T) {
		t.Parallel()
		check := newTokenExchangeCheck("ci")
		check.Name = "ci"
		r := newTestReconciler(t, now, newFakeHTTP(), &fakeLDAP{}, pinnedTokenExchangeProvider("ci", 1, readyCondition(1)), check)
		if _, err := r.Reconcile(t.Context(), request("ci")); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		assertNoCheck(t, r, "ci")
	})

	t.Run("a change of Ready runs the check again before the hour", func(t *testing.T) {
		t.Parallel()
		httpFake := newFakeHTTP()
		httpFake.set(dexDiscoveryURL, http.StatusOK, `{"issuer":"https://dex.d8-user-authn"}`)
		provider := pinnedTokenExchangeProvider("ci", 3, readyCondition(3))
		r := newTestReconciler(t, now, httpFake, &fakeLDAP{}, provider, newTokenExchangeCheck("ci"))
		if _, err := r.Reconcile(t.Context(), request(checkName)); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		assertStep(t, getCheck(t, r, checkName), stepTokenExchangeReady, stepSucceeded)

		calls := httpFake.callCount()
		if _, err := r.Reconcile(t.Context(), request(checkName)); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		if httpFake.callCount() != calls {
			t.Fatal("an unchanged provider was checked again")
		}

		// An earlier provider took the names: Ready turns False at the same generation.
		current := controller.Object(controller.TokenExchangeProviderGVK)
		if err := r.client.Get(t.Context(), types.NamespacedName{Name: "ci"}, current); err != nil {
			t.Fatalf("get provider: %v", err)
		}
		setConditions(current, map[string]any{
			"type": "Ready", "status": "False", "reason": "PrefixConflict",
			"message": "the user name overlaps", "observedGeneration": int64(3),
			"lastTransitionTime": "2026-08-13T12:00:00Z",
		})
		if err := r.client.Update(t.Context(), current); err != nil {
			t.Fatalf("update provider: %v", err)
		}
		if _, err := r.Reconcile(t.Context(), request(checkName)); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		got := getCheck(t, r, checkName)
		assertStep(t, got, stepTokenExchangeReady, stepFailed)
		if got.Status.Phase != DexProviderCheckPhaseFailed || !strings.Contains(got.Status.Message, "PrefixConflict") {
			t.Fatalf("status = %+v, want Failed with PrefixConflict", got.Status)
		}
	})
}

// TestReconcile_NameCollision covers a DexProvider named like the check of a TokenExchangeProvider:
// the DexProvider owns the name.
func TestReconcile_NameCollision(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 13, 12, 0, 0, 0, time.UTC)
	name := tokenExchangeCheckName("ci")
	tep := func() *unstructured.Unstructured { return pinnedTokenExchangeProvider("ci", 1, readyCondition(1)) }

	t.Run("a DexProvider and a TokenExchangeProvider of the same name have a check each", func(t *testing.T) {
		t.Parallel()
		httpFake := newFakeHTTP()
		httpFake.set(dexDiscoveryURL, http.StatusOK, `{"issuer":"https://dex.d8-user-authn"}`)
		httpFake.set("https://api.github.com/meta", http.StatusOK, `{}`)
		r := newTestReconciler(t, now, httpFake, &fakeLDAP{}, githubProvider("ci", 1), tep())

		for _, key := range []string{"ci", name} {
			for range 2 { // create, then run
				if _, err := r.Reconcile(t.Context(), request(key)); err != nil {
					t.Fatalf("Reconcile %s: %v", key, err)
				}
			}
		}

		dex := getCheck(t, r, "ci")
		if dex.Spec.ProviderKind != dexProviderKind || dex.Spec.ProviderName != "ci" || dex.Status.Phase != DexProviderCheckPhaseSucceeded {
			t.Fatalf("check ci = %+v %+v, want the DexProvider checked", dex.Spec, dex.Status)
		}
		assertStep(t, dex, "githubAPI", stepSucceeded)
		tepCheck := getCheck(t, r, name)
		if tepCheck.Spec.ProviderKind != providerKindTokenExchange || tepCheck.Spec.ProviderName != "ci" ||
			tepCheck.Status.Phase != DexProviderCheckPhaseSucceeded {
			t.Fatalf("check %s = %+v %+v, want the TokenExchangeProvider checked", name, tepCheck.Spec, tepCheck.Status)
		}
		assertStep(t, tepCheck, stepTokenExchangeReady, stepSucceeded)
	})

	t.Run("no check: the DexProvider gets it", func(t *testing.T) {
		t.Parallel()
		r := newTestReconciler(t, now, newFakeHTTP(), &fakeLDAP{}, githubProvider(name, 1), tep())
		if _, err := r.Reconcile(t.Context(), request(name)); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		got := getCheck(t, r, name)
		if got.Spec.ProviderKind != dexProviderKind || got.Spec.ProviderName != name {
			t.Fatalf("spec = %+v, want the check of DexProvider %s", got.Spec, name)
		}
	})

	t.Run("the check of the TokenExchangeProvider gives way to a new DexProvider", func(t *testing.T) {
		t.Parallel()
		r := newTestReconciler(t, now, newFakeHTTP(), &fakeLDAP{}, githubProvider(name, 1), tep(), newTokenExchangeCheck("ci"))
		if _, err := r.Reconcile(t.Context(), request(name)); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		assertNoCheck(t, r, name)

		// The deletion event delays the check of the DexProvider like any other deletion.
		r.deleted.record(name, now)
		if res, err := r.Reconcile(t.Context(), request(name)); err != nil || res.RequeueAfter != recreateDelay {
			t.Fatalf("Reconcile = %+v, %v; want a wait of %s", res, err, recreateDelay)
		}
		r.now = func() time.Time { return now.Add(recreateDelay) }
		if _, err := r.Reconcile(t.Context(), request(name)); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		if got := getCheck(t, r, name); got.Spec.ProviderKind != dexProviderKind {
			t.Fatalf("spec = %+v, want the check of the DexProvider", got.Spec)
		}
	})

	t.Run("the check of the DexProvider stays when a TokenExchangeProvider comes", func(t *testing.T) {
		t.Parallel()
		httpFake := newFakeHTTP()
		httpFake.set(dexDiscoveryURL, http.StatusOK, `{"issuer":"https://dex.d8-user-authn"}`)
		httpFake.set("https://api.github.com/meta", http.StatusOK, `{}`)
		r := newTestReconciler(t, now, httpFake, &fakeLDAP{}, githubProvider(name, 1), tep(), newCheck(name, name))
		if _, err := r.Reconcile(t.Context(), request(name)); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		got := getCheck(t, r, name)
		if got.Spec.ProviderName != name || got.Status.Phase != DexProviderCheckPhaseSucceeded {
			t.Fatalf("check = %+v %+v, want the DexProvider checked", got.Spec, got.Status)
		}
		assertStep(t, got, "githubAPI", stepSucceeded)
	})

	t.Run("a disabled DexProvider still owns the name", func(t *testing.T) {
		t.Parallel()
		provider := githubProvider(name, 1)
		_ = unstructured.SetNestedField(provider.Object, false, "spec", "enabled")
		r := newTestReconciler(t, now, newFakeHTTP(), &fakeLDAP{}, provider, tep())
		if _, err := r.Reconcile(t.Context(), request(name)); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		assertNoCheck(t, r, name)
	})
}

func TestReconcile_UnknownProviderKindIsDeleted(t *testing.T) {
	t.Parallel()

	check := newCheck("github", "github")
	check.Spec.ProviderKind = "Unknown"
	r := newTestReconciler(t, time.Now(), newFakeHTTP(), &fakeLDAP{}, githubProvider("github", 1), check)
	if _, err := r.Reconcile(t.Context(), request("github")); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	assertNoCheck(t, r, "github")
}

func TestOnCheckDeleted(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 13, 12, 0, 0, 0, time.UTC)
	r := newTestReconciler(t, now, newFakeHTTP(), &fakeLDAP{})
	q := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[reconcile.Request]())
	t.Cleanup(q.ShutDown)

	r.onCheckDeleted(t.Context(), event.DeleteEvent{Object: newCheck("github", "github")}, q)

	if q.Len() != 1 {
		t.Fatalf("queue length = %d, want 1", q.Len())
	}
	if wait := r.deleted.remaining("github", now); wait != recreateDelay {
		t.Fatalf("remaining = %s, want %s", wait, recreateDelay)
	}
}

func TestMapTokenExchangeProvider(t *testing.T) {
	t.Parallel()

	got := mapTokenExchangeProvider(t.Context(), pinnedTokenExchangeProvider("ci", 1))
	if len(got) != 1 || got[0].Name != "tokenexchangeprovider.ci" {
		t.Fatalf("requests = %v, want tokenexchangeprovider.ci", got)
	}
}

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) set(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = now
}

func request(name string) reconcile.Request {
	return reconcile.Request{NamespacedName: types.NamespacedName{Name: name}}
}

func assertNoCheck(t *testing.T, r *Reconciler, name string) {
	t.Helper()
	err := r.client.Get(t.Context(), types.NamespacedName{Name: name}, &DexProviderCheck{})
	if !apierrors.IsNotFound(err) {
		t.Fatalf("check %s: want NotFound, got %v", name, err)
	}
}

func newTokenExchangeCheck(providerName string) *DexProviderCheck {
	check := newCheck(tokenExchangeCheckName(providerName), providerName)
	check.Spec.ProviderKind = providerKindTokenExchange
	check.Spec.InitiatorType = initiatorSystem
	return check
}

// pinnedTokenExchangeProvider is a TokenExchangeProvider with keys in spec.keys.jwks, which the
// check reads no network for.
func pinnedTokenExchangeProvider(name string, generation int64, conditions ...map[string]any) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": name},
		"spec": map[string]any{
			"issuer": "https://issuer.example.com",
			"keys": map[string]any{
				"jwks": map[string]any{"keys": []any{map[string]any{"kty": "RSA", "n": "AQAB", "e": "AQAB"}}},
			},
		},
	}}
	u.SetGroupVersionKind(controller.TokenExchangeProviderGVK)
	u.SetGeneration(generation)
	setConditions(u, conditions...)
	return u
}

func readyCondition(generation int64) map[string]any {
	return map[string]any{
		"type": "Ready", "status": "True", "reason": "ConnectorReady",
		"observedGeneration": generation, "lastTransitionTime": "2026-08-13T12:00:00Z",
	}
}

func setConditions(u *unstructured.Unstructured, conditions ...map[string]any) {
	items := make([]any, 0, len(conditions))
	for _, cond := range conditions {
		items = append(items, cond)
	}
	_ = unstructured.SetNestedSlice(u.Object, items, "status", "conditions")
}
