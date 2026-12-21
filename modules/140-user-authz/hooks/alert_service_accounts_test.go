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
	"fmt"

	kem "github.com/flant/shell-operator/pkg/kube_events_manager"
	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/utils/ptr"

	"github.com/deckhouse/deckhouse/pkg/metrics-storage/operation"
	. "github.com/deckhouse/deckhouse/testing/hooks"
)

func usageGauge(signal string, value float64) operation.MetricOperation {
	return operation.MetricOperation{
		Name:   "d8_user_authz_service_account_usage",
		Labels: map[string]string{"signal": signal},
		Action: operation.ActionGaugeSet,
		Value:  ptr.To(value),
	}
}

var _ = Describe("User-authz hooks :: alert_service_accounts", func() {
	f := HookExecutionConfigInit(`{"userAuthz":{"internal":{}}}`, `{}`)

	accounts := func(names ...string) string {
		var state string
		for _, name := range names {
			state += fmt.Sprintf("\n---\napiVersion: v1\nkind: ServiceAccount\nmetadata: {namespace: d8-service-accounts, name: %s}\n", name)
		}
		return state
	}
	pod := func(name, namespace, account, phase string) string {
		return fmt.Sprintf(`
---
apiVersion: v1
kind: Pod
metadata: {name: %s, namespace: %s}
spec: {serviceAccountName: %s}
status: {phase: %s}
`, name, namespace, account, phase)
	}
	check := func(state string, other, present, running float64) {
		f.BindingContexts.Set(f.KubeStateSet(state))
		f.RunHook()
		Expect(f).To(ExecuteSuccessfully())
		Expect(f.MetricsCollector.CollectedMetrics()).To(ConsistOf(
			usageGauge("non_default", other),
			usageGauge("default_present", present),
			usageGauge("running_pod", running),
		))
		ops := f.MetricsCollector.CollectedMetrics()
		for i := 1; i < len(ops); i++ {
			Expect(*ops[i-1].Value).To(BeNumerically(">=", *ops[i].Value))
		}
	}

	It("clears all signals on an empty initial synchronization", func() {
		check("", 0, 0, 0)
	})

	It("tracks accounts in the exact namespace and clears the last one", func() {
		check("apiVersion: v1\nkind: ServiceAccount\nmetadata: {namespace: d8-service-accounts-other, name: client}\n", 0, 0, 0)
		check(accounts("default"), 0, 1, 0)
		check(accounts("default", "first", "second"), 1, 1, 0)
		check(accounts("default", "second"), 1, 1, 0)
		check(accounts("second"), 1, 0, 0)
		check("", 0, 0, 0)
	})

	It("selects only running pods using default, including a phase change and the last deletion", func() {
		const ns = "d8-service-accounts"
		others := pod("other", ns, "client", "Running") + pod("elsewhere", "other", "default", "Running")
		check(others+pod("first", ns, "default", "Pending"), 0, 0, 0)
		check(others+pod("first", ns, "default", "Running"), 0, 0, 1)
		check(others+pod("first", ns, "default", "Succeeded"), 0, 0, 0)
		check(accounts("client")+pod("second", ns, "default", "Running"), 1, 0, 1)
		check(accounts("client"), 1, 0, 0)
		check(pod("second", ns, "default", "Running"), 0, 0, 1)
		check("", 0, 0, 0)
	})

	It("requires both pod fields on the API side", func() {
		config, err := f.GoHook.GetConfigForModule("user-authz")
		Expect(err).NotTo(HaveOccurred())
		Expect(config.OnKubernetesEvents).To(HaveLen(2))
		for _, binding := range config.OnKubernetesEvents {
			Expect(binding.Monitor.NamespaceSelector.NameSelector.MatchNames).To(Equal([]string{"d8-service-accounts"}))
			Expect(binding.Monitor.KeepFullObjectsInMemory).To(BeFalse())
		}
		pods := config.OnKubernetesEvents[1].Monitor
		Expect(pods.Kind).To(Equal("Pod"))
		query, err := kem.FormatFieldSelector(pods.FieldSelector)
		Expect(err).NotTo(HaveOccurred())
		selector, err := fields.ParseSelector(query)
		Expect(err).NotTo(HaveOccurred())
		for _, phase := range []string{"Pending", "Running", "Succeeded", "Failed", "Unknown"} {
			for _, sa := range []string{"default", "other"} {
				got := selector.Matches(fields.Set{"status.phase": phase, "spec.serviceAccountName": sa})
				Expect(got).To(Equal(phase == "Running" && sa == "default"))
			}
		}
	})

	It("matches exact identities and resolves an omitted namespace only for local RoleBindings", func() {
		const ns = "d8-service-accounts"
		const user = "system:serviceaccount:d8-service-accounts:default"
		for _, tc := range []struct {
			kind, name, namespace, bindingNamespace string
			want                                    bool
		}{
			{"ServiceAccount", "default", ns, "", true},
			{"ServiceAccount", "default", ns, "other", true},
			{"ServiceAccount", "default", "", ns, true},
			{"ServiceAccount", "default", "", "", false},
			{"ServiceAccount", "default", "", "other", false},
			{"ServiceAccount", "default", "other", ns, false},
			{"ServiceAccount", "another", ns, ns, false},
			{"User", user, "", "", true},
			{"User", user, "", "other", true},
			{"User", "default", "", ns, false},
			{"User", "system:serviceaccount:other:default", "", ns, false},
			{"Group", user, "", ns, false},
			{"Group", "system:serviceaccounts:d8-service-accounts", "", ns, false},
		} {
			subjects := []rbacv1.Subject{{Kind: "Group", Name: "system:serviceaccounts"}, {Kind: tc.kind, Namespace: tc.namespace, Name: tc.name}}
			Expect(bindsDefaultServiceAccount(subjects, tc.bindingNamespace)).To(Equal(tc.want), "%+v", tc)
		}
	})
})
