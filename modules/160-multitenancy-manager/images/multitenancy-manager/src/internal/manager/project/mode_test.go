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
	"fmt"
	"testing"

	"github.com/go-logr/logr"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"controller/apis/deckhouse.io/v1alpha1"
	"controller/apis/deckhouse.io/v1alpha2"
	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/helm"
	namespacemanager "controller/internal/manager/namespace"
	"controller/internal/naming"
)

// modeCluster is a fake cluster for a project managed through its namespace. Its API server bumps
// metadata.generation of a Project on a change of the spec, as the real one does for a resource with a
// status subresource, and writes to writes every update and delete in order.
type modeCluster struct {
	server client.Client
	writes []string
}

func newModeCluster(t *testing.T, objects ...client.Object) *modeCluster {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, rbacv1.AddToScheme, v1alpha1.AddToScheme, v1alpha2.AddToScheme, v1alpha3.AddToScheme} {
		require.NoError(t, add(scheme))
	}
	mc := &modeCluster{}
	apply := namespaceApplies(nil, "")
	mc.server = fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).WithStatusSubresource(&v1alpha3.Project{}).
		WithInterceptorFuncs(interceptor.Funcs{
			Patch: apply.Patch,
			Update: func(ctx context.Context, cl client.WithWatch, object client.Object, opts ...client.UpdateOption) error {
				if project, ok := object.(*v1alpha3.Project); ok {
					stored := new(v1alpha3.Project)
					if err := cl.Get(ctx, client.ObjectKeyFromObject(project), stored); err != nil {
						return err
					}
					project.Generation = stored.Generation
					if !equality.Semantic.DeepEqual(stored.Spec, project.Spec) {
						project.Generation++
					}
				}
				if err := cl.Update(ctx, object, opts...); err != nil {
					return err
				}
				mc.writes = append(mc.writes, fmt.Sprintf("update %T %s", object, object.GetName()))
				return nil
			},
			Delete: func(ctx context.Context, cl client.WithWatch, object client.Object, opts ...client.DeleteOption) error {
				if err := cl.Delete(ctx, object, opts...); err != nil {
					return err
				}
				mc.writes = append(mc.writes, fmt.Sprintf("delete %T %s", object, object.GetName()))
				return nil
			},
		}).Build()
	return mc
}

// manager is a project manager over the cluster. hideNamespace makes its cache miss the namespace of the
// project, as a cache that has not seen it yet; the reads past the cache see it.
func (mc *modeCluster) manager(t *testing.T, hideNamespace bool) *Manager {
	t.Helper()
	cached := mc.server
	if hideNamespace {
		cached = interceptor.NewClient(mc.server.(client.WithWatch), interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if _, ok := obj.(*corev1.Namespace); ok && key.Name == "proj" {
					return apierrors.NewNotFound(corev1.Resource("namespaces"), key.Name)
				}
				return c.Get(ctx, key, obj, opts...)
			},
		})
	}
	return New(cached, &fakeHelmClient{applyResult: helm.ReleaseOutcome{Applied: true}}, logr.Discard(), WithAPIReader(mc.server))
}

func (mc *modeCluster) project(t *testing.T) *v1alpha3.Project {
	t.Helper()
	project := new(v1alpha3.Project)
	require.NoError(t, mc.server.Get(context.Background(), client.ObjectKey{Name: "proj"}, project))
	return project
}

func (mc *modeCluster) namespace(t *testing.T) *corev1.Namespace {
	t.Helper()
	namespace := new(corev1.Namespace)
	require.NoError(t, mc.server.Get(context.Background(), client.ObjectKey{Name: "proj"}, namespace))
	return namespace
}

// throughProject is a project managed through its namespace, as the adoption of the namespace makes it,
// with the generation its spec was last written at by the controller.
func throughProject(generation int64) *v1alpha3.Project {
	return &v1alpha3.Project{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "proj",
			UID:        "uid-project",
			Generation: generation,
			Finalizers: []string{v1alpha3.ProjectFinalizer},
			Labels:     map[string]string{v1alpha3.LabelManagedThroughNamespace: "true"},
			Annotations: map[string]string{
				v1alpha3.ProjectAnnotationAdoptedNamespaceUID:     "uid-proj",
				v1alpha3.ProjectAnnotationNamespaceOutsideRelease: "true",
				v1alpha3.ProjectAnnotationAdoptedGeneration:       fmt.Sprint(generation),
			},
		},
		Spec: v1alpha3.ProjectSpec{ProjectTemplateName: namespacemanager.TemplateSimple},
	}
}

