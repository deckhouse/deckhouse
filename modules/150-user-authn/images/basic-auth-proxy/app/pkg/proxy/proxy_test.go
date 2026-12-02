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

package proxy

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"

	"basic-auth-proxy/pkg/proxy/provider"
	"basic-auth-proxy/pkg/revocation"
)

// fakeProvider records call count and the last ctx for cache assertions.
type fakeProvider struct {
	calls  atomic.Int64
	groups []string
	err    error
	// identities, by password, carry the subject and generation of the token Dex issued.
	identities map[string]provider.Identity

	lastCtx atomic.Pointer[context.Context]
}

func (p *fakeProvider) ValidateCredentials(ctx context.Context, _, password string) (provider.Identity, error) {
	p.calls.Add(1)
	p.lastCtx.Store(&ctx)
	if p.err != nil {
		return provider.Identity{}, p.err
	}
	if identity, ok := p.identities[password]; ok {
		return identity, nil
	}
	return provider.Identity{Groups: p.groups}, nil
}

// newTestHandler wires a Handler to a fakeProvider and closes the ttlcache
// janitor on test end so goroutines don't leak.
func newTestHandler(t *testing.T, p *fakeProvider, authTTL, groupsTTL time.Duration) *Handler {
	t.Helper()
	h := New()
	h.provider = p
	h.AuthCacheTTL = authTTL
	h.GroupsCacheTTL = groupsTTL
	t.Cleanup(func() {
		h.cache.Close()
	})
	return h
}

func TestHandler_ValidateCredentials(t *testing.T) {
	t.Parallel()

	authErr := errors.New("invalid_grant")

	tests := []struct {
		name      string
		newProv   func() *fakeProvider
		login     string
		password  string
		repeats   int
		wantErr   error
		wantGrps  []string
		wantCalls int64
	}{
		{
			name:      "negative result is cached and returned as error on every hit",
			newProv:   func() *fakeProvider { return &fakeProvider{err: authErr} },
			login:     "user",
			password:  "wrong",
			repeats:   3,
			wantErr:   authErr,
			wantGrps:  nil,
			wantCalls: 1,
		},
		{
			name:      "positive result with groups is cached",
			newProv:   func() *fakeProvider { return &fakeProvider{groups: []string{"admins", "devs"}} },
			login:     "alice",
			password:  "ok",
			repeats:   3,
			wantErr:   nil,
			wantGrps:  []string{"admins", "devs"},
			wantCalls: 1,
		},
		{
			name:      "successful auth with empty groups (LDAP getUserInfo=false) is cached as success",
			newProv:   func() *fakeProvider { return &fakeProvider{} },
			login:     "bob",
			password:  "ok",
			repeats:   3,
			wantErr:   nil,
			wantGrps:  nil,
			wantCalls: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()

			p := tt.newProv()
			h := newTestHandler(t, p, 10*time.Second, 2*time.Minute)

			for i := range tt.repeats {
				groups, err := h.validateCredentials(ctx, tt.login, tt.password)
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("call %d: got err %v, want %v", i, err, tt.wantErr)
				}
				if !slices.Equal(groups, tt.wantGrps) {
					t.Fatalf("call %d: got groups %v, want %v", i, groups, tt.wantGrps)
				}
			}

			if got := p.calls.Load(); got != tt.wantCalls {
				t.Fatalf("provider call count: got %d, want %d (cache must serve repeats)", got, tt.wantCalls)
			}
		})
	}
}

// TestHandler_NegativeCacheExpiresAndProviderIsRetried checks that after
// AuthCacheTTL the negative entry is gone and the provider is hit again.
// Uses wall-clock sleep because ttlcache's janitor goroutine deadlocks
// testing/synctest; TTL is kept tiny so the test stays sub-second.
func TestHandler_NegativeCacheExpiresAndProviderIsRetried(t *testing.T) {
	t.Parallel()

	const (
		ttl  = 50 * time.Millisecond
		wait = 200 * time.Millisecond
	)

	p := &fakeProvider{err: errors.New("invalid_grant")}
	h := newTestHandler(t, p, ttl, 2*time.Minute)

	if _, err := h.validateCredentials(t.Context(), "u", "wrong"); err == nil {
		t.Fatal("first call: expected error, got nil")
	}
	if _, err := h.validateCredentials(t.Context(), "u", "wrong"); err == nil {
		t.Fatal("second call (cache hit): expected error, got nil")
	}
	if got := p.calls.Load(); got != 1 {
		t.Fatalf("provider calls before expiry: got %d, want 1", got)
	}

	time.Sleep(wait)

	if _, err := h.validateCredentials(t.Context(), "u", "wrong"); err == nil {
		t.Fatal("third call (after expiry): expected error, got nil")
	}
	if got := p.calls.Load(); got != 2 {
		t.Fatalf("provider calls after expiry: got %d, want 2 (cache must have expired)", got)
	}
}

// TestHandler_UnexpectedCacheTypeIsRefetched: an unexpected cache value
// type must not panic and must trigger a refetch from the provider.
func TestHandler_UnexpectedCacheTypeIsRefetched(t *testing.T) {
	t.Parallel()

	want := []string{"g1"}
	p := &fakeProvider{groups: want}
	h := newTestHandler(t, p, 10*time.Second, 2*time.Minute)

	key := h.cacheKey("u", "p")
	h.cache.SetWithTTL(key, "garbage-not-a-cacheEntry", 10*time.Second)

	got, err := h.validateCredentials(t.Context(), "u", "p")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if c := p.calls.Load(); c != 1 {
		t.Fatalf("provider calls: got %d, want 1 (unexpected cache type must trigger refetch)", c)
	}
}

