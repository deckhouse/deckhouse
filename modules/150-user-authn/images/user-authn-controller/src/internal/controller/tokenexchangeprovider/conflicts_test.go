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
	"reflect"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"user-authn-controller/internal/controller"
)

func TestOverlap(t *testing.T) {
	tests := []struct {
		a, b     string
		expected bool
	}{
		{"ci:", "ci:", true},
		{"ci:", "ci:a:", true},
		{"tep-a:", "tep-ab:", false},
		{"ci:", "gitlab:", false},
	}
	for _, tt := range tests {
		if got := overlap(tt.a, tt.b); got != tt.expected {
			t.Errorf("overlap(%q, %q) = %v, want %v", tt.a, tt.b, got, tt.expected)
		}
	}
}

func namedProvider(name, uid string, created time.Time, spec map[string]any) *unstructured.Unstructured {
	u := provider(spec, Finalizer)
	u.SetName(name)
	u.SetUID(types.UID(uid))
	u.SetCreationTimestamp(metav1.NewTime(created))
	return u
}

// Two providers that give the same names: the earlier one keeps them, the later one gets no
// connector until the earlier one is gone.
func TestPrefixConflict(t *testing.T) {
	now := time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)
	older := namedProvider("older", "aaaaaaaa-0000-0000-0000-000000000000", now.Add(-time.Hour), peeringSpec())
	newer := namedProvider("newer", "bbbbbbbb-0000-0000-0000-000000000000", now, peeringSpec())
	r, c := newTestReconciler(t, older, newer)

	for _, name := range []string{"older", "newer"} {
		if _, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: types.NamespacedName{Name: name}}); err != nil {
			t.Fatalf("Reconcile %s: %v", name, err)
		}
	}
	if _, ok := getConnector(t, c, "tep-older-aaaaaaaa"); !ok {
		t.Error("the earlier provider has no connector")
	}
	if _, ok := getConnector(t, c, "tep-newer-bbbbbbbb"); ok {
		t.Error("the later provider got a connector for names the earlier one gives")
	}
	got := controller.Object(controller.TokenExchangeProviderGVK)
	if err := c.Get(t.Context(), types.NamespacedName{Name: "newer"}, got); err != nil {
		t.Fatal(err)
	}
	if cond := meta.FindStatusCondition(controller.ReadConditions(got), conditionReady); cond == nil || cond.Reason != ReasonPrefixConflict {
		t.Errorf("Ready of the later provider = %+v", cond)
	}

	if err := c.Delete(t.Context(), older); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: types.NamespacedName{Name: "older"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: types.NamespacedName{Name: "newer"}}); err != nil {
		t.Fatal(err)
	}
	if _, ok := getConnector(t, c, "tep-newer-bbbbbbbb"); !ok {
		t.Error("the later provider got no connector after the earlier one was deleted")
	}
}

// A provider that lost its names for a while gets a connector of another ID back: the revocation of
// the first one refuses every token issued through it until it expires.
func TestConflictResolvedGetsANewConnectorID(t *testing.T) {
	now := time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)
	ciSpec := func(prefix string) map[string]any {
		spec := peeringSpec()
		spec["identity"] = map[string]any{"username": map[string]any{"claim": "sub", "prefix": prefix}}
		return spec
	}
	older := namedProvider("older", "aaaaaaaa-0000-0000-0000-000000000000", now.Add(-time.Hour), ciSpec("ci-a:"))
	newer := namedProvider("newer", "bbbbbbbb-0000-0000-0000-000000000000", now, ciSpec("ci-b:"))
	r, c := newTestReconciler(t, older, newer)
	reconcileName := func(name string) {
		t.Helper()
		if _, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: types.NamespacedName{Name: name}}); err != nil {
			t.Fatalf("Reconcile %s: %v", name, err)
		}
	}
	setPrefix := func(prefix string) {
		t.Helper()
		obj := controller.Object(controller.TokenExchangeProviderGVK)
		if err := c.Get(t.Context(), types.NamespacedName{Name: "older"}, obj); err != nil {
			t.Fatal(err)
		}
		obj.Object["spec"] = ciSpec(prefix)
		if err := c.Update(t.Context(), obj); err != nil {
			t.Fatal(err)
		}
	}
	reconcileName("older")
	reconcileName("newer")
	if _, ok := getConnector(t, c, "tep-newer-bbbbbbbb"); !ok {
		t.Fatal("newer has no connector")
	}

	setPrefix("ci-b:")
	reconcileName("newer")
	if _, ok := getConnector(t, c, "tep-newer-bbbbbbbb"); ok {
		t.Fatal("newer kept its connector in the conflict")
	}

	setPrefix("ci-a:")
	reconcileName("newer")
	got := controller.Object(controller.TokenExchangeProviderGVK)
	if err := c.Get(t.Context(), types.NamespacedName{Name: "newer"}, got); err != nil {
		t.Fatal(err)
	}
	id, _, _ := unstructured.NestedString(got.Object, "status", "connectorID")
	if id == "tep-newer-bbbbbbbb" || len(id) != len("tep-newer-bbbbbbbb") {
		t.Fatalf("connectorID after the conflict = %q, want a new one of the same length", id)
	}
	if _, ok := getConnector(t, c, id); !ok {
		t.Errorf("no connector %s", id)
	}
	if cond := meta.FindStatusCondition(controller.ReadConditions(got), conditionReady); cond == nil || cond.Status != metav1.ConditionTrue {
		t.Errorf("Ready = %+v", cond)
	}

	// The ID stays while its connector is not revoked.
	reconcileName("newer")
	if err := c.Get(t.Context(), types.NamespacedName{Name: "newer"}, got); err != nil {
		t.Fatal(err)
	}
	if again, _, _ := unstructured.NestedString(got.Object, "status", "connectorID"); again != id {
		t.Errorf("connectorID moved from %q to %q", id, again)
	}
}

