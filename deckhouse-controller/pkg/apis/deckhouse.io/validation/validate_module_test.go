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
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/suite"
	admissionv1 "k8s.io/api/admission/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/deckhouse/module-sdk/pkg/settingscheck"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/schedule"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1beta1"
)

type moduleValidationHandlerSuite struct {
	suite.Suite
	handler http.Handler
	module  *v1alpha1.Module
}

func TestModuleValidationHandler(t *testing.T) {
	suite.Run(t, new(moduleValidationHandlerSuite))
}

func (s *moduleValidationHandlerSuite) SetupTest() {
	s.handler = moduleValidationHandler()
	s.module = &v1alpha1.Module{ObjectMeta: metav1.ObjectMeta{Name: "test-module"}}
}

func (s *moduleValidationHandlerSuite) submit(op, username string) *admissionv1.AdmissionResponse {
	s.T().Helper()

	var obj, oldObj *v1alpha1.Module
	if op == "DELETE" {
		oldObj = s.module
	} else {
		obj = s.module
	}

	review := &admissionv1.AdmissionReview{
		TypeMeta: metav1.TypeMeta{APIVersion: "admission.k8s.io/v1", Kind: "AdmissionReview"},
		Request: &admissionv1.AdmissionRequest{
			UID:       "test-uid",
			Operation: admissionv1.Operation(op),
			UserInfo:  authenticationv1.UserInfo{Username: username},
		},
	}
	if obj != nil {
		raw, _ := json.Marshal(obj)
		review.Request.Object = runtime.RawExtension{Raw: raw}
	}
	if oldObj != nil {
		raw, _ := json.Marshal(oldObj)
		review.Request.OldObject = runtime.RawExtension{Raw: raw}
	}

	return callHandler(s.T(), s.handler, review)
}

func (s *moduleValidationHandlerSuite) TestDeckhouseServiceAccountAllowed() {
	s.True(s.submit("CREATE", deckhouseServiceAccount).Allowed)
	s.True(s.submit("UPDATE", deckhouseServiceAccount).Allowed)
}

func (s *moduleValidationHandlerSuite) TestOtherUsersForbidden() {
	for _, tc := range []struct {
		op, user string
	}{
		{"UPDATE", "system:serviceaccount:default:some-user"},
		{"CREATE", ""},
		{"DELETE", "kubernetes-admin"},
	} {
		resp := s.submit(tc.op, tc.user)
		s.False(resp.Allowed)
		s.Require().NotNil(resp.Result)
		s.Contains(resp.Result.Message, "manual Module change is forbidden")
	}
}

type moduleValidationHandlerV2Suite struct {
	suite.Suite
}

func TestModuleValidationHandlerV2(t *testing.T) {
	suite.Run(t, new(moduleValidationHandlerV2Suite))
}

const v2User = "kubernetes-admin"

func (s *moduleValidationHandlerV2Suite) submit(
	op string,
	mod, oldMod *v1beta1.Module,
	manager *fakeModulePackageManager,
	allowExperimental bool,
	objs ...client.Object,
) *admissionv1.AdmissionResponse {
	s.T().Helper()

	cli, metricStorage, settings := newTestDepsV2(s.T(), allowExperimental, objs...)
	handler := moduleValidationHandlerV2(cli, manager, metricStorage, settings)

	var newObj, prev any
	if mod != nil {
		newObj = mod
	}
	if oldMod != nil {
		prev = oldMod
	}

	review := newAdmissionReview(op, newObj, prev)
	review.Request.UserInfo = authenticationv1.UserInfo{Username: v2User}

	return callHandler(s.T(), handler, review)
}

func (s *moduleValidationHandlerV2Suite) mpvAt(version, upgradeFrom string) *v1alpha1.ModulePackageVersion {
	mpv := newMPV(nil, nil)
	mpv.Name = v1alpha1.MakeModulePackageVersionName(v2Repository, v2ModuleName, version)
	if upgradeFrom != "" {
		mpv.Status.PackageMetadata = &v1alpha1.ModulePackageVersionStatusMetadata{
			Compatibility: &v1alpha1.PackageVersionCompatibilityRules{
				Upgrade: &v1alpha1.PackageVersionUpgradeRule{From: upgradeFrom},
			},
		}
	}
	return mpv
}

func (s *moduleValidationHandlerV2Suite) moduleWith(
	base *v1beta1.Module,
	enabled *bool,
	settings map[string]any,
	annotations map[string]string,
) *v1beta1.Module {
	m := base.DeepCopy()
	m.Spec.Enabled = enabled
	m.Annotations = annotations
	if settings != nil {
		m.Spec.SettingsVersion = 1
		m.Spec.Settings = v1alpha1.MakeMappedFields(settings)
	}
	return m
}

func (s *moduleValidationHandlerV2Suite) TestMissingDraftAndConnect() {
	resp := s.submit("CREATE", newModuleV2(false), nil, &fakeModulePackageManager{}, false)
	assertResponse(s.T(), resp, false, "not found")

	draft := newMPV(nil, nil)
	draft.Labels = map[string]string{v1alpha1.PackageLabelDraft: "true"}
	resp = s.submit("CREATE", newModuleV2(false), nil, &fakeModulePackageManager{}, false, draft)
	assertResponse(s.T(), resp, false, "is draft")

	resp = s.submit("CONNECT", newModuleV2(false), nil, &fakeModulePackageManager{}, false)
	assertResponse(s.T(), resp, false, "not applicable")
}

