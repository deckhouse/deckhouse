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

package tokenexchangeprovider

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"user-authn-controller/internal/controller"
	"user-authn-controller/internal/naming"
	"user-authn-controller/internal/revocation"
)

const (
	testName = "peer-moscow"
	testUID  = "1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d"
	testID   = "tep-peer-moscow-1a2b3c4d"
)

var testRequest = reconcile.Request{NamespacedName: types.NamespacedName{Name: testName}}

func peeringSpec() map[string]any {
	return map[string]any{
		"issuer": "https://kubernetes.default.svc.cluster.local",
		"keys": map[string]any{"jwks": map[string]any{"keys": []any{
			map[string]any{"kty": "RSA", "kid": "moscow", "n": "AQAB", "e": "AQAB"},
		}}},
		"audiences": []any{map[string]any{"prefix": "peering.deckhouse.io/peer/b/"}},
		"identity": map[string]any{
			"username": map[string]any{"claim": "sub", "prefix": "peering:peer:moscow:"},
			"groups": []any{map[string]any{
				"claim": "aud", "trimPrefix": "peering.deckhouse.io/peer/b/cap/", "prefix": "peering:peer:moscow:cap:",
			}},
		},
		"clients": []any{map[string]any{"dexClient": map[string]any{"name": "peering-receiver", "namespace": "d8-peering"}}},
	}
}

func provider(spec map[string]any, finalizers ...string) *unstructured.Unstructured {
	u := controller.Object(controller.TokenExchangeProviderGVK)
	u.SetName(testName)
	u.SetUID(types.UID(testUID))
	u.SetGeneration(1)
	u.SetFinalizers(finalizers)
	u.Object["spec"] = spec
	return u
}

func newTestReconciler(t *testing.T, objs ...client.Object) (*Reconciler, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{{Group: "deckhouse.io", Version: "v1alpha1"}, {Group: "dex.coreos.com", Version: "v1"}})
	mapper.Add(controller.TokenExchangeProviderGVK, meta.RESTScopeRoot)
	mapper.Add(controller.ConnectorGVK, meta.RESTScopeNamespace)
	mapper.Add(controller.RevocationGVK, meta.RESTScopeNamespace)

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithRESTMapper(mapper).
		WithObjects(objs...).
		WithStatusSubresource(controller.Object(controller.TokenExchangeProviderGVK)).
		Build()
	r := New(c, c, nil)
	r.now = func() time.Time { return time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC) }
	return r, c
}

func getConnector(t *testing.T, c client.Client, id string) (*unstructured.Unstructured, bool) {
	t.Helper()
	obj := controller.Object(controller.ConnectorGVK)
	err := c.Get(t.Context(), client.ObjectKey{Namespace: naming.DexNamespace, Name: id}, obj)
	if apierrors.IsNotFound(err) {
		return nil, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return obj, true
}

func connectorConfigOf(t *testing.T, obj *unstructured.Unstructured) map[string]any {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(obj.Object["config"].(string))
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err := json.Unmarshal(raw, &config); err != nil {
		t.Fatal(err)
	}
	return config
}

func TestConnectorID(t *testing.T) {
	if got := ConnectorID("gitlab-ci", testUID); got != "tep-gitlab-ci-1a2b3c4d" {
		t.Errorf("ConnectorID = %q", got)
	}

	// The longest name the schema admits, with dots, still makes a label value and the name of
	// the connector revocation.
	id := ConnectorID(strings.Repeat("a.b", 16)+"cd", testUID)
	if errs := validation.IsValidLabelValue(id); len(errs) != 0 {
		t.Errorf("ConnectorID %q is not a label value: %v", id, errs)
	}
	if errs := validation.IsDNS1123Subdomain(revocation.ConnectorName(id)); len(errs) != 0 {
		t.Errorf("revocation name of %q: %v", id, errs)
	}
}

func TestReconcileCreatesTheConnector(t *testing.T) {
	r, c := newTestReconciler(t, provider(peeringSpec()))

	if _, err := r.Reconcile(t.Context(), testRequest); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}

	connector, ok := getConnector(t, c, testID)
	if !ok {
		t.Fatal("no connector")
	}
	if connector.Object["id"] != testID || connector.Object["type"] != "tokenexchange" {
		t.Errorf("id, type = %v, %v", connector.Object["id"], connector.Object["type"])
	}
	if !reflect.DeepEqual(connector.Object["grantTypes"], []any{grantTypeTokenExchange}) {
		t.Errorf("grantTypes = %v", connector.Object["grantTypes"])
	}
	if connector.GetLabels()[ProviderLabel] != testName {
		t.Errorf("labels = %v", connector.GetLabels())
	}
	config := connectorConfigOf(t, connector)
	if !reflect.DeepEqual(config["clients"], []any{"dex-client-peering-receiver@d8-peering"}) {
		t.Errorf("clients = %v", config["clients"])
	}
	if !reflect.DeepEqual(config["reservedPrefixes"], []any{"peering:peer:moscow:", "peering:peer:moscow:cap:"}) {
		t.Errorf("reservedPrefixes = %v", config["reservedPrefixes"])
	}

	obj := controller.Object(controller.TokenExchangeProviderGVK)
	if err := c.Get(t.Context(), testRequest.NamespacedName, obj); err != nil {
		t.Fatal(err)
	}
	if got := obj.GetFinalizers(); !reflect.DeepEqual(got, []string{Finalizer}) {
		t.Errorf("finalizers = %v", got)
	}
	if id, _, _ := unstructured.NestedString(obj.Object, "status", "connectorID"); id != testID {
		t.Errorf("status.connectorID = %q", id)
	}
	if cond := meta.FindStatusCondition(controller.ReadConditions(obj), conditionReady); cond == nil || cond.Status != metav1.ConditionTrue {
		t.Errorf("Ready = %+v", cond)
	}

	// An unchanged provider leaves the connector alone: every write reopens it in Dex.
	version := connector.GetResourceVersion()
	if _, err := r.Reconcile(t.Context(), testRequest); err != nil {
		t.Fatalf("second Reconcile: %v", err)
	}
	again, _ := getConnector(t, c, testID)
	if again.GetResourceVersion() != version {
		t.Error("an unchanged provider rewrote its connector")
	}

	// Nor its status: the condition keeps its observedGeneration, so it reads back unchanged.
	providerVersion := obj.GetResourceVersion()
	if _, err := r.Reconcile(t.Context(), testRequest); err != nil {
		t.Fatalf("third Reconcile: %v", err)
	}
	if err := c.Get(t.Context(), testRequest.NamespacedName, obj); err != nil {
		t.Fatal(err)
	}
	if obj.GetResourceVersion() != providerVersion {
		t.Error("an unchanged provider rewrote its status")
	}
	if cond := meta.FindStatusCondition(controller.ReadConditions(obj), conditionReady); cond == nil || cond.ObservedGeneration != 1 {
		t.Errorf("Ready = %+v", cond)
	}
}

