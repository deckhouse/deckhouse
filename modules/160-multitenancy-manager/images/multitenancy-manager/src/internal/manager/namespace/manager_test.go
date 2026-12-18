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
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/go-logr/logr/funcr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/helm"
)

func newManager(t *testing.T, objs ...client.Object) (*Manager, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		corev1.AddToScheme, v1alpha3.AddToScheme,
	} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
	return New(c, logr.Discard()), c
}

func namespace(name string, labels, annotations map[string]string) *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID("uid-" + name), Labels: labels, Annotations: annotations}}
}

func project(name string, labels map[string]string, template string) *v1alpha3.Project {
	return &v1alpha3.Project{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels},
		Spec:       v1alpha3.ProjectSpec{ProjectTemplateName: template},
	}
}

// A namespace just created is adopted at once: the adoption stamps nothing, so there is no Helm
// install to wait for.
func TestAdopt_AdoptsAYoungNamespaceAtOnce(t *testing.T) {
	ns := namespace("foo", nil, nil)
	ns.CreationTimestamp = metav1.Now()
	m, c := newManager(t, ns)

	res, err := m.Adopt(context.Background(), ns)
	require.NoError(t, err)
	assert.Zero(t, res.RequeueAfter)

	got := new(v1alpha3.Project)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, got))
	assert.True(t, got.NamespaceOutsideRelease())
	assert.True(t, got.Adopted())
}

// The namespace of a Project made before -- whose release holds the namespace -- is stamped for the
// release, and the stamp still waits for a Helm or Argo install that created the namespace a moment ago.
func TestAdopt_HoldsOffTheStampOfAYoungNamespace(t *testing.T) {
	ns := namespace("foo", nil, nil)
	ns.CreationTimestamp = metav1.Now()
	m, c := newManager(t, ns, project("foo", nil, TemplateSimple))

	res, err := m.Adopt(context.Background(), ns)
	require.NoError(t, err)
	assert.Greater(t, res.RequeueAfter, time.Duration(0))
	assert.LessOrEqual(t, res.RequeueAfter, helm.AdoptGracePeriod)

	updated := new(corev1.Namespace)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, updated))
	assert.NotContains(t, updated.Annotations, helm.ResourceAnnotationReleaseName)
}

// The template and the parameters of an adopted project come from the namespace as read past the cache:
// a copy from the cache that misses a label set a moment ago would make the first render take it off.
func TestAdopt_BuildsTheProjectFromTheLiveNamespace(t *testing.T) {
	live := namespace("foo", map[string]string{"security.deckhouse.io/pod-policy": "restricted"}, nil)
	m, c := newManager(t, live)
	stale := namespace("foo", nil, nil)

	_, err := m.Adopt(context.Background(), stale)
	require.NoError(t, err)

	got := new(v1alpha3.Project)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, got))
	assert.Equal(t, TemplateFor(live), got.Spec.ProjectTemplateName)
	assert.Equal(t, ParametersFor(live, TemplateFor(live)), got.Spec.Parameters)
	assert.NotEqual(t, ParametersFor(stale, TemplateFor(stale)), got.Spec.Parameters, "the test must tell the two apart")
}

// A project made for a namespace is managed through the namespace: both get the mode label, the namespace
// first, and the project records the generation of its spec the adoption wrote.
func TestAdopt_ManagesTheProjectThroughTheNamespace(t *testing.T) {
	ns := namespace("foo", map[string]string{"team": "a"}, nil)
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, v1alpha3.AddToScheme(scheme))
	var writes []string
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns).WithInterceptorFuncs(interceptor.Funcs{
		Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if _, ok := obj.(*corev1.Namespace); ok && obj.GetLabels()[v1alpha3.LabelManagedThroughNamespace] == "true" {
				writes = append(writes, "label the namespace")
			}
			return cl.Update(ctx, obj, opts...)
		},
		Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if _, ok := obj.(*v1alpha3.Project); ok {
				writes = append(writes, "create the project")
			}
			return cl.Create(ctx, obj, opts...)
		},
	}).Build()
	m := New(c, logr.Discard())

	_, err := m.Adopt(context.Background(), ns)
	require.NoError(t, err)

	assert.Equal(t, []string{"label the namespace", "create the project"}, writes)
	project := new(v1alpha3.Project)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, project))
	assert.True(t, project.ManagedThroughNamespace())
	assert.Equal(t, "1", project.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration])
	assert.Equal(t, "uid-foo", project.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID])
	live := new(corev1.Namespace)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, live))
	assert.Equal(t, "true", live.Labels[v1alpha3.LabelManagedThroughNamespace])
	assert.Equal(t, "a", live.Labels["team"])
}

