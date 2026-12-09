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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"controller/apis/deckhouse.io/v1alpha2"
	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/helm"
)

func TestAppliedReleaseStopsStaleReconcile(t *testing.T) {
	for _, tc := range []struct {
		name    string
		state   string
		legacy  bool
		adopted bool
	}{
		{name: "structured install with successor", state: "replaced"},
		{name: "legacy upgrade with successor", state: "replaced", legacy: true},
		{name: "terminating project", state: "terminating"},
		{name: "project gone during a nonempty first install", state: "gone"},
		{name: "project gone during upgrade", state: "gone", legacy: true},
		{name: "adopted namespace with external ownership", state: "gone", adopted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			old := outsideReleaseProject()
			if tc.adopted {
				old = adoptedProject("same-namespace")
			}
			old.UID = "first"
			if tc.state == "terminating" {
				old.Finalizers = []string{v1alpha3.ProjectFinalizer}
			}
			tmpl := structuredTemplate()
			if tc.legacy {
				tmpl = &v1alpha2.ProjectTemplate{ObjectMeta: metav1.ObjectMeta{Name: "legacy"}}
				tmpl.Spec.ResourcesTemplate = "kind: Namespace"
			}
			old.Spec.ProjectTemplateName = tmpl.Name
			key := client.ObjectKeyFromObject(old)
			objects := []client.Object{old, tmpl}
			if tc.adopted {
				objects = append(objects, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
					Name: old.Name, UID: "same-namespace", Annotations: map[string]string{helm.ResourceAnnotationReleaseName: "other"},
				}})
			}
			m, c, applies := adoptedProjectManager(t, "same-namespace", objects...)
			release := corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name: "sh.helm.release.v1.proj.v1", Namespace: helm.ReleaseStorageNamespace, UID: "first-revision",
				},
				Data: map[string][]byte{"release": []byte("nonempty revision")},
			}
			history := release.DeepCopy()
			history.Name, history.UID = "sh.helm.release.v1.proj.v2", "next-revision"
			if tc.legacy {
				require.NoError(t, c.Create(ctx, &release))
			}
			content := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "settings", Namespace: old.Name}}
			appliesAtReturn := 0
			var beforeNS corev1.Namespace
			var beforeProject v1alpha3.Project
			fh := &fakeHelmClient{
				noRelease:   !tc.legacy,
				applyResult: helm.ReleaseOutcome{Applied: true, Namespace: renderedAdoptedNamespace()},
				duringUpgrade: func(ctx context.Context) {
					appliesAtReturn = len(*applies)
					require.NoError(t, c.Get(ctx, key, &beforeNS))
					require.NoError(t, c.Create(ctx, content))
					if !tc.legacy {
						require.NoError(t, c.Create(ctx, &release))
					}
					require.NoError(t, c.Delete(ctx, old))
					if tc.state == "replaced" {
						successor := outsideReleaseProject()
						successor.UID = "second"
						successor.SetState(v1alpha3.ProjectStateError)
						require.NoError(t, c.Create(ctx, successor))
					}
					if tc.state != "gone" {
						require.NoError(t, c.Get(ctx, key, &beforeProject))
					}
					if tc.legacy {
						require.NoError(t, c.Create(ctx, history))
					}
				},
			}
			m.helmClient = fh
			directReads := 0
			m.apiReader = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if _, ok := obj.(*v1alpha3.Project); ok {
					directReads++
				}
				return cl.Get(ctx, key, obj, opts...)
			}})
			done, err := m.handleTemplate(ctx, old)
			require.NoError(t, err)
			assert.True(t, done)
			assert.Equal(t, 1, directReads)
			assert.Equal(t, 1, fh.upgradeCalls)
			assert.Zero(t, fh.deleteCalls)
			assert.Zero(t, fh.forgotNamespace)
			assert.Zero(t, fh.forgotMainNamespaceObjects)
			assert.Len(t, *applies, appliesAtReturn, "no namespace writes after Helm returns")
			var ns corev1.Namespace
			require.NoError(t, c.Get(ctx, key, &ns))
			assert.Equal(t, beforeNS, ns)
			var kept corev1.ConfigMap
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(content), &kept))
			assert.Equal(t, *content, kept)
			var live v1alpha3.Project
			err = c.Get(ctx, key, &live)
			if tc.state == "gone" {
				require.True(t, apierrors.IsNotFound(err))
			} else {
				require.NoError(t, err)
				assert.Equal(t, beforeProject, live)
			}
			var revisions corev1.SecretList
			require.NoError(t, c.List(ctx, &revisions, client.InNamespace(helm.ReleaseStorageNamespace)))
			expected := []corev1.Secret{release}
			if tc.legacy {
				expected = append(expected, *history)
			}
			assert.ElementsMatch(t, expected, revisions.Items)
		})
	}
}

func TestProjectStatusRetryPreservesSuccessor(t *testing.T) {
	for _, name := range []string{"conditions", "handover journal"} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			old := outsideReleaseProject()
			old.UID = "first"
			m, c := newManager(t, old)
			var stored v1alpha3.Project
			key := client.ObjectKeyFromObject(old)
			require.NoError(t, c.Get(ctx, key, &stored))
			successor := outsideReleaseProject()
			successor.UID = "second"
			successor.SetState(v1alpha3.ProjectStateError)
			attempts := 0
			m.client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{SubResourceUpdate: func(ctx context.Context, cl client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
				attempts++
				if attempts == 1 {
					assert.Equal(t, stored.ResourceVersion, obj.GetResourceVersion())
					require.NoError(t, c.Delete(ctx, &stored))
					require.NoError(t, c.Create(ctx, successor))
					return apierrors.NewConflict(v1alpha3.SchemeGroupVersion.WithResource("projects").GroupResource(), old.Name, errors.New("project replaced"))
				}
				return cl.SubResource(sub).Update(ctx, obj, opts...)
			}})
			old.SetState(v1alpha3.ProjectStateDeployed)
			var err error
			if name == "handover journal" {
				err = m.recordInStatus(ctx, old, func(status *v1alpha3.ProjectStatus) bool {
					status.State = v1alpha3.ProjectStateDeployed
					return true
				})
			} else {
				err = m.updateProjectStatus(ctx, old)
			}
			assert.Error(t, err)
			assert.Equal(t, 1, attempts)
			var live v1alpha3.Project
			require.NoError(t, c.Get(ctx, key, &live))
			assert.Equal(t, successor.Status, live.Status)
		})
	}
}