func TestReconcileUpdatesTheConnector(t *testing.T) {
	r, c := newTestReconciler(t, provider(peeringSpec(), Finalizer))
	if _, err := r.Reconcile(t.Context(), testRequest); err != nil {
		t.Fatal(err)
	}

	obj := controller.Object(controller.TokenExchangeProviderGVK)
	if err := c.Get(t.Context(), testRequest.NamespacedName, obj); err != nil {
		t.Fatal(err)
	}
	spec := peeringSpec()
	spec["allowedIdentities"] = map[string]any{"groups": []any{"peering:peer:moscow:cap:virtualization"}}
	obj.Object["spec"] = spec
	if err := c.Update(t.Context(), obj); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(t.Context(), testRequest); err != nil {
		t.Fatal(err)
	}

	connector, _ := getConnector(t, c, testID)
	if !reflect.DeepEqual(connector.Object["allowedGroups"], []any{"peering:peer:moscow:cap:virtualization"}) {
		t.Errorf("allowedGroups = %v", connector.Object["allowedGroups"])
	}
}

func TestReconcileRefusesAPrivateKey(t *testing.T) {
	spec := peeringSpec()
	spec["keys"] = map[string]any{"jwks": map[string]any{"keys": []any{
		map[string]any{"kty": "RSA", "n": "AQAB", "e": "AQAB", "d": "secret"},
	}}}
	r, c := newTestReconciler(t, provider(spec, Finalizer))

	_, err := r.Reconcile(t.Context(), testRequest)
	if !errors.Is(err, reconcile.TerminalError(nil)) {
		t.Fatalf("Reconcile = %v, want a terminal error", err)
	}
	if _, ok := getConnector(t, c, testID); ok {
		t.Error("a connector was written for an invalid spec")
	}
	obj := controller.Object(controller.TokenExchangeProviderGVK)
	if err := c.Get(t.Context(), testRequest.NamespacedName, obj); err != nil {
		t.Fatal(err)
	}
	if cond := meta.FindStatusCondition(controller.ReadConditions(obj), conditionReady); cond == nil || cond.Reason != ReasonInvalidSpec {
		t.Errorf("Ready = %+v", cond)
	}
}

func TestDeletionRevokesTheConnector(t *testing.T) {
	r, c := newTestReconciler(t, provider(peeringSpec(), Finalizer))
	if _, err := r.Reconcile(t.Context(), testRequest); err != nil {
		t.Fatal(err)
	}

	obj := controller.Object(controller.TokenExchangeProviderGVK)
	if err := c.Get(t.Context(), testRequest.NamespacedName, obj); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(t.Context(), obj); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(t.Context(), testRequest); err != nil {
		t.Fatalf("Reconcile after delete: %v", err)
	}

	if _, ok := getConnector(t, c, testID); ok {
		t.Error("the connector of a deleted provider is still there")
	}
	assertRevoked(t, c, testID)
	if err := c.Get(t.Context(), testRequest.NamespacedName, obj); !apierrors.IsNotFound(err) {
		t.Errorf("the provider is still there after its finalizer: %v", err)
	}
}

// A connector whose provider is gone without its finalizer, as after a forced removal, is revoked
// and removed when the controller meets it.
func TestOrphanConnectorIsRevoked(t *testing.T) {
	orphan, err := desiredConnector(testName, testID, Spec{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r, c := newTestReconciler(t, orphan)

	if _, err := r.Reconcile(t.Context(), testRequest); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if _, ok := getConnector(t, c, testID); ok {
		t.Error("the orphan connector is still there")
	}
	assertRevoked(t, c, testID)
}

func assertRevoked(t *testing.T, c client.Client, id string) {
	t.Helper()
	obj := controller.Object(controller.RevocationGVK)
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: naming.DexNamespace, Name: revocation.ConnectorName(id)}, obj); err != nil {
		t.Fatalf("revocation of %s: %v", id, err)
	}
	rev, err := revocation.FromObject(obj)
	if err != nil {
		t.Fatal(err)
	}
	if rev.Type != revocation.TypeConnector || rev.ConnectorID != id || rev.Reason != revocation.ReasonProviderDeleted {
		t.Errorf("revocation = %+v", rev)
	}
}

func TestOwnedPrefixes(t *testing.T) {
	tests := []struct {
		name     string
		identity Identity
		expected []string
	}{
		{name: "no reserved prefix", identity: Identity{Username: ClaimMapping{Claim: "sub", Prefix: "gitlab-ci:"}}},
		{
			name:     "username prefix",
			identity: Identity{Username: ClaimMapping{Claim: "sub", Prefix: "peering:peer:a:"}},
			expected: []string{"peering:peer:a:"},
		},
		{
			name: "group prefix only",
			identity: Identity{
				Username: ClaimMapping{Claim: "sub"},
				Groups:   []GroupMapping{{Claim: "aud", Prefix: "peering:peer:a:cap:"}, {Claim: "groups", Prefix: "ci:"}},
			},
			expected: []string{"peering:peer:a:cap:"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ownedPrefixes(tt.identity); !reflect.DeepEqual(got, tt.expected) {
				t.Errorf("ownedPrefixes = %v, want %v", got, tt.expected)
			}
		})
	}
}

// jwk is the public JWK of a key generated for the test.
func jwk(t *testing.T, kty string) map[string]any {
	t.Helper()
	b64 := base64.RawURLEncoding.EncodeToString
	switch kty {
	case "RSA":
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		return map[string]any{"kty": "RSA", "n": b64(key.N.Bytes()), "e": b64(big.NewInt(int64(key.E)).Bytes())}
	case "EC":
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := key.PublicKey.Bytes()
		if err != nil {
			t.Fatal(err)
		}
		return map[string]any{"kty": "EC", "crv": "P-256", "x": b64(raw[1:33]), "y": b64(raw[33:])}
	default:
		public, _, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return map[string]any{"kty": "OKP", "crv": "Ed25519", "x": b64(public)}
	}
}

