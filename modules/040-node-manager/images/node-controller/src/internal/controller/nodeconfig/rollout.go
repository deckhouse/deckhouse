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

package nodeconfig

import (
	"context"
	"fmt"
	"maps"
	"slices"

	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	internalv1alpha1 "github.com/deckhouse/node-controller/api/internal.deckhouse.io/v1alpha1"
	nodecommon "github.com/deckhouse/node-controller/internal/common"
	ua "github.com/deckhouse/node-controller/internal/controller/updateapproval/common"
)

// nodeConfigRolloutInputsChanged reports whether a NodeConfig update touched
// anything a pass reads: Generation stands in for the spec (status subresource),
// the rest affects the render, the rollout gate, or ownership.
func nodeConfigRolloutInputsChanged(before, after client.Object) bool {
	oldConfig, okOld := before.(*internalv1alpha1.NodeConfig)
	newConfig, okNew := after.(*internalv1alpha1.NodeConfig)
	if !okOld || !okNew {
		return true
	}
	if oldConfig.Generation != newConfig.Generation ||
		oldConfig.Status.AppliedGeneration != newConfig.Status.AppliedGeneration {
		return true
	}
	if (oldConfig.DeletionTimestamp == nil) != (newConfig.DeletionTimestamp == nil) {
		return true
	}
	if !maps.Equal(oldConfig.Labels, newConfig.Labels) ||
		!slices.EqualFunc(oldConfig.OwnerReferences, newConfig.OwnerReferences, ownerRefEqual) {
		return true
	}
	// nerOutcomes counts the extension states and digests off this list, and a node
	// can change one without touching a condition or the applied generation: the event
	// has to come from the same object the count is read from.
	if !slices.Equal(oldConfig.Status.Extensions, newConfig.Status.Extensions) {
		return true
	}
	if !slices.Equal(oldConfig.Status.KernelModules, newConfig.Status.KernelModules) ||
		!slices.Equal(oldConfig.Status.Sysctl, newConfig.Status.Sysctl) ||
		!slices.Equal(oldConfig.Status.Mounts, newConfig.Status.Mounts) ||
		!agentCapabilitiesEqual(oldConfig.Status.Agent, newConfig.Status.Agent) ||
		!networkInterfacesStatusEqual(oldConfig.Status.Network, newConfig.Status.Network) {
		return true
	}
	// nsprOutcomes counts the static pod states and digests off this list, and it is
	// the only source of those counts: a retry that wrote the manifest moves
	// nothing else on the object.
	if !slices.EqualFunc(oldConfig.Status.StaticPods, newConfig.Status.StaticPods, staticPodStatusEqual) {
		return true
	}
	if osImageStatusChanged(oldConfig.Status.OSImage, newConfig.Status.OSImage) {
		return true
	}

	_, oldRefused := configRefused(oldConfig, []string{"Rejected"})
	_, newRefused := configRefused(newConfig, []string{"Rejected"})
	if oldRefused != newRefused {
		return true
	}

	return !conditionEqual(oldConfig.Status.Conditions, newConfig.Status.Conditions, internalv1alpha1.NodeConfigConditionTypeConfigurationApplied) ||
		!conditionEqual(oldConfig.Status.Conditions, newConfig.Status.Conditions, internalv1alpha1.NodeConfigConditionTypeDisruptionApproved)
}

func osImageStatusChanged(a, b *internalv1alpha1.OSImageStatus) bool {
	if a == nil || b == nil {
		return a != b
	}

	return a.Digest != b.Digest || a.RootHash != b.RootHash || a.TrialDigest != b.TrialDigest
}

func agentCapabilitiesEqual(a, b *internalv1alpha1.AgentStatus) bool {
	var ca, cb []string
	if a != nil {
		ca = a.Capabilities
	}
	if b != nil {
		cb = b.Capabilities
	}
	return slices.Equal(ca, cb)
}

func networkInterfacesStatusEqual(a, b *internalv1alpha1.NetworkStatus) bool {
	var ia, ib []internalv1alpha1.NetworkInterfaceStatus
	if a != nil {
		ia = a.Interfaces
	}
	if b != nil {
		ib = b.Interfaces
	}
	return slices.Equal(ia, ib)
}

