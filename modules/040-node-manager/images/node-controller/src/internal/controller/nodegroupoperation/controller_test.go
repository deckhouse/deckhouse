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
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	deckhousev1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	v1alpha1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1alpha1"
	nodecommon "github.com/deckhouse/node-controller/internal/common"
	"github.com/deckhouse/node-controller/internal/register"
)

func newFakeReconciler(t *testing.T, objects ...client.Object) (*reconciler, client.Client) {
	t.Helper()

	c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(objects...).
		WithStatusSubresource(&v1alpha1.NodeGroupOperation{}, &v1alpha1.NodeOperation{}).
		WithIndex(&v1alpha1.NodeGroupOperation{}, v1alpha1.NodeGroupOperationNodeGroupField, func(obj client.Object) []string {
			return []string{obj.(*v1alpha1.NodeGroupOperation).Spec.NodeGroup}
		}).Build()

	return &reconciler{Base: register.Base{Client: c}, apiReader: c}, c
}

func testScheme(t *testing.T) *runtime.Scheme {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, deckhousev1.AddToScheme(scheme))
	require.NoError(t, v1alpha1.AddToScheme(scheme))

	return scheme
}

func groupOperation(name, group string, kind v1alpha1.NodeOperationType) *v1alpha1.NodeGroupOperation {
	return &v1alpha1.NodeGroupOperation{
		ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID(name + "-uid")},
		Spec:       v1alpha1.NodeGroupOperationSpec{Type: kind, NodeGroup: group},
	}
}

func nodeGroup(name string, systemType deckhousev1.SystemType) *deckhousev1.NodeGroup {
	return &deckhousev1.NodeGroup{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:       deckhousev1.NodeGroupSpec{NodeType: deckhousev1.NodeTypeStatic, SystemType: systemType},
	}
}

func groupNode(name, group string) *corev1.Node {
	return &corev1.Node{ObjectMeta: metav1.ObjectMeta{
		Name: name, UID: types.UID(name + "-uid"), Labels: map[string]string{nodecommon.NodeGroupLabel: group},
	}}
}

const testGroupNodeletDigest = "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"

func engineNodeConfig(name, version string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "internal.deckhouse.io/v1alpha1", "kind": "NodeConfig", "metadata": map[string]any{"name": name},
		"spec": map[string]any{
			"extensions": []any{map[string]any{"name": "nodelet", "digest": testGroupNodeletDigest}},
		},
		"status": map[string]any{
			"engine":     map[string]any{"rootfs": map[string]any{"version": version}},
			"extensions": []any{map[string]any{"name": "nodelet", "digest": testGroupNodeletDigest, "state": "Ready"}},
		},
	}}
}

func engineSource() []client.Object {
	return []client.Object{
		&unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "deckhouse.io/v1alpha1", "kind": "Module", "metadata": map[string]any{"name": "engine"},
			"properties": map[string]any{"source": "deckhouse"}, "status": map[string]any{"phase": "Ready"},
		}},
		&unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "deckhouse.io/v1alpha1", "kind": "ModuleSource", "metadata": map[string]any{"name": "deckhouse"},
			"spec": map[string]any{"registry": map[string]any{"repo": "registry.example.test/deckhouse/modules"}},
		}},
		&corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Name: "engine-release", Namespace: "d8-cloud-instance-manager"},
			Data:       map[string]string{"version": "1.2.3", "repository": "engine", "osImageDigest": "sha256:" + strings.Repeat("a", 64)},
		},
	}
}

func reconcileOperation(t *testing.T, r *reconciler, name string) *v1alpha1.NodeGroupOperation {
	t.Helper()

	key := client.ObjectKey{Name: name}
	_, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: key})
	require.NoError(t, err)

	op := &v1alpha1.NodeGroupOperation{}
	require.NoError(t, r.Client.Get(t.Context(), key, op))

	return op
}

