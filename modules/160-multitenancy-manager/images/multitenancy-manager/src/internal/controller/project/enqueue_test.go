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
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/helm"
	projectmanager "controller/internal/manager/project"
)

func TestEnqueueProjectForNamespace(t *testing.T) {
	t.Run("deleted unowned ns refreshes virtual default and the same-name project", func(t *testing.T) {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "t-lvlns"}}
		reqs := namespaceProjectRequests(ns)
		assert.ElementsMatch(t, []string{projectmanager.DefaultProjectName, "t-lvlns"}, requestNames(reqs))
	})

	t.Run("upmeter probe refreshes virtual deckhouse and the same-name project", func(t *testing.T) {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "upmeter-probe-namespace-foo"}}
		reqs := namespaceProjectRequests(ns)
		assert.ElementsMatch(t, []string{projectmanager.DeckhouseProjectName, "upmeter-probe-namespace-foo"}, requestNames(reqs))
	})

	t.Run("owned ns wakes the real project only", func(t *testing.T) {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name:   "team",
			Labels: map[string]string{v1alpha3.ResourceLabelProject: "team"},
		}}
		reqs := namespaceProjectRequests(ns)
		assert.Equal(t, []string{"team"}, requestNames(reqs))
	})

	t.Run("adopt wakes virtual default and the new project", func(t *testing.T) {
		oldNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team"}}
		newNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name:   "team",
			Labels: map[string]string{v1alpha3.ResourceLabelProject: "team"},
		}}
		reqs := namespaceProjectRequests(oldNS, newNS)
		assert.ElementsMatch(t, []string{projectmanager.DefaultProjectName, "team"}, requestNames(reqs))
	})

	t.Run("heritage change wakes both virtual projects and the same-name project", func(t *testing.T) {
		oldNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "probe"}}
		newNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name:   "probe",
			Labels: map[string]string{v1alpha3.ResourceLabelHeritage: v1alpha3.ResourceHeritageDeckhouse},
		}}
		reqs := namespaceProjectRequests(oldNS, newNS)
		assert.ElementsMatch(t, []string{projectmanager.DefaultProjectName, projectmanager.DeckhouseProjectName, "probe"}, requestNames(reqs))
	})

	t.Run("unlabeled ns wakes virtual default and the same-name error project", func(t *testing.T) {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "foo"}}
		reqs := namespaceProjectRequests(ns)
		assert.ElementsMatch(t, []string{projectmanager.DefaultProjectName, "foo"}, requestNames(reqs))
	})
}

// The project quota, the administrators binding and the binding of the user the manifests are applied
// as wake the project they carry the label of, and another object of their kinds wakes nobody.
func TestStandardFieldRequests(t *testing.T) {
	label := map[string]string{v1alpha3.ResourceLabelProject: "team"}
	bindings := []string{v1alpha3.ProjectAdministratorsBinding, v1alpha3.ProjectManifestsBinding}
	binding := &v1alpha3.ProjectRoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: "team", Name: v1alpha3.ProjectAdministratorsBinding, Labels: label}}
	assert.Equal(t, []string{"team"}, requestNames(standardFieldRequests(binding, bindings...)))
	manifests := &v1alpha3.ProjectRoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: "team", Name: v1alpha3.ProjectManifestsBinding, Labels: label}}
	assert.Equal(t, []string{"team"}, requestNames(standardFieldRequests(manifests, bindings...)))

	quota := &corev1.ResourceQuota{ObjectMeta: metav1.ObjectMeta{Namespace: "team", Name: v1alpha3.ProjectQuotaName, Labels: label}}
	assert.Equal(t, []string{"team"}, requestNames(standardFieldRequests(quota, v1alpha3.ProjectQuotaName)))

	other := &v1alpha3.ProjectRoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: "team", Name: "developers", Labels: label}}
	assert.Empty(t, standardFieldRequests(other, bindings...))
	unlabelled := &corev1.ResourceQuota{ObjectMeta: metav1.ObjectMeta{Namespace: "team", Name: v1alpha3.ProjectQuotaName}}
	assert.Empty(t, standardFieldRequests(unlabelled, v1alpha3.ProjectQuotaName))
}

func TestNamespaceWatchPredicate_DeleteAlways(t *testing.T) {
	p := namespaceWatchPredicate{}
	assert.True(t, p.Delete(event.DeleteEvent{Object: &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "t-lvlns"}}}))
}

