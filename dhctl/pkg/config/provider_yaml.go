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

package config

import (
	"fmt"
	"strings"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/normalize"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func ProviderFieldValue(m *MetaConfig, field v1alpha1.FieldSpec) (any, bool, error) {
	if m == nil {
		return nil, false, nil
	}

	root, err := providerConfigurationObject(m)
	if err != nil {
		return nil, false, err
	}

	if field.Section == v1alpha1.SectionLayout {
		section := ProviderLayoutSection(m)
		if section == "" {
			return nil, false, nil
		}

		layout, found, err := nestedObject(root, section)
		if err != nil {
			return nil, false, fmt.Errorf("read provider layout %s: %w", section, err)
		}

		if !found {
			return nil, false, nil
		}

		root = layout
	}

	if field.Field == "" {
		return nil, false, nil
	}

	value, found, err := unstructured.NestedFieldNoCopy(root, strings.Split(field.Field, ".")...)
	if err != nil {
		return nil, false, fmt.Errorf("read provider field %s: %w", field.Field, err)
	}

	return value, found, nil
}

func ProviderLayoutSection(m *MetaConfig) string {
	if m == nil {
		return ""
	}

	layout := m.OriginalLayout
	if layout == "" {
		layout = m.Layout
	}

	return normalize.LayoutSectionKey(layout)
}

func providerConfigurationObject(m *MetaConfig) (map[string]any, error) {
	if len(m.ProviderClusterConfig) > 0 {
		return unmarshalProviderClusterConfig(m.ProviderClusterConfig)
	}

	if m.CloudProviderVars == nil {
		return map[string]any{}, nil
	}

	parameters, found, err := nestedObject(m.CloudProviderVars.Settings, "spec", "settings", "nodes", "parameters")
	if err != nil {
		return nil, fmt.Errorf("read provider module node parameters: %w", err)
	}

	if !found {
		return map[string]any{}, nil
	}

	return parameters, nil
}

func nestedObject(root map[string]any, fields ...string) (map[string]any, bool, error) {
	raw, found, err := unstructured.NestedFieldNoCopy(root, fields...)
	if err != nil || !found {
		return nil, found, err
	}

	object, ok := raw.(map[string]any)
	if !ok {
		return nil, false, fmt.Errorf("%s is not an object", strings.Join(fields, "."))
	}

	return object, true, nil
}

func ProviderMatch(m *MetaConfig, match *v1alpha1.MatchRule) (bool, error) {
	if match == nil {
		return true, nil
	}

	value, found, err := ProviderFieldValue(m, v1alpha1.FieldSpec{Field: match.Field, Section: match.Section})
	if err != nil || !found {
		return false, err
	}

	switch {
	case match.EqualsString != nil:
		actual, ok := value.(string)
		return ok && actual == *match.EqualsString, nil
	case match.EqualsBool != nil:
		actual, ok := value.(bool)
		return ok && actual == *match.EqualsBool, nil
	case match.EqualsInt != nil:
		actual, ok := integerValue(value)
		return ok && actual == *match.EqualsInt, nil
	default:
		return false, fmt.Errorf("provider match for %s has no comparison value", match.Field)
	}
}

func integerValue(value any) (int64, bool) {
	switch number := value.(type) {
	case int:
		return int64(number), true
	case int32:
		return int64(number), true
	case int64:
		return number, true
	case float64:
		converted := int64(number)
		return converted, number == float64(converted)
	default:
		return 0, false
	}
}

func TerraformVersionForMetaConfig(m *MetaConfig) (string, bool, error) {
	if m == nil || m.InfraProvider == nil || m.InfraProvider.Spec.Cluster == nil || m.InfraProvider.Spec.Cluster.Terraform == nil {
		return "", false, nil
	}

	for _, version := range m.InfraProvider.Spec.Cluster.Terraform.Versions {
		matches, err := ProviderMatch(m, version.Match)
		if err != nil {
			return "", false, err
		}

		if matches {
			return version.Version, true, nil
		}
	}

	return "", false, fmt.Errorf("no terraform version in provider.yaml matches the provider configuration")
}
