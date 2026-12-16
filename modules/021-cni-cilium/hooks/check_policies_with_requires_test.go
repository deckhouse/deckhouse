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
	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	"k8s.io/utils/ptr"

	"github.com/deckhouse/deckhouse/go_lib/dependency/requirements"
	"github.com/deckhouse/deckhouse/pkg/metrics-storage/operation"
	. "github.com/deckhouse/deckhouse/testing/hooks"
)

var _ = Describe("Modules :: cni-cilium :: hooks :: check_policies_with_requires ::", func() {
	const policies = `
---
apiVersion: cilium.io/v2
kind: CiliumNetworkPolicy
metadata:
  name: from-requires
  namespace: shop
spec:
  endpointSelector: {}
  ingress:
  - fromRequires:
    - matchLabels: {env: prod}
---
apiVersion: cilium.io/v2
kind: CiliumClusterwideNetworkPolicy
metadata:
  name: deny-from-requires
spec:
  endpointSelector: {}
  ingressDeny:
  - fromRequires:
    - matchLabels: {env: prod}
---
apiVersion: cilium.io/v2
kind: CiliumNetworkPolicy
metadata:
  name: empty-selector
  namespace: shop
spec:
  endpointSelector: {}
  egressDeny:
  - toRequires:
    - {}
---
apiVersion: cilium.io/v2
kind: CiliumNetworkPolicy
metadata:
  name: empty-list
  namespace: shop
spec:
  endpointSelector: {}
  ingress:
  - fromRequires: []
    fromEndpoints:
    - {}
---
apiVersion: cilium.io/v2
kind: CiliumClusterwideNetworkPolicy
metadata:
  name: specs-to-requires
specs:
- endpointSelector: {}
- endpointSelector: {}
  egress:
  - toRequires:
    - matchLabels: {env: prod}
---
apiVersion: cilium.io/v2
kind: CiliumClusterwideNetworkPolicy
metadata:
  name: clean
spec:
  endpointSelector: {}
  ingress:
  - fromEndpoints:
    - {}
`

	// Affected policies migrated off fromRequires/toRequires, the rest are deleted.
	const fixedPolicies = `
---
apiVersion: cilium.io/v2
kind: CiliumNetworkPolicy
metadata:
  name: from-requires
  namespace: shop
spec:
  endpointSelector: {}
  ingress:
  - fromEndpoints:
    - matchLabels: {env: prod}
---
apiVersion: cilium.io/v2
kind: CiliumClusterwideNetworkPolicy
metadata:
  name: specs-to-requires
specs:
- endpointSelector: {}
- endpointSelector: {}
  egress:
  - toEndpoints:
    - matchLabels: {env: prod}
`

	const removedL7Policies = `
---
apiVersion: cilium.io/v2
kind: CiliumNetworkPolicy
metadata:
  name: cnp-ingress-kafka
  namespace: kafka
spec:
  endpointSelector:
    matchLabels: {app: broker}
  ingress:
  - fromEndpoints:
    - {}
    toPorts:
    - ports:
      - port: "9092"
        protocol: TCP
      rules:
        kafka:
        - role: consume
          topic: public
---
apiVersion: cilium.io/v2
kind: CiliumNetworkPolicy
metadata:
  name: cnp-egress-l7proto
  namespace: app
spec:
  endpointSelector: {}
  egress:
  - toEndpoints:
    - {}
    toPorts:
    - ports:
      - port: "6379"
        protocol: TCP
      rules:
        l7proto: r2d2
---
apiVersion: cilium.io/v2
kind: CiliumNetworkPolicy
metadata:
  name: cnp-specs-l7
  namespace: app
specs:
- endpointSelector: {}
  ingress:
  - toPorts:
    - ports:
      - port: "80"
        protocol: TCP
      rules:
        http:
        - method: GET
- endpointSelector: {}
  egress:
  - toPorts:
    - ports:
      - port: "9000"
        protocol: TCP
      rules:
        l7:
        - cmd: get
---
apiVersion: cilium.io/v2
kind: CiliumClusterwideNetworkPolicy
metadata:
  name: ccnp-egress-kafka
spec:
  endpointSelector: {}
  egress:
  - toPorts:
    - ports:
      - port: "9092"
        protocol: TCP
      rules:
        kafka:
        - {}
---
apiVersion: cilium.io/v2
kind: CiliumClusterwideNetworkPolicy
metadata:
  name: ccnp-specs-ingress-l7proto
specs:
- endpointSelector: {}
  ingress:
  - toPorts:
    - ports:
      - port: "5000"
        protocol: TCP
      rules:
        l7proto: myproto
---
apiVersion: cilium.io/v2
kind: CiliumClusterwideNetworkPolicy
metadata:
  name: ccnp-ingress-l7
spec:
  endpointSelector: {}
  ingress:
  - toPorts:
    - ports:
      - port: "5001"
        protocol: TCP
      rules:
        l7:
        - action: read
---
apiVersion: cilium.io/v2
kind: CiliumNetworkPolicy
metadata:
  name: cnp-both-requires-and-kafka
  namespace: mixed
spec:
  endpointSelector: {}
  ingress:
  - fromRequires:
    - matchLabels: {env: prod}
    toPorts:
    - ports:
      - port: "9092"
        protocol: TCP
      rules:
        kafka:
        - apiKey: produce
          topic: orders
---
apiVersion: cilium.io/v2
kind: CiliumNetworkPolicy
metadata:
  name: cnp-empty-and-supported-l7
  namespace: clean
spec:
  endpointSelector: {}
  ingress:
  - toPorts:
    - ports:
      - port: "80"
        protocol: TCP
      rules:
        http:
        - method: GET
          path: /healthz
    - ports:
      - port: "9092"
        protocol: TCP
      rules:
        kafka: []
        l7: []
        l7proto: ""
  egress:
  - toPorts:
    - ports:
      - port: "53"
        protocol: UDP
      rules:
        dns:
        - matchPattern: "*.example.com"
---
apiVersion: cilium.io/v2
kind: CiliumClusterwideNetworkPolicy
metadata:
  name: ccnp-empty-rules
spec:
  endpointSelector: {}
  ingress:
  - toPorts:
    - ports:
      - port: "9092"
        protocol: TCP
      rules: {}
`

	const oneRemainingRemovedL7Policy = `
---
apiVersion: cilium.io/v2
kind: CiliumNetworkPolicy
metadata:
  name: cnp-ingress-kafka
  namespace: kafka
spec:
  endpointSelector:
    matchLabels: {app: broker}
  ingress:
  - fromEndpoints:
    - {}
    toPorts:
    - ports:
      - port: "9092"
        protocol: TCP
      rules:
        kafka:
        - role: consume
          topic: public
`

	const migratedRemovedL7Policies = `
---
apiVersion: cilium.io/v2
kind: CiliumNetworkPolicy
metadata:
  name: cnp-ingress-kafka
  namespace: kafka
spec:
  endpointSelector:
    matchLabels: {app: broker}
  ingress:
  - fromEndpoints:
    - {}
    toPorts:
    - ports:
      - port: "9092"
        protocol: TCP
`

	f := HookExecutionConfigInit(`{"cniCilium":{"internal":{}}}`, "")
	f.RegisterCRD("cilium.io", "v2", "CiliumNetworkPolicy", true)
	f.RegisterCRD("cilium.io", "v2", "CiliumClusterwideNetworkPolicy", false)

	Context("Cluster without policies", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(``))
			f.RunHook()
		})

		It("Only expires metrics and saves zero count and empty L7 list", func() {
			Expect(f).To(ExecuteSuccessfully())
			m := f.MetricsCollector.CollectedMetrics()
			Expect(m).To(HaveLen(2))
			Expect(m[0].Action).To(Equal(operation.ActionExpireMetrics))
			Expect(m[1].Action).To(Equal(operation.ActionExpireMetrics))

			state, found := requirements.GetValue(DeprecatedPoliciesRequirementKey)
			Expect(found).To(BeTrue())
			Expect(state).To(Equal(DeprecatedPoliciesState{
				RequiresCount: 0,
				RemovedL7:     []string{},
			}))
		})
	})

	Context("Cluster with policies using fromRequires/toRequires", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(policies))
			f.RunHook()
		})

		It("Sets a metric per affected policy and saves their count", func() {
			Expect(f).To(ExecuteSuccessfully())
			m := f.MetricsCollector.CollectedMetrics()
			Expect(m).To(HaveLen(6))
			Expect(m[0].Action).To(Equal(operation.ActionExpireMetrics))
			Expect(m[1].Action).To(Equal(operation.ActionExpireMetrics))

			var names []string
			for _, metric := range m[2:] {
				Expect(metric.Name).To(Equal(policiesWithRequiresMetricName))
				Expect(metric.Value).To(Equal(ptr.To(1.0)))
				names = append(names, metric.Labels["kind"]+"/"+metric.Labels["namespace"]+"/"+metric.Labels["name"])
			}
			Expect(names).To(ConsistOf(
				"CiliumNetworkPolicy/shop/from-requires",
				"CiliumNetworkPolicy/shop/empty-selector",
				"CiliumClusterwideNetworkPolicy//deny-from-requires",
				"CiliumClusterwideNetworkPolicy//specs-to-requires",
			))

			state, found := requirements.GetValue(DeprecatedPoliciesRequirementKey)
			Expect(found).To(BeTrue())
			Expect(state).To(Equal(DeprecatedPoliciesState{
				RequiresCount: 4,
				RemovedL7:     []string{},
			}))
		})

		Context("All policies are fixed", func() {
			BeforeEach(func() {
				f.BindingContexts.Set(f.KubeStateSet(fixedPolicies))
				f.RunHook()
			})

			It("Expires metrics and saves zero count", func() {
				Expect(f).To(ExecuteSuccessfully())
				m := f.MetricsCollector.CollectedMetrics()
				Expect(m).To(HaveLen(2))
				Expect(m[0].Action).To(Equal(operation.ActionExpireMetrics))
				Expect(m[1].Action).To(Equal(operation.ActionExpireMetrics))

				state, found := requirements.GetValue(DeprecatedPoliciesRequirementKey)
				Expect(found).To(BeTrue())
				Expect(state).To(Equal(DeprecatedPoliciesState{
					RequiresCount: 0,
					RemovedL7:     []string{},
				}))
			})
		})
	})

	Context("Cluster with policies using Kafka or proxylib L7 rules", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(removedL7Policies))
			f.RunHook()
		})

		It("Detects kafka, l7proto, and l7 across ingress/egress, spec/specs, CNP/CCNP and ignores empty or HTTP/DNS rules", func() {
			Expect(f).To(ExecuteSuccessfully())
			m := f.MetricsCollector.CollectedMetrics()

			var requiresNames, removedL7Names []string
			for _, metric := range m {
				switch metric.Name {
				case policiesWithRequiresMetricName:
					Expect(metric.Value).To(Equal(ptr.To(1.0)))
					requiresNames = append(requiresNames, metric.Labels["kind"]+"/"+metric.Labels["namespace"]+"/"+metric.Labels["name"])
				case policiesWithRemovedL7MetricName:
					Expect(metric.Value).To(Equal(ptr.To(1.0)))
					removedL7Names = append(removedL7Names, metric.Labels["kind"]+"/"+metric.Labels["namespace"]+"/"+metric.Labels["name"])
				}
			}

			Expect(requiresNames).To(ConsistOf(
				"CiliumNetworkPolicy/mixed/cnp-both-requires-and-kafka",
			))
			Expect(removedL7Names).To(ConsistOf(
				"CiliumNetworkPolicy/kafka/cnp-ingress-kafka",
				"CiliumNetworkPolicy/app/cnp-egress-l7proto",
				"CiliumNetworkPolicy/app/cnp-specs-l7",
				"CiliumClusterwideNetworkPolicy//ccnp-egress-kafka",
				"CiliumClusterwideNetworkPolicy//ccnp-specs-ingress-l7proto",
				"CiliumClusterwideNetworkPolicy//ccnp-ingress-l7",
				"CiliumNetworkPolicy/mixed/cnp-both-requires-and-kafka",
			))

			state, found := requirements.GetValue(DeprecatedPoliciesRequirementKey)
			Expect(found).To(BeTrue())
			Expect(state).To(Equal(DeprecatedPoliciesState{
				RequiresCount: 1,
				RemovedL7: []string{
					"CiliumClusterwideNetworkPolicy/ccnp-egress-kafka",
					"CiliumClusterwideNetworkPolicy/ccnp-ingress-l7",
					"CiliumClusterwideNetworkPolicy/ccnp-specs-ingress-l7proto",
					"CiliumNetworkPolicy/app/cnp-egress-l7proto",
					"CiliumNetworkPolicy/app/cnp-specs-l7",
					"CiliumNetworkPolicy/kafka/cnp-ingress-kafka",
					"CiliumNetworkPolicy/mixed/cnp-both-requires-and-kafka",
				},
			}))
		})

		Context("Only one incompatible policy remains", func() {
			BeforeEach(func() {
				f.BindingContexts.Set(f.KubeStateSet(oneRemainingRemovedL7Policy))
				f.RunHook()
			})

			It("Keeps reporting the last remaining policy", func() {
				Expect(f).To(ExecuteSuccessfully())

				state, found := requirements.GetValue(DeprecatedPoliciesRequirementKey)
				Expect(found).To(BeTrue())
				Expect(state).To(Equal(DeprecatedPoliciesState{
					RequiresCount: 0,
					RemovedL7: []string{
						"CiliumNetworkPolicy/kafka/cnp-ingress-kafka",
					},
				}))
			})

			Context("The last incompatible policy is migrated", func() {
				BeforeEach(func() {
					f.BindingContexts.Set(f.KubeStateSet(migratedRemovedL7Policies))
					f.RunHook()
				})

				It("Clears metrics and saves confirmed empty list", func() {
					Expect(f).To(ExecuteSuccessfully())
					m := f.MetricsCollector.CollectedMetrics()
					Expect(m).To(HaveLen(2))
					Expect(m[0].Action).To(Equal(operation.ActionExpireMetrics))
					Expect(m[1].Action).To(Equal(operation.ActionExpireMetrics))

					state, found := requirements.GetValue(DeprecatedPoliciesRequirementKey)
					Expect(found).To(BeTrue())
					Expect(state).To(Equal(DeprecatedPoliciesState{
						RequiresCount: 0,
						RemovedL7:     []string{},
					}))
				})
			})
		})
	})
})
