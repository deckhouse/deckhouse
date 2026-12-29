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
package root_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	authenticationv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/leaderelection"
	"k8s.io/client-go/tools/leaderelection/resourcelock"
	certutil "k8s.io/client-go/util/cert"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/app"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/metrics"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/api"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/api/handlers/root"
	v1 "github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/api/handlers/root/v1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/nelm"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/envconfig"
	"github.com/deckhouse/deckhouse/pkg/log"
	metricsstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
)

// fakeProvider serves canned state to every domain of the tree under test.
type fakeProvider struct {
	renderErr error
}

func (fakeProvider) Dump() any { return map[string]any{"apps": map[string]any{}} }

func (fakeProvider) DumpByName(name string) any {
	if name != "known" {
		return nil
	}

	return map[string]any{"name": name}
}

func (fakeProvider) DumpGlobal() any { return map[string]any{"name": "global"} }

func (f fakeProvider) Render(_ context.Context, _ string) (string, error) {
	return "kind: Deployment\n", f.renderErr
}

func (fakeProvider) Snapshots(name string) (any, bool) {
	return map[string]any{"hook": []string{"object"}}, name == "known"
}

func (fakeProvider) DumpQueues(string) any { return map[string]any{"queues": map[string]any{}} }

func (fakeProvider) DumpScheduler() any { return map[string]any{"scheduler": map[string]any{}} }

func (fakeProvider) DumpSchedulerByName(string) any {
	return map[string]any{"scheduler": map[string]any{}}
}

func newDeps(provider fakeProvider) v1.Deps {
	return v1.Deps{
		Packages:     provider,
		Converge:     convergedProvider{},
		Queues:       provider,
		Scheduler:    provider,
		Requirements: func() map[string]any { return map[string]any{"deckhouseVersion": "dev"} },
	}
}

// rootProvider supplies the readiness state.
type rootProvider struct {
	elector   *leaderelection.LeaderElector
	converged bool
}

func (p rootProvider) GetElector() *leaderelection.LeaderElector { return p.elector }

func (p rootProvider) Ready() bool { return p.converged }

// rootDeps backs the root routes with empty metrics stores, no elector and a finished startup converge.
func rootDeps() root.Deps {
	return root.Deps{
		Provider: rootProvider{converged: true},
		Metrics: &metrics.Stores{
			Controller: metricsstorage.NewMetricStorage(metricsstorage.WithNewRegistry()),
			Hooks:      metricsstorage.NewMetricStorage(metricsstorage.WithNewRegistry()),
		},
	}
}

func get(t *testing.T, router http.Handler, url string) *httptest.ResponseRecorder {
	t.Helper()

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, url, nil))

	return recorder
}

// TestPublicRouterHidesPackages pins the split the transports rely on: the
// packages subtree carries package values and Secret contents, so it must be
// absent from the tree the TCP listener serves.
func TestPublicRouterHidesPackages(t *testing.T) {
	tests := []struct {
		give string
		want int
	}{
		{give: "/api/v1/packages/dump", want: http.StatusNotFound},
		{give: "/api/v1/packages/global/dump", want: http.StatusNotFound},
		{give: "/api/v1/packages/render/known", want: http.StatusNotFound},
		{give: "/api/v1/packages/snapshots/known", want: http.StatusNotFound},
		{give: "/api/v1/queues/dump", want: http.StatusOK},
		{give: "/api/v1/scheduler/dump", want: http.StatusOK},
		{give: "/api/v1/requirements/dump", want: http.StatusOK},
		{give: "/healthz", want: http.StatusOK},
		{give: "/readyz", want: http.StatusOK},
		{give: "/endpoints", want: http.StatusOK},
		{give: "/metrics", want: http.StatusOK},
		{give: "/metrics/hooks", want: http.StatusOK},
	}

	router := root.NewPublicHandler(newDeps(fakeProvider{}), rootDeps())

	for _, tt := range tests {
		t.Run(tt.give, func(t *testing.T) {
			assert.Equal(t, tt.want, get(t, router, tt.give).Code)
		})
	}
}

