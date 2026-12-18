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

package projectnamespace

import (
	"context"
	"maps"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"controller/apis/deckhouse.io/v1alpha1"
	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/edition"
	"controller/internal/naming"
	"controller/internal/quota"
)

func newReconciler(t *testing.T, objs ...client.Object) (*Reconciler, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, coordinationv1.AddToScheme, admissionregistrationv1.AddToScheme, v1alpha1.AddToScheme, v1alpha3.AddToScheme} {
		require.NoError(t, add(scheme))
	}
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(objs...).
		WithStatusSubresource(&v1alpha3.ProjectNamespace{}).
		Build()
	return &Reconciler{Client: c, Recorder: record.NewFakeRecorder(20)}, c
}

// mainNamespace is the rendered main namespace of a project: it carries the template-labels
// annotation the renderer writes, plus the given labels.
func mainNamespace(project, templateLabels string, labels map[string]string) *corev1.Namespace {
	all := map[string]string{v1alpha3.ResourceLabelProject: project}
	for k, v := range labels {
		all[k] = v
	}
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: project, Labels: all}}
	if templateLabels != "" {
		ns.Annotations = map[string]string{naming.TemplateLabelsAnnotation: templateLabels}
	}
	return ns
}

func projectNamespace(name, namespace, suffix string) *v1alpha3.ProjectNamespace {
	return &v1alpha3.ProjectNamespace{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Spec:       v1alpha3.ProjectNamespaceSpec{Name: suffix},
	}
}

func runReconcile(t *testing.T, r *Reconciler, namespace, name string) {
	t.Helper()
	_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: namespace, Name: name}})
	require.NoError(t, err)
}

func TestReconcile_CreatesNamespaceAndStatus(t *testing.T) {
	proj := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}}
	pn := projectNamespace("backend", "team-a", "backend")
	r, c := newReconciler(t, proj, pn, mainNamespace("team-a", "{}", nil))

	// first pass adds the finalizer, second creates the namespace and writes the status.
	runReconcile(t, r, "team-a", "backend")
	runReconcile(t, r, "team-a", "backend")

	ns := &corev1.Namespace{}
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "team-a-backend"}, ns))
	assert.Equal(t, "team-a", ns.Labels[v1alpha3.ResourceLabelProject])
	assert.Equal(t, v1alpha3.ResourceHeritageMultitenancy, ns.Labels[v1alpha3.ResourceLabelHeritage])
	assert.Equal(t, "backend", ns.Labels[v1alpha3.ResourceLabelProjectNamespace])

	got := &v1alpha3.ProjectNamespace{}
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Namespace: "team-a", Name: "backend"}, got))
	assert.Equal(t, "team-a-backend", got.Status.Namespace)
	assert.Contains(t, got.Finalizers, v1alpha3.ProjectNamespaceFinalizer)
	require.Len(t, got.Status.Conditions, 1)
	assert.Equal(t, corev1.ConditionTrue, got.Status.Conditions[0].Status)
}

// A project managed through its main namespace is deleted with that namespace, additional namespaces
// included. The first ProjectNamespace takes the project out of the mode, the main namespace first,
// before its namespace is created.
func TestReconcile_TheFirstProjectNamespaceEndsTheModeBeforeItsNamespace(t *testing.T) {
	proj := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{
		Name:        "team-a",
		Labels:      map[string]string{v1alpha3.LabelManagedThroughNamespace: "true"},
		Annotations: map[string]string{v1alpha3.ProjectAnnotationAdoptedGeneration: "1"},
	}}
	pn := projectNamespace("backend", "team-a", "backend")
	main := mainNamespace("team-a", "{}", map[string]string{v1alpha3.LabelManagedThroughNamespace: "true"})
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, coordinationv1.AddToScheme, admissionregistrationv1.AddToScheme, v1alpha1.AddToScheme, v1alpha3.AddToScheme} {
		require.NoError(t, add(scheme))
	}
	var writes []string
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(proj, pn, main).
		WithStatusSubresource(&v1alpha3.ProjectNamespace{}).
		WithInterceptorFuncs(interceptor.Funcs{
			Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
				switch obj.(type) {
				case *corev1.Namespace:
					writes = append(writes, "update namespace "+obj.GetName())
				case *v1alpha3.Project:
					writes = append(writes, "update project "+obj.GetName())
				}
				return cl.Update(ctx, obj, opts...)
			},
			Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if _, ok := obj.(*corev1.Namespace); ok {
					writes = append(writes, "create namespace "+obj.GetName())
				}
				return cl.Create(ctx, obj, opts...)
			},
		}).Build()
	r := &Reconciler{Client: c, Recorder: record.NewFakeRecorder(20)}

	runReconcile(t, r, "team-a", "backend")
	runReconcile(t, r, "team-a", "backend")

	require.GreaterOrEqual(t, len(writes), 3)
	assert.Equal(t, []string{"update namespace team-a", "update project team-a", "create namespace team-a-backend"}, writes[:3])
	got := new(v1alpha3.Project)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "team-a"}, got))
	assert.False(t, got.ManagedThroughNamespace())
	live := new(corev1.Namespace)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "team-a"}, live))
	assert.NotContains(t, live.Labels, v1alpha3.LabelManagedThroughNamespace)
}

