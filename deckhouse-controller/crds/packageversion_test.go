// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package crds

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	apiextensions "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	crdvalidation "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/validation"
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	structuralcel "k8s.io/apiextensions-apiserver/pkg/apiserver/schema/cel"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/pruning"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/validation"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation/field"
	celconfig "k8s.io/apiserver/pkg/apis/cel"
	"sigs.k8s.io/yaml"
)

func TestPackageVersionStatus(t *testing.T) {
	for _, file := range []string{"applicationpackageversion.yaml", "modulepackageversion.yaml"} {
		t.Run(file, func(t *testing.T) {
			data, err := os.ReadFile(file)
			require.NoError(t, err)
			var crd apiextensionsv1.CustomResourceDefinition
			require.NoError(t, yaml.Unmarshal(data, &crd))
			require.Len(t, crd.Spec.Versions, 1)

			apiextensionsv1.SetObjectDefaults_CustomResourceDefinition(&crd)
			internal := new(apiextensions.CustomResourceDefinition)
			require.NoError(t, apiextensionsv1.Convert_v1_CustomResourceDefinition_To_apiextensions_CustomResourceDefinition(&crd, internal, nil))
			require.NoError(t, crdvalidation.ValidateCustomResourceDefinition(t.Context(), internal).ToAggregate())

			schema := new(apiextensions.JSONSchemaProps)
			require.NoError(t, apiextensionsv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(crd.Spec.Versions[0].Schema.OpenAPIV3Schema, schema, nil))
			structural, err := structuralschema.NewStructural(schema)
			require.NoError(t, err)
			validator, _, err := validation.NewSchemaValidator(schema)
			require.NoError(t, err)

			changelog := map[string]any{
				"features": map[string]any{"Storage": []any{"Added volume snapshots"}},
				"fixes":    []any{"Fixed a bug"},
				"security": []any{map[string]any{"description": "Updated dependencies"}},
			}
			obj := map[string]any{
				"status": map[string]any{"packageMetadata": map[string]any{"changelog": changelog}},
			}

			obj["status"].(map[string]any)["packageSchemas"] = map[string]any{
				"settingsConversions": []any{
					map[string]any{"version": int64(2), "expr": []any{"."}},
					map[string]any{"version": int64(3), "up": []any{".b = .a"}, "down": []any{".a = .b"}},
				},
			}

			// A valid status can still lose custom sections when the API server prunes unknown fields.
			got := runtime.DeepCopyJSON(obj)
			pruning.Prune(got, structural, true)
			require.Equal(t, obj, got)
			require.Empty(t, validation.ValidateCustomResource(nil, got, validator))

			item := structural.Properties["status"].Properties["packageSchemas"].Properties["settingsConversions"].Items
			require.NotNil(t, item)
			rules := structuralcel.NewValidator(item, false, celconfig.PerCallLimit)
			require.NotNil(t, rules)
			for _, tc := range []struct {
				fields []string
				valid  bool
			}{
				{[]string{"expr"}, true},
				{[]string{"up", "down"}, true},
				{nil, false},
				{[]string{"up"}, false},
				{[]string{"down"}, false},
				{[]string{"expr", "up"}, false},
				{[]string{"expr", "down"}, false},
				{[]string{"expr", "up", "down"}, false},
			} {
				step := map[string]any{"version": int64(2)}
				for _, name := range tc.fields {
					step[name] = []any{"."}
				}
				errs, _ := rules.Validate(t.Context(), field.NewPath("settingsConversions"), item, step, nil, celconfig.RuntimeCELCostBudget)
				require.Equal(t, tc.valid, len(errs) == 0, "fields %v: %v", tc.fields, errs)
			}
		})
	}
}
