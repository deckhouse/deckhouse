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

package schema

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	sigsyaml "sigs.k8s.io/yaml"

	v1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	"github.com/deckhouse/node-controller/api/deckhouse.io/v1alpha1"
	"github.com/deckhouse/node-controller/api/deckhouse.io/v1alpha2"
)

// crdPath points at the CRD this module ships with. It lives outside the Go module, so the path is
// relative to this package directory.
const crdPath = "../../../../../crds/node_group.yaml"

// allowedOpaquePaths are spec subtrees this module deliberately does not model. Each entry needs a
// reason: either the schema belongs to somebody else, or it has no fixed keys at all. A path listed
// here is skipped together with everything under it.
var allowedOpaquePaths = map[string]string{
	"nodeTemplate.labels":      "free-form map[string]string, no fixed keys",
	"nodeTemplate.annotations": "free-form map[string]string, no fixed keys",
}

// TestNodeGroupSpecMatchesCRD fails when the shipped CRD holds a spec field the Go type cannot.
// Such a field decodes to nothing, disappears from the bashible context, shifts the node
// configuration checksum and re-runs bashible on every node — silently.
//
// The CRD lives outside this module; tools/test-go-ci.sh includes
// crds/ next to the module, so an MR that only touches crds/node_group.yaml runs this test too.
func TestNodeGroupSpecMatchesCRD(t *testing.T) {
	crdSpec := loadStoredVersionSpecSchema(t)
	goPaths := jsonPaths(reflect.TypeOf(v1.NodeGroupSpec{}), "")

	var missing []string
	walkSchema(crdSpec, "", func(path string) {
		if isAllowed(path) {
			return
		}
		if _, ok := goPaths[path]; !ok {
			missing = append(missing, path)
		}
	})

	sort.Strings(missing)
	require.Empty(t, missing,
		"CRD spec paths absent from v1.NodeGroupSpec — add the field, or record it in allowedOpaquePaths with a reason:\n%s",
		strings.Join(missing, "\n"))
}

// statusTypes pairs every version the CRD serves with the Go status type node-controller decodes
// it into: v1 is the storage version, the alpha ones go through the conversion webhook.
var statusTypes = map[string]reflect.Type{
	"v1alpha1": reflect.TypeOf(v1alpha1.NodeGroupStatus{}),
	"v1alpha2": reflect.TypeOf(v1alpha2.NodeGroupStatus{}),
	"v1":       reflect.TypeOf(v1.NodeGroupStatus{}),
}

// crdOnlyStatusPaths are status subtrees the CRD holds and the Go types do not, with the reason.
// Such a subtree does not survive a write through an alpha version: the webhook decodes the stored
// object into the Go types.
var crdOnlyStatusPaths = map[string]string{
	"deckhouse": "processed_status writes it as unstructured; a write through v1alpha1 or v1alpha2 drops it",
}

// goOnlyStatusPaths are status fields the Go types hold and the CRD does not, with the reason. The
// apiserver prunes such a field from every status write.
var goOnlyStatusPaths = map[string]string{
	"conditions.observedGeneration": "metav1.Condition field the CRD does not declare; pruned on write",
	"conditions.reason":             "metav1.Condition field the CRD does not declare; pruned on write",
}

