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
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	admissionv1 "k8s.io/api/admission/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha2"
	moduleconfig "github.com/deckhouse/deckhouse/deckhouse-controller/pkg/controller/module-controllers/config"
	moduletypes "github.com/deckhouse/deckhouse/deckhouse-controller/pkg/controller/moduleloader/types"
	d8edition "github.com/deckhouse/deckhouse/deckhouse-controller/pkg/edition"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/helpers"
	"github.com/deckhouse/deckhouse/go_lib/configtools/conversion"
	"github.com/deckhouse/deckhouse/go_lib/dependency/extenders/moduledependency"
	"github.com/deckhouse/deckhouse/pkg/log"
	metricstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
)

const confirmationMessage = "Disabling this module will stop the cluster."

var testEdition = &d8edition.Edition{Bundle: "Default"}

type fakeModuleStorage struct {
	modules   map[string]*moduletypes.Module
	exclusive map[string][]string
}

func (f *fakeModuleStorage) GetModuleByName(name string) (*moduletypes.Module, error) {
	if m, ok := f.modules[name]; ok {
		return m, nil
	}
	return nil, fmt.Errorf("module %q not found", name)
}

func (f *fakeModuleStorage) GetModulesByExclusiveGroup(group string) []string {
	return f.exclusive[group]
}

type fakeModuleManager struct {
	enabled map[string]bool
}

func (f *fakeModuleManager) IsModuleEnabled(name string) bool {
	return f.enabled[name]
}

func (f *fakeModuleManager) GetEnabledModuleNames() []string {
	names := make([]string, 0, len(f.enabled))
	for name, on := range f.enabled {
		if on {
			names = append(names, name)
		}
	}
	return names
}

func boolPtr(v bool) *bool { return &v }

func newModuleWithDisableOptions(t *testing.T, name string, confirmation bool, message string) *moduletypes.Module {
	t.Helper()
	def := &moduletypes.Definition{
		Name:           name,
		DisableOptions: &v1alpha1.ModuleDisableOptions{Confirmation: confirmation, Message: message},
		Accessibility: &moduletypes.ModuleAccessibility{
			Editions: map[string]moduletypes.ModuleEdition{
				"_default": {Available: true, EnabledInBundles: []string{testEdition.Bundle}},
			},
		},
	}
	module, err := moduletypes.NewModule(def, nil, nil, nil, log.NewNop())
	require.NoError(t, err)
	return module
}

func newStorageModule(t *testing.T, name, stage, exclusiveGroup string) *moduletypes.Module {
	t.Helper()
	def := &moduletypes.Definition{Name: name, Stage: stage, ExclusiveGroup: exclusiveGroup}
	module, err := moduletypes.NewModule(def, nil, nil, nil, log.NewNop())
	require.NoError(t, err)
	return module
}

func newModuleWithCELSchema(t *testing.T, name, schemaYAML string) *moduletypes.Module {
	t.Helper()
	configJSON, err := yaml.YAMLToJSON([]byte(schemaYAML))
	require.NoError(t, err)
	mod, err := moduletypes.NewModule(&moduletypes.Definition{Name: name}, nil, configJSON, nil, log.NewNop())
	require.NoError(t, err)
	return mod
}

func newModuleCR(name string, availableSources []string, stage string) *v1alpha1.Module {
	return &v1alpha1.Module{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Properties: v1alpha1.ModuleProperties{Stage: stage, AvailableSources: availableSources},
	}
}

func newModuleConfigFull(name string, enabled *bool, source, updatePolicy string) *v1alpha1.ModuleConfig {
	cfg := newModuleConfig(name, enabled, nil)
	cfg.Spec.Source = source
	cfg.Spec.UpdatePolicy = updatePolicy
	return cfg
}

func newModuleConfig(name string, enabled *bool, annotations map[string]string) *v1alpha1.ModuleConfig {
	return &v1alpha1.ModuleConfig{
		ObjectMeta: metav1.ObjectMeta{Name: name, Annotations: annotations},
		Spec:       v1alpha1.ModuleConfigSpec{Enabled: enabled},
	}
}