func TestAdopt_YoungForeignReleaseIsImmediate(t *testing.T) {
	ns := namespace("foo", nil, map[string]string{
		helm.ResourceAnnotationReleaseName:      "foo",
		helm.ResourceAnnotationReleaseNamespace: "foo",
	})
	ns.CreationTimestamp = metav1.Now()
	m, c := newManager(t, ns)

	res, err := m.Adopt(context.Background(), ns)
	require.NoError(t, err)
	assert.Zero(t, res.RequeueAfter)

	got := new(v1alpha3.Project)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, got))
	assert.Equal(t, TemplateSimple, got.Spec.ProjectTemplateName)

	updated := new(corev1.Namespace)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, updated))
	assert.Equal(t, "foo", updated.Annotations[helm.ResourceAnnotationReleaseName])
	assert.Equal(t, "foo", updated.Annotations[helm.ResourceAnnotationReleaseNamespace])
	assert.NotEqual(t, helm.ManagedByHelm, updated.Labels[helm.ResourceLabelManagedBy])
}

func TestAdopt_OldNamespaceAdoptsImmediately(t *testing.T) {
	ns := namespace("foo", nil, nil)
	ns.CreationTimestamp = metav1.NewTime(time.Now().Add(-helm.AdoptGracePeriod - time.Second))
	m, c := newManager(t, ns)

	res, err := m.Adopt(context.Background(), ns)
	require.NoError(t, err)
	assert.Zero(t, res.RequeueAfter)

	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, new(v1alpha3.Project)))
}

// A namespace named like a virtual project has no project to be adopted into: the Project of that name
// is the virtual one. Adopt says so, leaves the namespace as it is and does not ask for a retry.
func TestAdopt_NamespaceNamedLikeVirtualProjectIsLeftAlone(t *testing.T) {
	for _, name := range []string{v1alpha3.DeckhouseProjectName, v1alpha3.DefaultProjectName} {
		t.Run(name, func(t *testing.T) {
			ns := namespace(name, nil, nil)
			virtual := project(name, map[string]string{v1alpha3.ProjectLabelVirtualProject: "true"}, v1alpha3.VirtualProjectTemplateName)
			m, c := newManager(t, ns, virtual)
			var logged []string
			m.logger = funcr.New(func(prefix, args string) { logged = append(logged, prefix+args) }, funcr.Options{})

			res, err := m.Adopt(context.Background(), ns)
			require.NoError(t, err)
			assert.Zero(t, res, "a retry would change nothing")

			require.Len(t, logged, 1)
			assert.Contains(t, logged[0], "named like a virtual project")
			assert.Contains(t, logged[0], name)

			got := new(corev1.Namespace)
			require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: name}, got))
			assert.Equal(t, ns.Labels, got.Labels, "no project owns the namespace, so Helm is not handed it")
			assert.Empty(t, got.Annotations[helm.ResourceAnnotationReleaseName])

			projects := new(v1alpha3.ProjectList)
			require.NoError(t, c.List(context.Background(), projects))
			require.Len(t, projects.Items, 1)
			assert.Equal(t, virtual.Spec, projects.Items[0].Spec)
		})
	}
}

