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

package module

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/metrics"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/lifecycle/model"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/registry"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1beta1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/controller/packages/module/status"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/controller/packages/packagemetrics"
	"github.com/deckhouse/deckhouse/go_lib/dependency"
	"github.com/deckhouse/deckhouse/go_lib/dependency/cr"
	"github.com/deckhouse/deckhouse/go_lib/project"
	"github.com/deckhouse/deckhouse/pkg/log"
	metricsstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
)

func TestStateMetrics(t *testing.T) {
	storage := metricsstorage.NewMetricStorage(metricsstorage.WithNewRegistry())
	require.NoError(t, metrics.RegisterDeckhouseControllerMetrics(storage))
	scheme, err := project.Scheme()
	require.NoError(t, err)
	mpv := &v1alpha1.ModulePackageVersion{
		ObjectMeta: metav1.ObjectMeta{Name: "repo-echo-v1.0.0"},
		Status: v1alpha1.ModulePackageVersionStatus{
			PackageMetadata: &v1alpha1.ModulePackageVersionStatusMetadata{Stage: "Deprecated"},
			PackageSchemas:  &v1alpha1.PackageVersionStatusSchemas{SettingsConversions: []v1alpha1.PackageSettingsConversion{{Version: 2}}},
		},
	}
	r := reconciler{client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(mpv, &v1alpha1.ModulePackageVersion{ObjectMeta: metav1.ObjectMeta{Name: "repo-echo-v2.0.0"}}).Build(), gauges: storage.Grouped()}
	m := &v1beta1.Module{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "echo",
			Annotations: map[string]string{v1alpha1.PackageAnnotationAllowDisabling: ""},
		},
		Spec: v1beta1.ModuleSpec{
			PackageRepositoryName: "repo",
			PackageVersion:        "v2.0.0",
			Settings:              &v1alpha1.MappedFields{Raw: []byte(`{"count":3}`)},
		},
		Status: v1beta1.ModuleStatus{
			Enabled:        ptr.To(true),
			CurrentVersion: &v1beta1.ModuleStatusVersion{Version: "v1.0.0"},
			Conditions: []metav1.Condition{
				{Type: status.ConditionUpdateInstalled, Status: metav1.ConditionFalse, Reason: "ImageDownloadInterrupted"},
				{Type: status.ConditionReady, Status: metav1.ConditionFalse, Reason: "HookFailed"},
				{Type: status.ConditionConfigurationApplied, Status: metav1.ConditionFalse, Reason: "SettingsInvalid"},
			},
		},
	}
	publish := func() {
		t.Helper()
		require.NoError(t, r.publishStateMetrics(context.Background(), m))
		packagemetrics.State(r.gauges, model.KindModule, m.Name, model.Report{}, m.Status.Conditions, *m.Status.Enabled, m.Spec.Maintenance, false)
	}
	read := func() map[string]float64 {
		families, err := storage.Gather()
		require.NoError(t, err)
		values := map[string]float64{}
		for _, f := range families {
			for _, sample := range f.Metric {
				for _, label := range sample.Label {
					if (label.GetName() == metrics.LabelPackage || label.GetName() == metrics.LabelModule || label.GetName() == metrics.LabelRepository) && label.GetValue() == m.Name {
						values[f.GetName()] = sample.GetGauge().GetValue()
					}
				}
			}
		}
		return values
	}
	publish()
	want := map[string]float64{
		metrics.PackageUpdateRequirementsUnmet:  0,
		metrics.D8ModuleTargetUnavailable:       0,
		metrics.PackageSettingsApplyPending:     0,
		metrics.PackageWorkloadsDegraded:        0,
		metrics.PackageReadinessProbeFailed:     0,
		metrics.PackageDownloadInterrupted:      1,
		metrics.PackageRunFailed:                1,
		metrics.PackageDeleteFailed:             0,
		metrics.PackageSettingsInvalid:          1,
		metrics.D8ModuleDeprecated:              1,
		metrics.D8ModuleSettingsVersionObsolete: 2,
		metrics.PackageMaintenanceMode:          0,
		metrics.D8ModuleAllowedToDisable:        1,
	}
	require.Equal(t, want, read())
	m.Status.Conditions = []metav1.Condition{
		{Type: status.ConditionInstalled, Status: metav1.ConditionTrue},
		{Type: status.ConditionReady, Status: metav1.ConditionFalse, Reason: "ReadinessProbeFailed"},
		{Type: status.ConditionScaled, Status: metav1.ConditionFalse, Reason: "Degraded"},
		{Type: status.ConditionConfigurationApplied, Status: metav1.ConditionFalse, Reason: "SettingsChanged"},
	}
	publish()
	for _, metric := range []string{metrics.PackageSettingsApplyPending, metrics.PackageWorkloadsDegraded, metrics.PackageReadinessProbeFailed} {
		require.Equal(t, 1.0, read()[metric], metric)
	}
	m.Spec.Maintenance = "NoResourceReconciliation"
	publish()
	require.Zero(t, read()[metrics.PackageSettingsApplyPending])
	m.Annotations = nil
	m.Status.Enabled = ptr.To(false)
	m.Spec.SettingsVersion = 2
	m.Status.Conditions = nil
	publish()
	for metric := range want {
		want[metric] = 0
	}
	require.Equal(t, want, read())
	// A repository, a queue and update metrics can all share the module name.
	gauges := storage.Grouped()
	gauges.GaugeSet(metrics.PackageUpdateGroup(m.Name), metrics.PackageUpdateMajorGap, 2, map[string]string{metrics.LabelPackage: m.Name, metrics.LabelKind: "Module"})
	gauges.GaugeSet(m.Name, metrics.PackageQueueHeadAge, 600, map[string]string{metrics.LabelPackage: m.Name, metrics.LabelKind: "Module", metrics.LabelLane: "main", metrics.LabelCritical: "false"})
	gauges.GaugeSet(metrics.RepositoryGroup(m.Name), metrics.PackageRepositoryScanFailed, 1, map[string]string{metrics.LabelRepository: m.Name, metrics.LabelScope: "Module"})
	gauges.GaugeSet(m.Name, metrics.PackageDeleteFailed, 1, map[string]string{metrics.LabelPackage: m.Name, metrics.LabelKind: "Module"})
	gauges.ExpireGroupMetrics(metrics.ModuleStateGroup(m.Name))
	gauges.ExpireGroupMetrics(metrics.PackageStateGroup(m.Name))
	remaining := map[string]float64{
		metrics.PackageDeleteFailed: 1, metrics.PackageUpdateMajorGap: 2,
		metrics.PackageQueueHeadAge: 600, metrics.PackageRepositoryScanFailed: 1,
	}
	require.Equal(t, remaining, read())
	packagemetrics.Forget(gauges, m.Name)
	delete(remaining, metrics.PackageDeleteFailed)
	require.Equal(t, remaining, read())
	gauges.ExpireGroupMetrics(metrics.RepositoryGroup(m.Name))
	delete(remaining, metrics.PackageRepositoryScanFailed)
	require.Equal(t, remaining, read())
	metrics.ExpireHooklane(gauges, m.Name)
	require.Equal(t, map[string]float64{metrics.PackageUpdateMajorGap: 2}, read())
	gauges.ExpireGroupMetrics(metrics.PackageUpdateGroup(m.Name))
	require.Empty(t, read())
}

