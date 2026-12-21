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

package controller

import (
	"context"
	"errors"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/cluster-api/util"
	"sigs.k8s.io/cluster-api/util/annotations"
	"sigs.k8s.io/cluster-api/util/conditions"
	"sigs.k8s.io/cluster-api/util/patch"
	ctrl "sigs.k8s.io/controller-runtime"
	k8sClient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	deckhousev1 "caps-controller-manager/api/deckhouse.io/v1alpha2"
	infrav1 "caps-controller-manager/api/infrastructure/v1alpha1"
	"caps-controller-manager/internal/client"
	"caps-controller-manager/internal/event"
	"caps-controller-manager/internal/pool"
)

// adoptionStartedAnnotation stores the RFC3339 timestamp of the moment the StaticMachine first
// started resolving adoption for its StaticInstance. It anchors the adoption timeout: waiting
// for an external factor (an unready Node, a Node being deleted) must not consume a budget
// counted from machine creation, otherwise a Node that becomes adoptable after a long wait
// would fail adoption immediately.
const adoptionStartedAnnotation = "staticmachines.infrastructure.cluster.x-k8s.io/adoption-started-at"

// adoptionDeadline returns the moment adoption must finish by, anchored to the first adoption
// attempt: the first call records the start, later calls count the remaining budget from it.
func adoptionDeadline(staticMachine *infrav1.StaticMachine) time.Time {
	if started := staticMachine.Annotations[adoptionStartedAnnotation]; started != "" {
		if t, err := time.Parse(time.RFC3339, started); err == nil {
			return t.Add(DefaultStaticInstanceAdoptTimeout)
		}
	}

	if staticMachine.Annotations == nil {
		staticMachine.Annotations = make(map[string]string)
	}
	staticMachine.Annotations[adoptionStartedAnnotation] = metav1.Now().Format(time.RFC3339)

	return time.Now().Add(DefaultStaticInstanceAdoptTimeout)
}

const (
	DefaultStaticInstanceBootstrapTimeout = 20 * time.Minute
	DefaultStaticInstanceCleanupTimeout   = 10 * time.Minute
	DefaultStaticInstanceAdoptTimeout     = 5 * time.Minute
	RequeueForStaticInstancePending       = 10 * time.Second
	RequeueForStaticInstanceCleaning      = 30 * time.Second
	RequeueForStaticMachineDeleting       = 5 * time.Second
)

var ErrStaticInstanceCleanupTimedOut = errors.New("timed out waiting for StaticInstance to clean up")
var ErrStaticMachineBootstrapTimedOut = errors.New("timed out waiting for StaticInstance to bootstrap")
var ErrStaticMachineAdoptTimedOut = errors.New("timed out waiting for StaticInstance to adopt")

// StaticMachineReconciler reconciles a StaticMachine object
type StaticMachineReconciler struct {
	k8sClient.Client
	Scheme     *runtime.Scheme
	Config     *rest.Config
	HostClient *client.Client
	Recorder   *event.Recorder
}

// +kubebuilder:rbac:groups=infrastructure.cluster.x-k8s.io,resources=staticmachines,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=infrastructure.cluster.x-k8s.io,resources=staticmachines/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=infrastructure.cluster.x-k8s.io,resources=staticmachines/finalizers,verbs=update
// +kubebuilder:rbac:groups=cluster.x-k8s.io,resources=machines,verbs=get;list;watch;update;patch;delete
// +kubebuilder:rbac:groups=cluster.x-k8s.io,resources=machines/status,verbs=get;update;patch

// +kubebuilder:rbac:groups=core,resources=nodes,verbs=get;list;watch;patch
// +kubebuilder:rbac:groups=core,resources=secrets,verbs=get;list;watch

// +kubebuilder:rbac:groups=deckhouse.io,resources=nodegroups,verbs=get;list;watch
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create

