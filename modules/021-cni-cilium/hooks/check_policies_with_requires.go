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

/*
Cilium 1.19 changed the type of fromRequires/toRequires to []string with MaxItems=0.
Since then the agent fails to decode the whole CNP/CCNP list if at least one policy still
has a non-empty value there, and exits after k8s-sync-timeout on every node.

Cilium 1.20 removed Kafka and proxylib L7 policy support (rules.kafka, rules.l7proto, rules.l7).
Without blocking the upgrade before CRD replacement, those L7 restrictions would be dropped while
the L4 port rule would continue allowing traffic.

This hook finds such policies, exposes metrics per policy and blocks the release
with Cilium 1.19/1.20 or later through the module requirement.
*/

package hooks

import (
	"context"
	"fmt"
	"slices"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/pkg/module_manager/go_hook/metrics"
	"github.com/flant/addon-operator/sdk"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	sdkobjectpatch "github.com/deckhouse/module-sdk/pkg/object-patch"

	"github.com/deckhouse/deckhouse/go_lib/dependency/requirements"
)

const (
	policiesWithRequiresMetricsGroup  = "d8_cni_cilium_policies_with_requires"
	policiesWithRequiresMetricName    = "d8_cni_cilium_policy_with_requires_fields"
	policiesWithRemovedL7MetricsGroup = "d8_cni_cilium_policies_with_removed_l7"
	policiesWithRemovedL7MetricName   = "d8_cni_cilium_policy_with_removed_l7_rules"
	// DeprecatedPoliciesRequirementKey is read by the ciliumReadyForUpgradeTo requirement check.
	DeprecatedPoliciesRequirementKey = "cniCilium:deprecatedPolicies"
)

// DeprecatedPoliciesState holds a single consistent snapshot of deprecated CNP/CCNP findings
// so requirement checks never read mixed values across two hook executions.
type DeprecatedPoliciesState struct {
	RequiresCount int      `json:"requiresCount"`
	RemovedL7     []string `json:"removedL7"`
}

var _ = sdk.RegisterFunc(&go_hook.HookConfig{
	Queue: "/modules/cni-cilium/policies-with-requires",
	Kubernetes: []go_hook.KubernetesConfig{
		{
			Name:       "cnp",
			ApiVersion: "cilium.io/v2",
			Kind:       "CiliumNetworkPolicy",
			FilterFunc: filterDeprecatedPolicy,
		},
		{
			Name:       "ccnp",
			ApiVersion: "cilium.io/v2",
			Kind:       "CiliumClusterwideNetworkPolicy",
			FilterFunc: filterDeprecatedPolicy,
		},
	},
}, handleDeprecatedPolicies)

type deprecatedPolicy struct {
	Kind         string `json:"kind"`
	Namespace    string `json:"namespace"`
	Name         string `json:"name"`
	HasRequires  bool   `json:"hasRequires,omitempty"`
	HasRemovedL7 bool   `json:"hasRemovedL7,omitempty"`
}

func (p deprecatedPolicy) ref() string {
	if p.Namespace != "" {
		return fmt.Sprintf("%s/%s/%s", p.Kind, p.Namespace, p.Name)
	}
	return fmt.Sprintf("%s/%s", p.Kind, p.Name)
}

func filterDeprecatedPolicy(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	// Read the cached object in place. NestedMap and NestedSlice deep-copy the entire subtree.
	var specs []interface{}
	if spec, ok := obj.Object["spec"].(map[string]interface{}); ok {
		specs = append(specs, spec)
	}
	if list, ok := obj.Object["specs"].([]interface{}); ok {
		specs = append(specs, list...)
	}

	var hasRequires, hasRemovedL7 bool
	for _, s := range specs {
		spec, ok := s.(map[string]interface{})
		if !ok {
			continue
		}
		if !hasRequires && (hasNonEmptyField(spec, "fromRequires", "ingress", "ingressDeny") ||
			hasNonEmptyField(spec, "toRequires", "egress", "egressDeny")) {
			hasRequires = true
		}
		if !hasRemovedL7 && hasRemovedL7Rules(spec) {
			hasRemovedL7 = true
		}
		if hasRequires && hasRemovedL7 {
			break
		}
	}

	if hasRequires || hasRemovedL7 {
		return deprecatedPolicy{
			Kind:         obj.GetKind(),
			Namespace:    obj.GetNamespace(),
			Name:         obj.GetName(),
			HasRequires:  hasRequires,
			HasRemovedL7: hasRemovedL7,
		}, nil
	}

	return nil, nil
}

func hasNonEmptyField(spec map[string]interface{}, field string, ruleKeys ...string) bool {
	for _, key := range ruleKeys {
		rules, _ := spec[key].([]interface{})
		for _, r := range rules {
			rule, ok := r.(map[string]interface{})
			if !ok {
				continue
			}
			if values, ok := rule[field].([]interface{}); ok && len(values) > 0 {
				return true
			}
		}
	}
	return false
}

func hasRemovedL7Rules(spec map[string]interface{}) bool {
	for _, direction := range []string{"ingress", "egress"} {
		rules, _ := spec[direction].([]interface{})
		for _, r := range rules {
			rule, ok := r.(map[string]interface{})
			if !ok {
				continue
			}
			toPorts, _ := rule["toPorts"].([]interface{})
			for _, tp := range toPorts {
				portRule, ok := tp.(map[string]interface{})
				if !ok {
					continue
				}
				l7Rules, ok := portRule["rules"].(map[string]interface{})
				if !ok {
					continue
				}
				if kafka, ok := l7Rules["kafka"].([]interface{}); ok && len(kafka) > 0 {
					return true
				}
				if l7, ok := l7Rules["l7"].([]interface{}); ok && len(l7) > 0 {
					return true
				}
				if l7proto, ok := l7Rules["l7proto"].(string); ok && l7proto != "" {
					return true
				}
			}
		}
	}
	return false
}

func handleDeprecatedPolicies(_ context.Context, input *go_hook.HookInput) error {
	input.MetricsCollector.Expire(policiesWithRequiresMetricsGroup)
	input.MetricsCollector.Expire(policiesWithRemovedL7MetricsGroup)

	requiresCount := 0
	removedL7Policies := make([]string, 0)

	for _, snapshotName := range []string{"cnp", "ccnp"} {
		for policy, err := range sdkobjectpatch.SnapshotIter[deprecatedPolicy](input.Snapshots.Get(snapshotName)) {
			if err != nil {
				return fmt.Errorf("failed to iterate over %q snapshots: %w", snapshotName, err)
			}

			labels := map[string]string{
				"kind":      policy.Kind,
				"namespace": policy.Namespace,
				"name":      policy.Name,
			}

			if policy.HasRequires {
				requiresCount++
				input.MetricsCollector.Set(
					policiesWithRequiresMetricName,
					1,
					labels,
					metrics.WithGroup(policiesWithRequiresMetricsGroup),
				)
			}

			if policy.HasRemovedL7 {
				removedL7Policies = append(removedL7Policies, policy.ref())
				input.MetricsCollector.Set(
					policiesWithRemovedL7MetricName,
					1,
					labels,
					metrics.WithGroup(policiesWithRemovedL7MetricsGroup),
				)
			}
		}
	}

	slices.Sort(removedL7Policies)

	requirements.SaveValue(DeprecatedPoliciesRequirementKey, DeprecatedPoliciesState{
		RequiresCount: requiresCount,
		RemovedL7:     removedL7Policies,
	})

	return nil
}