// In an edition where a project has only its main namespace, a ProjectNamespace that gets past the
// webhook gets no namespace and no finalizer, and says why, while the reconciler does not retry it.
func TestReconcile_SingleNamespaceCreatesNoNamespace(t *testing.T) {
	proj := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}}
	pn := projectNamespace("backend", "team-a", "backend")
	r, c := newReconciler(t, proj, pn, mainNamespace("team-a", "{}", nil))
	r.SingleNamespace = true

	for range 2 {
		result, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "team-a", Name: "backend"}})
		require.NoError(t, err)
		assert.Zero(t, result)
	}

	err := c.Get(context.Background(), client.ObjectKey{Name: "team-a-backend"}, &corev1.Namespace{})
	assert.True(t, k8serrors.IsNotFound(err), "no namespace may be created, got %v", err)

	got := &v1alpha3.ProjectNamespace{}
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Namespace: "team-a", Name: "backend"}, got))
	assert.Empty(t, got.Status.Namespace)
	assert.NotContains(t, got.Finalizers, v1alpha3.ProjectNamespaceFinalizer)
	require.Len(t, got.Status.Conditions, 1)
	assert.Equal(t, corev1.ConditionFalse, got.Status.Conditions[0].Status)
	assert.Equal(t, edition.SingleNamespaceMessage, got.Status.Conditions[0].Message)
}

// After a switch to an edition with one namespace per project, the reconciler leaves the namespace that
// a ProjectNamespace made in another edition as it is: the template no longer reaches it, and the
// ProjectNamespace is not ready. Deleting the ProjectNamespace still deletes the namespace.
func TestReconcile_SingleNamespaceLeavesExistingNamespace(t *testing.T) {
	proj := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}}
	pn := projectNamespace("backend", "team-a", "backend")
	r, c := newReconciler(t, proj, pn, mainNamespace("team-a", `{"team":"a"}`, nil))
	reconciledNamespace(t, r, c)
	r.SingleNamespace = true

	setMainTemplateLabels(t, c, `{"team":"b"}`)
	runReconcile(t, r, "team-a", "backend")

	ns := &corev1.Namespace{}
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "team-a-backend"}, ns))
	assert.Equal(t, "a", ns.Labels["team"], "the namespace is left as it is")
	assert.Equal(t, "team-a", ns.Labels[v1alpha3.ResourceLabelProject], "the namespace keeps its labels for a switch back")
	got := &v1alpha3.ProjectNamespace{}
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Namespace: "team-a", Name: "backend"}, got))
	require.Len(t, got.Status.Conditions, 1)
	assert.Equal(t, corev1.ConditionFalse, got.Status.Conditions[0].Status)
	assert.Equal(t, edition.SingleNamespaceMessage, got.Status.Conditions[0].Message)

	require.NoError(t, c.Delete(context.Background(), got))
	runReconcile(t, r, "team-a", "backend")
	err := c.Get(context.Background(), client.ObjectKey{Name: "team-a-backend"}, &corev1.Namespace{})
	assert.True(t, k8serrors.IsNotFound(err), "the namespace goes with its ProjectNamespace, got %v", err)
	err = c.Get(context.Background(), client.ObjectKey{Namespace: "team-a", Name: "backend"}, got)
	assert.True(t, k8serrors.IsNotFound(err), "the ProjectNamespace is released once its finalizer is removed, got %v", err)
}

