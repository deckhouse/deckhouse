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

package hooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/pkg/module_manager/go_hook/metrics"
	"github.com/flant/addon-operator/sdk"
	shelloperator "github.com/flant/shell-operator/pkg"
	"github.com/tidwall/gjson"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

	sdkobjectpatch "github.com/deckhouse/module-sdk/pkg/object-patch"

	"github.com/deckhouse/deckhouse/go_lib/dependency"
)

const (
	multitenancyManager = "multitenancy-manager"
	patchFailedMetric   = "d8_namespace_configurator_patch_failed"
)

var _ = sdk.RegisterFunc(&go_hook.HookConfig{
	Queue: "/modules/namespace-configurator/namespaces_discovery",
	// A policy change may unblock a patch without generating a Namespace event.
	Schedule:     []go_hook.ScheduleConfig{{Name: "retry", Crontab: "*/5 * * * *"}},
	OnBeforeHelm: &go_hook.OrderedConfig{Order: 10},
	Kubernetes: []go_hook.KubernetesConfig{
		{
			Name:       "namespaces",
			ApiVersion: "v1",
			Kind:       "Namespace",
			// Keep project namespaces in the snapshot so BeforeHelm can reconsider them
			// when multitenancy-manager is disabled without a Namespace event.
			LabelSelector: &metav1.LabelSelector{
				MatchExpressions: []metav1.LabelSelectorRequirement{
					{
						Key:      "heritage",
						Operator: metav1.LabelSelectorOpNotIn,
						Values:   []string{"upmeter", "deckhouse"},
					},
				},
			},
			FilterFunc: applyNamespaceFilter,
		},
	},
}, dependency.WithExternalDependencies(handleNamespaceConfiguration))

type Namespace struct {
	Name        string            `json:"name"`
	Annotations map[string]string `json:"annotations"`
	Labels      map[string]string `json:"labels"`
}

func applyNamespaceFilter(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	return Namespace{
		Name:        obj.GetName(),
		Annotations: obj.GetAnnotations(),
		Labels:      obj.GetLabels(),
	}, nil
}

func handleNamespaceConfiguration(ctx context.Context, input *go_hook.HookInput, dc dependency.Container) error {
	namespaces, err := sdkobjectpatch.UnmarshalToStruct[Namespace](input.Snapshots, "namespaces")
	if err != nil {
		return fmt.Errorf("failed to unmarshal namespaces snapshot: %w", err)
	}
	if !multitenancyManagerDisabled(input.Values.Get("global.enabledModules")) {
		namespaces = slices.DeleteFunc(namespaces, func(ns Namespace) bool {
			return ns.Labels["heritage"] == multitenancyManager
		})
	}
	input.MetricsCollector.Expire(patchFailedMetric)
	if len(namespaces) == 0 {
		input.Logger.Debug("Namespaces not found. Skip")
		return nil
	}

	configurations := input.Values.Get("namespaceConfigurator.configurations").Array()

	// Validate all patterns before the first write.
	items := make([]namespaceConfigurationItem, len(configurations))
	for i, configuration := range configurations {
		if err := items[i].Load(configuration); err != nil {
			return fmt.Errorf("load configuration %d: %w", i, err)
		}
	}
	if len(items) == 0 {
		return nil
	}

	client, err := dc.GetK8sClient()
	if err != nil {
		return fmt.Errorf("get Kubernetes client: %w", err)
	}
	// PatchCollector reports errors only after the hook returns. Inspect each
	// response here so an admission denial cannot block BeforeHelm.
	resource := client.Dynamic().Resource(schema.GroupVersionResource{Version: "v1", Resource: "namespaces"})
	failed := make(map[string]bool)
	for i := range items {
		for _, ns := range namespaces {
			patch := makePatch(input, ns, &items[i])
			if patch == nil {
				continue
			}
			data, err := json.Marshal(patch)
			if err != nil {
				return fmt.Errorf("encode patch for namespace %q: %w", ns.Name, err)
			}
			_, err = resource.Patch(ctx, ns.Name, types.MergePatchType, data, shelloperator.DefaultPatchOptions())
			if err == nil {
				continue
			}
			if isMissingNamespace(err, ns.Name) {
				delete(failed, ns.Name)
				continue
			}
			if !isNamespaceRejection(err, ns.Name) {
				return fmt.Errorf("patch namespace %q: %w", ns.Name, err)
			}
			input.Logger.Warn("Namespace patch rejected", slog.String("namespace", ns.Name), slog.Int("configuration", i), slog.Any("error", err))
			failed[ns.Name] = true
		}
	}
	for name := range failed {
		input.MetricsCollector.Set(patchFailedMetric, 1, map[string]string{"target_namespace": name}, metrics.WithGroup(patchFailedMetric))
	}
	return nil
}

// Ignore only the disappearance of the target, not an unavailable API endpoint.
func isMissingNamespace(err error, name string) bool {
	status, ok := errors.AsType[*apierrors.StatusError](err)
	if !ok || !apierrors.IsNotFound(err) {
		return false
	}
	details := status.ErrStatus.Details
	return details != nil && details.Kind == "namespaces" && details.Name == name
}

