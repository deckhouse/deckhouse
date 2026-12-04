// Copyright 2023 Flant JSC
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
	"crypto/tls"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	addonoperator "github.com/flant/addon-operator/pkg/addon-operator"
	admetrics "github.com/flant/addon-operator/pkg/metrics"
	"github.com/flant/shell-operator/pkg/executor"
	shmetrics "github.com/flant/shell-operator/pkg/metrics"
	"github.com/shirou/gopsutil/v3/process"
	"github.com/spf13/cobra"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	sdkresource "go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.30.0"
	"google.golang.org/grpc/credentials"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/leaderelection"
	"k8s.io/client-go/tools/leaderelection/resourcelock"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/app"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/hookcache"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/leaderreadiness"
	apiv1 "github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/api/handlers/root/v1"
	apiserver "github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/api/server"
	d8apis "github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/controller"
	debugserver "github.com/deckhouse/deckhouse/deckhouse-controller/pkg/debug-server"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/envconfig"
	d8requirements "github.com/deckhouse/deckhouse/go_lib/dependency/requirements"
	"github.com/deckhouse/deckhouse/pkg/log"
	metricsstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
)

const (
	deckhouseControllerBinaryPath         = "/usr/bin/deckhouse-controller"
	deckhouseControllerWithCapsBinaryPath = "/usr/bin/caps-deckhouse-controller"

	// Leader-election lease for the deckhouse-controller HA lock.
	// Durations are in seconds to match the leaderelection API call sites.
	leaseName       = "deckhouse-leader-election"
	leaseDuration   = 35
	renewalDeadline = 30
	retryPeriod     = 10
)

type reaperMutex struct {
	sync.Mutex
	scheduled bool
}

func (r *reaperMutex) Release() {
	r.Lock()
	r.scheduled = false
	r.Unlock()
}

func start(logger *log.Logger, cfg *app.Config) func(cmd *cobra.Command, args []string) error {
	return func(cmd *cobra.Command, _ []string) error {
		// flags are parsed by now; a start failure is not a usage error
		cmd.SilenceUsage = true

		if os.Getenv(envconfig.EnvSkipEntrypoint) != "true" {
			if err := entrypoint(logger); err != nil {
				logger.Error("entrypoint run", log.Err(err))
				os.Exit(1)
			}
		}

		// addon-operator prints its own startup banner via its AppStartMessage.
		app.SetAppStartMessage(version())
		app.SetKubeClientFieldManager("deckhouse-hook")

		ctx := context.Background()

		metricsStorage := metricsstorage.NewMetricStorage(
			metricsstorage.WithLogger(logger.Named("metric-storage")),
		)

		hookMetricStorage := metricsstorage.NewMetricStorage(
			metricsstorage.WithNewRegistry(),
			metricsstorage.WithLogger(logger.Named("hook-metric-storage")),
		)

		// Initialize metric names with the configured prefix
		shmetrics.InitMetrics(cfg.App.PrometheusMetricsPrefix)
		// Initialize addon-operator specific metrics
		admetrics.InitMetrics(cfg.App.PrometheusMetricsPrefix)

		leaderChecker := leaderreadiness.New(
			app.ProtectedControllerAPIEnabled(),
			cfg.App.ListenPort,
			leaderreadiness.RBACProxyCAFile,
		)

		// Hand the fully-built *Config to addon-operator via WithConfig: it
		// then calls addon-operator's ApplyConfig internally to populate its
		// package globals and projects the relevant subset onto shell-operator's
		// *Config (kube clients, listen addr, metric prefix), so no env vars
		// are re-parsed downstream. See deckhouse-controller/pkg/envconfig.
		operator := addonoperator.NewAddonOperator(ctx, metricsStorage, hookMetricStorage,
			addonoperator.WithConfig(cfg),
			addonoperator.WithLogger(logger.Named("addon-operator")),
			addonoperator.WithObjectTransform(hookcache.StripUnusedFields),
			addonoperator.WithLeaderReadinessCheck(leaderChecker.Check),
		)

		operator.StartAPIServer()
		startRBACProxy(ctx, operator.KubeClient().RestConfig(), cfg.App.ListenPort, cfg.Debug.HTTPServerAddr, metricsStorage, logger)

		if !enabledHA(logger) {
			return run(ctx, operator, logger)
		}

		logger.Info("deckhouse starts in HA mode")
		return runWithLeaderElection(ctx, operator, logger)
	}
}

