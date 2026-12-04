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

package main

import (
	"context"
	"log/slog"
	"net"
	"time"

	"k8s.io/client-go/rest"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/app"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/rbacproxy"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/envconfig"
	"github.com/deckhouse/deckhouse/pkg/log"
	metricsstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
)

// rbacProxyRestartDelay is the pause before a failed RBAC proxy is started again.
const rbacProxyRestartDelay = 10 * time.Second

// startRBACProxy serves the debug server and, with the protected controller API,
// the controller API on the node address. It does nothing in a Pod that still runs
// the kube-rbac-proxy sidecar: such a Pod template does not set the listen address,
// and the port belongs to the sidecar.
func startRBACProxy(ctx context.Context, kubeConfig *rest.Config, controllerAPIPort, debugServerAddress string, metricStorage metricsstorage.Storage, logger *log.Logger) {
	listenHost := envconfig.RBACProxyListenAddress()
	if listenHost == "" {
		return
	}

	cfg := rbacproxy.Config{
		ListenHost:         listenHost,
		TLSCertFile:        envconfig.RBACProxyTLSCertFile(),
		TLSKeyFile:         envconfig.RBACProxyTLSKeyFile(),
		ClientCAFile:       envconfig.RBACProxyClientCAFile(),
		DebugServerAddress: debugServerAddress,
		MetricStorage:      metricStorage,
	}
	if app.ProtectedControllerAPIEnabled() {
		cfg.ControllerAPIAddress = net.JoinHostPort("127.0.0.1", controllerAPIPort)
	}

	proxyLogger := logger.Named("rbac-proxy")
	go func() {
		// A failed proxy must not stop the controller: the controller may be the one
		// to repair the cause, for example by reissuing the serving certificate.
		for {
			err := rbacproxy.Run(ctx, kubeConfig, cfg, slog.New(proxyLogger.Handler()))
			if ctx.Err() != nil {
				return
			}
			proxyLogger.Error("RBAC proxy stopped, starting it again", log.Err(err))

			select {
			case <-ctx.Done():
				return
			case <-time.After(rbacProxyRestartDelay):
			}
		}
	}()
}