// TestPrivateRouterServesPackages is the other half: the socket tree carries
// everything the public one has plus the packages subtree.
func TestPrivateRouterServesPackages(t *testing.T) {
	tests := []struct {
		give        string
		want        int
		wantType    string
		wantPayload string
	}{
		{give: "/api/v1/packages/dump", want: http.StatusOK, wantType: "application/json", wantPayload: `{"apps":{}}` + "\n"},
		{give: "/api/v1/packages/dump?name=known", want: http.StatusOK, wantType: "application/json", wantPayload: `{"name":"known"}` + "\n"},
		{give: "/api/v1/packages/global/dump", want: http.StatusOK, wantType: "application/json", wantPayload: `{"name":"global"}` + "\n"},
		{give: "/api/v1/packages/render/known", want: http.StatusOK, wantType: "application/yaml", wantPayload: "kind: Deployment\n"},
		{give: "/api/v1/packages/snapshots/known", want: http.StatusOK, wantType: "application/json", wantPayload: `{"hook":["object"]}` + "\n"},
		{give: "/api/v1/packages/snapshots/missing", want: http.StatusNotFound, wantType: "text/plain; charset=utf-8", wantPayload: "package not found\n"},
	}

	router := root.NewPrivateHandler(newDeps(fakeProvider{}), rootDeps())

	for _, tt := range tests {
		t.Run(tt.give, func(t *testing.T) {
			recorder := get(t, router, tt.give)

			require.Equal(t, tt.want, recorder.Code)
			assert.Equal(t, tt.wantType, recorder.Header().Get("Content-Type"))
			assert.Equal(t, tt.wantPayload, recorder.Body.String())
		})
	}
}

// TestOutputFormat covers the output parameter: JSON by default, YAML on
// request, and a refusal instead of a silent default on anything else.
func TestOutputFormat(t *testing.T) {
	tests := []struct {
		give     string
		want     int
		wantType string
	}{
		{give: "/api/v1/requirements/dump", want: http.StatusOK, wantType: "application/json"},
		{give: "/api/v1/requirements/dump?output=json", want: http.StatusOK, wantType: "application/json"},
		{give: "/api/v1/requirements/dump?output=yaml", want: http.StatusOK, wantType: "application/yaml"},
		{give: "/api/v1/requirements/dump?output=xml", want: http.StatusBadRequest, wantType: "text/plain; charset=utf-8"},
	}

	router := root.NewPublicHandler(newDeps(fakeProvider{}), rootDeps())

	for _, tt := range tests {
		t.Run(tt.give, func(t *testing.T) {
			recorder := get(t, router, tt.give)

			require.Equal(t, tt.want, recorder.Code)
			assert.Equal(t, tt.wantType, recorder.Header().Get("Content-Type"))
		})
	}
}

// TestRenderErrors keeps the render endpoint's error mapping: a package without
// a chart is the caller's mistake, anything else is ours.
func TestRenderErrors(t *testing.T) {
	tests := []struct {
		give        string
		giveErr     error
		want        int
		wantPayload string
	}{
		{give: "not a helm package", giveErr: nelm.ErrPackageNotHelm, want: http.StatusBadRequest, wantPayload: "package has no Helm chart\n"},
		{give: "render failed", giveErr: assert.AnError, want: http.StatusInternalServerError, wantPayload: "render failed: " + assert.AnError.Error() + "\n"},
	}

	for _, tt := range tests {
		t.Run(tt.give, func(t *testing.T) {
			router := root.NewPrivateHandler(newDeps(fakeProvider{renderErr: tt.giveErr}), rootDeps())

			recorder := get(t, router, "/api/v1/packages/render/known")

			require.Equal(t, tt.want, recorder.Code)
			assert.Equal(t, tt.wantPayload, recorder.Body.String())
		})
	}
}

