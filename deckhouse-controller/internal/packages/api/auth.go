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

package api

import (
	"crypto/x509"
	"fmt"
	"net/http"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/app"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/envconfig"
	auth "github.com/deckhouse/deckhouse/pkg/kube-rbac-auth"
	"github.com/deckhouse/deckhouse/pkg/log"
	metricsstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
)

// Access is the subresource of a Deployment in d8-system that grants a route; rbac-to-us.yaml binds them.
type Access struct {
	subresource string
	name        string
}

var (
	// AccessDebug grants the introspection routes and the converge status, as the kube-rbac-proxy sidecar did.
	AccessDebug = Access{subresource: "http", name: "debugSrv"}
	// AccessMetrics grants /metrics to Prometheus.
	AccessMetrics = Access{subresource: "prometheus-metrics", name: "deckhouse"}
)

// Authorizer checks the token or client certificate of a request against Kubernetes RBAC.
type Authorizer struct {
	middleware *auth.Middleware // nil when the controller API is not protected
}

// NewAuthorizer protects routes only with ProtectedControllerAPIEnabled; its client CAs come from the environment.
func NewAuthorizer(client auth.Client, metrics metricsstorage.Storage, logger *log.Logger) (*Authorizer, error) {
	if !app.ProtectedControllerAPIEnabled() {
		return &Authorizer{}, nil
	}

	middleware, err := auth.New(client, auth.Config{
		ClientCAFile:  envconfig.RBACProxyClientCAFile(),
		MetricStorage: metrics,
		Logger:        logger,
	})
	if err != nil {
		return nil, fmt.Errorf("create rbac middleware: %w", err)
	}

	return &Authorizer{middleware: middleware}, nil
}

// Enabled reports whether routes are protected; the TCP listener then serves HTTPS.
func (a *Authorizer) Enabled() bool {
	return a != nil && a.middleware != nil
}

// Require protects a route with the given access; a disabled or nil Authorizer serves it as is.
func (a *Authorizer) Require(access Access) func(http.Handler) http.Handler {
	if !a.Enabled() {
		return func(next http.Handler) http.Handler { return next }
	}

	return a.middleware.Require(access.Attributes())
}

// Attributes names the resource that a caller must be allowed to get.
func (a Access) Attributes() auth.ResourceAttributes {
	return auth.ResourceAttributes{
		Namespace:   "d8-system",
		APIGroup:    "apps",
		APIVersion:  "v1",
		Resource:    "deployments",
		Subresource: a.subresource,
		Name:        a.name,
	}
}

// ClientCAs names the accepted client CAs in the TLS handshake; nil asks for any certificate.
func (a *Authorizer) ClientCAs() *x509.CertPool {
	if !a.Enabled() {
		return nil
	}

	return a.middleware.ClientCAs()
}
