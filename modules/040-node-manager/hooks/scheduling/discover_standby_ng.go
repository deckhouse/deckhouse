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
	"fmt"
	"log/slog"
	"time"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/pkg/module_manager/go_hook/metrics"
	"github.com/flant/addon-operator/sdk"
	"github.com/flant/shell-operator/pkg/kube_events_manager/types"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/intstr"

	sdkobjectpatch "github.com/deckhouse/module-sdk/pkg/object-patch"

	"github.com/deckhouse/deckhouse/modules/040-node-manager/hooks/internal/clusterautoscaler/standby"
	ngv1 "github.com/deckhouse/deckhouse/modules/040-node-manager/hooks/internal/v1"
	"github.com/deckhouse/deckhouse/pkg/log"
)

const (
	standbyStatusField = "standby"

	// standbyInvalidMetricName names a NodeGroup whose spec.cloudInstances.standby does not parse.
	// The group gets no holders until the value is fixed.
	standbyInvalidMetricName  = "d8_node_manager_standby_invalid"
	standbyInvalidMetricGroup = "d8_node_manager_standby_invalid"
)

type StandbyNodeGroupInfo struct {
	Name                 string
	NeedStandby          bool
	CurrentStandby       *int
	MaxPerZone           int
	ZonesCount           int
	Standby              *intstr.IntOrString
	OverprovisioningRate int64
	Taints               []v1.Taint
}

// Fields other than Name, NeedStandby and CurrentStandby are left zero for NodeGroups without
// standby, so that unrelated spec changes do not alter the filter result checksum and wake the hook.
func standbyNodeGroupFilter(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	nodeGroup := new(ngv1.NodeGroup)
	if err := sdk.FromUnstructured(obj, nodeGroup); err != nil {
		return nil, fmt.Errorf("convert nodegroup from unstructured: %w", err)
	}

	currentStandby, err := standbyStatus(obj, nodeGroup)
	if err != nil {
		return nil, err
	}

	if !needStandby(nodeGroup) {
		return StandbyNodeGroupInfo{
			Name:           nodeGroup.GetName(),
			NeedStandby:    false,
			CurrentStandby: currentStandby,
		}, nil
	}

	var zonesCount int
	if nodeGroup.Spec.CloudInstances.Zones != nil {
		zonesCount = len(nodeGroup.Spec.CloudInstances.Zones)
	}

	taints := nodeGroup.Spec.NodeTemplate.Taints
	if len(taints) == 0 {
		taints = make([]v1.Taint, 0)
	}

	overprovisioningRate := int64(50) // default: 50%
	if nodeGroup.Spec.CloudInstances.StandbyHolder.OverprovisioningRate != nil {
		overprovisioningRate = *nodeGroup.Spec.CloudInstances.StandbyHolder.OverprovisioningRate
	}

	return StandbyNodeGroupInfo{
		Name:                 nodeGroup.GetName(),
		NeedStandby:          true,
		CurrentStandby:       currentStandby,
		MaxPerZone:           int(*nodeGroup.Spec.CloudInstances.MaxPerZone),
		ZonesCount:           zonesCount,
		Standby:              nodeGroup.Spec.CloudInstances.Standby,
		OverprovisioningRate: overprovisioningRate,
		Taints:               taints,
	}, nil
}

func needStandby(nodeGroup *ngv1.NodeGroup) bool {
	if nodeGroup.Spec.NodeType != ngv1.NodeTypeCloudEphemeral {
		return false
	}
	if !standby.Requested(nodeGroup.Spec.CloudInstances.Standby) {
		return false
	}

	// No nil-checking for MaxPerZone and MinPerZone pointers as these fields are mandatory for CloudEphemeral NGs.
	return *nodeGroup.Spec.CloudInstances.MinPerZone != *nodeGroup.Spec.CloudInstances.MaxPerZone
}

