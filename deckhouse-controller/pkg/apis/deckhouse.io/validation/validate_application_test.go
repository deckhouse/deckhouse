/*
Copyright 2026 Flant JSC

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

package validation

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	kwhmodel "github.com/slok/kubewebhook/v2/pkg/model"
	"github.com/stretchr/testify/suite"
	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/deckhouse/module-sdk/pkg/settingscheck"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/schedule"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/addonutils"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/openapi"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
)

// fakePackageManager implements the packageManager interface for tests.
type fakePackageManager struct {
	disableName     string
	validateResult  settingscheck.Result
	validateErr     error
	validateCalled  bool
	validateVersion int

	checkErr       error
	checkCalled    bool
	gotConstraints schedule.Constraints
}

// GetPackageDisableConfirmation reports the policy of the configured application instance.
func (f *fakePackageManager) GetPackageDisableConfirmation(name string) (string, bool) {
	if name == f.disableName {
		return confirmedDeletion, true
	}

	return "", false
}

func (f *fakePackageManager) ValidatePackageSettings(_ context.Context, _ string, settingsVersion int, _ addonutils.Values) (settingscheck.Result, error) {
	f.validateCalled = true
	f.validateVersion = settingsVersion

	return f.validateResult, f.validateErr
}

func (f *fakePackageManager) CheckConstraints(_ string, constraints schedule.Constraints) error {
	f.checkCalled = true
	f.gotConstraints = constraints
	return f.checkErr
}

func newApplication(repo, pkg, version string) *v1alpha1.Application {
	return &v1alpha1.Application{
		ObjectMeta: metav1.ObjectMeta{Name: "my-app", Namespace: "default"},
		Spec: v1alpha1.ApplicationSpec{
			PackageRepositoryName: repo,
			PackageName:           pkg,
			PackageVersion:        version,
			SettingsVersion:       1,
		},
	}
}

func newAPV(name string, draft bool, reqs *v1alpha1.PackageRequirements) *v1alpha1.ApplicationPackageVersion {
	apv := &v1alpha1.ApplicationPackageVersion{
		ObjectMeta: metav1.ObjectMeta{Name: name},
	}

	if draft {
		apv.Labels = map[string]string{v1alpha1.PackageLabelDraft: "true"}
	}

	if reqs != nil {
		apv.Status.PackageMetadata = &v1alpha1.ApplicationPackageVersionStatusMetadata{
			Requirements: reqs,
		}
	}

	return apv
}

// applicationValidationHandlerSuite exercises manager and APV validation selection.
type applicationValidationHandlerSuite struct {
	suite.Suite
}

// TestApplicationValidationHandler runs Application admission validation scenarios.
func TestApplicationValidationHandler(t *testing.T) {
	suite.Run(t, new(applicationValidationHandlerSuite))
}

// TestSettingsAreValidatedByManagerForCurrentVersion verifies loaded-schema validation.
func (s *applicationValidationHandlerSuite) TestSettingsAreValidatedByManagerForCurrentVersion() {
	const version = "v1.0.0"

	app := newApplication("repo", "pkg", version)
	app.Status.CurrentVersion = &v1alpha1.ApplicationStatusVersion{Version: version}
	oldApp := app.DeepCopy()
	app.Spec.Settings = v1alpha1.MakeMappedFields(map[string]any{"replicas": float64(2)})
	manager := &fakePackageManager{
		validateResult: settingscheck.Result{Valid: false, Message: "settings rejected by the loaded schema"},
	}

	apvName := v1alpha1.MakeApplicationPackageVersionName(app.Spec.PackageRepositoryName, app.Spec.PackageName, app.Spec.PackageVersion)
	response := s.submit("UPDATE", app, oldApp, newAPV(apvName, false, nil), manager)

	s.False(response.Allowed)
	s.True(manager.validateCalled)
	s.False(manager.checkCalled)
}

func (s *applicationValidationHandlerSuite) TestRestoringSettingsAndForceRemove() {
	for _, tt := range []struct {
		name           string
		force          bool
		changeSettings bool
	}{
		{name: "settings change", changeSettings: true},
		{name: "force-remove without a spec change", force: true},
		{name: "force-remove with a settings change", force: true, changeSettings: true},
		{name: "unchanged settings"},
	} {
		s.Run(tt.name, func() {
			old := newApplication("repo", "pkg", "v1.0.0")
			old.Status.CurrentVersion = &v1alpha1.ApplicationStatusVersion{Version: "v1.0.0"}
			app := old.DeepCopy()
			if tt.changeSettings {
				app.Spec.Settings = v1alpha1.MakeMappedFields(map[string]any{"replicas": float64(2)})
			}
			if tt.force {
				app.Annotations = map[string]string{v1alpha1.PackageAnnotationForceRemove: "true"}
			}

			manager := &fakePackageManager{validateErr: engine.ErrPackageRestoring}
			resp := s.submit("UPDATE", app, old, newAPV(apvNameOf(app), false, nil), manager)
			s.Equal(!tt.changeSettings, resp.Allowed)
			if tt.changeSettings {
				s.Require().NotNil(resp.Result)
				s.Contains(resp.Result.Message, "package is still being restored")
			}
			s.Equal(tt.changeSettings, manager.validateCalled)
		})
	}
}

// TestSettingsAreValidatedOnlyByAPVWhileVersionChanges verifies stale manager schemas are skipped.
func (s *applicationValidationHandlerSuite) TestSettingsAreValidatedOnlyByAPVWhileVersionChanges() {
	app := newApplication("repo", "pkg", "v1.1.0")
	app.Status.CurrentVersion = &v1alpha1.ApplicationStatusVersion{Version: "v1.0.0"}
	oldApp := newApplication("repo", "pkg", "v1.0.0")
	oldApp.Status.CurrentVersion = app.Status.CurrentVersion
	manager := &fakePackageManager{
		validateResult: settingscheck.Result{Valid: false, Message: "settings rejected by the loaded schema"},
	}

	response := s.submit("UPDATE", app, oldApp, newAPV(apvNameOf(app), false, nil), manager)

	s.True(response.Allowed)
	s.False(manager.validateCalled)
	s.True(manager.checkCalled, "a version change checks the new version's requirements")
}

// TestRequirementsAreNotCheckedOnSettingsOnlyUpdate: unmet requirements of the admitted version are
// the engine's (the Candidate is Blocked); a settings-only edit must still reach the running version.
func (s *applicationValidationHandlerSuite) TestRequirementsAreNotCheckedOnSettingsOnlyUpdate() {
	app := newApplication("repo", "pkg", "v1.0.0")
	app.Spec.Settings = v1alpha1.MakeMappedFields(map[string]any{"replicas": float64(2)})
	oldApp := newApplication("repo", "pkg", "v1.0.0")
	manager := &fakePackageManager{checkErr: errors.New("noneOf group 'db' violated")}

	response := s.submit("UPDATE", app, oldApp, newAPV(apvNameOf(app), false, nil), manager)

	s.True(response.Allowed)
	s.False(manager.checkCalled)
}

// TestRequirementsAreCheckedOnVersionChange: an UPDATE to a version whose requirements are unmet is
// rejected.
func (s *applicationValidationHandlerSuite) TestRequirementsAreCheckedOnVersionChange() {
	app := newApplication("repo", "pkg", "v1.1.0")
	oldApp := newApplication("repo", "pkg", "v1.0.0")
	manager := &fakePackageManager{checkErr: errors.New("noneOf group 'db' violated")}

	response := s.submit("UPDATE", app, oldApp, newAPV(apvNameOf(app), false, nil), manager)

	s.False(response.Allowed)
	s.True(manager.checkCalled)
	s.Contains(response.Result.Message, "noneOf group 'db' violated")
}

// TestRequirementsAreCheckedOnCreate: a CREATE with unmet requirements is rejected.
func (s *applicationValidationHandlerSuite) TestRequirementsAreCheckedOnCreate() {
	app := newApplication("repo", "pkg", "v1.0.0")
	manager := &fakePackageManager{checkErr: errors.New("noneOf group 'db' violated")}

	response := s.submit("CREATE", app, nil, newAPV(apvNameOf(app), false, nil), manager)

	s.False(response.Allowed)
	s.True(manager.checkCalled)
}

// TestInvalidResourceRequestsAreRejected: a replicas range next to the replicas it bounds is
// rejected with a message naming the workload, before the package is consulted.
func (s *applicationValidationHandlerSuite) TestInvalidResourceRequestsAreRejected() {
	app := newApplication("repo", "pkg", "v1.0.0")
	app.Spec.ResourceRequests = []v1alpha1.ApplicationResourceRequest{{
		Kind:        "Deployment",
		Name:        "d8a-test-backend",
		Replicas:    new(int32(3)),
		MinReplicas: new(int32(2)),
		MaxReplicas: new(int32(10)),
	}}
	manager := &fakePackageManager{}

	response := s.submit("CREATE", app, nil, newAPV(apvNameOf(app), false, nil), manager)

	s.False(response.Allowed)
	s.False(manager.checkCalled)
	s.Contains(response.Result.Message, "Deployment 'd8a-test-backend': replicas cannot be set together with minReplicas and maxReplicas")
}

// TestEmptyCheckpointCountsAsRun: lastAppliedConfiguration {} (a package without settings) is a
// checkpoint like any other, and an update over it passes a schema without immutable fields.
func (s *applicationValidationHandlerSuite) TestEmptyCheckpointCountsAsRun() {
	app := newApplication("repo", "pkg", "v1.0.0")
	app.Spec.Settings = v1alpha1.MakeMappedFields(map[string]any{"replicas": float64(2)})
	oldApp := newApplication("repo", "pkg", "v1.0.0")
	oldApp.Status.CurrentVersion = &v1alpha1.ApplicationStatusVersion{Version: "v1.0.0"}
	oldApp.Status.LastAppliedConfiguration = runtime.RawExtension{Raw: []byte("{}")}
	s.True(hasRun(oldApp.Status.LastAppliedConfiguration))

	apv := newAPV(apvNameOf(app), false, nil)
	apv.Status.PackageSchemas = &v1alpha1.PackageVersionStatusSchemas{
		SettingsSchema: &v1alpha1.PackageSchema{OpenAPIV3Schema: &openapi.OpenAPIV3Schema{
			Type:       openapi.StringOrArray{"object"},
			Properties: map[string]openapi.OpenAPIV3Schema{"replicas": {Type: openapi.StringOrArray{"integer"}}},
		}},
	}

	response := s.submit("UPDATE", app, oldApp, apv, &fakePackageManager{})

	s.True(response.Allowed)
}

// TestSettingsUpdateIsValidatedAgainstRunningVersion: an automatic update ran a version newer than spec, so a
// settings edit is checked against the running version's schema and by the engine, never against the spec one.
func (s *applicationValidationHandlerSuite) TestSettingsUpdateIsValidatedAgainstRunningVersion() {
	app := newApplication("repo", "pkg", "v1.0.0")
	app.Spec.Settings = v1alpha1.MakeMappedFields(map[string]any{"replicas": float64(2)})
	app.Status.CurrentVersion = &v1alpha1.ApplicationStatusVersion{Version: "v1.1.0"}
	oldApp := newApplication("repo", "pkg", "v1.0.0")
	oldApp.Status.CurrentVersion = app.Status.CurrentVersion
	manager := &fakePackageManager{
		validateResult: settingscheck.Result{Valid: false, Message: "settings rejected by the loaded schema"},
	}

	// Only the running version's APV exists: a lookup of the spec one would fail the request with another message.
	response := s.submit("UPDATE", app, oldApp, newAPV("repo-pkg-v1.1.0", false, nil), manager)

	s.False(response.Allowed)
	s.True(manager.validateCalled)
	s.Contains(response.Result.Message, "settings rejected by the loaded schema")
	s.False(manager.checkCalled, "a settings edit does not check requirements")
}

// TestSettingsEditWarnsWhenItBlocksPendingUpdate: the automatic update heads to v1.1.0 while v1.0.0 runs, so settings
// the running version accepts and v1.1.0 rejects are admitted with a warning that they will block that update.
func (s *applicationValidationHandlerSuite) TestSettingsEditWarnsWhenItBlocksPendingUpdate() {
	oldApp := newApplication("repo", "pkg", "v1.0.0")
	oldApp.Spec.Update = &v1alpha1.ApplicationUpdate{Mode: "Auto"}
	oldApp.Status.CurrentVersion = &v1alpha1.ApplicationStatusVersion{Version: "v1.0.0"}
	oldApp.Status.Update = &v1alpha1.ApplicationStatusUpdate{AutomaticVersion: "v1.1.0"}
	app := oldApp.DeepCopy()
	app.Spec.Settings = v1alpha1.MakeMappedFields(map[string]any{"storageClass": "fast"})

	pending := newAPV("repo-pkg-v1.1.0", false, nil)
	pending.Status.PackageSchemas = &v1alpha1.PackageVersionStatusSchemas{
		SettingsSchema: &v1alpha1.PackageSchema{OpenAPIV3Schema: v2SettingsSchema()},
	}
	manager := &fakePackageManager{validateResult: settingscheck.Result{Valid: true}}

	response := s.submitVersions("UPDATE", app, oldApp, manager, newAPV("repo-pkg-v1.0.0", false, nil), pending)

	s.True(response.Allowed)
	s.True(manager.validateCalled, "the running version validates the settings")
	s.Require().Len(response.Warnings, 1)
	s.Contains(response.Warnings[0], "spec.settings will block the update to v1.1.0")
}

// TestVersionChangeRunsTransitionRules: the new version is not installed, so no object checks the CEL transition rules
// of an edit that changes the version and the settings together; the webhook does, at the new version's schema.
func (s *applicationValidationHandlerSuite) TestVersionChangeRunsTransitionRules() {
	oldApp := newApplication("repo", "pkg", "v1.0.0")
	oldApp.Spec.Settings = v1alpha1.MakeMappedFields(map[string]any{"replicas": "1", "tier": "gold"})
	oldApp.Status.CurrentVersion = &v1alpha1.ApplicationStatusVersion{Version: "v1.0.0"}
	app := oldApp.DeepCopy()
	app.Spec.PackageVersion = "v1.0.1"
	app.Spec.Settings = v1alpha1.MakeMappedFields(map[string]any{"replicas": "1", "tier": "silver"})

	target := newAPV(apvNameOf(app), false, nil)
	target.Status.PackageSchemas = &v1alpha1.PackageVersionStatusSchemas{
		SettingsSchema: &v1alpha1.PackageSchema{OpenAPIV3Schema: v2SettingsSchema()},
	}

	response := s.submitVersions("UPDATE", app, oldApp, new(fakePackageManager), newAPV(apvNameOf(oldApp), false, nil), target)

	s.False(response.Allowed)
	s.Contains(response.Result.Message, "gold tier is sticky")
}

// TestSettingsEditRunsTransitionRulesWhenRuntimeAdmits: the engine admits any settings while it holds no object of the
// running version, as after a restart, so the webhook checks the CEL transition rules of an installed version too.
func (s *applicationValidationHandlerSuite) TestSettingsEditRunsTransitionRulesWhenRuntimeAdmits() {
	oldApp := newApplication("repo", "pkg", "v1.0.0")
	oldApp.Spec.Settings = v1alpha1.MakeMappedFields(map[string]any{"replicas": "1", "tier": "gold"})
	oldApp.Status.CurrentVersion = &v1alpha1.ApplicationStatusVersion{Version: "v1.0.0"}
	app := oldApp.DeepCopy()
	app.Spec.Settings = v1alpha1.MakeMappedFields(map[string]any{"replicas": "1", "tier": "silver"})

	running := newAPV(apvNameOf(app), false, nil)
	running.Status.PackageSchemas = &v1alpha1.PackageVersionStatusSchemas{
		SettingsSchema: &v1alpha1.PackageSchema{OpenAPIV3Schema: v2SettingsSchema()},
	}

	response := s.submitVersions("UPDATE", app, oldApp, &fakePackageManager{validateResult: settingscheck.Result{Valid: true}}, running)

	s.False(response.Allowed)
	s.Contains(response.Result.Message, "gold tier is sticky")
}

// TestSpecVersionChangeIsValidatedAgainstSpec: a new spec version is checked against its own APV, whatever runs.
func (s *applicationValidationHandlerSuite) TestSpecVersionChangeIsValidatedAgainstSpec() {
	app := newApplication("repo", "pkg", "v1.1.0")
	app.Status.CurrentVersion = &v1alpha1.ApplicationStatusVersion{Version: "v1.0.5"}
	oldApp := newApplication("repo", "pkg", "v1.0.0")
	oldApp.Status.CurrentVersion = app.Status.CurrentVersion
	manager := new(fakePackageManager)

	response := s.submit("UPDATE", app, oldApp, newAPV(apvNameOf(app), false, nil), manager)

	s.True(response.Allowed)
	s.False(manager.validateCalled)
	s.True(manager.checkCalled)
}

func (s *applicationValidationHandlerSuite) TestVersionChangeIsGatedFromRunningVersionWhileUpdatePending() {
	// v1.0.1 waits for its window while v1.0.0 runs; the engine would leave v1.0.0 for v1.0.2.
	oldApp := newApplication("repo", "pkg", "v1.0.1")
	oldApp.Status.CurrentVersion = &v1alpha1.ApplicationStatusVersion{Version: "v1.0.0"}
	app := newApplication("repo", "pkg", "v1.0.2")
	app.Status = oldApp.Status

	response := s.submitVersions("UPDATE", app, oldApp, new(fakePackageManager),
		patchLimitedAPV(app, "v1.0.0", 1), patchLimitedAPV(app, "v1.0.1", 1), patchLimitedAPV(app, "v1.0.2", 1))

	s.False(response.Allowed)
	s.Contains(response.Result.Message, "incompatible version: current=v1.0.0 target=v1.0.2")
}

func (s *applicationValidationHandlerSuite) TestVersionChangeIsGatedFromRunningVersionPastSpec() {
	// The automatic update moved past spec to v1.0.3, which allows one patch.
	oldApp := newApplication("repo", "pkg", "v1.0.0")
	oldApp.Spec.Update = &v1alpha1.ApplicationUpdate{Mode: "Auto"}
	oldApp.Status.CurrentVersion = &v1alpha1.ApplicationStatusVersion{Version: "v1.0.3"}
	oldApp.Status.Update = &v1alpha1.ApplicationStatusUpdate{AutomaticVersion: "v1.0.3"}
	app := newApplication("repo", "pkg", "v1.0.5")
	app.Spec.Update = oldApp.Spec.Update
	app.Status = oldApp.Status

	response := s.submitVersions("UPDATE", app, oldApp, new(fakePackageManager),
		patchLimitedAPV(app, "v1.0.0", -1), patchLimitedAPV(app, "v1.0.3", 1), patchLimitedAPV(app, "v1.0.5", 1))

	s.False(response.Allowed)
	s.Contains(response.Result.Message, "incompatible version: current=v1.0.3 target=v1.0.5")
}

func (s *applicationValidationHandlerSuite) TestVersionChangeIsGatedFromVersionOnItsWay() {
	// v1.0.3 may be activated already while the status still shows v1.0.2.
	oldApp := newApplication("repo", "pkg", "v1.0.0")
	oldApp.Spec.Update = &v1alpha1.ApplicationUpdate{Mode: "Auto"}
	oldApp.Status.CurrentVersion = &v1alpha1.ApplicationStatusVersion{Version: "v1.0.2"}
	oldApp.Status.Update = &v1alpha1.ApplicationStatusUpdate{AutomaticVersion: "v1.0.3"}
	app := newApplication("repo", "pkg", "v1.0.5")
	app.Spec.Update = oldApp.Spec.Update
	app.Status = oldApp.Status

	response := s.submitVersions("UPDATE", app, oldApp, new(fakePackageManager),
		patchLimitedAPV(app, "v1.0.2", -1), patchLimitedAPV(app, "v1.0.3", 1), patchLimitedAPV(app, "v1.0.5", 1))

	s.False(response.Allowed)
	s.Contains(response.Result.Message, "incompatible version: current=v1.0.3 target=v1.0.5")
}

func (s *applicationValidationHandlerSuite) TestVersionChangeAllowedFromEveryVersionLeft() {
	oldApp := newApplication("repo", "pkg", "v1.0.0")
	oldApp.Spec.Update = &v1alpha1.ApplicationUpdate{Mode: "Auto"}
	oldApp.Status.CurrentVersion = &v1alpha1.ApplicationStatusVersion{Version: "v1.0.3"}
	oldApp.Status.Update = &v1alpha1.ApplicationStatusUpdate{AutomaticVersion: "v1.0.3"}
	app := newApplication("repo", "pkg", "v1.0.4")
	app.Spec.Update = oldApp.Spec.Update
	app.Status = oldApp.Status

	response := s.submitVersions("UPDATE", app, oldApp, new(fakePackageManager),
		patchLimitedAPV(app, "v1.0.0", -1), patchLimitedAPV(app, "v1.0.3", 1), patchLimitedAPV(app, "v1.0.4", 1))

	s.True(response.Allowed)
}

func (s *applicationValidationHandlerSuite) TestVersionChangeIsGatedByRulesInPreviousRepository() {
	// The repository and the version change together; v1.0.0 still runs from the previous repository.
	oldApp := newApplication("old-repo", "pkg", "v1.0.0")
	oldApp.Status.CurrentVersion = &v1alpha1.ApplicationStatusVersion{Version: "v1.0.0"}
	app := newApplication("repo", "pkg", "v1.0.2")
	app.Status = oldApp.Status

	response := s.submitVersions("UPDATE", app, oldApp, new(fakePackageManager),
		patchLimitedAPV(oldApp, "v1.0.0", 1), patchLimitedAPV(app, "v1.0.2", 1))

	s.False(response.Allowed)
	s.Contains(response.Result.Message, "incompatible version: current=v1.0.0 target=v1.0.2")
}

func (s *applicationValidationHandlerSuite) TestVersionChangeIsGatedByUpgradeFromOfTarget() {
	// The step of v1.2.0 allows the next minor, v1.3.0 accepts only v1.2.5 and later.
	oldApp := newApplication("repo", "pkg", "v1.2.0")
	oldApp.Status.CurrentVersion = &v1alpha1.ApplicationStatusVersion{Version: "v1.2.0"}
	app := newApplication("repo", "pkg", "v1.3.0")
	app.Status = oldApp.Status

	response := s.submitVersions("UPDATE", app, oldApp, new(fakePackageManager), upgradeFromAPV(app, ">=1.2.5"))

	s.False(response.Allowed)
	s.Contains(response.Result.Message, "incompatible version: current=v1.2.0 target=v1.3.0")
}

func (s *applicationValidationHandlerSuite) TestVersionChangeToVersionWithInvalidUpgradeFromIsRejected() {
	for _, constraint := range []string{"not a constraint", ">=1.0.0 <", "1.2.3.4", " "} {
		s.Run(constraint, func() {
			// The step of v1.2.3 allows any patch.
			oldApp := newApplication("repo", "pkg", "v1.2.3")
			oldApp.Status.CurrentVersion = &v1alpha1.ApplicationStatusVersion{Version: "v1.2.3"}
			app := newApplication("repo", "pkg", "v1.2.5")
			app.Status = oldApp.Status

			response := s.submitVersions("UPDATE", app, oldApp, new(fakePackageManager), upgradeFromAPV(app, constraint))

			s.False(response.Allowed)
			s.Contains(response.Result.Message, "incompatible version: current=v1.2.3 target=v1.2.5")
		})
	}
}

func (s *applicationValidationHandlerSuite) TestVersionChangeAllowedByUpgradeFromOverStep() {
	// The step of v1.9.0 forbids another major, v2.0.0 accepts v1.9.0.
	oldApp := newApplication("repo", "pkg", "v1.9.0")
	oldApp.Status.CurrentVersion = &v1alpha1.ApplicationStatusVersion{Version: "v1.9.0"}
	app := newApplication("repo", "pkg", "v2.0.0")
	app.Status = oldApp.Status
	manager := new(fakePackageManager)

	response := s.submitVersions("UPDATE", app, oldApp, manager, upgradeFromAPV(app, ">=1.8.0 <2.0.0"))

	s.True(response.Allowed)
	s.True(manager.checkCalled)
}

func (s *applicationValidationHandlerSuite) TestVersionChangeIsGatedByUpgradeFromForEveryVersionLeft() {
	// v1.2.0 runs while the automatic update heads to v1.2.5; v1.3.0 accepts only v1.2.5 and later.
	oldApp := newApplication("repo", "pkg", "v1.2.0")
	oldApp.Spec.Update = &v1alpha1.ApplicationUpdate{Mode: "Auto"}
	oldApp.Status.CurrentVersion = &v1alpha1.ApplicationStatusVersion{Version: "v1.2.0"}
	oldApp.Status.Update = &v1alpha1.ApplicationStatusUpdate{AutomaticVersion: "v1.2.5"}
	app := newApplication("repo", "pkg", "v1.3.0")
	app.Spec.Update = oldApp.Spec.Update
	app.Status = oldApp.Status

	response := s.submitVersions("UPDATE", app, oldApp, new(fakePackageManager), upgradeFromAPV(app, ">=1.2.5"))

	s.False(response.Allowed)
	s.Contains(response.Result.Message, "incompatible version: current=v1.2.0 target=v1.3.0")
}

// upgradeFromAPV publishes the package version the application names, accepting upgrades from the versions the
// constraint matches.
func upgradeFromAPV(app *v1alpha1.Application, constraint string) *v1alpha1.ApplicationPackageVersion {
	apv := newAPV(apvNameOf(app), false, nil)
	apv.Status.PackageMetadata = &v1alpha1.ApplicationPackageVersionStatusMetadata{
		Compatibility: &v1alpha1.PackageVersionCompatibilityRules{
			Upgrade: &v1alpha1.PackageVersionUpgradeRule{From: constraint},
		},
	}

	return apv
}

// patchLimitedAPV publishes a package version that may be upgraded across the given number of patches.
func patchLimitedAPV(app *v1alpha1.Application, version string, patches int32) *v1alpha1.ApplicationPackageVersion {
	apv := newAPV(v1alpha1.MakeApplicationPackageVersionName(app.Spec.PackageRepositoryName, app.Spec.PackageName, version), false, nil)
	apv.Status.PackageMetadata = &v1alpha1.ApplicationPackageVersionStatusMetadata{
		Compatibility: &v1alpha1.PackageVersionCompatibilityRules{
			Upgrade: &v1alpha1.PackageVersionUpgradeRule{Step: v1alpha1.PackageVersionCompatibilityRuleStep{
				Patches: ptr.To(patches),
			}},
		},
	}

	return apv
}

func apvNameOf(app *v1alpha1.Application) string {
	return v1alpha1.MakeApplicationPackageVersionName(app.Spec.PackageRepositoryName, app.Spec.PackageName, app.Spec.PackageVersion)
}

// TestMissingAPVMetadataUsesDefaults verifies admission without optional metadata.
func (s *applicationValidationHandlerSuite) TestMissingAPVMetadataUsesDefaults() {
	for _, operation := range []string{"CREATE", "UPDATE"} {
		s.Run(operation, func() {
			app := newApplication("repo", "pkg", "1.1.0")
			var oldApp *v1alpha1.Application
			if operation == "UPDATE" {
				app.Status.CurrentVersion = &v1alpha1.ApplicationStatusVersion{Version: "1.0.0"}
				oldApp = newApplication("repo", "pkg", "1.0.0")
			}

			apv := newAPV("repo-pkg-1.1.0", false, nil)
			s.Require().Nil(apv.Status.PackageMetadata)
			manager := new(fakePackageManager)

			response := s.submit(operation, app, oldApp, apv, manager)

			s.True(response.Allowed)
			s.True(manager.checkCalled)
			s.Equal(schedule.Constraints{Order: schedule.FunctionalOrder}, manager.gotConstraints)
		})
	}
}

// validate submits an Application update to the admission handler.
// submit submits one admission request, letting a test choose the operation, the
// previously stored object and the APV whose settings schema is published.
func (s *applicationValidationHandlerSuite) submit(
	operation string,
	app, oldApp *v1alpha1.Application,
	apv *v1alpha1.ApplicationPackageVersion,
	manager *fakePackageManager,
) *admissionv1.AdmissionResponse {
	s.T().Helper()

	objs := []client.Object{&v1alpha1.ApplicationPackage{ObjectMeta: metav1.ObjectMeta{Name: app.Spec.PackageName}}}
	if apv != nil {
		objs = append(objs, apv)
	}
	handler := applicationValidationHandler(newFakeClient(s.T(), objs...), manager)

	var old interface{}
	if oldApp != nil {
		old = oldApp
	}

	return callHandler(s.T(), handler, newAdmissionReview(operation, app, old))
}

func (s *applicationValidationHandlerSuite) TestMissingSchemasAreAllowed() {
	app := newApplication("repo", "pkg", "1.0.0")

	apvNilSchemas := newAPV(apvNameOf(app), false, nil)
	s.True(s.submit("CREATE", app, nil, apvNilSchemas, &fakePackageManager{}).Allowed)

	apvEmptySchemas := newAPV(apvNameOf(app), false, nil)
	apvEmptySchemas.Status.PackageSchemas = &v1alpha1.PackageVersionStatusSchemas{}
	s.True(s.submit("CREATE", app, nil, apvEmptySchemas, &fakePackageManager{}).Allowed)
}

func (s *applicationValidationHandlerSuite) TestMissingOrDraftAPVIsRejected() {
	app := newApplication("repo", "pkg", "1.0.0")

	resp := s.submit("CREATE", app, nil, nil, &fakePackageManager{})
	s.False(resp.Allowed)
	s.Contains(resp.Result.Message, "get application package version")

	draftAPV := newAPV(apvNameOf(app), true, nil)
	resp = s.submit("CREATE", app, nil, draftAPV, &fakePackageManager{})
	s.False(resp.Allowed)
	s.Contains(resp.Result.Message, "is draft")
}

func (s *applicationValidationHandlerSuite) TestInvalidRequirementsAreRejected() {
	app := newApplication("repo", "pkg", "1.0.0")
	apv := newAPV(apvNameOf(app), false, &v1alpha1.PackageRequirements{
		Kubernetes: &v1alpha1.VersionConstraint{Constraint: "abc"},
	})

	resp := s.submit("CREATE", app, nil, apv, &fakePackageManager{})
	s.False(resp.Allowed)
	s.Contains(resp.Result.Message, "parse kubernetes requirement")
}

func (s *applicationValidationHandlerSuite) TestManagerRejectionIsPropagated() {
	app := newApplication("repo", "pkg", "1.0.0")
	apv := newAPV(apvNameOf(app), false, nil)
	manager := &fakePackageManager{checkErr: errors.New("dependency cycle")}

	resp := s.submit("CREATE", app, nil, apv, manager)
	s.False(resp.Allowed)
	s.Contains(resp.Result.Message, "dependency cycle")
	s.True(manager.checkCalled)
}

func (s *applicationValidationHandlerSuite) TestDowngradeCompatibility() {
	oldApp := newApplication("repo", "pkg", "1.1.0")
	app := newApplication("repo", "pkg", "1.0.0")

	targetAPV := newAPV(apvNameOf(app), false, nil)
	// Vanished previous version takes downgrade defaults and rejects minor downgrade.
	resp := s.submitVersions("UPDATE", app, oldApp, &fakePackageManager{}, targetAPV)
	s.False(resp.Allowed)
	s.Contains(resp.Result.Message, "incompatible version: current=1.1.0 target=1.0.0")

	// Previous version rules allow minor downgrade when configured.
	prevAPV := newAPV(apvNameOf(oldApp), false, nil)
	prevAPV.Status.PackageMetadata = &v1alpha1.ApplicationPackageVersionStatusMetadata{
		Compatibility: &v1alpha1.PackageVersionCompatibilityRules{
			Downgrade: &v1alpha1.PackageVersionCompatibilityRule{
				Step: v1alpha1.PackageVersionCompatibilityRuleStep{Patches: ptr.To[int32](-1), Minor: ptr.To[int32](1), Major: ptr.To[int32](0)},
			},
		},
	}
	s.True(s.submitVersions("UPDATE", app, oldApp, &fakePackageManager{}, targetAPV, prevAPV).Allowed)
}

func (s *applicationValidationHandlerSuite) TestUpdateWithoutOldObjectErrors() {
	_, err := decodeOldOnUpdate[v1alpha1.Application](&kwhmodel.AdmissionReview{Operation: kwhmodel.OperationUpdate})
	s.Require().Error(err)

	oldApp, err := decodeOldOnUpdate[v1alpha1.Application](&kwhmodel.AdmissionReview{Operation: kwhmodel.OperationCreate})
	s.Require().NoError(err)
	s.Nil(oldApp)
}

// immutableSettingsAPV publishes a settings schema whose storageClass field carries
// x-deckhouse-immutable, the shape the console and the webhook both read.
func immutableSettingsAPV(app *v1alpha1.Application) *v1alpha1.ApplicationPackageVersion {
	apvName := v1alpha1.MakeApplicationPackageVersionName(app.Spec.PackageRepositoryName, app.Spec.PackageName, app.Spec.PackageVersion)
	apv := newAPV(apvName, false, nil)
	apv.Status.PackageSchemas = &v1alpha1.PackageVersionStatusSchemas{
		SettingsSchema: &v1alpha1.PackageSchema{
			OpenAPIV3Schema: &openapi.OpenAPIV3Schema{
				Type: openapi.StringOrArray{"object"},
				Properties: map[string]openapi.OpenAPIV3Schema{
					"storageClass": {
						Type:       openapi.StringOrArray{"string"},
						XImmutable: true,
					},
					// Both marks on one field: the value is frozen, and the controller
					// resolves it from the project when the manifest leaves it empty.
					"grantedClass": {
						Type:       openapi.StringOrArray{"string"},
						XGrant:     "storageclasses",
						XImmutable: true,
					},
					"replicas": {Type: openapi.StringOrArray{"integer"}},
				},
			},
		},
	}

	return apv
}

// TestImmutableSettingsFieldCannotChangeOnUpdate is the end-to-end check for
// extractOldApplication → validateAppSettings → checkImmutableSettings.
func (s *applicationValidationHandlerSuite) TestImmutableSettingsFieldCannotChangeOnUpdate() {
	tests := []struct {
		name         string
		operation    string
		newSettings  map[string]any
		oldSettings  map[string]any
		oldApplied   map[string]any
		neverApplied bool
		wantAllowed  bool
		wantMessage  string
	}{
		{
			name:        "UPDATE changing the immutable field is rejected",
			operation:   "UPDATE",
			newSettings: map[string]any{"storageClass": "slow"},
			oldSettings: map[string]any{"storageClass": "fast"},
			wantMessage: "storageClass",
		},
		{
			name:        "UPDATE keeping the immutable field is allowed",
			operation:   "UPDATE",
			newSettings: map[string]any{"storageClass": "fast"},
			oldSettings: map[string]any{"storageClass": "fast"},
			wantAllowed: true,
		},
		{
			name:        "UPDATE changing another field is allowed",
			operation:   "UPDATE",
			newSettings: map[string]any{"storageClass": "fast", "replicas": float64(3)},
			oldSettings: map[string]any{"storageClass": "fast", "replicas": float64(1)},
			wantAllowed: true,
		},
		{
			name:        "CREATE may set the immutable field",
			operation:   "CREATE",
			newSettings: map[string]any{"storageClass": "fast"},
			wantAllowed: true,
		},
		{
			// The manifest never named the field, so spec.settings alone would read it
			// as "never set" and take any value the update offers.
			name:        "UPDATE overriding a value only the release knows is rejected",
			operation:   "UPDATE",
			newSettings: map[string]any{"storageClass": "slow"},
			oldSettings: map[string]any{},
			oldApplied:  map[string]any{"storageClass": "fast"},
			wantMessage: "storageClass",
		},
		{
			name:        "UPDATE leaving a granted field to the project is allowed",
			operation:   "UPDATE",
			newSettings: map[string]any{"replicas": float64(3)},
			oldSettings: map[string]any{"replicas": float64(1)},
			oldApplied:  map[string]any{"grantedClass": "fast-ssd", "replicas": float64(1)},
			wantAllowed: true,
		},
		{
			// The manifest chose the class itself, so dropping the key deletes a value
			// the user picked — the project default that replaces it is a new value.
			name:        "UPDATE deleting an explicitly granted field is rejected",
			operation:   "UPDATE",
			newSettings: map[string]any{"replicas": float64(3)},
			oldSettings: map[string]any{"grantedClass": "fast-ssd"},
			oldApplied:  map[string]any{"grantedClass": "fast-ssd"},
			wantMessage: "grantedClass",
		},
		{
			// Both manifests leave the choice to the project in the same words, so the
			// resolved value behind them is the controller's business, not a change.
			name:        "UPDATE keeping a granted field empty is allowed",
			operation:   "UPDATE",
			newSettings: map[string]any{"grantedClass": "", "replicas": float64(3)},
			oldSettings: map[string]any{"grantedClass": "", "replicas": float64(1)},
			oldApplied:  map[string]any{"grantedClass": "fast-ssd", "replicas": float64(1)},
			wantAllowed: true,
		},
		{
			name:        "UPDATE overriding the granted field is rejected",
			operation:   "UPDATE",
			newSettings: map[string]any{"grantedClass": "cheap-hdd"},
			oldSettings: map[string]any{},
			oldApplied:  map[string]any{"grantedClass": "fast-ssd"},
			wantMessage: "grantedClass",
		},
		{
			// Activated (status.currentVersion is written at activation) but its first
			// run never succeeded, so nothing is frozen: an install wedged by a typo in
			// its immutable field can still be corrected in place.
			name:         "UPDATE of an activated application that never applied may change the immutable field",
			operation:    "UPDATE",
			newSettings:  map[string]any{"storageClass": "slow"},
			oldSettings:  map[string]any{"storageClass": "fast"},
			neverApplied: true,
			wantAllowed:  true,
		},
	}

	for _, tt := range tests {
		s.Run(tt.name, func() {
			app := newApplication("repo", "pkg", "1.0.0")
			app.Spec.Settings = v1alpha1.MakeMappedFields(tt.newSettings)

			var oldApp *v1alpha1.Application
			if tt.oldSettings != nil {
				oldApp = newApplication("repo", "pkg", "1.0.0")
				oldApp.Spec.Settings = v1alpha1.MakeMappedFields(tt.oldSettings)
				oldApp.Status.CurrentVersion = &v1alpha1.ApplicationStatusVersion{Version: "1.0.0"}
			}

			// The checkpoint is what marks the install as applied, and so as holding the
			// values an immutable field is frozen at; by default the old manifest's.
			applied := tt.oldApplied
			if applied == nil && !tt.neverApplied {
				applied = tt.oldSettings
			}

			if oldApp != nil && applied != nil {
				raw, err := json.Marshal(applied)
				s.Require().NoError(err)
				oldApp.Status.LastAppliedConfiguration = runtime.RawExtension{Raw: raw}
			}

			response := s.submit(tt.operation, app, oldApp, immutableSettingsAPV(app), &fakePackageManager{})

			s.Require().Equal(tt.wantAllowed, response.Allowed)
			if tt.wantAllowed {
				return
			}

			s.Require().NotNil(response.Result)
			s.Contains(response.Result.Message, tt.wantMessage)
			// The denial is the only feedback kubectl prints, so it must name the object.
			s.Contains(response.Result.Message, "my-app")
		})
	}
}

// renamedSettingsAPV publishes version 2 settings with the immutable, required field b, which
// version 1 named a; with convert false it publishes the version 1 schema and no conversions.
func renamedSettingsAPV(app *v1alpha1.Application, version string, convert bool) *v1alpha1.ApplicationPackageVersion {
	apv := newAPV(v1alpha1.MakeApplicationPackageVersionName(app.Spec.PackageRepositoryName, app.Spec.PackageName, version), false, nil)

	field := "a"
	if convert {
		field = "b"
	}

	apv.Status.PackageSchemas = &v1alpha1.PackageVersionStatusSchemas{
		SettingsSchema: &v1alpha1.PackageSchema{
			OpenAPIV3Schema: &openapi.OpenAPIV3Schema{
				Type:       openapi.StringOrArray{"object"},
				Required:   []string{field},
				Properties: map[string]openapi.OpenAPIV3Schema{field: {Type: openapi.StringOrArray{"string"}, XImmutable: true}},
			},
		},
	}

	if convert {
		apv.Status.PackageSchemas.SettingsConversions = []v1alpha1.PackageSettingsConversion{
			{Version: 2, Expr: []string{".b = .a", "del(.a)"}},
		}
	}

	return apv
}

// versionedApplication is an Application at package version with settings written for settingsVersion.
func versionedApplication(version string, settingsVersion int, settings map[string]any) *v1alpha1.Application {
	app := newApplication("repo", "pkg", version)
	app.Spec.SettingsVersion = settingsVersion
	app.Spec.Settings = v1alpha1.MakeMappedFields(settings)

	return app
}

// applied marks app as run at currentVersion with the effective settings.
func (s *applicationValidationHandlerSuite) applied(app *v1alpha1.Application, currentVersion string, settings map[string]any) {
	s.T().Helper()

	raw, err := json.Marshal(settings)
	s.Require().NoError(err)

	app.Status.CurrentVersion = &v1alpha1.ApplicationStatusVersion{Version: currentVersion}
	app.Status.LastAppliedConfiguration = runtime.RawExtension{Raw: raw}
}

// submitVersions submits one admission request with every package version in apvs present.
func (s *applicationValidationHandlerSuite) submitVersions(operation string, app, oldApp *v1alpha1.Application, manager *fakePackageManager, apvs ...*v1alpha1.ApplicationPackageVersion) *admissionv1.AdmissionResponse {
	s.T().Helper()

	objs := []client.Object{&v1alpha1.ApplicationPackage{ObjectMeta: metav1.ObjectMeta{Name: app.Spec.PackageName}}}
	for _, apv := range apvs {
		objs = append(objs, apv)
	}

	var old interface{}
	if oldApp != nil {
		old = oldApp
	}

	handler := applicationValidationHandler(newFakeClient(s.T(), objs...), manager)

	return callHandler(s.T(), handler, newAdmissionReview(operation, app, old))
}

func (s *applicationValidationHandlerSuite) TestOlderSettingsVersionIsConvertedBeforeValidation() {
	app := versionedApplication("1.0.0", 1, map[string]any{"a": "fast"})

	response := s.submitVersions("CREATE", app, nil, &fakePackageManager{}, renamedSettingsAPV(app, "1.0.0", true))

	s.True(response.Allowed, "version 1 settings convert to the required version 2 field")
}

func (s *applicationValidationHandlerSuite) TestUnversionedSettingsWarn() {
	// written before spec.settingsVersion existed (the CRD requires it for new writes)
	oldApp := versionedApplication("1.0.0", 0, map[string]any{"a": "slow"})
	app := versionedApplication("1.0.0", 0, map[string]any{"a": "fast"})

	response := s.submitVersions("UPDATE", app, oldApp, &fakePackageManager{}, renamedSettingsAPV(app, "1.0.0", false))

	s.Require().True(response.Allowed)
	s.Equal([]string{"spec.settingsVersion is not set, spec.settings are read as version 1: set it, the latest version is 1"}, response.Warnings)
}

func (s *applicationValidationHandlerSuite) TestObsoleteSettingsVersionWarns() {
	app := versionedApplication("1.0.0", 1, map[string]any{"a": "fast"})

	response := s.submitVersions("CREATE", app, nil, &fakePackageManager{}, renamedSettingsAPV(app, "1.0.0", true))

	s.Require().True(response.Allowed)
	s.Equal([]string{"spec.settingsVersion=1 is obsolete. Please migrate spec.settings to the latest version 2"}, response.Warnings)
}

func (s *applicationValidationHandlerSuite) TestLatestSettingsVersionDoesNotWarn() {
	app := versionedApplication("1.0.0", 2, map[string]any{"b": "fast"})

	response := s.submitVersions("CREATE", app, nil, &fakePackageManager{}, renamedSettingsAPV(app, "1.0.0", true))

	s.Require().True(response.Allowed)
	s.Empty(response.Warnings)
}

func (s *applicationValidationHandlerSuite) TestLatestSettingsVersionIsNotConverted() {
	app := versionedApplication("1.0.0", 2, map[string]any{"a": "fast"})

	response := s.submitVersions("CREATE", app, nil, &fakePackageManager{}, renamedSettingsAPV(app, "1.0.0", true))

	s.False(response.Allowed, "version 2 settings must carry the version 2 field")
}

func (s *applicationValidationHandlerSuite) TestSettingsVersionBeyondTheChainIsRejected() {
	app := versionedApplication("1.0.0", 3, map[string]any{"b": "fast"})

	response := s.submitVersions("CREATE", app, nil, &fakePackageManager{}, renamedSettingsAPV(app, "1.0.0", true))

	s.Require().False(response.Allowed)
	s.Contains(response.Result.Message, "settings version 3 is not supported, the latest is 2")
}

func (s *applicationValidationHandlerSuite) TestSettingsVersionOfPackageWithoutConversionsIsOne() {
	app := versionedApplication("1.0.0", 2, map[string]any{"a": "fast"})

	response := s.submitVersions("CREATE", app, nil, &fakePackageManager{}, renamedSettingsAPV(app, "1.0.0", false))

	s.Require().False(response.Allowed)
	s.Contains(response.Result.Message, "the latest is 1")
}

func (s *applicationValidationHandlerSuite) TestInstalledVersionIsValidatedOnlyByManagerAtSettingsVersion() {
	// version 2 settings in the version 1 shape fail the published schema, so only the manager decides
	oldApp := versionedApplication("1.0.0", 2, map[string]any{"a": "slow"})
	app := versionedApplication("1.0.0", 2, map[string]any{"a": "fast"})
	app.Status.CurrentVersion = &v1alpha1.ApplicationStatusVersion{Version: "1.0.0"}
	oldApp.Status.CurrentVersion = app.Status.CurrentVersion
	manager := &fakePackageManager{validateResult: settingscheck.Result{Valid: true}}

	response := s.submitVersions("UPDATE", app, oldApp, manager, renamedSettingsAPV(app, "1.0.0", true))

	s.True(response.Allowed)
	s.True(manager.validateCalled)
	s.Equal(2, manager.validateVersion)
}

func (s *applicationValidationHandlerSuite) TestUnchangedSettingsSkipValidationWhilePendingUpdateWaits() {
	oldApp := versionedApplication("1.1.0", 2, map[string]any{"b": "fast"})
	oldApp.Status.CurrentVersion = &v1alpha1.ApplicationStatusVersion{Version: "1.0.0"}

	// apply-now (annotation edit) without changing spec.settings or spec.settingsVersion
	newApp := oldApp.DeepCopy()
	newApp.Annotations = map[string]string{v1alpha1.PackageAnnotationApplyNow: "1.1.0"}

	runningAPV := renamedSettingsAPV(oldApp, "1.0.0", false)
	targetAPV := renamedSettingsAPV(oldApp, "1.1.0", true)
	manager := &fakePackageManager{
		validateResult: settingscheck.Result{Valid: false, Message: "must not be called"},
	}

	response := s.submitVersions("UPDATE", newApp, oldApp, manager, runningAPV, targetAPV)

	s.True(response.Allowed)
	s.False(manager.validateCalled)
	s.Empty(response.Warnings)

	// Changing settings without changing packageVersion still validates against running 1.0.0
	editedApp := oldApp.DeepCopy()
	editedApp.Spec.Settings = v1alpha1.MakeMappedFields(map[string]any{"b": "slow"})
	response = s.submitVersions("UPDATE", editedApp, oldApp, manager, runningAPV, targetAPV)

	s.False(response.Allowed)
	s.Contains(response.Result.Message, "settings version 2 is not supported, the latest is 1")
}

func (s *applicationValidationHandlerSuite) TestVersionChangeValidatesUnchangedSettings() {
	oldApp := versionedApplication("1.0.0", 1, map[string]any{"a": "fast"})
	oldApp.Status.CurrentVersion = &v1alpha1.ApplicationStatusVersion{Version: "1.0.0"}

	newApp := oldApp.DeepCopy()
	newApp.Spec.PackageVersion = "1.1.0"

	runningAPV := renamedSettingsAPV(oldApp, "1.0.0", false)
	// 1.1.0 requires field "b" without a conversion from version 1
	targetAPV := renamedSettingsAPV(newApp, "1.1.0", false)
	targetAPV.Status.PackageSchemas.SettingsSchema = &v1alpha1.PackageSchema{OpenAPIV3Schema: v2SettingsSchema()}

	response := s.submitVersions("UPDATE", newApp, oldApp, &fakePackageManager{}, runningAPV, targetAPV)

	s.False(response.Allowed)
}

func (s *applicationValidationHandlerSuite) TestImmutableFieldIsComparedAcrossSettingsVersions() {
	tests := []struct {
		name            string
		settingsVersion int
		settings        map[string]any
		wantAllowed     bool
	}{
		{name: "raising the version and changing the field is rejected", settingsVersion: 2, settings: map[string]any{"b": "slow"}},
		{name: "raising the version and keeping the field is allowed", settingsVersion: 2, settings: map[string]any{"b": "fast"}, wantAllowed: true},
		{name: "changing the field at the older version is rejected", settingsVersion: 1, settings: map[string]any{"a": "slow"}},
	}

	for _, tt := range tests {
		s.Run(tt.name, func() {
			oldApp := versionedApplication("1.0.0", 1, map[string]any{"a": "fast"})
			s.applied(oldApp, "1.0.0", map[string]any{"b": "fast"})

			app := versionedApplication("1.0.0", tt.settingsVersion, tt.settings)
			app.Status = oldApp.Status

			response := s.submitVersions("UPDATE", app, oldApp, &fakePackageManager{validateResult: settingscheck.Result{Valid: true}},
				renamedSettingsAPV(app, "1.0.0", true))

			s.Require().Equal(tt.wantAllowed, response.Allowed)
			if !tt.wantAllowed {
				s.Contains(response.Result.Message, "b")
			}
		})
	}
}

// TestImmutableFieldAfterActivation uses the previous checkpoint until the new revision runs.
func (s *applicationValidationHandlerSuite) TestImmutableFieldAfterActivation() {
	oldApp := versionedApplication("1.1.0", 1, map[string]any{"a": "fast"})
	s.applied(oldApp, "1.1.0", map[string]any{"a": "fast"})
	oldApp.Status.LastAppliedConfigurationVersion = 1

	app := versionedApplication("1.1.0", 2, map[string]any{"b": "fast"})
	app.Status = oldApp.Status
	manager := &fakePackageManager{validateResult: settingscheck.Result{Valid: true}}
	response := s.submitVersions("UPDATE", app, oldApp, manager, renamedSettingsAPV(app, "1.1.0", true))
	s.True(response.Allowed, "the renamed field retains its applied value")

	app.Spec.Settings = v1alpha1.MakeMappedFields(map[string]any{"b": "slow"})
	response = s.submitVersions("UPDATE", app, oldApp, manager, renamedSettingsAPV(app, "1.1.0", true))
	s.False(response.Allowed, "renaming the field must preserve immutability")
}

func (s *applicationValidationHandlerSuite) TestImmutableFieldIsComparedAcrossPackageVersions() {
	tests := []struct {
		name        string
		settings    map[string]any
		wantAllowed bool
	}{
		{name: "changing the converted field is rejected", settings: map[string]any{"b": "slow"}},
		{name: "keeping the converted field is allowed", settings: map[string]any{"b": "fast"}, wantAllowed: true},
	}

	for _, tt := range tests {
		s.Run(tt.name, func() {
			// 1.0.0 has a single settings version, so its checkpoint holds the version 1 field
			oldApp := versionedApplication("1.0.0", 1, map[string]any{"a": "fast"})
			s.applied(oldApp, "1.0.0", map[string]any{"a": "fast"})

			app := versionedApplication("1.1.0", 2, tt.settings)
			app.Status = oldApp.Status

			response := s.submitVersions("UPDATE", app, oldApp, &fakePackageManager{},
				renamedSettingsAPV(app, "1.0.0", false), renamedSettingsAPV(app, "1.1.0", true))

			s.Require().Equal(tt.wantAllowed, response.Allowed)
		})
	}
}

func (s *applicationValidationHandlerSuite) TestImmutableFieldIsSkippedAfterSettingsSchemaDowngrade() {
	// 1.1.0 version 2 rewrites the value of the immutable field a; the spec already names 1.0.0,
	// which knows only version 1, while 1.1.0 still runs: its checkpoint cannot be converted back
	oldApp := versionedApplication("1.0.0", 1, map[string]any{"a": "fast"})
	s.applied(oldApp, "1.1.0", map[string]any{"a": "fast-v2"})

	app := versionedApplication("1.0.0", 1, map[string]any{"a": "fast"})
	app.Status = oldApp.Status

	rewriting := renamedSettingsAPV(app, "1.1.0", false)
	rewriting.Status.PackageSchemas.SettingsConversions = []v1alpha1.PackageSettingsConversion{
		{Version: 2, Expr: []string{`.a = .a + "-v2"`}},
	}

	// a settings-only edit is admitted against the running 1.1.0, whose engine accepts it
	manager := &fakePackageManager{validateResult: settingscheck.Result{Valid: true}}
	response := s.submitVersions("UPDATE", app, oldApp, manager,
		renamedSettingsAPV(app, "1.0.0", false), rewriting)

	s.True(response.Allowed, "a version 2 value compared with a version 1 one would read as a change")
}

func (s *applicationValidationHandlerSuite) TestImmutableFieldFindsTheCurrentVersionInThePreviousRepository() {
	// one edit moves the application to another repository and version: the running version's
	// package version is the previous repository's
	oldApp := versionedApplication("1.0.0", 1, map[string]any{"a": "fast"})
	oldApp.Spec.PackageRepositoryName = "previous"
	s.applied(oldApp, "1.0.0", map[string]any{"a": "fast"})

	app := versionedApplication("1.1.0", 2, map[string]any{"b": "slow"})
	app.Status = oldApp.Status

	response := s.submitVersions("UPDATE", app, oldApp, &fakePackageManager{},
		renamedSettingsAPV(oldApp, "1.0.0", false), renamedSettingsAPV(app, "1.1.0", true))

	s.Require().False(response.Allowed)
	s.Contains(response.Result.Message, "b")
}

// confirmedDeletion is the message the running version asks to confirm deletion with.
const confirmedDeletion = "Deleting the application destroys its data."

// TestDeleteRequiresConfirmation verifies a running application whose version asks for confirmation is not deleted.
func (s *applicationValidationHandlerSuite) TestDeleteRequiresConfirmation() {
	app := runningApplication()

	response := s.submitDelete(app, "admin", true)

	s.False(response.Allowed)
	s.Contains(response.Result.Message, confirmedDeletion)
	s.Contains(response.Result.Message, v1alpha1.PackageAnnotationAllowDisabling)
}

// TestDeleteWithAllowDisablingAnnotationIsAllowed verifies the annotation confirms the deletion.
func (s *applicationValidationHandlerSuite) TestDeleteWithAllowDisablingAnnotationIsAllowed() {
	app := runningApplication()
	app.Annotations = map[string]string{v1alpha1.PackageAnnotationAllowDisabling: "true"}

	s.True(s.submitDelete(app, "admin", true).Allowed)
}

// TestDeleteWithoutConfirmationIsAllowed verifies a version that asks for nothing does not guard the deletion.
func (s *applicationValidationHandlerSuite) TestDeleteWithoutConfirmationIsAllowed() {
	app := runningApplication()

	s.True(s.submitDelete(app, "admin", false).Allowed)
}

// TestDeleteOfNeverRunApplicationIsAllowed verifies an application with no running version is deleted freely.
func (s *applicationValidationHandlerSuite) TestDeleteOfNeverRunApplicationIsAllowed() {
	app := runningApplication()
	app.Status.CurrentVersion = nil

	s.True(s.submitDelete(app, "admin", false).Allowed)
}

// TestDeleteByNamespaceTeardownIsAllowed verifies deleting the namespace is not blocked by its applications.
func (s *applicationValidationHandlerSuite) TestDeleteByNamespaceTeardownIsAllowed() {
	app := runningApplication()

	s.True(s.submitDelete(app, namespaceControllerServiceAccount, true).Allowed)
}

// TestDeleteByDeckhouseIsAllowed verifies the controller deletes applications without confirmation.
func (s *applicationValidationHandlerSuite) TestDeleteByDeckhouseIsAllowed() {
	app := runningApplication()

	s.True(s.submitDelete(app, deckhouseServiceAccount, true).Allowed)
}

// runningApplication is an application running the version its spec names.
func runningApplication() *v1alpha1.Application {
	app := newApplication("repo", "pkg", "v1.0.0")
	app.Status.CurrentVersion = &v1alpha1.ApplicationStatusVersion{Version: "v1.0.0"}

	return app
}

// submitDelete submits a DELETE with the confirmation policy of the active instance.
func (s *applicationValidationHandlerSuite) submitDelete(app *v1alpha1.Application, user string, required bool) *admissionv1.AdmissionResponse {
	s.T().Helper()

	manager := &fakePackageManager{}
	if required {
		manager.disableName = app.Namespace + "." + app.Name
	}

	review := newAdmissionReview("DELETE", nil, app)
	review.Request.UserInfo.Username = user

	return callHandler(s.T(), applicationValidationHandler(newFakeClient(s.T()), manager), review)
}

// TestDeleteWithoutActiveRevision ignores a published confirmation even with a persisted installed version.
func (s *applicationValidationHandlerSuite) TestDeleteWithoutActiveRevision() {
	app := runningApplication()
	apv := newAPV(v1alpha1.MakeApplicationPackageVersionName(app.Spec.PackageRepositoryName, app.Spec.PackageName, app.InstalledVersion()), false, nil)
	apv.Status.PackageMetadata = &v1alpha1.ApplicationPackageVersionStatusMetadata{
		DisableOptions: &v1alpha1.PackageDisableOptions{Confirmation: true},
	}
	handler := applicationValidationHandler(newFakeClient(s.T(), apv), &fakePackageManager{})
	review := newAdmissionReview("DELETE", nil, app)
	review.Request.UserInfo.Username = "admin"

	s.True(callHandler(s.T(), handler, review).Allowed)
}