// A provider whose spec turned invalid keeps its connector, but that connector still gives way when
// an earlier provider takes its names.
func TestInvalidSpecStillGivesWay(t *testing.T) {
	now := time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)
	ciSpec := func(prefix string) map[string]any {
		spec := peeringSpec()
		spec["identity"] = map[string]any{"username": map[string]any{"claim": "sub", "prefix": prefix}}
		return spec
	}
	older := namedProvider("older", "aaaaaaaa-0000-0000-0000-000000000000", now.Add(-time.Hour), ciSpec("ci-a:"))
	newer := namedProvider("newer", "bbbbbbbb-0000-0000-0000-000000000000", now, ciSpec("ci-b:"))
	r, c := newTestReconciler(t, older, newer)
	reconcileName := func(name string) error {
		_, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: types.NamespacedName{Name: name}})
		return err
	}
	update := func(name string, spec map[string]any) {
		t.Helper()
		obj := controller.Object(controller.TokenExchangeProviderGVK)
		if err := c.Get(t.Context(), types.NamespacedName{Name: name}, obj); err != nil {
			t.Fatal(err)
		}
		obj.Object["spec"] = spec
		if err := c.Update(t.Context(), obj); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"older", "newer"} {
		if err := reconcileName(name); err != nil {
			t.Fatal(err)
		}
	}

	// newer turns invalid: it keeps its connector with ci-b:.
	invalid := ciSpec("ci-b:")
	invalid["keys"] = map[string]any{"jwks": map[string]any{"keys": []any{map[string]any{"kty": "RSA", "n": "AQAB", "e": "AQAB", "d": "AQAB"}}}}
	update("newer", invalid)
	if err := reconcileName("newer"); err == nil {
		t.Fatal("an invalid spec reconciled without an error")
	}
	if _, ok := getConnector(t, c, "tep-newer-bbbbbbbb"); !ok {
		t.Fatal("newer lost its connector to an invalid spec")
	}

	// older takes ci-b:; newer gives way although its spec is invalid.
	update("older", ciSpec("ci-b:"))
	if err := reconcileName("older"); err != nil {
		t.Fatal(err)
	}
	if err := reconcileName("newer"); err != nil {
		t.Fatal(err)
	}
	if _, ok := getConnector(t, c, "tep-newer-bbbbbbbb"); ok {
		t.Error("newer kept a connector with the names of an earlier provider")
	}
	got := controller.Object(controller.TokenExchangeProviderGVK)
	if err := c.Get(t.Context(), types.NamespacedName{Name: "newer"}, got); err != nil {
		t.Fatal(err)
	}
	if cond := meta.FindStatusCondition(controller.ReadConditions(got), conditionReady); cond == nil || cond.Reason != ReasonPrefixConflict {
		t.Errorf("Ready = %+v", cond)
	}
}

