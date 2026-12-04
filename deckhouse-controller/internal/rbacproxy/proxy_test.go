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

package rbacproxy

import (
	"context"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	authenticationv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"

	metricsstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
)

const validToken = "valid-token"

// fakeAPI answers the reviews: validToken belongs to Prometheus, and access is allowed unless denied is set.
type fakeAPI struct {
	mu      sync.Mutex
	denied  bool
	reviews []authorizationv1.ResourceAttributes
}

func (f *fakeAPI) client() *fake.Clientset {
	client := fake.NewClientset()
	client.PrependReactor("create", "tokenreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		review := action.(k8stesting.CreateAction).GetObject().(*authenticationv1.TokenReview).DeepCopy()
		review.Status.Authenticated = review.Spec.Token == validToken
		review.Status.User = authenticationv1.UserInfo{Username: "system:serviceaccount:d8-monitoring:prometheus"}
		return true, review, nil
	})
	client.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		review := action.(k8stesting.CreateAction).GetObject().(*authorizationv1.SubjectAccessReview).DeepCopy()
		f.reviews = append(f.reviews, *review.Spec.ResourceAttributes)
		review.Status.Allowed = !f.denied
		return true, review, nil
	})
	return client
}

func (f *fakeAPI) accessReviews() []authorizationv1.ResourceAttributes {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]authorizationv1.ResourceAttributes(nil), f.reviews...)
}

// startUpstream starts a server that answers with its name and the request it received.
func startUpstream(t *testing.T, name string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, name+" "+r.URL.RequestURI())
	}))
	t.Cleanup(server.Close)
	return strings.TrimPrefix(server.URL, "http://")
}

type env struct {
	api     *fakeAPI
	handler http.Handler
}

// newEnv builds a proxy in front of a debug server and, when protected is set, a controller API.
func newEnv(t *testing.T, protected bool) *env {
	t.Helper()
	cfg := Config{DebugServerAddress: startUpstream(t, "debug")}
	if protected {
		cfg.ControllerAPIAddress = startUpstream(t, "controller")
	}
	return newEnvFor(t, cfg)
}

func newEnvFor(t *testing.T, cfg Config) *env {
	t.Helper()
	api := &fakeAPI{}
	handler, err := newProxyHandler(api.client(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("newProxyHandler: %v", err)
	}
	return &env{api: api, handler: handler}
}

func (e *env) get(target, token string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodGet, target, nil)
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	recorder := httptest.NewRecorder()
	e.handler.ServeHTTP(recorder, request)
	return recorder
}

func TestRequestsReachTheirUpstream(t *testing.T) {
	tests := []struct {
		name         string
		request      string
		wantUpstream string
		subresource  string
		resourceName string
	}{
		{"metrics", "/controller/metrics", "controller /metrics", "prometheus-metrics", "deckhouse"},
		{"hook metrics", "/controller/metrics/hooks", "controller /metrics/hooks", "prometheus-metrics", "deckhouse"},
		{"converge status", "/controller/converge?output=json", "controller /status/converge?output=json", "converge", "deckhouse"},
		{"profile", "/controller/debug/pprof/heap?debug=1", "controller /debug/pprof/heap?debug=1", "http", "debugSrv"},
		{"controller API root", "/controller/", "controller /", "http", "debugSrv"},
		{"debug server", "/queue/list?output=json", "debug /queue/list?output=json", "http", "debugSrv"},
		{"debug server root", "/", "debug /", "http", "debugSrv"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t, true)

			response := e.get(tt.request, validToken)
			if response.Code != http.StatusOK {
				t.Fatalf("status = %d, body %q", response.Code, response.Body.String())
			}
			if got := response.Body.String(); got != tt.wantUpstream {
				t.Fatalf("upstream got %q, want %q", got, tt.wantUpstream)
			}

			want := authorizationv1.ResourceAttributes{
				Namespace:   "d8-system",
				Verb:        "get",
				Group:       "apps",
				Version:     "v1",
				Resource:    "deployments",
				Subresource: tt.subresource,
				Name:        tt.resourceName,
			}
			reviews := e.api.accessReviews()
			if len(reviews) != 1 || reviews[0] != want {
				t.Fatalf("access reviews = %+v, want one for %+v", reviews, want)
			}
		})
	}
}

func TestProbesNeedNoCredentials(t *testing.T) {
	e := newEnv(t, true)

	for request, wantUpstream := range map[string]string{
		"/controller/readyz":  "controller /readyz",
		"/controller/healthz": "controller /healthz",
	} {
		response := e.get(request, "")
		if response.Code != http.StatusOK || response.Body.String() != wantUpstream {
			t.Fatalf("%s: status = %d, body %q", request, response.Code, response.Body.String())
		}
	}
	if reviews := e.api.accessReviews(); len(reviews) != 0 {
		t.Fatalf("access reviews = %+v, want none", reviews)
	}
}

// The access check is skipped by the decoded path. A probe path with an encoded slash
// must still go to the controller API and never to the debug server.
func TestEncodedProbePathStaysOnTheControllerAPI(t *testing.T) {
	e := newEnv(t, true)

	for _, request := range []string{"/controller%2Freadyz", "/controller%2Fhealthz", "/controller/%72eadyz"} {
		response := e.get(request, "")
		if response.Code != http.StatusOK || !strings.HasPrefix(response.Body.String(), "controller /") {
			t.Fatalf("%s: status = %d, body %q", request, response.Code, response.Body.String())
		}
	}
}

