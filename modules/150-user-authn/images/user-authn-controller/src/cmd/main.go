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
	"fmt"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/go-logr/logr"
	"go.uber.org/zap/zapcore"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/klog/v2"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	metrics "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"user-authn-controller/api/v1alpha1"
	"user-authn-controller/internal/controller"
	"user-authn-controller/internal/controller/allowedconnectors"
	"user-authn-controller/internal/controller/dexauthenticator"
	"user-authn-controller/internal/controller/dexclient"
	"user-authn-controller/internal/controller/groupprefix"
	"user-authn-controller/internal/controller/identitycleanup"
	"user-authn-controller/internal/controller/identitymigration"
	"user-authn-controller/internal/controller/kubernetesclient"
	"user-authn-controller/internal/controller/providercheck"
	"user-authn-controller/internal/controller/revoke"
	"user-authn-controller/internal/controller/tlsconflict"
	"user-authn-controller/internal/controller/tokenexchangeprovider"
	"user-authn-controller/internal/controller/user"
	"user-authn-controller/internal/controller/useraccount"
	"user-authn-controller/internal/controller/userexpire"
	"user-authn-controller/internal/controller/useroperation"
	"user-authn-controller/internal/migration"
	"user-authn-controller/internal/revocation"
	"user-authn-controller/internal/revocationfeed"
)

