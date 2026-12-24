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

package releaseupdater

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/app"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/metrics"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1beta1"
	"github.com/deckhouse/deckhouse/pkg/log"
	metricstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
)

func enabledModule(name string) *v1alpha1.Module {
	return &v1alpha1.Module{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Status: v1alpha1.ModuleStatus{
			Conditions: []v1alpha1.ModuleCondition{
				{Type: v1alpha1.ModuleConditionEnabledByModuleManager, Status: corev1.ConditionTrue},
			},
		},
	}
}

func moduleReleaseWithPhase(moduleName, phase string) *v1alpha1.ModuleRelease {
	return &v1alpha1.ModuleRelease{
		ObjectMeta: metav1.ObjectMeta{
			Name:   moduleName + "-v1.0.0",
			Labels: map[string]string{v1alpha1.ModuleReleaseLabelModule: moduleName},
		},
		Spec:   v1alpha1.ModuleReleaseSpec{ModuleName: moduleName, Version: "1.0.0"},
		Status: v1alpha1.ModuleReleaseStatus{Phase: phase},
	}
}

func moduleSourceWith(name string, modules []v1alpha1.AvailableModule) *v1alpha1.ModuleSource {
	return &v1alpha1.ModuleSource{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Status:     v1alpha1.ModuleSourceStatus{AvailableModules: modules},
	}
}

// TestMigratedModulesCheck_DistinctErrors locks down that the migrated-modules
// gate distinguishes the terminal "no source offers the module at all" case from
// the transient "available but not downloaded yet" case, so the operator gets the
// right diagnostic instead of a misleading "wait for it to download" for a module
// that no source will ever provide.
func TestMigratedModulesCheck_DistinctErrors(t *testing.T) {
	const moduleName = "test-module-1"

	tests := []struct {
		name        string
		objects     []client.Object
		wantErr     bool
		wantErrText string
		// wantMetric is the metric expected to be set to 1; the other migrated-module
		// metric must stay unset. Empty means neither metric should be set.
		wantMetric string
	}{
		{
			name: "not available in any source -> not found in any ModuleSource registry",
			objects: []client.Object{
				enabledModule(moduleName),
				moduleSourceWith("src", []v1alpha1.AvailableModule{{Name: "other-module"}}),
			},
			wantErr:     true,
			wantErrText: "not found in any ModuleSource registry",
			wantMetric:  metrics.MigratedModuleNotFoundMetricName,
		},
		{
			name: "available with a pull error -> treated as not found",
			objects: []client.Object{
				enabledModule(moduleName),
				moduleSourceWith("src", []v1alpha1.AvailableModule{{Name: moduleName, Error: "pull failed"}}),
			},
			wantErr:     true,
			wantErrText: "not found in any ModuleSource registry",
			wantMetric:  metrics.MigratedModuleNotFoundMetricName,
		},
		{
			name: "available in a source but not downloaded yet -> not pre-downloaded yet",
			objects: []client.Object{
				enabledModule(moduleName),
				moduleSourceWith("src", []v1alpha1.AvailableModule{{Name: moduleName}}),
				moduleReleaseWithPhase(moduleName, v1alpha1.ModuleReleasePhasePending),
			},
			wantErr:     true,
			wantErrText: "is not pre-downloaded yet",
			wantMetric:  metrics.MigratedModuleNotDownloadedMetricName,
		},
		{
			name: "deployed release -> allowed",
			objects: []client.Object{
				enabledModule(moduleName),
				moduleSourceWith("src", []v1alpha1.AvailableModule{{Name: moduleName}}),
				moduleReleaseWithPhase(moduleName, v1alpha1.ModuleReleasePhaseDeployed),
			},
			wantErr: false,
		},
		{
			name: "disabled module is skipped -> allowed even with no source",
			objects: []client.Object{
				&v1alpha1.Module{
					ObjectMeta: metav1.ObjectMeta{Name: moduleName},
					Status: v1alpha1.ModuleStatus{Conditions: []v1alpha1.ModuleCondition{
						{Type: v1alpha1.ModuleConditionEnabledByModuleManager, Status: corev1.ConditionFalse},
					}},
				},
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			require.NoError(t, v1alpha1.AddToScheme(scheme))
			require.NoError(t, corev1.AddToScheme(scheme))

			fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(tt.objects...).Build()
			metricStorage := metricstorage.NewMetricStorage(metricstorage.WithNewRegistry(), metricstorage.WithLogger(log.NewNop()))

			check := newMigratedModulesCheck(fakeClient, metricStorage, log.NewNop())

			dr := &v1alpha1.DeckhouseRelease{
				ObjectMeta: metav1.ObjectMeta{Name: "test-release"},
				Spec: v1alpha1.DeckhouseReleaseSpec{
					Version:      "v1.60.0",
					Requirements: map[string]string{"migratedModules": moduleName},
				},
			}

			err := check.Verify(context.Background(), dr)

			if !tt.wantErr {
				require.NoError(t, err)
				return
			}

			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErrText)

			// Exactly one of the two migrated-module metrics must fire, matching the
			// error branch: the terminal "not found" metric must not be a false-positive
			// for the transient "not downloaded yet" case and vice versa.
			assertGaugeSet(t, metricStorage, moduleName, metrics.MigratedModuleNotFoundMetricName,
				tt.wantMetric == metrics.MigratedModuleNotFoundMetricName)
			assertGaugeSet(t, metricStorage, moduleName, metrics.MigratedModuleNotDownloadedMetricName,
				tt.wantMetric == metrics.MigratedModuleNotDownloadedMetricName)
		})
	}
}

