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

package dexauthenticator

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/event"

	"user-authn-controller/internal/controller"
	"user-authn-controller/internal/naming"
)

// fakeProjects is the cluster requiredAccess is resolved against, as a test sets it.
type fakeProjects struct {
	disabled   bool
	namespaces map[string]*metav1.PartialObjectMetadata
	projects   map[string]*unstructured.Unstructured
	// bindings are the service RoleBindings of the grants by namespace.
	bindings map[string][]metav1.PartialObjectMetadata
}

func newFakeProjects() *fakeProjects {
	return &fakeProjects{
		namespaces: map[string]*metav1.PartialObjectMetadata{},
		projects:   map[string]*unstructured.Unstructured{},
		bindings:   map[string][]metav1.PartialObjectMetadata{},
	}
}

func (f *fakeProjects) Enabled() bool { return !f.disabled }

func (f *fakeProjects) Namespace(_ context.Context, name string) (*metav1.PartialObjectMetadata, error) {
	return f.namespaces[name], nil
}

func (f *fakeProjects) Project(_ context.Context, name string) (*unstructured.Unstructured, error) {
	if f.disabled {
		return nil, nil
	}
	return f.projects[name], nil
}

func (f *fakeProjects) GrantBindings(_ context.Context, namespace, project string) ([]metav1.PartialObjectMetadata, error) {
	var out []metav1.PartialObjectMetadata
	for _, binding := range f.bindings[namespace] {
		if binding.Labels[projectLabel] == project {
			out = append(out, binding)
		}
	}
	return out, nil
}

// namespace adds a namespace created at minute of testNow, in project when it is not empty.
func (f *fakeProjects) namespace(name, project string, minute int) *metav1.PartialObjectMetadata {
	ns := &metav1.PartialObjectMetadata{}
	ns.Name = name
	ns.CreationTimestamp = metav1.NewTime(testNow.Add(time.Duration(minute) * time.Minute))
	if project != "" {
		ns.Labels = map[string]string{projectLabel: project}
	}
	f.namespaces[name] = ns
	return ns
}

// project adds a Project with the namespaces in its status, each made by namespace with the
// project label.
func (f *fakeProjects) project(name string, namespaces ...string) *unstructured.Unstructured {
	items := make([]any, 0, len(namespaces))
	for _, ns := range namespaces {
		items = append(items, map[string]any{"name": ns, "kind": "Additional"})
	}
	project := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "deckhouse.io/v1alpha3",
		"kind":       "Project",
		"metadata":   map[string]any{"name": name},
		"spec":       map[string]any{"projectTemplateName": "default"},
		"status":     map[string]any{"namespaces": items},
	}}
	f.projects[name] = project
	return project
}

// grant fans a grant of the project out to the namespaces at minute.
func (f *fakeProjects) grant(project, owner string, minute int, namespaces ...string) {
	for _, ns := range namespaces {
		binding := metav1.PartialObjectMetadata{}
		binding.Name = "d8:prb:" + owner
		binding.Namespace = ns
		binding.CreationTimestamp = metav1.NewTime(testNow.Add(time.Duration(minute) * time.Minute))
		binding.Labels = map[string]string{projectHeritageLabel: projectHeritageValue, projectLabel: project, projectOwnedByPRB: owner}
		f.bindings[ns] = append(f.bindings[ns], binding)
	}
}

func accessOf(scope string, items ...string) *RequiredAccess {
	access := &RequiredAccess{Scope: scope}
	switch scope {
	case AccessScopeNamespaces:
		access.Namespaces = items
	case AccessScopeProjects:
		access.Projects = items
	}
	return access
}

