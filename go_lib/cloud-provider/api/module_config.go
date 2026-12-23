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

package api

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var (
	// ModuleConfigGVK is the resource holding the module settings without Module v2.
	ModuleConfigGVK = schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha1", Kind: "ModuleConfig"}
	// ModuleGVK is the resource holding the module settings with Module v2.
	ModuleGVK = schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1beta1", Kind: "Module"}
)

// ModuleSettingsObject is provider ModuleConfig settings usable by common validation rules.
//
// A section is present when its value differs from the zero value of the section type.
type ModuleSettingsObject interface {
	// HasProviderSection reports whether the provider settings section is set.
	HasProviderSection() bool
	// HasNodesSection reports whether the nodes settings section is set.
	HasNodesSection() bool
	// HasStorageSection reports whether the storage settings section is set.
	HasStorageSection() bool
	// HasCCMSection reports whether the ccm settings section is set.
	HasCCMSection() bool
}

// ModuleObject is the resource holding the module settings: a ModuleConfig, or a Module with Module v2.
type ModuleObject[S ModuleSettingsObject] interface {
	schema.ObjectKind
	metav1.Object

	// Enabled reports whether the resource explicitly enables the module.
	Enabled() bool
	// GetSettingsVersion returns the version of the settings schema.
	GetSettingsVersion() int
	// GetSettings returns the typed module settings.
	GetSettings() S
}

// ModuleConfig is a typed view of the cloud-provider ModuleConfig resource.
//
// Design note: we use a lightweight typed wrapper here instead of importing
// the canonical ModuleConfig from deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1
// because that type stores settings as *MappedFields (runtime.RawExtension,
// untyped) and lives in the heavyweight deckhouse-controller go.mod. The settings
// type parameter lets every provider plug in its own generated settings type.
type ModuleConfig[S ModuleSettingsObject] struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec ModuleConfigSpec[S] `json:"spec,omitempty"`
}

// ModuleConfigSpec holds the enabled flag, schema version, and typed module settings.
type ModuleConfigSpec[S ModuleSettingsObject] struct {
	Enabled  *bool `json:"enabled,omitempty"`
	Version  int   `json:"version,omitempty"`
	Settings S     `json:"settings,omitempty"`
}

// GroupVersionKind returns ModuleConfigGVK whatever the decoded apiVersion and kind are, so that
// validation messages name the resource even when it was built from a bare settings map.
func (mc *ModuleConfig[S]) GroupVersionKind() schema.GroupVersionKind {
	return ModuleConfigGVK
}

func (mc *ModuleConfig[S]) Enabled() bool {
	return mc.Spec.Enabled != nil && *mc.Spec.Enabled
}

func (mc *ModuleConfig[S]) GetSettingsVersion() int {
	return mc.Spec.Version
}

func (mc *ModuleConfig[S]) GetSettings() S {
	return mc.Spec.Settings
}

// Module is a typed view of the deckhouse.io/v1beta1 Module resource, which holds the module
// settings with Module v2. Only the fields the validation needs are kept, for the same reason as
// for ModuleConfig.
type Module[S ModuleSettingsObject] struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec ModuleSpec[S] `json:"spec,omitempty"`
}

// ModuleSpec holds the enabled flag, settings schema version, and typed module settings.
type ModuleSpec[S ModuleSettingsObject] struct {
	Enabled         *bool `json:"enabled,omitempty"`
	SettingsVersion int   `json:"settingsVersion,omitempty"`
	Settings        S     `json:"settings,omitempty"`
}

// GroupVersionKind returns ModuleGVK whatever the decoded apiVersion and kind are, so that
// validation messages name the resource even when it was built from a bare settings map.
func (mc *Module[S]) GroupVersionKind() schema.GroupVersionKind {
	return ModuleGVK
}

func (mc *Module[S]) Enabled() bool {
	return mc.Spec.Enabled != nil && *mc.Spec.Enabled
}

func (mc *Module[S]) GetSettingsVersion() int {
	return mc.Spec.SettingsVersion
}

func (mc *Module[S]) GetSettings() S {
	return mc.Spec.Settings
}