// TestNodeGroupStatusMatchesCRD compares the status of every served version with its Go type, in
// both directions. Unlike spec, node-controller is the writer here: a field missing from the CRD is
// pruned from what the controller writes, and a field missing from a Go type is erased by any write
// through that version (a GitOps manifest, `kubectl label ng.v1alpha2.deckhouse.io`), because the
// conversion webhook decodes the stored object into it and back.
func TestNodeGroupStatusMatchesCRD(t *testing.T) {
	crd := loadCRD(t)

	for i := range crd.Spec.Versions {
		ver := crd.Spec.Versions[i]
		t.Run(ver.Name, func(t *testing.T) {
			goType, ok := statusTypes[ver.Name]
			require.True(t, ok, "the CRD serves %s, add its NodeGroupStatus to statusTypes", ver.Name)
			require.NotNil(t, ver.Schema, "version %s has no schema", ver.Name)
			status, ok := ver.Schema.OpenAPIV3Schema.Properties["status"]
			require.True(t, ok, "version %s has no status in schema", ver.Name)

			crdPaths := map[string]struct{}{}
			walkSchema(&status, "", func(path string) { crdPaths[path] = struct{}{} })
			goPaths := jsonPaths(goType, "")

			var crdOnly, goOnly []string
			for path := range crdPaths {
				if _, ok := goPaths[path]; !ok && !isUnder(crdOnlyStatusPaths, path) {
					crdOnly = append(crdOnly, path)
				}
			}
			for path := range goPaths {
				if _, ok := crdPaths[path]; !ok && !isUnder(goOnlyStatusPaths, path) {
					goOnly = append(goOnly, path)
				}
			}

			sort.Strings(crdOnly)
			sort.Strings(goOnly)
			require.Empty(t, crdOnly,
				"CRD status paths absent from %s.NodeGroupStatus — add the field and carry it in the converters, or record it in crdOnlyStatusPaths with a reason:\n%s",
				ver.Name, strings.Join(crdOnly, "\n"))
			require.Empty(t, goOnly,
				"%s.NodeGroupStatus paths absent from the CRD status — the apiserver prunes them; add them to the CRD, or record them in goOnlyStatusPaths with a reason:\n%s",
				ver.Name, strings.Join(goOnly, "\n"))
		})
	}
}

func isAllowed(path string) bool {
	return isUnder(allowedOpaquePaths, path)
}

// isUnder reports whether path is one of the listed paths or lies under one of them.
func isUnder(paths map[string]string, path string) bool {
	for allowed := range paths {
		if path == allowed || strings.HasPrefix(path, allowed+".") {
			return true
		}
	}
	return false
}

func loadCRD(t *testing.T) *apiextensionsv1.CustomResourceDefinition {
	t.Helper()

	raw, err := os.ReadFile(filepath.Clean(crdPath))
	require.NoError(t, err, "read NodeGroup CRD")

	crd := &apiextensionsv1.CustomResourceDefinition{}
	require.NoError(t, sigsyaml.Unmarshal(raw, crd), "decode NodeGroup CRD")
	return crd
}

// loadStoredVersionSpecSchema returns the spec schema of the version marked storage: true — the one
// objects are persisted as, and the only one this module decodes.
func loadStoredVersionSpecSchema(t *testing.T) *apiextensionsv1.JSONSchemaProps {
	t.Helper()

	crd := loadCRD(t)
	for i := range crd.Spec.Versions {
		ver := crd.Spec.Versions[i]
		if !ver.Storage {
			continue
		}
		require.NotNil(t, ver.Schema, "storage version %s has no schema", ver.Name)
		spec, ok := ver.Schema.OpenAPIV3Schema.Properties["spec"]
		require.True(t, ok, "storage version %s has no spec in schema", ver.Name)
		return &spec
	}

	t.Fatal("NodeGroup CRD has no storage version")
	return nil
}

// walkSchema visits every property path of an object schema, skipping subtrees the CRD itself
// declares open.
func walkSchema(s *apiextensionsv1.JSONSchemaProps, prefix string, visit func(path string)) {
	if s == nil {
		return
	}
	if s.XPreserveUnknownFields != nil && *s.XPreserveUnknownFields {
		return
	}
	for name := range s.Properties {
		prop := s.Properties[name]
		path := name
		if prefix != "" {
			path = prefix + "." + name
		}
		visit(path)

		switch prop.Type {
		case "object":
			walkSchema(&prop, path, visit)
		case "array":
			if prop.Items != nil && prop.Items.Schema != nil {
				walkSchema(prop.Items.Schema, path, visit)
			}
		}
	}
}

// jsonPaths returns every json-tagged path of a Go struct, following pointers, slices and nested
// structs, so the set is comparable with the schema walk above.
func jsonPaths(t reflect.Type, prefix string) map[string]struct{} {
	out := map[string]struct{}{}
	for t.Kind() == reflect.Ptr || t.Kind() == reflect.Slice {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return out
	}
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		name := strings.Split(field.Tag.Get("json"), ",")[0]
		if name == "" || name == "-" {
			continue
		}
		path := name
		if prefix != "" {
			path = prefix + "." + name
		}
		out[path] = struct{}{}
		for nested := range jsonPaths(field.Type, path) {
			out[nested] = struct{}{}
		}
	}
	return out
}
