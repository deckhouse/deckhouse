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

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/go-logr/logr"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	_ "k8s.io/client-go/plugin/pkg/client/auth"
	"k8s.io/component-base/logs"
	logsv1 "k8s.io/component-base/logs/api/v1"
	_ "k8s.io/component-base/logs/json/register"
	"k8s.io/klog/v2"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	ctrlwebhook "sigs.k8s.io/controller-runtime/pkg/webhook"

	bootstrapv1alpha1 "github.com/deckhouse/node-controller/api/bootstrap.deckhouse.io/v1alpha1"
	capiv1beta2 "github.com/deckhouse/node-controller/api/cluster.x-k8s.io/v1beta2"
	deckhousev1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	deckhousev1alpha1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1alpha1"
	deckhousev1alpha2 "github.com/deckhouse/node-controller/api/deckhouse.io/v1alpha2"
	internalv1alpha1 "github.com/deckhouse/node-controller/api/internal.deckhouse.io/v1alpha1"
	mcmv1alpha1 "github.com/deckhouse/node-controller/api/machine.sapcloud.io/v1alpha1"
	"github.com/deckhouse/node-controller/internal/apiserver"
	"github.com/deckhouse/node-controller/internal/cloudprovider"
	"github.com/deckhouse/node-controller/internal/common"
	"github.com/deckhouse/node-controller/internal/controller/crdmigration"
	"github.com/deckhouse/node-controller/internal/controller/nodebootstrap"
	cachemetrics "github.com/deckhouse/node-controller/internal/metrics/cache"
	"github.com/deckhouse/node-controller/internal/register"
	_ "github.com/deckhouse/node-controller/internal/register/controllers"
	"github.com/deckhouse/node-controller/internal/webhook"
	"github.com/deckhouse/node-controller/internal/webhook/moduleconfig/systemnetwork"
)

var (
	scheme     = runtime.NewScheme()
	logOptions = logs.NewOptions()
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(apiextensionsv1.AddToScheme(scheme))
	utilruntime.Must(capiv1beta2.AddToScheme(scheme))
	utilruntime.Must(deckhousev1.AddToScheme(scheme))
	utilruntime.Must(deckhousev1alpha1.AddToScheme(scheme))
	utilruntime.Must(deckhousev1alpha2.AddToScheme(scheme))
	utilruntime.Must(internalv1alpha1.AddToScheme(scheme))
	utilruntime.Must(bootstrapv1alpha1.AddToScheme(scheme))
	utilruntime.Must(mcmv1alpha1.AddToScheme(scheme))
	cloudprovider.AddInfraProviderToScheme(scheme)
	//+kubebuilder:scaffold:scheme
}

