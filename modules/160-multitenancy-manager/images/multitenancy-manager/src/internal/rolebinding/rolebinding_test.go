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
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"controller/apis/deckhouse.io/v1alpha3"
)

func newClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, rbacv1.AddToScheme, v1alpha3.AddToScheme} {
		require.NoError(t, add(scheme))
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
}

func upsertParams(name, namespace, role string) UpsertParams {
	return UpsertParams{
		Name:        PRBServiceName(name),
		Namespace:   namespace,
		Project:     "proj",
		OwnerLabel:  v1alpha3.ResourceLabelOwnedByPRB,
		OwnerName:   name,
		RelatedWith: "proj/" + name,
		Subjects:    []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: "User", Name: "alice"}},
		RoleRef:     role,
	}
}

func TestServiceNames(t *testing.T) {
	assert.Equal(t, "d8:prb:viewers", PRBServiceName("viewers"))
	assert.Equal(t, "d8:cprb:admins", CPRBServiceName("admins"))
}

func TestIsRoleAllowed(t *testing.T) {
	allowed := []string{
		"d8:project:viewer",
		"d8:namespace:admin",
		"d8:project-capability:manage-rbac",
		"d8:namespace-capability:view",
		"d8:custom:my-role",
	}
	for _, name := range allowed {
		assert.Truef(t, IsRoleAllowed(name), "expected %q to be allowed", name)
	}

	denied := []string{
		"cluster-admin",
		"d8:system:masters",
		"d8:user-authz:admin",
		"admin",
		"",
	}
	for _, name := range denied {
		assert.Falsef(t, IsRoleAllowed(name), "expected %q to be denied", name)
	}
}

func TestProjectNamespaceNames(t *testing.T) {
	// no status: only the main namespace
	p := &v1alpha3.Project{}
	p.Name = "foo"
	assert.Equal(t, []string{"foo"}, ProjectNamespaceNames(p))

	// status without the main namespace: it is appended
	p.Status.Namespaces = []v1alpha3.NamespaceStatus{{Name: "foo-extra"}}
	assert.ElementsMatch(t, []string{"foo-extra", "foo"}, ProjectNamespaceNames(p))

	// status with the main namespace: not duplicated
	p.Status.Namespaces = []v1alpha3.NamespaceStatus{{Name: "foo"}, {Name: "foo-extra"}}
	got := ProjectNamespaceNames(p)
	assert.ElementsMatch(t, []string{"foo", "foo-extra"}, got)
	assert.Len(t, got, 2)
}

func TestCopySubjects(t *testing.T) {
	assert.Nil(t, CopySubjects(nil))

	in := []rbacv1.Subject{{Kind: "User", Name: "alice"}}
	out := CopySubjects(in)
	assert.Equal(t, in, out)

	// mutating the copy must not affect the source
	out[0].Name = "bob"
	assert.Equal(t, "alice", in[0].Name)
}

func TestUpsertServiceRoleBinding_Create(t *testing.T) {
	c := newClient(t)
	require.NoError(t, upsertForTest(context.Background(), c, upsertParams("viewers", "proj", "d8:project:viewer"), nil))

	rb := &rbacv1.RoleBinding{}
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Namespace: "proj", Name: PRBServiceName("viewers")}, rb))
	assert.Equal(t, "d8:project:viewer", rb.RoleRef.Name)
	assert.Equal(t, "ClusterRole", rb.RoleRef.Kind)
	assert.Equal(t, "viewers", rb.Labels[v1alpha3.ResourceLabelOwnedByPRB])
	assert.Equal(t, "proj", rb.Labels[v1alpha3.ResourceLabelProject])
	assert.Equal(t, v1alpha3.ResourceHeritageMultitenancy, rb.Labels[v1alpha3.ResourceLabelHeritage])
	assert.Equal(t, "proj/viewers", rb.Annotations[v1alpha3.ResourceAnnotationRelatedWith])
	require.Len(t, rb.Subjects, 1)
	assert.Equal(t, "alice", rb.Subjects[0].Name)
}

func TestUpsertServiceRoleBinding_RecreatesOnRoleRefChange(t *testing.T) {
	existing := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: PRBServiceName("viewers"), Namespace: "proj"},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "d8:project:viewer"},
	}
	c := newClient(t, existing)

	require.NoError(t, upsertForTest(context.Background(), c, upsertParams("viewers", "proj", "d8:project:admin"), nil))

	rb := &rbacv1.RoleBinding{}
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Namespace: "proj", Name: PRBServiceName("viewers")}, rb))
	assert.Equal(t, "d8:project:admin", rb.RoleRef.Name, "an immutable roleRef change must recreate the binding")
}

