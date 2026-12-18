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
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"controller/apis/deckhouse.io/v1alpha3"
	namespacemanager "controller/internal/manager/namespace"
)

const releaseMarkerKey = "projects.deckhouse.io/released-from-template"

func releasedPair() (*v1alpha3.Project, *corev1.Namespace) {
	p := throughProject(2)
	p.Labels[v1alpha3.ResourceLabelProject] = p.Name
	p.Annotations[releaseMarkerKey] = "v1/namespace/uid-project/uid-proj"
	p.Status.State = v1alpha3.ProjectStateDeployed
	p.Status.ObservedGeneration = p.Generation
	p.Status.Namespaces = []v1alpha3.NamespaceStatus{{Name: p.Name, Kind: v1alpha3.NamespaceKindMain}}
	p.SetConditionTrue("ManagementModeReady")
	ns := throughNamespace(map[string]string{v1alpha3.NamespaceLabelOutsideRelease: "true", v1alpha3.NamespaceLabelAdopted: "true"})
	return p, ns
}

func TestReleaseMarkerStopsLegacyReconcile(t *testing.T) {
	for _, value := range []string{"", "v1/namespace/uid-project/uid-proj", "v1/promoting/uid-project/uid-proj", "v1/returning/uid-project/uid-proj", "v2/new/uid-project/uid-proj", "v1/released/old/uid-proj"} {
		t.Run("marker="+value, func(t *testing.T) {
			p, ns := releasedPair()
			p.Annotations[releaseMarkerKey] = value
			p.Spec.ProjectTemplateName = ""
			mc := newModeCluster(t, p, ns)
			before, n := mc.project(t), mc.namespace(t)
			stale := before.DeepCopy()
			delete(stale.Annotations, releaseMarkerKey)
			m := mc.manager(t, false)
			_, err := m.Handle(t.Context(), stale)
			require.NoError(t, err)
			require.Empty(t, mc.writes)
			require.Equal(t, before, mc.project(t))
			require.Equal(t, n, mc.namespace(t))
		})
	}
}

func TestReleaseMarkerDoesNotAuthorizeDeletion(t *testing.T) {
	for name, change := range map[string]func(*v1alpha3.Project){
		"no controller finalizer": func(p *v1alpha3.Project) { p.Finalizers = []string{"example.com/other"} },
		"duplicate ready":         func(p *v1alpha3.Project) { p.Status.Conditions = append(p.Status.Conditions, p.Status.Conditions[0]) },
		"conflicting ready": func(p *v1alpha3.Project) {
			duplicate := p.Status.Conditions[0]
			duplicate.Status = corev1.ConditionFalse
			p.Status.Conditions = append(p.Status.Conditions, duplicate)
		},
		"old annotation":       func(p *v1alpha3.Project) { p.Status.Conditions = nil },
		"changed generation":   func(p *v1alpha3.Project) { p.Generation++ },
		"old observed":         func(p *v1alpha3.Project) { p.Status.ObservedGeneration-- },
		"no generation":        func(p *v1alpha3.Project) { delete(p.Annotations, v1alpha3.ProjectAnnotationAdoptedGeneration) },
		"additional namespace": func(p *v1alpha3.Project) { p.Status.Namespaces[0].Kind = "Additional" },
		"no namespace":         func(p *v1alpha3.Project) { p.Status.Namespaces = nil },
		"wrong project":        func(p *v1alpha3.Project) { p.UID = "successor" },
		"wrong namespace":      func(p *v1alpha3.Project) { p.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID] = "other" },
		"missing label":        func(p *v1alpha3.Project) { delete(p.Labels, v1alpha3.ResourceLabelProject) },
		"in release":           func(p *v1alpha3.Project) { delete(p.Annotations, v1alpha3.ProjectAnnotationNamespaceOutsideRelease) },
		"promoting":            func(p *v1alpha3.Project) { p.Annotations[releaseMarkerKey] = "v1/promoting/uid-project/uid-proj" },
		"returning":            func(p *v1alpha3.Project) { p.Annotations[releaseMarkerKey] = "v1/returning/uid-project/uid-proj" },
		"unknown":              func(p *v1alpha3.Project) { p.Annotations[releaseMarkerKey] = "v1/unknown/uid-project/uid-proj" },
	} {
		t.Run(name, func(t *testing.T) {
			p, _ := releasedPair()
			change(p)
			mc := newModeCluster(t, p)
			before := mc.project(t)
			_, err := mc.manager(t, false).Handle(t.Context(), before.DeepCopy())
			require.NoError(t, err)
			require.Equal(t, before, mc.project(t))
		})
	}
}

func TestReleaseMarkerChecksLiveNamespaceAndClaims(t *testing.T) {
	for _, what := range []string{"missing UID", "unlabelled", "additional", "claim", "no adopted", "no outside", "other project"} {
		t.Run(what, func(t *testing.T) {
			p, ns := releasedPair()
			now := metav1.Now()
			ns.DeletionTimestamp = &now
			ns.Finalizers = []string{"example.com/keep"}
			objs := []client.Object{p, ns}
			switch what {
			case "missing UID":
				ns.UID = ""
			case "unlabelled":
				delete(ns.Labels, v1alpha3.LabelManagedThroughNamespace)
			case "no adopted":
				delete(ns.Labels, v1alpha3.NamespaceLabelAdopted)
			case "no outside":
				delete(ns.Labels, v1alpha3.NamespaceLabelOutsideRelease)
			case "other project":
				ns.Labels[v1alpha3.ResourceLabelProject] = "different"
			case "additional":
				ns.Labels[v1alpha3.ResourceLabelProjectNamespace] = "x"
			case "claim":
				objs = append(objs, &v1alpha3.ProjectNamespace{ObjectMeta: metav1.ObjectMeta{Name: "test", Namespace: p.Name}})
			}
			mc := newModeCluster(t, objs...)
			before, n := mc.project(t), mc.namespace(t)
			_, err := mc.manager(t, false).Handle(t.Context(), before.DeepCopy())
			require.NoError(t, err)
			require.Equal(t, before, mc.project(t))
			require.Equal(t, n, mc.namespace(t))
		})
	}
}

