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

// Package identitycleanup deletes the UserIdentity objects of the DexProviders that are gone, and those of the pairs
// that have not been in use for long.
//
// A UserIdentity holds what Dex keeps about a user of a provider: the second factors, the lock, the claims and the
// generation of the pair. Nothing removed it when the provider was deleted, and the admission policy keeps people
// from deleting it by hand, since an identity deleted at the wrong moment comes back at generation 0, below the
// revocations the subscribers hold.
//
// The first pass that finds no DexProvider of the connector of an identity marks it with OrphanedSinceAnnotation; a
// pass that finds the provider again removes the mark. The cleanup deletes an identity when all of these hold:
//   - no DexProvider of that name exists;
//   - the retention has passed since the mark and since the pair was last in use (UserIdentity.LastActivity): a
//     provider deleted and created again within the retention finds the second factors and the locks of all its
//     users where they were, those who have not signed in for long included;
//   - the account is not locked: a lock ends when its time does, not when the provider goes, and a lock that does
//     not read is taken for one that has not ended;
//   - no Revocation of the pair is kept: the subscribers compare the generation of a new identity, 0, with it.
//
// Every token issued through the provider is long gone by then (the ID tokens run out within hours, and Dex no longer
// refreshes a token of a connector it does not have), so the deletion needs no revocation and no other state. With the
// identity go the refresh tokens, the browser sessions and the OfflineSessions of the pair. The identities of local
// users are never touched: they belong to Users. The connector of a deleted or replaced TokenExchangeProvider is gone
// like that of a deleted DexProvider, and its identities go the same way.
//
// A provider that exists, enabled or not, does not tell when a user is deleted in it, so the identities of its users
// go by their own inactivity: the cleanup deletes one when the inactive retention has passed since the pair was last
// in use, under the same conditions of the lock and the Revocation, and only when no refresh token and no browser
// session of the pair still works. A refresh that reads the claims from the connector again counts as activity, but
// Dex also refreshes a token without reading the connector: one of a SAML connector, or one of a provider that does
// not answer within the grace period. A browser session signs the user in to an application without the connector,
// and may outlive the inactive retention. A token exchange does not write the identity, and the controller does not
// count as activity either, so the identity of a pair of a TokenExchangeProvider goes when the inactive retention has
// passed since its creation. With KeepInactive the identities of the pairs of a provider that exists are never deleted.
//
// A login or a refresh may come while the cleanup works on such a pair. The identity and the OfflineSessions are read
// from the API server, the refresh tokens and the browser sessions from the cache, together with every token the
// OfflineSessions refers to and the cache does not have yet. Each of them goes with the UID and the resourceVersion
// read, the tokens and the sessions first, the identity last, and only the ones found ended: a login writes the
// identity and the OfflineSessions, a refresh the token and the OfflineSessions, and any of these writes stops the
// deletion with the pair kept. What went before the stop had ended anyway. A sign-in through a browser session needs
// a session that works, and such a session keeps the pair from the start.
package identitycleanup

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/go-logr/logr"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	"user-authn-controller/internal/controller"
	"user-authn-controller/internal/controller/revoke"
	"user-authn-controller/internal/controller/useraccount"
	"user-authn-controller/internal/naming"
	"user-authn-controller/internal/revocation"
	"user-authn-controller/internal/useridentity"
)

const (
	// DefaultRetention is how long a pair of a deleted provider may be idle before its identity is deleted.
	DefaultRetention = 30 * 24 * time.Hour
	// DefaultInactiveRetention is how long a pair of a provider that exists may be idle before its identity is
	// deleted.
	DefaultInactiveRetention = 180 * 24 * time.Hour

	minInterval = 30 * time.Second
	maxInterval = time.Hour
)

// PairDeleter deletes what Dex keeps of a pair besides its identity.
type PairDeleter interface {
	DeletePair(ctx context.Context, userID, connectorID string) (revoke.PairDeleted, error)
}

