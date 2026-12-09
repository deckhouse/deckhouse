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

package namespace

import (
	"context"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"controller/apis/deckhouse.io/v1alpha3"
)

func orphanNamespace(name, project string, extra map[string]string) *corev1.Namespace {
	labels := map[string]string{v1alpha3.ResourceLabelProject: project, v1alpha3.ResourceLabelHeritage: v1alpha3.ResourceHeritageMultitenancy}
	for k, v := range extra {
		labels[k] = v
	}
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID("uid-" + name), Labels: labels}}
}

func orphanedLabel(t *testing.T, c client.Client, name string) (string, bool) {
	t.Helper()
	ns := new(corev1.Namespace)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: name}, ns))
	value, ok := ns.Labels[v1alpha3.NamespaceLabelOrphaned]
	return value, ok
}

// gappedReader is a reader past the cache that sees the projects the cache has not seen yet.
type gappedReader struct {
	client.Reader
	extra map[string]bool
}

func (r gappedReader) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if _, ok := obj.(*v1alpha3.Project); ok && r.extra[key.Name] {
		return nil
	}
	return r.Reader.Get(ctx, key, obj, opts...)
}

// A namespace whose project is gone is labelled lost; the main namespace the deletion of its project kept
// stays kept, and an additional namespace of that project becomes kept too. A namespace whose project is
// there, one of a virtual project, one being deleted and one whose project the cache has not seen yet are
// left alone, and the label goes from a namespace whose project is there again.
func TestOrphanKeeper_Sweep(t *testing.T) {
	deleting := orphanNamespace("deleting", "gone-deleting", nil)
	deleting.DeletionTimestamp = &metav1.Time{Time: time.Now()}
	deleting.Finalizers = []string{"kubernetes"}
	r := newReconciler(t,
		orphanNamespace("lost", "lost", nil),
		orphanNamespace("kept", "kept", map[string]string{v1alpha3.NamespaceLabelOrphaned: v1alpha3.OrphanedKept}),
		orphanNamespace("kept-db", "kept", nil),
		orphanNamespace("alive", "alive", nil),
		orphanNamespace("back", "back", map[string]string{v1alpha3.NamespaceLabelOrphaned: v1alpha3.OrphanedLost}),
		orphanNamespace("fresh", "fresh", nil),
		orphanNamespace("platform", v1alpha3.DeckhouseProjectName, nil),
		deleting,
		&v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "alive"}},
		&v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "back"}},
	)
	keeper := newOrphanKeeper(r.client, gappedReader{Reader: r.client, extra: map[string]bool{"fresh": true}}, logr.Discard())

	require.NoError(t, keeper.sweep(context.Background()))

	for name, want := range map[string]string{"lost": v1alpha3.OrphanedLost, "kept": v1alpha3.OrphanedKept, "kept-db": v1alpha3.OrphanedKept} {
		got, ok := orphanedLabel(t, r.client, name)
		assert.True(t, ok, name)
		assert.Equal(t, want, got, name)
	}
	for _, name := range []string{"alive", "back", "fresh", "platform", "deleting"} {
		_, ok := orphanedLabel(t, r.client, name)
		assert.False(t, ok, name)
	}
}

// The deletion of a project labels its kept main namespace just before the project goes. A sweep that
// still sees the project, being deleted, leaves the label: taking it off would make the next sweep, which
// no longer sees the project, label the namespace lost and raise D8ProjectNamespaceLost on a namespace
// the template kept on purpose.
func TestOrphanKeeper_LeavesTheLabelWhileTheProjectIsBeingDeleted(t *testing.T) {
	going := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{
		Name:              "kept",
		Finalizers:        []string{v1alpha3.ProjectFinalizer},
		DeletionTimestamp: &metav1.Time{Time: time.Now()},
	}}
	r := newReconciler(t, orphanNamespace("kept", "kept", map[string]string{v1alpha3.NamespaceLabelOrphaned: v1alpha3.OrphanedKept}), going)
	keeper := newOrphanKeeper(r.client, r.client, logr.Discard())

	require.NoError(t, keeper.sweep(context.Background()))
	got, ok := orphanedLabel(t, r.client, "kept")
	require.True(t, ok, "the label must stay while the project is being deleted")
	assert.Equal(t, v1alpha3.OrphanedKept, got)

	project := new(v1alpha3.Project)
	require.NoError(t, r.client.Get(context.Background(), client.ObjectKey{Name: "kept"}, project))
	project.Finalizers = nil
	require.NoError(t, r.client.Update(context.Background(), project))

	require.NoError(t, keeper.sweep(context.Background()))
	got, _ = orphanedLabel(t, r.client, "kept")
	assert.Equal(t, v1alpha3.OrphanedKept, got, "a namespace the template kept is never lost")
}

