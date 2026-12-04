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

// Package rbacproxy serves the controller API and debug server over HTTPS on the node address.
// Kubernetes RBAC protects the routes. Health and readiness probes accept unauthenticated requests.
package rbacproxy

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	kuberbacauth "github.com/deckhouse/deckhouse/pkg/kube-rbac-auth"
	metricsstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
)

// Port is the HTTPS port that clients and standby replicas connect to.
const Port = "4204"

// The request budget of the proxy's own API client, the client-go defaults.
// It is separate from the controller's budget: a flood of requests with unknown
// tokens must not delay the controller's own calls to the API server.
const (
	kubeClientQPS   = 5
	kubeClientBurst = 10
)

// Config describes the proxy of one controller instance.
type Config struct {
	// ListenHost is the address to bind to, usually the node IP. The port is Port.
	ListenHost string

	// TLSCertFile and TLSKeyFile hold the serving certificate. They are reread when they change.
	TLSCertFile string
	TLSKeyFile  string

	// ClientCAFile is a PEM bundle of the CAs that sign client certificates.
	// Empty means authentication by token only.
	ClientCAFile string

	// ControllerAPIAddress is the loopback address of the controller API.
	// Empty leaves the controller API out of the proxy: clients reach it directly.
	ControllerAPIAddress string

	// DebugServerAddress is the loopback address of the debug server.
	// Empty leaves the debug server out of the proxy.
	DebugServerAddress string

	// MetricStorage receives the counters of checked requests and of reviews sent to the API server.
	// Nil keeps them out of the controller metrics.
	MetricStorage metricsstorage.Storage
}

func (c Config) validate() error {
	switch {
	case c.ListenHost == "":
		return errors.New("listen host is required")
	case c.TLSCertFile == "" || c.TLSKeyFile == "":
		return errors.New("TLS certificate and key files are required")
	case c.ControllerAPIAddress == "" && c.DebugServerAddress == "":
		return errors.New("an upstream is required: the controller API or the debug server")
	}
	return nil
}

// Run serves until ctx is done. It talks to the API server with a client of its own, built from kubeConfig.
func Run(ctx context.Context, kubeConfig *rest.Config, cfg Config, logger *slog.Logger) error {
	if err := cfg.validate(); err != nil {
		return fmt.Errorf("invalid config: %w", err)
	}

	client, err := newKubeClient(kubeConfig)
	if err != nil {
		return fmt.Errorf("create the Kubernetes client: %w", err)
	}

	handler, err := newProxyHandler(client, cfg, logger)
	if err != nil {
		return err
	}

	return kuberbacauth.ListenAndServeTLS(ctx, kuberbacauth.ServerConfig{
		Address:  net.JoinHostPort(cfg.ListenHost, Port),
		Handler:  handler,
		CertFile: cfg.TLSCertFile,
		KeyFile:  cfg.TLSKeyFile,
		Logger:   logger,
	})
}

func newKubeClient(base *rest.Config) (kubernetes.Interface, error) {
	cfg := rest.CopyConfig(base)
	cfg.QPS = kubeClientQPS
	cfg.Burst = kubeClientBurst
	// A limiter shared with the controller would defeat the separate budget.
	cfg.RateLimiter = nil
	cfg.UserAgent = "deckhouse-controller/rbac-proxy"
	return kubernetes.NewForConfig(cfg)
}
