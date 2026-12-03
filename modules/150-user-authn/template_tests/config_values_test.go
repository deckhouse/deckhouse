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

package template_tests

import (
	"os"
	"testing"

	"github.com/flant/addon-operator/pkg/utils"
	"github.com/flant/addon-operator/pkg/values/validation"
	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/go_lib/configtools/conversion"
)

// Deckhouse loads the module settings at startup the way this test does: the conversions from the version of the
// ModuleConfig first, then the schema defaults, then x-deckhouse-validations, and a refusal stops Deckhouse as a whole.
// testing/openapi_cases validates the settings without the defaults, so a default that breaks a rule passes there.
// Each case is a set of settings a cluster may carry from an earlier release or may set now. All of them must load,
// except the ones marked wantErr, which keep a rule honest.
func TestConfigValuesLoadWithDefaults(t *testing.T) {
	t.Parallel()

	schema, err := os.ReadFile("../openapi/config-values.yaml")
	require.NoError(t, err)
	schemas, err := validation.PrepareSchemas(schema, nil)
	require.NoError(t, err)
	storage, err := validation.NewSchemaStorage(schema, nil)
	require.NoError(t, err)
	converter, err := conversion.NewConverterFromDir("../openapi/conversions")
	require.NoError(t, err)

	tests := []struct {
		name string
		// version is the spec.version of the ModuleConfig; zero means the latest one, with no conversion.
		version  int
		settings map[string]interface{}
		wantErr  bool
	}{
		{name: "no settings", settings: map[string]interface{}{}},
		// Valid in 1.77, before refreshTokenValidIfNotUsedFor (default 2190h) appeared.
		{name: "refresh token lifetime shorter than 2190h set alone", settings: map[string]interface{}{
			"refreshTokenAbsoluteLifetime": "720h",
		}},
		{name: "refresh token lifetime just under 2190h set alone", settings: map[string]interface{}{
			"refreshTokenAbsoluteLifetime": "2189h",
		}},
		{name: "refresh token lifetime longer than 2190h set alone", settings: map[string]interface{}{
			"refreshTokenAbsoluteLifetime": "8760h",
		}},
		{name: "short id token and refresh token lifetimes", settings: map[string]interface{}{
			"idTokenTTL":                   "1h",
			"refreshTokenAbsoluteLifetime": "24h",
		}},
		// Valid in 1.77 (settings version 2), where idTokenTTL had no lower bound and only had to be not longer
		// than refreshTokenAbsoluteLifetime. The rule "greater than zero" came with 1.78.
		{name: "zero id token TTL of settings version 2", version: 2, settings: map[string]interface{}{
			"idTokenTTL": "0s",
		}},
		{name: "zero id token TTL in hours and minutes of settings version 2", version: 2, settings: map[string]interface{}{
			"idTokenTTL": "0h0m",
		}},
		{name: "zero id token TTL with a refresh token lifetime of an hour", version: 2, settings: map[string]interface{}{
			"idTokenTTL":                   "0s",
			"refreshTokenAbsoluteLifetime": "1h",
		}},
		{name: "zero id token TTL with a refresh token lifetime just under 5h59m", version: 2, settings: map[string]interface{}{
			"idTokenTTL":                   "0s",
			"refreshTokenAbsoluteLifetime": "5h58m59s",
		}},
		{name: "zero id token TTL with a zero refresh token lifetime", version: 2, settings: map[string]interface{}{
			"idTokenTTL":                   "0s",
			"refreshTokenAbsoluteLifetime": "0s",
		}},
		{name: "zero id token TTL of the latest settings version", settings: map[string]interface{}{
			"idTokenTTL": "0s",
		}, wantErr: true},
		// Sessions came with 1.78; their unused time defaulted to 24h and broke a shorter lifetime set alone.
		{name: "session lifetime shorter than a day set alone", settings: map[string]interface{}{
			"sessions": map[string]interface{}{"enabled": true, "absoluteLifetime": "8h"},
		}},
		{name: "session lifetime of an hour set alone", settings: map[string]interface{}{
			"sessions": map[string]interface{}{"enabled": true, "absoluteLifetime": "1h"},
		}},
		{name: "session lifetime shorter than a day with sessions off", settings: map[string]interface{}{
			"sessions": map[string]interface{}{"absoluteLifetime": "12h"},
		}},
		{name: "session unused time longer than the lifetime", settings: map[string]interface{}{
			"sessions": map[string]interface{}{"enabled": true, "absoluteLifetime": "8h", "validIfNotUsedFor": "24h"},
		}, wantErr: true},
		{name: "session unused time longer than the default lifetime", settings: map[string]interface{}{
			"sessions": map[string]interface{}{"enabled": true, "validIfNotUsedFor": "169h"},
		}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			settings := make(map[string]interface{}, len(tt.settings))
			for k, v := range tt.settings {
				settings[k] = v
			}
			if tt.version != 0 {
				_, converted, convErr := converter.ConvertToLatest(tt.version, settings)
				require.NoError(t, convErr)
				settings = converted
			}
			validation.ApplyDefaults(settings, schemas[validation.ConfigValuesSchema])
			loadErr := storage.ValidateConfigValues("userAuthn", utils.Values{"userAuthn": settings})
			if tt.wantErr {
				require.Error(t, loadErr)
				return
			}
			require.NoError(t, loadErr)
		})
	}
}
