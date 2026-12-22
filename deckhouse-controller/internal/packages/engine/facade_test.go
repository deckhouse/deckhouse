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

package engine

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/app"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/metrics"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/core"
	et "github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/enginetest"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/lifecycle/hooklane"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/nelm"
	metricsstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
)

// TestBootModuleSchema passes the persisted schema to the embedded revision shipped by the image.
func TestBootModuleSchema(t *testing.T) {
	previous := app.Version
	app.Version = "v1.1.0"
	t.Cleanup(func() { app.Version = previous })

	k := et.New(t, et.WithGlobal())
	k.Loader.Set("test", "", et.Spec{LatestSettingsVersion: 3})
	require.NoError(t, k.Engine.StartGlobal(&core.BootGlobal{Module: k.Global, Settings: k.GlobalSettings}))
	e := &Engine{cfg: Config{EnableModuleV2: true}, core: k.Engine}
	ctx, cancel := context.WithTimeout(t.Context(), et.Timeout)
	defer cancel()
	enabled := true
	require.NoError(t, e.BootPackages(ctx, nil, []BootModule{{
		Name: "test", Embedded: true, CurrentVersion: "v1.0.0", Enabled: &enabled,
		LastApplied: Checkpoint{Raw: []byte(`{"oldName":"custom"}`), SchemaVersion: 2},
	}}))
	pkg := k.Loader.Latest("test")
	require.NotNil(t, pkg)
	require.Equal(t, 2, pkg.AppliedSettingsVersion())
	require.Equal(t, "custom", pkg.GetSettings()["oldName"])
}

// TestCheckpointDecoding distinguishes missing, empty and unusable persisted settings.
func TestCheckpointDecoding(t *testing.T) {
	missing, err := (Checkpoint{}).decode()
	require.NoError(t, err)
	require.Nil(t, missing)
	empty, err := (Checkpoint{Raw: []byte("null"), SchemaVersion: 2}).decode()
	require.NoError(t, err)
	require.NotNil(t, empty.Values)
	require.Empty(t, empty.Values)
	require.Equal(t, 2, empty.SchemaVersion)

	invalid := Checkpoint{Raw: []byte("[]")}
	err = new(Engine).StartGlobal(invalid)
	require.ErrorContains(t, err, "decode global checkpoint")
	require.NotErrorIs(t, err, ErrPackagePreparation)
	_, err = packageCheckpoint("app", "v1", false, invalid)
	require.ErrorIs(t, err, ErrPackagePreparation)
	_, err = packageCheckpoint("app", "v1", true, invalid)
	require.NoError(t, err)
	_, err = packageCheckpoint("app", "", false, invalid)
	require.NoError(t, err)
}

func TestValidatePackageSettingsBeforeRestore(t *testing.T) {
	e := &Engine{core: new(core.Engine)}

	_, err := e.ValidatePackageSettings(t.Context(), "test", 1, nil)
	require.ErrorIs(t, err, ErrPackageRestoring)
}

func TestMaintenanceMetricPreservesOtherNamespaces(t *testing.T) {
	storage := metricsstorage.NewMetricStorage(metricsstorage.WithNewRegistry())
	require.NoError(t, metrics.RegisterDeckhouseControllerMetrics(storage))
	engine := &Engine{metrics: storage}

	assertNamespaces := func(namespaces ...string) {
		t.Helper()
		families, err := storage.Gather()
		require.NoError(t, err)
		var actual []map[string]string
		for _, family := range families {
			if family.GetName() != metrics.ApplicationMaintenance {
				continue
			}
			require.Equal(t, "Gauge indicating an application in maintenance mode (1.0 = in maintenance)", family.GetHelp())
			for _, metric := range family.GetMetric() {
				require.InDelta(t, 1, metric.GetGauge().GetValue(), 0)
				labels := make(map[string]string)
				for _, label := range metric.GetLabel() {
					labels[label.GetName()] = label.GetValue()
				}
				actual = append(actual, labels)
			}
		}

		var expected []map[string]string
		for _, namespace := range namespaces {
			expected = append(expected, map[string]string{
				"application_namespace": namespace,
				"name":                  "shop",
				"state":                 "NoResourceReconciliation",
			})
		}
		require.ElementsMatch(t, expected, actual)
	}

	engine.setMaintenanceMetric("shop-a.shop", nelm.NoResourceReconciliation)
	engine.setMaintenanceMetric("shop-b.shop", nelm.NoResourceReconciliation)
	assertNamespaces("shop-a", "shop-b")

	engine.setMaintenanceMetric("shop-a.shop", nelm.NoResourceReconciliation)
	assertNamespaces("shop-a", "shop-b")

	engine.setMaintenanceMetric("shop-a.shop", nelm.Managed)
	assertNamespaces("shop-b")

	engine.setMaintenanceMetric("shop-b.shop", nelm.Managed)
	assertNamespaces()
}