func TestAdopt_CreatesFullProject(t *testing.T) {
	ns := namespace("foo", map[string]string{"team": "blue"}, map[string]string{"note": "hi"})
	m, c := newManager(t, ns)

	_, err := m.Adopt(context.Background(), ns)
	require.NoError(t, err)

	got := new(v1alpha3.Project)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, got))
	assert.Equal(t, TemplateSimple, got.Spec.ProjectTemplateName)
	assert.NotContains(t, got.Labels, v1alpha3.ProjectLabelManagedByNamespace)

	// the labels and annotations of the namespace stay its own: the project does not declare them.
	assert.NotContains(t, got.Spec.Parameters, "namespace")

	// The namespace stays out of the release of the project: the Project records its UID, and the
	// namespace is not handed over to Helm.
	assert.Equal(t, "uid-foo", got.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID])
	assert.True(t, got.NamespaceOutsideRelease())
	updated := new(corev1.Namespace)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, updated))
	assert.NotContains(t, updated.Labels, helm.ResourceLabelManagedBy)
	assert.NotContains(t, updated.Annotations, helm.ResourceAnnotationReleaseName)
	assert.NotContains(t, updated.Annotations, helm.ResourceAnnotationReleaseNamespace)
	assert.False(t, controllerutil.ContainsFinalizer(updated, v1alpha3.NamespaceFinalizerManagedProject))
}

// A namespace that a tool created with its own app.kubernetes.io/managed-by label, Pulumi for one,
// keeps the label: the project does not take the namespace into its release.
func TestAdopt_LeavesTheManagedByLabelOfTheCreator(t *testing.T) {
	ns := namespace("foo", map[string]string{helm.ResourceLabelManagedBy: "pulumi"}, nil)
	m, c := newManager(t, ns)

	_, err := m.Adopt(context.Background(), ns)
	require.NoError(t, err)

	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, new(v1alpha3.Project)))
	updated := new(corev1.Namespace)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, updated))
	assert.Equal(t, "pulumi", updated.Labels[helm.ResourceLabelManagedBy])
	assert.NotContains(t, updated.Annotations, helm.ResourceAnnotationReleaseName)
}

// The Project made for the namespace already exists, and its reconcile has not labelled the namespace
// yet, so the namespace is still a candidate and comes back here. It must not be handed over to Helm
// on the way: that would overwrite the managed-by label of whoever created it.
func TestAdopt_DoesNotStampTheNamespaceOfAnAdoptedProject(t *testing.T) {
	ns := namespace("foo", map[string]string{helm.ResourceLabelManagedBy: "pulumi"}, nil)
	adopted := project("foo", nil, TemplateSimple)
	adopted.Annotations = map[string]string{
		v1alpha3.ProjectAnnotationAdoptedNamespaceUID:     "uid-foo",
		v1alpha3.ProjectAnnotationNamespaceOutsideRelease: "true",
	}
	m, c := newManager(t, ns, adopted)

	_, err := m.Adopt(context.Background(), ns)
	require.NoError(t, err)

	updated := new(corev1.Namespace)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, updated))
	assert.Equal(t, "pulumi", updated.Labels[helm.ResourceLabelManagedBy])
	assert.NotContains(t, updated.Annotations, helm.ResourceAnnotationReleaseName)
}

func TestAdopt_PicksTemplateFromNamespaceState(t *testing.T) {
	ns := namespace("foo", map[string]string{
		labelSecurityScanning: "",
		labelPodPolicy:        "restricted",
	}, nil)
	m, c := newManager(t, ns)

	_, err := m.Adopt(context.Background(), ns)
	require.NoError(t, err)

	got := new(v1alpha3.Project)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, got))
	assert.Equal(t, TemplateSecure, got.Spec.ProjectTemplateName)
	assert.Equal(t, podSecurityProfileRestricted, got.Spec.Parameters["podSecurityProfile"])
	assert.Equal(t, networkPolicyNotRestricted, got.Spec.Parameters["networkPolicy"])
	assert.Equal(t, true, got.Spec.Parameters["securityScanningEnabled"])
}

