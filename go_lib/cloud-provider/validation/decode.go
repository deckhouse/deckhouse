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

package validation

import (
	"encoding/json"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	cpapi "github.com/deckhouse/deckhouse/go_lib/cloud-provider/api"
)

// DecodeCredentialSecret decodes a credential Secret from a Kubernetes object map.
func DecodeCredentialSecret(rawSecret map[string]any) (cpapi.CredentialSecret, error) {
	secret, err := decodeJSONValue[cpapi.CredentialSecret](rawSecret)
	if err != nil {
		return cpapi.CredentialSecret{}, fmt.Errorf("decode credential secret: %w", err)
	}

	return secret, nil
}

// DecodeCredentialSecrets decodes credential Secrets from CloudProviderVars.
func DecodeCredentialSecrets(rawSecrets map[string]map[string]any) ([]cpapi.CredentialSecret, error) {
	if len(rawSecrets) == 0 {
		return []cpapi.CredentialSecret{}, nil
	}

	credSecrets := make([]cpapi.CredentialSecret, 0, len(rawSecrets))

	for name, rawSecret := range rawSecrets {
		secret, err := DecodeCredentialSecret(rawSecret)
		if err != nil {
			return credSecrets, fmt.Errorf("decode secret %q: %w", name, err)
		}

		credSecrets = append(credSecrets, secret)
	}

	return credSecrets, nil
}

// DecodeNodeGroup decodes NodeGroup resource from CloudProviderVars.
func DecodeNodeGroup(rawNodeGroup map[string]any) (*cpapi.NodeGroup, error) {
	nodeGroup, err := decodeJSONValue[cpapi.NodeGroup](rawNodeGroup)
	if err != nil {
		return nil, fmt.Errorf("decode node group: %w", err)
	}

	return &nodeGroup, nil
}

// DecodeNodeGroups decodes NodeGroup resources from CloudProviderVars.
func DecodeNodeGroups(rawNodeGroups map[string]map[string]any) ([]cpapi.NodeGroup, error) {
	if len(rawNodeGroups) == 0 {
		return []cpapi.NodeGroup{}, nil
	}

	nodeGroups := make([]cpapi.NodeGroup, 0, len(rawNodeGroups))

	for name, rawNodeGroup := range rawNodeGroups {
		nodeGroup, err := DecodeNodeGroup(rawNodeGroup)
		if err != nil {
			return nodeGroups, fmt.Errorf("decode node group %q: %w", name, err)
		}

		nodeGroups = append(nodeGroups, *nodeGroup)
	}

	return nodeGroups, nil
}

// DecodeInstanceClass decodes a provider InstanceClass resource from a Kubernetes object map.
func DecodeInstanceClass[IC cpapi.InstanceClassObject](rawInstanceClass map[string]any) (IC, error) {
	instanceClass, err := decodeJSONValue[IC](rawInstanceClass)
	if err != nil {
		var absent IC

		return absent, fmt.Errorf("decode instance class: %w", err)
	}

	return instanceClass, nil
}

// DecodeInstanceClasses decodes provider InstanceClass resources from CloudProviderVars.
func DecodeInstanceClasses[IC cpapi.InstanceClassObject](rawInstanceClasses map[string]map[string]any) ([]IC, error) {
	if len(rawInstanceClasses) == 0 {
		return []IC{}, nil
	}

	instanceClasses := make([]IC, 0, len(rawInstanceClasses))

	for name, rawInstanceClass := range rawInstanceClasses {
		instanceClass, err := DecodeInstanceClass[IC](rawInstanceClass)
		if err != nil {
			return instanceClasses, fmt.Errorf("decode instance class %q: %w", name, err)
		}

		instanceClasses = append(instanceClasses, instanceClass)
	}

	return instanceClasses, nil
}

