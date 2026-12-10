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
	"fmt"
	"testing"

	hooktypes "github.com/flant/addon-operator/pkg/hook/types"
	"github.com/flant/addon-operator/pkg/module_manager/models/modules"
	"github.com/flant/addon-operator/pkg/values/validation"
	"github.com/flant/shell-operator/pkg/hook/controller"
	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/addonutils"
	"github.com/deckhouse/deckhouse/go_lib/configtools/conversion"
)

func TestLegacyNetworkingUpgrade(t *testing.T) {
	configSchema, valuesSchema, err := addonutils.ReadOpenAPIFiles("openapi")
	require.NoError(t, err)
	converter, err := conversion.NewConverterFromDir("openapi/conversions")
	require.NoError(t, err)
	convert := func(t *testing.T, version int, raw addonutils.Values) addonutils.Values {
		t.Helper()
		_, cfg, err := converter.ConvertToLatest(version, raw.Copy())
		require.NoError(t, err)
		return cfg
	}

	// Recreate the previous release's default on a separate schema. The binary upgrade
	// changes this default even when the stored ModuleConfig version does not change.
	previousSchema, err := validation.LoadSchemaFromBytes(configSchema)
	require.NoError(t, err)
	props := previousSchema.Properties["modules"].Properties
	class := props["ingressClass"]
	class.Default = "nginx"
	props["ingressClass"] = class
	gatewayAPI := props["gatewayAPI"]
	gatewayAPI.Default = nil
	props["gatewayAPI"] = gatewayAPI

	shared := map[string]any{"name": "shared", "namespace": "infra"}
	private := map[string]any{"name": "private", "namespace": "internal"}
	modernOnly := addonutils.Values{"modules": map[string]any{
		"ingress":    map[string]any{"ingressClass": "aux"},
		"gatewayAPI": map[string]any{"gateway": shared, "enabled": false},
	}}
	explicitNginx := modernOnly.Copy()
	explicitNginx.GetKeySection("modules")["ingressClass"] = "nginx"
	legacyNginxOnly := addonutils.Values{"modules": map[string]any{"ingressClass": "nginx"}}
	legacyOnly := addonutils.Values{"modules": map[string]any{"ingressClass": "legacy", "gatewayAPIGateway": private}}
	both := modernOnly.Copy()
	both.GetKeySection("modules")["ingressClass"] = "legacy"
	both.GetKeySection("modules")["gatewayAPIGateway"] = private

	cases := []struct {
		name            string
		settings        addonutils.Values
		checkpointClass string
		liveClass       string
		legacyGateway   map[string]any
	}{
		{"neither", addonutils.Values{}, "nginx", "nginx", nil},
		{"modern only", modernOnly, "nginx", "aux", shared},
		{"explicit nginx", explicitNginx, "nginx", "nginx", shared},
		{"legacy only", legacyOnly, "legacy", "legacy", private},
		{"legacy nginx only", legacyNginxOnly, "nginx", "nginx", nil},
		{"distinct legacy and modern values", both, "legacy", "legacy", private},
	}

	for from := 1; from <= 3; from++ {
		for to := from; to <= 3; to++ {
			for _, tc := range cases {
				t.Run(fmt.Sprintf("v%d_to_v%d/%s", from, to, tc.name), func(t *testing.T) {
					apply := newNetworkingUpgradeRunner(t, configSchema, valuesSchema)
					checkpoint := convert(t, from, tc.settings)
					validation.ApplyDefaults(checkpoint, previousSchema)
					require.Equal(t, tc.checkpointClass, checkpoint.GetKeySection("modules")["ingressClass"])

					// Checkpoint-only input cannot distinguish defaulted from explicit nginx.
					// Reapplying the original spec must recover that distinction without a restart.
					apply(checkpoint, tc.checkpointClass, tc.legacyGateway)
					apply(convert(t, from, tc.settings), tc.liveClass, tc.legacyGateway)
					apply(convert(t, to, tc.settings), tc.liveClass, tc.legacyGateway)
					apply(convert(t, to, modernOnly), "aux", shared)
					apply(convert(t, to, both), "legacy", private)
					apply(convert(t, to, legacyNginxOnly), "nginx", nil)
					apply(convert(t, to, legacyOnly), "legacy", private)
					apply(convert(t, to, addonutils.Values{}), "nginx", nil)
					apply(convert(t, to, legacyOnly), "legacy", private)
					apply(convert(t, to, modernOnly), "aux", shared)
				})
			}
		}
	}

	for _, from := range []int{1, 2} {
		t.Run(fmt.Sprintf("v%d_checkpoint_from_before_legacy_fields_were_retained", from), func(t *testing.T) {
			apply := newNetworkingUpgradeRunner(t, configSchema, valuesSchema)
			checkpoint := convert(t, from, both)
			// The v3 conversion through v1.78.3 copied the fields, then deleted both legacy keys.
			delete(checkpoint.GetKeySection("modules"), "ingressClass")
			delete(checkpoint.GetKeySection("modules"), "gatewayAPIGateway")
			validation.ApplyDefaults(checkpoint, previousSchema)
			apply(checkpoint, "nginx", shared)
			apply(convert(t, from, both), "legacy", private)
		})
	}
}

