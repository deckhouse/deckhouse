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

package crds_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/defaulting"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/listtype"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/pruning"
)

// validPermission is a requiredPermission with every field set.
func validPermission() map[string]any {
	return map[string]any{"group": "deckhouse.io", "resource": "applications", "verb": "update", "subresource": "status", "name": "my-app"}
}

// withPermission returns a valid object of the version with requiredPermission set to permission.
func withPermission(version string, permission any) map[string]any {
	object := namedAuthenticator(version, "app", "app.example.com")
	object["spec"].(map[string]any)["requiredPermission"] = permission
	return object
}

// TestDexAuthenticatorRequiredPermission: every field of requiredPermission with its edge values, in
// every version. verb and resource are required; resource and subresource take no slash and no dot
// (the plural of a CRD is a DNS-1035 label, and no built-in resource has a dot, so a dot is the group
// written into the resource, which would be checked as a resource nobody has); nothing
// takes a wildcard or a capital letter, which RBAC would compare as it is and match for nobody but
// an administrator with "*".
func TestDexAuthenticatorRequiredPermission(t *testing.T) {
	set := func(field string, value any) map[string]any {
		permission := validPermission()
		permission[field] = value
		return permission
	}
	without := func(field string) map[string]any {
		permission := validPermission()
		delete(permission, field)
		return permission
	}
	cases := []struct {
		name       string
		permission any
		valid      bool
	}{
		{"every field", validPermission(), true},
		{"verb and resource only", map[string]any{"resource": "pods", "verb": "get"}, true},
		{"empty object", map[string]any{}, false},
		{"not an object", "update applications", false},

		{"no verb", without("verb"), false},
		{"empty verb", set("verb", ""), false},
		{"verb get", set("verb", "get"), true},
		{"verb use", set("verb", "use"), true},
		{"verb bind", set("verb", "bind"), true},
		{"verb impersonate", set("verb", "impersonate"), true},
		{"verb with a capital", set("verb", "Get"), false},
		{"verb with a digit", set("verb", "get2"), false},
		{"verb wildcard", set("verb", "*"), false},
		{"verb with a dash", set("verb", "get-list"), false},
		{"verb with a space", set("verb", " get"), false},
		{"verb of 63", set("verb", strings.Repeat("a", 63)), true},
		{"verb of 64", set("verb", strings.Repeat("a", 64)), false},

		{"no resource", without("resource"), false},
		{"empty resource", set("resource", ""), false},
		{"resource pods", set("resource", "pods"), true},
		{"cluster resource", set("resource", "nodes"), true},
		{"resource with a subresource", set("resource", "pods/log"), false},
		{"resource with its group", set("resource", "applications.deckhouse.io"), false},
		{"resource with a dash", set("resource", "my-resources"), true},
		{"resource wildcard", set("resource", "*"), false},
		{"resource with a capital", set("resource", "Applications"), false},
		{"resource of 253", set("resource", strings.Repeat("a", 253)), true},
		{"resource of 254", set("resource", strings.Repeat("a", 254)), false},

		{"no group", without("group"), true},
		{"core group", set("group", ""), true},
		{"group apps", set("group", "apps"), true},
		{"group wildcard", set("group", "*"), false},
		{"group with a capital", set("group", "Deckhouse.io"), false},
		{"group with a slash", set("group", "deckhouse.io/v1"), false},
		{"group ending with a dot", set("group", "deckhouse."), false},

		{"no subresource", without("subresource"), true},
		{"empty subresource", set("subresource", ""), true},
		{"subresource log", set("subresource", "log"), true},
		{"subresource with a slash", set("subresource", "a/b"), false},
		{"subresource with a dot", set("subresource", "a.b"), false},
		{"subresource wildcard", set("subresource", "*"), false},

		{"no name", without("name"), true},
		{"empty name", set("name", ""), true},
		{"name of 253", set("name", strings.Repeat("a", 253)), true},
		{"name of 254", set("name", strings.Repeat("a", 254)), false},
	}
	for version, schema := range authenticatorSchemas(t) {
		for _, tc := range cases {
			t.Run(version+"/"+tc.name, func(t *testing.T) {
				validateAuthenticator(t, schema, withPermission(version, tc.permission), tc.valid)
			})
		}
	}
}

