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

var _ = Describe("Module :: user-authn :: helm template :: controller", func() {
	hec := SetupHelmConfig("")

	It("Should give DexProviderCheck the discovered cluster domain", func() {
		hec.ValuesSet("global.discovery.kubernetesVersion", "1.31.1")
		hec.ValuesSet("userAuthn.internal.kubernetesDexClientAppSecret", "test")
		hec.ValuesSet("userAuthn.internal.dexTLS.crt", "testcert")
		hec.ValuesSet("userAuthn.internal.dexTLS.key", "testkey")
		hec.ValuesSet("userAuthn.internal.dexTLS.ca", "testCA")
		hec.ValuesSet("global.modules.publicDomainTemplate", "%s.example.com")
		hec.ValuesSet("global.modules.https.mode", "CertManager")
		hec.ValuesSet("global.modules.https.certManager.clusterIssuerName", "letsencrypt")
		hec.ValuesSet("global.modulesImages.registry.base", "registry.example.com")
		hec.ValuesSet("global.enabledModules", []string{"cert-manager"})
		hec.ValuesSet("global.discovery.d8SpecificNodeCountByRole.system", 2)
		hec.ValuesSet("global.discovery.clusterDomain", "k8s.local")
		hec.HelmRender()
		Expect(hec.RenderError).ShouldNot(HaveOccurred())

		deployment := hec.KubernetesResource("Deployment", "d8-user-authn", "user-authn-controller")
		Expect(deployment.Field(`spec.template.spec.containers.#(name=="user-authn-controller").env.#(name=="CLUSTER_DOMAIN").value`).String()).To(Equal("k8s.local"))
	})
})