// Reconcile is part of the main kubernetes reconciliation loop which aims to
// move the current state of the cluster closer to the desired state.
// TODO(user): Modify the Reconcile function to compare the state specified by
// the StaticMachine object against the actual cluster state, and then
// perform operations to make the cluster state reflect the state specified by
// the user.
//
// For more details, check Reconcile and its Result here:
// - https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.15.0/pkg/reconcile
//
//nolint:nonamedreturns
func (r *StaticMachineReconciler) Reconcile(ctx context.Context, req ctrl.Request) (res ctrl.Result, resErr error) {
	logger := ctrl.LoggerFrom(ctx)
	logger.Info("Reconciling StaticMachine")

	staticMachine := &infrav1.StaticMachine{}
	if err := r.Get(ctx, req.NamespacedName, staticMachine); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("failed to get StaticMachine: %w", err)
	}

	staticMachinePatchHelper, err := patch.NewHelper(staticMachine, r.Client)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to create staticMachine patch helper: %w", err)
	}

	// Must run after NewHelper (which snapshots the object) so the dropped legacy conditions
	// turn into Remove operations in the conditions patch.
	staticMachine.SanitizeLegacyConditions()

	defer func() {
		if err := patchStaticMachine(ctx, staticMachinePatchHelper, staticMachine); err != nil {
			resErr = errors.Join(resErr, fmt.Errorf("failed to patch staticMachine: %w", err))
		}
	}()

	machine, err := util.GetOwnerMachine(ctx, r.Client, staticMachine.ObjectMeta)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to get Machine: %w", err)
	}
	if machine == nil {
		logger.Info("Machine Controller has not yet set OwnerRef. Won't reconcile")
		return ctrl.Result{}, nil
	}

	machinePatchHelper, err := patch.NewHelper(machine, r.Client)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to create Machine patch helper: %w", err)
	}

	defer func() {
		if err := machinePatchHelper.Patch(ctx, machine); err != nil {
			resErr = errors.Join(resErr, fmt.Errorf("failed to patch Machine: %w", err))
		}
	}()

	logger = logger.WithValues("machine", machine.Name)
	ctx = ctrl.LoggerInto(ctx, logger)

	nodeGroupLabel, ok := machine.Labels["node-group"]
	if !ok {
		machine.Labels["node-group"] = staticMachine.Labels["node-group"]
	} else if nodeGroupLabel != staticMachine.Labels["node-group"] {
		logger.Info("'node-group' label in StaticMachine and Machine are different. Won't reconcile")
		return ctrl.Result{}, nil
	}

	cluster, err := util.GetClusterFromMetadata(ctx, r.Client, staticMachine.ObjectMeta)
	if err != nil {
		logger.Info("Machine is missing cluster label or cluster does not exist. Won't reconcile")
		return ctrl.Result{}, nil
	}

	instances := &deckhousev1.StaticInstanceList{}
	uidSelector := fields.OneTermEqualSelector("status.machineRef.uid", string(staticMachine.UID))
	if err = r.List(
		ctx,
		instances,
		k8sClient.MatchingFieldsSelector{Selector: uidSelector},
	); err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to find StaticInstance by static machine uid %s: %w", string(staticMachine.UID), err)
	}

	var staticInstance *deckhousev1.StaticInstance
	if len(instances.Items) != 0 {
		staticInstance = &instances.Items[0]
		logger = logger.WithValues("staticInstance", staticInstance.Name)
		ctx = ctrl.LoggerInto(ctx, logger)

		staticInstancePatchHelper, err := patch.NewHelper(staticInstance, r.Client)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to create StaticInstance patch helper: %w", err)
		}

		// Must run after NewHelper: the sanitized conditions have to reach the patch as a
		// removal, otherwise one legacy entry keeps rejecting every status write.
		staticInstance.SanitizeLegacyConditions()

		defer func() {
			if err := patchStaticInstance(ctx, staticInstancePatchHelper, staticInstance); err != nil {
				resErr = errors.Join(resErr, fmt.Errorf("failed to patch StaticInstance: %w", err))
			}
		}()
	}

	// Return early if the object or Cluster is paused
	if annotations.IsPaused(cluster, staticMachine) {
		logger.Info("StaticMachine or linked Cluster is marked as paused. Won't reconcile")

		if staticInstance != nil {
			// set paused annotation
			desired := map[string]string{
				clusterv1.PausedAnnotation: "",
			}
			annotations.AddAnnotations(staticInstance, desired)
		}

		conditions.Set(staticMachine, metav1.Condition{
			Type:               infrav1.StaticMachineStaticInstanceReadyCondition,
			Reason:             infrav1.ClusterOrResourcePausedReason,
			Status:             metav1.ConditionFalse,
			Message:            "StaticMachine is paused",
			LastTransitionTime: metav1.Now(),
		})
		return ctrl.Result{}, nil
	}

	if staticInstance != nil {
		delete(staticInstance.Annotations, clusterv1.PausedAnnotation)
	}

	// Handle deleted machines
	if !staticMachine.ObjectMeta.DeletionTimestamp.IsZero() {
		logger.Info("Reconciling delete StaticMachine")
		if staticInstance != nil {
			return r.cleanup(ctx, machine, staticMachine, staticInstance)
		}
		controllerutil.RemoveFinalizer(staticMachine, infrav1.MachineFinalizer)
		return ctrl.Result{}, nil
	}

	return r.reconcileNormal(ctx, cluster, machine, staticMachine, staticInstance)
}