// TestDexAuthenticatorRequiredPermissionDefaultsAndPruning: the API server gives an omitted group
// the core group and drops a key the schema does not know: a namespace or a cluster scope written
// into requiredPermission does not move the check out of the namespace of the object.
func TestDexAuthenticatorRequiredPermissionDefaultsAndPruning(t *testing.T) {
	for version, schema := range authenticatorSchemas(t) {
		t.Run(version, func(t *testing.T) {
			structural, err := structuralschema.NewStructural(schema)
			require.NoError(t, err)

			object := withPermission(version, map[string]any{
				"resource": "applications", "verb": "update", "namespace": "other", "clusterScope": true,
			})
			pruning.Prune(object, structural, true)
			defaulting.Default(object, structural)
			validateAuthenticator(t, schema, object, true)

			spec := object["spec"].(map[string]any)
			require.Equal(t, map[string]any{"group": "", "resource": "applications", "verb": "update"}, spec["requiredPermission"])
			require.NotContains(t, spec, "requiredAccess")
		})
	}
}

// TestDexAuthenticatorRequiredAccess: scope takes one of four values; namespaces go with the scope
// Namespaces only and projects with the scope Projects only, each list of 1 to 20 distinct names of
// namespaces.
func TestDexAuthenticatorRequiredAccess(t *testing.T) {
	names := func(n int) []any {
		list := make([]any, 0, n)
		for i := range n {
			list = append(list, fmt.Sprintf("ns-%d", i))
		}
		return list
	}
	cases := []struct {
		name   string
		access any
		valid  bool
	}{
		{"empty object", map[string]any{}, true},
		{"scope Namespace", map[string]any{"scope": "Namespace"}, true},
		{"scope Project", map[string]any{"scope": "Project"}, true},
		{"scope unknown", map[string]any{"scope": "Cluster"}, false},
		{"scope in lower case", map[string]any{"scope": "namespace"}, false},
		{"not an object", true, false},

		{"Namespaces with one", map[string]any{"scope": "Namespaces", "namespaces": []any{"team-a"}}, true},
		{"Namespaces with 20", map[string]any{"scope": "Namespaces", "namespaces": names(20)}, true},
		{"Namespaces with 21", map[string]any{"scope": "Namespaces", "namespaces": names(21)}, false},
		{"Namespaces without the list", map[string]any{"scope": "Namespaces"}, false},
		{"Namespaces with an empty list", map[string]any{"scope": "Namespaces", "namespaces": []any{}}, false},
		{"Namespaces with projects", map[string]any{"scope": "Namespaces", "namespaces": []any{"a"}, "projects": []any{"p"}}, false},
		{"namespace of 63", map[string]any{"scope": "Namespaces", "namespaces": []any{strings.Repeat("a", 63)}}, true},
		{"namespace of 64", map[string]any{"scope": "Namespaces", "namespaces": []any{strings.Repeat("a", 64)}}, false},
		{"namespace with a capital", map[string]any{"scope": "Namespaces", "namespaces": []any{"Team"}}, false},
		{"namespace with a dot", map[string]any{"scope": "Namespaces", "namespaces": []any{"a.b"}}, false},
		{"namespace wildcard", map[string]any{"scope": "Namespaces", "namespaces": []any{"*"}}, false},
		{"empty namespace", map[string]any{"scope": "Namespaces", "namespaces": []any{""}}, false},

		{"Projects with one", map[string]any{"scope": "Projects", "projects": []any{"team-a"}}, true},
		{"Projects with 20", map[string]any{"scope": "Projects", "projects": names(20)}, true},
		{"Projects with 21", map[string]any{"scope": "Projects", "projects": names(21)}, false},
		{"Projects without the list", map[string]any{"scope": "Projects"}, false},
		{"Projects with namespaces", map[string]any{"scope": "Projects", "projects": []any{"p"}, "namespaces": []any{"a"}}, false},
		{"project with a capital", map[string]any{"scope": "Projects", "projects": []any{"Team"}}, false},

		{"namespaces without a scope", map[string]any{"namespaces": []any{"a"}}, false},
		{"projects without a scope", map[string]any{"projects": []any{"p"}}, false},
		{"Namespace with namespaces", map[string]any{"scope": "Namespace", "namespaces": []any{"a"}}, false},
		{"Project with projects", map[string]any{"scope": "Project", "projects": []any{"p"}}, false},
	}
	for version, schema := range authenticatorSchemas(t) {
		for _, tc := range cases {
			t.Run(version+"/"+tc.name, func(t *testing.T) {
				object := namedAuthenticator(version, "app", "app.example.com")
				object["spec"].(map[string]any)["requiredAccess"] = tc.access
				validateAuthenticator(t, schema, object, tc.valid)
			})
		}
		// The API server refuses a repeated item of a set list in its own pass, which the schema
		// validator of the tests does not run.
		t.Run(version+"/repeated name", func(t *testing.T) {
			structural, err := structuralschema.NewStructural(schema)
			require.NoError(t, err)
			for _, access := range []map[string]any{
				{"scope": "Namespaces", "namespaces": []any{"a", "a"}},
				{"scope": "Projects", "projects": []any{"p", "p"}},
			} {
				object := namedAuthenticator(version, "app", "app.example.com")
				object["spec"].(map[string]any)["requiredAccess"] = access
				require.NotEmpty(t, listtype.ValidateListSetsAndMaps(nil, structural, object))
			}
		})
		t.Run(version+"/with requiredPermission", func(t *testing.T) {
			object := withPermission(version, validPermission())
			object["spec"].(map[string]any)["requiredAccess"] = map[string]any{"scope": "Project"}
			validateAuthenticator(t, schema, object, true)
		})
	}
}

