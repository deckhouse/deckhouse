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
	"fmt"
	"log/slog"
	"net/http"

	"k8s.io/client-go/kubernetes"

	kuberbacauth "github.com/deckhouse/deckhouse/pkg/kube-rbac-auth"
)

func newProxyHandler(client kubernetes.Interface, cfg Config, logger *slog.Logger) (http.Handler, error) {
	// The upstreams listen on loopback: the cluster HTTP proxy must not see these requests.
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil

	routes := cfg.routes()
	mux := http.NewServeMux()
	rules := make([]kuberbacauth.Rule, 0, len(routes))
	var controllerAPI http.Handler
	for _, r := range routes {
		proxy := newReverseProxy(r, transport, logger)
		if r.path == controllerAPIPath {
			controllerAPI = proxy
		}
		mux.Handle(r.path, proxy)
		rules = append(rules, kuberbacauth.Rule{Path: r.path, ResourceAttributes: r.access})
	}

	authConfig := kuberbacauth.Config{
		Rules:         rules,
		ClientCAFile:  cfg.ClientCAFile,
		Logger:        logger,
		MetricStorage: cfg.MetricStorage,
	}
	var handler http.Handler = mux
	if controllerAPI != nil {
		authConfig.ExcludePaths = publicProbePaths
		handler = routeProbesToController(mux, controllerAPI)
	}

	auth, err := kuberbacauth.New(client, authConfig)
	if err != nil {
		return nil, fmt.Errorf("set up authentication: %w", err)
	}
	return auth.Handler(handler), nil
}