// The mirror case: an earlier provider whose spec turned invalid keeps its connector, and a later
// one cannot take the names of that connector.
func TestLaterProviderCannotTakeTheNamesOfAnInvalidOne(t *testing.T) {
	now := time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)
	ciSpec := func(prefix string) map[string]any {
		spec := peeringSpec()
		spec["identity"] = map[string]any{"username": map[string]any{"claim": "sub", "prefix": prefix}}
		return spec
	}
	older := namedProvider("older", "aaaaaaaa-0000-0000-0000-000000000000", now.Add(-time.Hour), ciSpec("ci-a:"))
	newer := namedProvider("newer", "bbbbbbbb-0000-0000-0000-000000000000", now, ciSpec("ci-b:"))
	r, c := newTestReconciler(t, older, newer)
	reconcileName := func(name string) error {
		_, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: types.NamespacedName{Name: name}})
		return err
	}
	update := func(name string, spec map[string]any) {
		t.Helper()
		obj := controller.Object(controller.TokenExchangeProviderGVK)
		if err := c.Get(t.Context(), types.NamespacedName{Name: name}, obj); err != nil {
			t.Fatal(err)
		}
		obj.Object["spec"] = spec
		if err := c.Update(t.Context(), obj); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"older", "newer"} {
		if err := reconcileName(name); err != nil {
			t.Fatal(err)
		}
	}

	// older turns invalid with another prefix: its connector keeps ci-a:.
	invalid := ciSpec("ci-x:")
	invalid["keys"] = map[string]any{"jwks": map[string]any{"keys": []any{map[string]any{"kty": "RSA", "n": "AQAB", "e": "AQAB", "d": "AQAB"}}}}
	update("older", invalid)
	if err := reconcileName("older"); err == nil {
		t.Fatal("an invalid spec reconciled without an error")
	}
	if _, ok := getConnector(t, c, "tep-older-aaaaaaaa"); !ok {
		t.Fatal("older lost its connector")
	}

	// newer moves to ci-a:, the names the connector of older still gives.
	update("newer", ciSpec("ci-a:"))
	if err := reconcileName("newer"); err != nil {
		t.Fatal(err)
	}
	if _, ok := getConnector(t, c, "tep-newer-bbbbbbbb"); ok {
		t.Error("newer kept a connector with the names of the connector of older")
	}
}

// A connector ID written into the status that is not one of the provider's is not taken: the
// provider would overwrite the connector of another one.
func TestForeignConnectorIDInStatus(t *testing.T) {
	now := time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)
	ciSpec := func(prefix string) map[string]any {
		spec := peeringSpec()
		spec["identity"] = map[string]any{"username": map[string]any{"claim": "sub", "prefix": prefix}}
		return spec
	}
	victim := namedProvider("a", "aaaaaaaa-0000-0000-0000-000000000000", now.Add(-time.Hour), ciSpec("ci-a:"))
	evil := namedProvider("evil", "eeeeeeee-0000-0000-0000-000000000000", now, ciSpec("evil:"))
	evil.Object["status"] = map[string]any{"connectorID": "tep-a-aaaaaaaa"}
	r, c := newTestReconciler(t, victim, evil)
	for _, name := range []string{"a", "evil"} {
		if _, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: types.NamespacedName{Name: name}}); err != nil {
			t.Fatal(err)
		}
	}
	connector, ok := getConnector(t, c, "tep-a-aaaaaaaa")
	if !ok {
		t.Fatal("the connector of a is gone")
	}
	if connector.GetLabels()[ProviderLabel] != "a" {
		t.Errorf("the connector of a was taken over: labels %v", connector.GetLabels())
	}
	if _, ok := getConnector(t, c, "tep-evil-eeeeeeee"); !ok {
		t.Error("evil did not get a connector of its own")
	}
}

// Distinct prefixes, a shared group claim: groups with the same prefix conflict too.
func TestGroupPrefixConflict(t *testing.T) {
	a := Spec{Identity: Identity{Username: ClaimMapping{Prefix: "a:"}, Groups: []GroupMapping{{Prefix: "ci:"}}}}
	b := Spec{Identity: Identity{Username: ClaimMapping{Prefix: "b:"}, Groups: []GroupMapping{{Prefix: "ci:"}}}}
	if where := conflict(namesOf(a), namesOf(b)); where != `group prefix "ci:"` {
		t.Errorf("conflict = %q", where)
	}
	b.Identity.Groups[0].Prefix = "b:"
	if where := conflict(namesOf(a), namesOf(b)); where != "" {
		t.Errorf("conflict = %q, want none", where)
	}
}

// trustedIdentity is the identity of a provider that issues names without a prefix.
func trustedIdentity() map[string]any {
	return map[string]any{
		"issuerNames": "Trusted",
		"username":    map[string]any{"claim": "email"},
	}
}