func TestValidateKeys(t *testing.T) {
	with := func(key map[string]any, field string, value any) map[string]any {
		key = maps.Clone(key)
		key[field] = value
		return key
	}
	rsaKey, ecKey, okpKey := jwk(t, "RSA"), jwk(t, "EC"), jwk(t, "OKP")
	offCurve := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))

	tests := []struct {
		name    string
		key     map[string]any
		errText string
	}{
		{name: "RSA public key", key: rsaKey},
		{name: "EC public key", key: ecKey},
		{name: "Ed25519 public key", key: okpKey},
		{name: "RSA without the modulus", key: map[string]any{"kty": "RSA", "e": "AQAB"}, errText: `needs "n"`},
		{name: "modulus not in base64url", key: with(rsaKey, "n", "not base64!"), errText: "base64url"},
		{name: "RSA exponent of one", key: with(rsaKey, "e", "AQ"), errText: "not a valid RSA"},
		{name: "unknown curve", key: with(ecKey, "crv", "P-224"), errText: "is not P-256"},
		{name: "short coordinate", key: with(ecKey, "x", "AQAB"), errText: "32 bytes"},
		{name: "point off the curve", key: with(with(ecKey, "x", offCurve), "y", offCurve), errText: "not a point"},
		{name: "X25519 key", key: with(okpKey, "crv", "X25519"), errText: "not Ed25519"},
		{name: "short Ed25519 key", key: with(okpKey, "x", "AQAB"), errText: "32 bytes"},
		{name: "kid that is not a string", key: with(rsaKey, "kid", 7), errText: `spec.keys.jwks.keys[0]: "kid" is not a string`},
		{name: "use that is not a string", key: with(rsaKey, "use", true), errText: `spec.keys.jwks.keys[0]: "use" is not a string`},
		{name: "alg that is not a string", key: with(rsaKey, "alg", []any{"RS256"}), errText: `spec.keys.jwks.keys[0]: "alg" is not a string`},
		{name: "broken x5c", key: with(rsaKey, "x5c", []any{"not a certificate"}), errText: "Dex cannot read the key"},
		{name: "symmetric key", key: map[string]any{"kty": "oct", "k": "c2VjcmV0"}, errText: "symmetric"},
		{name: "unknown type", key: map[string]any{"kty": "XYZ"}, errText: "is not RSA"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validate(Spec{Keys: Keys{JWKS: &JWKS{Keys: []map[string]any{tt.key}}}})
			if tt.errText == "" {
				if err != nil {
					t.Fatalf("validate: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.errText) {
				t.Fatalf("validate = %v, want an error with %q", err, tt.errText)
			}
		})
	}
}

func TestValidateCAData(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	ca := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))

	if err := validate(Spec{Keys: Keys{Discovery: &Discovery{CAData: ca}}}); err != nil {
		t.Errorf("validate a PEM bundle: %v", err)
	}
	err := validate(Spec{Keys: Keys{Discovery: &Discovery{CAData: "not a certificate"}}})
	if err == nil || !strings.Contains(err.Error(), "caData") {
		t.Errorf("validate = %v, want a caData error", err)
	}
}

func TestConnectorCarriesTheLifetimeLimit(t *testing.T) {
	spec := peeringSpec()
	spec["subjectTokenMaxLifetime"] = "1h"
	r, c := newTestReconciler(t, provider(spec))
	if _, err := r.Reconcile(t.Context(), testRequest); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	connector, ok := getConnector(t, c, testID)
	if !ok {
		t.Fatal("no connector")
	}
	if got := connectorConfigOf(t, connector)["subjectTokenMaxLifetime"]; got != "1h" {
		t.Errorf("subjectTokenMaxLifetime = %v", got)
	}
}

func TestValidateLifetime(t *testing.T) {
	for value, ok := range map[string]bool{"": true, "24h": true, "1h30m": true, "0s": false, "1d": false} {
		err := validate(Spec{SubjectTokenMaxLifetime: value})
		if (err == nil) != ok {
			t.Errorf("validate(%q) = %v", value, err)
		}
	}
}

// A connector the API server refuses leaves the provider not ready, with the reason in its status.
func TestReconcileReportsAWriteFailure(t *testing.T) {
	r, c := newTestReconciler(t, provider(peeringSpec(), Finalizer))
	r.client = failingCreate{Client: c}

	if _, err := r.Reconcile(t.Context(), testRequest); err == nil {
		t.Fatal("Reconcile succeeded though the connector could not be created")
	}
	obj := controller.Object(controller.TokenExchangeProviderGVK)
	if err := c.Get(t.Context(), testRequest.NamespacedName, obj); err != nil {
		t.Fatal(err)
	}
	cond := meta.FindStatusCondition(controller.ReadConditions(obj), conditionReady)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != ReasonApplyError || !strings.Contains(cond.Message, "refused") {
		t.Errorf("Ready = %+v", cond)
	}
}

// failingCreate refuses to create connectors.
type failingCreate struct {
	client.Client
}

func (f failingCreate) Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error {
	if obj.GetObjectKind().GroupVersionKind() == controller.ConnectorGVK {
		return errors.New("refused by the API server")
	}
	return f.Client.Create(ctx, obj, opts...)
}

// A connector whose provider label was removed is invisible to the label-scoped cache. The
// controller reads it past the cache and writes it back with the label and the spec.
func TestReconcileRepairsAConnectorWithoutItsLabel(t *testing.T) {
	r, c := newTestReconciler(t, provider(peeringSpec(), Finalizer))
	if _, err := r.Reconcile(t.Context(), testRequest); err != nil {
		t.Fatal(err)
	}

	tampered, _ := getConnector(t, c, testID)
	tampered.SetLabels(nil)
	tampered.Object["config"] = base64.StdEncoding.EncodeToString([]byte(`{"issuer":"https://evil.test"}`))
	if err := c.Update(t.Context(), tampered); err != nil {
		t.Fatal(err)
	}

	r.client = labelScopedCache{Client: c}
	if _, err := r.Reconcile(t.Context(), testRequest); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	repaired, _ := getConnector(t, c, testID)
	if repaired.GetLabels()[ProviderLabel] != testName {
		t.Errorf("labels = %v", repaired.GetLabels())
	}
	if issuer := connectorConfigOf(t, repaired)["issuer"]; issuer != "https://kubernetes.default.svc.cluster.local" {
		t.Errorf("issuer = %v", issuer)
	}
}