func throughNamespace(labels map[string]string) *corev1.Namespace {
	all := map[string]string{
		v1alpha3.ResourceLabelProject:          "proj",
		v1alpha3.ResourceLabelHeritage:         v1alpha3.ResourceHeritageMultitenancy,
		v1alpha3.LabelManagedThroughNamespace: "true",
	}
	for k, v := range labels {
		all[k] = v
	}
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "uid-proj", Labels: all}}
}

func assertProjectDeleted(t *testing.T, mc *modeCluster) {
	t.Helper()
	project := new(v1alpha3.Project)
	err := mc.server.Get(context.Background(), client.ObjectKey{Name: "proj"}, project)
	require.True(t, apierrors.IsNotFound(err) || !project.DeletionTimestamp.IsZero(), "the project must be deleted, got %v", err)
}

// The namespace of a project managed through it was deleted directly, as read past the cache: the project
// goes with it, before anything could create the namespace again.
func TestHandleNamespaceMode_DeletesTheProjectWithItsNamespace(t *testing.T) {
	now := metav1.Now()
	terminating := throughNamespace(nil)
	terminating.DeletionTimestamp = &now
	terminating.Finalizers = []string{"kubernetes"}
	for name, ns := range map[string]*corev1.Namespace{"gone": nil, "terminating": terminating} {
		t.Run(name, func(t *testing.T) {
			objects := []client.Object{throughProject(1)}
			if ns != nil {
				objects = append(objects, ns)
			}
			mc := newModeCluster(t, objects...)
			m := mc.manager(t, false)
			before := testutil.ToFloat64(directNamespaceChanges.WithLabelValues(directChangeDelete))

			done, err := m.handleNamespaceMode(context.Background(), mc.project(t))
			require.NoError(t, err)
			assert.True(t, done)
			assertProjectDeleted(t, mc)
			assert.InDelta(t, before+1, testutil.ToFloat64(directNamespaceChanges.WithLabelValues(directChangeDelete)), 0, "a direct delete is counted")
		})
	}
}

// Both operations of the count of direct changes have a series from the start, so that the first change
// is an increase.
func TestDirectNamespaceChanges_StartAtZero(t *testing.T) {
	assert.Equal(t, 2, testutil.CollectAndCount(directNamespaceChanges))
}

// A cache that has not seen the namespace yet -- a new leader whose watch of namespaces lags -- does not
// make the project go: the namespace is read past the cache.
func TestHandleNamespaceMode_ACacheThatMissesTheNamespaceDoesNotDeleteTheProject(t *testing.T) {
	mc := newModeCluster(t, throughProject(1), throughNamespace(nil))
	m := mc.manager(t, true)

	_, err := m.Handle(context.Background(), mc.project(t))
	require.NoError(t, err)

	project := mc.project(t)
	assert.True(t, project.DeletionTimestamp.IsZero(), "the project must stay")
	assert.True(t, project.ManagedThroughNamespace())
	assert.NotContains(t, mc.writes, "delete *v1alpha3.Project proj")
	namespace := mc.namespace(t)
	assert.True(t, namespace.DeletionTimestamp.IsZero())
}

// A namespace there with another UID than the one the project managed through its namespace was made for
// was created under the name after that one was deleted (a CI job deleting and creating it): the project
// goes as with a deleted namespace, and its deletion leaves the new namespace alone, which becomes a project
// of its own again.
func TestHandleNamespaceMode_ANamespaceCreatedAgainDeletesTheProjectAndStays(t *testing.T) {
	recreated := throughNamespace(nil)
	recreated.UID = "uid-new"
	recreated.Finalizers = []string{"kubernetes"}
	// A template the deletion can render, so that it decides on the namespace rather than keep it.
	template := &v1alpha2.ProjectTemplate{ObjectMeta: metav1.ObjectMeta{Name: namespacemanager.TemplateSimple}}
	mc := newModeCluster(t, throughProject(1), recreated, template)
	m := mc.manager(t, false)

	done, err := m.handleNamespaceMode(context.Background(), mc.project(t))
	require.NoError(t, err)
	assert.True(t, done)
	assertProjectDeleted(t, mc)

	project := new(v1alpha3.Project)
	if err := mc.server.Get(context.Background(), client.ObjectKey{Name: "proj"}, project); err == nil {
		_, err := m.Delete(context.Background(), project)
		require.NoError(t, err)
	}
	namespace := mc.namespace(t)
	assert.Equal(t, "uid-new", string(namespace.UID))
	assert.True(t, namespace.DeletionTimestamp.IsZero(), "the namespace created again must not be deleted with the project")
}