func entrypoint(logger *log.Logger) error {
	possibleBundles := []string{"Default", "Minimal", "Managed"}
	bundleEnvValue, found := os.LookupEnv(envconfig.EnvBundle)
	if !found || len(bundleEnvValue) == 0 {
		bundleEnvValue = "Default"
	}

	if !slices.Contains(possibleBundles, bundleEnvValue) {
		logger.Fatal(fmt.Sprintf("Deckhouse bundle %q doesn't exist! -- Possible bundles: %s", bundleEnvValue, strings.Join(possibleBundles, ", ")))
	}

	chrootDirEnvValue, found := os.LookupEnv(envconfig.EnvShellChrootDir)
	if found && len(chrootDirEnvValue) > 0 {
		chrootedTmpDirPath := filepath.Join(chrootDirEnvValue, app.DefaultTempDir)
		if err := os.MkdirAll(chrootedTmpDirPath, 0o750); err != nil {
			return fmt.Errorf("create chroot dir: %w", err)
		}

		if _, err := os.Stat(app.DefaultTempDir); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				if err := os.Symlink(chrootedTmpDirPath, app.DefaultTempDir); err != nil {
					return fmt.Errorf("create tmp directory symlink: %w", err)
				}
			} else {
				return fmt.Errorf("stat tmp directory symlink: %w", err)
			}
		}
	}

	modulesDirEnvValue, found := os.LookupEnv(envconfig.EnvModulesDir)
	if !found || len(modulesDirEnvValue) == 0 {
		return fmt.Errorf("%q env not set", envconfig.EnvModulesDir)
	}

	coreModulesDir := strings.Split(modulesDirEnvValue, ":")[0]
	bundelValuesFilePath := filepath.Join(coreModulesDir, fmt.Sprintf("values-%s.yaml", strings.ToLower(bundleEnvValue)))
	bytes, err := os.ReadFile(bundelValuesFilePath)
	if err != nil {
		return fmt.Errorf("read bundle values file: %w", err)
	}

	if err := os.WriteFile("/tmp/values.yaml", bytes, 0o644); err != nil {
		return fmt.Errorf("write values file: %w", err)
	}

	logger.Info(fmt.Sprintf("-- Starting Deckhouse using %q $bundle --", bundleEnvValue))

	return nil
}

func runWithLeaderElection(ctx context.Context, operator *addonoperator.AddonOperator, logger *log.Logger) error {
	identity, err := buildIdentity(logger)
	if err != nil {
		return fmt.Errorf("build identity: %w", err)
	}

	elector, err := leaderelection.NewLeaderElector(leaderelection.LeaderElectionConfig{
		// Create a leaderElectionConfig for leader election
		Lock: &resourcelock.LeaseLock{
			LeaseMeta: metav1.ObjectMeta{
				Name:      leaseName,
				Namespace: app.NamespaceDeckhouse,
			},
			Client: operator.KubeClient().CoordinationV1(),
			LockConfig: resourcelock.ResourceLockConfig{
				Identity: identity,
			},
		},
		LeaseDuration: time.Duration(leaseDuration) * time.Second,
		RenewDeadline: time.Duration(renewalDeadline) * time.Second,
		RetryPeriod:   time.Duration(retryPeriod) * time.Second,
		Callbacks: leaderelection.LeaderCallbacks{
			OnStartedLeading: func(ctx context.Context) {
				if err := run(ctx, operator, logger); err != nil {
					operator.Logger.Info("run", log.Err(err))
					os.Exit(1)
				}
			},
			OnStoppedLeading: func() {
				operator.Logger.Info("restart because the leadership was handed over")
				operator.Stop()
				os.Exit(0)
			},
		},
		ReleaseOnCancel: true,
	})
	if err != nil {
		return fmt.Errorf("create leader elector: %w", err)
	}

	// addon-operator does not run the election, it only reads the leader state in its
	// /readyz handler: a non-leader replica reports readiness by proxying to the leader
	// instead of to its own converge, which never runs there.
	operator.LeaderElector = elector

	go func() {
		<-ctx.Done()
		logger.Info("context canceled received")
		if err := syscall.Kill(1, syscall.SIGUSR2); err != nil {
			logger.Fatal("failed to shutdown deckhouse", log.Err(err))
		}
	}()

	elector.Run(ctx)
	return nil
}

