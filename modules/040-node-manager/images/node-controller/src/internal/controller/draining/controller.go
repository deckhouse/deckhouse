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

package draining

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/cluster-api/util/patch"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	deckhousev1alpha1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1alpha1"
	deckhousev1alpha2 "github.com/deckhouse/node-controller/api/deckhouse.io/v1alpha2"
	nodecommon "github.com/deckhouse/node-controller/internal/common"
	"github.com/deckhouse/node-controller/internal/register"
)

func init() {
	register.RegisterController("node-draining", &corev1.Node{}, &Reconciler{})
}

const (
	bashibleSource            = "bashible"
	userSource                = "user"
	nodeOperationSourcePrefix = nodecommon.NodeOperationDrainSource + "/"

	// spotTerminationLabel is set by the cloud provider when the cloud announces that the spot
	// instance behind this node is about to be reclaimed
	// (modules/030-cloud-provider-aws/hooks/add_termination_metadata.go:37).
	spotTerminationLabel = "node.deckhouse.io/termination-in-progress"

	// evictionReportInterval is how often a drain a NodeOperation asked for passes
	// its progress and refusals on: as often as the helper retries a refused eviction.
	evictionReportInterval = 5 * time.Second
)

// Reconciler empties a node when somebody annotates it, and answers with a
// second annotation naming whoever asked. The requesters — bashible, cloud
// hooks, updateapproval, an operator — cannot evict pods themselves.
type Reconciler struct {
	register.Base

	drains *drainer
}

func (r *Reconciler) Setup(ctx context.Context, mgr ctrl.Manager) error {
	kubeClient, err := kubernetes.NewForConfig(mgr.GetConfig())
	if err != nil {
		return fmt.Errorf("create the kubernetes client: %w", err)
	}

	r.drains = newDrainer(ctx, kubeClient)
	return nil
}

func (r *Reconciler) SetupWatches(w register.Watcher) {
	w.WithEventFilter(predicate.Funcs{
		CreateFunc: func(e event.CreateEvent) bool {
			return inNodeGroup(e.Object)
		},
		DeleteFunc: func(e event.DeleteEvent) bool {
			return inNodeGroup(e.Object)
		},
		GenericFunc: func(e event.GenericEvent) bool {
			return inNodeGroup(e.Object)
		},
		UpdateFunc: func(e event.UpdateEvent) bool {
			if !inNodeGroup(e.ObjectNew) {
				return false
			}

			oldNode, ok := e.ObjectOld.(*corev1.Node)
			if !ok {
				return false
			}

			newNode, ok := e.ObjectNew.(*corev1.Node)
			if !ok {
				return false
			}

			old := stateFromNode(oldNode)
			new := stateFromNode(newNode)
			return !new.equal(old)
		},
	})

	w.WatchesRawSource(r.drains.wakeSource())
}

func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	node := &corev1.Node{}
	if err := r.Client.Get(ctx, req.NamespacedName, node); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, r.cleanupDeletedNode(ctx, req.Name)
		}
		return ctrl.Result{}, err
	}

	return r.reconcileNode(ctx, node)
}

func (r *Reconciler) reconcileNode(ctx context.Context, node *corev1.Node) (_ ctrl.Result, resErr error) {
	logger := log.FromContext(ctx).WithValues("node", node.Name)

	patchHelper, err := patch.NewHelper(node, r.Client)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to init patch helper: %w", err)
	}

	defer func() {
		// Reads the annotations this pass is about to write, so the gauge goes up
		// for a failure recorded here and for one an earlier run of this controller
		// left on the node.
		syncDrainMetric(node.Name, node.Labels[nodecommon.NodeGroupLabel], node.Annotations)

		if err := patchHelper.Patch(ctx, node); err != nil {
			resErr = errors.Join(resErr, fmt.Errorf("failed to patch Node %s: %w", node.Name, err))
		}
	}()

	state := stateFromNode(node)

	if state.requestedBy == "" {
		if err := r.cancelDrainIfExist(ctx, logger, node); err != nil {
			return ctrl.Result{}, err
		}
		// The request is gone, so the last attempt's failure no longer describes
		// anything that is still being attempted.
		clearDrainMetric(node.Name)
		delete(node.Annotations, nodecommon.DrainFailedAnnotation)
		if (state.recordedFor == userSource || strings.HasPrefix(state.recordedFor, nodeOperationSourcePrefix)) && !state.unschedulable {
			logger.Info("removing a stale drained annotation after uncordon", "source", state.recordedFor)
			delete(node.Annotations, nodecommon.DrainedAnnotation)

			state.recordedFor = ""
		}
		// A spot node whose drain is over has no reason to live: deleting its Instance releases
		// the VM. A drain still in flight wins (it is not over on this branch), so a stale drained
		// annotation cannot release the VM before this termination's eviction.
		if state.recordedFor != "" && state.spotTerminating {
			return ctrl.Result{}, r.deleteInstance(ctx, node.Name)
		}
		return ctrl.Result{}, nil
	}

	// Clear any previous drained marker before starting a new drain so callers
	// (e.g. bashible reboot wait) cannot mistake an earlier drain for this one.
	if state.recordedFor != "" {
		logger.Info("removing an existing drained annotation before a new drain", "source", state.recordedFor)
		delete(node.Annotations, nodecommon.DrainedAnnotation)
		return ctrl.Result{}, nil
	}

	// The drain's outcome decides what is written, so it is collected first.
	if finished, drainErr := r.drains.result(node.Name); finished {
		// Collecting it forgot what it told, so the operation hears the eviction is over.
		if err := r.reportEviction(ctx, node.Name, state.requestedBy); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, r.finishDrain(ctx, logger, node, state.requestedBy, drainErr)
	}

	if err := r.startDrain(ctx, logger, node, state.requestedBy); err != nil {
		return ctrl.Result{}, err
	}

	if !strings.HasPrefix(state.requestedBy, nodeOperationSourcePrefix) {
		return ctrl.Result{}, nil
	}
	// Nothing on the node changes while pods stop or an eviction is refused, so
	// the passes that tell the operation come from here.
	return ctrl.Result{RequeueAfter: evictionReportInterval}, r.reportEviction(ctx, node.Name, state.requestedBy)
}