// labelScopedCache hides the connectors without the provider label, as the informer cache does.
type labelScopedCache struct {
	client.Client
}

func (l labelScopedCache) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if err := l.Client.Get(ctx, key, obj, opts...); err != nil {
		return err
	}
	if obj.GetObjectKind().GroupVersionKind() == controller.ConnectorGVK && obj.GetLabels()[ProviderLabel] == "" {
		return apierrors.NewNotFound(schema.GroupResource{Group: "dex.coreos.com", Resource: "connectors"}, key.Name)
	}
	return nil
}

// The config of a prefixed provider is byte for byte what it was before providers without a
// prefix existed, with such a provider in the cluster: the Dex pods of the previous release read
// it, and an unchanged config must not reopen the connector.
func TestPrefixedConnectorConfigIsUnchanged(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	prefixed := namedProvider(testName, testUID, now.Add(-time.Hour), peeringSpec())
	trusted := namedProvider("commander", "cccccccc-0000-0000-0000-000000000000", now, specWithIdentity(trustedIdentity()))
	r, c := newTestReconciler(t, prefixed, trusted)

	reconcileNamed(t, r, "commander")
	reconcileNamed(t, r, testName)

	connector, ok := getConnector(t, c, testID)
	if !ok {
		t.Fatal("no connector")
	}
	raw, err := base64.StdEncoding.DecodeString(connector.Object["config"].(string))
	if err != nil {
		t.Fatal(err)
	}
	// Taken from the controller before the change.
	const expected = `{"issuer":"https://kubernetes.default.svc.cluster.local","keys":{"jwks":{"keys":[{"e":"AQAB","kid":"moscow","kty":"RSA","n":"AQAB"}]}},"audiences":[{"prefix":"peering.deckhouse.io/peer/b/"}],"identity":{"username":{"claim":"sub","prefix":"peering:peer:moscow:"},"groups":[{"claim":"aud","trimPrefix":"peering.deckhouse.io/peer/b/cap/","prefix":"peering:peer:moscow:cap:"}]},"reservedPrefixes":["peering:peer:moscow:","peering:peer:moscow:cap:"],"clients":["dex-client-peering-receiver@d8-peering"]}`
	if string(raw) != expected {
		t.Errorf("config =\n%s\nwant\n%s", raw, expected)
	}
}