// staticPodStatusEqual compares the fields a pass reads: the state and manifest
// digest the counts are made of, and the reason and message the status republishes.
func staticPodStatusEqual(a, b internalv1alpha1.StaticPodStatus) bool {
	if a.Name != b.Name || a.ManifestDigest != b.ManifestDigest {
		return false
	}
	return a.State == b.State && a.Reason == b.Reason && a.Message == b.Message
}

func ownerRefEqual(a, b metav1.OwnerReference) bool {
	if a.UID != b.UID {
		return false
	}
	return a.Name == b.Name && a.Kind == b.Kind
}

// conditionEqual compares one condition across two status lists by the two
// fields the rollout gate tests it on.
func conditionEqual(before, after []metav1.Condition, name string) bool {
	oldCondition := meta.FindStatusCondition(before, name)
	newCondition := meta.FindStatusCondition(after, name)
	if oldCondition == nil || newCondition == nil {
		return oldCondition == newCondition
	}
	return oldCondition.Status == newCondition.Status &&
		oldCondition.ObservedGeneration == newCondition.ObservedGeneration
}

// rolloutBudget is how many more nodes of one group may be handed a new spec.
// Like bashible's update-approval, it counts grants and not health: a node
// broken on a spec nobody publishes any more is not mid-rollout.
type rolloutBudget struct {
	concurrency int
	// updating holds the nodes of the group that are mid-update: those carrying
	// the published spec unproven when the group was read, plus the ones this
	// pass has handed a new spec to since.
	updating map[string]struct{}
}

// hasSlot answers whether a node may be handed a new spec now. A mid-update
// node keeps its slot, but only while the group is within budget: silent nodes
// look "already updating" too, and grandfathering them opened the gate widest.
func (b *rolloutBudget) hasSlot(nodeName string) bool {
	if _, mid := b.updating[nodeName]; mid {
		return len(b.updating) <= b.concurrency
	}
	return len(b.updating) < b.concurrency
}

// holders names the slot holders, sorted: an operator comparing two log lines
// must not see the same group reshuffled.
func (b *rolloutBudget) holders() []string {
	return slices.Sorted(maps.Keys(b.updating))
}

// spend makes the nodes rendered after this one in the same pass see it as
// updating.
func (b *rolloutBudget) spend(nodeName string) {
	b.updating[nodeName] = struct{}{}
}

// rolloutBudget reads a group's remaining budget, once per group per pass. The
// listing goes straight to the API server — a cached list would judge every node
// against "nothing updating". Counting this pass's own writes keeps it accurate.
func (r *Reconciler) rolloutBudget(ctx context.Context, ng *v1.NodeGroup, p *pass) (*rolloutBudget, error) {
	if budget, ok := p.rollouts[ng.Name]; ok {
		return budget, nil
	}

	configs := &internalv1alpha1.NodeConfigList{}
	if err := r.sources.Reader.List(ctx, configs, client.MatchingLabels{nodecommon.NodeGroupLabel: ng.Name}); err != nil {
		return nil, fmt.Errorf("list NodeConfigs of %s: %w", ng.Name, err)
	}

	// Every group lists its Nodes: a bashible node's document depends on its labels too,
	// through the requests that select by them.
	nodes := &corev1.NodeList{}
	if err := r.sources.Reader.List(ctx, nodes, client.MatchingLabels{nodecommon.NodeGroupLabel: ng.Name}); err != nil {
		return nil, fmt.Errorf("list Nodes of %s: %w", ng.Name, err)
	}
	existing := make(map[string]*internalv1alpha1.NodeConfig, len(configs.Items))
	for i := range configs.Items {
		existing[configs.Items[i].Name] = &configs.Items[i]
	}
	// The same render apply() gives the node, so a node that already carries what
	// the cluster publishes is not mistaken for one left behind. The inputs are
	// memoised in the pass, so this reads nothing more.
	desired := make(map[string]internalv1alpha1.NodeSpec, len(nodes.Items))
	for i := range nodes.Items {
		spec, err := r.renderNode(ctx, ng, &nodes.Items[i], existing[nodes.Items[i].Name], p)
		if err != nil {
			return nil, fmt.Errorf("render the NodeConfig of %s: %w", nodes.Items[i].Name, err)
		}
		desired[nodes.Items[i].Name] = spec
	}

	updating := membersOfUpdating(configs.Items, desired, ng)
	if !IsMutable(ng) {
		for i := range configs.Items {
			nc := &configs.Items[i]
			if _, ok := desired[nc.Name]; !ok || applied(nc) || !holdsSlot(nc, false) {
				continue
			}

			if _, already := updating[nc.Name]; already {
				continue
			}

			active, err := r.hasActiveApprovedDisruption(ctx, nc)
			if err != nil {
				return nil, err
			}

			if active {
				updating[nc.Name] = struct{}{}
			}
		}
	}

	budget := &rolloutBudget{
		concurrency: groupConcurrency(ng, len(nodes.Items)),
		updating:    updating,
	}
	p.rollouts[ng.Name] = budget
	return budget, nil
}

