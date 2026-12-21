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
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/cluster-api/util/conditions"
	"sigs.k8s.io/cluster-api/util/patch"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	deckhousev1 "caps-controller-manager/api/deckhouse.io/v1alpha2"
	infrav1 "caps-controller-manager/api/infrastructure/v1alpha1"
	"caps-controller-manager/internal/event"
)

const testNamespace = "d8-cloud-instance-manager"

func newStaticMachine(name string, nodeGroup string) *infrav1.StaticMachine {
	return &infrav1.StaticMachine{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNamespace},
		Spec: infrav1.StaticMachineSpec{
			LabelSelector: &metav1.LabelSelector{
				MatchLabels: map[string]string{"node-group": nodeGroup},
			},
		},
	}
}

func newReservedStaticInstance(machine *infrav1.StaticMachine, phase deckhousev1.StaticInstanceStatusCurrentStatusPhase, phaseAge time.Duration) *deckhousev1.StaticInstance {
	return &deckhousev1.StaticInstance{
		ObjectMeta: metav1.ObjectMeta{Name: "static-instance"},
		Spec:       deckhousev1.StaticInstanceSpec{Address: "192.0.2.1"},
		Status: deckhousev1.StaticInstanceStatus{
			MachineRef: &corev1.ObjectReference{
				Name:      machine.Name,
				Namespace: machine.Namespace,
				UID:       machine.UID,
			},
			CurrentStatus: &deckhousev1.StaticInstanceStatusCurrentStatus{
				Phase:          phase,
				LastUpdateTime: metav1.NewTime(time.Now().Add(-phaseAge)),
			},
		},
	}
}

func newTestReconciler(t *testing.T) *StaticMachineReconciler {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, infrav1.AddToScheme(scheme))
	require.NoError(t, deckhousev1.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))
	fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&infrav1.StaticMachine{}).Build()

	return &StaticMachineReconciler{
		Client:   fakeClient,
		Scheme:   scheme,
		Recorder: event.NewRecorder(fakeClient, logr.Discard()),
	}
}

// ProviderID is assigned only after both connectivity checks pass, so an empty one means the
// host was never touched. Such an instance must go back to the pool on the bootstrap timeout
// instead of waiting for MachineHealthCheck remediation and the cleanup timeout.
func TestBootstrapTimeoutReleasesInstanceWhenHostWasNeverTouched(t *testing.T) {
	reconciler := newTestReconciler(t)

	staticMachine := newStaticMachine("machine", "worker")
	staticMachine.UID = types.UID("machine-uid")
	staticInstance := newReservedStaticInstance(staticMachine, deckhousev1.StaticInstanceStatusCurrentStatusPhaseBootstrapping, DefaultStaticInstanceBootstrapTimeout+time.Minute)

	_, err := reconciler.reconcileStaticInstancePhase(context.Background(), &clusterv1.Machine{}, staticMachine, staticInstance)

	require.ErrorIs(t, err, ErrStaticMachineBootstrapTimedOut)
	require.Equal(t, "CreateError", ptr.Deref(staticMachine.Status.FailureReason, ""))
	require.Equal(t, deckhousev1.StaticInstanceStatusCurrentStatusPhasePending, staticInstance.GetPhase())
	require.Nil(t, staticInstance.Status.MachineRef)
}

// A host that already ran the bootstrap script may be half-configured, so it must not be handed
// to another StaticMachine. The reservation is held and the MachineHealthCheck path, which runs
// the remote cleanup, is the only way back.
func TestBootstrapTimeoutKeepsReservationWhenHostWasTouched(t *testing.T) {
	reconciler := newTestReconciler(t)

	staticMachine := newStaticMachine("machine", "worker")
	staticMachine.UID = types.UID("machine-uid")
	staticMachine.Spec.ProviderID = "static://static-instance"
	staticInstance := newReservedStaticInstance(staticMachine, deckhousev1.StaticInstanceStatusCurrentStatusPhaseBootstrapping, DefaultStaticInstanceBootstrapTimeout+time.Minute)

	_, err := reconciler.reconcileStaticInstancePhase(context.Background(), &clusterv1.Machine{}, staticMachine, staticInstance)

	require.ErrorIs(t, err, ErrStaticMachineBootstrapTimedOut)
	require.Equal(t, deckhousev1.StaticInstanceStatusCurrentStatusPhaseBootstrapping, staticInstance.GetPhase())
	require.NotNil(t, staticInstance.Status.MachineRef)
}