func TestUpsertServiceRoleBinding_UpdatesSubjectsInPlace(t *testing.T) {
	c := newClient(t)
	require.NoError(t, upsertForTest(context.Background(), c, upsertParams("viewers", "proj", "d8:project:viewer"), nil))

	p := upsertParams("viewers", "proj", "d8:project:viewer")
	p.Subjects = []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: "User", Name: "bob"}}
	require.NoError(t, upsertForTest(context.Background(), c, p, nil))

	rb := &rbacv1.RoleBinding{}
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Namespace: "proj", Name: PRBServiceName("viewers")}, rb))
	require.Len(t, rb.Subjects, 1)
	assert.Equal(t, "bob", rb.Subjects[0].Name)
}

// NarrowServiceRoleBinding keeps the subjects the binding still names, compared without the API group
// the API server fills in, adds none, and deletes the RoleBinding once no subject is left or the role
// changed. A RoleBinding that is not there is not made.
func TestNarrowServiceRoleBinding(t *testing.T) {
	ctx := context.Background()
	stored := func() *rbacv1.RoleBinding {
		return &rbacv1.RoleBinding{
			ObjectMeta: metav1.ObjectMeta{Name: "d8:prb:viewers", Namespace: "proj-db"},
			Subjects: []rbacv1.Subject{
				{APIGroup: rbacv1.GroupName, Kind: "User", Name: "alice"},
				{APIGroup: rbacv1.GroupName, Kind: "User", Name: "carol"},
				{Kind: rbacv1.ServiceAccountKind, Name: "deployer", Namespace: "proj-db"},
			},
			RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "d8:project:viewer"},
		}
	}
	key := client.ObjectKey{Namespace: "proj-db", Name: "d8:prb:viewers"}
	alice := rbacv1.Subject{Kind: "User", Name: "alice"}
	deployer := rbacv1.Subject{Kind: rbacv1.ServiceAccountKind, Name: "deployer", Namespace: "proj-db"}
	bob := rbacv1.Subject{Kind: "User", Name: "bob"}

	t.Run("keeps the subjects still named and adds none", func(t *testing.T) {
		c := newClient(t, stored())
		require.NoError(t, NarrowServiceRoleBinding(ctx, c, "proj-db", "d8:prb:viewers", "d8:project:viewer", []rbacv1.Subject{alice, deployer, bob}))
		rb := &rbacv1.RoleBinding{}
		require.NoError(t, c.Get(ctx, key, rb))
		assert.Equal(t, []rbacv1.Subject{stored().Subjects[0], stored().Subjects[2]}, rb.Subjects)
	})

	for _, tt := range []struct {
		name     string
		role     string
		subjects []rbacv1.Subject
	}{
		{name: "deletes it with its last subject", role: "d8:project:viewer", subjects: []rbacv1.Subject{bob}},
		{name: "deletes it when the role changes", role: "d8:project:editor", subjects: []rbacv1.Subject{alice}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := newClient(t, stored())
			require.NoError(t, NarrowServiceRoleBinding(ctx, c, "proj-db", "d8:prb:viewers", tt.role, tt.subjects))
			assert.True(t, k8serrors.IsNotFound(c.Get(ctx, key, &rbacv1.RoleBinding{})))
		})
	}

	// A subject is told apart by its kind and namespace as well as its name: a ServiceAccount of another
	// namespace or a User named like a Group is not the subject the binding names.
	t.Run("tells subjects apart by kind, namespace and name", func(t *testing.T) {
		ciDeployer := rbacv1.Subject{Kind: rbacv1.ServiceAccountKind, Name: "deployer", Namespace: "ci"}
		otherDeployer := rbacv1.Subject{Kind: rbacv1.ServiceAccountKind, Name: "deployer", Namespace: "other"}
		devsGroup := rbacv1.Subject{APIGroup: rbacv1.GroupName, Kind: rbacv1.GroupKind, Name: "devs"}
		devsUser := rbacv1.Subject{APIGroup: rbacv1.GroupName, Kind: rbacv1.UserKind, Name: "devs"}
		rb := stored()
		rb.Subjects = []rbacv1.Subject{ciDeployer, otherDeployer, devsGroup, devsUser}
		c := newClient(t, rb)
		require.NoError(t, NarrowServiceRoleBinding(ctx, c, "proj-db", "d8:prb:viewers", "d8:project:viewer", []rbacv1.Subject{ciDeployer, devsUser}))
		narrowed := &rbacv1.RoleBinding{}
		require.NoError(t, c.Get(ctx, key, narrowed))
		assert.Equal(t, []rbacv1.Subject{ciDeployer, devsUser}, narrowed.Subjects)
	})

	t.Run("makes no RoleBinding", func(t *testing.T) {
		c := newClient(t)
		require.NoError(t, NarrowServiceRoleBinding(ctx, c, "proj-db", "d8:prb:viewers", "d8:project:viewer", []rbacv1.Subject{alice}))
		assert.True(t, k8serrors.IsNotFound(c.Get(ctx, key, &rbacv1.RoleBinding{})))
	})
}

