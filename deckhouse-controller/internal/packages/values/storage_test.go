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

package values

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/addonutils"
)

// TestSettingsDefaults validates the configuration that would be saved for restart.
func TestSettingsDefaults(t *testing.T) {
	storage, err := NewStorage("test", nil, []byte(`
type: object
properties:
  issuer:
    type: object
    default: {}
    required: [clusterIssuerName]
    properties:
      clusterIssuerName:
        type: string
`), nil)
	require.NoError(t, err)

	valid := addonutils.Values{"issuer": map[string]any{"clusterIssuerName": "example"}}
	require.NoError(t, storage.ApplySettings(valid))
	require.ErrorContains(t, storage.ApplySettings(nil), "clusterIssuerName")
	require.Equal(t, valid, storage.GetSettings())
	_, err = storage.ValidateSettings(nil)
	require.ErrorContains(t, err, "clusterIssuerName")
}

// TestSettingsDefaultTransition checks that CEL sees the previous effective value.
func TestSettingsDefaultTransition(t *testing.T) {
	store, err := NewStorage("test", nil, []byte(`
type: object
required: [mode]
properties:
  mode:
    type: string
    default: safe
x-deckhouse-validations:
  - expression: "self.mode == oldSelf.mode"
    message: "mode is immutable"
`), nil)
	require.NoError(t, err)

	settings, err := store.ValidateSettings(nil)
	require.NoError(t, err)
	require.Equal(t, "safe", settings["mode"])
	require.NoError(t, store.ApplySettings(nil))
	require.NoError(t, store.ApplySettings(store.GetSettings()))
	require.NoError(t, store.ApplySettings(nil))
	require.ErrorContains(t, store.ApplySettings(addonutils.Values{"mode": "other"}), "mode is immutable")
}

// TestNestedGrantDefaults checks that a parent created by a grant gets schema defaults before validation.
func TestNestedGrantDefaults(t *testing.T) {
	store, err := NewStorage("test", nil, []byte(`
type: object
properties:
  storage:
    type: object
    properties:
      class:
        type: string
      issuer:
        type: object
        default: {}
        required: [name]
        properties:
          name:
            type: string
`), nil)
	require.NoError(t, err)

	grant := GrantDefault{Path: []string{"storage", "class"}, Value: "ssd"}
	require.ErrorContains(t, store.ApplySettings(nil, grant), "issuer.name")
}
