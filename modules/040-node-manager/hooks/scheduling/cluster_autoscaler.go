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
	"context"
	"fmt"
	"sort"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/sdk"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	sdkobjectpatch "github.com/deckhouse/module-sdk/pkg/object-patch"

	"github.com/deckhouse/deckhouse/modules/040-node-manager/hooks/internal/clusterautoscaler"
	ngv1 "github.com/deckhouse/deckhouse/modules/040-node-manager/hooks/internal/v1"
)

const (
	clusterAutoscalerSnapshot = "cluster_autoscaler_nodegroups"

	// A node group without a pattern of its own falls into the catch-all one, below every
	// priority a NodeGroup sets.
	fallbackPriority        = 1
	fallbackPriorityPattern = ".*"
)

// cluster-autoscaler gets what it needs about NodeGroups from one snapshot of them: whether each of
// its two Deployments runs, the --nodes arguments of the mcm one and the priority expander
// configuration. node-controller names the MachineDeployments and lists them in
// status.machineDeployments; this hook reads the list and computes no names, so it needs neither the
// prefix, nor the zones, nor the cluster UUID.
//
// The hook has no OnBeforeHelm: addon-operator synchronizes the binding before the first ModuleRun
// after a restart of deckhouse, so the values are complete on that run too.
var _ = sdk.RegisterFunc(&go_hook.HookConfig{
	Queue: "/modules/node-manager",
	Kubernetes: []go_hook.KubernetesConfig{
		{
			Name:       clusterAutoscalerSnapshot,
			ApiVersion: "deckhouse.io/v1",
			Kind:       "NodeGroup",
			FilterFunc: filterClusterAutoscalerNodeGroup,
		},
	},
}, handleClusterAutoscaler)

type clusterAutoscalerNodeGroup struct {
	Name       string               `json:"name"`
	NodeType   ngv1.NodeType        `json:"nodeType"`
	Engine     ngv1.NodeGroupEngine `json:"engine"`
	MinPerZone *int32               `json:"minPerZone"`
	MaxPerZone *int32               `json:"maxPerZone"`
	Priority   *int32               `json:"priority"`
	// MachineDeployments is status.machineDeployments as node-controller wrote it: nil when the
	// field is missing (node-controller has not published it yet), [] when the group has none.
	MachineDeployments []ngv1.MachineDeploymentRef `json:"machineDeployments"`
}

// filterClusterAutoscalerNodeGroup keeps only what the outputs depend on, so the status counters
// node-controller rewrites on every scale-up and scale-down do not wake the hook.
func filterClusterAutoscalerNodeGroup(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	var nodeGroup ngv1.NodeGroup
	if err := sdk.FromUnstructured(obj, &nodeGroup); err != nil {
		return nil, err
	}

	return clusterAutoscalerNodeGroup{
		Name:               nodeGroup.Name,
		NodeType:           nodeGroup.Spec.NodeType,
		Engine:             nodeGroup.Status.Engine,
		MinPerZone:         nodeGroup.Spec.CloudInstances.MinPerZone,
		MaxPerZone:         nodeGroup.Spec.CloudInstances.MaxPerZone,
		Priority:           nodeGroup.Spec.CloudInstances.Priority,
		MachineDeployments: nodeGroup.Status.MachineDeployments,
	}, nil
}

// handleClusterAutoscaler decides every output on its own, rather than skipping a group as a whole:
// a CAPI group needs the list of its MachineDeployments only for its priority patterns, an MCM group
// for everything. A group without status.engine has no MachineDeployments yet and is skipped.
// The groups that need the list and do not have it are reported by nodegroup_inventory_metric.
func handleClusterAutoscaler(_ context.Context, input *go_hook.HookInput) error {
	var (
		deployCAPI bool
		deployMCM  bool
		mcmNodes   []string
		priorities = make(map[int32][]string)
	)

	for nodeGroup, err := range sdkobjectpatch.SnapshotIter[clusterAutoscalerNodeGroup](input.Snapshots.Get(clusterAutoscalerSnapshot)) {
		if err != nil {
			return fmt.Errorf("failed to iterate over '%s' snapshot: %w", clusterAutoscalerSnapshot, err)
		}

		if nodeGroup.NodeType != ngv1.NodeTypeCloudEphemeral || nodeGroup.MinPerZone == nil || nodeGroup.MaxPerZone == nil {
			continue
		}
		minPerZone, maxPerZone := *nodeGroup.MinPerZone, *nodeGroup.MaxPerZone
		scalable := minPerZone < maxPerZone

		var priorityPattern func(mdName string) string

		switch nodeGroup.Engine {
		case ngv1.NodeGroupEngineCAPI:
			// The clusterapi provider discovers MachineDeployments by their annotations, so the
			// Deployment does not wait for the list.
			deployCAPI = deployCAPI || scalable
			priorityPattern = clusterautoscaler.CAPIPriorityPattern

		case ngv1.NodeGroupEngineMCM:
			// The MCM provider identifies a node's group through --nodes. List every known
			// MachineDeployment, including groups with minPerZone == maxPerZone. While the
			// inventory is incomplete, the provider skips nodes of unlisted deployments
			// (Gardener 1.35+, backported to 1.33 and 1.34 in patch 012).
			//
			// A MachineDeployment being deleted keeps its nodes until it is gone and stays in --nodes
			// with bounds 0:0 so the autoscaler can identify its nodes and exclude it from scale-up.
			for _, md := range nodeGroup.MachineDeployments {
				if md.Deleting {
					mcmNodes = append(mcmNodes, clusterautoscaler.MCMNodesArg(0, 0, md.Name))
					continue
				}

				mcmNodes = append(mcmNodes, clusterautoscaler.MCMNodesArg(minPerZone, maxPerZone, md.Name))
				deployMCM = deployMCM || scalable
			}
			priorityPattern = clusterautoscaler.MCMPriorityPattern

		default:
			continue
		}

		if nodeGroup.Priority == nil {
			continue
		}

		// Without the list the group has no patterns of its own and falls into the catch-all one.
		for _, md := range nodeGroup.MachineDeployments {
			if md.Deleting {
				continue
			}

			priorities[*nodeGroup.Priority] = append(priorities[*nodeGroup.Priority], priorityPattern(md.Name))
		}
	}

	if deployCAPI {
		input.Values.Set("nodeManager.internal.deployAutoscaler", true)
	} else {
		input.Values.Remove("nodeManager.internal.deployAutoscaler")
	}

	if deployMCM {
		input.Values.Set("nodeManager.internal.deployAutoscalerMCM", true)
	} else {
		input.Values.Remove("nodeManager.internal.deployAutoscalerMCM")
	}

	// Sorted, so that the arguments of the Deployment, and with them its pod, change only when the
	// set of MachineDeployments does.
	if len(mcmNodes) > 0 {
		sort.Strings(mcmNodes)
		input.Values.Set("nodeManager.internal.autoscalerMCMNodes", mcmNodes)
	} else {
		input.Values.Remove("nodeManager.internal.autoscalerMCMNodes")
	}

	if len(priorities) > 0 {
		for priority := range priorities {
			sort.Strings(priorities[priority])
		}
		priorities[fallbackPriority] = append(priorities[fallbackPriority], fallbackPriorityPattern)
		input.Values.Set("nodeManager.internal.clusterAutoscalerPriorities", priorities)
	} else {
		input.Values.Remove("nodeManager.internal.clusterAutoscalerPriorities")
	}

	return nil
}
