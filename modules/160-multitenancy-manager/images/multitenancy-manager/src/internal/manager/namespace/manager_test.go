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
	"encoding/json"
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
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&v1alpha3.Project{}).WithObjects(objs...).Build()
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
// The release of a project never holds its main namespace: a namespace whose Project an earlier version
// made is not stamped with the Helm ownership metadata of the project, young or old, and is not held off.
func TestAdopt_DoesNotStampTheNamespaceOfAProjectOfAnEarlierVersion(t *testing.T) {
	ns := namespace("foo", map[string]string{helm.ResourceLabelManagedBy: "pulumi"}, nil)
	ns.CreationTimestamp = metav1.Now()
	m, c := newManager(t, ns, project("foo", nil, TemplateSimple))

	res, err := m.Adopt(context.Background(), ns)
	require.NoError(t, err)
	assert.Zero(t, res.RequeueAfter)

	updated := new(corev1.Namespace)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, updated))
	assert.Equal(t, "pulumi", updated.Labels[helm.ResourceLabelManagedBy])
	assert.NotContains(t, updated.Annotations, helm.ResourceAnnotationReleaseName)
}

// Only an explicit switch needs a template. Reading a stale namespace must not
// change a user's labels or seed any template parameters at adoption.
func TestAdopt_BuildsTheProjectFromTheLiveNamespace(t *testing.T) {
	live := namespace("foo", map[string]string{"security.deckhouse.io/pod-policy": "restricted"}, nil)
	m, c := newManager(t, live)
	stale := namespace("foo", nil, nil)

	_, err := m.Adopt(context.Background(), stale)
	require.NoError(t, err)

	got := new(v1alpha3.Project)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, got))
	require.Equal(t, v1alpha3.ProjectSpec{ManagementMode: v1alpha3.ManagementModeNamespace}, got.Spec)
	var after corev1.Namespace
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(live), &after))
	require.Equal(t, live.Labels[labelPodPolicy], after.Labels[labelPodPolicy])
	require.NotEqual(t, TemplateFor(stale), TemplateFor(&after))
}

// Reserve direct deletion on the namespace before registering the project.
func TestAdopt_ManagesTheProjectThroughTheNamespace(t *testing.T) {
	ns := namespace("foo", map[string]string{"team": "a"}, nil)
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, v1alpha3.AddToScheme(scheme))
	var writes []string
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&v1alpha3.Project{}).WithObjects(ns).WithInterceptorFuncs(interceptor.Funcs{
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
	assert.Equal(t, "true", project.Labels[v1alpha3.LabelManagedThroughNamespace])
	assert.NotEmpty(t, project.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration])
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
	assert.Equal(t, v1alpha3.ProjectSpec{ManagementMode: v1alpha3.ManagementModeNamespace}, got.Spec)

	updated := new(corev1.Namespace)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, updated))
	assert.Equal(t, "foo", updated.Annotations[helm.ResourceAnnotationReleaseName])
	assert.Equal(t, "foo", updated.Annotations[helm.ResourceAnnotationReleaseNamespace])
	assert.NotEqual(t, helm.ManagedByHelm, updated.Labels[helm.ResourceLabelManagedBy])
}

func TestAdopt_OldNamespaceAdoptsImmediately(t *testing.T) {
	ns := namespace("foo", nil, nil)
	ns.CreationTimestamp = metav1.NewTime(time.Now().Add(-time.Hour))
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

func TestAdopt_CreatesReadOnlyProject(t *testing.T) {
	ns := namespace("foo", map[string]string{"team": "blue"}, map[string]string{"note": "hi"})
	m, c := newManager(t, ns)

	_, err := m.Adopt(context.Background(), ns)
	require.NoError(t, err)

	got := new(v1alpha3.Project)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, got))
	assert.Equal(t, v1alpha3.ProjectSpec{ManagementMode: v1alpha3.ManagementModeNamespace}, got.Spec)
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

func TestAdopt_DefersTemplateSelection(t *testing.T) {
	ns := namespace("foo", map[string]string{
		labelSecurityScanning: "",
		labelPodPolicy:        "restricted",
	}, nil)
	m, c := newManager(t, ns)

	_, err := m.Adopt(context.Background(), ns)
	require.NoError(t, err)

	got := new(v1alpha3.Project)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, got))
	require.Equal(t, v1alpha3.ProjectSpec{ManagementMode: v1alpha3.ManagementModeNamespace}, got.Spec)
	name := TemplateFor(ns)
	assert.Equal(t, TemplateSecure, name)
	parameters := ParametersFor(ns, name)
	assert.Equal(t, podSecurityProfileRestricted, parameters["podSecurityProfile"])
	assert.Equal(t, networkPolicyNotRestricted, parameters["networkPolicy"])
	assert.Equal(t, true, parameters["securityScanningEnabled"])
}

