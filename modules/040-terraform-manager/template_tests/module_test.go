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
	"encoding/json"
	"slices"
	"testing"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	rbacv1 "k8s.io/api/rbac/v1"

	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
	. "github.com/deckhouse/deckhouse/testing/helm"
)

func Test(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "")
}

const globalValues = `
clusterIsBootstrapped: true
enabledModules: ["vertical-pod-autoscaler", "terraform-manager"]
clusterConfiguration:
  apiVersion: deckhouse.io/v1
  kind: ClusterConfiguration
  clusterType: Cloud
  cloud:
    provider: Yandex
    prefix: test
  clusterDomain: cluster.local
  kubernetesVersion: "Automatic"
  podSubnetCIDR: 10.111.0.0/16
  serviceSubnetCIDR: 10.222.0.0/16
modules:
  placement: {}
discovery:
  d8SpecificNodeCountByRole:
    system: 1
  kubernetesVersion: "1.31.0"
`

var _ = Describe("Module :: terraform-manager :: helm template :: in-cluster dhctl rights", func() {
	f := SetupHelmConfig(`{"terraformManager":{"autoConvergerEnabled":true,"autoConvergerPeriod":"1h","internal":{}}}`)

	BeforeEach(func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.HelmRender()
	})

	// A denied read of one of these resources fails the parse, so the converger and the exporter
	// would stop on every tick.
	It("lets the converger and the exporter read cluster settings and registry credentials", func() {
		Expect(f.RenderError).ShouldNot(HaveOccurred())

		for _, name := range []string{"d8:terraform-manager:terraform-auto-converger", "d8:terraform-manager:terraform-state-exporter"} {
			role := f.KubernetesGlobalResource("ClusterRole", name)
			Expect(role.Exists()).To(BeTrue(), name)

			var rules []rbacv1.PolicyRule
			Expect(json.Unmarshal([]byte(role.Field("rules").String()), &rules)).To(Succeed())
			var readable []string
			var sensitiveRegistryConfigs []string
			for _, rule := range rules {
				if slices.Contains(rule.Resources, "moduleconfigs") && slices.Contains(rule.Verbs, "get") {
					readable = append(readable, rule.ResourceNames...)
				}
				if slices.Contains(rule.Resources, "registryconfigs/sensitive") && slices.Contains(rule.Verbs, "get") {
					sensitiveRegistryConfigs = append(sensitiveRegistryConfigs, rule.ResourceNames...)
				}
			}
			Expect(readable).To(ContainElements(config.ClusterSettingsModuleConfigs()), name)
			Expect(sensitiveRegistryConfigs).To(ConsistOf("registry"), name)
		}
	})
})