// The remote cleanup script wipes /var/lib/bashible and reboots the host. Running it on a host
// caps never reached would reboot a machine an administrator is only preparing, so the delete
// flow must skip it and release the instance directly.
func TestCleanupSkipsRemoteScriptWhenHostWasNeverTouched(t *testing.T) {
	reconciler := newTestReconciler(t)

	staticMachine := newStaticMachine("machine", "worker")
	staticMachine.UID = types.UID("machine-uid")
	staticInstance := newReservedStaticInstance(staticMachine, deckhousev1.StaticInstanceStatusCurrentStatusPhaseBootstrapping, time.Minute)

	// HostClient stays nil on purpose: reaching it would mean the remote cleanup was attempted.
	result, err := reconciler.cleanup(context.Background(), &clusterv1.Machine{}, staticMachine, staticInstance)

	require.NoError(t, err)
	require.Equal(t, RequeueForStaticMachineDeleting, result.RequeueAfter)
	require.Equal(t, deckhousev1.StaticInstanceStatusCurrentStatusPhasePending, staticInstance.GetPhase())
	require.Nil(t, staticInstance.Status.MachineRef)
}

// A StaticInstance going back to Pending must only wake up the StaticMachines that could
// actually consume it. Enqueueing every non-ready StaticMachine turns one release into a
// cluster-wide reconcile burst.
func TestStaticInstanceToStaticMachineMapFuncMatchesLabelSelectorOnly(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, infrav1.AddToScheme(scheme))
	require.NoError(t, deckhousev1.AddToScheme(scheme))

	matching := newStaticMachine("matching", "worker")
	nonMatching := newStaticMachine("non-matching", "system")

	ready := newStaticMachine("ready", "worker")
	ready.Status.Ready = true

	provisioned := newStaticMachine("provisioned", "worker")
	provisioned.Status.Initialization.Provisioned = ptr.To(true)

	second := newStaticMachine("second", "worker")

	reconciler := &StaticMachineReconciler{
		Client: fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(matching, nonMatching, ready, provisioned, second).
			Build(),
	}

	instance := &deckhousev1.StaticInstance{
		ObjectMeta: metav1.ObjectMeta{
			Name: "static-instance",
			Labels: map[string]string{
				"node-group": "worker",
			},
		},
		Status: deckhousev1.StaticInstanceStatus{
			CurrentStatus: &deckhousev1.StaticInstanceStatusCurrentStatus{
				Phase: deckhousev1.StaticInstanceStatusCurrentStatusPhasePending,
			},
		},
	}

	mapFunc := reconciler.StaticInstanceToStaticMachineMapFunc(infrav1.GroupVersion.WithKind("StaticMachine"))
	requests := mapFunc(context.Background(), instance)

	require.Len(t, requests, 2)

	names := make([]string, 0, len(requests))
	for _, request := range requests {
		require.Equal(t, testNamespace, request.Namespace)
		names = append(names, request.Name)
	}

	require.ElementsMatch(t, []string{"matching", "second"}, names)
}

// StaticInstances excluded from bootstrapping must not wake anyone up.
func TestStaticInstanceToStaticMachineMapFuncSkipsBootstrapDisabledInstance(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, infrav1.AddToScheme(scheme))
	require.NoError(t, deckhousev1.AddToScheme(scheme))

	reconciler := &StaticMachineReconciler{
		Client: fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(newStaticMachine("matching", "worker")).
			Build(),
	}

	instance := &deckhousev1.StaticInstance{
		ObjectMeta: metav1.ObjectMeta{
			Name: "static-instance",
			Labels: map[string]string{
				"node-group":                        "worker",
				"node.deckhouse.io/allow-bootstrap": "false",
			},
		},
		Status: deckhousev1.StaticInstanceStatus{
			CurrentStatus: &deckhousev1.StaticInstanceStatusCurrentStatus{
				Phase: deckhousev1.StaticInstanceStatusCurrentStatusPhasePending,
			},
		},
	}

	mapFunc := reconciler.StaticInstanceToStaticMachineMapFunc(infrav1.GroupVersion.WithKind("StaticMachine"))

	require.Empty(t, mapFunc(context.Background(), instance))
}

// The summary Ready condition is derived from StaticInstanceReady, so a Running instance
// must produce Ready=True. This is the regression test for the bug where Ready was never
// set to True because StaticInstanceReady was only ever written with Status=False.
func TestRunningInstanceMakesStaticMachineReady(t *testing.T) {
	reconciler := newTestReconciler(t)

	staticMachine := newStaticMachine("machine", "worker")
	staticMachine.UID = types.UID("machine-uid")
	staticInstance := newReservedStaticInstance(staticMachine, deckhousev1.StaticInstanceStatusCurrentStatusPhaseRunning, time.Minute)

	_, err := reconciler.reconcileStaticInstancePhase(context.Background(), &clusterv1.Machine{}, staticMachine, staticInstance)

	require.NoError(t, err)
	require.True(t, staticMachine.Status.Ready)
	require.True(t, staticMachine.Status.Initialization.Provisioned != nil && *staticMachine.Status.Initialization.Provisioned)

	require.NoError(t, patchStaticMachine(context.Background(), patchHelperFor(t, reconciler, staticMachine), staticMachine))

	require.True(t, conditions.IsTrue(staticMachine, clusterv1.ReadyCondition),
		"summary Ready must be True when the source StaticInstanceReady condition is True")
	require.Equal(t, "InfoReported", conditions.GetReason(staticMachine, clusterv1.ReadyCondition),
		"DefaultMergeStrategy keeps the source condition's Reason for an all-True summary")
}