// reportEviction tells the NodeOperation that asked for the drain how many pods
// are left and which of its evictions are refused, and that nothing is once the
// drain is collected.
func (r *Reconciler) reportEviction(ctx context.Context, nodeName, source string) error {
	uid, ofOperation := strings.CutPrefix(source, nodeOperationSourcePrefix)
	if !ofOperation {
		return nil
	}
	refusals := r.drains.refusals(nodeName, time.Now())
	progress, err := r.drains.progress(ctx, nodeName)
	if err != nil {
		return err
	}

	ops := &deckhousev1alpha1.NodeOperationList{}
	if err := r.Client.List(ctx, ops); err != nil {
		return fmt.Errorf("list NodeOperations: %w", err)
	}
	for i := range ops.Items {
		op := &ops.Items[i]
		if !askedFor(op, nodeName, types.UID(uid)) {
			continue
		}
		if err := r.setEviction(ctx, op, progress, refusals); err != nil {
			return err
		}
	}
	return nil
}

// askedFor reports whether the drain the node carries is the operation's. The
// request names the operation's lineage: its own UID, or the UID of the
// operation it was created for (lineageUID in internal/controller/nodeoperation/drain.go).
func askedFor(op *deckhousev1alpha1.NodeOperation, nodeName string, uid types.UID) bool {
	if op.Spec.NodeName != nodeName {
		return false
	}
	if op.UID == uid {
		return true
	}
	for _, owner := range op.OwnerReferences {
		if owner.UID == uid {
			return true
		}
	}
	return false
}

// setEviction writes the progress into the operation's status and the refusals
// into its EvictionBlocked condition, removing the condition when there are none.
// A finished operation keeps what it ended on.
func (r *Reconciler) setEviction(ctx context.Context, op *deckhousev1alpha1.NodeOperation, progress *deckhousev1alpha1.NodeOperationEviction, refusals []string) error {
	if op.Status.Phase == deckhousev1alpha1.NodeOperationPhaseCompleted || op.Status.Phase == deckhousev1alpha1.NodeOperationPhaseFailed {
		return nil
	}
	before := op.DeepCopy()
	op.Status.Eviction = progress
	if len(refusals) == 0 {
		meta.RemoveStatusCondition(&op.Status.Conditions, deckhousev1alpha1.NodeOperationConditionEvictionBlocked)
	} else {
		meta.SetStatusCondition(&op.Status.Conditions, metav1.Condition{
			Type:               deckhousev1alpha1.NodeOperationConditionEvictionBlocked,
			Status:             metav1.ConditionTrue,
			Reason:             "EvictionRefused",
			Message:            truncateForAnnotation(strings.Join(refusals, "; ")),
			ObservedGeneration: op.Generation,
		})
	}
	if equality.Semantic.DeepEqual(before.Status, op.Status) {
		return nil
	}
	patch := client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})
	if err := r.Client.Status().Patch(ctx, op, patch); err != nil {
		return fmt.Errorf("report the eviction to %s: %w", op.Name, err)
	}
	return nil
}

// deleteInstance removes the Instance of a reclaimed spot node. The Instance is read first so the
// steady state of an already-terminating node costs a cached read instead of a delete call on every
// kubelet heartbeat.
func (r *Reconciler) deleteInstance(ctx context.Context, name string) error {
	logger := log.FromContext(ctx)

	instance := &deckhousev1alpha2.Instance{}
	if err := r.Client.Get(ctx, types.NamespacedName{Name: name}, instance); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("get Instance %s: %w", name, err)
	}
	if instance.DeletionTimestamp != nil {
		logger.V(1).Info("skipping: Instance of the spot node is already being deleted", "instance", name)
		return nil
	}

	logger.Info("spot node drained, deleting its Instance", "instance", name)
	if err := r.Client.Delete(ctx, instance, client.PropagationPolicy(metav1.DeletePropagationBackground)); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("delete Instance %s: %w", name, err)
	}

	return nil
}

