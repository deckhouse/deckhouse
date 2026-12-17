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

package update

import (
	"context"
	"fmt"

	"github.com/iancoleman/strcase"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/controller/updateplan"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/metrics"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/lifecycle/model"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha2"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1beta1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/controller/packages/module/status"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/controller/packages/packagemetrics"
)

// Updater keeps status.update of a module: the update plan up to its release channel and the version the
// automatic update installs next.
type Updater struct {
	client client.Client
	gauges metrics.PackageGauges
}

// NewUpdater returns an Updater; the module controller runs it first on every reconcile of a released module.
func NewUpdater(cli client.Client, gauges metrics.PackageGauges) *Updater {
	return &Updater{client: cli, gauges: gauges}
}

// Update patches status.update of the module, the way the application updater does, with the plan stopping at the
// version the release channel points to in the module's repository. Without that version yet the module takes no new
// step and keeps the one on its way; before the first install status.update is cleared, except the notified mark,
// which only the status service writes.
func (u *Updater) Update(ctx context.Context, module *v1beta1.Module, mode v1alpha2.UpdateMode, channel string) error {
	var plan []string
	var automatic string
	var desired *v1beta1.ModuleStatusUpdate

	var ceiling string
	if module.Status.CurrentVersion != nil {
		var err error
		current := module.Status.CurrentVersion.Version

		ceiling, err = u.channelVersion(ctx, module, channel)
		if err != nil {
			return err
		}

		// no channel version: an empty automatic version would send the engine back to spec.packageVersion
		if ceiling == "" {
			ceiling = current
		}

		mpvs := new(v1alpha1.ModulePackageVersionList)
		if err := u.client.List(ctx, mpvs, client.MatchingLabels{
			v1alpha1.PackageLabelRepository: module.Spec.PackageRepositoryName,
			v1alpha1.PackageLabelPackage:    module.Name,
		}); err != nil {
			return fmt.Errorf("list module package versions: %w", err)
		}

		plan, automatic = updateplan.Next(mode, ceiling, progressOf(module), planVersions(mpvs.Items))
		if len(plan) > 0 || automatic != "" {
			desired = &v1beta1.ModuleStatusUpdate{Plan: plan, AutomaticVersion: automatic}
		}
	}

	// The notified mark is the package engine's, which the status service writes: carried over as is.
	if module.Status.Update != nil && module.Status.Update.Notified != nil {
		if desired == nil {
			desired = new(v1beta1.ModuleStatusUpdate)
		}

		desired.Notified = module.Status.Update.Notified
	}

	if !equality.Semantic.DeepEqual(module.Status.Update, desired) {
		patch := client.MergeFrom(module.DeepCopy())
		module.Status.Update = desired
		if err := u.client.Status().Patch(ctx, module, patch); err != nil {
			return fmt.Errorf("patch status: %w", err)
		}
	}
	if module.Status.Enabled == nil || !*module.Status.Enabled {
		u.Clear(module.Name)
		return nil
	}

	summary := updateplan.Summarize(mode, module.InstalledVersion(), module.TargetVersion(), automatic, plan)
	packagemetrics.Update(u.gauges, model.KindModule, module.Name, summary)
	unreachable := 0.0
	if updateplan.Newer(ceiling, summary.End) {
		unreachable = 1
	}
	u.gauges.GaugeSet(metrics.PackageUpdateGroup(module.Name), metrics.D8ModuleUpdateChannelUnreachable, unreachable, map[string]string{metrics.LabelModule: module.Name})

	return nil
}

// channelVersion returns the version the channel points to in the module's repository, read from the scan the
// ModulePackage keeps; empty while the package or the channel is not scanned yet.
func (u *Updater) channelVersion(ctx context.Context, module *v1beta1.Module, channel string) (string, error) {
	pkg := new(v1alpha1.ModulePackage)
	if err := u.client.Get(ctx, client.ObjectKey{Name: module.Name}, pkg); err != nil {
		if apierrors.IsNotFound(err) {
			return "", nil
		}

		return "", fmt.Errorf("get module package '%s': %w", module.Name, err)
	}

	// The channels are scanned as registry tags: EarlyAccess is early-access.
	return pkg.Status.ReleaseChannels[module.Spec.PackageRepositoryName][strcase.ToKebab(channel)], nil
}

// progressOf returns the automatic update progress of an installed module.
func progressOf(module *v1beta1.Module) updateplan.Progress {
	progress := updateplan.Progress{
		AllowMajorZeroToOne: true,
		Current:             module.Status.CurrentVersion.Version,
		Holding:             holding(module),
	}

	if module.Status.Update != nil {
		progress.Automatic = module.Status.Update.AutomaticVersion
	}

	return progress
}

// holding reports whether the version on its way is not done yet: UpdateInstalled is False or Ready is not True.
func holding(module *v1beta1.Module) bool {
	return apimeta.IsStatusConditionFalse(module.Status.Conditions, status.ConditionUpdateInstalled) ||
		!apimeta.IsStatusConditionTrue(module.Status.Conditions, status.ConditionReady)
}

// planVersions converts the package versions into the versions the plan steps on.
func planVersions(mpvs []v1alpha1.ModulePackageVersion) []updateplan.Version {
	versions := make([]updateplan.Version, 0, len(mpvs))
	for _, mpv := range mpvs {
		var rules *v1alpha1.PackageVersionCompatibilityRules
		if mpv.Status.PackageMetadata != nil {
			rules = mpv.Status.PackageMetadata.Compatibility
		}

		versions = append(versions, updateplan.Version{
			Version:     mpv.Spec.PackageVersion,
			Rules:       rules,
			Installable: !mpv.IsDraft() && !mpv.IsMissingFromRegistry(),
		})
	}

	return versions
}

// Clear removes the plan when a module leaves automatic update management.
func (u *Updater) Clear(name string) { u.gauges.ExpireGroupMetrics(metrics.PackageUpdateGroup(name)) }
