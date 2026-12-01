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

package updateplan_test

import (
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/stretchr/testify/suite"
	"k8s.io/utils/ptr"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/controller/updateplan"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha2"
)

// PlanSuite covers the update path, the version the automatic update installs next and the ceiling.
type PlanSuite struct {
	suite.Suite
}

func TestPlan(t *testing.T) {
	suite.Run(t, new(PlanSuite))
}

func (s *PlanSuite) TestPlanStepsThroughNewestCompatible() {
	versions := installable("v1.2.5", "v1.3.0", "v1.3.4", "v1.4.2", "v2.0.0")

	s.Equal([]string{"v1.3.4", "v1.4.2"}, updateplan.Plan(v1alpha2.UpdateModeAuto, "v1.2.3", "", versions))
}

func (s *PlanSuite) TestPlanFollowsRulesOfInstalledVersion() {
	versions := installable("v1.2.3", "v1.3.0", "v2.0.0")
	limitUpgrade(&versions[0], v1alpha1.PackageVersionCompatibilityRuleStep{Major: ptr.To[int32](1)})

	s.Equal([]string{"v2.0.0"}, updateplan.Plan(v1alpha2.UpdateModeAuto, "v1.2.3", "", versions))
}

func (s *PlanSuite) TestPlanIgnoresStepOfTarget() {
	versions := installable("v1.2.3", "v1.3.0", "v2.0.0")
	limitUpgrade(&versions[2], v1alpha1.PackageVersionCompatibilityRuleStep{Major: ptr.To[int32](1)})

	s.Equal([]string{"v1.3.0"}, updateplan.Plan(v1alpha2.UpdateModeAuto, "v1.2.3", "", versions))
}

func (s *PlanSuite) TestPlanTakesRulesOfEachStep() {
	versions := installable("v1.2.3", "v1.3.0", "v1.4.0", "v1.5.0")
	limitUpgrade(&versions[1], v1alpha1.PackageVersionCompatibilityRuleStep{Minor: ptr.To[int32](2)})

	// v1.3.0 allows two minors, so v1.4.0 is skipped.
	s.Equal([]string{"v1.3.0", "v1.5.0"}, updateplan.Plan(v1alpha2.UpdateModeAuto, "v1.2.3", "", versions))
}

func (s *PlanSuite) TestPlanStepIsBoundByVersionLeft() {
	versions := patchByPatch(installable("v1.0.0", "v1.0.1", "v1.0.2", "v1.0.3", "v1.0.4"))
	limitUpgrade(&versions[0], v1alpha1.PackageVersionCompatibilityRuleStep{Patches: ptr.To[int32](2)})

	// v1.0.0 allows two patches, every later version one.
	s.Equal([]string{"v1.0.2", "v1.0.3", "v1.0.4"}, updateplan.Plan(v1alpha2.UpdateModeAutoPatch, "v1.0.0", "", versions))
}

func (s *PlanSuite) TestPlanCrossesMinorOnlyFromReleaseThatAllowsIt() {
	versions := installable("v0.0.1", "v0.0.2", "v0.0.3", "v0.0.4", "v0.0.5", "v0.1.0", "v0.1.1")
	for i := range 4 {
		limitUpgrade(&versions[i], v1alpha1.PackageVersionCompatibilityRuleStep{Minor: ptr.To[int32](0)})
	}

	// v0.0.1 allows patches only; v0.0.5 keeps the default of one minor.
	s.Equal([]string{"v0.0.5", "v0.1.1"}, updateplan.Plan(v1alpha2.UpdateModeAuto, "v0.0.1", "", versions))
}

func (s *PlanSuite) TestPlanStepsPatchByPatchWhenRulesLimitPatches() {
	versions := patchByPatch(installable("v1.2.3", "v1.2.4", "v1.2.5", "v1.2.6"))

	s.Equal([]string{"v1.2.4", "v1.2.5", "v1.2.6"}, updateplan.Plan(v1alpha2.UpdateModeAutoPatch, "v1.2.3", "", versions))
}