// TestDexAuthenticatorRequiredAccessDefaults: an empty requiredAccess gets the scope Namespace, and
// the boolean requireNamespaceAccess of earlier builds of the stack is not a field of the schema.
func TestDexAuthenticatorRequiredAccessDefaults(t *testing.T) {
	for version, schema := range authenticatorSchemas(t) {
		t.Run(version, func(t *testing.T) {
			structural, err := structuralschema.NewStructural(schema)
			require.NoError(t, err)

			object := namedAuthenticator(version, "app", "app.example.com")
			spec := object["spec"].(map[string]any)
			spec["requiredAccess"] = map[string]any{}
			spec["requireNamespaceAccess"] = true
			pruning.Prune(object, structural, true)
			defaulting.Default(object, structural)
			validateAuthenticator(t, schema, object, true)

			require.Equal(t, map[string]any{"scope": "Namespace"}, spec["requiredAccess"])
			require.NotContains(t, spec, "requireNamespaceAccess")
		})
	}
}

// TestDexAuthenticatorRequiredAccessStatus: the status the controller writes passes the schema and
// survives pruning.
func TestDexAuthenticatorRequiredAccessStatus(t *testing.T) {
	for version, schema := range authenticatorSchemas(t) {
		t.Run(version, func(t *testing.T) {
			structural, err := structuralschema.NewStructural(schema)
			require.NoError(t, err)

			status := map[string]any{"requiredAccess": map[string]any{
				"namespaces": []any{"team-a", "team-b"},
				"unresolved": []any{"gone"},
			}}
			object := namedAuthenticator(version, "app", "app.example.com")
			object["status"] = status
			pruning.Prune(object, structural, true)
			validateAuthenticator(t, schema, object, true)
			require.Equal(t, status, object["status"])
		})
	}
}
