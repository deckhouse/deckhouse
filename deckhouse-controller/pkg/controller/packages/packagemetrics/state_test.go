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

package packagemetrics

import (
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/metrics"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/lifecycle/model"
	metricsstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
)

// TestPackageState checks shared conditions independently of the release updater.
func TestPackageState(t *testing.T) {
	for _, kind := range []model.Kind{model.KindModule, model.KindApplication} {
		name, namespace := "echo", ""
		if kind == model.KindApplication {
			name, namespace = "team.echo", "team"
		}
		storage := metricsstorage.NewMetricStorage(metricsstorage.WithNewRegistry())
		require.NoError(t, metrics.RegisterDeckhouseControllerMetrics(storage))
		check := func(report model.Report, condition, reason, want string) {
			t.Helper()
			State(storage.Grouped(), kind, name, report, []metav1.Condition{{Type: condition, Status: metav1.ConditionFalse, Reason: reason}}, true, "", false)
			families, err := storage.Gather()
			require.NoError(t, err)
			var firing []string
			for _, family := range families {
				for _, sample := range family.Metric {
					if sample.GetGauge().GetValue() == 1 {
						labels := map[string]string{}
						for _, l := range sample.Label {
							labels[l.GetName()] = l.GetValue()
						}
						require.Equal(t, map[string]string{"kind": string(kind), "package": name, "package_namespace": namespace}, labels)
						firing = append(firing, family.GetName())
					}
				}
			}
			require.Equal(t, []string{want}, firing)
		}
		check(model.Report{}, "Installed", "KubernetesRequirementsUnmet", metrics.PackageUpdateRequirementsUnmet)
		check(model.Report{Candidate: model.CandidateReport{Blocked: model.ReasonRequirementsNotMet}}, "Installed", "DependencyVersionMismatch", metrics.PackageUpdateRequirementsUnmet)
		check(model.Report{Candidate: model.CandidateReport{Reason: model.ReasonImageDownloadInterrupted}}, "Installed", model.ReasonAttachFailed, metrics.PackageDownloadInterrupted)
		check(model.Report{Current: model.CurrentReport{DeleteFailed: true}}, "Installed", model.ReasonHookFailed, metrics.PackageDeleteFailed)
		check(model.Report{CurrentVersion: "v2", Current: model.CurrentReport{Version: "v1", DeleteFailed: true}}, "Installed", model.ReasonHookFailed, metrics.PackageRunFailed)
		check(model.Report{}, "Installed", model.ReasonHookFailed, metrics.PackageRunFailed)
		if kind == model.KindApplication {
			check(model.Report{}, "Ready", model.ReasonManifestsApplyFailed, metrics.PackageRunFailed)
			check(model.Report{}, "Ready", model.ReasonScalingForbidden, metrics.PackageRunFailed)
		}
	}
}

// TestRemoving retains a failed uninstall only until the engine reports completion.
func TestRemoving(t *testing.T) {
	storage := metricsstorage.NewMetricStorage(metricsstorage.WithNewRegistry())
	require.NoError(t, metrics.RegisterDeckhouseControllerMetrics(storage))
	g := storage.Grouped()
	report := model.Report{CurrentVersion: "v2", Current: model.CurrentReport{Version: "v1", DeleteFailed: true}}
	check := func(want float64) {
		t.Helper()
		Removing(g, model.KindModule, "echo", report)
		families, err := storage.Gather()
		require.NoError(t, err)
		for _, family := range families {
			if family.GetName() == metrics.PackageDeleteFailed {
				require.Len(t, family.Metric, 1)
				require.Equal(t, want, family.Metric[0].GetGauge().GetValue())
				return
			}
		}
		t.Fatal("missing deletion gauge")
	}
	check(0)
	report.Current.Version = "v2"
	check(1)
	report.Removed = true
	check(0)
	report = model.Report{RemoveError: "release delete failed"}
	check(1)
}
