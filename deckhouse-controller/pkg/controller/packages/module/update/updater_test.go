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

package update_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/suite"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/metrics"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha2"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1beta1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/controller/packages/module/status"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/controller/packages/module/update"
	"github.com/deckhouse/deckhouse/go_lib/project"
	metricsstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
)

const (
	// moduleName is the module and package every case runs.
	moduleName = "console"
	// repositoryName is the repository the module runs from.
	repositoryName = "deckhouse"
)

// UpdaterSuite covers the channel the module plan stops at; the plan rules are covered in updateplan.
type UpdaterSuite struct {
	suite.Suite
}

func TestUpdater(t *testing.T) {
	suite.Run(t, new(UpdaterSuite))
}

func (s *UpdaterSuite) TestUpdateStopsAtChannelVersion() {
	cli := s.client(installedModule("v1.0.0"), channels(repositoryName, "stable", "v1.1.0"),
		mpvList("v1.0.5", "v1.1.0", "v1.2.0")...)

	got := s.update(cli, v1alpha2.UpdateModeAuto, "Stable")

	s.Equal(&v1beta1.ModuleStatusUpdate{AutomaticVersion: "v1.1.0"}, got.Status.Update)
}

// TestUpdateCrossesFirstMajor verifies that Auto can reach major 1 from major 0.
func (s *UpdaterSuite) TestUpdateCrossesFirstMajor() {
	cli := s.client(installedModule("v0.9.0"), channels(repositoryName, "stable", "v2.0.0"),
		mpvList("v0.9.0", "v1.0.0", "v2.0.0")...)

	got := s.update(cli, v1alpha2.UpdateModeAuto, "Stable")

	s.Equal(&v1beta1.ModuleStatusUpdate{AutomaticVersion: "v1.0.0"}, got.Status.Update)
}

func (s *UpdaterSuite) TestUpdatePlanGoesOnToChannelVersion() {
	cli := s.client(installedModule("v1.0.0"), channels(repositoryName, "stable", "v1.2.0"),
		mpvList("v1.1.0", "v1.2.0", "v1.3.0")...)

	got := s.update(cli, v1alpha2.UpdateModeAuto, "Stable")

	// One minor at a time by default: v1.1.0 first, then v1.2.0, never v1.3.0 past the channel.
	s.Equal(&v1beta1.ModuleStatusUpdate{AutomaticVersion: "v1.1.0", Plan: []string{"v1.2.0"}}, got.Status.Update)
}

func (s *UpdaterSuite) TestUpdateReadsKebabCaseChannel() {
	cli := s.client(installedModule("v1.0.0"), channels(repositoryName, "early-access", "v1.1.0"),
		mpvList("v1.1.0")...)

	got := s.update(cli, v1alpha2.UpdateModeAuto, "EarlyAccess")

	s.Equal(&v1beta1.ModuleStatusUpdate{AutomaticVersion: "v1.1.0"}, got.Status.Update)
}

func (s *UpdaterSuite) TestUpdateWaitsForChannelVersion() {
	cli := s.client(installedModule("v1.0.0"), channels(repositoryName, "alpha", "v1.1.0"), mpvList("v1.1.0")...)

	got := s.update(cli, v1alpha2.UpdateModeAuto, "Stable")

	s.Equal(&v1beta1.ModuleStatusUpdate{AutomaticVersion: "v1.0.0"}, got.Status.Update)
}

func (s *UpdaterSuite) TestUpdateKeepsVersionWithoutChannelVersion() {
	module := installedModule("v1.0.5")
	module.Spec.PackageVersion = "v1.0.0"
	module.Status.Update = &v1beta1.ModuleStatusUpdate{AutomaticVersion: "v1.0.5"}
	cli := s.client(module, channels(repositoryName, "alpha", "v1.1.0"), mpvList("v1.0.0", "v1.0.5", "v1.1.0")...)

	got := s.update(cli, v1alpha2.UpdateModeAuto, "Stable")

	// A channel gone from the scan neither moves the module on nor sends it back to spec.packageVersion.
	s.Equal(&v1beta1.ModuleStatusUpdate{AutomaticVersion: "v1.0.5"}, got.Status.Update)
	s.Equal("v1.0.5", got.TargetVersion())
}

func (s *UpdaterSuite) TestUpdateIgnoresChannelOfOtherRepository() {
	cli := s.client(installedModule("v1.0.0"), channels("other", "stable", "v1.1.0"), mpvList("v1.1.0")...)

	got := s.update(cli, v1alpha2.UpdateModeAuto, "Stable")

	s.Equal(&v1beta1.ModuleStatusUpdate{AutomaticVersion: "v1.0.0"}, got.Status.Update)
}

