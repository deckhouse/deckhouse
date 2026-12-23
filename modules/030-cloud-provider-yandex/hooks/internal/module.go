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

package internal

import (
	"os"

	"k8s.io/apimachinery/pkg/runtime/schema"

	deckhousev1alpha1 "github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	deckhousev1beta1 "github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1beta1"
)

// moduleV2Env is set from global.moduleV2Enabled in the deckhouse Deployment, which runs the hooks.
const moduleV2Env = "DECKHOUSE_ENABLE_MODULE_V2"

// ModuleSettingsGVK is the resource holding the module settings, which the hooks subscribe to.
var ModuleSettingsGVK = moduleSettingsGVK(ModuleV2Enabled())

// ModuleV2Enabled reports whether Module v2 is enabled: the module settings then live in the
// Module, and the ModuleConfig only mirrors it and rejects changes from users.
func ModuleV2Enabled() bool {
	return os.Getenv(moduleV2Env) == "true"
}

// moduleSettingsGVK returns the Module with Module v2 and the ModuleConfig otherwise. Only one of
// them is subscribed to: the Module CRD of this version does not exist without Module v2, and with
// it a Module that has no ModuleConfig does not get one.
func moduleSettingsGVK(useModuleV2 bool) schema.GroupVersionKind {
	if useModuleV2 {
		return deckhousev1beta1.SchemeGroupVersion.WithKind(deckhousev1beta1.ModuleKind)
	}

	return deckhousev1alpha1.SchemeGroupVersion.WithKind(deckhousev1alpha1.ModuleConfigKind)
}
