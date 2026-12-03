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
	"strings"
	"testing"
	"time"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/deckhouse/module-sdk/pkg/utils/ptr"

	"github.com/deckhouse/deckhouse/go_lib/dependency/requirements"
	mtmrequirements "github.com/deckhouse/deckhouse/modules/160-multitenancy-manager/requirements"
	"github.com/deckhouse/deckhouse/pkg/metrics-storage/operation"
	. "github.com/deckhouse/deckhouse/testing/hooks"
)

// namespaceToBeAdoptedCase is a namespace and whether the next release adopts it. The cases without
// deletion are checked against isAdoptionCandidate of the next release with the same names, labels and
// annotations.
type namespaceToBeAdoptedCase struct {
	name        string
	namespace   string
	labels      map[string]string
	annotations map[string]string
	deleting    bool
	expected    bool
}

var namespaceToBeAdoptedCases = []namespaceToBeAdoptedCase{
	// The namespaces of users that the next release turns into projects.
	{name: "a namespace of Argo CD", namespace: "argocd", expected: true},
	{name: "a namespace that Argo CD prunes", namespace: "shop-prod", labels: map[string]string{"app.kubernetes.io/instance": "shop", "argocd.argoproj.io/managed-by": "argocd"}, expected: true},
	{name: "a namespace that Pulumi manages", namespace: "billing-dev-4f2a9c1", labels: map[string]string{"app.kubernetes.io/managed-by": "pulumi"}, expected: true},
	{name: "a review namespace of CI", namespace: "review-1234-feature-login", labels: map[string]string{"app": "review"}, expected: true},
	{name: "a namespace that Helm manages", namespace: "ingress-public", labels: map[string]string{"app.kubernetes.io/managed-by": "Helm"}, annotations: map[string]string{"meta.helm.sh/release-name": "ingress", "meta.helm.sh/release-namespace": "ops"}, expected: true},
	{name: "a namespace with the monitoring label", namespace: "payments", labels: map[string]string{"extended-monitoring.deckhouse.io/enabled": ""}, expected: true},
	{name: "a namespace with a heritage of its own", namespace: "team-tools", labels: map[string]string{"heritage": "argocd"}, expected: true},
	{name: "a namespace with the heritage of the module but without a project", namespace: "orphan", labels: map[string]string{"heritage": "multitenancy-manager"}, expected: true},
	{name: "a name of 61 characters", namespace: strings.Repeat("a", 61), expected: true},
	{name: "a name that only contains a system prefix", namespace: "app-d8-kube-upmeter-", expected: true},
	{name: "a name like a virtual project with a suffix", namespace: "default-2", expected: true},

	// The namespaces that the next release leaves alone.
	{name: "a namespace of Deckhouse", namespace: "d8-system", expected: false},
	{name: "a namespace of a module", namespace: "d8-multitenancy-manager", expected: false},
	{name: "a namespace of Kubernetes", namespace: "kube-system", expected: false},
	{name: "another namespace of Kubernetes", namespace: "kube-node-lease", expected: false},
	{name: "a probe namespace of upmeter", namespace: "upmeter-probe-namespace-1a2b3c", expected: false},
	{name: "another namespace of upmeter", namespace: "upmeter-canary", expected: false},
	{name: "the default namespace", namespace: "default", expected: false},
	{name: "a namespace named like the deckhouse virtual project", namespace: "deckhouse", expected: false},
	{name: "a name of 62 characters", namespace: strings.Repeat("a", 62), expected: false},
	{name: "a namespace with the heritage of Deckhouse", namespace: "ingress-nginx", labels: map[string]string{"heritage": "deckhouse"}, expected: false},
	{name: "a namespace with the heritage of upmeter", namespace: "smoke-mini", labels: map[string]string{"heritage": "upmeter"}, expected: false},
	{name: "a namespace of a project", namespace: "team-a", labels: map[string]string{"projects.deckhouse.io/project": "team-a", "heritage": "multitenancy-manager"}, expected: false},
	{name: "an additional namespace of a project", namespace: "team-a-stage", labels: map[string]string{"projects.deckhouse.io/project": "team-a"}, expected: false},
	{name: "a namespace with the empty project label", namespace: "legacy", labels: map[string]string{"projects.deckhouse.io/project": ""}, expected: false},
	{name: "a namespace with the adopt annotation whose project is not made", namespace: "adopt-me", annotations: map[string]string{"projects.deckhouse.io/adopt": ""}, expected: true},
	{name: "a namespace adopted with the annotation", namespace: "adopted", labels: map[string]string{"projects.deckhouse.io/project": "adopted", "heritage": "multitenancy-manager"}, annotations: map[string]string{"projects.deckhouse.io/adopt": ""}, expected: false},

	// What only this release has.
	{name: "a namespace that is being deleted", namespace: "review-old", deleting: true, expected: false},
}

func TestIsNamespaceToBeAdopted(t *testing.T) {
	t.Parallel()

	for _, tc := range namespaceToBeAdoptedCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			obj := &metav1.ObjectMeta{Name: tc.namespace, Labels: tc.labels, Annotations: tc.annotations}
			if tc.deleting {
				obj.DeletionTimestamp = &metav1.Time{Time: time.Unix(1, 0)}
			}
			if got := isNamespaceToBeAdopted(obj); got != tc.expected {
				t.Errorf("isNamespaceToBeAdopted(%q) = %t, expected %t", tc.namespace, got, tc.expected)
			}
		})
	}
}