func newModuleConfigWithSettings(name string, enabled *bool, version int, settings map[string]any) *v1alpha1.ModuleConfig {
	cfg := newModuleConfig(name, enabled, nil)
	cfg.Spec.Version = version
	if settings != nil {
		cfg.Spec.Settings = v1alpha1.MakeMappedFields(settings)
	}
	return cfg
}

func newModuleConfigAdmissionReview(operation string, obj, oldObj interface{}) *admissionv1.AdmissionReview {
	review := &admissionv1.AdmissionReview{
		TypeMeta: metav1.TypeMeta{APIVersion: "admission.k8s.io/v1", Kind: "AdmissionReview"},
		Request:  &admissionv1.AdmissionRequest{UID: "test-uid", Operation: admissionv1.Operation(operation)},
	}
	if obj != nil {
		objBytes, _ := json.Marshal(obj)
		review.Request.Object = runtime.RawExtension{Raw: objBytes}
	}
	if oldObj != nil {
		oldObjBytes, _ := json.Marshal(oldObj)
		review.Request.OldObject = runtime.RawExtension{Raw: oldObjBytes}
	}
	return review
}

func newTestHandlerWithValidator(
	t *testing.T,
	storage *fakeModuleStorage,
	manager *fakeModuleManager,
	dependencyExtender moduleDependencyExtender,
	allowExperimental bool,
	allowedExperimental []string,
	validator *moduleconfig.Validator,
	objs ...client.Object,
) http.Handler {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, v1alpha1.AddToScheme(scheme))
	require.NoError(t, v1alpha2.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))

	fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
	metricStorage := metricstorage.NewMetricStorage(metricstorage.WithNewRegistry(), metricstorage.WithLogger(log.NewNop()))

	deckhouseSettings := helpers.DefaultDeckhouseSettings()
	deckhouseSettings.AllowExperimentalModules = allowExperimental
	deckhouseSettings.AllowedExperimentalModules = allowedExperimental
	settings := helpers.NewDeckhouseSettingsContainer(deckhouseSettings, metricStorage)

	return moduleConfigValidationHandler(fakeClient, storage, metricStorage, manager, validator, settings, dependencyExtender, testEdition)
}

type moduleConfigValidationHandlerSuite struct {
	suite.Suite
}

func TestModuleConfigValidationHandler(t *testing.T) {
	suite.Run(t, new(moduleConfigValidationHandlerSuite))
}

func (s *moduleConfigValidationHandlerSuite) submit(
	storage *fakeModuleStorage,
	manager *fakeModuleManager,
	extender moduleDependencyExtender,
	allowExperimental bool,
	review *admissionv1.AdmissionReview,
	objs ...client.Object,
) *admissionv1.AdmissionResponse {
	s.T().Helper()
	handler := newTestHandlerWithValidator(s.T(), storage, manager, extender, allowExperimental, nil, moduleconfig.NewValidator(nil, nil), objs...)
	return callHandler(s.T(), handler, review)
}

