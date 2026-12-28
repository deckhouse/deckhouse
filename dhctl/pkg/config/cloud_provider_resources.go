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
	"slices"
	"strings"

	libdhctlyaml "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/yaml"
	yamlvalidation "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/yaml/validation"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	validatev1 "github.com/deckhouse/deckhouse/go_lib/dhctl-provider-protocol/api/validate/v1"

	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructureprovider/providerdir"
)

const (
	nodeGroupKind     = "NodeGroup"
	nodeGroupAPIGroup = "deckhouse.io"

	instanceClassAPIGroup   = "deckhouse.io"
	instanceClassKindSuffix = "InstanceClass"

	cloudProviderModuleNamePrefix = "cloud-provider-"
)

func CloudProviderModuleName(providerName string) string {
	return cloudProviderModuleNamePrefix + strings.ToLower(providerName)
}

// Answers without knowing which provider the cluster runs on: at bootstrap the MetaConfig may
// not be parsed yet when the question is asked.
func IsCloudProviderModuleName(name string) bool {
	return strings.HasPrefix(name, cloudProviderModuleNamePrefix)
}

// CloudProviderNamespace returns the canonical d8-cloud-provider-<name>
// namespace that hosts the provider module's workloads.
func CloudProviderNamespace(providerName string) string {
	return "d8-" + CloudProviderModuleName(providerName)
}

func IsCloudPermanentNodeGroup(obj map[string]interface{}) bool {
	nodeType, _, _ := unstructured.NestedString(obj, "spec", "nodeType")
	return nodeType == "CloudPermanent"
}

// ParseResourcesYAML extracts CloudPermanent NodeGroups, instance classes and
// credential Secrets from a multi-document YAML string.
func ParseResourcesYAML(resourcesYAML string) (*validatev1.CloudProviderVars, error) {
	return parseResourcesYAML(resourcesYAML, nil)
}

func parseResourcesYAML(resourcesYAML string, provider *v1alpha1.InfraProvider) (*validatev1.CloudProviderVars, error) {
	cv := &validatev1.CloudProviderVars{}
	if strings.TrimSpace(resourcesYAML) == "" {
		return cv, nil
	}

	docs := libdhctlyaml.SplitYAML(resourcesYAML)

	for i, doc := range docs {
		doc = strings.TrimSpace(doc)
		if doc == "" {
			continue
		}

		index, err := yamlvalidation.ParseIndex(strings.NewReader(doc))
		if err != nil {
			return nil, fmt.Errorf("parse resources document %d index: %w", i, err)
		}

		var obj map[string]interface{}
		if err := yaml.Unmarshal([]byte(doc), &obj); err != nil {
			return nil, fmt.Errorf("unmarshal resources document %d: %w", i, err)
		}

		switch {
		case index.Kind == nodeGroupKind && index.Group() == nodeGroupAPIGroup:
			if IsCloudPermanentNodeGroup(obj) {
				name, _, _ := unstructured.NestedString(obj, "metadata", "name")
				if name != "" {
					if cv.NodeGroups == nil {
						cv.NodeGroups = make(map[string]map[string]interface{})
					}
					cv.NodeGroups[name] = obj
				}
			}

		case isProviderInstanceClass(index, provider):
			name, _, _ := unstructured.NestedString(obj, "metadata", "name")
			if name != "" {
				if cv.InstanceClasses == nil {
					cv.InstanceClasses = make(map[string]map[string]interface{})
				}
				cv.InstanceClasses[name] = obj
			}

		case index.Kind == "Secret":
			secretType, _, _ := unstructured.NestedString(obj, "type")
			if secretType == validatev1.CredentialsSecretType {
				name, _, _ := unstructured.NestedString(obj, "metadata", "name")
				if name != "" {
					if cv.Secrets == nil {
						cv.Secrets = make(map[string]map[string]interface{})
					}
					cv.Secrets[name] = obj
				}
			}
		}
	}

	return cv, nil
}

func isProviderInstanceClass(index *yamlvalidation.SchemaIndex, provider *v1alpha1.InfraProvider) bool {
	if provider == nil {
		return strings.HasSuffix(index.Kind, instanceClassKindSuffix) && index.Group() == instanceClassAPIGroup
	}

	class := provider.Spec.Machines.InstanceClass

	return index.Kind == class.Kind && slices.Contains(providerdir.InstanceClassAPIVersions(class.APIVersion), index.Version)
}
