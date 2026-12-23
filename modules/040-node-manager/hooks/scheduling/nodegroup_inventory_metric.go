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

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/pkg/module_manager/go_hook/metrics"
	"github.com/flant/addon-operator/sdk"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	sdkobjectpatch "github.com/deckhouse/module-sdk/pkg/object-patch"

	ngv1 "github.com/deckhouse/deckhouse/modules/040-node-manager/hooks/internal/v1"
)

const (
	inventoryMissingMetricName  = "d8_node_manager_nodegroup_inventory_missing"
	inventoryMissingMetricGroup = "d8_node_manager_nodegroup_inventory_missing"
	inventorySnapshot           = "inventory_nodegroups"
)

// node-controller publishes the MachineDeployments of a CloudEphemeral NodeGroup in
// status.machineDeployments, and the cluster-autoscaler hooks read them from there instead of
// computing the names. A missing list excludes only that MCM group from --nodes.
// Other configured MCM groups can still scale. CAPI discovery uses annotations,
// but group-specific priority patterns for both providers require the list.
//
// During a Deckhouse update the hooks start before helm rolls out the new node-controller image,
// so every group is without the list until the new node-controller reconciles its status, which
// normally takes a minute or two. This hook exports d8_node_manager_nodegroup_inventory_missing
// for each group still without the list; the NodeGroupInventoryMissing alert catches a window
// that lasts longer, such as a stuck node-controller rollout or a status reconcile that keeps
// failing. The hook does not hold back the update: every part of the mechanism ships in one
// release, so a requirement checked by the installed release would never see the list anyway.
var _ = sdk.RegisterFunc(&go_hook.HookConfig{
	Queue: "/modules/node-manager",
	Kubernetes: []go_hook.KubernetesConfig{
		{
			Name:       inventorySnapshot,
			ApiVersion: "deckhouse.io/v1",
			Kind:       "NodeGroup",
			FilterFunc: filterNodeGroupInventory,
		},
	},
}, handleNodeGroupInventoryMetric)

type nodeGroupInventory struct {
	Name    string `json:"name"`
	Missing bool   `json:"missing"`
}

// filterNodeGroupInventory keeps the name and one flag, so the status counters node-controller
// rewrites all the time do not wake the hook.
func filterNodeGroupInventory(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	var nodeGroup ngv1.NodeGroup
	if err := sdk.FromUnstructured(obj, &nodeGroup); err != nil {
		return nil, err
	}

	// node-controller keeps the list for a CloudEphemeral group once its engine is MCM or CAPI.
	// [] is a published list of a group without MachineDeployments, only nil is missing.
	engine := nodeGroup.Status.Engine
	needsInventory := nodeGroup.Spec.NodeType == ngv1.NodeTypeCloudEphemeral &&
		(engine == ngv1.NodeGroupEngineMCM || engine == ngv1.NodeGroupEngineCAPI)

	return nodeGroupInventory{
		Name:    nodeGroup.Name,
		Missing: needsInventory && nodeGroup.Status.MachineDeployments == nil,
	}, nil
}

func handleNodeGroupInventoryMetric(_ context.Context, input *go_hook.HookInput) error {
	// Expire on every run, so that a group that got the list or was deleted drops out.
	input.MetricsCollector.Expire(inventoryMissingMetricGroup)

	for nodeGroup, err := range sdkobjectpatch.SnapshotIter[nodeGroupInventory](input.Snapshots.Get(inventorySnapshot)) {
		if err != nil {
			return fmt.Errorf("failed to iterate over '%s' snapshot: %w", inventorySnapshot, err)
		}

		if !nodeGroup.Missing {
			continue
		}

		input.MetricsCollector.Set(
			inventoryMissingMetricName,
			1,
			map[string]string{"node_group": nodeGroup.Name},
			metrics.WithGroup(inventoryMissingMetricGroup),
		)
	}

	return nil
}
