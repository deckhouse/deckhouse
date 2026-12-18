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
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/rolebinding"
)

func TestReconcileAfterConcurrentModeExit(t *testing.T) {
	for _, state := range []string{"same", "residual", "missing", "successor", "terminating", "new-project"} {
		t.Run(state, func(t *testing.T) {
			ctx := t.Context()
			project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{
				Name: "team-a", UID: "p1", Generation: 1,
				Labels: map[string]string{v1alpha3.LabelManagedThroughNamespace: "true"},
				Annotations: map[string]string{
					v1alpha3.ProjectAnnotationAdoptedGeneration:   "1",
					v1alpha3.ProjectAnnotationAdoptedNamespaceUID: "main-uid",
				},
			}}
			pn := projectNamespace("backend", "team-a", "backend")
			main := mainNamespace("team-a", "{}", map[string]string{v1alpha3.LabelManagedThroughNamespace: "true"})
			main.UID = "main-uid"
			r, c := newReconciler(t, project, pn, main)
			n := 0
			creates := 0
			r.Client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if _, ok := obj.(*corev1.Namespace); ok {
					creates++
				}
				return cl.Create(ctx, obj, opts...)
			}})
			r.apiReader = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{Get: func(q context.Context, cl client.WithWatch, k client.ObjectKey, o client.Object, opts ...client.GetOption) error {
				if _, ok := o.(*v1alpha3.Project); ok {
					n++
					if n == 2 {
						require.NoError(t, c.Get(q, k, main))
						if state != "residual" {
							delete(main.Labels, v1alpha3.LabelManagedThroughNamespace)
						}
						require.NoError(t, c.Update(q, main))
						before := new(v1alpha3.Project)
						require.NoError(t, c.Get(q, k, before))
						updated := before.DeepCopy()
						delete(updated.Labels, v1alpha3.LabelManagedThroughNamespace)
						delete(updated.Annotations, v1alpha3.ProjectAnnotationAdoptedGeneration)
						require.NoError(t, c.Update(q, updated))
						require.False(t, rolebinding.ProjectFanoutChanged(before, updated))
						switch state {
						case "missing", "successor", "terminating":
							if state == "terminating" {
								main.Finalizers = []string{"example.org/keep"}
								require.NoError(t, c.Update(q, main))
							}
							require.NoError(t, c.Delete(q, main))
							if state == "successor" {
								ns := mainNamespace("team-a", "{}", nil)
								ns.UID = "new-uid"
								require.NoError(t, c.Create(q, ns))
							}
						case "new-project":
							require.NoError(t, c.Delete(q, updated))
							updated.UID = "new-project"
							updated.ResourceVersion = ""
							require.NoError(t, c.Create(q, updated))
						}
					}
				}
				return cl.Get(q, k, o, opts...)
			}})
			result, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pn)})
			require.NoError(t, err)
			require.GreaterOrEqual(t, n, 2)
			err = c.Get(ctx, client.ObjectKey{Name: "team-a-backend"}, new(corev1.Namespace))
			t.Logf("Project GET=%d child=%v requeue=%v", n, err, result)
			if state == "same" || state == "residual" {
				live := new(corev1.Namespace)
				require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(main), live))
				require.NotContains(t, live.Labels, v1alpha3.LabelManagedThroughNamespace)
				require.NoError(t, err, "the same live pair already left the mode")
				require.Equal(t, 1, creates)
			} else {
				require.True(t, apierrors.IsNotFound(err))
				require.Zero(t, creates)
			}
		})
	}
}

func TestReleasedProjectStopsFirstNamespace(t *testing.T) {
	p := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "team-a", Annotations: map[string]string{"projects.deckhouse.io/released-from-template": "v1/returning/proj/main"}}}
	pn := projectNamespace("backend", p.Name, "backend")
	r, c := newReconciler(t, p, pn)
	_, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pn)})
	require.NoError(t, err)
	require.True(t, apierrors.IsNotFound(c.Get(t.Context(), client.ObjectKey{Name: "team-a-backend"}, new(corev1.Namespace))))
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(pn), pn))
	require.Empty(t, pn.Finalizers)
}