// A legacy condition with an empty Reason on a StaticMachine makes the whole conditions
// array fail CRD validation once the patch helper resends it. patchStaticMachine must
// sanitize the array and still produce a valid Ready summary.
func TestPatchStaticMachineDropsLegacyConditionsAndSetsReadySummary(t *testing.T) {
	reconciler := newTestReconciler(t)
	require.NoError(t, reconciler.Client.Create(context.Background(), newStaticMachine("machine", "worker")))

	// Simulate an object as read from the API server: a legacy Reason-less condition plus
	// a stale False StaticInstanceReady that must be replaced by a fresh True.
	machine := newStaticMachine("machine", "worker")
	machine.UID = types.UID("machine-uid")
	machine.ResourceVersion = "1"
	machine.Status.Conditions = []metav1.Condition{
		{Type: "Ready", Status: metav1.ConditionFalse, LastTransitionTime: metav1.Now()},
		{Type: infrav1.StaticMachineStaticInstanceReadyCondition, Status: metav1.ConditionTrue, Reason: infrav1.StaticMachineStaticInstanceReadyReason, Message: "StaticInstance is running", LastTransitionTime: metav1.Now()},
	}

	patchHelper, err := patch.NewHelper(machine, reconciler.Client)
	require.NoError(t, err)

	// Sanitize is what Reconcile does right after NewHelper; legacy entries without a Reason drop out.
	machine.SanitizeLegacyConditions()
	require.Len(t, machine.Status.Conditions, 1)

	require.NoError(t, patchStaticMachine(context.Background(), patchHelper, machine))

	var updated infrav1.StaticMachine
	require.NoError(t, reconciler.Client.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: "machine"}, &updated))
	require.True(t, conditions.IsTrue(&updated, clusterv1.ReadyCondition),
		"the Ready summary must be persisted as True when its source condition is True")
	require.NotEmpty(t, conditions.GetReason(&updated, clusterv1.ReadyCondition))
}

func patchHelperFor(t *testing.T, reconciler *StaticMachineReconciler, machine *infrav1.StaticMachine) *patch.Helper {
	t.Helper()

	require.NoError(t, reconciler.Client.Create(context.Background(), machine))
	helper, err := patch.NewHelper(machine, reconciler.Client)
	require.NoError(t, err)
	return helper
}

// The adoption budget is anchored to the first adoption attempt, not to the machine's
// creation: a Node that becomes adoptable after a long wait must still get a full timeout,
// while a stale anchor keeps expiring the budget.
func TestAdoptionDeadlineAnchoredToFirstAttempt(t *testing.T) {
	machine := newStaticMachine("machine", "worker")
	machine.CreationTimestamp = metav1.NewTime(time.Now().Add(-2 * time.Hour))

	// First attempt: the anchor is recorded and the full budget is granted no matter how old
	// the machine is.
	deadline := adoptionDeadline(machine)
	require.WithinDuration(t, time.Now().Add(DefaultStaticInstanceAdoptTimeout), deadline, time.Second)
	require.NotEmpty(t, machine.Annotations[adoptionStartedAnnotation])

	// Later attempts count from the recorded anchor, not from creation and not from now.
	anchor, err := time.Parse(time.RFC3339, machine.Annotations[adoptionStartedAnnotation])
	require.NoError(t, err)
	require.WithinDuration(t, anchor.Add(DefaultStaticInstanceAdoptTimeout), adoptionDeadline(machine), time.Second)
}

// A corrupt anchor must not wedge adoption: the budget restarts instead of failing forever.
func TestAdoptionDeadlineResetsOnCorruptAnchor(t *testing.T) {
	machine := newStaticMachine("machine", "worker")
	machine.Annotations = map[string]string{adoptionStartedAnnotation: "not-a-timestamp"}

	deadline := adoptionDeadline(machine)

	require.WithinDuration(t, time.Now().Add(DefaultStaticInstanceAdoptTimeout), deadline, time.Second)
	require.NotEqual(t, "not-a-timestamp", machine.Annotations[adoptionStartedAnnotation])
}