//nolint:nonamedreturns
func (r *StaticMachineReconciler) reconcileNormal(
	ctx context.Context,
	cluster *clusterv1.Cluster,
	machine *clusterv1.Machine,
	staticMachine *infrav1.StaticMachine,
	staticInstance *deckhousev1.StaticInstance,
) (res ctrl.Result, resErr error) {
	logger := ctrl.LoggerFrom(ctx)
	if staticMachine.Status.FailureReason != nil || staticMachine.Status.FailureMessage != nil {
		logger.Info("StaticMachine has failed, will not reconcile. See StaticMachine status for details.")
		return ctrl.Result{}, nil
	}

	// If the StaticMachine is not under finalizer yet, set it now.
	if controllerutil.AddFinalizer(staticMachine, infrav1.MachineFinalizer) {
		return ctrl.Result{}, nil
	}

	if !conditions.IsTrue(cluster, clusterv1.InfrastructureReadyCondition) {
		logger.Info("Cluster infrastructure is not ready yet, requeuing")
		conditions.Set(staticMachine, metav1.Condition{
			Type:               infrav1.StaticMachineStaticInstanceReadyCondition,
			Reason:             infrav1.StaticMachineWaitingForClusterInfrastructureReason,
			Status:             metav1.ConditionFalse,
			Message:            "Cluster infrastructure is not ready yet",
			LastTransitionTime: metav1.Now(),
		})
		return ctrl.Result{RequeueAfter: RequeueForStaticInstancePending}, nil
	}

	if machine.Spec.Bootstrap.DataSecretName == nil {
		logger.Info("Bootstrap Data Secret not available yet, requeuing")
		conditions.Set(staticMachine, metav1.Condition{
			Type:               infrav1.StaticMachineStaticInstanceReadyCondition,
			Reason:             infrav1.StaticMachineWaitingForBootstrapDataSecretReason,
			Status:             metav1.ConditionFalse,
			Message:            "Bootstrap Data Secret not available yet",
			LastTransitionTime: metav1.Now(),
		})
		return ctrl.Result{RequeueAfter: RequeueForStaticInstancePending}, nil
	}

	if staticInstance != nil {
		return r.reconcileStaticInstancePhase(ctx, machine, staticMachine, staticInstance)
	}

	// If there is not yet a StaticInstance for this StaticMachine,
	// then pick one from the static instance pool
	newStaticInstance, err := pool.NewStaticInstancePool(r.Client, r.Config, r.Recorder).PickStaticInstance(ctx, staticMachine)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to pick StaticInstance: %w", err)
	}
	if newStaticInstance == nil {
		logger.Info("No pending StaticInstance available, requeuing")
		r.Recorder.SendWarningEvent(staticMachine, staticMachine.Labels["node-group"], "StaticInstanceSelectionFailed", "No available StaticInstance")
		conditions.Set(staticMachine, metav1.Condition{
			Type:               infrav1.StaticMachineStaticInstanceReadyCondition,
			Reason:             infrav1.StaticMachineStaticInstancesUnavailableReason,
			Status:             metav1.ConditionFalse,
			Message:            "No available StaticInstance",
			LastTransitionTime: metav1.Now(),
		})
		return ctrl.Result{RequeueAfter: RequeueForStaticInstancePending}, nil
	}

	logger = logger.WithValues("staticInstance", newStaticInstance.Name)
	ctx = ctrl.LoggerInto(ctx, logger)

	staticInstancePatchHelper, err := patch.NewHelper(newStaticInstance, r.Client)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to create StaticInstance patch helper: %w", err)
	}

	// Must run after NewHelper: the sanitized conditions have to reach the patch as a removal,
	// otherwise one legacy entry keeps rejecting every status write.
	newStaticInstance.SanitizeLegacyConditions()

	defer func() {
		if err := patchStaticInstance(ctx, staticInstancePatchHelper, newStaticInstance); err != nil {
			resErr = errors.Join(resErr, fmt.Errorf("failed to patch StaticInstance: %w", err))
		}
	}()

	r.Recorder.SendNormalEvent(newStaticInstance, staticMachine.Labels["node-group"], "StaticInstanceAttachSucceeded", fmt.Sprintf("Attached to StaticMachine %s", staticMachine.Name))
	r.Recorder.SendNormalEvent(staticMachine, staticMachine.Labels["node-group"], "StaticInstanceAttachSucceeded", fmt.Sprintf("Attached StaticInstance %s", newStaticInstance.Name))

	decision, err := newStaticInstance.ResolveAdoption(ctx, r.Client, staticMachine.Labels["node-group"])
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to resolve StaticInstance adoption: %w", err)
	}
	// The adoption budget applies on this path too: an instance whose Node stays NotReady is
	// never reserved (postponeAdoption leaves it pending without machineRef), so every reconcile
	// re-enters this attach path instead of reconcileStaticInstancePhase, and the deadline must
	// still fail the machine here rather than let the postpone loop run forever.
	if err := r.failExpiredAdoption(staticMachine, newStaticInstance, decision); err != nil {
		return ctrl.Result{}, err
	}

	switch decision.Action {
	case deckhousev1.AdoptActionAdopt:
		return r.HostClient.AdoptStaticInstance(ctx, newStaticInstance, staticMachine, machine)
	case deckhousev1.AdoptActionWait, deckhousev1.AdoptActionReject:
		return r.postponeAdoption(ctx, staticMachine, newStaticInstance, decision), nil
	}

	return r.HostClient.Bootstrap(ctx, newStaticInstance, staticMachine, machine)
}

