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
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/ettle/strcase"
	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	. "github.com/deckhouse/deckhouse/testing/hooks"
)

var _ = Describe("Global hooks :: enable_cloud_provider ::", func() {
	knownProviders := []struct {
		provider string
		module   string
	}{
		{provider: "OpenStack", module: "cloudProviderOpenstack"},
		{provider: "AWS", module: "cloudProviderAws"},
		{provider: "GCP", module: "cloudProviderGcp"},
		{provider: "Yandex", module: "cloudProviderYandex"},
		{provider: "vSphere", module: "cloudProviderVsphere"},
		{provider: "Azure", module: "cloudProviderAzure"},
		{provider: "VCD", module: "cloudProviderVcd"},
		{provider: "Zvirt", module: "cloudProviderZvirt"},
		{provider: "Dynamix", module: "cloudProviderDynamix"},
		{provider: "Huaweicloud", module: "cloudProviderHuaweicloud"},
		{provider: "DVP", module: "cloudProviderDvp"},
	}

	secretManifest := func(content string) string {
		return `
apiVersion: v1
kind: Secret
metadata:
  name: d8-cluster-configuration
  namespace: kube-system
data:
  "cluster-configuration.yaml": ` + base64.StdEncoding.EncodeToString([]byte(content))
	}
	clusterConfigManifest := func(provider string) string {
		data := `---
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
cloud:
  provider: ` + provider + `
  prefix: kube
podSubnetCIDR: 10.111.0.0/16
podSubnetNodeCIDRPrefix: "24"
serviceSubnetCIDR: 10.222.0.0/16
kubernetesVersion: "Automatic"
`
		return secretManifest(data)
	}
	f := HookExecutionConfigInit(`{"global": {"discovery": {}}}`, `{}`)

	assertOnlyKnownProviderEnabled := func(moduleToEnable string) {
		for _, knownProvider := range knownProviders {
			enabledFlag := fmt.Sprintf("%sEnabled", knownProvider.module)
			if knownProvider.module == moduleToEnable {
				Expect(f.ValuesGet(enabledFlag).Bool()).To(BeTrue())
				continue
			}

			Expect(f.ValuesGet(enabledFlag).Exists()).To(BeFalse())
		}
	}

	Context("Cluster has no d8-cluster-configuration secret", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(``))
			f.RunHook()
		})

		It("Should not enable any cloud providers", func() {
			Expect(f).To(ExecuteSuccessfully())
			assertOnlyKnownProviderEnabled("")
		})
	})

	for _, knownProvider := range knownProviders {
		Context("Cluster has a d8-cluster-configuration secret with provider "+knownProvider.provider, func() {
			BeforeEach(func() {
				f.BindingContexts.Set(f.KubeStateSet(clusterConfigManifest(knownProvider.provider)))
				f.RunHook()
			})

			It("Should enable only one provider "+knownProvider.provider, func() {
				Expect(f).To(ExecuteSuccessfully())
				assertOnlyKnownProviderEnabled(knownProvider.module)
			})
		})

		Context("Cluster with "+knownProvider.module+" option in config", func() {
			BeforeEach(func() {
				f.BindingContexts.Set(f.KubeStateSet(``))
				f.ConfigValuesSetFromYaml(knownProvider.module, []byte("{}"))
				f.RunHook()
			})

			It("Should enable only one provider "+knownProvider.provider, func() {
				Expect(f).To(ExecuteSuccessfully())
				assertOnlyKnownProviderEnabled(knownProvider.module)
			})
		})
	}

	for _, providerConvention := range []struct {
		provider string
		module   string
	}{
		{provider: "Selectel", module: "cloudProviderSelectel"},
		{provider: "VKCloud", module: "cloudProviderVkcloud"},
		{provider: "my-cloud", module: "cloudProviderMyCloud"},
		{provider: "My-Cloud", module: "cloudProviderMyCloud"},
		{provider: "custom_provider"},
		{provider: "Acme-"},
		{provider: "Foo--Bar"},
		{provider: "-Acme"},
		{provider: "A"},
		{provider: "1Cloud"},
		{provider: `""`},
		{provider: `"!!!"`},
		{provider: `"my.cloud"`},
		{provider: `"--__"`},
	} {
		Context("Cluster has a d8-cluster-configuration secret with provider "+providerConvention.provider, func() {
			BeforeEach(func() {
				f.BindingContexts.Set(f.KubeStateSet(clusterConfigManifest(providerConvention.provider)))
				f.RunHook()
			})

			It("Should apply the module naming convention", func() {
				Expect(f).To(ExecuteSuccessfully())
				assertOnlyKnownProviderEnabled("")

				if providerConvention.module != "" {
					Expect(f.ValuesGet(providerConvention.module + "Enabled").Bool()).To(BeTrue())
					Expect(strcase.ToKebab(providerConvention.module)).To(Equal("cloud-provider-" + strings.ToLower(providerConvention.provider)))
				} else {
					for key := range f.ValuesGet("@this").Map() {
						Expect(strings.HasPrefix(key, "cloudProvider")).To(BeFalse(), "unexpected flag %s for invalid provider %s", key, providerConvention.provider)
					}
				}
			})
		})
	}

	Context("Cluster has a d8-cluster-configuration secret for static cluster", func() {
		const clusterConf = `
apiVersion: deckhouse.io/v1alpha1
kind: ClusterConfiguration
clusterType: Static
podSubnetCIDR: 10.244.0.0/16
podSubnetNodeCIDRPrefix: "24"
serviceSubnetCIDR: 192.168.0.0/16
kubernetesVersion: "Automatic"
clusterDomain: cluster.local
defaultCRI: Containerd

`
		BeforeEach(func() {
			f.ValuesSet("cloudProviderAwsEnabled", true)
			f.ValuesSet("cloudProviderSelectelEnabled", true)
			f.ValuesSet("cloudProviderCustomEnabled", true)
			f.ValuesSet("infraProviderBaremetalEnabled", true)
			f.BindingContexts.Set(f.KubeStateSet(secretManifest(clusterConf)))
			f.RunHook()
		})

		It("Should clear all cloud provider flags and preserve non-cloud provider flags", func() {
			Expect(f).To(ExecuteSuccessfully())
			assertOnlyKnownProviderEnabled("")
			Expect(f.ValuesGet("cloudProviderSelectelEnabled").Exists()).To(BeFalse())
			Expect(f.ValuesGet("cloudProviderCustomEnabled").Exists()).To(BeFalse())
			Expect(f.ValuesGet("infraProviderBaremetalEnabled").Bool()).To(BeTrue())
		})
	})

	Context("Cluster switches from an external provider to AWS", func() {
		BeforeEach(func() {
			f.ValuesSet("cloudProviderGcpEnabled", true)
			f.ValuesSet("cloudProviderSelectelEnabled", true)
			f.ValuesSet("infraProviderBaremetalEnabled", true)
			f.BindingContexts.Set(f.KubeStateSet(clusterConfigManifest("AWS")))
			f.RunHook()
		})

		It("Should disable stale external cloud provider and preserve non-cloud provider flags", func() {
			Expect(f).To(ExecuteSuccessfully())
			assertOnlyKnownProviderEnabled("cloudProviderAws")
			Expect(f.ValuesGet("cloudProviderSelectelEnabled").Exists()).To(BeFalse())
			Expect(f.ValuesGet("infraProviderBaremetalEnabled").Bool()).To(BeTrue())
		})
	})

	Context("Cluster switches from external provider A to external provider B", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(``))
			f.ConfigValuesSetFromYaml("cloudProviderAlpha", []byte("{}"))
			f.RunHook()
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("cloudProviderAlphaEnabled").Bool()).To(BeTrue())

			f.ConfigValuesDelete("cloudProviderAlpha")
			f.ConfigValuesSetFromYaml("cloudProviderBeta", []byte("{}"))
			f.RunHook()
		})

		It("Should disable external provider A and enable external provider B", func() {
			Expect(f).To(ExecuteSuccessfully())
			assertOnlyKnownProviderEnabled("")
			Expect(f.ValuesGet("cloudProviderAlphaEnabled").Exists()).To(BeFalse())
			Expect(f.ValuesGet("cloudProviderBetaEnabled").Bool()).To(BeTrue())
		})
	})

	Context("Cluster has an external provider in config", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(``))
			f.ConfigValuesSetFromYaml("cloudProviderCustom", []byte("{}"))
			f.RunHook()
		})

		It("Should enable the external provider", func() {
			Expect(f).To(ExecuteSuccessfully())
			assertOnlyKnownProviderEnabled("")
			Expect(f.ValuesGet("cloudProviderCustomEnabled").Bool()).To(BeTrue())
		})
	})

	Context("Cluster has multiple providers in config", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(``))
			f.ConfigValuesSetFromYaml("cloudProviderZvirt", []byte("{}"))
			f.ConfigValuesSetFromYaml("cloudProviderCustom", []byte("{}"))
			f.ConfigValuesSetFromYaml("cloudProviderAws", []byte("{}"))
			f.RunHook()
		})

		It("Should select the lexicographically first module", func() {
			Expect(f).To(ExecuteSuccessfully())
			assertOnlyKnownProviderEnabled("cloudProviderAws")
			Expect(f.ValuesGet("cloudProviderCustomEnabled").Exists()).To(BeFalse())
		})
	})

	Context("Cluster has provider enabled flags in config", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(``))
			f.ConfigValuesSetFromYaml("cloudProviderSelectel", []byte("{}"))
			f.ConfigValuesSetFromYaml("cloudProviderCustomEnabled", []byte("{}"))
			f.RunHook()
		})

		It("Should ignore enabled flags during provider discovery", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("cloudProviderSelectelEnabled").Bool()).To(BeTrue())
			Expect(f.ValuesGet("cloudProviderCustomEnabledEnabled").Exists()).To(BeFalse())
		})
	})

	for _, malformedCloud := range []string{
		"cloud: invalid",
		"cloud:\n  provider: [AWS]",
		"cloud:\n  provider:\n    name: AWS",
	} {
		Context("Cluster has malformed cloud configuration", func() {
			BeforeEach(func() {
				clusterConfig := "apiVersion: deckhouse.io/v1\nkind: ClusterConfiguration\n" + malformedCloud + "\n"
				f.BindingContexts.Set(f.KubeStateSet(secretManifest(clusterConfig)))
				f.RunHook()
			})

			It("Should not panic", func() {
				Expect(f).To(ExecuteSuccessfully())
				assertOnlyKnownProviderEnabled("")
			})
		})
	}
})