func main() {
	var metricsAddr string
	var probeAddr string
	var webhookPort int
	var disabledControllers string
	var maxConcurrentReconcilesRaw string
	var leaderElect bool

	flag.StringVar(&metricsAddr, "metrics-bind-address", ":4291", "The address the metric endpoint binds to.")
	flag.StringVar(&probeAddr, "health-probe-bind-address", ":4292", "The address the probe endpoint binds to.")
	flag.IntVar(&webhookPort, "webhook-port", 4290, "The port the webhook server binds to.")
	flag.StringVar(&logOptions.Format, "logging-format", logOptions.Format, "Logging format (text or json)")
	flag.StringVar(&disabledControllers, "disable-controllers", "", "Comma-separated list of controllers to disable")
	flag.StringVar(&maxConcurrentReconcilesRaw, "max-concurrent-reconciles", "10", "Maximum number of concurrent reconciles per controller. Format: N or N,controller1=M,controller2=K")
	flag.BoolVar(&leaderElect, "leader-elect", false, "Enable leader election for controller manager")

	logs.AddGoFlags(flag.CommandLine)

	flag.Parse()
	ctrl.SetLogger(klog.Background())
	setupLog := ctrl.Log.WithName("setup")

	if err := logsv1.ValidateAndApply(logOptions, nil); err != nil {
		setupLog.Error(err, "unable to validate and apply log options")
		os.Exit(1)
	}

	cfg := ctrl.GetConfigOrDie()
	ctx := ctrl.SetupSignalHandler()

	setupLog.Info("ensuring CAPI CRDs")
	directClient, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		setupLog.Error(err, "unable to create direct client for CRD migration")
		os.Exit(1)
	}
	if err := crdmigration.EnsureCRDs(ctx, directClient); err != nil {
		setupLog.Error(err, "unable to ensure CAPI CRDs")
		os.Exit(1)
	}

	// Before the manager: its typed cache cannot list a NodeConfig this has not rewritten.
	setupLog.Info("migrating NodeConfigs written before the contract freeze")
	if err := crdmigration.MigrateNodeConfigs(ctx, directClient); err != nil {
		setupLog.Error(err, "unable to migrate NodeConfigs")
		os.Exit(1)
	}

	cacheOpts, clientOpts := common.CacheOptions()
	clientOpts.Cache.DisableFor = append(clientOpts.Cache.DisableFor, webhook.DisableFor()...)

	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme: scheme,
		WebhookServer: ctrlwebhook.NewServer(ctrlwebhook.Options{
			Port: webhookPort,
		}),
		Metrics: metricsserver.Options{
			BindAddress:    metricsAddr,
			SecureServing:  true,
			FilterProvider: metricsAuthFilterProvider,
		},
		HealthProbeBindAddress: probeAddr,
		Cache:                  cacheOpts,
		Client:                 clientOpts,

		LeaderElection:          leaderElect,
		LeaderElectionID:        "node-controller.deckhouse.io",
		LeaderElectionNamespace: os.Getenv("POD_NAMESPACE"),
	})
	if err != nil {
		setupLog.Error(err, "unable to start manager")
		os.Exit(1)
	}

	instrumentedClient := &cachemetrics.InstrumentedClient{
		Client: mgr.GetClient(),
	}

	if err = mgr.Add(cachemetrics.NewCollector(instrumentedClient)); err != nil {
		setupLog.Error(err, "unable to add cache metrics collector")
		os.Exit(1)
	}

	if err = webhook.SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to setup webhooks")
		os.Exit(1)
	}
	systemnetwork.Register(mgr)

	if err = mgr.Add(manager.RunnableFunc(func(ctx context.Context) error {
		crdmigration.RetrySystemTypeMigration(ctx, mgr.GetClient(), setupLog, 10*time.Second)
		return nil
	})); err != nil {
		setupLog.Error(err, "unable to add the systemType migration")
		os.Exit(1)
	}

	defaultMaxConcurrent, perControllerMaxConcurrent, err := parseMaxConcurrentReconciles(maxConcurrentReconcilesRaw)
	if err != nil {
		setupLog.Error(err, "invalid --max-concurrent-reconciles value, falling back to defaults")
		defaultMaxConcurrent = defaultMaxConcurrentReconciles
		perControllerMaxConcurrent = nil
	}
	setupLog.V(1).Info("max-concurrent-reconciles parsed", "default", defaultMaxConcurrent, "perController", perControllerMaxConcurrent)

	if err = register.SetupAll(ctx, mgr, instrumentedClient, disabledControllers, defaultMaxConcurrent, perControllerMaxConcurrent); err != nil {
		setupLog.Error(err, "unable to setup controllers")
		os.Exit(1)
	}

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up health check")
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up ready check")
		os.Exit(1)
	}

	// The aggregated API server has its own handler chain, so it cannot share the
	// webhook port. It runs on every replica: the Service load balances over all of
	// them, so it must not be tied to leader election.
	// The client is the uncached one: the API server starts before the manager,
	// so nothing here may wait on its cache.
	serving := make(chan struct{})
	go serveAggregatedAPI(ctx, setupLog, apiserver.Options{
		BindPort: apiserverPort,
		CertFile: webhookCertDir + "/tls.crt",
		KeyFile:  webhookCertDir + "/tls.key",
		Storage:  nodebootstrap.NewTemplateStorage(directClient),
		Serving:  serving,
	})
	if err := mgr.AddReadyzCheck("aggregated-api", aggregatedAPIReady(serving, aggregatedAPIStartupGrace)); err != nil {
		setupLog.Error(err, "unable to set up the aggregated API ready check")
		os.Exit(1)
	}

	setupLog.Info("starting manager")
	if err := mgr.Start(ctx); err != nil {
		setupLog.Error(err, "problem running manager")
		os.Exit(1)
	}
}