func (r *StaticMachineReconciler) cleanup(ctx context.Context, machine *clusterv1.Machine, staticMachine *infrav1.StaticMachine, staticInstance *deckhousev1.StaticInstance) (ctrl.Result, error) {
	phase := staticInstance.GetPhase()

	logger := ctrl.LoggerFrom(ctx)
	logger.Info("StaticInstance is cleaning", "phase", phase)

	// Delete flow might observe an inconsistent state where phase is Pending (or empty),
	// but refs are still set. Normalize it and allow StaticMachine deletion to proceed.
	if phase == deckhousev1.StaticInstanceStatusCurrentStatusPhasePending {
		if staticInstance.Status.MachineRef != nil || staticInstance.Status.NodeRef != nil || staticInstance.Status.CurrentStatus != nil {
			staticInstance.ToPending()
		}
		return ctrl.Result{RequeueAfter: RequeueForStaticMachineDeleting}, nil
	}

	// A StaticMachine that never got a ProviderID never ran anything on the host: the id is
	// assigned in setStaticInstancePhaseToBootstrapping only after both the TCP and the ssh
	// check pass, and the bootstrap script is spawned only for a non-empty ProviderID. The
	// remote cleanup script would `rm -rf /var/lib/bashible` and reboot such a host, so skip
	// it and hand the instance back to the pool instead.
	if staticMachine.Spec.ProviderID == "" && staticInstance.Status.NodeRef == nil {
		logger.Info("StaticMachine never reached the host, skipping remote cleanup")
		staticInstance.ToPending()
		return ctrl.Result{RequeueAfter: RequeueForStaticMachineDeleting}, nil
	}

	if phase != deckhousev1.StaticInstanceStatusCurrentStatusPhaseCleaning && staticInstance.Status.NodeRef != nil {
		staticMachine.Status.Ready = false
		staticMachine.Status.Initialization.Provisioned = ptr.To(false)

		// Cluster API controller is a raceful service. We must fix bug https://github.com/kubernetes-sigs/cluster-api/issues/7237.
		if machine.Status.NodeRef.Name == "" {
			machine.Status.NodeRef.Name = staticInstance.Status.NodeRef.Name
		}

		if machine.Annotations == nil {
			machine.Annotations = make(map[string]string)
		}

		if machine.Annotations[clusterv1.PreTerminateDeleteHookAnnotationPrefix] != "true" {
			machine.Annotations[clusterv1.PreTerminateDeleteHookAnnotationPrefix] = "true"
		}

		cond := conditions.Get(machine, clusterv1.DeletingCondition)
		if cond != nil && cond.Status == metav1.ConditionTrue {
			if err := r.HostClient.Cleanup(ctx, staticInstance, staticMachine, machine); err != nil {
				return ctrl.Result{}, fmt.Errorf("failed to cleanup StaticInstance: %w", err)
			}
			delete(machine.Annotations, clusterv1.PreTerminateDeleteHookAnnotationPrefix)
		}
		return ctrl.Result{RequeueAfter: RequeueForStaticMachineDeleting}, nil
	}

	if phase == deckhousev1.StaticInstanceStatusCurrentStatusPhaseCleaning &&
		time.Since(staticInstance.Status.CurrentStatus.LastUpdateTime.Time) > DefaultStaticInstanceCleanupTimeout {
		logger.Error(ErrStaticInstanceCleanupTimedOut, "")
		r.Recorder.SendWarningEvent(staticInstance, staticMachine.Labels["node-group"], "StaticInstanceCleanupTimeoutReached", "Timed out waiting for StaticInstance to clean up")

		staticMachine.Status.FailureReason = ptr.To("DeleteError")
		staticMachine.Status.FailureMessage = ptr.To(ErrStaticInstanceCleanupTimedOut.Error())

		staticInstance.ToPending()
		return ctrl.Result{RequeueAfter: RequeueForStaticMachineDeleting}, nil
	}

	err := r.HostClient.Cleanup(ctx, staticInstance, staticMachine, machine)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to cleanup StaticInstance: %w", err)
	}

	return ctrl.Result{RequeueAfter: RequeueForStaticInstanceCleaning}, nil
}

