/*
Copyright 2021 Flant JSC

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

package core

import (
	"encoding/base64"
	"strings"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	. "github.com/onsi/ginkgo"
	. "github.com/onsi/ginkgo/extensions/table"
	. "github.com/onsi/gomega"
	"sigs.k8s.io/yaml"

	sdkpatchablevalues "github.com/deckhouse/module-sdk/pkg/patchable-values"

	. "github.com/deckhouse/deckhouse/testing/hooks"
)

var _ = Describe("Modules :: node-manager :: hooks :: discover_cloud_provider ::", func() {
	const (
		stateSecret = `
---
apiVersion: v1
data:
  b64String: YWJj               # abc
  b64JSON: eyJwYXJzZSI6Im1lIn0= # {"parse":"me"}
kind: Secret
metadata:
  name: d8-node-manager-cloud-provider
  namespace: kube-system
`
		stateSecretModified = `
---
apiVersion: v1
data:
  b64String: eHl6                       # xyz
  b64JSON: eyJwYXJzZSI6InlvdXJzZWxmIn0= # {"parse":"yourself"}
kind: Secret
metadata:
  name: d8-node-manager-cloud-provider
  namespace: kube-system
`
	)

	f := HookExecutionConfigInit(`{"nodeManager":{"internal": {}}}`, `{}`)
	f.RegisterCRD("deckhouse.io", "v1alpha1", "InfraProvider", false)
	f.RegisterCRD("deckhouse.io", "v1alpha1", "Instance", false)
	f.RegisterCRD("deckhouse.io", "v1alpha2", "Instance", false)
	f.RegisterCRD("machine.sapcloud.io", "v1alpha1", "Machine", true)
	f.RegisterCRD("machine.sapcloud.io", "v1alpha1", "MachineDeployment", true)
	f.RegisterCRD("machine.sapcloud.io", "v1alpha1", "MachineSet", true)

	Context("Empty cluster", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(``))
			f.RunHook()
		})

		Context("Someone added d8-node-manager-cloud-provider", func() {
			BeforeEach(func() {
				f.BindingContexts.Set(f.KubeStateSet(stateSecret))
				f.RunHook()
			})

			It("`nodeManager.internal.cloudProvider must be filled with data from secret", func() {
				Expect(f).To(ExecuteSuccessfully())
				Expect(f.ValuesGet("nodeManager.internal.cloudProvider.b64String").String()).To(Equal("abc"))
				Expect(f.ValuesGet("nodeManager.internal.cloudProvider.b64JSON.parse").String()).To(Equal("me"))
			})
		})
	})

	Context("Secret d8-node-manager-cloud-provider is in cluster", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(stateSecret))
			f.RunHook()
		})

		It("`nodeManager.internal.cloudProvider must be filled with data from secret", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.cloudProvider.b64String").String()).To(Equal("abc"))
			Expect(f.ValuesGet("nodeManager.internal.cloudProvider.b64JSON.parse").String()).To(Equal("me"))
		})

		Context("Secret d8-node-manager-cloud-provider was modified", func() {
			BeforeEach(func() {
				f.BindingContexts.Set(f.KubeStateSet(stateSecretModified))
				f.RunHook()
			})

			It("`nodeManager.internal.cloudProvider must be filled with data from secret", func() {
				Expect(f).To(ExecuteSuccessfully())
				Expect(f.ValuesGet("nodeManager.internal.cloudProvider.b64String").String()).To(Equal("xyz"))
				Expect(f.ValuesGet("nodeManager.internal.cloudProvider.b64JSON.parse").String()).To(Equal("yourself"))
			})
		})
	})

	Context("InfraProvider", func() {
		BeforeEach(func() {
			f.RegisterCRD("deckhouse.io", "v1", "YandexInstanceClass", false)
		})

		runWithZones := func(zonesYAML string) {
			parameters := infraProviderParameters + "  zones.yaml: " + base64.StdEncoding.EncodeToString([]byte(zonesYAML)) + "\n"
			f.BindingContexts.Set(f.KubeStateSet(infraProviderYandex + "\n---\n" + parameters))
			f.RunHook()
		}
		const providerZonesPath = "nodeManager.internal.cloudProvider.zones"

		It("CA zones: publishes a duplicate provider zone only once", func() {
			runWithZones("[zone-a, zone-a]")
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet(providerZonesPath).Raw).To(MatchJSON(`["zone-a"]`))
		})

		It("CA zones: reads the mapping format", func() {
			runWithZones("zones: [zone-a, zone-b]")
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet(providerZonesPath).Raw).To(MatchJSON(`["zone-a", "zone-b"]`))
		})

		It("CA zones: retains the last valid provider zones after malformed YAML", func() {
			runWithZones("[zone-a, zone-b]")
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet(providerZonesPath).Raw).To(MatchJSON(`["zone-a", "zone-b"]`))

			runWithZones("[")
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet(providerZonesPath).Raw).To(MatchJSON(`["zone-a", "zone-b"]`))
		})

		It("projects only non-secret provider metadata and explicit MCM params", func() {
			f.BindingContexts.Set(f.KubeStateSet(infraProviderYandex + "\n---\n" + infraProviderParameters + "\n---\n" + legacyYandexWithoutMCMParams))
			f.RunHook()

			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.cloudProvider.type").String()).To(Equal("yandex"))
			Expect(f.ValuesGet("nodeManager.internal.cloudProvider.instanceClassKind").String()).To(Equal("YandexInstanceClass"))
			Expect(f.ValuesGet("nodeManager.internal.cloudProvider.instanceClassAPIVersion").String()).To(Equal("deckhouse.io/v1"))
			Expect(f.ValuesGet("nodeManager.internal.cloudProvider.mcmMachineClassKind").String()).To(Equal("YandexMachineClass"))
			Expect(f.ValuesGet("nodeManager.internal.cloudProvider.capiClusterName").String()).To(Equal("test-value"))
			Expect(f.ValuesGet("nodeManager.internal.mcmEnabled").Bool()).To(BeTrue())
			Expect(f.ValuesGet("nodeManager.internal.machineSafetyOrphanVMsPeriod").String()).To(Equal("17m"))
			Expect(f.ValuesGet("nodeManager.internal.cloudProvider.region").Exists()).To(BeFalse())
			Expect(f.ValuesGet("nodeManager.internal.cloudProvider.parameters").Exists()).To(BeFalse())
		})

		It("requests a Yandex CAPI kubeconfig when the parameters omit the cluster name", func() {
			providerYAML := strings.Replace(infraProviderCAPI, "  machines:\n", "  machines:\n    parametersRef:\n      name: d8-cloud-provider-yandex-parameters\n      namespace: d8-cloud-provider-yandex\n", 1)
			parameters := strings.Replace(infraProviderParameters, "  capiClusterName: dGVzdC12YWx1ZQ==\n", "", 1)
			f.ValuesSet("nodeManager.internal.cloudProvider.capiClusterName", "old-cluster")
			f.BindingContexts.Set(f.KubeStateSet(providerYAML + "\n---\n" + parameters))
			f.RunHook()

			Expect(f).To(ExecuteSuccessfully())
			clusterName := f.ValuesGet("nodeManager.internal.cloudProvider.capiClusterName").String()
			Expect(clusterName).To(Equal("yandex"))

			provider := &v1alpha1.InfraProvider{}
			Expect(yaml.Unmarshal([]byte(providerYAML), provider)).To(Succeed())
			values, err := sdkpatchablevalues.NewPatchableValues(map[string]any{
				"nodeManager": map[string]any{"internal": map[string]any{
					"capiControllerManagerEnabled": true,
					"cloudProvider":                map[string]any{"capiClusterName": clusterName},
				}},
			})
			Expect(err).NotTo(HaveOccurred())
			Expect(capiKubeconfigRequests(&go_hook.HookInput{Values: values}, provider)).To(Equal([]string{"yandex"}))
		})

		It("drops a stale CAPI cluster name when CAPI is disabled and the parameters omit it", func() {
			parameters := strings.Replace(infraProviderParameters, "  capiClusterName: dGVzdC12YWx1ZQ==\n", "", 1)
			f.ValuesSet("nodeManager.internal.cloudProvider.capiClusterName", "old-cluster")
			f.BindingContexts.Set(f.KubeStateSet(infraProviderYandex + "\n---\n" + parameters))
			f.RunHook()

			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.cloudProvider.capiClusterName").Exists()).To(BeFalse())
		})

		It("does not fall back to legacy values for a rejected provider", func() {
			rejected := strings.Replace(infraProviderYandex, `status: "True"`, `status: "False"`, 1)
			rejected = strings.Replace(rejected, "reason: Valid", "reason: InvalidReference\n    message: parameters secret is invalid", 1)
			f.BindingContexts.Set(f.KubeStateSet(rejected + "\n---\n" + legacyYandexWithoutMCMParams))
			f.RunHook()

			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.cloudProvider").Exists()).To(BeFalse())
			Expect(f.ValuesGet("nodeManager.internal.machineSafetyOrphanVMsPeriod").Exists()).To(BeFalse())
		})

		It("falls back to legacy values after a confirmed module downgrade", func() {
			downgraded := strings.Replace(infraProviderYandex, `status: "True"`, `status: "False"`, 1)
			downgraded = strings.Replace(downgraded, "reason: Valid", "reason: ModuleDowngraded", 1)
			f.BindingContexts.Set(f.KubeStateSet(downgraded + "\n---\n" + legacyYandexWithoutMCMParams))
			f.RunHook()

			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.cloudProvider.type").String()).To(Equal("yandex"))
			Expect(f.ValuesGet("nodeManager.internal.cloudProvider.region").String()).To(Equal("ru-central1"))
			Expect(f.ValuesGet("nodeManager.internal.machineSafetyOrphanVMsPeriod").String()).To(Equal("30s"))
			Expect(f.ValuesGet("nodeManager.internal.capiEnabled").Exists()).To(BeFalse())
			Expect(f.ValuesGet("nodeManager.internal.mcmEnabled").Exists()).To(BeFalse())
		})

		It("stays fail-closed after a module downgrade while dual-publish is active", func() {
			downgraded := strings.Replace(infraProviderYandex, `status: "True"`, `status: "False"`, 1)
			downgraded = strings.Replace(downgraded, "reason: Valid", "reason: ModuleDowngraded", 1)
			dualPublished := strings.Replace(legacyYandexWithoutMCMParams, "  namespace: kube-system", "  namespace: kube-system\n  annotations:\n    infra-provider.deckhouse.io/dual-publish: \"true\"", 1)
			f.BindingContexts.Set(f.KubeStateSet(downgraded + "\n---\n" + dualPublished))
			f.RunHook()

			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.cloudProvider").Exists()).To(BeFalse())
			Expect(f.ValuesGet("nodeManager.internal.machineSafetyOrphanVMsPeriod").Exists()).To(BeFalse())
		})

		It("uses deployment last-known-good MCM args on a cold start", func() {
			f.BindingContexts.Set(f.KubeStateSet(infraProviderYandex + "\n---\n" + liveMCMDeployment))
			f.RunHook()

			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.cloudProvider.type").String()).To(Equal("yandex"))
			Expect(f.ValuesGet("nodeManager.internal.machineSafetyOrphanVMsPeriod").String()).To(Equal("17m"))
		})

		DescribeTable("keeps live MCM settings on a cold start with only a surviving resource", func(apiVersion, kind string) {
			resource := strings.NewReplacer("machine.sapcloud.io/v1alpha1", apiVersion, "kind: Machine", "kind: "+kind).Replace(liveMCMDeployment)
			if kind == "Instance" {
				resource = strings.TrimSuffix(resource, "  namespace: d8-cloud-instance-manager\n")
			}
			f.BindingContexts.Set(f.KubeStateSet(resource))
			f.RunHook()

			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.cloudProvider.type").String()).To(Equal("yandex"))
			Expect(f.ValuesGet("nodeManager.internal.machineSafetyOrphanVMsPeriod").String()).To(Equal("17m"))
		},
			Entry("MachineSet", "machine.sapcloud.io/v1alpha1", "MachineSet"),
			Entry("Instance v1alpha2", "deckhouse.io/v1alpha2", "Instance"),
		)

		DescribeTable("keeps CAPI and live MCM settings without validated MCM parameters", func(changed, replacement string) {
			capi := infraProviderCAPI[strings.Index(infraProviderCAPI, "      capi:"):strings.Index(infraProviderCAPI, "status:")]
			provider := strings.Replace(infraProviderYandex, "    engines:\n", "    engines:\n"+capi, 1)
			parameters := strings.Replace(infraProviderParameters, "bWFjaGluZVNhZmV0eU9ycGhhblZtc1BlcmlvZDogMTdt", base64.StdEncoding.EncodeToString([]byte("machineSafetyOrphanVMsPeriod: 8m")), 1)
			provider = strings.Replace(provider, changed, replacement, 1)
			parameters = strings.Replace(parameters, changed, replacement, 1)
			f.BindingContexts.Set(f.KubeStateSet(provider + "\n---\n" + parameters + "\n---\n" + liveMCMDeployment))
			f.RunHook()

			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.capiEnabled").Bool()).To(BeTrue())
			Expect(f.ValuesGet("nodeManager.internal.cloudProvider.capiClusterName").String()).To(Equal("test-value"))
			Expect(f.ValuesGet("nodeManager.internal.machineSafetyOrphanVMsPeriod").String()).To(Equal("17m"))
		},
			Entry("malformed YAML", base64.StdEncoding.EncodeToString([]byte("machineSafetyOrphanVMsPeriod: 8m")), base64.StdEncoding.EncodeToString([]byte("machineSafetyOrphanVMsPeriod: ["))),
			Entry("MCM rejected", "type: MCMAccepted\n    status: \"True\"", "type: MCMAccepted\n    status: \"False\""),
			Entry("stale MCM acceptance", "type: MCMAccepted\n    status: \"True\"\n    reason: Valid\n    observedGeneration: 1", "type: MCMAccepted\n    status: \"True\"\n    reason: Valid\n    observedGeneration: 0"),
			Entry("unconfirmed Secret version", `resourceVersion: "12"`, `resourceVersion: "13"`),
			Entry("mismatched release revisions", `release-revision: "1" # parameters`, `release-revision: "2"`),
		)

		It("keeps legacy active while the provider is Pending", func() {
			pending := infraProviderYandex[:strings.Index(infraProviderYandex, "status:")]
			f.BindingContexts.Set(f.KubeStateSet(pending + "\n---\n" + legacyYandexWithoutMCMParams))
			f.RunHook()

			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.cloudProvider.region").String()).To(Equal("ru-central1"))
			Expect(f.ValuesGet("nodeManager.internal.machineSafetyOrphanVMsPeriod").String()).To(Equal("30s"))
		})

		It("does not accept a stale Accepted condition or legacy credentials", func() {
			stale := strings.Replace(infraProviderYandex, "observedGeneration: 1", "observedGeneration: 0", 1)
			f.BindingContexts.Set(f.KubeStateSet(stale + "\n---\n" + legacyYandexWithoutMCMParams + "\n---\n" + liveMCMDeployment))
			f.RunHook()

			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.cloudProvider.type").String()).To(Equal("yandex"))
			Expect(f.ValuesGet("nodeManager.internal.cloudProvider.region").Exists()).To(BeFalse())
			Expect(f.ValuesGet("nodeManager.internal.machineSafetyOrphanVMsPeriod").String()).To(Equal("17m"))
		})

		It("stays fail-closed when a dual-published legacy Secret outlives provider parameters", func() {
			dualPublished := strings.Replace(legacyYandexWithoutMCMParams, "  namespace: kube-system", "  namespace: kube-system\n  annotations:\n    infra-provider.deckhouse.io/dual-publish: \"true\"", 1)
			f.BindingContexts.Set(f.KubeStateSet(infraProviderYandex + "\n---\n" + dualPublished + "\n---\n" + liveMCMDeployment))
			f.RunHook()

			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.cloudProvider.type").String()).To(Equal("yandex"))
			Expect(f.ValuesGet("nodeManager.internal.cloudProvider.region").Exists()).To(BeFalse())
			Expect(f.ValuesGet("nodeManager.internal.machineSafetyOrphanVMsPeriod").String()).To(Equal("17m"))
		})

		It("selects the oldest provider when multiple InfraProviders exist", func() {
			oldest := strings.Replace(infraProviderYandex, "  name: yandex", "  name: yandex\n  creationTimestamp: \"2026-01-01T00:00:00Z\"", 1)
			newcomer := strings.Replace(infraProviderYandex, "  name: yandex", "  name: newcomer\n  creationTimestamp: \"2026-01-02T00:00:00Z\"", 1)
			f.BindingContexts.Set(f.KubeStateSet(newcomer + "\n---\n" + oldest + "\n---\n" + liveMCMDeployment))
			f.RunHook()

			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.cloudProvider.type").String()).To(Equal("yandex"))
			Expect(f.ValuesGet("nodeManager.internal.machineSafetyOrphanVMsPeriod").String()).To(Equal("17m"))
		})

		It("keeps the legacy 30s default when an old Yandex Secret has no mcmParams", func() {
			f.BindingContexts.Set(f.KubeStateSet(infraProviderYandex + "\n---\n" + legacyYandexWithoutMCMParams + "\n---\n" + liveMCMDeployment))
			f.RunHook()

			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.machineSafetyOrphanVMsPeriod").String()).To(Equal("30s"))
		})
	})
})