func listChildren(t *testing.T, c client.Client, op *v1alpha1.NodeGroupOperation) []v1alpha1.NodeOperation {
	t.Helper()

	list := &v1alpha1.NodeOperationList{}
	require.NoError(t, c.List(t.Context(), list, client.MatchingLabels{v1alpha1.NodeGroupOperationUIDLabel: string(op.UID)}))

	return list.Items
}

func setChildPhase(t *testing.T, c client.Client, child *v1alpha1.NodeOperation, phase v1alpha1.NodeOperationPhase) {
	t.Helper()

	child.Status.Phase = phase
	require.NoError(t, c.Status().Update(t.Context(), child))
}

func TestUpgradeEngineMixedGroup(t *testing.T) {
	op := groupOperation("upgrade", "engine", v1alpha1.NodeOperationTypeUpgradeEngine)
	objects := append(engineSource(), op, nodeGroup("engine", deckhousev1.SystemTypeDeckhouseEngine),
		groupNode("outdated", "engine"), engineNodeConfig("outdated", "1.2.2"),
		groupNode("current", "engine"), engineNodeConfig("current", "v1.2.3"),
		groupNode("newer", "engine"), engineNodeConfig("newer", "1.3.0"),
		groupNode("outside", "different"))
	r, c := newFakeReconciler(t, objects...)

	started := reconcileOperation(t, r, op.Name)
	require.Equal(t, v1alpha1.NodeGroupOperationPhaseInProgress, started.Status.Phase)
	require.Equal(t, "1.2.3", started.Status.EngineUpgrade.Version)
	require.Equal(t, []v1alpha1.NodeGroupOperationNodeStatus{
		{Name: "current", UID: "current-uid", Phase: v1alpha1.NodeGroupOperationNodePhaseSkipped, Reason: "AlreadyUpToDate"},
		{Name: "newer", UID: "newer-uid", Phase: v1alpha1.NodeGroupOperationNodePhaseSkipped, Reason: "NewerVersion"},
		{Name: "outdated", UID: "outdated-uid", Phase: v1alpha1.NodeGroupOperationNodePhasePending},
	}, started.Status.Nodes)
	require.JSONEq(t, `{"version":"1.2.3","repository":"registry.example.test/deckhouse/modules","path":"engine","digest":"sha256:`+strings.Repeat("a", 64)+`"}`,
		started.Annotations[v1alpha1.NodeGroupOperationEngineSnapshotAnnotation])

	reconcileOperation(t, r, op.Name)
	children := listChildren(t, c, op)
	require.Len(t, children, 1)
	require.Equal(t, "outdated", children[0].Spec.NodeName)
	setChildPhase(t, c, &children[0], v1alpha1.NodeOperationPhaseCompleted)

	finished := reconcileOperation(t, r, op.Name)
	require.Equal(t, v1alpha1.NodeGroupOperationPhaseCompleted, finished.Status.Phase)
	require.Equal(t, "Succeeded", finished.Status.Reason)
	require.Equal(t, &v1alpha1.NodeGroupOperationSummary{Total: 3, Completed: 1, Skipped: 2}, finished.Status.Summary)
	require.NotNil(t, finished.Status.FinishedAt)
	require.Empty(t, finished.Finalizers)
}