func (s *moduleValidationHandlerV2Suite) TestVersionChangeCheckedAgainstTarget() {
	upgraded := newModuleV2(false)
	upgraded.Spec.PackageVersion = "v1.3.0"

	resp := s.submit("UPDATE", upgraded, newModuleV2(false), &fakeModulePackageManager{}, false, newMPV(nil, nil))
	assertResponse(s.T(), resp, false, v1alpha1.MakeModulePackageVersionName(v2Repository, v2ModuleName, "v1.3.0"))
}

func (s *moduleValidationHandlerV2Suite) TestAutomaticVersionCheckedAgainstRunning() {
	const automatic = "v1.3.0"
	mpv := newMPV(nil, v2SettingsSchema())
	mpv.Name = v1alpha1.MakeModulePackageVersionName(v2Repository, v2ModuleName, automatic)

	module := newModuleV2(false)
	module.Status.CurrentVersion = &v1beta1.ModuleStatusVersion{Version: automatic}
	module.Status.Update = &v1beta1.ModuleStatusUpdate{AutomaticVersion: automatic}

	manager := &fakeModulePackageManager{validateResult: settingscheck.Result{Valid: true}}
	req := s.moduleWith(module, nil, map[string]any{"replicas": "2"}, nil)

	resp := s.submit("UPDATE", req, module, manager, false, mpv)
	assertResponse(s.T(), resp, true, "")
	s.True(manager.validateCalled, "the automatic version is installed, so its object validates the settings")
}

func (s *moduleValidationHandlerV2Suite) TestPendingUpdateWarnings() {
	const pending = "v1.3.0"
	pendingMPV := newMPV(nil, v2SettingsSchema())
	pendingMPV.Name = v1alpha1.MakeModulePackageVersionName(v2Repository, v2ModuleName, pending)

	module := newModuleV2(true)
	module.Status.Update = &v1beta1.ModuleStatusUpdate{AutomaticVersion: pending}

	// Settings rejected by pending version are admitted with a warning.
	mgr := &fakeModulePackageManager{validateResult: settingscheck.Result{Valid: true}}
	req := s.moduleWith(module, nil, map[string]any{"storageClass": "fast"}, nil)
	resp := s.submit("UPDATE", req, module, mgr, false, newMPV(nil, nil), pendingMPV)
	assertResponse(s.T(), resp, true, "")
	s.True(mgr.validateCalled)
	s.Require().Len(resp.Warnings, 1)
	s.Contains(resp.Warnings[0], "spec.settings will block the update to v1.3.0")

	// Settings accepted by both versions produce no warnings.
	mgr = &fakeModulePackageManager{validateResult: settingscheck.Result{Valid: true}}
	req = s.moduleWith(module, nil, map[string]any{"replicas": "2"}, nil)
	resp = s.submit("UPDATE", req, module, mgr, false, newMPV(nil, nil), pendingMPV)
	assertResponse(s.T(), resp, true, "")
	s.Empty(resp.Warnings)

	// Settings rejected by running version are rejected.
	mgr = &fakeModulePackageManager{validateResult: settingscheck.Result{Valid: false, Message: "replicas out of range"}}
	resp = s.submit("UPDATE", req, module, mgr, false, newMPV(nil, nil), pendingMPV)
	assertResponse(s.T(), resp, false, "replicas out of range")
}

func (s *moduleValidationHandlerV2Suite) TestCompatibility() {
	modAt := func(specVer, currentVer, automaticVer string) *v1beta1.Module {
		m := newModuleV2(currentVer != "")
		m.Spec.PackageVersion = specVer
		if currentVer != "" {
			m.Status.CurrentVersion = &v1beta1.ModuleStatusVersion{Version: currentVer}
		}
		if automaticVer != "" {
			m.Status.Update = &v1beta1.ModuleStatusUpdate{AutomaticVersion: automaticVer}
		}
		return m
	}

	// Next minor is allowed.
	resp := s.submit("UPDATE", modAt("v1.3.0", "v1.2.0", ""), modAt("v1.2.0", "v1.2.0", ""),
		&fakeModulePackageManager{}, false, s.mpvAt("v1.2.0", ""), s.mpvAt("v1.3.0", ""))
	assertResponse(s.T(), resp, true, "")

	// Jump of two minors is rejected by default step.
	resp = s.submit("UPDATE", modAt("v1.4.0", "v1.2.0", ""), modAt("v1.2.0", "v1.2.0", ""),
		&fakeModulePackageManager{}, false, s.mpvAt("v1.2.0", ""), s.mpvAt("v1.4.0", ""))
	assertResponse(s.T(), resp, false, "incompatible version")

	// upgrade.from of the target accepts the jump.
	resp = s.submit("UPDATE", modAt("v1.4.0", "v1.2.0", ""), modAt("v1.2.0", "v1.2.0", ""),
		&fakeModulePackageManager{}, false, s.mpvAt("v1.2.0", ""), s.mpvAt("v1.4.0", ">=1.2.0"))
	assertResponse(s.T(), resp, true, "")

	// Minor downgrade is rejected.
	resp = s.submit("UPDATE", modAt("v1.1.0", "v1.2.0", ""), modAt("v1.2.0", "v1.2.0", ""),
		&fakeModulePackageManager{}, false, s.mpvAt("v1.2.0", ""), s.mpvAt("v1.1.0", ""))
	assertResponse(s.T(), resp, false, "incompatible version")

	// Version on its way (previous spec) is left too.
	resp = s.submit("UPDATE", modAt("v1.3.0", "v1.1.0", ""), modAt("v1.2.0", "v1.1.0", ""),
		&fakeModulePackageManager{}, false, s.mpvAt("v1.1.0", ""), s.mpvAt("v1.2.0", ""), s.mpvAt("v1.3.0", ""))
	assertResponse(s.T(), resp, false, "current=v1.1.0 target=v1.3.0")

	// Spec below automatic version moves nothing.
	resp = s.submit("UPDATE", modAt("v1.2.0", "v1.3.0", "v1.3.0"), modAt("v1.1.0", "v1.3.0", "v1.3.0"),
		&fakeModulePackageManager{validateResult: settingscheck.Result{Valid: true}}, false, s.mpvAt("v1.2.0", ""), s.mpvAt("v1.3.0", ""))
	assertResponse(s.T(), resp, true, "")
}