var _ PairDeleter = (*revoke.Revoker)(nil)

// Config is how long a pair may be idle before its identity is deleted, and how long its refresh tokens work.
type Config struct {
	// Orphaned is for a pair of a provider that is gone, counted from the mark as well; <= 0 means DefaultRetention.
	Orphaned time.Duration
	// Inactive is for a pair of a provider that exists; <= 0 means DefaultInactiveRetention.
	Inactive time.Duration
	// KeepInactive keeps the identity of a pair of a provider that exists however long the pair is idle; Inactive
	// does not apply then.
	KeepInactive bool
	// RefreshTokens are the lifetimes of the refresh tokens of Dex: the identity of a pair of a provider that exists
	// stays while one of its tokens works.
	RefreshTokens useraccount.RefreshTokenLifetimes
}

// Cleanup is the leader-only runnable that makes the passes.
type Cleanup struct {
	client client.Client
	// reader reads an identity fresh before the mark is written: the cache holds it without its secrets.
	reader  client.Reader
	deleter PairDeleter
	log     logr.Logger
	now     func() time.Time
	config  Config
	// warned holds the objects whose unreadable fields were logged: each is logged once while the controller runs,
	// not on every pass. The passes run one at a time.
	warned map[types.UID]struct{}
}

// New returns a Cleanup. reader must bypass the cache; now defaults to time.Now.
func New(c client.Client, reader client.Reader, deleter PairDeleter, log logr.Logger, now func() time.Time, config Config) *Cleanup {
	if now == nil {
		now = time.Now
	}
	if config.Orphaned <= 0 {
		config.Orphaned = DefaultRetention
	}
	if config.Inactive <= 0 {
		config.Inactive = DefaultInactiveRetention
	}
	return &Cleanup{client: c, reader: reader, deleter: deleter, log: log, now: now, config: config, warned: map[types.UID]struct{}{}}
}

// Register adds the cleanup to the manager.
//
// Required RBAC: dexproviders, tokenexchangeproviders, revocations, refreshtokens, authsessions list, watch (the
// cache); useridentities list, watch, get, update (the mark) and delete; refreshtokens, offlinesessionses get and
// delete, authsessions delete; revocations list past the cache.
func Register(mgr manager.Manager, config Config) error {
	log := ctrl.Log.WithName("identitycleanup")
	deleter := revoke.New(mgr.GetClient(), mgr.GetAPIReader(), log, nil)
	return mgr.Add(New(mgr.GetClient(), mgr.GetAPIReader(), deleter, log, nil, config))
}

// NeedLeaderElection makes the cleanup run on the leader only.
func (c *Cleanup) NeedLeaderElection() bool {
	return true
}

// interval is how often a pass runs: a fraction of the shorter retention in force, between 30 seconds and an hour.
func (c *Cleanup) interval() time.Duration {
	shorter := c.config.Orphaned
	if !c.config.KeepInactive {
		shorter = min(shorter, c.config.Inactive)
	}
	return min(max(shorter/4, minInterval), maxInterval)
}

// Start makes a pass at once and then every interval, until ctx ends.
func (c *Cleanup) Start(ctx context.Context) error {
	// The retentions come from the environment of the controller and are raised to the lifetime of the refresh tokens:
	// the log is where the values in force show.
	inactiveRetention := c.config.Inactive.String()
	if c.config.KeepInactive {
		inactiveRetention = "never"
	}
	c.log.Info("Started the cleanup of UserIdentity objects",
		"inactiveRetention", inactiveRetention,
		"orphanedRetention", c.config.Orphaned.String(),
		"interval", c.interval().String(),
	)
	for {
		if _, err := c.Run(ctx); err != nil && ctx.Err() == nil {
			c.log.Error(err, "Failed to delete the UserIdentity objects of the deleted DexProviders and the inactive pairs")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(c.interval()):
		}
	}
}