// membersOfUpdating names the nodes carrying the spec the cluster publishes
// now, unproven. A node stuck on an older spec is broken, not mid-rollout, and
// counting it locks the cure out of a group that is already broken.
func membersOfUpdating(configs []internalv1alpha1.NodeConfig,
	desired map[string]internalv1alpha1.NodeSpec, ng *v1.NodeGroup) map[string]struct{} {
	mutable, ownNTP := IsMutable(ng), ownsNTP(ng)
	updating := make(map[string]struct{})
	for i := range configs {
		nc := &configs[i]
		want, ok := desired[nc.Name]
		if !ok {
			continue
		}
		if applied(nc) {
			continue
		}
		if !holdsSlot(nc, mutable) {
			continue
		}
		// The comparison apply() makes: a node keeping what it booted with is not
		// drift, and reading it as drift would free a slot the node is holding.
		if !apiequality.Semantic.DeepEqual(withoutMachineFields(nc.Spec, ownNTP), withoutMachineFields(want, ownNTP)) {
			continue
		}
		updating[nc.Name] = struct{}{}
	}
	return updating
}

// holdsSlot reports whether an unapplied document counts against the group's budget.
// bashible installs a node's agent later, under the group's own update approval, so on
// its groups a document no agent has reported on holds nothing; an Engine node's does.
func holdsSlot(nc *internalv1alpha1.NodeConfig, mutable bool) bool {
	if !mutable {
		return true
	}
	if nc.Status.ObservedGeneration != 0 || nc.Status.AppliedGeneration != 0 {
		return true
	}
	return len(nc.Status.Conditions) > 0
}

// applied reports whether the node has finished reconciling the spec it was
// given. A node that has not reported back yet counts as still updating, so a
// silent agent holds the rollout rather than letting it run ahead.
func applied(nc *internalv1alpha1.NodeConfig) bool {
	// A node waiting for permission to interrupt itself has not applied
	// anything; counting it as done would free the slot and walk the change
	// through the whole group while every node sits waiting.
	if disruptionRequested(nc) {
		return false
	}
	// AppliedGeneration, not ObservedGeneration: a held node has observed the
	// current generation but still runs the previous one. What frees a slot is
	// the node actually running the published config.
	if nc.Status.AppliedGeneration != nc.Generation {
		return false
	}
	// ConfigurationApplied, not phase == Ready: a rolled-back or half-applied
	// spec rightly holds the rollout, but phase is Degraded for ANY unhealthy
	// subsystem, and an unrelated fault must not freeze the group forever.
	cond := meta.FindStatusCondition(nc.Status.Conditions, internalv1alpha1.NodeConfigConditionTypeConfigurationApplied)
	if cond == nil || cond.Status != metav1.ConditionTrue {
		return false
	}
	return cond.ObservedGeneration == nc.Generation
}

// groupConcurrency is how many nodes of the group may be updated at once. The
// floor is this controller's: maxConcurrent takes any integer, and the shared
// helper clamps its percentage branch only, so 0 froze the group for good.
func groupConcurrency(ng *v1.NodeGroup, totalNodes int) int {
	return max(ua.CalculateConcurrency(maxConcurrent(ng), totalNodes), 1)
}

func maxConcurrent(ng *v1.NodeGroup) *intstr.IntOrString {
	if ng.Spec.Update == nil {
		return nil
	}
	return ng.Spec.Update.MaxConcurrent
}
