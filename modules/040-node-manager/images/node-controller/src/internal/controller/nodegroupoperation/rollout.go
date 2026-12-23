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

package nodegroupoperation

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	deckhousev1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	v1alpha1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1alpha1"
	nodecommon "github.com/deckhouse/node-controller/internal/common"
	"github.com/deckhouse/node-controller/internal/controller/nodeoperation"
)

func (r *reconciler) start(ctx context.Context, op *v1alpha1.NodeGroupOperation) (ctrl.Result, error) {
	blocker, err := r.blocker(ctx, op)
	if err != nil {
		return ctrl.Result{}, err
	}

	if blocker != "" {
		status := v1alpha1.NodeGroupOperationStatus{
			Phase:   v1alpha1.NodeGroupOperationPhasePending,
			Reason:  "WaitingForOperation",
			Message: fmt.Sprintf("NodeGroupOperation %s has priority", blocker),
		}

		return ctrl.Result{RequeueAfter: pollInterval}, r.saveStatus(ctx, op, status)
	}

	target, reason, message, err := r.preflight(ctx, op)
	if err != nil {
		return ctrl.Result{}, err
	}

	if reason != "" {
		status := v1alpha1.NodeGroupOperationStatus{}
		finish(&status, v1alpha1.NodeGroupOperationPhaseFailed, reason, message)

		return r.publish(ctx, op, status)
	}

	return r.begin(ctx, op, target)
}

func (r *reconciler) preflight(ctx context.Context, op *v1alpha1.NodeGroupOperation) (*v1alpha1.NodeOperationEngineUpgradeStatus, string, string, error) {
	group := &deckhousev1.NodeGroup{}
	if err := r.apiReader.Get(ctx, client.ObjectKey{Name: op.Spec.NodeGroup}, group); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, "NodeGroupNotFound", fmt.Sprintf("NodeGroup %s does not exist", op.Spec.NodeGroup), nil
		}

		return nil, "", "", fmt.Errorf("read NodeGroup %s: %w", op.Spec.NodeGroup, err)
	}

	if op.Spec.Type != v1alpha1.NodeOperationTypeUpgradeEngine {
		return nil, "", "", nil
	}

	if !deckhousev1.IsDeckhouseEngine(group.Spec.SystemType) {
		return nil, "UnsupportedSystemType", fmt.Sprintf("NodeGroup %s does not use Deckhouse Engine", group.Name), nil
	}

	return nodeoperation.ResolveEngineRelease(ctx, r.apiReader)
}

func (r *reconciler) begin(ctx context.Context, op *v1alpha1.NodeGroupOperation, target *v1alpha1.NodeOperationEngineUpgradeStatus) (ctrl.Result, error) {
	nodes, err := r.snapshotNodes(ctx, op.Spec.NodeGroup, target)
	if err != nil {
		return ctrl.Result{}, err
	}

	now := metav1.Now()
	status := v1alpha1.NodeGroupOperationStatus{
		Phase:     v1alpha1.NodeGroupOperationPhaseInProgress,
		StartedAt: &now,
		Nodes:     nodes,
		Summary:   summarize(nodes),
	}

	if target != nil {
		status.EngineUpgrade = &v1alpha1.NodeGroupOperationEngineUpgradeStatus{Version: target.Version}
	}

	if err := r.prepareParent(ctx, op, target, status.Summary.Pending > 0 && status.Summary.Failed == 0); err != nil {
		return ctrl.Result{}, err
	}

	switch {
	case status.Summary.Failed > 0:
		halt(&status, "NodeOperationFailed", "One or more nodes failed upgrade preconditions")
		finish(&status, v1alpha1.NodeGroupOperationPhaseFailed, status.Reason, status.Message)
	case status.Summary.Pending == 0:
		finish(&status, v1alpha1.NodeGroupOperationPhaseCompleted, "Succeeded", "")
	}

	return r.publish(ctx, op, status)
}