// A second reconcile must verify the evidence again after deletionTimestamp is set.
// The fake client does not perform the API server's generation increment on DELETE.
func TestReleasedProjectFinalization(t *testing.T) {
	for _, state := range []string{"namespace", "released", "aborted"} {
		t.Run(state, func(t *testing.T) {
			p, _ := releasedPair()
			p.Annotations[releaseMarkerKey] = "v1/" + state + "/uid-project/uid-proj"
			p.Status.Namespaces[0].Kind = ""
			p.Finalizers = append(p.Finalizers, "example.com/owner")
			mc := newModeCluster(t, p)
			m := mc.manager(t, false)
			m.helmClient = nil // Any Helm action is a failure.
			_, err := m.Handle(t.Context(), mc.project(t))
			require.NoError(t, err)
			deleting := mc.project(t)
			require.NotNil(t, deleting.DeletionTimestamp)
			for _, increment := range []int64{0, 1, 2} {
				current := deleting.DeepCopy()
				current.Generation += increment
				next := newModeCluster(t, current)
				manager := next.manager(t, false)
				manager.helmClient = nil
				_, err = manager.Delete(t.Context(), next.project(t))
				require.NoError(t, err)
				if increment == 1 {
					require.Equal(t, []string{"example.com/owner"}, next.project(t).Finalizers)
				} else {
					require.Equal(t, deleting.Finalizers, next.project(t).Finalizers)
				}
			}
		})
	}
}

func TestReleasedProjectRechecksIdentity(t *testing.T) {
	old, _ := releasedPair()
	now := metav1.Now()
	old.DeletionTimestamp = &now
	old.Generation++
	for _, what := range []string{"new project", "new namespace with claim", "transfer resumed", "lost readiness"} {
		t.Run(what, func(t *testing.T) {
			p := old.DeepCopy()
			n := throughNamespace(nil)
			n.UID = "new"
			objects := []client.Object{p, n}
			switch what {
			case "new project":
				p.UID = "new"
				delete(p.Annotations, releaseMarkerKey)
			case "new namespace with claim":
				objects = append(objects, &v1alpha3.ProjectNamespace{ObjectMeta: metav1.ObjectMeta{Name: "test", Namespace: p.Name}})
			case "transfer resumed":
				p.Annotations[releaseMarkerKey] = "v1/returning/uid-project/uid-proj"
			case "lost readiness":
				p.Status.Conditions = nil
			}
			mc := newModeCluster(t, objects...)
			before := mc.project(t)
			m := mc.manager(t, false)
			m.helmClient = nil
			_, err := m.Delete(t.Context(), old.DeepCopy())
			require.NoError(t, err)
			require.Equal(t, before, mc.project(t))
			require.Empty(t, mc.writes)
		})
	}
}

// The Namespace controller does not watch Projects. Its first reconciliation
// may run before or after the previous Project starts terminating.
func TestReleasedProjectNamespaceRecreated(t *testing.T) {
	for _, phase := range []string{"active", "terminating"} {
		t.Run(phase, func(t *testing.T) {
			ctx := t.Context()
			p, _ := releasedPair()
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
				Name: p.Name, UID: "replacement", Annotations: map[string]string{"example.com/owner": "kept"},
			}}
			if phase == "terminating" {
				now := metav1.Now()
				p.DeletionTimestamp = &now
				p.Generation++
			}
			mc := newModeCluster(t, p, ns)
			before := mc.namespace(t)
			adopter := namespacemanager.New(mc.server, logr.Discard())
			result, err := adopter.Adopt(ctx, before.DeepCopy())
			require.NoError(t, err)
			require.Positive(t, result.RequeueAfter)
			require.Equal(t, before, mc.namespace(t))

			if phase == "active" {
				m := mc.manager(t, false)
				m.helmClient = nil
				_, err = m.Handle(ctx, mc.project(t))
				require.NoError(t, err)
				require.Equal(t, before, mc.namespace(t))
				deleting := mc.project(t)
				require.NotNil(t, deleting.DeletionTimestamp)
				// Model the API server's generation increment on DELETE.
				deleting.Generation++
				mc = newModeCluster(t, deleting, before.DeepCopy())
				adopter = namespacemanager.New(mc.server, logr.Discard())
			}
			m := mc.manager(t, false)
			m.helmClient = nil
			stale := mc.project(t)
			_, err = m.Delete(ctx, stale.DeepCopy())
			require.NoError(t, err)
			require.True(t, apierrors.IsNotFound(mc.server.Get(ctx, client.ObjectKey{Name: p.Name}, new(v1alpha3.Project))))
			require.Equal(t, before, mc.namespace(t))

			result, err = adopter.Adopt(ctx, mc.namespace(t))
			require.NoError(t, err)
			require.Zero(t, result.RequeueAfter)
			replacement := mc.project(t)
			require.Equal(t, string(ns.UID), replacement.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID])
			require.False(t, replacement.HasReleaseMarker())
			require.Equal(t, ns.Annotations, mc.namespace(t).Annotations)
			_, err = m.Delete(ctx, stale)
			require.NoError(t, err)
			require.Equal(t, replacement, mc.project(t))
		})
	}
}
