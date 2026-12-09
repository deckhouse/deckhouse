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
	"errors"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"controller/apis/deckhouse.io/v1alpha1"
	"controller/apis/deckhouse.io/v1alpha2"
	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/edition"
	"controller/internal/helm"
	"controller/internal/quota"
	rolebinding "controller/internal/rolebinding"
)

func newManager(t *testing.T, objs ...client.Object) (*Manager, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		corev1.AddToScheme, rbacv1.AddToScheme, v1alpha1.AddToScheme, v1alpha2.AddToScheme, v1alpha3.AddToScheme,
	} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).
		WithStatusSubresource(&v1alpha3.Project{}, &v1alpha1.ProjectQuotaStatus{}).Build()
	return New(c, nil, logr.Discard()), c
}

func TestReconcileQuota(t *testing.T) {
	ctx := context.Background()
	m, c := newManager(t)
	project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "proj-uid"}}
	project.Spec.Quota = corev1.ResourceList{
		"requests.cpu":  resource.MustParse("1"),
		"limits.memory": resource.MustParse("15Gi"),
	}

	requireQuotaReconciled(t, m, project)

	pq := &v1alpha1.ProjectQuotaStatus{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: "proj"}, pq))
	assert.Equal(t, project.Spec.Quota, pq.Spec.Hard)
	assert.Equal(t, v1alpha3.ManagedByController, pq.Labels[v1alpha3.ResourceLabelManagedBy])
	require.Len(t, pq.OwnerReferences, 1)
	assert.Equal(t, types.UID("proj-uid"), pq.OwnerReferences[0].UID)
	assert.True(t, *pq.OwnerReferences[0].Controller)

	// clearing the quota deletes the ProjectQuotaStatus made from it
	project.Spec.Quota = nil
	requireQuotaReconciled(t, m, project)
	err := c.Get(ctx, client.ObjectKey{Name: "proj"}, pq)
	assert.True(t, apierrors.IsNotFound(err))
}

// The main namespace of a new project with a quota waits for its d8-project-quota like a namespace made
// for a ProjectNamespace: it is labelled pending until the ProjectQuotaStatus controller has the quota
// calculated. A namespace that has the label keeps it, and an older one is not held.
// The main namespace is held by the state of the project, not by its age: a project that has not
// deployed yet is held however long its first passes fail, and a deployed one, which runs workloads,
// is not, an upgrade of the module included.
func TestReconcileQuotaHoldsTheMainNamespace(t *testing.T) {
	ctx := context.Background()
	anHourAgo := metav1.NewTime(time.Now().Add(-time.Hour))
	m, c := newManager(t,
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", CreationTimestamp: metav1.Now()}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "failing", CreationTimestamp: anHourAgo}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "done", Labels: map[string]string{quota.NamespaceLabel: quota.LabelEnforced}}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "live", CreationTimestamp: anHourAgo}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "live", Name: "app"}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "applied", CreationTimestamp: anHourAgo}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "applied", Name: "app"}})
	quotaOf := corev1.ResourceList{"pods": resource.MustParse("10")}
	failing := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "failing"}, Spec: v1alpha3.ProjectSpec{Quota: quotaOf}}
	failing.SetState(v1alpha3.ProjectStateError)
	live := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "live"}, Spec: v1alpha3.ProjectSpec{Quota: quotaOf}}
	live.SetState(v1alpha3.ProjectStateDeployed)
	// in Error after its resources were applied, as a project whose template binds a role forbidden
	// later: it runs workloads, so it is not held either
	applied := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "applied"}, Spec: v1alpha3.ProjectSpec{Quota: quotaOf}}
	applied.SetConditionTrue(v1alpha3.ProjectConditionProjectResourcesUpgraded)
	applied.SetConditionTrue(v1alpha3.ProjectConditionStandardFieldsApplied)
	applied.SetConditionFalse(v1alpha3.ProjectConditionTemplateRolesAllowed, "forbidden role")
	applied.SetState(v1alpha3.ProjectStateError)

	requireQuotaReconciled(t, m, &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj"}, Spec: v1alpha3.ProjectSpec{Quota: quotaOf}})
	requireQuotaReconciled(t, m, failing)
	requireQuotaReconciled(t, m, &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "done"}, Spec: v1alpha3.ProjectSpec{Quota: quotaOf}})
	requireQuotaReconciled(t, m, &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "none"}})
	requireQuotaReconciled(t, m, live)
	requireQuotaReconciled(t, m, applied)

	ns := new(corev1.Namespace)
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: "proj"}, ns))
	assert.Equal(t, quota.LabelPending, ns.Labels[quota.NamespaceLabel])
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: "failing"}, ns))
	assert.Equal(t, quota.LabelPending, ns.Labels[quota.NamespaceLabel],
		"a new project whose first passes fail for an hour is still held until its quota is calculated")
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: "done"}, ns))
	assert.Equal(t, quota.LabelEnforced, ns.Labels[quota.NamespaceLabel])
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: "live"}, ns))
	assert.NotContains(t, ns.Labels, quota.NamespaceLabel,
		"a deployed project with workloads that gets a quota, as on an upgrade, is not held")
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: "applied"}, ns))
	assert.NotContains(t, ns.Labels, quota.NamespaceLabel,
		"a project in Error whose resources were applied runs workloads and is not held")
}