func (s *PlanSuite) TestPlanStaysWithinMinorOnAutoPatch() {
	versions := installable("v1.2.4", "v1.2.5", "v1.3.0")

	s.Equal([]string{"v1.2.5"}, updateplan.Plan(v1alpha2.UpdateModeAutoPatch, "v1.2.3", "", versions))
}

func (s *PlanSuite) TestPlanSkipsUninstallableVersions() {
	versions := installable("v1.2.4", "v1.2.5", "v1.2.6", "v1.2.2")
	versions[1].Installable = false
	versions[2].Installable = false

	s.Equal([]string{"v1.2.4"}, updateplan.Plan(v1alpha2.UpdateModeAuto, "v1.2.3", "", versions))
}

func (s *PlanSuite) TestPlanTakesUpgradeFromOfTargetOverStep() {
	versions := installable("v1.9.0", "v2.0.0")
	acceptUpgradeFrom(&versions[1], ">=1.8.0 <2.0.0")

	// v1.9.0 forbids another major by default, v2.0.0 accepts it.
	s.Equal([]string{"v2.0.0"}, updateplan.Plan(v1alpha2.UpdateModeAuto, "v1.9.0", "", versions))
}

func (s *PlanSuite) TestPlanStepsToVersionUpgradeFromAccepts() {
	versions := installable("v1.2.0", "v1.2.5", "v1.3.0")
	acceptUpgradeFrom(&versions[2], ">=1.2.5")

	// v1.2.0 allows the next minor by default, v1.3.0 accepts only v1.2.5 and later.
	s.Equal([]string{"v1.2.5", "v1.3.0"}, updateplan.Plan(v1alpha2.UpdateModeAuto, "v1.2.0", "", versions))
}

func (s *PlanSuite) TestPlanJumpsSeveralMinorsUpgradeFromAccepts() {
	versions := installable("v1.2.0", "v1.3.0", "v1.4.0", "v1.5.0")
	acceptUpgradeFrom(&versions[3], ">=1.2.0")

	// The step allows one minor by default, v1.5.0 accepts v1.2.0 three minors back.
	s.Equal([]string{"v1.5.0"}, updateplan.Plan(v1alpha2.UpdateModeAuto, "v1.2.0", "", versions))
}

func (s *PlanSuite) TestPlanStepsMinorByMinorUntilUpgradeFromAccepts() {
	versions := installable("v1.1.0", "v1.2.0", "v1.3.0", "v1.4.0", "v2.0.0")
	acceptUpgradeFrom(&versions[4], ">=1.3.0 <2.0.0")

	// One minor at a time up to v1.3.0, the lowest version v2.0.0 accepts; from there v2.0.0 is newer than v1.4.0.
	s.Equal([]string{"v1.2.0", "v1.3.0", "v2.0.0"}, updateplan.Plan(v1alpha2.UpdateModeAuto, "v1.1.0", "", versions))
}

func (s *PlanSuite) TestPlanTakesHighestOfVersionsUpgradeFromAccepts() {
	versions := installable("v1.9.0", "v1.10.0", "v1.2.0")
	for i := range versions {
		acceptUpgradeFrom(&versions[i], ">=1.0.0")
	}

	// Every version accepts v1.0.0: the highest by SemVer wins, not the first listed and not the greatest name.
	s.Equal([]string{"v1.10.0"}, updateplan.Plan(v1alpha2.UpdateModeAuto, "v1.0.0", "", versions))
}