func (s *moduleValidationHandlerV2Suite) TestSettingsConversionsAndSchema() {
	mpvWithConv := withConversions(newMPV(nil, v2SettingsSchema()), renameCountConversion)
	mpvPlain := newMPV(nil, v2SettingsSchema())

	// Not installed: older settings converted + obsolete warning.
	req := s.moduleWith(newModuleV2(false), nil, map[string]any{"count": "2"}, nil)
	resp := s.submit("CREATE", req, nil, &fakeModulePackageManager{}, false, mpvWithConv)
	assertResponse(s.T(), resp, true, "")
	s.Equal([]string{"spec.settingsVersion=1 is obsolete. Please migrate spec.settings to the latest version 2"}, resp.Warnings)

	// Latest settingsVersion does not warn.
	req = s.moduleWith(newModuleV2(false), nil, map[string]any{"replicas": "2"}, nil)
	req.Spec.SettingsVersion = 2
	resp = s.submit("CREATE", req, nil, &fakeModulePackageManager{}, false, mpvWithConv)
	assertResponse(s.T(), resp, true, "")
	s.Empty(resp.Warnings)

	// Latest settingsVersion is not converted.
	req = s.moduleWith(newModuleV2(false), nil, map[string]any{"count": "2"}, nil)
	req.Spec.SettingsVersion = 2
	resp = s.submit("CREATE", req, nil, &fakeModulePackageManager{}, false, mpvWithConv)
	assertResponse(s.T(), resp, false, "spec.settings are not valid")

	// Beyond chain rejected.
	req = s.moduleWith(newModuleV2(false), nil, map[string]any{"replicas": "2"}, nil)
	req.Spec.SettingsVersion = 3
	resp = s.submit("CREATE", req, nil, &fakeModulePackageManager{}, false, mpvWithConv)
	assertResponse(s.T(), resp, false, "settings version 3 is not supported, the latest is 2")

	// Beyond package without conversions rejected.
	req.Spec.SettingsVersion = 2
	resp = s.submit("CREATE", req, nil, &fakeModulePackageManager{}, false, mpvPlain)
	assertResponse(s.T(), resp, false, "the latest is 1")

	// Not installed: schema pass and reject.
	req = s.moduleWith(newModuleV2(false), nil, map[string]any{"replicas": "2"}, nil)
	resp = s.submit("CREATE", req, nil, &fakeModulePackageManager{}, false, mpvPlain)
	assertResponse(s.T(), resp, true, "")

	req = s.moduleWith(newModuleV2(false), nil, map[string]any{"storageClass": "fast"}, nil)
	resp = s.submit("CREATE", req, nil, &fakeModulePackageManager{}, false, mpvPlain)
	assertResponse(s.T(), resp, false, "spec.settings are not valid")
}