func TestAdopt_LeavesTheNamespaceOfAnExistingProjectAlone(t *testing.T) {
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
	assert.NotContains(t, updated.Labels, helm.ResourceLabelManagedBy, "the release of the project does not hold the namespace")
	assert.NotContains(t, updated.Annotations, helm.ResourceAnnotationReleaseName)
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
	assert.Zero(t, res.RequeueAfter, "the deletion of the project wakes the namespace")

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
	assert.NotContains(t, updated.Labels, helm.ResourceLabelManagedBy, "the release of the project does not hold the namespace")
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

func TestAdopt_RetryChecksBothLiveObjects(t *testing.T) {
	for _, event := range []string{"retry", "replaced", "project created", "project terminating", "excluded"} {
		t.Run(event, func(t *testing.T) {
			ctx := t.Context()
			ns := namespace("team", nil, nil)
			m, c := newManager(t, ns)
			calls := 0
			m.client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
				Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
					calls++
					if calls == 1 {
						return apierrors.NewServiceUnavailable("temporary CREATE failure")
					}
					return cl.Create(ctx, obj, opts...)
				},
			})
			_, err := m.Adopt(ctx, ns)
			require.True(t, apierrors.IsServiceUnavailable(err))
			current := new(corev1.Namespace)
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(ns), current))
			require.Equal(t, "true", current.Labels[v1alpha3.LabelManagedThroughNamespace])
			switch event {
			case "replaced":
				require.NoError(t, c.Delete(ctx, current))
				next := namespace(ns.Name, nil, nil)
				next.UID = "new"
				require.NoError(t, c.Create(ctx, next))
			case "excluded":
				current.Labels[v1alpha3.ResourceLabelProject] = ""
				require.NoError(t, c.Update(ctx, current))
			case "project created", "project terminating":
				manual := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: ns.Name, UID: "manual", Finalizers: []string{v1alpha3.ProjectFinalizer}}}
				require.NoError(t, c.Create(ctx, manual))
				if event == "project terminating" {
					require.NoError(t, c.Delete(ctx, manual))
				}
			}
			_, err = m.Adopt(ctx, ns)
			require.NoError(t, err)
			p := new(v1alpha3.Project)
			err = c.Get(ctx, client.ObjectKeyFromObject(ns), p)
			switch event {
			case "retry":
				require.NoError(t, err)
				require.True(t, p.ManagedThroughNamespace())
				require.Equal(t, 2, calls)
			case "project created", "project terminating":
				require.NoError(t, err)
				require.False(t, p.ManagedThroughNamespace())
				require.Equal(t, "manual", string(p.UID))
				require.Equal(t, 1, calls)
			default:
				require.True(t, apierrors.IsNotFound(err))
				require.Equal(t, 1, calls)
				if event == "replaced" {
					live := new(corev1.Namespace)
					require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(ns), live))
					require.NotContains(t, live.Labels, v1alpha3.LabelManagedThroughNamespace)
				}
			}
		})
	}
}

func TestAdoptPreservesExternalManagement(t *testing.T) {
	ns := namespace("owned", map[string]string{labelSecurityScanning: "", "team": "test"}, map[string]string{"meta.helm.sh/release-name": "external"})
	ns.OwnerReferences = []metav1.OwnerReference{{APIVersion: "v1", Kind: "Namespace", Name: "external", UID: "external-uid"}}
	m, c := newManager(t, ns)
	_, err := m.Adopt(t.Context(), ns)
	require.NoError(t, err)
	var p v1alpha3.Project
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(ns), &p))
	data, err := json.Marshal(p.Spec)
	require.NoError(t, err)
	require.JSONEq(t, `{"managementMode":"Namespace"}`, string(data))
	require.Empty(t, p.OwnerReferences)
	require.NotEmpty(t, p.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration])
	require.False(t, needsTemplate(&p))
}

func TestSetNamespaceModeRecordsGeneration(t *testing.T) {
	p := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Generation: 33}}
	SetNamespaceMode(p)
	require.Equal(t, v1alpha3.ManagementModeNamespace, p.Spec.ManagementMode)
	require.Equal(t, "34", p.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration])
	p.Generation++
	SetNamespaceMode(p)
	require.Equal(t, "34", p.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration])
}