func TestReconcile_DeletionRemovesNamespaceAndFinalizer(t *testing.T) {
	proj := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}}
	pn := projectNamespace("backend", "team-a", "backend")
	r, c := newReconciler(t, proj, pn, mainNamespace("team-a", "{}", nil))

	runReconcile(t, r, "team-a", "backend")
	runReconcile(t, r, "team-a", "backend")

	// delete the object: the finalizer keeps it around (with DeletionTimestamp set) for cleanup.
	got := &v1alpha3.ProjectNamespace{}
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Namespace: "team-a", Name: "backend"}, got))
	require.NoError(t, c.Delete(context.Background(), got))

	runReconcile(t, r, "team-a", "backend")

	ns := &corev1.Namespace{}
	err := c.Get(context.Background(), client.ObjectKey{Name: "team-a-backend"}, ns)
	assert.True(t, k8serrors.IsNotFound(err), "the additional namespace must be deleted")

	err = c.Get(context.Background(), client.ObjectKey{Namespace: "team-a", Name: "backend"}, got)
	assert.True(t, k8serrors.IsNotFound(err), "the object must be gone once the finalizer is removed")
}

// The additional namespace is deleted on the UID that was read: a namespace created again under the
// same name, for the same project, meanwhile -- a stale cache still shows the old one -- is not
// deleted in its place. A namespace already on its way out is not deleted again.
func TestDeleteNamespace_DeletesOnlyTheNamespaceItRead(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, v1alpha3.AddToScheme(scheme))
	recreated := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name:   "team-a-backend",
		UID:    "new-namespace",
		Labels: map[string]string{v1alpha3.ResourceLabelProject: "team-a"},
	}}
	server := fake.NewClientBuilder().WithScheme(scheme).WithObjects(recreated).Build()
	// The cache has not seen the old namespace go yet.
	stale := interceptor.NewClient(server.(client.WithWatch), interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if err := c.Get(ctx, key, obj, opts...); err != nil {
				return err
			}
			if ns, ok := obj.(*corev1.Namespace); ok {
				ns.UID = "old-namespace"
			}
			return nil
		},
		// The API server refuses a delete whose UID precondition names another object.
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			options := new(client.DeleteOptions)
			options.ApplyOptions(opts)
			live := new(corev1.Namespace)
			if err := c.Get(ctx, client.ObjectKeyFromObject(obj), live); err != nil {
				return err
			}
			if options.Preconditions != nil && options.Preconditions.UID != nil && *options.Preconditions.UID != live.UID {
				return k8serrors.NewConflict(corev1.Resource("namespaces"), obj.GetName(), nil)
			}
			return c.Delete(ctx, obj, opts...)
		},
	})
	r := &Reconciler{Client: stale, Recorder: record.NewFakeRecorder(20)}

	require.NoError(t, r.deleteNamespace(context.Background(), "team-a-backend", "team-a"))

	got := new(corev1.Namespace)
	require.NoError(t, server.Get(context.Background(), client.ObjectKey{Name: "team-a-backend"}, got), "the namespace created again must stay")
	assert.Equal(t, types.UID("new-namespace"), got.UID)
}

func TestReconcile_ProjectGoneCleansUp(t *testing.T) {
	// no Project object: a ProjectNamespace whose project disappeared must clean up its namespace.
	pn := projectNamespace("backend", "team-a", "backend")
	pn.Finalizers = []string{v1alpha3.ProjectNamespaceFinalizer}
	existing := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name:   "team-a-backend",
		Labels: map[string]string{v1alpha3.ResourceLabelProject: "team-a"},
	}}
	r, c := newReconciler(t, pn, existing)

	runReconcile(t, r, "team-a", "backend")

	ns := &corev1.Namespace{}
	err := c.Get(context.Background(), client.ObjectKey{Name: "team-a-backend"}, ns)
	assert.True(t, k8serrors.IsNotFound(err), "the namespace of an orphaned ProjectNamespace must be removed")
}

