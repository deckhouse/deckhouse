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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	deckhousev1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	v1alpha1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1alpha1"
	"github.com/deckhouse/node-controller/internal/register"
	"github.com/deckhouse/node-controller/internal/testenv"
)

func TestNodeGroupOperationControllerEnvtest(t *testing.T) {
	if !testenv.AssetsAvailable() {
		t.Skip("envtest assets not found; run `make envtest` or set KUBEBUILDER_ASSETS")
	}

	scheme := testScheme(t)
	env, cfg, c, err := testenv.Start(scheme, testenv.NodeManagerCRDPaths("nodegroupoperation.yaml", testenv.NodeOperationCRDFile, testenv.NodeGroupCRDFile)...)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, env.Stop()) })

	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme:  scheme,
		Metrics: metricsserver.Options{BindAddress: "0"},
		// Controller-runtime remembers controller names across repeated tests in the same process.
		Controller: config.Controller{SkipNameValidation: new(true)},
	})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	require.NoError(t, register.SetupAll(ctx, mgr, mgr.GetClient(), "node-operation", 4, nil))

	managerDone := make(chan error, 1)
	go func() { managerDone <- mgr.Start(ctx) }()

	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-managerDone)
	})

	t.Run("immutable spec and drain restrictions", func(t *testing.T) { checkGroupOperationValidation(t, c) })
	t.Run("Reboot completion wakes queued Drain", func(t *testing.T) { checkQueueWakeup(t, c) })
	t.Run("graceful deletion", func(t *testing.T) { checkGracefulDeletion(t, c) })
}

func checkGroupOperationValidation(t *testing.T, c client.Client) {
	t.Helper()

	op := groupOperation("cel", "workers", v1alpha1.NodeOperationTypeReboot)
	op.UID = ""
	require.NoError(t, c.Create(t.Context(), op, client.DryRunAll))
	require.Equal(t, ptr.To[int32](1), op.Spec.MaxConcurrent)

	invalid := op.DeepCopy()
	invalid.Spec.Type = v1alpha1.NodeOperationTypeDrain
	invalid.Spec.Drain = &v1alpha1.NodeOperationDrainSpec{Skip: true}
	err := c.Create(t.Context(), invalid, client.DryRunAll)
	require.True(t, apierrors.IsInvalid(err), "%v", err)

	group := nodeGroup("cel-workers", deckhousev1.SystemTypeDeckhouseEngine)
	require.NoError(t, c.Create(t.Context(), group))
	op = createGroupOperation(t, c, "immutable", group.Name, v1alpha1.NodeOperationTypeReboot)
	waitForGroupPhase(t, c, op, v1alpha1.NodeGroupOperationPhaseCompleted)

	for _, change := range []func(*v1alpha1.NodeGroupOperationSpec){
		func(s *v1alpha1.NodeGroupOperationSpec) { s.Type = v1alpha1.NodeOperationTypeDrain },
		func(s *v1alpha1.NodeGroupOperationSpec) { s.NodeGroup = "other" },
		func(s *v1alpha1.NodeGroupOperationSpec) { s.MaxConcurrent = ptr.To[int32](2) },
		func(s *v1alpha1.NodeGroupOperationSpec) { s.Drain.Skip = false },
		func(s *v1alpha1.NodeGroupOperationSpec) { s.Cause = "other cause" },
	} {
		changed := op.DeepCopy()
		change(&changed.Spec)
		err := c.Update(t.Context(), changed, client.DryRunAll)
		require.True(t, apierrors.IsInvalid(err), "expected immutable spec error for %v, got %v", changed.Spec, err)
	}
}

func checkQueueWakeup(t *testing.T, c client.Client) {
	t.Helper()

	group := nodeGroup("queued-workers", deckhousev1.SystemTypeDeckhouseEngine)
	require.NoError(t, c.Create(t.Context(), group))
	createGroupNode(t, c, group.Name, "long."+group.Name+"-node-abcdefghijklmnopqrstuvwxyz-0123456789")

	reboot := createGroupOperation(t, c, "first-reboot", group.Name, v1alpha1.NodeOperationTypeReboot)
	rebootChild := waitForChild(t, c, reboot)
	require.Equal(t, v1alpha1.NodeOperationTypeReboot, rebootChild.Spec.Type)
	require.Equal(t, &v1alpha1.NodeOperationDrainSpec{Skip: true}, rebootChild.Spec.Drain)
	require.Equal(t, "test operation", rebootChild.Spec.Cause)

	drain := createGroupOperation(t, c, "second-drain", group.Name, v1alpha1.NodeOperationTypeDrain)
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		require.NoError(collect, c.Get(t.Context(), client.ObjectKeyFromObject(drain), drain))
		require.Equal(collect, v1alpha1.NodeGroupOperationPhasePending, drain.Status.Phase)
		require.Equal(collect, "WaitingForOperation", drain.Status.Reason)
	}, testenv.EventuallyTimeout, testenv.EventuallyPoll)
	require.Empty(t, listChildren(t, c, drain))

	setChildPhase(t, c, rebootChild, v1alpha1.NodeOperationPhaseCompleted)
	waitForGroupPhase(t, c, reboot, v1alpha1.NodeGroupOperationPhaseCompleted)
	require.Empty(t, reboot.Finalizers)

	drainChild := waitForChild(t, c, drain)
	require.Equal(t, v1alpha1.NodeOperationTypeDrain, drainChild.Spec.Type)
	require.Nil(t, drainChild.Spec.Drain)
}

