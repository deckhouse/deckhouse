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
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"controller/apis/deckhouse.io/v1alpha3"
)

func TestReconcileModeUsesLiveGeneration(t *testing.T) {
	for _, recorded := range []string{"1", "2"} {
		t.Run("live-2-"+recorded, func(t *testing.T) {
			ctx := t.Context()
			scheme := runtime.NewScheme()
			require.NoError(t, v1alpha3.AddToScheme(scheme))
			require.NoError(t, corev1.AddToScheme(scheme))
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
				Name: "team-a", UID: "same-namespace",
				Labels: map[string]string{v1alpha3.LabelManagedThroughNamespace: "true", v1alpha3.ResourceLabelProject: "team-a"},
			}}
			p := &v1alpha3.Project{
				ObjectMeta: metav1.ObjectMeta{
					Name: "team-a", UID: "same-project", Generation: 2, ResourceVersion: "2",
					Labels: map[string]string{v1alpha3.LabelManagedThroughNamespace: "true"},
					Annotations: map[string]string{
						v1alpha3.ProjectAnnotationAdoptedGeneration:   "1",
						v1alpha3.ProjectAnnotationAdoptedNamespaceUID: string(ns.UID),
					},
				},
				Spec: v1alpha3.ProjectSpec{ProjectTemplateName: "simple"},
			}
			live := p.DeepCopy()
			if recorded == "2" {
				live.ResourceVersion = "3"
				live.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration] = "2"
			}
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(live, ns).Build()
			stopped, err := runLegacyModeWriter(ctx, c, c, logr.Discard(), p)
			require.NoError(t, err)
			require.False(t, stopped)
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(p), live))
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(ns), ns))
			t.Logf("cache=2/1 live=2/%s stop=%v err=%v after project=%v ns=%v", recorded, stopped, err, live.ManagedThroughNamespace(), ns.Labels[v1alpha3.LabelManagedThroughNamespace])
			require.Equal(t, recorded == "2", ns.Labels[v1alpha3.LabelManagedThroughNamespace] == "true")
			require.Equal(t, recorded == "2", live.ManagedThroughNamespace())
		})
	}
}

func TestTakeNamespaceParametersWithoutAnnotations(t *testing.T) {
	ctx := t.Context()
	scheme := runtime.NewScheme()
	require.NoError(t, v1alpha3.AddToScheme(scheme))
	p := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "team-a", Generation: 1}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(p).Build()
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(p), p))
	require.NoError(t, takeNamespaceParameters(ctx, c, logr.Discard(), p, &corev1.Namespace{}))
	require.Equal(t, "1", p.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration])
}

func TestReleasedNamespaceSkipsMigrationAndModeExit(t *testing.T) {
	ctx := t.Context()
	scheme := runtime.NewScheme()
	require.NoError(t, v1alpha3.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))
	p := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "first", UID: "project", Labels: map[string]string{v1alpha3.LabelManagedThroughNamespace: "true"}, Annotations: map[string]string{v1alpha3.ProjectAnnotationAdoptedNamespaceUID: "namespace", "projects.deckhouse.io/released-from-template": "v1/released/project/namespace"}}}
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: p.Name, UID: "namespace", Labels: map[string]string{v1alpha3.LabelManagedThroughNamespace: "true"}}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(p, ns).Build()
	manager := New(c, logr.Discard())
	require.NoError(t, manager.Migrate(ctx))
	live := new(v1alpha3.Project)
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(p), live))
	require.Empty(t, live.Spec.ProjectTemplateName)
	delete(p.Annotations, "projects.deckhouse.io/released-from-template")
	stop, err := LeaveMode(ctx, c, c, p)
	require.NoError(t, err)
	require.True(t, stop)
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(ns), ns))
	require.Equal(t, "true", ns.Labels[v1alpha3.LabelManagedThroughNamespace])
}
