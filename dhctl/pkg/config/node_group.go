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

	libdhctlyaml "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/yaml"
	yamlvalidation "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/yaml/validation"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"
)

// IsNodeGroup reports whether the object is a NodeGroup in the deckhouse.io API group.
func IsNodeGroup(obj map[string]any) bool {
	kind, _, _ := unstructured.NestedString(obj, "kind")
	apiVersion, _, _ := unstructured.NestedString(obj, "apiVersion")
	index := yamlvalidation.SchemaIndex{Kind: kind, Version: apiVersion}
	return index.Kind == nodeGroupKind && index.Group() == nodeGroupAPIGroup
}

// MasterNodeGroup returns the installation's master group. Static groups are only in ResourcesYAML.
func (m *MetaConfig) MasterNodeGroup() (map[string]any, error) {
	if m == nil {
		return nil, nil
	}
	if m.CloudProviderVars != nil {
		return m.CloudProviderVars.NodeGroups[masterNodeGroupName], nil
	}
	for i, document := range libdhctlyaml.SplitYAML(m.ResourcesYAML) {
		var obj map[string]any
		if err := yaml.Unmarshal([]byte(document), &obj); err != nil || !IsNodeGroup(obj) {
			continue
		}
		if name, _, _ := unstructured.NestedString(obj, "metadata", "name"); name != masterNodeGroupName {
			continue
		}
		// A duplicate key in the selected document could give bootstrap two different master specs.
		if err := yaml.UnmarshalStrict([]byte(document), &obj); err != nil {
			return nil, fmt.Errorf("read the master NodeGroup in resource document %d: %w", i+1, err)
		}
		return obj, nil
	}
	return nil, nil
}