func (s *moduleConfigValidationHandlerSuite) TestDisableConfirmation() {
	const moduleName = "critical-module"
	allowAnnot := map[string]string{v1alpha1.ModuleConfigAnnotationAllowDisable: "true"}

	storage := &fakeModuleStorage{modules: map[string]*moduletypes.Module{
		moduleName: newModuleWithDisableOptions(s.T(), moduleName, true, confirmationMessage),
	}}
	mgrEnabled := &fakeModuleManager{enabled: map[string]bool{moduleName: true}}
	mgrDisabled := &fakeModuleManager{enabled: map[string]bool{moduleName: false}}
	extender := moduledependency.NewIExtenderMock(s.T())

	// Update disabling without annotation is rejected; with annotation on new or old is allowed.
	resp := s.submit(storage, mgrEnabled, extender, false,
		newModuleConfigAdmissionReview("UPDATE", newModuleConfig(moduleName, boolPtr(false), nil), newModuleConfig(moduleName, boolPtr(true), nil)))
	assertResponse(s.T(), resp, false, confirmationMessage)

	resp = s.submit(storage, mgrEnabled, extender, false,
		newModuleConfigAdmissionReview("UPDATE", newModuleConfig(moduleName, boolPtr(false), nil), newModuleConfig(moduleName, nil, nil)))
	assertResponse(s.T(), resp, false, confirmationMessage)

	resp = s.submit(storage, mgrEnabled, extender, false,
		newModuleConfigAdmissionReview("UPDATE", newModuleConfig(moduleName, boolPtr(false), allowAnnot), newModuleConfig(moduleName, boolPtr(true), nil)))
	assertResponse(s.T(), resp, true, "")

	resp = s.submit(storage, mgrEnabled, extender, false,
		newModuleConfigAdmissionReview("UPDATE", newModuleConfig(moduleName, boolPtr(false), nil), newModuleConfig(moduleName, boolPtr(true), allowAnnot)))
	assertResponse(s.T(), resp, true, "")

	// Disabling an already disabled module is allowed.
	resp = s.submit(storage, mgrDisabled, extender, false,
		newModuleConfigAdmissionReview("UPDATE", newModuleConfig(moduleName, boolPtr(false), nil), newModuleConfig(moduleName, boolPtr(false), nil)))
	assertResponse(s.T(), resp, true, "")

	// Create disabling currently enabled module without annotation is rejected; with annotation allowed.
	resp = s.submit(storage, mgrEnabled, extender, false,
		newModuleConfigAdmissionReview("CREATE", newModuleConfig(moduleName, boolPtr(false), nil), nil))
	assertResponse(s.T(), resp, false, confirmationMessage)

	resp = s.submit(storage, mgrEnabled, extender, false,
		newModuleConfigAdmissionReview("CREATE", newModuleConfig(moduleName, boolPtr(false), allowAnnot), nil))
	assertResponse(s.T(), resp, true, "")

	// Delete enabled without annotation is rejected; with annotation or disabled allowed.
	resp = s.submit(storage, mgrEnabled, extender, false,
		newModuleConfigAdmissionReview("DELETE", nil, newModuleConfig(moduleName, boolPtr(true), nil)))
	assertResponse(s.T(), resp, false, confirmationMessage)

	resp = s.submit(storage, mgrEnabled, extender, false,
		newModuleConfigAdmissionReview("DELETE", nil, newModuleConfig(moduleName, boolPtr(true), allowAnnot)))
	assertResponse(s.T(), resp, true, "")

	resp = s.submit(storage, mgrDisabled, extender, false,
		newModuleConfigAdmissionReview("DELETE", nil, newModuleConfig(moduleName, boolPtr(false), nil)))
	assertResponse(s.T(), resp, true, "")

	// Unknown module has no definition to enforce confirmation.
	resp = s.submit(&fakeModuleStorage{modules: map[string]*moduletypes.Module{}}, mgrEnabled, extender, false,
		newModuleConfigAdmissionReview("UPDATE", newModuleConfig("unknown", boolPtr(false), nil), newModuleConfig("unknown", boolPtr(true), nil)))
	assertResponse(s.T(), resp, true, "")
}