// The additional namespaces of a deleted project follow its main namespace: when the deletion left the
// main namespace in place -- the template keeps it, or the template is gone and cannot say -- they stay
// too; while the project is still being deleted they wait for the main namespace to go; a deleted
// ProjectNamespace takes its namespace with it all the same.
func TestReconcile_AdditionalNamespacesFollowTheMainNamespace(t *testing.T) {
	now := metav1.Now()
	deleting := func() *v1alpha3.Project {
		return &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "team-a", DeletionTimestamp: &now,
			Finalizers: []string{v1alpha3.ProjectFinalizer}}}
	}
	main := func(terminating bool) *corev1.Namespace {
		ns := mainNamespace("team-a", "{}", nil)
		if terminating {
			ns.DeletionTimestamp = &now
			ns.Finalizers = []string{"kubernetes"}
		}
		return ns
	}
	tests := []struct {
		name       string
		project    *v1alpha3.Project
		main       *corev1.Namespace
		pnsDeleted bool
		deleted    bool
		requeue    bool
	}{
		{name: "the project is gone and its main namespace stays", main: main(false)},
		{name: "the project is being deleted and its main namespace is there", project: deleting(), main: main(false), requeue: true},
		{name: "the project is being deleted and its main namespace is terminating", project: deleting(), main: main(true), deleted: true},
		{name: "the project and its main namespace are gone", deleted: true},
		{name: "the ProjectNamespace is deleted", project: &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}}, main: main(false), pnsDeleted: true, deleted: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pn := projectNamespace("backend", "team-a", "backend")
			pn.Finalizers = []string{v1alpha3.ProjectNamespaceFinalizer}
			if tt.pnsDeleted {
				pn.DeletionTimestamp = &now
			}
			objects := []client.Object{pn, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
				Name: "team-a-backend", Labels: map[string]string{v1alpha3.ResourceLabelProject: "team-a"}}}}
			if tt.project != nil {
				objects = append(objects, tt.project)
			}
			if tt.main != nil {
				objects = append(objects, tt.main)
			}
			r, c := newReconciler(t, objects...)

			res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "team-a", Name: "backend"}})
			require.NoError(t, err)
			assert.Equal(t, tt.requeue, res.RequeueAfter > 0)
			err = c.Get(context.Background(), client.ObjectKey{Name: "team-a-backend"}, new(corev1.Namespace))
			assert.Equal(t, tt.deleted, k8serrors.IsNotFound(err), "the additional namespace deleted: %v", err)
		})
	}
}

func TestReconcile_RefusesForeignNamespace(t *testing.T) {
	proj := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}}
	pn := projectNamespace("backend", "team-a", "backend")
	foreign := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name:   "team-a-backend",
		Labels: map[string]string{v1alpha3.ResourceLabelProject: "team-b"},
	}}
	r, c := newReconciler(t, proj, pn, foreign)

	// the reconcile must fail because the target namespace is owned by another project.
	_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "team-a", Name: "backend"}})
	require.Error(t, err)

	// the foreign namespace must keep its owner.
	ns := &corev1.Namespace{}
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "team-a-backend"}, ns))
	assert.Equal(t, "team-b", ns.Labels[v1alpha3.ResourceLabelProject])
}

// reconciledNamespace runs the two passes a new ProjectNamespace needs (finalizer, then namespace) and
// returns the additional namespace.
func reconciledNamespace(t *testing.T, r *Reconciler, c client.Client) *corev1.Namespace {
	t.Helper()
	runReconcile(t, r, "team-a", "backend")
	runReconcile(t, r, "team-a", "backend")
	ns := &corev1.Namespace{}
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "team-a-backend"}, ns))
	return ns
}

func setMainTemplateLabels(t *testing.T, c client.Client, value string) {
	t.Helper()
	main := &corev1.Namespace{}
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "team-a"}, main))
	main.Annotations[naming.TemplateLabelsAnnotation] = value
	require.NoError(t, c.Update(context.Background(), main))
}

// TestReconcile_InheritsTemplateLabels: the additional namespace gets exactly the labels listed in the
// template-labels annotation of the main namespace, records them in its own annotation, and does not
// take labels an administrator put on the main namespace by hand.
func TestReconcile_InheritsTemplateLabels(t *testing.T) {
	proj := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}}
	pn := projectNamespace("backend", "team-a", "backend")
	pn.Labels = map[string]string{"team": "tenant-choice"}
	main := mainNamespace("team-a", `{"env":"prod","team":"backend"}`, map[string]string{
		"env": "prod", "team": "backend", "hand-made": "only-main", "security.deckhouse.io/pod-policy": "baseline",
	})
	r, c := newReconciler(t, proj, pn, main)

	ns := reconciledNamespace(t, r, c)
	assert.Equal(t, "prod", ns.Labels["env"])
	assert.Equal(t, "backend", ns.Labels["team"], "the ProjectNamespace's own labels are never read")
	assert.NotContains(t, ns.Labels, "hand-made", "a label set by hand on the main namespace is not inherited")
	assert.Equal(t, "baseline", ns.Labels["security.deckhouse.io/pod-policy"], "the fixed inherited labels stay")
	assert.JSONEq(t, `{"env":"prod","team":"backend"}`, ns.Annotations[naming.TemplateLabelsAnnotation])
}