func TestReadyzReportsStartupConverge(t *testing.T) {
	tests := []struct {
		name          string
		giveConverged bool
		want          int
	}{
		{name: "converge in progress", giveConverged: false, want: http.StatusInternalServerError},
		{name: "converge done", giveConverged: true, want: http.StatusOK},
	}

	for _, mode := range []string{"non-HA", "leader"} {
		t.Run(mode, func(t *testing.T) {
			for _, tt := range tests {
				t.Run(tt.name, func(t *testing.T) {
					provider := rootProvider{converged: tt.giveConverged}
					if mode == "leader" {
						provider.elector = readinessElector(t, "self", "self")
					}
					deps := root.Deps{Provider: provider, Logger: log.NewNop()}
					router := root.NewPublicHandler(newDeps(fakeProvider{}), deps)

					assert.Equal(t, tt.want, get(t, router, "/readyz").Code)
				})
			}
		})
	}
}

func TestReadyzChecksLeader(t *testing.T) {
	leaderCert, leaderCAs := readinessCertificate(t, envconfig.RBACProxyServerName)
	otherCert, otherCAs := readinessCertificate(t, "other.example")

	for _, tt := range []struct {
		name       string
		serverCert *tls.Certificate
		trustedCAs *x509.CertPool
		cancel     bool
		status     int
		want       int
		wantLogged string
	}{
		{name: "HTTP ready", status: http.StatusOK, want: http.StatusOK},
		{name: "HTTPS ready with a trusted service certificate", serverCert: leaderCert, trustedCAs: leaderCAs, status: http.StatusOK, want: http.StatusOK},
		{name: "HTTPS rejects private issuer without configured CA", serverCert: leaderCert, status: http.StatusOK, want: http.StatusInternalServerError, wantLogged: "certificate"},
		{name: "HTTPS rejects unknown issuer", serverCert: leaderCert, trustedCAs: otherCAs, status: http.StatusOK, want: http.StatusInternalServerError, wantLogged: "certificate"},
		{name: "HTTPS rejects another server name", serverCert: otherCert, trustedCAs: otherCAs, status: http.StatusOK, want: http.StatusInternalServerError, wantLogged: "certificate"},
		{name: "not ready", status: http.StatusServiceUnavailable, want: http.StatusInternalServerError, wantLogged: "leader answered 503"},
		{name: "HTTPS probe against HTTP listener", trustedCAs: leaderCAs, status: http.StatusOK, want: http.StatusInternalServerError, wantLogged: "send leader request"},
		{name: "request canceled", cancel: true, want: http.StatusInternalServerError, wantLogged: "send leader request"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodGet, r.Method)
				assert.Equal(t, "/readyz", r.URL.RequestURI())
				assert.Empty(t, r.Header.Get("Authorization"))
				if r.TLS != nil {
					assert.Empty(t, r.TLS.PeerCertificates)
				}
				if tt.cancel {
					cancel()
					select {
					case <-r.Context().Done():
					case <-time.After(time.Second):
						t.Error("standby did not cancel its request to the leader")
					}
					return
				}
				w.WriteHeader(tt.status)
			})

			var server *httptest.Server
			if tt.serverCert != nil {
				server = httptest.NewUnstartedServer(handler)
				server.TLS = &tls.Config{
					Certificates: []tls.Certificate{*tt.serverCert},
					ClientAuth:   tls.RequestClientCert,
					MinVersion:   tls.VersionTLS12,
				}
				server.StartTLS()
			} else {
				server = httptest.NewServer(handler)
			}
			defer server.Close()
			leader, port, err := net.SplitHostPort(server.Listener.Addr().String())
			require.NoError(t, err)
			t.Setenv(envconfig.EnvListenPort, port)

			var logs bytes.Buffer
			deps := root.Deps{
				Provider: rootProvider{elector: readinessElector(t, "standby", leader)},
				Logger:   log.NewLogger(log.WithOutput(&logs), log.WithLevel(slog.LevelDebug)),
			}
			if tt.serverCert != nil || tt.trustedCAs != nil {
				deps.Authorizer = protectedAuthorizer(t, fake.NewClientset())
				deps.LeaderServerCAs = tt.trustedCAs
			}
			router := root.NewPublicHandler(newDeps(fakeProvider{}), deps)
			request := httptest.NewRequest(http.MethodGet, "/readyz", nil).WithContext(ctx)
			request.Header.Set("Authorization", "Bearer dh-test-secret-0123456789abcdef")
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, request)

			assert.Equal(t, tt.want, recorder.Code)
			if tt.wantLogged == "" {
				assert.Empty(t, logs.String())
				return
			}

			assert.Contains(t, logs.String(), "leader readiness check failed")
			assert.Contains(t, logs.String(), leader)
			assert.Contains(t, logs.String(), tt.wantLogged)
			assert.Equal(t, "HA mode is enabled but couldn't check the leader's readiness\n", recorder.Body.String())
		})
	}
}

