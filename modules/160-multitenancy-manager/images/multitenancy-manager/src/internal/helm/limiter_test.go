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

package helm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

// testLimiter is a limiter at 40 QPS with a clock the test moves.
func testLimiter() (*adaptiveLimiter, *time.Time) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	a := newAdaptiveLimiter(DefaultQPS, DefaultBurst)
	a.now = func() time.Time { return now }
	return a, &now
}

func writes(a *adaptiveLimiter, n int, took time.Duration) {
	for range n {
		a.observe(http.MethodPatch, http.StatusOK, took)
	}
}

// A throttled answer halves the limit at once, at most once in a window, never below the floor.
func TestAdaptiveLimiter_ThrottledHalves(t *testing.T) {
	a, now := testLimiter()

	a.observe(http.MethodGet, http.StatusTooManyRequests, time.Millisecond)
	assert.InDelta(t, 20, a.current(), 0.001)
	assert.InDelta(t, 20, float64(a.QPS()), 0.001, "the token bucket follows")

	a.observe(http.MethodPatch, http.StatusTooManyRequests, time.Millisecond)
	assert.InDelta(t, 20, a.current(), 0.001, "a second refusal in the same window does not cut again")

	*now = now.Add(limiterWindow)
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusGatewayTimeout, http.StatusInternalServerError} {
		a.observe(http.MethodGet, status, time.Millisecond)
	}
	assert.InDelta(t, 20, a.current(), 0.001, "a 503 of an aggregated API that is down, and other errors, are no throttling")

	for range 4 {
		*now = now.Add(limiterWindow)
		a.observe(http.MethodGet, http.StatusTooManyRequests, time.Millisecond)
	}
	assert.InDelta(t, MinQPS, a.current(), 0.001, "the floor holds")
}

// Without trouble the limit climbs back by limiterStep every limiterRaiseEvery, up to the ceiling.
func TestAdaptiveLimiter_RaisesBackToTheCeiling(t *testing.T) {
	a, now := testLimiter()
	a.observe(http.MethodGet, http.StatusTooManyRequests, time.Millisecond)
	require.InDelta(t, 20, a.current(), 0.001)

	*now = now.Add(limiterRaiseEvery - time.Second)
	writes(a, 1, 10*time.Millisecond)
	assert.InDelta(t, 20, a.current(), 0.001, "not before limiterRaiseEvery")

	for range 10 {
		*now = now.Add(limiterRaiseEvery)
		writes(a, 1, 10*time.Millisecond)
	}
	assert.InDelta(t, DefaultQPS, a.current(), 0.001, "never above the ceiling")
}

// The burst follows the limit in the ratio the client is configured with: a cut limit with the full
// burst would let the bucket fill up again and fire a whole burst at the API server that throttles the
// client. At the floor the client sends as client-go does by default, 5 requests a second with a burst
// of 10.
func TestAdaptiveLimiter_BurstFollowsTheLimit(t *testing.T) {
	a, now := testLimiter()
	require.Equal(t, DefaultBurst, a.limiter.Burst())

	a.observe(http.MethodGet, http.StatusTooManyRequests, time.Millisecond)
	assert.Equal(t, 40, a.limiter.Burst(), "a cut halves the burst too")

	for range 4 {
		*now = now.Add(limiterWindow)
		a.observe(http.MethodGet, http.StatusTooManyRequests, time.Millisecond)
	}
	require.InDelta(t, MinQPS, a.current(), 0.001)
	assert.Equal(t, 10, a.limiter.Burst(), "the floor sends as client-go does by default")

	for range 10 {
		*now = now.Add(limiterRaiseEvery)
		writes(a, 1, 10*time.Millisecond)
	}
	require.InDelta(t, DefaultQPS, a.current(), 0.001)
	assert.Equal(t, DefaultBurst, a.limiter.Burst(), "the burst climbs back with the limit")
}

