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

package commander

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/retry"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app/options"
	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
	"github.com/deckhouse/deckhouse/dhctl/pkg/config/registry"
	"github.com/deckhouse/deckhouse/dhctl/pkg/global"
	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructureprovider"
	"github.com/deckhouse/deckhouse/dhctl/pkg/state"
	"github.com/deckhouse/deckhouse/dhctl/pkg/util/input"
)

const (
	clusterSettingsModuleConfigsCacheKey = "cluster-settings-module-configs"
	providerBundleDigestCacheKey         = "provider-bundle-digest"
)

// ParseMetaConfig parses commander-mode config for operation, which reaches the provider validator.
// The bundle the cluster runs is unpacked under globalOptions.DownloadDir first and its directory
// travels with the MetaConfig; destroy falls back to the bundle recorded in the state.
func ParseMetaConfig(ctx context.Context, stateCache state.Cache, params *CommanderModeParams, operation infrastructureprovider.DhctlOperation, kubeClient config.KubeClientGetter, globalOptions *options.GlobalOptions) (*config.MetaConfig, error) {
	clusterUUIDBytes, err := stateCache.Load(ctx, "uuid")
	if err != nil {
		return nil, fmt.Errorf("error loading cluster uuid from state cache: %w", err)
	}
	clusterUUID := string(clusterUUIDBytes)
	if clusterUUID == "" {
		return nil, fmt.Errorf("error loading cluster uuid from state cache: uuid is empty")
	}

	// Commander does not send registry access in the request: the bundle is delivered with the
	// registry of the target cluster, and the parse below gets its directory instead of resolving
	// one with no registry access.
	var providerBundleOption config.ValidateOption
	if kubeClient != nil {
		providerBundleOption, err = ensureProviderBundle(ctx, stateCache, kubeClient, params, globalOptions, operation)
		if err != nil {
			return nil, fmt.Errorf("ensure provider bundle from cluster: %w", err)
		}
	}

	// A ModuleConfig in the request may still be waiting to be applied. Check readiness
	// against the desired ClusterConfiguration and the live ModuleConfigs first.
	isDestroy := operation == infrastructureprovider.DhctlOperationDestroy
	var desired *config.MetaConfig
	var moduleConfigs []*config.ModuleConfig
	cached := false
	if isDestroy {
		moduleConfigs, cached, err = cachedClusterSettingsModuleConfigs(ctx, stateCache)
		if err != nil {
			return nil, err
		}
	}
	if !cached {
		// Both check and converge parse as converge. Destroy must still work during a migration.
		if operation == infrastructureprovider.DhctlOperationConverge {
			desired, err = config.ParseClusterPayload(ctx, string(params.ClusterConfigurationData))
			if err != nil {
				return nil, err
			}
		}
		moduleConfigs, err = readClusterSettingsModuleConfigs(ctx, kubeClient, desired)
		if err != nil {
			return nil, err
		}
	}

	configData := input.CombineYAMLs(
		string(params.ClusterConfigurationData),
		string(params.ProviderClusterConfigurationData),
		string(params.ResourcesData),
	)
	validateOptions := []config.ValidateOption{
		config.ValidateOptionCommanderMode(true),
		config.ValidateOptionStrictUnmarshal(true),
		config.ValidateOptionValidateExtensions(true),
		config.ValidateOptionOperation(operation),
		config.ValidateOptionModuleConfigsFromCluster(moduleConfigs),
	}
	if providerBundleOption != nil {
		validateOptions = append(validateOptions, providerBundleOption)
	}

	metaConfig, err := config.ParseConfigFromDataEnsureProvider(ctx, configData, infrastructureprovider.MetaConfigValidatorProvider(), globalOptions, validateOptions...)
	if err != nil {
		// These are the resources of an existing cluster, and Proxy or Local in them needs the
		// existing cluster's wording of the refusal, not the one for a new installation.
		return nil, fmt.Errorf("unable to parse config: %w", registry.ExistingClusterRefusal(err))
	}
	metaConfig.UUID = clusterUUID

	// Request documents take precedence over live ModuleConfigs during the full parse.
	if desired != nil {
		if err := metaConfig.ValidateInfrastructureSettingsAgainst(desired); err != nil {
			return nil, err
		}
	}

	if err := requireControlPlaneSpec(metaConfig, operation); err != nil {
		return nil, err
	}

	// Destroy keeps them in the state: its retry after the masters are gone has no API to read them
	// from. Saved only once the parse accepted them, or a rejected ModuleConfig could not be corrected
	// in the cluster: the retry would read it from the state.
	if isDestroy && !cached {
		if err := stateCache.SaveStruct(ctx, clusterSettingsModuleConfigsCacheKey, moduleConfigs); err != nil {
			return nil, fmt.Errorf("save ModuleConfigs to state cache: %w", err)
		}
	}

	return metaConfig, nil
}

// ensureProviderBundle delivers the bundle the cluster runs and records its digest in the state.
// Destroy retried with the cluster or the registry gone goes on with the recorded one.
func ensureProviderBundle(
	ctx context.Context,
	stateCache state.Cache,
	kubeClient config.KubeClientGetter,
	params *CommanderModeParams,
	globalOptions *options.GlobalOptions,
	operation infrastructureprovider.DhctlOperation,
) (config.ValidateOption, error) {
	clusterConfig := string(params.ClusterConfigurationData)

	bundleDir, digest, err := config.EnsureProviderBundleFromCluster(ctx, kubeClient, clusterConfig, globalOptions)
	if err != nil {
		if operation != infrastructureprovider.DhctlOperationDestroy {
			return nil, err
		}
		return recordedProviderBundle(ctx, stateCache, clusterConfig, globalOptions, err)
	}
	if bundleDir == "" {
		return nil, nil
	}

	if err := stateCache.Save(ctx, providerBundleDigestCacheKey, []byte(digest)); err != nil {
		return nil, fmt.Errorf("save provider bundle digest to state cache: %w", err)
	}

	return config.ValidateOptionProviderBundleDir(bundleDir), nil
}