const (
	janeSubject = "CgRqYW5lEgVsb2NhbA"
	jdoeSubject = "CiNjbj1qZG9lLG91PXBlb3BsZSxkYz1leGFtcGxlLGRjPW9yZxIEbGRhcA"
)

// ldapIdentities are the tokens Dex issues for LDAP users, by password: jane signed in twice, before
// and after a revocation of generation 2.
func ldapIdentities() map[string]provider.Identity {
	return map[string]provider.Identity{
		"jane-old": {Groups: []string{"devs"}, Subject: janeSubject, Generation: 1},
		"jane-new": {Groups: []string{"devs"}, Subject: janeSubject, Generation: 3},
		"jdoe":     {Groups: []string{"ops"}, Subject: jdoeSubject},
	}
}

// fixedGenerations is a generationSource with the revoked generations known in advance.
type fixedGenerations map[string]uint64

func (g fixedGenerations) Generation(subject string) uint64 { return g[subject] }

// validateAll checks the credentials of every password of ldapIdentities once.
func validateAll(t *testing.T, h *Handler) {
	t.Helper()
	for _, password := range []string{"jane-old", "jane-new", "jdoe"} {
		if _, err := h.validateCredentials(t.Context(), "user", password); err != nil {
			t.Fatalf("validate %s: %v", password, err)
		}
	}
}

// cached reports whether the check of a password of ldapIdentities is cached.
func cached(h *Handler, password string) bool {
	_, ok := h.cache.Get(h.cacheKey("user", password))
	return ok
}

func TestHandler_RevokeEvictsTheRevokedGenerations(t *testing.T) {
	t.Parallel()

	p := &fakeProvider{identities: ldapIdentities()}
	h := newTestHandler(t, p, 10*time.Second, 2*time.Minute)

	validateAll(t, h)
	validateAll(t, h)
	if got := p.calls.Load(); got != 3 {
		t.Fatalf("provider calls = %d, want 3: every check is cached", got)
	}

	// Generation 2 revokes the older token of jane. Her newer token and the other user stay cached.
	h.revoke(janeSubject, 2)
	if cached(h, "jane-old") || !cached(h, "jane-new") || !cached(h, "jdoe") {
		t.Fatalf("cached after revoking generation 2: jane-old %v, jane-new %v, jdoe %v, want false, true, true",
			cached(h, "jane-old"), cached(h, "jane-new"), cached(h, "jdoe"))
	}

	// The same event again, as an update delivers it, evicts nothing more.
	h.revoke(janeSubject, 2)
	if !cached(h, "jane-new") || !cached(h, "jdoe") {
		t.Fatal("the same revocation again evicted a check it does not revoke")
	}

	// A token without d8_gen has generation 0, and any revocation evicts it.
	h.revoke(jdoeSubject, 1)
	if cached(h, "jdoe") {
		t.Fatal("the check of jdoe is cached after its revocation")
	}

	// The next requests with the revoked tokens go to Dex.
	validateAll(t, h)
	if got := p.calls.Load(); got != 5 {
		t.Fatalf("provider calls = %d, want 5", got)
	}
}

func TestHandler_DoesNotCacheARevokedToken(t *testing.T) {
	t.Parallel()

	p := &fakeProvider{identities: ldapIdentities()}
	h := newTestHandler(t, p, 10*time.Second, 2*time.Minute)
	// The revocation of generation 2 is known before Dex's answer arrives: Dex issued the token of
	// generation 1 while the revocation was being written.
	h.revocations = fixedGenerations{janeSubject: 2}

	for i := range 2 {
		groups, err := h.validateCredentials(t.Context(), "jane", "jane-old")
		if err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
		if !slices.Equal(groups, []string{"devs"}) {
			t.Fatalf("call %d: groups = %v, want [devs]", i, groups)
		}
	}
	if got := p.calls.Load(); got != 2 {
		t.Fatalf("provider calls = %d, want 2: a revoked token is not cached", got)
	}

	// A token of the current generation is cached as usual.
	for range 2 {
		if _, err := h.validateCredentials(t.Context(), "jane", "jane-new"); err != nil {
			t.Fatal(err)
		}
	}
	if got := p.calls.Load(); got != 3 {
		t.Fatalf("provider calls = %d, want 3", got)
	}
}

func TestHandler_KeepsTheSubjectIndexInStepWithTheCache(t *testing.T) {
	t.Parallel()

	const ttl = 50 * time.Millisecond

	p := &fakeProvider{identities: ldapIdentities()}
	h := newTestHandler(t, p, ttl, ttl)

	validateAll(t, h)
	h.cacheMu.Lock()
	indexed := h.subjects.len()
	h.cacheMu.Unlock()
	if indexed != 3 {
		t.Fatalf("indexed entries = %d, want 3", indexed)
	}

	// A failed check replaces the successful one under the same key, and the key leaves the index.
	h.store(h.cacheKey("user", "jdoe"), cacheEntry{err: errors.New("invalid_grant")}, time.Minute)
	h.cacheMu.Lock()
	indexed = h.subjects.len()
	h.cacheMu.Unlock()
	if indexed != 2 {
		t.Fatalf("indexed entries = %d after a failed check, want 2", indexed)
	}

	// Expired entries leave the index as well.
	deadline := time.Now().Add(5 * time.Second)
	for {
		h.cacheMu.Lock()
		indexed = h.subjects.len()
		h.cacheMu.Unlock()
		if indexed == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("indexed entries = %d long after their TTL, want 0", indexed)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestHandler_RevokeRacesWithValidation(t *testing.T) {
	t.Parallel()

	p := &fakeProvider{identities: ldapIdentities()}
	h := newTestHandler(t, p, 10*time.Second, 2*time.Minute)

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 100 {
				validateAll(t, h)
			}
		})
	}
	for generation := range uint64(100) {
		h.revoke(janeSubject, generation)
	}
	wg.Wait()

	// After a revocation above every generation nothing of jane stays cached.
	h.revoke(janeSubject, 100)
	h.cacheMu.Lock()
	_, janeIndexed := h.subjects.bySubject[janeSubject]
	h.cacheMu.Unlock()
	if janeIndexed {
		t.Fatal("jane is still indexed after the revocation of every generation")
	}
	for _, password := range []string{"jane-old", "jane-new"} {
		if cached(h, password) {
			t.Fatalf("the check with %s is still cached", password)
		}
	}
}