// Only the values the quota plugin knows hold a main namespace: pending until the quota is calculated,
// enforced once it applies. A namespace created with the label set to anything else -- before the
// project took it, when the label was not refused yet -- would be held by nothing, and the objects made
// in it before the quota is calculated would not count; such a value is put back to pending.
func TestReconcileQuotaHoldsAMainNamespaceWithAnUnknownQuotaLabel(t *testing.T) {
	ctx := context.Background()
	quotaOf := corev1.ResourceList{"pods": resource.MustParse("10")}
	tests := []struct {
		name, value, expected string
	}{
		{name: "an unknown value", value: "off", expected: quota.LabelPending},
		{name: "an empty value", value: "", expected: quota.LabelPending},
		{name: "the value of the canary", value: quota.LabelCanary, expected: quota.LabelPending},
		{name: "pending", value: quota.LabelPending, expected: quota.LabelPending},
		{name: "enforced", value: quota.LabelEnforced, expected: quota.LabelEnforced},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, c := newManager(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", CreationTimestamp: metav1.Now(),
				Labels: map[string]string{quota.NamespaceLabel: tt.value}}})

			requireQuotaReconciled(t, m, &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj"}, Spec: v1alpha3.ProjectSpec{Quota: quotaOf}})

			ns := new(corev1.Namespace)
			require.NoError(t, c.Get(ctx, client.ObjectKey{Name: "proj"}, ns))
			assert.Equal(t, tt.expected, ns.Labels[quota.NamespaceLabel])
		})
	}
}

