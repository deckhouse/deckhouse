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
	"regexp"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	"sigs.k8s.io/yaml"

	. "github.com/deckhouse/deckhouse/testing/helm"
)

// The priority expander of cluster-autoscaler reads the "priorities" key of this ConfigMap as a map
// of priorities to regexps and matches them against node group IDs. hooks/scheduling/cluster_autoscaler.go
// writes one exact regexp per MachineDeployment; the template must pass them through unchanged.
var _ = Describe("Module :: node-manager :: helm template :: cluster-autoscaler priority expander", func() {
	const (
		expanderConfigMap = "cluster-autoscaler-priority-expander"

		// What the hook writes for a CAPI group with priority 50 and an MCM group with priority 90.
		priorities = `
"1":
- .*
"50":
- ^MachineDeployment/d8-cloud-instance-manager/whatever-capi-abcd1234$
- ^MachineDeployment/d8-cloud-instance-manager/whatever-capi-efgh5678$
"90":
- ^whatever-mcm-ijkl9012$
`
	)

	f := SetupHelmConfig(``)

	BeforeEach(func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerValues)
		setBashibleAPIServerTLSValues(f)
	})

	renderedPriorities := func() map[int][]string {
		cm := f.KubernetesResource("ConfigMap", "d8-cloud-instance-manager", expanderConfigMap)
		Expect(cm.Exists()).To(BeTrue())

		var parsed map[int][]string
		Expect(yaml.UnmarshalStrict([]byte(cm.Field("data.priorities").String()), &parsed)).To(Succeed())
		return parsed
	}

	Context("Both autoscalers with the priorities of their groups", func() {
		BeforeEach(func() {
			f.ValuesSet("nodeManager.internal.deployAutoscaler", true)
			setMCMAutoscalerValues(f, "whatever-mcm-ijkl9012")
			f.ValuesSetFromYaml("nodeManager.internal.clusterAutoscalerPriorities", priorities)
			f.HelmRender()
		})

		It("renders the regexps from values as they are", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			Expect(renderedPriorities()).To(Equal(map[int][]string{
				1: {".*"},
				50: {
					"^MachineDeployment/d8-cloud-instance-manager/whatever-capi-abcd1234$",
					"^MachineDeployment/d8-cloud-instance-manager/whatever-capi-efgh5678$",
				},
				90: {"^whatever-mcm-ijkl9012$"},
			}))
		})

		It("matches each node group ID with exactly one regexp of its priority", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			rendered := renderedPriorities()
			for id, priority := range map[string]int{
				// The clusterapi provider names its node groups <kind>/<namespace>/<name>.
				"MachineDeployment/d8-cloud-instance-manager/whatever-capi-abcd1234": 50,
				"MachineDeployment/d8-cloud-instance-manager/whatever-capi-efgh5678": 50,
				// The mcm provider uses the bare MachineDeployment name.
				"whatever-mcm-ijkl9012": 90,
				// A group nobody gave a priority to falls into the catch-all.
				"MachineDeployment/d8-cloud-instance-manager/other-capi-mnop3456": 1,
			} {
				matched := []int{}
				for p, patterns := range rendered {
					for _, pattern := range patterns {
						if pattern != ".*" && regexp.MustCompile(pattern).MatchString(id) {
							matched = append(matched, p)
						}
					}
				}
				if priority == 1 {
					Expect(matched).To(BeEmpty(), id)
				} else {
					Expect(matched).To(Equal([]int{priority}), id)
				}
			}
		})
	})

	Context("An autoscaler without priorities", func() {
		BeforeEach(func() {
			f.ValuesSet("nodeManager.internal.deployAutoscaler", true)
			f.HelmRender()
		})

		It("renders an empty configuration", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(renderedPriorities()).To(BeEmpty())
		})
	})

	Context("Priorities without an autoscaler", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("nodeManager.internal.clusterAutoscalerPriorities", priorities)
			f.HelmRender()
		})

		It("renders no ConfigMap", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(f.KubernetesResource("ConfigMap", "d8-cloud-instance-manager", expanderConfigMap).Exists()).To(BeFalse())
		})
	})
})
