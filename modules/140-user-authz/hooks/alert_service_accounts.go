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
	"context"
	"fmt"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/pkg/module_manager/go_hook/metrics"
	"github.com/flant/addon-operator/sdk"
	kemtypes "github.com/flant/shell-operator/pkg/kube_events_manager/types"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	sdkobjectpatch "github.com/deckhouse/module-sdk/pkg/object-patch"
)

const (
	serviceAccountsNamespace  = "d8-service-accounts"
	serviceAccountUsageMetric = "d8_user_authz_service_account_usage"
)

var serviceAccountsSelector = &kemtypes.NamespaceSelector{
	NameSelector: &kemtypes.NameSelector{MatchNames: []string{serviceAccountsNamespace}},
}

// Keep pod events independent of the existing binding watches. The API server
// selects the pods for both LIST and WATCH. Only flags reach the hook snapshots.
var _ = sdk.RegisterFunc(&go_hook.HookConfig{
	Queue: "/modules/user-authz/service-accounts",
	Kubernetes: []go_hook.KubernetesConfig{
		{
			Name:              "service_accounts",
			ApiVersion:        "v1",
			Kind:              "ServiceAccount",
			NamespaceSelector: serviceAccountsSelector,
			FilterFunc: func(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
				return obj.GetName() == "default", nil
			},
		},
		{
			Name:              "running_default_pods",
			ApiVersion:        "v1",
			Kind:              "Pod",
			NamespaceSelector: serviceAccountsSelector,
			FieldSelector: &kemtypes.FieldSelector{
				MatchExpressions: []kemtypes.FieldSelectorRequirement{
					{Field: "spec.serviceAccountName", Operator: "Equals", Value: "default"},
					{Field: "status.phase", Operator: "Equals", Value: "Running"},
				},
			},
			FilterFunc: filterRunningDefaultPod,
		},
	},
}, handleServiceAccounts)

func filterRunningDefaultPod(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	account, _, err := unstructured.NestedString(obj.Object, "spec", "serviceAccountName")
	if err != nil {
		return nil, fmt.Errorf("read pod service account: %w", err)
	}
	phase, _, err := unstructured.NestedString(obj.Object, "status", "phase")
	if err != nil {
		return nil, fmt.Errorf("read pod phase: %w", err)
	}
	if account != "default" || phase != "Running" {
		return nil, nil
	}
	return true, nil
}

func handleServiceAccounts(_ context.Context, input *go_hook.HookInput) error {
	var hasDefault, hasOther bool
	for isDefault, err := range sdkobjectpatch.SnapshotIter[bool](input.Snapshots.Get("service_accounts")) {
		if err != nil {
			return fmt.Errorf("iterate service accounts: %w", err)
		}
		if isDefault {
			hasDefault = true
		} else {
			hasOther = true
		}
	}
	// The metrics store applies individual Set operations in order. When the
	// reason changes within a snapshot, publish the new one before clearing the old.
	signals := [...]struct {
		name    string
		present bool
	}{
		{"non_default", hasOther},
		{"default_present", hasDefault},
		{"running_pod", len(input.Snapshots.Get("running_default_pods")) > 0},
	}
	for _, present := range []bool{true, false} {
		for _, signal := range signals {
			if signal.present == present {
				setServiceAccountSignal(input, signal.name, present)
			}
		}
	}
	return nil
}

// Each signal has a single writer. Use fixed gauges so refreshing a snapshot
// cannot expire the other hook's signals or clear them between updates.
func setServiceAccountSignal(input *go_hook.HookInput, signal string, present bool) {
	var value float64
	if present {
		value = 1
	}
	input.MetricsCollector.Set(serviceAccountUsageMetric, value, map[string]string{"signal": signal}, metrics.WithGroup(""))
}

// An omitted ServiceAccount namespace inherits the RoleBinding namespace.
// ClusterRoleBindings have no namespace. Group membership alone is too broad.
func bindsDefaultServiceAccount(subjects []rbacv1.Subject, bindingNamespace string) bool {
	for _, subject := range subjects {
		switch subject.Kind {
		case rbacv1.ServiceAccountKind:
			namespace := subject.Namespace
			if namespace == "" {
				namespace = bindingNamespace
			}
			if namespace == serviceAccountsNamespace && subject.Name == "default" {
				return true
			}
		case rbacv1.UserKind:
			if subject.Name == "system:serviceaccount:"+serviceAccountsNamespace+":default" {
				return true
			}
		}
	}
	return false
}