// The pass that applies a new project holds its main namespace, though it sets ResourcesUpgraded and
// Deployed itself: whether the project was applied before is read from the stored status. The namespace
// that the upgrade of the pass has just created is read past the cache. A project that was Deployed or
// applied before the pass is not held, as the one found unlabelled with an uncalculated quota.
func TestHandleHoldsTheMainNamespaceOfANewProject(t *testing.T) {
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		corev1.AddToScheme, rbacv1.AddToScheme, v1alpha1.AddToScheme, v1alpha2.AddToScheme, v1alpha3.AddToScheme,
	} {
		require.NoError(t, add(scheme))
	}
	tmpl := &v1alpha2.ProjectTemplate{ObjectMeta: metav1.ObjectMeta{Name: "tmpl"}}
	newProject := func() *v1alpha3.Project {
		return &v1alpha3.Project{
			ObjectMeta: metav1.ObjectMeta{Name: "proj"},
			Spec: v1alpha3.ProjectSpec{ProjectTemplateName: "tmpl",
				Quota: corev1.ResourceList{"pods": resource.MustParse("10")}},
		}
	}
	// handle runs one pass on the project; cacheMisses makes the cached client miss the main namespace,
	// as right after the upgrade creates it.
	handle := func(t *testing.T, project *v1alpha3.Project, cacheMisses bool) *corev1.Namespace {
		t.Helper()
		ctx := context.Background()
		mainNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj",
			Labels: map[string]string{v1alpha3.ResourceLabelProject: "proj"}}}
		apiServer := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(tmpl.DeepCopy(), project, mainNS).
			WithStatusSubresource(&v1alpha3.Project{}, &v1alpha1.ProjectQuotaStatus{}).Build()
		cached := client.Client(apiServer)
		if cacheMisses {
			cached = interceptor.NewClient(apiServer.(client.WithWatch), interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if _, ok := obj.(*corev1.Namespace); ok && key.Name == "proj" {
						return apierrors.NewNotFound(corev1.Resource("namespaces"), key.Name)
					}
					return c.Get(ctx, key, obj, opts...)
				},
			})
		}
		m := New(cached, &fakeHelmClient{applyResult: helm.ReleaseOutcome{Applied: true}}, logr.Discard(),
			WithAPIReader(apiServer))

		_, err := m.Handle(ctx, project)
		require.NoError(t, err)
		require.Equal(t, v1alpha3.ProjectStateDeployed, project.Status.State, "the pass deploys the project")
		ns := new(corev1.Namespace)
		require.NoError(t, apiServer.Get(ctx, client.ObjectKey{Name: "proj"}, ns))
		return ns
	}

	t.Run("a new project", func(t *testing.T) {
		ns := handle(t, newProject(), false)
		assert.Equal(t, quota.LabelPending, ns.Labels[quota.NamespaceLabel])
	})
	t.Run("the cache has not seen the namespace the upgrade created", func(t *testing.T) {
		ns := handle(t, newProject(), true)
		assert.Equal(t, quota.LabelPending, ns.Labels[quota.NamespaceLabel])
	})
	t.Run("a project deployed before", func(t *testing.T) {
		project := newProject()
		project.SetState(v1alpha3.ProjectStateDeployed)
		ns := handle(t, project, false)
		assert.NotContains(t, ns.Labels, quota.NamespaceLabel)
	})
	t.Run("a project in Error whose resources and standard fields were applied before", func(t *testing.T) {
		project := newProject()
		project.SetConditionTrue(v1alpha3.ProjectConditionProjectResourcesUpgraded)
		project.SetConditionTrue(v1alpha3.ProjectConditionStandardFieldsApplied)
		project.SetConditionFalse(v1alpha3.ProjectConditionTemplateRolesAllowed, "forbidden role")
		project.SetState(v1alpha3.ProjectStateError)
		ns := handle(t, project, false)
		assert.NotContains(t, ns.Labels, quota.NamespaceLabel)
	})
}