// assertGaugeSet asserts whether a grouped gauge metric is set to 1 for moduleName.
func assertGaugeSet(t *testing.T, storage *metricstorage.MetricStorage, moduleName, metricName string, want bool) {
	t.Helper()

	families, err := storage.Gather()
	require.NoError(t, err)

	set := false
	for _, family := range families {
		if family.GetName() != metricName {
			continue
		}
		for _, metric := range family.GetMetric() {
			for _, label := range metric.GetLabel() {
				if label.GetName() == metrics.LabelModule && label.GetValue() == moduleName && metric.GetGauge().GetValue() == 1 {
					set = true
				}
			}
		}
	}

	assert.Equalf(t, want, set, "metric %s set=%v, want %v", metricName, set, want)
}

func TestKubernetesVersionCheck_AutomaticDetection(t *testing.T) {
	clusterKubernetesCM := func(updateMode string) *corev1.ConfigMap {
		return &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Name: deckhouseClusterKubernetesConfigMap, Namespace: "kube-system"},
			Data: map[string]string{
				"spec": fmt.Sprintf("desiredVersion: \"1.34\"\nupdateMode: %s\n", updateMode),
			},
		}
	}

	tests := []struct {
		name          string
		objects       []client.Object
		wantAutomatic bool
	}{
		{
			name:          "ConfigMap updateMode Automatic",
			objects:       []client.Object{clusterKubernetesCM("Automatic")},
			wantAutomatic: true,
		},
		{
			name:          "ConfigMap updateMode Manual",
			objects:       []client.Object{clusterKubernetesCM("Manual")},
			wantAutomatic: false,
		},
		{
			name:          "nothing present (managed cluster / cold start) → not Automatic, fail-open",
			objects:       nil,
			wantAutomatic: false,
		},
		{
			name: "empty updateMode → not Automatic",
			objects: []client.Object{&corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{Name: deckhouseClusterKubernetesConfigMap, Namespace: "kube-system"},
				Data:       map[string]string{"spec": "desiredVersion: \"1.34\"\nupdateMode: \"\"\n"},
			}},
			wantAutomatic: false,
		},
		{
			// data.spec is preserved byte-for-byte from a user-editable ConfigMap, so a hand-broken
			// key must not fail the constructor: that error reaches both the DeckhouseRelease
			// reconciler and its admission webhook and would stall release processing cluster-wide.
			name: "malformed spec → not Automatic, constructor still succeeds",
			objects: []client.Object{&corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{Name: deckhouseClusterKubernetesConfigMap, Namespace: "kube-system"},
				Data:       map[string]string{"spec": "\tdesiredVersion: [unclosed\nupdateMode: :::\n"},
			}},
			wantAutomatic: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			require.NoError(t, v1alpha1.AddToScheme(scheme))
			require.NoError(t, corev1.AddToScheme(scheme))

			fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(tt.objects...).Build()
			check, err := newKubernetesVersionCheck(fakeClient, nil)
			require.NoError(t, err)
			assert.Equal(t, tt.wantAutomatic, check.isKubernetesVersionAutomatic())
		})
	}
}

func TestModuleV2Check(t *testing.T) {
	tests := []struct {
		name         string
		requirements map[string]string
		moduleV2     string
		wantErr      bool
	}{
		{name: "no requirement, Module v2 off", moduleV2: "false"},
		{name: "required, Module v2 on", requirements: map[string]string{moduleV2RequirementKey: "true"}, moduleV2: "true"},
		{name: "required, Module v2 off", requirements: map[string]string{moduleV2RequirementKey: "true"}, moduleV2: "false", wantErr: true},
		{name: "required, env unset", requirements: map[string]string{moduleV2RequirementKey: "true"}, wantErr: true},
		{name: "not true is no requirement", requirements: map[string]string{moduleV2RequirementKey: "false"}, moduleV2: "false"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("DECKHOUSE_ENABLE_MODULE_V2", tt.moduleV2)

			dr := &v1alpha1.DeckhouseRelease{
				Spec: v1alpha1.DeckhouseReleaseSpec{Version: "v1.80.0", Requirements: tt.requirements},
			}

			err := newModuleV2Check().Verify(context.Background(), dr)
			if tt.wantErr {
				require.ErrorContains(t, err, "moduleV2Enabled")
				return
			}
			require.NoError(t, err)
		})
	}
}