// TestHandler_EvictsOnARevocationEvent follows a Revocation object from the API to the cache.
func TestHandler_EvictsOnARevocationEvent(t *testing.T) {
	t.Parallel()

	client := fake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{revocation.GVR: "RevocationList"})
	// The watch is fed by hand: an object the fake client creates between the list and the watch of
	// the informer would never reach it.
	revocations := watch.NewFake()
	client.PrependWatchReactor("revocations", k8stesting.DefaultWatchReactor(revocations, nil))

	p := &fakeProvider{identities: ldapIdentities()}
	h := newTestHandler(t, p, 10*time.Second, 2*time.Minute)

	watcher, err := revocation.New(client, h.revoke)
	if err != nil {
		t.Fatalf("revocation.New() error = %v", err)
	}
	h.revocations = watcher

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		watcher.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	validateAll(t, h)
	if !cached(h, "jane-old") {
		t.Fatal("the check is not cached")
	}

	// The controller revokes generation 2 of jane, after Lock, ResetPassword or Logout.
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		revocations.Add(&unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "dex.coreos.com/v1",
			"kind":       "Revocation",
			"metadata":   map[string]any{"name": "pair-jane-g2", "namespace": revocation.Namespace},
			"type":       "pair",
			"subject":    janeSubject,
			"generation": int64(2),
			"reason":     "Lock",
		}})
	}()
	select {
	case <-sent:
	case <-time.After(5 * time.Second):
		t.Fatal("the watcher did not take the revocation event")
	}

	deadline := time.Now().Add(5 * time.Second)
	for cached(h, "jane-old") {
		if time.Now().After(deadline) {
			t.Fatal("the revoked check is still cached")
		}
		time.Sleep(5 * time.Millisecond)
	}

	if !cached(h, "jane-new") {
		t.Error("the check with the newer token was evicted as well")
	}
	if !cached(h, "jdoe") {
		t.Error("the check of another user was evicted")
	}

	// The next request with the revoked token goes to Dex.
	calls := p.calls.Load()
	if _, err := h.validateCredentials(t.Context(), "user", "jane-old"); err != nil {
		t.Fatal(err)
	}
	if got := p.calls.Load(); got != calls+1 {
		t.Fatalf("provider calls = %d, want %d", got, calls+1)
	}
}

// TestHandler_CacheKey_DoesNotLeakPassword: password must not appear in
// the cache key (HMAC, not concatenation).
func TestHandler_CacheKey_DoesNotLeakPassword(t *testing.T) {
	t.Parallel()

	const password = "s3cr3t-do-not-leak"
	h := newTestHandler(t, &fakeProvider{}, 10*time.Second, 2*time.Minute)

	key := h.cacheKey("alice", password)
	if len(key) == 0 {
		t.Fatal("expected non-empty cache key")
	}
	if bytes.Contains([]byte(key), []byte(password)) {
		t.Fatal("password leaked into cache key (must be hashed, not concatenated)")
	}

	// Determinism: same inputs → same key.
	if h.cacheKey("alice", password) != key {
		t.Fatal("cache key must be deterministic for the lifetime of the Handler")
	}

	// Different password → different key.
	if h.cacheKey("alice", password+"x") == key {
		t.Fatal("different password must yield different cache key")
	}

	// Per-process key: a second Handler must derive a different key for the
	// same inputs (no cross-process predictable key).
	h2 := newTestHandler(t, &fakeProvider{}, 10*time.Second, 2*time.Minute)
	if h2.cacheKey("alice", password) == key {
		t.Fatal("cache key must be derived with a per-process random HMAC key")
	}
}

// TestHandler_CacheKey_DomainSeparation: pairs with identical
// concatenations must produce different keys (length-prefix is in effect).
func TestHandler_CacheKey_DomainSeparation(t *testing.T) {
	t.Parallel()

	h := newTestHandler(t, &fakeProvider{}, 10*time.Second, 2*time.Minute)

	tests := []struct {
		name            string
		loginA, passwdA string
		loginB, passwdB string
	}{
		{"plain concat collision", "ab", "cd", "a", "bcd"},
		{"nul-byte collision", "attacker\x00", "X", "attacker", "\x00X"},
		{"colon-byte collision", "user", ":secret", "user:", "secret"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if h.cacheKey(tt.loginA, tt.passwdA) == h.cacheKey(tt.loginB, tt.passwdB) {
				t.Fatalf("cache key collision between (%q,%q) and (%q,%q): length-prefixing missing?",
					tt.loginA, tt.passwdA, tt.loginB, tt.passwdB)
			}
		})
	}
}