func (s *moduleValidationHandlerV2Suite) TestInstalledAndDevSettings() {
	mpvWithConv := withConversions(newMPV(nil, v2SettingsSchema()), renameCountConversion)

	// Installed: runtime validates older settings at their version and forwards warnings.
	mgr := &fakeModulePackageManager{validateResult: settingscheck.Result{Valid: true, Warnings: []string{"deprecated field"}}}
	req := s.moduleWith(newModuleV2(true), nil, map[string]any{"count": "2"}, nil)
	resp := s.submit("CREATE", req, nil, mgr, false, mpvWithConv)
	assertResponse(s.T(), resp, true, "")
	s.True(mgr.validateCalled)
	s.Equal(1, mgr.validateVersion)
	s.Equal([]string{
		"spec.settingsVersion=1 is obsolete. Please migrate spec.settings to the latest version 2",
		"deprecated field",
	}, resp.Warnings)

	// Installed: runtime rejection is returned.
	mgr = &fakeModulePackageManager{validateResult: settingscheck.Result{Valid: false, Message: "replicas out of range"}}
	resp = s.submit("CREATE", req, nil, mgr, false, newMPV(nil, v2SettingsSchema()))
	assertResponse(s.T(), resp, false, "replicas out of range")

	// Dev settings are checked by the engine once the image is available.
	devMod := newModuleV2(true)
	devMod.Status.CurrentVersion = &v1beta1.ModuleStatusVersion{
		Version: "dev-0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	}
	req = s.moduleWith(devMod, nil, map[string]any{"storageClass": "fast"}, map[string]string{v1alpha1.PackageAnnotationDevMode: "true"})
	req.Spec.PackageVersion = "pr-123"
	req.Spec.SettingsVersion = 3
	mgr = &fakeModulePackageManager{}
	resp = s.submit("UPDATE", req, devMod, mgr, false, &v1alpha1.PackageRepository{ObjectMeta: metav1.ObjectMeta{Name: v2Repository}})
	assertResponse(s.T(), resp, true, "")
	s.False(mgr.validateCalled)
}

func (s *moduleValidationHandlerV2Suite) TestCELTransitionAndImmutable() {
	mpvWithConv := withConversions(newMPV(nil, v2SettingsSchema()), renameCountConversion)
	ranBase := func() *v1beta1.Module { return ranModuleV2(`{"replicas":"1","storageClass":"slow"}`) }

	// Ran: changing immutable field rejected; never activated: open.
	oldReq := s.moduleWith(ranBase(), nil, map[string]any{"replicas": "1", "storageClass": "slow"}, nil)
	newReq := s.moduleWith(ranBase(), nil, map[string]any{"replicas": "1", "storageClass": "fast"}, nil)
	resp := s.submit("UPDATE", newReq, oldReq, &fakeModulePackageManager{validateResult: settingscheck.Result{Valid: true}}, false, newMPV(nil, v2SettingsSchema()))
	assertResponse(s.T(), resp, false, "immutable")

	oldOpen := s.moduleWith(newModuleV2(false), nil, map[string]any{"replicas": "1", "storageClass": "slow"}, nil)
	newOpen := s.moduleWith(newModuleV2(false), nil, map[string]any{"replicas": "1", "storageClass": "fast"}, nil)
	resp = s.submit("UPDATE", newOpen, oldOpen, &fakeModulePackageManager{}, false, newMPV(nil, v2SettingsSchema()))
	assertResponse(s.T(), resp, true, "")

	// Immutable before first run (F50): activated with CurrentVersion but no LastAppliedConfiguration.
	activated := newModuleV2(true)
	activated.Status.Conditions = []metav1.Condition{{
		Type:   v1alpha1.ModuleConditionEnabledByModuleConfig,
		Status: metav1.ConditionTrue,
	}}
	oldAct := s.moduleWith(activated, nil, map[string]any{"replicas": "1", "storageClass": "slow"}, nil)
	newAct := s.moduleWith(activated, nil, map[string]any{"replicas": "1", "storageClass": "fast"}, nil)
	resp = s.submit("UPDATE", newAct, oldAct, &fakeModulePackageManager{validateResult: settingscheck.Result{Valid: true}}, false, newMPV(nil, v2SettingsSchema()))
	assertResponse(s.T(), resp, true, "")

	// CEL transition rule rejects even when runtime admits.
	oldCEL := s.moduleWith(ranBase(), nil, map[string]any{"replicas": "1", "tier": "gold"}, nil)
	newCEL := s.moduleWith(ranBase(), nil, map[string]any{"replicas": "1", "tier": "silver"}, nil)
	resp = s.submit("UPDATE", newCEL, oldCEL, &fakeModulePackageManager{validateResult: settingscheck.Result{Valid: true}}, false, newMPV(nil, v2SettingsSchema()))
	assertResponse(s.T(), resp, false, "gold tier is sticky")

	// Settings version change compares both sides at latest version.
	oldV1 := s.moduleWith(ranBase(), nil, map[string]any{"count": "1", "storageClass": "slow"}, nil)
	newV2Keep := s.moduleWith(ranBase(), nil, map[string]any{"replicas": "1", "storageClass": "slow"}, nil)
	newV2Keep.Spec.SettingsVersion = 2
	resp = s.submit("UPDATE", newV2Keep, oldV1, &fakeModulePackageManager{validateResult: settingscheck.Result{Valid: true}}, false, mpvWithConv)
	assertResponse(s.T(), resp, true, "")

	newV2Change := s.moduleWith(ranBase(), nil, map[string]any{"replicas": "1", "storageClass": "fast"}, nil)
	newV2Change.Spec.SettingsVersion = 2
	resp = s.submit("UPDATE", newV2Change, oldV1, &fakeModulePackageManager{validateResult: settingscheck.Result{Valid: true}}, false, mpvWithConv)
	assertResponse(s.T(), resp, false, "immutable")

	// Old settings beyond chain skip transition rules.
	oldV3 := s.moduleWith(ranBase(), nil, map[string]any{"replicas": "1", "tier": "gold"}, nil)
	oldV3.Spec.SettingsVersion = 3
	newV2 := s.moduleWith(ranBase(), nil, map[string]any{"replicas": "1", "tier": "silver"}, nil)
	newV2.Spec.SettingsVersion = 2
	resp = s.submit("UPDATE", newV2, oldV3, &fakeModulePackageManager{validateResult: settingscheck.Result{Valid: true}}, false, mpvWithConv)
	assertResponse(s.T(), resp, true, "")
}

func (s *moduleValidationHandlerV2Suite) TestEnabling() {
	meta := &v1alpha1.ModulePackageVersionStatusMetadata{
		Critical: true,
		Weight:   20,
		Requirements: &v1alpha1.PackageRequirements{
			Deckhouse: &v1alpha1.VersionConstraint{Constraint: ">=1.65"},
		},
	}

	// Enabling checks requirements with critical order; already-enabled does not re-check.
	mgr := &fakeModulePackageManager{}
	resp := s.submit("UPDATE", s.moduleWith(newModuleV2(false), boolPtr(true), nil, nil),
		s.moduleWith(newModuleV2(false), boolPtr(false), nil, nil), mgr, false, newMPV(meta, nil))
	assertResponse(s.T(), resp, true, "")
	s.True(mgr.checkCalled)
	s.Equal(schedule.Order(20), mgr.gotConstraints.Order)

	mgr = &fakeModulePackageManager{enabled: map[string]bool{v2ModuleName: true}, checkErr: errors.New("broken")}
	resp = s.submit("UPDATE", s.moduleWith(newModuleV2(false), boolPtr(true), nil, nil),
		s.moduleWith(newModuleV2(false), boolPtr(true), nil, nil), mgr, false, newMPV(meta, nil))
	assertResponse(s.T(), resp, true, "")
	s.False(mgr.checkCalled)

	// Unmet requirements rejected.
	mgr = &fakeModulePackageManager{checkErr: errors.New("missing parent")}
	resp = s.submit("CREATE", s.moduleWith(newModuleV2(false), boolPtr(true), nil, nil), nil, mgr, false, newMPV(meta, nil))
	assertResponse(s.T(), resp, false, "missing parent")

	// Experimental rejected unless allowed.
	expMeta := &v1alpha1.ModulePackageVersionStatusMetadata{Stage: "Experimental"}
	req := s.moduleWith(newModuleV2(false), boolPtr(true), nil, nil)
	resp = s.submit("CREATE", req, nil, &fakeModulePackageManager{}, false, newMPV(expMeta, nil))
	assertResponse(s.T(), resp, false, "experimental")
	resp = s.submit("CREATE", req, nil, &fakeModulePackageManager{}, true, newMPV(expMeta, nil))
	assertResponse(s.T(), resp, true, "")

	// ExclusiveGroup conflict rejected.
	groupMeta := &v1alpha1.ModulePackageVersionStatusMetadata{ExclusiveGroup: "ingress"}
	mgr = &fakeModulePackageManager{exclusiveErr: errors.New("already provided by nginx")}
	resp = s.submit("CREATE", req, nil, mgr, false, newMPV(groupMeta, nil))
	assertResponse(s.T(), resp, false, "exclusiveGroup ingress: already provided by nginx")
}

func (s *moduleValidationHandlerV2Suite) TestDisableAndDeleteConfirmation() {
	confirm := &v1alpha1.ModulePackageVersionStatusMetadata{
		DisableOptions: &v1alpha1.PackageDisableOptions{
			Confirmation: true,
			Messages:     &v1alpha1.PackageDisableMessages{En: confirmationMessage},
		},
	}
	allowDisable := map[string]string{v1alpha1.PackageAnnotationAllowDisabling: "true"}
	mgr := func() *fakeModulePackageManager {
		return &fakeModulePackageManager{disableRequired: true, disableMessage: confirmationMessage,
			enabled:        map[string]bool{v2ModuleName: true},
			validateResult: settingscheck.Result{Valid: true},
		}
	}

	// Update disabling without annotation is rejected and names PackageAnnotationAllowDisabling.
	resp := s.submit("UPDATE", s.moduleWith(newModuleV2(true), boolPtr(false), nil, nil),
		s.moduleWith(newModuleV2(true), boolPtr(true), nil, nil), mgr(), false, newMPV(confirm, nil))
	assertResponse(s.T(), resp, false, "Please annotate Module with `"+v1alpha1.PackageAnnotationAllowDisabling+"=true`")

	// Legacy annotation no longer confirms.
	resp = s.submit("UPDATE", s.moduleWith(newModuleV2(true), boolPtr(false), nil, map[string]string{v1alpha1.ModuleConfigAnnotationAllowDisable: "true"}),
		s.moduleWith(newModuleV2(true), boolPtr(true), nil, nil), mgr(), false, newMPV(confirm, nil))
	assertResponse(s.T(), resp, false, confirmationMessage)

	// allow-disabling lets disable through.
	resp = s.submit("UPDATE", s.moduleWith(newModuleV2(true), boolPtr(false), nil, allowDisable),
		s.moduleWith(newModuleV2(true), boolPtr(true), nil, nil), mgr(), false, newMPV(confirm, nil))
	assertResponse(s.T(), resp, true, "")

	// Create with explicit disable of running module is rejected.
	resp = s.submit("CREATE", s.moduleWith(newModuleV2(true), boolPtr(false), nil, nil), nil, mgr(), false, newMPV(confirm, nil))
	assertResponse(s.T(), resp, false, confirmationMessage)

	// Delete running module needs confirmation; allow-disabling lets delete through; disabled module allowed.
	resp = s.submit("DELETE", nil, newModuleV2(true), mgr(), false, newMPV(confirm, nil))
	assertResponse(s.T(), resp, false, confirmationMessage)

	resp = s.submit("DELETE", nil, s.moduleWith(newModuleV2(true), nil, nil, allowDisable), mgr(), false, newMPV(confirm, nil))
	assertResponse(s.T(), resp, true, "")

	resp = s.submit("DELETE", nil, newModuleV2(false), &fakeModulePackageManager{}, false, newMPV(confirm, nil))
	assertResponse(s.T(), resp, true, "")
}

func (s *moduleValidationHandlerV2Suite) TestUnchangedSettings() {
	const (
		running = "v1.2.0"
		target  = "v1.3.0"
	)

	runningMPV := newMPV(nil, v2SettingsSchema())
	targetMPV := withConversions(newMPV(nil, v2SettingsSchema()), renameCountConversion)
	targetMPV.Name = v1alpha1.MakeModulePackageVersionName(v2Repository, v2ModuleName, target)

	pendingBase := func() *v1beta1.Module {
		m := newModuleV2(true)
		m.Spec.PackageVersion = target
		m.Spec.SettingsVersion = 2
		m.Spec.Settings = v1alpha1.MakeMappedFields(map[string]any{"replicas": "2"})
		m.Status.CurrentVersion = &v1beta1.ModuleStatusVersion{Version: running}
		return m
	}

	// apply-now with unchanged settingsVersion 2 skips running v1.0 schema/object.
	oldMod := pendingBase()
	newMod := pendingBase()
	newMod.Annotations = map[string]string{v1alpha1.PackageAnnotationApplyNow: target}
	mgr := &fakeModulePackageManager{validateResult: settingscheck.Result{Valid: false, Message: "must not be called"}}
	resp := s.submit("UPDATE", newMod, oldMod, mgr, false, runningMPV, targetMPV)
	assertResponse(s.T(), resp, true, "")
	s.False(mgr.validateCalled)
	s.Empty(resp.Warnings)

	// Disabling with unchanged settingsVersion 2 skips running v1.0 schema/object.
	newMod = pendingBase()
	newMod.Spec.Enabled = boolPtr(false)
	resp = s.submit("UPDATE", newMod, oldMod, mgr, false, runningMPV, targetMPV)
	assertResponse(s.T(), resp, true, "")
	s.False(mgr.validateCalled)

	// Editing settings without version change still validates against running version.
	newMod = pendingBase()
	newMod.Spec.Settings = v1alpha1.MakeMappedFields(map[string]any{"replicas": "3"})
	resp = s.submit("UPDATE", newMod, oldMod, &fakeModulePackageManager{validateResult: settingscheck.Result{Valid: true}}, false, runningMPV, targetMPV)
	assertResponse(s.T(), resp, false, "settings version 2 is not supported, the latest is 1")

	// Changing packageVersion with unchanged settings still validates against new version.
	oldMod = s.moduleWith(newModuleV2(true), nil, map[string]any{"storageClass": "fast"}, nil)
	newMod = oldMod.DeepCopy()
	newMod.Spec.PackageVersion = target
	resp = s.submit("UPDATE", newMod, oldMod, &fakeModulePackageManager{validateResult: settingscheck.Result{Valid: true}}, false, runningMPV, targetMPV)
	assertResponse(s.T(), resp, false, "spec.settings are not valid")
}

func (s *moduleValidationHandlerV2Suite) TestRestoring() {
	for _, tt := range []struct {
		name           string
		dev            bool
		force          bool
		changeSettings bool
	}{
		{name: "settings change", changeSettings: true},
		{name: "dev settings change", dev: true, changeSettings: true},
		{name: "force-remove without a spec change", force: true},
		{name: "dev force-remove without a spec change", dev: true, force: true},
		{name: "force-remove with a settings change", force: true, changeSettings: true},
		{name: "unchanged settings"},
	} {
		s.Run(tt.name, func() {
			t := s.T()
			old := s.moduleWith(newModuleV2(true), nil, map[string]any{"replicas": "1"}, nil)
			if tt.dev {
				old.Annotations = map[string]string{v1alpha1.PackageAnnotationDevMode: "true"}
				old.Spec.PackageVersion = "pr-123"
				old.Status.CurrentVersion.Version = "dev-0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
			}
			module := old.DeepCopy()
			if tt.changeSettings {
				module.Spec.Settings = v1alpha1.MakeMappedFields(map[string]any{"replicas": "2"})
			}
			if tt.force {
				metav1.SetMetaDataAnnotation(&module.ObjectMeta, v1alpha1.PackageAnnotationForceRemove, "true")
			}

			manager := &fakeModulePackageManager{validateErr: engine.ErrPackageRestoring}
			resp := s.submit("UPDATE", module, old, manager, false, newMPV(nil, v2SettingsSchema()))
			if tt.changeSettings && !tt.dev {
				assertResponse(t, resp, false, "package is still being restored")
			} else {
				assertResponse(t, resp, true, "")
			}
			s.Equal(tt.changeSettings && !tt.dev, manager.validateCalled)
		})
	}
}

func (s *moduleValidationHandlerV2Suite) TestDisabledSettings() {
	for _, tt := range []struct {
		name            string
		enabledInStatus bool
		installed       bool
		dev             bool
		settings        map[string]any
		message         string
		runtime         bool
	}{
		{name: "disabled module uses its published schema", settings: map[string]any{"replicas": "2"}},
		{name: "disabled module rejects invalid settings", settings: map[string]any{"storageClass": "fast"}, message: "spec.settings are not valid"},
		{name: "disable still in progress", enabledInStatus: true, settings: map[string]any{"replicas": "2"}, message: "package is still being restored", runtime: true},
		{name: "disabled release still installed", installed: true, settings: map[string]any{"replicas": "2"}, message: "package is still being restored", runtime: true},
		{name: "disabled dev settings wait for the image", dev: true, settings: map[string]any{"replicas": "2"}},
	} {
		s.Run(tt.name, func() {
			t := s.T()
			old := s.moduleWith(newModuleV2(true), nil, map[string]any{"replicas": "1"}, nil)
			old.Spec.Enabled = boolPtr(false)
			old.Status.Enabled = boolPtr(tt.enabledInStatus)
			if tt.installed {
				old.Status.Conditions = []metav1.Condition{{Type: "Installed", Status: metav1.ConditionTrue}}
			}
			if tt.dev {
				old.Annotations = map[string]string{v1alpha1.PackageAnnotationDevMode: "true"}
				old.Spec.PackageVersion = "pr-123"
				old.Status.CurrentVersion.Version = "dev-0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
			}
			module := old.DeepCopy()
			module.Spec.Settings = v1alpha1.MakeMappedFields(tt.settings)
			manager := &fakeModulePackageManager{validateErr: engine.ErrPackageRestoring}
			resp := s.submit("UPDATE", module, old, manager, false, newMPV(nil, v2SettingsSchema()))
			assertResponse(t, resp, tt.message == "", tt.message)
			s.Equal(tt.runtime, manager.validateCalled)
		})
	}
}

// TestDevExitPendingUpdate warns only about a retained update that has yet to run.
func (s *moduleValidationHandlerV2Suite) TestDevExitPendingUpdate() {
	const automatic = "v1.2.1"
	for _, tc := range []struct {
		running string
		warn    bool
	}{
		{v2Version, true},
		{automatic, false},
		{"dev-0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", false},
	} {
		old := newModuleV2(true)
		old.Status.CurrentVersion.Version = tc.running
		old.Status.Update = &v1beta1.ModuleStatusUpdate{AutomaticVersion: automatic}
		old.Annotations = map[string]string{v1alpha1.PackageAnnotationDevMode: "true"}
		old.Spec.PackageVersion = "pr-123"
		req := s.moduleWith(old, nil, map[string]any{"storageClass": "fast"}, nil)
		req.Spec.PackageVersion = v2Version
		mpv := newMPV(nil, v2SettingsSchema())
		mpv.Name = v1alpha1.MakeModulePackageVersionName(v2Repository, v2ModuleName, automatic)
		mgr := &fakeModulePackageManager{validateResult: settingscheck.Result{Valid: true}}
		resp := s.submit("UPDATE", req, old, mgr, false, newMPV(nil, nil), mpv)
		assertResponse(s.T(), resp, true, "")
		if tc.warn {
			s.Require().Len(resp.Warnings, 1)
			s.Contains(resp.Warnings[0], "spec.settings will block the update to "+automatic)
		} else {
			s.Empty(resp.Warnings, tc.running)
		}
	}
}

// TestForceRemoveOnDevExit checks release admission when only annotations change.
func (s *moduleValidationHandlerV2Suite) TestForceRemoveOnDevExit() {
	for _, tc := range []struct {
		tag     string
		message string
	}{
		{"pr-123", "semantic version"},
		{v2Version, "not found"},
	} {
		s.Run(tc.tag, func() {
			old := newModuleV2(false)
			old.Spec.PackageVersion = tc.tag
			old.Annotations = map[string]string{v1alpha1.PackageAnnotationDevMode: "true"}
			module := old.DeepCopy()
			module.Annotations = map[string]string{v1alpha1.PackageAnnotationForceRemove: "true"}

			resp := s.submit("UPDATE", module, old, &fakeModulePackageManager{}, false)
			assertResponse(s.T(), resp, false, tc.message)
		})
	}
}

// TestModuleDevRepository checks the repository only when a request selects it for dev mode.
func (s *moduleValidationHandlerV2Suite) TestModuleDevRepository() {
	t := s.T()
	release := newModuleV2(true)
	dev := release.DeepCopy()
	dev.Annotations = map[string]string{v1alpha1.PackageAnnotationDevMode: "true"}
	dev.Spec.PackageVersion = "pr-123"
	assertResponse(t, s.submit("CREATE", dev, nil, new(fakeModulePackageManager), false), false, "not found")
	assertResponse(t, s.submit("UPDATE", dev, release, new(fakeModulePackageManager), false), false, "not found")

	next := dev.DeepCopy()
	next.Spec.PackageVersion = "pr-456"
	assertResponse(t, s.submit("UPDATE", next, dev, new(fakeModulePackageManager), false), true, "")
	next.Spec.PackageRepositoryName = "missing"
	assertResponse(t, s.submit("UPDATE", next, dev, new(fakeModulePackageManager), false), false, "missing")
	next.Spec.PackageRepositoryName = ""
	assertResponse(t, s.submit("UPDATE", next, dev, new(fakeModulePackageManager), false), false, "spec.packageRepositoryName")
}

// TestModuleDevMode validates the requested mode even while the previous revision is running.
func (s *moduleValidationHandlerV2Suite) TestModuleDevMode() {
	t := s.T()
	for _, tc := range []struct {
		mode, version string
		allowed       bool
		message       string
	}{
		{"true", "pr-123", true, ""},
		{"true", "", false, "image tag"},
		{"false", "pr-123", false, "semantic version"},
		{"TRUE", "pr-123", false, "semantic version"},
		{"anything", v2Version, false, "not found"},
	} {
		t.Run(tc.mode+"-"+tc.version, func(t *testing.T) {
			m := newModuleV2(false)
			m.Spec.PackageVersion = tc.version
			m.Annotations = map[string]string{v1alpha1.PackageAnnotationDevMode: tc.mode}
			assertResponse(t, s.submit("CREATE", m, nil, new(fakeModulePackageManager), false, &v1alpha1.PackageRepository{ObjectMeta: metav1.ObjectMeta{Name: v2Repository}}), tc.allowed, tc.message)
		})
	}

	old := newModuleV2(false)
	old.Annotations = map[string]string{v1alpha1.PackageAnnotationDevMode: "true"}
	old.Status.CurrentVersion = &v1beta1.ModuleStatusVersion{Version: "dev-0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}
	old.Status.Update = &v1beta1.ModuleStatusUpdate{AutomaticVersion: "v9.0.0"}
	m := old.DeepCopy()
	m.Annotations[v1alpha1.PackageAnnotationDevMode] = "other"
	m = s.moduleWith(m, nil, map[string]any{"replicas": "2"}, m.Annotations)
	manager := new(fakeModulePackageManager)
	invalid := s.moduleWith(m, nil, map[string]any{"storageClass": "fast"}, m.Annotations)
	assertResponse(t, s.submit("UPDATE", invalid, old, manager, false, newMPV(nil, v2SettingsSchema())), false, "spec.settings are not valid")
	assertResponse(t, s.submit("UPDATE", m, old, manager, false, newMPV(nil, v2SettingsSchema())), true, "")
	s.False(manager.validateCalled)
}

// TestDevDisableConfirmation protects the active image even before a new dev tag resolves.
func (s *moduleValidationHandlerV2Suite) TestDevDisableConfirmation() {
	t := s.T()
	manager := &fakeModulePackageManager{
		enabled:         map[string]bool{v2ModuleName: true},
		disableRequired: true,
		disableMessage:  confirmationMessage,
	}
	old := s.moduleWith(newModuleV2(true), boolPtr(true), nil, nil)
	m := s.moduleWith(old, boolPtr(false), nil, nil)
	m.Spec.PackageVersion = "pr-123"
	m.Annotations = map[string]string{v1alpha1.PackageAnnotationDevMode: "true"}
	assertResponse(t, s.submit("UPDATE", m, old, manager, false, &v1alpha1.PackageRepository{ObjectMeta: metav1.ObjectMeta{Name: v2Repository}}), false, confirmationMessage)
	assertResponse(t, s.submit("DELETE", nil, m, manager, false, &v1alpha1.PackageRepository{ObjectMeta: metav1.ObjectMeta{Name: v2Repository}}), false, confirmationMessage)
	m.Annotations[v1alpha1.PackageAnnotationAllowDisabling] = "true"
	assertResponse(t, s.submit("UPDATE", m, old, manager, false, &v1alpha1.PackageRepository{ObjectMeta: metav1.ObjectMeta{Name: v2Repository}}), true, "")

	delete(m.Annotations, v1alpha1.PackageAnnotationAllowDisabling)
	m.Status.CurrentVersion.Version = "dev-0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	old = s.moduleWith(m, boolPtr(true), nil, m.Annotations)
	delete(m.Annotations, v1alpha1.PackageAnnotationDevMode)
	m.Spec.PackageVersion = v2Version
	assertResponse(t, s.submit("UPDATE", m, old, manager, false, newMPV(nil, nil)), false, confirmationMessage)
	assertResponse(t, s.submit("DELETE", nil, m, manager, false, newMPV(nil, nil)), false, confirmationMessage)
}

// TestReleaseDisableConfirmation checks that the active release takes precedence over the MPV.
func (s *moduleValidationHandlerV2Suite) TestReleaseDisableConfirmation() {
	t := s.T()
	old := s.moduleWith(newModuleV2(true), boolPtr(true), nil, nil)
	m := s.moduleWith(old, boolPtr(false), nil, nil)
	for _, required := range []bool{true, false} {
		manager := &fakeModulePackageManager{
			enabled:         map[string]bool{v2ModuleName: true},
			validateResult:  settingscheck.Result{Valid: true},
			disableRequired: required,
		}
		mpv := newMPV(&v1alpha1.ModulePackageVersionStatusMetadata{
			DisableOptions: &v1alpha1.PackageDisableOptions{Confirmation: !required},
		}, nil)
		message := ""
		if required {
			message = "requires confirmation"
		}
		assertResponse(t, s.submit("UPDATE", m, old, manager, false, mpv), !required, message)
		assertResponse(t, s.submit("DELETE", nil, old, manager, false, mpv), !required, message)
	}
}