func TestPruneServiceRoleBindings(t *testing.T) {
	labels := func(project string) map[string]string {
		return map[string]string{v1alpha3.ResourceLabelOwnedByPRB: "viewers", v1alpha3.ResourceLabelProject: project}
	}
	keep := &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: PRBServiceName("viewers"), Namespace: "proj", Labels: labels("proj")}}
	stale := &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: PRBServiceName("viewers"), Namespace: "gone", Labels: labels("proj")}}
	foreign := &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: PRBServiceName("viewers"), Namespace: "other", Labels: labels("different")}}
	c := newClient(t, keep, stale, foreign)

	selector := map[string]string{v1alpha3.ResourceLabelOwnedByPRB: "viewers", v1alpha3.ResourceLabelProject: "proj"}
	pruned, err := PruneServiceRoleBindings(context.Background(), c, selector, map[string]struct{}{"proj": {}})
	require.NoError(t, err)
	assert.Equal(t, 1, pruned, "only the binding outside the target namespaces is deleted")

	assert.NoError(t, c.Get(context.Background(), client.ObjectKey{Namespace: "proj", Name: PRBServiceName("viewers")}, &rbacv1.RoleBinding{}),
		"a binding in a target namespace must be kept")
	assert.True(t, k8serrors.IsNotFound(c.Get(context.Background(), client.ObjectKey{Namespace: "gone", Name: PRBServiceName("viewers")}, &rbacv1.RoleBinding{})),
		"a binding outside the target namespaces must be pruned")
	assert.NoError(t, c.Get(context.Background(), client.ObjectKey{Namespace: "other", Name: PRBServiceName("viewers")}, &rbacv1.RoleBinding{}),
		"the selector is project-scoped: a binding of another project must survive")
}

func TestProjectFanoutChanged(t *testing.T) {
	base := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "p"}}
	base.Status.Namespaces = []v1alpha3.NamespaceStatus{{Name: "p", Kind: v1alpha3.NamespaceKindMain}}

	assert.False(t, ProjectFanoutChanged(base, base.DeepCopy()), "identical projects must not re-enqueue")

	// only status churn (conditions / observedGeneration / state) must be ignored
	churn := base.DeepCopy()
	churn.Status.ObservedGeneration = 7
	churn.Status.State = v1alpha3.ProjectStateDeployed
	churn.Status.Conditions = []v1alpha3.Condition{{Type: "Ready", Status: "True"}}
	assert.False(t, ProjectFanoutChanged(base, churn), "a project status write must not re-enqueue bindings")

	added := base.DeepCopy()
	added.Status.Namespaces = append(added.Status.Namespaces, v1alpha3.NamespaceStatus{Name: "p-extra", Kind: v1alpha3.NamespaceKindAdditional})
	assert.True(t, ProjectFanoutChanged(base, added), "a namespace-set change must re-enqueue bindings")

	virtual := base.DeepCopy()
	virtual.Labels = map[string]string{v1alpha3.ProjectLabelVirtualProject: "true"}
	assert.False(t, ProjectFanoutChanged(base, virtual), "the virtual label alone does not make a user project virtual")

	byTemplate := base.DeepCopy()
	byTemplate.Spec.ProjectTemplateName = v1alpha3.VirtualProjectTemplateName
	assert.True(t, ProjectFanoutChanged(base, byTemplate), "moving a project onto the virtual template must re-enqueue bindings")

	deleting := base.DeepCopy()
	now := metav1.Now()
	deleting.DeletionTimestamp = &now
	assert.True(t, ProjectFanoutChanged(base, deleting), "a deletion-state change must re-enqueue bindings")
}

// upsertForTest drops the "did it write" flag the fan-out limiter uses; these tests assert on the
// resulting object.
func upsertForTest(ctx context.Context, c client.Client, params UpsertParams, setOwner func(*rbacv1.RoleBinding) error) error {
	_, err := UpsertServiceRoleBinding(ctx, c, params, setOwner)
	return err
}

