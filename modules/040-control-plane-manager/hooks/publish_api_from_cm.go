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

package hooks

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/sdk"
	"github.com/flant/shell-operator/pkg/kube_events_manager/types"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	sdkobjectpatch "github.com/deckhouse/module-sdk/pkg/object-patch"
)

var _ = sdk.RegisterFunc(&go_hook.HookConfig{
	Queue:        moduleQueue,
	OnBeforeHelm: &go_hook.OrderedConfig{Order: 5},
	Kubernetes: []go_hook.KubernetesConfig{
		{
			Name:       "cm_publishapi_config_migration",
			ApiVersion: "v1",
			Kind:       "ConfigMap",
			NamespaceSelector: &types.NamespaceSelector{
				NameSelector: &types.NameSelector{
					MatchNames: []string{"kube-system"},
				},
			},
			NameSelector: &types.NameSelector{
				MatchNames: []string{"d8-publishapi-config-migration"},
			},
			FilterFunc: filterPublishAPIConfigMap,
		},
	},
}, handlePublishAPIConfig)

type Config struct {
	Enabled                     *bool        `json:"enabled,omitempty"`
	IngressClass                *string      `json:"ingressClass,omitempty"`
	WhitelistSourceRanges       []string     `json:"whitelistSourceRanges,omitempty"`
	HTTPS                       *HTTPSConfig `json:"https,omitempty"`
	AddKubeconfigGeneratorEntry *bool        `json:"addKubeconfigGeneratorEntry,omitempty"`
}

func (c *Config) UnmarshalJSON(data []byte) error {
	type configAlias struct {
		Enabled                     *bool        `json:"enabled,omitempty"`
		LegacyEnable                *bool        `json:"enable,omitempty"`
		IngressClass                *string      `json:"ingressClass,omitempty"`
		WhitelistSourceRanges       []string     `json:"whitelistSourceRanges,omitempty"`
		HTTPS                       *HTTPSConfig `json:"https,omitempty"`
		AddKubeconfigGeneratorEntry *bool        `json:"addKubeconfigGeneratorEntry,omitempty"`
	}

	var decoded configAlias
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}

	c.Enabled = decoded.Enabled
	if c.Enabled == nil {
		c.Enabled = decoded.LegacyEnable
	}
	c.IngressClass = decoded.IngressClass
	c.WhitelistSourceRanges = decoded.WhitelistSourceRanges
	c.HTTPS = decoded.HTTPS
	c.AddKubeconfigGeneratorEntry = decoded.AddKubeconfigGeneratorEntry

	return nil
}

type HTTPSConfig struct {
	Mode   *string      `json:"mode,omitempty"`
	Global *GlobalHTTPS `json:"global,omitempty"`
}

type GlobalHTTPS struct {
	KubeconfigGeneratorMasterCA *string `json:"kubeconfigGeneratorMasterCA,omitempty"`
}

const (
	publishAPIIngressConfigPath = "controlPlaneManager.apiserver.publishAPI.ingress."
)

func filterPublishAPIConfigMap(unstructured *unstructured.Unstructured) (go_hook.FilterResult, error) {
	var cm v1.ConfigMap

	err := sdk.FromUnstructured(unstructured, &cm)
	if err != nil {
		return nil, err
	}

	var dataStruct Config
	if data, ok := cm.Data["config"]; ok {
		err = json.Unmarshal([]byte(data), &dataStruct)
		if err != nil {
			return nil, fmt.Errorf("invalid PublishAPI config format - json expected: %s", err)
		}
	}

	return dataStruct, nil
}