// recordedProviderBundle prefers the pinned bundle; only a retry without a pin may use local candi.
func recordedProviderBundle(ctx context.Context, stateCache state.Cache, clusterConfig string, globalOptions *options.GlobalOptions, cause error) (config.ValidateOption, error) {
	recorded, err := stateCache.InCache(ctx, providerBundleDigestCacheKey)
	if err != nil {
		return nil, errors.Join(cause, fmt.Errorf("check provider bundle digest in state cache: %w", err))
	}
	if !recorded {
		if errors.Is(cause, config.ErrLocalProviderBundleAvailable) {
			dhlog.FromContext(ctx).WarnContext(ctx, fmt.Sprintf("Provider bundle lookup failed: %v. Using local candi for destroy.", cause))

			return config.ValidateOptionProviderBundleDir(""), nil
		}

		return nil, cause
	}

	digest, err := stateCache.Load(ctx, providerBundleDigestCacheKey)
	if err != nil {
		return nil, errors.Join(cause, fmt.Errorf("load provider bundle digest from state cache: %w", err))
	}

	bundleDir, err := config.UseUnpackedProviderBundle(ctx, clusterConfig, string(digest), globalOptions)
	if err != nil {
		return nil, errors.Join(cause, fmt.Errorf("use provider bundle recorded in state cache: %w", err))
	}

	dhlog.FromContext(ctx).WarnContext(ctx, fmt.Sprintf(
		"Provider bundle update failed: %v. Using the bundle recorded in the state at %s.", cause, bundleDir,
	))

	return config.ValidateOptionProviderBundleDir(bundleDir), nil
}

func cachedClusterSettingsModuleConfigs(ctx context.Context, stateCache state.Cache) ([]*config.ModuleConfig, bool, error) {
	cached, err := stateCache.InCache(ctx, clusterSettingsModuleConfigsCacheKey)
	if err != nil {
		return nil, false, fmt.Errorf("check ModuleConfigs in state cache: %w", err)
	}
	if !cached {
		return nil, false, nil
	}

	var mcs []*config.ModuleConfig
	if err := stateCache.LoadStruct(ctx, clusterSettingsModuleConfigsCacheKey, &mcs); err != nil {
		return nil, false, fmt.Errorf("load ModuleConfigs from state cache: %w", err)
	}
	return mcs, true, nil
}

// Wait for settings omitted from the desired ClusterConfiguration to appear in the live ModuleConfigs.
// When desired is non-nil, populate desired.ModuleConfigs for comparison with the fully parsed config.
func readClusterSettingsModuleConfigs(ctx context.Context, kubeClient config.KubeClientGetter, desired *config.MetaConfig) ([]*config.ModuleConfig, error) {
	var mcs []*config.ModuleConfig
	loopParams := retry.NewEmptyParams(
		retry.WithName("Get ModuleConfigs %s from the cluster", strings.Join(config.ClusterSettingsModuleConfigs(), ", ")),
		retry.WithAttempts(50),
		retry.WithWait(time.Second),
		retry.WithWhitelist(config.ErrParseConfigTransient),
	)

	var (
		attempt    = 0
		lastReason string
	)

	err := retry.NewLoopWithParams(loopParams).RunContext(ctx, func() error {
		attempt++
		kubeCl, err := kubeClient(ctx)
		if err != nil {
			return fmt.Errorf("get kube client: %w", err)
		}
		mcs, err = config.LoadClusterSettingsModuleConfigs(ctx, kubeCl)
		if err != nil || desired == nil {
			return err
		}
		desired.ModuleConfigs = mcs
		if err := desired.RequireInfrastructureSettings(); err != nil {
			if reason := err.Error(); reason != lastReason || (attempt-1)%10 == 0 {
				msg := fmt.Sprintf("Waiting for ModuleConfig settings (attempt %d/%d)", attempt, loopParams.Attempts())
				if reason != lastReason {
					msg += "\n  " + reason
					lastReason = reason
				}
				dhlog.FromContext(ctx).InfoContext(ctx, msg)
			}
			return fmt.Errorf("%w: %w", config.ErrParseConfigTransient, err)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read ModuleConfigs from the cluster: %w", err)
	}
	return mcs, nil
}

// requireControlPlaneSpec refuses a configuration that leaves the number of control-plane nodes
// unknown. A cloud cluster that keeps its provider configuration in resources gets the count from
// the master NodeGroup among them; without it the count reads as zero, and check and converge
// would plan the removal of every master. That means the resources did not arrive or lost the
// NodeGroup, and it has to stop here rather than turn into a destructive plan. Destroy removes the
// nodes regardless of their number, so it is left alone.
func requireControlPlaneSpec(metaConfig *config.MetaConfig, operation infrastructureprovider.DhctlOperation) error {
	if operation == infrastructureprovider.DhctlOperationDestroy {
		return nil
	}
	if metaConfig.ClusterType != config.CloudClusterType || metaConfig.HasLegacyProviderConfig() {
		return nil
	}
	if metaConfig.MasterNodeGroupSpec.Replicas > 0 {
		return nil
	}

	return fmt.Errorf(
		"the cluster configures its cloud provider through resources, but they contain no NodeGroup %q "+
			"with spec.cloudInstances.minPerZone: dhctl cannot tell how many control-plane nodes to keep. "+
			"Check that the cluster's resources reached dhctl and include this NodeGroup", global.MasterNodeGroupName,
	)
}