func readinessCertificate(t *testing.T, name string) (*tls.Certificate, *x509.CertPool) {
	t.Helper()

	certPEM, keyPEM, err := certutil.GenerateSelfSignedCertKey(name, nil, nil)
	require.NoError(t, err)
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	require.NoError(t, err)
	require.Len(t, pair.Certificate, 2)
	issuer, err := x509.ParseCertificate(pair.Certificate[1])
	require.NoError(t, err)

	roots := x509.NewCertPool()
	roots.AddCert(issuer)
	return &pair, roots
}

func TestReadyzTimesOutWaitingForLeader(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	probeCanceled := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			close(probeCanceled)
		case <-ctx.Done():
		}
	}))
	defer server.Close()
	leader, port, err := net.SplitHostPort(server.Listener.Addr().String())
	require.NoError(t, err)
	t.Setenv(envconfig.EnvListenPort, port)
	deps := root.Deps{
		Provider: rootProvider{elector: readinessElector(t, "standby", leader)},
		Logger:   log.NewNop(),
	}
	router := root.NewPublicHandler(newDeps(fakeProvider{}), deps)
	request := httptest.NewRequest(http.MethodGet, "/readyz", nil).WithContext(ctx)
	recorder := httptest.NewRecorder()
	start := time.Now()
	router.ServeHTTP(recorder, request)
	elapsed := time.Since(start)

	assert.Equal(t, http.StatusInternalServerError, recorder.Code)
	assert.NoError(t, ctx.Err())
	assert.GreaterOrEqual(t, elapsed, 3*time.Second)
	assert.Less(t, elapsed, 5*time.Second)
	select {
	case <-probeCanceled:
	case <-ctx.Done():
		t.Error("leader did not observe probe cancellation")
	}
}

func TestReadyzWithoutLeader(t *testing.T) {
	deps := root.Deps{
		Provider: rootProvider{elector: readinessElector(t, "standby", ""), converged: true},
		Logger:   log.NewNop(),
	}
	router := root.NewPublicHandler(newDeps(fakeProvider{}), deps)

	recorder := get(t, router, "/readyz")
	assert.Equal(t, http.StatusInternalServerError, recorder.Code)
	assert.Equal(t, "HA mode is enabled but no leader is elected\n", recorder.Body.String())
}

func TestMetricsEndpoints(t *testing.T) {
	stores := metrics.NewStores(log.NewNop())
	deps := root.Deps{Provider: rootProvider{converged: true}, Metrics: &stores}
	deps.Metrics.Controller.GaugeSet("controller_sample", 1, nil)
	deps.Metrics.Hooks.GaugeSet("hook_sample", 2, map[string]string{"namespace": "shop", "pod": "api-7"})

	router := root.NewPublicHandler(newDeps(fakeProvider{}), deps)
	controller := get(t, router, "/metrics")
	require.Equal(t, http.StatusOK, controller.Code)
	assert.Contains(t, controller.Body.String(), "controller_sample 1")
	assert.NotContains(t, controller.Body.String(), "hook_sample")

	hooks := get(t, router, "/metrics/hooks")
	require.Equal(t, http.StatusOK, hooks.Code)
	assert.Contains(t, hooks.Body.String(), `hook_sample{namespace="shop",pod="api-7"} 2`)
	assert.NotContains(t, hooks.Body.String(), "controller_sample")
}