// The field is read through unstructured only to tell an absent status.standby from an explicit zero,
// the value itself is already decoded into the typed NodeGroup.
func standbyStatus(obj *unstructured.Unstructured, nodeGroup *ngv1.NodeGroup) (*int, error) {
	value, found, err := unstructured.NestedFieldNoCopy(obj.Object, "status", standbyStatusField)
	if err != nil {
		return nil, fmt.Errorf("read status.%s of nodegroup %s: %w", standbyStatusField, nodeGroup.GetName(), err)
	}
	if !found || value == nil {
		return nil, nil
	}

	currentStandby := int(nodeGroup.Status.Standby)
	return &currentStandby, nil
}

type StandbyNodeInfo struct {
	Group string
	// Zero when the Node does not report them.
	AllocatableCPU    resource.Quantity
	AllocatableMemory resource.Quantity
	IsReady           bool
	IsUnschedulable   bool
	CreationTimestamp time.Time
}

func standbyNodeFilter(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	node := new(v1.Node)
	err := sdk.FromUnstructured(obj, node)
	if err != nil {
		return nil, err
	}

	isReady := false
	for _, condition := range node.Status.Conditions {
		if condition.Type == v1.NodeReady && condition.Status == v1.ConditionTrue {
			isReady = true
			break
		}
	}

	// .status.allocatable represents all available resources, not the only remaining.
	return StandbyNodeInfo{
		Group:             node.GetLabels()["node.deckhouse.io/group"],
		AllocatableCPU:    node.Status.Allocatable[v1.ResourceCPU],
		AllocatableMemory: node.Status.Allocatable[v1.ResourceMemory],
		IsReady:           isReady,
		IsUnschedulable:   node.Spec.Unschedulable,
		CreationTimestamp: node.CreationTimestamp.Time,
	}, nil
}

type StandbyPodInfo struct {
	Group   string
	IsReady bool
}

func standbyPodFilter(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	pod := new(v1.Pod)
	err := sdk.FromUnstructured(obj, pod)
	if err != nil {
		return nil, err
	}

	isReady := false
	for _, condition := range pod.Status.Conditions {
		if condition.Type == v1.PodReady && condition.Status == v1.ConditionTrue {
			isReady = true
			break
		}
	}

	return StandbyPodInfo{
		Group:   pod.GetLabels()["ng"],
		IsReady: isReady,
	}, nil
}

var _ = sdk.RegisterFunc(&go_hook.HookConfig{
	Queue: "/modules/node-manager",
	Schedule: []go_hook.ScheduleConfig{
		{
			// A NotReady Node stops keeping room for a holder when it gets 15 minutes old, and no
			// Kubernetes event tells the hook about it.
			Name:    "standby_node_age",
			Crontab: "*/5 * * * *",
		},
	},
	Kubernetes: []go_hook.KubernetesConfig{
		{
			Name:       "node_groups",
			ApiVersion: "deckhouse.io/v1",
			Kind:       "NodeGroup",
			FilterFunc: standbyNodeGroupFilter,
		},
		{
			Name:       "nodes",
			ApiVersion: "v1",
			Kind:       "Node",
			FilterFunc: standbyNodeFilter,
		},
		{
			Name:       "standby_pods",
			ApiVersion: "v1",
			Kind:       "Pod",
			NamespaceSelector: &types.NamespaceSelector{
				NameSelector: &types.NameSelector{
					MatchNames: []string{"d8-cloud-instance-manager"},
				},
			},
			LabelSelector: &metav1.LabelSelector{
				MatchExpressions: []metav1.LabelSelectorRequirement{
					{
						Key:      "app",
						Operator: metav1.LabelSelectorOpIn,
						Values: []string{
							"standby-holder",
						},
					},
				},
			},
			FilterFunc: standbyPodFilter,
		},
	},
}, discoverStandbyNGHandler)

type StandbyNodeGroupForValues struct {
	Name          string     `json:"name"`
	Standby       int        `json:"standby"`
	ReserveCPU    string     `json:"reserveCPU"`
	ReserveMemory string     `json:"reserveMemory"`
	Taints        []v1.Taint `json:"taints"`
}