func (s *PlanSuite) TestPlanTakesHighestVersionUpgradeFromAccepts() {
	versions := installable("v1.3.0", "v1.6.0", "v1.5.0", "v1.4.0")
	acceptUpgradeFrom(&versions[0], ">=1.0.0")
	acceptUpgradeFrom(&versions[1], ">=1.5.0")
	acceptUpgradeFrom(&versions[2], ">=1.0.0")
	acceptUpgradeFrom(&versions[3], ">=1.0.0")

	// v1.6.0 does not accept v1.0.0, so the plan goes to v1.5.0, the highest version that does, and on to v1.6.0.
	s.Equal([]string{"v1.5.0", "v1.6.0"}, updateplan.Plan(v1alpha2.UpdateModeAuto, "v1.0.0", "", versions))
}

func (s *PlanSuite) TestPlanSkipsVersionWithInvalidUpgradeFrom() {
	for _, constraint := range invalidConstraints {
		s.Run(constraint, func() {
			versions := installable("v1.2.4", "v1.2.5")
			acceptUpgradeFrom(&versions[1], constraint)

			// The step of v1.2.3 and of v1.2.4 allows v1.2.5, its constraint allows nothing.
			s.Equal([]string{"v1.2.4"}, updateplan.Plan(v1alpha2.UpdateModeAuto, "v1.2.3", "", versions))
		})
	}
}

func (s *PlanSuite) TestPlanStaysWithinMinorOnAutoPatchDespiteUpgradeFrom() {
	versions := installable("v1.2.4", "v1.3.0")
	acceptUpgradeFrom(&versions[1], ">=1.2.0")

	s.Equal([]string{"v1.2.4"}, updateplan.Plan(v1alpha2.UpdateModeAutoPatch, "v1.2.3", "", versions))
}

func (s *PlanSuite) TestPlanGoesThroughStepsAndUpgradeFromToNewestVersion() {
	// The step takes v1.0.0 to v1.1.1, v2.0.0 accepts v1.1.1, the step takes v2.0.0 to v2.1.0, v3.0.0 accepts v2.1.0.
	s.Equal([]string{"v1.1.1", "v2.0.0", "v2.1.0", "v3.0.0"},
		updateplan.Plan(v1alpha2.UpdateModeAuto, "v1.0.0", "", history()))
}

func (s *PlanSuite) TestPlanReachesNewestVersionPastVersionLeadingNowhere() {
	versions := installable("v1.1.0", "v1.5.0", "v2.0.0")
	acceptUpgradeFrom(&versions[1], ">=1.0.0")
	acceptUpgradeFrom(&versions[2], "~1.1.0")

	// v1.5.0 is the newest version v1.0.0 steps to, but v2.0.0 accepts only v1.1.*.
	s.Equal([]string{"v1.1.0", "v2.0.0"}, updateplan.Plan(v1alpha2.UpdateModeAuto, "v1.0.0", "", versions))
}

func (s *PlanSuite) TestPlanTakesNewestStepTowardsNewestVersion() {
	versions := installable("v1.3.0", "v1.4.0", "v2.0.0")
	acceptUpgradeFrom(&versions[0], ">=1.0.0")
	acceptUpgradeFrom(&versions[1], ">=1.0.0")
	acceptUpgradeFrom(&versions[2], ">=1.3.0 <2.0.0")

	// v1.3.0 and v1.4.0 both accept v1.0.0 and lead to v2.0.0.
	s.Equal([]string{"v1.4.0", "v2.0.0"}, updateplan.Plan(v1alpha2.UpdateModeAuto, "v1.0.0", "", versions))
}

func (s *PlanSuite) TestPlanEndsAtNewestReachableVersion() {
	versions := installable("v1.1.0", "v1.2.0", "v2.0.0")
	acceptUpgradeFrom(&versions[2], "~1.5.0")

	// v2.0.0 accepts only v1.5.*, which the cluster does not have.
	s.Equal([]string{"v1.1.0", "v1.2.0"}, updateplan.Plan(v1alpha2.UpdateModeAuto, "v1.0.0", "", versions))
}