func (r *StaticMachineReconciler) reconcileStaticInstancePhase(ctx context.Context,
	machine *clusterv1.Machine,
	staticMachine *infrav1.StaticMachine,
	staticInstance *deckhousev1.StaticInstance) (ctrl.Result, error) {
	logger := ctrl.LoggerFrom(ctx)

	switch staticInstance.GetPhase() {
	case deckhousev1.StaticInstanceStatusCurrentStatusPhasePending:
		decision, err := staticInstance.ResolveAdoption(ctx, r.Client, staticMachine.Labels["node-group"])
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to resolve StaticInstance adoption: %w", err)
		}

		if err := r.failExpiredAdoption(staticMachine, staticInstance, decision); err != nil {
			return ctrl.Result{}, err
		}

		switch decision.Action {
		case deckhousev1.AdoptActionBootstrap:
			logger.Info("StaticInstance does not request adoption, won't reconcile")
			return ctrl.Result{}, nil
		case deckhousev1.AdoptActionWait, deckhousev1.AdoptActionReject:
			return r.postponeAdoption(ctx, staticMachine, staticInstance, decision), nil
		}

		logger.Info("StaticInstance is adopting")
		r.setStaticMachineReadyCondition(staticMachine, metav1.ConditionFalse,
			"StaticInstance is waiting for adoption")

		staticMachine.Status.Ready = false
		staticMachine.Status.Initialization.Provisioned = ptr.To(false)

		return r.HostClient.AdoptStaticInstance(ctx, staticInstance, staticMachine, machine)
	case deckhousev1.StaticInstanceStatusCurrentStatusPhaseBootstrapping:
		logger.Info("StaticInstance is bootstrapping")
		r.setStaticMachineReadyCondition(staticMachine, metav1.ConditionFalse,
			"StaticInstance is bootstrapping")

		staticMachine.Status.Ready = false
		staticMachine.Status.Initialization.Provisioned = ptr.To(false)

		if time.Since(staticInstance.Status.CurrentStatus.LastUpdateTime.Time) > DefaultStaticInstanceBootstrapTimeout {
			staticMachine.Status.FailureReason = ptr.To("CreateError")
			staticMachine.Status.FailureMessage = ptr.To(ErrStaticMachineBootstrapTimedOut.Error())
			r.Recorder.SendWarningEvent(staticInstance, staticMachine.Labels["node-group"], "StaticInstanceBootstrapTimeoutReached", "Timed out waiting for StaticInstance to bootstrap")

			// Nothing was executed on the host while ProviderID is empty, so the instance goes
			// back to the pool right away instead of waiting for MHC remediation plus the
			// cleanup timeout. An instance whose host was already touched keeps its
			// reservation: handing it over dirty to another StaticMachine is exactly what the
			// MHC path, with its cleanup, exists for.
			if staticMachine.Spec.ProviderID == "" {
				staticInstance.ToPending()
			}

			return ctrl.Result{}, ErrStaticMachineBootstrapTimedOut
		}
		return r.HostClient.Bootstrap(ctx, staticInstance, staticMachine, machine)
	case deckhousev1.StaticInstanceStatusCurrentStatusPhaseRunning:
		r.setStaticMachineReadyCondition(staticMachine, metav1.ConditionTrue,
			"StaticInstance is running")

		staticMachine.Status.Ready = true
		staticMachine.Status.Initialization.Provisioned = ptr.To(true)
		logger.Info("StaticInstance is running")
		return ctrl.Result{}, nil
	default:
		return ctrl.Result{}, fmt.Errorf("unknown StaticInstance state %s", staticInstance.GetPhase())
	}
}