// The label is written on the UID of the namespace as listed: a namespace that is gone since is not an
// error, and the sweep goes on with the others.
func TestOrphanKeeper_LeavesANamespaceGoneSinceTheList(t *testing.T) {
	r := newReconciler(t, orphanNamespace("a", "a", nil), orphanNamespace("b", "b", nil))
	keeper := newOrphanKeeper(r.client, r.client, logr.Discard())
	require.NoError(t, r.client.Delete(context.Background(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "a"}}))

	require.NoError(t, keeper.sweep(context.Background()))

	err := r.client.Get(context.Background(), client.ObjectKey{Name: "a"}, new(corev1.Namespace))
	assert.True(t, apierrors.IsNotFound(err))
	got, _ := orphanedLabel(t, r.client, "b")
	assert.Equal(t, v1alpha3.OrphanedLost, got)
}

// Every replica exports one series per orphaned namespace, with its project and state, and drops the
// series of a namespace that is no longer orphaned.
func TestNotAdoptedReport_ExportsTheOrphanedNamespaces(t *testing.T) {
	r := newReconciler(t,
		orphanNamespace("lost", "lost", map[string]string{v1alpha3.NamespaceLabelOrphaned: v1alpha3.OrphanedLost}),
		orphanNamespace("kept", "kept", map[string]string{v1alpha3.NamespaceLabelOrphaned: v1alpha3.OrphanedKept}),
		orphanNamespace("alive", "alive", nil),
	)
	t.Cleanup(orphaned.Reset)
	t.Cleanup(notAdopted.Reset)
	reporter := newNotAdoptedReporter(r.client, logr.Discard(), 0)

	require.NoError(t, reporter.report(context.Background()))
	assert.Equal(t, 2, testutil.CollectAndCount(orphaned))
	assert.InDelta(t, 1, testutil.ToFloat64(orphaned.WithLabelValues("lost", "lost", v1alpha3.OrphanedLost)), 0)
	assert.InDelta(t, 1, testutil.ToFloat64(orphaned.WithLabelValues("kept", "kept", v1alpha3.OrphanedKept)), 0)

	ns := new(corev1.Namespace)
	require.NoError(t, r.client.Get(context.Background(), client.ObjectKey{Name: "lost"}, ns))
	delete(ns.Labels, v1alpha3.NamespaceLabelOrphaned)
	require.NoError(t, r.client.Update(context.Background(), ns))
	require.NoError(t, reporter.report(context.Background()))
	assert.Equal(t, 1, testutil.CollectAndCount(orphaned))
}

func TestOrphanKeeper_PreservesKeptAcrossInformerLag(t *testing.T) {
	ctx := context.Background()
	r := newReconciler(t, orphanNamespace("proj", "proj", map[string]string{v1alpha3.NamespaceLabelOrphaned: v1alpha3.OrphanedKept}), orphanNamespace("proj-db", "proj", nil))
	stale := interceptor.NewClient(r.client.(client.WithWatch), interceptor.Funcs{List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
		if err := c.List(ctx, list, opts...); err != nil {
			return err
		}
		if ns, ok := list.(*corev1.NamespaceList); ok {
			for i := range ns.Items {
				if ns.Items[i].Name == "proj" {
					delete(ns.Items[i].Labels, v1alpha3.NamespaceLabelOrphaned)
					ns.Items[i].ResourceVersion = "1"
				}
			}
		}
		return nil
	}})
	require.NoError(t, newOrphanKeeper(stale, r.client, logr.Discard()).sweep(ctx))
	for _, name := range []string{"proj", "proj-db"} {
		state, ok := orphanedLabel(t, r.client, name)
		require.True(t, ok)
		assert.Equal(t, v1alpha3.OrphanedKept, state)
	}
}
