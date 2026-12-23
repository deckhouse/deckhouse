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
	"time"

	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	v1alpha1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1alpha1"
	nodecommon "github.com/deckhouse/node-controller/internal/common"
	"github.com/deckhouse/node-controller/internal/register"
)

const pollInterval = 10 * time.Second

func init() {
	register.RegisterController("node-group-operation", &v1alpha1.NodeGroupOperation{}, &reconciler{})
}

type reconciler struct {
	register.Base
	apiReader client.Reader
}

// Queue selection and the transition to InProgress must run in the same worker.
func (r *reconciler) MaxConcurrentReconciles() int { return 1 }

func (r *reconciler) Setup(ctx context.Context, mgr ctrl.Manager) error {
	r.apiReader = mgr.GetAPIReader()

	err := mgr.GetFieldIndexer().IndexField(ctx, &v1alpha1.NodeGroupOperation{}, v1alpha1.NodeGroupOperationNodeGroupField,
		func(obj client.Object) []string {
			return []string{obj.(*v1alpha1.NodeGroupOperation).Spec.NodeGroup}
		})
	if err != nil {
		return fmt.Errorf("index NodeGroupOperations by NodeGroup: %w", err)
	}

	return nil
}

func (r *reconciler) SetupWatches(w register.Watcher) {
	w.Owns(&v1alpha1.NodeOperation{})
	w.Watches(&v1alpha1.NodeGroupOperation{}, handler.EnqueueRequestsFromMapFunc(r.waitingOperations), builder.WithPredicates(predicate.Funcs{
		CreateFunc:  func(event.CreateEvent) bool { return false },
		GenericFunc: func(event.GenericEvent) bool { return false },
		UpdateFunc: func(e event.UpdateEvent) bool {
			return !terminal(e.ObjectOld.(*v1alpha1.NodeGroupOperation)) && terminal(e.ObjectNew.(*v1alpha1.NodeGroupOperation))
		},
	}))
}

func (r *reconciler) waitingOperations(ctx context.Context, obj client.Object) []ctrl.Request {
	op := obj.(*v1alpha1.NodeGroupOperation)
	peers := &v1alpha1.NodeGroupOperationList{}

	if err := r.Client.List(ctx, peers, client.MatchingFields{v1alpha1.NodeGroupOperationNodeGroupField: op.Spec.NodeGroup}); err != nil {
		log.FromContext(ctx).Error(err, "list waiting NodeGroupOperations", "nodeGroup", op.Spec.NodeGroup)
		return nil
	}

	requests := make([]ctrl.Request, 0, len(peers.Items))
	for i := range peers.Items {
		peer := &peers.Items[i]
		if peer.UID != op.UID && queued(peer) {
			requests = append(requests, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(peer)})
		}
	}

	return requests
}

func (r *reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	op := &v1alpha1.NodeGroupOperation{}
	if err := r.apiReader.Get(ctx, req.NamespacedName, op); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	if terminal(op) {
		return r.retire(ctx, op)
	}

	if !op.DeletionTimestamp.IsZero() && !controllerutil.ContainsFinalizer(op, v1alpha1.NodeGroupOperationFinalizer) {
		return ctrl.Result{}, nil
	}

	if op.Status.Phase == v1alpha1.NodeGroupOperationPhaseInProgress || !op.DeletionTimestamp.IsZero() {
		return r.advance(ctx, op)
	}

	return r.start(ctx, op)
}

func (r *reconciler) blocker(ctx context.Context, op *v1alpha1.NodeGroupOperation) (string, error) {
	peers := &v1alpha1.NodeGroupOperationList{}
	if err := r.apiReader.List(ctx, peers, client.MatchingFields{v1alpha1.NodeGroupOperationNodeGroupField: op.Spec.NodeGroup}); err != nil {
		return "", fmt.Errorf("list NodeGroupOperations for %s: %w", op.Spec.NodeGroup, err)
	}

	first := op

	for i := range peers.Items {
		peer := &peers.Items[i]
		if queued(peer) || peer.Status.Phase == v1alpha1.NodeGroupOperationPhaseInProgress {
			if precedes(peer, first) {
				first = peer
			}
		}
	}

	if first.UID == op.UID {
		return "", nil
	}

	return first.Name, nil
}

func precedes(a, b *v1alpha1.NodeGroupOperation) bool {
	aActive := a.Status.Phase == v1alpha1.NodeGroupOperationPhaseInProgress
	bActive := b.Status.Phase == v1alpha1.NodeGroupOperationPhaseInProgress

	if aActive != bActive {
		return aActive
	}

	return cmp.Or(a.CreationTimestamp.Time.Compare(b.CreationTimestamp.Time), cmp.Compare(a.Name, b.Name)) < 0
}

func queued(op *v1alpha1.NodeGroupOperation) bool {
	return op.DeletionTimestamp.IsZero() && (op.Status.Phase == "" || op.Status.Phase == v1alpha1.NodeGroupOperationPhasePending)
}

func terminal(op *v1alpha1.NodeGroupOperation) bool {
	return op.Status.Phase == v1alpha1.NodeGroupOperationPhaseCompleted || op.Status.Phase == v1alpha1.NodeGroupOperationPhaseFailed
}

func (r *reconciler) saveStatus(ctx context.Context, op *v1alpha1.NodeGroupOperation, status v1alpha1.NodeGroupOperationStatus) error {
	if equality.Semantic.DeepEqual(op.Status, status) {
		return nil
	}

	before := op.DeepCopy()
	op.Status = status

	if err := r.Client.Status().Patch(ctx, op, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
		return fmt.Errorf("update NodeGroupOperation %s status: %w", op.Name, err)
	}

	return nil
}

func (r *reconciler) removeFinalizer(ctx context.Context, op *v1alpha1.NodeGroupOperation) error {
	before := op.DeepCopy()
	if !controllerutil.RemoveFinalizer(op, v1alpha1.NodeGroupOperationFinalizer) {
		return nil
	}

	if err := r.Client.Patch(ctx, op, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("release NodeGroupOperation %s: %w", op.Name, err)
	}

	return nil
}

func (r *reconciler) retire(ctx context.Context, op *v1alpha1.NodeGroupOperation) (ctrl.Result, error) {
	if err := r.removeFinalizer(ctx, op); err != nil || !op.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, err
	}

	if op.Status.FinishedAt == nil {
		status := *op.Status.DeepCopy()
		now := metav1.Now()
		status.FinishedAt = &now

		if err := r.saveStatus(ctx, op, status); err != nil {
			return ctrl.Result{}, err
		}
	}

	if remaining := nodecommon.NodeOperationRetention - time.Since(op.Status.FinishedAt.Time); remaining > 0 {
		return ctrl.Result{RequeueAfter: remaining}, nil
	}

	if err := r.Client.Delete(ctx, op, client.Preconditions{UID: &op.UID}); client.IgnoreNotFound(err) != nil {
		return ctrl.Result{}, fmt.Errorf("collect NodeGroupOperation %s: %w", op.Name, err)
	}

	return ctrl.Result{}, nil
}