// A first pass that fails after it applied the resources of a new project, here on a conflict when it
// labels the main namespace, stores Error with ResourcesUpgraded but not StandardFieldsApplied, and the
// next pass holds the namespace.
func TestHandleHoldsTheMainNamespaceAfterAFailedFirstPass(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		corev1.AddToScheme, rbacv1.AddToScheme, v1alpha1.AddToScheme, v1alpha2.AddToScheme, v1alpha3.AddToScheme,
	} {
		require.NoError(t, add(scheme))
	}
	project := &v1alpha3.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "proj"},
		Spec: v1alpha3.ProjectSpec{ProjectTemplateName: "tmpl",
			Quota: corev1.ResourceList{"pods": resource.MustParse("10")}},
	}
	mainNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj",
		Labels: map[string]string{v1alpha3.ResourceLabelProject: "proj"}}}
	apiServer := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(&v1alpha2.ProjectTemplate{ObjectMeta: metav1.ObjectMeta{Name: "tmpl"}}, project, mainNS).
		WithStatusSubresource(&v1alpha3.Project{}, &v1alpha1.ProjectQuotaStatus{}).Build()
	conflicts := 1
	c := interceptor.NewClient(apiServer.(client.WithWatch), interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			if _, ok := obj.(*corev1.Namespace); ok && conflicts > 0 {
				conflicts--
				return apierrors.NewConflict(corev1.Resource("namespaces"), obj.GetName(), errors.New("the object has been modified"))
			}
			return c.Patch(ctx, obj, patch, opts...)
		},
	})
	m := New(c, &fakeHelmClient{applyResult: helm.ReleaseOutcome{Applied: true}}, logr.Discard(), WithAPIReader(apiServer))

	_, err := m.Handle(ctx, project)
	require.Error(t, err)
	stored := new(v1alpha3.Project)
	require.NoError(t, apiServer.Get(ctx, client.ObjectKey{Name: "proj"}, stored))
	require.Equal(t, v1alpha3.ProjectStateError, stored.Status.State)
	require.True(t, stored.IsConditionTrue(v1alpha3.ProjectConditionProjectResourcesUpgraded))

	_, err = m.Handle(ctx, stored)
	require.NoError(t, err)
	ns := new(corev1.Namespace)
	require.NoError(t, apiServer.Get(ctx, client.ObjectKey{Name: "proj"}, ns))
	assert.Equal(t, quota.LabelPending, ns.Labels[quota.NamespaceLabel])
}

// Clearing spec.quota deletes the ProjectQuotaStatus of the project, whoever made it.
func TestReconcileQuotaDeletesTheQuotaStatusWhenTheQuotaIsCleared(t *testing.T) {
	ctx := context.Background()
	stale := &v1alpha1.ProjectQuotaStatus{ObjectMeta: metav1.ObjectMeta{Name: "proj"}, Spec: v1alpha1.ProjectQuotaStatusSpec{Hard: corev1.ResourceList{"pods": resource.MustParse("5")}}}
	m, c := newManager(t, stale)
	project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj"}}

	requireQuotaReconciled(t, m, project)
	err := c.Get(ctx, client.ObjectKey{Name: "proj"}, &v1alpha1.ProjectQuotaStatus{})
	assert.True(t, apierrors.IsNotFound(err), "the ProjectQuotaStatus goes with spec.quota, got %v", err)
}

// spec.quota is the one place the quota of a project is set: a ProjectQuotaStatus the controller did not
// make, left by an earlier image, is taken over with the limits, the labels and the owner of spec.quota.
func TestReconcileQuotaTakesAQuotaStatusOver(t *testing.T) {
	ctx := context.Background()
	stale := &v1alpha1.ProjectQuotaStatus{ObjectMeta: metav1.ObjectMeta{Name: "proj"}, Spec: v1alpha1.ProjectQuotaStatusSpec{Hard: corev1.ResourceList{"pods": resource.MustParse("5")}}}
	m, c := newManager(t, stale)
	project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "proj-uid"}}
	project.Spec.Quota = corev1.ResourceList{"pods": resource.MustParse("50")}
	project.Spec.Administrators = []v1alpha3.Administrator{{Kind: "User", Name: "alice@example.com"}}

	require.NoError(t, m.reconcileStandardFields(ctx, project, appliedBefore(project)))

	pq := &v1alpha1.ProjectQuotaStatus{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: "proj"}, pq))
	assert.Equal(t, project.Spec.Quota, pq.Spec.Hard)
	assert.Equal(t, v1alpha3.ManagedByController, pq.Labels[v1alpha3.ResourceLabelManagedBy])
	require.Len(t, pq.OwnerReferences, 1)
	assert.Equal(t, "proj", pq.OwnerReferences[0].Name)
	binding := &v1alpha3.ProjectRoleBinding{}
	assert.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: "proj", Name: v1alpha3.ProjectAdministratorsBinding}, binding))
}