const (
	controllerName          = "user-authn-controller"
	leaderElectionNamespace = "d8-user-authn"
	clusterDomainEnv        = "CLUSTER_DOMAIN"
	// dexClientCommand runs the DexClient reconciler alone, in the dexclient-controller Deployment
	// under a ServiceAccount of its own: it is the only part that writes Secrets, in every
	// namespace, so it runs without the revocation feed and without any listener but health and
	// metrics. dexClientControllerName is its lease.
	dexClientCommand        = "dexclient"
	dexClientControllerName = "user-authn-dexclient-controller"

	// sharedDexAuthenticatorEnv turns on, in the dexclient command, the reconcilers that serve
	// DexAuthenticator objects by the shared dex-authenticator instances of the module: the chart
	// sets it when it renders the instances. gatewayAPIEnv tells them that the cluster has HTTPRoute
	// objects and the module publishes through them, referenceGrantsEnv that it has ReferenceGrant
	// objects.
	sharedDexAuthenticatorEnv = "SHARED_DEX_AUTHENTICATOR"
	gatewayAPIEnv             = "GATEWAY_API"
	referenceGrantsEnv        = "REFERENCE_GRANTS"
	// projectsEnv tells that multitenancy-manager is enabled: requiredAccess of DexAuthenticator
	// objects reads its Projects.
	projectsEnv = "MULTITENANCY_PROJECTS"

	// logLevelEnv selects the zap level (debug, info, warn, error); the default is info, as in
	// user-authz-controller.
	logLevelEnv     = "LOG_LEVEL"
	defaultLogLevel = "info"

	// idTokenTTLEnv is userAuthn.idTokenTTL, the lifetime of the ID tokens of Dex. The revocations
	// are kept for it and an hour (revocation.Retention); without it, the default of the module.
	idTokenTTLEnv     = "ID_TOKEN_TTL"
	defaultIDTokenTTL = 10 * time.Minute

	// deviceAgeEnv is the minimum device age of user-api: the devices that old are kept first when
	// the device list of a UserAccount is cut.
	deviceAgeEnv = "MIN_DEVICE_AGE"
	// twoFactorPolicyEnv is the second factors of each type of provider while 2FA is on, as JSON
	// (useraccount.TwoFactorPolicy); UserAccount.status.twoFactor describes them. Unset when 2FA is off.
	twoFactorPolicyEnv = "TWO_FACTOR_POLICY"
	// twoFactorMaxCredentialsEnv is how many WebAuthn keys a user may register, which
	// UserAccount.status.twoFactor.webAuthn shows. Unset when 2FA is off.
	twoFactorMaxCredentialsEnv = "TWO_FACTOR_WEBAUTHN_MAX_CREDENTIALS"

	// refreshAbsoluteLifetimeEnv and refreshValidIfNotUsedForEnv are expiry.refreshTokens of Dex: the
	// end of a device signed in without a browser session is listed by them.
	refreshAbsoluteLifetimeEnv  = "REFRESH_TOKEN_ABSOLUTE_LIFETIME"
	refreshValidIfNotUsedForEnv = "REFRESH_TOKEN_VALID_IF_NOT_USED_FOR"

	// revocationRetentionEnv keeps the revocations longer than revocation.Retention of the ID token
	// lifetime; a shorter value is raised to it. operationRetentionEnv is how long a UserOperation is
	// kept after its creation.
	revocationRetentionEnv = "REVOCATION_RETENTION"
	operationRetentionEnv  = "USER_OPERATION_RETENTION"

	// orphanedIdentityRetentionEnv is how long the pair of a deleted DexProvider may be idle before its UserIdentity is
	// deleted; unset is identitycleanup.DefaultRetention (30 days). A short value is for a test run on a stand.
	orphanedIdentityRetentionEnv = "ORPHANED_IDENTITY_RETENTION"
	// inactiveIdentityRetentionEnv is retention.inactiveUserIdentities, how long the pair of a DexProvider or a
	// TokenExchangeProvider that exists may be idle before its UserIdentity is deleted; unset is
	// identitycleanup.DefaultInactiveRetention (180 days), zero keeps the identities. A value shorter than
	// refreshTokenValidIfNotUsedFor and a day is raised to that.
	inactiveIdentityRetentionEnv = "INACTIVE_IDENTITY_RETENTION"

	// passwordHistoryLimitEnv is userAuthn.passwordPolicy.passwordHistoryLimit, the history of
	// replaced passwords Dex keeps; a ResetPassword operation adds the replaced hash to it. Unset
	// (no password policy) keeps no history, as Dex does.
	passwordHistoryLimitEnv = "PASSWORD_HISTORY_LIMIT"

	// revocationFeedAddrEnv is where the revocation feed listens, revocationFeedTLSDirEnv where its
	// certificate is (tls.crt, tls.key). Without the address the feed is off.
	revocationFeedAddrEnv   = "REVOCATION_FEED_ADDR"
	revocationFeedTLSDirEnv = "REVOCATION_FEED_TLS_DIR"

	// The lease is renewed against the API server, and controller-runtime exits the process when a
	// renewal misses RenewDeadline (the manager's OnStoppedLeading returns an error from Start). The
	// defaults - 15 s lease, 10 s renew - turn every short API-server absence into a restart of the
	// one non-HA pod, which throws away a warm cache for nothing. These give it a minute to come
	// back; a longer outage still restarts the pod, and readiness has reported it long before.
	leaseDuration = 60 * time.Second
	renewDeadline = 40 * time.Second
	retryPeriod   = 8 * time.Second
)

func main() {
	setupLogging()
	logger := ctrl.Log.WithName(controllerName)

	ctx := ctrl.SetupSignalHandler()

	setup := setupRuntimeManager
	if len(os.Args) > 1 {
		if os.Args[1] != dexClientCommand {
			exitOnError(logger, fmt.Errorf("unknown command %q", os.Args[1]), "unable to start")
		}
		setup = setupDexClientManager
	}
	runtimeManager, err := setup()
	if err != nil {
		exitOnError(logger, err, "unable to set up runtime manager")
	}

	if err = runtimeManager.Start(ctx); err != nil {
		exitOnError(logger, err, "unable to start runtime manager")
	}
}

func exitOnError(logger logr.Logger, err error, msg string) {
	logger.Error(err, msg)
	os.Exit(1)
}

