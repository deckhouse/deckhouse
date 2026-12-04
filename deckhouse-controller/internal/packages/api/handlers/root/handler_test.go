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
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/tools/leaderelection"
	"k8s.io/client-go/tools/leaderelection/resourcelock"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/api/handlers/root"
	v1 "github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/api/handlers/root/v1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/nelm"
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
		Queues:       provider,
		Scheduler:    provider,
		Requirements: func() map[string]any { return map[string]any{"deckhouseVersion": "dev"} },
	}
}

// rootProvider supplies the root routes with metrics and readiness state.
type rootProvider struct {
	metrics   metricsstorage.Storage
	elector   *leaderelection.LeaderElector
	converged bool
}

func (p rootProvider) GetMetrics() metricsstorage.Storage { return p.metrics }

func (p rootProvider) GetElector() *leaderelection.LeaderElector { return p.elector }

func (p rootProvider) Ready() bool { return p.converged }

// rootDeps backs the root routes with an empty storage, no elector and a finished startup converge.
func rootDeps() root.Deps {
	return root.Deps{
		Provider: rootProvider{metrics: metricsstorage.NewMetricStorage(), converged: true},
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
	}

	router := root.NewHandler(v1.NewPublicHandler(newDeps(fakeProvider{})), rootDeps())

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

	router := root.NewHandler(v1.NewPrivateHandler(newDeps(fakeProvider{})), rootDeps())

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

	router := root.NewHandler(v1.NewPublicHandler(newDeps(fakeProvider{})), rootDeps())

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
			router := root.NewHandler(v1.NewPrivateHandler(newDeps(fakeProvider{renderErr: tt.giveErr})), rootDeps())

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
					called := false
					deps := root.Deps{
						Provider: provider,
						CheckLeaderReadiness: func(context.Context, string) error {
							called = true
							return assert.AnError
						},
						Logger: log.NewNop(),
					}
					router := root.NewHandler(v1.NewPublicHandler(newDeps(fakeProvider{})), deps)

					assert.Equal(t, tt.want, get(t, router, "/readyz").Code)
					assert.False(t, called, "local readiness must use the startup converge state")
				})
			}
		})
	}
}

func TestReadyzChecksLeader(t *testing.T) {
	for _, tt := range []struct {
		name       string
		err        error
		cancel     bool
		want       int
		wantLogged string
	}{
		{name: "ready", want: http.StatusOK},
		{
			name: "not ready", err: assert.AnError,
			want: http.StatusInternalServerError, wantLogged: assert.AnError.Error(),
		},
		{
			name: "request canceled", cancel: true,
			want: http.StatusInternalServerError, wantLogged: context.Canceled.Error(),
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			const leader = "10.12.2.148"
			type contextKey struct{}
			ctx, cancel := context.WithCancel(context.WithValue(context.Background(), contextKey{}, "request value"))
			defer cancel()
			var started time.Time
			calls := 0
			var logs bytes.Buffer
			deps := root.Deps{
				Provider: rootProvider{elector: readinessElector(t, "standby", leader)},
				Logger:   log.NewLogger(log.WithOutput(&logs), log.WithLevel(slog.LevelDebug)),
				CheckLeaderReadiness: func(ctx context.Context, identity string) error {
					calls++
					assert.Equal(t, leader, identity)
					assert.Equal(t, "request value", ctx.Value(contextKey{}))
					deadline, ok := ctx.Deadline()
					require.True(t, ok, "leader check needs a deadline")
					assert.False(t, deadline.Before(started.Add(3*time.Second)))
					assert.False(t, deadline.After(time.Now().Add(3*time.Second)))
					if tt.cancel {
						cancel()
						require.ErrorIs(t, ctx.Err(), context.Canceled)
						return ctx.Err()
					}
					return tt.err
				},
			}
			router := root.NewHandler(v1.NewPublicHandler(newDeps(fakeProvider{})), deps)
			request := httptest.NewRequest(http.MethodGet, "/readyz", nil).WithContext(ctx)
			recorder := httptest.NewRecorder()

			started = time.Now()
			router.ServeHTTP(recorder, request)

			assert.Equal(t, tt.want, recorder.Code)
			assert.Equal(t, 1, calls)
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

func TestReadyzWithoutLeader(t *testing.T) {
	called := false
	deps := root.Deps{
		Provider: rootProvider{elector: readinessElector(t, "standby", ""), converged: true},
		CheckLeaderReadiness: func(context.Context, string) error {
			called = true
			return nil
		},
		Logger: log.NewNop(),
	}
	router := root.NewHandler(v1.NewPublicHandler(newDeps(fakeProvider{})), deps)

	assert.Equal(t, http.StatusInternalServerError, get(t, router, "/readyz").Code)
	assert.False(t, called, "the leader identity is required before checking its readiness")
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
	router := root.NewHandler(v1.NewPrivateHandler(newDeps(fakeProvider{})), deps)

	assert.Equal(t, http.StatusNotFound, get(t, router, "/metrics").Code)
}
