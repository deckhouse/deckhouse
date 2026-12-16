/*
Copyright 2022 Flant JSC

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

package hooks

import (
	"strings"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	"github.com/deckhouse/deckhouse/go_lib/dependency/requirements"
	. "github.com/deckhouse/deckhouse/testing/hooks"
)

var _ = Describe("Modules :: deckhouse :: hooks :: check_kernel_versions ::", func() {
	const (
		stateNode1 = `
---
apiVersion: v1
kind: Node
metadata:
  name: node-1
  labels:
    node.deckhouse.io/group: test
status:
  nodeInfo:
    kernelVersion: 5.8.0-90-generic
`
		stateNode2 = `
---
apiVersion: v1
kind: Node
metadata:
  name: node-2
  labels:
    node.deckhouse.io/group: test
status:
  nodeInfo:
    kernelVersion: 3.10.0-1127.el7.x86_64
`
		stateNode3 = `
---
apiVersion: v1
kind: Node
metadata:
  name: node-3
  labels:
    node.deckhouse.io/group: test
status:
  nodeInfo:
    kernelVersion: 5.15.0-10-generic
`
		stateNode4 = `
---
apiVersion: v1
kind: Node
metadata:
  name: node-4
  labels:
    node.deckhouse.io/group: test
status:
  nodeInfo:
    kernelVersion: 2.0.0-10-generic
`
	)

	f := HookExecutionConfigInit(`{"cniCilium": { "internal":{}}}`, `{}`)

	BeforeEach(func() {
		requirements.RemoveValue(minimalKernelVersionKey)
		requirements.RemoveValue(KernelVersionsRequirementKey)
	})
	AfterEach(func() {
		requirements.RemoveValue(minimalKernelVersionKey)
		requirements.RemoveValue(KernelVersionsRequirementKey)
	})

	expectKernelState := func(minimum string, complete bool) {
		state, found := requirements.GetValue(KernelVersionsRequirementKey)
		Expect(found).To(BeTrue())
		Expect(state).To(Equal(KernelVersionsState{Minimum: minimum, Complete: complete}))
	}

	It("Includes Linux nodes without a NodeGroup and ignores non-Linux nodes", func() {
		f.ValuesSetFromYaml("global.enabledModules", []byte("[cni-cilium]"))
		f.ValuesSet("cniCilium.internal.minimalRequiredKernelVersionConstraint", ">= 5.10")
		linux := `
---
apiVersion: v1
kind: Node
metadata:
  name: ungrouped
status:
  nodeInfo:
    operatingSystem: linux
    kernelVersion: 5.9.0
`
		windows := strings.Replace(stateNode2, "kernelVersion: 3.10.0-1127.el7.x86_64", "operatingSystem: windows", 1)
		f.BindingContexts.Set(f.KubeStateSet(stateNode3 + linux + windows))
		f.RunHook()
		Expect(f).To(ExecuteSuccessfully())
		expectKernelState("5.9.0", true)
		metrics := f.MetricsCollector.CollectedMetrics()
		Expect(metrics).To(HaveLen(2))
		Expect(metrics[1].Labels["node"]).To(Equal("ungrouped"))

		f.BindingContexts.Set(f.KubeStateSet(linux))
		f.RunHook()
		Expect(f).To(ExecuteSuccessfully())
		expectKernelState("5.9.0", true)

		f.BindingContexts.Set(f.KubeStateSet(windows))
		f.RunHook()
		Expect(f).To(ExecuteSuccessfully())
		expectKernelState("", false)
	})

	It("Treats a newly registered node as unknown until its OS or kernel is known", func() {
		const registering = `
---
apiVersion: v1
kind: Node
metadata:
  name: joining
`
		f.BindingContexts.Set(f.KubeStateSet(stateNode3 + registering))
		f.RunHook()
		Expect(f).To(ExecuteSuccessfully())
		expectKernelState("5.15.0-10-generic", false)

		f.BindingContexts.Set(f.KubeStateSet(stateNode3 + registering + "  labels:\n    kubernetes.io/os: windows\n"))
		f.RunHook()
		Expect(f).To(ExecuteSuccessfully())
		expectKernelState("5.15.0-10-generic", true)
	})

	It("Keeps reporting a known incompatible node when another node has no kernel version", func() {
		f.ValuesSetFromYaml("global.enabledModules", []byte("[cni-cilium]"))
		f.ValuesSet("cniCilium.internal.minimalRequiredKernelVersionConstraint", ">= 5.8")
		low := strings.Replace(stateNode1, "5.8.0-90-generic", "5.7.0", 1)
		missing := strings.Replace(stateNode3, "kernelVersion: 5.15.0-10-generic", "operatingSystem: linux", 1)
		for _, nodes := range []string{missing + low, low, low + missing} {
			f.BindingContexts.Set(f.KubeStateSet(nodes))
			f.RunHook()
			Expect(f).To(ExecuteSuccessfully())
			expectKernelState("5.7.0", nodes == low)
			metrics := f.MetricsCollector.CollectedMetrics()
			Expect(metrics).To(HaveLen(2))
			Expect(metrics[1].Labels["kernel_version"]).To(Equal("5.7.0"))
		}

		f.BindingContexts.Set(f.KubeStateSet(missing))
		f.RunHook()
		Expect(f).To(ExecuteSuccessfully())
		expectKernelState("", false)
		Expect(f.MetricsCollector.CollectedMetrics()).To(HaveLen(1))

		f.BindingContexts.Set(f.KubeStateSet(stateNode3))
		f.RunHook()
		Expect(f).To(ExecuteSuccessfully())
		expectKernelState("5.15.0-10-generic", true)
	})

	Context("Cluster is empty", func() {
		BeforeEach(func() {
			requirements.SaveValue(minimalKernelVersionKey, "6.0.0")
			requirements.SaveValue(KernelVersionsRequirementKey, KernelVersionsState{Minimum: "6.0.0", Complete: true})
			f.BindingContexts.Set(f.KubeStateSet(``))
			f.RunHook()
		})

		It("Invalidates the previous minimum", func() {
			Expect(f).To(ExecuteSuccessfully())
			expectKernelState("", false)
			_, found := requirements.GetValue(minimalKernelVersionKey)
			Expect(found).To(BeFalse())
		})
	})

	It("Updates the minimum and clears the metric when the last incompatible node reaches 5.10", func() {
		f.ValuesSetFromYaml("global.enabledModules", []byte("[cni-cilium]"))
		f.ValuesSet("cniCilium.internal.minimalRequiredKernelVersionConstraint", ">= 5.10")
		low := strings.Replace(stateNode1, "5.8.0-90-generic", "5.9.0", 1)
		high := strings.Replace(stateNode3, "5.15.0-10-generic", "6.1.0+", 1)
		f.BindingContexts.Set(f.KubeStateSet(low + high))
		f.RunHook()
		Expect(f).To(ExecuteSuccessfully())
		minimum, found := requirements.GetValue(minimalKernelVersionKey)
		Expect(found).To(BeTrue())
		Expect(minimum).To(Equal("5.9.0"))
		metrics := f.MetricsCollector.CollectedMetrics()
		Expect(metrics).To(HaveLen(2))
		Expect(metrics[1].Labels["node"]).To(Equal("node-1"))
		Expect(metrics[1].Labels["kernel_version"]).To(Equal("5.9.0"))

		upgraded := strings.Replace(low, "5.9.0", "5.10.0-90-generic", 1)
		f.BindingContexts.Set(f.KubeStateSet(upgraded + high))
		f.RunHook()
		Expect(f).To(ExecuteSuccessfully())
		minimum, found = requirements.GetValue(minimalKernelVersionKey)
		Expect(found).To(BeTrue())
		Expect(minimum).To(Equal("5.10.0-90-generic"))
		// Only the operation expiring the previous metric group remains.
		Expect(f.MetricsCollector.CollectedMetrics()).To(HaveLen(1))
	})

	It("Invalidates stale results on an unknown kernel and recovers after the node reports a version", func() {
		requirements.SaveValue(minimalKernelVersionKey, "6.0.0")
		requirements.SaveValue(KernelVersionsRequirementKey, KernelVersionsState{Minimum: "6.0.0", Complete: true})
		unknown := strings.Replace(stateNode1, "5.8.0-90-generic", "unknown", 1)
		f.BindingContexts.Set(f.KubeStateSet(stateNode3 + unknown))
		f.RunHook()
		Expect(f).To(ExecuteSuccessfully())
		_, found := requirements.GetValue(minimalKernelVersionKey)
		Expect(found).To(BeFalse())
		expectKernelState("5.15.0-10-generic", false)

		f.BindingContexts.Set(f.KubeStateSet(stateNode1 + stateNode3))
		f.RunHook()
		Expect(f).To(ExecuteSuccessfully())
		minimum, found := requirements.GetValue(minimalKernelVersionKey)
		Expect(found).To(BeTrue())
		Expect(minimum).To(Equal("5.8.0-90-generic"))
		expectKernelState("5.8.0-90-generic", true)
	})

	Context("Values cniCilium.internal.minimalRequiredKernelVersionConstraint is set when only cni-cilium enabled", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global.enabledModules", []byte("[cni-cilium]"))
			f.ValuesSet("cniCilium.internal.minimalRequiredKernelVersionConstraint", ">= 4.9.17")
			f.BindingContexts.Set(f.KubeStateSet(stateNode1 + stateNode2 + stateNode3))

			f.RunHook()
		})

		It("Hook must execute successfully", func() {
			Expect(f.ValuesGet("cniCilium.internal.minimalRequiredKernelVersionConstraint").String()).To(Equal(">= 4.9.17"))
		})
	})

	Context("Module cni-cilium with extraLoadBalancerAlgorithmsEnabled parameter is enabled", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global.enabledModules", []byte("[cni-cilium]"))
			f.ValuesSet("cniCilium.internal.minimalRequiredKernelVersionConstraint", ">= 4.9.17")
			f.ValuesSet("cniCilium.extraLoadBalancerAlgorithmsEnabled", true)
			f.BindingContexts.Set(f.KubeStateSet(stateNode1 + stateNode2 + stateNode3))

			f.RunHook()
		})

		It("Hook must execute successfully", func() {
			Expect(f.ValuesGet("cniCilium.internal.minimalRequiredKernelVersionConstraint").String()).To(Equal(">= 5.15.0"))
		})
	})

	Context("Values cniCilium.internal.minimalRequiredKernelVersionConstraint is set when cni-cilium,istio,openvpn enabled", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global.enabledModules", []byte("[cni-cilium, istio, openvpn]"))
			f.ValuesSet("cniCilium.internal.minimalRequiredKernelVersionConstraint", ">= 5.8")
			f.BindingContexts.Set(f.KubeStateSet(stateNode1 + stateNode2 + stateNode3))

			f.RunHook()
		})

		It("Hook must execute successfully", func() {
			Expect(f.ValuesGet("cniCilium.internal.minimalRequiredKernelVersionConstraint").String()).To(Equal(">= 5.8"))
		})
	})

	Context("Finding the minimum kernel version of cluster nodes", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(stateNode1 + stateNode2 + stateNode3 + stateNode4))
			f.RunHook()
		})

		It("Hook must execute successfully", func() {
			currentMinimalLinuxKernelVersion, _ := requirements.GetValue(minimalKernelVersionKey)
			Expect(currentMinimalLinuxKernelVersion).To(Equal("2.0.0-10-generic"))
		})
	})

	Context("Cilium, istio, openvpn modules enabled, nodes with proper kernels", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global.enabledModules", []byte("[cni-cilium, istio, openvpn]"))
			f.ValuesSet("cniCilium.internal.minimalRequiredKernelVersionConstraint", ">= 5.8")
			f.BindingContexts.Set(f.KubeStateSet(stateNode3))

			f.RunHook()
		})

		It("Hook must execute successfully", func() {
			Expect(f).To(ExecuteSuccessfully())
		})
	})

	Context("Cilium, istio, openvpn modules enabled, added node with improper kernel", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global.enabledModules", []byte("[cni-cilium, istio, openvpn]"))
			f.ValuesSet("cniCilium.internal.minimalRequiredKernelVersionConstraint", ">= 5.8")
			f.BindingContexts.Set(f.KubeStateSet(stateNode1 + stateNode2 + stateNode3))

			f.RunHook()
		})

		It("Hook must execute successfully, metric must be set", func() {
			Expect(f).To(ExecuteSuccessfully())
			m := f.MetricsCollector.CollectedMetrics()
			Expect(m).To(HaveLen(2))
			Expect(m[1].Labels).To(Equal(map[string]string{
				"affected_module": "cni-cilium",
				"constraint":      ">= 5.8",
				"node":            "node-2",
				"kernel_version":  "3.10.0-1127.el7.x86_64",
			}))
		})
	})
})