// TestHandler_ServeHTTP is the e2e regression for the cache-bypass and
// the X-Remote-* header-injection privesc.
func TestHandler_ServeHTTP(t *testing.T) {
	t.Parallel()

	type upstreamObservation struct {
		headers http.Header
	}

	tests := []struct {
		name              string
		provider          *fakeProvider
		basicAuth         [2]string
		extraHeaders      http.Header
		repeats           int
		wantStatus        int
		wantUpstream      int64
		wantProvCalls     int64
		wantBasicAuth     bool
		assertLastRequest func(t *testing.T, obs upstreamObservation)
	}{
		{
			name:          "valid credentials are proxied upstream and cached",
			provider:      &fakeProvider{groups: []string{"devs"}},
			basicAuth:     [2]string{"alice", "ok"},
			repeats:       3,
			wantStatus:    http.StatusOK,
			wantUpstream:  3,
			wantProvCalls: 1,
			wantBasicAuth: true,
			assertLastRequest: func(t *testing.T, obs upstreamObservation) {
				t.Helper()
				if got := obs.headers.Get("X-Remote-User"); got != "alice" {
					t.Fatalf("X-Remote-User: got %q, want %q", got, "alice")
				}
				if got := obs.headers.Values("X-Remote-Group"); !slices.Equal(got, []string{"devs"}) {
					t.Fatalf("X-Remote-Group: got %v, want %v", got, []string{"devs"})
				}
			},
		},
		{
			name:          "invalid credentials yield 403 on every call within AuthCacheTTL (bypass regression)",
			provider:      &fakeProvider{err: errors.New("invalid_grant")},
			basicAuth:     [2]string{"user", "wrong"},
			repeats:       3,
			wantStatus:    http.StatusForbidden,
			wantUpstream:  0,
			wantProvCalls: 1,
			wantBasicAuth: true,
		},
		{
			name:          "request without basic auth yields 401",
			provider:      &fakeProvider{},
			repeats:       1,
			wantStatus:    http.StatusUnauthorized,
			wantUpstream:  0,
			wantProvCalls: 0,
			wantBasicAuth: false,
		},
		{
			name:      "client-supplied X-Remote-* headers MUST NOT leak to upstream (privilege escalation regression)",
			provider:  &fakeProvider{groups: []string{"devs"}},
			basicAuth: [2]string{"alice", "ok"},
			extraHeaders: http.Header{
				"X-Remote-User":           []string{"attacker"},
				"X-Remote-Group":          []string{"system:masters", "system:cluster-admins"},
				"X-Remote-Extra-Scopes":   []string{"cluster-admin"},
				"X-Remote-Extra-Whatever": []string{"evil"},
			},
			repeats:       1,
			wantStatus:    http.StatusOK,
			wantUpstream:  1,
			wantProvCalls: 1,
			wantBasicAuth: true,
			assertLastRequest: func(t *testing.T, obs upstreamObservation) {
				t.Helper()
				if got := obs.headers.Get("X-Remote-User"); got != "alice" {
					t.Fatalf("X-Remote-User: got %q, want %q (client-supplied value must be overwritten)", got, "alice")
				}
				if got := obs.headers.Values("X-Remote-Group"); !slices.Equal(got, []string{"devs"}) {
					t.Fatalf("X-Remote-Group: got %v, want %v (client-supplied groups must not leak)", got, []string{"devs"})
				}
				for k := range obs.headers {
					if len(k) >= len(extraHeaderPrefix) && k[:len(extraHeaderPrefix)] == extraHeaderPrefix {
						t.Fatalf("X-Remote-Extra-* header %q must not be forwarded, got %v", k, obs.headers.Values(k))
					}
				}
				if got := obs.headers.Get("Authorization"); got != "" {
					t.Fatalf("Authorization header must be stripped, got %q", got)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var (
				upstreamHits atomic.Int64
				lastObs      atomic.Pointer[upstreamObservation]
			)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				upstreamHits.Add(1)
				obs := upstreamObservation{headers: r.Header.Clone()}
				lastObs.Store(&obs)
				w.WriteHeader(http.StatusOK)
			}))
			t.Cleanup(upstream.Close)

			u, err := url.Parse(upstream.URL)
			if err != nil {
				t.Fatalf("parse upstream url: %v", err)
			}

			h := newTestHandler(t, tt.provider, 10*time.Second, 2*time.Minute)
			h.reverseProxy = httputil.NewSingleHostReverseProxy(u)

			for i := range tt.repeats {
				rec := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodGet, "/api/v1/namespaces", nil)
				if tt.wantBasicAuth {
					req.SetBasicAuth(tt.basicAuth[0], tt.basicAuth[1])
				}
				for k, vs := range tt.extraHeaders {
					for _, v := range vs {
						req.Header.Add(k, v)
					}
				}

				h.ServeHTTP(rec, req)

				if rec.Code != tt.wantStatus {
					t.Fatalf("call %d: status got %d, want %d", i, rec.Code, tt.wantStatus)
				}
			}

			if got := upstreamHits.Load(); got != tt.wantUpstream {
				t.Fatalf("upstream hits: got %d, want %d", got, tt.wantUpstream)
			}
			if got := tt.provider.calls.Load(); got != tt.wantProvCalls {
				t.Fatalf("provider calls: got %d, want %d", got, tt.wantProvCalls)
			}
			if tt.assertLastRequest != nil {
				obs := lastObs.Load()
				if obs == nil {
					t.Fatal("expected upstream to be called at least once")
				}
				tt.assertLastRequest(t, *obs)
			}
		})
	}
}

