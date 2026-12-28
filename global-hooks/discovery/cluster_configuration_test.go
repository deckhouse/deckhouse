// Copyright 2021 Flant JSC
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
	"github.com/flant/addon-operator/pkg/values/validation"
	_ "github.com/flant/addon-operator/sdk"
	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	"github.com/deckhouse/deckhouse/go_lib/k8sversions"
	. "github.com/deckhouse/deckhouse/testing/hooks"
)

// maxNodesAmount returns the d8_max_nodes_amount_by_pod_cidr value, or nil when the hook did not
// emit it. Returning the pointer keeps "not collected" distinguishable from a collected zero.
func maxNodesAmount(f *HookExecutionConfig) *float64 {
	for _, m := range f.MetricsCollector.CollectedMetrics() {
		if m.Name == "d8_max_nodes_amount_by_pod_cidr" {
			return m.Value
		}
	}
	return nil
}

var _ = Describe("Global hooks :: discovery/clusterConfiguration ::", func() {
	const (
		initValuesString       = `{"global": {"discovery": {}}}`
		initConfigValuesString = `{}`
	)

	defaultMinor := k8sversions.Default().MajorMinor
	pinnedMinor := k8sversions.Oldest().MajorMinor
	if pinnedMinor == defaultMinor {
		pinnedMinor = k8sversions.Newest().MajorMinor
	}
	var (
		stateA = clusterConfigurationSecret(ccStateAClusterConfiguration(pinnedMinor))
		stateB = clusterConfigurationSecret(ccStateBClusterConfiguration(pinnedMinor))
		stateC = clusterConfigurationSecret(ccStateCClusterConfiguration)
	)

	withDefaultKubernetesVersion(defaultMinor)

	f := HookExecutionConfigInit(initValuesString, initConfigValuesString)
	f.RegisterCRD("deckhouse.io", "v1alpha1", "ModuleConfig", false)

	Context("Cluster has a d8-cluster-configuration Secret", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSetAndWaitForBindingContexts(stateA, 1))
			f.RunHook()
		})

		It("Should correctly fill the Values store from it", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(pinnedMinor).NotTo(Equal(defaultMinor), "the pin must be distinguishable from Automatic")
			Expect(f.ValuesGet("global.clusterConfiguration.clusterType").String()).To(Equal("Static"))
			Expect(f.ValuesGet("global.clusterConfiguration.cloud.provider").String()).To(Equal("OpenStack"))
			Expect(f.ValuesGet("global.clusterConfiguration.cloud.prefix").String()).To(Equal("kube"))
			Expect(f.ValuesGet("global.clusterConfiguration.podSubnetCIDR").String()).To(Equal("10.111.0.0/16"))
			Expect(f.ValuesGet("global.clusterConfiguration.podSubnetNodeCIDRPrefix").String()).To(Equal("24"))
			Expect(f.ValuesGet("global.clusterConfiguration.serviceSubnetCIDR").String()).To(Equal("10.222.0.0/16"))
			Expect(f.ValuesGet("global.clusterConfiguration.kubernetesVersion").String()).To(Equal(pinnedMinor))

			Expect(f.ValuesGet("global.discovery.podSubnet").String()).To(Equal("10.111.0.0/16"))
			Expect(f.ValuesGet("global.discovery.serviceSubnet").String()).To(Equal("10.222.0.0/16"))
			Expect(f.ValuesGet("global.discovery.clusterDomain").String()).To(Equal("test.local"))

			Expect(maxNodesAmount(f)).To(HaveValue(Equal(float64(256))))
		})

		Context("d8-cluster-configuration Secret has changed", func() {
			BeforeEach(func() {
				f.BindingContexts.Set(f.KubeStateSetAndWaitForBindingContexts(stateB, 1))
				f.RunHook()
			})

			It("Should correctly fill the Values store from it", func() {
				Expect(f).To(ExecuteSuccessfully())
				Expect(f.ValuesGet("global.clusterConfiguration.clusterType").String()).To(Equal("Cloud"))
				Expect(f.ValuesGet("global.clusterConfiguration.cloud.provider").String()).To(Equal("AWS"))
				Expect(f.ValuesGet("global.clusterConfiguration.cloud.prefix").String()).To(Equal("lube"))
				Expect(f.ValuesGet("global.clusterConfiguration.podSubnetCIDR").String()).To(Equal("10.122.0.0/16"))
				Expect(f.ValuesGet("global.clusterConfiguration.podSubnetNodeCIDRPrefix").String()).To(Equal("26"))
				Expect(f.ValuesGet("global.clusterConfiguration.serviceSubnetCIDR").String()).To(Equal("10.213.0.0/16"))
				Expect(f.ValuesGet("global.clusterConfiguration.kubernetesVersion").String()).To(Equal(pinnedMinor))

				Expect(f.ValuesGet("global.discovery.podSubnet").String()).To(Equal("10.122.0.0/16"))
				Expect(f.ValuesGet("global.discovery.serviceSubnet").String()).To(Equal("10.213.0.0/16"))
				Expect(f.ValuesGet("global.discovery.clusterDomain").String()).To(Equal("test.local"))

				Expect(maxNodesAmount(f)).To(HaveValue(Equal(float64(1024))))
			})
		})

		Context("d8-cluster-configuration Secret got deleted", func() {
			BeforeEach(func() {
				f.BindingContexts.Set(f.KubeStateSetAndWaitForBindingContexts("", 0))
				f.RunHook()
			})

			It("Should not fail, but should not create any Values", func() {
				Expect(f).To(ExecuteSuccessfully())

				Expect(f.ValuesGet("global.clusterConfiguration").Exists()).To(Not(BeTrue()))
			})
		})
	})

	Context("Cluster has a bundle-only cloud provider", func() {
		globalSchemaStorage := f.ValuesValidator.GlobalSchemaStorage

		BeforeEach(func() {
			schemaStorage, err := validation.NewSchemaStorage(nil, nil)
			Expect(err).NotTo(HaveOccurred())

			f.ValuesValidator.GlobalSchemaStorage = schemaStorage
			f.BindingContexts.Set(f.KubeStateSetAndWaitForBindingContexts(clusterConfigurationSecret(`
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
cloud:
  provider: Selectel
  prefix: selectel-test
podSubnetCIDR: 10.111.0.0/16
podSubnetNodeCIDRPrefix: "24"
serviceSubnetCIDR: 10.222.0.0/16
kubernetesVersion: "1.33"
clusterDomain: "test.local"
`), 1))
			f.RunHook()
		})

		AfterEach(func() {
			f.ValuesValidator.GlobalSchemaStorage = globalSchemaStorage
		})

		It("discovers ClusterConfiguration without a local provider bundle", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("global.clusterConfiguration.cloud.provider").String()).To(Equal("Selectel"))
		})
	})

	Context("Cluster doesn't have a d8-cluster-configuration Secret", func() {
		f := HookExecutionConfigInit(initValuesString, initConfigValuesString)
		f.RegisterCRD("deckhouse.io", "v1alpha1", "ModuleConfig", false)

		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSetAndWaitForBindingContexts("", 0))
			f.RunHook()
		})

		It("Should not fail, but should not create any Values", func() {
			Expect(f).To(ExecuteSuccessfully())

			Expect(f.ValuesGet("global.clusterConfiguration").Exists()).To(Not(BeTrue()))
		})
	})

	Context("Network parameters in ModuleConfig control-plane-manager", func() {
		// Both key families must carry the resolved value: global.discovery.* feeds CNI, kube-proxy and
		// the provider CCMs, while global.clusterConfiguration.* is what every template reads.
		assertNetwork := func(pod, service, prefix string) {
			Expect(f.ValuesGet("global.discovery.podSubnet").String()).To(Equal(pod))
			Expect(f.ValuesGet("global.discovery.serviceSubnet").String()).To(Equal(service))
			Expect(f.ValuesGet("global.discovery.podSubnetNodeCIDRPrefix").String()).To(Equal(prefix))

			Expect(f.ValuesGet("global.clusterConfiguration.podSubnetCIDR").String()).To(Equal(pod))
			Expect(f.ValuesGet("global.clusterConfiguration.serviceSubnetCIDR").String()).To(Equal(service))
			Expect(f.ValuesGet("global.clusterConfiguration.podSubnetNodeCIDRPrefix").String()).To(Equal(prefix))
		}

		Context("Fully migrated: ModuleConfig overrides all three deprecated fields", func() {
			BeforeEach(func() {
				f.BindingContexts.Set(f.KubeStateSetAndWaitForBindingContexts(
					stateA+networkModuleConfigYAML("10.1.0.0/16", "10.2.0.0/16", "25"), 2))
				f.RunHook()
			})

			It("publishes the ModuleConfig values into both key families", func() {
				Expect(f).To(ExecuteSuccessfully())
				assertNetwork("10.1.0.0/16", "10.2.0.0/16", "25")
			})

			It("counts the maximum node amount from the resolved values", func() {
				Expect(f).To(ExecuteSuccessfully())
				// /16 pod subnet with a /25 node prefix: 2^(25-16) = 512.
				Expect(maxNodesAmount(f)).To(HaveValue(Equal(float64(512))))
			})
		})

		Context("Half migrated: only the pod CIDR moved to ModuleConfig", func() {
			BeforeEach(func() {
				f.BindingContexts.Set(f.KubeStateSetAndWaitForBindingContexts(
					stateA+networkModuleConfigYAML("10.1.0.0/16", "", ""), 2))
				f.RunHook()
			})

			It("resolves each parameter independently", func() {
				Expect(f).To(ExecuteSuccessfully())
				assertNetwork("10.1.0.0/16", "10.222.0.0/16", "24")
			})
		})

		Context("ModuleConfig exists with no network group", func() {
			BeforeEach(func() {
				f.BindingContexts.Set(f.KubeStateSetAndWaitForBindingContexts(
					stateA+networkModuleConfigYAML("", "", ""), 2))
				f.RunHook()
			})

			It("keeps using the deprecated ClusterConfiguration fields", func() {
				Expect(f).To(ExecuteSuccessfully())
				assertNetwork("10.111.0.0/16", "10.222.0.0/16", "24")
			})
		})

		Context("ClusterConfiguration without the deprecated network fields", func() {
			BeforeEach(func() {
				f.BindingContexts.Set(f.KubeStateSetAndWaitForBindingContexts(
					clusterConfigurationSecret(ccStateNoNetworkClusterConfiguration)+
						networkModuleConfigYAML("10.1.0.0/16", "10.2.0.0/16", ""), 2))
				f.RunHook()
			})

			// A cluster bootstrapped after this release may carry the values only in ModuleConfig, the
			// deprecated fields having never been written. The prefix then comes from the code constant.
			It("resolves entirely from ModuleConfig and defaults the prefix", func() {
				Expect(f).To(ExecuteSuccessfully())
				assertNetwork("10.1.0.0/16", "10.2.0.0/16", "24")
			})
		})

		Context("A CIDR is set in neither document", func() {
			BeforeEach(func() {
				f.BindingContexts.Set(f.KubeStateSetAndWaitForBindingContexts(
					clusterConfigurationSecret(ccStateNoNetworkClusterConfiguration), 1))
				f.RunHook()
			})

			// Fail rather than publish "": an empty string here reaches --cluster-cidr and
			// --service-cluster-ip-range on every master.
			It("fails instead of publishing an empty subnet", func() {
				Expect(f).ToNot(ExecuteSuccessfully())
				Expect(f.GoHookError.Error()).To(ContainSubstring("podSubnetCIDR is set neither in ModuleConfig"))
			})
		})
	})

	Context("Cluster has a d8-cluster-configuration Secret with kubernetesVersion = `Automatic`", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSetAndWaitForBindingContexts(stateC, 1))
			f.RunHook()
		})

		It("Should correctly fill the Values store from it", func() {
			Expect(f).To(ExecuteSuccessfully())

			Expect(f.ValuesGet("global.clusterConfiguration.clusterType").String()).To(Equal("Cloud"))
			Expect(f.ValuesGet("global.clusterConfiguration.cloud.provider").String()).To(Equal("AWS"))
			Expect(f.ValuesGet("global.clusterConfiguration.cloud.prefix").String()).To(Equal("lube"))
			Expect(f.ValuesGet("global.clusterConfiguration.podSubnetCIDR").String()).To(Equal("10.122.0.0/16"))
			Expect(f.ValuesGet("global.clusterConfiguration.podSubnetNodeCIDRPrefix").String()).To(Equal("26"))
			Expect(f.ValuesGet("global.clusterConfiguration.serviceSubnetCIDR").String()).To(Equal("10.213.0.0/16"))
			Expect(f.ValuesGet("global.clusterConfiguration.kubernetesVersion").String()).To(Equal(defaultMinor))

			Expect(f.ValuesGet("global.discovery.podSubnet").String()).To(Equal("10.122.0.0/16"))
			Expect(f.ValuesGet("global.discovery.serviceSubnet").String()).To(Equal("10.213.0.0/16"))
			Expect(f.ValuesGet("global.discovery.clusterDomain").String()).To(Equal("test.local"))

			Expect(maxNodesAmount(f)).To(HaveValue(Equal(float64(1024))))
		})
	})

})