var _ = Describe("Modules :: multitenancy-manager :: hooks :: alert_on_namespaces_to_be_adopted ::", func() {
	// namespace renders a Namespace manifest with the given labels and annotations.
	namespace := func(name string, labels, annotations map[string]string) string {
		manifest := fmt.Sprintf(`
---
apiVersion: v1
kind: Namespace
metadata:
  name: %s
`, name)
		if len(labels) > 0 {
			manifest += "  labels:\n"
			for k, v := range labels {
				manifest += fmt.Sprintf("    %s: %q\n", k, v)
			}
		}
		if len(annotations) > 0 {
			manifest += "  annotations:\n"
			for k, v := range annotations {
				manifest += fmt.Sprintf("    %s: %q\n", k, v)
			}
		}
		return manifest
	}

	expire := operation.MetricOperation{
		Group:  namespacesToBeAdoptedMetricGroup,
		Action: operation.ActionExpireMetrics,
	}
	toBeAdopted := func(name string) operation.MetricOperation {
		return operation.MetricOperation{
			Action: operation.ActionGaugeSet,
			Name:   namespaceToBeAdoptedMetric,
			Value:  ptr.To(1.0),
			Group:  namespacesToBeAdoptedMetricGroup,
			Labels: map[string]string{"target_namespace": name},
		}
	}

	f := HookExecutionConfigInit(`{"multitenancyManager":{"internal":{}}}`, `{}`)

	// The cluster from the requests of the users: Deckhouse, Kubernetes and upmeter namespaces, a
	// project, a namespace already made a project with the adopt annotation, and the namespaces of
	// Argo CD, Pulumi, Helm and CI that the next release adopts.
	cluster := namespace("d8-system", map[string]string{"heritage": "deckhouse"}, nil) +
		namespace("d8-multitenancy-manager", map[string]string{"heritage": "deckhouse"}, nil) +
		namespace("kube-system", nil, nil) +
		namespace("default", nil, nil) +
		namespace("upmeter-probe-namespace-1a2b3c", map[string]string{"heritage": "upmeter"}, nil) +
		namespace("team-a", map[string]string{"projects.deckhouse.io/project": "team-a", "heritage": "multitenancy-manager"}, nil) +
		namespace("legacy", map[string]string{"projects.deckhouse.io/project": ""}, nil) +
		namespace("adopted", map[string]string{"projects.deckhouse.io/project": "adopted", "heritage": "multitenancy-manager"}, map[string]string{"projects.deckhouse.io/adopt": ""}) +
		namespace("argocd", nil, nil) +
		namespace("shop-prod", map[string]string{"app.kubernetes.io/instance": "shop"}, nil) +
		namespace("billing-dev-4f2a9c1", map[string]string{"app.kubernetes.io/managed-by": "pulumi"}, nil) +
		namespace("review-1234-feature-login", nil, nil)

	Context("the cluster has no namespaces", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(""))
			f.RunHook()
		})

		It("only expires the metric group", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.MetricsCollector.CollectedMetrics()).To(ConsistOf(expire))
		})

		It("records that no namespace is left, so the release requirement passes", func() {
			Expect(f).To(ExecuteSuccessfully())
			value, ok := requirements.GetValue(mtmrequirements.NamespacesToBeAdoptedKey)
			Expect(ok).To(BeTrue())
			Expect(value).To(BeEmpty())
		})
	})

	Context("the cluster has only system namespaces and projects", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(
				namespace("d8-system", map[string]string{"heritage": "deckhouse"}, nil) +
					namespace("kube-system", nil, nil) +
					namespace("default", nil, nil) +
					namespace("team-a", map[string]string{"projects.deckhouse.io/project": "team-a"}, nil),
			))
			f.RunHook()
		})

		It("does not report a namespace", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.MetricsCollector.CollectedMetrics()).To(ConsistOf(expire))
		})
	})

	Context("the cluster has the namespaces of Argo CD, Pulumi and CI outside projects", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(cluster))
			f.RunHook()
		})

		It("reports each of them and nothing else", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.MetricsCollector.CollectedMetrics()).To(ConsistOf(
				expire,
				toBeAdopted("argocd"),
				toBeAdopted("shop-prod"),
				toBeAdopted("billing-dev-4f2a9c1"),
				toBeAdopted("review-1234-feature-login"),
			))
		})

		It("records them, sorted, for the release requirement", func() {
			Expect(f).To(ExecuteSuccessfully())
			value, ok := requirements.GetValue(mtmrequirements.NamespacesToBeAdoptedKey)
			Expect(ok).To(BeTrue())
			Expect(value).To(Equal([]string{"argocd", "billing-dev-4f2a9c1", "review-1234-feature-login", "shop-prod"}))
		})

		Context("the namespaces become projects or are deleted, and one adoption has not finished", func() {
			BeforeEach(func() {
				f.BindingContexts.Set(f.KubeStateSet(
					namespace("d8-system", map[string]string{"heritage": "deckhouse"}, nil) +
						namespace("argocd", map[string]string{"projects.deckhouse.io/project": "argocd", "heritage": "multitenancy-manager"}, map[string]string{"projects.deckhouse.io/adopt": ""}) +
						namespace("shop-prod", map[string]string{"projects.deckhouse.io/project": "shop-prod", "heritage": "multitenancy-manager"}, nil) +
						namespace("billing-dev-4f2a9c1", map[string]string{"app.kubernetes.io/managed-by": "pulumi"}, nil) +
						namespace("team-b-dev", nil, map[string]string{"projects.deckhouse.io/adopt": ""}),
				))
				f.RunHook()
			})

			It("reports the namespace left as it was and the one whose project is not made yet", func() {
				Expect(f).To(ExecuteSuccessfully())
				Expect(f.MetricsCollector.CollectedMetrics()).To(ConsistOf(
					expire,
					toBeAdopted("billing-dev-4f2a9c1"),
					toBeAdopted("team-b-dev"),
				))
			})
		})
	})
})