// M4: the address of the end client, which Dex counts the failed password grants of, is the one
// the ingress controller saw: X-Real-IP from ingress-nginx, else the last hop of X-Forwarded-For
// from a gateway, else the peer.
func TestClientAddress(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		remoteAddr string
		headers    http.Header
		expected   string
	}{
		{
			name:       "x-real-ip of ingress-nginx",
			remoteAddr: "10.111.0.5:41234",
			headers:    http.Header{"X-Real-Ip": {"203.0.113.7"}, "X-Forwarded-For": {"198.51.100.1, 203.0.113.7"}},
			expected:   "203.0.113.7",
		},
		{
			name:       "the last hop of x-forwarded-for of a gateway",
			remoteAddr: "10.111.0.6:41234",
			headers:    http.Header{"X-Forwarded-For": {"198.51.100.1", "192.0.2.10, 203.0.113.8"}},
			expected:   "203.0.113.8",
		},
		{
			name:       "x-real-ip that a gateway passed from the client",
			remoteAddr: "10.111.0.6:41234",
			headers:    http.Header{"X-Real-Ip": {"203.0.113.77"}, "X-Forwarded-For": {"198.51.100.9"}},
			expected:   "198.51.100.9",
		},
		{
			// The gateway drops X-Forwarded-For of a peer it does not trust and passes X-Real-IP.
			name:       "x-real-ip without x-forwarded-for",
			remoteAddr: "10.111.0.6:41234",
			headers:    http.Header{"X-Real-Ip": {"203.0.113.9"}},
			expected:   "10.111.0.6",
		},
		{
			name:       "x-real-ip that is not an address",
			remoteAddr: "10.111.0.6:41234",
			headers:    http.Header{"X-Real-Ip": {"unknown"}, "X-Forwarded-For": {"203.0.113.9"}},
			expected:   "203.0.113.9",
		},
		{
			name:       "the peer without the headers",
			remoteAddr: "[2001:db8::1]:41234",
			expected:   "2001:db8::1",
		},
		{
			name:       "the peer when x-forwarded-for ends with garbage",
			remoteAddr: "10.111.0.7:41234",
			headers:    http.Header{"X-Forwarded-For": {"203.0.113.9, garbage"}},
			expected:   "10.111.0.7",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(http.MethodGet, "/api", nil)
			req.RemoteAddr = tt.remoteAddr
			for k, vs := range tt.headers {
				for _, v := range vs {
					req.Header.Add(k, v)
				}
			}
			if got := clientAddress(req); got != tt.expected {
				t.Errorf("clientAddress = %q, want %q", got, tt.expected)
			}
		})
	}
}

// The check of the credentials carries the address of the end client to the provider.
func TestHandler_ServeHTTPPassesTheClientAddress(t *testing.T) {
	t.Parallel()

	p := &fakeProvider{groups: []string{"devs"}}
	h := newTestHandler(t, p, 10*time.Second, 2*time.Minute)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	t.Cleanup(upstream.Close)
	u, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	h.reverseProxy = httputil.NewSingleHostReverseProxy(u)

	req := httptest.NewRequest(http.MethodGet, "/api", nil)
	req.SetBasicAuth("alice", "ok")
	req.Header.Set("X-Forwarded-For", "203.0.113.7")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	ctx := p.lastCtx.Load()
	if ctx == nil {
		t.Fatal("the provider was not called")
	}
	if got := provider.ClientAddress(*ctx); got != "203.0.113.7" {
		t.Errorf("client address = %q, want 203.0.113.7", got)
	}
}