func discoverStandbyNGHandler(_ context.Context, input *go_hook.HookInput) error {
	now := time.Now()

	// Expire on every run, so that a group whose standby was fixed or that was deleted drops out.
	input.MetricsCollector.Expire(standbyInvalidMetricGroup)

	nodesByGroup := make(map[string][]standby.Node)
	for node, err := range sdkobjectpatch.SnapshotIter[StandbyNodeInfo](input.Snapshots.Get("nodes")) {
		if err != nil {
			return fmt.Errorf("cannot iterate over 'nodes' snapshot: %w", err)
		}

		nodesByGroup[node.Group] = append(nodesByGroup[node.Group], standby.Node{
			Ready:         node.IsReady,
			Unschedulable: node.IsUnschedulable,
			CPU:           node.AllocatableCPU,
			Memory:        node.AllocatableMemory,
			Created:       node.CreationTimestamp,
		})
	}

	readyHoldersByGroup := make(map[string]int)
	for standbyPod, err := range sdkobjectpatch.SnapshotIter[StandbyPodInfo](input.Snapshots.Get("standby_pods")) {
		if err != nil {
			return fmt.Errorf("cannot iterate over 'standby_pods' snapshot: %w", err)
		}

		if standbyPod.IsReady {
			readyHoldersByGroup[standbyPod.Group]++
		}
	}

	// NodeGroups without their own zones span every zone of the cloud provider.
	providerZonesCount := 1
	if zones, ok := input.Values.GetOk("nodeManager.internal.cloudProvider.zones"); ok {
		providerZonesCount = len(zones.Array())
	}

	standbyNodeGroups := make([]StandbyNodeGroupForValues, 0)
	for nodeGroup, err := range sdkobjectpatch.SnapshotIter[StandbyNodeGroupInfo](input.Snapshots.Get("node_groups")) {
		if err != nil {
			return fmt.Errorf("cannot iterate over 'node_groups' snapshot: %w", err)
		}

		var result standby.Result
		if nodeGroup.NeedStandby {
			zonesCount := nodeGroup.ZonesCount
			if zonesCount == 0 {
				zonesCount = providerZonesCount
			}

			result, err = standby.Compute(standby.Input{
				Settings: standby.Settings{
					Standby:              *nodeGroup.Standby,
					MaxPerZone:           nodeGroup.MaxPerZone,
					Zones:                zonesCount,
					OverprovisioningRate: nodeGroup.OverprovisioningRate,
				},
				Nodes:        nodesByGroup[nodeGroup.Name],
				ReadyHolders: readyHoldersByGroup[nodeGroup.Name],
				Now:          now,
			})
			if err != nil {
				// One misconfigured group must not stop the hook: it heads the /modules/node-manager
				// queue, and a failing task blocks the queue for every hook behind it. The group gets
				// no holders until spec.cloudInstances.standby is fixed; the log and the metric name it.
				input.Logger.Error("standby of nodegroup is invalid, the group gets no holders",
					slog.String("node_group", nodeGroup.Name), log.Err(err))
				input.MetricsCollector.Set(
					standbyInvalidMetricName,
					1,
					map[string]string{"node_group": nodeGroup.Name},
					metrics.WithGroup(standbyInvalidMetricGroup),
				)
				result = standby.Result{}
			}
		}

		if !result.Enabled {
			if nodeGroup.CurrentStandby != nil {
				setNodeGroupStatus(input.PatchCollector, nodeGroup.Name, standbyStatusField, nil)
			}
			continue
		}

		actualStandby := readyHoldersByGroup[nodeGroup.Name]
		if nodeGroup.CurrentStandby == nil || *nodeGroup.CurrentStandby != actualStandby {
			setNodeGroupStatus(input.PatchCollector, nodeGroup.Name, standbyStatusField, &actualStandby)
		}

		standbyNodeGroups = append(standbyNodeGroups, StandbyNodeGroupForValues{
			Name:          nodeGroup.Name,
			Standby:       result.Replicas,
			ReserveCPU:    result.CPU,
			ReserveMemory: result.Memory,
			Taints:        nodeGroup.Taints,
		})
	}

	input.Values.Set("nodeManager.internal.standbyNodeGroups", standbyNodeGroups)
	return nil
}