// TestRequiredAccess_Validate: what the schema of the CRD checks.
func TestRequiredAccess_Validate(t *testing.T) {
	t.Parallel()

	tooMany := make([]string, maxAccessItems+1)
	for i := range tooMany {
		tooMany[i] = "ns-" + strings.Repeat("a", i%5+1)
	}
	tests := []struct {
		name   string
		access RequiredAccess
		ok     bool
	}{
		{name: "Namespace", access: RequiredAccess{Scope: AccessScopeNamespace}, ok: true},
		{name: "Project", access: RequiredAccess{Scope: AccessScopeProject}, ok: true},
		{name: "Namespaces", access: RequiredAccess{Scope: AccessScopeNamespaces, Namespaces: []string{"a", "b-c"}}, ok: true},
		{name: "Projects", access: RequiredAccess{Scope: AccessScopeProjects, Projects: []string{"p"}}, ok: true},
		{name: "unknown scope", access: RequiredAccess{Scope: "Cluster"}},
		{name: "Namespace with namespaces", access: RequiredAccess{Scope: AccessScopeNamespace, Namespaces: []string{"a"}}},
		{name: "Project with projects", access: RequiredAccess{Scope: AccessScopeProject, Projects: []string{"a"}}},
		{name: "Namespaces without namespaces", access: RequiredAccess{Scope: AccessScopeNamespaces}},
		{name: "Namespaces with projects", access: RequiredAccess{Scope: AccessScopeNamespaces, Namespaces: []string{"a"}, Projects: []string{"b"}}},
		{name: "Projects without projects", access: RequiredAccess{Scope: AccessScopeProjects}},
		{name: "Projects with namespaces", access: RequiredAccess{Scope: AccessScopeProjects, Projects: []string{"a"}, Namespaces: []string{"b"}}},
		{name: "a name that is not a namespace", access: RequiredAccess{Scope: AccessScopeNamespaces, Namespaces: []string{"Shop"}}},
		{name: "a name too long", access: RequiredAccess{Scope: AccessScopeProjects, Projects: []string{strings.Repeat("a", 64)}}},
		{name: "too many", access: RequiredAccess{Scope: AccessScopeNamespaces, Namespaces: tooMany}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if err := tt.access.validate(); (err == nil) != tt.ok {
				t.Errorf("validate(%+v) = %v, want ok %v", tt.access, err, tt.ok)
			}
		})
	}
}

// TestDecode_RequiredAccess: the scope defaults to Namespace, and a wrong field is refused.
func TestDecode_RequiredAccess(t *testing.T) {
	t.Parallel()

	obj := authenticatorObject("shop", "app", 0, "app.example.com")
	obj.Object["spec"].(map[string]any)["requiredAccess"] = map[string]any{}
	a, err := Decode(obj)
	if err != nil || a.RequiredAccess == nil || a.RequiredAccess.Scope != AccessScopeNamespace || !a.restricted() ||
		!slices.Equal(a.checkFields(), []string{fieldRequiredAccess}) {
		t.Errorf("an empty requiredAccess: %+v, %v", a.RequiredAccess, err)
	}

	obj.Object["spec"].(map[string]any)["requiredAccess"] = map[string]any{"scope": "Namespaces"}
	if _, err := Decode(obj); err == nil {
		t.Error("Namespaces without namespaces decoded")
	}
}