func (s *moduleConfigValidationHandlerSuite) TestEnablingDependencyCheck() {
	const moduleName = "dep-module"
	storage := &fakeModuleStorage{modules: map[string]*moduletypes.Module{
		moduleName: newStorageModule(s.T(), moduleName, "", ""),
	}}

	// Enabling rejected by dependency extender.
	extender := moduledependency.NewIExtenderMock(s.T())
	extender.CheckEnablingMock.Expect(moduleName).Return(errors.New("requires parent-module"))
	resp := s.submit(storage, &fakeModuleManager{}, extender, false,
		newModuleConfigAdmissionReview("UPDATE", newModuleConfig(moduleName, boolPtr(true), nil), newModuleConfig(moduleName, boolPtr(false), nil)))
	assertResponse(s.T(), resp, false, "requires parent-module")

	// Keeping an already enabled module enabled does not re-check dependency.
	resp = s.submit(storage, &fakeModuleManager{enabled: map[string]bool{moduleName: true}}, moduledependency.NewIExtenderMock(s.T()), false,
		newModuleConfigAdmissionReview("UPDATE", newModuleConfig(moduleName, boolPtr(true), nil), newModuleConfig(moduleName, boolPtr(true), nil)))
	assertResponse(s.T(), resp, true, "")

	// Create enabling passes dependency check and fails only on missing Module CR.
	extender = moduledependency.NewIExtenderMock(s.T())
	extender.CheckEnablingMock.Expect(moduleName).Return(nil)
	resp = s.submit(storage, &fakeModuleManager{}, extender, false,
		newModuleConfigAdmissionReview("CREATE", newModuleConfig(moduleName, boolPtr(true), nil), nil))
	assertResponse(s.T(), resp, false, "module not found")
}

func (s *moduleConfigValidationHandlerSuite) TestModuleResolutionAndSources() {
	const moduleName = "resolvable-module"
	storage := &fakeModuleStorage{modules: map[string]*moduletypes.Module{
		moduleName: newStorageModule(s.T(), moduleName, "", ""),
	}}
	mgrDisabled := &fakeModuleManager{}
	mgrEnabled := &fakeModuleManager{enabled: map[string]bool{moduleName: true}}
	extender := moduledependency.NewIExtenderMock(s.T())

	// Unavailable source rejected; available source allowed.
	resp := s.submit(storage, mgrDisabled, extender, false,
		newModuleConfigAdmissionReview("UPDATE", newModuleConfigFull(moduleName, boolPtr(false), "beta", ""), newModuleConfigFull(moduleName, boolPtr(false), "", "")),
		newModuleCR(moduleName, []string{"alpha"}, ""))
	assertResponse(s.T(), resp, false, "unavailable source")

	resp = s.submit(storage, mgrDisabled, extender, false,
		newModuleConfigAdmissionReview("UPDATE", newModuleConfigFull(moduleName, boolPtr(false), "alpha", ""), newModuleConfigFull(moduleName, boolPtr(false), "", "")),
		newModuleCR(moduleName, []string{"alpha"}, ""))
	assertResponse(s.T(), resp, true, "")

	// Embedded CR also checks available sources.
	embeddedCR := newModuleCR(moduleName, []string{"alpha"}, "")
	embeddedCR.Properties.Source = v1alpha1.ModuleSourceEmbedded
	resp = s.submit(storage, mgrDisabled, extender, false,
		newModuleConfigAdmissionReview("UPDATE", newModuleConfigFull(moduleName, boolPtr(false), "beta", ""), newModuleConfigFull(moduleName, boolPtr(false), "", "")),
		embeddedCR)
	assertResponse(s.T(), resp, false, "unavailable source")

	// Explicit 'Embedded' source is forbidden.
	resp = s.submit(storage, mgrDisabled, extender, false,
		newModuleConfigAdmissionReview("UPDATE", newModuleConfigFull(moduleName, boolPtr(false), v1alpha1.ModuleSourceEmbedded, ""), newModuleConfigFull(moduleName, boolPtr(false), "", "")))
	assertResponse(s.T(), resp, false, "'Embedded' is a forbidden source")

	// Enabled module with multiple sources and no source specified warns.
	extender.CheckEnablingMock.Expect(moduleName).Return(nil)
	resp = s.submit(storage, mgrEnabled, extender, false,
		newModuleConfigAdmissionReview("CREATE", newModuleConfigFull(moduleName, boolPtr(true), "", ""), nil),
		newModuleCR(moduleName, []string{"alpha", "beta"}, ""))
	assertResponse(s.T(), resp, true, "")
	s.Contains(strings.Join(resp.Warnings, " "), "multiple sources")
}