func TestReconcileQuotaDeletesTheQuotaOfAnEarlierRelease(t *testing.T) {
	ctx := context.Background()
	legacy := &corev1.ResourceQuota{ObjectMeta: metav1.ObjectMeta{Namespace: "proj", Name: v1alpha3.ProjectQuotaName,
		Labels: map[string]string{v1alpha3.ResourceLabelManagedBy: v1alpha3.ManagedByController}}}
	m, c := newManager(t, legacy)

	requireQuotaReconciled(t, m, &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj"}})
	err := c.Get(ctx, client.ObjectKey{Namespace: "proj", Name: v1alpha3.ProjectQuotaName}, new(corev1.ResourceQuota))
	assert.True(t, apierrors.IsNotFound(err))
}

func TestCollectUsage(t *testing.T) {
	ctx := context.Background()
	project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj"}}

	m, _ := newManager(t)
	usage, within, err := m.collectUsage(ctx, project)
	require.NoError(t, err)
	assert.Nil(t, usage)
	assert.Nil(t, within, "a project without a quota has no QuotaWithinLimits condition")

	pq := &v1alpha1.ProjectQuotaStatus{ObjectMeta: metav1.ObjectMeta{Name: "proj"}, Status: v1alpha1.ProjectQuotaStatusStatus{
		Used: corev1.ResourceList{"pods": resource.MustParse("12")},
		Conditions: []metav1.Condition{{Type: v1alpha1.ProjectQuotaConditionExceeded, Status: metav1.ConditionTrue,
			Reason: v1alpha1.ProjectQuotaReasonHardLowered, Message: "pods: used 12, hard 10"}},
	}}
	m, _ = newManager(t, pq)
	usage, within, err = m.collectUsage(ctx, project)
	require.NoError(t, err)
	assert.Equal(t, pq.Status.Used, usage)
	require.NotNil(t, within)
	assert.Equal(t, corev1.ConditionFalse, within.Status)
	assert.Contains(t, within.Message, "pods: used 12")
}

func TestReconcileAdministrators(t *testing.T) {
	m, c := newManager(t)
	project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj"}}
	project.Spec.Administrators = []v1alpha3.Administrator{{Kind: "User", Name: "alice@example.com"}}

	assert.NoError(t, m.reconcileAdministrators(context.Background(), project))

	prb := &v1alpha3.ProjectRoleBinding{}
	assert.NoError(t, c.Get(context.Background(), client.ObjectKey{Namespace: "proj", Name: v1alpha3.ProjectAdministratorsBinding}, prb))
	assert.Equal(t, "ClusterRole", prb.Spec.RoleRef.Kind)
	assert.Equal(t, v1alpha3.ProjectAdministratorsRoleName, prb.Spec.RoleRef.Name)
	assert.Len(t, prb.Spec.Subjects, 1)
	assert.Equal(t, "alice@example.com", prb.Spec.Subjects[0].Name)
	assert.Equal(t, "User", prb.Spec.Subjects[0].Kind)

	// clearing administrators deletes the binding
	project.Spec.Administrators = nil
	assert.NoError(t, m.reconcileAdministrators(context.Background(), project))
	err := c.Get(context.Background(), client.ObjectKey{Namespace: "proj", Name: v1alpha3.ProjectAdministratorsBinding}, prb)
	assert.True(t, apierrors.IsNotFound(err))
}

// A project without administrators deletes the binding only when it is there: a delete of a binding that is
// not there is a request on every pass of every such project.
func TestReconcileAdministrators_DeletesOnlyABindingThatIsThere(t *testing.T) {
	ctx := context.Background()
	project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj"}}
	m, c, counted := countingManager(t)
	counted.counting = true

	require.NoError(t, m.reconcileAdministrators(ctx, project))
	assert.Empty(t, counted.made, "no binding, no delete")

	binding := &v1alpha3.ProjectRoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: "proj", Name: v1alpha3.ProjectAdministratorsBinding}}
	require.NoError(t, c.Create(ctx, binding))
	counted.made = nil
	require.NoError(t, m.reconcileAdministrators(ctx, project))
	assert.Equal(t, []string{"delete *v1alpha3.ProjectRoleBinding " + v1alpha3.ProjectAdministratorsBinding}, counted.made)
	err := c.Get(ctx, client.ObjectKeyFromObject(binding), binding)
	assert.True(t, apierrors.IsNotFound(err), "the binding is deleted: %v", err)
}

