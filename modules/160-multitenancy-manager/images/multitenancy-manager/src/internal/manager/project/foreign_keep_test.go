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
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/require"
	helmkube "helm.sh/helm/v3/pkg/kube"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/cli-runtime/pkg/resource"
	coreac "k8s.io/client-go/applyconfigurations/core/v1"
	"k8s.io/client-go/kubernetes"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/structured-merge-diff/v6/fieldpath"

	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/adoption"
	"controller/internal/helm"
)

// Build the ownership sets with client-go's field-managed tracker, including a shared leaf.
func TestForeignReleaseKeepOwnership(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		owners []string
		want   bool
	}{
		{"absent", nil, false},
		{"external", []string{"helm"}, true},
		{"shared", []string{keepFieldOwner, "helm"}, true},
		{"unknown", []string{"unknown-before-managed-fields"}, true},
		{"controller-only", []string{keepFieldOwner, mainNamespaceCreateFieldOwner}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nsClient := k8sfake.NewClientset().CoreV1().Namespaces()
			ns, err := nsClient.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "original", Annotations: map[string]string{helm.ResourceAnnotationReleaseName: "external"}}}, metav1.CreateOptions{FieldManager: "creator"})
			require.NoError(t, err)
			for _, owner := range tc.owners {
				ns, err = nsClient.Apply(ctx, coreac.Namespace("proj").WithAnnotations(map[string]string{helm.ResourcePolicy: helm.ResourcePolicyKeep}), metav1.ApplyOptions{FieldManager: owner, Force: true})
				require.NoError(t, err)
			}
			if tc.name == "unknown" {
				ns.ManagedFields = nil
			}
			m, c, _ := adoptedProjectManager(t, "original", ns)
			// Reads of the ordinary cache never return complete managedFields.
			m.client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				err := cl.Get(ctx, key, obj, opts...)
				obj.SetManagedFields(nil)
				return err
			}})
			before := new(corev1.Namespace)
			key := client.ObjectKeyFromObject(ns)
			require.NoError(t, c.Get(ctx, key, before))
			require.NoError(t, m.applyKeep(ctx, ns.Name, ns.UID, true))
			after := new(corev1.Namespace)
			require.NoError(t, c.Get(ctx, key, after))
			require.Equal(t, tc.want, after.Annotations[helm.ResourcePolicy] == helm.ResourcePolicyKeep)
			if tc.want || tc.name == "absent" {
				require.Equal(t, before, after)
			}
		})
	}
}

func TestForeignKeepPatchPreconditions(t *testing.T) {
	ctx := context.Background()
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "original", Annotations: map[string]string{helm.ResourceAnnotationReleaseName: "external", helm.ResourcePolicy: helm.ResourcePolicyKeep},
		ManagedFields: []metav1.ManagedFieldsEntry{applyEntry(keepFieldOwner, nil, map[string]string{helm.ResourcePolicy: helm.ResourcePolicyKeep})}}}
	m, c, _ := adoptedProjectManager(t, "original", ns)
	key := client.ObjectKeyFromObject(ns)
	before := new(corev1.Namespace)
	require.NoError(t, c.Get(ctx, key, before))
	m.client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{Patch: func(ctx context.Context, cl client.WithWatch, obj client.Object, p client.Patch, opts ...client.PatchOption) error {
		data, err := p.Data(obj)
		require.NoError(t, err)
		var guarded corev1.Namespace
		require.NoError(t, json.Unmarshal(data, &guarded))
		require.Equal(t, before.UID, guarded.UID)
		require.Equal(t, before.ResourceVersion, guarded.ResourceVersion)
		ns := before.DeepCopy()
		ns.Labels = map[string]string{"new-owner": "user"}
		require.NoError(t, cl.Update(ctx, ns))
		return cl.Patch(ctx, obj, p, opts...)
	}})
	require.True(t, apierrors.IsConflict(m.applyKeep(ctx, ns.Name, ns.UID, true)))
	after := new(corev1.Namespace)
	require.NoError(t, c.Get(ctx, key, after))
	require.Equal(t, helm.ResourcePolicyKeep, after.Annotations[helm.ResourcePolicy])
}

