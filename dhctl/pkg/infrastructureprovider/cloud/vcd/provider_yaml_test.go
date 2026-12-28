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

package vcd

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"

	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructureprovider/cloud/settings"
)

func vcdProviderDescriptor() *v1alpha1.InfraProvider {
	return &v1alpha1.InfraProvider{
		Spec: v1alpha1.InfraProviderSpec{Cluster: &v1alpha1.ClusterSpec{Terraform: &v1alpha1.TerraformSpec{
			Namespace: "vmware",
			Type:      "vcd",
			Versions: []v1alpha1.TerraformVersion{
				{Version: "3.10.0", Match: &v1alpha1.MatchRule{Field: "legacyMode", EqualsBool: new(true)}},
				{Version: "3.14.1"},
			},
		}}},
	}
}

func vcdProviderSettings() *settings.Simple {
	return &settings.Simple{
		NamespaceVal: new("vmware"),
		TypeVal:      new("vcd"),
		VersionsVal:  new([]string{"3.10.0", "3.14.1"}),
	}
}

func TestVCDDispatch_BootstrapExplicitVsOmittedAndLiveOnline(t *testing.T) {
	for _, tc := range []struct {
		name        string
		legacyMode  bool
		wantVersion string
	}{
		{name: "explicit legacy", legacyMode: true, wantVersion: "3.10.0"},
		{name: "explicit current", legacyMode: false, wantVersion: "3.14.1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(tc.legacyMode)
			require.NoError(t, err)

			meta := &config.MetaConfig{
				Operation:             "bootstrap",
				ProviderName:          ProviderName,
				ClusterType:           config.CloudClusterType,
				InfraProvider:         vcdProviderDescriptor(),
				ProviderClusterConfig: map[string]json.RawMessage{"legacyMode": raw},
			}

			_, selected, err := VersionContentProvider(t.Context(), vcdProviderSettings(), meta)
			require.NoError(t, err, "an explicit legacyMode must select from provider.yaml without constructing an API client")
			require.Equal(t, tc.wantVersion, selected)
		})
	}

	t.Run("omitted legacyMode keeps the bootstrap API probe", func(t *testing.T) {
		meta := &config.MetaConfig{
			Operation:             "bootstrap",
			InfraProvider:         vcdProviderDescriptor(),
			ProviderClusterConfig: map[string]json.RawMessage{},
		}
		calls := 0

		require.NoError(t, ensureLegacyMode(t.Context(), meta, func(map[string]json.RawMessage) (cloudClient, error) {
			calls++
			return testGetCurrentClient(), nil
		}))
		require.Equal(t, 1, calls)
		_, selected, err := VersionContentProvider(t.Context(), vcdProviderSettings(), meta)
		require.NoError(t, err)
		require.Equal(t, "3.14.1", selected)
	})

	t.Run("live online selector ignores a stale legacyMode", func(t *testing.T) {
		legacyMode, err := json.Marshal(true)
		require.NoError(t, err)

		meta := &config.MetaConfig{
			Operation:             "converge",
			InfraProvider:         vcdProviderDescriptor(),
			ProviderClusterConfig: map[string]json.RawMessage{"legacyMode": legacyMode},
		}
		require.JSONEq(t, "true", string(meta.ProviderClusterConfig["legacyMode"]))

		_, selected, err := versionContentProviderWithClient(t.Context(), testGetCurrentClient(), vcdProviderSettings())
		require.NoError(t, err)
		require.Equal(t, "3.14.1", selected)
	})
}
