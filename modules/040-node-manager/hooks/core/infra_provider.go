// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package core

import (
	"fmt"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/normalize"
	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/sdk"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	sdkobjectpatch "github.com/deckhouse/module-sdk/pkg/object-patch"
)

const (
	infraProviderSnapshot               = "infra_provider"
	infraProviderReasonModuleDowngraded = "ModuleDowngraded"
)

type infraProviderReadState int

const (
	infraProviderUnknown infraProviderReadState = iota
	infraProviderAbsent
	infraProviderPending
	infraProviderActive
	infraProviderRejected
	infraProviderModuleDowngraded
)

func infraProviderBinding() go_hook.KubernetesConfig {
	return go_hook.KubernetesConfig{
		Name: infraProviderSnapshot, ApiVersion: "deckhouse.io/v1alpha1", Kind: "InfraProvider",
		FilterFunc: applyInfraProviderFilter,
	}
}

func applyInfraProviderFilter(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	provider := &v1alpha1.InfraProvider{}
	if err := sdk.FromUnstructured(obj, provider); err != nil {
		return nil, fmt.Errorf("from unstructured: %w", err)
	}

	normalized, _, err := normalize.NormalizeForRuntime(provider)
	if err != nil {
		// The controller owns rejection and Accepted=False. Core hooks still read the identity and
		// status of a rejected provider so they can disable legacy migration behavior.
		return provider, nil
	}

	return normalized, nil
}

func readInfraProvider(input *go_hook.HookInput) (*v1alpha1.InfraProvider, error) {
	if input.Snapshots == nil {
		return nil, nil
	}

	providers, err := sdkobjectpatch.UnmarshalToStruct[v1alpha1.InfraProvider](input.Snapshots, infraProviderSnapshot)
	if err != nil {
		return nil, fmt.Errorf("failed to unmarshal %s snapshot: %w", infraProviderSnapshot, err)
	}

	if len(providers) == 0 {
		return nil, nil
	}

	incumbent := 0
	for i := 1; i < len(providers); i++ {
		if providers[i].CreationTimestamp.Before(&providers[incumbent].CreationTimestamp) ||
			(providers[i].CreationTimestamp.Equal(&providers[incumbent].CreationTimestamp) && providers[i].Name < providers[incumbent].Name) {
			incumbent = i
		}
	}

	return &providers[incumbent], nil
}

func infraProviderState(provider *v1alpha1.InfraProvider) infraProviderReadState {
	if provider == nil {
		return infraProviderAbsent
	}

	condition := apimeta.FindStatusCondition(provider.Status.Conditions, v1alpha1.ConditionAccepted)
	if condition == nil {
		return infraProviderPending
	}

	if condition.Status == "False" && condition.ObservedGeneration == provider.Generation &&
		condition.Reason == infraProviderReasonModuleDowngraded {
		return infraProviderModuleDowngraded
	}

	if condition.Status != "True" || condition.ObservedGeneration != provider.Generation {
		return infraProviderRejected
	}

	return infraProviderActive
}

func projectInfraProvider(input *go_hook.HookInput, provider *v1alpha1.InfraProvider) error {
	if provider == nil {
		return nil
	}

	spec := provider.Spec
	capiEnabled := spec.Machines.Engines.CAPI != nil
	mcmEnabled := spec.Machines.Engines.MCM != nil

	cloudProvider := map[string]any{
		"type":                              provider.Name,
		"instanceClassKind":                 spec.Machines.InstanceClass.Kind,
		"instanceClassAPIVersion":           spec.Machines.InstanceClass.APIVersion,
		"capiEnabled":                       capiEnabled,
		"mcmEnabled":                        mcmEnabled,
		"staticClusterConfigurationEnabled": !capiEnabled && !mcmEnabled,
	}
	if spec.Configuration != nil {
		cloudProvider["configuration"] = spec.Configuration
		if spec.Configuration.ClusterConfiguration != nil {
			cloudProvider["clusterConfiguration"] = spec.Configuration.ClusterConfiguration
		}
	}

	if capi := spec.Machines.Engines.CAPI; capi != nil {
		cloudProvider["capiClusterName"] = provider.Name
		cloudProvider["clusterKind"] = capi.InfrastructureCluster.Kind
		cloudProvider["clusterAPIVersion"] = capi.InfrastructureCluster.APIVersion
		cloudProvider["capiClusterKind"] = capi.InfrastructureCluster.Kind
		cloudProvider["capiClusterAPIVersion"] = capi.InfrastructureCluster.APIVersion
		cloudProvider["capiMachineTemplateKind"] = capi.MachineTemplate.Kind
		cloudProvider["capiMachineTemplateAPIVersion"] = capi.MachineTemplate.APIVersion
	}

	if mcm := spec.Machines.Engines.MCM; mcm != nil {
		cloudProvider["mcmMachineClassKind"] = mcm.MachineClass.Kind
		cloudProvider["mcmMachineClassAPIVersion"] = mcm.MachineClass.APIVersion
	}

	input.Values.Set("nodeManager.internal.cloudProvider", cloudProvider)
	input.Values.Set("nodeManager.internal.capiEnabled", capiEnabled)
	input.Values.Set("nodeManager.internal.mcmEnabled", mcmEnabled)
	input.Values.Set("nodeManager.internal.staticClusterConfigurationEnabled", !capiEnabled && !mcmEnabled)

	return nil
}
