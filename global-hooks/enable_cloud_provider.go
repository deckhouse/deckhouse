// Copyright 2021 Flant JSC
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

package hooks

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/sdk"
	"github.com/flant/shell-operator/pkg/kube_events_manager/types"
	v1core "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	sdkobjectpatch "github.com/deckhouse/module-sdk/pkg/object-patch"
)

const (
	minCloudProviderNameLen = 2
	maxCloudProviderNameLen = 63
)

func isASCIILetter(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func isASCIIAlphaNum(b byte) bool {
	return isASCIILetter(b) || (b >= '0' && b <= '9')
}

func providerNameToModule(providerName string) string {
	if len(providerName) < minCloudProviderNameLen || len(providerName) > maxCloudProviderNameLen || !isASCIILetter(providerName[0]) {
		return ""
	}

	var module strings.Builder
	module.Grow(len("cloudProvider") + len(providerName))
	module.WriteString("cloudProvider")

	// Canonical grammar mirrors candi/openapi/cluster_configuration.yaml cloud.provider:
	// ^[A-Za-z][A-Za-z0-9]*(-[A-Za-z0-9]+)*$ with length 2..63.
	for token := range strings.SplitSeq(providerName, "-") {
		if len(token) == 0 {
			return ""
		}

		for i := range len(token) {
			b := token[i]
			if !isASCIIAlphaNum(b) {
				return ""
			}

			if i == 0 && b >= 'a' && b <= 'z' {
				b -= 'a' - 'A'
			} else if i > 0 && b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}

			module.WriteByte(b)
		}
	}

	return module.String()
}

var _ = sdk.RegisterFunc(&go_hook.HookConfig{
	Kubernetes: []go_hook.KubernetesConfig{
		{
			Name:       "cloud_config",
			ApiVersion: "v1",
			Kind:       "Secret",
			NameSelector: &types.NameSelector{
				MatchNames: []string{"d8-cluster-configuration"},
			},
			NamespaceSelector: &types.NamespaceSelector{
				NameSelector: &types.NameSelector{
					MatchNames: []string{"kube-system"},
				},
			},
			FilterFunc: applyClusterConfigForProviderFilter,
		},
	},
}, enableCloudProvider)

func applyClusterConfigForProviderFilter(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	var cm v1core.Secret
	err := sdk.FromUnstructured(obj, &cm)
	if err != nil {
		return "", fmt.Errorf("from unstructured: %w", err)
	}

	clusterConf, ok := cm.Data["cluster-configuration.yaml"]
	if !ok {
		return "", nil
	}

	var parsedClusterConfig map[string]any
	if err := yaml.Unmarshal(clusterConf, &parsedClusterConfig); err != nil {
		return nil, fmt.Errorf("cannot parse cluster configuration: %v", err)
	}

	cloudConfig, ok := parsedClusterConfig["cloud"].(map[string]any)
	if !ok {
		return "", nil
	}

	provider, ok := cloudConfig["provider"].(string)
	if !ok {
		return "", nil
	}

	return provider, nil
}

func enableCloudProvider(_ context.Context, input *go_hook.HookInput) error {
	cloudConfigSnap, err := sdkobjectpatch.UnmarshalToStruct[string](input.Snapshots, "cloud_config")
	if err != nil {
		return fmt.Errorf("failed to unmarshal cloud_config snapshot: %w", err)
	}

	moduleToEnable := ""
	if len(cloudConfigSnap) > 0 {
		moduleToEnable = providerNameToModule(cloudConfigSnap[0])
	} else {
		moduleToEnable = configuredCloudProviderModule(input)
	}

	if moduleToEnable != "" {
		input.Values.Set(moduleToEnable+"Enabled", true)
	}

	for key := range input.Values.Get("@this").Map() {
		module, ok := strings.CutSuffix(key, "Enabled")
		if !ok || module == moduleToEnable || !isCloudProviderModuleName(module) {
			continue
		}

		input.Values.Remove(key)
	}

	return nil
}

func isCloudProviderModuleName(module string) bool {
	providerName, ok := strings.CutPrefix(module, "cloudProvider")
	if !ok || providerName == "" || strings.HasSuffix(module, "Enabled") {
		return false
	}

	firstRune, _ := utf8.DecodeRuneInString(providerName)
	return unicode.IsUpper(firstRune)
}

func configuredCloudProviderModule(input *go_hook.HookInput) string {
	modules := make([]string, 0)

	for module := range input.ConfigValues.Get("@this").Map() {
		if !isCloudProviderModuleName(module) {
			continue
		}

		modules = append(modules, module)
	}

	if len(modules) == 0 {
		return ""
	}

	sort.Strings(modules)

	return modules[0]
}