// TestHandler_ReservedIdentitiesFromDirectory is the e2e regression for the
// privilege escalation available to a directory administrator: a group named
// system:masters in LDAP/OIDC/Crowd used to reach kube-apiserver verbatim.
// Assertions are on the headers observed by the upstream, so they pin the
// behaviour through modifyRequest rather than through the helper alone.
func TestHandler_ReservedIdentitiesFromDirectory(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		login      string
		provGroups []string
		wantStatus int
		wantHits   int64
		wantUser   string
		wantGroups []string
	}{
		{
			name:       "an ordinary directory group reaches the upstream unchanged",
			login:      "alice",
			provGroups: []string{"devs"},
			wantStatus: http.StatusOK,
			wantHits:   1,
			wantUser:   "alice",
			wantGroups: []string{"devs"},
		},
		{
			name:       "a directory group named system:masters is dropped",
			login:      "alice",
			provGroups: []string{"devs", "system:masters"},
			wantStatus: http.StatusOK,
			wantHits:   1,
			wantUser:   "alice",
			wantGroups: []string{"devs"},
		},
		{
			name:       "a directory group named system:authenticated is dropped",
			login:      "alice",
			provGroups: []string{"system:authenticated", "devs"},
			wantStatus: http.StatusOK,
			wantHits:   1,
			wantUser:   "alice",
			wantGroups: []string{"devs"},
		},
		{
			name:       "a group that merely contains system: is kept",
			login:      "alice",
			provGroups: []string{"acme:system:masters", "not-system:masters", "systems"},
			wantStatus: http.StatusOK,
			wantHits:   1,
			wantUser:   "alice",
			wantGroups: []string{"acme:system:masters", "not-system:masters", "systems"},
		},
		{
			name:       "a user with no directory groups authenticates without group headers",
			login:      "alice",
			provGroups: nil,
			wantStatus: http.StatusOK,
			wantHits:   1,
			wantUser:   "alice",
			wantGroups: nil,
		},
		{
			name:       "a user whose every group is reserved still authenticates, with no group headers",
			login:      "alice",
			provGroups: []string{"system:masters", "system:authenticated"},
			wantStatus: http.StatusOK,
			wantHits:   1,
			wantUser:   "alice",
			wantGroups: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var (
				upstreamHits atomic.Int64
				lastHeaders  atomic.Pointer[http.Header]
			)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				upstreamHits.Add(1)
				headers := r.Header.Clone()
				lastHeaders.Store(&headers)
				w.WriteHeader(http.StatusOK)
			}))
			t.Cleanup(upstream.Close)

			u, err := url.Parse(upstream.URL)
			if err != nil {
				t.Fatalf("parse upstream url: %v", err)
			}

			h := newTestHandler(t, &fakeProvider{groups: tt.provGroups}, 10*time.Second, 2*time.Minute)
			h.reverseProxy = httputil.NewSingleHostReverseProxy(u)

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/namespaces", nil)
			req.SetBasicAuth(tt.login, "ok")

			h.ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status: got %d, want %d", rec.Code, tt.wantStatus)
			}
			if got := upstreamHits.Load(); got != tt.wantHits {
				t.Fatalf("upstream hits: got %d, want %d", got, tt.wantHits)
			}
			if tt.wantHits == 0 {
				return
			}

			headers := lastHeaders.Load()
			if headers == nil {
				t.Fatal("expected the upstream to observe a request")
			}
			if got := headers.Get("X-Remote-User"); got != tt.wantUser {
				t.Fatalf("X-Remote-User: got %q, want %q", got, tt.wantUser)
			}
			if got := headers.Values("X-Remote-Group"); !slices.Equal(got, tt.wantGroups) {
				t.Fatalf("X-Remote-Group: got %v, want %v", got, tt.wantGroups)
			}
		})
	}
}

// TestHandler_ReservedUsernameIsRefused drives modifyRequest directly rather
// than ServeHTTP: RFC 7617 gives the first colon to the user-id/password
// separator, so basic auth cannot carry a "system:"-prefixed login at all
// (SetBasicAuth("system:masters", "pw") is read back as user "system"). The
// guard is defence in depth at the choke point, for any caller that does not
// source the login from r.BasicAuth.
func TestHandler_ReservedUsernameIsRefused(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		login      string
		wantStatus int
		wantHits   int64
	}{
		{
			name:       "a user named system:masters is refused with the credentials failure",
			login:      "system:masters",
			wantStatus: http.StatusForbidden,
			wantHits:   0,
		},
		{
			name:       "a user named system:kube-controller-manager is refused",
			login:      "system:kube-controller-manager",
			wantStatus: http.StatusForbidden,
			wantHits:   0,
		},
		{
			name:       "a login that merely contains system: is proxied",
			login:      "acme:system:bob",
			wantStatus: http.StatusOK,
			wantHits:   1,
		},
		{
			name:       "an ordinary login is proxied",
			login:      "alice",
			wantStatus: http.StatusOK,
			wantHits:   1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var (
				upstreamHits atomic.Int64
				lastHeaders  atomic.Pointer[http.Header]
			)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				upstreamHits.Add(1)
				headers := r.Header.Clone()
				lastHeaders.Store(&headers)
				w.WriteHeader(http.StatusOK)
			}))
			t.Cleanup(upstream.Close)

			u, err := url.Parse(upstream.URL)
			if err != nil {
				t.Fatalf("parse upstream url: %v", err)
			}

			h := newTestHandler(t, &fakeProvider{}, 10*time.Second, 2*time.Minute)
			h.reverseProxy = httputil.NewSingleHostReverseProxy(u)

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/namespaces", nil)

			h.modifyRequest(rec, req, tt.login, []string{"devs"})

			if rec.Code != tt.wantStatus {
				t.Fatalf("status: got %d, want %d", rec.Code, tt.wantStatus)
			}
			if got := upstreamHits.Load(); got != tt.wantHits {
				t.Fatalf("upstream hits: got %d, want %d", got, tt.wantHits)
			}
			if tt.wantHits == 0 {
				if got := req.Header.Get("X-Remote-User"); got != "" {
					t.Fatalf("X-Remote-User must not be set on a refused request, got %q", got)
				}
				return
			}

			headers := lastHeaders.Load()
			if headers == nil {
				t.Fatal("expected the upstream to observe a request")
			}
			if got := headers.Get("X-Remote-User"); got != tt.login {
				t.Fatalf("X-Remote-User: got %q, want %q", got, tt.login)
			}
		})
	}
}

// TestHandler_BasicAuthCannotCarryAReservedUsername pins the RFC 7617 parsing
// that keeps the reserved-username case unreachable from the network: the
// login is truncated at the first colon, so it can never bear the prefix.
func TestHandler_BasicAuthCannotCarryAReservedUsername(t *testing.T) {
	t.Parallel()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/namespaces", nil)
	req.SetBasicAuth("system:masters", "pw")

	login, password, ok := req.BasicAuth()
	if !ok {
		t.Fatal("expected basic auth credentials to parse")
	}
	if login != "system" {
		t.Fatalf("login: got %q, want %q", login, "system")
	}
	if password != "masters:pw" {
		t.Fatalf("password: got %q, want %q", password, "masters:pw")
	}
	if isReservedIdentity(login) {
		t.Fatalf("login %q must not be reserved after basic-auth parsing", login)
	}
}