// cleanupDeletedNode stops a drain running for an object nobody can see.
func (r *Reconciler) cleanupDeletedNode(ctx context.Context, nodeName string) error {
	clearDrainMetric(nodeName)
	_, err := r.drains.cancel(ctx, nodeName)
	return err
}

// cancelDrainIfExist stops the drain when its request disappears, so a drain
// nobody asked for any more does not run to completion and record a result.
func (r *Reconciler) cancelDrainIfExist(ctx context.Context, logger logr.Logger, node *corev1.Node) error {
	cancelled, err := r.drains.cancel(ctx, node.Name)
	if err != nil {
		return err
	}
	if !cancelled {
		return nil
	}

	logger.Info("drain canceled")
	r.Recorder.Eventf(node, corev1.EventTypeNormal, "DrainCancelled",
		"drain of node %q was cancelled", node.Name)
	return nil
}

// finishDrain writes the drain's outcome onto the node. A success replaces the
// draining request with drained=<source>. A failure records the error in
// drain-failed and keeps the request, so the next reconcile retries the drain.
func (r *Reconciler) finishDrain(_ context.Context, logger logr.Logger, node *corev1.Node, source string, drainErr error) error {
	logger = logger.WithValues("source", source)

	if drainErr != nil {
		logger.Error(drainErr, "drain failed")
		r.Recorder.Eventf(node, corev1.EventTypeWarning, "DrainFailed", "drain failed: %v", drainErr)
		node.Annotations[nodecommon.DrainFailedAnnotation] = truncateForAnnotation(drainErr.Error())
		// The request stays, so the requeue starts a fresh drain.
		return drainErr
	}

	clearDrainMetric(node.Name)
	delete(node.Annotations, nodecommon.DrainFailedAnnotation)
	delete(node.Annotations, nodecommon.DrainingAnnotation)
	node.Annotations[nodecommon.DrainedAnnotation] = source
	logger.Info("drain finished")
	r.Recorder.Eventf(node, corev1.EventTypeNormal, "DrainSucceeded", "node %q drained successfully", node.Name)
	return nil
}

// truncateForAnnotation bounds what an eviction error may write to the Node. An
// error that names every unevictable pod runs to kilobytes, and all annotations
// of an object share a 256 KB budget. Only the head of such an error is read in
// practice, and the full text stays in the log and in the DrainFailed event.
//
// errors.Join gives one line per pod, and NodeStuckInDraining tells the operator
// to print this annotation, so the newlines are collapsed to spaces before the
// cut.
func truncateForAnnotation(msg string) string {
	const limit = 1024

	msg = strings.Join(strings.Fields(msg), " ")
	if len(msg) <= limit {
		return msg
	}
	// The cut can land mid-rune, and an annotation value must be valid UTF-8 to
	// serialize as JSON.
	return strings.ToValidUTF8(msg[:limit], "") + "… (truncated)"
}

// startDrain cordons the node, then starts the drain on the pass that sees
// the cordon. Not both at once: this reconcile's patch is still unsent, and
// pods must stop arriving before anything empties the node. The cordon's own
// event brings us back.
func (r *Reconciler) startDrain(ctx context.Context, logger logr.Logger, node *corev1.Node, source string) error {
	if !node.Spec.Unschedulable {
		logger.Info("cordoning node", "source", source)
		node.Spec.Unschedulable = true

		// The drain starts on the pass this reconcile's own patch brings
		// about: writing spec.unschedulable is one of the changes the watch
		// admits, so nothing has to be requeued to come back.
		return nil
	}

	timeout := nodecommon.DrainTimeout(ctx, r.Client, node.Labels[nodecommon.NodeGroupLabel])

	return r.drains.start(logger, node.Name, timeout)
}

// drainSource reads the drain request off a node, empty when nobody asked. A
// bare annotation means bashible: that is how the original hook behaved, and old
// scripts still set it.
func drainSource(node *corev1.Node, annotation string) string {
	source, ok := node.Annotations[annotation]
	if !ok {
		return ""
	}
	if source == "" {
		return bashibleSource
	}

	return source
}

func inNodeGroup(obj client.Object) bool {
	_, hasGroup := obj.GetLabels()[nodecommon.NodeGroupLabel]
	return hasGroup
}

func stateFromNode(node *corev1.Node) state {
	return state{
		requestedBy:     drainSource(node, nodecommon.DrainingAnnotation),
		recordedFor:     drainSource(node, nodecommon.DrainedAnnotation),
		unschedulable:   node.Spec.Unschedulable,
		spotTerminating: node.Labels[spotTerminationLabel] == "true",
	}
}

type state struct {
	requestedBy     string
	recordedFor     string
	unschedulable   bool
	spotTerminating bool
}

func (s state) equal(other state) bool {
	return s == other
}
