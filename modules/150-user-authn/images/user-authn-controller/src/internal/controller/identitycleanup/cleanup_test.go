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

package identitycleanup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/go-logr/logr/funcr"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"user-authn-controller/internal/controller"
	"user-authn-controller/internal/controller/revoke"
	"user-authn-controller/internal/controller/useraccount"
	"user-authn-controller/internal/naming"
	"user-authn-controller/internal/revocation"
	"user-authn-controller/internal/useridentity"
)

var now = time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)

const (
	retention = 30 * 24 * time.Hour
	inactive  = 180 * 24 * time.Hour
)

// lifetimes are those of the refresh tokens by default: 182 days from the sign-in, 91 days unused.
var lifetimes = useraccount.RefreshTokenLifetimes{
	AbsoluteLifetime:  useraccount.DefaultRefreshTokenAbsoluteLifetime,
	ValidIfNotUsedFor: useraccount.DefaultRefreshTokenValidIfNotUsedFor,
}

type fakeDeleter struct {
	pairs []string
	err   error
}

func (f *fakeDeleter) DeletePair(_ context.Context, userID, connectorID string) (revoke.PairDeleted, error) {
	if f.err != nil {
		return revoke.PairDeleted{}, f.err
	}
	f.pairs = append(f.pairs, userID+"@"+connectorID)
	return revoke.PairDeleted{RefreshTokens: 1}, nil
}

// identityJSON is a UserIdentity as the API server serves it: the json of the kubernetes storage type of Dex.
func identityJSON(userID, connectorID, lastLogin, claimsRefreshedAt, createdAt string) string {
	object := map[string]any{
		"apiVersion": "dex.coreos.com/v1",
		"kind":       "UserIdentity",
		"metadata": map[string]any{
			"name": useridentity.Name(userID, connectorID), "namespace": naming.DexNamespace,
			"uid": "uid-" + userID + connectorID, "resourceVersion": "12",
			"creationTimestamp": "2026-01-01T00:00:00Z",
		},
		"userID":      userID,
		"connectorID": connectorID,
		"claims":      map[string]any{"userID": userID, "email": userID + "@example.com"},
		"mfaSecrets":  map[string]any{"totp": map[string]any{"confirmed": true}},
	}
	for key, value := range map[string]string{"lastLogin": lastLogin, "claimsRefreshedAt": claimsRefreshedAt, "createdAt": createdAt} {
		if value != "" {
			object[key] = value
		}
	}
	raw, err := json.Marshal(object)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

// orphaned is an identity marked by an earlier pass as without a provider since the time given.
func orphaned(obj *unstructured.Unstructured, since string) *unstructured.Unstructured {
	annotations := obj.GetAnnotations()
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations[useridentity.OrphanedSinceAnnotation] = since
	obj.SetAnnotations(annotations)
	return obj
}

func identity(t *testing.T, raw string) *unstructured.Unstructured {
	t.Helper()
	obj := &unstructured.Unstructured{}
	if err := json.Unmarshal([]byte(raw), &obj.Object); err != nil {
		t.Fatal(err)
	}
	return obj
}

func provider(name string, spec map[string]any) *unstructured.Unstructured {
	obj := controller.Object(controller.DexProviderGVK)
	obj.SetName(name)
	obj.Object["spec"] = spec
	return obj
}

func tokenExchange(name, connectorID string) *unstructured.Unstructured {
	obj := controller.Object(controller.TokenExchangeProviderGVK)
	obj.SetName(name)
	obj.Object["status"] = map[string]any{"connectorID": connectorID}
	return obj
}

type setup struct {
	c       client.Client
	at      time.Time
	deleter *fakeDeleter
	cleanup *Cleanup
	deletes []client.Object
	// preconditions are those of the last delete; deleted holds them for every delete, by kind and name.
	preconditions *metav1.Preconditions
	deleted       map[string]*metav1.Preconditions
	// beforeDelete, when set, runs before every delete: Dex writing in between.
	beforeDelete func(ctx context.Context, c client.WithWatch, obj client.Object)
	// logs are the messages the cleanup logged, records the whole records.
	logs    []string
	records []map[string]any
}

func newSetup(t *testing.T, objs ...client.Object) *setup {
	t.Helper()
	return newSetupWith(t, lifetimes, nil, objs...)
}

// refreshToken is a RefreshToken of the pair as the cache keeps it.
func refreshToken(name, userID, connectorID, createdAt, lastUsed string) *unstructured.Unstructured {
	obj := controller.Object(controller.RefreshTokenGVK)
	obj.SetNamespace(naming.DexNamespace)
	obj.SetName(name)
	obj.SetUID(types.UID("uid-" + name))
	obj.Object["claims"] = map[string]any{"userID": userID}
	obj.Object["connectorID"] = connectorID
	obj.Object["CreatedAt"] = createdAt
	obj.Object["LastUsed"] = lastUsed
	return obj
}

// authSession is a browser session of the pair that ends at the earlier of its expiries; an empty one is not written.
func authSession(name, userID, connectorID, idleExpiry, absoluteExpiry string) *unstructured.Unstructured {
	obj := controller.Object(controller.AuthSessionGVK)
	obj.SetNamespace(naming.DexNamespace)
	obj.SetName(name)
	obj.SetUID(types.UID("uid-" + name))
	obj.Object["userID"] = userID
	obj.Object["connectorID"] = connectorID
	if idleExpiry != "" {
		obj.Object["idleExpiry"] = idleExpiry
	}
	if absoluteExpiry != "" {
		obj.Object["absoluteExpiry"] = absoluteExpiry
	}
	return obj
}

// offlineSessions is the OfflineSessions of the pair, referring to the refresh tokens given by client.
func offlineSessions(userID, connectorID string, tokens ...string) *unstructured.Unstructured {
	obj := controller.Object(controller.OfflineSessionsGVK)
	obj.SetNamespace(naming.DexNamespace)
	obj.SetName(naming.OfflineTokenName(userID, connectorID))
	obj.SetUID(types.UID("uid-offline-" + userID))
	obj.Object["userID"] = userID
	obj.Object["connID"] = connectorID
	refresh := map[string]any{}
	for i, id := range tokens {
		refresh[fmt.Sprintf("client-%d", i)] = map[string]any{"ID": id, "ClientID": fmt.Sprintf("client-%d", i)}
	}
	obj.Object["refresh"] = refresh
	return obj
}

// apiServer is a reader of its own with objs: the API server, ahead of the cache.
func apiServer(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	return fake.NewClientBuilder().WithScheme(runtime.NewScheme()).WithRESTMapper(newSetup(t).c.RESTMapper()).
		WithObjects(objs...).Build()
}

// has reports whether the object of the kind exists in the cache client of the setup.
func (s *setup) has(t *testing.T, gvk schema.GroupVersionKind, name string) bool {
	t.Helper()
	err := s.c.Get(t.Context(), types.NamespacedName{Namespace: naming.DexNamespace, Name: name}, controller.Object(gvk))
	if err != nil && !apierrors.IsNotFound(err) {
		t.Fatal(err)
	}
	return err == nil
}

// newSetupWith is newSetup with the lifetimes of the refresh tokens given, and a reader of its own when fresh is not
// nil: the API server, ahead of the cache that the client reads.
func newSetupWith(t *testing.T, refreshTokens useraccount.RefreshTokenLifetimes, fresh client.Reader, objs ...client.Object) *setup {
	t.Helper()
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{controller.DexProviderGVK.GroupVersion(), controller.UserIdentityGVK.GroupVersion(), controller.TokenExchangeProviderGVK.GroupVersion()})
	mapper.Add(controller.DexProviderGVK, meta.RESTScopeRoot)
	mapper.Add(controller.TokenExchangeProviderGVK, meta.RESTScopeRoot)
	mapper.Add(controller.UserIdentityGVK, meta.RESTScopeNamespace)
	mapper.Add(controller.RevocationGVK, meta.RESTScopeNamespace)
	mapper.Add(controller.RefreshTokenGVK, meta.RESTScopeNamespace)
	mapper.Add(controller.AuthSessionGVK, meta.RESTScopeNamespace)
	mapper.Add(controller.OfflineSessionsGVK, meta.RESTScopeNamespace)

	s := &setup{deleter: &fakeDeleter{}, at: now, deleted: map[string]*metav1.Preconditions{}}
	base := fake.NewClientBuilder().WithScheme(runtime.NewScheme()).WithRESTMapper(mapper).WithObjects(objs...).
		WithIndex(controller.Object(controller.RefreshTokenGVK), controller.RefreshTokenPairField, controller.RefreshTokenPair).
		WithIndex(controller.Object(controller.AuthSessionGVK), controller.AuthSessionPairField, controller.AuthSessionPair).
		Build()
	s.c = interceptor.NewClient(base, interceptor.Funcs{
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			if s.beforeDelete != nil {
				s.beforeDelete(ctx, c, obj)
			}
			s.deletes = append(s.deletes, obj.DeepCopyObject().(client.Object))
			deleteOptions := &client.DeleteOptions{}
			deleteOptions.ApplyOptions(opts)
			s.preconditions = deleteOptions.Preconditions
			err := c.Delete(ctx, obj, opts...)
			if err == nil {
				s.deleted[obj.GetObjectKind().GroupVersionKind().Kind+"/"+obj.GetName()] = deleteOptions.Preconditions
			}
			return err
		},
	})
	log := funcr.NewJSON(func(obj string) {
		var record struct {
			Msg string `json:"msg"`
		}
		if err := json.Unmarshal([]byte(obj), &record); err == nil {
			s.logs = append(s.logs, record.Msg)
		}
		var fields map[string]any
		if err := json.Unmarshal([]byte(obj), &fields); err == nil {
			s.records = append(s.records, fields)
		}
	}, funcr.Options{})
	reader := fresh
	if reader == nil {
		reader = s.c
	}
	s.cleanup = New(s.c, reader, s.deleter, log, func() time.Time { return s.at },
		Config{Orphaned: retention, Inactive: inactive, RefreshTokens: refreshTokens})
	return s
}