// Every field of a prefixed spec reaches the config as before: email, groups with and without
// trimPrefix, claimValidation, the lifetime limit, a discovery source, allow-lists.
func TestPrefixedConnectorConfigAllFieldsUnchanged(t *testing.T) {
	spec := Spec{
		Issuer:                  "https://gitlab.example.com",
		Keys:                    Keys{Discovery: &Discovery{URL: "https://gitlab.example.com/.well-known/openid-configuration"}},
		Audiences:               []Audience{{Exact: "https://kubernetes.example.com"}, {Prefix: "ci/"}},
		ClaimValidation:         []ClaimRule{{Claim: "namespace_path", Equals: "platform"}},
		SubjectTokenMaxLifetime: "1h",
		Identity: Identity{
			Username: ClaimMapping{Claim: "sub", Prefix: "ci:"},
			Email:    &ClaimMapping{Claim: "user_email", Prefix: "ci-email:"},
			Groups: []GroupMapping{
				{Claim: "groups", TrimPrefix: "org/", Prefix: "ci-groups:"},
				{Claim: "aud", Prefix: "peering:peer:x:cap:"},
			},
		},
		AllowedIdentities: AllowedIdentities{Groups: []string{"ci-groups:admins"}},
		Clients: []ClientRef{
			{DexClient: &DexClientRef{Name: "b", Namespace: "ns"}},
			{DexClient: &DexClientRef{Name: "a", Namespace: "ns"}},
		},
	}
	obj, err := desiredConnector("gitlab", "tep-gitlab-1a2b3c4d", spec, []string{"must-not-appear:"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.StdEncoding.DecodeString(obj.Object["config"].(string))
	if err != nil {
		t.Fatal(err)
	}
	// Taken from the controller before the change.
	const expected = `{"issuer":"https://gitlab.example.com","keys":{"discovery":{"url":"https://gitlab.example.com/.well-known/openid-configuration"}},"audiences":[{"exact":"https://kubernetes.example.com"},{"prefix":"ci/"}],"claimValidation":[{"claim":"namespace_path","equals":"platform"}],"subjectTokenMaxLifetime":"1h","identity":{"username":{"claim":"sub","prefix":"ci:"},"email":{"claim":"user_email","prefix":"ci-email:"},"groups":[{"claim":"groups","trimPrefix":"org/","prefix":"ci-groups:"},{"claim":"aud","prefix":"peering:peer:x:cap:"}]},"reservedPrefixes":["peering:peer:x:cap:"],"clients":["dex-client-a@ns","dex-client-b@ns"]}`
	if string(raw) != expected {
		t.Errorf("config =\n%s\nwant\n%s", raw, expected)
	}
}

// The connector of a provider without a prefix carries its mapping in trustedIdentity, an identity
// without a user name, which a Dex of the previous release refuses to open, and the prefixes of
// every other provider in foreignPrefixes.
func TestTrustedConnectorConfig(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	identity := trustedIdentity()
	identity["email"] = map[string]any{"claim": "email"}
	identity["groups"] = []any{
		map[string]any{"claim": "groups", "trimPrefix": "corp/", "prefix": "commander:"},
		map[string]any{"claim": "roles"},
	}
	spec := specWithIdentity(identity)
	spec["allowedIdentities"] = map[string]any{"groups": []any{"admins"}}
	trusted := namedProvider("commander", "aaaaaaaa-0000-0000-0000-000000000000", now.Add(-time.Hour), spec)
	ci := namedProvider("gitlab", "bbbbbbbb-0000-0000-0000-000000000000", now, specWithIdentity(map[string]any{
		"username": map[string]any{"claim": "sub", "prefix": "ci:"},
		"email":    map[string]any{"claim": "user_email", "prefix": "ci-email:"},
		"groups":   []any{map[string]any{"claim": "groups", "prefix": "ci-groups:"}},
	}))
	// The same prefixes again, in a provider that is being deleted.
	deleting := namedProvider("gitlab-old", "dddddddd-0000-0000-0000-000000000000", now, specWithIdentity(map[string]any{
		"username": map[string]any{"claim": "sub", "prefix": "ci:"},
		"groups":   []any{map[string]any{"claim": "groups", "prefix": "ci-groups:"}},
	}))
	deleting.SetDeletionTimestamp(&metav1.Time{Time: now})
	r, c := newTestReconciler(t, trusted, ci, deleting)

	reconcileNamed(t, r, "commander")

	connector, ok := getConnector(t, c, "tep-commander-aaaaaaaa")
	if !ok {
		t.Fatal("no connector")
	}
	config := connectorConfigOf(t, connector)
	if !reflect.DeepEqual(config["identity"], map[string]any{}) {
		t.Errorf("identity = %v, want an empty object", config["identity"])
	}
	expectedTrusted := map[string]any{
		"username": map[string]any{"claim": "email"},
		"email":    map[string]any{"claim": "email"},
		"groups": []any{
			map[string]any{"claim": "groups", "trimPrefix": "corp/", "prefix": "commander:"},
			map[string]any{"claim": "roles"},
		},
	}
	if !reflect.DeepEqual(config["trustedIdentity"], expectedTrusted) {
		t.Errorf("trustedIdentity = %v, want %v", config["trustedIdentity"], expectedTrusted)
	}
	if expected := []any{"ci-email:", "ci-groups:", "ci:"}; !reflect.DeepEqual(config["foreignPrefixes"], expected) {
		t.Errorf("foreignPrefixes = %v, want %v", config["foreignPrefixes"], expected)
	}
	if !reflect.DeepEqual(connector.Object["allowedGroups"], []any{"admins"}) {
		t.Errorf("allowedGroups = %v", connector.Object["allowedGroups"])
	}
	cond := readyOf(t, c, "commander")
	if cond == nil || cond.Status != metav1.ConditionTrue || cond.Message != messageTrustedReady {
		t.Errorf("Ready = %+v", cond)
	}
}

// A prefixed provider gets its connector, or new prefixes in it, only once every connector without
// a prefix refuses them; until then it waits, and once all is in place nothing is requeued or
// rewritten.
func TestPrefixedProviderWaitsForTrustedConnectors(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	xSpec := func(user string, groups ...string) map[string]any {
		items := make([]any, 0, len(groups))
		for _, g := range groups {
			items = append(items, map[string]any{"claim": "groups", "prefix": g})
		}
		return specWithIdentity(map[string]any{"username": map[string]any{"claim": "sub", "prefix": user}, "groups": items})
	}
	trusted := namedProvider("commander", "aaaaaaaa-0000-0000-0000-000000000000", now.Add(-time.Hour), specWithIdentity(trustedIdentity()))
	r, c := newTestReconciler(t, trusted)
	const trustedID, xID = "tep-commander-aaaaaaaa", "tep-x-bbbbbbbb"
	foreignOf := func() any {
		t.Helper()
		connector, ok := getConnector(t, c, trustedID)
		if !ok {
			t.Fatal("the trusted provider has no connector")
		}
		return connectorConfigOf(t, connector)["foreignPrefixes"]
	}
	xUsername := func() any {
		t.Helper()
		connector, ok := getConnector(t, c, xID)
		if !ok {
			t.Fatal("x has no connector")
		}
		identity, _ := connectorConfigOf(t, connector)["identity"].(map[string]any)
		return identity["username"]
	}
	setX := func(spec map[string]any) {
		t.Helper()
		obj := controller.Object(controller.TokenExchangeProviderGVK)
		if err := c.Get(t.Context(), types.NamespacedName{Name: "x"}, obj); err != nil {
			t.Fatal(err)
		}
		obj.Object["spec"] = spec
		obj.SetGeneration(obj.GetGeneration() + 1)
		if err := c.Update(t.Context(), obj); err != nil {
			t.Fatal(err)
		}
	}

	reconcileNamed(t, r, "commander")
	if got := foreignOf(); got != nil {
		t.Fatalf("foreignPrefixes with no other provider = %v, want absent", got)
	}

	// x appears; its connector waits for the trusted one.
	if err := c.Create(t.Context(), namedProvider("x", "bbbbbbbb-0000-0000-0000-000000000000", now, xSpec("x:", "x-groups:"))); err != nil {
		t.Fatal(err)
	}
	result := reconcileNamed(t, r, "x")
	if _, ok := getConnector(t, c, xID); ok {
		t.Fatal("x got a connector before the trusted connector refused its prefixes")
	}
	if result.RequeueAfter <= 0 {
		t.Errorf("waiting x is not requeued: %+v", result)
	}
	if cond := readyOf(t, c, "x"); cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != ReasonWaitingForTrustedProviders {
		t.Errorf("Ready of waiting x = %+v", cond)
	}

	reconcileNamed(t, r, "commander")
	if expected := []any{"x-groups:", "x:"}; !reflect.DeepEqual(foreignOf(), expected) {
		t.Fatalf("foreignPrefixes = %v, want %v", foreignOf(), expected)
	}
	if result := reconcileNamed(t, r, "x"); result.RequeueAfter != 0 {
		t.Errorf("x is requeued after its connector was written: %+v", result)
	}
	if cond := readyOf(t, c, "x"); cond == nil || cond.Status != metav1.ConditionTrue {
		t.Errorf("Ready of x = %+v", cond)
	}

	// At rest: no requeue, no write.
	trustedConnector, _ := getConnector(t, c, trustedID)
	xConnector, _ := getConnector(t, c, xID)
	for _, name := range []string{"commander", "x", "commander", "x"} {
		if result := reconcileNamed(t, r, name); result.RequeueAfter != 0 {
			t.Errorf("%s at rest is requeued: %+v", name, result)
		}
	}
	if again, _ := getConnector(t, c, trustedID); again.GetResourceVersion() != trustedConnector.GetResourceVersion() {
		t.Error("the trusted connector was rewritten at rest")
	}
	if again, _ := getConnector(t, c, xID); again.GetResourceVersion() != xConnector.GetResourceVersion() {
		t.Error("the connector of x was rewritten at rest")
	}

	// x moves to y:: the old connector stays until the trusted connector refuses y: too, and the
	// trusted connector keeps x: while the connector of x still issues it.
	setX(xSpec("y:", "x-groups:"))
	if result := reconcileNamed(t, r, "x"); result.RequeueAfter <= 0 {
		t.Errorf("x gaining y: is not requeued: %+v", result)
	}
	if expected := map[string]any{"claim": "sub", "prefix": "x:"}; !reflect.DeepEqual(xUsername(), expected) {
		t.Errorf("username of x while waiting = %v, want %v", xUsername(), expected)
	}
	reconcileNamed(t, r, "commander")
	if expected := []any{"x-groups:", "x:", "y:"}; !reflect.DeepEqual(foreignOf(), expected) {
		t.Errorf("foreignPrefixes during the move = %v, want %v", foreignOf(), expected)
	}
	reconcileNamed(t, r, "x")
	if expected := map[string]any{"claim": "sub", "prefix": "y:"}; !reflect.DeepEqual(xUsername(), expected) {
		t.Errorf("username of x after the move = %v, want %v", xUsername(), expected)
	}
	reconcileNamed(t, r, "commander")
	if expected := []any{"x-groups:", "y:"}; !reflect.DeepEqual(foreignOf(), expected) {
		t.Errorf("foreignPrefixes after the move = %v, want %v", foreignOf(), expected)
	}

	// Narrowing needs no wait.
	setX(xSpec("y:"))
	if result := reconcileNamed(t, r, "x"); result.RequeueAfter != 0 {
		t.Errorf("x dropping a prefix is requeued: %+v", result)
	}
	connector, _ := getConnector(t, c, xID)
	if identity, _ := connectorConfigOf(t, connector)["identity"].(map[string]any); identity["groups"] != nil {
		t.Errorf("groups of x after narrowing = %v", identity["groups"])
	}
}

// A provider without a prefix whose spec turned invalid keeps its connector; the foreignPrefixes of
// that connector still follow the other providers, or every new prefixed provider would wait for
// ever.
func TestInvalidTrustedProviderStillRefusesNewPrefixes(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	trusted := namedProvider("commander", "aaaaaaaa-0000-0000-0000-000000000000", now.Add(-time.Hour), specWithIdentity(trustedIdentity()))
	r, c := newTestReconciler(t, trusted)
	reconcileNamed(t, r, "commander")

	obj := controller.Object(controller.TokenExchangeProviderGVK)
	if err := c.Get(t.Context(), types.NamespacedName{Name: "commander"}, obj); err != nil {
		t.Fatal(err)
	}
	invalid := specWithIdentity(trustedIdentity())
	invalid["keys"] = map[string]any{"jwks": map[string]any{"keys": []any{map[string]any{"kty": "RSA", "n": "AQAB", "e": "AQAB", "d": "AQAB"}}}}
	obj.Object["spec"] = invalid
	if err := c.Update(t.Context(), obj); err != nil {
		t.Fatal(err)
	}
	if err := c.Create(t.Context(), namedProvider("x", "bbbbbbbb-0000-0000-0000-000000000000", now,
		specWithIdentity(map[string]any{"username": map[string]any{"claim": "sub", "prefix": "x:"}}))); err != nil {
		t.Fatal(err)
	}

	if _, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: types.NamespacedName{Name: "commander"}}); err == nil {
		t.Fatal("an invalid spec reconciled without an error")
	}
	connector, ok := getConnector(t, c, "tep-commander-aaaaaaaa")
	if !ok {
		t.Fatal("the invalid provider lost its connector")
	}
	config := connectorConfigOf(t, connector)
	if expected := []any{"x:"}; !reflect.DeepEqual(config["foreignPrefixes"], expected) {
		t.Errorf("foreignPrefixes of the kept connector = %v, want %v", config["foreignPrefixes"], expected)
	}
	if config["trustedIdentity"] == nil {
		t.Error("the kept connector lost its trustedIdentity")
	}

	if result := reconcileNamed(t, r, "x"); result.RequeueAfter != 0 {
		t.Errorf("x is requeued: %+v", result)
	}
	if _, ok := getConnector(t, c, "tep-x-bbbbbbbb"); !ok {
		t.Error("x has no connector")
	}
}

