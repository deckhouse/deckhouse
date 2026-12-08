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
	"math"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/time/rate"
	"k8s.io/client-go/util/flowcontrol"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
)

const (
	// DefaultQPS and DefaultBurst are the ceiling of the requests of the Helm client, over all of its
	// configurations. An upgrade of a project sends about 30 requests; a thousand projects upgraded in
	// 20 to 30 minutes need 17 to 25 requests a second, and the ceiling leaves 1.6 to 2.4 times that.
	DefaultQPS   = 40
	DefaultBurst = 80

	// MinQPS is the floor the limiter backs off to, the client-go default the client ran with before.
	MinQPS = 5

	// limiterWindow is the window the limiter judges the latency of writes over, and the shortest
	// interval between two cuts of the limit.
	limiterWindow = 10 * time.Second
	// limiterRaiseEvery is how long the limiter waits after a cut, or after the last raise, before it
	// raises the limit by limiterStep.
	limiterRaiseEvery = 30 * time.Second
	limiterStep       = 5
	// limiterSlowWrite is the 90th percentile of the latency of writes in a window that makes the
	// limiter cut the limit, unless the writes of the cluster are slower than that at their quietest:
	// then the limit is three times the lowest 90th percentile seen. Writes pass the admission webhooks of
	// the cluster and slow down first when the API server is loaded. Reads are not judged: the history of
	// a release is a list of every release in the namespace, slow at a thousand projects whatever the load.
	limiterSlowWrite = time.Second
	// limiterMinWrites is the fewest writes in a window to judge their latency by.
	limiterMinWrites = 10
)

var (
	helmQPSLimit = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "d8_multitenancy_manager_helm_qps_limit",
		Help: "The current limit of the requests per second of the Helm client of the multitenancy-manager controller.",
	})
	helmQPSCuts = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "d8_multitenancy_manager_helm_qps_cuts_total",
		Help: "How many times the Helm client of the multitenancy-manager controller halved its limit of requests per second, by reason: throttled (the API server answered 429) or slow (the writes slowed down).",
	}, []string{"reason"})
)

func init() {
	metrics.Registry.MustRegister(helmQPSLimit, helmQPSCuts)
}

// adaptiveLimiter is the client-side limit of the requests of every configuration of the Helm client,
// set as the rest.Config.RateLimiter of each, so that the workers share one ceiling. It halves the limit
// when the API server throttles the client (429, the answer of API Priority and Fairness) or when the
// writes slow down (see limiterSlowWrite), at most once in limiterWindow and never below the floor, and
// raises it by limiterStep every limiterRaiseEvery without either, up to the ceiling. A 503 is not taken
// for throttling: discovery gets one for every aggregated API that is down, on every read. It is safe for
// concurrent use.
type adaptiveLimiter struct {
	limiter *rate.Limiter
	ceiling float64
	floor   float64
	// burstPerQPS is the burst of the configuration over its ceiling: the burst follows the limit in
	// that ratio, so a cut limit does not keep the full burst.
	burstPerQPS float64
	now         func() time.Time

	mu          sync.Mutex
	limit       float64
	windowStart time.Time
	writes      []time.Duration
	// baseline is the lowest 90th percentile of the latency of writes over a window, zero before one.
	baseline   time.Duration
	lastCut    time.Time
	lastChange time.Time
}

var _ flowcontrol.RateLimiter = (*adaptiveLimiter)(nil)

// newAdaptiveLimiter returns a limiter with the ceiling qps and the burst; a ceiling or a burst that is
// not positive is the default one, as a limit of zero would hold every request.
func newAdaptiveLimiter(qps float64, burst int) *adaptiveLimiter {
	if qps <= 0 {
		qps = DefaultQPS
	}
	if burst <= 0 {
		burst = DefaultBurst
	}
	floor := min(float64(MinQPS), qps)
	a := &adaptiveLimiter{
		limiter:     rate.NewLimiter(rate.Limit(qps), burst),
		ceiling:     qps,
		floor:       floor,
		burstPerQPS: float64(burst) / qps,
		now:         time.Now,
		limit:       qps,
	}
	helmQPSLimit.Set(qps)
	return a
}

// TryAccept implements flowcontrol.RateLimiter.
func (a *adaptiveLimiter) TryAccept() bool { return a.limiter.Allow() }

// Accept implements flowcontrol.RateLimiter.
func (a *adaptiveLimiter) Accept() { _ = a.limiter.Wait(context.Background()) }

// Stop implements flowcontrol.RateLimiter.
func (a *adaptiveLimiter) Stop() {}

// QPS implements flowcontrol.RateLimiter.
func (a *adaptiveLimiter) QPS() float32 { return float32(a.limiter.Limit()) }

// Wait implements flowcontrol.RateLimiter.
func (a *adaptiveLimiter) Wait(ctx context.Context) error { return a.limiter.Wait(ctx) }

// current is the limit now.
func (a *adaptiveLimiter) current() float64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.limit
}

// observe takes the answer of the API server to a request.
func (a *adaptiveLimiter) observe(method string, status int, took time.Duration) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	if a.windowStart.IsZero() {
		a.windowStart, a.lastChange = now, now
	}
	if now.Sub(a.windowStart) >= limiterWindow {
		a.closeWindow(now)
	}
	switch {
	case status == http.StatusTooManyRequests:
		a.cut(now, "throttled")
	case method != http.MethodGet && method != http.MethodHead:
		a.writes = append(a.writes, took)
	}
}

// closeWindow judges the latency of the writes of the window that ends and raises the limit when it is
// time; the caller holds the lock.
func (a *adaptiveLimiter) closeWindow(now time.Time) {
	if len(a.writes) >= limiterMinWrites {
		slices.Sort(a.writes)
		p90 := a.writes[(len(a.writes)*9-1)/10]
		if a.baseline == 0 || p90 < a.baseline {
			a.baseline = p90
		}
		if p90 > max(limiterSlowWrite, 3*a.baseline) {
			a.cut(now, "slow")
		}
	}
	a.writes = a.writes[:0]
	a.windowStart = now
	if a.limit < a.ceiling && now.Sub(a.lastChange) >= limiterRaiseEvery {
		a.set(min(a.limit+limiterStep, a.ceiling), now)
	}
}

// cut halves the limit, unless it did so within limiterWindow; the caller holds the lock.
func (a *adaptiveLimiter) cut(now time.Time, reason string) {
	if !a.lastCut.IsZero() && now.Sub(a.lastCut) < limiterWindow {
		return
	}
	a.lastCut = now
	helmQPSCuts.WithLabelValues(reason).Inc()
	a.set(max(a.limit/2, a.floor), now)
}

// set changes the limit; the caller holds the lock.
func (a *adaptiveLimiter) set(limit float64, now time.Time) {
	a.limit = limit
	a.lastChange = now
	a.limiter.SetLimit(rate.Limit(limit))
	// A bucket that keeps the full burst under a cut limit fills up again after a pause and fires the
	// whole burst at the API server that throttles the client.
	a.limiter.SetBurst(max(1, int(math.Round(limit*a.burstPerQPS))))
	helmQPSLimit.Set(limit)
}

// wrap returns the transport that reports the answers to the limiter. A watch is left out: it lasts as
// long as the server keeps it open.
func (a *adaptiveLimiter) wrap(next http.RoundTripper) http.RoundTripper {
	return roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		start := a.now()
		resp, err := next.RoundTrip(req)
		if err == nil && req.URL.Query().Get("watch") == "" {
			a.observe(req.Method, resp.StatusCode, a.now().Sub(start))
		}
		return resp, err
	})
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