func buildIdentity(logger *log.Logger) (string, error) {
	var identity string
	podName := envconfig.PodName()
	if len(podName) == 0 {
		return "", fmt.Errorf("DECKHOUSE_POD env not set or empty")
	}

	podIP := envconfig.PodIP()
	if len(podIP) == 0 {
		return "", fmt.Errorf("neither %s nor %s env is set", envconfig.EnvPodIP, envconfig.EnvAddonOperatorListenAddress)
	}

	podNs := app.NamespaceDeckhouse

	clusterDomain := envconfig.ClusterDomain()
	if len(clusterDomain) == 0 {
		logger.Warn("KUBERNETES_CLUSTER_DOMAIN env not set or empty - its value won't be used for the leader election")
		identity = fmt.Sprintf("%s.%s.%s.pod", podName, strings.ReplaceAll(podIP, ".", "-"), podNs)
	} else {
		identity = fmt.Sprintf("%s.%s.%s.pod.%s", podName, strings.ReplaceAll(podIP, ".", "-"), podNs, clusterDomain)
	}

	return identity, nil
}

func enabledHA(logger *log.Logger) bool {
	versionFile := app.VersionFilePath

	version := "unknown"
	content, err := os.ReadFile(versionFile)
	if err != nil {
		logger.Warn("failed to get deckhouse version", log.Err(err))
	} else {
		version = strings.TrimSuffix(string(content), "\n")
	}

	if version == "dev" && !envconfig.EnabledHA() {
		return false
	}

	return true
}

func run(ctx context.Context, operator *addonoperator.AddonOperator, logger *log.Logger) error {
	exitCh := make(chan struct{})
	operatorStarted := false
	// apiServer is set once started; the signal handler stops it before the operator.
	var apiServer atomic.Pointer[apiserver.Server]
	go signalHandler(ctx, exitCh, operator, &operatorStarted, &apiServer, logger)

	if err := d8apis.EnsureCRDs(ctx, operator.KubeClient()); err != nil {
		return fmt.Errorf("ensure crds: %w", err)
	}

	// we have to lock the controller run if dhctl lock configmap exists
	if err := lockUntilClusterBootstraped(ctx, operator.KubeClient(), logger); err != nil {
		return fmt.Errorf("lock until cluster bootstraped: %w", err)
	}

	if DefaultReleaseChannel == "" {
		DefaultReleaseChannel = app.DefaultReleaseChannel
	}

	deckhouseController, err := controller.NewDeckhouseController(ctx, DeckhouseVersion, DefaultReleaseChannel, operator, logger.Named("deckhouse-controller"))
	if err != nil {
		return fmt.Errorf("create deckhouse controller: %w", err)
	}

	// load modules from FS, start controllers and run deckhouse config event loop
	if err = deckhouseController.Start(ctx); err != nil {
		return fmt.Errorf("start deckhouse controller: %w", err)
	}

	// The packages API on the socket only: addon-operator owns the TCP listener, metrics and probes.
	packageEngine := deckhouseController.Engine()
	server := apiserver.NewSocketOnly(apiserver.SocketPath, packageEngine, apiv1.Deps{
		Packages:     packageEngine,
		Queues:       packageEngine,
		Scheduler:    packageEngine,
		Converge:     packageEngine,
		Requirements: d8requirements.DumpValues,
	}, logger)
	if err = server.Start(); err != nil {
		return fmt.Errorf("start packages api server: %w", err)
	}

	apiServer.Store(server)

	if err = operator.Start(ctx); err != nil {
		return fmt.Errorf("start operator: %w", err)
	}

	operatorStarted = true

	debugserver.RegisterRoutes(operator.DebugServer)

	// block main thread by waiting signals from OS.
	<-exitCh

	return nil
}