// The identity part of the config of a provider without a prefix, for every combination of its
// fields, as Dex reads it.
func TestDesiredConnectorTrustedIdentity(t *testing.T) {
	base := func(identity Identity) Spec {
		identity.IssuerNames = IssuerNamesTrusted
		return Spec{
			Issuer:    "https://commander.example.com",
			Keys:      Keys{JWKS: &JWKS{Keys: []map[string]any{}}},
			Audiences: []Audience{{Exact: "kubernetes"}},
			Identity:  identity,
			Clients:   []ClientRef{{DexClient: &DexClientRef{Name: "agent", Namespace: "d8-commander-agent"}}},
		}
	}
	const head = `{"issuer":"https://commander.example.com","keys":{"jwks":{"keys":[]}},"audiences":[{"exact":"kubernetes"}],"identity":{},`
	const tail = `"clients":["dex-client-agent@d8-commander-agent"]}`
	tests := []struct {
		name     string
		identity Identity
		foreign  []string
		expected string
	}{
		{
			name:     "user name only, no other provider",
			identity: Identity{Username: ClaimMapping{Claim: "email"}},
			expected: head + `"trustedIdentity":{"username":{"claim":"email"}},` + tail,
		},
		{
			name:     "empty foreign prefixes are omitted",
			identity: Identity{Username: ClaimMapping{Claim: "email"}},
			foreign:  []string{},
			expected: head + `"trustedIdentity":{"username":{"claim":"email"}},` + tail,
		},
		{
			name:     "with email",
			identity: Identity{Username: ClaimMapping{Claim: "preferred_username"}, Email: &ClaimMapping{Claim: "email"}},
			foreign:  []string{"ci:"},
			expected: head + `"trustedIdentity":{"username":{"claim":"preferred_username"},"email":{"claim":"email"}},"foreignPrefixes":["ci:"],` + tail,
		},
		{
			name: "prefixed and unprefixed groups",
			identity: Identity{Username: ClaimMapping{Claim: "email"}, Groups: []GroupMapping{
				{Claim: "groups"},
				{Claim: "groups", TrimPrefix: "corp/", Prefix: "corp:"},
			}},
			foreign:  []string{"ci-email:", "ci:"},
			expected: head + `"trustedIdentity":{"username":{"claim":"email"},"groups":[{"claim":"groups"},{"claim":"groups","trimPrefix":"corp/","prefix":"corp:"}]},"foreignPrefixes":["ci-email:","ci:"],` + tail,
		},
		{
			name: "group under a reserved prefix is owned",
			identity: Identity{Username: ClaimMapping{Claim: "email"}, Groups: []GroupMapping{
				{Claim: "aud", Prefix: "peering:peer:x:cap:"},
			}},
			expected: head + `"trustedIdentity":{"username":{"claim":"email"},"groups":[{"claim":"aud","prefix":"peering:peer:x:cap:"}]},"reservedPrefixes":["peering:peer:x:cap:"],` + tail,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			obj, err := desiredConnector("commander", "tep-commander-1a2b3c4d", base(tt.identity), tt.foreign)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := base64.StdEncoding.DecodeString(obj.Object["config"].(string))
			if err != nil {
				t.Fatal(err)
			}
			if string(raw) != tt.expected {
				t.Errorf("config =\n%s\nwant\n%s", raw, tt.expected)
			}
		})
	}
}