func (r *reconciler) prepareParent(ctx context.Context, op *v1alpha1.NodeGroupOperation, target *v1alpha1.NodeOperationEngineUpgradeStatus, hold bool) error {
	before := op.DeepCopy()

	if target != nil {
		snapshot, err := nodeoperation.EncodeEngineReleaseSnapshot(target)
		if err != nil {
			return err
		}

		if op.Annotations == nil {
			op.Annotations = make(map[string]string)
		}

		op.Annotations[v1alpha1.NodeGroupOperationEngineSnapshotAnnotation] = snapshot
	}

	addedFinalizer := hold && controllerutil.AddFinalizer(op, v1alpha1.NodeGroupOperationFinalizer)
	if !addedFinalizer && before.Annotations[v1alpha1.NodeGroupOperationEngineSnapshotAnnotation] == op.Annotations[v1alpha1.NodeGroupOperationEngineSnapshotAnnotation] {
		return nil
	}

	if err := r.Client.Patch(ctx, op, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
		return fmt.Errorf("prepare NodeGroupOperation %s: %w", op.Name, err)
	}

	return nil
}

func (r *reconciler) snapshotNodes(ctx context.Context, group string, target *v1alpha1.NodeOperationEngineUpgradeStatus) ([]v1alpha1.NodeGroupOperationNodeStatus, error) {
	list := &corev1.NodeList{}
	if err := r.apiReader.List(ctx, list, client.MatchingLabels{nodecommon.NodeGroupLabel: group}); err != nil {
		return nil, fmt.Errorf("list nodes of %s: %w", group, err)
	}

	slices.SortFunc(list.Items, func(a, b corev1.Node) int { return cmp.Compare(a.Name, b.Name) })
	nodes := make([]v1alpha1.NodeGroupOperationNodeStatus, 0, len(list.Items))

	for i := range list.Items {
		node := &list.Items[i]
		status := v1alpha1.NodeGroupOperationNodeStatus{Name: node.Name, UID: node.UID, Phase: v1alpha1.NodeGroupOperationNodePhasePending}

		if target != nil {
			if _, err := r.classify(ctx, &status, target); err != nil {
				return nil, err
			}
		}

		nodes = append(nodes, status)
	}

	return nodes, nil
}

func (r *reconciler) classify(ctx context.Context, node *v1alpha1.NodeGroupOperationNodeStatus, target *v1alpha1.NodeOperationEngineUpgradeStatus) (bool, error) {
	state, err := nodeoperation.ReadNodeEngineState(ctx, r.apiReader, node.Name)
	if err != nil {
		return false, err
	}

	if !state.NodeletReady {
		node.Phase, node.Reason = v1alpha1.NodeGroupOperationNodePhaseFailed, "NodeletNotReady"
		return false, nil
	}

	class := nodeoperation.ClassifyNodeEngine(state, target.Version, target.RootFS.Digest)
	switch class {
	case nodeoperation.EngineNodeTrialInProgress:
		node.Phase, node.Reason = v1alpha1.NodeGroupOperationNodePhaseFailed, "TrialInProgress"
	case nodeoperation.EngineNodeOutdated:
		return true, nil
	case nodeoperation.EngineNodeAlreadyUpToDate, nodeoperation.EngineNodeNewerVersion:
		node.Phase, node.Reason = v1alpha1.NodeGroupOperationNodePhaseSkipped, string(class)
	case nodeoperation.EngineNodeFailedTarget:
		node.Phase, node.Reason = v1alpha1.NodeGroupOperationNodePhaseFailed, "OSImageQuarantined"
	default:
		node.Phase, node.Reason = v1alpha1.NodeGroupOperationNodePhaseFailed, "EngineVersionUnknown"
	}

	return false, nil
}

