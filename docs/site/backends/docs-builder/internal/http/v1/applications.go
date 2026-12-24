// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package v1

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/deckhouse/deckhouse/pkg/log"

	"github.com/flant/docs-builder/internal/docs"
	"github.com/flant/docs-builder/internal/ondemand/cache"
	"github.com/flant/docs-builder/internal/registry"
)

func (h *DocsBuilderHandler) registerApplications() {
	if h.onDemand.Applications != nil {
		h.mux.HandleFunc("GET /{lang}/apps/{app}/{version}", h.handleApplication)
		h.mux.HandleFunc("GET /{lang}/apps/{app}/{version}/{image...}", h.handleApplication)
	}
}

// handleApplication returns a standalone page for the Console iframe.
func (h *DocsBuilderHandler) handleApplication(w http.ResponseWriter, r *http.Request) {
	lang, name, version := r.PathValue("lang"), r.PathValue("app"), r.PathValue("version")
	if !slices.Contains(docs.Languages, lang) || len(name) > 63 || docs.ValidateModuleVersion(name, version) != nil {
		http.NotFound(w, r)
		return
	}
	image := r.PathValue("image")
	if image != "" && (!fs.ValidPath(image) || docs.ApplicationImageType(image) == "") {
		http.NotFound(w, r)
		return
	}
	// Leave time for a response before the nginx proxy read timeout.
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	filename := lang + ".html"
	if image != "" {
		filename = "images/" + image
	}
	data, err := h.onDemand.Applications.ReadFile(ctx, name, version, filename)
	if image == "" && lang != "en" && errors.Is(err, fs.ErrNotExist) {
		data, err = h.onDemand.Applications.ReadFile(ctx, name, version, "en.html")
	}
	switch {
	case errors.Is(err, cache.ErrBusy):
		w.Header().Set("Retry-After", strconv.Itoa(busyRetryIn))
		http.Error(w, "Render queue full", http.StatusServiceUnavailable)
		return
	case errors.Is(err, registry.ErrAmbiguousApplication):
		http.Error(w, "Ambiguous application repository", http.StatusConflict)
		return
	case errors.Is(err, registry.ErrNoSource), errors.Is(err, registry.ErrNotFound), errors.Is(err, docs.ErrNoPages), errors.Is(err, fs.ErrNotExist):
		http.NotFound(w, r)
		return
	case err != nil:
		h.logger.Error("render application documentation", slog.String("package", name), slog.String("version", version), log.Err(err))
		http.Error(w, "Application documentation unavailable", http.StatusBadGateway)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	if image != "" {
		w.Header().Set("Content-Type", docs.ApplicationImageType(image))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		_, _ = w.Write(data)
		return
	}
	// The iframe preference belongs to this response, not the cached page.
	percent, err := strconv.ParseUint(r.URL.Query().Get("tocMaxPercent"), 10, 8)
	if err != nil || percent < 1 || percent > 100 {
		percent = 35
	}
	body := `<body data-toc-max-percent="` + strconv.FormatUint(percent, 10) + `">`
	data = bytes.Replace(data, []byte("<body>"), []byte(body), 1)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; font-src 'self'; img-src 'self'; sandbox allow-same-origin")
	_, _ = w.Write(data)
}
