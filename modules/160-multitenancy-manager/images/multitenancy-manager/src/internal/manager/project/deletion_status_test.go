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

package project

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"controller/apis/deckhouse.io/v1alpha3"
)

type deletionHelm struct {
	*fakeHelmClient
	onDelete func() error
}

func (h *deletionHelm) Delete(context.Context, string) error {
	h.deleteCalls++
	return h.onDelete()
}

func deletionCondition(t *testing.T, p *v1alpha3.Project, typ string) map[string]any {
	t.Helper()
	var found map[string]any
	for _, c := range p.Status.Conditions {
		if c.Type != typ {
			continue
		}
		require.Nil(t, found, "duplicate %s", typ)
		b, err := json.Marshal(c)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(b, &found))
	}
	return found
}

func TestDeletionStatusBeforeUninstallAndAfterRetry(t *testing.T) {
	ctx := t.Context()
	now := metav1.Now()
	ns := ownNamespace(nil, nil)
	ns.Finalizers = []string{"example.invalid/hold"}
	ns.DeletionTimestamp = &now
	ns.Status.Conditions = []corev1.NamespaceCondition{{Type: corev1.NamespaceFinalizersRemaining, Status: corev1.ConditionTrue, Message: "waiting for example.invalid/hold"}}
	m, c, _ := deletingProjectWith(t, ns)
	p := storedProject(t, c)
	p.Status.State = v1alpha3.ProjectStateDeployed
	p.Status.ObservedGeneration = 9
	p.SetConditionTrue(v1alpha3.ProjectConditionProjectTemplateFound)
	require.NoError(t, c.Status().Update(ctx, p))
	failure := errors.New("uninstall failed: internal-only detail")
	h := &deletionHelm{fakeHelmClient: &fakeHelmClient{}}
	h.onDelete = func() error {
		require.Equal(t, "Deleting", storedProject(t, c).Status.State, "visible before the slow uninstall")
		return failure
	}
	m.helmClient = h
	_, err := m.Delete(ctx, storedProject(t, c))
	require.ErrorIs(t, err, failure)
	got := storedProject(t, c)
	require.Equal(t, "Deleting", got.Status.State)
	require.Contains(t, got.Finalizers, v1alpha3.ProjectFinalizer)
	cond := deletionCondition(t, got, "DeletionComplete")
	require.Equal(t, "False", cond["status"])
	require.Equal(t, "ReleaseDeletionFailed", cond["reason"])
	require.Contains(t, cond["message"], "Helm")
	require.NotContains(t, cond["message"], "internal-only detail")
	_, err = m.Delete(ctx, got)
	require.ErrorIs(t, err, failure)
	require.Equal(t, got.ResourceVersion, storedProject(t, c).ResourceVersion)
	h.onDelete = func() error { return nil }
	res, err := m.Delete(ctx, storedProject(t, c))
	require.NoError(t, err)
	require.Positive(t, res.RequeueAfter)
	waiting := storedProject(t, c)
	require.Equal(t, "Deleting", waiting.Status.State)
	require.Nil(t, deletionCondition(t, waiting, "DeletionComplete"))
	cond = deletionCondition(t, waiting, v1alpha3.ProjectConditionNamespaceDeleted)
	require.Equal(t, "False", cond["status"])
	require.Equal(t, "NamespaceFinalizersRemaining", cond["reason"])
	require.Contains(t, cond["message"], "example.invalid/hold")
	require.True(t, waiting.IsConditionTrue(v1alpha3.ProjectConditionProjectTemplateFound))
	require.EqualValues(t, 9, waiting.Status.ObservedGeneration)
	_, err = m.Delete(ctx, waiting)
	require.NoError(t, err)
	require.Equal(t, waiting.ResourceVersion, storedProject(t, c).ResourceVersion)
	require.Equal(t, 3, h.deleteCalls)
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(ns), ns))
	ns.Finalizers = nil
	require.NoError(t, c.Update(ctx, ns))
	_, err = m.Delete(ctx, waiting)
	require.NoError(t, err)
	require.True(t, apierrors.IsNotFound(c.Get(ctx, client.ObjectKeyFromObject(p), new(v1alpha3.Project))))
}

func TestDeletionStatusForbiddenDuringCleanup(t *testing.T) {
	ctx := t.Context()
	m, c, _ := deletingProjectWith(t, ownNamespace(nil, nil))
	denied := apierrors.NewForbidden(corev1.Resource("projectrolebindings"), "d8-administrators", errors.New("private detail"))
	m.client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
		Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error { return denied },
	})
	_, err := m.Delete(ctx, storedProject(t, c))
	require.ErrorIs(t, err, denied)
	got := storedProject(t, c)
	require.Equal(t, "Deleting", got.Status.State)
	cond := deletionCondition(t, got, "DeletionComplete")
	require.Equal(t, "False", cond["status"])
	require.Equal(t, "AdministratorsDeletionFailed", cond["reason"])
	require.Contains(t, cond["message"], "Forbidden")
	require.NotContains(t, cond["message"], "private detail")
	require.Contains(t, got.Finalizers, v1alpha3.ProjectFinalizer)
}

