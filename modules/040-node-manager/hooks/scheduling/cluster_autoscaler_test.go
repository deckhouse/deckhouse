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

package scheduling

import (
	kemtypes "github.com/flant/shell-operator/pkg/kube_events_manager/types"
	hookcontext "github.com/flant/shell-operator/test/hook/context"
	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	. "github.com/deckhouse/deckhouse/testing/hooks"
)

// autoscalerValues are the four keys the hook writes. A false flag, nil mcmNodes or an empty
// priorities mean that the key is absent: the hook removes a key rather than writing false or [].
type autoscalerValues struct {
	deployAutoscaler    bool
	deployAutoscalerMCM bool
	mcmNodes            []string
	priorities          string
}

func expectAutoscalerValues(f *HookExecutionConfig, want autoscalerValues) {
	deployAutoscaler := f.ValuesGet("nodeManager.internal.deployAutoscaler")
	if want.deployAutoscaler {
		Expect(deployAutoscaler.Bool()).To(BeTrue(), "deployAutoscaler")
	} else {
		Expect(deployAutoscaler.Exists()).To(BeFalse(), "deployAutoscaler")
	}

	deployAutoscalerMCM := f.ValuesGet("nodeManager.internal.deployAutoscalerMCM")
	if want.deployAutoscalerMCM {
		Expect(deployAutoscalerMCM.Bool()).To(BeTrue(), "deployAutoscalerMCM")
	} else {
		Expect(deployAutoscalerMCM.Exists()).To(BeFalse(), "deployAutoscalerMCM")
	}

	mcmNodes := f.ValuesGet("nodeManager.internal.autoscalerMCMNodes")
	if want.mcmNodes != nil {
		Expect(mcmNodes.AsStringSlice()).To(Equal(want.mcmNodes), "autoscalerMCMNodes")
	} else {
		Expect(mcmNodes.Exists()).To(BeFalse(), "autoscalerMCMNodes")
	}

	priorities := f.ValuesGet("nodeManager.internal.clusterAutoscalerPriorities")
	if want.priorities != "" {
		Expect(priorities.String()).To(MatchJSON(want.priorities), "clusterAutoscalerPriorities")
	} else {
		Expect(priorities.Exists()).To(BeFalse(), "clusterAutoscalerPriorities")
	}
}