// setStaticMachineReadyCondition keeps the StaticInstanceReady condition in sync with the
// instance phase: patchStaticMachine derives the summary Ready condition from it, so a
// machine that reached Running must report it as True, and one that fell back to an earlier
// phase must not keep a stale True around.
func (r *StaticMachineReconciler) setStaticMachineReadyCondition(staticMachine *infrav1.StaticMachine, status metav1.ConditionStatus, message string) {
	conditions.Set(staticMachine, metav1.Condition{
		Type:               infrav1.StaticMachineStaticInstanceReadyCondition,
		Status:             status,
		Reason:             infrav1.StaticMachineStaticInstanceReadyReason,
		Message:            message,
		LastTransitionTime: metav1.Now(),
	})
}

// failExpiredAdoption fails the StaticMachine once the adoption budget, anchored to the first
// adoption attempt (adoptionStartedAnnotation), runs out. It is called on both paths that can
// postpone adoption: the instance may or may not be reserved (machineRef set) at that point,
// and the check must not depend on reaching reconcileStaticInstancePhase.
func (r *StaticMachineReconciler) failExpiredAdoption(
	staticMachine *infrav1.StaticMachine,
	staticInstance *deckhousev1.StaticInstance,
	decision deckhousev1.AdoptDecision,
) error {
	if decision.Action == deckhousev1.AdoptActionBootstrap {
		return nil
	}

	if time.Until(adoptionDeadline(staticMachine)) >= (10 * time.Second) {
		return nil
	}

	staticMachine.Status.FailureReason = ptr.To("UpdateError")
	staticMachine.Status.FailureMessage = ptr.To(ErrStaticMachineAdoptTimedOut.Error())
	r.Recorder.SendWarningEvent(staticInstance, staticMachine.Labels["node-group"], "StaticInstanceAdoptTimeoutReached", "Timed out waiting for StaticInstance to adopt")

	return ErrStaticMachineAdoptTimedOut
}