// A project made for an existing namespace and managed through the Project takes over a namespace
// created again under its name -- by an older controller during a rollout, or by an administrator -- as
// a project takes over its namespace created again, and records its UID.
func TestHandleNamespaceMode_AProjectManagedThroughTheProjectTakesOverANamespaceCreatedAgain(t *testing.T) {
	project := throughProject(1)
	delete(project.Labels, v1alpha3.LabelManagedThroughNamespace)
	delete(project.Annotations, v1alpha3.ProjectAnnotationAdoptedGeneration)
	recreated := throughNamespace(nil)
	delete(recreated.Labels, v1alpha3.LabelManagedThroughNamespace)
	recreated.UID = "uid-new"
	mc := newModeCluster(t, project, recreated)
	m := mc.manager(t, false)

	done, err := m.handleNamespaceMode(context.Background(), mc.project(t))
	require.NoError(t, err)
	assert.False(t, done)
	got := mc.project(t)
	assert.True(t, got.DeletionTimestamp.IsZero(), "the project stays")
	assert.Equal(t, "uid-new", got.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID])
	assert.True(t, mc.namespace(t).DeletionTimestamp.IsZero())
}

// The project leaves the mode when its spec was changed by anybody but the controller, when it has a
// ProjectNamespace, and when the mode already ended on its namespace. The namespace loses the mode label
// first: while it carries it, the namespace may be deleted directly, which a project managed through the
// Project must not allow.
func TestHandleNamespaceMode_LeavesTheModeTheNamespaceFirst(t *testing.T) {
	changed := throughProject(1)
	changed.Generation = 2
	unrecorded := throughProject(1)
	delete(unrecorded.Annotations, v1alpha3.ProjectAnnotationAdoptedGeneration)
	pns := &v1alpha3.ProjectNamespace{ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "proj"}}
	ending := throughNamespace(nil)
	delete(ending.Labels, v1alpha3.LabelManagedThroughNamespace)

	tests := []struct {
		name    string
		objects []client.Object
		writes  []string
	}{
		{name: "the spec was changed", objects: []client.Object{changed, throughNamespace(nil)},
			writes: []string{"update *v1/Namespace proj", "update *v1alpha3.Project proj"}},
		{name: "no generation is recorded", objects: []client.Object{unrecorded, throughNamespace(nil)},
			writes: []string{"update *v1/Namespace proj", "update *v1alpha3.Project proj"}},
		{name: "a ProjectNamespace", objects: []client.Object{throughProject(1), throughNamespace(nil), pns},
			writes: []string{"update *v1/Namespace proj", "update *v1alpha3.Project proj"}},
		{name: "the namespace left the mode", objects: []client.Object{throughProject(1), ending},
			writes: []string{"update *v1alpha3.Project proj"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mc := newModeCluster(t, tt.objects...)
			m := mc.manager(t, false)

			done, err := m.handleNamespaceMode(context.Background(), mc.project(t))
			require.NoError(t, err)
			assert.False(t, done)

			want := make([]string, 0, len(tt.writes))
			for _, w := range tt.writes {
				want = append(want, map[string]string{
					"update *v1/Namespace proj":      "update *v1.Namespace proj",
					"update *v1alpha3.Project proj": "update *v1alpha3.Project proj",
				}[w])
			}
			assert.Equal(t, want, mc.writes, "the namespace leaves the mode before the project")
			project := mc.project(t)
			assert.False(t, project.ManagedThroughNamespace())
			assert.NotContains(t, project.Annotations, v1alpha3.ProjectAnnotationAdoptedGeneration)
			assert.Equal(t, "uid-proj", project.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID], "the project still says which namespace it was made for")
			assert.NotContains(t, mc.namespace(t).Labels, v1alpha3.LabelManagedThroughNamespace)
		})
	}
}