// Run makes one pass and returns how many identities it deleted.
func (c *Cleanup) Run(ctx context.Context) (int, error) {
	live, err := c.liveConnectors(ctx)
	if err != nil {
		return 0, err
	}

	// Read without a copy: the identities are the cache's own objects and are only read here; marks
	// re-read them, and a deletion goes through an object of its own.
	identities := controller.List(controller.UserIdentityGVK)
	if err := c.client.List(ctx, identities, client.InNamespace(naming.DexNamespace), client.UnsafeDisableDeepCopy); err != nil {
		return 0, fmt.Errorf("list useridentities: %w", err)
	}

	now := c.now()
	deleted := 0
	var errs []error
	for i := range identities.Items {
		gone, err := c.clean(ctx, &identities.Items[i], live, now)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if gone {
			deleted++
		}
	}
	return deleted, errors.Join(errs...)
}

// inactive reports whether the pair of a provider that exists has been idle for the inactive retention, never with
// KeepInactive.
func (c *Cleanup) inactive(identity *useridentity.Identity, now time.Time) bool {
	return !c.config.KeepInactive && now.Sub(identity.LastActivity()) >= c.config.Inactive
}

// deleteInactive deletes the identity of an inactive pair of a provider that exists, and what Dex keeps of the pair,
// when nothing of it still works. The cache may be behind a login, so the identity is read again.
func (c *Cleanup) deleteInactive(ctx context.Context, name string, now time.Time) (bool, error) {
	obj := controller.Object(controller.UserIdentityGVK)
	err := c.reader.Get(ctx, client.ObjectKey{Namespace: naming.DexNamespace, Name: name}, obj)
	switch {
	case apierrors.IsNotFound(err):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("get useridentity %s: %w", name, err)
	}
	identity := useridentity.FromUnstructured(obj)
	if !c.inactive(identity, now) || c.locked(identity, now) {
		return false, nil
	}
	userID, connectorID := identity.UserID(), identity.ConnectorID()
	revoked, err := c.pairRevoked(ctx, userID, connectorID)
	if err != nil || revoked {
		return false, err
	}

	var removed revoke.PairDeleted
	if userID != "" {
		offline, err := c.offlineSessions(ctx, userID, connectorID)
		if err != nil {
			return false, err
		}
		state, err := c.pairState(ctx, userID, connectorID, offline, now)
		if err != nil || state.inUse {
			return false, err
		}
		removed, err = c.deleteEnded(ctx, state)
		if errors.Is(err, errChanged) {
			c.log.V(1).Info("Kept the UserIdentity of an inactive pair, the pair changed meanwhile", "useridentity", name)
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("delete what Dex keeps of %s: %w", name, err)
		}
	}
	return c.deleteIdentity(ctx, obj, identity, "Deleted the UserIdentity of an inactive pair", removed)
}

// pairState is what Dex keeps of a pair besides its identity, as read before its deletion.
type pairState struct {
	// tokens and sessions are the refresh tokens and the browser sessions of the pair, all ended.
	tokens, sessions []unstructured.Unstructured
	// offline is the OfflineSessions of the pair, nil when there is none.
	offline *unstructured.Unstructured
	// inUse is whether a refresh token or a browser session of the pair still works; tokens and sessions are not
	// complete then.
	inUse bool
}