func specWithIdentity(identity map[string]any) map[string]any {
	spec := peeringSpec()
	spec["identity"] = identity
	return spec
}

func reconcileNamed(t *testing.T, r *Reconciler, name string) reconcile.Result {
	t.Helper()
	result, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: types.NamespacedName{Name: name}})
	if err != nil {
		t.Fatalf("Reconcile %s: %v", name, err)
	}
	return result
}

func readyOf(t *testing.T, c client.Client, name string) *metav1.Condition {
	t.Helper()
	obj := controller.Object(controller.TokenExchangeProviderGVK)
	if err := c.Get(t.Context(), types.NamespacedName{Name: name}, obj); err != nil {
		t.Fatal(err)
	}
	return meta.FindStatusCondition(controller.ReadConditions(obj), conditionReady)
}

// A provider that issues names without a prefix has no user name prefix to overlap: it keeps its
// connector next to a prefixed provider created before or after it, and Dex keeps it off the
// prefixed names by foreignPrefixes.
func TestTrustedProviderDoesNotConflictOnUserNames(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	ci := specWithIdentity(map[string]any{"username": map[string]any{"claim": "sub", "prefix": "ci:"}})
	tests := []struct {
		name           string
		trustedCreated time.Time
		ciCreated      time.Time
	}{
		{name: "trusted provider created first", trustedCreated: now.Add(-time.Hour), ciCreated: now},
		{name: "trusted provider created last", trustedCreated: now, ciCreated: now.Add(-time.Hour)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			trusted := namedProvider("commander", "aaaaaaaa-0000-0000-0000-000000000000", tt.trustedCreated, specWithIdentity(trustedIdentity()))
			prefixed := namedProvider("gitlab", "bbbbbbbb-0000-0000-0000-000000000000", tt.ciCreated, ci)
			r, c := newTestReconciler(t, trusted, prefixed)

			// Twice: the prefixed provider may wait for the trusted one to refuse its prefix.
			for range 2 {
				reconcileNamed(t, r, "commander")
				reconcileNamed(t, r, "gitlab")
			}
			for name, id := range map[string]string{"commander": "tep-commander-aaaaaaaa", "gitlab": "tep-gitlab-bbbbbbbb"} {
				if _, ok := getConnector(t, c, id); !ok {
					t.Errorf("%s has no connector", name)
				}
				if cond := readyOf(t, c, name); cond == nil || cond.Status != metav1.ConditionTrue {
					t.Errorf("Ready of %s = %+v", name, cond)
				}
			}
		})
	}
}

// Two providers that issue names without a prefix do not conflict on user names either: each
// issuer vouches for its own names.
func TestTrustedProvidersDoNotConflict(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	first := namedProvider("commander-a", "aaaaaaaa-0000-0000-0000-000000000000", now.Add(-time.Hour), specWithIdentity(trustedIdentity()))
	second := namedProvider("commander-b", "bbbbbbbb-0000-0000-0000-000000000000", now, specWithIdentity(trustedIdentity()))
	r, c := newTestReconciler(t, first, second)

	reconcileNamed(t, r, "commander-a")
	reconcileNamed(t, r, "commander-b")
	for _, id := range []string{"tep-commander-a-aaaaaaaa", "tep-commander-b-bbbbbbbb"} {
		if _, ok := getConnector(t, c, id); !ok {
			t.Errorf("no connector %s", id)
		}
	}
}

func TestConflictTrustedRules(t *testing.T) {
	prefixed := func(user string, groups ...string) names { return names{user: user, groups: groups} }
	trusted := func(groups ...string) names { return names{isTrusted: true, groups: groups} }
	tests := []struct {
		name     string
		a, b     names
		expected string
	}{
		{name: "trusted against a prefixed user name", a: trusted(), b: prefixed("ci:"), expected: ""},
		{name: "prefixed user name against trusted", a: prefixed("ci:"), b: trusted(), expected: ""},
		{name: "two trusted providers", a: trusted(), b: trusted(), expected: ""},
		{name: "two trusted providers with unprefixed groups", a: trusted(""), b: trusted(""), expected: ""},
		{name: "unprefixed group against a prefixed one", a: trusted(""), b: prefixed("ci:", "ci-groups:"), expected: ""},
		{name: "prefixed group of a trusted provider overlaps", a: trusted("", "corp:"), b: prefixed("ci:", "corp:admins:"), expected: `group prefix "corp:"`},
		{name: "prefixed groups of two trusted providers overlap", a: trusted("corp:"), b: trusted("corp:"), expected: `group prefix "corp:"`},
		{name: "prefixed groups of two trusted providers apart", a: trusted("corp-a:"), b: trusted("corp-b:"), expected: ""},
		// Without issuerNames an empty prefix still overlaps everything, as before.
		{name: "untrusted empty user prefix", a: prefixed(""), b: prefixed("ci:"), expected: `user name prefix ""`},
		{name: "prefixed user names overlap", a: prefixed("ci:"), b: prefixed("ci:a:"), expected: `user name prefix "ci:"`},
		{name: "prefixed user names apart", a: prefixed("ci-a:"), b: prefixed("ci-b:"), expected: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := conflict(tt.a, tt.b); got != tt.expected {
				t.Errorf("conflict(%+v, %+v) = %q, want %q", tt.a, tt.b, got, tt.expected)
			}
		})
	}
}