func setupRuntimeManager() (ctrl.Manager, error) {
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return nil, fmt.Errorf("add client-go scheme: %w", err)
	}
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		return nil, fmt.Errorf("add v1alpha1 scheme: %w", err)
	}

	retention, err := revocationRetention(os.Getenv(idTokenTTLEnv), os.Getenv(revocationRetentionEnv))
	if err != nil {
		return nil, err
	}
	deviceAge, err := minDeviceAge(os.Getenv(deviceAgeEnv))
	if err != nil {
		return nil, err
	}
	refreshTokens, err := refreshTokenLifetimes(os.Getenv(refreshAbsoluteLifetimeEnv), os.Getenv(refreshValidIfNotUsedForEnv))
	if err != nil {
		return nil, err
	}
	operationRetention, err := operationRetention(os.Getenv(operationRetentionEnv))
	if err != nil {
		return nil, err
	}
	historyLimit, err := passwordHistoryLimit(os.Getenv(passwordHistoryLimitEnv))
	if err != nil {
		return nil, err
	}
	twoFactor, err := useraccount.ParseTwoFactorPolicy(os.Getenv(twoFactorPolicyEnv))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", twoFactorPolicyEnv, err)
	}
	maxCredentials, err := useraccount.ParseMaxCredentials(os.Getenv(twoFactorMaxCredentialsEnv))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", twoFactorMaxCredentialsEnv, err)
	}
	orphanedRetention, err := orphanedIdentityRetention(os.Getenv(orphanedIdentityRetentionEnv))
	if err != nil {
		return nil, err
	}
	inactiveRetention, keepInactive, err := inactiveIdentityRetention(os.Getenv(inactiveIdentityRetentionEnv), refreshTokens.ValidIfNotUsedFor)
	if err != nil {
		return nil, err
	}

	cfg, err := ctrl.GetConfig()
	if err != nil {
		return nil, fmt.Errorf("get kubeconfig: %w", err)
	}

	opts, err := newManagerOptions(scheme)
	if err != nil {
		return nil, err
	}
	runtimeManager, err := ctrl.NewManager(cfg, opts)
	if err != nil {
		return nil, fmt.Errorf("create runtime manager: %w", err)
	}

	if err = addHealthChecks(runtimeManager, apiAccessCheck(runtimeManager.GetAPIReader(), &v1alpha1.UserAccountList{}, "UserAccounts")); err != nil {
		return nil, err
	}
	if err = controller.SetupIndexes(context.Background(), runtimeManager.GetFieldIndexer()); err != nil {
		return nil, err
	}

	if err = useraccount.Register(runtimeManager, deviceAge, refreshTokens, twoFactor, maxCredentials); err != nil {
		return nil, fmt.Errorf("register useraccount controller: %w", err)
	}
	if err = user.Register(runtimeManager); err != nil {
		return nil, fmt.Errorf("register user controller: %w", err)
	}
	if err = useroperation.Register(runtimeManager, operationRetention, historyLimit); err != nil {
		return nil, fmt.Errorf("register useroperation controller: %w", err)
	}
	if err = userexpire.Register(runtimeManager); err != nil {
		return nil, fmt.Errorf("register userexpire controller: %w", err)
	}
	if err = providercheck.Register(runtimeManager, os.Getenv(clusterDomainEnv)); err != nil {
		return nil, fmt.Errorf("register dexprovidercheck controller: %w", err)
	}
	if err = tlsconflict.Register(runtimeManager); err != nil {
		return nil, fmt.Errorf("register tlsconflict controller: %w", err)
	}
	if err = allowedconnectors.Register(runtimeManager); err != nil {
		return nil, fmt.Errorf("register allowedconnectors controller: %w", err)
	}
	if err = groupprefix.Register(runtimeManager); err != nil {
		return nil, fmt.Errorf("register groupprefix controller: %w", err)
	}
	if err = identitycleanup.Register(runtimeManager, identitycleanup.Config{
		Orphaned:      orphanedRetention,
		Inactive:      inactiveRetention,
		KeepInactive:  keepInactive,
		RefreshTokens: refreshTokens,
	}); err != nil {
		return nil, fmt.Errorf("register identitycleanup: %w", err)
	}
	if err = identitymigration.Register(runtimeManager); err != nil {
		return nil, fmt.Errorf("register identitymigration controller: %w", err)
	}
	if err = revoke.Register(runtimeManager, retention); err != nil {
		return nil, fmt.Errorf("register revocation gc: %w", err)
	}
	if addr := os.Getenv(revocationFeedAddrEnv); addr != "" {
		feed := revocationfeed.Config{
			Addr:      addr,
			TLSDir:    os.Getenv(revocationFeedTLSDirEnv),
			Retention: retention,
			Limits:    revocationfeed.DefaultLimits(),
			// The shared dex-authenticator instances subscribe with the token of their ServiceAccount.
			TokenReview: revocationfeed.NewTokenReviewer(runtimeManager.GetClient()),
		}
		if err = revocationfeed.Register(context.Background(), runtimeManager, feed); err != nil {
			return nil, fmt.Errorf("register revocation feed: %w", err)
		}
	}
	if err = kubernetesclient.Register(runtimeManager); err != nil {
		return nil, fmt.Errorf("register kubernetesclient controller: %w", err)
	}
	if err = tokenexchangeprovider.Register(runtimeManager); err != nil {
		return nil, fmt.Errorf("register tokenexchangeprovider controller: %w", err)
	}
	if err = migration.Register(runtimeManager); err != nil {
		return nil, fmt.Errorf("register migrations: %w", err)
	}

	return runtimeManager, nil
}

