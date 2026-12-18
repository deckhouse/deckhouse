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

package hooks

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/sdk"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"

	"github.com/deckhouse/deckhouse/go_lib/dependency"
)

const grantWebhookRulesValuesPath = "multitenancyManager.internal.grantWebhookRules"

// grantWebhookRule is one (group, resource) the cluster-objects grant webhooks intercept.
// templates/cluster-objects-controller/grant-webhooks.yaml turns each into a CREATE/UPDATE rule
// on every version of the namespaced resource.
type grantWebhookRule struct {
	APIGroup                 string `json:"apiGroup"`
	Resource                 string `json:"resource"`
	LoadBalancerOnly         bool   `json:"loadBalancerOnly,omitempty"`
	VolumeClaimTemplatesOnly bool   `json:"volumeClaimTemplatesOnly,omitempty"`
}

type grantWebhookResource struct {
	group    string
	resource string
}

type grantRegistration struct {
	Name        string
	Enforcement string
	Group       string
	Kind        string
}

type grantReference struct {
	Name             string
	Definition       string
	APIGroups        []string
	Resources        []string
	LoadBalancerOnly bool
}

var volumeClaimTemplateReferences = map[string]struct{}{
	"storageclasses-statefulset-claims":            {},
	"storageclasses-statefulset-claims-annotation": {},
	"storageclasses-pod-ephemeral":                 {},
	"storageclasses-pod-ephemeral-annotation":      {},
	"storageclasses-apps-ephemeral":                {},
	"storageclasses-apps-ephemeral-annotation":     {},
	"storageclasses-batch-ephemeral":               {},
	"storageclasses-batch-ephemeral-annotation":    {},
}

func (ref grantReference) isVolumeClaimTemplateReference() bool {
	_, ok := volumeClaimTemplateReferences[ref.Name]
	return ok && ref.Definition == "storageclasses"
}

// The rules are values, not objects: Helm renders both webhook configurations, so they are part
// of the module release and go away with it when the module is disabled. Any values change made
// here, from this queue too, schedules a module run, and Helm applies the new rules. OnBeforeHelm
// recomputes them before every render, so the release never sees rules from an older snapshot.
var _ = sdk.RegisterFunc(&go_hook.HookConfig{
	// A definition can precede its API, and a CRD can be removed or change scope.
	Schedule:     []go_hook.ScheduleConfig{{Name: "grant_admission_discovery", Crontab: "0 */5 * * * *"}},
	Queue:        "/modules/160-multitenancy-manager",
	OnBeforeHelm: &go_hook.OrderedConfig{Order: 10},
	Kubernetes: []go_hook.KubernetesConfig{
		{
			Name: "grantResourceCRDs", ApiVersion: "apiextensions.k8s.io/v1", Kind: "CustomResourceDefinition",
			FilterFunc: filterGrantCRD,
		},
		{
			Name:       "registrations",
			ApiVersion: "multitenancy.deckhouse.io/v1alpha1",
			Kind:       "GrantableClusterResourceDefinition",
			FilterFunc: filterRegistrations,
		},
		{
			Name:       "references",
			ApiVersion: "multitenancy.deckhouse.io/v1alpha1",
			Kind:       "GrantableClusterResourceReference",
			FilterFunc: filterReferences,
		},
	},
}, dependency.WithExternalDependencies(discoverGrantWebhookRules))

// CRD establishment may follow the creation event. Do not wake the hook for changes
// to the schema or the conversion webhook that do not affect availability.
func filterGrantCRD(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	conditions, _, _ := unstructured.NestedSlice(obj.Object, "status", "conditions")
	for _, raw := range conditions {
		c, _ := raw.(map[string]any)
		if c["type"] == "Established" {
			return c["status"], nil
		}
	}
	return "", nil
}

type grantReadResource struct {
	APIGroup string `json:"apiGroup"`
	Resource string `json:"resource"`
	Kind     string `json:"kind"`
}

const grantResourcesPath = "multitenancyManager.internal.grantAdmissionResources"