// A Node that stays NotReady (AdoptActionWait) must not postpone forever: the budget
// anchored to the first adoption attempt has to fail the StaticMachine once it runs
// out. This is the regression test for the loop where the deadline was only checked on
// Adopt, so a Wait decision requeued every RequeueForStaticInstancePending without ever
// reaching the gate.
func TestAdoptionTimeoutFailsMachineWhenWaitingForNode(t *testing.T) {
	reconciler := newTestReconciler(t)

	staticMachine := newStaticMachine("machine", "worker")
	// The anchor was recorded DefaultStaticInstanceAdoptTimeout ago, so the budget is
	// spent already.
	staticMachine.Annotations = map[string]string{
		adoptionStartedAnnotation: metav1.Now().Add(-DefaultStaticInstanceAdoptTimeout).Format(time.RFC3339),
	}
	staticInstance := newReservedStaticInstance(staticMachine, deckhousev1.StaticInstanceStatusCurrentStatusPhasePending, 0)
	// Adoption is requested declaratively, so ResolveAdoption consults the cluster
	// instead of returning AdoptActionBootstrap.
	staticInstance.Annotations = map[string]string{
		deckhousev1.AdoptIfNodeExistsAnnotation: "",
	}

	// A Node with the same address exists but is NotReady, so the decision is
	// AdoptActionWait rather than Bootstrap.
	notReadyNode := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "node"},
		Spec:       corev1.NodeSpec{ProviderID: "static://192.0.2.1"},
		Status: corev1.NodeStatus{
			Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "192.0.2.1"}},
			Conditions: []corev1.NodeCondition{{
				Type:               corev1.NodeReady,
				Status:             corev1.ConditionFalse,
				LastTransitionTime: metav1.Now(),
			}},
		},
	}
	require.NoError(t, reconciler.Client.Create(context.Background(), notReadyNode))

	_, err := reconciler.reconcileStaticInstancePhase(context.Background(), &clusterv1.Machine{}, staticMachine, staticInstance)

	require.ErrorIs(t, err, ErrStaticMachineAdoptTimedOut)
	require.Equal(t, "UpdateError", ptr.Deref(staticMachine.Status.FailureReason, ""))
	require.Contains(t, ptr.Deref(staticMachine.Status.FailureMessage, ""), ErrStaticMachineAdoptTimedOut.Error())
}

// postponeAdoption does not reserve the instance (machineRef stays nil), so a machine whose
// Node is NotReady re-enters the first-attach path (pick + resolve + postpone) on every
// reconcile instead of reconcileStaticInstancePhase. The budget check must live on that path
// too, otherwise the postpone loop never expires. This mirrors the live-cluster finding where
// adoption was postponed for hours past the deadline.
func TestAdoptionTimeoutFailsMachineOnAttachPath(t *testing.T) {
	reconciler := newTestReconciler(t)

	staticMachine := newStaticMachine("machine", "worker")
	staticMachine.Annotations = map[string]string{
		adoptionStartedAnnotation: metav1.Now().Add(-DefaultStaticInstanceAdoptTimeout).Format(time.RFC3339),
	}

	// A pending, unreserved instance matching the machine's node-group selector.
	staticInstance := &deckhousev1.StaticInstance{
		ObjectMeta: metav1.ObjectMeta{
			Name:   "static-instance",
			Labels: map[string]string{"node-group": "worker"},
			Annotations: map[string]string{
				deckhousev1.AdoptIfNodeExistsAnnotation: "",
			},
		},
		Spec: deckhousev1.StaticInstanceSpec{Address: "192.0.2.1"},
		Status: deckhousev1.StaticInstanceStatus{
			CurrentStatus: &deckhousev1.StaticInstanceStatusCurrentStatus{
				Phase:          deckhousev1.StaticInstanceStatusCurrentStatusPhasePending,
				LastUpdateTime: metav1.Now(),
			},
		},
	}
	require.NoError(t, reconciler.Client.Create(context.Background(), staticInstance))

	notReadyNode := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "node"},
		Spec:       corev1.NodeSpec{ProviderID: "static://192.0.2.1"},
		Status: corev1.NodeStatus{
			Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "192.0.2.1"}},
			Conditions: []corev1.NodeCondition{{
				Type:               corev1.NodeReady,
				Status:             corev1.ConditionFalse,
				LastTransitionTime: metav1.Now(),
			}},
		},
	}
	require.NoError(t, reconciler.Client.Create(context.Background(), notReadyNode))

	err := reconciler.failExpiredAdoption(staticMachine, staticInstance, deckhousev1.AdoptDecision{
		Action: deckhousev1.AdoptActionWait,
		Reason: deckhousev1.AdoptReasonNodeIsNotReady,
	})

	require.ErrorIs(t, err, ErrStaticMachineAdoptTimedOut)
	require.Equal(t, "UpdateError", ptr.Deref(staticMachine.Status.FailureReason, ""))
}