func (r *reconciler) publish(ctx context.Context, op *v1alpha1.NodeGroupOperation, status v1alpha1.NodeGroupOperationStatus) (ctrl.Result, error) {
	if err := r.saveStatus(ctx, op, status); err != nil {
		return ctrl.Result{}, err
	}

	if terminal(op) {
		return r.retire(ctx, op)
	}

	return ctrl.Result{RequeueAfter: pollInterval}, nil
}

func finish(status *v1alpha1.NodeGroupOperationStatus, phase v1alpha1.NodeGroupOperationPhase, reason, message string) {
	now := metav1.Now()
	status.Phase, status.Reason, status.Message, status.FinishedAt = phase, reason, message, &now
}

func (r *reconciler) advance(ctx context.Context, op *v1alpha1.NodeGroupOperation) (ctrl.Result, error) {
	status := op.Status.DeepCopy()

	active, err := r.observeChildren(ctx, op, status.Nodes)
	if err != nil {
		return ctrl.Result{}, err
	}

	if !op.DeletionTimestamp.IsZero() {
		status.Summary = summarize(status.Nodes)
		if err := r.saveStatus(ctx, op, *status); err != nil {
			return ctrl.Result{}, err
		}

		if active == 0 {
			return ctrl.Result{}, r.removeFinalizer(ctx, op)
		}

		return ctrl.Result{RequeueAfter: pollInterval}, nil
	}

	status.Summary = summarize(status.Nodes)
	if status.Summary.Failed > 0 && status.Reason != "ReleaseChanged" {
		halt(status, "NodeOperationFailed", "A node operation failed")
	}

	capacity := int(ptr.Deref(op.Spec.MaxConcurrent, 1)) - active
	if status.Summary.Pending > 0 && capacity > 0 {
		started, err := r.launch(ctx, op, status, capacity)
		if err != nil {
			return ctrl.Result{}, err
		}

		active += started
	}

	status.Summary = summarize(status.Nodes)
	if status.Summary.Failed > 0 && status.Reason != "ReleaseChanged" && status.Reason != "NodeOperationFailed" {
		halt(status, "NodeOperationFailed", "One or more nodes failed")
		status.Summary = summarize(status.Nodes)
	}
	if active == 0 && status.Summary.Pending == 0 {
		if status.Summary.Failed > 0 || status.Reason == "NodeOperationFailed" || status.Reason == "ReleaseChanged" {
			finish(status, v1alpha1.NodeGroupOperationPhaseFailed, status.Reason, status.Message)
		} else {
			finish(status, v1alpha1.NodeGroupOperationPhaseCompleted, "Succeeded", "")
		}
	}

	return r.publish(ctx, op, *status)
}

func halt(status *v1alpha1.NodeGroupOperationStatus, reason, message string) {
	status.Reason, status.Message = reason, message

	for i := range status.Nodes {
		node := &status.Nodes[i]
		if node.Phase == v1alpha1.NodeGroupOperationNodePhasePending {
			node.Phase, node.Reason = v1alpha1.NodeGroupOperationNodePhaseHalted, reason
		}
	}

	status.Summary = summarize(status.Nodes)
}

func summarize(nodes []v1alpha1.NodeGroupOperationNodeStatus) *v1alpha1.NodeGroupOperationSummary {
	summary := &v1alpha1.NodeGroupOperationSummary{}
	for i := range nodes {
		summary.Total++

		switch nodes[i].Phase {
		case v1alpha1.NodeGroupOperationNodePhasePending:
			summary.Pending++
		case v1alpha1.NodeGroupOperationNodePhaseInProgress:
			summary.InProgress++
		case v1alpha1.NodeGroupOperationNodePhaseCompleted:
			summary.Completed++
		case v1alpha1.NodeGroupOperationNodePhaseSkipped:
			summary.Skipped++
		case v1alpha1.NodeGroupOperationNodePhaseFailed:
			summary.Failed++
		case v1alpha1.NodeGroupOperationNodePhaseHalted:
			summary.Halted++
		}
	}

	return summary
}