func TestFanOutFailureMessage(t *testing.T) {
	failed := []string{"b", "a"}
	assert.Equal(t, "the RoleBinding could not be written in 2 namespace(s): a, b",
		FanOutFailureMessage(failed, false))
	assert.Equal(t, []string{"b", "a"}, failed, "the slice of the caller is not sorted in place")
	assert.Equal(t, "stale RoleBindings could not be deleted", FanOutFailureMessage(nil, true))

	many := make([]string, 0, MaxFailedNamespacesInMessage+2)
	for i := range MaxFailedNamespacesInMessage + 2 {
		many = append(many, fmt.Sprintf("ns-%02d", i))
	}
	msg := FanOutFailureMessage(many, true)
	assert.Contains(t, msg, "in 12 namespace(s): ns-00, ")
	assert.Contains(t, msg, "ns-09 and 2 more; stale RoleBindings could not be deleted")
	assert.NotContains(t, msg, "ns-10")
}

func TestCreateDoesNotGrantBeforeVerifyingTheNewChild(t *testing.T) {
	c := newClient(t)
	var writes [][]rbacv1.Subject
	hooked := interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
		Create: func(ctx context.Context, cl client.WithWatch, o client.Object, opts ...client.CreateOption) error {
			writes = append(writes, CopySubjects(o.(*rbacv1.RoleBinding).Subjects))
			return cl.Create(ctx, o, opts...)
		},
		Update: func(ctx context.Context, cl client.WithWatch, o client.Object, opts ...client.UpdateOption) error {
			writes = append(writes, CopySubjects(o.(*rbacv1.RoleBinding).Subjects))
			return cl.Update(ctx, o, opts...)
		},
	})
	params := upsertParams("viewers", "proj", "d8:project:viewer")
	_, err := UpsertServiceRoleBinding(t.Context(), hooked, params, nil)
	require.NoError(t, err)
	require.Len(t, writes, 2)
	require.Empty(t, writes[0])
	require.Equal(t, params.Subjects, writes[1])
}

func TestStaleFanoutCannotGrantInReplacementNamespace(t *testing.T) {
	for _, kind := range []string{"changed UID", "revoked source", "new project", "new child"} {
		t.Run(kind, func(t *testing.T) {
			ctx := t.Context()
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "one", Labels: map[string]string{v1alpha3.ResourceLabelProject: "proj"}}}
			p := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "project", Annotations: map[string]string{v1alpha3.ProjectAnnotationAdoptedNamespaceUID: "one"}}}
			source := &v1alpha3.ProjectRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "viewers", Namespace: "proj", UID: "prb"}}
			c := newClient(t, p, ns, source)
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(source), source))
			params := upsertParams("viewers", "proj", "d8:project:viewer")
			params.Verify = VerifyFanout(c, source, p, "proj")
			var writes int
			hooked := interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
				Create: func(ctx context.Context, cl client.WithWatch, o client.Object, opts ...client.CreateOption) error {
					require.Empty(t, o.(*rbacv1.RoleBinding).Subjects)
					require.NoError(t, cl.Create(ctx, o, opts...))
					switch kind {
					case "changed UID":
						require.NoError(t, c.Delete(ctx, ns))
						ns.UID = "new"
						ns.ResourceVersion = ""
						require.NoError(t, c.Create(ctx, ns))
					case "revoked source":
						require.NoError(t, c.Delete(ctx, source))
					case "new project":
						require.NoError(t, c.Delete(ctx, p))
						p.UID = "new"
						p.ResourceVersion = ""
						require.NoError(t, c.Create(ctx, p))
					case "new child":
						replacement := o.DeepCopyObject().(*rbacv1.RoleBinding)
						require.NoError(t, c.Delete(ctx, o))
						replacement.ResourceVersion = ""
						replacement.UID = "new"
						replacement.Subjects = []rbacv1.Subject{{Kind: "User", Name: "successor"}}
						require.NoError(t, c.Create(ctx, replacement))
					}
					return nil
				},
				Update: func(ctx context.Context, cl client.WithWatch, o client.Object, opts ...client.UpdateOption) error {
					err := cl.Update(ctx, o, opts...)
					if err == nil {
						writes++
					}
					return err
				},
			})
			_, err := UpsertServiceRoleBinding(ctx, hooked, params, nil)
			require.Error(t, err)
			require.Zero(t, writes)
			var got rbacv1.RoleBinding
			err = c.Get(ctx, client.ObjectKey{Namespace: "proj", Name: params.Name}, &got)
			if kind == "new child" {
				require.NoError(t, err)
				require.Equal(t, "successor", got.Subjects[0].Name)
			} else {
				require.True(t, k8serrors.IsNotFound(err))
			}
		})
	}
}