// gaugesRecorder records the gauges set and the groups expired, in order.
type gaugesRecorder struct {
	calls []string
}

func (g *gaugesRecorder) GaugeSet(group, metric string, _ float64, labels map[string]string) {
	if metric == metrics.HooklaneLength {
		g.calls = append(g.calls, "set:"+group+"/"+labels[metrics.LabelLane])
	}
}

func (g *gaugesRecorder) ExpireGroupMetrics(group string) {
	g.calls = append(g.calls, "expire:"+group)
}

func (g *gaugesRecorder) ExpireGroupMetricByName(group, name string) {
	if name == metrics.HooklaneLength {
		g.calls = append(g.calls, "expire:"+group)
	}
}

func TestLaneGaugesOfAGoneLaneAreDropped(t *testing.T) {
	g := new(gaugesRecorder)
	v1 := []hooklane.Sample{{Package: "m", Lane: "main"}, {Package: "m", Lane: "foo"}, {Package: "n", Lane: "main"}}

	published := publishLaneSamples(g, v1, nil)
	require.NotContains(t, g.calls, "expire:m", "nothing was published before")

	g.calls = nil
	published = publishLaneSamples(g, []hooklane.Sample{{Package: "m", Lane: "foo"}, {Package: "m", Lane: "main"}, {Package: "n", Lane: "main"}}, published)
	require.NotContains(t, g.calls, "expire:m", "the same lanes in another order keep their gauges")

	g.calls = nil
	published = publishLaneSamples(g, []hooklane.Sample{{Package: "m", Lane: "main"}, {Package: "n", Lane: "main"}}, published)
	require.Equal(t, []string{"expire:m", "set:m/main", "set:n/main"}, g.calls, "foo is gone: m's gauges are dropped, then set again")

	g.calls = nil
	publishLaneSamples(g, []hooklane.Sample{{Package: "m", Lane: "main"}}, published)
	require.Equal(t, []string{"expire:n", "set:m/main"}, g.calls, "a package without lanes loses its gauges")
}

func TestModuleQueueGauge(t *testing.T) {
	storage := metricsstorage.NewMetricStorage(metricsstorage.WithNewRegistry())
	require.NoError(t, metrics.RegisterDeckhouseControllerMetrics(storage))
	samples := []hooklane.Sample{{Package: "console", Lane: "main", Kind: "Module", Critical: true, HeadAge: 10 * time.Minute}, {Package: "ns.app", Lane: "main", Kind: "Application"}}
	published := publishLaneSamples(storage.Grouped(), samples, nil)
	read := func() map[string]float64 {
		families, err := storage.Gather()
		require.NoError(t, err)
		values := map[string]float64{}
		for _, f := range families {
			if f.GetName() != metrics.PackageQueueHeadAge {
				continue
			}
			for _, m := range f.Metric {
				labels := map[string]string{}
				for _, l := range m.Label {
					labels[l.GetName()] = l.GetValue()
				}

				require.Equal(t, "main", labels[metrics.LabelLane])
				if labels[metrics.LabelKind] == "Application" {
					require.Equal(t, "ns", labels[metrics.LabelPackageNamespace])
				} else {
					require.Empty(t, labels[metrics.LabelPackageNamespace])
				}
				values[labels[metrics.LabelKind]+"/"+labels[metrics.LabelPackage]+"/"+labels[metrics.LabelCritical]] = m.GetGauge().GetValue()
			}
		}
		return values
	}
	require.Equal(t, map[string]float64{"Module/console/true": 600, "Application/ns.app/false": 0}, read())
	samples[0].Critical = false
	samples[0].HeadAge = 0
	published = publishLaneSamples(storage.Grouped(), samples, published)
	require.Equal(t, map[string]float64{"Module/console/false": 0, "Application/ns.app/false": 0}, read())
	publishLaneSamples(storage.Grouped(), nil, published)
	require.Empty(t, read())
}
