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

package apps

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/grants"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/values"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/addonutils"
)

const grantSettings = `
type: object
properties:
  storageClass:
    type: string
    x-deckhouse-grantable-resource: storageclasses
`

// stubResolver returns a fixed catalog regardless of namespace/resource.
type stubResolver struct {
	catalog grants.Catalog
}

func (s stubResolver) Resolve(_ context.Context, _, _ string) (grants.Catalog, error) {
	return s.catalog, nil
}

func newTestApp(t *testing.T, resolver grants.Resolver) *Application {
	t.Helper()

	store, err := values.NewStorage("test", nil, []byte(grantSettings), nil)
	require.NoError(t, err)

	return &Application{
		name:          "tenant.app",
		instance:      "app",
		namespace:     "tenant",
		values:        store,
		grantResolver: resolver,
	}
}

func TestValidateGrants(t *testing.T) {
	app := newTestApp(t, stubResolver{catalog: grants.Catalog{
		Found:     true,
		Default:   "ssd",
		Available: []string{"ssd", "hdd"},
	}})

	t.Run("allows available value", func(t *testing.T) {
		result, err := app.ValidateSettings(t.Context(), 0, addonutils.Values{"storageClass": "hdd"})
		require.NoError(t, err)
		require.True(t, result.Valid, result.Message)
	})

	// An error, not a verdict: it depends on the grants, so the final gate retries it.
	t.Run("rejects unavailable value as an error", func(t *testing.T) {
		_, err := app.ValidateSettings(t.Context(), 0, addonutils.Values{"storageClass": "nvme"})
		require.ErrorContains(t, err, "not available")
	})

	t.Run("allows empty value", func(t *testing.T) {
		result, err := app.ValidateSettings(t.Context(), 0, addonutils.Values{})
		require.NoError(t, err)
		require.True(t, result.Valid, result.Message)
	})

	t.Run("skips validation when feature inactive", func(t *testing.T) {
		inactive := newTestApp(t, grants.NoopResolver{})
		result, err := inactive.ValidateSettings(t.Context(), 0, addonutils.Values{"storageClass": "nvme"})
		require.NoError(t, err)
		require.True(t, result.Valid, result.Message)
	})
}

// TestCheckpointKeepsRevokedGrant restores an existing value while rejecting it in new settings.
func TestCheckpointKeepsRevokedGrant(t *testing.T) {
	app := newTestApp(t, stubResolver{catalog: grants.Catalog{Found: true, Default: "ssd", Available: []string{"ssd"}}})
	settings := addonutils.Values{"storageClass": "hdd"}
	require.NoError(t, app.ApplySettings(t.Context(), 0, settings))
	require.Equal(t, "hdd", app.GetSettings()["storageClass"])

	_, err := app.ValidateSettings(t.Context(), 0, settings)
	require.ErrorContains(t, err, "not available")
}

func TestApplyGrantDefaults(t *testing.T) {
	app := newTestApp(t, stubResolver{catalog: grants.Catalog{
		Found:     true,
		Default:   "ssd",
		Available: []string{"ssd", "hdd"},
	}})

	t.Run("injects default into empty field", func(t *testing.T) {
		err := app.ApplySettings(t.Context(), 0, addonutils.Values{})
		require.NoError(t, err)

		settings := app.GetSettings()
		assert.Equal(t, "ssd", settings["storageClass"])
	})

	t.Run("user value overrides default", func(t *testing.T) {
		err := app.ApplySettings(t.Context(), 0, addonutils.Values{"storageClass": "hdd"})
		require.NoError(t, err)

		settings := app.GetSettings()
		assert.Equal(t, "hdd", settings["storageClass"])
	})

	t.Run("no default when feature inactive", func(t *testing.T) {
		inactive := newTestApp(t, grants.NoopResolver{})
		err := inactive.ApplySettings(t.Context(), 0, addonutils.Values{})
		require.NoError(t, err)

		settings := inactive.GetSettings()
		assert.Nil(t, settings["storageClass"])
	})

	t.Run("no default when catalog has empty default", func(t *testing.T) {
		noDefault := newTestApp(t, stubResolver{catalog: grants.Catalog{
			Found:     true,
			Default:   "",
			Available: []string{"ssd", "hdd"},
		}})
		err := noDefault.ApplySettings(t.Context(), 0, addonutils.Values{})
		require.NoError(t, err)

		settings := noDefault.GetSettings()
		assert.Nil(t, settings["storageClass"])
	})
}

// TestInvalidGrantDefault rejects new project defaults without changing active settings.
func TestInvalidGrantDefault(t *testing.T) {
	app := newTestApp(t, stubResolver{catalog: grants.Catalog{Found: true, Default: "ssd"}})
	store, err := values.NewStorage("test", nil, []byte(grantSettings+`    enum: [ssd]
  replicas:
    type: integer
`), nil)
	require.NoError(t, err)
	app.values = store
	require.NoError(t, app.ApplySettings(t.Context(), 0, nil))

	result, err := app.ValidateSettings(t.Context(), 0, addonutils.Values{"replicas": "bad"})
	require.NoError(t, err)
	require.False(t, result.Valid)
	require.Contains(t, result.Message, "replicas")

	app.grantResolver = stubResolver{catalog: grants.Catalog{Found: true, Default: "hdd"}}
	result, err = app.ValidateSettings(t.Context(), 0, nil)
	require.NoError(t, err)
	require.False(t, result.Valid)
	require.Contains(t, result.Message, "storageClass")
	require.ErrorContains(t, app.ApplySettings(t.Context(), 0, nil), "storageClass")
	require.Equal(t, "ssd", app.GetSettings()["storageClass"])
}
