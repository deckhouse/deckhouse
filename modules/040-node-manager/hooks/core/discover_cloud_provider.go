/*
Copyright 2021 Flant JSC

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

package core

import (
	"context"
	"fmt"
	"strings"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/normalize"
	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/sdk"
	"github.com/flant/shell-operator/pkg/kube_events_manager/types"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"sigs.k8s.io/yaml"

	sdkobjectpatch "github.com/deckhouse/module-sdk/pkg/object-patch"

	"github.com/deckhouse/deckhouse/go_lib/dependency"
	"github.com/deckhouse/deckhouse/modules/040-node-manager/hooks/internal/providerzones"
)

const (
	infraProviderParametersSnapshot = "infra_provider_parameters"
	mcmDeploymentSnapshot           = "mcm_deployment"
	dualPublishAnnotation           = "infra-provider.deckhouse.io/dual-publish"
)

type legacyCloudProviderSecret struct {
	Data        map[string]any
	DualPublish bool
}

// applyCloudProviderSecretFilter loads data section from Secret and tries to decode json in all top fields.
func applyCloudProviderSecretFilter(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	data, err := decodeDataFromSecret(obj)
	if err != nil {
		return nil, err
	}

	return legacyCloudProviderSecret{Data: data, DualPublish: obj.GetAnnotations()[dualPublishAnnotation] == "true"}, nil
}

type providerParametersSecret struct {
	Namespace       string
	Name            string
	ResourceVersion string
	ReleaseRevision string
	Data            map[string][]byte
}

func applyProviderParametersSecretFilter(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	if !strings.HasSuffix(obj.GetName(), "-parameters") ||
		(!strings.HasPrefix(obj.GetNamespace(), "d8-cloud-provider-") && !strings.HasPrefix(obj.GetNamespace(), "d8-infra-provider-")) {
		return nil, nil
	}

	secret := &corev1.Secret{}
	if err := sdk.FromUnstructured(obj, secret); err != nil {
		return nil, fmt.Errorf("from unstructured: %w", err)
	}

	data := make(map[string][]byte, 3)

	for _, key := range []string{v1alpha1.SecretKeyCAPIClusterName, v1alpha1.SecretKeyZonesYAML, v1alpha1.SecretKeyMCMParams} {
		if value, found := secret.Data[key]; found {
			data[key] = value
		}
	}

	return providerParametersSecret{
		Namespace:       secret.Namespace,
		Name:            secret.Name,
		ResourceVersion: secret.ResourceVersion,
		ReleaseRevision: secret.Annotations[v1alpha1.AnnotationReleaseRevision],
		Data:            data,
	}, nil
}

type mcmDeploymentParams struct {
	CloudProvider  string
	OrphanVMPeriod string
}

func applyMCMDeploymentFilter(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	deployment := &appsv1.Deployment{}
	if err := sdk.FromUnstructured(obj, deployment); err != nil {
		return nil, fmt.Errorf("from unstructured: %w", err)
	}

	params := mcmDeploymentParams{}

	for _, container := range deployment.Spec.Template.Spec.Containers {
		for _, arg := range container.Args {
			if value, found := strings.CutPrefix(arg, "--cloud-provider="); found {
				params.CloudProvider = strings.Trim(value, `"`)
			}

			if value, found := strings.CutPrefix(arg, "--machine-safety-orphan-vms-period="); found {
				params.OrphanVMPeriod = strings.Trim(value, `"`)
			}
		}
	}

	return params, nil
}

var _ = sdk.RegisterFunc(&go_hook.HookConfig{
	OnBeforeHelm: &go_hook.OrderedConfig{Order: 1},
	Queue:        "/modules/node-manager",
	Kubernetes: []go_hook.KubernetesConfig{
		{
			Name:       "cloud_provider_secret",
			ApiVersion: "v1",
			Kind:       "Secret",
			NamespaceSelector: &types.NamespaceSelector{
				NameSelector: &types.NameSelector{MatchNames: []string{"kube-system"}},
			},
			NameSelector: &types.NameSelector{MatchNames: []string{"d8-node-manager-cloud-provider"}},
			FilterFunc:   applyCloudProviderSecretFilter,
		},
		infraProviderBinding(),
		{
			Name: infraProviderParametersSnapshot, ApiVersion: "v1", Kind: "Secret",
			LabelSelector: &metav1.LabelSelector{
				MatchLabels: map[string]string{
					"infra-provider.deckhouse.io/parameters": "true",
				},
			},
			FilterFunc: applyProviderParametersSecretFilter,
		},
		{
			Name: mcmDeploymentSnapshot, ApiVersion: "apps/v1", Kind: "Deployment",
			NamespaceSelector: &types.NamespaceSelector{NameSelector: &types.NameSelector{MatchNames: []string{"d8-cloud-instance-manager"}}},
			NameSelector:      &types.NameSelector{MatchNames: []string{"machine-controller-manager"}},
			FilterFunc:        applyMCMDeploymentFilter,
		},
	},
}, dependency.WithExternalDependencies(discoverCloudProviderHandler))

func discoverCloudProviderHandler(ctx context.Context, input *go_hook.HookInput, dc dependency.Container) error {
	provider, err := readInfraProvider(input)
	if err != nil {
		return err
	}

	state := infraProviderState(provider)

	legacy, err := readLegacyCloudProvider(input)
	if err != nil {
		return err
	}

	if state == infraProviderModuleDowngraded && legacy != nil && !legacy.DualPublish {
		return projectLegacyCloudProvider(input, legacy)
	}

	if state == infraProviderRejected {
		return retainOnlyLastKnownGoodMCM(ctx, input, dc)
	}

	if state == infraProviderPending && legacy != nil {
		return projectLegacyCloudProvider(input, legacy)
	}

	if state == infraProviderAbsent && legacy != nil && legacy.DualPublish {
		return retainOnlyLastKnownGoodMCM(ctx, input, dc)
	}

	if state == infraProviderActive {
		var previousZones any
		if input.Values.Get("nodeManager.internal.cloudProvider.type").String() == provider.Name {
			previousZones = input.Values.Get("nodeManager.internal.cloudProvider.zones").Value()
		}

		if err := projectInfraProvider(input, provider); err != nil {
			return err
		}

		if err := projectDiscoveredInstanceClassResource(input, provider, dc); err != nil {
			return err
		}

		parameters, err := selectedProviderParameters(input, provider)
		if err != nil {
			return err
		}

		if parameters != nil {
			projectProviderParameters(input, parameters, previousZones)

			return projectInfraProviderMCMParams(input, provider, parameters)
		}

		if provider.Spec.Machines.Engines.CAPI != nil {
			return retainMCMSafetyPeriod(input)
		}
	}

	if legacy != nil && !legacy.DualPublish {
		return projectLegacyCloudProvider(input, legacy)
	}

	return retainOnlyLastKnownGoodMCM(ctx, input, dc)
}

func readLegacyCloudProvider(input *go_hook.HookInput) (*legacyCloudProviderSecret, error) {
	snapshots := input.Snapshots.Get("cloud_provider_secret")
	if len(snapshots) == 0 {
		return nil, nil
	}

	legacy := &legacyCloudProviderSecret{}
	if err := snapshots[0].UnmarshalTo(legacy); err != nil {
		return nil, fmt.Errorf("failder to unmarshal first 'cloud_provider_secret' snapshot: %w", err)
	}

	return legacy, nil
}

func projectLegacyCloudProvider(input *go_hook.HookInput, legacy *legacyCloudProviderSecret) error {
	delete(legacy.Data, v1alpha1.SecretKeyParametersYAML)
	input.Values.Set("nodeManager.internal.cloudProvider", legacy.Data)
	input.Values.Remove("nodeManager.internal.capiEnabled")
	input.Values.Remove("nodeManager.internal.mcmEnabled")
	input.Values.Remove("nodeManager.internal.staticClusterConfigurationEnabled")

	providerType, _ := legacy.Data["type"].(string)
	if raw, found := legacy.Data["mcmParams"]; found {
		mcmParams, ok := raw.(string)
		if !ok {
			return fmt.Errorf("legacy mcmParams must be a string")
		}

		return setMCMSafetyPeriod(input, []byte(mcmParams), defaultMCMSafetyPeriod(providerType))
	}

	input.Values.Set("nodeManager.internal.machineSafetyOrphanVMsPeriod", defaultMCMSafetyPeriod(providerType))

	return nil
}

func retainOnlyLastKnownGoodMCM(ctx context.Context, input *go_hook.HookInput, dc dependency.Container) error {
	input.Values.Remove("nodeManager.internal.cloudProvider")
	input.Values.Remove("nodeManager.internal.capiEnabled")
	input.Values.Remove("nodeManager.internal.mcmEnabled")
	input.Values.Remove("nodeManager.internal.staticClusterConfigurationEnabled")
	input.Values.Remove("nodeManager.internal.machineSafetyOrphanVMsPeriod")

	_, err := setLastKnownGoodMCMParams(ctx, input, dc)

	return err
}

func selectedProviderParameters(input *go_hook.HookInput, provider *v1alpha1.InfraProvider) (*providerParametersSecret, error) {
	if provider == nil || provider.Spec.Machines.ParametersRef == nil {
		return nil, nil
	}

	secrets, err := sdkobjectpatch.UnmarshalToStruct[providerParametersSecret](input.Snapshots, infraProviderParametersSnapshot)
	if err != nil {
		return nil, fmt.Errorf("failed to unmarshal %s snapshot: %w", infraProviderParametersSnapshot, err)
	}

	ref := provider.Spec.Machines.ParametersRef
	if err := normalize.ValidateTrustedNamespace(provider.Name, ref.Namespace); err != nil {
		return nil, fmt.Errorf("%s: %w", v1alpha1.ReasonInvalidReference, err)
	}

	for i := range secrets {
		if secrets[i].Namespace == ref.Namespace && secrets[i].Name == ref.Name {
			return &secrets[i], nil
		}
	}

	return nil, nil
}

func projectProviderParameters(input *go_hook.HookInput, parameters *providerParametersSecret, previousZones any) {
	// projectInfraProvider replaces cloudProvider, so an absent override preserves only the new default.
	if clusterName := string(parameters.Data[v1alpha1.SecretKeyCAPIClusterName]); clusterName != "" {
		input.Values.Set("nodeManager.internal.cloudProvider.capiClusterName", clusterName)
	}

	const zonesPath = "nodeManager.internal.cloudProvider.zones"
	raw, found := parameters.Data[v1alpha1.SecretKeyZonesYAML]
	if !found {
		input.Values.Remove(zonesPath)
		return
	}

	zones, err := providerzones.Decode(raw)
	if err != nil {
		input.Logger.Warn("cannot decode provider zones", "namespace", parameters.Namespace, "secret", parameters.Name, "error", err)
		if previousZones != nil {
			input.Values.Set(zonesPath, previousZones)
		}

		return
	}

	input.Values.Set(zonesPath, zones)
}

func projectInfraProviderMCMParams(input *go_hook.HookInput, provider *v1alpha1.InfraProvider, parameters *providerParametersSecret) error {
	// Match the node-controller's MCM acceptance, confirmed parameters RV and revision checks in
	// images/node-controller/src/internal/cloudprovider/snapshot.go.
	accepted := meta.FindStatusCondition(provider.Status.Conditions, v1alpha1.ConditionMCMAccepted)
	revision := provider.Annotations[v1alpha1.AnnotationReleaseRevision]
	if provider.Spec.Machines.Engines.MCM == nil || accepted == nil || accepted.Status != metav1.ConditionTrue ||
		accepted.ObservedGeneration != provider.Generation || provider.Status.ObservedParametersRV == "" ||
		provider.Status.ObservedParametersRV != parameters.ResourceVersion || revision == "" || parameters.ReleaseRevision != revision {
		return retainMCMSafetyPeriod(input)
	}

	raw, found := parameters.Data[v1alpha1.SecretKeyMCMParams]
	if !found {
		input.Values.Remove("nodeManager.internal.machineSafetyOrphanVMsPeriod")
		return nil
	}

	if err := setMCMSafetyPeriod(input, raw, defaultMCMSafetyPeriod(provider.Name)); err != nil {
		input.Logger.Warn("retaining last-known-good MCM settings", "error", err)
		return retainMCMSafetyPeriod(input)
	}

	return nil
}

func retainMCMSafetyPeriod(input *go_hook.HookInput) error {
	deployment, err := readMCMDeployment(input)
	if err != nil {
		return err
	}

	if deployment.OrphanVMPeriod != "" {
		input.Values.Set("nodeManager.internal.machineSafetyOrphanVMsPeriod", deployment.OrphanVMPeriod)
	}

	return nil
}

func defaultMCMSafetyPeriod(providerType string) string {
	if providerType == "yandex" {
		return "30s"
	}

	return "5m"
}

func setMCMSafetyPeriod(input *go_hook.HookInput, raw []byte, fallback string) error {
	params := struct {
		MachineSafetyOrphanVMsPeriod string `json:"machineSafetyOrphanVMsPeriod"`
	}{}
	if err := yaml.Unmarshal(raw, &params); err != nil {
		return fmt.Errorf("decode mcmParams: %w", err)
	}

	if params.MachineSafetyOrphanVMsPeriod == "" {
		params.MachineSafetyOrphanVMsPeriod = fallback
	}

	input.Values.Set("nodeManager.internal.machineSafetyOrphanVMsPeriod", params.MachineSafetyOrphanVMsPeriod)

	return nil
}

var lkgMCMResources = []struct {
	gvr       schema.GroupVersionResource
	namespace string
}{
	{
		gvr:       schema.GroupVersionResource{Group: "machine.sapcloud.io", Version: "v1alpha1", Resource: "machines"},
		namespace: "d8-cloud-instance-manager",
	},
	{
		gvr:       schema.GroupVersionResource{Group: "machine.sapcloud.io", Version: "v1alpha1", Resource: "machinedeployments"},
		namespace: "d8-cloud-instance-manager",
	},
	{
		gvr:       schema.GroupVersionResource{Group: "machine.sapcloud.io", Version: "v1alpha1", Resource: "machinesets"},
		namespace: "d8-cloud-instance-manager",
	},
	{
		gvr: schema.GroupVersionResource{Group: "deckhouse.io", Version: "v1alpha2", Resource: "instances"},
	},
}

func hasActiveMCMResources(ctx context.Context, dc dependency.Container) (bool, error) {
	client, err := dc.GetK8sClient()
	if err != nil {
		return false, fmt.Errorf("get Kubernetes client for MCM LKG check: %w", err)
	}

	dyn := client.Dynamic()

	for _, target := range lkgMCMResources {
		var (
			list *unstructured.UnstructuredList
			err  error
		)
		if target.namespace != "" {
			list, err = dyn.Resource(target.gvr).Namespace(target.namespace).List(ctx, metav1.ListOptions{Limit: 1})
		} else {
			list, err = dyn.Resource(target.gvr).List(ctx, metav1.ListOptions{Limit: 1})
		}

		if err != nil {
			if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
				continue
			}

			return false, fmt.Errorf("list %s for MCM LKG check: %w", target.gvr.Resource, err)
		}

		if len(list.Items) > 0 {
			return true, nil
		}
	}

	return false, nil
}

func readMCMDeployment(input *go_hook.HookInput) (mcmDeploymentParams, error) {
	deployments, err := sdkobjectpatch.UnmarshalToStruct[mcmDeploymentParams](input.Snapshots, mcmDeploymentSnapshot)
	if err != nil {
		return mcmDeploymentParams{}, fmt.Errorf("failed to unmarshal %s snapshot: %w", mcmDeploymentSnapshot, err)
	}

	if len(deployments) == 0 {
		return mcmDeploymentParams{}, nil
	}

	return deployments[0], nil
}

func setLastKnownGoodMCMParams(ctx context.Context, input *go_hook.HookInput, dc dependency.Container) (bool, error) {
	deployment, err := readMCMDeployment(input)
	if err != nil {
		return false, err
	}

	if deployment.CloudProvider == "" || deployment.OrphanVMPeriod == "" {
		return false, nil
	}

	active, err := hasActiveMCMResources(ctx, dc)
	if err != nil {
		return false, err
	}

	if !active {
		return false, nil
	}

	input.Values.Set("nodeManager.internal.machineSafetyOrphanVMsPeriod", deployment.OrphanVMPeriod)
	input.Values.Set("nodeManager.internal.cloudProvider", map[string]any{"type": deployment.CloudProvider})

	return true, nil
}

func projectDiscoveredInstanceClassResource(input *go_hook.HookInput, provider *v1alpha1.InfraProvider, dc dependency.Container) error {
	class := provider.Spec.Machines.InstanceClass
	if class.APIVersion == "" || class.Kind == "" {
		return nil
	}

	client, err := dc.GetK8sClient()
	if err != nil {
		return fmt.Errorf("get Kubernetes client for InstanceClass discovery: %w", err)
	}

	resource, err := resolveInstanceClassResource(client.Discovery(), class.APIVersion, class.Kind)
	if err != nil {
		return err
	}

	input.Values.Set("nodeManager.internal.cloudProvider.instanceClassResource", resource)

	return nil
}

func resolveInstanceClassResource(discoveryClient discovery.DiscoveryInterface, apiVersion, kind string) (string, error) {
	resources, err := discoveryClient.ServerResourcesForGroupVersion(apiVersion)
	if err != nil {
		return "", fmt.Errorf("discover InstanceClass %s %s: %w", apiVersion, kind, err)
	}

	for _, resource := range resources.APIResources {
		if resource.Kind == kind && !strings.Contains(resource.Name, "/") {
			return resource.Name, nil
		}
	}

	return "", fmt.Errorf("discover InstanceClass %s %s: kind is not served", apiVersion, kind)
}