// TestAccessResolver checks every scope against the cluster: rules 1-7 and 9.
func TestAccessResolver(t *testing.T) {
	t.Parallel()

	cluster := func() *fakeProjects {
		f := newFakeProjects()
		// shop: a project with its main namespace and two more; shop-new is newer than the grants
		// and has them, shop-pending has not got them yet.
		f.project("shop", "shop", "shop-api", "shop-new", "shop-pending", "shop-gone", "shop-deleting", "other")
		f.namespace("shop", "shop", 0)
		f.namespace("shop-api", "shop", 1)
		f.namespace("shop-new", "shop", 30)
		f.namespace("shop-pending", "shop", 40)
		deleting := f.namespace("shop-deleting", "shop", 2)
		now := metav1.NewTime(testNow)
		deleting.DeletionTimestamp = &now
		f.grant("shop", "admins", 10, "shop", "shop-api", "shop-new", "shop-deleting")
		// A grant made after shop-api: shop-api does not have it yet and stays.
		f.grant("shop", "late", 50, "shop")
		// other is in the status, but its label says another project.
		f.namespace("other", "other", 0)
		// bank: a project with one namespace.
		f.project("bank", "bank")
		f.namespace("bank", "bank", 0)
		// virtual projects and namespaces outside any project.
		f.namespace("kube-system", "deckhouse", 0)
		f.namespace("loose", "", 0)
		virtual := f.project("templated", "templated")
		virtual.Object["spec"] = map[string]any{"projectTemplateName": "virtual"}
		f.namespace("templated", "templated", 0)
		empty := f.project("empty")
		empty.Object["status"] = map[string]any{}
		return f
	}
	tests := []struct {
		name       string
		namespace  string
		access     *RequiredAccess
		disabled   bool
		groups     [][]string
		status     AccessStatus
		reason     string
		messageHas string
	}{
		{
			name: "1. Namespace: the namespace of the object", namespace: "loose", access: accessOf(AccessScopeNamespace),
			groups: [][]string{{"loose"}}, status: AccessStatus{Namespaces: []string{"loose"}},
		},
		{
			name: "2, 5. Project: every usable namespace of the project, in one group", namespace: "shop-api", access: accessOf(AccessScopeProject),
			groups: [][]string{{"shop", "shop-api", "shop-new"}}, status: AccessStatus{Namespaces: []string{"shop", "shop-api", "shop-new"}},
		},
		{
			name: "3, 7. Namespaces: one group per namespace, the missing one unresolved", namespace: "loose",
			access: accessOf(AccessScopeNamespaces, "shop", "missing", "bank", "shop-deleting"),
			groups: [][]string{{"shop"}, {"bank"}}, status: AccessStatus{Namespaces: []string{"bank", "shop"}, Unresolved: []string{"missing", "shop-deleting"}},
		},
		{
			name: "4, 7. Projects: one group per project, the missing and virtual ones unresolved", namespace: "loose",
			access: accessOf(AccessScopeProjects, "bank", "gone", "shop", "deckhouse", "templated", "empty"),
			groups: [][]string{{"bank"}, {"shop", "shop-api", "shop-new"}},
			status: AccessStatus{Namespaces: []string{"bank", "shop", "shop-api", "shop-new"}, Unresolved: []string{"gone", "deckhouse", "templated", "empty"}},
		},
		{
			name: "6. Project outside a project", namespace: "loose", access: accessOf(AccessScopeProject),
			groups: nil, status: AccessStatus{Namespaces: []string{}}, reason: ReasonProjectNotFound, messageHas: "is in no project",
		},
		{
			name: "6. Project in a virtual project", namespace: "kube-system", access: accessOf(AccessScopeProject),
			status: AccessStatus{Namespaces: []string{}}, reason: ReasonProjectNotFound, messageHas: "virtual project deckhouse",
		},
		{
			name: "6. Project of a virtual template", namespace: "templated", access: accessOf(AccessScopeProject),
			status: AccessStatus{Namespaces: []string{}}, reason: ReasonProjectNotFound, messageHas: "is a virtual project",
		},
		{
			name: "6. Project with multitenancy-manager disabled", namespace: "shop", access: accessOf(AccessScopeProject), disabled: true,
			status: AccessStatus{Namespaces: []string{}}, reason: ReasonProjectNotFound, messageHas: "multitenancy-manager module is disabled",
		},
		{
			name: "6. Project whose Project is gone", namespace: "other", access: accessOf(AccessScopeProject),
			status: AccessStatus{Namespaces: []string{}}, reason: ReasonProjectNotFound, messageHas: "is not found",
		},
		{
			name: "7. Namespaces: none resolves", namespace: "loose", access: accessOf(AccessScopeNamespaces, "missing"),
			status: AccessStatus{Namespaces: []string{}, Unresolved: []string{"missing"}}, reason: ReasonRequiredAccessNotResolved, messageHas: "missing",
		},
		{
			name: "7. Projects: none resolves", namespace: "loose", access: accessOf(AccessScopeProjects, "gone"),
			status: AccessStatus{Namespaces: []string{}, Unresolved: []string{"gone"}}, reason: ReasonRequiredAccessNotResolved, messageHas: "gone",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f := cluster()
			f.disabled = tt.disabled
			a := testAuthenticator(tt.namespace, "app", 0, "app.example.com")
			a.RequiredAccess = tt.access
			got, err := newAccessResolver(f).resolve(t.Context(), a)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.EqualFunc(got.groups, tt.groups, slices.Equal[[]string]) {
				t.Errorf("groups = %v, want %v", got.groups, tt.groups)
			}
			if !slices.Equal(got.status.Namespaces, tt.status.Namespaces) || !slices.Equal(got.status.Unresolved, tt.status.Unresolved) {
				t.Errorf("status = %+v, want %+v", got.status, tt.status)
			}
			if got.reason != tt.reason || !strings.Contains(got.message, tt.messageHas) {
				t.Errorf("reason = %q %q, want %q with %q", got.reason, got.message, tt.reason, tt.messageHas)
			}
			// A record that lets nobody in has an empty anyOf, never none.
			record, _ := json.Marshal(got.record())
			if tt.reason != "" && string(record) != `{"anyOf":[]}` {
				t.Errorf("the record of an access that lets nobody in: %s", record)
			}
		})
	}
}