func TestNamespaceWatchPredicate_HelmOwnershipChange(t *testing.T) {
	p := namespaceWatchPredicate{}
	oldNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: "foo",
		Annotations: map[string]string{
			helm.ResourceAnnotationReleaseName:      "foo",
			helm.ResourceAnnotationReleaseNamespace: "foo",
		},
	}}
	newNS := oldNS.DeepCopy()
	delete(newNS.Annotations, helm.ResourceAnnotationReleaseName)
	delete(newNS.Annotations, helm.ResourceAnnotationReleaseNamespace)
	assert.True(t, p.Update(event.UpdateEvent{ObjectOld: oldNS, ObjectNew: newNS}))

	same := oldNS.DeepCopy()
	same.Annotations["note"] = "unrelated"
	assert.False(t, p.Update(event.UpdateEvent{ObjectOld: oldNS, ObjectNew: same}))
}

// The keep annotation and the outside-release label of a main namespace that stays out of the release
// wake the project when anybody changes them, so that the apply puts them back at once.
func TestNamespaceWatchPredicate_OutsideReleaseKeysChange(t *testing.T) {
	oldNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name:        "foo",
		Labels:      map[string]string{v1alpha3.ResourceLabelProject: "foo", v1alpha3.NamespaceLabelOutsideRelease: "true"},
		Annotations: map[string]string{helm.ResourcePolicy: helm.ResourcePolicyKeep},
	}}
	cases := map[string]func(*corev1.Namespace){
		"keep removed":                  func(ns *corev1.Namespace) { delete(ns.Annotations, helm.ResourcePolicy) },
		"keep changed":                  func(ns *corev1.Namespace) { ns.Annotations[helm.ResourcePolicy] = "delete" },
		"outside-release label removed": func(ns *corev1.Namespace) { delete(ns.Labels, v1alpha3.NamespaceLabelOutsideRelease) },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			newNS := oldNS.DeepCopy()
			change(newNS)
			assert.True(t, namespaceWatchPredicate{}.Update(event.UpdateEvent{ObjectOld: oldNS, ObjectNew: newNS}))
		})
	}
}

// A change of a template parameter on the namespace of a project managed through it wakes the project,
// which takes it into its spec; the same change on the namespace of a project managed through the Project
// does not, and the mode label itself always does.
func TestNamespaceWatchPredicate_ManagedThroughNamespace(t *testing.T) {
	p := namespaceWatchPredicate{}
	ns := func(labels, annotations map[string]string) *corev1.Namespace {
		all := map[string]string{v1alpha3.ResourceLabelProject: "foo"}
		for k, v := range labels {
			all[k] = v
		}
		return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "foo", Labels: all, Annotations: annotations}}
	}
	through := map[string]string{v1alpha3.LabelManagedThroughNamespace: "true"}
	withPolicy := map[string]string{v1alpha3.LabelManagedThroughNamespace: "true", "security.deckhouse.io/pod-policy": "restricted"}

	tests := []struct {
		name     string
		old, new *corev1.Namespace
		wakes    bool
	}{
		{name: "a pod policy in the mode", old: ns(through, nil), new: ns(withPolicy, nil), wakes: true},
		{name: "a node selector in the mode", old: ns(through, nil), new: ns(through, map[string]string{"scheduler.alpha.kubernetes.io/node-selector": "role=app"}), wakes: true},
		{name: "a pod policy outside the mode", old: ns(nil, nil), new: ns(map[string]string{"security.deckhouse.io/pod-policy": "restricted"}, nil)},
		{name: "the mode label goes", old: ns(through, nil), new: ns(nil, nil), wakes: true},
		{name: "an unrelated label in the mode", old: ns(through, nil), new: ns(map[string]string{v1alpha3.LabelManagedThroughNamespace: "true", "team": "a"}, nil)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.wakes, p.Update(event.UpdateEvent{ObjectOld: tt.old, ObjectNew: tt.new}))
		})
	}
}

func requestNames(reqs []reconcile.Request) []string {
	out := make([]string, 0, len(reqs))
	for _, req := range reqs {
		out = append(out, req.Name)
	}
	return out
}