func TestNamesOf(t *testing.T) {
	tests := []struct {
		name     string
		spec     Spec
		config   connectorConfig
		expected names
	}{
		{
			name:     "prefixed user name",
			spec:     Spec{Identity: Identity{Username: ClaimMapping{Claim: "sub", Prefix: "ci:"}, Groups: []GroupMapping{{Prefix: "ci-g:"}}}},
			config:   connectorConfig{Identity: configIdentity{Username: &ClaimMapping{Claim: "sub", Prefix: "ci:"}, Groups: []GroupMapping{{Prefix: "ci-g:"}}}},
			expected: names{user: "ci:", groups: []string{"ci-g:"}},
		},
		{
			name: "prefixed email is the user name",
			spec: Spec{Identity: Identity{Username: ClaimMapping{Prefix: "ci:"}, Email: &ClaimMapping{Prefix: "ci-mail:"}}},
			config: connectorConfig{Identity: configIdentity{
				Username: &ClaimMapping{Prefix: "ci:"}, Email: &ClaimMapping{Prefix: "ci-mail:"},
			}},
			expected: names{user: "ci-mail:"},
		},
		{
			name: "trusted",
			spec: Spec{Identity: Identity{
				IssuerNames: IssuerNamesTrusted, Username: ClaimMapping{Claim: "email"}, Email: &ClaimMapping{Claim: "email"},
				Groups: []GroupMapping{{Claim: "groups"}, {Claim: "roles", Prefix: "corp:"}},
			}},
			config: connectorConfig{TrustedIdentity: &TrustedIdentity{
				Username: TrustedClaim{Claim: "email"}, Email: &TrustedClaim{Claim: "email"},
				Groups: []GroupMapping{{Claim: "groups"}, {Claim: "roles", Prefix: "corp:"}},
			}},
			expected: names{isTrusted: true, groups: []string{"", "corp:"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := namesOf(tt.spec); !reflect.DeepEqual(got, tt.expected) {
				t.Errorf("namesOf = %+v, want %+v", got, tt.expected)
			}
			if got := namesOfConfig(tt.config); !reflect.DeepEqual(got, tt.expected) {
				t.Errorf("namesOfConfig = %+v, want %+v", got, tt.expected)
			}
		})
	}
}

func TestForeignPrefixes(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	tep := func(name string, identity map[string]any) unstructured.Unstructured {
		return *namedProvider(name, "aaaaaaaa-0000-0000-0000-000000000000", now, specWithIdentity(identity))
	}
	user := func(prefix string) map[string]any { return map[string]any{"claim": "sub", "prefix": prefix} }
	group := func(prefix string) map[string]any { return map[string]any{"claim": "groups", "prefix": prefix} }
	connectorOf := func(t *testing.T, owner string, identity Identity) unstructured.Unstructured {
		t.Helper()
		obj, err := desiredConnector(owner, "tep-"+owner+"-aaaaaaaa", Spec{Identity: identity}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return *obj
	}
	self := tep("commander", map[string]any{
		"issuerNames": "Trusted", "username": map[string]any{"claim": "email"}, "groups": []any{group("corp:")},
	})

	tests := []struct {
		name       string
		providers  []unstructured.Unstructured
		connectors func(t *testing.T) []unstructured.Unstructured
		expected   []string
	}{
		{
			name:      "no other provider",
			providers: []unstructured.Unstructured{self},
			expected:  nil,
		},
		{
			name: "user name, email and group prefixes, sorted",
			providers: []unstructured.Unstructured{self, tep("gitlab", map[string]any{
				"username": user("ci:"), "email": map[string]any{"claim": "user_email", "prefix": "ci-email:"},
				"groups": []any{group("ci-groups:"), group("ci-groups-2:")},
			})},
			expected: []string{"ci-email:", "ci-groups-2:", "ci-groups:", "ci:"},
		},
		{
			name: "duplicates across providers",
			providers: []unstructured.Unstructured{
				self,
				tep("a", map[string]any{"username": user("ci:"), "groups": []any{group("ci:")}}),
				tep("b", map[string]any{"username": user("ci:")}),
			},
			expected: []string{"ci:"},
		},
		{
			name: "provider being deleted",
			providers: func() []unstructured.Unstructured {
				deleting := tep("gone", map[string]any{"username": user("gone:")})
				deleting.SetDeletionTimestamp(&metav1.Time{Time: now})
				return []unstructured.Unstructured{self, deleting}
			}(),
			expected: []string{"gone:"},
		},
		{
			name: "provider in PrefixConflict",
			providers: func() []unstructured.Unstructured {
				conflicting := tep("late", map[string]any{"username": user("late:")})
				conflicting.Object["status"] = map[string]any{"conditions": []any{map[string]any{
					"type": "Ready", "status": "False", "reason": ReasonPrefixConflict,
				}}}
				return []unstructured.Unstructured{self, conflicting}
			}(),
			expected: []string{"late:"},
		},
		{
			name: "connector of a provider whose spec moved on keeps its prefix",
			providers: []unstructured.Unstructured{
				self, tep("gitlab", map[string]any{"username": user("ci-new:")}),
			},
			connectors: func(t *testing.T) []unstructured.Unstructured {
				return []unstructured.Unstructured{connectorOf(t, "gitlab", Identity{Username: ClaimMapping{Claim: "sub", Prefix: "ci-old:"}})}
			},
			expected: []string{"ci-new:", "ci-old:"},
		},
		{
			name:      "orphan connector",
			providers: []unstructured.Unstructured{self},
			connectors: func(t *testing.T) []unstructured.Unstructured {
				return []unstructured.Unstructured{connectorOf(t, "removed", Identity{Username: ClaimMapping{Claim: "sub", Prefix: "removed:"}})}
			},
			expected: []string{"removed:"},
		},
		{
			name:      "own connector",
			providers: []unstructured.Unstructured{self},
			connectors: func(t *testing.T) []unstructured.Unstructured {
				return []unstructured.Unstructured{connectorOf(t, "commander", Identity{
					IssuerNames: IssuerNamesTrusted, Username: ClaimMapping{Claim: "email"}, Groups: []GroupMapping{{Prefix: "corp-old:"}},
				})}
			},
			expected: nil,
		},
		{
			name: "another trusted provider gives only its prefixed groups",
			providers: []unstructured.Unstructured{self, tep("commander-2", map[string]any{
				"issuerNames": "Trusted", "username": map[string]any{"claim": "email"},
				"groups": []any{map[string]any{"claim": "groups"}, group("corp-2:")},
			})},
			connectors: func(t *testing.T) []unstructured.Unstructured {
				return []unstructured.Unstructured{connectorOf(t, "commander-2", Identity{
					IssuerNames: IssuerNamesTrusted, Username: ClaimMapping{Claim: "email"},
					Groups: []GroupMapping{{Claim: "groups"}, {Claim: "groups", Prefix: "corp-2:"}},
				})}
			},
			expected: []string{"corp-2:"},
		},
		{
			name: "a prefix overlapping a group prefix of self is left out",
			providers: []unstructured.Unstructured{
				self,
				tep("same", map[string]any{"username": user("x:"), "groups": []any{group("corp:")}}),
				tep("narrower", map[string]any{"username": user("corp:ci:")}),
				tep("wider", map[string]any{"username": user("cor")}),
			},
			expected: []string{"x:"},
		},
		{
			name: "a spec that does not decode gives nothing",
			providers: func() []unstructured.Unstructured {
				broken := tep("broken", map[string]any{"username": user("broken:")})
				broken.Object["spec"] = "not an object"
				return []unstructured.Unstructured{self, broken}
			}(),
			expected: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var connectors []unstructured.Unstructured
			if tt.connectors != nil {
				connectors = tt.connectors(t)
			}
			if got := foreignPrefixes("commander", []string{"corp:"}, tt.providers, connectors); !reflect.DeepEqual(got, tt.expected) {
				t.Errorf("foreignPrefixes = %q, want %q", got, tt.expected)
			}
		})
	}
}