func TestUpgradeEngineFailsClosedOnUnknownAndUnreadyNodelet(t *testing.T) {
	op := groupOperation("upgrade-fail-closed", "engine", v1alpha1.NodeOperationTypeUpgradeEngine)
	unready := engineNodeConfig("unready-nodelet", "1.2.2")
	require.NoError(t, unstructured.SetNestedSlice(unready.Object, []any{
		map[string]any{"name": "nodelet", "digest": "sha256:" + strings.Repeat("d", 64)},
	}, "spec", "extensions"))
	require.NoError(t, unstructured.SetNestedSlice(unready.Object, []any{
		map[string]any{"name": "nodelet", "digest": "sha256:" + strings.Repeat("c", 64), "state": "Ready"},
	}, "status", "extensions"))

	objects := append(engineSource(), op, nodeGroup("engine", deckhousev1.SystemTypeDeckhouseEngine),
		groupNode("unknown", "engine"),
		groupNode("unready-nodelet", "engine"), unready)
	r, _ := newFakeReconciler(t, objects...)

	finished := reconcileOperation(t, r, op.Name)
	require.Equal(t, []v1alpha1.NodeGroupOperationNodeStatus{
		{Name: "unknown", UID: "unknown-uid", Phase: v1alpha1.NodeGroupOperationNodePhaseFailed, Reason: "EngineVersionUnknown"},
		{Name: "unready-nodelet", UID: "unready-nodelet-uid", Phase: v1alpha1.NodeGroupOperationNodePhaseFailed, Reason: "NodeletNotReady"},
	}, finished.Status.Nodes)
	require.Equal(t, v1alpha1.NodeGroupOperationPhaseFailed, finished.Status.Phase)
	require.Equal(t, "NodeOperationFailed", finished.Status.Reason)
	require.Equal(t, &v1alpha1.NodeGroupOperationSummary{Total: 2, Failed: 2}, finished.Status.Summary)
	require.Empty(t, finished.Finalizers)
}

func TestUpgradeFailsClosedOnTrialInProgress(t *testing.T) {
	op := groupOperation("upgrade-trial", "engine", v1alpha1.NodeOperationTypeUpgradeEngine)
	trial := engineNodeConfig("a-trial", "1.2.2")
	require.NoError(t, unstructured.SetNestedField(trial.Object, "trial", "status", "osImage", "trialDigest"))

	other := engineNodeConfig("b-other", "1.2.2")
	objects := append(engineSource(), op, nodeGroup("engine", deckhousev1.SystemTypeDeckhouseEngine),
		groupNode(trial.GetName(), "engine"), trial, groupNode(other.GetName(), "engine"), other)
	r, c := newFakeReconciler(t, objects...)

	state := reconcileOperation(t, r, op.Name)
	require.Equal(t, v1alpha1.NodeGroupOperationPhaseFailed, state.Status.Phase)
	require.Equal(t, "NodeOperationFailed", state.Status.Reason)
	require.Equal(t, "TrialInProgress", state.Status.Nodes[0].Reason)
	require.Equal(t, &v1alpha1.NodeGroupOperationSummary{Total: 2, Failed: 1, Halted: 1}, state.Status.Summary)
	require.Empty(t, listChildren(t, c, op))
}

func TestUpgradeRechecksNodesBeforeLaunch(t *testing.T) {
	op := groupOperation("upgrade", "engine", v1alpha1.NodeOperationTypeUpgradeEngine)
	first := engineNodeConfig("a-first", "1.2.2")
	other := engineNodeConfig("b-other", "1.2.2")
	objects := append(engineSource(), op, nodeGroup("engine", deckhousev1.SystemTypeDeckhouseEngine),
		groupNode(first.GetName(), "engine"), first, groupNode(other.GetName(), "engine"), other)
	r, c := newFakeReconciler(t, objects...)

	state := reconcileOperation(t, r, op.Name)
	require.Equal(t, &v1alpha1.NodeGroupOperationSummary{Total: 2, Pending: 2}, state.Status.Summary)

	// Launch first node and mark it Completed.
	state = reconcileOperation(t, r, op.Name)
	children := listChildren(t, c, op)
	require.Len(t, children, 1)
	require.Equal(t, first.GetName(), children[0].Spec.NodeName)
	children[0].Status.Phase = v1alpha1.NodeOperationPhaseCompleted
	require.NoError(t, c.Status().Update(t.Context(), &children[0]))

	// Before launching second node, it reports a newer version.
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(other), other))
	require.NoError(t, unstructured.SetNestedField(other.Object, "1.2.4", "status", "engine", "rootfs", "version"))
	require.NoError(t, c.Update(t.Context(), other))

	state = reconcileOperation(t, r, op.Name)
	require.Equal(t, v1alpha1.NodeGroupOperationPhaseCompleted, state.Status.Phase)
	require.Equal(t, &v1alpha1.NodeGroupOperationSummary{Total: 2, Completed: 1, Skipped: 1}, state.Status.Summary)
	require.Equal(t, "NewerVersion", state.Status.Nodes[1].Reason)
	require.Len(t, listChildren(t, c, op), 1)
}

