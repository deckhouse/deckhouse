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
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"k8s.io/client-go/tools/leaderelection"

	"github.com/deckhouse/deckhouse/pkg/log"
	metricsstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
)

// apiPrefix is where the versioned tree is mounted.
const apiPrefix = "/api/v1"

// Deps holds the dependencies for root handler.
type Deps struct {
	Provider Provider
	// CheckLeaderReadiness is required when Provider exposes a leader elector.
	CheckLeaderReadiness func(context.Context, string) error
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
	provider    Provider
	checkLeader func(context.Context, string) error
	logger      *log.Logger
}

// NewHandler mounts the versioned tree next to the routes every transport
// serves. Discovery is registered last so that it walks the complete tree.
func NewHandler(api http.Handler, deps Deps) http.Handler {
	h := &handler{provider: deps.Provider, checkLeader: deps.CheckLeaderReadiness, logger: deps.Logger}

	router := chi.NewRouter()
	router.Use(middleware.Recoverer)

	// Both the network API and debug socket expose runtime profiles.
	router.Mount("/debug", middleware.Profiler())
	router.Get("/debug", redirectToProfilerIndex("debug/pprof/"))
	router.Get("/debug/", redirectToProfilerIndex("pprof/"))
	router.Get("/debug/pprof", redirectToProfilerIndex("pprof/"))
	router.Head("/debug/pprof", redirectToProfilerIndex("pprof/"))

	// Probes stay unversioned so a manifest can point at them directly.
	router.Get("/healthz", alive)
	router.Get("/readyz", h.ready)

	router.Get("/endpoints", listRoutes(router))
	router.Get("/metrics", h.metrics)

	router.Mount(apiPrefix, api)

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
	if err := h.checkLeader(ctx, leader); err != nil {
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