func (s *moduleConfigValidationHandlerSuite) TestCELTransition() {
	const moduleName = "deckhouse"
	schemaYAML := `
type: object
properties:
  bundle:
    type: string
    default: Default
    x-deckhouse-validations:
      - expression: "self == oldSelf"
        message: "bundle is immutable"
`
	storage := &fakeModuleStorage{modules: map[string]*moduletypes.Module{
		moduleName: newModuleWithCELSchema(s.T(), moduleName, schemaYAML),
	}}
	mgr := &fakeModuleManager{enabled: map[string]bool{moduleName: true}}
	validator := moduleconfig.NewValidator(nil, conversion.NewConversionsStore())

	run := func(op string, newCfg, oldCfg *v1alpha1.ModuleConfig) *admissionv1.AdmissionResponse {
		handler := newTestHandlerWithValidator(s.T(), storage, mgr, moduledependency.NewIExtenderMock(s.T()), false, nil, validator, newModuleCR(moduleName, nil, ""))
		return callHandler(s.T(), handler, newModuleConfigAdmissionReview(op, newCfg, oldCfg))
	}

	// Changing immutable bundle rejected; keeping unchanged allowed.
	resp := run("UPDATE",
		newModuleConfigWithSettings(moduleName, boolPtr(true), 1, map[string]any{"bundle": "Minimal"}),
		newModuleConfigWithSettings(moduleName, boolPtr(true), 1, map[string]any{"bundle": "Default"}))
	assertResponse(s.T(), resp, false, "bundle is immutable")

	resp = run("UPDATE",
		newModuleConfigWithSettings(moduleName, boolPtr(true), 1, map[string]any{"bundle": "Default"}),
		newModuleConfigWithSettings(moduleName, boolPtr(true), 1, map[string]any{"bundle": "Default"}))
	assertResponse(s.T(), resp, true, "")

	// Old config lacking spec.version skips CEL.
	resp = run("UPDATE",
		newModuleConfigWithSettings(moduleName, boolPtr(true), 1, map[string]any{"bundle": "Minimal"}),
		newModuleConfig(moduleName, boolPtr(true), nil))
	assertResponse(s.T(), resp, true, "")

	// Removing explicit bundle when it was Default is allowed.
	resp = run("UPDATE",
		newModuleConfigWithSettings(moduleName, boolPtr(true), 1, map[string]any{}),
		newModuleConfigWithSettings(moduleName, boolPtr(true), 1, map[string]any{"bundle": "Default"}))
	assertResponse(s.T(), resp, true, "")

	// Unknown module in storage skips CEL.
	emptyStorage := &fakeModuleStorage{modules: map[string]*moduletypes.Module{}}
	handler := newTestHandlerWithValidator(s.T(), emptyStorage, mgr, moduledependency.NewIExtenderMock(s.T()), false, nil, validator)
	resp = callHandler(s.T(), handler, newModuleConfigAdmissionReview("UPDATE",
		newModuleConfigWithSettings("unknown", boolPtr(true), 1, map[string]any{"bundle": "Minimal"}),
		newModuleConfigWithSettings("unknown", boolPtr(true), 1, map[string]any{"bundle": "Default"})))
	assertResponse(s.T(), resp, true, "")
}

func (s *moduleConfigValidationHandlerSuite) TestDeletePullOverride() {
	const moduleName = "overridden-module"
	storage := &fakeModuleStorage{modules: map[string]*moduletypes.Module{
		moduleName: newStorageModule(s.T(), moduleName, "", ""),
	}}
	review := newModuleConfigAdmissionReview("DELETE", nil, newModuleConfig(moduleName, boolPtr(false), nil))

	resp := s.submit(storage, &fakeModuleManager{}, moduledependency.NewIExtenderMock(s.T()), false, review,
		&v1alpha2.ModulePullOverride{ObjectMeta: metav1.ObjectMeta{Name: moduleName}})
	assertResponse(s.T(), resp, false, "delete the ModulePullOverride before deleting the module config")

	resp = s.submit(storage, &fakeModuleManager{}, moduledependency.NewIExtenderMock(s.T()), false, review)
	assertResponse(s.T(), resp, true, "")
}