// pairState reads the refresh tokens and the browser sessions of the pair from the cache, and the tokens that offline
// refers to and the cache does not have from the API server. offline is nil for a look at the cache alone.
func (c *Cleanup) pairState(ctx context.Context, userID, connectorID string, offline *unstructured.Unstructured, now time.Time) (pairState, error) {
	state := pairState{offline: offline}
	if userID == "" {
		return state, nil
	}
	pairName := naming.OfflineTokenName(userID, connectorID)

	tokens, err := c.cached(ctx, controller.RefreshTokenGVK, controller.RefreshTokenPairField, pairName)
	if err != nil {
		return state, err
	}
	seen := make(map[string]struct{}, len(tokens))
	for i := range tokens {
		if !ownedBy(&tokens[i], userID, connectorID, "claims", "userID") {
			continue
		}
		seen[tokens[i].GetName()] = struct{}{}
		if c.tokenWorks(&tokens[i], now) {
			state.inUse = true
			return state, nil
		}
		state.tokens = append(state.tokens, tokens[i])
	}
	for _, id := range refreshRefs(offline) {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		token := controller.Object(controller.RefreshTokenGVK)
		err := c.reader.Get(ctx, client.ObjectKey{Namespace: naming.DexNamespace, Name: id}, token)
		switch {
		case apierrors.IsNotFound(err):
			// A reference left behind by a token deleted before.
			continue
		case err != nil:
			return state, fmt.Errorf("get refreshtoken %s: %w", id, err)
		}
		if !ownedBy(token, userID, connectorID, "claims", "userID") {
			continue
		}
		if c.tokenWorks(token, now) {
			state.inUse = true
			return state, nil
		}
		state.tokens = append(state.tokens, *token)
	}

	sessions, err := c.cached(ctx, controller.AuthSessionGVK, controller.AuthSessionPairField, pairName)
	if err != nil {
		return state, err
	}
	for i := range sessions {
		if !ownedBy(&sessions[i], userID, connectorID, "userID") {
			continue
		}
		if c.sessionWorks(&sessions[i], now) {
			state.inUse = true
			return state, nil
		}
		state.sessions = append(state.sessions, sessions[i])
	}
	return state, nil
}

// cached lists the objects of the kind that the cache index puts under the name of a pair.
func (c *Cleanup) cached(ctx context.Context, gvk schema.GroupVersionKind, field, pairName string) ([]unstructured.Unstructured, error) {
	list := controller.List(gvk)
	if err := c.client.List(ctx, list, client.InNamespace(naming.DexNamespace), client.MatchingFields{field: pairName}); err != nil {
		return nil, fmt.Errorf("list %s of %s: %w", gvk.Kind, pairName, err)
	}
	return list.Items, nil
}

// ownedBy reports whether obj belongs to the pair: the name of a pair is a hash of the user and the connector without
// a separator, so two pairs can share it. userPath is where obj keeps the user; the connector is connectorID.
func ownedBy(obj *unstructured.Unstructured, userID, connectorID string, userPath ...string) bool {
	owner, _, _ := unstructured.NestedString(obj.Object, userPath...)
	conn, _, _ := unstructured.NestedString(obj.Object, "connectorID")
	return owner == userID && conn == connectorID
}

// offlineSessions reads the OfflineSessions of the pair from the API server; nil when there is none, or when the one
// of that name belongs to another pair.
func (c *Cleanup) offlineSessions(ctx context.Context, userID, connectorID string) (*unstructured.Unstructured, error) {
	name := naming.OfflineTokenName(userID, connectorID)
	obj := controller.Object(controller.OfflineSessionsGVK)
	err := c.reader.Get(ctx, client.ObjectKey{Namespace: naming.DexNamespace, Name: name}, obj)
	switch {
	case apierrors.IsNotFound(err):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("get offlinesessions %s: %w", name, err)
	}
	owner, _, _ := unstructured.NestedString(obj.Object, "userID")
	conn, _, _ := unstructured.NestedString(obj.Object, "connID")
	if owner != userID || conn != connectorID {
		return nil, nil
	}
	return obj, nil
}