// postponeAdoption records why the Node behind a StaticInstance cannot be adopted yet and
// asks for another attempt later.
//
// A rejected adoption is retried as well instead of failing the StaticMachine outright: the
// mismatch is resolved on the Node side, and until it is, CAPS must neither adopt the Node
// nor bootstrap over it. The time spent here still counts: the budget starts with the first
// adoption attempt (adoptionStartedAnnotation) and an adoption that never becomes possible
// fails once it runs out.
func (r *StaticMachineReconciler) postponeAdoption(
	ctx context.Context,
	staticMachine *infrav1.StaticMachine,
	staticInstance *deckhousev1.StaticInstance,
	decision deckhousev1.AdoptDecision,
) ctrl.Result {
	ctrl.LoggerFrom(ctx).Info("Postponing adoption", "reason", decision.Reason, "message", decision.Message)

	adoptionDeadline(staticMachine) // anchor the timeout to the first adoption attempt

	staticMachine.Status.Ready = false
	staticMachine.Status.Initialization.Provisioned = ptr.To(false)

	conditions.Set(staticMachine, metav1.Condition{
		Type:               infrav1.StaticMachineStaticInstanceReadyCondition,
		Reason:             decision.Reason,
		Status:             metav1.ConditionFalse,
		Message:            decision.Message,
		LastTransitionTime: metav1.Now(),
	})

	if decision.Action == deckhousev1.AdoptActionReject {
		r.Recorder.SendWarningEvent(staticInstance, staticMachine.Labels["node-group"], "StaticInstanceAdoptRejected", decision.Message)
	}

	return ctrl.Result{RequeueAfter: RequeueForStaticInstancePending}
}

// SetupWithManager sets up the controller with the Manager.
func (r *StaticMachineReconciler) SetupWithManager(mgr ctrl.Manager) error {
	err := mgr.GetFieldIndexer().IndexField(
		context.Background(),
		&deckhousev1.StaticInstance{},
		"status.machineRef.uid",
		func(rawObj k8sClient.Object) []string {
			staticInstance := rawObj.(*deckhousev1.StaticInstance)

			if staticInstance.Status.MachineRef == nil {
				return nil
			}

			return []string{string(staticInstance.Status.MachineRef.UID)}
		})
	if err != nil {
		return fmt.Errorf("failed to setup StaticInstance field 'status.machineRef.uid' indexer: %w", err)
	}

	err = mgr.GetFieldIndexer().IndexField(
		context.Background(),
		&corev1.Node{},
		"spec.providerID",
		func(rawObj k8sClient.Object) []string {
			node := rawObj.(*corev1.Node)

			if node.Spec.ProviderID == "static://" {
				providerID := node.Annotations["node.deckhouse.io/provider-id"]

				if providerID != "" {
					node.Spec.ProviderID = providerID
				}
			}

			return []string{node.Spec.ProviderID}
		})
	if err != nil {
		return fmt.Errorf("failed to setup Node field 'spec.providerID' indexer: %w", err)
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&infrav1.StaticMachine{}).
		Watches(
			&deckhousev1.StaticInstance{},
			handler.EnqueueRequestsFromMapFunc(r.StaticInstanceToStaticMachineMapFunc(infrav1.GroupVersion.WithKind("StaticMachine"))),
		).
		Complete(r)
}