func (s *setup) exists(t *testing.T, name string) bool {
	t.Helper()
	err := s.c.Get(t.Context(), types.NamespacedName{Namespace: naming.DexNamespace, Name: name}, controller.Object(controller.UserIdentityGVK))
	if err != nil && !apierrors.IsNotFound(err) {
		t.Fatal(err)
	}
	return err == nil
}

func (s *setup) run(t *testing.T) int {
	t.Helper()
	deleted, err := s.cleanup.Run(t.Context())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return deleted
}

func ago(d time.Duration) string { return now.Add(-d).Format(time.RFC3339Nano) }

// DeletePair returns an error when the OfflineSessions changed under it. The identity stays, so the next pass
// can try again; deleting it would leave the OfflineSessions, and the migration would recreate the identity from it.
func TestRun_KeepsTheIdentityWhenWhatDexKeepsCannotBeDeleted(t *testing.T) {
	t.Parallel()

	old := orphaned(identity(t, identityJSON("ann", "corp-ldap", ago(retention+time.Hour), "", ago(retention*3))), ago(retention*2))
	s := newSetup(t, old)
	s.deleter.err = errors.New("delete offlinesessions: conflict")

	deleted, err := s.cleanup.Run(t.Context())
	if err == nil {
		t.Fatal("Run: want the error of the deletion")
	}
	if deleted != 0 || !s.exists(t, old.GetName()) {
		t.Fatalf("deleted %d; the identity must stay for the next pass", deleted)
	}
}

func TestRun_DeletesTheIdentityOfADeletedProviderIdleLongerThanTheRetention(t *testing.T) {
	t.Parallel()

	old := orphaned(identity(t, identityJSON("ann", "corp-ldap", ago(retention+time.Hour), ago(retention+2*time.Hour), ago(retention*3))), ago(retention*2))
	s := newSetup(t, old)

	if got := s.run(t); got != 1 {
		t.Fatalf("deleted %d identities, want 1", got)
	}
	if s.exists(t, old.GetName()) {
		t.Error("the identity is still there")
	}
	if !slices.Equal(s.deleter.pairs, []string{"ann@corp-ldap"}) {
		t.Errorf("what Dex keeps of the pair was deleted for %v", s.deleter.pairs)
	}
	if !slices.Contains(s.logs, "Deleted the UserIdentity of a deleted DexProvider") {
		t.Errorf("logged %q, want the message of a deleted provider", s.logs)
	}
}

// The retention of a deleted provider does not apply to a provider that exists.
func TestRun_KeepsTheIdentityOfAProviderThatExistsWithinTheInactiveRetention(t *testing.T) {
	t.Parallel()

	old := orphaned(identity(t, identityJSON("ann", "corp-ldap", ago(retention*2), "", ago(retention*3))), ago(retention*2))
	s := newSetup(t, old, provider("corp-ldap", map[string]any{"type": "LDAP"}))

	if got := s.run(t); got != 0 || !s.exists(t, old.GetName()) {
		t.Fatalf("deleted %d; the identity of an existing provider is gone", got)
	}
	if len(s.deleter.pairs) != 0 {
		t.Errorf("what Dex keeps was deleted for %v", s.deleter.pairs)
	}
}

