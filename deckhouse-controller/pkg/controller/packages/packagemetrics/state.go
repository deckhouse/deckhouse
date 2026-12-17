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

// Package packagemetrics publishes the state shared by Module and Application.
package packagemetrics

import (
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/controller/updateplan"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/metrics"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/lifecycle/model"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/schedule"
)

// State publishes the projected conditions, including unchanged status after a restart.
func State(g metrics.PackageGauges, kind model.Kind, name string, report model.Report, conditions []metav1.Condition, enabled bool, maintenance string, suspended bool) {
	reason := func(condition string) string {
		c := apimeta.FindStatusCondition(conditions, condition)
		if c == nil || c.Status != metav1.ConditionFalse {
			return ""
		}
		return c.Reason
	}

	installed, update, ready := reason("Installed"), reason("UpdateInstalled"), reason("Ready")
	configured := reason("ConfigurationApplied")
	failure := classifyFailures(report, installed, update, ready)

	labels := metrics.PackageLabels(string(kind), name)
	group := metrics.PackageStateGroup(name)
	set := func(metric string, active bool) {
		g.GaugeSet(group, metric, value(active), labels)
	}

	if kind == model.KindModule {
		if report.Candidate.Reason == model.ReasonResolveFailed {
			g.GaugeSet(group, metrics.D8ModuleDevTagResolutionFailed, 1, map[string]string{metrics.LabelModule: name})
		} else {
			g.ExpireGroupMetricByName(group, metrics.D8ModuleDevTagResolutionFailed)
		}
	}

	set(metrics.PackageReadinessProbeFailed, enabled && ready == "ReadinessProbeFailed" && apimeta.IsStatusConditionTrue(conditions, "Installed"))
	set(metrics.PackageWorkloadsDegraded, enabled && reason("Scaled") == "Degraded")
	set(metrics.PackageMaintenanceMode, suspended)
	set(metrics.PackageSettingsApplyPending, enabled && maintenance != "NoResourceReconciliation" && !suspended && configured == "SettingsChanged")
	set(metrics.PackageSettingsInvalid, installed == model.ReasonSettingsInvalid || update == model.ReasonSettingsInvalid || configured == model.ReasonSettingsInvalid)
	set(metrics.PackageUpdateRequirementsUnmet, report.Candidate.Blocked == model.ReasonRequirementsNotMet || unmet(installed) || unmet(update))
	set(metrics.PackageRunFailed, failure.run)
	set(metrics.PackageDownloadInterrupted, failure.download)
	g.GaugeSet(name, metrics.PackageDeleteFailed, value(failure.deletion), labels)
}

// failures keeps independent errors of the running and candidate revisions.
type failures struct {
	run, download, deletion bool
}

// classifyFailures distinguishes delete hooks from run hooks and layer downloads from other attach errors.
func classifyFailures(report model.Report, reasons ...string) failures {
	deleting := deleteFailed(report)
	result := failures{deletion: deleting}
	for _, reason := range reasons {
		// Application preserves AttachFailed in its public status.
		if reason == model.ReasonAttachFailed && report.Candidate.Reason == model.ReasonImageDownloadInterrupted {
			reason = model.ReasonImageDownloadInterrupted
		}
		switch reason {
		case model.ReasonImageDownloadInterrupted:
			result.download = true
		case model.ReasonAttachFailed, model.ReasonLoadFromFilesystemFailed:
			result.run = true
		case model.ReasonHookFailed, model.ReasonHookInitializationFailed, model.ReasonManifestsApplyFailed, model.ReasonScalingForbidden:
			if !deleting {
				result.run = true
			}
		case model.ReasonReleaseDeleteFailed:
			result.deletion = true
		}
	}
	return result
}

// deleteFailed ignores the previous revision while the new Current is waiting to run.
func deleteFailed(report model.Report) bool {
	return report.Current.DeleteFailed && report.Current.Version == report.CurrentVersion
}

// value represents a boolean condition as a gauge.
func value(active bool) float64 {
	if active {
		return 1
	}
	return 0
}

// Forget removes the series on the same queue that publishes them.
func Forget(g metrics.PackageGauges, name string) {
	g.ExpireGroupMetrics(metrics.PackageStateGroup(name))
	g.ExpireGroupMetricByName(name, metrics.PackageDeleteFailed)
}

// Removing retains only the finalizer failure until removal completes.
func Removing(g metrics.PackageGauges, kind model.Kind, name string, report model.Report) {
	g.ExpireGroupMetrics(metrics.PackageStateGroup(name))
	failed := !report.Removed && (report.RemoveError != "" || deleteFailed(report))
	g.GaugeSet(name, metrics.PackageDeleteFailed, value(failed), metrics.PackageLabels(string(kind), name))
}

// unmet recognizes scheduler failures without treating intentional disablement as a blocker.
func unmet(reason string) bool {
	switch reason {
	case model.ReasonRequirementsNotMet, schedule.ReasonDependentRequirementsUnmet, schedule.ReasonDependencyCycle,
		"RequirementsUnmet", "KubernetesRequirementsUnmet", "DeckhouseRequirementsUnmet", "BootstrapRequirementsUnmet",
		"DependencyNotEnabled", "DependencyVersionMismatch", "AnyOfDependenciesUnmet", "NoneOfDependenciesViolated":
		return true
	}
	return false
}

// Update publishes the same plan metrics for modules and applications.
func Update(g metrics.PackageGauges, kind model.Kind, name string, summary updateplan.Summary) {
	labels := metrics.PackageLabels(string(kind), name)
	group := metrics.PackageUpdateGroup(name)
	g.GaugeSet(group, metrics.PackageManualUpdateDepth, float64(summary.ManualSteps), labels)
	g.GaugeSet(group, metrics.PackageUpdateMajorGap, float64(summary.MajorGap), labels)
}