func TestReleaseChangedStopsRollout(t *testing.T) {
	op := groupOperation("upgrade", "engine", v1alpha1.NodeOperationTypeUpgradeEngine)
	op.Spec.MaxConcurrent = ptr.To[int32](2)
	objects := append(engineSource(), op, nodeGroup("engine", deckhousev1.SystemTypeDeckhouseEngine),
		groupNode("a", "engine"), engineNodeConfig("a", "1.2.2"), groupNode("b", "engine"), engineNodeConfig("b", "1.2.2"),
		groupNode("c", "engine"), engineNodeConfig("c", "1.2.2"))
	r, c := newFakeReconciler(t, objects...)

	reconcileOperation(t, r, op.Name)
	reconcileOperation(t, r, op.Name)
	children := listChildren(t, c, op)
	require.Len(t, children, 2)

	cm := &corev1.ConfigMap{}
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: "d8-cloud-instance-manager", Name: "engine-release"}, cm))
	cm.Data["osImageDigest"] = "sha256:" + strings.Repeat("b", 64)
	require.NoError(t, c.Update(t.Context(), cm))
	setChildPhase(t, c, &children[0], v1alpha1.NodeOperationPhaseCompleted)

	stopping := reconcileOperation(t, r, op.Name)
	require.Equal(t, v1alpha1.NodeGroupOperationPhaseInProgress, stopping.Status.Phase)
	require.Equal(t, "ReleaseChanged", stopping.Status.Reason)
	require.Equal(t, &v1alpha1.NodeGroupOperationSummary{Total: 3, Completed: 1, InProgress: 1, Halted: 1}, stopping.Status.Summary)
	require.Len(t, listChildren(t, c, op), 2)

	setChildPhase(t, c, &children[1], v1alpha1.NodeOperationPhaseCompleted)
	finished := reconcileOperation(t, r, op.Name)
	require.Equal(t, v1alpha1.NodeGroupOperationPhaseFailed, finished.Status.Phase)
	require.Equal(t, "ReleaseChanged", finished.Status.Reason)
	require.Empty(t, finished.Finalizers)
}

func TestFailStopAndConcurrency(t *testing.T) {
	for _, missing := range []bool{false, true} {
		name := "failed child"
		if missing {
			name = "missing child"
		}

		t.Run(name, func(t *testing.T) {
			op := groupOperation("reboot", "workers", v1alpha1.NodeOperationTypeReboot)
			op.Spec.MaxConcurrent = ptr.To[int32](2)
			r, c := newFakeReconciler(t, op, nodeGroup("workers", deckhousev1.SystemTypeDeckhouseEngine),
				groupNode("a", "workers"), groupNode("b", "workers"), groupNode("c", "workers"))

			reconcileOperation(t, r, op.Name)
			reconcileOperation(t, r, op.Name)
			children := listChildren(t, c, op)
			require.Len(t, children, 2)

			for _, phase := range []v1alpha1.NodeOperationPhase{"", v1alpha1.NodeOperationPhasePending, v1alpha1.NodeOperationPhaseApproved, v1alpha1.NodeOperationPhaseInProgress} {
				setChildPhase(t, c, &children[0], phase)
				state := reconcileOperation(t, r, op.Name)
				require.Equal(t, &v1alpha1.NodeGroupOperationSummary{Total: 3, InProgress: 2, Pending: 1}, state.Status.Summary)
				require.Len(t, listChildren(t, c, op), 2)
			}

			if missing {
				require.NoError(t, c.Delete(t.Context(), &children[0]))
				foreign := children[0].DeepCopy()
				foreign.ResourceVersion = ""
				foreign.OwnerReferences[0].UID = "other-owner"
				require.NoError(t, c.Create(t.Context(), foreign))
			} else {
				setChildPhase(t, c, &children[0], v1alpha1.NodeOperationPhaseFailed)
			}

			state := reconcileOperation(t, r, op.Name)
			require.Equal(t, v1alpha1.NodeGroupOperationPhaseInProgress, state.Status.Phase)
			require.Equal(t, &v1alpha1.NodeGroupOperationSummary{Total: 3, InProgress: 1, Failed: 1, Halted: 1}, state.Status.Summary)
			require.Equal(t, v1alpha1.NodeGroupOperationNodePhaseHalted, state.Status.Nodes[2].Phase)
			require.Empty(t, state.Status.Nodes[2].Operation)

			setChildPhase(t, c, &children[1], v1alpha1.NodeOperationPhaseCompleted)
			state = reconcileOperation(t, r, op.Name)
			require.Equal(t, v1alpha1.NodeGroupOperationPhaseFailed, state.Status.Phase)
			require.Equal(t, "NodeOperationFailed", state.Status.Reason)
			require.Empty(t, state.Finalizers)
		})
	}
}