// Writes that slow down cut the limit; reads, however slow, do not, nor do a few slow writes.
func TestAdaptiveLimiter_SlowWritesCut(t *testing.T) {
	a, now := testLimiter()

	for range 50 {
		a.observe(http.MethodGet, http.StatusOK, 5*time.Second)
	}
	*now = now.Add(limiterWindow)
	writes(a, 1, 10*time.Millisecond)
	assert.InDelta(t, DefaultQPS, a.current(), 0.001, "the reads are not judged")

	writes(a, limiterMinWrites-1, 5*time.Second)
	*now = now.Add(limiterWindow)
	writes(a, 1, 10*time.Millisecond)
	assert.InDelta(t, DefaultQPS, a.current(), 0.001, "too few writes to judge")

	writes(a, 20, 50*time.Millisecond)
	*now = now.Add(limiterWindow)
	writes(a, 1, 10*time.Millisecond)
	assert.InDelta(t, DefaultQPS, a.current(), 0.001, "fast writes")

	writes(a, 18, 50*time.Millisecond)
	writes(a, 2, 2*time.Second)
	*now = now.Add(limiterWindow)
	writes(a, 1, 10*time.Millisecond)
	assert.InDelta(t, DefaultQPS, a.current(), 0.001, "the 90th percentile is still fast")

	writes(a, 20, 2*time.Second)
	*now = now.Add(limiterWindow)
	writes(a, 1, 10*time.Millisecond)
	assert.InDelta(t, 20, a.current(), 0.001, "slow writes halve the limit")
}

// In a cluster whose writes are slow at their quietest, the limiter cuts only when they get three times
// slower.
func TestAdaptiveLimiter_SlowClusterBaseline(t *testing.T) {
	a, now := testLimiter()

	writes(a, 20, 600*time.Millisecond)
	*now = now.Add(limiterWindow)
	writes(a, 20, 1500*time.Millisecond)
	*now = now.Add(limiterWindow)
	writes(a, 1, 10*time.Millisecond)
	assert.InDelta(t, DefaultQPS, a.current(), 0.001, "1.5 s is under three times the 0.6 s baseline")

	writes(a, 20, 2*time.Second)
	*now = now.Add(limiterWindow)
	writes(a, 1, 10*time.Millisecond)
	assert.InDelta(t, 20, a.current(), 0.001)
}

// The transport reports every answer to the limiter but the ones of a watch.
func TestAdaptiveLimiter_Transport(t *testing.T) {
	a, _ := testLimiter()
	a.now = time.Now
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/throttled" {
			w.WriteHeader(http.StatusTooManyRequests)
		}
	}))
	defer server.Close()
	client := &http.Client{Transport: a.wrap(http.DefaultTransport)}

	get := func(path string) {
		t.Helper()
		resp, err := client.Get(server.URL + path)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
	}
	get("/throttled?watch=true")
	assert.InDelta(t, DefaultQPS, a.current(), 0.001, "a watch is left out")
	get("/ok")
	assert.InDelta(t, DefaultQPS, a.current(), 0.001)
	get("/throttled")
	assert.InDelta(t, 20, a.current(), 0.001)
}

// Every client of a configuration of the Helm client, the storage of the releases and the kube client
// alike, waits for the shared limiter and reports to it: a 429 to a read of the storage cuts the limit.
func TestLimitedConfigFlags(t *testing.T) {
	// the flags read the kubeconfig of the environment first; the controller runs without one
	kubeconfig := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.WriteFile(kubeconfig, nil, 0o600))
	t.Setenv("KUBECONFIG", kubeconfig)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()
	limiter := newAdaptiveLimiter(DefaultQPS, DefaultBurst)

	flags := limitedConfigFlags(&rest.Config{Host: server.URL}, "d8-multitenancy-manager", limiter)
	restConfig, err := flags.ToRESTConfig()
	require.NoError(t, err)
	assert.Same(t, limiter, restConfig.RateLimiter)

	clientset, err := kubernetes.NewForConfig(restConfig)
	require.NoError(t, err)
	_, err = clientset.CoreV1().Secrets("d8-multitenancy-manager").List(context.Background(), metav1.ListOptions{})
	require.Error(t, err)
	assert.InDelta(t, DefaultQPS/2, limiter.current(), 0.001)
}

func TestNewAdaptiveLimiter_DefaultsAZeroLimit(t *testing.T) {
	a := newAdaptiveLimiter(0, 0)
	assert.InDelta(t, DefaultQPS, a.current(), 0.001)
	assert.Equal(t, DefaultBurst, a.limiter.Burst())
}

// The workers share the limiter.
func TestAdaptiveLimiter_IsSafeForConcurrentUse(t *testing.T) {
	a := newAdaptiveLimiter(1000, 1000)
	var accepted atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 100 {
				if a.TryAccept() {
					accepted.Add(1)
				}
				a.observe(http.MethodPatch, http.StatusOK, time.Millisecond)
				a.observe(http.MethodGet, http.StatusTooManyRequests, time.Millisecond)
				_ = a.current()
			}
		}()
	}
	wg.Wait()
	assert.Positive(t, accepted.Load())
	assert.InDelta(t, 500, a.current(), 0.001, "one cut in the window")
}