func TestOtherRequestsNeedCredentials(t *testing.T) {
	requests := []string{"/controller/metrics", "/controller/converge", "/controller/debug/pprof/", "/queue/list"}

	t.Run("no token", func(t *testing.T) {
		e := newEnv(t, true)
		for _, request := range requests {
			if response := e.get(request, ""); response.Code != http.StatusUnauthorized {
				t.Fatalf("%s: status = %d, want 401", request, response.Code)
			}
		}
	})

	t.Run("no access", func(t *testing.T) {
		e := newEnv(t, true)
		e.api.denied = true
		for _, request := range requests {
			response := e.get(request, validToken)
			if response.Code != http.StatusForbidden {
				t.Fatalf("%s: status = %d, want 403", request, response.Code)
			}
			if strings.Contains(response.Body.String(), "controller /") || strings.Contains(response.Body.String(), "debug /") {
				t.Fatalf("%s: the upstream answered a denied request: %q", request, response.Body.String())
			}
		}
	})
}

// Without the controller API address the proxy serves only the debug server:
// clients reach the controller API directly.
func TestControllerAPIIsLeftOutWithoutItsAddress(t *testing.T) {
	e := newEnv(t, false)

	if response := e.get("/controller/readyz", ""); response.Code != http.StatusUnauthorized {
		t.Fatalf("probe path without a token: status = %d, want 401", response.Code)
	}

	response := e.get("/controller/metrics", validToken)
	if response.Code != http.StatusOK || response.Body.String() != "debug /controller/metrics" {
		t.Fatalf("status = %d, body %q", response.Code, response.Body.String())
	}
	reviews := e.api.accessReviews()
	if len(reviews) != 1 || reviews[0].Subresource != "http" || reviews[0].Name != "debugSrv" {
		t.Fatalf("access reviews = %+v, want one for the debug server", reviews)
	}
}

func TestDebugServerIsLeftOutWithoutItsAddress(t *testing.T) {
	e := newEnvFor(t, Config{ControllerAPIAddress: startUpstream(t, "controller")})

	if response := e.get("/queue/list", validToken); response.Code != http.StatusNotFound {
		t.Fatalf("debug path: status = %d, want 404", response.Code)
	}
	response := e.get("/controller/metrics", validToken)
	if response.Code != http.StatusOK || response.Body.String() != "controller /metrics" {
		t.Fatalf("status = %d, body %q", response.Code, response.Body.String())
	}
}

func TestUnreachableUpstreamIsBadGateway(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	address := strings.TrimPrefix(closed.URL, "http://")
	closed.Close()
	e := newEnvFor(t, Config{DebugServerAddress: address})

	if response := e.get("/queue/list", validToken); response.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", response.Code)
	}
}

// requestsTotal returns the series of the counter of checked requests in the storage, by result and credential.
func requestsTotal(t *testing.T, storage *metricsstorage.MetricStorage) map[string]float64 {
	t.Helper()
	families, err := storage.Gather()
	if err != nil {
		t.Fatalf("gather metrics: %v", err)
	}
	series := make(map[string]float64)
	for _, family := range families {
		if family.GetName() != "kube_rbac_auth_requests_total" {
			continue
		}
		for _, m := range family.GetMetric() {
			labels := make(map[string]string, len(m.GetLabel()))
			for _, label := range m.GetLabel() {
				labels[label.GetName()] = label.GetValue()
			}
			series[labels["result"]+"/"+labels["credential"]] = m.GetCounter().GetValue()
		}
	}
	return series
}

// The controller serves the counters of the proxy with its own metrics: they go to the storage from the config.
func TestCheckedRequestsAreCountedInTheMetricStorage(t *testing.T) {
	storage := metricsstorage.NewMetricStorage(metricsstorage.WithNewRegistry())
	cfg := Config{
		ControllerAPIAddress: startUpstream(t, "controller"),
		DebugServerAddress:   startUpstream(t, "debug"),
		MetricStorage:        storage,
	}
	e := newEnvFor(t, cfg)

	e.get("/controller/metrics", validToken)
	e.get("/controller/metrics", "")
	e.api.denied = true
	e.get("/queue/list", validToken)

	want := map[string]float64{"allowed/token": 1, "unauthorized/none": 1, "forbidden/token": 1}
	if got := requestsTotal(t, storage); !maps.Equal(got, want) {
		t.Fatalf("kube_rbac_auth_requests_total = %v, want %v", got, want)
	}

	// A restarted proxy gets the same storage and keeps counting in it.
	restarted := newEnvFor(t, cfg)
	restarted.get("/controller/metrics", "")

	want["unauthorized/none"] = 2
	if got := requestsTotal(t, storage); !maps.Equal(got, want) {
		t.Fatalf("after a restart kube_rbac_auth_requests_total = %v, want %v", got, want)
	}
}

func TestRunRejectsIncompleteConfig(t *testing.T) {
	complete := Config{
		ListenHost:         "127.0.0.1",
		TLSCertFile:        "tls.crt",
		TLSKeyFile:         "tls.key",
		DebugServerAddress: "127.0.0.1:9652",
	}
	if err := complete.validate(); err != nil {
		t.Fatalf("complete config: %v", err)
	}

	tests := map[string]func(*Config){
		"no listen host": func(c *Config) { c.ListenHost = "" },
		"no certificate": func(c *Config) { c.TLSCertFile = "" },
		"no key":         func(c *Config) { c.TLSKeyFile = "" },
		"no upstream":    func(c *Config) { c.DebugServerAddress = "" },
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	for name, breakConfig := range tests {
		cfg := complete
		breakConfig(&cfg)
		if err := Run(context.Background(), &rest.Config{}, cfg, logger); err == nil {
			t.Fatalf("%s: want an error", name)
		}
	}
}