// revocationRetention is how long revocations are kept, from the ID token lifetime idTokenTTL.
// revocationRetention is how long the revocations are kept: revocation.Retention of the ID token
// lifetime, or the configured retention when that is longer.
func revocationRetention(idTokenTTL, configured string) (time.Duration, error) {
	ttl := defaultIDTokenTTL
	if idTokenTTL != "" {
		parsed, err := time.ParseDuration(idTokenTTL)
		if err != nil {
			return 0, fmt.Errorf("parse %s: %w", idTokenTTLEnv, err)
		}
		if parsed <= 0 {
			return 0, fmt.Errorf("%s %q is not positive", idTokenTTLEnv, idTokenTTL)
		}
		ttl = parsed
	}
	retention := revocation.Retention(ttl)
	if configured == "" {
		return retention, nil
	}
	longer, err := time.ParseDuration(configured)
	if err != nil {
		return 0, fmt.Errorf("parse %s: %w", revocationRetentionEnv, err)
	}
	return max(retention, longer), nil
}

// operationRetention reads how long a UserOperation is kept; unset is a day.
func operationRetention(value string) (time.Duration, error) {
	if value == "" {
		return useroperation.DefaultRetention, nil
	}
	retention, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("parse %s: %w", operationRetentionEnv, err)
	}
	if retention <= 0 {
		return 0, fmt.Errorf("%s %q is not positive", operationRetentionEnv, value)
	}
	return retention, nil
}

// orphanedIdentityRetention reads how long the pair of a deleted DexProvider may be idle before its UserIdentity is
// deleted; unset is 30 days.
func orphanedIdentityRetention(value string) (time.Duration, error) {
	if value == "" {
		return identitycleanup.DefaultRetention, nil
	}
	retention, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("parse %s: %w", orphanedIdentityRetentionEnv, err)
	}
	if retention <= 0 {
		return 0, fmt.Errorf("%s %q is not positive", orphanedIdentityRetentionEnv, value)
	}
	return retention, nil
}

// unusedRefreshTokenMargin is how much longer than a refresh token may stay unused a pair of a provider that exists is
// kept at least.
const unusedRefreshTokenMargin = 24 * time.Hour