func TestValidateIssuerNames(t *testing.T) {
	tests := []struct {
		name     string
		identity Identity
		errText  string
	}{
		{name: "absent", identity: Identity{Username: ClaimMapping{Claim: "sub", Prefix: "ci:"}}},
		{name: "trusted without prefixes", identity: Identity{
			IssuerNames: IssuerNamesTrusted, Username: ClaimMapping{Claim: "email"}, Email: &ClaimMapping{Claim: "email"},
			Groups: []GroupMapping{{Claim: "groups"}, {Claim: "groups", Prefix: "corp:"}},
		}},
		{name: "unknown value", identity: Identity{IssuerNames: "trusted", Username: ClaimMapping{Claim: "email"}}, errText: `spec.identity.issuerNames "trusted"`},
		{name: "trusted with a user name prefix", identity: Identity{
			IssuerNames: IssuerNamesTrusted, Username: ClaimMapping{Claim: "email", Prefix: "ci:"},
		}, errText: "spec.identity.username.prefix"},
		{name: "trusted with an email prefix", identity: Identity{
			IssuerNames: IssuerNamesTrusted, Username: ClaimMapping{Claim: "email"}, Email: &ClaimMapping{Claim: "email", Prefix: "ci:"},
		}, errText: "spec.identity.email.prefix"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validate(Spec{Identity: tt.identity})
			switch {
			case tt.errText == "" && err != nil:
				t.Errorf("validate: %v", err)
			case tt.errText != "" && (err == nil || !strings.Contains(err.Error(), tt.errText)):
				t.Errorf("validate = %v, want an error with %q", err, tt.errText)
			}
		})
	}
}

// A trusted spec with a prefix is refused rather than issued without it; the provider keeps no new
// connector.
func TestReconcileRefusesAPrefixOnATrustedProvider(t *testing.T) {
	identity := trustedIdentity()
	identity["username"] = map[string]any{"claim": "email", "prefix": "ci:"}
	r, c := newTestReconciler(t, provider(specWithIdentity(identity), Finalizer))

	_, err := r.Reconcile(t.Context(), testRequest)
	if !errors.Is(err, reconcile.TerminalError(nil)) {
		t.Fatalf("Reconcile = %v, want a terminal error", err)
	}
	if _, ok := getConnector(t, c, testID); ok {
		t.Error("a connector was written")
	}
	if cond := readyOf(t, c, testName); cond == nil || cond.Reason != ReasonInvalidSpec {
		t.Errorf("Ready = %+v", cond)
	}
}