// Webhooks can return different status reasons. A bare Forbidden may be
// missing RBAC permissions and must still fail the hook.
func isNamespaceRejection(err error, name string) bool {
	status, ok := errors.AsType[*apierrors.StatusError](err)
	if !ok {
		return false
	}
	response := status.Status()
	if response.Code < 400 || response.Code >= 500 {
		return false
	}
	// IsInvalid alone also accepts an unscoped HTTP 422 response.
	if details := response.Details; details != nil && apierrors.IsInvalid(err) &&
		details.Group == "" && details.Kind == "Namespace" && details.Name == name {
		return true
	}
	return strings.HasPrefix(response.Message, `admission webhook "`) && strings.Contains(response.Message, `" denied the request`)
}

func multitenancyManagerDisabled(enabledModules gjson.Result) bool {
	if !enabledModules.IsArray() {
		return false
	}
	for _, name := range enabledModules.Array() {
		if name.Type != gjson.String || name.Str == "" || name.Str == multitenancyManager {
			return false
		}
	}
	return true
}

type namespaceConfigurationItem struct {
	IncludeNames    []string
	ExcludeNames    []string
	Annotations     map[string]interface{}
	Labels          map[string]interface{}
	IncludePatterns []*regexp.Regexp
	ExcludePatterns []*regexp.Regexp
}

func (configItem *namespaceConfigurationItem) Load(result gjson.Result) error {
	configItem.Annotations = make(map[string]interface{})
	for k, v := range result.Get("annotations").Map() {
		if v.Type != gjson.Null {
			configItem.Annotations[k] = v.String()
		} else {
			configItem.Annotations[k] = nil
		}
	}
	configItem.Labels = make(map[string]interface{})
	for k, v := range result.Get("labels").Map() {
		if v.Type != gjson.Null {
			configItem.Labels[k] = v.String()
		} else {
			configItem.Labels[k] = nil
		}
	}
	for _, includeName := range result.Get("includeNames").Array() {
		configItem.IncludeNames = append(configItem.IncludeNames, includeName.String())
	}
	for _, excludeName := range result.Get("excludeNames").Array() {
		configItem.ExcludeNames = append(configItem.ExcludeNames, excludeName.String())
	}
	configItem.IncludePatterns = make([]*regexp.Regexp, len(configItem.IncludeNames))
	for i, s := range configItem.IncludeNames {
		pattern, err := regexp.Compile(s)
		if err != nil {
			return err
		}
		configItem.IncludePatterns[i] = pattern
	}
	configItem.ExcludePatterns = make([]*regexp.Regexp, len(configItem.ExcludeNames))
	for i, s := range configItem.ExcludeNames {
		pattern, err := regexp.Compile(s)
		if err != nil {
			return err
		}
		configItem.ExcludePatterns[i] = pattern
	}
	return nil
}

func makePatch(input *go_hook.HookInput, ns Namespace, configItem *namespaceConfigurationItem) interface{} {
	var newAnnotations = make(map[string]interface{})
	var newLabels = make(map[string]interface{})
	var mergePatch interface{}
	var matched = false

	input.Logger.Debug("Matching exclude patterns for namespace", slog.String("namespace", ns.Name))
	for _, r := range configItem.ExcludePatterns {
		if r.MatchString(ns.Name) {
			input.Logger.Debug("Skip configuring excluded namespace", slog.String("namespace", ns.Name))
			return mergePatch
		}
	}

	input.Logger.Debug("Matching include patterns for namespace", slog.String("namespace", ns.Name))
	for _, r := range configItem.IncludePatterns {
		if r.MatchString(ns.Name) {
			matched = true
		}
	}
	if !matched {
		input.Logger.Debug("Skip configuring not matched namespace", slog.String("namespace", ns.Name))
		return mergePatch
	}

ALOOP:
	for ck, cv := range configItem.Annotations {
		found := false
		for nk, nv := range ns.Annotations {
			if ck == nk {
				found = true
				if cv != nil && cv.(string) == nv {
					input.Logger.Debug("Annotation already set for namespace", slog.String("key", ck), slog.Any("value", cv), slog.String("namespace", ns.Name))
					continue ALOOP
				}
			}
		}
		if cv == nil && !found {
			input.Logger.Debug("Annotation already unset for namespace", slog.String("key", ck), slog.String("namespace", ns.Name))
			continue ALOOP
		}
		input.Logger.Debug("Setting annotation for namespace", slog.String("key", ck), slog.Any("value", cv), slog.String("namespace", ns.Name))
		newAnnotations[ck] = cv
	}

LLOOP:
	for ck, cv := range configItem.Labels {
		found := false
		for nk, nv := range ns.Labels {
			if ck == nk {
				found = true
				if cv != nil && cv.(string) == nv {
					input.Logger.Debug("Label already set for namespace", slog.String("key", ck), slog.Any("value", cv), slog.String("namespace", ns.Name))
					continue LLOOP
				}
			}
		}
		if cv == nil && !found {
			input.Logger.Debug("Label already unset for namespace", slog.String("key", ck), slog.String("namespace", ns.Name))
			continue LLOOP
		}
		input.Logger.Debug("Setting label for namespace", slog.String("key", ck), slog.Any("value", cv), slog.String("namespace", ns.Name))
		newLabels[ck] = cv
	}

	if len(newAnnotations) != 0 || len(newLabels) != 0 {
		var newMetadata = make(map[string]interface{})
		if len(newAnnotations) != 0 {
			newMetadata["annotations"] = newAnnotations
		}
		if len(newLabels) != 0 {
			newMetadata["labels"] = newLabels
		}
		mergePatch = map[string]interface{}{
			"metadata": newMetadata,
		}
	}

	return mergePatch
}
