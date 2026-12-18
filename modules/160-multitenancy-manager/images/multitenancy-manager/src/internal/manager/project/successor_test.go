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

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/helm"
)

func TestHandle_PreservesResourcesWhenAppliedProjectIsGone(t *testing.T) {
	for _, tc := range []struct {
		name                                             string
		install, missing, recreateAfterRead, terminating bool
	}{
		{name: "install/replaced", install: true},
		{name: "install/not found", install: true, missing: true},
		{name: "install/terminating", install: true, terminating: true},
		{name: "upgrade/terminating", terminating: true},
		{name: "upgrade/replaced"},
		{name: "upgrade/not found", missing: true},
		{name: "install/recreated after NotFound", install: true, missing: true, recreateAfterRead: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			old := outsideReleaseProject()
			old.UID = "old-project"
			old.Spec.ProjectTemplateName = "tmpl"
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: old.Name, UID: "original-namespace",
				Labels: map[string]string{v1alpha3.ResourceLabelProject: old.Name}}}
			template := structuredTemplate()
			before := []client.Object{old, template}
			if !tc.install {
				template.Spec.NetworkPolicy = nil
				template.Spec.ResourcesTemplate = "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: proj\n"
				before = append(before, ns)
			}
			m, cache, _ := adoptedProjectManager(t, string(ns.UID), before...)
			project := storedProject(t, cache)

			// The old Project has gone while Helm was applying. Its namespace, revision(s)
			// and a manifest object remain, even when a successor exists under the same name.
			successor := old.DeepCopy()
			successor.ResourceVersion = ""
			successor.UID = "new-project"
			successor.Status.ObservedGeneration = 7
			if tc.terminating {
				now := metav1.Now()
				successor.UID = old.UID
				successor.Finalizers = []string{v1alpha3.ProjectFinalizer}
				successor.DeletionTimestamp = &now
			}
			one := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "sh.helm.release.v1.proj.v1", Namespace: helm.ReleaseStorageNamespace, UID: "revision-1"}, Data: map[string][]byte{"release": []byte("previous revision")}}
			two := one.DeepCopy()
			two.Name, two.UID = "sh.helm.release.v1.proj.v2", "revision-2"
			two.Data["release"] = []byte("current revision")
			resource := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "settings", Namespace: ns.Name, UID: "successor-object"}, Data: map[string]string{"value": "successor"}}
			expected := []client.Object{ns, one, resource}
			if !tc.install {
				expected = append(expected, two)
			}
			if !tc.missing {
				expected = append(expected, successor)
			}
			_, server, _ := adoptedProjectManager(t, string(ns.UID), expected...)
			for _, obj := range expected {
				require.NoError(t, server.Get(ctx, client.ObjectKeyFromObject(obj), obj))
			}

			reads := 0
			counter := &writes{counting: true}
			h := &fakeHelmClient{
				noRelease:   tc.install,
				applyResult: helm.ReleaseOutcome{Applied: true, Namespace: renderedAdoptedNamespace()},
			}
			h.duringUpgrade = func(context.Context) {
				// The cache still has the old Project. The direct reader sees the committed state.
				cached := counter.funcs(interceptor.Funcs{})
				cached.Get = func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if p, ok := obj.(*v1alpha3.Project); ok {
						project.DeepCopyInto(p)
						return nil
					}
					return c.Get(ctx, key, obj, opts...)
				}
				m.client = interceptor.NewClient(server.(client.WithWatch), cached)
				m.apiReader = interceptor.NewClient(server.(client.WithWatch), interceptor.Funcs{
					Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
						err := c.Get(ctx, key, obj, opts...)
						if p, ok := obj.(*v1alpha3.Project); ok {
							if tc.missing {
								require.True(t, apierrors.IsNotFound(err))
								if tc.recreateAfterRead {
									require.NoError(t, c.Create(ctx, successor))
									expected = append(expected, successor)
								}
							} else {
								require.NoError(t, err)
								require.Equal(t, successor.UID, p.UID)
							}
							reads++
						}
						return err
					},
				})
			}
			m.helmClient = h
			result, err := m.Handle(ctx, project)
			require.Empty(t, counter.made, "writes after the old Project disappeared")
			require.NoError(t, err)
			require.True(t, result.IsZero())
			require.Equal(t, 1, reads)
			require.Equal(t, 1, h.upgradeCalls)
			require.Zero(t, h.deleteCalls)
			require.Zero(t, h.forgotNamespace)
			require.Zero(t, h.forgotMainNamespaceObjects)
			for _, want := range expected {
				got := want.DeepCopyObject().(client.Object)
				require.NoError(t, server.Get(ctx, client.ObjectKeyFromObject(want), got))
				require.Equal(t, want, got)
			}
		})
	}
}

func TestUpdateProjectStatus_RechecksUIDOnRetry(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"conflict", apierrors.NewConflict(schema.GroupResource{Group: "deckhouse.io", Resource: "projects"}, "proj", errors.New("concurrent write"))},
		{"service unavailable", apierrors.NewServiceUnavailable("temporary API failure")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			old := outsideReleaseProject()
			old.UID = "old"
			m, c := newManager(t, old)
			key := client.ObjectKeyFromObject(old)
			require.NoError(t, c.Get(ctx, key, old))
			updated := old.DeepCopy()
			updated.Labels = map[string]string{"updated": "true"}
			require.NoError(t, c.Update(ctx, updated))
			require.NotEqual(t, old.ResourceVersion, updated.ResourceVersion)
			old.SetState(v1alpha3.ProjectStateDeployed)

			successor := outsideReleaseProject()
			successor.UID = "new"
			successor.Status.ObservedGeneration = 17
			var reads []types.UID
			var writes []types.UID
			m.client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
				Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					err := cl.Get(ctx, key, obj, opts...)
					if err == nil {
						reads = append(reads, obj.GetUID())
					}
					return err
				},
				SubResourceUpdate: func(ctx context.Context, cl client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
					writes = append(writes, obj.GetUID())
					require.Equal(t, "status", sub)
					require.Equal(t, old.UID, obj.GetUID())
					require.Equal(t, updated.ResourceVersion, obj.GetResourceVersion())
					require.NoError(t, cl.Delete(ctx, updated))
					require.NoError(t, cl.Create(ctx, successor))
					return tc.err
				},
			})
			require.ErrorIs(t, m.updateProjectStatus(ctx, old), errProjectEnded)
			require.Equal(t, []types.UID{old.UID, successor.UID}, reads)
			require.Equal(t, []types.UID{old.UID}, writes)
			var live v1alpha3.Project
			require.NoError(t, c.Get(ctx, key, &live))
			require.Equal(t, successor.UID, live.UID)
			require.Equal(t, successor.Status, live.Status)
			require.Equal(t, successor.ResourceVersion, live.ResourceVersion)
		})
	}
}
