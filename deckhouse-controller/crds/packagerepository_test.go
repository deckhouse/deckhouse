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
	"k8s.io/apiextensions-apiserver/pkg/apiserver/validation"
	"sigs.k8s.io/yaml"
)

func TestPackageRepositoryScanInterval(t *testing.T) {
	data, err := os.ReadFile("packagerepository.yaml")
	require.NoError(t, err)
	var crd apiextensionsv1.CustomResourceDefinition
	require.NoError(t, yaml.Unmarshal(data, &crd))
	require.Len(t, crd.Spec.Versions, 1)

	schema := new(apiextensions.JSONSchemaProps)
	require.NoError(t, apiextensionsv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(crd.Spec.Versions[0].Schema.OpenAPIV3Schema, schema, nil))
	validator, _, err := validation.NewSchemaValidator(schema)
	require.NoError(t, err)

	tests := []struct {
		name     string
		interval any
		wantErr  bool
	}{
		{name: "omitted"},
		{name: "empty", interval: "", wantErr: true},
		{name: "minutes", interval: "5m"},
		{name: "hours and minutes", interval: "6h30m"},
		{name: "zero seconds", interval: "0s"},
		{name: "missing unit", interval: "5", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := map[string]any{"registry": map[string]any{"repo": "registry.example.org/packages"}}
			if tt.interval != nil {
				spec["scanInterval"] = tt.interval
			}

			errs := validation.ValidateCustomResource(nil, map[string]any{"spec": spec}, validator)
			if tt.wantErr {
				require.Len(t, errs, 1)
				require.Equal(t, "spec.scanInterval", errs[0].Field)
			} else {
				require.Empty(t, errs)
			}
		})
	}
}