func TestAdopt_StampsHelmWhenProjectExists(t *testing.T) {
	ns := namespace("bar", nil, nil)
	existing := project("bar", nil, TemplateDefault)
	m, c := newManager(t, ns, existing)

	_, err := m.Adopt(context.Background(), ns)
	require.NoError(t, err)

	got := new(v1alpha3.Project)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "bar"}, got))
	assert.Equal(t, TemplateDefault, got.Spec.ProjectTemplateName, "the existing project must be left alone")

	updated := new(corev1.Namespace)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "bar"}, updated))
	assert.Equal(t, helm.ManagedByHelm, updated.Labels[helm.ResourceLabelManagedBy])
	assert.Equal(t, "bar", updated.Annotations[helm.ResourceAnnotationReleaseName])
	assert.Equal(t, "", updated.Annotations[helm.ResourceAnnotationReleaseNamespace])
}

// A namespace created while the Project of its name is still being deleted gets a project of its own
// once that Project is gone. Nothing else wakes the namespace up afterwards -- the controller does not
// watch Projects -- so the adoption is retried until then, and the namespace is not touched meanwhile.
func TestAdopt_WaitsForTheDeletedProjectOfItsNameToGo(t *testing.T) {
	ns := namespace("bar", nil, nil)
	deletedAt := metav1.Now()
	deleting := project("bar", nil, TemplateDefault)
	deleting.Finalizers = []string{v1alpha3.ProjectFinalizer}
	deleting.DeletionTimestamp = &deletedAt
	m, c := newManager(t, ns, deleting)

	res, err := m.Adopt(context.Background(), ns)
	require.NoError(t, err)
	assert.Greater(t, res.RequeueAfter, time.Duration(0), "the adoption must be retried once the deleted project is gone")

	updated := new(corev1.Namespace)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "bar"}, updated))
	assert.Empty(t, updated.Labels[helm.ResourceLabelManagedBy], "the namespace must not be stamped for a release that is going away")
	assert.Empty(t, updated.Annotations[helm.ResourceAnnotationReleaseName])

	// Once the deleted project is gone, the retry adopts the namespace.
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "bar"}, deleting))
	deleting.Finalizers = nil
	require.NoError(t, c.Update(context.Background(), deleting))
	res, err = m.Adopt(context.Background(), updated)
	require.NoError(t, err)
	assert.Zero(t, res.RequeueAfter)
	got := new(v1alpha3.Project)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "bar"}, got))
	assert.True(t, got.DeletionTimestamp.IsZero(), "a new project must be made for the namespace")
}

// A namespace in the mode deleted and created again under its name while the controller was stopped
// finds the Project made for the namespace deleted before: the reconcile of that project deletes it, and
// the namespace is adopted once it is gone. The adoption returned at the Project before, and nothing woke
// the namespace up after the project was deleted: it stayed out of every project until its next change.
func TestAdopt_WaitsForTheProjectOfTheNamespaceDeletedBefore(t *testing.T) {
	ctx := context.Background()
	inMode := map[string]string{v1alpha3.LabelManagedThroughNamespace: "true"}
	madeFor := func(name, uid string, labels map[string]string) *v1alpha3.Project {
		p := project(name, labels, TemplateDefault)
		p.Annotations = map[string]string{
			v1alpha3.ProjectAnnotationAdoptedNamespaceUID:     uid,
			v1alpha3.ProjectAnnotationNamespaceOutsideRelease: "true",
			v1alpha3.ProjectAnnotationAdoptedGeneration:       "1",
		}
		return p
	}
	created := namespace("created-again", nil, nil)
	stale := madeFor("created-again", "uid-deleted-before", inMode)
	m, c := newManager(t, created, stale)

	res, err := m.Adopt(ctx, created)
	require.NoError(t, err)
	assert.Equal(t, deletedProjectPoll, res.RequeueAfter, "the adoption is retried until the project of the namespace deleted before is gone")
	live := new(corev1.Namespace)
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: "created-again"}, live))
	assert.NotContains(t, live.Labels, v1alpha3.LabelManagedThroughNamespace, "the namespace is not adopted into the project that is going")
	got := new(v1alpha3.Project)
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: "created-again"}, got))
	assert.Equal(t, "uid-deleted-before", got.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID], "the project is left to its reconcile")

	// The reconcile of the project deletes it; the retry adopts the namespace.
	require.NoError(t, c.Delete(ctx, got))
	res, err = m.Adopt(ctx, live)
	require.NoError(t, err)
	assert.Zero(t, res.RequeueAfter)
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: "created-again"}, got))
	assert.Equal(t, "uid-created-again", got.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID])
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: "created-again"}, live))
	assert.Equal(t, "true", live.Labels[v1alpha3.LabelManagedThroughNamespace])

	// The project of the namespace itself waits for its first reconcile, and a project out of the mode
	// takes over a namespace created again under its name: neither is deleted, so neither is waited for.
	for name, existing := range map[string]*v1alpha3.Project{
		"adopted":    madeFor("adopted", "uid-adopted", inMode),
		"taken-over": madeFor("taken-over", "uid-deleted-before", nil),
	} {
		ns := namespace(name, nil, nil)
		m, _ := newManager(t, ns, existing)
		res, err := m.Adopt(ctx, ns)
		require.NoError(t, err, name)
		assert.Zero(t, res.RequeueAfter, name)
	}
}