// inactiveIdentityRetention reads how long the pair of a provider that exists may be idle; unset is
// identitycleanup.DefaultInactiveRetention, and zero keeps the identities of such pairs (the bool result). The
// retention is at least validIfNotUsedFor of the refresh tokens and a day.
// The module configuration does not allow zero validIfNotUsedFor; refreshTokenLifetimes still reads zero as tokens
// that do not expire unused, so zero sets no lower bound here, and the cleanup keeps the identity of a pair while one
// of its tokens works anyway.
func inactiveIdentityRetention(value string, validIfNotUsedFor time.Duration) (time.Duration, bool, error) {
	retention := identitycleanup.DefaultInactiveRetention
	if value != "" {
		var err error
		if retention, err = time.ParseDuration(value); err != nil {
			return 0, false, fmt.Errorf("parse %s: %w", inactiveIdentityRetentionEnv, err)
		}
		switch {
		case retention == 0:
			return 0, true, nil
		case retention < 0:
			return 0, false, fmt.Errorf("%s %q is negative", inactiveIdentityRetentionEnv, value)
		}
	}
	if validIfNotUsedFor == 0 {
		return retention, false, nil
	}
	return max(retention, validIfNotUsedFor+unusedRefreshTokenMargin), false, nil
}

// passwordHistoryLimit reads how many replaced passwords the password policy keeps; unset is none.
func passwordHistoryLimit(value string) (uint64, error) {
	if value == "" {
		return 0, nil
	}
	limit, err := strconv.ParseUint(value, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse %s: %w", passwordHistoryLimitEnv, err)
	}
	return limit, nil
}

// minDeviceAge reads the minimum device age of user-api; unset is a day, zero lets any device.
func minDeviceAge(value string) (time.Duration, error) {
	if value == "" {
		return useraccount.DefaultEstablishedDeviceAge, nil
	}
	age, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("parse %s: %w", deviceAgeEnv, err)
	}
	if age < 0 {
		return 0, fmt.Errorf("%s %q is negative", deviceAgeEnv, value)
	}
	return age, nil
}

// refreshTokenLifetimes reads the lifetimes of the refresh tokens of Dex; unset is the default of the
// module, zero does not limit the tokens, as in Dex.
func refreshTokenLifetimes(absolute, validIfNotUsedFor string) (useraccount.RefreshTokenLifetimes, error) {
	lifetimes := useraccount.RefreshTokenLifetimes{
		AbsoluteLifetime:  useraccount.DefaultRefreshTokenAbsoluteLifetime,
		ValidIfNotUsedFor: useraccount.DefaultRefreshTokenValidIfNotUsedFor,
	}
	for _, v := range []struct {
		env, value string
		into       *time.Duration
	}{
		{refreshAbsoluteLifetimeEnv, absolute, &lifetimes.AbsoluteLifetime},
		{refreshValidIfNotUsedForEnv, validIfNotUsedFor, &lifetimes.ValidIfNotUsedFor},
	} {
		if v.value == "" {
			continue
		}
		d, err := time.ParseDuration(v.value)
		if err != nil {
			return useraccount.RefreshTokenLifetimes{}, fmt.Errorf("parse %s: %w", v.env, err)
		}
		if d < 0 {
			return useraccount.RefreshTokenLifetimes{}, fmt.Errorf("%s %q is negative", v.env, v.value)
		}
		*v.into = d
	}
	return lifetimes, nil
}

