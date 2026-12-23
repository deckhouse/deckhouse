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
	"context"
	"crypto/sha256"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1alpha1"
	nodecommon "github.com/deckhouse/node-controller/internal/common"
	"github.com/deckhouse/node-controller/internal/controller/nodeoperation"
)

func (r *reconciler) observeChildren(ctx context.Context, op *v1alpha1.NodeGroupOperation, nodes []v1alpha1.NodeGroupOperationNodeStatus) (int, error) {
	list := &v1alpha1.NodeOperationList{}
	if err := r.apiReader.List(ctx, list, client.MatchingLabels{v1alpha1.NodeGroupOperationUIDLabel: string(op.UID)}); err != nil {
		return 0, fmt.Errorf("list children of %s: %w", op.Name, err)
	}

	children := make(map[string]*v1alpha1.NodeOperation, len(list.Items))
	active := 0

	for i := range list.Items {
		child := &list.Items[i]
		if !ownedBy(child, op) {
			continue
		}

		children[child.Name] = child
		if childActive(child) {
			active++
		}
	}

	for i := range nodes {
		additional, err := r.observeNode(ctx, op, &nodes[i], children[childName(op, &nodes[i])])
		if err != nil {
			return 0, err
		}

		active += additional
	}

	return active, nil
}

func (r *reconciler) observeNode(ctx context.Context, op *v1alpha1.NodeGroupOperation, node *v1alpha1.NodeGroupOperationNodeStatus, child *v1alpha1.NodeOperation) (int, error) {
	if node.Phase != v1alpha1.NodeGroupOperationNodePhasePending && node.Phase != v1alpha1.NodeGroupOperationNodePhaseInProgress {
		return 0, nil
	}

	if child != nil {
		recordChild(node, child)
		return 0, nil
	}

	if node.Operation == "" {
		return 0, nil
	}

	child = &v1alpha1.NodeOperation{}
	if err := r.apiReader.Get(ctx, client.ObjectKey{Name: node.Operation}, child); err != nil && !apierrors.IsNotFound(err) {
		return 0, fmt.Errorf("read child %s: %w", node.Operation, err)
	}

	if !ownedBy(child, op) {
		node.Phase, node.Reason, node.Message = v1alpha1.NodeGroupOperationNodePhaseFailed, "NodeOperationMissing", "The active NodeOperation no longer exists"
		return 0, nil
	}

	recordChild(node, child)

	if childActive(child) {
		return 1, nil
	}

	return 0, nil
}

func ownedBy(child *v1alpha1.NodeOperation, op *v1alpha1.NodeGroupOperation) bool {
	owner := metav1.GetControllerOfNoCopy(child)
	return owner != nil && owner.UID == op.UID && owner.Kind == "NodeGroupOperation" && owner.APIVersion == v1alpha1.GroupVersion.String()
}

func childActive(child *v1alpha1.NodeOperation) bool {
	return child.Status.Phase != v1alpha1.NodeOperationPhaseCompleted && child.Status.Phase != v1alpha1.NodeOperationPhaseFailed
}

func recordChild(node *v1alpha1.NodeGroupOperationNodeStatus, child *v1alpha1.NodeOperation) {
	node.Operation, node.Reason, node.Message = child.Name, child.Status.Reason, child.Status.Message

	switch child.Status.Phase {
	case v1alpha1.NodeOperationPhaseCompleted:
		node.Phase = v1alpha1.NodeGroupOperationNodePhaseCompleted
	case v1alpha1.NodeOperationPhaseFailed:
		node.Phase = v1alpha1.NodeGroupOperationNodePhaseFailed
	default:
		node.Phase = v1alpha1.NodeGroupOperationNodePhaseInProgress
	}
}

func (r *reconciler) launch(ctx context.Context, op *v1alpha1.NodeGroupOperation, status *v1alpha1.NodeGroupOperationStatus, capacity int) (int, error) {
	started := 0

	for i := range status.Nodes {
		node := &status.Nodes[i]
		if node.Phase != v1alpha1.NodeGroupOperationNodePhasePending {
			continue
		}

		child, reason, err := r.launchNode(ctx, op, node)
		if err != nil {
			return started, err
		}

		switch {
		case reason == "ReleaseChanged":
			halt(status, reason, "The current Deckhouse Engine release differs from the release selected at start")

			return started, nil
		case reason == "NodeMissing":
			node.Phase, node.Reason, node.Message = v1alpha1.NodeGroupOperationNodePhaseFailed, reason, "The original node is no longer in the NodeGroup"
			halt(status, "NodeOperationFailed", node.Message)

			return started, nil
		case reason == "NodeOperationFailed":
			halt(status, reason, "A node failed upgrade preconditions")

			return started, nil
		case child != nil:
			recordChild(node, child)

			if child.Status.Phase == v1alpha1.NodeOperationPhaseFailed {
				halt(status, "NodeOperationFailed", "A node operation failed")

				return started, nil
			}

			if childActive(child) {
				started++
			}
		}

		if started >= capacity {
			break
		}
	}

	return started, nil
}