// Exercise the real Helm upgrade removal path. GET serves the namespace after the
// controller's SSA, while the old revision deliberately lacks the annotation.
func TestForeignChartUpgradeReadsLiveKeepAfterNamespaceApply(t *testing.T) {
	for _, keep := range []bool{false, true} {
		name := "without keep"
		if keep {
			name = "with keep"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			scheme := runtime.NewScheme()
			require.NoError(t, corev1.AddToScheme(scheme))
			c := fake.NewClientBuilder().WithScheme(scheme).WithReturnManagedFields().Build()
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "original", Annotations: map[string]string{helm.ResourceAnnotationReleaseName: "external"}}}
			if keep {
				ns.Annotations[helm.ResourcePolicy] = helm.ResourcePolicyKeep
			}
			require.NoError(t, c.Create(ctx, ns, client.FieldOwner("helm")))
			m := New(c, nil, logr.Discard())
			desired := renderedAdoptedNamespace()
			desired.SetAnnotations(map[string]string{helm.ResourcePolicy: helm.ResourcePolicyKeep})
			require.NoError(t, m.applyMainNamespace(ctx, &v1alpha3.Project{}, helm.ReleaseOutcome{Namespace: desired}, ns.UID, true))
			var live corev1.Namespace
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(ns), &live))
			if keep {
				require.Equal(t, helm.ResourcePolicyKeep, live.Annotations[helm.ResourcePolicy])
				require.True(t, slices.ContainsFunc(live.ManagedFields, func(entry metav1.ManagedFieldsEntry) bool {
					if entry.Manager != "helm" || entry.FieldsV1 == nil {
						return false
					}
					fields := fieldpath.NewSet()
					require.NoError(t, fields.FromJSON(bytes.NewReader(entry.FieldsV1.Raw)))
					return fields.Has(fieldpath.MakePathOrDie("metadata", "annotations", helm.ResourcePolicy))
				}))
			}
			live.APIVersion, live.Kind = "v1", "Namespace"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/namespaces/proj" {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				switch r.Method {
				case http.MethodGet:
					_ = json.NewEncoder(w).Encode(&live)
				case http.MethodDelete:
					_ = json.NewEncoder(w).Encode(&metav1.Status{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"}, Status: "Success"})
				default:
					w.WriteHeader(http.StatusMethodNotAllowed)
				}
			}))
			defer server.Close()
			k, err := kubernetes.NewForConfig(&rest.Config{Host: server.URL})
			require.NoError(t, err)
			original := helmkube.ResourceList{&resource.Info{Name: ns.Name, Client: k.CoreV1().RESTClient(), Object: &corev1.Namespace{}, Mapping: &meta.RESTMapping{
				Resource: corev1.SchemeGroupVersion.WithResource("namespaces"), GroupVersionKind: corev1.SchemeGroupVersion.WithKind("Namespace"), Scope: meta.RESTScopeRoot}}}
			result, err := (&helmkube.Client{Log: t.Logf}).Update(original, nil, false)
			require.NoError(t, err)
			if keep {
				require.Empty(t, result.Deleted)
			} else {
				require.Len(t, result.Deleted, 1)
			}
		})
	}
}

func TestReleaseMigrationLeavesForeignKeepToItsOwner(t *testing.T) {
	ctx := context.Background()
	for _, policy := range []string{"", "keep"} {
		t.Run("policy="+policy, func(t *testing.T) {
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "original",
				Annotations: map[string]string{helm.ResourceAnnotationReleaseName: "external"}}}
			if policy != "" {
				ns.Annotations[helm.ResourcePolicy] = policy
			}
			_, c, applies := adoptedProjectManager(t, "original", ns)
			key := client.ObjectKeyFromObject(ns)
			var before, after corev1.Namespace
			require.NoError(t, c.Get(ctx, key, &before))
			releases := &fakeHelmClient{namespaceInRelease: true}
			require.NoError(t, adoption.TakeNamespaceOutOfRelease(ctx, c, c, releases, logr.Discard(), &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: ns.Name}}))
			require.NoError(t, c.Get(ctx, key, &after))
			require.Equal(t, before, after)
			require.Empty(t, *applies)
			require.Equal(t, 1, releases.forgotNamespace)
		})
	}
}

func TestForeignKeepUsesTheUIDOfTheNamespaceReadForReconcile(t *testing.T) {
	ctx := context.Background()
	stale := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "old", Annotations: map[string]string{helm.ResourceAnnotationReleaseName: "external", helm.ResourcePolicy: helm.ResourcePolicyKeep},
		ManagedFields: []metav1.ManagedFieldsEntry{applyEntry(keepFieldOwner, nil, map[string]string{helm.ResourcePolicy: helm.ResourcePolicyKeep})}}}
	successor := stale.DeepCopy()
	successor.UID = "new"
	m, _, _ := adoptedProjectManager(t, "old", stale)
	_, server, _ := adoptedProjectManager(t, "new", successor)
	m.apiReader = server
	require.ErrorIs(t, m.applyKeep(ctx, stale.Name, stale.UID, true), errNamespaceReplaced)
	var live corev1.Namespace
	require.NoError(t, server.Get(ctx, client.ObjectKeyFromObject(stale), &live))
	require.Equal(t, successor.UID, live.UID)
	require.Equal(t, helm.ResourcePolicyKeep, live.Annotations[helm.ResourcePolicy])
}