// TestMigratedModulesV2 checks the running module independently of catalog availability.
func TestMigratedModulesV2(t *testing.T) {
	t.Setenv(app.EnvEnableModuleV2, "true")
	const target = "v0.1.0"
	for _, tc := range []struct {
		name                    string
		embedded, disabled, dev bool
		current, automatic      string
		ready, updated          metav1.ConditionStatus
		wantError               string
	}{
		{name: "still embedded", embedded: true, current: "v1.81.0", ready: metav1.ConditionTrue, wantError: "external repository"},
		{name: "disabled embedded", embedded: true, disabled: true},
		{name: "waiting for activation", current: "v1.81.0", ready: metav1.ConditionTrue, wantError: "v0.1.0"},
		{name: "update in progress", current: target, ready: metav1.ConditionTrue, updated: metav1.ConditionFalse, wantError: "not yet installed"},
		{name: "not ready", current: target, ready: metav1.ConditionFalse, wantError: "not ready"},
		{name: "missing readiness", current: target, wantError: "not ready"},
		{name: "dev tag still on embedded version", dev: true, current: "v1.81.0", ready: metav1.ConditionTrue, wantError: "pr-42"},
		{name: "invalid dev digest", dev: true, current: "dev-short", ready: metav1.ConditionTrue, wantError: "pr-42"},
		{name: "dev tag resolved", dev: true, current: "dev-0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", ready: metav1.ConditionTrue},
		{name: "custom repository", current: target, ready: metav1.ConditionTrue},
		{name: "automatic version", automatic: "v0.2.0", current: "v0.2.0", ready: metav1.ConditionTrue, updated: metav1.ConditionTrue},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			require.NoError(t, v1alpha1.AddToScheme(scheme))
			require.NoError(t, v1beta1.AddToScheme(scheme))
			enabled := !tc.disabled
			m := &v1beta1.Module{ObjectMeta: metav1.ObjectMeta{Name: "echo"}}
			m.Spec.PackageRepositoryName, m.Spec.PackageVersion = "custom", target
			if tc.embedded {
				m.Spec.PackageRepositoryName, m.Spec.PackageVersion = "embedded", v1beta1.EmbeddedModuleVersion
			}
			if tc.dev {
				m.Spec.PackageVersion = "pr-42"
				m.Annotations = map[string]string{v1alpha1.PackageAnnotationDevMode: "true"}
			}
			m.Status.Enabled = &enabled
			m.Status.CurrentVersion = &v1beta1.ModuleStatusVersion{Version: tc.current}
			if tc.automatic != "" {
				m.Status.Update = &v1beta1.ModuleStatusUpdate{AutomaticVersion: tc.automatic}
			}
			if tc.ready != "" {
				m.Status.Conditions = append(m.Status.Conditions, metav1.Condition{Type: "Ready", Status: tc.ready})
			}
			if tc.updated != "" {
				m.Status.Conditions = append(m.Status.Conditions, metav1.Condition{Type: "UpdateInstalled", Status: tc.updated})
			}
			builder := fake.NewClientBuilder().WithScheme(scheme).WithObjects(m)
			if tc.embedded {
				builder.WithObjects(&v1alpha1.ModulePackageVersion{
					ObjectMeta: metav1.ObjectMeta{Name: "deckhouse-modules-echo-v0.1.0", Labels: map[string]string{
						v1alpha1.PackageLabelRepository: app.PackageRepositoryDeckhouseModules,
					}},
					Spec: v1alpha1.ModulePackageVersionSpec{PackageName: m.Name, PackageVersion: target},
				})
			}
			cl := builder.Build()
			storage := metricstorage.NewMetricStorage(metricstorage.WithNewRegistry())
			require.NoError(t, metrics.RegisterDeckhouseControllerMetrics(storage))
			check := newMigratedModulesCheck(cl, storage, log.NewNop())
			dr := &v1alpha1.DeckhouseRelease{Spec: v1alpha1.DeckhouseReleaseSpec{Requirements: map[string]string{"migratedModules": "absent,echo"}}}
			err := check.Verify(t.Context(), dr)
			if tc.wantError == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.wantError)
			}
			assertGaugeSet(t, storage, m.Name, metrics.MigratedModuleNotFoundMetricName, tc.embedded && enabled)
			assertGaugeSet(t, storage, m.Name, metrics.MigratedModuleNotDownloadedMetricName, !tc.embedded && tc.wantError != "")

			if tc.wantError != "" {
				m.Spec.PackageRepositoryName, m.Spec.PackageVersion = "custom", target
				m.Annotations = nil
				m.Status.CurrentVersion.Version = target
				m.Status.Conditions = []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue}}
				require.NoError(t, cl.Update(t.Context(), m))
				require.NoError(t, check.Verify(t.Context(), dr))
				assertGaugeSet(t, storage, m.Name, metrics.MigratedModuleNotFoundMetricName, false)
				assertGaugeSet(t, storage, m.Name, metrics.MigratedModuleNotDownloadedMetricName, false)
			}
		})
	}
}
