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

package rolebinding

import (
	"context"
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
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"controller/apis/deckhouse.io/v1alpha3"
)

// Exercise real RBAC and the API server's UID/RV preconditions at the last
// write, including a source that vanishes after the reservation is authorized.
func TestServiceBindingAccessAtTransfer(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("local envtest binaries are required")
	}
	env := &envtest.Environment{UseExistingCluster: ptr.To(false), ErrorIfCRDPathMissing: true, CRDDirectoryPaths: []string{"../../../../../crds/projects.yaml", "../../../../../crds/projectrolebindings.yaml"}}
	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, env.Stop()) })
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, rbacv1.AddToScheme, v1alpha3.AddToScheme} {
		require.NoError(t, add(scheme))
	}
	c, err := client.NewWithWatch(cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)
	ctx := t.Context()
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", Labels: map[string]string{v1alpha3.ResourceLabelProject: "proj"}}}
	require.NoError(t, c.Create(ctx, ns))
	p := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: ns.Name, Annotations: map[string]string{v1alpha3.ProjectAnnotationAdoptedNamespaceUID: string(ns.UID)}}}
	require.NoError(t, c.Create(ctx, p))
	require.NoError(t, c.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "probe", Namespace: ns.Name}}))
	params := upsertParams("viewers", ns.Name, "d8:project:viewer")
	require.NoError(t, c.Create(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: params.RoleRef}, Rules: []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"configmaps"}, Verbs: []string{"get"}}}}))
	source := &v1alpha3.ProjectRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: params.OwnerName, Namespace: ns.Name}, Spec: v1alpha3.ProjectRoleBindingSpec{Subjects: params.Subjects, RoleRef: v1alpha3.RoleRef{Kind: "ClusterRole", Name: params.RoleRef}}}
	require.NoError(t, c.Create(ctx, source))
	params.Verify = VerifyFanout(c, source, p, ns.Name)
	probe := func(user string) func() error {
		conf := rest.CopyConfig(cfg)
		conf.Impersonate = rest.ImpersonationConfig{UserName: user, Groups: []string{"system:authenticated"}}
		api, err := kubernetes.NewForConfig(conf)
		require.NoError(t, err)
		return func() error {
			_, err := api.CoreV1().ConfigMaps(ns.Name).Get(ctx, "probe", metav1.GetOptions{})
			return err
		}
	}
	alice, bob := probe("alice"), probe("bob")
	require.True(t, apierrors.IsForbidden(alice()))
	require.True(t, apierrors.IsForbidden(bob()))
	key := client.ObjectKey{Namespace: ns.Name, Name: params.Name}
	revoked := interceptor.NewClient(c, interceptor.Funcs{Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		require.Empty(t, obj.(*rbacv1.RoleBinding).Subjects)
		require.NoError(t, cl.Delete(ctx, source))
		require.NoError(t, cl.Create(ctx, obj, opts...))
		require.True(t, apierrors.IsForbidden(alice()))
		t.Log("source removed at CREATE, empty reservation grants no access")
		return nil
	}})
	_, err = UpsertServiceRoleBinding(ctx, revoked, params, nil)
	require.ErrorContains(t, err, "binding source")
	require.True(t, apierrors.IsNotFound(c.Get(ctx, key, new(rbacv1.RoleBinding))))
	require.True(t, apierrors.IsForbidden(alice()))
	source.ResourceVersion = ""
	source.UID = ""
	require.NoError(t, c.Create(ctx, source))
	params.Verify = VerifyFanout(c, source, p, ns.Name)
	_, err = UpsertServiceRoleBinding(ctx, c, params, nil)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return alice() == nil }, 5*time.Second, 50*time.Millisecond)
	require.True(t, apierrors.IsForbidden(bob()))
	replacement := new(rbacv1.RoleBinding)
	require.NoError(t, c.Get(ctx, key, replacement))
	before := replacement.UID
	stale := interceptor.NewClient(c, interceptor.Funcs{Delete: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
		require.NoError(t, cl.Delete(ctx, replacement))
		replacement.ResourceVersion = ""
		replacement.UID = ""
		replacement.Subjects[0].Name = "bob"
		require.NoError(t, cl.Create(ctx, replacement))
		return cl.Delete(ctx, obj, opts...)
	}})
	err = NarrowServiceRoleBinding(ctx, stale, ns.Name, params.Name, params.RoleRef, nil)
	require.True(t, apierrors.IsConflict(err), "%v", err)
	live := new(rbacv1.RoleBinding)
	require.NoError(t, c.Get(ctx, key, live))
	require.NotEqual(t, before, live.UID)
	require.Equal(t, replacement.UID, live.UID)
	require.Eventually(t, func() bool { return apierrors.IsForbidden(alice()) && bob() == nil }, 5*time.Second, 50*time.Millisecond)
	t.Logf("stale DELETE on %s rejected, successor %s still grants only bob", before, live.UID)

	// The namespace finalizer keeps the API available after DELETE. The
	// requested switch from bob to alice must revoke bob without granting alice.
	require.NoError(t, c.Delete(ctx, ns))
	written, err := UpsertServiceRoleBinding(ctx, c, params, nil)
	require.NoError(t, err)
	require.True(t, written)
	require.Eventually(t, func() bool { return apierrors.IsForbidden(bob()) }, 5*time.Second, 50*time.Millisecond)
	require.True(t, apierrors.IsForbidden(alice()))
	require.True(t, apierrors.IsNotFound(c.Get(ctx, key, live)))
	written, err = UpsertServiceRoleBinding(ctx, c, params, nil)
	require.True(t, apierrors.HasStatusCause(err, corev1.NamespaceTerminatingCause), "%v", err)
	require.False(t, written)
}