func TestAdopt_StampsTruncatedHelmReleaseName(t *testing.T) {
	name := "t-mtm61-" + strings.Repeat("x", 53)
	require.Equal(t, 61, len(name))
	ns := namespace(name, nil, nil)
	// A Project of the name that the adoption did not make takes the namespace into its release.
	m, c := newManager(t, ns, project(name, nil, TemplateSimple))

	_, err := m.Adopt(context.Background(), ns)
	require.NoError(t, err)

	updated := new(corev1.Namespace)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: name}, updated))
	rel := helm.ReleaseName(name)
	assert.NotEqual(t, name, rel)
	assert.Equal(t, rel, updated.Annotations[helm.ResourceAnnotationReleaseName])
}

func TestAdopt_Idempotent(t *testing.T) {
	ns := namespace("foo", nil, nil)
	m, c := newManager(t, ns)

	_, err := m.Adopt(context.Background(), ns)
	require.NoError(t, err)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, ns))
	_, err = m.Adopt(context.Background(), ns)
	require.NoError(t, err)

	projects := new(v1alpha3.ProjectList)
	require.NoError(t, c.List(context.Background(), projects))
	assert.Len(t, projects.Items, 1)
}

// TestAdopt_SkipsTerminatingNamespace: a namespace that is being deleted gets no Project and no Helm
// ownership. Its Project would outlive it and have the project reconcile recreate the namespace.
func TestAdopt_SkipsTerminatingNamespace(t *testing.T) {
	ns := namespace("foo", nil, nil)
	ns.Finalizers = []string{"kubernetes"}
	m, c := newManager(t, ns)
	require.NoError(t, c.Delete(context.Background(), ns))
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, ns))
	require.False(t, ns.DeletionTimestamp.IsZero())

	_, err := m.Adopt(context.Background(), ns)
	require.NoError(t, err)

	err = c.Get(context.Background(), client.ObjectKey{Name: "foo"}, new(v1alpha3.Project))
	assert.True(t, apierrors.IsNotFound(err), "a terminating namespace must not be adopted")
	live := new(corev1.Namespace)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, live))
	assert.Empty(t, live.Annotations[helm.ResourceAnnotationReleaseName])
}

// TestAdopt_SkipsNamespaceDeletedMeanwhile: the namespace the caller holds is stale, and the namespace
// was deleted after it was read. The conflict re-reads it, finds it terminating and adopts nothing.
func TestAdopt_SkipsNamespaceDeletedMeanwhile(t *testing.T) {
	ns := namespace("foo", nil, nil)
	ns.Finalizers = []string{"kubernetes"}
	m, c := newManager(t, ns)
	stale := new(corev1.Namespace)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, stale))
	require.NoError(t, c.Delete(context.Background(), ns))

	_, err := m.Adopt(context.Background(), stale)
	require.NoError(t, err)

	err = c.Get(context.Background(), client.ObjectKey{Name: "foo"}, new(v1alpha3.Project))
	assert.True(t, apierrors.IsNotFound(err), "a namespace deleted during adoption must not be adopted")
}

