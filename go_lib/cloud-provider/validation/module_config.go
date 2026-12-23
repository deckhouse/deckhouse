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
	"fmt"

	cpapi "github.com/deckhouse/deckhouse/go_lib/cloud-provider/api"
	cpvalapi "github.com/deckhouse/deckhouse/go_lib/cloud-provider/validation/api"
)

// Validation violation codes for ModuleConfig validation.
const (
	CodeModuleConfigRequired    = "module_config_required"
	CodeInvalidModuleConfigName = "invalid_module_config_name"
)

// ValidateModuleConfig checks ModuleConfig (or legacy ProviderClusterConfiguration) presence and
// module-specific invariants (before bootstrap or converge).
func ValidateModuleConfig[
	IC cpapi.InstanceClassObject,
	S cpapi.ModuleSettingsObject,
	PCC cpapi.ProviderClusterConfigObject,
](state *cpvalapi.State[IC, S, PCC]) cpvalapi.Result {
	if state == nil {
		return cpvalapi.ResultForNilState()
	}

	result := cpvalapi.Result{}

	if state.Module == nil {
		if !state.HasProviderClusterConfig() {
			result.AddError("Module/ModuleConfig", CodeModuleConfigRequired, nil, "Module/ModuleConfig is required")
		}

		return result
	}

	module := state.Module
	if module.GetName() != "" && module.GetName() != state.ModuleName {
		result.AddError(
			module.GroupVersionKind().Kind+".metadata.name",
			CodeInvalidModuleConfigName,
			module.GetName(),
			fmt.Sprintf("must be %q", state.ModuleName),
		)
	}

	return result
}