// One addon-operator store per upgrade: it replays the patches from previous runs when new
// config is saved, before BeforeAll can replace or remove them.
func newNetworkingUpgradeRunner(t *testing.T, configSchema, valuesSchema []byte) func(addonutils.Values, string, map[string]any) {
	t.Helper()
	discovered := map[string]any{"name": "discovered", "namespace": "network"}
	static := addonutils.Values{"discovery": map[string]any{"gatewayAPIDefaultGateway": discovered}}
	global, err := modules.NewGlobalModule(t.TempDir(), static, nil, configSchema, valuesSchema, false)
	require.NoError(t, err)
	_, err = global.RegisterHooks()
	require.NoError(t, err)
	const name = "sync_legacy_networking_values.go"
	hook := global.GetHookByName(name)
	require.NotNil(t, hook)
	require.NotNil(t, hook.GetHookConfig().BeforeAll)
	previousController := hook.GetHookController()
	hook.WithHookController(&controller.HookController{})
	t.Cleanup(func() { hook.WithHookController(previousController) })

	return func(cfg addonutils.Values, wantClass string, wantGateway map[string]any) {
		t.Helper()
		validation.ApplyDefaults(cfg, global.GetSchemaStorage().Schemas[validation.ConfigValuesSchema])
		before := cfg.Copy()
		global.SaveConfigValues(cfg)
		_, _, err := global.RunHookByName(t.Context(), name, hooktypes.BeforeAll, nil, nil)
		require.NoError(t, err)
		require.Equal(t, before, global.GetConfigValues(false), "hook modified config")
		values := global.GetValues(false)
		got := values.GetKeySection("modules")
		require.Equal(t, wantClass, got["ingressClass"])
		if wantGateway == nil {
			require.NotContains(t, got, "gatewayAPIGateway")
		} else {
			require.Equal(t, wantGateway, got["gatewayAPIGateway"])
		}
		configured := before.GetKeySection("modules")
		wantIngress := configured.GetKeySection("ingress").Copy()
		if _, ok := wantIngress["ingressClass"]; !ok {
			wantIngress["ingressClass"] = wantClass
		}
		require.Equal(t, wantIngress, got.GetKeySection("ingress"))
		wantGatewayAPI := configured.GetKeySection("gatewayAPI").Copy()
		if _, ok := wantGatewayAPI["gateway"]; !ok && wantGateway != nil {
			wantGatewayAPI["gateway"] = wantGateway
		}
		require.Equal(t, wantGatewayAPI, got.GetKeySection("gatewayAPI"))
		require.Equal(t, discovered, values.GetKeySection("discovery")["gatewayAPIDefaultGateway"])
	}
}