// TestReconcile_FollowsTemplateLabelChanges: a changed value is updated, a key the template no longer
// sets is removed, and a label the administrator put on the additional namespace is left alone.
func TestReconcile_FollowsTemplateLabelChanges(t *testing.T) {
	proj := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}}
	pn := projectNamespace("backend", "team-a", "backend")
	r, c := newReconciler(t, proj, pn, mainNamespace("team-a", `{"env":"prod","tier":"gold"}`, nil))

	ns := reconciledNamespace(t, r, c)
	ns.Labels["admin-note"] = "keep-me"
	require.NoError(t, c.Update(context.Background(), ns))

	setMainTemplateLabels(t, c, `{"env":"staging"}`)
	ns = reconciledNamespace(t, r, c)

	assert.Equal(t, "staging", ns.Labels["env"])
	assert.NotContains(t, ns.Labels, "tier", "a key the template dropped is removed")
	assert.Equal(t, "keep-me", ns.Labels["admin-note"], "a label that was never the template's is untouched")
	assert.JSONEq(t, `{"env":"staging"}`, ns.Annotations[naming.TemplateLabelsAnnotation])

	recorder, ok := r.Recorder.(*record.FakeRecorder)
	require.True(t, ok)
	assert.Empty(t, recorder.Events, "a change of the template is not a restored hand edit")
}

// TestReconcile_RevertsAHandEditOfATemplateLabel: the template owns its labels on the additional
// namespace; a direct edit is put back and reported with a Warning event.
func TestReconcile_RevertsAHandEditOfATemplateLabel(t *testing.T) {
	proj := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}}
	pn := projectNamespace("backend", "team-a", "backend")
	r, c := newReconciler(t, proj, pn, mainNamespace("team-a", `{"env":"prod"}`, nil))

	ns := reconciledNamespace(t, r, c)
	ns.Labels["env"] = "dev"
	require.NoError(t, c.Update(context.Background(), ns))

	ns = reconciledNamespace(t, r, c)
	assert.Equal(t, "prod", ns.Labels["env"])

	recorder, ok := r.Recorder.(*record.FakeRecorder)
	require.True(t, ok)
	select {
	case event := <-recorder.Events:
		assert.Contains(t, event, "Warning")
		assert.Contains(t, event, "env")
	default:
		t.Fatal("reverting a hand edit must emit an event")
	}
}

// TestReconcile_TemplateLabelsCannotOverrideModuleKeys: even if the annotation lists a module-owned or
// GitOps tracking key, the additional namespace keeps its own ownership labels and does not get the
// tracking label.
func TestReconcile_TemplateLabelsCannotOverrideModuleKeys(t *testing.T) {
	proj := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}}
	pn := projectNamespace("backend", "team-a", "backend")
	annotation := `{"projects.deckhouse.io/project":"team-b","projects.deckhouse.io/project-namespace":"x","heritage":"deckhouse","app.kubernetes.io/instance":"argo","ok":"yes"}`
	r, c := newReconciler(t, proj, pn, mainNamespace("team-a", annotation, nil))

	ns := reconciledNamespace(t, r, c)
	assert.Equal(t, "team-a", ns.Labels[v1alpha3.ResourceLabelProject])
	assert.Equal(t, "backend", ns.Labels[v1alpha3.ResourceLabelProjectNamespace])
	assert.Equal(t, v1alpha3.ResourceHeritageMultitenancy, ns.Labels[v1alpha3.ResourceLabelHeritage])
	assert.NotContains(t, ns.Labels, "app.kubernetes.io/instance")
	assert.Equal(t, "yes", ns.Labels["ok"])
	assert.JSONEq(t, `{"ok":"yes"}`, ns.Annotations[naming.TemplateLabelsAnnotation])
}