// TestCustomPredicate_StatusOnlyWriteDoesNotRequeue: a parked project (TemplateRequiresRewrite=False)
// ends every reconcile with a status write. If that write re-entered the queue the project would
// spin forever. The update predicate lets a Project through only on a generation change or the
// require-sync annotation, so a status-only update is dropped.
func TestCustomPredicate_StatusOnlyWriteDoesNotRequeue(t *testing.T) {
	p := customPredicate[client.Object]{logger: logr.Discard()}
	old := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "parked", Generation: 3}}
	old.Status.State = v1alpha3.ProjectStateDeployed
	cur := old.DeepCopy()
	cur.Status.State = v1alpha3.ProjectStateError
	cur.Status.Conditions = []v1alpha3.Condition{{Type: v1alpha3.ProjectConditionTemplateRolesAllowed, Status: corev1.ConditionFalse}}
	if p.Update(event.TypedUpdateEvent[client.Object]{ObjectOld: old, ObjectNew: cur}) {
		t.Fatal("a status-only update must not requeue the project")
	}

	// A spec edit (generation bump) and the require-sync annotation still do.
	bumped := cur.DeepCopy()
	bumped.Generation = 4
	if !p.Update(event.TypedUpdateEvent[client.Object]{ObjectOld: cur, ObjectNew: bumped}) {
		t.Fatal("a generation change must requeue the project")
	}
	synced := cur.DeepCopy()
	synced.Annotations = map[string]string{v1alpha3.ProjectAnnotationRequireSync: "true"}
	if !p.Update(event.TypedUpdateEvent[client.Object]{ObjectOld: cur, ObjectNew: synced}) {
		t.Fatal("the require-sync annotation must requeue the project")
	}
}

// TestOwnLabelsDrifted: a label-only edit that takes the project or project-template label away from
// what the controller stamps wakes the project; an update that leaves them in step does not.
func TestOwnLabelsDrifted(t *testing.T) {
	project := func(labels map[string]string) *v1alpha3.Project {
		return &v1alpha3.Project{
			ObjectMeta: metav1.ObjectMeta{Name: "foo", Labels: labels},
			Spec:       v1alpha3.ProjectSpec{ProjectTemplateName: "default"},
		}
	}
	stamped := map[string]string{v1alpha3.ResourceLabelProject: "foo", v1alpha3.ResourceLabelTemplate: "default"}

	tests := []struct {
		name     string
		project  *v1alpha3.Project
		expected bool
	}{
		{name: "in step", project: project(stamped), expected: false},
		{name: "project label removed", project: project(map[string]string{v1alpha3.ResourceLabelTemplate: "default"}), expected: true},
		{name: "project-template label points elsewhere", project: project(map[string]string{v1alpha3.ResourceLabelProject: "foo", v1alpha3.ResourceLabelTemplate: "secure"}), expected: true},
		{name: "a virtual project", project: &v1alpha3.Project{
			ObjectMeta: metav1.ObjectMeta{Name: "default", Labels: map[string]string{v1alpha3.ProjectLabelVirtualProject: "true"}},
			Spec:       v1alpha3.ProjectSpec{ProjectTemplateName: "virtual"},
		}, expected: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, ownLabelsDrifted(event.UpdateEvent{ObjectOld: project(stamped), ObjectNew: tt.project}))
		})
	}
}

// Only the quota of the main namespace wakes the project: the ones of the additional namespaces move
// with every object created there, and the project mirrors their sum from the ProjectQuotaStatus.
func TestMainNamespaceQuotaHandler(t *testing.T) {
	label := map[string]string{v1alpha3.ResourceLabelProject: "team"}
	main := &corev1.ResourceQuota{ObjectMeta: metav1.ObjectMeta{Namespace: "team", Name: v1alpha3.ProjectQuotaName, Labels: label}}
	additional := &corev1.ResourceQuota{ObjectMeta: metav1.ObjectMeta{Namespace: "team-db", Name: v1alpha3.ProjectQuotaName, Labels: label}}

	assert.Equal(t, []string{"team"}, requestNames(mainNamespaceQuotaRequests(main)))
	assert.Empty(t, mainNamespaceQuotaRequests(additional))
}

// The creation of the RoleBinding that the d8-manifests binding fans out into a namespace wakes the
// project, as the objects of the manifests in a namespace they make wait for it; its other events and
// the other RoleBindings do not.
func TestManifestsFanOutWakesTheProject(t *testing.T) {
	label := map[string]string{v1alpha3.ResourceLabelProject: "team"}
	fannedOut := &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: "team-backend", Name: "d8:prb:d8-manifests", Labels: label}}
	other := &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: "team-backend", Name: "d8:prb:viewers", Labels: label}}

	created := manifestsFanOutCreated()
	assert.True(t, created.Create(event.CreateEvent{Object: fannedOut}))
	assert.False(t, created.Create(event.CreateEvent{Object: other}))
	assert.False(t, created.Update(event.UpdateEvent{ObjectOld: fannedOut, ObjectNew: fannedOut}))
	assert.False(t, created.Delete(event.DeleteEvent{Object: fannedOut}))

	assert.Equal(t, []string{"team"}, requestNames(standardFieldRequests(fannedOut, manifestsFanOutName)))
}