// refreshRefs are the IDs of the refresh tokens an OfflineSessions refers to: the names of the RefreshToken objects.
func refreshRefs(offline *unstructured.Unstructured) []string {
	if offline == nil {
		return nil
	}
	var ids []string
	for _, field := range []string{"refresh", "grants"} {
		entries, _, _ := unstructured.NestedMap(offline.Object, field)
		for _, raw := range entries {
			if entry, ok := raw.(map[string]any); ok {
				if id, _ := entry["ID"].(string); id != "" {
					ids = append(ids, id)
				}
			}
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// tokenWorks reports whether Dex still accepts the refresh token at now. A token whose times do not read is taken
// for one that works.
func (c *Cleanup) tokenWorks(token *unstructured.Unstructured, now time.Time) bool {
	createdAt, err := objectTime(token, "CreatedAt")
	if err == nil {
		var lastUsed time.Time
		if lastUsed, err = objectTime(token, "LastUsed"); err == nil {
			end := c.config.RefreshTokens.End(createdAt, lastUsed)
			return end.IsZero() || end.After(now)
		}
	}
	c.warnOnce(token.GetUID(), err, "Kept the UserIdentity of an inactive pair, a time of its refresh token does not read",
		"refreshToken", token.GetName())
	return true
}

// sessionWorks reports whether the browser session has not ended at now: the earlier of its idle and absolute expiry
// is after now, or Dex wrote neither. A session whose expiry does not read is taken for one that works.
func (c *Cleanup) sessionWorks(session *unstructured.Unstructured, now time.Time) bool {
	var expiry time.Time
	for _, field := range []string{"idleExpiry", "absoluteExpiry"} {
		t, err := objectTime(session, field)
		if err != nil {
			c.warnOnce(session.GetUID(), err, "Kept the UserIdentity of an inactive pair, the expiry of its browser session does not read",
				"authSession", session.GetName())
			return true
		}
		if t.Year() > 1 && (expiry.IsZero() || t.Before(expiry)) {
			expiry = t
		}
	}
	return expiry.IsZero() || now.Before(expiry)
}

// objectTime reads a time of a Dex object; a missing one is zero.
func objectTime(obj *unstructured.Unstructured, field string) (time.Time, error) {
	value, _, _ := unstructured.NestedString(obj.Object, field)
	t, err := controller.ParseRFC3339(value)
	if err != nil {
		return time.Time{}, fmt.Errorf("%s: %w", field, err)
	}
	if t == nil {
		return time.Time{}, nil
	}
	return *t, nil
}

// errChanged is a write of Dex to an object of the pair after it was read: a login or a refresh.
var errChanged = errors.New("changed after it was read")

// deleteEnded deletes the ended tokens and sessions of state, and its OfflineSessions, each with the UID and the
// resourceVersion read. It stops with errChanged at the first object written in the meantime.
func (c *Cleanup) deleteEnded(ctx context.Context, state pairState) (revoke.PairDeleted, error) {
	var removed revoke.PairDeleted
	for i := range state.tokens {
		deleted, err := c.deleteAsRead(ctx, &state.tokens[i])
		if err != nil {
			return removed, err
		}
		if deleted {
			removed.RefreshTokens++
		}
	}
	for i := range state.sessions {
		deleted, err := c.deleteAsRead(ctx, &state.sessions[i])
		if err != nil {
			return removed, err
		}
		if deleted {
			removed.AuthSessions++
		}
	}
	if state.offline != nil {
		deleted, err := c.deleteAsRead(ctx, state.offline)
		if err != nil {
			return removed, err
		}
		removed.OfflineSessions = deleted
	}
	return removed, nil
}

// deleteAsRead deletes obj with its UID and resourceVersion. One already gone is not an error; one written since it
// was read is errChanged.
func (c *Cleanup) deleteAsRead(ctx context.Context, obj *unstructured.Unstructured) (bool, error) {
	preconditions := client.Preconditions{}
	if uid := obj.GetUID(); uid != "" {
		preconditions.UID = &uid
	}
	if rv := obj.GetResourceVersion(); rv != "" {
		preconditions.ResourceVersion = &rv
	}
	target := controller.Object(obj.GroupVersionKind())
	target.SetNamespace(obj.GetNamespace())
	target.SetName(obj.GetName())
	err := c.client.Delete(ctx, target, preconditions)
	switch {
	case err == nil:
		return true, nil
	case apierrors.IsNotFound(err):
		return false, nil
	case apierrors.IsConflict(err):
		return false, fmt.Errorf("%s %s: %w", obj.GetKind(), obj.GetName(), errChanged)
	default:
		return false, fmt.Errorf("delete %s %s: %w", obj.GetKind(), obj.GetName(), err)
	}
}

// deleteUnlessKept deletes the identity of a pair of a deleted provider idle for its retention, and what Dex keeps of
// the pair, unless the account is locked or a Revocation of the pair is kept. Dex no longer writes anything of a
// connector it does not have, so nothing of the pair is checked or read again. It reports whether it deleted the
// identity.
func (c *Cleanup) deleteUnlessKept(
	ctx context.Context,
	obj *unstructured.Unstructured,
	identity *useridentity.Identity,
	now time.Time,
	reason string,
) (bool, error) {
	if c.locked(identity, now) {
		return false, nil
	}
	revoked, err := c.pairRevoked(ctx, identity.UserID(), identity.ConnectorID())
	if err != nil || revoked {
		return false, err
	}
	var removed revoke.PairDeleted
	if userID := identity.UserID(); userID != "" {
		if removed, err = c.deleter.DeletePair(ctx, userID, identity.ConnectorID()); err != nil {
			return false, fmt.Errorf("delete what Dex keeps of %s: %w", obj.GetName(), err)
		}
	}
	return c.deleteIdentity(ctx, obj, identity, reason, removed)
}

// locked reports whether the account is locked at now. A lock that does not read keeps the identity as well: it may
// be a lock that has not ended.
func (c *Cleanup) locked(identity *useridentity.Identity, now time.Time) bool {
	locked, err := identity.LockedAt(now)
	if err != nil {
		c.warnOnce(identity.Object().GetUID(), err, "Kept the UserIdentity, its lock does not read", "useridentity", identity.Object().GetName())
		return true
	}
	return locked
}

// warnOnce logs err about the object uid, unless it was logged before.
func (c *Cleanup) warnOnce(uid types.UID, err error, msg string, keysAndValues ...any) {
	if _, ok := c.warned[uid]; ok {
		return
	}
	c.warned[uid] = struct{}{}
	c.log.Error(err, msg, keysAndValues...)
}

// clean makes the pass over one identity and reports whether it deleted it.
func (c *Cleanup) clean(ctx context.Context, obj *unstructured.Unstructured, live map[string]struct{}, now time.Time) (bool, error) {
	identity := useridentity.FromUnstructured(obj)
	connectorID := identity.ConnectorID()
	if connectorID == "" || connectorID == naming.LocalConnectorID {
		return false, nil
	}
	since, marked := identity.OrphanedSince()
	if _, ok := live[connectorID]; ok {
		if marked {
			// The next pass counts the inactivity: the mark changes the resourceVersion the deletion needs.
			return false, c.mark(ctx, obj.GetName(), time.Time{})
		}
		if !c.inactive(identity, now) || c.locked(identity, now) {
			return false, nil
		}
		// Most pairs in use show it in the cache already, and cost no read of the API server on every pass.
		if state, err := c.pairState(ctx, identity.UserID(), identity.ConnectorID(), nil, now); err != nil || state.inUse {
			return false, err
		}
		return c.deleteInactive(ctx, obj.GetName(), now)
	}
	if !marked {
		// The retention counts from now on as well: the moment the provider went is not known otherwise.
		return false, c.mark(ctx, obj.GetName(), now)
	}
	if now.Sub(laterOf(identity.LastActivity(), since)) < c.config.Orphaned {
		return false, nil
	}
	return c.deleteUnlessKept(ctx, obj, identity, now, "Deleted the UserIdentity of a deleted DexProvider")
}

func laterOf(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// mark sets OrphanedSinceAnnotation to at, or removes it when at is zero. The identity is read fresh and written with
// the resourceVersion read, so nothing Dex keeps in it is lost: the cache holds it without its secrets.
func (c *Cleanup) mark(ctx context.Context, name string, at time.Time) error {
	_, err := useridentity.Mutate(ctx, c.reader, c.client, name, func(current *useridentity.Identity) (*useridentity.Identity, error) {
		if current == nil {
			return nil, nil
		}
		_, marked := current.OrphanedSince()
		switch {
		case at.IsZero() && marked:
			current.ClearOrphanedSince()
		case !at.IsZero() && !marked:
			current.SetOrphanedSince(at)
		default:
			return nil, nil
		}
		return current, nil
	})
	if err != nil {
		return fmt.Errorf("mark useridentity %s: %w", name, err)
	}
	return nil
}

// pairRevoked reports whether a Revocation of the pair is kept. A new identity starts at generation 0, and the
// subscribers would refuse its tokens below the generation of the revocation until it expires. The revocations are
// read past the cache, which may not have one written a moment ago.
func (c *Cleanup) pairRevoked(ctx context.Context, userID, connectorID string) (bool, error) {
	if userID == "" {
		return false, nil
	}
	list := controller.List(controller.RevocationGVK)
	if err := c.reader.List(ctx, list, client.InNamespace(naming.DexNamespace),
		client.MatchingLabels{revocation.PairLabel: naming.OfflineTokenName(userID, connectorID)}); err != nil {
		return false, fmt.Errorf("list the revocations of %s: %w", naming.OfflineTokenName(userID, connectorID), err)
	}
	return len(list.Items) > 0, nil
}

// liveConnectors are the connector IDs whose identities go by the inactive retention: the names of the DexProviders,
// enabled or not, and the connectors of the TokenExchangeProviders.
func (c *Cleanup) liveConnectors(ctx context.Context) (map[string]struct{}, error) {
	live := map[string]struct{}{}

	providers := controller.List(controller.DexProviderGVK)
	if err := c.client.List(ctx, providers); err != nil {
		return nil, fmt.Errorf("list dexproviders: %w", err)
	}
	for i := range providers.Items {
		live[providers.Items[i].GetName()] = struct{}{}
	}

	exchanges := controller.List(controller.TokenExchangeProviderGVK)
	if err := c.client.List(ctx, exchanges); err != nil {
		return nil, fmt.Errorf("list tokenexchangeproviders: %w", err)
	}
	for i := range exchanges.Items {
		if id, _, _ := unstructured.NestedString(exchanges.Items[i].Object, "status", "connectorID"); id != "" {
			live[id] = struct{}{}
		}
	}
	return live, nil
}

// deleteIdentity deletes the identity once what Dex keeps of the pair is gone (removed): a failure on the way leaves the
// identity, and the next pass starts again. The identity goes with the UID and the resourceVersion read, so one that
// Dex has written in the meantime, a login of the user, stays. It reports whether it deleted the identity: one already
// gone is not counted or logged. reason is the message of the log record.
func (c *Cleanup) deleteIdentity(
	ctx context.Context,
	obj *unstructured.Unstructured,
	identity *useridentity.Identity,
	reason string,
	removed revoke.PairDeleted,
) (bool, error) {
	uid, resourceVersion := obj.GetUID(), obj.GetResourceVersion()
	target := controller.Object(controller.UserIdentityGVK)
	target.SetNamespace(obj.GetNamespace())
	target.SetName(obj.GetName())
	err := c.client.Delete(ctx, target, client.Preconditions{UID: &uid, ResourceVersion: &resourceVersion})
	switch {
	case apierrors.IsNotFound(err), apierrors.IsConflict(err):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("delete useridentity %s: %w", obj.GetName(), err)
	}
	c.log.Info(reason,
		"connectorID", identity.ConnectorID(),
		"useridentity", obj.GetName(),
		"refreshTokensDeleted", removed.RefreshTokens,
		"authSessionsDeleted", removed.AuthSessions,
		"lastActivity", identity.LastActivity().UTC().Format(time.RFC3339),
	)
	return true, nil
}