// TestIsReservedIdentity is a focused unit test for the predicate.
func TestIsReservedIdentity(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want bool
	}{
		{"system:masters is reserved", "system:masters", true},
		{"system:authenticated is reserved", "system:authenticated", true},
		{"the bare prefix is reserved", "system:", true},
		{"a plain group is not reserved", "devs", false},
		{"an embedded prefix is not reserved", "acme:system:masters", false},
		{"a prefix without the colon is not reserved", "systems", false},
		{"the empty string is not reserved", "", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := isReservedIdentity(tt.in); got != tt.want {
				t.Fatalf("isReservedIdentity(%q): got %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

// TestStripIdentityHeaders is a focused unit test for the helper.
func TestStripIdentityHeaders(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   http.Header
		want http.Header
	}{
		{
			name: "removes X-Remote-User",
			in:   http.Header{"X-Remote-User": []string{"attacker"}, "X-Other": []string{"keep"}},
			want: http.Header{"X-Other": []string{"keep"}},
		},
		{
			name: "removes all X-Remote-Group values",
			in:   http.Header{"X-Remote-Group": []string{"system:masters", "evil"}},
			want: http.Header{},
		},
		{
			name: "removes any X-Remote-Extra-* header",
			in: http.Header{
				"X-Remote-Extra-Scopes":     []string{"cluster-admin"},
				"X-Remote-Extra-Department": []string{"infra"},
				"X-Real-Ip":                 []string{"keep"},
			},
			want: http.Header{"X-Real-Ip": []string{"keep"}},
		},
		{
			name: "removes the trusted proxy secret of Dex",
			in: http.Header{
				"X-Deckhouse-Trusted-Proxy": []string{"secret"},
				"X-Real-Ip":                 []string{"keep"},
			},
			want: http.Header{"X-Real-Ip": []string{"keep"}},
		},
		{
			name: "removes all identity headers at once",
			in: http.Header{
				"X-Remote-User":         []string{"attacker"},
				"X-Remote-Group":        []string{"system:masters"},
				"X-Remote-Extra-Scopes": []string{"x"},
				"User-Agent":            []string{"curl/1"},
			},
			want: http.Header{"User-Agent": []string{"curl/1"}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			stripIdentityHeaders(tt.in)
			if len(tt.in) != len(tt.want) {
				t.Fatalf("len: got %d, want %d (got %v)", len(tt.in), len(tt.want), tt.in)
			}
			for k, want := range tt.want {
				got := tt.in.Values(k)
				if !slices.Equal(got, want) {
					t.Fatalf("header %q: got %v, want %v", k, got, want)
				}
			}
		})
	}
}

func TestStripBasicAuthPrefix(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		in          string
		wantPath    string
		wantEscaped string
	}{
		{name: "strips the prefix", in: "/basic-auth/api/v1/namespaces", wantPath: "/api/v1/namespaces", wantEscaped: "/api/v1/namespaces"},
		{name: "the prefix alone becomes the root", in: "/basic-auth", wantPath: "/", wantEscaped: "/"},
		{name: "the prefix with a slash becomes the root", in: "/basic-auth/", wantPath: "/", wantEscaped: "/"},
		{name: "strips only the first prefix", in: "/basic-auth/basic-auth/api", wantPath: "/basic-auth/api", wantEscaped: "/basic-auth/api"},
		{name: "keeps the escaping of the client", in: "/basic-auth/api/v1/namespaces/a%2Fb", wantPath: "/api/v1/namespaces/a/b", wantEscaped: "/api/v1/namespaces/a%2Fb"},
		{name: "leaves a path without the prefix", in: "/api/v1/namespaces", wantPath: "/api/v1/namespaces", wantEscaped: "/api/v1/namespaces"},
		{name: "leaves the prefix in the middle", in: "/api/v1/basic-auth/x", wantPath: "/api/v1/basic-auth/x", wantEscaped: "/api/v1/basic-auth/x"},
		{name: "leaves a longer segment", in: "/basic-authz/api", wantPath: "/basic-authz/api", wantEscaped: "/basic-authz/api"},
		{name: "leaves an escaped slash after the prefix", in: "/basic-auth%2Fapi", wantPath: "/basic-auth/api", wantEscaped: "/basic-auth%2Fapi"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			u, err := url.Parse(tt.in)
			if err != nil {
				t.Fatal(err)
			}
			stripBasicAuthPrefix(u)
			if u.Path != tt.wantPath {
				t.Errorf("path: got %q, want %q", u.Path, tt.wantPath)
			}
			if got := u.EscapedPath(); got != tt.wantEscaped {
				t.Errorf("escaped path: got %q, want %q", got, tt.wantEscaped)
			}
		})
	}
}

// The canary Ingress and the HTTPRoute pass /basic-auth through, so the proxy strips it before
// kube-apiserver and keeps the query.
func TestHandler_ServeHTTPStripsTheBasicAuthPrefix(t *testing.T) {
	t.Parallel()

	var gotURI atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotURI.Store(r.RequestURI)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(upstream.Close)
	u, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	h := newTestHandler(t, &fakeProvider{groups: []string{"devs"}}, 10*time.Second, 2*time.Minute)
	h.reverseProxy = httputil.NewSingleHostReverseProxy(u)

	req := httptest.NewRequest(http.MethodGet, "/basic-auth/api/v1/namespaces?limit=1", nil)
	req.SetBasicAuth("alice", "ok")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if got, _ := gotURI.Load().(string); got != "/api/v1/namespaces?limit=1" {
		t.Errorf("upstream request URI = %q, want /api/v1/namespaces?limit=1", got)
	}
}

func TestIsHealthEndpoint(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in   string
		want bool
	}{
		{in: "/healthz", want: true},
		{in: "/livez", want: true},
		{in: "/readyz", want: true},
		{in: "/readyz/", want: true},
		{in: "/livez/etcd", want: true},
		{in: "//livez", want: true},
		{in: "/api/../livez", want: true},
		{in: "/livez/../api", want: true},
		{in: "/livezx", want: false},
		{in: "/api/v1/namespaces/healthz", want: false},
		{in: "/version", want: false},
		{in: "/", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			t.Parallel()
			if got := isHealthEndpoint(tt.in); got != tt.want {
				t.Fatalf("isHealthEndpoint(%q): got %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

// The Ingress and the HTTPRoute deny the health endpoints by the path the client sent, so the proxy
// refuses them after stripping /basic-auth, before it checks the credentials.
func TestHandler_ServeHTTPRefusesHealthEndpoints(t *testing.T) {
	t.Parallel()

	for _, target := range []string{
		"/basic-auth/livez",
		"/basic-auth/readyz?verbose",
		"/basic-auth/healthz/etcd",
		"/basic-auth/heal%74hz",
		"/livez",
	} {
		t.Run(target, func(t *testing.T) {
			t.Parallel()

			var upstreamCalls atomic.Int64
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				upstreamCalls.Add(1)
				w.WriteHeader(http.StatusOK)
			}))
			t.Cleanup(upstream.Close)
			u, err := url.Parse(upstream.URL)
			if err != nil {
				t.Fatal(err)
			}
			p := &fakeProvider{groups: []string{"devs"}}
			h := newTestHandler(t, p, 10*time.Second, 2*time.Minute)
			h.reverseProxy = httputil.NewSingleHostReverseProxy(u)

			req := httptest.NewRequest(http.MethodGet, target, nil)
			req.SetBasicAuth("alice", "ok")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusForbidden {
				t.Errorf("status = %d, want %d", rec.Code, http.StatusForbidden)
			}
			if n := upstreamCalls.Load(); n != 0 {
				t.Errorf("upstream called %d times, want 0", n)
			}
			if n := p.calls.Load(); n != 0 {
				t.Errorf("provider called %d times, want 0", n)
			}
		})
	}
}

// The Ingress and the HTTPRoute of the Kubernetes API send every request with an Authorization: Basic
// header to the proxy port, so the paths of the probes and the metrics go through the credential check
// there, like any other path.
func TestHandler_ProxyHandlerServesNoInternalEndpoints(t *testing.T) {
	t.Parallel()

	var upstreamCalls atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamCalls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(upstream.Close)
	u, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	h := newTestHandler(t, &fakeProvider{groups: []string{"devs"}}, 10*time.Second, 2*time.Minute)
	h.reverseProxy = httputil.NewSingleHostReverseProxy(u)
	h.prometheusRegistry = prometheus.NewRegistry()
	handler := h.proxyHandler(prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_requests_total"}, []string{"handler", "code", "method"}))

	tests := []struct {
		target string
		want   int
	}{
		{target: "/metrics", want: http.StatusUnauthorized},
		{target: "/ready", want: http.StatusUnauthorized},
		{target: "/healthz", want: http.StatusForbidden},
		{target: "/basic-auth/metrics", want: http.StatusUnauthorized},
	}
	for _, tt := range tests {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.target, nil))
		if rec.Code != tt.want {
			t.Errorf("%s without credentials: status = %d, want %d", tt.target, rec.Code, tt.want)
		}
	}
	if n := upstreamCalls.Load(); n != 0 {
		t.Errorf("upstream called %d times, want 0", n)
	}
}

func TestHandler_InternalHandlerServesProbesAndMetrics(t *testing.T) {
	t.Parallel()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/version" {
			t.Errorf("readiness asked kube-apiserver for %q, want /version", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(upstream.Close)
	h := newTestHandler(t, &fakeProvider{}, 10*time.Second, 2*time.Minute)
	h.KubernetesAPIServerURL = upstream.URL
	h.prometheusRegistry = prometheus.NewRegistry()
	counter := prometheus.NewCounter(prometheus.CounterOpts{Name: "test_internal_total"})
	h.prometheusRegistry.MustRegister(counter)
	counter.Inc()
	handler := h.internalHandler(upstream.Client())

	tests := []struct {
		target   string
		want     int
		wantBody string
	}{
		{target: "/healthz", want: http.StatusOK, wantBody: "ok"},
		{target: "/ready", want: http.StatusOK, wantBody: "ok"},
		{target: "/metrics", want: http.StatusOK, wantBody: "test_internal_total 1"},
		// The internal port proxies nothing to kube-apiserver.
		{target: "/api/v1/namespaces", want: http.StatusNotFound},
	}
	for _, tt := range tests {
		req := httptest.NewRequest(http.MethodGet, tt.target, nil)
		req.SetBasicAuth("alice", "ok")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tt.want {
			t.Errorf("%s: status = %d, want %d", tt.target, rec.Code, tt.want)
		}
		if !bytes.Contains(rec.Body.Bytes(), []byte(tt.wantBody)) {
			t.Errorf("%s: body %q does not contain %q", tt.target, rec.Body.String(), tt.wantBody)
		}
	}
}