// setupDexClientManager is the manager of the dexclient command: the DexClient reconciler with
// the caches it reads, and nothing else.
func setupDexClientManager() (ctrl.Manager, error) {
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return nil, fmt.Errorf("add client-go scheme: %w", err)
	}
	cfg, err := ctrl.GetConfig()
	if err != nil {
		return nil, fmt.Errorf("get kubeconfig: %w", err)
	}
	authenticators := sharedDexAuthenticatorOptions()
	opts, err := newDexClientManagerOptions(scheme, authenticators)
	if err != nil {
		return nil, err
	}
	runtimeManager, err := ctrl.NewManager(cfg, opts)
	if err != nil {
		return nil, fmt.Errorf("create runtime manager: %w", err)
	}
	if err = addHealthChecks(runtimeManager, apiAccessCheck(runtimeManager.GetAPIReader(), controller.List(controller.DexClientGVK), "DexClients")); err != nil {
		return nil, err
	}
	if err = dexclient.Register(runtimeManager); err != nil {
		return nil, fmt.Errorf("register dexclient controller: %w", err)
	}
	if authenticators != nil {
		if err = dexauthenticator.Register(runtimeManager, *authenticators); err != nil {
			return nil, fmt.Errorf("register dexauthenticator controllers: %w", err)
		}
	}
	return runtimeManager, nil
}

// sharedDexAuthenticatorOptions tells whether the dexclient command serves DexAuthenticator objects
// by the shared instances, and how; nil when it does not. The chart sets the variables to "true".
func sharedDexAuthenticatorOptions() *dexauthenticator.Options {
	if os.Getenv(sharedDexAuthenticatorEnv) != "true" {
		return nil
	}
	return &dexauthenticator.Options{
		GatewayAPI:      os.Getenv(gatewayAPIEnv) == "true",
		ReferenceGrants: os.Getenv(referenceGrantsEnv) == "true",
		Projects:        os.Getenv(projectsEnv) == "true",
	}
}

func newManagerOptions(scheme *runtime.Scheme) (manager.Options, error) {
	clients, clientCache, err := revocationfeed.ClientCache()
	if err != nil {
		return manager.Options{}, err
	}
	byObject, err := controller.MergeCacheByObject(
		controller.InformerCacheByObject(),
		kubernetesclient.InformerCacheByObject(),
		tokenexchangeprovider.InformerCacheByObject(),
		map[client.Object]cache.ByObject{clients: clientCache},
	)
	if err != nil {
		return manager.Options{}, fmt.Errorf("merge informer cache settings: %w", err)
	}
	return managerOptions(scheme, controllerName, byObject), nil
}

// newDexClientManagerOptions caches what the DexClient reconciler watches: the labelled Secrets by
// metadata and the OAuth2Clients of d8-user-authn without their secrets. With authenticators, also
// what the DexAuthenticator reconcilers watch.
func newDexClientManagerOptions(scheme *runtime.Scheme, authenticators *dexauthenticator.Options) (manager.Options, error) {
	clients, clientCache, err := revocationfeed.ClientCache()
	if err != nil {
		return manager.Options{}, err
	}
	parts := []map[client.Object]cache.ByObject{
		dexclient.InformerCacheByObject(),
		{clients: clientCache},
	}
	if authenticators != nil {
		parts = append(parts, dexauthenticator.InformerCacheByObject(*authenticators))
	}
	byObject, err := controller.MergeCacheByObject(parts...)
	if err != nil {
		return manager.Options{}, fmt.Errorf("merge informer cache settings: %w", err)
	}
	return managerOptions(scheme, dexClientControllerName, byObject), nil
}