// A provider that is turned off still exists: the retention of a deleted provider does not apply to it either.
func TestRun_KeepsTheIdentityOfADisabledProviderWithinTheInactiveRetention(t *testing.T) {
	t.Parallel()

	old := orphaned(identity(t, identityJSON("ann", "corp-ldap", ago(retention*2), "", ago(retention*3))), ago(retention*2))
	s := newSetup(t, old, provider("corp-ldap", map[string]any{"type": "LDAP", "enabled": false}))

	if got := s.run(t); got != 0 || !s.exists(t, old.GetName()) {
		t.Fatalf("deleted %d; the identity of a disabled provider is gone", got)
	}
}

func TestRun_KeepsTheIdentityUntilTheRetentionHasPassed(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name         string
		lastLogin    string
		claimsAt     string
		createdAt    string
		wantDeletion bool
	}{
		{name: "the last login is within the retention", lastLogin: ago(retention - time.Hour), createdAt: ago(retention * 3)},
		{name: "the claims were read within the retention", lastLogin: ago(retention * 2), claimsAt: ago(retention - time.Hour), createdAt: ago(retention * 3)},
		{name: "the account was created within the retention", createdAt: ago(time.Hour)},
		{name: "everything is older than the retention", lastLogin: ago(retention + time.Minute), claimsAt: ago(retention + time.Hour), createdAt: ago(retention * 3), wantDeletion: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			obj := orphaned(identity(t, identityJSON("ann", "corp-ldap", tc.lastLogin, tc.claimsAt, tc.createdAt)), ago(retention*2))
			s := newSetup(t, obj)
			got := s.run(t)
			if (got == 1) != tc.wantDeletion || s.exists(t, obj.GetName()) == tc.wantDeletion {
				t.Fatalf("deleted %d, want deletion=%v", got, tc.wantDeletion)
			}
		})
	}
}

// An identity with no time at all is as old as its object: the creation timestamp stands for the activity.
func TestRun_AnIdentityWithoutTimesGoesByItsCreationTimestamp(t *testing.T) {
	t.Parallel()

	obj := orphaned(identity(t, identityJSON("ann", "corp-ldap", "", "", "")), ago(retention*2))
	s := newSetup(t, obj)
	if got := s.run(t); got != 1 {
		t.Fatalf("deleted %d, want 1: the object was created in January", got)
	}
}

func TestRun_NeverTouchesLocalUsers(t *testing.T) {
	t.Parallel()

	local := identity(t, identityJSON("jane", naming.LocalConnectorID, ago(inactive*2), "", ago(inactive*3)))
	s := newSetup(t, local)

	if got := s.run(t); got != 0 || !s.exists(t, local.GetName()) {
		t.Fatalf("deleted %d identities of local users, want none", got)
	}
	if _, marked := s.get(t, local.GetName()).OrphanedSince(); marked || len(s.deleter.pairs) != 0 {
		t.Fatalf("the identity of a local user was marked (%v) or its pair deleted (%v)", marked, s.deleter.pairs)
	}
}

// The users of a provider that exists, enabled or not, and of a TokenExchangeProvider go when their pair has been idle
// for the inactive retention.
func TestRun_DeletesTheIdentityOfAPairInactiveLongerThanTheInactiveRetention(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		connectorID string
		provider    *unstructured.Unstructured
	}{
		{name: "an enabled provider", connectorID: "corp-ldap", provider: provider("corp-ldap", map[string]any{"type": "LDAP"})},
		{name: "a disabled provider", connectorID: "corp-ldap", provider: provider("corp-ldap", map[string]any{"type": "LDAP", "enabled": false})},
		{name: "a TokenExchangeProvider", connectorID: "tokenexchange-ab12", provider: tokenExchange("ci-tokens", "tokenexchange-ab12")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			obj := identity(t, identityJSON("ann", tc.connectorID, ago(inactive+time.Hour), ago(inactive+2*time.Hour), ago(inactive*2)))
			token := refreshToken("t-ann", "ann", tc.connectorID, ago(inactive*2), ago(inactive*2))
			token.SetResourceVersion("7")
			session := authSession("s-ann", "ann", tc.connectorID, ago(inactive), ago(inactive))
			offline := offlineSessions("ann", tc.connectorID, "t-ann")
			others := []client.Object{
				refreshToken("t-bob", "bob", tc.connectorID, ago(inactive*2), ago(inactive*2)),
				authSession("s-bob", "bob", tc.connectorID, ago(inactive), ago(inactive)),
				offlineSessions("bob", tc.connectorID, "t-bob"),
			}
			s := newSetup(t, append([]client.Object{obj, tc.provider, token, session, offline}, others...)...)

			if got := s.run(t); got != 1 || s.exists(t, obj.GetName()) {
				t.Fatalf("deleted %d identities, want 1", got)
			}
			for _, o := range []*unstructured.Unstructured{token, session, offline} {
				p := s.deleted[o.GetKind()+"/"+o.GetName()]
				if p == nil || p.UID == nil || *p.UID != o.GetUID() || p.ResourceVersion == nil || *p.ResourceVersion == "" {
					t.Errorf("%s %s was not deleted with its UID and resourceVersion: %+v", o.GetKind(), o.GetName(), p)
				}
			}
			for _, o := range others {
				if _, ok := s.deleted[o.GetObjectKind().GroupVersionKind().Kind+"/"+o.GetName()]; ok {
					t.Errorf("%s of another user was deleted", o.GetName())
				}
			}
			if len(s.deleter.pairs) != 0 {
				t.Errorf("the pair went without preconditions through DeletePair: %v", s.deleter.pairs)
			}
			if !slices.Contains(s.logs, "Deleted the UserIdentity of an inactive pair") {
				t.Errorf("logged %q, want the message of an inactive pair", s.logs)
			}
		})
	}
}

func TestRun_KeepsTheIdentityOfALiveProviderUntilTheInactiveRetentionHasPassed(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name         string
		lastLogin    string
		claimsAt     string
		createdAt    string
		wantDeletion bool
	}{
		{name: "idle for the retention of a deleted provider only", lastLogin: ago(retention * 2), createdAt: ago(inactive * 2)},
		{name: "the last login is within the retention", lastLogin: ago(inactive - time.Minute), createdAt: ago(inactive * 2)},
		{name: "the claims were refreshed within the retention", lastLogin: ago(inactive * 2), claimsAt: ago(inactive - time.Minute), createdAt: ago(inactive * 3)},
		{name: "the account was created within the retention", createdAt: ago(inactive - time.Minute)},
		{name: "idle for exactly the retention", lastLogin: ago(inactive), createdAt: ago(inactive * 2), wantDeletion: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			obj := identity(t, identityJSON("ann", "corp-ldap", tc.lastLogin, tc.claimsAt, tc.createdAt))
			s := newSetup(t, obj, provider("corp-ldap", map[string]any{"type": "LDAP"}))
			got := s.run(t)
			if (got == 1) != tc.wantDeletion || s.exists(t, obj.GetName()) == tc.wantDeletion {
				t.Fatalf("deleted %d, want deletion=%v", got, tc.wantDeletion)
			}
			if tc.wantDeletion {
				return
			}
			if _, marked := s.get(t, obj.GetName()).OrphanedSince(); marked {
				t.Error("the identity of a provider that exists was marked as orphaned")
			}
		})
	}
}

