/*
Copyright 2025 Flant JSC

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

package helpers

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/app"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha2"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1beta1"
	releaseUpdater "github.com/deckhouse/deckhouse/deckhouse-controller/pkg/releaseupdater"
	"github.com/deckhouse/deckhouse/go_lib/project"
	"github.com/deckhouse/deckhouse/pkg/log"
	metricsstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
)

// The documented OpenAPI default for settings.update.mode is AutoPatch
// (modules/002-deckhouse/openapi/config-values.yaml). An unset update.mode must
// resolve to AutoPatch, not Auto — otherwise minor releases auto-apply without
// approval on clusters that never set the mode explicitly.
func TestDefaultDeckhouseSettingsUpdateMode(t *testing.T) {
	require.Equal(t, v1alpha2.UpdateModeAutoPatch.String(), DefaultDeckhouseSettings().Update.Mode)
}

// syncDeckhouseSettings seeds DefaultDeckhouseSettings() and then unmarshals the
// deckhouse ModuleConfig over it. A config that does not set update.mode must
// keep the AutoPatch default rather than silently falling back to Auto.
func TestUnsetUpdateModeStaysAutoPatchAfterConfigOverlay(t *testing.T) {
	settings := DefaultDeckhouseSettings()

	require.NoError(t, json.Unmarshal([]byte(`{"releaseChannel":"Stable"}`), settings))

	require.Equal(t, v1alpha2.UpdateModeAutoPatch.String(), settings.Update.Mode)
}

// An explicitly configured update.mode must still win over the default.
func TestExplicitUpdateModeOverridesDefault(t *testing.T) {
	settings := DefaultDeckhouseSettings()

	require.NoError(t, json.Unmarshal([]byte(`{"update":{"mode":"Auto"}}`), settings))

	require.Equal(t, v1alpha2.UpdateModeAuto.String(), settings.Update.Mode)
}

// Subscribers follow the update settings only: the first Set and every change of them are
// signalled, a change of anything else is not.
func TestDeckhouseSettingsSubscribeUpdate(t *testing.T) {
	metricStorage := metricsstorage.NewMetricStorage(metricsstorage.WithNewRegistry(), metricsstorage.WithLogger(log.NewNop()))
	container := NewDeckhouseSettingsContainer(nil, metricStorage)
	changes := container.SubscribeUpdate()

	container.Set(DefaultDeckhouseSettings())
	require.Len(t, changes, 1, "the first settings must be signalled")
	<-changes

	settings := DefaultDeckhouseSettings()
	settings.ReleaseChannel = "Stable"
	container.Set(settings)
	require.Len(t, changes, 1, "a change of the release channel must be signalled: modules without their own follow it")
	<-changes
	require.Equal(t, "Stable", container.GetReleaseChannel())

	settings = DefaultDeckhouseSettings()
	settings.Update.Mode = v1alpha2.UpdateModeManual.String()
	container.Set(settings)
	container.Set(settings)
	require.Len(t, changes, 1, "a change of the update settings must be signalled, and only once")

	got := container.GetUpdateSettings()
	require.Equal(t, v1alpha2.UpdateModeManual, got.Mode)
	require.Equal(t, releaseUpdater.BlockOnAlerts{Severity: DefaultBlockOnAlertsSeverity}, got.BlockOnAlerts)
}

// The release channel is read from the deckhouse Module, then its ModuleConfig, then the build default.
func TestGetDeckhouseReleaseChannel(t *testing.T) {
	sc, err := project.Scheme()
	require.NoError(t, err)

	settings := func(raw string) *v1alpha1.MappedFields { return &v1alpha1.MappedFields{Raw: []byte(raw)} }
	module := func(raw string) client.Object {
		return &v1beta1.Module{ObjectMeta: metav1.ObjectMeta{Name: "deckhouse"}, Spec: v1beta1.ModuleSpec{Settings: settings(raw)}}
	}
	config := func(raw string) client.Object {
		return &v1alpha1.ModuleConfig{ObjectMeta: metav1.ObjectMeta{Name: "deckhouse"}, Spec: v1alpha1.ModuleConfigSpec{Settings: settings(raw)}}
	}

	tests := map[string]struct {
		objects []client.Object
		want    string
	}{
		"module wins over its config": {[]client.Object{module(`{"releaseChannel":"EarlyAccess"}`), config(`{"releaseChannel":"Alpha"}`)}, "EarlyAccess"},
		"module without a config":     {[]client.Object{module(`{"releaseChannel":"RockSolid"}`)}, "RockSolid"},
		"module without a channel":    {[]client.Object{module(`{}`), config(`{"releaseChannel":"Alpha"}`)}, "Alpha"},
		"unparsable module settings":  {[]client.Object{module(`[]`), config(`{"releaseChannel":"Alpha"}`)}, "Alpha"},
		"config without a module":     {[]client.Object{config(`{"releaseChannel":"Beta"}`)}, "Beta"},
		"neither module nor config":   {nil, app.DefaultReleaseChannel},
		"neither sets a channel":      {[]client.Object{module(`{}`), config(`{}`)}, app.DefaultReleaseChannel},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			cl := fake.NewClientBuilder().WithScheme(sc).WithObjects(tt.objects...).Build()

			channel, err := GetDeckhouseReleaseChannel(context.Background(), cl, log.NewNop())
			require.NoError(t, err)
			require.Equal(t, tt.want, channel)
		})
	}
}
