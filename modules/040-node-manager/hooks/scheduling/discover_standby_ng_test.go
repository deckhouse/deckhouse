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

package scheduling

import (
	"context"
	"encoding/base64"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/utils/ptr"

	"github.com/deckhouse/deckhouse/pkg/metrics-storage/operation"
	. "github.com/deckhouse/deckhouse/testing/hooks"
)

var _ = Describe("Modules :: node-manager :: hooks :: discover_standby_ng ::", func() {
	const (
		nodeGroupWithoutStandby = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: normal
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    minPerZone: 1
    maxPerZone: 5
status: {}
`
		nodeGroupWithZeroStandbyAsString = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: normal
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    standby: "0"
    minPerZone: 1
    maxPerZone: 5
status: {}
`
		nodeGroupWithZeroStandbyAsInt = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: normal
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    standby: 0
    minPerZone: 1
    maxPerZone: 5
status: {}
`
		nodeGroupWithZeroStandbyAsPercent = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: normal
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    standby: "0%"
    minPerZone: 1
    maxPerZone: 5
status:
  standby: 1
`
		nodeGroupStandbyNegative = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: broken
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    standby: -1
    minPerZone: 1
    maxPerZone: 5
status:
  standby: 1
`
		nodeGroupStandbyAbsolute = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: standby-absolute
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    maxPerZone: 10
    minPerZone: 1
    zones:
      - zone1
      - zone2
    standby: 5
  nodeTemplate:
    taints:
    - effect: NoExecute
      key: ship-class
      value: frigate
status: {}
`
		nodeGroupStandbyAbsoluteOverprovisioningRate = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: standby-absolute
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    maxPerZone: 10
    minPerZone: 1
    zones:
      - zone1
      - zone2
    standby: 5
    standbyHolder:
      overprovisioningRate: 80
  nodeTemplate:
    taints:
    - effect: NoExecute
      key: ship-class
      value: frigate
status: {}
`

		nodeGroupStandbyAbsoluteTooBigStandby = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: standby-absolute
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    maxPerZone: 10
    minPerZone: 1
    zones:
      - zone1
      - zone2
    standby: 30
  nodeTemplate:
    taints:
    - effect: NoExecute
      key: ship-class
      value: frigate
status: {}
`
		nodeGroupStandbyAbsoluteActualStatus = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: standby-absolute
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    maxPerZone: 10
    minPerZone: 1
    zones:
      - zone1
      - zone2
    standby: 5
  nodeTemplate:
    taints:
    - effect: NoExecute
      key: ship-class
      value: frigate
status:
  standby: 1
`
		nodeGroupStandbyPercent = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: standby-percent
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    maxPerZone: 20
    minPerZone: 1
    zones:
      - zone1
      - zone2
      - zone3
    standby: 20%
  nodeTemplate:
    taints:
    - effect: NoExecute
      key: ship-class
      value: frigate
status: {}
`
		nodeGroupStandbyMinEqMax = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: standby-absolute-min-eq-max
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    maxPerZone: 5
    minPerZone: 5
    zones:
      - zone1
      - zone2
    standby: 5
  nodeTemplate:
    taints:
    - effect: NoExecute
      key: ship-class
      value: frigate
status: {}
`
		nodeStandby4Cpu = `
---
apiVersion: v1
kind: Node
metadata:
  name: standby-holder-0
  labels:
    node.deckhouse.io/group: %s
status:
  allocatable:
    cpu: 4
    memory: 2063326004
  conditions:
  - status: "True"
    type: Ready
`
		nodeStandby6Cpu = `
---
apiVersion: v1
kind: Node
metadata:
  name: standby-holder-1
  labels:
    node.deckhouse.io/group: %s
status:
  allocatable:
    cpu: 6
    memory: 4126652008
  conditions:
  - status: "True"
    type: Ready
`

		nodeNotReady2Cpu = `
---
apiVersion: v1
kind: Node
metadata:
  name: standby-not-ready
  labels:
    node.deckhouse.io/group: %s
status:
  allocatable:
    cpu: 2
    memory: 1031663002
  conditions:
  - status: "False"
    type: Ready
`
		nodeWithoutAllocatable = `
---
apiVersion: v1
kind: Node
metadata:
  name: standby-without-allocatable
  labels:
    node.deckhouse.io/group: %s
status:
  conditions:
  - status: "True"
    type: Ready
`

		// The newest Node, of a smaller instance class, sorts first by name: the hook used to take
		// requests from the Node last in the snapshot.
		nodesWithTimestamp = `
---
apiVersion: v1
kind: Node
metadata:
  creationTimestamp: "2022-02-02T06:02:26Z"
  name: standby-node-1
  labels:
    node.deckhouse.io/group: %[1]s
status:
  allocatable:
    cpu: 2
    memory: 4126652008
  conditions:
  - status: "True"
    type: Ready
---
apiVersion: v1
kind: Node
metadata:
  creationTimestamp: "2021-01-01T06:02:26Z"
  name: standby-node-2
  labels:
    node.deckhouse.io/group: %[1]s
status:
  allocatable:
    cpu: 4
    memory: 8264994695
  conditions:
  - status: "True"
    type: Ready
`

		podStandby0 = `
---
apiVersion: v1
kind: Pod
metadata:
  name: standby-ab7s2-d0s1a2-0
  namespace: d8-cloud-instance-manager
  labels:
    app: standby-holder
    ng: %s
status:
  allocatable:
    cpu: 6
    memory: 4126652008
  conditions:
  - status: "True"
    type: Ready
`
		podStandby1 = `
---
apiVersion: v1
kind: Pod
metadata:
  name: standby-ab7s2-d0s1a2-1
  namespace: d8-cloud-instance-manager
  labels:
    app: standby-holder
    ng: %s
status:
  allocatable:
    cpu: 6
    memory: 4126652008
  conditions:
  - status: "True"
    type: Ready
`

		nodeGroupStandbyMax10 = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: standby-max-10
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    maxPerZone: 10
    minPerZone: 1
    zones:
      - zone1
    standby: 5
status: {}
`
		// The arguments are the name, the creationTimestamp and the status of the Ready condition.
		nodeStandbyMax10Template = `
---
apiVersion: v1
kind: Node
metadata:
  name: %s
  creationTimestamp: "%s"
  labels:
    node.deckhouse.io/group: standby-max-10
status:
  allocatable:
    cpu: 4
    memory: 8Gi
  conditions:
  - status: "%s"
    type: Ready
`
		podStandbyMax10Template = `
---
apiVersion: v1
kind: Pod
metadata:
  name: standby-holder-standby-max-10-%d
  namespace: d8-cloud-instance-manager
  labels:
    app: standby-holder
    ng: standby-max-10
status:
  conditions:
  - status: "True"
    type: Ready
`

		nodeGroupWithoutZones = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: worker
spec:
  cloudInstances:
    classReference:
      kind: YandexInstanceClass
      name: worker
    maxPerZone: 8
    minPerZone: 2
    standby: "3"
  nodeType: CloudEphemeral
`

		nodeWorkerTemplate = `
---
apiVersion: v1
kind: Node
metadata:
  name: worker-%d
  labels:
    node.deckhouse.io/group: worker
status:
  allocatable:
    cpu: 4
    memory: 2063326004
  conditions:
  - status: "True"
    type: Ready
`
	)

	f := HookExecutionConfigInit(`
{
	"global": {
		"discovery": {
			"kubernetesVersion": "1.16.15",
			"kubernetesVersions": [
				"1.16.15"
			],
			"clusterUUID": "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
		},
	},
	"nodeManager": {
		"internal": {}
	}
}`, `{}`)
	f.RegisterCRD("deckhouse.io", "v1", "NodeGroup", false)
	f.RegisterCRD("deckhouse.io", "v1alpha1", "InfraProvider", false)

	Context("InfraProvider zones", func() {
		const provider = `
apiVersion: deckhouse.io/v1alpha1
kind: InfraProvider
metadata:
  name: yandex
  generation: 1
spec:
  machines:
    instanceClass:
      apiVersion: deckhouse.io/v1
      kind: YandexInstanceClass
    parametersRef:
      name: d8-cloud-provider-yandex-parameters
      namespace: d8-cloud-provider-yandex
status:
  conditions:
  - type: Accepted
    status: "True"
    observedGeneration: 1
`

		const providerParametersSecret = `
apiVersion: v1
kind: Secret
metadata:
  name: d8-cloud-provider-yandex-parameters
  namespace: d8-cloud-provider-yandex
  labels:
    infra-provider.deckhouse.io/parameters: "true"
`

		const providerParameters = providerParametersSecret + `data:
  zones.yaml: LSBydS1jZW50cmFsMS1hCi0gcnUtY2VudHJhbDEtYg==
---
apiVersion: v1
kind: Secret
metadata:
  name: d8-cloud-provider-aardvark-parameters
  namespace: d8-cloud-provider-other
  labels:
    infra-provider.deckhouse.io/parameters: "true"
data:
  zones.yaml: Ww==
`

		const group = `
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: provider-zones
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    standby: 100%
    minPerZone: 0
    maxPerZone: 1
`

		It("uses only the active incumbent parametersRef zones", func() {
			f.BindingContexts.Set(f.KubeStateSet(provider + "\n---\n" + providerParameters + "\n---\n" + group))
			f.RunHook()

			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.standbyNodeGroups.0.standby").Int()).To(Equal(int64(2)))
		})

		It("ignores a referenced Secret without the parameters label", func() {
			unlabeled := strings.Replace(providerParameters, `infra-provider.deckhouse.io/parameters: "true"`, `infra-provider.deckhouse.io/parameters: "false"`, 1)
			f.ValuesSet("nodeManager.internal.cloudProvider.zones", []string{"a", "b", "c"})
			f.BindingContexts.Set(f.KubeStateSet(provider + "\n---\n" + unlabeled + "\n---\n" + group))
			f.RunHook()

			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.standbyNodeGroups.0.standby").Int()).To(Equal(int64(3)))
		})

		runWithZones := func(providerYAML, zonesYAML, nodeGroups string) {
			parameters := strings.Replace(providerParameters, "LSBydS1jZW50cmFsMS1hCi0gcnUtY2VudHJhbDEtYg==", base64.StdEncoding.EncodeToString([]byte(zonesYAML)), 1)
			f.BindingContexts.Set(f.KubeStateSet(providerYAML + "\n---\n" + parameters + "\n---\n" + nodeGroups))
			f.RunHook()
		}

		standbyCounts := func() map[string]int64 {
			groups := f.ValuesGet("nodeManager.internal.standbyNodeGroups").Array()
			counts := make(map[string]int64, len(groups))
			for _, group := range groups {
				name := group.Get("name").String()
				Expect(counts).NotTo(HaveKey(name))
				counts[name] = group.Get("standby").Int()
			}
			return counts
		}

		It("CA zones: counts a duplicate provider zone only once", func() {
			runWithZones(provider, "- zone-a\n- zone-a\n", group)
			Expect(f).To(ExecuteSuccessfully())
			Expect(standbyCounts()).To(Equal(map[string]int64{"provider-zones": 1}))
		})

		It("CA zones: reads the mapping format", func() {
			runWithZones(provider, "zones:\n  - zone-a\n  - zone-b\n", group)
			Expect(f).To(ExecuteSuccessfully())
			Expect(standbyCounts()).To(Equal(map[string]int64{"provider-zones": 2}))
		})

		const batchGroup = `
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: batch
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    zones: [zone-a]
    standby: %d
    minPerZone: 0
    maxPerZone: 3
`
		worker := strings.Replace(group, "name: provider-zones", "name: worker", 1)
		nodeGroups := func(batch int) string {
			return fmt.Sprintf(batchGroup, batch) + "\n---\n" + worker
		}

		const (
			providerZonesInvalidMetric = "d8_node_manager_standby_provider_zones_invalid"
			standbySpecInvalidMetric   = "d8_node_manager_standby_invalid"
		)
		workerGaugeNames := func() []string {
			var names []string
			for _, op := range f.MetricsCollector.CollectedMetrics() {
				if op.Action == operation.ActionGaugeSet && op.Labels["node_group"] == "worker" {
					names = append(names, op.Name)
				}
			}
			return names
		}
		expectWorkerProviderZonesInvalid := func() {
			ExpectWithOffset(1, f.MetricsCollector.CollectedMetrics()).To(ContainElement(operation.MetricOperation{
				Name:   providerZonesInvalidMetric,
				Group:  providerZonesInvalidMetric,
				Action: operation.ActionGaugeSet,
				Value:  ptr.To(1.0),
				Labels: map[string]string{"node_group": "worker"},
			}))
			ExpectWithOffset(1, workerGaugeNames()).NotTo(ContainElement(standbySpecInvalidMetric))
		}

		It("CA zones: isolates a malformed provider zone list, retains standby, and recovers", func() {
			workerRow := func() string {
				for _, row := range f.ValuesGet("nodeManager.internal.standbyNodeGroups").Array() {
					if row.Get("name").String() == "worker" {
						return row.Raw
					}
				}
				return ""
			}

			const cloudProviderPath = "nodeManager.internal.cloudProvider"
			f.ValuesSet(cloudProviderPath+".zones", []string{"legacy-zone"})
			runWithZones(provider, "[zone-a, zone-b]", nodeGroups(1))
			Expect(f).To(ExecuteSuccessfully())
			Expect(standbyCounts()).To(Equal(map[string]int64{"batch": 1, "worker": 2}))
			lastGoodWorker := workerRow()

			runWithZones(provider, "[", nodeGroups(2))
			Expect(f).To(ExecuteSuccessfully())
			Expect(standbyCounts()).To(Equal(map[string]int64{"batch": 2, "worker": 2}))
			Expect(workerRow()).To(MatchJSON(lastGoodWorker))
			expectWorkerProviderZonesInvalid()

			// Discovery may remove all provider values when it sees the rejected condition.
			f.ValuesDelete(cloudProviderPath)
			rejected := strings.Replace(provider, `status: "True"`, `status: "False"`, 1)
			runWithZones(rejected, "[", nodeGroups(3))
			Expect(f).To(ExecuteSuccessfully())
			Expect(standbyCounts()).To(Equal(map[string]int64{"batch": 3, "worker": 2}))
			Expect(workerRow()).To(MatchJSON(lastGoodWorker))

			const repairedZones = "[zone-a, zone-b, zone-c]"
			Expect(f.ValuesGet(cloudProviderPath).Exists()).To(BeFalse())
			runWithZones(rejected, repairedZones, nodeGroups(3))
			Expect(f).To(ExecuteSuccessfully())
			Expect(standbyCounts()).To(Equal(map[string]int64{"batch": 3, "worker": 2}))
			Expect(workerRow()).To(MatchJSON(lastGoodWorker))

			runWithZones(provider, repairedZones, nodeGroups(3))
			Expect(f).To(ExecuteSuccessfully())
			Expect(standbyCounts()).To(Equal(map[string]int64{"batch": 3, "worker": 3}))
			Expect(f.MetricsCollector.CollectedMetrics()).To(ContainElement(operation.MetricOperation{
				Group:  providerZonesInvalidMetric,
				Action: operation.ActionExpireMetrics,
			}))
			Expect(workerGaugeNames()).NotTo(ContainElement(providerZonesInvalidMetric))
		})

		It("CA zones: signals missing zones.yaml key in provider parameters Secret", func() {
			Expect(f.ValuesGet("nodeManager.internal.cloudProvider.zones").Exists()).To(BeFalse())
			f.BindingContexts.Set(f.KubeStateSet(provider + "\n---\n" + providerParametersSecret + "\n---\n" + nodeGroups(1)))
			f.RunHook()

			Expect(f).To(ExecuteSuccessfully())
			Expect(standbyCounts()).To(Equal(map[string]int64{"batch": 1}))
			expectWorkerProviderZonesInvalid()
		})

		It("CA zones: uses legacy zones after ModuleDowngraded despite a malformed provider Secret", func() {
			downgraded := strings.Replace(provider, `status: "True"`, "status: \"False\"\n    reason: ModuleDowngraded", 1)
			f.ValuesSet("nodeManager.internal.cloudProvider.zones", []string{"zone-a", "zone-b", "zone-c"})

			runWithZones(downgraded, "[", group)

			Expect(f).To(ExecuteSuccessfully())
			Expect(standbyCounts()).To(Equal(map[string]int64{"provider-zones": 3}))
		})

		It("keeps legacy zones while the incumbent is Pending", func() {
			pending := provider[:strings.Index(provider, "status:")]

			f.ValuesSet("nodeManager.internal.cloudProvider.zones", []string{"a", "b", "c"})
			f.BindingContexts.Set(f.KubeStateSet(pending + "\n---\n" + providerParameters + "\n---\n" + group))
			f.RunHook()

			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.standbyNodeGroups.0.standby").Int()).To(Equal(int64(3)))
		})
	})

	// Example D of the standby cap: a group of max 10 with 8 Ready Nodes and 3 Ready holders asks for
	// 5 holders, and cluster-autoscaler has started 2 Nodes for the pending ones; they are NotReady
	// and were created notReadyAge ago.
	exampleD := func(notReadyAge time.Duration) string {
		created := time.Now().Add(-notReadyAge).UTC().Format(time.RFC3339)
		state := nodeGroupStandbyMax10
		for i := range 8 {
			state += fmt.Sprintf(nodeStandbyMax10Template, fmt.Sprintf("standby-max-10-ready-%d", i), "2026-01-01T00:00:00Z", "True")
		}
		for i := range 2 {
			state += fmt.Sprintf(nodeStandbyMax10Template, fmt.Sprintf("standby-max-10-starting-%d", i), created, "False")
		}
		for i := range 3 {
			state += fmt.Sprintf(podStandbyMax10Template, i)
		}
		return state
	}

	Context("Empty cluster", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(``))
			f.RunHook()
		})

		It("Hook must not fail; no standby NGs should be discovered", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.standbyNodeGroups").Array()).To(BeEmpty())
		})
	})

	Context("NodeGroup is deleted after the snapshot is taken", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(`
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: deleted
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    minPerZone: 1
    maxPerZone: 5
status:
  standby: 3
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: remaining
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    minPerZone: 1
    maxPerZone: 5
status:
  standby: 3
`))
			nodeGroups := schema.GroupVersionResource{Group: "deckhouse.io", Version: "v1", Resource: "nodegroups"}
			err := f.KubeClient().Dynamic().Resource(nodeGroups).Delete(context.Background(), "deleted", metav1.DeleteOptions{})
			Expect(err).ToNot(HaveOccurred())
			f.RunHook()
		})

		It("Hook must not fail and must reset the standby status of the remaining NodeGroup", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.KubernetesGlobalResource("NodeGroup", "deleted").Exists()).To(BeFalse())
			Expect(f.KubernetesGlobalResource("NodeGroup", "remaining").Field("status.standby").Exists()).To(BeFalse())
		})
	})

	Context("Cluster with NG without standby", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(nodeGroupWithoutStandby))
			f.RunHook()
		})

		It("Hook must not fail; no standby NGs should be discovered", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.standbyNodeGroups").Array()).To(BeEmpty())
		})
	})

	Context("Cluster with NG with standby as int but min == max", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(nodeGroupStandbyMinEqMax))
			f.RunHook()
		})

		It("Hook must not fail; no standby NGs should be discovered", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.standbyNodeGroups").Array()).To(BeEmpty())
		})
	})

	Context("Cluster with NG with zero standby as string", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(nodeGroupWithZeroStandbyAsString))
			f.RunHook()
		})

		It("Hook must not fail; no standby NGs should be discovered", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.standbyNodeGroups").Array()).To(BeEmpty())
		})
	})

	Context("Cluster with NG with zero standby as int", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(nodeGroupWithZeroStandbyAsInt))
			f.RunHook()
		})

		It("Hook must not fail; no standby NGs should be discovered", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.standbyNodeGroups").Array()).To(BeEmpty())
		})
	})

	Context("Cluster with NG with zero standby as percent", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(nodeGroupWithZeroStandbyAsPercent))
			f.RunHook()
		})

		It("Hook must not fail; no standby NGs should be discovered; status standby should be reset", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.standbyNodeGroups").Array()).To(BeEmpty())
			Expect(f.KubernetesGlobalResource("NodeGroup", "normal").Field("status.standby").Exists()).To(BeFalse())
		})
	})

	Context("Cluster with a NodeGroup whose standby is negative next to a standby NG", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(nodeGroupStandbyNegative + nodeGroupStandbyAbsolute))
			f.RunHook()
		})

		It("Hook must not fail; the broken NG gets no holders and is named by the metric; the other NG is discovered", func() {
			Expect(f).To(ExecuteSuccessfully())
			groups := f.ValuesGet("nodeManager.internal.standbyNodeGroups").Array()
			Expect(groups).To(HaveLen(1))
			Expect(groups[0].Get("name").String()).To(Equal("standby-absolute"))
			Expect(f.KubernetesGlobalResource("NodeGroup", "broken").Field("status.standby").Exists()).To(BeFalse())

			Expect(f.MetricsCollector.CollectedMetrics()).To(Equal([]operation.MetricOperation{
				{Group: "d8_node_manager_standby_invalid", Action: operation.ActionExpireMetrics},
				{Group: "d8_node_manager_standby_provider_zones_invalid", Action: operation.ActionExpireMetrics},
				{
					Name:   "d8_node_manager_standby_invalid",
					Group:  "d8_node_manager_standby_invalid",
					Action: operation.ActionGaugeSet,
					Value:  ptr.To(1.0),
					Labels: map[string]string{"node_group": "broken"},
				},
			}))
		})
	})

	Context("Cluster with standby NG defined by absolute number and no nodes", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(nodeGroupStandbyAbsolute))
			f.RunHook()
		})

		It("Hook must not fail; standby NG should be discovered", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.standbyNodeGroups.0").String()).To(MatchJSON(`{"name":"standby-absolute","standby":5,"reserveCPU":"500m","reserveMemory": "1024Mi","taints":[{"key":"ship-class","value":"frigate","effect":"NoExecute"}]}`))
		})
	})

	Context("Cluster with standby NG defined by absolute number and nodes", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(nodeGroupStandbyAbsolute +
				fmt.Sprintf(nodeStandby4Cpu, "standby-absolute") +
				fmt.Sprintf(nodeStandby6Cpu, "standby-absolute")))
			f.RunHook()
		})

		It("Hook must not fail; standby NG should be discovered with requests from the smallest node", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.standbyNodeGroups.0").String()).To(MatchJSON(`{"name": "standby-absolute", "standby": 5, "reserveCPU": "2","reserveMemory": "983Mi","taints":[{"effect":"NoExecute","key":"ship-class","value":"frigate"}]}`))
		})
	})

	Context("Cluster with standby NG and nodes that are NotReady or report no allocatable", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(nodeGroupStandbyAbsolute +
				fmt.Sprintf(nodeStandby6Cpu, "standby-absolute") +
				fmt.Sprintf(nodeNotReady2Cpu, "standby-absolute") +
				fmt.Sprintf(nodeWithoutAllocatable, "standby-absolute")))
			f.RunHook()
		})

		It("Hook must not fail; requests should be discovered from the Ready node with allocatable", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.standbyNodeGroups.0").String()).To(MatchJSON(`{"name": "standby-absolute", "standby": 5, "reserveCPU": "3","reserveMemory": "1967Mi","taints":[{"effect":"NoExecute","key":"ship-class","value":"frigate"}]}`))
		})
	})

	Context("Cluster with standby NG defined by too big absolute number and nodes", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(nodeGroupStandbyAbsoluteTooBigStandby +
				fmt.Sprintf(nodeStandby4Cpu, "standby-absolute") +
				fmt.Sprintf(nodeStandby6Cpu, "standby-absolute")))
			f.RunHook()
		})

		It("Hook must not fail; standby NG should be discovered with standby capped by the room left in the group", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.standbyNodeGroups.0").String()).To(MatchJSON(`{"name": "standby-absolute", "standby": 18, "reserveCPU": "2","reserveMemory": "983Mi","taints":[{"effect":"NoExecute","key":"ship-class","value":"frigate"}]}`))
		})
	})

	Context("Cluster with a standby NG at the maximum, two of its Nodes NotReady for 5 minutes", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(exampleD(5 * time.Minute)))
			f.RunHook()
		})

		It("Hook must not fail; the starting Nodes keep room for the pending holders", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.standbyNodeGroups.0").String()).To(MatchJSON(`{"name":"standby-max-10","standby":5,"reserveCPU":"2","reserveMemory":"4096Mi","taints":[]}`))
			Expect(f.KubernetesGlobalResource("NodeGroup", "standby-max-10").Field("status").String()).To(MatchJSON(`{"standby":3}`))
		})
	})

	Context("Cluster with a standby NG at the maximum, two of its Nodes NotReady for 20 minutes", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(exampleD(20 * time.Minute)))
			f.RunHook()
		})

		It("Hook must not fail; the stuck Nodes take room, only the Ready holders are kept", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.standbyNodeGroups.0").String()).To(MatchJSON(`{"name":"standby-max-10","standby":3,"reserveCPU":"2","reserveMemory":"4096Mi","taints":[]}`))
		})
	})

	Context("Schedule run: two Nodes of a standby NG at the maximum stayed NotReady for 20 minutes", func() {
		BeforeEach(func() {
			// A Node that gets older changes no object, so only the schedule wakes the hook.
			f.KubeStateSet(exampleD(20 * time.Minute))
			f.BindingContexts.Set(f.GenerateScheduleContext("*/5 * * * *"))
			f.RunHook()
		})

		It("Hook must not fail; the stuck Nodes take room", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.standbyNodeGroups.0").String()).To(MatchJSON(`{"name":"standby-max-10","standby":3,"reserveCPU":"2","reserveMemory":"4096Mi","taints":[]}`))
		})
	})

	Context("Cluster with standby NG defined by percent and nodes", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(nodeGroupStandbyPercent +
				fmt.Sprintf(nodeStandby6Cpu, "standby-percent")))
			f.RunHook()
		})

		It("Hook must not fail; standby NG should be discovered", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.standbyNodeGroups.0").String()).To(MatchJSON(`{"name": "standby-percent", "standby": 12, "reserveCPU": "3","reserveMemory": "1967Mi","taints":[{"effect":"NoExecute","key":"ship-class","value":"frigate"}]}`))
		})
	})

	Context("Cluster with standby NGs defined both by percent and absolute value and nodes", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(nodeGroupStandbyAbsolute + nodeGroupStandbyPercent +
				fmt.Sprintf(nodeStandby6Cpu, "standby-absolute") +
				fmt.Sprintf(nodeStandby4Cpu, "standby-percent")))
			f.RunHook()
		})

		It("Hook must not fail; standby NGs should be discovered", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.standbyNodeGroups.0").String()).To(MatchJSON(`{"name":"standby-absolute","standby":5,"reserveCPU":"3","reserveMemory": "1967Mi","taints":[{"effect":"NoExecute","key":"ship-class","value":"frigate"}]}`))
			Expect(f.ValuesGet("nodeManager.internal.standbyNodeGroups.1").String()).To(MatchJSON(`{"name":"standby-percent","standby":12,"reserveCPU":"2","reserveMemory": "983Mi","taints":[{"effect":"NoExecute","key":"ship-class","value":"frigate"}]}`))
		})
	})

	Context("Cluster with standby NGs defined both by percent and absolute value and nodes and pod", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(nodeGroupStandbyAbsolute + nodeGroupStandbyPercent +
				fmt.Sprintf(nodeStandby6Cpu, "standby-absolute") +
				fmt.Sprintf(nodeStandby4Cpu, "standby-percent") +
				fmt.Sprintf(podStandby0, "standby-absolute") +
				fmt.Sprintf(podStandby1, "standby-absolute")))
			f.RunHook()
		})

		It("Hook must not fail; standby NGs should be discovered; status standby should be set", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.standbyNodeGroups.0").String()).To(MatchJSON(`{"name":"standby-absolute","standby":5,"reserveCPU":"3","reserveMemory": "1967Mi","taints":[{"effect":"NoExecute","key":"ship-class","value":"frigate"}]}`))
			Expect(f.ValuesGet("nodeManager.internal.standbyNodeGroups.1").String()).To(MatchJSON(`{"name":"standby-percent","standby":12,"reserveCPU":"2","reserveMemory": "983Mi","taints":[{"effect":"NoExecute","key":"ship-class","value":"frigate"}]}`))

			Expect(f.KubernetesGlobalResource("NodeGroup", "standby-absolute").Field("status").String()).To(MatchJSON(`{"standby":2}`))
			Expect(f.KubernetesGlobalResource("NodeGroup", "standby-percent").Field("status").String()).To(MatchJSON(`{"standby":0}`))
		})
	})

	Context("Cluster with standby NGs defined by absolute value", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(nodeGroupStandbyAbsolute +
				fmt.Sprintf(nodeStandby6Cpu, "standby-absolute") +
				fmt.Sprintf(podStandby0, "standby-absolute")))
			f.RunHook()
		})

		It("Hook must not fail; standby NGs should be discovered; status standby should be set", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.standbyNodeGroups.0").String()).To(MatchJSON(`{"name":"standby-absolute","standby":5,"reserveCPU":"3","reserveMemory": "1967Mi","taints": [{"key": "ship-class","value": "frigate","effect": "NoExecute"}]}`))

			Expect(f.KubernetesGlobalResource("NodeGroup", "standby-absolute").Field("status").String()).To(MatchJSON(`{"standby":1}`))
		})
	})

	Context("Cluster with standby NGs defined by absolute value, having overprovisioning rate and nodes and pod", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(nodeGroupStandbyAbsoluteOverprovisioningRate +
				fmt.Sprintf(nodeStandby6Cpu, "standby-absolute") +
				fmt.Sprintf(podStandby0, "standby-absolute")))
			f.RunHook()
		})

		It("Hook must not fail; standby NGs should be discovered; status standby should be set", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.standbyNodeGroups.0").String()).To(MatchJSON(`{"name":"standby-absolute","standby":5,"reserveCPU":"4800m","reserveMemory": "3148Mi","taints": [{"key": "ship-class","value": "frigate","effect": "NoExecute"}]}`))

			Expect(f.KubernetesGlobalResource("NodeGroup", "standby-absolute").Field("status").String()).To(MatchJSON(`{"standby":1}`))
		})
	})

	Context("Cluster with standby NGs and two different nodes, simulates instance class recreation", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(nodeGroupStandbyAbsolute +
				fmt.Sprintf(nodesWithTimestamp, "standby-absolute") +
				fmt.Sprintf(podStandby0, "standby-absolute")))
			f.RunHook()
		})

		It("Hook must not fail; overprovisioning resources should be discovered from the smallest node, not the node last by name", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.standbyNodeGroups.0").String()).To(MatchJSON(`{"name":"standby-absolute","standby":5,"reserveCPU":"1","reserveMemory": "1967Mi","taints": [{"key": "ship-class","value": "frigate","effect": "NoExecute"}]}`))

			Expect(f.KubernetesGlobalResource("NodeGroup", "standby-absolute").Field("status").String()).To(MatchJSON(`{"standby":1}`))
		})
	})

	Context("Cluster containing NG without zones defined, but having internal cloudProvider zones defined ", func() {
		BeforeEach(func() {
			state := nodeGroupWithoutZones
			for i := 1; i <= 12; i++ {
				state += fmt.Sprintf(nodeWorkerTemplate, i)
			}
			f.BindingContexts.Set(f.KubeStateSet(state))
			f.ValuesSet("nodeManager.internal.cloudProvider.zones", []string{"zoneA", "zoneB", "zoneC"})
			f.RunHook()
		})

		It("Hook must not fail; standby NGs should be discovered", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("nodeManager.internal.standbyNodeGroups.0").String()).To(MatchJSON(`{"name":"worker","standby":3,"reserveCPU":"2","reserveMemory": "983Mi","taints":[]}`))
		})
	})

	Context("Cluster where NodeGroup statuses already hold the actual standby value", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(nodeGroupWithoutStandby + nodeGroupStandbyAbsoluteActualStatus +
				fmt.Sprintf(nodeStandby6Cpu, "standby-absolute") +
				fmt.Sprintf(podStandby0, "standby-absolute")))
			f.RunHook()
		})

		It("Hook must not patch NodeGroup statuses", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.PatchCollector.Operations()).To(BeEmpty())
		})
	})
})

func standbyTestNodeGroupWithoutStandby(maxPerZone int64) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "deckhouse.io/v1",
		"kind":       "NodeGroup",
		"metadata": map[string]interface{}{
			"name": "normal",
		},
		"spec": map[string]interface{}{
			"nodeType": "CloudEphemeral",
			"cloudInstances": map[string]interface{}{
				"minPerZone": int64(1),
				"maxPerZone": maxPerZone,
				"zones":      []interface{}{"zone1"},
			},
			"nodeTemplate": map[string]interface{}{
				"taints": []interface{}{
					map[string]interface{}{"effect": "NoExecute", "key": "ship-class", "value": "frigate"},
				},
			},
		},
	}}
}

func TestProviderZonesFilter(t *testing.T) {
	result, err := providerZonesFilter(&unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Secret",
		"metadata": map[string]any{"name": "d8-cloud-provider-yandex-parameters", "namespace": "d8-cloud-provider-yandex"},
		"data":     map[string]any{"zones.yaml": "LSB6b25lLWEKLSB6b25lLWI="},
	}})
	if err != nil {
		t.Fatal(err)
	}

	zones, ok := result.(providerZones)
	if !ok {
		t.Fatalf("unexpected filter result: %#v", result)
	}

	if zones.Namespace != "d8-cloud-provider-yandex" || zones.Name != "d8-cloud-provider-yandex-parameters" ||
		string(zones.ZonesYAML) != "- zone-a\n- zone-b" {
		t.Fatalf("unexpected zones: %#v", zones)
	}
}

func Test_standbyNodeGroupFilter_StableWithoutStandby(t *testing.T) {
	small, err := standbyNodeGroupFilter(standbyTestNodeGroupWithoutStandby(5))
	if err != nil {
		t.Fatalf("filter nodegroup with maxPerZone 5: %v", err)
	}

	big, err := standbyNodeGroupFilter(standbyTestNodeGroupWithoutStandby(50))
	if err != nil {
		t.Fatalf("filter nodegroup with maxPerZone 50: %v", err)
	}

	if !reflect.DeepEqual(small, big) {
		t.Fatalf("filter result of a nodegroup without standby must not depend on maxPerZone:\n%#v\n%#v", small, big)
	}
}