// A mark left from a time without the provider goes first; the next pass counts the inactivity, since the mark
// changes the resourceVersion the deletion is made with.
func TestRun_DeletesAnInactivePairOfAProviderThatIsBackOnTheNextPass(t *testing.T) {
	t.Parallel()

	obj := orphaned(identity(t, identityJSON("ann", "corp-ldap", ago(inactive*2), "", ago(inactive*3))), ago(retention/2))
	s := newSetup(t, obj, provider("corp-ldap", map[string]any{"type": "LDAP"}))

	if got := s.run(t); got != 0 || len(s.deletes) != 0 {
		t.Fatalf("the pass that removes the mark deleted %d identities and %d objects", got, len(s.deletes))
	}
	if _, marked := s.get(t, obj.GetName()).OrphanedSince(); marked {
		t.Fatal("the mark stayed with the provider back")
	}
	if got := s.run(t); got != 1 || s.exists(t, obj.GetName()) {
		t.Fatalf("the next pass deleted %d identities, want 1", got)
	}
}

func TestRun_KeepsALockedOrRevokedPairOfALiveProvider(t *testing.T) {
	t.Parallel()

	rev := func(userID string) *unstructured.Unstructured {
		obj := controller.Object(controller.RevocationGVK)
		obj.SetNamespace(naming.DexNamespace)
		obj.SetName("pair-" + userID)
		obj.SetLabels(map[string]string{revocation.PairLabel: naming.OfflineTokenName(userID, "corp-ldap")})
		return obj
	}
	for _, tc := range []struct {
		name         string
		set          func(*unstructured.Unstructured)
		objs         []client.Object
		wantDeletion bool
	}{
		{name: "blockedUntil in the future", set: func(obj *unstructured.Unstructured) {
			obj.Object["blockedUntil"] = now.Add(time.Hour).Format(time.RFC3339)
		}},
		{name: "a lock of an administrator in the future", set: func(obj *unstructured.Unstructured) {
			obj.SetAnnotations(map[string]string{useridentity.AdminLockAnnotation: now.Add(time.Hour).Format(time.RFC3339)})
		}},
		{name: "a Revocation of the pair", objs: []client.Object{rev("ann")}},
		{name: "a lock that has ended", set: func(obj *unstructured.Unstructured) {
			obj.Object["blockedUntil"] = ago(time.Hour)
		}, wantDeletion: true},
		{name: "blockedUntil that does not read", set: func(obj *unstructured.Unstructured) {
			obj.Object["blockedUntil"] = "tomorrow"
		}},
		{name: "a lock of an administrator that does not read", set: func(obj *unstructured.Unstructured) {
			obj.SetAnnotations(map[string]string{useridentity.AdminLockAnnotation: "forever"})
		}},
		{name: "the zero blockedUntil of Dex", set: func(obj *unstructured.Unstructured) {
			obj.Object["blockedUntil"] = "0001-01-01T00:00:00Z"
		}, wantDeletion: true},
		{name: "a Revocation of another pair", objs: []client.Object{rev("bob")}, wantDeletion: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			obj := identity(t, identityJSON("ann", "corp-ldap", ago(inactive*2), "", ago(inactive*3)))
			if tc.set != nil {
				tc.set(obj)
			}
			objs := append([]client.Object{obj, provider("corp-ldap", map[string]any{"type": "LDAP"})}, tc.objs...)
			s := newSetup(t, objs...)
			got := s.run(t)
			if (got == 1) != tc.wantDeletion || s.exists(t, obj.GetName()) == tc.wantDeletion {
				t.Fatalf("deleted %d, want deletion=%v", got, tc.wantDeletion)
			}
		})
	}
}

func TestRun_DeletesAnInactivePairWithThePreconditionsOfTheObjectRead(t *testing.T) {
	t.Parallel()

	obj := identity(t, identityJSON("ann", "corp-ldap", ago(inactive*2), "", ago(inactive*3)))
	s := newSetup(t, obj, provider("corp-ldap", map[string]any{"type": "LDAP"}))
	s.run(t)

	p := s.preconditions
	if p == nil || p.UID == nil || *p.UID == "" || p.ResourceVersion == nil || *p.ResourceVersion != "12" {
		t.Fatalf("the identity was deleted without the UID and the resourceVersion: %+v", p)
	}
}

// The identity goes with the UID and the resourceVersion read, so a login that Dex wrote in the meantime keeps it.
func TestRun_DeletesWithThePreconditionsOfTheObjectRead(t *testing.T) {
	t.Parallel()

	old := orphaned(identity(t, identityJSON("ann", "corp-ldap", ago(retention*2), "", ago(retention*3))), ago(retention*2))
	s := newSetup(t, old)
	s.run(t)

	p := s.preconditions
	if p == nil || p.UID == nil || *p.UID == "" || p.ResourceVersion == nil || *p.ResourceVersion != "12" {
		t.Fatalf("the identity was deleted without the UID and the resourceVersion: %+v", p)
	}
}

// What Dex keeps of the pair goes first and the identity last: a failure leaves the identity for the next pass.
func TestRun_AFailureOnTheWayLeavesTheIdentity(t *testing.T) {
	t.Parallel()

	old := orphaned(identity(t, identityJSON("ann", "corp-ldap", ago(retention*2), "", ago(retention*3))), ago(retention*2))
	s := newSetup(t, old)
	s.deleter.err = errors.New("the API server is away")

	if _, err := s.cleanup.Run(t.Context()); err == nil {
		t.Fatal("the failure was not reported")
	}
	if !s.exists(t, old.GetName()) {
		t.Error("the identity was deleted before what Dex keeps of the pair")
	}
}

func TestInterval(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		retention Config
		want      time.Duration
	}{
		{retention: Config{Orphaned: 5 * time.Second}, want: 30 * time.Second},
		{retention: Config{Orphaned: 10 * time.Minute}, want: 150 * time.Second},
		{retention: Config{Orphaned: retention, Inactive: 10 * time.Minute}, want: 150 * time.Second},
		{retention: Config{Orphaned: retention}, want: time.Hour},
		{retention: Config{}, want: time.Hour},
		{retention: Config{Orphaned: 10 * time.Minute, Inactive: 5 * time.Second, KeepInactive: true}, want: 150 * time.Second},
	} {
		if got := New(nil, nil, nil, logr.Discard(), nil, tc.retention).interval(); got != tc.want {
			t.Errorf("interval for retention %+v = %v, want %v", tc.retention, got, tc.want)
		}
	}
}