func TestDeletionStatusWaitsForOtherFinalizers(t *testing.T) {
	ctx := t.Context()
	_, c, _ := deletingProjectWith(t, ownNamespace(nil, nil))
	p := storedProject(t, c)
	// The fake client enforces the ban on adding finalizers during deletion.
	p.Finalizers = append(p.Finalizers, "example.invalid/archive", "example.invalid/cleanup")
	p.ResourceVersion = ""
	c = fake.NewClientBuilder().WithScheme(c.Scheme()).WithStatusSubresource(&v1alpha3.Project{}).WithObjects(p).Build()
	h := &fakeHelmClient{}
	m := New(c, h, logr.Discard())
	_, err := m.Delete(ctx, storedProject(t, c))
	require.NoError(t, err)
	got := storedProject(t, c)
	require.Equal(t, []string{"example.invalid/archive", "example.invalid/cleanup"}, got.Finalizers)
	require.Equal(t, "Deleting", got.Status.State)
	condition := deletionCondition(t, got, "DeletionComplete")
	require.Equal(t, "WaitingForFinalizers", condition["reason"])
	require.Contains(t, condition["message"], "example.invalid/archive")
	require.Contains(t, condition["message"], "example.invalid/cleanup")

	got.Finalizers = got.Finalizers[1:]
	require.NoError(t, c.Update(ctx, got))
	_, err = m.Delete(ctx, storedProject(t, c))
	require.NoError(t, err)
	got = storedProject(t, c)
	condition = deletionCondition(t, got, "DeletionComplete")
	require.Equal(t, "WaitingForFinalizers", condition["reason"])
	require.NotContains(t, condition["message"], "example.invalid/archive")
	require.Contains(t, condition["message"], "example.invalid/cleanup")

	_, err = m.Delete(ctx, got)
	require.NoError(t, err)
	require.Equal(t, 1, h.deleteCalls)
	require.Equal(t, got.ResourceVersion, storedProject(t, c).ResourceVersion)
}

func TestDeletionStatusRetryFinalizer(t *testing.T) {
	ctx := t.Context()
	_, c, _ := deletingProjectWith(t, ownNamespace(nil, nil))
	denied := apierrors.NewForbidden(corev1.Resource("projects"), "proj", errors.New("test"))
	fail := true
	cl := interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if _, ok := obj.(*v1alpha3.Project); ok && fail {
				return denied
			}
			return c.Update(ctx, obj, opts...)
		},
	})
	h := &fakeHelmClient{}
	m := New(cl, h, logr.Discard())
	_, err := m.Delete(ctx, storedProject(t, c))
	require.ErrorIs(t, err, denied)
	project := storedProject(t, c)
	require.Equal(t, "Deleting", project.Status.State)
	require.Equal(t, "FinalizerRemovalFailed", deletionCondition(t, project, "DeletionComplete")["reason"])
	fail = false
	_, err = m.Delete(ctx, project)
	require.NoError(t, err)
	require.Equal(t, 1, h.deleteCalls, "retry the finalizer without uninstalling twice")
	require.True(t, apierrors.IsNotFound(c.Get(ctx, client.ObjectKeyFromObject(project), new(v1alpha3.Project))))
}

func TestDeletionStatusDoesNotTouchReplacement(t *testing.T) {
	ctx := t.Context()
	m, c, _ := deletingProjectWith(t, ownNamespace(nil, nil))
	stale := storedProject(t, c)
	stale.UID = "old-project"
	_, err := m.Delete(ctx, stale)
	require.NoError(t, err)
	current := storedProject(t, c)
	require.Contains(t, current.Finalizers, v1alpha3.ProjectFinalizer)
	require.Empty(t, current.Status.State)
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: "proj"}, new(corev1.Namespace)))
}

func TestDeletionStatusWriteFailureDoesNotBlockCleanup(t *testing.T) {
	ctx := t.Context()
	_, c, p := deletingProjectWith(t, ownNamespace(nil, nil))
	writes := 0
	cl := interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
		SubResourceUpdate: func(context.Context, client.Client, string, client.Object, ...client.SubResourceUpdateOption) error {
			writes++
			return apierrors.NewServiceUnavailable("status unavailable")
		},
	})
	h := &fakeHelmClient{}
	m := New(cl, h, logr.Discard())
	_, err := m.Delete(ctx, storedProject(t, c))
	require.NoError(t, err)
	require.Positive(t, writes)
	require.Equal(t, 1, h.deleteCalls)
	require.True(t, apierrors.IsNotFound(c.Get(ctx, client.ObjectKeyFromObject(p), new(v1alpha3.Project))))
}

func TestNamespaceDeletionReason(t *testing.T) {
	ns := &corev1.Namespace{}
	require.Equal(t, "NamespaceTerminating", namespaceDeletionReason(ns))
	ns.Status.Conditions = []corev1.NamespaceCondition{
		{Type: corev1.NamespaceDeletionContentFailure, Status: corev1.ConditionFalse},
		{Type: corev1.NamespaceContentRemaining, Status: corev1.ConditionTrue},
	}
	require.Equal(t, "NamespaceContentRemaining", namespaceDeletionReason(ns))
	ns.Status.Conditions = append(ns.Status.Conditions,
		corev1.NamespaceCondition{Type: corev1.NamespaceFinalizersRemaining, Status: corev1.ConditionTrue})
	require.Equal(t, "NamespaceFinalizersRemaining", namespaceDeletionReason(ns))
	ns.Status.Conditions[0].Status = corev1.ConditionTrue
	require.Equal(t, "NamespaceDeletionContentFailure", namespaceDeletionReason(ns))
}