func signalHandler(ctx context.Context, exitCh chan struct{}, operator *addonoperator.AddonOperator, operatorStarted *bool, apiServer *atomic.Pointer[apiserver.Server], logger *log.Logger) {
	telemetryShutdown := registerTelemetry(ctx, logger.Named("otlp-tracing"))

	interruptCh := make(chan os.Signal, 5)
	signal.Notify(interruptCh, syscall.SIGINT, syscall.SIGTERM, syscall.SIGUSR1, syscall.SIGUSR2, syscall.SIGCHLD)
	rm := reaperMutex{}
	for {
		select {
		case <-ctx.Done():
			logger.Info("context canceled - exiting")

			exitCh <- struct{}{}
			return

		case sig := <-interruptCh:
			switch sig {
			case syscall.SIGUSR1, syscall.SIGUSR2:
				environ := os.Environ()
				skipEntrypointKeyValue := fmt.Sprintf("%s=true", envconfig.EnvSkipEntrypoint)
				if !slices.Contains(environ, skipEntrypointKeyValue) {
					environ = append(environ, skipEntrypointKeyValue)
				}
				logger.Info(fmt.Sprintf("%q signal was received, deckhouse is restarting", sig.String()))
				if err := telemetryShutdown(ctx); err != nil {
					logger.Error("telemetry shutdown", log.Err(err))
				}

				stopAPIServer(apiServer, logger)

				if *operatorStarted {
					operator.Stop()
				}
				if err := syscall.Kill(-1, syscall.SIGKILL); err != nil {
					if !errors.Is(err, syscall.ECHILD) && !errors.Is(err, syscall.ESRCH) {
						logger.Error("Couldn't kill child processes", log.Err(err))
					}
				}
				deckhouseBinaryToRun := deckhouseControllerBinaryPath
				chrootDirEnvValue, found := os.LookupEnv(envconfig.EnvShellChrootDir)
				if found && len(chrootDirEnvValue) > 0 {
					deckhouseBinaryToRun = deckhouseControllerWithCapsBinaryPath
				}
				if err := syscall.Exec(deckhouseBinaryToRun, []string{deckhouseBinaryToRun, "start"}, environ); err != nil {
					log.Error("Couldn't restart deckhouse", log.Err(err))
					os.Exit(1)
				}

			case syscall.SIGCHLD:
				rm.Lock()
				if !rm.scheduled {
					rm.scheduled = true
					rm.Unlock()
					go func() {
						defer rm.Release()
						processes, err := process.Processes()
						if err != nil {
							logger.Debug("get processes", log.Err(err))
							return
						}

						for _, ps := range processes {
							status, err := ps.Status()
							if err != nil {
								logger.Debug("get process status", log.Err(err))
								continue
							}

							if slices.Contains(status, process.Zombie) {
								ppid, err := ps.Ppid()
								if err != nil {
									logger.Debug("get parent process id", log.Err(err))
									continue
								}

								if ppid == 1 && !executor.Tracker().IsActive(int(ps.Pid)) {
									var status syscall.WaitStatus
									_, err := syscall.Wait4(int(ps.Pid), &status, syscall.WNOHANG, nil)
									if err != nil {
										// ignore if a child has already been reaped
										if !errors.Is(err, syscall.ECHILD) && !errors.Is(err, syscall.ESRCH) {
											logger.Error("process SIGCHLD signal", log.Err(err))
										}
									}
								}
							}
						}
					}()
				} else {
					rm.Unlock()
				}

			case syscall.SIGINT, syscall.SIGTERM:
				logger.Info(fmt.Sprintf("A %q signal was received, Deckhouse is shutting down", sig.String()))
				if err := telemetryShutdown(ctx); err != nil {
					logger.Error("telemetry shutdown", log.Err(err))
				}

				stopAPIServer(apiServer, logger)

				if *operatorStarted {
					operator.Stop()
				}
				if err := syscall.Kill(-1, syscall.SIGKILL); err != nil {
					if !errors.Is(err, syscall.ECHILD) && !errors.Is(err, syscall.ESRCH) {
						logger.Error("Couldn't kill child processes", log.Err(err))
					}
				}
				signum := 0
				if v, ok := sig.(syscall.Signal); ok {
					signum = int(v)
				}
				os.Exit(128 + signum)
			}
		}
	}
}

