// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package hooks

import (
	"fmt"
	"maps"

	"github.com/flant/addon-operator/pkg/values/validation"
	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	"github.com/deckhouse/deckhouse/go_lib/configtools/conversion"
	. "github.com/deckhouse/deckhouse/testing/hooks"
)

var _ = Describe("Global hooks :: sync_legacy_networking_values ::", func() {
	f := HookExecutionConfigInit(`{"global":{"modules":{}}}`, `{}`)

	run := func(settings map[string]interface{}) {
		if settings == nil {
			settings = map[string]interface{}{}
		}
		schema := f.ValuesValidator.GlobalSchemaStorage.Schemas[validation.ConfigValuesSchema]
		validation.ApplyDefaults(settings, schema)
		f.ConfigValuesSet("global", settings)
		// The operator also applies schema defaults to render values (including the ingress object).
		rendered := f.ValuesGet("global").Value().(map[string]any)
		validation.ApplyDefaults(rendered, schema)
		f.ValuesSet("global", rendered)
		f.BindingContexts.Set(f.GenerateBeforeAllContext())
		f.RunHook()
		Expect(f).To(ExecuteSuccessfully())
	}

	ingressSettings := func(newClass, legacyClass string) map[string]interface{} {
		modules := map[string]interface{}{}
		if newClass != "" {
			modules["ingress"] = map[string]interface{}{"ingressClass": newClass}
		}
		if legacyClass != "" {
			modules["ingressClass"] = legacyClass
		}
		return map[string]interface{}{"modules": modules}
	}

	gatewaySettings := func(newGateway, legacyGateway map[string]interface{}) map[string]interface{} {
		modules := map[string]interface{}{}
		if newGateway != nil {
			modules["gatewayAPI"] = map[string]interface{}{"gateway": newGateway}
		}
		if legacyGateway != nil {
			modules["gatewayAPIGateway"] = legacyGateway
		}
		return map[string]interface{}{"modules": modules}
	}

	gateway := func(name, namespace string) map[string]interface{} {
		return map[string]interface{}{"name": name, "namespace": namespace}
	}

	expectIngressClass := func(expected string) {
		Expect(f.ValuesGet("global.modules.ingressClass").String()).To(Equal(expected))
	}

	expectGateway := func(name, namespace string) {
		Expect(f.ValuesGet("global.modules.gatewayAPIGateway.name").String()).To(Equal(name))
		Expect(f.ValuesGet("global.modules.gatewayAPIGateway.namespace").String()).To(Equal(namespace))
	}

	expectNoGateway := func() {
		Expect(f.ValuesGet(legacyGatewayPath).Exists()).To(BeFalse())
		Expect(f.ValuesGet(gatewayPath).Exists()).To(BeFalse())
	}

	for _, version := range []int{1, 2, 3} {
		Context(fmt.Sprintf("ModuleConfig spec.version %d", version), func() {
			apply := func(newClass, legacyClass string, newGateway, legacyGateway map[string]interface{}) {
				settings := ingressSettings(newClass, legacyClass)
				maps.Copy(settings["modules"].(map[string]interface{}), gatewaySettings(newGateway, legacyGateway)["modules"].(map[string]interface{}))

				converter, err := conversion.NewConverterFromDir("openapi/conversions")
				Expect(err).NotTo(HaveOccurred())
				latest, converted, err := converter.ConvertToLatest(version, settings)
				Expect(err).NotTo(HaveOccurred())
				Expect(latest).To(Equal(3))

				// Simulate the controller applying converted settings before running BeforeAll.
				f.ValuesSet("global", converted)
				run(converted)
			}

			for _, class := range []string{"aux", "nginx"} {
				It(fmt.Sprintf("renders the legacy-only class %q in both fields", class), func() {
					apply("", class, nil, nil)

					expectIngressClass(class)
					Expect(f.ValuesGet(ingressClassPath).String()).To(Equal(class))
					Expect(f.ConfigValuesGet(legacyIngressClassPath).String()).To(Equal(class))
					// Only the conversion, not the hook, populates the modern field in config.
					Expect(f.ConfigValuesGet(ingressClassPath).Exists()).To(Equal(version < 3))
				})
			}

			It("renders a legacy-only Gateway in both fields", func() {
				ref := gateway("legacy", "infra")
				apply("", "", nil, ref)

				expectGateway("legacy", "infra")
				Expect(f.ValuesGet(gatewayPath).Value()).To(Equal(ref))
				Expect(f.ConfigValuesGet(gatewayPath).Exists()).To(Equal(version < 3))
			})

			It("copies new-only settings into both deprecated paths", func() {
				apply("aux", "", gateway("shared", "infra"), nil)

				expectIngressClass("aux")
				expectGateway("shared", "infra")
				Expect(f.ValuesGet(gatewayPath).Value()).To(Equal(gateway("shared", "infra")))
				Expect(f.ConfigValuesGet(legacyIngressClassPath).Exists()).To(BeFalse())
				Expect(f.ConfigValuesGet(legacyGatewayPath).Exists()).To(BeFalse())
			})

			It("preserves both values when new and legacy settings differ", func() {
				apply("aux", "nginx", gateway("shared", "infra"), gateway("legacy", "other"))

				expectIngressClass("nginx")
				expectGateway("legacy", "other")
				Expect(f.ValuesGet(ingressClassPath).String()).To(Equal("aux"))
				Expect(f.ValuesGet(gatewayPath + ".name").String()).To(Equal("shared"))
				Expect(f.ValuesGet(gatewayPath + ".namespace").String()).To(Equal("infra"))
			})

			It("uses the fallback values when neither field is set", func() {
				apply("", "", nil, nil)

				expectIngressClass("nginx")
				Expect(f.ValuesGet(ingressClassPath).String()).To(Equal("nginx"))
				Expect(f.ConfigValuesGet(ingressClassPath).Exists()).To(BeFalse())
				Expect(f.ConfigValuesGet(legacyIngressClassPath).Exists()).To(BeFalse())
				expectNoGateway()
			})
		})
	}

	Context("ingressClass", func() {
		Context("static configuration", func() {
			It("Mirrors the new value when the deprecated one is not set", func() {
				run(ingressSettings("nginx-internal", ""))

				expectIngressClass("nginx-internal")
			})

			It("Keeps the explicit deprecated value when both are set", func() {
				f.ValuesSet("global.modules.ingress.ingressClass", "test2")
				run(ingressSettings("test2", "test"))

				expectIngressClass("test")
				Expect(f.ValuesGet("global.modules.ingress.ingressClass").String()).To(Equal("test2"))
			})

			It("Preserves nginx when it is explicitly configured", func() {
				run(ingressSettings("nginx-internal", "nginx"))

				expectIngressClass("nginx")
			})

			It("Keeps the value when both are set to the same value", func() {
				run(ingressSettings("nginx-internal", "nginx-internal"))

				expectIngressClass("nginx-internal")
			})

			It("Keeps the deprecated value when the new one is not set", func() {
				run(ingressSettings("", "nginx-legacy"))

				expectIngressClass("nginx-legacy")
			})

			It("Uses the nginx default when neither value is set", func() {
				run(nil)

				expectIngressClass("nginx")
			})

			It("Does not touch other module settings", func() {
				f.ValuesSet("global.modules.ingress.enabled", false)

				run(nil)

				Expect(f.ValuesGet("global.modules.ingress.enabled").Bool()).To(BeFalse())
			})
		})

		Context("transitions between hook runs", func() {
			It("Restores the new value when the deprecated setting is removed", func() {
				run(ingressSettings("aux", "other"))
				expectIngressClass("other")

				run(ingressSettings("aux", ""))
				expectIngressClass("aux")
			})

			It("Follows changes to the new value", func() {
				run(ingressSettings("nginx-one", ""))
				expectIngressClass("nginx-one")

				run(ingressSettings("nginx-two", ""))
				expectIngressClass("nginx-two")
			})

			It("Replaces the mirrored value when the deprecated one is configured", func() {
				run(ingressSettings("nginx-internal", ""))
				expectIngressClass("nginx-internal")

				run(ingressSettings("nginx-internal", "nginx-legacy"))
				expectIngressClass("nginx-legacy")
			})

			It("Keeps the deprecated value when the new one is removed", func() {
				run(ingressSettings("nginx-internal", "nginx-legacy"))
				expectIngressClass("nginx-legacy")

				run(ingressSettings("", "nginx-legacy"))
				expectIngressClass("nginx-legacy")
			})

			It("Falls back to nginx when the settings are removed", func() {
				run(ingressSettings("nginx-internal", ""))
				expectIngressClass("nginx-internal")

				run(nil)
				expectIngressClass("nginx")
			})

			It("Falls back to nginx when both values are removed", func() {
				run(ingressSettings("nginx-internal", "nginx-legacy"))
				expectIngressClass("nginx-legacy")

				run(ingressSettings("", ""))
				expectIngressClass("nginx")
			})
		})
	})

	Context("gateway", func() {
		Context("static configuration", func() {
			It("Mirrors the new gateway when the deprecated one is not set", func() {
				run(gatewaySettings(gateway("shared", "infra"), nil))

				expectGateway("shared", "infra")
			})

			It("Keeps the explicit deprecated gateway when both are set", func() {
				run(gatewaySettings(gateway("shared", "infra"), gateway("legacy", "legacy")))

				expectGateway("legacy", "legacy")
			})

			It("Keeps the gateway when both are set to the same value", func() {
				run(gatewaySettings(gateway("shared", "infra"), gateway("shared", "infra")))

				expectGateway("shared", "infra")
			})

			It("Keeps the deprecated gateway when the new one is not set", func() {
				run(gatewaySettings(nil, gateway("legacy", "legacy")))

				expectGateway("legacy", "legacy")
			})

			It("Leaves no deprecated gateway when neither value is set", func() {
				run(nil)

				expectNoGateway()
			})

			It("Does not touch other module settings", func() {
				f.ValuesSet("global.modules.gatewayAPI.enabled", false)

				run(nil)

				Expect(f.ValuesGet("global.modules.gatewayAPI.enabled").Bool()).To(BeFalse())
			})
		})

		Context("transitions between hook runs", func() {
			It("Follows changes to the new gateway", func() {
				run(gatewaySettings(gateway("shared-one", "infra"), nil))
				expectGateway("shared-one", "infra")

				run(gatewaySettings(gateway("shared-two", "infra"), nil))
				expectGateway("shared-two", "infra")
			})

			It("Replaces the mirrored gateway when the deprecated one is configured", func() {
				run(gatewaySettings(gateway("shared", "infra"), nil))
				expectGateway("shared", "infra")

				run(gatewaySettings(gateway("shared", "infra"), gateway("legacy", "legacy")))
				expectGateway("legacy", "legacy")
			})

			It("Restores the new gateway when the deprecated one is removed", func() {
				run(gatewaySettings(gateway("shared", "infra"), gateway("legacy", "legacy")))
				expectGateway("legacy", "legacy")

				run(gatewaySettings(gateway("shared", "infra"), nil))
				expectGateway("shared", "infra")
			})

			It("Keeps the deprecated gateway when the new one is removed", func() {
				run(gatewaySettings(gateway("shared", "infra"), gateway("legacy", "legacy")))
				expectGateway("legacy", "legacy")

				run(gatewaySettings(nil, gateway("legacy", "legacy")))
				expectGateway("legacy", "legacy")
			})

			It("Removes the deprecated gateway when the settings are removed", func() {
				run(gatewaySettings(gateway("shared", "infra"), nil))
				expectGateway("shared", "infra")

				run(nil)
				expectNoGateway()
			})

			It("Removes the deprecated gateway when both values are removed", func() {
				run(gatewaySettings(gateway("shared", "infra"), gateway("legacy", "legacy")))
				expectGateway("legacy", "legacy")

				run(gatewaySettings(nil, nil))
				expectNoGateway()
			})
		})
	})
})
