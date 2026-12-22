// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package controller

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/lifecycle"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/lifecycle/model"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/modules"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/addonutils"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1beta1"
	"github.com/deckhouse/deckhouse/go_lib/configtools/conversion"
	"github.com/deckhouse/deckhouse/pkg/log"
)

// TestBootModuleCheckpoint preserves the saved schema across an embedded upgrade and the next boot.
func TestBootModuleCheckpoint(t *testing.T) {
	m := new(v1beta1.Module)
	m.Spec.PackageRepositoryName = "embedded"
	m.Status.CurrentVersion = &v1beta1.ModuleStatusVersion{Version: "v1.0.0"}
	m.Status.LastAppliedConfiguration.Raw = []byte(`{"oldName":"custom"}`)
	m.Status.LastAppliedConfigurationVersion = 2

	converter, err := conversion.NewConverter(map[int][]string{
		2: {"."},
		3: {".newName = .oldName", "del(.oldName)"},
	})
	require.NoError(t, err)
	m.Name = "test"
	deps := lifecycle.Deps{Load: func(_ context.Context, _ model.Kind, img model.Image) (model.Package, error) {
		return modules.NewModuleByConfig(m.Name, &modules.Config{
			Definition:   modules.Definition{Name: m.Name, Version: img.Version},
			ConfigSchema: []byte("type: object\nproperties:\n  newName:\n    type: string\n"),
			Conversions:  converter,
		}, log.NewNop())
	}}

	for _, version := range []int{2, 3} {
		boot := bootModuleOf(m)
		require.Equal(t, version, boot.LastApplied.SchemaVersion)
		settings := &model.Settings{SchemaVersion: boot.LastApplied.SchemaVersion}
		require.NoError(t, json.Unmarshal(boot.LastApplied.Raw, &settings.Values))
		restored, err := lifecycle.Restore(t.Context(), deps, model.BootPackage{
			Name: boot.Name, Kind: model.KindModule, Embedded: boot.Embedded, Version: "v1.1.0", Settings: settings,
		})
		require.NoError(t, err)
		accepted := restored.Settings.Accepted
		require.Equal(t, addonutils.Values{"newName": "custom"}, accepted.Values)
		require.Equal(t, 3, accepted.SchemaVersion)
		m.Status.LastAppliedConfiguration.Raw, err = json.Marshal(accepted.Values)
		require.NoError(t, err)
		m.Status.LastAppliedConfigurationVersion = accepted.SchemaVersion
	}
}

// TestBootModuleDisable restores the release until the engine confirms its removal.
func TestBootModuleDisable(t *testing.T) {
	m := new(v1beta1.Module)
	m.Spec.Enabled = ptr.To(false)
	m.Status.Enabled = ptr.To(false)
	m.Status.CurrentVersion = &v1beta1.ModuleStatusVersion{Version: "v1.0.0"}
	m.Status.Conditions = []metav1.Condition{{Type: "Installed", Status: metav1.ConditionTrue}}

	require.Equal(t, "v1.0.0", bootModuleOf(m).CurrentVersion)
	m.Status.Conditions[0].Status = metav1.ConditionFalse
	boot := bootModuleOf(m)
	require.Empty(t, boot.CurrentVersion)
	require.Equal(t, ptr.To(false), boot.Enabled)

	m.Status.Enabled = ptr.To(true)
	require.Equal(t, "v1.0.0", bootModuleOf(m).CurrentVersion)
	m.Status.Enabled = nil
	require.Empty(t, bootModuleOf(m).CurrentVersion)
	m.Spec.Enabled = nil
	require.Equal(t, "v1.0.0", bootModuleOf(m).CurrentVersion)
}
