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

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/metrics"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/registry"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1beta1"
)

// stateGauges are derived from module metadata, independent of lifecycle reports.
var stateGauges = []string{metrics.D8ModuleAllowedToDisable, metrics.D8ModuleSettingsVersionObsolete, metrics.D8ModuleDeprecated, metrics.D8ModuleTargetUnavailable}

func schemaConversions(v *v1alpha1.ModulePackageVersion) []v1alpha1.PackageSettingsConversion {
	if v.Status.PackageSchemas == nil {
		return nil
	}
	return v.Status.PackageSchemas.SettingsConversions
}

func (r *reconciler) publishStateMetrics(ctx context.Context, m *v1beta1.Module) error {
	if m.Name == globalModuleName {
		return nil
	}
	values := map[string]float64{}
	if _, ok := m.Annotations[v1alpha1.PackageAnnotationAllowDisabling]; ok {
		values[metrics.D8ModuleAllowedToDisable] = 1
	}
	// Dev modules keep their spec version as an owner. Only released modules follow the automatic plan.
	version := m.Spec.PackageVersion
	if isReleased(m) {
		version = m.TargetVersion()
	}
	target, err := r.metricVersion(ctx, m, version)
	if err != nil {
		return err
	}
	if target == nil || target.IsDraft() || metadataFailed(target) {
		values[metrics.D8ModuleTargetUnavailable] = 1
	}
	latest, deprecated, err := r.moduleSettingsMetadata(ctx, m, version, target)
	if err != nil {
		return err
	}
	if deprecated && m.Status.Enabled != nil && *m.Status.Enabled {
		values[metrics.D8ModuleDeprecated] = 1
	}
	if latest > max(1, m.Spec.SettingsVersion) && len(m.Spec.Settings.GetMap()) > 0 {
		values[metrics.D8ModuleSettingsVersionObsolete] = float64(latest)
	}
	group := metrics.ModuleStateGroup(m.Name)
	for _, metric := range stateGauges {
		r.gauges.GaugeSet(group, metric, values[metric], map[string]string{metrics.LabelModule: m.Name})
	}
	return nil
}

func (r *reconciler) metricVersion(ctx context.Context, m *v1beta1.Module, version string) (*v1alpha1.ModulePackageVersion, error) {
	mpv := new(v1alpha1.ModulePackageVersion)
	if err := r.client.Get(ctx, client.ObjectKey{Name: packageVersionName(m, version)}, mpv); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	return mpv, nil
}

// Follow the running version across a pending update. Before installation, use the selected version.
// A dev image has no ModulePackageVersion carrying its schema or stage.
func (r *reconciler) moduleSettingsMetadata(ctx context.Context, m *v1beta1.Module, targetVersion string, target *v1alpha1.ModulePackageVersion) (int, bool, error) {
	version := m.InstalledVersion()
	if registry.IsDevVersion(version) {
		latest, deprecated := r.manager.ModuleSettingsMetadata(m.Name, version)
		return latest, deprecated, nil
	}
	if version == "" && isDev(m) {
		return 0, false, nil
	}
	mpv := target
	if version != "" && version != targetVersion && !m.IsEmbedded() {
		var err error
		mpv, err = r.metricVersion(ctx, m, version)
		if err != nil {
			return 0, false, err
		}
	}
	if mpv == nil || mpv.IsDraft() {
		return 0, false, nil
	}
	latest := 1
	for _, c := range schemaConversions(mpv) {
		latest = max(latest, c.Version)
	}
	return latest, mpv.Status.PackageMetadata != nil && mpv.IsModuleDeprecated(), nil
}