func TestDevTagResolutionMetrics(t *testing.T) {
	storage := metricsstorage.NewMetricStorage(metricsstorage.WithNewRegistry())
	require.NoError(t, metrics.RegisterDeckhouseControllerMetrics(storage))
	dc := dependency.NewMockedContainer()
	logger := log.NewNop()
	r := reconciler{logger: logger, registry: registry.NewService(dc, logger), gauges: storage.Grouped()}
	m := &v1beta1.Module{
		ObjectMeta: metav1.ObjectMeta{Name: "echo", Annotations: map[string]string{
			v1alpha1.PackageAnnotationDevTag:    "dev",
			v1alpha1.PackageAnnotationDevDigest: "pinned",
		}},
		Spec: v1beta1.ModuleSpec{PackageRepositoryName: "repo"},
	}
	series := func(name string) []map[string]string {
		families, err := storage.Gather()
		require.NoError(t, err)
		var result []map[string]string
		for _, f := range families {
			if f.GetName() != name {
				continue
			}
			for _, sample := range f.Metric {
				require.Equal(t, 1.0, sample.GetGauge().GetValue())
				labels := map[string]string{}
				for _, l := range sample.Label {
					labels[l.GetName()] = l.GetValue()
				}
				result = append(result, labels)
			}
		}
		return result
	}
	ctx := context.Background()
	remote := registry.Remote{Repository: "registry.example.org/modules"}
	dc.CRClient = cr.NewClientMock(t).DigestMock.Return("", errors.New("tag lookup failed"))
	digest, err := r.resolveDevDigest(ctx, m, remote)
	require.NoError(t, err)
	require.Equal(t, "pinned", digest)
	require.Equal(t, []map[string]string{{"module": "echo"}}, series(metrics.D8ModuleDevTagResolutionFailed))
	dc.CRClient = cr.NewClientMock(t).DigestMock.Return("next", nil)
	_, err = r.resolveDevDigest(ctx, m, remote)
	require.NoError(t, err)
	require.Empty(t, series(metrics.D8ModuleDevTagResolutionFailed))
}

