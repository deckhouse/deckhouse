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

package lifecycle

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/metrics"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/lifecycle/current"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/lifecycle/model"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/lifecycle/operation"
	metricsstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
)

func TestNotificationFailureMetric(t *testing.T) {
	storage := metricsstorage.NewMetricStorage(metricsstorage.WithNewRegistry())
	require.NoError(t, metrics.RegisterDeckhouseControllerMetrics(storage))
	r := NewReconciler(Config{Name: "echo", Kind: model.KindModule}, Deps{Current: current.Deps{Metrics: storage.Grouped()}})
	labels := func(kind string) map[string]string {
		families, err := storage.Gather()
		require.NoError(t, err)
		for _, f := range families {
			if f.GetName() == metrics.PackageUpdateNotificationFailed {
				for _, sample := range f.Metric {
					require.Equal(t, 1.0, sample.GetGauge().GetValue())
					result := map[string]string{}
					for _, l := range sample.Label {
						result[l.GetName()] = l.GetValue()
					}
					if result["kind"] == kind {
						return result
					}
				}
			}
		}
		return nil
	}
	app := NewReconciler(Config{Name: "ns.echo", Kind: model.KindApplication}, Deps{Current: current.Deps{Metrics: storage.Grouped()}})
	app.notification = &notification{version: "v1"}
	app.notificationFinished(operation.Result{Failed: &operation.Step{}, Err: errors.New("delivery failed")})
	require.Empty(t, labels("Module"))
	for _, v := range []string{"v1", "v2"} {
		r.notification = &notification{version: v}
		require.Empty(t, labels("Module"))
		r.notificationFinished(operation.Result{Failed: &operation.Step{}, Err: errors.New("delivery failed")})
		require.Equal(t, map[string]string{"kind": "Module", "package": "echo", "package_namespace": "", "version": v}, labels("Module"))
		if v == "v1" {
			require.Equal(t, map[string]string{"kind": "Application", "package": "ns.echo", "package_namespace": "ns", "version": "v1"}, labels("Application"))
			app.stopNotification()
			require.Empty(t, labels("Application"))
			require.Equal(t, map[string]string{"kind": "Module", "package": "echo", "package_namespace": "", "version": v}, labels("Module"))
			r.stopNotification()
		} else {
			r.notificationFinished(operation.Result{})
		}
		require.Empty(t, labels("Module"))
	}
}
