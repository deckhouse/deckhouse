// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Package root composes the root endpoint tree of an API server: the
// versioned API, the process probes, pprof and the route listing.
package root

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"k8s.io/client-go/tools/leaderelection"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/api"
	v1 "github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/api/handlers/root/v1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/envconfig"
	"github.com/deckhouse/deckhouse/pkg/log"
	metricsstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
)

// apiPrefix is where the versioned tree is mounted.
const apiPrefix = "/api/v1"

// Deps holds the dependencies for root handler.
type Deps struct {
	Provider Provider
	// Authorizer protects the public tree; when enabled, the leader's listener serves HTTPS.
	Authorizer *api.Authorizer
	// LeaderServerCAs holds the roots trusted by the standby's HTTPS probe.
	LeaderServerCAs *x509.CertPool
	// Logger is required when Provider exposes a leader elector.
	Logger *log.Logger
}

// Provider serves the root routes; GetElector is nil outside HA, GetMetrics nil when socket-only.
type Provider interface {
	GetMetrics() metricsstorage.Storage
	GetElector() *leaderelection.LeaderElector
	Ready() bool
}

type handler struct {
	provider     Provider
	leaderScheme string
	leaderClient *http.Client
	logger       *log.Logger
}

// NewPublicHandler serves the public tree, every route but the probes protected by deps.Authorizer.
func NewPublicHandler(apiDeps v1.Deps, deps Deps) http.Handler {
	return newHandler(v1.NewPublicHandler(apiDeps, deps.Authorizer), deps, deps.Authorizer)
}

// NewPrivateHandler serves the private tree unprotected: only the pod reaches its socket.
func NewPrivateHandler(apiDeps v1.Deps, deps Deps) http.Handler {
	return newHandler(v1.NewPrivateHandler(apiDeps), deps, nil)
}

// newHandler mounts the versioned tree next to the routes every transport
// serves. Discovery is registered last so that it walks the complete tree.
func newHandler(apiHandler http.Handler, deps Deps, authorizer *api.Authorizer) http.Handler {
	h := &handler{
		provider:     deps.Provider,
		leaderScheme: "http",
		leaderClient: http.DefaultClient,
		logger:       deps.Logger,
	}
	if deps.Authorizer.Enabled() {
		h.leaderScheme = "https"
		h.leaderClient = &http.Client{Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				MinVersion: tls.VersionTLS12,
				RootCAs:    deps.LeaderServerCAs,
				ServerName: envconfig.RBACProxyServerName,
			},
		}}
	}

	router := chi.NewRouter()
	router.Use(middleware.Recoverer)

	// Probes stay unversioned and unprotected: kubelet sends no token.
	router.Get("/healthz", alive)
	router.Get("/readyz", h.ready)

	router.Group(func(r chi.Router) {
		r.Use(authorizer.Require(api.AccessDebug))

		// Both the network API and debug socket expose runtime profiles.
		r.Mount("/debug", middleware.Profiler())
		r.Get("/debug", redirectToProfilerIndex("debug/pprof/"))
		r.Get("/debug/", redirectToProfilerIndex("pprof/"))
		r.Get("/debug/pprof", redirectToProfilerIndex("pprof/"))
		r.Head("/debug/pprof", redirectToProfilerIndex("pprof/"))

		r.Get("/endpoints", listRoutes(router))
	})

	router.With(authorizer.Require(api.AccessMetrics)).Get("/metrics", h.metrics)

	// The versioned tree protects its own subtrees.
	router.Mount(apiPrefix, apiHandler)

	return router
}

// Relative Location preserves the URL prefix of the reverse proxy.
func redirectToProfilerIndex(relativePath string) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		location := url.URL{Path: relativePath, RawQuery: req.URL.RawQuery}
		w.Header().Set("Location", location.String())
		w.WriteHeader(http.StatusMovedPermanently)
	}
}

// metrics serves the metrics storage; 404 without one (another server owns the metrics).
func (h *handler) metrics(w http.ResponseWriter, req *http.Request) {
	storage := h.provider.GetMetrics()
	if storage == nil {
		http.NotFound(w, req)
		return
	}

	storage.Handler().ServeHTTP(w, req)
}

// alive reports that the process is up and serving.
func alive(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("ok"))
}

// ready reports the readiness of the controller.
func (h *handler) ready(w http.ResponseWriter, req *http.Request) {
	elector := h.provider.GetElector()

	if elector == nil || elector.IsLeader() {
		h.reportStartupConvergeStatus(w)
		return
	}

	h.checkLeaderReadiness(req.Context(), w, elector)
}

// reportStartupConvergeStatus answers with this replica's startup converge state, as addon-operator did.
func (h *handler) reportStartupConvergeStatus(w http.ResponseWriter) {
	if !h.provider.Ready() {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("Startup converge in progress\n"))

		return
	}

	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("Startup converge done.\n"))
}

// checkLeaderReadiness queries the leader instance to determine overall readiness.
func (h *handler) checkLeaderReadiness(ctx context.Context, w http.ResponseWriter, elector *leaderelection.LeaderElector) {
	leader := elector.GetLeader()
	if leader == "" {
		http.Error(w, "HA mode is enabled but no leader is elected", http.StatusInternalServerError)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := h.probeLeader(ctx, leader); err != nil {
		// The cause goes to the log only: /readyz is served without authentication.
		h.logger.Debug(
			"leader readiness check failed",
			slog.String("leader", leader),
			log.Err(err),
		)
		http.Error(w, "HA mode is enabled but couldn't check the leader's readiness", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("HA mode is enabled and waiting for acquiring the lock.\n"))
}

// probeLeader asks the leader's /readyz on the controller port.
func (h *handler) probeLeader(ctx context.Context, leader string) error {
	target := url.URL{Scheme: h.leaderScheme, Host: net.JoinHostPort(leader, envconfig.ListenPort()), Path: "/readyz"}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return fmt.Errorf("build leader request: %w", err)
	}

	resp, err := h.leaderClient.Do(req)
	if err != nil {
		return fmt.Errorf("send leader request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("leader answered %d", resp.StatusCode)
	}

	return nil
}

// listRoutes lists every route of the given router as plain text.
// Paths use the controller root; clients add any reverse-proxy prefix.
// Profiler entry points and profiles are collapsed into a single line.
func listRoutes(router chi.Router) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		buf := bytes.NewBuffer(nil)

		walkFn := func(method string, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
			if route == "/debug" || strings.HasPrefix(route, "/debug/") {
				return nil
			}

			_, _ = fmt.Fprintf(buf, "%s %s\n", method, route)

			return nil
		}

		if err := chi.Walk(router, walkFn); err != nil {
			http.Error(w, fmt.Sprintf("walk routes: %v", err), http.StatusInternalServerError)
			return
		}

		buf.WriteString("GET /debug/pprof/*\n")

		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write(buf.Bytes())
	}
}