// TestReconcile_WaitsForARenderedMainNamespace: without the main namespace, or before the renderer has
// written its template labels, a new additional namespace is not created (it would miss the labels a
// restriction may rely on) and an existing one is not touched.
func TestReconcile_WaitsForARenderedMainNamespace(t *testing.T) {
	for name, main := range map[string]*corev1.Namespace{
		"no main namespace":        nil,
		"no annotation yet":        mainNamespace("team-a", "", nil),
		"an unreadable annotation": mainNamespace("team-a", "not json", nil),
	} {
		t.Run(name, func(t *testing.T) {
			proj := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}}
			pn := projectNamespace("backend", "team-a", "backend")
			pn.Finalizers = []string{v1alpha3.ProjectNamespaceFinalizer}
			objs := []client.Object{proj, pn}
			if main != nil {
				objs = append(objs, main)
			}
			r, c := newReconciler(t, objs...)

			_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "team-a", Name: "backend"}})
			require.Error(t, err)

			ns := &corev1.Namespace{}
			assert.True(t, k8serrors.IsNotFound(c.Get(context.Background(), client.ObjectKey{Name: "team-a-backend"}, ns)))

			got := &v1alpha3.ProjectNamespace{}
			require.NoError(t, c.Get(context.Background(), client.ObjectKey{Namespace: "team-a", Name: "backend"}, got))
			require.Len(t, got.Status.Conditions, 1)
			assert.Equal(t, corev1.ConditionFalse, got.Status.Conditions[0].Status)
			assert.Contains(t, got.Status.Conditions[0].Message, "team-a")
		})
	}

	t.Run("an existing namespace keeps its labels", func(t *testing.T) {
		proj := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}}
		pn := projectNamespace("backend", "team-a", "backend")
		pn.Finalizers = []string{v1alpha3.ProjectNamespaceFinalizer}
		existing := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name:        "team-a-backend",
			Labels:      map[string]string{v1alpha3.ResourceLabelProject: "team-a", "env": "prod"},
			Annotations: map[string]string{naming.TemplateLabelsAnnotation: `{"env":"prod"}`},
		}}
		r, c := newReconciler(t, proj, pn, existing, mainNamespace("team-a", "", nil))

		_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "team-a", Name: "backend"}})
		require.Error(t, err)

		ns := &corev1.Namespace{}
		require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "team-a-backend"}, ns))
		assert.Equal(t, "prod", ns.Labels["env"])
	})
}

// TestReconcile_SecondPassWritesNothing: an unchanged project must not rewrite the namespace, or the
// namespace watch would loop.
func TestReconcile_SecondPassWritesNothing(t *testing.T) {
	proj := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}}
	pn := projectNamespace("backend", "team-a", "backend")
	r, c := newReconciler(t, proj, pn, mainNamespace("team-a", `{"b":"2","a":"1"}`, nil))

	before := reconciledNamespace(t, r, c)
	after := reconciledNamespace(t, r, c)
	assert.Equal(t, before.ResourceVersion, after.ResourceVersion)
}

// TestNewNamespaceLabelsIsWhatTheReconcilerSets: the grant policy status predicts the labels of a new
// additional namespace with NewNamespaceLabels; it must be exactly what ensureNamespace gives a fresh
// namespace, apart from the label derived from the ProjectNamespace name.
func TestNewNamespaceLabelsIsWhatTheReconcilerSets(t *testing.T) {
	proj := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}}
	pn := projectNamespace("backend", "team-a", "backend")
	main := mainNamespace("team-a", `{"env":"prod","app.kubernetes.io/instance":"argo","heritage":"forged"}`, map[string]string{
		"env": "prod", "hand-made": "only-main", "security.deckhouse.io/pod-policy": "baseline",
		"extended-monitoring.deckhouse.io/enabled": "", v1alpha3.ResourceLabelTemplate: "default",
	})
	r, c := newReconciler(t, proj, pn, main)

	ns := reconciledNamespace(t, r, c)
	predicted, err := NewNamespaceLabels(main, "team-a")
	require.NoError(t, err)

	got := maps.Clone(ns.Labels)
	delete(got, v1alpha3.ResourceLabelProjectNamespace)
	assert.Equal(t, predicted, got)
}