var _ = Describe("Module :: terraform-manager :: helm template :: InfraProvider rights", func() {
	f := SetupHelmConfig(`{"terraformManager":{"autoConvergerEnabled":true,"autoConvergerPeriod":"1h","internal":{}}}`)

	BeforeEach(func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
	})

	It("lets in-cluster dhctl discover InfraProvider and resolve the active provider module", func() {
		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())

		for _, name := range []string{"d8:terraform-manager:terraform-auto-converger", "d8:terraform-manager:terraform-state-exporter"} {
			role := f.KubernetesGlobalResource("ClusterRole", name)
			Expect(role.Exists()).To(BeTrue(), name)
			rules := unmarshalPolicyRules(role.Field("rules").String())

			infraProviders := policyRuleForResource(rules, "deckhouse.io", "infraproviders")
			Expect(infraProviders).NotTo(BeNil(), name)
			Expect(infraProviders.Verbs).To(ContainElements("get", "list", "watch"), name)

			for _, resource := range []string{"modules", "modulepulloverrides", "moduleconfigs"} {
				rule := policyRuleForResource(rules, "deckhouse.io", resource)
				Expect(rule).NotTo(BeNil(), name)
				Expect(rule.Verbs).To(ContainElement("get"), name)
				Expect(rule.ResourceNames).To(ContainElement("cloud-provider-yandex"), name)
			}

			legacyInstanceClasses := policyRuleForResource(rules, "deckhouse.io", "yandexinstanceclasses")
			Expect(legacyInstanceClasses).NotTo(BeNil(), name)
			Expect(legacyInstanceClasses.Verbs).To(ContainElements("get", "list"), name)
		}
	})

	It("grants both service accounts the explicit external provider parameters Secret reference", func() {
		f.ValuesSet("global.clusterConfiguration.cloud.provider", "DVP")
		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())

		for _, name := range []string{"terraform-auto-converger", "terraform-state-exporter"} {
			roleName := "d8:terraform-manager:" + name
			role := f.KubernetesResource("Role", "d8-cloud-provider-dvp", roleName)
			Expect(role.Exists()).To(BeTrue(), name)
			rule := policyRuleForResource(unmarshalPolicyRules(role.Field("rules").String()), "", "secrets")
			Expect(rule).NotTo(BeNil(), name)
			Expect(rule.Verbs).To(ContainElement("get"), name)
			Expect(rule.ResourceNames).To(BeEmpty(), name)

			binding := f.KubernetesResource("RoleBinding", "d8-cloud-provider-dvp", roleName)
			Expect(binding.Exists()).To(BeTrue(), name)
			Expect(binding.Field("roleRef.kind").String()).To(Equal("Role"), name)
			Expect(binding.Field("roleRef.name").String()).To(Equal(roleName), name)
			Expect(binding.Field("subjects.0.kind").String()).To(Equal("ServiceAccount"), name)
			Expect(binding.Field("subjects.0.name").String()).To(Equal(name), name)
			Expect(binding.Field("subjects.0.namespace").String()).To(Equal("d8-system"), name)
		}

		for _, name := range []string{"d8:terraform-manager:terraform-auto-converger", "d8:terraform-manager:terraform-state-exporter"} {
			role := f.KubernetesGlobalResource("ClusterRole", name)

			rules := unmarshalPolicyRules(role.Field("rules").String())
			for _, resource := range []string{"modules", "modulepulloverrides"} {
				rule := policyRuleForResource(rules, "deckhouse.io", resource)
				Expect(rule).NotTo(BeNil(), name)
				Expect(rule.Verbs).To(ContainElement("get"), name)
				Expect(rule.ResourceNames).To(ConsistOf("cloud-provider-dvp"), name)
			}

			moduleConfig := policyRuleForResource(rules, "deckhouse.io", "moduleconfigs")
			Expect(moduleConfig).NotTo(BeNil(), name)
			Expect(moduleConfig.Verbs).To(ContainElement("get"), name)
			Expect(moduleConfig.ResourceNames).To(ConsistOf("cloud-provider-dvp", "global", "control-plane-manager"), name)
		}
	})

	It("binds provider-supplied InstanceClass rules without removing legacy access", func() {
		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())

		for _, name := range []string{"terraform-auto-converger", "terraform-state-exporter"} {
			roleName := "d8:terraform-manager:" + name + ":aggregated-role"
			role := f.KubernetesGlobalResource("ClusterRole", roleName)
			Expect(role.Exists()).To(BeTrue(), name)
			Expect(role.Field("aggregationRule.clusterRoleSelectors.0.matchLabels").String()).To(MatchJSON(`{"terraform-manager.deckhouse.io/aggregate-to-`+name+`":"true"}`), name)

			binding := f.KubernetesGlobalResource("ClusterRoleBinding", roleName)
			Expect(binding.Exists()).To(BeTrue(), name)
			Expect(binding.Field("roleRef.name").String()).To(Equal(roleName), name)
			Expect(binding.Field("subjects.0.kind").String()).To(Equal("ServiceAccount"), name)
			Expect(binding.Field("subjects.0.name").String()).To(Equal(name), name)
			Expect(binding.Field("subjects.0.namespace").String()).To(Equal("d8-system"), name)
		}
	})
})

func unmarshalPolicyRules(raw string) []rbacv1.PolicyRule {
	var rules []rbacv1.PolicyRule
	Expect(json.Unmarshal([]byte(raw), &rules)).To(Succeed())

	return rules
}

func policyRuleForResource(rules []rbacv1.PolicyRule, apiGroup, resource string) *rbacv1.PolicyRule {
	for i := range rules {
		if slices.Contains(rules[i].APIGroups, apiGroup) && slices.Contains(rules[i].Resources, resource) {
			return &rules[i]
		}
	}

	return nil
}

var _ = Describe("Module :: terraform-manager :: helm template :: provider images", func() {
	f := SetupHelmConfig(`{"terraformManager":{"autoConvergerEnabled":true,"autoConvergerPeriod":"1h","internal":{}}}`)

	// In-tree providers (aws) render their own terraformManager<Provider> image; external
	// providers (dvp, yandex) ship no per-provider image and must fall back to the shared
	// terraformManager one.
	assertManagerImage := func(provider, expectedImageKey string) {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.clusterConfiguration.cloud.provider", provider)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.HelmRender()

		Expect(f.RenderError).ShouldNot(HaveOccurred())

		expected := "registry.example.com@" + f.ValuesGet("global.modulesImages.digests.terraformManager."+expectedImageKey).String()
		for _, name := range []string{"terraform-auto-converger", "terraform-state-exporter"} {
			deployment := f.KubernetesResource("Deployment", "d8-system", name)
			Expect(deployment.Exists()).To(BeTrue(), name)

			containers := deployment.Field("spec.template.spec.containers").Array()
			Expect(containers).NotTo(BeEmpty(), name)
			Expect(containers[0].Get("image").String()).To(Equal(expected), name)
		}
	}

	It("renders the per-provider image for an in-tree provider", func() {
		assertManagerImage("AWS", "terraformManagerAws")
	})

	It("falls back to the shared image for an external provider", func() {
		assertManagerImage("DVP", "terraformManager")
	})
})