func checkGracefulDeletion(t *testing.T, c client.Client) {
	t.Helper()

	group := nodeGroup("deleting-workers", deckhousev1.SystemTypeGenericOS)
	require.NoError(t, c.Create(t.Context(), group))
	createGroupNode(t, c, group.Name, "a-"+group.Name)
	createGroupNode(t, c, group.Name, "b-"+group.Name)

	op := createGroupOperation(t, c, "deleting", group.Name, v1alpha1.NodeOperationTypeDrain)
	child := waitForChild(t, c, op)
	require.NoError(t, c.Delete(t.Context(), op))
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(op), op))
	require.False(t, op.DeletionTimestamp.IsZero())
	require.Contains(t, op.Finalizers, v1alpha1.NodeGroupOperationFinalizer)

	child.Status.Reason = "WaitingForNode"
	setChildPhase(t, c, child, v1alpha1.NodeOperationPhaseInProgress)
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		require.NoError(collect, c.Get(t.Context(), client.ObjectKeyFromObject(op), op))
		require.Equal(collect, "WaitingForNode", op.Status.Nodes[0].Reason)
		require.Contains(collect, op.Finalizers, v1alpha1.NodeGroupOperationFinalizer)
	}, pollInterval/2, testenv.EventuallyPoll)

	setChildPhase(t, c, child, v1alpha1.NodeOperationPhaseCompleted)
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		err := c.Get(t.Context(), client.ObjectKeyFromObject(op), op)
		require.True(collect, apierrors.IsNotFound(err), "%v", err)
	}, testenv.EventuallyTimeout, testenv.EventuallyPoll)

	children := listChildren(t, c, op)
	require.Len(t, children, 1)
	require.Equal(t, child.UID, children[0].UID)
}

func createGroupNode(t *testing.T, c client.Client, group, name string) {
	t.Helper()

	node := groupNode(name, group)
	node.UID = ""
	require.NoError(t, c.Create(t.Context(), node))
}

func createGroupOperation(t *testing.T, c client.Client, name, group string, kind v1alpha1.NodeOperationType) *v1alpha1.NodeGroupOperation {
	t.Helper()

	op := groupOperation(name, group, kind)
	op.UID = ""
	op.Spec.Cause = "test operation"

	if kind == v1alpha1.NodeOperationTypeReboot {
		op.Spec.Drain = &v1alpha1.NodeOperationDrainSpec{Skip: true}
	}

	require.NoError(t, c.Create(t.Context(), op))

	return op
}

func waitForChild(t *testing.T, c client.Client, op *v1alpha1.NodeGroupOperation) *v1alpha1.NodeOperation {
	t.Helper()

	list := &v1alpha1.NodeOperationList{}

	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		require.NoError(collect, c.List(t.Context(), list, client.MatchingLabels{v1alpha1.NodeGroupOperationUIDLabel: string(op.UID)}))
		require.Len(collect, list.Items, 1)
	}, pollInterval/2, testenv.EventuallyPoll)

	child := &list.Items[0]
	owner := metav1.GetControllerOfNoCopy(child)
	require.NotNil(t, owner)
	require.Equal(t, op.UID, owner.UID)
	require.Equal(t, new(false), owner.BlockOwnerDeletion)
	require.Empty(t, validation.IsDNS1123Label(child.Name))

	return child
}

func waitForGroupPhase(t *testing.T, c client.Client, op *v1alpha1.NodeGroupOperation, phase v1alpha1.NodeGroupOperationPhase) {
	t.Helper()

	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		require.NoError(collect, c.Get(t.Context(), client.ObjectKeyFromObject(op), op))
		require.Equal(collect, phase, op.Status.Phase, "%+v", op.Status)
	}, pollInterval/2, testenv.EventuallyPoll)
}