func (r *reconciler) launchNode(ctx context.Context, op *v1alpha1.NodeGroupOperation, node *v1alpha1.NodeGroupOperationNodeStatus) (*v1alpha1.NodeOperation, string, error) {
	fresh := &corev1.Node{}
	if err := r.apiReader.Get(ctx, client.ObjectKey{Name: node.Name}, fresh); err != nil && !apierrors.IsNotFound(err) {
		return nil, "", fmt.Errorf("read node %s: %w", node.Name, err)
	}

	if fresh.UID != node.UID || fresh.Labels[nodecommon.NodeGroupLabel] != op.Spec.NodeGroup {
		return nil, "NodeMissing", nil
	}

	if op.Spec.Type == v1alpha1.NodeOperationTypeUpgradeEngine {
		target, reason, err := r.checkedRelease(ctx, op)
		if err != nil || reason != "" {
			return nil, reason, err
		}

		ready, err := r.classify(ctx, node, target)
		if err != nil {
			return nil, "", err
		}
		if !ready {
			if node.Phase == v1alpha1.NodeGroupOperationNodePhaseFailed {
				return nil, "NodeOperationFailed", nil
			}
			return nil, "", nil
		}
	}

	child, err := r.createChild(ctx, op, node)

	return child, "", err
}

func (r *reconciler) checkedRelease(ctx context.Context, op *v1alpha1.NodeGroupOperation) (*v1alpha1.NodeOperationEngineUpgradeStatus, string, error) {
	target, reason, _, err := nodeoperation.ResolveEngineRelease(ctx, r.apiReader)
	if err != nil {
		return nil, "", err
	}

	if reason != "" {
		return nil, "ReleaseChanged", nil
	}

	snapshot, err := nodeoperation.EncodeEngineReleaseSnapshot(target)
	if err != nil {
		return nil, "", err
	}

	if snapshot != op.Annotations[v1alpha1.NodeGroupOperationEngineSnapshotAnnotation] {
		return nil, "ReleaseChanged", nil
	}

	return target, "", nil
}

func childName(op *v1alpha1.NodeGroupOperation, node *v1alpha1.NodeGroupOperationNodeStatus) string {
	hash := sha256.Sum256([]byte(string(op.UID) + ":" + string(node.UID)))
	prefix := strings.ReplaceAll(node.Name, ".", "-")
	prefix = strings.TrimRight(prefix[:min(len(prefix), 54)], "-")

	return fmt.Sprintf("%s-%x", prefix, hash[:4])
}

func (r *reconciler) createChild(ctx context.Context, op *v1alpha1.NodeGroupOperation, node *v1alpha1.NodeGroupOperationNodeStatus) (*v1alpha1.NodeOperation, error) {
	fresh := &v1alpha1.NodeGroupOperation{}
	if err := r.apiReader.Get(ctx, client.ObjectKeyFromObject(op), fresh); err != nil {
		return nil, client.IgnoreNotFound(err)
	}

	if fresh.UID != op.UID || fresh.ResourceVersion != op.ResourceVersion || !fresh.DeletionTimestamp.IsZero() {
		return nil, nil
	}

	owners := []metav1.OwnerReference{{
		APIVersion:         v1alpha1.GroupVersion.String(),
		Kind:               "NodeGroupOperation",
		Name:               op.Name,
		UID:                op.UID,
		Controller:         new(true),
		BlockOwnerDeletion: new(false),
	}}
	if node.UID != "" {
		owners = append(owners, metav1.OwnerReference{
			APIVersion: "v1",
			Kind:       "Node",
			Name:       node.Name,
			UID:        node.UID,
		})
	}

	child := &v1alpha1.NodeOperation{
		ObjectMeta: metav1.ObjectMeta{
			Name:            childName(op, node),
			Labels:          map[string]string{v1alpha1.NodeGroupOperationUIDLabel: string(op.UID)},
			OwnerReferences: owners,
		},
		Spec: v1alpha1.NodeOperationSpec{Type: op.Spec.Type, NodeName: node.Name, Drain: op.Spec.Drain, Cause: op.Spec.Cause},
	}

	if err := r.Client.Create(ctx, child); err != nil {
		if !apierrors.IsAlreadyExists(err) {
			return nil, fmt.Errorf("create NodeOperation %s: %w", child.Name, err)
		}

		return r.existingChild(ctx, op, child.Name)
	}

	return child, nil
}

func (r *reconciler) existingChild(ctx context.Context, op *v1alpha1.NodeGroupOperation, name string) (*v1alpha1.NodeOperation, error) {
	child := &v1alpha1.NodeOperation{}
	if err := r.apiReader.Get(ctx, client.ObjectKey{Name: name}, child); err != nil {
		return nil, fmt.Errorf("read existing NodeOperation %s: %w", name, err)
	}

	if !ownedBy(child, op) {
		return nil, fmt.Errorf("NodeOperation %s is not owned by %s", name, op.Name)
	}

	return child, nil
}
