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

package rolebinding_test

import (
	"context"
	"io"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/controllers/clusterprojectrolebinding"
	"controller/internal/controllers/projectrolebinding"
	"controller/internal/rolebinding"
	"controller/internal/testutil"
)

// Intercept the child UPDATE after the last source read. Use the actual
// reconcilers with direct clients, without starting asynchronous workers.
func TestConcurrentFanoutRevocation(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("local envtest binaries are required")
	}
	env := &envtest.Environment{UseExistingCluster: ptr.To(false), ErrorIfCRDPathMissing: true, CRDDirectoryPaths: []string{
		testutil.ModuleFile(t, "crds/projects.yaml"), testutil.ModuleFile(t, "crds/projectrolebindings.yaml"), testutil.ModuleFile(t, "crds/clusterprojectrolebindings.yaml"),
	}}
	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, env.Stop()) })
	cfg.QPS, cfg.Burst = 100, 200
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, rbacv1.AddToScheme, v1alpha3.AddToScheme} {
		require.NoError(t, add(scheme))
	}
	mgr, err := ctrl.NewManager(cfg, ctrl.Options{Scheme: scheme, Metrics: server.Options{BindAddress: "0"}})
	require.NoError(t, err)
	c, err := client.NewWithWatch(cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)
	prb := projectrolebinding.Reconciler{Client: c}
	cprb := clusterprojectrolebinding.Reconciler{Client: c}
	require.NoError(t, prb.SetupWithManager(mgr))
	require.NoError(t, cprb.SetupWithManager(mgr))
	ctx := t.Context()
	const ns = "team"
	const role = "d8:project:viewer"
	require.NoError(t, c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns, Labels: map[string]string{v1alpha3.ResourceLabelProject: ns}}}))
	require.NoError(t, c.Create(ctx, &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: ns, Finalizers: []string{v1alpha3.ProjectFinalizer}}}))
	require.NoError(t, c.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "probe", Namespace: ns}}))
	require.NoError(t, c.Create(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: role}, Rules: []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"configmaps"}, Verbs: []string{"get"}}}}))
	probe := func(name string) func() error {
		conf := rest.CopyConfig(cfg)
		conf.Impersonate = rest.ImpersonationConfig{UserName: name, Groups: []string{"system:authenticated"}}
		api, e := kubernetes.NewForConfig(conf)
		require.NoError(t, e)
		return func() error { _, e := api.CoreV1().ConfigMaps(ns).Get(ctx, "probe", metav1.GetOptions{}); return e }
	}
	alice, bob, old, removed := probe("alice"), probe("bob"), probe("old"), probe("removed")
	user := func(name string) rbacv1.Subject {
		return rbacv1.Subject{Kind: "User", APIGroup: rbacv1.GroupName, Name: name}
	}
	kept := []rbacv1.Subject{user("bob")}
	desired := []rbacv1.Subject{user("bob"), user("alice"), user("removed")}
	for _, kind := range []string{"prb", "cprb"} {
		for _, step := range []string{"create", "update", "cancel", "lost-response", "conflict", "stop"} {
			name := kind + "-" + step
			t.Run(name, func(t *testing.T) {
				ref := v1alpha3.RoleRef{Kind: "ClusterRole", Name: role}
				var source client.Object
				var subjects *[]rbacv1.Subject
				key := client.ObjectKey{Namespace: ns, Name: rolebinding.PRBServiceName(name)}
				if kind == "prb" {
					b := &v1alpha3.ProjectRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}, Spec: v1alpha3.ProjectRoleBindingSpec{RoleRef: ref}}
					source, subjects = b, &b.Spec.Subjects
				} else {
					b := &v1alpha3.ClusterProjectRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1alpha3.ClusterProjectRoleBindingSpec{RoleRef: ref}}
					source, subjects = b, &b.Spec.Subjects
					key.Name = rolebinding.CPRBServiceName(name)
				}
				req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(source)}
				run := func(q context.Context, cl client.Client) error {
					if kind == "prb" {
						r := prb
						r.Client = cl
						_, e := r.Reconcile(q, req)
						return e
					}
					r := cprb
					r.Client = cl
					_, e := r.Reconcile(q, req)
					return e
				}
				read := func() *rbacv1.RoleBinding {
					rb := new(rbacv1.RoleBinding)
					require.NoError(t, c.Get(ctx, key, rb))
					return rb
				}
				*subjects = desired
				if step != "create" {
					*subjects = []rbacv1.Subject{user("bob"), user("old"), user("removed")}
				}
				require.NoError(t, c.Create(ctx, source))
				t.Cleanup(func() {
					require.NoError(t, c.Delete(ctx, source))
					require.NoError(t, run(ctx, c))
					require.True(t, apierrors.IsNotFound(c.Get(ctx, key, new(rbacv1.RoleBinding))))
					require.Eventually(t, func() bool {
						return apierrors.IsForbidden(bob()) && apierrors.IsForbidden(alice()) && apierrors.IsForbidden(old())
					}, 5*time.Second, 25*time.Millisecond)
				})
				if step != "create" {
					require.NoError(t, run(ctx, c))
					require.Eventually(t, func() bool { return bob() == nil && old() == nil && removed() == nil && apierrors.IsForbidden(alice()) }, 5*time.Second, 25*time.Millisecond)
					require.NoError(t, c.Get(ctx, req.NamespacedName, source))
					*subjects = desired
					require.NoError(t, c.Update(ctx, source))
				}
				q, cancel := context.WithCancel(ctx)
				defer cancel()
				var written, concurrent *rbacv1.RoleBinding
				wrapped := interceptor.NewClient(c, interceptor.Funcs{
					Update: func(call context.Context, cl client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
						rb, ok := obj.(*rbacv1.RoleBinding)
						if !ok {
							return cl.Update(call, obj, opts...)
						}
						if written != nil {
							require.Equal(t, written.UID, rb.UID)
							require.Equal(t, written.ResourceVersion, rb.ResourceVersion)
							require.Equal(t, kept, rb.Subjects)
							if step == "conflict" {
								require.NoError(t, run(ctx, c))
								concurrent = read()
								err := cl.Update(call, obj, opts...)
								require.True(t, apierrors.IsConflict(err))
								return err
							}
							return cl.Update(call, obj, opts...)
						}
						require.Equal(t, desired, rb.Subjects)
						uid := source.GetUID()
						require.NoError(t, c.Get(ctx, req.NamespacedName, source))
						require.NotEmpty(t, source.GetFinalizers())
						*subjects = kept
						require.NoError(t, c.Update(ctx, source))
						require.Equal(t, uid, source.GetUID())
						// Keep the original response opaque to the caller on transport failure.
						written = rb.DeepCopy()
						require.NoError(t, cl.Update(call, written, opts...))
						t.Logf("intermediate child %s/%s subjects=%v alice GET=%v", written.UID, written.ResourceVersion, written.Subjects, alice())
						switch step {
						case "stop":
							panic("worker stopped after storage")
						case "lost-response":
							cancel()
							return io.ErrUnexpectedEOF
						case "cancel":
							cancel()
						}
						*rb = *written.DeepCopy()
						return nil
					},
				})
				if step == "stop" {
					require.PanicsWithValue(t, "worker stopped after storage", func() { _ = run(q, wrapped) })
					require.Equal(t, desired, read().Subjects)
					require.Eventually(t, func() bool { return alice() == nil && bob() == nil }, 5*time.Second, 25*time.Millisecond)
				} else {
					result := run(q, wrapped)
					require.NotNil(t, written)
					require.Equal(t, kept, read().Subjects, "stale grant after reconcile: %v", result)
					require.Error(t, result)
					if step == "conflict" {
						require.NotNil(t, concurrent)
						require.Equal(t, concurrent, read())
					}
				}
				check := func() {
					require.Eventually(t, func() bool {
						return apierrors.IsForbidden(alice()) && apierrors.IsForbidden(old()) && apierrors.IsForbidden(removed()) && bob() == nil
					}, 5*time.Second, 25*time.Millisecond)
				}
				if step != "stop" {
					check()
				}
				require.NoError(t, run(ctx, c))
				check()
				final := read()
				require.Equal(t, written.UID, final.UID)
				require.Equal(t, written.OwnerReferences, final.OwnerReferences)
				require.Equal(t, kept, final.Subjects)
				require.NoError(t, run(ctx, c))
				require.Equal(t, final.ResourceVersion, read().ResourceVersion)
				t.Logf("final child %s/%s alice, removed and old GET=403, bob GET=200, stable on repeat", final.UID, final.ResourceVersion)
			})
		}
	}
}