func managerOptions(scheme *runtime.Scheme, leaderElectionID string, byObject map[client.Object]cache.ByObject) manager.Options {
	timeout := 10 * time.Second
	// Leader election is always on. It used to follow HA_MODE, but two pods of a Deployment exist
	// outside HA too: the non-HA rolling update surges the new pod before the old one is gone, and
	// both would reconcile and write the same objects for that window.
	lease, renew, retry := leaseDuration, renewDeadline, retryPeriod
	return manager.Options{
		LeaderElection:                true,
		LeaderElectionID:              leaderElectionID,
		LeaderElectionNamespace:       leaderElectionNamespace,
		LeaderElectionReleaseOnCancel: true,
		LeaseDuration:                 &lease,
		RenewDeadline:                 &renew,
		RetryPeriod:                   &retry,
		Scheme:                        scheme,
		GracefulShutdownTimeout:       &timeout,
		HealthProbeBindAddress:        ":9090",
		Metrics: metrics.Options{
			BindAddress: ":9091",
		},
		Cache: cache.Options{
			ByObject: byObject,
			// Every kind without a transform of its own in byObject is stored without managedFields:
			// nothing reads them from the cache. A transform of its own replaces this one, so the Dex
			// kinds drop them in theirs.
			DefaultTransform: cache.TransformStripManagedFields(),
		},
		Client: client.Options{
			Cache: &client.CacheOptions{
				Unstructured: true,
				// Secrets are watched by metadata only: a read from the cache would start an
				// informer holding their data.
				DisableFor: []client.Object{&corev1.Secret{}},
			},
		},
	}
}

const (
	cacheSyncCheckTimeout = 2 * time.Second
	// apiAccessCheckTimeout keeps the readiness check inside the probe's own budget (3 s).
	apiAccessCheckTimeout = 2 * time.Second
)

// addHealthChecks wires the probes. Liveness is a plain ping: a restart cures nothing this
// controller runs into and throws away a warm cache. Readiness asks two things: cache-sync, that
// the informers caught up at least once, and api-access, that the controller can read the API
// under its own identity right now - the informers stay "synced" after access is lost, so with
// cache-sync alone a controller that could do nothing kept both probes at 200.
func addHealthChecks(mgr manager.Manager, apiAccess healthz.Checker) error {
	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		return fmt.Errorf("add healthz check: %w", err)
	}
	if err := mgr.AddReadyzCheck("cache-sync", cacheSyncCheck(mgr.GetCache())); err != nil {
		return fmt.Errorf("add readyz check: %w", err)
	}
	if err := mgr.AddReadyzCheck("api-access", apiAccess); err != nil {
		return fmt.Errorf("add readyz check: %w", err)
	}
	return nil
}

// apiAccessCheck reports whether the controller can read the objects it reconciles, bypassing the
// cache: one list of one object per probe.
func apiAccessCheck(reader client.Reader, list client.ObjectList, what string) healthz.Checker {
	return func(req *http.Request) error {
		ctx, cancel := context.WithTimeout(req.Context(), apiAccessCheckTimeout)
		defer cancel()

		if err := reader.List(ctx, list, client.Limit(1)); err != nil {
			return fmt.Errorf("list %s: %w", what, err)
		}
		return nil
	}
}

func cacheSyncCheck(c cache.Cache) healthz.Checker {
	return func(req *http.Request) error {
		ctx, cancel := context.WithTimeout(req.Context(), cacheSyncCheckTimeout)
		defer cancel()
		if !c.WaitForCacheSync(ctx) {
			return fmt.Errorf("informer cache is not synced")
		}
		return nil
	}
}

// logLevel parses a zap level name, falling back to info. Only the named zap levels are accepted, so
// the V(n) messages of controller-runtime below debug are dropped rather than logged as Level(-n).
func logLevel(name string) zapcore.Level {
	if name == "" {
		name = defaultLogLevel
	}
	var level zapcore.Level
	if err := level.UnmarshalText([]byte(name)); err != nil {
		return zapcore.InfoLevel
	}
	return level
}

// setupLogging makes one JSON logger, at the level named by LOG_LEVEL, the logger of controller-runtime
// and of klog, which client-go uses for leader election, so that every line is JSON with a named level.
func setupLogging(opts ...zap.Opts) logr.Logger {
	opts = append([]zap.Opts{zap.Level(logLevel(os.Getenv(logLevelEnv))), zap.StacktraceLevel(zapcore.PanicLevel)}, opts...)
	logger := zap.New(opts...)
	ctrl.SetLogger(logger)
	klog.SetLogger(logger)
	return logger
}
