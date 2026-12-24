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

package registrydocs

import (
	"archive/tar"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"

	"github.com/deckhouse/deckhouse/pkg/log"

	v1 "github.com/flant/docs-builder/internal/http/v1"
	"github.com/flant/docs-builder/internal/ondemand/cache"
	"github.com/flant/docs-builder/internal/registry"
)

func TestApplicationPages(t *testing.T) {
	reg := newTestRegistry(t)
	reg.push("one/echo:v1.0.0",
		entry{name: "docs/README.md", body: "# First\n\n<script>alert(1)</script>\n\n{{< alert level=\"info\" >}}Notice{{< /alert >}}\n\n```yaml\nkey: value\n```"},
		entry{name: "docs/README.ru.md", body: "# Первая\n\n## Setup\n\n### Example\n\n![UI](./images/ui.svg)"},
		entry{name: "docs/images/ui.svg", body: `<svg xmlns="http://www.w3.org/2000/svg"/>`},
		entry{name: "docs/internal/hidden.png", body: "internal"},
	)
	reg.push("two/echo:v2.0.0",
		entry{name: "docs/README.md", body: "# Second"},
		// Applications ignore the legacy module suffix and fall back to English.
		entry{name: "docs/README_RU.md", body: "# Вторая"},
	)
	reg.push("two/echo:v3.0.0", entry{name: "docs/README.md", typeflag: tar.TypeSymlink, linkname: "secret"}, entry{name: "secret", body: "ignored"})
	reg.push("two/echo:v4.0.0", entry{name: "docs/README.md", body: strings.Repeat("x", maxAppPage+1)})
	version := func(repo, tag, draft string) runtime.Object {
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "deckhouse.io/v1alpha1", "kind": "ApplicationPackageVersion",
			"metadata": map[string]any{"name": repo + "-echo-" + tag, "labels": map[string]any{"packages.deckhouse.io/package": "echo", "packages.deckhouse.io/draft": draft}},
			"spec":     map[string]any{"packageRepositoryName": repo, "packageName": "echo", "packageVersion": tag},
		}}
	}
	objects := []runtime.Object{
		version("one", "v1.0.0", "false"), version("two", "v1.0.0", "true"), version("two", "v2.0.0", ""),
		version("two", "v3.0.0", ""), version("two", "v4.0.0", ""), version("one", "v5.0.0", ""), version("two", "v5.0.0", ""),
		version("one", "v6.0.0", "True"), version("one", "v7.0.0", ""),
	}
	for _, repo := range []string{"one", "two"} {
		objects = append(objects, &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "deckhouse.io/v1alpha1", "kind": "PackageRepository", "metadata": map[string]any{"name": repo},
			"spec": map[string]any{"registry": map[string]any{"repo": reg.host + "/" + repo, "scheme": "HTTP"}},
		}})
	}
	logger := log.NewNop()
	client := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), objects...)
	sources := registry.NewSources(client, logger)
	dir := t.TempDir()
	handler := func(root string) *v1.DocsBuilderHandler {
		h := v1.NewHandler(logger)
		store := cache.NewStore(cache.Config{
			Dir:                root,
			MaxSize:            128 << 20,
			MaxIdle:            15 * time.Minute,
			MaxRenders:         2,
			MaxQueue:           20,
			RenderTimeout:      time.Minute,
			RetryAfter:         time.Minute,
			NotFoundRetryAfter: time.Minute,
			Logger:             logger,
			Render:             Applications(sources, registry.NewClients(), "../../../docs-builder-template", logger),
		})
		if err := store.Load(); err != nil {
			t.Fatal(err)
		}
		h.EnableOnDemand(v1.OnDemand{Applications: store})
		return h
	}
	h := handler(dir)
	check := func(path string, status int, want string) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != status || !strings.Contains(w.Body.String(), want) || strings.Contains(w.Body.String(), "<script>") {
			t.Fatalf("%s: got %d %.300s, want %d %q", path, w.Code, w.Body.String(), status, want)
		}
		if status == 200 {
			for _, fragment := range []string{`class="docs docs-apps"`, `class="post-content"`, `href="/assets/css/docs.css"`, `href="/assets/css/apps.css"`, `href="/assets/css/syntax.css"`} {
				if !strings.Contains(w.Body.String(), fragment) {
					t.Errorf("%s: missing application layout %s", path, fragment)
				}
			}
			for _, fragment := range []string{"docs-modules", "page:module:type", "<!--#include", "doc-versions-menu", "search-input", "<script", "/modules/echo/"} {
				if strings.Contains(w.Body.String(), fragment) {
					t.Errorf("%s: unexpected %s", path, fragment)
				}
			}
			if path == "/ru/apps/echo/v1.0.0/" {
				for _, fragment := range []string{`class="layout-sidebar__sidebar_right"`, `class="toc-sidebar"`, `class="toc-sidebar__item"`, `class="toc-sidebar__item-link"`, `href="#setup"`, `href="#example"`, `id="example"`, `src="/ru/apps/echo/v1.0.0/images/ui.svg"`} {
					if !strings.Contains(w.Body.String(), fragment) {
						t.Errorf("missing %s: %s", fragment, w.Body.String())
					}
				}
				if strings.Contains(w.Body.String(), `class="layout-sidebar__sidebar"`) {
					t.Error("left menu present")
				}
			}
			if path == "/en/apps/echo/v1.0.0" {
				if strings.Contains(w.Body.String(), "layout-sidebar__sidebar_right") {
					t.Error("empty sidebar for a page without sections")
				}
				for _, fragment := range []string{"alert__wrap", "Notice", "chroma"} {
					if !strings.Contains(w.Body.String(), fragment) {
						t.Errorf("missing Hugo markup %s", fragment)
					}
				}
			}
		}
		if status == 200 && !strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox") {
			t.Fatal("missing sandbox")
		}
	}
	check("/en/apps/echo/v1.0.0", 200, `<h1 id="first">First</h1>`)
	reg.takeRequests()
	client.ClearActions()
	check("/ru/apps/echo/v1.0.0/?tocMaxPercent=60", 200, `<body data-toc-max-percent="60">`)
	check("/ru/apps/echo/v1.0.0?tocMaxPercent=25", 200, `<body data-toc-max-percent="25">`)
	for _, value := range []string{"0", "101", "-1", "bad", "60%22"} {
		check("/ru/apps/echo/v1.0.0?tocMaxPercent="+value, 200, `<body data-toc-max-percent="35">`)
	}
	check("/ru/apps/echo/v1.0.0", 200, `<body data-toc-max-percent="35">`)
	check("/ru/apps/echo/v1.0.0/", 200, `>Первая</h1>`)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/ru/apps/echo/v1.0.0/images/ui.svg", nil))
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/svg+xml" || !strings.HasPrefix(w.Body.String(), "<svg") || !strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("image: %v", w)
	}
	check("/ru/apps/echo/v1.0.0/internal/hidden.png", 404, "")
	check("/ru/apps/echo/v1.0.0/README.md", 404, "")
	if requests := reg.takeRequests(); len(requests) > 0 {
		t.Fatalf("downloaded cached image: %v", requests)
	}
	if len(client.Actions()) > 0 {
		t.Fatal("cache hit queried Kubernetes")
	}
	check("/ru/apps/echo/v2.0.0", 200, `<h1 id="second">Second</h1>`)
	check("/ru/apps/echo/v2.0.0?tocMaxPercent=100", 200, `<body data-toc-max-percent="100">`)
	check("/en/apps/echo/v2.0.0/images/ui.svg", 404, "")
	check("/en/apps/echo/v3.0.0", 404, "")
	check("/en/apps/echo/v4.0.0", 502, "")
	check("/en/apps/echo/v7.0.0", 404, "")
	reg.takeRequests()
	check("/en/apps/echo/v5.0.0", 409, "")
	for _, path := range []string{"/en/apps/echo/v6.0.0", "/ru/apps/unknown/v1.0.0", "/en/apps/echo/latest", "/de/apps/echo/v1.0.0", "/en/apps/echo/v1.0.0/secret", "/en/apps/", "/en/apps/a%2Fb/v1.0.0"} {
		check(path, 404, "")
	}
	if requests := reg.takeRequests(); len(requests) > 0 {
		t.Fatalf("unexpected registry requests: %v", requests)
	}
	// A restart can serve the published snapshot until expiry. A cold miss checks the version again.
	packages := schema.GroupVersionResource{Group: "deckhouse.io", Version: "v1alpha1", Resource: "applicationpackageversions"}
	if err := client.Resource(packages).Delete(t.Context(), "one-echo-v1.0.0", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	client.ClearActions()
	h = handler(dir)
	check("/en/apps/echo/v1.0.0", 200, "First")
	if len(client.Actions()) > 0 {
		t.Fatal("reload queried Kubernetes")
	}
	h = handler(t.TempDir())
	check("/en/apps/echo/v1.0.0", 404, "")

	public := v1.NewHandler(logger)
	public.EnableOnDemand(v1.OnDemand{Site: true})
	h = public
	check("/en/apps/echo/v1.0.0", 404, "")
}
