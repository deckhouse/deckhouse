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

var _ = Describe("Module :: multitenancy-manager :: helm template :: ingressclasses grant registration ::", func() {
	f := SetupHelmConfig(``)

	BeforeEach(func() {
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("global.discovery.d8SpecificNodeCountByRole", `{}`)
		f.ValuesSetFromYaml("multitenancyManager.internal.admissionWebhookCert", `{"ca": "test-ca", "crt": "test", "key": "test"}`)
		f.ValuesSetFromYaml("multitenancyManager.internal.quotaLedgerCert", `{"ca": "test-ca", "crt": "test", "key": "test"}`)
		f.ApplyOpenAPIDefaults()
		f.HelmRender()
	})

	It("registers IngressClass available to every project, without exclusions", func() {
		Expect(f.RenderError).ShouldNot(HaveOccurred())
		def := f.KubernetesGlobalResource("GrantableClusterResourceDefinition", "ingressclasses")
		Expect(def.Exists()).To(BeTrue())
		Expect(def.Field("metadata.labels.module").String()).To(Equal("multitenancy-manager"))
		Expect(def.Field("spec.grantedResource").String()).To(MatchJSON(`{"apiGroup": "networking.k8s.io", "kind": "IngressClass"}`))
		Expect(def.Field("spec.enforcement").String()).To(Equal("Managed"))
		Expect(def.Field("spec.defaultAvailability").String()).To(Equal("All"))
		Expect(def.Field("spec.excluded").Exists()).To(BeFalse())
		Expect(def.Field("spec.defaultFrom").String()).To(MatchJSON(`{"annotationKey": "ingressclass.kubernetes.io/is-default-class"}`))
		Expect(def.Field("spec.catalogFields").String()).To(MatchJSON(`[
  {"name": "controller", "path": "$.spec.controller"},
  {"name": "parametersKind", "path": "$.spec.parameters.kind"},
  {"name": "parametersName", "path": "$.spec.parameters.name"}
]`))
	})

	It("checks spec.ingressClassName and the kubernetes.io/ingress.class annotation, each in its own reference", func() {
		Expect(f.RenderError).ShouldNot(HaveOccurred())
		rule := `{"apiGroups": ["networking.k8s.io"], "apiVersions": ["*"], "resources": ["ingresses"]}`

		spec := f.KubernetesGlobalResource("GrantableClusterResourceReference", "ingressclasses-ingress")
		Expect(spec.Field("spec.grantableClusterResourceName").String()).To(Equal("ingressclasses"))
		Expect(spec.Field("spec.rule").String()).To(MatchJSON(rule))
		Expect(spec.Field("spec.fieldPaths").String()).To(MatchJSON(`[
  {
    "path": "$.spec.ingressClassName",
    "missingPath": "$[?@ == 'Ingress' && !$.spec.ingressClassName && !$.metadata.annotations['kubernetes.io/ingress.class']]",
    "missingName": "nginx",
    "defaulting": "None"
  }
]`))

		annotation := f.KubernetesGlobalResource("GrantableClusterResourceReference", "ingressclasses-ingress-annotation")
		Expect(annotation.Field("spec.grantableClusterResourceName").String()).To(Equal("ingressclasses"))
		Expect(annotation.Field("spec.rule").String()).To(MatchJSON(rule))
		Expect(annotation.Field("spec.fieldPaths").String()).To(MatchJSON(`[
  {"path": "$.metadata.annotations['kubernetes.io/ingress.class']", "defaulting": "None"}
]`))
	})

	It("does not depend on any other module being enabled", func() {
		f.ValuesSetFromYaml("global.enabledModules", `[]`)
		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())
		Expect(f.KubernetesGlobalResource("GrantableClusterResourceDefinition", "ingressclasses").Exists()).To(BeTrue())
		for _, name := range []string{"ingressclasses-ingress", "ingressclasses-ingress-annotation"} {
			Expect(f.KubernetesGlobalResource("GrantableClusterResourceReference", name).Exists()).To(BeTrue(), name)
		}
	})
})