func (s *PlanSuite) TestPlanNeverStepsOntoVersionWithInvalidUpgradeFromOnTheOnlyWay() {
	versions := installable("v1.0.5", "v1.1.0", "v2.0.0")
	acceptUpgradeFrom(&versions[1], "not a constraint")
	acceptUpgradeFrom(&versions[2], "~1.1.0")

	// Only v1.1.0 leads to v2.0.0, and its constraint allows nothing.
	s.Equal([]string{"v1.0.5"}, updateplan.Plan(v1alpha2.UpdateModeAuto, "v1.0.0", "", versions))
}

func (s *PlanSuite) TestPlanDoesNotDependOnOrderOfVersions() {
	versions := history()

	slices.Reverse(versions)
	s.Equal([]string{"v1.1.1", "v2.0.0", "v2.1.0", "v3.0.0"}, updateplan.Plan(v1alpha2.UpdateModeAuto, "v1.0.0", "", versions))

	rand.New(rand.NewPCG(1, 2)).Shuffle(len(versions), func(i, j int) { versions[i], versions[j] = versions[j], versions[i] })
	s.Equal([]string{"v1.1.1", "v2.0.0", "v2.1.0", "v3.0.0"}, updateplan.Plan(v1alpha2.UpdateModeAuto, "v1.0.0", "", versions))
}

func (s *PlanSuite) TestPlanStopsAtCeiling() {
	versions := installable("v1.2.5", "v1.3.0", "v1.3.4", "v1.4.2")

	s.Equal([]string{"v1.3.0"}, updateplan.Plan(v1alpha2.UpdateModeAuto, "v1.2.3", "v1.3.0", versions))
}

func (s *PlanSuite) TestPlanEndsAtNewestReachableBelowCeiling() {
	versions := installable("v1.1.0", "v1.2.0", "v2.0.0")
	acceptUpgradeFrom(&versions[2], "~1.5.0")

	// v2.0.0 accepts only v1.5.*, which the cluster does not have.
	s.Equal([]string{"v1.1.0", "v1.2.0"}, updateplan.Plan(v1alpha2.UpdateModeAuto, "v1.0.0", "v2.0.0", versions))
}

func (s *PlanSuite) TestPlanIsEmptyWhenCurrentIsAboveCeiling() {
	versions := installable("v1.3.0", "v1.4.0", "v1.5.0")

	s.Empty(updateplan.Plan(v1alpha2.UpdateModeAuto, "v1.4.0", "v1.3.0", versions))
}

func (s *PlanSuite) TestPlanIsEmptyForUnparsableCeiling() {
	versions := installable("v1.2.4")

	s.Empty(updateplan.Plan(v1alpha2.UpdateModeAuto, "v1.2.3", "stable", versions))
}

func (s *PlanSuite) TestPlanStaysWithinMinorOnAutoPatchBelowCeiling() {
	versions := installable("v1.2.4", "v1.2.5", "v1.3.0")

	s.Equal([]string{"v1.2.4"}, updateplan.Plan(v1alpha2.UpdateModeAutoPatch, "v1.2.3", "v1.2.4", versions))
}

func (s *PlanSuite) TestAutoVersionTakesFirstStep() {
	progress := updateplan.Progress{Current: "v1.2.3"}

	s.Equal("v1.3.4", updateplan.AutoVersion(progress, []string{"v1.3.4", "v1.4.2"}, nil))
}

func (s *PlanSuite) TestAutoVersionIgnoresStepNotNewerThanCurrent() {
	progress := updateplan.Progress{Current: "v1.2.3"}

	s.Equal("v1.2.3", updateplan.AutoVersion(progress, []string{"v1.2.3"}, nil))
}

func (s *PlanSuite) TestAutoVersionKeepsCurrentWithoutNewer() {
	progress := updateplan.Progress{Current: "v1.3.0", Automatic: "v1.3.0"}

	s.Equal("v1.3.0", updateplan.AutoVersion(progress, nil, nil))
}