func TestTerminalChildSurvivesCollection(t *testing.T) {
	op := groupOperation("drain", "workers", v1alpha1.NodeOperationTypeDrain)
	r, c := newFakeReconciler(t, op, nodeGroup("workers", deckhousev1.SystemTypeGenericOS), groupNode("a", "workers"), groupNode("b", "workers"))
	reconcileOperation(t, r, op.Name)
	reconcileOperation(t, r, op.Name)
	children := listChildren(t, c, op)
	require.Len(t, children, 1)

	setChildPhase(t, c, &children[0], v1alpha1.NodeOperationPhaseCompleted)
	state := reconcileOperation(t, r, op.Name)
	require.Equal(t, v1alpha1.NodeGroupOperationNodePhaseCompleted, state.Status.Nodes[0].Phase)
	require.NoError(t, c.Delete(t.Context(), &children[0]))

	state = reconcileOperation(t, r, op.Name)
	require.Equal(t, &v1alpha1.NodeGroupOperationSummary{Total: 2, Completed: 1, InProgress: 1}, state.Status.Summary)
	require.Equal(t, children[0].Name, state.Status.Nodes[0].Operation)
}

func TestPreflightFailures(t *testing.T) {
	for _, tc := range []struct {
		name    string
		objects []client.Object
	}{
		{name: "NodeGroupNotFound"},
		{name: "UnsupportedSystemType", objects: []client.Object{nodeGroup("workers", deckhousev1.SystemTypeGenericOS)}},
		{name: "EngineModuleNotReady", objects: []client.Object{nodeGroup("workers", deckhousev1.SystemTypeDeckhouseEngine)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			op := groupOperation("upgrade", "workers", v1alpha1.NodeOperationTypeUpgradeEngine)
			r, c := newFakeReconciler(t, append(tc.objects, op)...)

			state := reconcileOperation(t, r, op.Name)
			require.Equal(t, v1alpha1.NodeGroupOperationPhaseFailed, state.Status.Phase)
			require.Equal(t, tc.name, state.Status.Reason)
			require.Empty(t, state.Finalizers)
			require.Empty(t, listChildren(t, c, op))
		})
	}
}