func discoverGrantWebhookRules(_ context.Context, input *go_hook.HookInput, dc dependency.Container) error {
	wanted := make(map[schema.GroupKind]bool)
	for _, snap := range input.Snapshots.Get("registrations") {
		var def grantRegistration
		if err := snap.UnmarshalTo(&def); err != nil {
			return err
		}
		if def.Kind != "" && def.Enforcement != "External" {
			wanted[schema.GroupKind{Group: def.Group, Kind: def.Kind}] = true
		}
	}
	resources := []grantReadResource{}
	if len(wanted) > 0 {
		client, err := dc.GetK8sClient()
		if err != nil {
			return err
		}
		var previous []grantReadResource
		if raw := input.Values.Get(grantResourcesPath); raw.IsArray() {
			if err := json.Unmarshal([]byte(raw.Raw), &previous); err != nil {
				return err
			}
		}
		resources, err = grantAdmissionResources(client.Discovery(), wanted, previous)
		if err != nil {
			input.Logger.Warn("partial grant discovery, retaining known mappings until the next discovery", "error", err)
		}
	}
	input.Values.Set(grantResourcesPath, resources)
	input.Values.Set(grantWebhookRulesValuesPath, grantableWebhookRules(input))
	return nil
}

// Only fields used to build webhook rules should trigger a new hook run.
func filterRegistrations(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	enforcement, _, _ := unstructured.NestedString(obj.Object, "spec", "enforcement")
	group, _, _ := unstructured.NestedString(obj.Object, "spec", "grantedResource", "apiGroup")
	kind, _, _ := unstructured.NestedString(obj.Object, "spec", "grantedResource", "kind")
	return grantRegistration{Name: obj.GetName(), Enforcement: enforcement, Group: group, Kind: kind}, nil
}

// Only optimize a Service if every path (including fallbacks and version-specific
// entries) requires LoadBalancer. An unrecognized or missing predicate keeps the call.
func onlyLoadBalancer(obj *unstructured.Unstructured) bool {
	paths, _, err := unstructured.NestedSlice(obj.Object, "spec", "fieldPaths")
	if err != nil || len(paths) == 0 {
		return false
	}
	for _, raw := range paths {
		path, ok := raw.(map[string]any)
		if !ok {
			return false
		}
		match, ok := path["match"].(map[string]any)
		if !ok || match["fieldPath"] != "$.spec.type" || match["equals"] != "LoadBalancer" {
			return false
		}
		if _, exists := match["in"]; exists {
			return false
		}
	}
	return true
}

func filterReferences(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	definition, _, _ := unstructured.NestedString(obj.Object, "spec", "grantableClusterResourceName")
	groups, _, _ := unstructured.NestedFieldNoCopy(obj.Object, "spec", "rule", "apiGroups")
	resources, _, _ := unstructured.NestedFieldNoCopy(obj.Object, "spec", "rule", "resources")
	return grantReference{
		Name:             obj.GetName(),
		LoadBalancerOnly: onlyLoadBalancer(obj),
		Definition:       definition,
		APIGroups:        toStringSlice(groups),
		Resources:        toStringSlice(resources),
	}, nil
}

