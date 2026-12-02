/*
Copyright 2021 Flant JSC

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
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ReneKroon/ttlcache"
	"github.com/coreos/pkg/capnslog"
	"github.com/felixge/httpsnoop"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"

	"basic-auth-proxy/pkg/proxy/provider"
	"basic-auth-proxy/pkg/revocation"
)

const (
	certFilename = "client.crt"
	keyFilename  = "client.key"

	caFilepath = "/var/run/secrets/kubernetes.io/serviceaccount/ca.crt"

	defaultFlushInterval = 50 * time.Second

	// extraHeaderPrefix is the prefix kube-apiserver maps to user.Info.Extra
	// (see --requestheader-extra-headers-prefix); must be stripped on ingress.
	extraHeaderPrefix = "X-Remote-Extra-"

	// reservedIdentityPrefix marks the identity namespace kube-apiserver keeps
	// for itself, mirroring the userValidationRules the OIDC path enforces via
	// AuthenticationConfiguration.
	reservedIdentityPrefix = "system:"

	// basicAuthPathPrefix is the path the Ingress of the Kubernetes API published the proxy under
	// before ingress-nginx 1.3 (see 040-control-plane-manager kubernetes-api/basic-auth-proxy.yaml).
	// That Ingress rewrote it away, while the canary Ingress of ingress-nginx 1.3+ and the HTTPRoute
	// pass the path as the client sent it, and kube-apiserver knows no such path.
	basicAuthPathPrefix = "/basic-auth"
)

// healthEndpoints are the paths of kube-apiserver that the Ingress and the HTTPRoute of the Kubernetes
// API deny on the public host (see 040-control-plane-manager kubernetes-api). Their rules match the
// path the client sent, so /basic-auth/livez gets past them, and the proxy refuses these paths itself.
var healthEndpoints = []string{"/healthz", "/livez", "/readyz"}

var _ http.Handler = &Handler{}

type Handler struct {
	ListenAddress string
	// InternalListenAddress serves the probes and the metrics, apart from the requests to kube-apiserver.
	InternalListenAddress  string
	KubernetesAPIServerURL string
	CertPath               string

	CrowdBaseURL             string
	CrowdApplicationLogin    string
	CrowdApplicationPassword string
	CrowdGroups              []string

	OIDCBaseURL              string
	OIDCClientID             string
	OIDCClientSecret         string
	OIDCScopes               []string
	OIDCBasicAuthUnsupported bool
	OIDCGetUserInfo          bool

	LDAPBaseURL string
	LDAPDexURL  string
	LDAPCAFile  string
	// LDAPTrustedProxySecret is the secret Dex trusts the client address on. It comes from the
	// environment, not from a flag, and is never logged.
	LDAPTrustedProxySecret   string
	LDAPClientID             string
	LDAPClientSecret         string
	LDAPScopes               []string
	LDAPBasicAuthUnsupported bool
	LDAPGetUserInfo          bool

	AuthCacheTTL   time.Duration
	GroupsCacheTTL time.Duration

	cache        *ttlcache.Cache
	reverseProxy *httputil.ReverseProxy

	logger *capnslog.PackageLogger

	provider provider.Provider

	prometheusRegistry *prometheus.Registry

	// cacheKeyHMACKey is a per-process random key for HMAC-SHA256 over
	// (login, password) so the raw password never lands in the cache map.
	cacheKeyHMACKey []byte

	// cacheMu orders the writes to cache with the subject index, so that a revocation finds every
	// entry stored before it and no entry it revokes is stored after it.
	cacheMu  sync.Mutex
	subjects *subjectIndex
	// revocations tells the generations revoked so far; nil while revocations are not followed.
	revocations generationSource
}

// generationSource tells the highest generation revoked for a subject.
type generationSource interface {
	Generation(subject string) uint64
}

func New() *Handler {
	c := ttlcache.NewCache()
	c.SkipTtlExtensionOnHit(true)

	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		panic(fmt.Errorf("init cache HMAC key: %w", err))
	}

	h := &Handler{
		cache:           c,
		CrowdGroups:     []string{},
		OIDCScopes:      []string{},
		LDAPScopes:      []string{},
		logger:          capnslog.NewPackageLogger("basic-auth-proxy", "proxy"),
		cacheKeyHMACKey: key,
		subjects:        newSubjectIndex(),
	}
	c.SetExpirationCallback(h.forget)

	return h
}

// Run wires the proxy together and serves until the listener fails.
// Setup errors are returned so main can exit with a non-zero code.
func (h *Handler) Run(ctx context.Context) error {
	h.logger.Printf("-- Listening on: %s", h.ListenAddress)
	h.logger.Printf("-- Probes and metrics on: %s", h.InternalListenAddress)
	h.logger.Printf("-- Kubernetes API URL: %s", h.KubernetesAPIServerURL)
	h.logger.Printf("-- Auth Cache TTL: %v", h.AuthCacheTTL)
	h.logger.Printf("-- Groups Cache TTL: %v", h.GroupsCacheTTL)

	if err := h.initProvider(ctx); err != nil {
		return err
	}
	if h.LDAPBaseURL != "" {
		if err := h.followRevocations(ctx); err != nil {
			return err
		}
	}

	u, err := url.Parse(h.KubernetesAPIServerURL)
	if err != nil {
		return fmt.Errorf("parse api-server-url %q: %w", h.KubernetesAPIServerURL, err)
	}

	transport, err := h.buildHTTPTransport(h.CertPath)
	if err != nil {
		return err
	}

	h.reverseProxy = httputil.NewSingleHostReverseProxy(u)
	h.reverseProxy.Transport = transport
	h.reverseProxy.FlushInterval = defaultFlushInterval

	h.prometheusRegistry = prometheus.NewRegistry()
	requestCounter := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "http_requests_total",
		Help: "Count of all HTTP requests.",
	}, []string{"handler", "code", "method"})

	if err := h.prometheusRegistry.Register(requestCounter); err != nil {
		return fmt.Errorf("register prometheus metrics: %w", err)
	}
	if err := h.prometheusRegistry.Register(collectors.NewProcessCollector(collectors.ProcessCollectorOpts{})); err != nil {
		return fmt.Errorf("register process metrics: %w", err)
	}

	caCert, err := os.ReadFile(caFilepath)
	if err != nil {
		return fmt.Errorf("read api-server CA %q: %w", caFilepath, err)
	}

	caCertPool := x509.NewCertPool()
	if !caCertPool.AppendCertsFromPEM(caCert) {
		return fmt.Errorf("parse api-server CA %q", caFilepath)
	}

	readyClient := &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				MinVersion: tls.VersionTLS12,
				RootCAs:    caCertPool,
			},
		},
	}

	return h.serve(ctx,
		newServer(h.ListenAddress, h.proxyHandler(requestCounter)),
		newServer(h.InternalListenAddress, h.internalHandler(readyClient)),
	)
}

// proxyHandler serves the port the Ingress and the HTTPRoute of the Kubernetes API send requests to.
// Every path on it goes through the credential check to kube-apiserver.
func (h *Handler) proxyHandler(requestCounter *prometheus.CounterVec) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		m := httpsnoop.CaptureMetrics(h, w, r)
		requestCounter.With(prometheus.Labels{
			"handler": "/",
			"code":    strconv.Itoa(m.Code),
			"method":  r.Method,
		}).Inc()
	})
	return mux
}

// internalHandler serves the probes and the metrics of the proxy on a port of their own. On the proxy
// port, the Ingress and the HTTPRoute of the Kubernetes API brought them to anyone who sent an
// Authorization: Basic header, with no credential check.
func (h *Handler) internalHandler(readyClient *http.Client) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.HandlerFor(h.prometheusRegistry, promhttp.HandlerOpts{}))
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("/ready", func(w http.ResponseWriter, r *http.Request) {
		req, reqErr := http.NewRequestWithContext(r.Context(), http.MethodGet, h.KubernetesAPIServerURL+"/version", nil)
		if reqErr != nil {
			h.logger.Error(reqErr)
			http.Error(w, "Error", http.StatusInternalServerError)
			return
		}
		resp, getErr := readyClient.Do(req)
		if getErr != nil {
			h.logger.Error(getErr)
			http.Error(w, "Error", http.StatusInternalServerError)
			return
		}
		_ = resp.Body.Close()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	return mux
}

func newServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		// Requests do not inherit the signal context: SIGTERM would cancel the requests in flight,
		// including streams such as `kubectl logs -f`, before Shutdown could let them finish.
		BaseContext: func(net.Listener) context.Context { return context.Background() },
	}
}

// serve runs the servers until one of them fails or ctx ends, and then stops all of them.
func (h *Handler) serve(ctx context.Context, servers ...*http.Server) error {
	serverErrCh := make(chan error, len(servers))
	for _, server := range servers {
		go func() {
			if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				serverErrCh <- fmt.Errorf("serve %s: %w", server.Addr, err)
			}
		}()
	}

	select {
	case err := <-serverErrCh:
		for _, server := range servers {
			_ = server.Close()
		}
		return err
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	errs := make([]error, len(servers))
	var wg sync.WaitGroup
	for i, server := range servers {
		wg.Go(func() { errs[i] = h.shutdown(shutdownCtx, server) })
	}
	wg.Wait()
	return errors.Join(errs...)
}

func (h *Handler) shutdown(ctx context.Context, server *http.Server) error {
	err := server.Shutdown(ctx)
	if errors.Is(err, context.DeadlineExceeded) {
		// Long-lived streams such as `kubectl logs -f` or a watch outlive any deadline, and
		// upgraded connections (exec, port-forward, attach) are hijacked and not tracked by
		// Shutdown at all. Cutting them off on exit is the expected end of a rollout, not a failure.
		h.logger.Warningf("shutdown deadline exceeded on %s, closing the remaining connections", server.Addr)
		_ = server.Close()
		return nil
	}
	if err != nil {
		return fmt.Errorf("shutdown %s: %w", server.Addr, err)
	}
	return nil
}

func (h *Handler) initProvider(ctx context.Context) error {
	enabledProviders := 0
	if h.CrowdBaseURL != "" {
		enabledProviders++
	}
	if h.OIDCBaseURL != "" {
		enabledProviders++
	}
	if h.LDAPBaseURL != "" {
		enabledProviders++
	}
	if enabledProviders > 1 {
		return fmt.Errorf("only one auth provider can be configured, got %d", enabledProviders)
	}

	switch {
	case h.CrowdBaseURL != "":
		p, err := provider.NewCrowd(provider.CrowdConfig{
			APIURL:        h.CrowdBaseURL,
			Login:         h.CrowdApplicationLogin,
			Password:      h.CrowdApplicationPassword,
			AllowedGroups: h.CrowdGroups,
		})
		if err != nil {
			return fmt.Errorf("init Crowd provider: %w", err)
		}
		h.provider = p
		h.logger.Printf("-- Crowd URL: %s", h.CrowdBaseURL)

	case h.OIDCBaseURL != "":
		p, err := provider.NewOIDC(ctx, provider.OIDCConfig{
			URL:                  h.OIDCBaseURL,
			ClientID:             h.OIDCClientID,
			ClientSecret:         h.OIDCClientSecret,
			Scopes:               h.OIDCScopes,
			GetUserInfo:          h.OIDCGetUserInfo,
			BasicAuthUnsupported: h.OIDCBasicAuthUnsupported,
		})
		if err != nil {
			return fmt.Errorf("init OIDC provider: %w", err)
		}
		h.provider = p
		h.logger.Printf("-- OIDC URL: %s", h.OIDCBaseURL)

	case h.LDAPBaseURL != "":
		p, err := provider.NewLDAP(ctx, provider.LDAPConfig{
			URL:                  h.LDAPBaseURL,
			DexURL:               h.LDAPDexURL,
			CAFile:               h.LDAPCAFile,
			TrustedProxySecret:   h.LDAPTrustedProxySecret,
			ClientID:             h.LDAPClientID,
			ClientSecret:         h.LDAPClientSecret,
			Scopes:               h.LDAPScopes,
			GetUserInfo:          h.LDAPGetUserInfo,
			BasicAuthUnsupported: h.LDAPBasicAuthUnsupported,
		})
		if err != nil {
			return fmt.Errorf("init LDAP provider: %w", err)
		}
		h.provider = p
		h.logger.Printf("-- LDAP OIDC URL: %s, trusted proxy secret set: %t", h.LDAPBaseURL, h.LDAPTrustedProxySecret != "")
		if h.LDAPDexURL != "" {
			h.logger.Printf("-- LDAP requests sent to: %s", h.LDAPDexURL)
		}

	default:
		return fmt.Errorf("no auth provider configured")
	}
	return nil
}

// followRevocations evicts the cached checks of the users whose credentials user-authn revokes. Only
// LDAP goes through Dex: Crowd and OIDC check passwords with the provider itself, and a revocation
// does not apply to them.
func (h *Handler) followRevocations(ctx context.Context) error {
	config, err := rest.InClusterConfig()
	if err != nil {
		return fmt.Errorf("revocations: in-cluster config: %w", err)
	}
	client, err := dynamic.NewForConfig(config)
	if err != nil {
		return fmt.Errorf("revocations: dynamic client: %w", err)
	}
	watcher, err := revocation.New(client, h.revoke)
	if err != nil {
		return fmt.Errorf("revocations: %w", err)
	}

	h.revocations = watcher
	go watcher.Run(ctx)
	h.logger.Printf("-- Following revocations in %s", revocation.Namespace)
	return nil
}

func (h *Handler) buildHTTPTransport(certPath string) (*http.Transport, error) {
	cert, err := tls.LoadX509KeyPair(
		filepath.Join(certPath, certFilename),
		filepath.Join(certPath, keyFilename),
	)
	if err != nil {
		return nil, fmt.Errorf("loading client certificates from %q: %w", certPath, err)
	}

	caCerts := x509.NewCertPool()
	caCert, err := os.ReadFile(caFilepath)
	if err != nil {
		return nil, fmt.Errorf("read api-server CA %q: %w", caFilepath, err)
	}
	if !caCerts.AppendCertsFromPEM(caCert) {
		return nil, fmt.Errorf("parse api-server CA %q", caFilepath)
	}

	return &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		TLSClientConfig: &tls.Config{
			MinVersion:   tls.VersionTLS12,
			Certificates: []tls.Certificate{cert},
			RootCAs:      caCerts,
		},
	}, nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.logger.Info("receive a new request from ", r.RemoteAddr)

	// The path is checked before the credentials: a refused path costs no call to the provider and
	// does not tell whether the password is valid.
	stripBasicAuthPrefix(r.URL)
	if isHealthEndpoint(r.URL.Path) {
		h.logger.Errorf("403 Forbidden, the health endpoint %q of kube-apiserver is not published", r.URL.Path)
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	basicLogin, basicPassword, ok := r.BasicAuth()
	if !ok {
		h.logger.Error("401 Unauthorized, no basic auth credentials have been sent")
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	ctx := provider.WithClientAddress(r.Context(), clientAddress(r))
	groups, err := h.validateCredentials(ctx, basicLogin, basicPassword)
	if err != nil {
		h.logger.Errorf("403 Forbidden, authentication problem: %s", err.Error())
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if h.CrowdBaseURL != "" && len(groups) == 0 {
		h.logger.Errorf("403 Forbidden, Crowd authentication problem: User %s has no allowed groups", basicLogin)
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	h.modifyRequest(w, r, basicLogin, groups)
}

// cacheEntry distinguishes a negative result (err != nil, AuthCacheTTL)
// from a successful auth with empty groups (err == nil, GroupsCacheTTL).
// Collapsing both into a bare nil caused the auth-bypass on cache hit.
type cacheEntry struct {
	groups []string
	err    error

	// subject and generation name the Dex token behind a successful LDAP check, so that a
	// revocation finds the entry; they are empty for the other providers. seq tells the entry from
	// a later one under the same key.
	subject    string
	generation uint64
	seq        uint64
}

// cacheKey returns HMAC-SHA256 over length-prefixed (login, password).
// Length-prefixing avoids collisions like ("ab","cd") vs ("a","bcd").
func (h *Handler) cacheKey(login, password string) string {
	mac := hmac.New(sha256.New, h.cacheKeyHMACKey)
	var lenBuf [8]byte
	binary.BigEndian.PutUint64(lenBuf[:], uint64(len(login)))
	_, _ = mac.Write(lenBuf[:])
	_, _ = mac.Write([]byte(login))
	binary.BigEndian.PutUint64(lenBuf[:], uint64(len(password)))
	_, _ = mac.Write(lenBuf[:])
	_, _ = mac.Write([]byte(password))
	return string(mac.Sum(nil))
}

func (h *Handler) validateCredentials(ctx context.Context, login, password string) ([]string, error) {
	key := h.cacheKey(login, password)

	if value, exists := h.cache.Get(key); exists {
		entry, ok := value.(cacheEntry)
		if !ok {
			h.logger.Errorf("unexpected cache entry type %T, ignoring", value)
		} else {
			return entry.groups, entry.err
		}
	}

	identity, err := h.provider.ValidateCredentials(ctx, login, password)
	if err != nil {
		h.logger.Errorf("error during validating user credentials: %+v", err)
		h.store(key, cacheEntry{err: err}, h.AuthCacheTTL)
		return nil, err
	}

	h.store(key, cacheEntry{
		groups:     identity.Groups,
		subject:    identity.Subject,
		generation: identity.Generation,
	}, h.GroupsCacheTTL)
	h.logger.Printf("received groups for %s: %s", login, identity.Groups)
	for _, group := range identity.Groups {
		if isReservedIdentity(group) {
			h.logger.Warningf("group %q of user %s will not be forwarded: the %q prefix is reserved by kube-apiserver", group, login, reservedIdentityPrefix)
		}
	}
	return identity.Groups, nil
}

// store caches the result of a credential check under key. A check whose token is already revoked is
// not cached: Dex issued the token while the revocation was being written, and the next request has to
// ask Dex again.
func (h *Handler) store(key string, entry cacheEntry, ttl time.Duration) {
	h.cacheMu.Lock()
	defer h.cacheMu.Unlock()

	h.subjects.remove(key)
	if entry.subject != "" {
		if h.revocations != nil && entry.generation < h.revocations.Generation(entry.subject) {
			h.cache.Remove(key)
			return
		}
		entry.seq = h.subjects.add(key, entry.subject, entry.generation)
	}
	h.cache.SetWithTTL(key, entry, ttl)
}

// forget drops an expired entry from the subject index.
func (h *Handler) forget(key string, value interface{}) {
	entry, ok := value.(cacheEntry)
	if !ok || entry.seq == 0 {
		return
	}

	h.cacheMu.Lock()
	defer h.cacheMu.Unlock()
	h.subjects.forget(key, entry.seq)
}

// revoke evicts the cached checks of subject whose tokens Dex issued below generation. The next request
// of the user goes to Dex: it is refused after Lock or ResetPassword and admitted again after Logout,
// since a password is a new sign-in.
func (h *Handler) revoke(subject string, generation uint64) {
	h.cacheMu.Lock()
	keys := h.subjects.revoked(subject, generation)
	for _, key := range keys {
		h.cache.Remove(key)
	}
	h.cacheMu.Unlock()

	if len(keys) > 0 {
		h.logger.Infof("evicted %d cached credentials revoked at generation %d", len(keys), generation)
	}
}

// clientAddress is the address of the end client of r, for the rate limit of Dex. The proxy is
// reached through the Ingress or the HTTPRoute of the Kubernetes API (control-plane-manager), and
// the last hop of X-Forwarded-For is the address the closest proxy saw: ingress-nginx always sets it,
// the ALB Envoy appends its peer, or passes the header of a balancer it trusts (originalIPDetection).
// The client can write only the hops before it. X-Real-IP is not read: the gateway passes the one
// the client sent, and drops X-Forwarded-For of a peer it does not trust. Without the header it is
// the peer of the connection, the proxy in front.
func clientAddress(r *http.Request) string {
	if values := r.Header.Values("X-Forwarded-For"); len(values) > 0 {
		hops := strings.Split(values[len(values)-1], ",")
		if ip, err := netip.ParseAddr(strings.TrimSpace(hops[len(hops)-1])); err == nil {
			return ip.String()
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return ""
	}
	return host
}

// stripIdentityHeaders drops client-supplied X-Remote-* identity headers.
// kube-apiserver trusts them on our mTLS channel, so leaving them through
// would let any client become cluster-admin via `X-Remote-Group: system:masters`.
// The trusted proxy secret of Dex goes too, should a proxy in front add it: it is
// meant for Dex only and must not reach kube-apiserver or the request log.
func stripIdentityHeaders(h http.Header) {
	h.Del("Authorization")
	h.Del("X-Remote-User")
	h.Del("X-Remote-Group")
	h.Del(provider.TrustedProxyHeader)
	for k := range h {
		if strings.HasPrefix(k, extraHeaderPrefix) {
			h.Del(k)
		}
	}
}

// stripBasicAuthPrefix removes the first /basic-auth segment from the path of u, so that
// /basic-auth/api/v1 reaches kube-apiserver as /api/v1 and /basic-auth as /. Only the first one goes:
// /basic-auth/basic-auth/api becomes /basic-auth/api. The segment is matched in the escaped path, so
// /basic-authz and /basic-auth%2Fapi stay as they are.
func stripBasicAuthPrefix(u *url.URL) {
	escaped := u.EscapedPath()
	rest, ok := strings.CutPrefix(escaped, basicAuthPathPrefix)
	if !ok || (rest != "" && rest[0] != '/') {
		return
	}
	if rest == "" {
		rest = "/"
	}
	unescaped, err := url.PathUnescape(rest)
	if err != nil {
		return
	}

	u.Path = unescaped
	// RawPath is kept only when the client escaped the path in a way of its own, such as %2F in a name.
	if u.RawPath != "" {
		u.RawPath = rest
	}
}

// isHealthEndpoint reports whether p, a decoded path, is one of healthEndpoints or lies below it, like
// the prefix rules of the Ingress and the HTTPRoute: /livez/etcd is one, /livezx is not. Both p and its
// cleaned form are checked, so //livez and /api/../livez are caught as well.
func isHealthEndpoint(p string) bool {
	for _, candidate := range []string{p, path.Clean(p)} {
		for _, endpoint := range healthEndpoints {
			if candidate == endpoint || strings.HasPrefix(candidate, endpoint+"/") {
				return true
			}
		}
	}
	return false
}

// isReservedIdentity reports whether name lies in the identity namespace
// kube-apiserver reserves for itself. An external directory holds no authority
// over that namespace: system:masters is bound to cluster-admin by a default
// ClusterRoleBinding, and the rest of the prefix carries kube-apiserver's own
// synthetic groups such as system:authenticated.
func isReservedIdentity(name string) bool {
	return strings.HasPrefix(name, reservedIdentityPrefix)
}

// filterReservedGroups drops directory groups that claim a reserved name. It is
// silent by design: it runs on every proxied request, while validateCredentials
// reports the same groups once per cache fill.
func filterReservedGroups(groups []string) []string {
	filtered := make([]string, 0, len(groups))
	for _, group := range groups {
		if isReservedIdentity(group) {
			continue
		}
		filtered = append(filtered, group)
	}
	return filtered
}

func (h *Handler) modifyRequest(w http.ResponseWriter, r *http.Request, login string, groups []string) {
	if isReservedIdentity(login) {
		h.logger.Errorf("403 Forbidden, user %s claims the reserved %q prefix", login, reservedIdentityPrefix)
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	stripIdentityHeaders(r.Header)
	r.Header.Set("X-Remote-User", login)
	for _, group := range filterReservedGroups(groups) {
		r.Header.Add("X-Remote-Group", group)
	}

	h.logger.Printf("%s [%s] %s --  %v", r.Method, r.Host, r.RequestURI, r.Header)
	h.reverseProxy.ServeHTTP(w, r)
}
