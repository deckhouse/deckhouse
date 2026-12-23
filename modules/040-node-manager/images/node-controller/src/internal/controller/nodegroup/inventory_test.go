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
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	v1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	providermock "github.com/deckhouse/node-controller/internal/cloudprovider/mock"
	"github.com/deckhouse/node-controller/internal/controller/nodegroup/common"
	"github.com/deckhouse/node-controller/internal/register"
)

// The tests below inject errors through an interceptor, which envtest has no way to produce for
// one List or one patch while the controller runs in its manager.

var inventoryGroup = types.NamespacedName{Name: "worker"}

// newInventoryReconciler serves a CloudEphemeral MCM group whose published list is out of date:
// it names worker-a, and the group has worker-b instead, with three replicas. A pass that gets
// through publishes worker-b and writes Desired 3 with the rest of the status. The list it starts
// from is returned for the assertions.
func newInventoryReconciler(t *testing.T, funcs interceptor.Funcs) (*Status, []v1.MachineDeploymentRef) {
	t.Helper()
	published := []v1.MachineDeploymentRef{{Name: "worker-a"}}
	ng := cloudEphemeralNG(inventoryGroup.Name, []string{"a"}, 1, 2)
	ng.Status.Engine = engineMCM
	ng.Status.MachineDeployments = published

	cl := fake.NewClientBuilder().
		WithScheme(cloudScheme(t)).
		WithObjects(ng, mcmMD("worker-b", inventoryGroup.Name, 3, "")).
		WithStatusSubresource(&v1.NodeGroup{}).
		WithInterceptorFuncs(funcs).
		Build()
	return &Status{Base: register.Base{Client: cl, Recorder: record.NewFakeRecorder(10)}}, published
}

// failFirstMachineDeploymentList fails the first List of MCM MachineDeployments with err and lets
// every later one through: a transient error that hits the inventory, the first to list them, and
// not the status steps that list them after it.
func failFirstMachineDeploymentList(err error) func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
	mdList := common.MCMMachineDeploymentGVK.GroupVersion().WithKind("MachineDeploymentList")
	failed := false
	return func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
		if u, ok := list.(*unstructured.UnstructuredList); ok && u.GroupVersionKind() == mdList && !failed {
			failed = true
			return err
		}
		return c.List(ctx, list, opts...)
	}
}

func getInventoryGroup(t *testing.T, r *Status) *v1.NodeGroup {
	t.Helper()
	got := &v1.NodeGroup{}
	require.NoError(t, r.Client.Get(context.Background(), inventoryGroup, got))
	return got
}

// requireRestOfStatusWritten checks what the pass computes after the list: Desired from the
// MachineDeployment, Min and Max from the spec, the conditions from both.
func requireRestOfStatusWritten(t *testing.T, got *v1.NodeGroup) {
	t.Helper()
	require.Equal(t, int32(3), got.Status.Desired)
	require.Equal(t, int32(1), got.Status.Min)
	require.Equal(t, int32(2), got.Status.Max)
	require.NotEmpty(t, got.Status.Conditions)
	require.NotNil(t, got.Status.ConditionSummary)
}

// A MachineDeployment list that fails must not reach the status as []: the hooks would take the
// group for one without MachineDeployments and leave it out of cluster-autoscaler. Nor may it hold
// back the conditions and counters. The field stays as it was, the rest of the status is written,
// and the error comes back from the pass, so the reconcile is retried.
func TestReconcile_InventoryListErrorKeepsFieldAndWritesTheRest(t *testing.T) {
	setEnv(t)
	listErr := apierrors.NewServiceUnavailable("MachineDeployment list unavailable")
	r, published := newInventoryReconciler(t, interceptor.Funcs{List: failFirstMachineDeploymentList(listErr)})

	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: inventoryGroup})
	require.ErrorIs(t, err, listErr, "a failed MachineDeployment list must fail the reconcile")
	require.Equal(t, ctrl.Result{}, res, "a result returned with an error is ignored")

	got := getInventoryGroup(t, r)
	require.Equal(t, published, got.Status.MachineDeployments)
	requireRestOfStatusWritten(t, got)
}

// A failed inventory patch is the same, and the status patch after it must not make up for it:
// writing the list the inventory patch did not get through, or dropping the one on the server.
// Every status patch after the failed one is checked for the field.
func TestReconcile_InventoryPatchErrorKeepsFieldAndWritesTheRest(t *testing.T) {
	setEnv(t)
	patchErr := apierrors.NewServiceUnavailable("status patch unavailable")
	var inventoryPatch []byte
	var laterPatches []string
	r, published := newInventoryReconciler(t, interceptor.Funcs{
		SubResourcePatch: func(ctx context.Context, c client.Client, subResource string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
			data, err := patch.Data(obj)
			require.NoError(t, err)
			if inventoryPatch == nil && bytes.Contains(data, []byte(`"machineDeployments"`)) {
				inventoryPatch = data
				return patchErr
			}
			laterPatches = append(laterPatches, string(data))
			return c.SubResource(subResource).Patch(ctx, obj, patch, opts...)
		},
	})

	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: inventoryGroup})
	require.ErrorIs(t, err, patchErr, "a failed inventory patch must fail the reconcile")
	require.Equal(t, ctrl.Result{}, res, "a result returned with an error is ignored")
	require.NotNil(t, inventoryPatch, "the pass never tried to publish worker-b")

	require.NotEmpty(t, laterPatches, "the rest of the status was never patched")
	for _, data := range laterPatches {
		require.NotContains(t, data, "machineDeployments", "a status patch carried the list the inventory patch failed to write")
	}
	got := getInventoryGroup(t, r)
	require.Equal(t, published, got.Status.MachineDeployments)
	requireRestOfStatusWritten(t, got)
}