func (s *moduleConfigValidationHandlerSuite) TestUpdatePolicyAndExclusiveGroup() {
	const (
		moduleName = "policy-group-module"
		other      = "other-group-module"
		group      = "networking"
		policyName = "my-policy"
	)
	storage := &fakeModuleStorage{
		modules:   map[string]*moduletypes.Module{moduleName: newStorageModule(s.T(), moduleName, "", group)},
		exclusive: map[string][]string{group: {moduleName, other}},
	}
	extender := moduledependency.NewIExtenderMock(s.T())
	cr := newModuleCR(moduleName, []string{"alpha"}, "")

	// Missing update policy rejected; existing allowed.
	review := newModuleConfigAdmissionReview("UPDATE",
		newModuleConfigFull(moduleName, boolPtr(true), "alpha", policyName),
		newModuleConfigFull(moduleName, boolPtr(true), "alpha", policyName))
	resp := s.submit(storage, &fakeModuleManager{enabled: map[string]bool{moduleName: true}}, extender, false, review, cr)
	assertResponse(s.T(), resp, false, "module policy does not exist")

	resp = s.submit(storage, &fakeModuleManager{enabled: map[string]bool{moduleName: true}}, extender, false, review, cr,
		&v1alpha2.ModuleUpdatePolicy{ObjectMeta: metav1.ObjectMeta{Name: policyName}})
	assertResponse(s.T(), resp, true, "")

	// Exclusive group conflict rejected.
	reviewNoPolicy := newModuleConfigAdmissionReview("UPDATE",
		newModuleConfigFull(moduleName, boolPtr(true), "alpha", ""),
		newModuleConfigFull(moduleName, boolPtr(true), "alpha", ""))
	resp = s.submit(storage, &fakeModuleManager{enabled: map[string]bool{moduleName: true, other: true}}, extender, false, reviewNoPolicy, cr)
	assertResponse(s.T(), resp, false, "exclusiveGroup")
}

func (s *moduleConfigValidationHandlerSuite) TestExperimentalGates() {
	const moduleName = "experimental-module"

	// Experimental per storage definition rejected before dependency check; allowed when AllowExperimentalModules=true.
	storageExp := &fakeModuleStorage{modules: map[string]*moduletypes.Module{
		moduleName: newStorageModule(s.T(), moduleName, moduletypes.ExperimentalModuleStage, ""),
	}}
	reviewCreate := newModuleConfigAdmissionReview("CREATE", newModuleConfig(moduleName, boolPtr(true), nil), nil)
	resp := s.submit(storageExp, &fakeModuleManager{}, moduledependency.NewIExtenderMock(s.T()), false, reviewCreate)
	assertResponse(s.T(), resp, false, "experimental")

	extender := moduledependency.NewIExtenderMock(s.T())
	extender.CheckEnablingMock.Expect(moduleName).Return(nil)
	resp = s.submit(storageExp, &fakeModuleManager{}, extender, true, reviewCreate, newModuleCR(moduleName, []string{"alpha"}, ""))
	assertResponse(s.T(), resp, true, "")

	// AllowedExperimentalModules slice permits specific module.
	extender = moduledependency.NewIExtenderMock(s.T())
	extender.CheckEnablingMock.Expect(moduleName).Return(nil)
	handler := newTestHandlerWithValidator(s.T(), storageExp, &fakeModuleManager{}, extender, false, []string{moduleName}, moduleconfig.NewValidator(nil, nil), newModuleCR(moduleName, []string{"alpha"}, ""))
	resp = callHandler(s.T(), handler, reviewCreate)
	assertResponse(s.T(), resp, true, "")

	// Experimental per Module CR on UPDATE rejected after dependency check.
	storagePlain := &fakeModuleStorage{modules: map[string]*moduletypes.Module{
		moduleName: newStorageModule(s.T(), moduleName, "", ""),
	}}
	extender = moduledependency.NewIExtenderMock(s.T())
	extender.CheckEnablingMock.Expect(moduleName).Return(nil)
	reviewUpdate := newModuleConfigAdmissionReview("UPDATE",
		newModuleConfig(moduleName, boolPtr(true), nil),
		newModuleConfig(moduleName, boolPtr(false), nil))
	resp = s.submit(storagePlain, &fakeModuleManager{}, extender, false, reviewUpdate, newModuleCR(moduleName, nil, v1alpha1.ExperimentalModuleStage))
	assertResponse(s.T(), resp, false, "experimental")
}

