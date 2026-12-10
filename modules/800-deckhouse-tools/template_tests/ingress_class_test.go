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

	addonvalidation "github.com/flant/addon-operator/pkg/values/validation"
	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	. "github.com/deckhouse/deckhouse/testing/helm"
)

var _ = Describe("Module :: deckhouse-tools :: helm template :: ingress class", func() {
	f := SetupHelmConfig(``)

	applyGlobalDefaults := func() {
		var global map[string]interface{}
		Expect(json.Unmarshal([]byte(f.ValuesGet("global").Raw), &global)).To(Succeed())

		schemas := f.ValuesValidator.GlobalSchemaStorage.Schemas
		addonvalidation.ApplyDefaults(global, schemas[addonvalidation.ConfigValuesSchema])
		addonvalidation.ApplyDefaults(global, schemas[addonvalidation.ValuesSchema])

		raw, err := json.Marshal(global)
		Expect(err).ToNot(HaveOccurred())
		f.ValuesSetFromYaml("global", string(raw))
	}

	ingressClass := func(set func()) string {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.clusterIsBootstrapped", true)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("deckhouseTools", customCertificatePresent)
		f.ValuesSet("deckhouseTools.internal.auth.password", "test")
		set()
		f.ApplyOpenAPIDefaults()
		applyGlobalDefaults()
		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())

		ingress := f.KubernetesResource("Ingress", "d8-system", "deckhouse-tools")
		Expect(ingress.Exists()).To(BeTrue())
		return ingress.Field("spec.ingressClassName").String()
	}

	It("uses the nginx fallback supplied by the global hook", func() {
		Expect(ingressClass(func() {
			f.ValuesSet("global.modules.ingressClass", "nginx")
			f.ValuesSet("global.modules.ingress.ingressClass", "nginx")
		})).To(Equal("nginx"))
	})

	It("uses modules.ingress.ingressClass", func() {
		Expect(ingressClass(func() {
			f.ValuesSet("global.modules.ingress.ingressClass", "nginx-internal")
		})).To(Equal("nginx-internal"))
	})

	It("uses the deprecated modules.ingressClass when modules.ingress.ingressClass is not set", func() {
		Expect(ingressClass(func() {
			f.ValuesSet("global.modules.ingressClass", "nginx-internal")
		})).To(Equal("nginx-internal"))
	})

	It("prefers modules.ingress.ingressClass to the deprecated modules.ingressClass", func() {
		Expect(ingressClass(func() {
			f.ValuesSet("global.modules.ingressClass", "nginx-legacy")
			f.ValuesSet("global.modules.ingress.ingressClass", "nginx-internal")
		})).To(Equal("nginx-internal"))
	})

	It("uses the module ingressClass", func() {
		Expect(ingressClass(func() {
			f.ValuesSet("deckhouseTools.ingressClass", "nginx-module")
		})).To(Equal("nginx-module"))
	})

	It("prefers the module ingressClass to modules.ingress.ingressClass", func() {
		Expect(ingressClass(func() {
			f.ValuesSet("deckhouseTools.ingressClass", "nginx-module")
			f.ValuesSet("global.modules.ingress.ingressClass", "nginx-internal")
		})).To(Equal("nginx-module"))
	})

	It("prefers the module ingressClass to the deprecated modules.ingressClass", func() {
		Expect(ingressClass(func() {
			f.ValuesSet("deckhouseTools.ingressClass", "nginx-module")
			f.ValuesSet("global.modules.ingressClass", "nginx-legacy")
		})).To(Equal("nginx-module"))
	})

	It("prefers the module ingressClass to both global parameters", func() {
		Expect(ingressClass(func() {
			f.ValuesSet("deckhouseTools.ingressClass", "nginx-module")
			f.ValuesSet("global.modules.ingressClass", "nginx-legacy")
			f.ValuesSet("global.modules.ingress.ingressClass", "nginx-internal")
		})).To(Equal("nginx-module"))
	})
})
