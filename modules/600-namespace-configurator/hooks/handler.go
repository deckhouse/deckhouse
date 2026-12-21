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
	"maps"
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

const namespaceMode = "projects.deckhouse.io/managed-through-namespace"

type Namespace struct {
	UID             string            `json:"uid,omitempty"`
	ResourceVersion string            `json:"resourceVersion,omitempty"`
	Name            string            `json:"name"`
	Annotations     map[string]string `json:"annotations"`
	Labels          map[string]string `json:"labels"`
}

func applyNamespaceFilter(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	ns := Namespace{
		Name:        obj.GetName(),
		Annotations: obj.GetAnnotations(),
		Labels:      obj.GetLabels(),
	}
	if ns.Labels[namespaceMode] == "true" {
		ns.UID = string(obj.GetUID())
		ns.ResourceVersion = obj.GetResourceVersion()
	}
	return ns, nil
}

func handleNamespaceConfiguration(ctx context.Context, input *go_hook.HookInput, dc dependency.Container) error {
	namespaces, err := sdkobjectpatch.UnmarshalToStruct[Namespace](input.Snapshots, "namespaces")
	if err != nil {
		return fmt.Errorf("failed to unmarshal namespaces snapshot: %w", err)
	}
	mtmEnabled := !multitenancyManagerDisabled(input.Values.Get("global.enabledModules"))
	if mtmEnabled {
		namespaces = slices.DeleteFunc(namespaces, func(ns Namespace) bool {
			// Legacy namespace management also sets managed-through-namespace,
			// but still renders a template. Resume configuration only once
			// the controller has linked a template-free main namespace.
			_, templated := ns.Labels["projects.deckhouse.io/project-template"]
			linked := ns.Labels[namespaceMode] == "true" &&
				ns.Labels["projects.deckhouse.io/project"] == ns.Name &&
				ns.Labels["projects.deckhouse.io/adopted"] == "true" &&
				ns.Labels["projects.deckhouse.io/namespace-outside-release"] == "true" && !templated
			return ns.Labels["heritage"] == multitenancyManager && !linked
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
	applyPatch := func(name string, patch map[string]any, source slog.Attr) error {
		if patch == nil {
			return nil
		}
		data, err := json.Marshal(patch)
		if err != nil {
			return fmt.Errorf("encode patch for namespace %q: %w", name, err)
		}
		_, err = resource.Patch(ctx, name, types.MergePatchType, data, shelloperator.DefaultPatchOptions())
		if err == nil {
			return nil
		}
		if isMissingNamespace(err, name) {
			delete(failed, name)
			return nil
		}
		if !isNamespaceRejection(err, name) {
			return fmt.Errorf("patch namespace %q: %w", name, err)
		}
		input.Logger.Warn("Namespace patch rejected", slog.String("namespace", name), source, slog.Any("error", err))
		failed[name] = true
		return nil
	}
	for _, ns := range namespaces {
		if mtmEnabled && ns.Labels[namespaceMode] == "true" {
			patch, err := namespaceModePatch(ns, items)
			if err != nil {
				return err
			}
			if err := applyPatch(ns.Name, patch, slog.Bool("combined", true)); err != nil {
				return err
			}
			continue
		}
		for i := range items {
			if !items[i].matches(ns.Name) {
				continue
			}
			if err := applyPatch(ns.Name, makePatch(ns, &items[i], false), slog.Int("configuration", i)); err != nil {
				return err
			}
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

func (configItem *namespaceConfigurationItem) matches(name string) bool {
	matches := func(pattern *regexp.Regexp) bool { return pattern.MatchString(name) }
	return !slices.ContainsFunc(configItem.ExcludePatterns, matches) && slices.ContainsFunc(configItem.IncludePatterns, matches)
}

// A patch for a linked namespace must not outlive the snapshot that authorized
// it. Fold matching rules in order so our first write cannot invalidate the rest.
func namespaceModePatch(ns Namespace, items []namespaceConfigurationItem) (map[string]any, error) {
	combined := namespaceConfigurationItem{Annotations: map[string]any{}, Labels: map[string]any{}}
	for i := range items {
		if items[i].matches(ns.Name) {
			maps.Copy(combined.Annotations, items[i].Annotations)
			maps.Copy(combined.Labels, items[i].Labels)
		}
	}
	patch := makePatch(ns, &combined, true)
	if patch != nil && (ns.UID == "" || ns.ResourceVersion == "") {
		return nil, fmt.Errorf("missing UID or resourceVersion for namespace %q", ns.Name)
	}
	return patch, nil
}

func makePatch(ns Namespace, item *namespaceConfigurationItem, protected bool) map[string]any {
	annotations := map[string]any{}
	for key, value := range item.Annotations {
		if protected && (key == "helm.sh/resource-policy" || strings.HasPrefix(key, "projects.deckhouse.io/")) {
			continue
		}
		if old, found := ns.Annotations[key]; (found && old != value) || (!found && value != nil) {
			annotations[key] = value
		}
	}
	labels := map[string]any{}
	for key, value := range item.Labels {
		if protected && ((key == "heritage" && ns.Labels[key] == multitenancyManager) ||
			key == "kubernetes.io/metadata.name" || key == "multitenancy.deckhouse.io/project-managed-by-namespace" ||
			strings.HasPrefix(key, "projects.deckhouse.io/") || strings.HasPrefix(key, "quota.projects.deckhouse.io/")) {
			continue
		}
		if old, found := ns.Labels[key]; (found && old != value) || (!found && value != nil) {
			labels[key] = value
		}
	}
	if len(annotations) == 0 && len(labels) == 0 {
		return nil
	}
	metadata := map[string]any{}
	if protected {
		metadata["uid"] = ns.UID
		metadata["resourceVersion"] = ns.ResourceVersion
	}
	if len(annotations) != 0 {
		metadata["annotations"] = annotations
	}
	if len(labels) != 0 {
		metadata["labels"] = labels
	}
	return map[string]any{"metadata": metadata}
}