// A transport error is ambiguous. Never correct a replacement or overwrite
// another writer, and never put an earlier subject back during compensation.
func TestFanoutLostReply(t *testing.T) {
	for _, step := range []string{"new UID", "new owner", "new subjects", "unavailable source", "role change", "source deletion", "unchanged"} {
		t.Run(step, func(t *testing.T) {
			ctx := t.Context()
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "ns", Labels: map[string]string{v1alpha3.ResourceLabelProject: "proj"}}}
			p := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "project"}}
			params := upsertParams("readers", ns.Name, "d8:project:viewer")
			src := &v1alpha3.ProjectRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: params.OwnerName, Namespace: ns.Name, UID: "prb"}, Spec: v1alpha3.ProjectRoleBindingSpec{
				RoleRef: v1alpha3.RoleRef{Kind: "ClusterRole", Name: params.RoleRef}, Subjects: params.Subjects,
			}}
			kept := params.Subjects[0]
			user := func(name string) rbacv1.Subject {
				return rbacv1.Subject{Kind: "User", APIGroup: rbacv1.GroupName, Name: name}
			}
			current := &rbacv1.RoleBinding{
				ObjectMeta: metav1.ObjectMeta{Name: params.Name, Namespace: ns.Name, UID: "child", Labels: map[string]string{
					params.OwnerLabel: params.OwnerName, v1alpha3.ResourceLabelProject: p.Name, v1alpha3.ResourceLabelHeritage: v1alpha3.ResourceHeritageMultitenancy,
				}},
				RoleRef: rbacv1.RoleRef{Kind: "ClusterRole", Name: params.RoleRef, APIGroup: rbacv1.GroupName}, Subjects: []rbacv1.Subject{kept, user("old")},
			}
			src.Spec.Subjects = []rbacv1.Subject{kept, user("new")}
			params.Subjects = src.Spec.Subjects
			c := newClient(t, p, ns, src, current).(client.WithWatch)
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(src), src))
			before := current.DeepCopy()
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(current), before))
			attempted := before.DeepCopy()
			attempted.Subjects = params.Subjects
			stored := attempted.DeepCopy()
			require.NoError(t, c.Update(ctx, stored))
			switch step {
			case "new UID":
				require.NoError(t, c.Delete(ctx, stored))
				stored.UID = "other"
				stored.ResourceVersion = ""
				require.NoError(t, c.Create(ctx, stored))
			case "new owner":
				stored.Labels[params.OwnerLabel] = "other"
				require.NoError(t, c.Update(ctx, stored))
			case "new subjects":
				stored.Subjects = []rbacv1.Subject{user("other")}
				require.NoError(t, c.Update(ctx, stored))
			}
			reader := interceptor.NewClient(c, interceptor.Funcs{Get: func(q context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if _, binding := obj.(*v1alpha3.ProjectRoleBinding); binding && step == "unavailable source" {
					return k8serrors.NewServiceUnavailable("retry")
				}
				return cl.Get(q, key, obj, opts...)
			}})
			guard := VerifyFanout(reader, src, p, ns.Name)
			switch step {
			case "role change":
				src.Spec.RoleRef.Name = "d8:project:manager"
				require.NoError(t, c.Update(ctx, src))
			case "source deletion":
				require.NoError(t, c.Delete(ctx, src))
			case "unchanged", "unavailable source":
			default:
				src.Spec.Subjects = []rbacv1.Subject{kept}
				require.NoError(t, c.Update(ctx, src))
			}
			err := guard.confirm(ctx, c, before, attempted, true)
			got := new(rbacv1.RoleBinding)
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(current), got))
			switch step {
			case "unavailable source":
				require.True(t, k8serrors.IsServiceUnavailable(err))
				require.Equal(t, []rbacv1.Subject{kept}, got.Subjects)
			case "role change", "source deletion":
				require.Error(t, err)
				require.Empty(t, got.Subjects)
			case "unchanged":
				require.NoError(t, err)
				require.Equal(t, stored, got)
			default:
				require.ErrorIs(t, err, errBindingReplaced)
				require.Equal(t, stored, got)
			}
		})
	}
}
