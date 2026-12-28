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

package template_tests

import (
	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	. "github.com/deckhouse/deckhouse/testing/helm"
)

var _ = Describe("Module :: admissionPolicyEngine :: gatekeeper deployment scheduling", func() {
	f := SetupHelmConfig(`
admissionPolicyEngine:
  podSecurityStandards: {}
  internal:
    bootstrapped: true
    ratify:
      webhook:
        ca: test-ca-placeholder
        crt: test-crt-placeholder
        key: test-key-placeholder
    podSecurityStandards:
      enforcementActions:
        - deny
    trackedConstraintResources: []
    trackedMutateResources: []
    webhook:
      ca: test-ca-placeholder
      crt: test-crt-placeholder
      key: test-key-placeholder
`)

	BeforeEach(func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
	})

	Context("When system nodes are available", func() {
		BeforeEach(func() {
			f.HelmRender()
		})

		It("must leave a lost node after 30 seconds", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			dp := f.KubernetesResource("Deployment", nsName, "gatekeeper-controller-manager")
			// Kubernetes uses the first matching toleration, so each key must appear exactly once, and no
			// key-less toleration may match every taint.
			Expect(dp.Field(`spec.template.spec.tolerations.#(key=="")#`).Array()).To(BeEmpty())
			for _, key := range []string{"node.kubernetes.io/not-ready", "node.kubernetes.io/unreachable"} {
				tolerations := dp.Field(`spec.template.spec.tolerations.#(key=="` + key + `")#`).Array()
				Expect(tolerations).To(HaveLen(1), key)
				Expect(tolerations[0].Get("effect").String()).To(Equal("NoExecute"), key)
				Expect(tolerations[0].Get("tolerationSeconds").Int()).To(BeEquivalentTo(30), key)
			}
		})

		It("must keep webhook Gatekeeper on system nodes", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			dp := f.KubernetesResource("Deployment", nsName, "gatekeeper-controller-manager")
			Expect(dp.Exists()).To(BeTrue())

			Expect(dp.Field("spec.template.spec.nodeSelector").Exists()).To(BeFalse())
			rendered := dp.ToYaml()
			Expect(rendered).To(ContainSubstring("requiredDuringSchedulingIgnoredDuringExecution"))
			Expect(rendered).To(ContainSubstring("preferredDuringSchedulingIgnoredDuringExecution"))
			Expect(rendered).To(ContainSubstring("key: node-role.deckhouse.io/system"))
			Expect(rendered).To(ContainSubstring("key: node-role.deckhouse.io/admission-policy-engine"))
			Expect(rendered).To(ContainSubstring("key: node-role.kubernetes.io/control-plane"))
			Expect(rendered).To(ContainSubstring("key: node-role.kubernetes.io/master"))
		})

		It("must prefer module-specific nodes over system nodes", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			dp := f.KubernetesResource("Deployment", nsName, "gatekeeper-controller-manager")
			preferredPath := "spec.template.spec.affinity.nodeAffinity.preferredDuringSchedulingIgnoredDuringExecution"

			Expect(dp.Field(preferredPath).Array()).To(HaveLen(2))
			Expect(dp.Field(preferredPath + ".0.weight").Int()).To(BeEquivalentTo(100))
			Expect(dp.Field(preferredPath + ".0.preference.matchExpressions.0.key").String()).
				To(Equal("node-role.deckhouse.io/admission-policy-engine"))
			Expect(dp.Field(preferredPath + ".1.weight").Int()).To(BeEquivalentTo(90))
			Expect(dp.Field(preferredPath + ".1.preference.matchExpressions.0.key").String()).
				To(Equal("node-role.deckhouse.io/system"))
		})
	})

	It("must emit Gatekeeper admission violations as Kubernetes audit annotations", func() {
		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())
		for _, deployment := range []string{"gatekeeper-controller-manager", "gatekeeper-audit"} {
			dp := f.KubernetesResource("Deployment", nsName, deployment)
			Expect(dp.Exists()).To(BeTrue(), deployment)
			Expect(dp.ToYaml()).To(ContainSubstring("--emit-admission-audit-annotations=true"), deployment)
		}
	})

	Context("When system nodes are absent", func() {
		BeforeEach(func() {
			f.ValuesSet("global.discovery.d8SpecificNodeCountByRole.system", 0)
			f.HelmRender()
		})

		It("must fallback webhook Gatekeeper to control-plane nodes", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			dp := f.KubernetesResource("Deployment", nsName, "gatekeeper-controller-manager")
			Expect(dp.Exists()).To(BeTrue())

			Expect(dp.Field("spec.template.spec.nodeSelector").Exists()).To(BeFalse())
			rendered := dp.ToYaml()
			Expect(rendered).To(ContainSubstring("requiredDuringSchedulingIgnoredDuringExecution"))
			Expect(rendered).To(ContainSubstring("preferredDuringSchedulingIgnoredDuringExecution"))
			Expect(rendered).To(ContainSubstring("key: node-role.deckhouse.io/system"))
			Expect(rendered).To(ContainSubstring("key: node-role.deckhouse.io/admission-policy-engine"))
			Expect(rendered).To(ContainSubstring("key: node-role.kubernetes.io/control-plane"))
			Expect(rendered).To(ContainSubstring("key: node-role.kubernetes.io/master"))
		})
	})

	Context("When system node counter is not set", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global.discovery.d8SpecificNodeCountByRole", `{}`)
			f.HelmRender()
		})

		It("must fallback webhook Gatekeeper to control-plane nodes", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			dp := f.KubernetesResource("Deployment", nsName, "gatekeeper-controller-manager")
			Expect(dp.Exists()).To(BeTrue())

			Expect(dp.Field("spec.template.spec.nodeSelector").Exists()).To(BeFalse())
			rendered := dp.ToYaml()
			Expect(rendered).To(ContainSubstring("requiredDuringSchedulingIgnoredDuringExecution"))
			Expect(rendered).To(ContainSubstring("preferredDuringSchedulingIgnoredDuringExecution"))
			Expect(rendered).To(ContainSubstring("key: node-role.deckhouse.io/system"))
			Expect(rendered).To(ContainSubstring("key: node-role.deckhouse.io/admission-policy-engine"))
			Expect(rendered).To(ContainSubstring("key: node-role.kubernetes.io/control-plane"))
		})
	})
	Context("In an HA cluster", func() {
		BeforeEach(func() {
			f.ValuesSet(
				"global.discovery.clusterControlPlaneIsHighlyAvailable",
				true,
			)
			f.HelmRender()
		})

		It("must scope required pod anti-affinity to the Deployment revision", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			dp := f.KubernetesResource(
				"Deployment",
				nsName,
				"gatekeeper-controller-manager",
			)
			Expect(dp.Exists()).To(BeTrue())

			antiAffinityPath := "spec.template.spec.affinity.podAntiAffinity.requiredDuringSchedulingIgnoredDuringExecution"

			Expect(dp.Field(antiAffinityPath).Exists()).To(BeTrue())
			Expect(dp.Field(antiAffinityPath + ".0.labelSelector.matchLabels.app").String()).
				To(Equal("gatekeeper"))
			Expect(dp.Field(antiAffinityPath + ".0.labelSelector.matchLabels.control-plane").String()).
				To(Equal("controller-manager"))
			Expect(dp.Field(antiAffinityPath + ".0.matchLabelKeys.0").String()).
				To(Equal("pod-template-hash"))
			Expect(dp.Field(antiAffinityPath + ".0.topologyKey").String()).
				To(Equal("kubernetes.io/hostname"))
		})
	})

	Context("In a non-HA cluster", func() {
		BeforeEach(func() {
			f.ValuesSet(
				"global.discovery.clusterControlPlaneIsHighlyAvailable",
				false,
			)
			f.HelmRender()
		})

		It("must not render pod anti-affinity", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			dp := f.KubernetesResource(
				"Deployment",
				nsName,
				"gatekeeper-controller-manager",
			)
			Expect(dp.Exists()).To(BeTrue())

			Expect(dp.Field(
				"spec.template.spec.affinity.podAntiAffinity",
			).Exists()).To(BeFalse())
		})
	})
})