func (s *PlanSuite) TestAutoVersionHoldsCurrent() {
	progress := updateplan.Progress{Current: "v1.2.3", Holding: true}

	s.Equal("v1.2.3", updateplan.AutoVersion(progress, []string{"v1.3.0"}, nil))
}

func (s *PlanSuite) TestAutoVersionHoldsVersionOnItsWayUntilInstalled() {
	progress := updateplan.Progress{Current: "v1.2.3", Automatic: "v1.3.0"}

	// The engine may have activated v1.3.0 while the status still shows v1.2.3 installed and ready.
	s.Equal("v1.3.0", updateplan.AutoVersion(progress, []string{"v1.3.4"}, versionSet("v1.3.0", "v1.3.4")))
}

func (s *PlanSuite) TestAutoVersionKeepsVersionOnItsWayWhileHolding() {
	progress := updateplan.Progress{Current: "v1.3.0", Automatic: "v1.4.0", Holding: true}

	s.Equal("v1.4.0", updateplan.AutoVersion(progress, []string{"v1.5.0"}, versionSet("v1.4.0", "v1.5.0")))
}

func (s *PlanSuite) TestAutoVersionDropsVersionOnItsWayNoLongerInstallable() {
	progress := updateplan.Progress{Current: "v1.2.3", Automatic: "v1.3.0"}

	s.Equal("v1.3.4", updateplan.AutoVersion(progress, []string{"v1.3.4"}, versionSet("v1.3.4")))
}

func (s *PlanSuite) TestAutoVersionHoldsCurrentWhenVersionOnItsWayGoneWhileHolding() {
	progress := updateplan.Progress{Current: "v1.2.3", Automatic: "v1.3.0", Holding: true}

	s.Equal("v1.2.3", updateplan.AutoVersion(progress, []string{"v1.3.4"}, versionSet("v1.3.4")))
}

func (s *PlanSuite) TestAutoVersionNeverFallsBelowCurrent() {
	progress := updateplan.Progress{Current: "v1.4.0", Automatic: "v1.3.0", Holding: true}

	s.Equal("v1.4.0", updateplan.AutoVersion(progress, []string{"v1.4.2"}, nil))
}

func (s *PlanSuite) TestAutoVersionAdvancesOnceCurrentReachesIt() {
	progress := updateplan.Progress{Current: "v1.3.0", Automatic: "v1.3.0"}

	s.Equal("v1.4.2", updateplan.AutoVersion(progress, []string{"v1.4.2"}, nil))
}

func (s *PlanSuite) TestAutoVersionDropsVersionMovedPast() {
	progress := updateplan.Progress{Current: "v1.4.0", Automatic: "v1.3.0"}

	s.Equal("v1.4.2", updateplan.AutoVersion(progress, []string{"v1.4.2"}, nil))
}

func (s *PlanSuite) TestNextShowsPlanAfterAutomaticVersion() {
	versions := patchByPatch(installable("v1.2.3", "v1.2.4", "v1.2.5", "v1.2.6"))

	plan, automatic := updateplan.Next(v1alpha2.UpdateModeAuto, "", updateplan.Progress{Current: "v1.2.3"}, versions)

	s.Equal("v1.2.4", automatic)
	s.Equal([]string{"v1.2.5", "v1.2.6"}, plan)
}

func (s *PlanSuite) TestNextShowsWholePlanOnAutoPatch() {
	versions := installable("v1.2.4", "v1.3.0")

	plan, automatic := updateplan.Next(v1alpha2.UpdateModeAutoPatch, "", updateplan.Progress{Current: "v1.2.3"}, versions)

	// The automatic update stays within v1.2, the plan goes on to the next minor.
	s.Equal("v1.2.4", automatic)
	s.Equal([]string{"v1.3.0"}, plan)
}