// grantableWebhookRules derives the admission webhook rules from the registered
// GrantableClusterResourceReference paths: one rule per (group, resource) of their rule, but only for
// references whose target GrantableClusterResourceDefinition exists and is Managed. Versions are
// matched with "*" in the template (the controller selects the right path per version). The result is
// sorted, so the values change only when the set of rules does.
func grantableWebhookRules(input *go_hook.HookInput) []grantWebhookRule {
	// Enforcement mode by definition name; absent ⇒ the reference is dangling and intercepts nothing.
	enforcement := make(map[string]string)
	for _, snap := range input.Snapshots.Get("registrations") {
		var def grantRegistration
		if err := snap.UnmarshalTo(&def); err != nil {
			continue
		}
		enforcement[def.Name] = def.Enforcement
	}

	lbOnly := true
	templatesOnly := make(map[grantWebhookResource]bool)

	for _, snap := range input.Snapshots.Get("references") {
		var ref grantReference
		if err := snap.UnmarshalTo(&ref); err != nil {
			continue
		}
		// Skip dangling references and those pointing at External-enforcement definitions.
		if e, ok := enforcement[ref.Definition]; !ok || e == "External" {
			continue
		}
		if !ref.LoadBalancerOnly && (slices.Contains(ref.APIGroups, "") || slices.Contains(ref.APIGroups, "*")) && (slices.Contains(ref.Resources, "services") || slices.Contains(ref.Resources, "*")) {
			lbOnly = false
		}
		templateOnly := ref.isVolumeClaimTemplateReference()
		for _, g := range ref.APIGroups {
			if g == "*" {
				// The CRD refuses "*" in apiGroups now (a wildcard would silently intercept
				// nothing, see the schema description). This stays as the safety net for an
				// object stored before that rule existed: it is omitted from the static webhook
				// rules rather than turned into a catch-all on every namespaced object.
				continue
			}
			for _, res := range ref.Resources {
				key := grantWebhookResource{group: g, resource: res}
				only, seen := templatesOnly[key]
				templatesOnly[key] = (!seen || only) && templateOnly
			}
		}
	}

	rules := make([]grantWebhookRule, 0, len(templatesOnly))
	for key, only := range templatesOnly {
		rules = append(rules, grantWebhookRule{APIGroup: key.group, Resource: key.resource, VolumeClaimTemplatesOnly: only, LoadBalancerOnly: lbOnly && key.group == "" && key.resource == "services"})
	}
	slices.SortFunc(rules, compareGrantRules)
	return rules
}

func compareGrantRules(a, b grantWebhookRule) int {
	return cmp.Or(cmp.Compare(a.APIGroup, b.APIGroup), cmp.Compare(a.Resource, b.Resource))
}

func toStringSlice(v any) []string {
	items, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		if s, ok := it.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// Resolve the actual plural and scope, never a resource name supplied by a definition.
// Query only registered groups so unrelated unavailable aggregated APIs do not block MTM.
func grantAdmissionResources(dc discovery.DiscoveryInterface, wanted map[schema.GroupKind]bool, previous []grantReadResource) ([]grantReadResource, error) {
	groups, err := dc.ServerGroups()
	failed := make(map[string]bool)
	selected := make(map[string]bool)
	for key := range wanted {
		selected[key.Group] = true
	}
	var errs []error
	if err != nil {
		errs = append(errs, err)
		failed = selected
	}
	seen := make(map[grantReadResource]bool)
	resolved := make(map[schema.GroupKind]bool)
	if err == nil {
		for _, g := range groups.Groups {
			if !selected[g.Name] || g.Name == "*" {
				continue
			}
			for _, v := range g.Versions {
				list, err := dc.ServerResourcesForGroupVersion(v.GroupVersion)
				if apierrors.IsNotFound(err) {
					continue
				}
				if err != nil {
					failed[g.Name] = true
					errs = append(errs, fmt.Errorf("read %s: %w", v.GroupVersion, err))
					continue
				}
				for _, r := range list.APIResources {
					key := schema.GroupKind{Group: g.Name, Kind: r.Kind}
					if !wanted[key] || r.Name == "" || strings.ContainsAny(r.Name, "/*") {
						continue
					}
					resolved[key] = true
					if !r.Namespaced {
						seen[grantReadResource{APIGroup: g.Name, Kind: r.Kind, Resource: r.Name}] = true
					}
				}
			}
		}
	}
	// Never resurrect a removed registration or overwrite a fresh scope or plural.
	for _, old := range previous {
		key := schema.GroupKind{Group: old.APIGroup, Kind: old.Kind}
		if wanted[key] && failed[key.Group] && !resolved[key] && key.Group != "*" && old.Resource != "" && !strings.ContainsAny(old.Resource, "/*") {
			seen[old] = true
		}
	}
	out := make([]grantReadResource, 0, len(seen))
	for rule := range seen {
		out = append(out, rule)
	}
	slices.SortFunc(out, func(a, b grantReadResource) int {
		return cmp.Or(cmp.Compare(a.APIGroup, b.APIGroup), cmp.Compare(a.Resource, b.Resource), cmp.Compare(a.Kind, b.Kind))
	})
	return out, errors.Join(errs...)
}