// A template parameter changed on the namespace goes into the spec of the project, with the template the
// adoption would pick; the generation of the write is recorded, so the write does not end the mode, and
// the next reconcile writes nothing.
func TestHandleNamespaceMode_TakesTheTemplateParametersOfTheNamespace(t *testing.T) {
	ns := throughNamespace(map[string]string{
		"security.deckhouse.io/pod-policy":         "restricted",
		"extended-monitoring.deckhouse.io/enabled": "",
	})
	ns.Annotations = map[string]string{naming.NodeSelectorAnnotation: "role=app"}
	mc := newModeCluster(t, throughProject(1), ns)
	m := mc.manager(t, false)
	before := testutil.ToFloat64(directNamespaceChanges.WithLabelValues(directChangeUpdate))

	done, err := m.handleNamespaceMode(context.Background(), mc.project(t))
	require.NoError(t, err)
	assert.False(t, done)
	assert.InDelta(t, before+1, testutil.ToFloat64(directNamespaceChanges.WithLabelValues(directChangeUpdate)), 0, "a direct change is counted")

	project := mc.project(t)
	assert.True(t, project.ManagedThroughNamespace())
	assert.Equal(t, namespacemanager.TemplateFor(mc.namespace(t)), project.Spec.ProjectTemplateName)
	assert.Equal(t, namespacemanager.TemplateDefault, project.Spec.ProjectTemplateName)
	assert.Equal(t, "Restricted", project.Spec.Parameters["podSecurityProfile"])
	assert.Equal(t, true, project.Spec.Parameters["extendedMonitoringEnabled"])
	assert.Equal(t, map[string]any{"annotations": map[string]any{naming.NodeSelectorAnnotation: "role=app"}}, project.Spec.Parameters["namespace"])
	assert.Equal(t, fmt.Sprint(project.Generation), project.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration])
	assert.Equal(t, int64(2), project.Generation)

	mc.writes = nil
	_, err = m.handleNamespaceMode(context.Background(), mc.project(t))
	require.NoError(t, err)
	assert.Empty(t, mc.writes, "the spec says what the namespace says: nothing to write")
	assert.InDelta(t, before+1, testutil.ToFloat64(directNamespaceChanges.WithLabelValues(directChangeUpdate)), 0, "nothing written, nothing counted")
	assert.True(t, mc.project(t).ManagedThroughNamespace(), "the write of the controller does not end the mode")
}

// A spec somebody changes between the read the mode was checked on and the write of the controller is not
// overwritten: the write is made on the resourceVersion read and fails, and the next reconcile sees the
// change and ends the mode.
func TestHandleNamespaceMode_DoesNotOverwriteAChangeMadeMeanwhile(t *testing.T) {
	ns := throughNamespace(map[string]string{"security.deckhouse.io/pod-policy": "restricted"})
	mc := newModeCluster(t, throughProject(1), ns)
	m := mc.manager(t, false)
	stale := mc.project(t)

	human := mc.project(t)
	human.Spec.Parameters = map[string]any{"podSecurityProfile": "Privileged"}
	require.NoError(t, mc.server.Update(context.Background(), human))

	_, err := m.handleNamespaceMode(context.Background(), stale)
	require.Error(t, err, "the write on the old resourceVersion fails")
	assert.Equal(t, "Privileged", mc.project(t).Spec.Parameters["podSecurityProfile"])

	_, err = m.handleNamespaceMode(context.Background(), mc.project(t))
	require.NoError(t, err)
	project := mc.project(t)
	assert.False(t, project.ManagedThroughNamespace(), "the change of the spec ends the mode")
	assert.Equal(t, "Privileged", project.Spec.Parameters["podSecurityProfile"])
}

// A namespace with the mode label whose Project is not managed through it -- the adoption labelled the
// namespace and the Project of the name was made by somebody else meanwhile, or a project left the mode
// halfway -- loses the label: it would let the namespace of a project managed through the Project be
// deleted directly.
func TestHandleNamespaceMode_TakesTheModeLabelOffTheNamespaceOfAProjectNotInTheMode(t *testing.T) {
	project := throughProject(1)
	delete(project.Labels, v1alpha3.LabelManagedThroughNamespace)
	delete(project.Annotations, v1alpha3.ProjectAnnotationAdoptedGeneration)
	mc := newModeCluster(t, project, throughNamespace(nil))
	m := mc.manager(t, false)

	done, err := m.handleNamespaceMode(context.Background(), mc.project(t))
	require.NoError(t, err)
	assert.False(t, done)
	assert.NotContains(t, mc.namespace(t).Labels, v1alpha3.LabelManagedThroughNamespace)
	assert.True(t, mc.project(t).DeletionTimestamp.IsZero())
}

