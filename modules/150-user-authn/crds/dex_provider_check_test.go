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
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	apiextensions "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/defaulting"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/validation"
	"sigs.k8s.io/yaml"
)

func dexProviderCheckSchema(t *testing.T) *apiextensions.JSONSchemaProps {
	t.Helper()
	data, err := os.ReadFile("dex-provider-check.yaml")
	require.NoError(t, err)
	var crd apiextensionsv1.CustomResourceDefinition
	require.NoError(t, yaml.Unmarshal(data, &crd))
	require.Len(t, crd.Spec.Versions, 1)

	schema := new(apiextensions.JSONSchemaProps)
	require.NoError(t, apiextensionsv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(crd.Spec.Versions[0].Schema.OpenAPIV3Schema, schema, nil))
	return schema
}

// A check created by an old web UI, without providerKind, checks a DexProvider.
func TestDexProviderCheckProviderKind(t *testing.T) {
	t.Parallel()

	schema := dexProviderCheckSchema(t)
	structural, err := structuralschema.NewStructural(schema)
	require.NoError(t, err)
	validator, _, err := validation.NewSchemaValidator(schema)
	require.NoError(t, err)

	tests := []struct {
		name     string
		kind     any
		expected string
		valid    bool
	}{
		{name: "defaults to DexProvider", expected: "DexProvider", valid: true},
		{name: "DexProvider", kind: "DexProvider", expected: "DexProvider", valid: true},
		{name: "TokenExchangeProvider", kind: "TokenExchangeProvider", expected: "TokenExchangeProvider", valid: true},
		{name: "another kind is refused", kind: "OIDC", expected: "OIDC"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			spec := map[string]any{"providerName": "ci", "initiatorType": "System"}
			if tt.kind != nil {
				spec["providerKind"] = tt.kind
			}
			object := map[string]any{
				"apiVersion": "deckhouse.io/v1",
				"kind":       "DexProviderCheck",
				"metadata":   map[string]any{"name": "tokenexchangeprovider.ci"},
				"spec":       spec,
			}
			defaulting.Default(object, structural)
			require.Equal(t, tt.expected, spec["providerKind"])

			errs := validation.ValidateCustomResource(nil, object, validator)
			if tt.valid {
				require.Empty(t, errs)
			} else {
				require.NotEmpty(t, errs)
			}
		})
	}
}
