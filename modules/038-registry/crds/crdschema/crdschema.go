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

// Package crdschema reads the registry CRD manifests the way the API server would, and runs a spec
// through their CEL rules, for the tests that have to know the API server accepts what they check.
//
// A package of its own rather than helpers in a test file, because the rules are asked from more
// than one place: the CRDs' own tests, and the tests of what this module renders into the resources.
// A spec the rules refuse fails the release on the API server, which no test of the values alone
// notices.
package crdschema

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	apiextensionsinternal "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	structuralcel "k8s.io/apiextensions-apiserver/pkg/apiserver/schema/cel"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/apimachinery/pkg/util/yaml"
	celconfig "k8s.io/apiserver/pkg/apis/cel"
)

// Load reads a CustomResourceDefinition manifest.
//
// Decoded strictly once the extensions only Deckhouse understands are taken out, so a real typo
// such as `descriptionn` still fails instead of being silently dropped.
func Load(file string) (*apiextensionsv1.CustomResourceDefinition, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}

	var tree map[string]any
	if err := yaml.Unmarshal(data, &tree); err != nil {
		return nil, fmt.Errorf("%s is not valid YAML: %w", file, err)
	}

	stripped, err := json.Marshal(stripDeckhouseMarkers(tree))
	if err != nil {
		return nil, fmt.Errorf("encoding %s: %w", file, err)
	}

	crd := &apiextensionsv1.CustomResourceDefinition{}
	if err := yaml.UnmarshalStrict(stripped, crd); err != nil {
		return nil, fmt.Errorf("%s is not a valid CustomResourceDefinition: %w", file, err)
	}

	return crd, nil
}

// stripDeckhouseMarkers removes the schema extensions that are understood by Deckhouse but are not
// fields of the upstream JSONSchemaProps Go type the manifest is decoded into.
func stripDeckhouseMarkers(node any) any {
	switch v := node.(type) {
	case map[string]any:
		for key, value := range v {
			if strings.HasPrefix(key, "x-doc-") || key == "x-kubernetes-sensitive-data" {
				delete(v, key)
				continue
			}
			v[key] = stripDeckhouseMarkers(value)
		}
		return v
	case []any:
		for i := range v {
			v[i] = stripDeckhouseMarkers(v[i])
		}
		return v
	default:
		return node
	}
}

// Structural converts a served version's schema into the structural form the API server builds
// internally. Anything the conversion or the structural validation rejects would be rejected on
// `kubectl apply` of the CRD itself.
func Structural(crd *apiextensionsv1.CustomResourceDefinition, version string) (*structuralschema.Structural, error) {
	var v1Schema *apiextensionsv1.JSONSchemaProps
	for i := range crd.Spec.Versions {
		if crd.Spec.Versions[i].Name != version {
			continue
		}
		if crd.Spec.Versions[i].Schema == nil {
			return nil, fmt.Errorf("version %s has no schema", version)
		}
		v1Schema = crd.Spec.Versions[i].Schema.OpenAPIV3Schema
	}
	if v1Schema == nil {
		return nil, fmt.Errorf("version %s not found", version)
	}

	internal := &apiextensionsinternal.JSONSchemaProps{}
	if err := apiextensionsv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(v1Schema, internal, nil); err != nil {
		return nil, fmt.Errorf("converting the schema of version %s: %w", version, err)
	}

	s, err := structuralschema.NewStructural(internal)
	if err != nil {
		return nil, fmt.Errorf("the schema of version %s is not structural: %w", version, err)
	}
	if errs := structuralschema.ValidateStructural(nil, s); len(errs) > 0 {
		return nil, fmt.Errorf("the schema of version %s failed structural validation: %w", version, errs.ToAggregate())
	}

	return s, nil
}

// ValidateSpec runs the CEL rules of a schema against a spec, exactly as the API server does on
// write. Numbers in `spec` are int64 or float64 as the schema types them: decode it with
// k8s.io/apimachinery/pkg/util/json, as the API server does, rather than with encoding/json, which
// makes every number a float64.
func ValidateSpec(s *structuralschema.Structural, spec map[string]any) (field.ErrorList, error) {
	validator := structuralcel.NewValidator(s, true, celconfig.PerCallLimit)
	if validator == nil {
		return nil, fmt.Errorf("no CEL rules found in the schema")
	}

	errs, _ := validator.Validate(
		context.Background(), field.NewPath(""), s, map[string]any{"spec": spec}, nil, celconfig.RuntimeCELCostBudget,
	)
	return errs, nil
}