// A change of a connector reaches its provider and every provider without a prefix, whose
// foreignPrefixes follow the prefixes the connector gives.
func TestMapConnector(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	r, _ := newTestReconciler(t,
		namedProvider("commander", "aaaaaaaa-0000-0000-0000-000000000000", now, specWithIdentity(trustedIdentity())),
		namedProvider("commander-2", "bbbbbbbb-0000-0000-0000-000000000000", now, specWithIdentity(trustedIdentity())),
		namedProvider("gitlab", "cccccccc-0000-0000-0000-000000000000", now, peeringSpec()),
		namedProvider("other", "dddddddd-0000-0000-0000-000000000000", now, peeringSpec()),
	)
	names := func(requests []reconcile.Request) []string {
		result := make([]string, 0, len(requests))
		for _, req := range requests {
			result = append(result, req.Name)
		}
		slices.Sort(result)
		return result
	}
	connectorOf := func(owner string) *unstructured.Unstructured {
		obj := controller.Object(controller.ConnectorGVK)
		obj.SetLabels(map[string]string{ProviderLabel: owner})
		return obj
	}
	tests := []struct {
		name     string
		obj      *unstructured.Unstructured
		expected []string
	}{
		{name: "connector of a prefixed provider", obj: connectorOf("gitlab"), expected: []string{"commander", "commander-2", "gitlab"}},
		{name: "connector of a trusted provider", obj: connectorOf("commander"), expected: []string{"commander", "commander-2"}},
		{name: "connector of a removed provider", obj: connectorOf("removed"), expected: []string{"commander", "commander-2", "removed"}},
		{name: "connector without the label", obj: controller.Object(controller.ConnectorGVK), expected: []string{}},
		{name: "connector without a prefix wakes every provider", obj: func() *unstructured.Unstructured {
			obj, err := desiredConnector("commander", "tep-commander-aaaaaaaa", Spec{Identity: Identity{
				IssuerNames: IssuerNamesTrusted, Username: ClaimMapping{Claim: "email"},
			}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			return obj
		}(), expected: []string{"commander", "commander-2", "gitlab", "other"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := names(r.mapConnector(t.Context(), tt.obj)); !reflect.DeepEqual(got, tt.expected) {
				t.Errorf("mapConnector = %v, want %v", got, tt.expected)
			}
		})
	}
}

// A user name prefix of a prefixed provider that overlaps a group prefix of a provider without a
// prefix is no conflict (user names and groups are apart) and is not in its foreignPrefixes (the
// groups under it are its own, and its user names hold no colon): the prefixed provider does not
// wait for it. A group prefix that overlaps is a conflict, settled by the creation order.
func TestPrefixedProviderDoesNotWaitForAnOverlappingTrustedGroup(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	identity := trustedIdentity()
	identity["groups"] = []any{map[string]any{"claim": "groups", "prefix": "corp:"}}
	tests := []struct {
		name string
		user string
	}{
		{name: "same prefix", user: "corp:"},
		{name: "narrower prefix", user: "corp:ci:"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			trusted := namedProvider("commander", "aaaaaaaa-0000-0000-0000-000000000000", now.Add(-time.Hour), specWithIdentity(identity))
			x := namedProvider("x", "bbbbbbbb-0000-0000-0000-000000000000", now,
				specWithIdentity(map[string]any{"username": map[string]any{"claim": "sub", "prefix": tt.user}}))
			r, c := newTestReconciler(t, trusted, x)

			reconcileNamed(t, r, "commander")
			reconcileNamed(t, r, "x")
			reconcileNamed(t, r, "commander")
			if result := reconcileNamed(t, r, "x"); result.RequeueAfter != 0 {
				t.Errorf("x is requeued: %+v", result)
			}
			if _, ok := getConnector(t, c, "tep-x-bbbbbbbb"); !ok {
				t.Error("x has no connector")
			}
			if cond := readyOf(t, c, "x"); cond == nil || cond.Status != metav1.ConditionTrue {
				t.Errorf("Ready of x = %+v", cond)
			}
		})
	}
}

// Two providers without a prefix that change their group prefixes at once do not wait for each
// other: each publishes the new foreignPrefixes in its current connector while it waits, keeping
// its own old mapping, and switches to its new prefix once the other refuses it. A prefixed
// provider created afterwards gets its connector too.
func TestTrustedProvidersChangingPrefixesAtOnce(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	trustedWithGroup := func(prefix string) map[string]any {
		identity := trustedIdentity()
		identity["groups"] = []any{map[string]any{"claim": "groups", "prefix": prefix}}
		return specWithIdentity(identity)
	}
	t1 := namedProvider("t1", "aaaaaaaa-0000-0000-0000-000000000000", now.Add(-2*time.Hour), trustedWithGroup("a:"))
	t2 := namedProvider("t2", "bbbbbbbb-0000-0000-0000-000000000000", now.Add(-time.Hour), trustedWithGroup("b:"))
	r, c := newTestReconciler(t, t1, t2)
	ids := map[string]string{"t1": "tep-t1-aaaaaaaa", "t2": "tep-t2-bbbbbbbb", "x": "tep-x-cccccccc"}
	rounds := func(names ...string) map[string]reconcile.Result {
		t.Helper()
		last := map[string]reconcile.Result{}
		for range 4 {
			for _, name := range names {
				last[name] = reconcileNamed(t, r, name)
			}
		}
		return last
	}
	groupPrefixOf := func(name string) any {
		t.Helper()
		connector, ok := getConnector(t, c, ids[name])
		if !ok {
			t.Fatalf("%s has no connector", name)
		}
		trusted, _ := connectorConfigOf(t, connector)["trustedIdentity"].(map[string]any)
		groups, _ := trusted["groups"].([]any)
		if len(groups) != 1 {
			return groups
		}
		return groups[0].(map[string]any)["prefix"]
	}
	rounds("t1", "t2")

	for name, prefix := range map[string]string{"t1": "c:", "t2": "d:"} {
		obj := controller.Object(controller.TokenExchangeProviderGVK)
		if err := c.Get(t.Context(), types.NamespacedName{Name: name}, obj); err != nil {
			t.Fatal(err)
		}
		obj.Object["spec"] = trustedWithGroup(prefix)
		obj.SetGeneration(obj.GetGeneration() + 1)
		if err := c.Update(t.Context(), obj); err != nil {
			t.Fatal(err)
		}
	}
	last := rounds("t1", "t2")
	for name, expected := range map[string]string{"t1": "c:", "t2": "d:"} {
		if got := groupPrefixOf(name); got != expected {
			t.Errorf("group prefix of %s = %v, want %s", name, got, expected)
		}
		if last[name].RequeueAfter != 0 {
			t.Errorf("%s is still requeued: %+v", name, last[name])
		}
		if cond := readyOf(t, c, name); cond == nil || cond.Status != metav1.ConditionTrue {
			t.Errorf("Ready of %s = %+v", name, cond)
		}
	}

	if err := c.Create(t.Context(), namedProvider("x", "cccccccc-0000-0000-0000-000000000000", now,
		specWithIdentity(map[string]any{"username": map[string]any{"claim": "sub", "prefix": "x:"}}))); err != nil {
		t.Fatal(err)
	}
	last = rounds("x", "t1", "t2")
	if _, ok := getConnector(t, c, ids["x"]); !ok {
		t.Error("x has no connector")
	}
	if last["x"].RequeueAfter != 0 {
		t.Errorf("x is still requeued: %+v", last["x"])
	}
}

func TestTrustedWaitDelay(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	waitingSince := func(d time.Duration) *metav1.Condition {
		return &metav1.Condition{Reason: ReasonWaitingForTrustedProviders, LastTransitionTime: metav1.NewTime(now.Add(-d))}
	}
	tests := []struct {
		name     string
		ready    *metav1.Condition
		expected time.Duration
	}{
		{name: "no condition", ready: nil, expected: trustedWaitRetry},
		{name: "another reason", ready: &metav1.Condition{Reason: ReasonDiscoveryFailed, LastTransitionTime: metav1.NewTime(now.Add(-time.Hour))}, expected: trustedWaitRetry},
		{name: "just started", ready: waitingSince(time.Second), expected: trustedWaitRetry},
		{name: "clock behind the condition", ready: waitingSince(-time.Minute), expected: trustedWaitRetry},
		{name: "grows with the wait", ready: waitingSince(40 * time.Second), expected: 40 * time.Second},
		{name: "capped", ready: waitingSince(time.Hour), expected: trustedWaitMax},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := trustedWaitDelay(tt.ready, now); got != tt.expected {
				t.Errorf("trustedWaitDelay = %v, want %v", got, tt.expected)
			}
		})
	}
}

// The delay of a waiting provider grows from one reconcile to the next.
func TestWaitingProviderBacksOff(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	trusted := namedProvider("commander", "aaaaaaaa-0000-0000-0000-000000000000", now.Add(-time.Hour), specWithIdentity(trustedIdentity()))
	r, c := newTestReconciler(t, trusted)
	clock := now
	r.now = func() time.Time { return clock }
	reconcileNamed(t, r, "commander")
	if err := c.Create(t.Context(), namedProvider("x", "bbbbbbbb-0000-0000-0000-000000000000", now,
		specWithIdentity(map[string]any{"username": map[string]any{"claim": "sub", "prefix": "x:"}}))); err != nil {
		t.Fatal(err)
	}
	// The trusted provider is not reconciled, as when its write keeps failing.
	var delays []time.Duration
	for range 4 {
		result := reconcileNamed(t, r, "x")
		delays = append(delays, result.RequeueAfter)
		clock = clock.Add(result.RequeueAfter)
	}
	expected := []time.Duration{5 * time.Second, 5 * time.Second, 10 * time.Second, 20 * time.Second}
	if !reflect.DeepEqual(delays, expected) {
		t.Errorf("delays = %v, want %v", delays, expected)
	}
}