// stopAPIServer stops the packages API server if it was started; closing it unlinks the socket.
func stopAPIServer(apiServer *atomic.Pointer[apiserver.Server], logger *log.Logger) {
	if server := apiServer.Load(); server != nil {
		if err := server.Stop(); err != nil {
			logger.Error("packages api server stop", log.Err(err))
		}
	}
}

func registerTelemetry(ctx context.Context, logger *log.Logger) func(ctx context.Context) error {
	endpoint := envconfig.TracingOTLPEndpoint()
	authToken := envconfig.TracingOTLPAuthToken()
	insecureTransport := envconfig.TracingOTLPInsecure()
	tlsSkipVerify := envconfig.TracingOTLPTLSSkipVerify()

	if endpoint == "" {
		return func(_ context.Context) error {
			return nil
		}
	}

	opts := make([]otlptracegrpc.Option, 0, 1)

	opts = append(opts, otlptracegrpc.WithEndpoint(endpoint))

	if insecureTransport {
		opts = append(opts, otlptracegrpc.WithInsecure())
	}
	// TRACING_OTLP_TLS_SKIP_VERIFY replicates grpcurl -insecure: TLS is used
	// but the server certificate is not verified. Useful when the ingress uses
	// a self-signed or internally-signed cert that the pod does not trust.
	if tlsSkipVerify {
		opts = append(opts, otlptracegrpc.WithTLSCredentials(credentials.NewTLS(&tls.Config{InsecureSkipVerify: true})))
	}

	if authToken != "" {
		opts = append(opts, otlptracegrpc.WithHeaders(map[string]string{
			"Authorization": "Bearer " + strings.TrimSpace(authToken),
		}))
	}

	exporter, err := otlptracegrpc.New(ctx, opts...)
	if err != nil {
		logger.Error("create OTLP trace exporter", log.Err(err))
		return func(_ context.Context) error {
			return nil
		}
	}

	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(exportErr error) {
		if exportErr == nil {
			return
		}
		logger.Debug("OTLP trace export", log.Err(exportErr))
	}))

	resource := sdkresource.NewWithAttributes(
		semconv.SchemaURL,
		semconv.ServiceNameKey.String(app.AppName),
		semconv.ServiceVersionKey.String(DeckhouseVersion),
		semconv.TelemetrySDKLanguageKey.String("en"),
		semconv.K8SDeploymentName(app.AppName),
	)

	provider := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exporter),
		sdktrace.WithResource(resource),
		sdktrace.WithSampler(sdktrace.AlwaysSample()),
	)

	otel.SetTracerProvider(provider)

	return provider.Shutdown
}