func (s *setup) get(t *testing.T, name string) *useridentity.Identity {
	t.Helper()
	obj := controller.Object(controller.UserIdentityGVK)
	if err := s.c.Get(t.Context(), types.NamespacedName{Namespace: naming.DexNamespace, Name: name}, obj); err != nil {
		t.Fatalf("get %s: %v", name, err)
	}
	return useridentity.FromUnstructured(obj)
}

// With KeepInactive the identities of the pairs of a provider that exists stay however long they are idle, while those
// of a deleted provider go as before.
func TestRun_KeepsTheInactivePairsWithKeepInactive(t *testing.T) {
	t.Parallel()

	objs := inactivePair(t)
	gone := orphaned(identity(t, identityJSON("bob", "old-ldap", ago(inactive*2), "", ago(inactive*3))), ago(retention*2))
	s := newSetup(t, append(objs, gone)...)
	s.cleanup.config.KeepInactive = true

	if got := s.run(t); got != 1 {
		t.Fatalf("deleted %d identities, want only the one of the deleted provider", got)
	}
	if !s.exists(t, objs[0].GetName()) {
		t.Error("the identity of the inactive pair was deleted")
	}
	if s.exists(t, gone.GetName()) {
		t.Error("the identity of the deleted provider is still there")
	}
	for _, o := range objs[2:] {
		if _, ok := s.deleted[o.GetObjectKind().GroupVersionKind().Kind+"/"+o.GetName()]; ok {
			t.Errorf("%s of the inactive pair was deleted", o.GetName())
		}
	}
}

// The moment the provider went is not known, so the first pass marks the identity and the retention counts from the
// mark too: a provider deleted and created again does not lose the users who have not signed in for long.
func TestRun_CountsTheRetentionFromTheMarkOfTheFirstPass(t *testing.T) {
	t.Parallel()

	idle := identity(t, identityJSON("ann", "corp-ldap", ago(retention*3), "", ago(retention*4)))
	s := newSetup(t, idle)

	if got := s.run(t); got != 0 {
		t.Fatalf("the first pass deleted %d identities, want none", got)
	}
	since, marked := s.get(t, idle.GetName()).OrphanedSince()
	if !marked || !since.Equal(now) {
		t.Fatalf("the first pass marked %v (%v), want %v", since, marked, now)
	}
	// The mark keeps what Dex wrote: the secret of the second factor is still there.
	if s.get(t, idle.GetName()).Object().Object["mfaSecrets"] == nil {
		t.Fatal("the mark lost the second factor of the identity")
	}

	s.at = now.Add(retention - time.Hour)
	if got := s.run(t); got != 0 || !s.exists(t, idle.GetName()) {
		t.Fatalf("deleted %d before the retention passed since the mark", got)
	}

	s.at = now.Add(retention)
	if got := s.run(t); got != 1 || s.exists(t, idle.GetName()) {
		t.Fatalf("deleted %d once the retention passed since the mark, want 1", got)
	}
}

func TestRun_RemovesTheMarkWhenTheProviderIsBack(t *testing.T) {
	t.Parallel()

	marked := orphaned(identity(t, identityJSON("ann", "corp-ldap", ago(retention*3), "", ago(retention*4))), ago(retention*2))
	s := newSetup(t, marked, provider("corp-ldap", map[string]any{"type": "LDAP"}))

	if got := s.run(t); got != 0 {
		t.Fatalf("deleted %d identities of an existing provider", got)
	}
	if _, still := s.get(t, marked.GetName()).OrphanedSince(); still {
		t.Fatal("the mark stayed with the provider back")
	}
}

// A lock ends when its time does, not when the provider goes: the identity of a locked account stays.
func TestRun_KeepsALockedAccount(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		set  func(*unstructured.Unstructured)
	}{
		{name: "blockedUntil in the future", set: func(obj *unstructured.Unstructured) {
			obj.Object["blockedUntil"] = now.Add(24 * time.Hour).Format(time.RFC3339)
		}},
		{name: "a lock of an administrator in the future", set: func(obj *unstructured.Unstructured) {
			obj.SetAnnotations(map[string]string{
				useridentity.OrphanedSinceAnnotation: ago(retention * 2),
				useridentity.AdminLockAnnotation:     now.Add(365 * 24 * time.Hour).Format(time.RFC3339),
			})
		}},
		{name: "blockedUntil that does not read", set: func(obj *unstructured.Unstructured) {
			obj.Object["blockedUntil"] = "tomorrow"
		}},
		{name: "a lock of an administrator that does not read", set: func(obj *unstructured.Unstructured) {
			obj.SetAnnotations(map[string]string{
				useridentity.OrphanedSinceAnnotation: ago(retention * 2),
				useridentity.AdminLockAnnotation:     "forever",
			})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			obj := orphaned(identity(t, identityJSON("ann", "corp-ldap", ago(retention*3), "", ago(retention*4))), ago(retention*2))
			tc.set(obj)
			s := newSetup(t, obj)
			if got := s.run(t); got != 0 || !s.exists(t, obj.GetName()) {
				t.Fatalf("deleted %d identities of a locked account", got)
			}
		})
	}

	ended := orphaned(identity(t, identityJSON("ann", "corp-ldap", ago(retention*3), "", ago(retention*4))), ago(retention*2))
	ended.Object["blockedUntil"] = ago(time.Hour)
	if got := newSetup(t, ended).run(t); got != 1 {
		t.Fatalf("deleted %d identities whose lock has ended, want 1", got)
	}
}

// A new identity starts at generation 0: while a Revocation of the pair is kept, the subscribers would refuse it.
func TestRun_KeepsAPairWithARevocation(t *testing.T) {
	t.Parallel()

	obj := orphaned(identity(t, identityJSON("ann", "corp-ldap", ago(retention*3), "", ago(retention*4))), ago(retention*2))
	rev := controller.Object(controller.RevocationGVK)
	rev.SetNamespace(naming.DexNamespace)
	rev.SetName("pair-ann")
	rev.SetLabels(map[string]string{revocation.PairLabel: naming.OfflineTokenName("ann", "corp-ldap")})
	other := controller.Object(controller.RevocationGVK)
	other.SetNamespace(naming.DexNamespace)
	other.SetName("pair-bob")
	other.SetLabels(map[string]string{revocation.PairLabel: naming.OfflineTokenName("bob", "corp-ldap")})

	s := newSetup(t, obj, rev, other)
	if got := s.run(t); got != 0 || !s.exists(t, obj.GetName()) {
		t.Fatalf("deleted %d identities whose pair has a revocation", got)
	}
	if got := newSetup(t, obj.DeepCopy(), other).run(t); got != 1 {
		t.Fatalf("deleted %d identities when only another pair has a revocation, want 1", got)
	}
}