// serveAggregatedAPI serves the templates API until ctx is done. Its death is
// fatal: this replica answers the probe and stays in the Endpoints the APIService
// points at, so a pod that outlives its API server fails discovery cluster-wide.
func serveAggregatedAPI(ctx context.Context, log logr.Logger, opts apiserver.Options) {
	if err := apiserver.Run(ctx, opts); err != nil {
		log.Error(err, "problem running aggregated API server")
		os.Exit(1)
	}
}

// aggregatedAPIReady keeps the replica out of the Endpoints the APIService
// routes to until its aggregated API server answers: kube-aggregator marks the
// APIService Unavailable on a refused connection, and full discovery then fails
// for every client in the cluster, immutable nodes or none.
//
// The gate ends with grace. The same Endpoints carry the failurePolicy:Fail
// webhooks, a non-HA cluster runs one replica, and the config retry behind that
// channel has no cap: a gate with no end turns an API server that cannot start
// into a cluster that refuses every NodeGroup write, with nothing to restart.
func aggregatedAPIReady(serving <-chan struct{}, grace time.Duration) healthz.Checker {
	deadline := time.Now().Add(grace)
	return func(*http.Request) error {
		select {
		case <-serving:
			return nil
		default:
		}
		if time.Now().After(deadline) {
			return nil
		}
		return errors.New("the aggregated API server is not answering yet")
	}
}

// webhookCertDir is the controller-runtime default, mounted from Secret/node-controller-webhook-tls.
const webhookCertDir = "/tmp/k8s-webhook-server/serving-certs"

// apiserverPort is the port the aggregated API server binds to; the Service,
// the container port and the APIService all name it.
const apiserverPort = 4293

// aggregatedAPIStartupGrace bounds the readiness gate above. A healthy start
// needs one kube-apiserver read; past this the replica serves its webhooks with
// the aggregated API still down, which is by far the smaller outage.
const aggregatedAPIStartupGrace = time.Minute

const defaultMaxConcurrentReconciles = 10

// parseMaxConcurrentReconciles parses the --max-concurrent-reconciles flag value.
// Supported formats:
//   - "N" — global default for all controllers (e.g. "10")
//   - "controller1=N,controller2=M" — per-controller values, global default is 10
//   - "N,controller1=M" — global default N with per-controller overrides
func parseMaxConcurrentReconciles(raw string) (int, map[string]int, error) {
	globalDefault := defaultMaxConcurrentReconciles
	perController := make(map[string]int)

	parts := strings.Split(raw, ",")
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}

		if k, v, ok := strings.Cut(part, "="); ok {
			name := strings.TrimSpace(k)
			valStr := strings.TrimSpace(v)
			val, err := strconv.Atoi(valStr)
			if err != nil {
				return 0, nil, fmt.Errorf("invalid value for controller %q: %q", name, valStr)
			}
			if val < 1 {
				return 0, nil, fmt.Errorf("max-concurrent-reconciles for controller %q must be >= 1, got %d", name, val)
			}
			perController[name] = val
		} else {
			val, err := strconv.Atoi(part)
			if err != nil {
				return 0, nil, fmt.Errorf("invalid max-concurrent-reconciles value: %q", part)
			}
			if val < 1 {
				return 0, nil, fmt.Errorf("max-concurrent-reconciles must be >= 1, got %d", val)
			}
			globalDefault = val
		}
	}

	return globalDefault, perController, nil
}
