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

package leaderreadiness

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"sync"
	"time"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/rbacproxy"
)

const (
	// RBACProxyCAFile contains the public CA mounted from kube-rbac-proxy-ca.crt.
	RBACProxyCAFile = "/etc/deckhouse/kube-rbac-proxy/ca.crt"

	// RBACProxyServerName is the name in the serving certificate of port 4204.
	// The connection address comes from the leader's Lease identity.
	RBACProxyServerName = "deckhouse-kube-rbac-proxy.d8-system.svc"
)

// Checker probes the leader using the transport available in its Pod template.
// A Checker can be used concurrently by readiness handlers.
type Checker struct {
	client *http.Client
	scheme string
	port   string
	path   string

	// caFile and tlsConfig are set only for the protected API.
	caFile    string
	tlsConfig *tls.Config
	// caMu guards the one-time load of caFile into tlsConfig.
	caMu     sync.Mutex
	caLoaded bool
}

// New selects the leader's readiness endpoint:
// - direct HTTP: the operator's port and /readyz; no CA file is needed.
// - protected API: HTTPS on 4204/controller/readyz, verified with caFile.
// The CA is read on the first check, so a replica that never checks the leader
// starts without the file. A loaded CA is kept: a changed CA requires a new Checker.
func New(viaRBACProxy bool, directPort string, caFile string) *Checker {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	// Leader probes stay inside the cluster and carry no client credentials.
	transport.Proxy = nil

	checker := &Checker{
		client: &http.Client{
			Transport: transport,
			Timeout:   3 * time.Second,
			// Only the selected endpoint may report the leader as ready.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		scheme: "http",
		port:   directPort,
		path:   "/readyz",
	}
	if !viaRBACProxy {
		return checker
	}

	checker.caFile = caFile
	checker.tlsConfig = &tls.Config{
		ServerName: RBACProxyServerName,
		MinVersion: tls.VersionTLS12,
	}
	transport.TLSClientConfig = checker.tlsConfig
	checker.scheme = "https"
	checker.port = rbacproxy.Port
	checker.path = rbacproxy.ReadinessPath

	return checker
}

// loadCA gives the HTTPS client its trusted CA before the first request.
// A failed load is retried on the next check.
func (c *Checker) loadCA() error {
	if c.tlsConfig == nil {
		return nil
	}

	c.caMu.Lock()
	defer c.caMu.Unlock()
	if c.caLoaded {
		return nil
	}

	caPEM, err := os.ReadFile(c.caFile)
	if err != nil {
		return fmt.Errorf("read kube-rbac-proxy CA: %w", err)
	}

	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(caPEM) {
		return fmt.Errorf("kube-rbac-proxy CA file %q contains no certificates", c.caFile)
	}

	c.tlsConfig.RootCAs = roots
	c.caLoaded = true

	return nil
}

// Check returns nil only when the leader responds with HTTP 200.
// A failed HTTPS probe never falls back to the direct HTTP endpoint.
// Without a usable CA the leader is not contacted.
func (c *Checker) Check(ctx context.Context, leader string) error {
	if leader == "" {
		return fmt.Errorf("leader identity is empty")
	}
	if err := c.loadCA(); err != nil {
		return err
	}

	endpoint := url.URL{
		Scheme: c.scheme,
		Host:   net.JoinHostPort(leader, c.port),
		Path:   c.path,
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return fmt.Errorf("create leader readiness request: %w", err)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("check leader readiness: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("leader readiness returned HTTP %d", resp.StatusCode)
	}

	return nil
}