// The upgrade lifts administrators that name the ServiceAccounts of another namespace into
// spec.administrators. The binding the controller writes for them is the one the ProjectRoleBinding
// webhook and the fan-out recognise as the controller's, and it names each administrator the way the
// fan-out matches them, or the administrators would lose the rights.
func TestReconcileAdministrators_TheBindingOfTheController(t *testing.T) {
	m, c := newManager(t)
	project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj"}}
	project.Spec.Administrators = []v1alpha3.Administrator{
		{Kind: "User", Name: "system:serviceaccount:ci:runner"},
		{Kind: "Group", Name: "system:serviceaccounts:ci"},
	}

	require.NoError(t, m.reconcileAdministrators(context.Background(), project))

	prb := &v1alpha3.ProjectRoleBinding{}
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Namespace: "proj", Name: v1alpha3.ProjectAdministratorsBinding}, prb))
	assert.True(t, rolebinding.IsAdministratorsBinding(prb.Name, prb.Labels[v1alpha3.ResourceLabelManagedBy]))
	assert.Equal(t, []rbacv1.Subject{
		{APIGroup: rbacv1.GroupName, Kind: rbacv1.UserKind, Name: "system:serviceaccount:ci:runner"},
		{APIGroup: rbacv1.GroupName, Kind: rbacv1.GroupKind, Name: "system:serviceaccounts:ci"},
	}, prb.Spec.Subjects)
}

func TestCollectNamespaceStatus(t *testing.T) {
	main := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", Labels: map[string]string{v1alpha3.ResourceLabelProject: "proj"}}}
	extra := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj-extra", Labels: map[string]string{v1alpha3.ResourceLabelProject: "proj"}}}
	other := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "unrelated"}}
	m, _ := newManager(t, main, extra, other)

	project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj"}}
	statuses, err := m.collectNamespaceStatus(context.Background(), project)
	assert.NoError(t, err)
	assert.Len(t, statuses, 2)
	// sorted by name: proj, proj-extra
	assert.Equal(t, "proj", statuses[0].Name)
	assert.Equal(t, v1alpha3.NamespaceKindMain, statuses[0].Kind)
	assert.Equal(t, "proj-extra", statuses[1].Name)
	assert.Equal(t, v1alpha3.NamespaceKindAdditional, statuses[1].Kind)
}

// requireQuotaReconciled reconciles the quota of the project and expects no error.
func requireQuotaReconciled(t *testing.T, m *Manager, project *v1alpha3.Project) {
	t.Helper()
	require.NoError(t, m.reconcileQuota(context.Background(), project, appliedBefore(project)))
}

// In CE the status lists only the main namespace: any other namespace with the label of the project,
// even one a ProjectNamespace claims, gets nothing of the project, as the status is what the render and
// the fan-out of the bindings read.
func TestCollectNamespaceStatus_SingleNamespaceListsOnlyMain(t *testing.T) {
	defer edition.SetForTest(edition.CE)()
	labelled := func(name string) *corev1.Namespace {
		return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{v1alpha3.ResourceLabelProject: "proj"}}}
	}
	claim := &v1alpha3.ProjectNamespace{
		ObjectMeta: metav1.ObjectMeta{Name: "extra", Namespace: "proj"},
		Spec:       v1alpha3.ProjectNamespaceSpec{Name: "extra"},
	}
	m, _ := newManager(t, labelled("proj"), labelled("proj-extra"), labelled("billing"), claim)

	statuses, err := m.collectNamespaceStatus(context.Background(), &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj"}})
	require.NoError(t, err)
	assert.Equal(t, []v1alpha3.NamespaceStatus{
		{Name: "proj", Kind: v1alpha3.NamespaceKindMain},
	}, statuses)
}
