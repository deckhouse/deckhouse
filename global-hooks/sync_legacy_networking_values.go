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

package hooks

import (
	"context"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/sdk"
)

const (
	ingressClassPath       = "global.modules.ingress.ingressClass"
	legacyIngressClassPath = "global.modules.ingressClass"
	gatewayPath            = "global.modules.gatewayAPI.gateway"
	legacyGatewayPath      = "global.modules.gatewayAPIGateway"

	// Default at render time so ConfigValues distinguishes an omitted class from an explicit nginx.
	defaultIngressClass = "nginx"
)

var _ = sdk.RegisterFunc(&go_hook.HookConfig{
	// Read accepted config after it is applied, not from an independent Kubernetes watch.
	OnBeforeAll: &go_hook.OrderedConfig{Order: 10},
}, syncLegacyNetworkingValues)

// When migrating to Module v2, test both legacy and modern helpers end to end, on the
// first render after restart and after live settings changes. An old checkpoint can make
// a defaulted nginx look explicit; removing the configured Gateway must restore discovery.
func syncLegacyNetworkingValues(_ context.Context, input *go_hook.HookInput) error {
	syncNetworkingPair(input, ingressClassPath, legacyIngressClassPath, defaultIngressClass)
	syncNetworkingPair(input, gatewayPath, legacyGatewayPath, nil)
	return nil
}

func syncNetworkingPair(input *go_hook.HookInput, newPath, legacyPath string, fallback any) {
	// Use ConfigValues so a previous patch cannot mask a change or removal in the config.
	modern, hasModern := input.ConfigValues.GetOk(newPath)
	legacy, hasLegacy := input.ConfigValues.GetOk(legacyPath)

	shared := fallback
	switch {
	case hasModern && hasLegacy:
		input.Values.Set(newPath, modern.Value())
		input.Values.Set(legacyPath, legacy.Value())
		return
	case hasModern:
		shared = modern.Value()
	case hasLegacy:
		shared = legacy.Value()
	}

	if shared == nil {
		input.Values.Remove(newPath)
		input.Values.Remove(legacyPath)
		return
	}
	input.Values.Set(newPath, shared)
	input.Values.Set(legacyPath, shared)
}