// The spec is changed and the namespace is deleted before the project reconciles: the delete was admitted,
// as the namespace still carried the mode label, and the project goes with its namespace. The mode ends
// only when the reconcile sees the change; until then the namespace may be deleted directly.
func TestHandleNamespaceMode_ANamespaceDeletedBeforeTheChangeOfTheSpecIsSeen(t *testing.T) {
	project := throughProject(1)
	project.Generation = 2
	mc := newModeCluster(t, project)
	m := mc.manager(t, false)

	done, err := m.handleNamespaceMode(context.Background(), mc.project(t))
	require.NoError(t, err)
	assert.True(t, done)
	assertProjectDeleted(t, mc)
}

// While the project is managed through its namespace, the controller does not create a namespace that
// its cache does not see, and does not apply the template parameters to it: they are the namespace's.
func TestUpgradeResources_LeavesTheNamespaceOfAProjectManagedThroughIt(t *testing.T) {
	t.Run("a namespace the cache does not see", func(t *testing.T) {
		mc := newModeCluster(t, throughProject(1))
		m := mc.manager(t, false)
		fh := &fakeHelmClient{applyResult: helm.ReleaseOutcome{Applied: true}}
		m.helmClient = fh

		_, err := m.upgradeResources(context.Background(), mc.project(t), structuredTemplate())
		require.Error(t, err, "the reconcile is repeated, the resources are not upgraded")
		err = mc.server.Get(context.Background(), client.ObjectKey{Name: "proj"}, new(corev1.Namespace))
		assert.True(t, apierrors.IsNotFound(err), "the namespace must not be created again, got %v", err)
		assert.Zero(t, fh.upgradeCalls)
	})

	// The namespace is deleted after the cache showed it: the apply carries the UID of the namespace, so
	// the API server refuses it instead of bringing the namespace back.
	t.Run("a namespace deleted after the cache showed it", func(t *testing.T) {
		mc := newModeCluster(t, throughProject(1))
		shown := throughNamespace(nil)
		cached := interceptor.NewClient(mc.server.(client.WithWatch), interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if ns, ok := obj.(*corev1.Namespace); ok && key.Name == "proj" {
					shown.DeepCopyInto(ns)
					return nil
				}
				return c.Get(ctx, key, obj, opts...)
			},
		})
		m := New(cached, &fakeHelmClient{applyResult: helm.ReleaseOutcome{Applied: true, Namespace: renderedAdoptedNamespace()}},
			logr.Discard(), WithAPIReader(mc.server))
		project := mc.project(t)

		_, err := m.upgradeResources(context.Background(), project, structuredTemplate())
		require.ErrorIs(t, err, errNamespaceReplaced)
		err = mc.server.Get(context.Background(), client.ObjectKey{Name: "proj"}, new(corev1.Namespace))
		assert.True(t, apierrors.IsNotFound(err), "the namespace must not be created again, got %v", err)
	})

	t.Run("the template parameters", func(t *testing.T) {
		ns := throughNamespace(map[string]string{"security.deckhouse.io/pod-policy": "restricted"})
		mc := newModeCluster(t, throughProject(1), ns)
		m := mc.manager(t, false)
		rendered := renderedAdoptedNamespace()
		labels := rendered.GetLabels()
		labels["security.deckhouse.io/pod-policy"] = "baseline"
		rendered.SetLabels(labels)
		m.helmClient = &fakeHelmClient{applyResult: helm.ReleaseOutcome{Applied: true, Namespace: rendered}}

		_, err := m.upgradeResources(context.Background(), mc.project(t), structuredTemplate())
		require.NoError(t, err)
		assert.Equal(t, "restricted", mc.namespace(t).Labels["security.deckhouse.io/pod-policy"], "the render of an older spec does not overwrite the namespace")
	})
}

// A project made for a namespace and left alone by its owner stays in the mode across reconciles.
func TestHandle_KeepsAProjectManagedThroughItsNamespaceInTheMode(t *testing.T) {
	template := &v1alpha2.ProjectTemplate{ObjectMeta: metav1.ObjectMeta{Name: namespacemanager.TemplateSimple}}
	mc := newModeCluster(t, throughProject(1), throughNamespace(nil), template)
	m := mc.manager(t, false)

	for range 2 {
		_, err := m.Handle(context.Background(), mc.project(t))
		require.NoError(t, err)
	}
	project := mc.project(t)
	assert.True(t, project.ManagedThroughNamespace())
	assert.True(t, project.DeletionTimestamp.IsZero())
	assert.Equal(t, "true", mc.namespace(t).Labels[v1alpha3.LabelManagedThroughNamespace])
}