// TestReconcile_RevertsAHandRemovalOfATemplateLabel: a template label removed by hand from an additional
// namespace comes back, and the removal is reported like any other hand edit.
func TestReconcile_RevertsAHandRemovalOfATemplateLabel(t *testing.T) {
	proj := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}}
	pn := projectNamespace("backend", "team-a", "backend")
	r, c := newReconciler(t, proj, pn, mainNamespace("team-a", `{"env":"prod"}`, nil))

	ns := reconciledNamespace(t, r, c)
	delete(ns.Labels, "env")
	require.NoError(t, c.Update(context.Background(), ns))

	ns = reconciledNamespace(t, r, c)
	assert.Equal(t, "prod", ns.Labels["env"])

	recorder, ok := r.Recorder.(*record.FakeRecorder)
	require.True(t, ok)
	select {
	case event := <-recorder.Events:
		assert.Contains(t, event, "Warning")
		assert.Contains(t, event, `env="prod" (was removed)`)
	default:
		t.Fatal("restoring a removed template label must emit an event")
	}
}

// A namespace of a project with a ProjectQuotaStatus carries the pending quota label from the request that
// creates it, so the guard policy holds it until its quota is calculated; an existing namespace is left
// to the ProjectQuotaStatus controller.
func TestReconcile_LabelsANewNamespaceOfAProjectWithAQuota(t *testing.T) {
	tests := []struct {
		name     string
		objects  []client.Object
		expected string
	}{
		{name: "a project with a quota", objects: []client.Object{&v1alpha1.ProjectQuotaStatus{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}}}, expected: quota.LabelPending},
		{name: "a project without a quota"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			proj := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}}
			objects := append([]client.Object{proj, projectNamespace("backend", "team-a", "backend"), mainNamespace("team-a", "{}", nil)}, tt.objects...)
			r, c := newReconciler(t, objects...)

			runReconcile(t, r, "team-a", "backend")
			runReconcile(t, r, "team-a", "backend")

			ns := &corev1.Namespace{}
			require.NoError(t, c.Get(context.Background(), types.NamespacedName{Name: "team-a-backend"}, ns))
			assert.Equal(t, tt.expected, ns.Labels[quota.NamespaceLabel])
			pns := &v1alpha3.ProjectNamespace{}
			require.NoError(t, c.Get(context.Background(), types.NamespacedName{Namespace: "team-a", Name: "backend"}, pns))
			var ready *v1alpha3.Condition
			for i := range pns.Status.Conditions {
				if pns.Status.Conditions[i].Type == v1alpha3.ProjectNamespaceConditionReady {
					ready = &pns.Status.Conditions[i]
				}
			}
			require.NotNil(t, ready)
			if tt.expected == quota.LabelPending {
				assert.Equal(t, corev1.ConditionFalse, ready.Status, "the quota holds the namespace")
			} else {
				assert.Equal(t, corev1.ConditionTrue, ready.Status)
			}

			// a later reconcile does not touch the label of an existing namespace
			ns.Labels[quota.NamespaceLabel] = "set-by-the-quota-controller"
			require.NoError(t, c.Update(context.Background(), ns))
			runReconcile(t, r, "team-a", "backend")
			require.NoError(t, c.Get(context.Background(), types.NamespacedName{Name: "team-a-backend"}, ns))
			assert.Equal(t, "set-by-the-quota-controller", ns.Labels[quota.NamespaceLabel])
		})
	}
}

func TestReconcileReadsReleaseMarkerBeforeFirstNamespace(t *testing.T) {
	p := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}}
	pn := projectNamespace("backend", p.Name, "backend")
	ns := mainNamespace(p.Name, "{}", map[string]string{v1alpha3.LabelManagedThroughNamespace: "true"})
	r, c := newReconciler(t, p, pn, ns)
	marked := p.DeepCopy()
	marked.Annotations = map[string]string{v1alpha3.ProjectAnnotationReleasedFromTemplate: "unknown"}
	_, r.reader = newReconciler(t, marked)
	runReconcile(t, r, p.Name, pn.Name)
	require.True(t, k8serrors.IsNotFound(c.Get(t.Context(), client.ObjectKey{Name: "team-a-backend"}, new(corev1.Namespace))))
	got := new(corev1.Namespace)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(ns), got))
	require.Equal(t, "true", got.Labels[v1alpha3.LabelManagedThroughNamespace])
	claim := new(v1alpha3.ProjectNamespace)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(pn), claim))
	require.Empty(t, claim.Finalizers)
}