func (s *moduleConfigValidationHandlerSuite) TestDependencyFallbackFromModuleCR() {
	const moduleName = "fallback-module"
	storage := &fakeModuleStorage{modules: map[string]*moduletypes.Module{
		moduleName: newStorageModule(s.T(), moduleName, "", ""),
	}}

	cr := newModuleCR(moduleName, []string{"alpha"}, "")
	cr.Properties.Requirements = &v1alpha1.ModuleRequirements{
		ParentModules: map[string]string{"parent-a": ">= 1.0.0", "parent-b": ">= 1.0.0", "opt": ">= 1.0.0 !optional"},
	}

	// Disabled required parent rejected; conditional optional parent skipped.
	extender := moduledependency.NewIExtenderMock(s.T())
	extender.CheckEnablingMock.Expect(moduleName).Return(nil)
	resp := s.submit(storage, &fakeModuleManager{enabled: map[string]bool{"parent-a": true}}, extender, false,
		newModuleConfigAdmissionReview("CREATE", newModuleConfig(moduleName, boolPtr(true), nil), nil), cr)
	assertResponse(s.T(), resp, false, "depends on disabled module(s): parent-b")

	// All required parents enabled allowed.
	extender = moduledependency.NewIExtenderMock(s.T())
	extender.CheckEnablingMock.Expect(moduleName).Return(nil)
	resp = s.submit(storage, &fakeModuleManager{enabled: map[string]bool{"parent-a": true, "parent-b": true}}, extender, false,
		newModuleConfigAdmissionReview("CREATE", newModuleConfig(moduleName, boolPtr(true), nil), nil), cr)
	assertResponse(s.T(), resp, true, "")
}

func (s *moduleConfigValidationHandlerSuite) TestConfigValidationAndMissingStorageModule() {
	const moduleName = "validated-module"
	storage := &fakeModuleStorage{modules: map[string]*moduletypes.Module{
		moduleName: newStorageModule(s.T(), moduleName, "", ""),
	}}
	mgr := &fakeModuleManager{enabled: map[string]bool{moduleName: true}}
	cr := newModuleCR(moduleName, []string{"alpha"}, "")

	// Hard error rejected.
	cfgErr := newModuleConfigFull(moduleName, boolPtr(true), "alpha", "")
	cfgErr.Spec.Settings = v1alpha1.MakeMappedFields(map[string]any{"foo": "bar"})
	resp := s.submit(storage, mgr, moduledependency.NewIExtenderMock(s.T()), false,
		newModuleConfigAdmissionReview("UPDATE", cfgErr, newModuleConfigFull(moduleName, boolPtr(true), "alpha", "")), cr)
	assertResponse(s.T(), resp, false, "spec.version is required when spec.settings are specified")

	// Warning surfaced and allowed.
	validator := moduleconfig.NewValidator(nil, conversion.NewConversionsStore())
	handler := newTestHandlerWithValidator(s.T(), storage, mgr, moduledependency.NewIExtenderMock(s.T()), false, nil, validator, cr)
	cfgWarn := newModuleConfigFull(moduleName, boolPtr(true), "alpha", "")
	cfgWarn.Spec.Version = 1
	resp = callHandler(s.T(), handler, newModuleConfigAdmissionReview("UPDATE", cfgWarn, newModuleConfigFull(moduleName, boolPtr(true), "alpha", "")))
	assertResponse(s.T(), resp, true, "")
	s.Contains(strings.Join(resp.Warnings, " "), "spec.version has no effect without spec.settings")

	// Missing storage module still returns accumulated warnings.
	resp = s.submit(&fakeModuleStorage{modules: map[string]*moduletypes.Module{}}, mgr, moduledependency.NewIExtenderMock(s.T()), false,
		newModuleConfigAdmissionReview("UPDATE", newModuleConfigFull(moduleName, boolPtr(true), "", ""), newModuleConfigFull(moduleName, boolPtr(true), "", "")),
		newModuleCR(moduleName, []string{"alpha", "beta"}, ""))
	assertResponse(s.T(), resp, true, "")
	s.Contains(strings.Join(resp.Warnings, " "), "multiple sources")
}