// TestAccessResolver_TooLarge: an access over the limit of the instance on the namespaces of a
// record lets nobody in, so that the instance never refuses the record and keeps the client it
// served before without the check; at the limit it is checked.
func TestAccessResolver_TooLarge(t *testing.T) {
	t.Parallel()

	// projects adds count projects of size namespaces each, named p0, p1, ...
	cluster := func(count, size int) (*fakeProjects, []string) {
		f := newFakeProjects()
		names := make([]string, 0, count)
		for p := range count {
			project := fmt.Sprintf("p%d", p)
			namespaces := make([]string, 0, size)
			for n := range size {
				namespace := project
				if n > 0 {
					namespace = fmt.Sprintf("%s-%d", project, n)
				}
				f.namespace(namespace, project, n)
				namespaces = append(namespaces, namespace)
			}
			f.project(project, namespaces...)
			names = append(names, project)
		}
		return f, names
	}
	tests := []struct {
		name        string
		count, size int
		scope       string
		tooLarge    bool
	}{
		{name: "Projects at the limit", count: 2, size: maxRecordNamespaces / 2, scope: AccessScopeProjects},
		{name: "Projects over the limit", count: 3, size: maxRecordNamespaces/3 + 1, scope: AccessScopeProjects, tooLarge: true},
		{name: "Project at the limit", count: 1, size: maxRecordNamespaces, scope: AccessScopeProject},
		{name: "Project over the limit", count: 1, size: maxRecordNamespaces + 1, scope: AccessScopeProject, tooLarge: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f, projects := cluster(tt.count, tt.size)
			a := testAuthenticator("p0", "app", 0, "app.example.com")
			a.RequiredAccess = accessOf(tt.scope, projects...)
			got, err := newAccessResolver(f).resolve(t.Context(), a)
			if err != nil {
				t.Fatal(err)
			}
			record, _ := json.Marshal(got.record())
			if !tt.tooLarge {
				if got.reason != "" || len(got.status.Namespaces) != tt.count*tt.size {
					t.Errorf("at the limit: reason %q, %d namespaces", got.reason, len(got.status.Namespaces))
				}
				return
			}
			total := tt.count * tt.size
			if got.reason != ReasonRequiredAccessTooLarge || !strings.Contains(got.message, fmt.Sprintf("comes to %d namespaces", total)) {
				t.Errorf("reason = %q %q, want %q", got.reason, got.message, ReasonRequiredAccessTooLarge)
			}
			if string(record) != `{"anyOf":[]}` || len(got.status.Namespaces) != 0 {
				t.Errorf("over the limit: record %s, status %+v", record, got.status)
			}
		})
	}
}

