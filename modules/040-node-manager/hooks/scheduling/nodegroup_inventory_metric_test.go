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
	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	"k8s.io/utils/ptr"

	"github.com/deckhouse/deckhouse/go_lib/dependency/requirements"
	"github.com/deckhouse/deckhouse/pkg/metrics-storage/operation"
	. "github.com/deckhouse/deckhouse/testing/hooks"
)

var _ = Describe("Modules :: node-manager :: hooks :: nodegroup_inventory_metric ::", func() {
	const (
		// The names do not follow any formula on purpose: the hook reads what is in the status.
		capiWithInventory = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: capi-listed
spec:
  nodeType: CloudEphemeral
status:
  engine: CAPI
  ready: 1
  machineDeployments:
  - name: whatever-worker-abcd1234
  - name: whatever-worker-efgh5678
    deleting: true
`
		capiWithInventoryMoreReady = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: capi-listed
spec:
  nodeType: CloudEphemeral
status:
  engine: CAPI
  ready: 2
  nodes: 2
  machineDeployments:
  - name: whatever-worker-abcd1234
  - name: whatever-worker-efgh5678
    deleting: true
`
		mcmWithEmptyInventory = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: mcm-empty
spec:
  nodeType: CloudEphemeral
status:
  engine: MCM
  machineDeployments: []
`
		capiWithoutInventory = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: capi-missing
spec:
  nodeType: CloudEphemeral
status:
  engine: CAPI
`
		mcmWithoutInventory = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: mcm-missing
spec:
  nodeType: CloudEphemeral
status:
  engine: MCM
`
		listsPublished = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: capi-missing
spec:
  nodeType: CloudEphemeral
status:
  engine: CAPI
  machineDeployments:
  - name: whatever-worker-ijkl9012
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: mcm-missing
spec:
  nodeType: CloudEphemeral
status:
  engine: MCM
  machineDeployments: []
`
		// Neither needs the list: a group without an engine has no MachineDeployments yet, and a
		// Static group with staticInstances runs on CAPI but is not cluster-autoscaler's.
		groupsWithoutInventory = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: no-engine
spec:
  nodeType: CloudEphemeral
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: engine-none
spec:
  nodeType: CloudEphemeral
status:
  engine: None
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: static-capi
spec:
  nodeType: Static
  staticInstances:
    count: 1
status:
  engine: CAPI
`
	)

	f := HookExecutionConfigInit(`{"nodeManager":{"internal":{}}}`, `{}`)
	f.RegisterCRD("deckhouse.io", "v1", "NodeGroup", false)

	expireOnly := operation.MetricOperation{
		Group:  inventoryMissingMetricGroup,
		Action: operation.ActionExpireMetrics,
	}
	missingMetric := func(nodeGroup string) operation.MetricOperation {
		return operation.MetricOperation{
			Name:   inventoryMissingMetricName,
			Group:  inventoryMissingMetricGroup,
			Action: operation.ActionGaugeSet,
			Value:  ptr.To(1.0),
			Labels: map[string]string{"node_group": nodeGroup},
		}
	}
	// An earlier version of the hook recorded this value for a release requirement that held the
	// update until every group had the list. The requirement is gone: every part of the mechanism
	// ships in one release, so the installed release could never check it. The hook must not come
	// back to writing the value.
	const droppedRequirementKey = "nodeManager:nodeGroupInventoryPublished"
	expectNoRequirementValue := func() {
		_, exists := requirements.GetValue(droppedRequirementKey)
		Expect(exists).To(BeFalse(), "the hook must not record a release requirement value")
	}

	BeforeEach(func() {
		requirements.RemoveValue(droppedRequirementKey)
	})

	Context("An empty cluster", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(``))
			f.RunGoHook()
		})

		It("Must export no metric", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.MetricsCollector.CollectedMetrics()).To(Equal([]operation.MetricOperation{expireOnly}))
		})

		It("Must not record a release requirement value", func() {
			Expect(f).To(ExecuteSuccessfully())
			expectNoRequirementValue()
		})
	})

	Context("Groups with a list, empty or not", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(capiWithInventory + mcmWithEmptyInventory))
			f.RunGoHook()
		})

		It("Must take [] for a published list", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.MetricsCollector.CollectedMetrics()).To(Equal([]operation.MetricOperation{expireOnly}))
		})

		Context("Only the status counters change", func() {
			BeforeEach(func() {
				f.BindingContexts.Set(f.KubeStateSet(capiWithInventoryMoreReady + mcmWithEmptyInventory))
			})

			It("Must not wake the hook", func() {
				Expect(f.BindingContexts.Array()).To(BeEmpty())
			})
		})
	})

	Context("Groups that do not need the list", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(groupsWithoutInventory))
			f.RunGoHook()
		})

		It("Must not count them as missing", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.MetricsCollector.CollectedMetrics()).To(Equal([]operation.MetricOperation{expireOnly}))
		})
	})

	Context("CAPI and MCM groups with an engine and no list, next to one with it", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(capiWithoutInventory + mcmWithoutInventory + capiWithInventory))
			f.RunGoHook()
		})

		It("Must export the metric for each group without the list", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.MetricsCollector.CollectedMetrics()).To(ConsistOf(
				expireOnly,
				missingMetric("capi-missing"),
				missingMetric("mcm-missing"),
			))
		})

		It("Must not record a release requirement value", func() {
			Expect(f).To(ExecuteSuccessfully())
			expectNoRequirementValue()
		})

		Context("node-controller publishes the lists", func() {
			BeforeEach(func() {
				f.BindingContexts.Set(f.KubeStateSet(listsPublished + capiWithInventory))
				f.RunGoHook()
			})

			It("Must expire the metrics", func() {
				Expect(f).To(ExecuteSuccessfully())
				Expect(f.MetricsCollector.CollectedMetrics()).To(Equal([]operation.MetricOperation{expireOnly}))
			})
		})
	})
})