// TestProtectedRoutes: with protection, only the probes are public and every other route requires its access.
func TestProtectedRoutes(t *testing.T) {
	const token = "valid-token"
	var seen authorizationv1.ResourceAttributes
	client := fake.NewClientset()
	client.PrependReactor("create", "tokenreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		review := action.(k8stesting.CreateAction).GetObject().(*authenticationv1.TokenReview).DeepCopy()
		review.Status.Authenticated = review.Spec.Token == token
		review.Status.User.Username = "client"
		return true, review, nil
	})
	client.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		review := action.(k8stesting.CreateAction).GetObject().(*authorizationv1.SubjectAccessReview).DeepCopy()
		seen = *review.Spec.ResourceAttributes
		review.Status.Allowed = true
		return true, review, nil
	})
	deps := rootDeps()
	deps.Authorizer = protectedAuthorizer(t, client)
	router := root.NewPublicHandler(newDeps(fakeProvider{}), deps)

	for _, path := range []string{"/healthz", "/readyz"} {
		assert.Equal(t, http.StatusOK, get(t, router, path).Code, path)
	}

	for _, tt := range []struct {
		path        string
		subresource string
		name        string
	}{
		{path: "/metrics", subresource: "prometheus-metrics", name: "deckhouse"},
		{path: "/metrics/hooks", subresource: "prometheus-metrics", name: "deckhouse"},
		{path: "/api/v1/converge", subresource: "http", name: "debugSrv"},
		{path: "/api/v1/queues/dump", subresource: "http", name: "debugSrv"},
		{path: "/api/v1/scheduler/dump", subresource: "http", name: "debugSrv"},
		{path: "/api/v1/requirements/dump", subresource: "http", name: "debugSrv"},
		{path: "/endpoints", subresource: "http", name: "debugSrv"},
		{path: "/debug/pprof/", subresource: "http", name: "debugSrv"},
	} {
		assert.Equal(t, http.StatusUnauthorized, get(t, router, tt.path).Code, tt.path)

		request := httptest.NewRequest(http.MethodGet, tt.path, nil)
		request.Header.Set("Authorization", "Bearer "+token)
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		assert.Equal(t, http.StatusOK, recorder.Code, tt.path)
		assert.Equal(t, tt.subresource, seen.Subresource, tt.path)
		assert.Equal(t, tt.name, seen.Name, tt.path)
		assert.Equal(t, "d8-system", seen.Namespace, tt.path)
	}
}

// convergedProvider reports a finished converge.
type convergedProvider struct{}

func (convergedProvider) Converge() any { return map[string]bool{"converged": true} }

// TestOneAccessDoesNotOpenAnother: a client reaches only the routes of the access it holds.
// Prometheus holds the metrics access, the Upmeter agent holds the debug access.
func TestOneAccessDoesNotOpenAnother(t *testing.T) {
	const (
		prometheus = "dh-test-secret-prometheus"
		upmeter    = "dh-test-secret-upmeter"
		admin      = "dh-test-secret-admin"
		unknown    = "dh-test-secret-unknown"
	)
	// Token to the granted subresource and object name. An empty grant allows everything.
	grants := map[string][2]string{
		prometheus: {"prometheus-metrics", "deckhouse"},
		upmeter:    {"http", "debugSrv"},
		admin:      {},
	}

	client := fake.NewClientset()
	client.PrependReactor("create", "tokenreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		review := action.(k8stesting.CreateAction).GetObject().(*authenticationv1.TokenReview).DeepCopy()
		_, review.Status.Authenticated = grants[review.Spec.Token]
		review.Status.User.Username = review.Spec.Token
		return true, review, nil
	})
	client.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		review := action.(k8stesting.CreateAction).GetObject().(*authorizationv1.SubjectAccessReview).DeepCopy()
		grant := grants[review.Spec.User]
		attributes := review.Spec.ResourceAttributes
		review.Status.Allowed = grant == [2]string{} ||
			(attributes.Subresource == grant[0] && attributes.Name == grant[1])
		return true, review, nil
	})

	apiDeps := newDeps(fakeProvider{})
	deps := rootDeps()
	deps.Authorizer = protectedAuthorizer(t, client)
	router := root.NewPublicHandler(apiDeps, deps)

	status := func(path, token string) int {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.Header.Set("Authorization", "Bearer "+token)
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)

		return recorder.Code
	}

	for _, path := range []string{
		"/api/v1/converge",
		"/api/v1/queues/dump",
		"/api/v1/scheduler/dump",
		"/api/v1/requirements/dump",
		"/endpoints",
		"/debug/pprof/",
	} {
		assert.Equal(t, http.StatusOK, status(path, upmeter), path)
		assert.Equal(t, http.StatusOK, status(path, admin), path)
		assert.Equal(t, http.StatusForbidden, status(path, prometheus), path)
		assert.Equal(t, http.StatusUnauthorized, status(path, unknown), path)
	}

	// Even unrestricted access to the TCP listener must not expose package values.
	for _, path := range []string{
		"/api/v1/packages/dump?name=known",
		"/api/v1/packages/global/dump",
		"/api/v1/packages/render/known",
		"/api/v1/packages/snapshots/known",
	} {
		assert.Equal(t, http.StatusNotFound, status(path, upmeter), path)
		assert.Equal(t, http.StatusNotFound, status(path, admin), path)
	}

	for _, path := range []string{"/metrics", "/metrics/hooks"} {
		assert.Equal(t, http.StatusOK, status(path, prometheus), path)
		assert.Equal(t, http.StatusOK, status(path, admin), path)
		assert.Equal(t, http.StatusForbidden, status(path, upmeter), path)
		assert.Equal(t, http.StatusUnauthorized, status(path, unknown), path)
	}
}

