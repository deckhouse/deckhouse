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

var _ = Describe("Module :: multitenancy-manager :: helm template :: project generation policy ::", func() {
	const name = "d8-multitenancy-manager-project-generation"
	f := SetupHelmConfig(``)

	BeforeEach(func() {
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("global.discovery.d8SpecificNodeCountByRole", `{}`)
		f.ValuesSetFromYaml("multitenancyManager.internal.admissionWebhookCert", `{"ca": "test-ca", "crt": "test", "key": "test"}`)
		f.ValuesSetFromYaml("multitenancyManager.internal.quotaLedgerCert", `{"ca": "test-ca", "crt": "test", "key": "test"}`)
		f.ApplyOpenAPIDefaults()
	})

	It("does not require validating admission policies on older clusters", func() {
		f.HelmRender()
		Expect(f.RenderError).NotTo(HaveOccurred())
		Expect(f.KubernetesGlobalResource("ValidatingAdmissionPolicy", name).Exists()).To(BeFalse())
		Expect(f.KubernetesGlobalResource("ValidatingAdmissionPolicyBinding", name).Exists()).To(BeFalse())
	})

	It("only guards Project updates in the two served versions", func() {
		f.HelmRender(WithAPIVersions(validatingAdmissionPolicyAPI, validatingAdmissionPolicyBindingAPI))
		Expect(f.RenderError).NotTo(HaveOccurred())
		policy := f.KubernetesGlobalResource("ValidatingAdmissionPolicy", name)
		Expect(policy.Exists()).To(BeTrue())
		compileRenderedPolicy(policy.ToYaml())
		Expect(policy.Field("spec.matchConstraints.matchPolicy").String()).To(Equal("Exact"))
		Expect(policy.Field("spec.matchConstraints.resourceRules").String()).To(MatchJSON(
			`[{"apiGroups":["deckhouse.io"],"apiVersions":["v1alpha2","v1alpha3"],"operations":["UPDATE"],"resources":["projects"]}]`))
		Expect(policy.Field("spec.matchConditions.0.expression").String()).To(ContainSubstring(controllerServiceAccount))
		binding := f.KubernetesGlobalResource("ValidatingAdmissionPolicyBinding", name)
		Expect(binding.Field("spec.policyName").String()).To(Equal(name))
		Expect(binding.Field("spec.validationActions").Array()).To(ContainElement(HaveField("Str", "Deny")))
	})
})
