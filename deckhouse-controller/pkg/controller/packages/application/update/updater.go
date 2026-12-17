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

	"k8s.io/apimachinery/pkg/api/equality"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/controller/updateplan"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/metrics"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/apps"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/lifecycle/model"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/controller/packages/application/status"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/controller/packages/packagemetrics"
)

// Updater keeps status.update of an application: the update plan and the version the automatic update installs next.
type Updater struct {
	client client.Client
	gauges metrics.PackageGauges
}

// NewUpdater returns an Updater; the application controller runs it first on every reconcile.
func NewUpdater(cli client.Client, g metrics.PackageGauges) *Updater {
	return &Updater{client: cli, gauges: g}
}

// Update patches status.update of the application; a not yet installed application clears it, except the notified
// mark, which only the status service writes. The plan is the whole path after automaticVersion in every mode, so it
// shows where the application may go next; automaticVersion is empty in Manual mode.
func (u *Updater) Update(ctx context.Context, app *v1alpha1.Application) error {
	var plan []string
	var automatic string
	var desired *v1alpha1.ApplicationStatusUpdate

	if app.Status.CurrentVersion != nil {
		apvs := new(v1alpha1.ApplicationPackageVersionList)
		if err := u.client.List(ctx, apvs, client.MatchingLabels{
			v1alpha1.PackageLabelRepository: app.Spec.PackageRepositoryName,
			v1alpha1.PackageLabelPackage:    app.Spec.PackageName,
		}); err != nil {
			return fmt.Errorf("list application package versions: %w", err)
		}

		plan, automatic = updateplan.Next(app.UpdateMode(), "", progressOf(app), planVersions(apvs.Items))
		if len(plan) > 0 || automatic != "" {
			desired = &v1alpha1.ApplicationStatusUpdate{Plan: plan, AutomaticVersion: automatic}
		}
	}

	// The notified mark is the package engine's, which the status service writes: carried over as is.
	if app.Status.Update != nil && app.Status.Update.Notified != nil {
		if desired == nil {
			desired = new(v1alpha1.ApplicationStatusUpdate)
		}

		desired.Notified = app.Status.Update.Notified
	}

	if !equality.Semantic.DeepEqual(app.Status.Update, desired) {
		patch := client.MergeFrom(app.DeepCopy())
		app.Status.Update = desired
		if err := u.client.Status().Patch(ctx, app, patch); err != nil {
			return fmt.Errorf("patch status: %w", err)
		}
	}

	summary := updateplan.Summarize(app.UpdateMode(), app.InstalledVersion(), app.TargetVersion(), automatic, plan)
	packagemetrics.Update(u.gauges, model.KindApplication, apps.BuildName(app.Namespace, app.Name), summary)
	return nil
}

// progressOf returns the automatic update progress of an installed application.
func progressOf(app *v1alpha1.Application) updateplan.Progress {
	progress := updateplan.Progress{
		Current: app.Status.CurrentVersion.Version,
		Holding: holding(app),
	}

	if app.Status.Update != nil {
		progress.Automatic = app.Status.Update.AutomaticVersion
	}

	return progress
}

// holding reports whether the version on its way is not done yet: UpdateInstalled is False or Ready is not True.
// UpdateInstalled is absent until the first update, so only False holds; Ready holds until it is reported True.
func holding(app *v1alpha1.Application) bool {
	return apimeta.IsStatusConditionFalse(app.Status.Conditions, status.ConditionUpdateInstalled) ||
		!apimeta.IsStatusConditionTrue(app.Status.Conditions, status.ConditionReady)
}

// planVersions converts the package versions into the versions the plan steps on.
func planVersions(apvs []v1alpha1.ApplicationPackageVersion) []updateplan.Version {
	versions := make([]updateplan.Version, 0, len(apvs))
	for _, apv := range apvs {
		versions = append(versions, updateplan.Version{
			Version:     apv.Spec.PackageVersion,
			Rules:       compatibility(apv),
			Installable: installable(apv),
		})
	}

	return versions
}

// compatibility returns the compatibility rules the package version publishes; nil, the defaults, without metadata.
func compatibility(apv v1alpha1.ApplicationPackageVersion) *v1alpha1.PackageVersionCompatibilityRules {
	if apv.Status.PackageMetadata == nil {
		return nil
	}

	return apv.Status.PackageMetadata.Compatibility
}

// installable reports whether the package version may be installed: not a draft and still in the registry.
func installable(apv v1alpha1.ApplicationPackageVersion) bool {
	return !apv.IsDraft() && apv.Labels[v1alpha1.PackageLabelExistInRegistry] != "false"
}