type moduleConfigValidationHandlerV2Suite struct {
	suite.Suite
}

func TestModuleConfigValidationHandlerV2(t *testing.T) {
	suite.Run(t, new(moduleConfigValidationHandlerV2Suite))
}

func (s *moduleConfigValidationHandlerV2Suite) submit(op, username string, cfg, oldCfg *v1alpha1.ModuleConfig) *admissionv1.AdmissionResponse {
	s.T().Helper()
	var obj, oldObj any
	if cfg != nil {
		obj = cfg
	}
	if oldCfg != nil {
		oldObj = oldCfg
	}
	review := newModuleConfigAdmissionReview(op, obj, oldObj)
	review.Request.UserInfo = authenticationv1.UserInfo{Username: username}
	return callHandler(s.T(), moduleConfigValidationHandlerV2(), review)
}

func (s *moduleConfigValidationHandlerV2Suite) TestMigratedConfigLockedToSystemAccounts() {
	const user = "kubernetes-admin"
	migrated := map[string]string{v1alpha1.ModuleConfigAnnotationMigrated: "true"}

	// Regular user cannot update, unmark, create migrated, or delete migrated config.
	assertResponse(s.T(), s.submit("UPDATE", user, newModuleConfig(v2ModuleName, boolPtr(false), migrated), newModuleConfig(v2ModuleName, boolPtr(true), migrated)), false, "change the Module instead")
	assertResponse(s.T(), s.submit("UPDATE", user, newModuleConfig(v2ModuleName, boolPtr(true), nil), newModuleConfig(v2ModuleName, boolPtr(true), migrated)), false, "change the Module instead")
	assertResponse(s.T(), s.submit("CREATE", user, newModuleConfig(v2ModuleName, boolPtr(true), migrated), nil), false, "change the Module instead")
	assertResponse(s.T(), s.submit("DELETE", user, nil, newModuleConfig(v2ModuleName, boolPtr(true), migrated)), false, "change the Module instead")

	// Unmigrated config or system accounts / dhctl are allowed.
	assertResponse(s.T(), s.submit("UPDATE", user, newModuleConfig(v2ModuleName, boolPtr(false), nil), newModuleConfig(v2ModuleName, boolPtr(true), nil)), true, "")
	assertResponse(s.T(), s.submit("UPDATE", "system:serviceaccount:d8-system:cni-migration", newModuleConfig(v2ModuleName, boolPtr(false), migrated), newModuleConfig(v2ModuleName, boolPtr(true), migrated)), true, "")
	assertResponse(s.T(), s.submit("UPDATE", "dhctl", newModuleConfig(v2ModuleName, boolPtr(false), migrated), newModuleConfig(v2ModuleName, boolPtr(true), migrated)), true, "")
}