// DecodeProviderClusterConfig decodes the legacy providerClusterConfiguration section.
// An empty payload decodes to the absent (nil) provider value without an error.
func DecodeProviderClusterConfig[PCC cpapi.ProviderClusterConfigObject](rawProviderClusterConfig map[string]any) (PCC, error) {
	var absent PCC

	if len(rawProviderClusterConfig) == 0 {
		return absent, nil
	}

	providerClusterConfig, err := decodeJSONValue[PCC](rawProviderClusterConfig)
	if err != nil {
		return absent, fmt.Errorf("decode ProviderClusterConfiguration: %w", err)
	}

	return providerClusterConfig, nil
}

// IsModuleObject reports whether a full CR object is a Module of Module v2 rather than a ModuleConfig:
// it says so in kind or, without kind, keeps the version of its settings in spec.settingsVersion.
func IsModuleObject(rawModule map[string]any) bool {
	if kind, ok := rawModule["kind"].(string); ok && kind != "" {
		return kind == "Module"
	}

	spec, ok := rawModule["spec"].(map[string]any)
	if !ok {
		return false
	}

	_, hasSettingsVersion := spec["settingsVersion"]
	return hasSettingsVersion
}

// DecodeModule decodes the module settings resource from a full CR object or a dhctl settings map.
// With useModuleV2 the resource is a Module (spec.settingsVersion), otherwise a ModuleConfig (spec.version).
func DecodeModule[S cpapi.ModuleSettingsObject](
	moduleName string,
	rawModule map[string]any,
	useModuleV2 bool,
) (cpapi.ModuleObject[S], error) {
	if len(rawModule) == 0 {
		return nil, nil
	}

	if _, hasSpec := rawModule["spec"]; !hasSpec {
		return decodeModuleFromSettings[S](moduleName, rawModule, useModuleV2)
	}

	if useModuleV2 {
		module, err := decodeJSONValue[*cpapi.Module[S]](rawModule)
		if err != nil {
			return nil, fmt.Errorf("decode Module: %w", err)
		}

		if module.Name == "" && moduleName != "" {
			module.Name = moduleName
		}

		return module, nil
	}

	moduleConfig, err := decodeJSONValue[*cpapi.ModuleConfig[S]](rawModule)
	if err != nil {
		return nil, fmt.Errorf("decode ModuleConfig: %w", err)
	}

	if moduleConfig.Name == "" && moduleName != "" {
		moduleConfig.Name = moduleName
	}

	return moduleConfig, nil
}

// decodeModuleFromSettings wraps a bare dhctl settings map into an enabled resource of settings version 2.
func decodeModuleFromSettings[S cpapi.ModuleSettingsObject](
	moduleName string,
	rawModule map[string]any,
	useModuleV2 bool,
) (cpapi.ModuleObject[S], error) {
	settings, err := decodeJSONValue[S](rawModule)
	if err != nil {
		return nil, fmt.Errorf("decode module settings: %w", err)
	}

	enabled := true

	if useModuleV2 {
		return &cpapi.Module[S]{
			ObjectMeta: metav1.ObjectMeta{Name: moduleName},
			Spec: cpapi.ModuleSpec[S]{
				Enabled:         &enabled,
				SettingsVersion: 2,
				Settings:        settings,
			},
		}, nil
	}

	return &cpapi.ModuleConfig[S]{
		ObjectMeta: metav1.ObjectMeta{Name: moduleName},
		Spec: cpapi.ModuleConfigSpec[S]{
			Enabled:  &enabled,
			Version:  2,
			Settings: settings,
		},
	}, nil
}

// decodeJSONValue round-trips an arbitrary value through JSON into type T.
func decodeJSONValue[T any](value any) (T, error) {
	var out T

	raw, err := json.Marshal(value)
	if err != nil {
		return out, fmt.Errorf("marshal value: %w", err)
	}

	if err := json.Unmarshal(raw, &out); err != nil {
		return out, fmt.Errorf("unmarshal value: %w", err)
	}

	return out, nil
}