// TestAdopt_SkipsNamespaceGone: the namespace is gone by the time it is adopted.
func TestAdopt_SkipsNamespaceGone(t *testing.T) {
	ns := namespace("foo", map[string]string{helm.ResourceLabelManagedBy: helm.ManagedByHelm},
		map[string]string{helm.ResourceAnnotationReleaseName: "foo"})
	m, c := newManager(t)

	_, err := m.Adopt(context.Background(), ns)
	require.NoError(t, err)

	err = c.Get(context.Background(), client.ObjectKey{Name: "foo"}, new(v1alpha3.Project))
	assert.True(t, apierrors.IsNotFound(err), "a namespace that is gone must not be adopted")
}

// TestAdopt_SkipsUnstampedNamespaceGone: the namespace is gone before Adopt stamps it. The update of
// the namespace finds nothing, which is no error, and no Project is created.
func TestAdopt_SkipsUnstampedNamespaceGone(t *testing.T) {
	ns := namespace("foo", nil, nil)
	ns.ResourceVersion = "1"
	m, c := newManager(t)

	_, err := m.Adopt(context.Background(), ns)
	require.NoError(t, err, "a namespace that is gone is no error")

	err = c.Get(context.Background(), client.ObjectKey{Name: "foo"}, new(v1alpha3.Project))
	assert.True(t, apierrors.IsNotFound(err), "a namespace that is gone must not be adopted")
}

func TestMigrate_ConvertsNamespaceManagedProject(t *testing.T) {
	ns := namespace("foo", map[string]string{
		v1alpha3.ProjectLabelManagedByNamespace: v1alpha3.ManagedByNamespace,
		v1alpha3.ResourceLabelProject:           "foo",
		labelPodPolicy:                          "baseline",
		"team":                                  "blue",
	}, nil)
	ns.Finalizers = []string{v1alpha3.NamespaceFinalizerManagedProject}
	managed := project("foo", map[string]string{v1alpha3.ProjectLabelManagedByNamespace: v1alpha3.ManagedByNamespace}, "")
	m, c := newManager(t, ns, managed)

	require.NoError(t, m.Migrate(context.Background()))

	got := new(v1alpha3.Project)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, got))
	assert.Equal(t, TemplateDefault, got.Spec.ProjectTemplateName)
	assert.NotContains(t, got.Labels, v1alpha3.ProjectLabelManagedByNamespace)
	assert.Equal(t, podSecurityProfileBaseline, got.Spec.Parameters["podSecurityProfile"])

	updated := new(corev1.Namespace)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, updated))
	assert.NotContains(t, updated.Labels, v1alpha3.ProjectLabelManagedByNamespace)
	assert.False(t, controllerutil.ContainsFinalizer(updated, v1alpha3.NamespaceFinalizerManagedProject))
	assert.Equal(t, helm.ManagedByHelm, updated.Labels[helm.ResourceLabelManagedBy])
}

func TestMigrate_ConvertsTemplateLessProject(t *testing.T) {
	ns := namespace("foo", nil, nil)
	bare := project("foo", nil, "")
	m, c := newManager(t, ns, bare)

	require.NoError(t, m.Migrate(context.Background()))

	got := new(v1alpha3.Project)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, got))
	assert.Equal(t, TemplateSimple, got.Spec.ProjectTemplateName)
}

func TestMigrate_KeepsVirtualProjects(t *testing.T) {
	virtual := project("deckhouse", map[string]string{v1alpha3.ProjectLabelVirtualProject: "true"}, "virtual")
	m, c := newManager(t, virtual)

	require.NoError(t, m.Migrate(context.Background()))

	got := new(v1alpha3.Project)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "deckhouse"}, got))
	assert.Equal(t, "virtual", got.Spec.ProjectTemplateName)
}

func TestMigrate_LeavesMigratedProjectAlone(t *testing.T) {
	ns := namespace("foo", nil, nil)
	done := project("foo", nil, TemplateSecure)
	done.Spec.Parameters = map[string]any{"podSecurityProfile": podSecurityProfileRestricted}
	m, c := newManager(t, ns, done)

	require.NoError(t, m.Migrate(context.Background()))

	got := new(v1alpha3.Project)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, got))
	assert.Equal(t, TemplateSecure, got.Spec.ProjectTemplateName)
	assert.Equal(t, podSecurityProfileRestricted, got.Spec.Parameters["podSecurityProfile"])
}

