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

package nodegroup

import (
	"context"
	"fmt"
	"sort"

	apiequality "k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	ngcommon "github.com/deckhouse/node-controller/internal/controller/nodegroup/common"
)

// The status.engine values that come with MachineDeployments, as derived_status writes them.
// "None" has none, and its group gets no inventory.
const (
	engineMCM  = "MCM"
	engineCAPI = "CAPI"
)

var engineMachineDeploymentGVK = map[string]schema.GroupVersionKind{
	engineMCM:  ngcommon.MCMMachineDeploymentGVK,
	engineCAPI: ngcommon.CAPIMachineDeploymentGVK,
}

// publishInventory writes status.machineDeployments: the MachineDeployments of the engine in
// status.engine, sorted by name, [] when there are none. The deckhouse hooks build the
// cluster-autoscaler arguments from this list instead of computing MachineDeployment names.
//
// Only a CloudEphemeral group gets the list: a Static or CloudStatic group with staticInstances
// has a CAPI MachineDeployment with the node-group label too, and it is not the autoscaler's.
// Only the engine's own kind is listed, so leftovers of the other engine do not show up.
//
// A failed list or patch leaves the field as it was, on the server and in ng, and is returned for
// the caller to report once the rest of the status is written. A failed list written as [] would
// tell the readers the group has no MachineDeployments at all.
func (r *Status) publishInventory(ctx context.Context, ng *v1.NodeGroup) error {
	if ng.Spec.NodeType != v1.NodeTypeCloudEphemeral {
		return nil
	}
	gvk, ok := engineMachineDeploymentGVK[ng.Status.Engine]
	if !ok {
		return nil
	}

	list, err := ngcommon.ListMachineDeployments(ctx, r.Client, gvk, ng.Name)
	if err != nil {
		return err
	}
	inventory := make([]v1.MachineDeploymentRef, 0, len(list.Items))
	for i := range list.Items {
		inventory = append(inventory, v1.MachineDeploymentRef{
			Name:     list.Items[i].GetName(),
			Deleting: list.Items[i].GetDeletionTimestamp() != nil,
		})
	}
	sort.Slice(inventory, func(i, j int) bool { return inventory[i].Name < inventory[j].Name })

	// Semantic.DeepEqual takes nil for [], so the nil check is what gets the field written for
	// a group that has no MachineDeployments yet.
	if ng.Status.MachineDeployments != nil && apiequality.Semantic.DeepEqual(ng.Status.MachineDeployments, inventory) {
		return nil
	}

	// No optimistic lock, unlike the main status patch: the list comes from the MachineDeployments,
	// not from the cached NodeGroup, and a merge patch replaces a list whole, so a stale NodeGroup
	// cannot make this patch write anything but the current list. The patch also puts the
	// server's answer into ng, so the main patch starts from the resourceVersion written here.
	before := ng.DeepCopy()
	ng.Status.MachineDeployments = inventory
	if err := r.Client.Status().Patch(ctx, ng, client.MergeFrom(before)); err != nil {
		// A failed patch leaves ng as it was sent; back to what the server has, so a status patch
		// later in the pass cannot carry the list this one did not write.
		ng.Status.MachineDeployments = before.Status.MachineDeployments
		return fmt.Errorf("patch status.machineDeployments of NodeGroup %s: %w", ng.Name, err)
	}
	return nil
}