func handlePublishAPIConfig(_ context.Context, input *go_hook.HookInput) error {
	publishAPIConfigSnaps, err := sdkobjectpatch.UnmarshalToStruct[Config](input.Snapshots, "cm_publishapi_config_migration")
	if err != nil {
		return fmt.Errorf("failed to unmarshal cm_publishapi_config_migration snapshot: %w", err)
	}

	if input.ConfigValues.Get("controlPlaneManager.apiserver.publishAPI.ingress").Exists() {
		mcValues := input.ConfigValues.Get("controlPlaneManager.apiserver.publishAPI.ingress").Value()

		// Manually set defaults as in OpenAPI because they are missing when patching via hook from Value() data.
		rootMap, ok := mcValues.(map[string]interface{})
		if !ok {
			return fmt.Errorf("unexpected type for apiserver.publishAPI.ingress: %T", mcValues)
		}
		if _, exists := rootMap["enabled"]; !exists {
			rootMap["enabled"] = false
		}
		if _, exists := rootMap["addKubeconfigGeneratorEntry"]; !exists {
			rootMap["addKubeconfigGeneratorEntry"] = true
		}

		// Create https map if it does not exist
		var httpsMap map[string]interface{}
		if httpsVal, exists := rootMap["https"]; exists && httpsVal != nil {
			httpsMap, ok = httpsVal.(map[string]interface{})
			if !ok {
				return fmt.Errorf("unexpected type for apiserver.publishAPI.ingress.https: %T", httpsVal)
			}
		} else {
			httpsMap = make(map[string]interface{})
			rootMap["https"] = httpsMap
		}

		if _, exists := httpsMap["mode"]; !exists {
			httpsMap["mode"] = "SelfSigned"
		}

		// Settings equal to the schema defaults are not set by the user: the migration ConfigMap wins if it exists.
		if !isDefaultPublishAPIIngress(rootMap) || len(publishAPIConfigSnaps) == 0 {
			input.Logger.Info("Publish API ingress settings are set in moduleconfig control-plane-manager, setting values from said moduleconfig")
			input.Values.Set("controlPlaneManager.apiserver.publishAPI.ingress", mcValues)
			return nil
		}
	}
	if len(publishAPIConfigSnaps) == 0 {
		input.Logger.Info("Configmap 'd8-publishapi-config-migration' is empty or does not exist, skipping")
		return nil
	}

	publishAPIConfig := publishAPIConfigSnaps[0]

	input.Logger.Info("Setting PublishAPI values from 'd8-publishapi-config-migration' configmap.")

	setBoolPtrValue(input, "enabled", publishAPIConfig.Enabled)
	setStringPtrValue(input, "ingressClass", publishAPIConfig.IngressClass)
	setStringSliceValue(input, "whitelistSourceRanges", publishAPIConfig.WhitelistSourceRanges)
	setBoolPtrValue(input, "addKubeconfigGeneratorEntry", publishAPIConfig.AddKubeconfigGeneratorEntry)

	var emptyObj struct{}
	if publishAPIConfig.HTTPS != nil {
		input.Values.Set(publishAPIIngressConfigPath+"https", emptyObj)
		setStringPtrValue(input, "https.mode", publishAPIConfig.HTTPS.Mode)
		if publishAPIConfig.HTTPS.Global != nil {
			input.Values.Set(publishAPIIngressConfigPath+"https.global", emptyObj)
			setStringPtrValue(input, "https.global.kubeconfigGeneratorMasterCA", publishAPIConfig.HTTPS.Global.KubeconfigGeneratorMasterCA)
		}
	}

	return nil
}

// isDefaultPublishAPIIngress reports whether normalized ingress settings hold only the schema defaults.
func isDefaultPublishAPIIngress(ingress map[string]interface{}) bool {
	trimmed := maps.Clone(ingress)
	if https, ok := ingress["https"].(map[string]interface{}); ok {
		https = maps.Clone(https)
		if global, ok := https["global"].(map[string]interface{}); ok && len(global) == 0 {
			delete(https, "global")
		}
		trimmed["https"] = https
	}

	return reflect.DeepEqual(trimmed, map[string]interface{}{
		"enabled":                     false,
		"addKubeconfigGeneratorEntry": true,
		"https":                       map[string]interface{}{"mode": "SelfSigned"},
	})
}

func setBoolPtrValue(input *go_hook.HookInput, key string, value *bool) {
	if value == nil {
		return
	}
	input.Values.Set(publishAPIIngressConfigPath+key, *value)
}

// setStringPtrValue sets the value if the key was present in JSON.
// nil means key was absent, non-nil (including pointer to "") means key was explicitly set.
func setStringPtrValue(input *go_hook.HookInput, key string, value *string) {
	if value == nil {
		return
	}
	input.Values.Set(publishAPIIngressConfigPath+key, *value)
}

func setStringSliceValue(input *go_hook.HookInput, key string, value []string) {
	if value == nil {
		return
	}
	input.Values.Set(publishAPIIngressConfigPath+key, value)
}