func (s *PlanSuite) TestNextShowsOnlyPlanOnManual() {
	versions := installable("v1.2.5", "v1.3.0")
	progress := updateplan.Progress{Current: "v1.2.3", Automatic: "v1.2.5"}

	plan, automatic := updateplan.Next(v1alpha2.UpdateModeManual, "", progress, versions)

	s.Empty(automatic)
	s.Equal([]string{"v1.3.0"}, plan)
}

func (s *PlanSuite) TestNextStopsAtCeiling() {
	versions := installable("v1.1.0", "v1.2.0", "v1.3.0")

	plan, automatic := updateplan.Next(v1alpha2.UpdateModeAuto, "v1.2.0", updateplan.Progress{Current: "v1.0.0"}, versions)

	s.Equal("v1.1.0", automatic)
	s.Equal([]string{"v1.2.0"}, plan)
}

func (s *PlanSuite) TestNextAtCurrentCeilingKeepsVersionOnItsWay() {
	versions := installable("v1.0.5", "v1.1.0")
	progress := updateplan.Progress{Current: "v1.0.0", Automatic: "v1.0.5"}

	plan, automatic := updateplan.Next(v1alpha2.UpdateModeAuto, "v1.0.0", progress, versions)

	// A ceiling at the current version plans no new step but does not drop the one on its way.
	s.Equal("v1.0.5", automatic)
	s.Empty(plan)
}

func (s *PlanSuite) TestInstallableVersionsSkipsUninstallable() {
	versions := installable("v1.2.3", "v1.2.4")
	versions[1].Installable = false

	s.Equal(map[string]bool{"v1.2.3": true}, updateplan.InstallableVersions(versions))
}

// installable returns installable versions with the default rules.
func installable(versions ...string) []updateplan.Version {
	out := make([]updateplan.Version, 0, len(versions))
	for _, version := range versions {
		out = append(out, updateplan.Version{Version: version, Installable: true})
	}

	return out
}

// versionSet returns the given versions as a set of installable versions.
func versionSet(versions ...string) map[string]bool {
	set := make(map[string]bool, len(versions))
	for _, version := range versions {
		set[version] = true
	}

	return set
}

// patchByPatch limits the upgrade from every version to one patch.
func patchByPatch(versions []updateplan.Version) []updateplan.Version {
	for i := range versions {
		limitUpgrade(&versions[i], v1alpha1.PackageVersionCompatibilityRuleStep{Patches: ptr.To[int32](1)})
	}

	return versions
}

// limitUpgrade sets the rules of the upgrade from the version.
func limitUpgrade(version *updateplan.Version, step v1alpha1.PackageVersionCompatibilityRuleStep) {
	version.Rules = &v1alpha1.PackageVersionCompatibilityRules{
		Upgrade: &v1alpha1.PackageVersionUpgradeRule{Step: step},
	}
}

// acceptUpgradeFrom sets the constraint on the versions that may be upgraded to the version.
func acceptUpgradeFrom(version *updateplan.Version, constraint string) {
	version.Rules = &v1alpha1.PackageVersionCompatibilityRules{
		Upgrade: &v1alpha1.PackageVersionUpgradeRule{From: constraint},
	}
}

// invalidConstraints are upgrade.from values that do not parse as a SemVer constraint.
var invalidConstraints = []string{"not a constraint", ">=", ">=1.0.0 <", "1.2.3.4", "=>>1.0.0", ">=1.0.0 ||", "v1.x.y", " "}

// history is a package history: the step allows any patch and the next minor, v2.0.0 accepts v1.1.0 and the later v1
// versions, v3.0.0 accepts only v2.1.*.
func history() []updateplan.Version {
	versions := installable("v1.0.0", "v1.0.1", "v1.0.2", "v1.1.0", "v1.1.1", "v1.2.0", "v2.0.0", "v2.0.1", "v2.1.0", "v3.0.0")
	acceptUpgradeFrom(&versions[6], ">=1.1.0 <2.0.0")
	acceptUpgradeFrom(&versions[9], "~2.1.0")

	return versions
}