// protectedAuthorizer enables the protected controller API and reviews access with client.
func protectedAuthorizer(t *testing.T, client *fake.Clientset) *api.Authorizer {
	t.Helper()
	t.Setenv(app.EnvEnableProtectedControllerAPI, "true")

	authorizer, err := api.NewAuthorizer(client, metricsstorage.NewMetricStorage(metricsstorage.WithNewRegistry()), log.NewNop())
	require.NoError(t, err)
	require.True(t, authorizer.Enabled())

	return authorizer
}

func readinessElector(t *testing.T, identity, leader string) *leaderelection.LeaderElector {
	t.Helper()

	leaseDuration := int32(60)
	renewTime := metav1.NewMicroTime(time.Now())
	lease := &coordinationv1.Lease{
		ObjectMeta: metav1.ObjectMeta{Name: "readiness", Namespace: "default"},
		Spec: coordinationv1.LeaseSpec{
			HolderIdentity:       &leader,
			LeaseDurationSeconds: &leaseDuration,
			RenewTime:            &renewTime,
		},
	}
	client := fake.NewSimpleClientset(lease)
	observed := make(chan struct{}, 1)
	elector, err := leaderelection.NewLeaderElector(leaderelection.LeaderElectionConfig{
		Lock: &resourcelock.LeaseLock{
			LeaseMeta: lease.ObjectMeta,
			Client:    client.CoordinationV1(),
			LockConfig: resourcelock.ResourceLockConfig{
				Identity: identity,
			},
		},
		LeaseDuration: time.Minute,
		RenewDeadline: 30 * time.Second,
		RetryPeriod:   time.Second,
		Callbacks: leaderelection.LeaderCallbacks{
			OnStartedLeading: func(context.Context) {},
			OnStoppedLeading: func() {},
			OnNewLeader:      func(string) { observed <- struct{}{} },
		},
	})
	require.NoError(t, err)
	if leader == "" {
		return elector
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		elector.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("leader elector did not stop")
		}
	})
	select {
	case <-observed:
	case <-time.After(5 * time.Second):
		t.Fatal("leader elector did not observe the lease holder")
	}
	return elector
}

// TestMetricsWithoutStorage: in the default tree addon-operator owns the metrics, the socket server
// has no storage and answers 404 instead of panicking.
func TestMetricsWithoutStorage(t *testing.T) {
	deps := root.Deps{Provider: rootProvider{converged: true}}
	router := root.NewPrivateHandler(newDeps(fakeProvider{}), deps)

	assert.Equal(t, http.StatusNotFound, get(t, router, "/metrics").Code)
	assert.Equal(t, http.StatusNotFound, get(t, router, "/metrics/hooks").Code)
}