func TestQueuePriority(t *testing.T) {
	oldest := groupOperation("z-oldest", "workers", v1alpha1.NodeOperationTypeDrain)
	oldest.CreationTimestamp = metav1.NewTime(time.Unix(1, 0))
	waiting := groupOperation("a-waiting", "workers", v1alpha1.NodeOperationTypeDrain)
	waiting.CreationTimestamp = metav1.NewTime(time.Unix(2, 0))
	active := groupOperation("b-active", "workers", v1alpha1.NodeOperationTypeDrain)
	active.CreationTimestamp = waiting.CreationTimestamp
	active.Status.Phase = v1alpha1.NodeGroupOperationPhaseInProgress
	r, c := newFakeReconciler(t, oldest, waiting, active)

	state := reconcileOperation(t, r, waiting.Name)
	require.Equal(t, v1alpha1.NodeGroupOperationPhasePending, state.Status.Phase)
	require.Equal(t, "WaitingForOperation", state.Status.Reason)
	require.Contains(t, state.Status.Message, active.Name)
	require.NoError(t, c.Delete(t.Context(), active))

	state = reconcileOperation(t, r, waiting.Name)
	require.Contains(t, state.Status.Message, oldest.Name)
	oldest.CreationTimestamp = waiting.CreationTimestamp
	require.NoError(t, c.Update(t.Context(), oldest))

	state = reconcileOperation(t, r, waiting.Name)
	require.Equal(t, "NodeGroupNotFound", state.Status.Reason)
}

func TestRetention(t *testing.T) {
	op := groupOperation("old", "workers", v1alpha1.NodeOperationTypeDrain)
	op.Status.Phase = v1alpha1.NodeGroupOperationPhaseCompleted
	op.Status.FinishedAt = new(metav1.NewTime(time.Now().Add(-nodecommon.NodeOperationRetention - time.Minute)))
	r, c := newFakeReconciler(t, op)

	key := client.ObjectKeyFromObject(op)
	_, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: key})
	require.NoError(t, err)
	require.True(t, apierrors.IsNotFound(c.Get(t.Context(), key, op)))
}

func TestUpgradeLaunchFailureHaltsAndFailsGroup(t *testing.T) {
	op := groupOperation("upgrade-halt", "engine", v1alpha1.NodeOperationTypeUpgradeEngine)
	nc0 := engineNodeConfig("node-0", "0.2.0")
	nc1 := engineNodeConfig("node-1", "0.2.0")
	nc2 := engineNodeConfig("node-2", "0.2.0")
	objs := append(engineSource(),
		nodeGroup("engine", deckhousev1.SystemTypeDeckhouseEngine),
		groupNode("node-0", "engine"), groupNode("node-1", "engine"), groupNode("node-2", "engine"),
		nc0, nc1, nc2, op,
	)
	r, c := newFakeReconciler(t, objs...)

	// Initial begin snapshots all three nodes as Pending.
	state := reconcileOperation(t, r, op.Name)
	require.Equal(t, v1alpha1.NodeGroupOperationPhaseInProgress, state.Status.Phase)

	// Launch node-0 and complete it.
	state = reconcileOperation(t, r, op.Name)
	children := listChildren(t, c, op)
	require.Len(t, children, 1)
	require.Equal(t, "node-0", children[0].Spec.NodeName)
	children[0].Status.Phase = v1alpha1.NodeOperationPhaseCompleted
	require.NoError(t, c.Status().Update(t.Context(), &children[0]))

	// Before node-1 is launched, its nodelet extension becomes Pending (NodeletNotReady).
	require.NoError(t, unstructured.SetNestedSlice(nc1.Object, []any{
		map[string]any{"name": "nodelet", "digest": testGroupNodeletDigest, "state": "Pending"},
	}, "status", "extensions"))
	require.NoError(t, c.Update(t.Context(), nc1))

	// Advance must fail node-1, halt node-2 (never launch it), and finish the group as Failed.
	state = reconcileOperation(t, r, op.Name)
	require.Equal(t, v1alpha1.NodeGroupOperationPhaseFailed, state.Status.Phase)
	require.Equal(t, "NodeOperationFailed", state.Status.Reason)
	require.Equal(t, v1alpha1.NodeGroupOperationNodePhaseFailed, state.Status.Nodes[1].Phase)
	require.Equal(t, "NodeletNotReady", state.Status.Nodes[1].Reason)
	require.Equal(t, v1alpha1.NodeGroupOperationNodePhaseHalted, state.Status.Nodes[2].Phase)
	require.Len(t, listChildren(t, c, op), 1, "node-2 must not be launched after node-1 failed preconditions")
}