// The second publication, in the pass that pins the engine, fails the same way: the engine is
// written, the field stays absent, and the processed status after it is still patched.
func TestReconcile_InventoryErrorAfterPinningTheEngineKeepsThePass(t *testing.T) {
	setEnv(t)
	patchErr := apierrors.NewServiceUnavailable("status patch unavailable")
	inventoryFailed, processedAfter := false, false
	registration := providermock.DefaultRegistration(map[string][]byte{
		"type":             []byte("yandex"),
		"machineClassKind": []byte("YandexMachineClass"),
		"capiClusterKind":  []byte("YandexCluster"),
	})
	cl := fake.NewClientBuilder().
		WithScheme(cloudScheme(t)).
		WithObjects(cloudEphemeralNG(inventoryGroup.Name, []string{"a"}, 1, 2), registration).
		WithStatusSubresource(&v1.NodeGroup{}).
		WithInterceptorFuncs(interceptor.Funcs{
			SubResourcePatch: func(ctx context.Context, c client.Client, subResource string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
				data, err := patch.Data(obj)
				require.NoError(t, err)
				if bytes.Contains(data, []byte(`"machineDeployments"`)) {
					inventoryFailed = true
					return patchErr
				}
				// status.deckhouse is not in the Go type, so the fake client cannot keep it; the
				// processed-status patch is recognised by its body instead.
				if inventoryFailed && bytes.Contains(data, []byte(`"deckhouse"`)) {
					processedAfter = true
				}
				return c.SubResource(subResource).Patch(ctx, obj, patch, opts...)
			},
		}).
		Build()
	r := &Status{Base: register.Base{Client: cl, Recorder: record.NewFakeRecorder(10)}}

	_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: inventoryGroup})
	require.ErrorIs(t, err, patchErr)

	got := getInventoryGroup(t, r)
	require.Equal(t, engineCAPI, got.Status.Engine)
	require.Nil(t, got.Status.MachineDeployments)
	require.True(t, processedAfter, "the processed status after the failed publication was not patched")
}

// An error the status steps return on their own comes back together with the inventory error, so
// neither hides the other in the log of the retry.
func TestReconcile_InventoryErrorJoinsALaterError(t *testing.T) {
	setEnv(t)
	listErr := apierrors.NewServiceUnavailable("MachineDeployment list unavailable")
	registrationsErr := apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "", context.Canceled)
	failMachineDeployments := failFirstMachineDeploymentList(listErr)
	r, published := newInventoryReconciler(t, interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if _, ok := list.(*corev1.SecretList); ok {
				return registrationsErr
			}
			return failMachineDeployments(ctx, c, list, opts...)
		},
	})

	_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: inventoryGroup})
	require.ErrorIs(t, err, registrationsErr)
	require.ErrorIs(t, err, listErr)
	require.Equal(t, published, getInventoryGroup(t, r).Status.MachineDeployments)
}

// A failed patch leaves ng as the server has it, so nothing later in the pass can read the list
// that never reached the server or send it on.
func TestPublishInventory_FailedPatchLeavesTheObjectAsItWas(t *testing.T) {
	r, published := newInventoryReconciler(t, interceptor.Funcs{
		SubResourcePatch: func(context.Context, client.Client, string, client.Object, client.Patch, ...client.SubResourcePatchOption) error {
			return apierrors.NewServiceUnavailable("status patch unavailable")
		},
	})
	ng := getInventoryGroup(t, r)

	require.Error(t, r.publishInventory(context.Background(), ng))
	require.Equal(t, published, ng.Status.MachineDeployments)
}

// The inventory patch takes no optimistic lock: the list comes from the MachineDeployments, not
// from the NodeGroup, so a NodeGroup read before another write still publishes the current list
// instead of failing on a conflict. The patch carries the list alone and keeps that write.
func TestPublishInventory_StaleNodeGroupStillPublishes(t *testing.T) {
	r, _ := newInventoryReconciler(t, interceptor.Funcs{})
	stale := getInventoryGroup(t, r)

	moved := stale.DeepCopy()
	moved.Status.Error = "written by another pass"
	require.NoError(t, r.Client.Status().Update(context.Background(), moved))
	require.NotEqual(t, stale.ResourceVersion, moved.ResourceVersion)

	require.NoError(t, r.publishInventory(context.Background(), stale))
	got := getInventoryGroup(t, r)
	require.Equal(t, []v1.MachineDeploymentRef{{Name: "worker-b"}}, got.Status.MachineDeployments)
	require.Equal(t, "written by another pass", got.Status.Error)
}