// Dex refreshes the token of a SAML connector, or of a provider that does not answer within the grace period, from
// the identity it stores, and writes no activity: the identity stays while a token of the pair works.
func TestRun_KeepsAnInactivePairWhileARefreshTokenWorks(t *testing.T) {
	t.Parallel()

	const unused = 2190 * time.Hour
	for _, tc := range []struct {
		name          string
		token         *unstructured.Unstructured
		refreshTokens useraccount.RefreshTokenLifetimes
		wantDeletion  bool
	}{
		{name: "a token refreshed lately", token: refreshToken("t1", "ann", "corp-saml", ago(inactive+time.Hour), ago(time.Hour)), refreshTokens: lifetimes},
		{name: "a token without lifetimes", token: refreshToken("t1", "ann", "corp-saml", ago(inactive*2), ago(inactive*2))},
		{name: "a token unused for longer than its lifetime", token: refreshToken("t1", "ann", "corp-saml", ago(inactive+time.Hour), ago(unused+time.Minute)), refreshTokens: lifetimes, wantDeletion: true},
		{name: "a token past its absolute lifetime", token: refreshToken("t1", "ann", "corp-saml", ago(4380*time.Hour+time.Minute), ago(time.Hour)), refreshTokens: lifetimes, wantDeletion: true},
		{name: "a working token of another pair", token: refreshToken("t1", "bob", "corp-saml", ago(time.Hour), ago(time.Hour)), refreshTokens: lifetimes, wantDeletion: true},
		{name: "no token", refreshTokens: lifetimes, wantDeletion: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			obj := identity(t, identityJSON("ann", "corp-saml", ago(inactive*2), "", ago(inactive*3)))
			objs := []client.Object{obj, provider("corp-saml", map[string]any{"type": "SAML"})}
			if tc.token != nil {
				objs = append(objs, tc.token)
			}
			s := newSetupWith(t, tc.refreshTokens, nil, objs...)
			got := s.run(t)
			if (got == 1) != tc.wantDeletion || s.exists(t, obj.GetName()) == tc.wantDeletion {
				t.Fatalf("deleted %d, want deletion=%v", got, tc.wantDeletion)
			}
			if !tc.wantDeletion && len(s.deletes) != 0 {
				t.Errorf("deleted %d objects of a kept pair", len(s.deletes))
			}
		})
	}
}

// The cache may lag behind a login: the identity is read again before the deletion, and a login found there keeps it.
func TestRun_KeepsAnInactivePairThatSignedInMeanwhile(t *testing.T) {
	t.Parallel()

	stale := identity(t, identityJSON("ann", "corp-ldap", ago(inactive*2), "", ago(inactive*3)))
	signedIn := identity(t, identityJSON("ann", "corp-ldap", ago(time.Minute), "", ago(inactive*3)))
	signedIn.SetResourceVersion("13")
	ldap := provider("corp-ldap", map[string]any{"type": "LDAP"})
	api := fake.NewClientBuilder().WithScheme(runtime.NewScheme()).WithRESTMapper(newSetup(t).c.RESTMapper()).
		WithObjects(signedIn).Build()

	s := newSetupWith(t, lifetimes, api, stale, ldap)
	if got := s.run(t); got != 0 || !s.exists(t, stale.GetName()) || len(s.deletes) != 0 {
		t.Fatalf("deleted %d identities and %d objects of a user who signed in meanwhile", got, len(s.deletes))
	}
}

// A lock that does not read keeps the identity on every pass, and is logged on the first one only.
func TestRun_LogsALockThatDoesNotReadOnce(t *testing.T) {
	t.Parallel()

	obj := identity(t, identityJSON("ann", "corp-ldap", ago(inactive*2), "", ago(inactive*3)))
	obj.Object["blockedUntil"] = "tomorrow"
	s := newSetup(t, obj, provider("corp-ldap", map[string]any{"type": "LDAP"}))
	for range 3 {
		if got := s.run(t); got != 0 {
			t.Fatalf("deleted %d identities with a lock that does not read", got)
		}
	}
	const msg = "Kept the UserIdentity, its lock does not read"
	if n := countOf(s.logs, msg); n != 1 {
		t.Fatalf("logged %q %d times over three passes, want once: %q", msg, n, s.logs)
	}
}

func countOf(logs []string, msg string) int {
	n := 0
	for _, l := range logs {
		if l == msg {
			n++
		}
	}
	return n
}

// The cache may not have a Revocation written a moment ago: the revocations are read from the API server.
func TestRun_KeepsAPairWithARevocationTheCacheDoesNotHaveYet(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		obj  *unstructured.Unstructured
		objs []client.Object
	}{
		{name: "a provider that exists", obj: identity(t, identityJSON("ann", "corp-ldap", ago(inactive*2), "", ago(inactive*3))),
			objs: []client.Object{provider("corp-ldap", map[string]any{"type": "LDAP"})}},
		{name: "a deleted provider", obj: orphaned(identity(t, identityJSON("ann", "corp-ldap", ago(retention*3), "", ago(retention*4))), ago(retention*2))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rev := controller.Object(controller.RevocationGVK)
			rev.SetNamespace(naming.DexNamespace)
			rev.SetName("pair-ann")
			rev.SetLabels(map[string]string{revocation.PairLabel: naming.OfflineTokenName("ann", "corp-ldap")})
			api := fake.NewClientBuilder().WithScheme(runtime.NewScheme()).WithRESTMapper(newSetup(t).c.RESTMapper()).
				WithObjects(tc.obj.DeepCopy(), rev).Build()

			s := newSetupWith(t, lifetimes, api, append([]client.Object{tc.obj}, tc.objs...)...)
			if got := s.run(t); got != 0 || !s.exists(t, tc.obj.GetName()) {
				t.Fatalf("deleted %d identities of a pair with a Revocation only the API server has", got)
			}
		})
	}
}

// inactivePair is an inactive identity of an LDAP provider with an ended token, an ended browser session and the
// OfflineSessions that refers to the token, as the API server and the cache both have them.
func inactivePair(t *testing.T) []client.Object {
	t.Helper()
	return []client.Object{
		identity(t, identityJSON("ann", "corp-ldap", ago(inactive*2), "", ago(inactive*3))),
		provider("corp-ldap", map[string]any{"type": "LDAP"}),
		refreshToken("t-ann", "ann", "corp-ldap", ago(inactive*2), ago(inactive*2)),
		authSession("s-ann", "ann", "corp-ldap", ago(inactive), ago(inactive)),
		offlineSessions("ann", "corp-ldap", "t-ann"),
	}
}