// TestMigrate_KeepsWhatAnEarlierAdoptionMirrored: a project adopted before adoption stopped
// mirroring declares the labels of its namespace in the namespace parameter, and its release holds
// them. Migration must leave such a project as it is; re-deriving its parameters would make the next
// upgrade delete those labels from the namespace.
func TestMigrate_KeepsWhatAnEarlierAdoptionMirrored(t *testing.T) {
	ns := namespace("foo", map[string]string{"team": "blue", labelExtendedMonitoring: ""}, map[string]string{"owner": "alice"})
	adopted := project("foo", nil, TemplateDefault)
	mirrored := map[string]any{
		"namespace": map[string]any{
			"labels":      map[string]any{"team": "blue"},
			"annotations": map[string]any{"owner": "alice"},
		},
		"networkPolicy":             networkPolicyNotRestricted,
		"podSecurityProfile":        podSecurityProfilePrivileged,
		"extendedMonitoringEnabled": true,
		"requiredRequests":          false,
	}
	adopted.Spec.Parameters = mirrored
	m, c := newManager(t, ns, adopted)

	require.NoError(t, m.Migrate(context.Background()))
	_, err := m.Adopt(context.Background(), ns)
	require.NoError(t, err)

	got := new(v1alpha3.Project)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, got))
	assert.Equal(t, mirrored, got.Spec.Parameters)
}

func TestMigrate_Idempotent(t *testing.T) {
	ns := namespace("foo", nil, nil)
	bare := project("foo", nil, "")
	m, c := newManager(t, ns, bare)

	require.NoError(t, m.Migrate(context.Background()))
	first := new(v1alpha3.Project)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, first))

	require.NoError(t, m.Migrate(context.Background()))
	second := new(v1alpha3.Project)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, second))

	assert.Equal(t, first.ResourceVersion, second.ResourceVersion, "a second pass must not write")
}

func TestNeedsTemplate_ExplicitEmptyString(t *testing.T) {
	// The CRD defaults an ABSENT projectTemplateName, but an explicit "" is stored verbatim — and
	// that spelling used to mean "a project without a template", so old manifests still carry it.
	// It has to be recognised as needing a template, not mistaken for an already-migrated project.
	assert.True(t, needsTemplate(project("foo", nil, "")))
}

func TestMigrate_ClearsLeftoverMarkersOnAlreadyMigrated(t *testing.T) {
	// A previous run wrote the template (needsTemplate is now false) and then failed
	// to peel the namespace finalizer. The sweep must still remove it.
	ns := namespace("foo", map[string]string{
		v1alpha3.ProjectLabelManagedByNamespace: v1alpha3.ManagedByNamespace,
		v1alpha3.ResourceLabelProject:           "foo",
	}, nil)
	ns.Finalizers = []string{v1alpha3.NamespaceFinalizerManagedProject, "example.com/keep"}
	done := project("foo", nil, TemplateSimple)
	m, c := newManager(t, ns, done)

	require.NoError(t, m.Migrate(context.Background()))

	got := new(v1alpha3.Project)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, got))
	assert.Equal(t, TemplateSimple, got.Spec.ProjectTemplateName)

	updated := new(corev1.Namespace)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, updated))
	assert.NotContains(t, updated.Labels, v1alpha3.ProjectLabelManagedByNamespace)
	assert.False(t, controllerutil.ContainsFinalizer(updated, v1alpha3.NamespaceFinalizerManagedProject))
	assert.True(t, controllerutil.ContainsFinalizer(updated, "example.com/keep"))
}

func TestMigrate_PreservesHandmadeProjectParameters(t *testing.T) {
	ns := namespace("foo", map[string]string{labelPodPolicy: "restricted"}, nil)
	bare := project("foo", nil, "")
	bare.Spec.Parameters = map[string]any{"networkPolicy": "Isolated"}
	m, c := newManager(t, ns, bare)

	require.NoError(t, m.Migrate(context.Background()))

	got := new(v1alpha3.Project)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, got))
	assert.Equal(t, TemplateDefault, got.Spec.ProjectTemplateName)
	assert.Equal(t, "Isolated", got.Spec.Parameters["networkPolicy"])
	assert.NotContains(t, got.Spec.Parameters, "podSecurityProfile")
}