// StaticInstanceToStaticMachineMapFunc returns a handler.ToRequestsFunc that watches for
// StaticInstance events and returns reconciliation requests for an infrastructure provider object.
func (r *StaticMachineReconciler) StaticInstanceToStaticMachineMapFunc(gvk schema.GroupVersionKind) handler.MapFunc {
	return func(ctx context.Context, object k8sClient.Object) []reconcile.Request {
		logger := ctrl.LoggerFrom(ctx)

		staticInstance, ok := object.(*deckhousev1.StaticInstance)
		if !ok {
			return nil
		}
		if staticInstance.Status.CurrentStatus != nil && staticInstance.Status.CurrentStatus.Phase == deckhousev1.StaticInstanceStatusCurrentStatusPhasePending {
			machines := &infrav1.StaticMachineList{}

			err := r.List(
				ctx,
				machines,
			)
			if err != nil {
				logger.Error(err, "failed to get StaticMachineList")
				return nil
			}

			if len(machines.Items) == 0 {
				return nil
			}

			instanceLabels := labels.Set(staticInstance.GetLabels())
			requests := make([]reconcile.Request, 0, len(machines.Items))

			for _, machine := range machines.Items {
				if machine.Status.Ready {
					continue
				}

				if machine.Status.Initialization.Provisioned != nil && *machine.Status.Initialization.Provisioned {
					continue
				}

				// Only the StaticMachines that could actually pick this StaticInstance are
				// interested in it becoming Pending. Enqueueing every non-ready StaticMachine
				// multiplies a single release into a cluster-wide reconcile burst.
				selector, err := machine.StaticInstanceSelector()
				if err != nil {
					logger.Error(err, "failed to get StaticMachine label selector", "staticMachine", machine.Name)
					continue
				}

				if !selector.Matches(instanceLabels) {
					continue
				}

				requests = append(requests, reconcile.Request{
					NamespacedName: k8sClient.ObjectKey{
						Namespace: machine.Namespace,
						Name:      machine.Name,
					},
				})
			}

			return requests
		}

		if staticInstance.Status.MachineRef == nil {
			return nil
		}

		// Return early if the GroupKind doesn't match what we expect
		if gvk.GroupKind() != staticInstance.Status.MachineRef.GroupVersionKind().GroupKind() {
			return nil
		}

		return []reconcile.Request{
			{
				NamespacedName: k8sClient.ObjectKey{
					Namespace: staticInstance.Status.MachineRef.Namespace,
					Name:      staticInstance.Status.MachineRef.Name,
				},
			},
		}
	}
}

func patchStaticInstance(ctx context.Context, patchHelper *patch.Helper, staticInstance *deckhousev1.StaticInstance, options ...patch.Option) error {
	// No SetSummary in v1beta2; individual conditions should be updated with conditions.Set() elsewhere.
	// Patch the object, ignoring conflicts on the conditions owned by this controller.
	options = append(options,
		patch.WithOwnedConditions{Conditions: []string{
			clusterv1.ReadyCondition,
			infrav1.StaticInstanceAddedToNodeGroupCondition,
			infrav1.StaticInstanceBootstrapSucceededCondition,
		}},
	)

	return patchHelper.Patch(ctx, staticInstance, options...)
}

func patchStaticMachine(ctx context.Context, patchHelper *patch.Helper, staticMachine *infrav1.StaticMachine, options ...patch.Option) error {
	if err := conditions.SetSummaryCondition(
		staticMachine,
		staticMachine,
		string(clusterv1.ReadyCondition),
		conditions.ForConditionTypes{infrav1.StaticMachineStaticInstanceReadyCondition},
	); err != nil {
		return fmt.Errorf("failed to set Ready summary condition: %w", err)
	}

	// Patch the object, ignoring conflicts on the conditions owned by this controller.
	options = append(options,
		patch.WithOwnedConditions{Conditions: []string{
			clusterv1.ReadyCondition,
			infrav1.StaticMachineStaticInstanceReadyCondition,
		}},
	)

	return patchHelper.Patch(ctx, staticMachine, options...)
}
