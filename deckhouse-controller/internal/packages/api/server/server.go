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

package server

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/leaderelection"
	certutil "k8s.io/client-go/util/cert"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/api"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/api/handlers/root"
	v1 "github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/api/handlers/root/v1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/api/server/socket"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/api/server/tcp"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/envconfig"
	auth "github.com/deckhouse/deckhouse/pkg/kube-rbac-auth"
	"github.com/deckhouse/deckhouse/pkg/log"
	metricsstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
)

const (
	// SocketPath is the Unix socket the packages API listens on (the CLI's PACKAGES_DEBUG_UNIX_SOCKET
	// default).
	SocketPath = "/tmp/deckhouse-debug.socket"

	// apiShutdownTimeout bounds how long shutdown waits for in-flight API requests.
	apiShutdownTimeout = 5 * time.Second
)

// ready reports whether the controller finished its startup converge (latched).
type ready interface {
	Ready() bool
}

// Server serves the runtime API: the private tree on the Unix socket, the public one over TCP.
type Server struct {
	tcp     *tcp.Server
	socket  *socket.Server
	workers errgroup.Group
	elector atomic.Pointer[leaderelection.LeaderElector] // set after Start, read by probe handlers
	metrics metricsstorage.Storage
	ready   ready
	logger  *log.Logger
}

// New builds both transports; nothing is bound until Start. The TCP tree is protected and served
// over HTTPS when the authorizer is enabled; the socket tree never is.
func New(metrics metricsstorage.Storage, ready ready, deps v1.Deps, restConfig *rest.Config, logger *log.Logger) (*Server, error) {
	s := &Server{
		workers: errgroup.Group{},
		metrics: metrics,
		ready:   ready,
		logger:  logger.Named("api"),
	}

	authorizer, err := newAuthorizer(restConfig, metrics, s.logger)
	if err != nil {
		return nil, err
	}

	rootDeps := root.Deps{Provider: s, Authorizer: authorizer, Logger: s.logger}
	var tlsConfig *tls.Config
	if authorizer.Enabled() {
		if tlsConfig, err = newTLSConfig(authorizer, s.logger); err != nil {
			return nil, err
		}
		if caFile := envconfig.RBACProxyServerCAFile(); caFile != "" {
			rootDeps.LeaderServerCAs, err = certutil.NewPool(caFile)
			if err != nil {
				return nil, fmt.Errorf("load leader's serving CA: %w", err)
			}
		}
	}

	s.socket = socket.NewServer(SocketPath, root.NewPrivateHandler(deps, rootDeps), logger)
	s.tcp = tcp.NewServer(envconfig.ListenAddress(), envconfig.ListenPort(), root.NewPublicHandler(deps, rootDeps), tlsConfig, logger)

	return s, nil
}

// newAuthorizer reviews access with its own client, so authentication does not spend the controller's request budget.
func newAuthorizer(restConfig *rest.Config, metrics metricsstorage.Storage, logger *log.Logger) (*api.Authorizer, error) {
	reviewConfig := rest.CopyConfig(restConfig)
	reviewConfig.RateLimiter = nil
	reviewConfig.QPS = rest.DefaultQPS
	reviewConfig.Burst = rest.DefaultBurst
	reviewConfig.UserAgent = "deckhouse-controller/api"

	client, err := kubernetes.NewForConfig(reviewConfig)
	if err != nil {
		return nil, fmt.Errorf("create review client: %w", err)
	}

	return api.NewAuthorizer(client, metrics, logger)
}

// newTLSConfig serves the mounted certificate, reread when it changes, and names the accepted client CAs.
func newTLSConfig(authorizer *api.Authorizer, logger *log.Logger) (*tls.Config, error) {
	cert, key := envconfig.RBACProxyTLSCertFile(), envconfig.RBACProxyTLSKeyFile()
	if cert == "" || key == "" {
		return nil, errors.New("protected api requires a serving certificate and key")
	}

	tlsConfig, err := auth.NewTLSConfig(auth.ServerConfig{
		CertFile:  cert,
		KeyFile:   key,
		ClientCAs: authorizer.ClientCAs,
		Logger:    logger,
	})
	if err != nil {
		return nil, fmt.Errorf("load serving certificate: %w", err)
	}

	return tlsConfig, nil
}

// NewSocketOnly builds the private tree on the Unix socket at socketPath and no TCP listener, for a
// process whose metrics and probes another server owns (addon-operator). Without metrics and an
// elector, /metrics answers 404 and /readyz reports ready's own answer.
func NewSocketOnly(socketPath string, ready ready, deps v1.Deps, logger *log.Logger) *Server {
	s := &Server{
		workers: errgroup.Group{},
		ready:   ready,
		logger:  logger.Named("api"),
	}

	s.socket = socket.NewServer(socketPath, root.NewPrivateHandler(deps, root.Deps{Provider: s, Logger: s.logger}), logger)

	return s
}

// GetMetrics returns the metrics storage for this server.
func (s *Server) GetMetrics() metricsstorage.Storage {
	return s.metrics
}

// Ready reports whether the controller finished its startup converge.
func (s *Server) Ready() bool {
	return s.ready.Ready()
}

// GetElector returns the leader elector for this server.
func (s *Server) GetElector() *leaderelection.LeaderElector {
	return s.elector.Load()
}

// SetElector sets the leader elector for this server.
func (s *Server) SetElector(elector *leaderelection.LeaderElector) {
	s.elector.Store(elector)
}

// Start binds the socket and the TCP listener, then watches the serve loops; only a bind failure is returned.
func (s *Server) Start() error {
	if err := s.socket.Start(); err != nil {
		return fmt.Errorf("start socket server: %w", err)
	}

	s.workers.Go(s.socket.Wait)

	if s.tcp == nil {
		go s.watchAPIServers()

		return nil
	}

	if err := s.tcp.Start(); err != nil {
		return fmt.Errorf("start tcp server: %w", err)
	}

	s.workers.Go(s.tcp.Wait)

	go s.watchAPIServers()

	return nil
}

// watchAPIServers reports the first listener that stops on its own. Losing an
// introspection listener does not take the controller down: the packages keep
// converging, only the API is gone until the process restarts.
func (s *Server) watchAPIServers() {
	if err := s.workers.Wait(); err != nil {
		s.logger.Error("api server stopped serving", log.Err(err))
	}
}

// Stop closes both listeners and waits for their serve loops to
// finish; closing the socket unlinks its file.
func (s *Server) Stop() error {
	ctx, cancel := context.WithTimeout(context.Background(), apiShutdownTimeout)
	defer cancel()
	err := s.socket.Shutdown(ctx)
	if s.tcp != nil {
		err = errors.Join(err, s.tcp.Shutdown(ctx))
	}

	return errors.Join(err, s.workers.Wait())
}
