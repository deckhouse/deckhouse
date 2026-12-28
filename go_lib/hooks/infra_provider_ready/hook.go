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

package infra_provider_ready

import (
	"context"
	"fmt"

	infraproviderv1alpha1 "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	infraproviderstatus "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/status"
	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/sdk"
	"github.com/flant/shell-operator/pkg/kube_events_manager/types"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"

	sdkobjectpatch "github.com/deckhouse/module-sdk/pkg/object-patch"

	"github.com/deckhouse/deckhouse/go_lib/dependency"
)

const (
	infraProviderReadyParameterSnapshotName = "parameters"
	infraProviderV1Alpha1GVK                = "deckhouse.io/v1alpha1/InfraProvider"
)

var infraProviderReadyGVR = schema.GroupVersionResource{
	Group: "deckhouse.io", Version: "v1alpha1", Resource: "infraproviders",
}

type infraProviderReadyParametersSnapshot struct {
	ResourceVersion string `json:"resourceVersion"`
}

type infraProviderStatusPatcher struct {
	client dynamic.Interface
}

func (p infraProviderStatusPatcher) PatchStatus(ctx context.Context, name string, patch []byte, fieldManager string) error {
	_, err := p.client.Resource(infraProviderReadyGVR).Patch(
		ctx, name, k8stypes.ApplyPatchType, patch,
		metav1.PatchOptions{FieldManager: fieldManager}, "status",
	)

	return err
}

func RegisterHook(providerName string) bool {
	return RegisterHookWithNamespace(providerName, "d8-cloud-provider-"+providerName)
}

func RegisterHookWithNamespace(providerName, namespace string) bool {
	return sdk.RegisterFunc(&go_hook.HookConfig{
		OnAfterHelm: &go_hook.OrderedConfig{Order: 21},
		Schedule: []go_hook.ScheduleConfig{
			{Name: "ready", Crontab: "0 * * * * *"},
		},
		Kubernetes: []go_hook.KubernetesConfig{
			{
				Name:       infraProviderReadyParameterSnapshotName,
				ApiVersion: "v1",
				Kind:       "Secret",
				NamespaceSelector: &types.NamespaceSelector{
					NameSelector: &types.NameSelector{MatchNames: []string{namespace}},
				},
				NameSelector: &types.NameSelector{
					MatchNames: []string{namespace + "-parameters"},
				},
				FilterFunc: filterInfraProviderReadyParameters,
			},
		},
	}, dependency.WithExternalDependencies(applyInfraProviderReady(providerName)))
}

func filterInfraProviderReadyParameters(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	return infraProviderReadyParametersSnapshot{ResourceVersion: obj.GetResourceVersion()}, nil
}

func infraProviderV1Alpha1Supported(input *go_hook.HookInput) bool {
	for _, apiVersion := range input.Values.Get("global.discovery.apiVersions").Array() {
		if apiVersion.String() == infraProviderV1Alpha1GVK {
			return true
		}
	}

	return false
}

func applyInfraProviderReady(providerName string) func(context.Context, *go_hook.HookInput, dependency.Container) error {
	return func(ctx context.Context, input *go_hook.HookInput, dc dependency.Container) error {
		if !infraProviderV1Alpha1Supported(input) {
			return nil
		}

		client, err := dc.GetK8sClient()
		if err != nil {
			return fmt.Errorf("get Kubernetes client: %w", err)
		}

		providerObject, err := client.Dynamic().Resource(infraProviderReadyGVR).Get(ctx, providerName, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return nil
		}

		if err != nil {
			return fmt.Errorf("get InfraProvider: %w", err)
		}

		var provider infraproviderv1alpha1.InfraProvider
		if err := sdk.FromUnstructured(providerObject, &provider); err != nil {
			return fmt.Errorf("from unstructured: %w", err)
		}

		previousReady := apimeta.FindStatusCondition(provider.Status.Conditions, infraproviderv1alpha1.ConditionReady)

		parameters, err := sdkobjectpatch.UnmarshalToStruct[infraProviderReadyParametersSnapshot](
			input.Snapshots, infraProviderReadyParameterSnapshotName,
		)
		if err != nil {
			return fmt.Errorf("unmarshal parameters snapshot: %w", err)
		}

		ready := len(parameters) > 0 && parameters[0].ResourceVersion != ""
		observedParametersRV := ""
		reason := "ParametersUnavailable"
		message := "provider parameters Secret is not available"

		if ready {
			observedParametersRV = parameters[0].ResourceVersion
			reason = "Available"
			message = "provider parameters are published"
		}

		return infraproviderstatus.ApplyReadyPatchWithOptions(
			ctx, infraProviderStatusPatcher{client: client.Dynamic()}, providerName, provider.Generation,
			ready, reason, message, observedParametersRV,
			infraproviderstatus.ApplyReadyPatchOptions{PreviousReady: previousReady},
		)
	}
}