func TestRunFailedCombinesPackageAndRuntimeFailures(t *testing.T) {
	ctx := t.Context()
	storage := metricsstorage.NewMetricStorage(metricsstorage.WithNewRegistry())
	require.NoError(t, metrics.RegisterDeckhouseControllerMetrics(storage))
	scheme, err := project.Scheme()
	require.NoError(t, err)
	m := &v1beta1.Module{
		ObjectMeta: metav1.ObjectMeta{Name: "echo"},
		Spec:       v1beta1.ModuleSpec{PackageRepositoryName: "repo", PackageVersion: "v1.0.0"},
	}
	target := &v1alpha1.ModulePackageVersion{
		ObjectMeta: metav1.ObjectMeta{Name: "repo-echo-v2.0.0"},
		Status: v1alpha1.ModulePackageVersionStatus{Conditions: []metav1.Condition{
			{Type: v1alpha1.ModulePackageVersionConditionTypeMetadataLoaded, Status: metav1.ConditionFalse},
		}},
	}
	r := reconciler{client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(target).Build(), gauges: storage.Grouped()}
	check := func(want float64) {
		t.Helper()
		require.NoError(t, r.publishStateMetrics(ctx, m))
		packagemetrics.State(r.gauges, model.KindModule, m.Name, model.Report{}, m.Status.Conditions, true, "", false)
		families, err := storage.Gather()
		require.NoError(t, err)
		var failed float64
		for _, f := range families {
			if f.GetName() == metrics.PackageRunFailed || f.GetName() == metrics.D8ModuleTargetUnavailable {
				require.Len(t, f.Metric, 1)
				failed = max(failed, f.Metric[0].GetGauge().GetValue())
			}
		}
		require.Equal(t, want, failed)
	}
	check(1) // Requested version is missing.
	current := &v1alpha1.ModulePackageVersion{ObjectMeta: metav1.ObjectMeta{Name: "repo-echo-v1.0.0", Labels: map[string]string{v1alpha1.PackageLabelDraft: "true"}}}
	require.NoError(t, r.client.Create(ctx, current))
	check(1) // Draft without a metadata failure.
	delete(current.Labels, v1alpha1.PackageLabelDraft)
	require.NoError(t, r.client.Update(ctx, current))
	check(0) // Only the requested version matters.
	m.Spec.PackageVersion = "v2.0.0"
	check(1) // First installation has no current version.
	m.Spec.PackageVersion = "v1.0.0"
	m.Status.CurrentVersion = &v1beta1.ModuleStatusVersion{Version: "v1.0.0"}
	m.Status.Update = &v1beta1.ModuleStatusUpdate{AutomaticVersion: "v2.0.0"}
	check(1)
	m.Annotations = map[string]string{v1alpha1.PackageAnnotationDevTag: "dev"}
	check(0) // Dev uses the spec version even if an old automatic target is still present.
	m.Spec.PackageVersion = "v3.0.0"
	check(1)
	m.Annotations = nil
	m.Spec.PackageVersion = "v1.0.0"
	m.Status.Conditions = []metav1.Condition{{Type: status.ConditionReady, Status: metav1.ConditionFalse, Reason: "HookFailed"}}
	check(1)
	m.Status.Update = nil
	check(1) // A runtime error remains after the target changes.
	for _, reason := range []string{"AttachFailed", "LoadFromFilesystemFailed", "HookInitializationFailed", "HookFailed", "ManifestsApplyFailed"} {
		m.Status.Conditions = []metav1.Condition{{Type: status.ConditionUpdateInstalled, Status: metav1.ConditionFalse, Reason: reason}}
		check(1)
	}
	m.Status.Conditions = nil
	check(0)

	m.Spec.PackageRepositoryName = "embedded"
	check(1)
	embedded := &v1alpha1.ModulePackageVersion{ObjectMeta: metav1.ObjectMeta{Name: "embedded-echo"}}
	require.NoError(t, r.client.Create(ctx, embedded))
	check(0)
}
