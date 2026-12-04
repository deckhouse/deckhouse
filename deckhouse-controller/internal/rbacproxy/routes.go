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
	"errors"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"strings"

	kuberbacauth "github.com/deckhouse/deckhouse/pkg/kube-rbac-auth"
)

const controllerAPIPath = "/controller/"

// route sends the requests of one path to an upstream after an access check.
type route struct {
	// path is an http.ServeMux pattern: "/a" matches only itself, "/a/" matches the whole subtree.
	path string
	// upstreamAddress is the host and port of the upstream.
	upstreamAddress string
	// upstreamPath replaces the whole path of an exact route and the matched prefix of a subtree route.
	upstreamPath string
	// access is the resource a client must be allowed to use.
	access kuberbacauth.ResourceAttributes
}

func (c Config) routes() []route {
	debugAccess := deploymentAccess("http", "debugSrv")
	metricsAccess := deploymentAccess("prometheus-metrics", "deckhouse")

	routes := make([]route, 0, 5)
	if c.DebugServerAddress != "" {
		routes = append(routes,
			route{path: "/", upstreamAddress: c.DebugServerAddress, upstreamPath: "/", access: debugAccess},
		)
	}
	if c.ControllerAPIAddress != "" {
		routes = append(routes,
			route{path: "/controller/metrics", upstreamAddress: c.ControllerAPIAddress, upstreamPath: "/metrics", access: metricsAccess},
			route{path: "/controller/metrics/hooks", upstreamAddress: c.ControllerAPIAddress, upstreamPath: "/metrics/hooks", access: metricsAccess},
			route{path: "/controller/converge", upstreamAddress: c.ControllerAPIAddress, upstreamPath: "/status/converge", access: deploymentAccess("converge", "deckhouse")},
			route{path: controllerAPIPath, upstreamAddress: c.ControllerAPIAddress, upstreamPath: "/", access: debugAccess},
		)
	}
	return routes
}

// deploymentAccess names a subresource of a Deployment in d8-system.
// The roles of Prometheus, Upmeter and administrators grant access by these names.
func deploymentAccess(subresource, name string) kuberbacauth.ResourceAttributes {
	return kuberbacauth.ResourceAttributes{
		Namespace:   "d8-system",
		APIGroup:    "apps",
		APIVersion:  "v1",
		Resource:    "deployments",
		Subresource: subresource,
		Name:        name,
	}
}

func newReverseProxy(r route, transport http.RoundTripper, logger *slog.Logger) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Rewrite: func(req *httputil.ProxyRequest) {
			req.Out.URL.Scheme = "http"
			req.Out.URL.Host = r.upstreamAddress
			req.Out.URL.Path = r.upstreamPathFor(req.In.URL.Path)
			req.Out.URL.RawPath = ""
			req.SetXForwarded()
		},
		Transport: transport,
		ErrorHandler: func(w http.ResponseWriter, req *http.Request, err error) {
			level := slog.LevelError
			// The client gave up. Kubelet probes and Prometheus scrapes do so on their timeouts.
			if errors.Is(err, context.Canceled) {
				level = slog.LevelDebug
			}
			logger.Log(
				req.Context(),
				level,
				"request to the upstream failed",
				slog.String("path", req.URL.Path),
				slog.String("error", err.Error()),
			)
			w.WriteHeader(http.StatusBadGateway)
		},
		ErrorLog: slog.NewLogLogger(logger.Handler(), slog.LevelDebug),
	}
}

// Exact routes use the configured upstream path. Subtree routes append the unmatched suffix.
func (r route) upstreamPathFor(requestPath string) string {
	if !strings.HasSuffix(r.path, "/") {
		return r.upstreamPath
	}
	return r.upstreamPath + strings.TrimPrefix(requestPath, r.path)
}