func (s *UpdaterSuite) TestUpdateWaitsWithoutPackage() {
	cli := s.client(installedModule("v1.0.0"), nil, mpvList("v1.1.0")...)

	got := s.update(cli, v1alpha2.UpdateModeAuto, "Stable")

	s.Equal(&v1beta1.ModuleStatusUpdate{AutomaticVersion: "v1.0.0"}, got.Status.Update)
}

func (s *UpdaterSuite) TestUpdateShowsOnlyPlanOnManual() {
	cli := s.client(installedModule("v1.0.0"), channels(repositoryName, "stable", "v1.1.0"), mpvList("v1.1.0")...)

	got := s.update(cli, v1alpha2.UpdateModeManual, "Stable")

	s.Equal(&v1beta1.ModuleStatusUpdate{Plan: []string{"v1.1.0"}}, got.Status.Update)
}

func (s *UpdaterSuite) TestUpdateHoldsUntilReady() {
	module := installedModule("v1.0.0")
	setCondition(module, status.ConditionReady, metav1.ConditionFalse)
	cli := s.client(module, channels(repositoryName, "stable", "v1.1.0"), mpvList("v1.1.0")...)

	got := s.update(cli, v1alpha2.UpdateModeAuto, "Stable")

	s.Equal(&v1beta1.ModuleStatusUpdate{AutomaticVersion: "v1.0.0", Plan: []string{"v1.1.0"}}, got.Status.Update)
}

func (s *UpdaterSuite) TestUpdateKeepsCurrentAboveChannel() {
	cli := s.client(installedModule("v1.2.0"), channels(repositoryName, "stable", "v1.1.0"),
		mpvList("v1.1.0", "v1.2.0", "v1.2.1")...)

	got := s.update(cli, v1alpha2.UpdateModeAuto, "Stable")

	s.Equal(&v1beta1.ModuleStatusUpdate{AutomaticVersion: "v1.2.0"}, got.Status.Update)
	s.Equal("v1.2.0", got.TargetVersion())
}

func (s *UpdaterSuite) TestUpdateClearsBeforeInstall() {
	module := installedModule("v1.0.0")
	module.Status.CurrentVersion = nil
	module.Status.Update = &v1beta1.ModuleStatusUpdate{AutomaticVersion: "v1.1.0"}
	cli := s.client(module, channels(repositoryName, "stable", "v1.1.0"), mpvList("v1.1.0")...)

	got := s.update(cli, v1alpha2.UpdateModeAuto, "Stable")

	s.Nil(got.Status.Update)
}

func (s *UpdaterSuite) TestUpdateKeepsNotifiedWithoutChannelVersion() {
	module := installedModule("v1.0.0")
	module.Status.Update = &v1beta1.ModuleStatusUpdate{Notified: notified("v1.1.0")}
	cli := s.client(module, nil, mpvList("v1.1.0")...)

	got := s.update(cli, v1alpha2.UpdateModeAuto, "Stable").Status.Update

	s.Require().NotNil(got)
	s.Empty(got.Plan)
	s.Equal("v1.0.0", got.AutomaticVersion)
	s.Equal("v1.1.0", got.Notified.Version, "the notified mark is the status service's")
}

func (s *UpdaterSuite) TestTargetVersionTakesNewerAutomaticVersion() {
	module := installedModule("v1.0.0")
	module.Status.Update = &v1beta1.ModuleStatusUpdate{AutomaticVersion: "v1.1.0"}

	s.Equal("v1.1.0", module.TargetVersion())
}

func (s *UpdaterSuite) TestTargetVersionKeepsNewerSpec() {
	module := installedModule("v1.2.0")
	module.Status.Update = &v1beta1.ModuleStatusUpdate{AutomaticVersion: "v1.1.0"}

	s.Equal("v1.2.0", module.TargetVersion())
}

// client returns a fake client holding the module, its package when given and the package versions.
func (s *UpdaterSuite) client(module *v1beta1.Module, pkg *v1alpha1.ModulePackage, mpvs ...v1alpha1.ModulePackageVersion) client.Client {
	scheme, err := project.Scheme()
	s.Require().NoError(err)

	objs := []client.Object{module}
	if pkg != nil {
		objs = append(objs, pkg)
	}

	for i := range mpvs {
		objs = append(objs, &mpvs[i])
	}

	return fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(objs...).
		WithStatusSubresource(&v1beta1.Module{}).
		Build()
}

// update runs Update on the module as stored in the client and reads it back.
func (s *UpdaterSuite) update(cli client.Client, mode v1alpha2.UpdateMode, channel string) *v1beta1.Module {
	ctx := context.Background()

	module := new(v1beta1.Module)
	s.Require().NoError(cli.Get(ctx, client.ObjectKey{Name: moduleName}, module))
	s.Require().NoError(update.NewUpdater(cli, metricsstorage.NewMetricStorage(metricsstorage.WithNewRegistry()).Grouped()).Update(ctx, module, mode, channel))

	got := new(v1beta1.Module)
	s.Require().NoError(cli.Get(ctx, client.ObjectKey{Name: moduleName}, got))

	return got
}

