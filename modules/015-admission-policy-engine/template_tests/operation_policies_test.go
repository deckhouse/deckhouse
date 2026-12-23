/*
Copyright 2022 Flant JSC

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

package template_tests

import (
	"fmt"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	"gopkg.in/yaml.v3"

	"github.com/deckhouse/deckhouse/go_lib/k8sversions"
	. "github.com/deckhouse/deckhouse/testing/helm"
)

const (
	testPolicyName = "genpolicy"
)

var _ = Describe("Module :: admissionPolicyEngine :: helm template :: operation policies", func() {

	f := SetupHelmConfig(`
global:
  discovery:
    kubernetesVersion: "` + k8sversions.Default().MajorMinor + `"
admissionPolicyEngine:
  podSecurityStandards: {}
  internal:
    bootstrapped: true
    ratify:
      webhook:
        key: dGVzdC12YWx1ZQ==
        crt: dGVzdC12YWx1ZQ==
        ca: dGVzdC12YWx1ZQ==
    podSecurityStandards:
      enforcementActions:
        - deny
    operationPolicies:
      - metadata:
          name: genpolicy
        spec:
          enforcementAction: Warn
          policies:
            allowedRepos:
              - foo
            requiredResources:
              limits:
                - memory
              requests:
                - cpu
                - memory
            disallowedImageTags:
              - latest
            requiredLabels:
              labels:
                - key: foo
                - key: bar
                  allowedRegex: "^[a-zA-Z]+.agilebank.demo$"
              watchKinds:
                - /Pod
                - networking.k8s.io/Ingress
            requiredAnnotations:
              annotations:
                - key: foo
                - key: bar
                  allowedRegex: "^[a-zA-Z]+.myapp.demo$"
              watchKinds:
                - /Namespace
            requiredProbes:
              - livenessProbe
              - readinessProbe
            maxRevisionHistoryLimit: 3
            imagePullPolicy: Always
            priorityClassNames:
              - foo
              - bar
            ingressClassNames:
              - ing1
              - ing2
            storageClassNames:
              - st1
              - st2
            checkHostNetworkDNSPolicy: true
            checkContainerDuplicates: true
            replicaLimits:
              minReplicas: 1
              maxReplicas: 10
            disallowedTolerations:
              - key: node-role.kubernetes.io/master
                operator: Exists
              - key: node-role.kubernetes.io/control-plane
                operator: Exists
            gpuResourceRestriction:
              namespaceLabel:
                key: gpu.deckhouse.io/enabled
                value: "true"
              gpuResourcePatterns:
                - ^nvidia\.com/.*$
                - ^amd\.com/gpu$
          match:
            namespaceSelector:
              matchNames:
                - default
              excludeNames:
                - kube-system
              labelSelector:
                matchLabels:
                  operation-policy.deckhouse.io/enabled: "true"
            labelSelector:
              matchLabels:
                operation-policy.deckhouse.io/enabled: "true"
      - metadata:
          name: denypolicy
        spec:
          enforcementAction: Deny
          policies:
            allowedRepos:
              - foo
          match:
            labelSelector:
              matchLabels:
                operation-policy.deckhouse.io/enabled: "true"
    trackedConstraintResources:
      - apiGroups:
          - ""
        resources:
          - pods
          - nodes
          - namespaces
      - apiGroups:
          - extensions
          - networking.k8s.io
        resources:
          - ingresses
    trackedMutateResources:
      - apiGroups:
          - ""
        resources:
          - pods
      - apiGroups:
          - extensions
          - networking.k8s.io
        resources:
          - ingresses
    webhook:
      ca: dGVzdC12YWx1ZQ==
      crt: dGVzdC12YWx1ZQ==
      key: dGVzdC12YWx1ZQ==
`)

	Context("Cluster with operation policies", func() {
		var rendered map[string]string
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			rendered = map[string]string{}
			f.HelmRender(WithRenderOutput(rendered))
		})

		It("Everything must render properly", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			Expect(f.KubernetesGlobalResource("D8AllowedRepos", testPolicyName).Exists()).To(BeTrue())
			Expect(f.KubernetesGlobalResource("D8RequiredResources", testPolicyName).Exists()).To(BeTrue())
			Expect(f.KubernetesGlobalResource("D8DisallowedTags", testPolicyName).Exists()).To(BeTrue())
			Expect(f.KubernetesGlobalResource("D8RequiredProbes", testPolicyName).Exists()).To(BeTrue())
			Expect(f.KubernetesGlobalResource("D8RevisionHistoryLimit", testPolicyName).Exists()).To(BeTrue())
			Expect(f.KubernetesGlobalResource("D8ImagePullPolicy", testPolicyName).Exists()).To(BeTrue())
			Expect(f.KubernetesGlobalResource("D8PriorityClass", testPolicyName).Exists()).To(BeTrue())
			Expect(f.KubernetesGlobalResource("D8IngressClass", testPolicyName).Exists()).To(BeTrue())
			Expect(f.KubernetesGlobalResource("D8StorageClass", testPolicyName).Exists()).To(BeTrue())
			Expect(f.KubernetesGlobalResource("D8DNSPolicy", testPolicyName).Exists()).To(BeTrue())
			Expect(f.KubernetesGlobalResource("D8RequiredLabels", testPolicyName).Exists()).To(BeTrue())
			Expect(f.KubernetesGlobalResource("D8RequiredAnnotations", testPolicyName).Exists()).To(BeTrue())
			Expect(f.KubernetesGlobalResource("D8ContainerDuplicates", testPolicyName).Exists()).To(BeTrue())
			Expect(f.KubernetesGlobalResource("D8ReplicaLimits", testPolicyName).Exists()).To(BeTrue())
			Expect(f.KubernetesGlobalResource("D8DisallowedTolerations", testPolicyName).Exists()).To(BeTrue())
			Expect(f.KubernetesGlobalResource("D8GpuResourceRestriction", testPolicyName).Exists()).To(BeTrue())
		})

		It("A denying operation policy is split by namespace scope, like a security policy", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			// The split lives in a helper shared with SecurityPolicy, but only OperationPolicy
			// renders through `operation-policy.yaml`; without this fixture the nested
			// range there is never exercised with more than one variant.
			userScoped := f.KubernetesGlobalResource("D8AllowedRepos", "denypolicy")
			systemWarn := f.KubernetesGlobalResource("D8AllowedRepos", "d8-system-default-denypolicy")

			Expect(userScoped.Exists()).To(BeTrue())
			Expect(systemWarn.Exists()).To(BeTrue())

			Expect(userScoped.Field("spec.enforcementAction").String()).To(Equal("deny"))
			Expect(userScoped.Field("spec.match.excludedNamespaces").String()).To(MatchJSON(`["d8-*","kube-*"]`))

			Expect(systemWarn.Field("spec.enforcementAction").String()).To(Equal("warn"))
			Expect(systemWarn.Field("spec.match.namespaces").String()).To(MatchJSON(`["d8-*","kube-*"]`))

			// Both carry the parameters of the policy they came from.
			for _, c := range []struct{ name string }{{"denypolicy"}, {"d8-system-default-denypolicy"}} {
				constraint := f.KubernetesGlobalResource("D8AllowedRepos", c.name)
				Expect(constraint.Field("spec.parameters.repos").String()).To(MatchJSON(`["foo"]`), c.name)
			}
		})

		It("Gatekeeper Config must sync the kinds the constraint templates read from data.inventory", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			config := f.KubernetesResource("Config", "d8-admission-policy-engine", "config")
			Expect(config.Exists()).To(BeTrue())
			Expect(config.Field("spec.sync.syncOnly").Array()).To(HaveLen(2))
			// Namespace is required by D8GpuResourceRestriction.
			Expect(config.Field(`spec.sync.syncOnly.#(kind=="Namespace").version`).String()).To(Equal("v1"))
			Expect(config.Field(`spec.sync.syncOnly.#(kind=="SecurityPolicyException").group`).String()).To(Equal("deckhouse.io"))
			// No template reads Pods from the inventory, and a Pod sync is a full-cluster one.
			Expect(config.Field(`spec.sync.syncOnly.#(kind=="Pod")`).Exists()).To(BeFalse())
		})

		It("All operation policy constraints must have valid YAML", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			operationConstraints := getConstraintKinds(rendered, "security.deckhouse.io/operation-policy", "")
			// The fixture sets every rule, so every kind is listed by hand.
			Expect(operationConstraints).To(ConsistOf(
				"D8AllowedRepos", "D8RequiredResources", "D8DisallowedTags", "D8RequiredProbes", "D8RevisionHistoryLimit",
				"D8ImagePullPolicy", "D8PriorityClass", "D8IngressClass", "D8StorageClass", "D8DNSPolicy", "D8RequiredLabels",
				"D8RequiredAnnotations", "D8ContainerDuplicates", "D8ReplicaLimits", "D8DisallowedTolerations", "D8GpuResourceRestriction",
			), "OperationPolicy constraints")

			for _, constraintKind := range operationConstraints {
				constraint := f.KubernetesGlobalResource(constraintKind, testPolicyName)
				if constraint.Exists() {
					// Get the resource as a map to validate YAML structure
					var resourceMap map[string]interface{}
					err := yaml.Unmarshal([]byte(constraint.ToYaml()), &resourceMap)
					if err != nil {
						Fail(fmt.Sprintf("Invalid YAML for resource %s: %v\nYAML content:\n%s", constraintKind, err, constraint.ToYaml()))
					}
					validateYAML(resourceMap, constraintKind)
				}
			}
		})

		It("Operation policy constraints must use values for enforcementAction, match and parameters", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			expectedSelector := constraintSelectorExpectation{
				namespaces:         mustParseYaml("- default"),
				excludedNamespaces: mustParseYaml("- kube-system"),
				namespaceSelector:  mustParseYaml("matchLabels:\n  operation-policy.deckhouse.io/enabled: \"true\""),
				labelSelector:      mustParseYaml("matchLabels:\n  operation-policy.deckhouse.io/enabled: \"true\""),
			}
			expectedAction := "warn"

			expectedParameters := map[string]interface{}{
				"D8AllowedRepos":           mustParseYaml("repos:\n  - foo"),
				"D8RequiredResources":      mustParseYaml("limits:\n  - memory\nrequests:\n  - cpu\n  - memory"),
				"D8DisallowedTags":         mustParseYaml("tags:\n  - latest"),
				"D8RequiredLabels":         mustParseYaml("labels:\n  - key: foo\n  - key: bar\n    allowedRegex: \"^[a-zA-Z]+.agilebank.demo$\""),
				"D8RequiredAnnotations":    mustParseYaml("annotations:\n  - key: foo\n  - key: bar\n    allowedRegex: \"^[a-zA-Z]+.myapp.demo$\""),
				"D8RequiredProbes":         mustParseYaml("probes:\n  - livenessProbe\n  - readinessProbe"),
				"D8RevisionHistoryLimit":   mustParseYaml("limit: 3"),
				"D8ImagePullPolicy":        mustParseYaml("policy: \"Always\""),
				"D8PriorityClass":          mustParseYaml("priorityClassNames:\n  - foo\n  - bar"),
				"D8IngressClass":           mustParseYaml("ingressClassNames:\n  - ing1\n  - ing2"),
				"D8StorageClass":           mustParseYaml("storageClassNames:\n  - st1\n  - st2"),
				"D8ReplicaLimits":          mustParseYaml("ranges:\n  - minReplicas: 1\n    maxReplicas: 10"),
				"D8DisallowedTolerations":  mustParseYaml("tolerations:\n  - key: node-role.kubernetes.io/master\n    operator: Exists\n  - key: node-role.kubernetes.io/control-plane\n    operator: Exists"),
				"D8GpuResourceRestriction": mustParseYaml("namespaceLabel:\n  key: \"gpu.deckhouse.io/enabled\"\n  value: \"true\"\ngpuResourcePatterns:\n  - ^nvidia\\.com/.*$\n  - ^amd\\.com/gpu$"),
			}

			constraintsWithoutParameters := []string{
				"D8DNSPolicy",
				"D8ContainerDuplicates",
			}

			for constraintKind, expected := range expectedParameters {
				constraint := f.KubernetesGlobalResource(constraintKind, testPolicyName)
				Expect(constraint.Exists()).To(BeTrue())
				spec := getConstraintSpecMap(constraint)
				expectConstraintAction(spec, expectedAction)
				expectConstraintSelector(spec, expectedSelector)
				expectConstraintParameters(spec, expected)
			}

			for _, constraintKind := range constraintsWithoutParameters {
				constraint := f.KubernetesGlobalResource(constraintKind, testPolicyName)
				Expect(constraint.Exists()).To(BeTrue())
				spec := getConstraintSpecMap(constraint)
				expectConstraintAction(spec, expectedAction)
				expectConstraintSelector(spec, expectedSelector)
				expectConstraintParameters(spec, nil)
			}
		})

		It("Pod-scoped operation policy constraints must also match pod-creating controllers", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			// Constraints that read a pod spec go through the `workload_kinds` helper,
			// so they must match Pods and the controllers that create them. Constraints
			// scoped to other resources (D8IngressClass, D8StorageClass, D8ReplicaLimits,
			// D8RevisionHistoryLimit, D8RequiredLabels, D8RequiredAnnotations) keep their
			// own kind lists and are intentionally absent from this list.
			podScopedConstraints := []string{
				"D8AllowedRepos",
				"D8RequiredResources",
				"D8DisallowedTags",
				"D8RequiredProbes",
				"D8ImagePullPolicy",
				"D8PriorityClass",
				"D8DNSPolicy",
				"D8ContainerDuplicates",
				"D8DisallowedTolerations",
				"D8GpuResourceRestriction",
			}

			for _, constraintKind := range podScopedConstraints {
				constraint := f.KubernetesGlobalResource(constraintKind, testPolicyName)
				Expect(constraint.Exists()).To(BeTrue(), "%s constraint should exist", constraintKind)

				spec := getConstraintSpecMap(constraint)
				match, ok := spec["match"].(map[string]interface{})
				Expect(ok).To(BeTrue(), "%s spec.match should exist", constraintKind)

				kinds, ok := match["kinds"].([]interface{})
				Expect(ok).To(BeTrue(), "%s spec.match.kinds should be a list", constraintKind)

				validateKinds(kinds, true, constraintKind)
			}
		})
	})
})