// Dex writes the token and the OfflineSessions at a refresh, and nothing else when it refreshes from the identity it
// stores (a SAML connector, a provider past the grace period): a refresh after the check stops the deletion.
func TestRun_KeepsAnInactivePairWhoseTokenIsRefreshedDuringTheDeletion(t *testing.T) {
	t.Parallel()

	objs := inactivePair(t)
	s := newSetup(t, objs...)
	refreshed := false
	s.beforeDelete = func(ctx context.Context, c client.WithWatch, obj client.Object) {
		if refreshed || obj.GetName() != "t-ann" {
			return
		}
		refreshed = true
		token := controller.Object(controller.RefreshTokenGVK)
		if err := c.Get(ctx, client.ObjectKeyFromObject(obj), token); err != nil {
			t.Error(err)
			return
		}
		token.Object["LastUsed"] = now.Format(time.RFC3339Nano)
		if err := c.Update(ctx, token); err != nil {
			t.Error(err)
		}
	}

	if got := s.run(t); got != 0 {
		t.Fatalf("deleted %d identities of a pair refreshed during the deletion", got)
	}
	if !s.exists(t, objs[0].GetName()) || !s.has(t, controller.RefreshTokenGVK, "t-ann") ||
		!s.has(t, controller.OfflineSessionsGVK, objs[4].GetName()) {
		t.Fatal("the identity, the refreshed token or the OfflineSessions of the pair went")
	}
}

// A login writes the OfflineSessions with the reference to its new token: the deletion stops before the identity.
func TestRun_KeepsAnInactivePairThatSignsInDuringTheDeletion(t *testing.T) {
	t.Parallel()

	objs := inactivePair(t)
	s := newSetup(t, objs...)
	signedIn := false
	s.beforeDelete = func(ctx context.Context, c client.WithWatch, obj client.Object) {
		if signedIn || obj.GetObjectKind().GroupVersionKind().Kind != "OfflineSessions" {
			return
		}
		signedIn = true
		offline := controller.Object(controller.OfflineSessionsGVK)
		if err := c.Get(ctx, client.ObjectKeyFromObject(obj), offline); err != nil {
			t.Error(err)
			return
		}
		offline.Object["refresh"] = map[string]any{"console": map[string]any{"ID": "t-new", "ClientID": "console"}}
		if err := c.Update(ctx, offline); err != nil {
			t.Error(err)
		}
	}

	if got := s.run(t); got != 0 || !s.exists(t, objs[0].GetName()) || !s.has(t, controller.OfflineSessionsGVK, objs[4].GetName()) {
		t.Fatalf("deleted %d identities of a pair signed in during the deletion, or its OfflineSessions", got)
	}
}

// The cache may not have a token of a login yet; the OfflineSessions refers to it, and it is read from the API server.
func TestRun_ReadsTheTokensTheCacheDoesNotHaveYet(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name         string
		token        *unstructured.Unstructured
		wantDeletion bool
	}{
		{name: "a token that works", token: refreshToken("t-new", "ann", "corp-ldap", ago(time.Minute), ago(time.Minute))},
		{name: "a token that has ended", token: refreshToken("t-new", "ann", "corp-ldap", ago(inactive*2), ago(inactive*2)), wantDeletion: true},
		{name: "a token of another pair", token: refreshToken("t-new", "bob", "corp-ldap", ago(time.Minute), ago(time.Minute)), wantDeletion: true},
		{name: "a reference left behind", wantDeletion: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cached := inactivePair(t)
			cached[4] = offlineSessions("ann", "corp-ldap", "t-ann", "t-new")
			fresh := make([]client.Object, 0, len(cached)+1)
			for _, o := range cached {
				fresh = append(fresh, o.DeepCopyObject().(client.Object))
			}
			if tc.token != nil {
				fresh = append(fresh, tc.token)
			}
			s := newSetupWith(t, lifetimes, apiServer(t, fresh...), cached...)

			got := s.run(t)
			if (got == 1) != tc.wantDeletion || s.exists(t, cached[0].GetName()) == tc.wantDeletion {
				t.Fatalf("deleted %d, want deletion=%v", got, tc.wantDeletion)
			}
			if !tc.wantDeletion && len(s.deletes) != 0 {
				t.Errorf("deleted %d objects of a pair with a token the cache does not have", len(s.deletes))
			}
		})
	}
}

// A browser session signs the user in without the connector and may outlive the inactive retention: the pair stays
// while one of its sessions has not ended.
func TestRun_KeepsAnInactivePairWhileABrowserSessionWorks(t *testing.T) {
	t.Parallel()

	later := now.Add(time.Hour).Format(time.RFC3339Nano)
	for _, tc := range []struct {
		name         string
		session      *unstructured.Unstructured
		wantDeletion bool
	}{
		{name: "a session used lately", session: authSession("s-ann", "ann", "corp-ldap", later, now.Add(inactive).Format(time.RFC3339Nano))},
		{name: "a session past its idle expiry", session: authSession("s-ann", "ann", "corp-ldap", ago(time.Minute), later), wantDeletion: true},
		{name: "a session past its absolute expiry", session: authSession("s-ann", "ann", "corp-ldap", later, ago(time.Minute)), wantDeletion: true},
		{name: "a session without an expiry", session: authSession("s-ann", "ann", "corp-ldap", "", "")},
		{name: "a session with the zero expiries of Dex", session: authSession("s-ann", "ann", "corp-ldap", "0001-01-01T00:00:00Z", "0001-01-01T00:00:00Z")},
		{name: "a session that works of another pair", session: authSession("s-bob", "bob", "corp-ldap", later, later), wantDeletion: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			objs := inactivePair(t)
			objs[3] = tc.session
			s := newSetup(t, objs...)
			got := s.run(t)
			if (got == 1) != tc.wantDeletion || s.exists(t, objs[0].GetName()) == tc.wantDeletion {
				t.Fatalf("deleted %d, want deletion=%v", got, tc.wantDeletion)
			}
			if !tc.wantDeletion && len(s.deletes) != 0 {
				t.Errorf("deleted %d objects of a pair with a session that works", len(s.deletes))
			}
		})
	}
}