// installedModule returns a ready module running current from the "deckhouse" repository.
func installedModule(current string) *v1beta1.Module {
	module := &v1beta1.Module{
		ObjectMeta: metav1.ObjectMeta{Name: moduleName},
		Spec: v1beta1.ModuleSpec{
			PackageRepositoryName: repositoryName,
			PackageVersion:        current,
		},
		Status: v1beta1.ModuleStatus{
			CurrentVersion: &v1beta1.ModuleStatusVersion{Version: current},
		},
	}

	setCondition(module, status.ConditionReady, metav1.ConditionTrue)

	return module
}

// setCondition sets a condition of the module.
func setCondition(module *v1beta1.Module, condType string, condStatus metav1.ConditionStatus) {
	apimeta.SetStatusCondition(&module.Status.Conditions, metav1.Condition{Type: condType, Status: condStatus})
}

// channels returns the module package with one channel of one repository pointing to version.
func channels(repository, channel, version string) *v1alpha1.ModulePackage {
	return &v1alpha1.ModulePackage{
		ObjectMeta: metav1.ObjectMeta{Name: moduleName},
		Status: v1alpha1.ModulePackageStatus{
			ReleaseChannels: v1alpha1.PackageReleaseChannels{repository: {channel: version}},
		},
	}
}

// notified returns the notified mark of version.
func notified(version string) *v1beta1.ModuleStatusUpdateNotified {
	return &v1beta1.ModuleStatusUpdateNotified{
		Version: version,
		Time:    metav1.NewTime(time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)),
	}
}

// mpvList returns loaded package versions of the module in the "deckhouse" repository.
func mpvList(versions ...string) []v1alpha1.ModulePackageVersion {
	mpvs := make([]v1alpha1.ModulePackageVersion, 0, len(versions))
	for _, version := range versions {
		mpvs = append(mpvs, v1alpha1.ModulePackageVersion{
			ObjectMeta: metav1.ObjectMeta{
				Name: repositoryName + "-" + moduleName + "-" + version,
				Labels: map[string]string{
					v1alpha1.PackageLabelRepository: repositoryName,
					v1alpha1.PackageLabelPackage:    moduleName,
				},
			},
			Spec: v1alpha1.ModulePackageVersionSpec{
				PackageName:           moduleName,
				PackageRepositoryName: repositoryName,
				PackageVersion:        version,
			},
		})
	}

	return mpvs
}

func (s *UpdaterSuite) TestUpdateMetrics() {
	module := installedModule("v1.0.0")
	module.Status.Enabled = ptr.To(true)
	versions := mpvList("v1.1.0", "v1.2.0", "v2.0.0")
	versions[2].Status.PackageMetadata = &v1alpha1.ModulePackageVersionStatusMetadata{
		Compatibility: &v1alpha1.PackageVersionCompatibilityRules{Upgrade: &v1alpha1.PackageVersionUpgradeRule{From: "1.2.x"}},
	}
	cli := s.client(module, channels(repositoryName, "stable", "v2.2.0"), versions...)
	storage := metricsstorage.NewMetricStorage(metricsstorage.WithNewRegistry())
	s.Require().NoError(metrics.RegisterDeckhouseControllerMetrics(storage))
	updater := update.NewUpdater(cli, storage.Grouped())
	ctx := context.Background()
	s.Require().NoError(cli.Get(ctx, client.ObjectKey{Name: moduleName}, module))
	s.Require().NoError(updater.Update(ctx, module, v1alpha2.UpdateModeManual, "Stable"))
	read := func() map[string]float64 {
		families, err := storage.Gather()
		s.Require().NoError(err)
		values := map[string]float64{}
		for _, family := range families {
			for _, sample := range family.Metric {
				for _, label := range sample.Label {
					if (label.GetName() == metrics.LabelModule || label.GetName() == metrics.LabelPackage) && label.GetValue() == moduleName {
						values[family.GetName()] = sample.GetGauge().GetValue()
					}
				}
			}
		}
		return values
	}
	expected := map[string]float64{
		metrics.PackageManualUpdateDepth: 3, metrics.PackageUpdateMajorGap: 1, metrics.D8ModuleUpdateChannelUnreachable: 1,
	}
	s.Equal(expected, read())
	s.Require().NoError(updater.Update(ctx, module, v1alpha2.UpdateModeAutoPatch, "Stable"))
	s.Equal(expected, read())
	s.Require().NoError(updater.Update(ctx, module, v1alpha2.UpdateModeAuto, "Stable"))
	expected[metrics.PackageManualUpdateDepth] = 0
	s.Equal(expected, read())
	updater.Clear(moduleName)
	s.Empty(read())
}
