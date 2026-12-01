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

// Package crdschema reads a provider's InstanceClass CRD and derives from it the specs the
// field-driven checks mutate: every field the CRD declares, the ones it requires, and the smallest
// and the most zeroed InstanceClass a user can create.
package crdschema

import (
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/stretchr/testify/require"
	sigsyaml "sigs.k8s.io/yaml"

	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/providertest/fixture"
)

// Field is one leaf of an InstanceClass CRD spec: the dot-path rolloutFields would name it by, and
// the type the CRD declares for it.
type Field struct {
	Path string
	Kind string
}

// Locate finds the InstanceClass CRD of a module. An explicit override, relative to the module, wins;
// then the two layouts provider modules use.
func Locate(t *testing.T, module fixture.Module, override string) string {
	t.Helper()

	if override != "" {
		return module.Path(override)
	}
	for _, candidate := range [][]string{
		{"crds", "instance_class.yaml"},
		{"candi", "openapi", "instance_class.yaml"},
	} {
		if module.Exists(candidate...) {
			return module.Path(candidate...)
		}
	}
	t.Fatalf("%s: no InstanceClass CRD under crds/ or candi/openapi/", module.Provider)
	return ""
}

// Fields reads every leaf of .spec out of the CRD at path. Leaves are scalars, arrays and free-form
// objects; nested objects are walked into, because that is how the rolloutFields dot-paths address
// them (DVP's "virtualMachine.cpu.cores").
func Fields(t *testing.T, path string) []Field {
	t.Helper()

	fields := map[string]string{}
	for _, spec := range specSchemas(t, path) {
		collectFields(spec, "", fields)
	}

	out := make([]Field, 0, len(fields))
	for fieldPath, kind := range fields {
		out = append(out, Field{Path: fieldPath, Kind: kind})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// Required collects the dot-paths the CRD marks required, at every level.
func Required(t *testing.T, path string) map[string]struct{} {
	t.Helper()

	out := map[string]struct{}{}
	for _, spec := range specSchemas(t, path) {
		collectRequired(spec, "", out)
	}
	return out
}

// specSchemas returns the schema of .spec for every served version of the CRD.
func specSchemas(t *testing.T, path string) []map[string]any {
	t.Helper()

	data, err := os.ReadFile(path)
	require.NoError(t, err, "provider InstanceClass CRD must exist: %s", filepath.Base(path))

	crd := map[string]any{}
	require.NoError(t, sigsyaml.Unmarshal(data, &crd))

	versions, _, err := fixture.NestedSlice(crd, "spec", "versions")
	require.NoError(t, err)
	require.NotEmpty(t, versions)

	var out []map[string]any
	for _, version := range versions {
		versionMap, ok := version.(map[string]any)
		if !ok {
			continue
		}
		spec, found, err := fixture.NestedMap(versionMap, "schema", "openAPIV3Schema", "properties", "spec")
		require.NoError(t, err)
		if found {
			out = append(out, spec)
		}
	}
	return out
}

func collectFields(schema map[string]any, prefix string, out map[string]string) {
	properties, ok := schema["properties"].(map[string]any)
	if !ok {
		return
	}
	for name, raw := range properties {
		property, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		path := name
		if prefix != "" {
			path = prefix + "." + name
		}
		kind, _ := property["type"].(string)
		if kind == "object" {
			if _, hasProperties := property["properties"]; hasProperties {
				collectFields(property, path, out)
				continue
			}
		}
		out[path] = kind
	}
}

func collectRequired(schema map[string]any, prefix string, out map[string]struct{}) {
	if list, ok := schema["required"].([]any); ok {
		for _, raw := range list {
			name, ok := raw.(string)
			if !ok {
				continue
			}
			path := name
			if prefix != "" {
				path = prefix + "." + name
			}
			out[path] = struct{}{}
		}
	}
	properties, ok := schema["properties"].(map[string]any)
	if !ok {
		return
	}
	for name, raw := range properties {
		property, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		path := name
		if prefix != "" {
			path = prefix + "." + name
		}
		collectRequired(property, path, out)
	}
}

// MinimalSpec keeps only the values the CRD requires (a nested map survives when anything under it
// does), which is the smallest InstanceClass a user can actually create.
func MinimalSpec(t *testing.T, spec map[string]any, required map[string]struct{}) map[string]any {
	t.Helper()

	out := map[string]any{}
	for key, value := range fixture.DeepCopy(t, spec) {
		keep(out, key, key, value, required)
	}
	return out
}

func keep(out map[string]any, path, key string, value any, required map[string]struct{}) {
	nested, isMap := value.(map[string]any)
	if !isMap {
		if _, ok := required[path]; ok {
			out[key] = value
		}
		return
	}

	kept := map[string]any{}
	for nestedKey, nestedValue := range nested {
		keep(kept, path+"."+nestedKey, nestedKey, nestedValue, required)
	}
	if len(kept) > 0 {
		out[key] = kept
	}
}

// ZeroedSpec sets every optional CRD field the fixture carries to the zero value of its declared
// type: the shape a user creates by writing `rootDiskSize: 0` or `additionalTags: {}`.
func ZeroedSpec(t *testing.T, spec map[string]any, fields []Field, required map[string]struct{}) map[string]any {
	t.Helper()

	out := fixture.DeepCopy(t, spec)
	for _, field := range fields {
		if _, isRequired := required[field.Path]; isRequired {
			continue
		}
		if _, present := fixture.FieldPresent(out, field.Path); !present {
			continue
		}
		fixture.SetPath(out, field.Path, ZeroValue(field.Kind))
	}
	return out
}

// EmptyListSpec replaces every list in the fixture with an empty one: v1 skipped an empty list by
// truthiness, and a v2 template that switched to hasKey would render an empty block instead.
func EmptyListSpec(t *testing.T, spec map[string]any) map[string]any {
	t.Helper()

	out := fixture.DeepCopy(t, spec)
	emptyLists(out)
	return out
}

func emptyLists(spec map[string]any) {
	for key, value := range spec {
		switch typed := value.(type) {
		case []any:
			spec[key] = []any{}
		case map[string]any:
			emptyLists(typed)
		}
	}
}

// ZeroValue is the zero value of a declared CRD type.
func ZeroValue(kind string) any {
	switch kind {
	case "integer", "number":
		return float64(0)
	case "boolean":
		return false
	case "array":
		return []any{}
	case "object":
		return map[string]any{}
	default:
		return ""
	}
}

// SampleValue returns a value of the declared type that differs from anything the fixtures use, so
// setting it is always a real change.
func SampleValue(kind string) any {
	switch kind {
	case "integer", "number":
		return float64(4242)
	case "boolean":
		return true
	case "array":
		return []any{"crd-parity"}
	case "object":
		return map[string]any{"crd-parity": "value"}
	default:
		return "crd-parity"
	}
}