// TestAccessResolver_Refs: the resolver remembers what the objects refer to, for the watches.
func TestAccessResolver_Refs(t *testing.T) {
	t.Parallel()

	f := newFakeProjects()
	f.project("shop", "shop")
	f.namespace("shop", "shop", 0)
	resolver := newAccessResolver(f)
	for _, access := range []*RequiredAccess{accessOf(AccessScopeProject), accessOf(AccessScopeNamespaces, "a"), accessOf(AccessScopeProjects, "bank")} {
		a := testAuthenticator("shop", "app", 0, "app.example.com")
		a.RequiredAccess = access
		if _, err := resolver.resolve(t.Context(), a); err != nil {
			t.Fatal(err)
		}
	}
	var refs refsHolder
	refs.set(resolver.refs)
	for _, tc := range []struct {
		namespace, project string
		want               bool
	}{
		{namespace: "shop", want: true},
		{namespace: "a", want: true},
		{namespace: "shop-new", project: "shop", want: true},
		{namespace: "bank-new", project: "bank", want: true},
		{namespace: "unrelated", project: "unrelated"},
		{namespace: "unrelated"},
	} {
		if got := refs.namespace(tc.namespace, tc.project); got != tc.want {
			t.Errorf("namespace(%s, %s) = %v, want %v", tc.namespace, tc.project, got, tc.want)
		}
	}
	if !refs.project("bank") || !refs.project("shop") || refs.project("unrelated") {
		t.Error("the projects referred to are wrong")
	}
}

// TestUnavailableAccess: rule 10, the record of an object whose access cannot be checked asks the
// API that is not there, so that the instance answers with an error to everybody.
func TestUnavailableAccess(t *testing.T) {
	t.Parallel()

	a := testAuthenticator("shop", "app", 0, "app.example.com")
	a.RequiredAccess = accessOf(AccessScopeProject)
	for _, flag := range []bool{false, true} {
		// An access that resolved to nothing gets no group: never the namespace of the object.
		a.Access = &resolvedAccess{reason: ReasonProjectNotFound}
		if got := unavailableAccess(a, flag); len(got.AnyOf) != 0 || got.AnyOf == nil || got.Unavailable != flag {
			t.Errorf("flag %v, an access that resolved to nothing: %+v", flag, got)
		}
		a.Access = &resolvedAccess{groups: [][]string{{"a", "b"}}}
		if got := unavailableAccess(a, flag); !slices.EqualFunc(got.AnyOf, [][]string{{"a", "b"}}, slices.Equal[[]string]) || got.Unavailable != flag {
			t.Errorf("flag %v, a resolved access: %+v", flag, got)
		}
	}
}

// TestReconcile_RequiredAccessUnavailableAndBack: an object whose requiredAccess resolves to no
// namespace, in a cluster that loses the NamespaceAccessReview API and gets it back. At no step
// does its record carry a group: with the flag, which the pods apply, the record says the access
// cannot be checked; without it the record has no group and denies. Once the API is back the record
// has no flag.
func TestReconcile_RequiredAccessUnavailableAndBack(t *testing.T) {
	t.Parallel()

	for _, flag := range []bool{true, false} {
		t.Run(fmt.Sprintf("the pods apply the flag: %v", flag), func(t *testing.T) {
			t.Parallel()

			obj := authenticatorObject("shop", "app", 0, "app.example.com")
			obj.Object["spec"].(map[string]any)["requiredAccess"] = map[string]any{"scope": "Namespaces", "namespaces": []any{"gone-a", "gone-b"}}
			env := newTestEnv(t, testSettings, false, obj)
			env.instances.supports = []string{fieldRequiredPermission, fieldRequiredAccess}
			if flag {
				env.instances.supports = append(env.instances.supports, fieldRequiredAccessUnavailable)
			}
			f := newFakeProjects()
			f.namespace("shop", "", 0)
			env.tables.projects = f
			env.tables.namespaceAccess = fakeNamespaceAccess{available: true, known: true}

			step := 0
			check := func(wantReason string, wantUnavailable bool) {
				t.Helper()
				step++
				env.now = testNow.Add(time.Duration(step) * time.Hour)
				env.buildTables()
				env.load()
				env.mustReconcile(shopApp)
				record, found := env.table(naming.UserAuthenticatorInstance).record(shopApp)
				if !found || record.RequiredAccess == nil {
					t.Fatalf("step %d: the record %+v, %v", step, record.RequiredAccess, found)
				}
				if len(record.RequiredAccess.AnyOf) != 0 || record.RequiredAccess.Unavailable != wantUnavailable {
					t.Errorf("step %d: requiredAccess of the record = %+v, want no group and unavailable %v", step, record.RequiredAccess, wantUnavailable)
				}
				if c := env.condition(shopApp); c.Reason != wantReason {
					t.Errorf("step %d: condition = %+v, want %s", step, c, wantReason)
				}
			}

			check(ReasonRequiredAccessNotResolved, false)
			env.tables.namespaceAccess = fakeNamespaceAccess{available: false, known: true}
			check(ReasonNamespaceAccessUnavailable, flag)
			env.tables.namespaceAccess = fakeNamespaceAccess{available: true, known: true}
			check(ReasonRequiredAccessNotResolved, false)
		})
	}
}