func TestMigrate_ProjectWithoutNamespace(t *testing.T) {
	// the namespace has not been created yet, so there is no state to preserve.
	bare := project("foo", nil, "")
	m, c := newManager(t, bare)

	require.NoError(t, m.Migrate(context.Background()))

	got := new(v1alpha3.Project)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, got))
	assert.Equal(t, TemplateSimple, got.Spec.ProjectTemplateName)
	assert.Nil(t, got.Spec.Parameters)
}

func TestMigrate_DeletesLeftoverWrapWhenNamespaceGone(t *testing.T) {
	managed := project("foo", map[string]string{v1alpha3.ProjectLabelManagedByNamespace: v1alpha3.ManagedByNamespace}, "")
	m, c := newManager(t, managed)

	require.NoError(t, m.Migrate(context.Background()))

	got := new(v1alpha3.Project)
	err := c.Get(context.Background(), client.ObjectKey{Name: "foo"}, got)
	require.True(t, apierrors.IsNotFound(err) || !got.DeletionTimestamp.IsZero(), "leftover wrap must not stay as a live project: %v", err)
	if err == nil {
		assert.Empty(t, got.Spec.ProjectTemplateName)
	}
}

func TestMigrate_DeletesLeftoverWrapWhenNamespaceTerminating(t *testing.T) {
	now := metav1.Now()
	ns := namespace("foo", map[string]string{
		v1alpha3.ProjectLabelManagedByNamespace: v1alpha3.ManagedByNamespace,
	}, nil)
	ns.Finalizers = []string{v1alpha3.NamespaceFinalizerManagedProject}
	ns.DeletionTimestamp = &now
	managed := project("foo", map[string]string{v1alpha3.ProjectLabelManagedByNamespace: v1alpha3.ManagedByNamespace}, "")
	m, c := newManager(t, ns, managed)

	require.NoError(t, m.Migrate(context.Background()))

	updated := new(corev1.Namespace)
	err := c.Get(context.Background(), client.ObjectKey{Name: "foo"}, updated)
	if err == nil {
		assert.False(t, controllerutil.ContainsFinalizer(updated, v1alpha3.NamespaceFinalizerManagedProject))
	}

	got := new(v1alpha3.Project)
	err = c.Get(context.Background(), client.ObjectKey{Name: "foo"}, got)
	require.True(t, apierrors.IsNotFound(err) || !got.DeletionTimestamp.IsZero(), "leftover wrap must not be templated over a terminating namespace")
	if err == nil {
		assert.Empty(t, got.Spec.ProjectTemplateName)
	}
}

func TestReleaseMarkerPreventsMigrationAndAdoption(t *testing.T) {
	p := project("foo", nil, "")
	p.Annotations = map[string]string{v1alpha3.ProjectAnnotationReleasedFromTemplate: ""}
	ns := namespace("foo", nil, map[string]string{helm.ResourceAnnotationReleaseName: "outside"})
	m, c := newManager(t, p, ns)
	stale := p.DeepCopy()
	stale.Annotations = nil
	_, cache := newManager(t, stale, ns.DeepCopy())
	m.client = cache
	m.WithAPIReader(c)
	require.NoError(t, m.Migrate(t.Context()))
	_, err := m.Adopt(t.Context(), ns.DeepCopy())
	require.NoError(t, err)
	cached := new(v1alpha3.Project)
	require.NoError(t, cache.Get(t.Context(), client.ObjectKey{Name: p.Name}, cached))
	require.Empty(t, cached.Spec.ProjectTemplateName)
	got := new(corev1.Namespace)
	require.NoError(t, cache.Get(t.Context(), client.ObjectKey{Name: p.Name}, got))
	require.Equal(t, ns.ResourceVersion, got.ResourceVersion)
	require.Equal(t, ns.Annotations, got.Annotations)
}