var _ = Describe("Modules :: node-manager :: hooks :: cluster_autoscaler ::", func() {
	// No fixture carries a prefix, global, of the module or of the cloud, or nodeManager.internal.nodeGroups,
	// and the MachineDeployment names follow no formula: the hook reads the names node-controller put
	// into the status and nothing else.
	const (
		initValues = `{"nodeManager":{"internal":{}}}`

		capiScalable = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: capi-scalable
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    minPerZone: 1
    maxPerZone: 3
    priority: 50
status:
  engine: CAPI
  machineDeployments:
  - name: whatever-capi-abcd1234
  - name: whatever-capi-efgh5678
`
		// Listed out of order on purpose: the hook sorts the arguments itself.
		mcmScalable = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: mcm-scalable
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    minPerZone: 1
    maxPerZone: 3
    priority: 70
status:
  engine: MCM
  machineDeployments:
  - name: zz-mcm-pool-0001
  - name: aa-mcm-pool-0002
`
		capiFixed = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: capi-fixed
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    minPerZone: 2
    maxPerZone: 2
status:
  engine: CAPI
  machineDeployments:
  - name: whatever-capi-fixed-1111
`
		mcmFixed = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: mcm-fixed
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    minPerZone: 2
    maxPerZone: 2
status:
  engine: MCM
  machineDeployments:
  - name: whatever-mcm-fixed-2222
`
		capiWithoutList = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: capi-without-list
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    minPerZone: 0
    maxPerZone: 3
    priority: 90
status:
  engine: CAPI
`
		mcmWithoutList = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: mcm-without-list
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    minPerZone: 0
    maxPerZone: 3
    priority: 90
status:
  engine: MCM
`
		// node-controller lists no MachineDeployments without an engine; the lists are here only to
		// show that the engine alone keeps the groups out.
		withoutEngine = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: without-engine
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    minPerZone: 0
    maxPerZone: 3
    priority: 90
status:
  machineDeployments:
  - name: whatever-no-engine-1212
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: engine-none
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    minPerZone: 0
    maxPerZone: 3
    priority: 90
status:
  engine: None
  machineDeployments:
  - name: whatever-engine-none-3434
`
		// A Static group with staticInstances runs on CAPI. It never gets the list or cloudInstances;
		// both are here only to show that the node type alone keeps it out.
		staticCAPI = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: static-capi
spec:
  nodeType: Static
  staticInstances:
    count: 1
  cloudInstances:
    minPerZone: 0
    maxPerZone: 3
    priority: 90
status:
  engine: CAPI
  machineDeployments:
  - name: static-capi
`
		mcmWithDeleting = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: mcm-zone-removed
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    minPerZone: 1
    maxPerZone: 3
    priority: 70
status:
  engine: MCM
  machineDeployments:
  - name: whatever-mcm-live-3333
  - name: whatever-mcm-going-4444
    deleting: true
`
		mcmOnlyDeleting = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: mcm-being-deleted
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    minPerZone: 1
    maxPerZone: 3
    priority: 70
status:
  engine: MCM
  machineDeployments:
  - name: whatever-mcm-going-5555
    deleting: true
`
		emptyLists = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: capi-empty-list
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    minPerZone: 0
    maxPerZone: 3
    priority: 50
status:
  engine: CAPI
  machineDeployments: []
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: mcm-empty-list
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    minPerZone: 0
    maxPerZone: 3
    priority: 70
status:
  engine: MCM
  machineDeployments: []
`
		// The use-mcm annotation and the absent cloudProvider values would make an engine computed
		// in the hook differ; status.engine is all that counts.
		mixed = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: capi-mixed
  annotations:
    node.deckhouse.io/use-mcm: "true"
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    minPerZone: 0
    maxPerZone: 4
    priority: 50
status:
  engine: CAPI
  ready: 1
  nodes: 1
  desired: 1
  machineDeployments:
  - name: dev-capi-pool-7777
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: mcm-mixed
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    minPerZone: 0
    maxPerZone: 2
    priority: 50
status:
  engine: MCM
  ready: 0
  nodes: 0
  desired: 0
  machineDeployments:
  - name: dev-mcm-pool-8888
`
		// mixed after a scale-up: node-controller rewrote the counters and nothing else.
		mixedScaledUp = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: capi-mixed
  annotations:
    node.deckhouse.io/use-mcm: "true"
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    minPerZone: 0
    maxPerZone: 4
    priority: 50
status:
  engine: CAPI
  ready: 3
  nodes: 3
  desired: 3
  machineDeployments:
  - name: dev-capi-pool-7777
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: mcm-mixed
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    minPerZone: 0
    maxPerZone: 2
    priority: 50
status:
  engine: MCM
  ready: 2
  nodes: 2
  desired: 2
  machineDeployments:
  - name: dev-mcm-pool-8888
`
		priorityOne = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: capi-lowest
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    minPerZone: 0
    maxPerZone: 3
    priority: 1
status:
  engine: CAPI
  machineDeployments:
  - name: whatever-capi-lowest-9999
`
	)

	mixedValues := autoscalerValues{
		deployAutoscaler:    true,
		deployAutoscalerMCM: true,
		mcmNodes:            []string{"--nodes=0:2:d8-cloud-instance-manager.dev-mcm-pool-8888"},
		priorities: `{
			"1": [".*"],
			"50": ["^MachineDeployment/d8-cloud-instance-manager/dev-capi-pool-7777$", "^dev-mcm-pool-8888$"]
		}`,
	}

	f := HookExecutionConfigInit(initValues, `{}`)
	f.RegisterCRD("deckhouse.io", "v1", "NodeGroup", false)

	It("Has a single NodeGroup binding in the module queue and no beforeHelm", func() {
		config := f.GoHook.GetConfig()
		Expect(config.Queue).To(Equal("/modules/node-manager"))
		Expect(config.OnBeforeHelm).To(BeNil())
		Expect(config.Kubernetes).To(HaveLen(1))
		Expect(config.Kubernetes[0].Kind).To(Equal("NodeGroup"))
		Expect(config.Kubernetes[0].ApiVersion).To(Equal("deckhouse.io/v1"))
	})

	Context("An empty cluster", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(``))
			f.RunHook()
		})

		It("Writes none of the keys", func() {
			Expect(f).To(ExecuteSuccessfully())
			expectAutoscalerValues(f, autoscalerValues{})
		})
	})

	Context("A scalable CAPI group with two MachineDeployments", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(capiScalable))
			f.RunHook()
		})

		It("Deploys the CAPI autoscaler and matches both MachineDeployments exactly", func() {
			Expect(f).To(ExecuteSuccessfully())
			expectAutoscalerValues(f, autoscalerValues{
				deployAutoscaler: true,
				priorities: `{
					"1": [".*"],
					"50": [
						"^MachineDeployment/d8-cloud-instance-manager/whatever-capi-abcd1234$",
						"^MachineDeployment/d8-cloud-instance-manager/whatever-capi-efgh5678$"
					]
				}`,
			})
		})
	})

	Context("A scalable MCM group with two MachineDeployments", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(mcmScalable))
			f.RunHook()
		})

		It("Deploys the MCM autoscaler with sorted --nodes and matches both MachineDeployments exactly", func() {
			Expect(f).To(ExecuteSuccessfully())
			expectAutoscalerValues(f, autoscalerValues{
				deployAutoscalerMCM: true,
				mcmNodes: []string{
					"--nodes=1:3:d8-cloud-instance-manager.aa-mcm-pool-0002",
					"--nodes=1:3:d8-cloud-instance-manager.zz-mcm-pool-0001",
				},
				priorities: `{"1": [".*"], "70": ["^aa-mcm-pool-0002$", "^zz-mcm-pool-0001$"]}`,
			})
		})
	})

	Context("Only groups with minPerZone == maxPerZone, without a priority", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(capiFixed + mcmFixed))
			f.RunHook()
		})

		It("Deploys no autoscaler, but keeps the MCM MachineDeployment in --nodes", func() {
			Expect(f).To(ExecuteSuccessfully())
			expectAutoscalerValues(f, autoscalerValues{
				mcmNodes: []string{"--nodes=2:2:d8-cloud-instance-manager.whatever-mcm-fixed-2222"},
			})
		})
	})

	// The groups without the list are exported by nodegroup_inventory_metric as
	// d8_node_manager_nodegroup_inventory_missing; its tests cover the metric.
	Context("A scalable CAPI group without status.machineDeployments, next to an MCM group with it", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(capiWithoutList + mcmScalable))
			f.RunHook()
		})

		It("Still deploys the CAPI autoscaler, but gives the group no priority patterns", func() {
			Expect(f).To(ExecuteSuccessfully())
			expectAutoscalerValues(f, autoscalerValues{
				deployAutoscaler:    true,
				deployAutoscalerMCM: true,
				mcmNodes: []string{
					"--nodes=1:3:d8-cloud-instance-manager.aa-mcm-pool-0002",
					"--nodes=1:3:d8-cloud-instance-manager.zz-mcm-pool-0001",
				},
				priorities: `{"1": [".*"], "70": ["^aa-mcm-pool-0002$", "^zz-mcm-pool-0001$"]}`,
			})
		})
	})

	Context("A scalable MCM group without status.machineDeployments", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(mcmWithoutList))
			f.RunHook()
		})

		It("Leaves the group out of every output", func() {
			Expect(f).To(ExecuteSuccessfully())
			expectAutoscalerValues(f, autoscalerValues{})
		})
	})

	Context("Groups without status.engine or with engine None", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(withoutEngine))
			f.RunHook()
		})

		It("Leaves them out of every output", func() {
			Expect(f).To(ExecuteSuccessfully())
			expectAutoscalerValues(f, autoscalerValues{})
		})
	})

	Context("A group that is not CloudEphemeral", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(staticCAPI))
			f.RunHook()
		})

		It("Leaves it out of every output", func() {
			Expect(f).To(ExecuteSuccessfully())
			expectAutoscalerValues(f, autoscalerValues{})
		})
	})

	Context("An MCM group with a MachineDeployment being deleted", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(mcmWithDeleting))
			f.RunHook()
		})

		It("Keeps the MachineDeployment in --nodes as 0:0 and gives it no priority pattern", func() {
			Expect(f).To(ExecuteSuccessfully())
			expectAutoscalerValues(f, autoscalerValues{
				deployAutoscalerMCM: true,
				mcmNodes: []string{
					"--nodes=0:0:d8-cloud-instance-manager.whatever-mcm-going-4444",
					"--nodes=1:3:d8-cloud-instance-manager.whatever-mcm-live-3333",
				},
				priorities: `{"1": [".*"], "70": ["^whatever-mcm-live-3333$"]}`,
			})
		})
	})

	Context("A scalable MCM group whose only MachineDeployment is being deleted", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(mcmOnlyDeleting))
			f.RunHook()
		})

		It("Keeps the MachineDeployment in --nodes, but deploys no autoscaler for it", func() {
			Expect(f).To(ExecuteSuccessfully())
			expectAutoscalerValues(f, autoscalerValues{
				mcmNodes: []string{"--nodes=0:0:d8-cloud-instance-manager.whatever-mcm-going-5555"},
			})
		})
	})

	Context("Scalable groups with a priority and an empty list", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(emptyLists))
			f.RunHook()
		})

		It("Deploys the CAPI autoscaler only and writes no priorities, not even the catch-all", func() {
			Expect(f).To(ExecuteSuccessfully())
			expectAutoscalerValues(f, autoscalerValues{deployAutoscaler: true})
		})
	})

	Context("A group with priority 1", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(priorityOne + mcmScalable))
			f.RunHook()
		})

		It("Shares the key with the catch-all pattern, which comes last", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.clusterAutoscalerPriorities.1").AsStringSlice()).To(Equal([]string{
				"^MachineDeployment/d8-cloud-instance-manager/whatever-capi-lowest-9999$",
				".*",
			}))
		})
	})

	// Go hooks put their bindings into the group "main", so the rendered context is of type Group
	// on Synchronization and on an event alike; the kind of the event is in the generated context.
	Context("A CAPI and an MCM group, as an event", func() {
		var contexts hookcontext.GeneratedBindingContexts

		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(``))
			f.RunHook()
			contexts = f.KubeStateSet(mixed)
			f.BindingContexts.Set(contexts)
			f.RunHook()
		})

		It("Deploys both autoscalers and builds each output by the engine in the status", func() {
			Expect(contexts.BindingContexts).To(HaveLen(1))
			Expect(contexts.BindingContexts[0].Type).To(Equal(kemtypes.TypeEvent))
			Expect(f).To(ExecuteSuccessfully())
			expectAutoscalerValues(f, mixedValues)
		})

		Context("Only the status counters change", func() {
			BeforeEach(func() {
				f.BindingContexts.Set(f.KubeStateSet(mixedScaledUp))
			})

			It("Does not wake the hook", func() {
				Expect(f.BindingContexts.Array()).To(BeEmpty())
			})
		})

		Context("Every group is deleted", func() {
			BeforeEach(func() {
				f.BindingContexts.Set(f.KubeStateSet(``))
				f.RunHook()
			})

			It("Removes every key it wrote", func() {
				Expect(f).To(ExecuteSuccessfully())
				expectAutoscalerValues(f, autoscalerValues{})
			})
		})
	})

	// After a restart of deckhouse the values hold nothing the hooks wrote, and the hook first runs
	// on Synchronization of its binding, before helm.
	Context("A CAPI and an MCM group, on the first run after a restart", func() {
		fr := HookExecutionConfigInit(initValues, `{}`)
		fr.RegisterCRD("deckhouse.io", "v1", "NodeGroup", false)

		var contexts hookcontext.GeneratedBindingContexts

		BeforeEach(func() {
			contexts = fr.KubeStateSet(mixed)
			fr.BindingContexts.Set(contexts)
			fr.RunHook()
		})

		It("Writes on Synchronization the same values as on an event", func() {
			Expect(contexts.BindingContexts).To(HaveLen(1))
			Expect(contexts.BindingContexts[0].IsSynchronization()).To(BeTrue())
			Expect(fr).To(ExecuteSuccessfully())
			expectAutoscalerValues(fr, mixedValues)
		})
	})
})