// A session used after the check stops the deletion.
func TestRun_KeepsAnInactivePairWhoseSessionIsUsedDuringTheDeletion(t *testing.T) {
	t.Parallel()

	objs := inactivePair(t)
	s := newSetup(t, objs...)
	used := false
	s.beforeDelete = func(ctx context.Context, c client.WithWatch, obj client.Object) {
		if used || obj.GetName() != "s-ann" {
			return
		}
		used = true
		session := controller.Object(controller.AuthSessionGVK)
		if err := c.Get(ctx, client.ObjectKeyFromObject(obj), session); err != nil {
			t.Error(err)
			return
		}
		session.Object["idleExpiry"] = now.Add(time.Hour).Format(time.RFC3339Nano)
		if err := c.Update(ctx, session); err != nil {
			t.Error(err)
		}
	}
	if got := s.run(t); got != 0 || !s.exists(t, objs[0].GetName()) || !s.has(t, controller.AuthSessionGVK, "s-ann") {
		t.Fatalf("deleted %d identities, or the session, of a pair whose session was used during the deletion", got)
	}
}

// A time that does not read keeps the pair on every pass without an error, and is logged on the first pass only.
func TestRun_KeepsAPairWhoseTimesDoNotReadAndLogsItOnce(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		set  func([]client.Object)
		msg  string
	}{
		{name: "a refresh token", set: func(objs []client.Object) {
			objs[2].(*unstructured.Unstructured).Object["LastUsed"] = "yesterday"
		}, msg: "Kept the UserIdentity of an inactive pair, a time of its refresh token does not read"},
		{name: "a browser session", set: func(objs []client.Object) {
			objs[3].(*unstructured.Unstructured).Object["idleExpiry"] = "soon"
		}, msg: "Kept the UserIdentity of an inactive pair, the expiry of its browser session does not read"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			objs := inactivePair(t)
			tc.set(objs)
			s := newSetup(t, objs...)
			for range 3 {
				if got := s.run(t); got != 0 {
					t.Fatalf("deleted %d identities", got)
				}
			}
			if n := countOf(s.logs, tc.msg); n != 1 || len(s.deletes) != 0 {
				t.Fatalf("logged %q %d times and deleted %d objects over three passes: %q", tc.msg, n, len(s.deletes), s.logs)
			}
		})
	}
}

// A pair in use shows it in the cache: the pass reads nothing from the API server for it.
func TestRun_ReadsNothingFromTheAPIServerForAPairInUseInTheCache(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		set  func([]client.Object)
	}{
		{name: "a token that works", set: func(objs []client.Object) {
			objs[2] = refreshToken("t-ann", "ann", "corp-ldap", ago(time.Hour), ago(time.Hour))
		}},
		{name: "a session that works", set: func(objs []client.Object) {
			later := now.Add(time.Hour).Format(time.RFC3339Nano)
			objs[3] = authSession("s-ann", "ann", "corp-ldap", later, later)
		}},
		{name: "a lock", set: func(objs []client.Object) {
			objs[0].(*unstructured.Unstructured).Object["blockedUntil"] = now.Add(time.Hour).Format(time.RFC3339)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			objs := inactivePair(t)
			tc.set(objs)
			reads := 0
			api := interceptor.NewClient(apiServer(t, objs...).(client.WithWatch), interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					reads++
					return c.Get(ctx, key, obj, opts...)
				},
				List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
					reads++
					return c.List(ctx, list, opts...)
				},
			})
			s := newSetupWith(t, lifetimes, api, objs...)
			if got := s.run(t); got != 0 || reads != 0 {
				t.Fatalf("deleted %d identities and read the API server %d times for a pair in use", got, reads)
			}
		})
	}
}

// The name of a pair is a hash of the user and the connector without a separator: ann of corp-ldap and annc of
// orp-ldap share it. What works of the other pair keeps nothing, and goes with nothing.
func TestRun_IgnoresAnotherPairWithTheSameName(t *testing.T) {
	t.Parallel()

	if naming.OfflineTokenName("ann", "corp-ldap") != naming.OfflineTokenName("annc", "orp-ldap") {
		t.Fatal("the pairs do not share the name")
	}
	later := now.Add(time.Hour).Format(time.RFC3339Nano)
	for _, tc := range []struct {
		name  string
		other *unstructured.Unstructured
	}{
		{name: "a token that works", other: refreshToken("t-annc", "annc", "orp-ldap", ago(time.Hour), ago(time.Hour))},
		{name: "a session that works", other: authSession("s-annc", "annc", "orp-ldap", later, later)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			objs := append(inactivePair(t), tc.other)
			s := newSetup(t, objs...)
			if got := s.run(t); got != 1 {
				t.Fatalf("deleted %d identities, want 1: what works of another pair kept it", got)
			}
			if !s.has(t, tc.other.GroupVersionKind(), tc.other.GetName()) {
				t.Errorf("%s of another pair with the same name went", tc.other.GetName())
			}
		})
	}
}

// The cache may be behind a lock: the identity read from the API server is checked again.
func TestRun_KeepsAnInactivePairLockedMeanwhile(t *testing.T) {
	t.Parallel()

	cached := inactivePair(t)
	locked := cached[0].DeepCopyObject().(*unstructured.Unstructured)
	locked.Object["blockedUntil"] = now.Add(time.Hour).Format(time.RFC3339)
	fresh := []client.Object{locked}
	for _, o := range cached[1:] {
		fresh = append(fresh, o.DeepCopyObject().(client.Object))
	}
	s := newSetupWith(t, lifetimes, apiServer(t, fresh...), cached...)
	if got := s.run(t); got != 0 || len(s.deletes) != 0 {
		t.Fatalf("deleted %d identities and %d objects of a pair locked meanwhile", got, len(s.deletes))
	}
}

// The retentions in force show in the log when the cleanup starts: the environment may not say them.
func TestStart_LogsTheRetentionsInForce(t *testing.T) {
	t.Parallel()

	s := newSetup(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.cleanup.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	for _, record := range s.records {
		if record["msg"] != "Started the cleanup of UserIdentity objects" {
			continue
		}
		want := map[string]string{"inactiveRetention": "4320h0m0s", "orphanedRetention": "720h0m0s", "interval": "1h0m0s"}
		for key, value := range want {
			if record[key] != value {
				t.Errorf("%s = %v, want %s", key, record[key], value)
			}
		}
		return
	}
	t.Fatalf("no record of the start in %q", s.logs)
}

func TestStart_LogsThatTheInactivePairsAreKept(t *testing.T) {
	t.Parallel()

	s := newSetup(t)
	s.cleanup.config.KeepInactive = true
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.cleanup.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	for _, record := range s.records {
		if record["msg"] == "Started the cleanup of UserIdentity objects" {
			if record["inactiveRetention"] != "never" || record["interval"] != "1h0m0s" {
				t.Errorf("inactiveRetention = %v, interval = %v; want never, 1h0m0s", record["inactiveRetention"], record["interval"])
			}
			return
		}
	}
	t.Fatalf("no record of the start in %q", s.logs)
}