// TestReconcile_RequiredAccess: the record carries the namespaces the access resolved to, the
// status of the object shows them, an access that resolves to nothing keeps the record and lets
// nobody in, and a change of the project builds the tables again.
func TestReconcile_RequiredAccess(t *testing.T) {
	t.Parallel()

	obj := authenticatorObject("shop", "app", 0, "app.example.com")
	obj.Object["spec"].(map[string]any)["requiredAccess"] = map[string]any{"scope": "Project"}
	env := newTestEnv(t, testSettings, false, obj)
	env.instances.supports = []string{fieldRequiredPermission, fieldRequiredAccess}
	f := newFakeProjects()
	f.project("shop", "shop", "shop-api")
	f.namespace("shop", "shop", 0)
	f.namespace("shop-api", "shop", 1)
	env.tables.projects = f

	env.serve(shopApp)
	record, _ := env.table(naming.UserAuthenticatorInstance).record(shopApp)
	if record.RequiredAccess == nil || !slices.EqualFunc(record.RequiredAccess.AnyOf, [][]string{{"shop", "shop-api"}}, slices.Equal[[]string]) {
		t.Fatalf("the record: %+v", record.RequiredAccess)
	}
	if got := statusAccess(t, env); !slices.Equal(got, []string{"shop", "shop-api"}) {
		t.Errorf("status.requiredAccess.namespaces = %v", got)
	}
	if !env.tables.refs.namespace("shop-billing", "shop") {
		t.Error("a new namespace of the project does not build the tables again")
	}

	// The project is gone: the object keeps its record, which lets nobody in, and is not served.
	delete(f.projects, "shop")
	env.now = testNow.Add(time.Hour)
	env.buildTables()
	env.load()
	env.mustReconcile(shopApp)
	closed, found := env.table(naming.UserAuthenticatorInstance).record(shopApp)
	if !found || closed.RequiredAccess == nil || len(closed.RequiredAccess.AnyOf) != 0 || closed.ClientSecret != record.ClientSecret {
		t.Fatalf("the record of an object whose project is gone: %+v, %v", closed.RequiredAccess, found)
	}
	if c := env.condition(shopApp); c.Status != "False" || c.Reason != ReasonProjectNotFound {
		t.Errorf("condition = %+v", c)
	}
	if got := statusAccess(t, env); len(got) != 0 {
		t.Errorf("status.requiredAccess.namespaces = %v, want none", got)
	}

	// Without requiredAccess the status has none.
	live := env.object(shopApp)
	delete(live.Object["spec"].(map[string]any), "requiredAccess")
	live.SetGeneration(live.GetGeneration() + 1)
	if err := env.client.Update(t.Context(), live); err != nil {
		t.Fatal(err)
	}
	env.now = testNow.Add(2 * time.Hour)
	env.buildTables()
	env.load()
	env.mustReconcile(shopApp)
	if _, found, _ := unstructured.NestedMap(env.object(shopApp).Object, "status", "requiredAccess"); found {
		t.Error("status.requiredAccess stays without the field")
	}
}

// TestReconcile_RequiredAccessTooLarge: an object served without checks that gets a requiredAccess
// over the limit of the instance gets a record that lets nobody in, not one the instance would
// refuse and serve the old client for.
func TestReconcile_RequiredAccessTooLarge(t *testing.T) {
	t.Parallel()

	obj := authenticatorObject("shop", "app", 0, "app.example.com")
	env := newTestEnv(t, testSettings, false, obj)
	env.instances.supports = []string{fieldRequiredPermission, fieldRequiredAccess}
	f := newFakeProjects()
	projects := []any{}
	for p := range 2 {
		project := fmt.Sprintf("p%d", p)
		namespaces := []string{project}
		f.namespace(project, project, 0)
		for n := 1; n <= maxRecordNamespaces/2; n++ {
			namespace := fmt.Sprintf("%s-%d", project, n)
			f.namespace(namespace, project, 0)
			namespaces = append(namespaces, namespace)
		}
		f.project(project, namespaces...)
		projects = append(projects, project)
	}
	env.tables.projects = f

	env.serve(shopApp)
	record, _ := env.table(naming.UserAuthenticatorInstance).record(shopApp)
	if record.RequiredAccess != nil {
		t.Fatalf("a record without requiredAccess has %+v", record.RequiredAccess)
	}

	live := env.object(shopApp)
	live.Object["spec"].(map[string]any)["requiredAccess"] = map[string]any{"scope": "Projects", "projects": projects}
	live.SetGeneration(live.GetGeneration() + 1)
	if err := env.client.Update(t.Context(), live); err != nil {
		t.Fatal(err)
	}
	env.now = testNow.Add(time.Hour)
	env.buildTables()
	env.load()
	env.mustReconcile(shopApp)
	closed, found := env.table(naming.UserAuthenticatorInstance).record(shopApp)
	if !found || closed.RequiredAccess == nil || len(closed.RequiredAccess.AnyOf) != 0 || closed.ClientSecret != record.ClientSecret {
		t.Fatalf("the record of an object over the limit: %+v, %v", closed.RequiredAccess, found)
	}
	if c := env.condition(shopApp); c.Status != "False" || c.Reason != ReasonRequiredAccessTooLarge || !strings.Contains(c.Message, "comes to 1002 namespaces") {
		t.Errorf("condition = %+v", c)
	}
	if got := statusAccess(t, env); len(got) != 0 {
		t.Errorf("status.requiredAccess.namespaces = %v, want none", got)
	}
}

// TestMapNamespace: only a namespace requiredAccess refers to builds the tables again.
func TestMapNamespace(t *testing.T) {
	t.Parallel()

	r := &TableReconciler{}
	refs := newAccessRefs()
	refs.namespaces["shop"] = struct{}{}
	refs.projects["bank"] = struct{}{}
	r.refs.set(refs)
	for _, tc := range []struct {
		name, project string
		want          bool
	}{
		{name: "shop", want: true},
		{name: "bank-new", project: "bank", want: true},
		{name: "other", project: "other"},
	} {
		ns := &metav1.PartialObjectMetadata{}
		ns.Name = tc.name
		if tc.project != "" {
			ns.Labels = map[string]string{projectLabel: tc.project}
		}
		if got := len(r.mapNamespace(t.Context(), ns)) > 0; got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}

	predicate := namespaceMembershipChanged()
	old := &metav1.PartialObjectMetadata{}
	old.Name = "shop"
	moved := old.DeepCopy()
	moved.Labels = map[string]string{projectLabel: "bank"}
	deleting := old.DeepCopy()
	now := metav1.Now()
	deleting.DeletionTimestamp = &now
	relabeled := old.DeepCopy()
	relabeled.Labels = map[string]string{"team": "a"}
	if !predicate.Update(event.UpdateEvent{ObjectOld: old, ObjectNew: moved}) || !predicate.Update(event.UpdateEvent{ObjectOld: old, ObjectNew: deleting}) ||
		predicate.Update(event.UpdateEvent{ObjectOld: old, ObjectNew: relabeled}) {
		t.Error("the predicate of the namespaces lets through the wrong updates")
	}
}

// statusAccess returns status.requiredAccess.namespaces of shop/app.
func statusAccess(t *testing.T, env *testEnv) []string {
	t.Helper()

	got, _, _ := unstructured.NestedStringSlice(env.object(shopApp).Object, "status", "requiredAccess", "namespaces")
	return got
}

// object returns the DexAuthenticator key as the cluster has it.
func (e *testEnv) object(key types.NamespacedName) *unstructured.Unstructured {
	e.t.Helper()

	obj := controller.Object(controller.DexAuthenticatorGVK)
	if !e.exists(obj, key.Namespace, key.Name) {
		e.t.Fatalf("DexAuthenticator %s is gone", key)
	}
	return obj
}
