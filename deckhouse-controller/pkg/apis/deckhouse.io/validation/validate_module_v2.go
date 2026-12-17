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
	"errors"
	"fmt"
	"net/http"
	"reflect"

	"github.com/Masterminds/semver/v3"
	"github.com/flant/addon-operator/pkg/values/validation"
	"github.com/go-openapi/spec"
	kwhmodel "github.com/slok/kubewebhook/v2/pkg/model"
	kwhvalidating "github.com/slok/kubewebhook/v2/pkg/webhook/validating"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/deckhouse/module-sdk/pkg/settingscheck"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/lifecycle/gate"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/schedule"
	packageschema "github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/values/schema"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/registry"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/addonutils"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1beta1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/helpers"
	"github.com/deckhouse/deckhouse/go_lib/configtools/conversion"
	metricsstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
)

// modulePackageManager is what the Module v2 webhooks read from the package runtime.
type modulePackageManager interface {
	IsPackageEnabled(name string) bool
	GetEnabledModuleNames() []string
	ValidatePackageSettings(ctx context.Context, name string, settingsVersion int, settings addonutils.Values) (settingscheck.Result, error)
	CheckConstraints(name string, constraints schedule.Constraints) error
	ValidateModuleExclusiveGroup(group string) error
}

// packageModuleManager serves the addon-operator-shaped moduleManager from the package runtime.
type packageModuleManager struct {
	modulePackageManager
}

// IsModuleEnabled reports whether the runtime scheduler enabled the module.
func (m packageModuleManager) IsModuleEnabled(name string) bool {
	return m.IsPackageEnabled(name)
}

// moduleValidatorV2 validates a Module edit; the deckhouse service account is excluded by the webhook configuration.
type moduleValidatorV2 struct {
	client   client.Client
	packages modulePackageManager
	settings *helpers.DeckhouseSettingsContainer
	// the control-plane-manager guards, the update policy check and the metric read nothing else
	shared *moduleConfigValidator
}

// moduleValidationHandlerV2 validates Module admission requests against the package version the Module runs.
func moduleValidationHandlerV2(
	cli client.Client,
	packages modulePackageManager,
	metricStorage metricsstorage.Storage,
	settings *helpers.DeckhouseSettingsContainer,
) http.Handler {
	validator := &moduleValidatorV2{
		client:   cli,
		packages: packages,
		settings: settings,
		shared: &moduleConfigValidator{
			client:        cli,
			moduleManager: packageModuleManager{packages},
			metricStorage: metricStorage,
		},
	}

	return newValidatingHandler("module-operations", &v1beta1.Module{}, validator.validate)
}

// validate is the admission entrypoint.
func (v *moduleValidatorV2) validate(ctx context.Context, review *kwhmodel.AdmissionReview, obj metav1.Object) ([]string, error) {
	module, ok := obj.(*v1beta1.Module)
	if !ok {
		return nil, fmt.Errorf("expect Module as unstructured, got %T", obj)
	}

	switch review.Operation {
	case kwhmodel.OperationDelete:
		return nil, v.validateDelete(ctx, module)
	case kwhmodel.OperationConnect, kwhmodel.OperationUnknown:
		return nil, rejectf("operation '%s' is not applicable", review.Operation)
	}

	oldModule, err := decodeOldOnUpdate[v1beta1.Module](review)
	if err != nil {
		return nil, err
	}
	if oldModule != nil && reflect.DeepEqual(module.Spec, oldModule.Spec) &&
		(!module.DeletionTimestamp.IsZero() || module.Annotations[v1alpha1.PackageAnnotationForceRemove] == "true") {
		return nil, nil
	}

	if err := validateModuleVersion(module); err != nil {
		return nil, reject(err.Error())
	}

	if err := v.validateApplyGuards(ctx, module, oldModule); err != nil {
		return nil, err
	}

	target := v.newTarget(module, oldModule)

	// a dev build has no package version, so the target one stands for it; an embedded module runs one version
	running := module.InstalledVersion()
	version, pending := checkedVersions(target.versionChanged || registry.IsDevVersion(running) || module.IsEmbedded(),
		running, module.TargetVersion())

	// unlike a ModuleConfig, a Module names its version, so a version that does not exist is the user's mistake
	mpv, mpvName, err := v.findMPV(ctx, module, module.Spec.PackageRepositoryName, version)
	if err != nil {
		return nil, err
	}
	if mpv == nil {
		return nil, rejectf("the '%s' module package version '%s' not found", module.Name, mpvName)
	}
	if mpv.IsDraft() {
		return nil, rejectf("the '%s' module package version '%s' is draft", module.Name, mpv.Name)
	}

	target.mpv, target.version = mpv, version

	var warnings []string
	if target.settingsChanged() {
		warnings, err = v.validateSettings(ctx, target, pending)
		if err != nil {
			return nil, err
		}
	}

	if err := v.validateEnablement(target); err != nil {
		return nil, err
	}

	if err := v.validateVersionChange(ctx, target); err != nil {
		return nil, err
	}

	return warnings, nil
}

// validateModuleVersion checks the embedded selector or the external package's semantic version.
func validateModuleVersion(module *v1beta1.Module) error {
	if module.IsEmbedded() {
		if module.Spec.PackageVersion != v1beta1.EmbeddedModuleVersion {
			return fmt.Errorf("spec.packageVersion must be %q for embedded modules", v1beta1.EmbeddedModuleVersion)
		}

		return nil
	}

	if _, err := semver.NewVersion(module.Spec.PackageVersion); err != nil {
		return fmt.Errorf("spec.packageVersion must be a semantic version: %w", err)
	}

	return nil
}

// validateDelete runs the control-plane-manager guards and the disable confirmation.
func (v *moduleValidatorV2) validateDelete(ctx context.Context, module *v1beta1.Module) error {
	if err := v.validateDeleteGuards(ctx, module); err != nil {
		return err
	}

	if hasAllowDisablingAnnotation(module.Annotations) || !v.packages.IsPackageEnabled(module.Name) {
		return nil
	}

	mpv, _, err := v.findMPV(ctx, module, module.Spec.PackageRepositoryName, module.TargetVersion())
	if err != nil || mpv == nil || mpv.Status.PackageMetadata == nil {
		return err
	}

	return packageDisableRejection(mpv.Status.PackageMetadata.DisableOptions, v1beta1.ModuleKind, fmt.Sprintf("the '%s' module", module.Name))
}

// validateApplyGuards runs the control-plane-manager migration guards on CREATE and UPDATE.
func (v *moduleValidatorV2) validateApplyGuards(ctx context.Context, module, oldModule *v1beta1.Module) error {
	if module.Name != controlPlaneManagerModuleName {
		return nil
	}

	settings, oldSettings := moduleSettings(module), moduleSettings(oldModule)
	if err := resultToErr(v.shared.validateControlPlaneManagerKubernetesVersion(ctx, settings, oldSettings)); err != nil {
		return err
	}
	if err := resultToErr(v.shared.validateControlPlaneManagerNetwork(ctx, settings, oldSettings, module.Annotations)); err != nil {
		return err
	}

	return resultToErr(v.shared.validateControlPlaneManagerClusterDomain(ctx, settings, oldSettings))
}

// validateDeleteGuards runs the control-plane-manager migration guards on DELETE.
func (v *moduleValidatorV2) validateDeleteGuards(ctx context.Context, module *v1beta1.Module) error {
	if module.Name != controlPlaneManagerModuleName {
		return nil
	}

	settings := moduleSettings(module)
	if err := resultToErr(v.shared.validateControlPlaneManagerKubernetesVersion(ctx, nil, settings)); err != nil {
		return err
	}
	if err := resultToErr(v.shared.validateControlPlaneManagerNetwork(ctx, nil, settings, module.Annotations)); err != nil {
		return err
	}

	return resultToErr(v.shared.validateControlPlaneManagerClusterDomainDelete(ctx, settings))
}

func resultToErr(res *kwhvalidating.ValidatorResult, err error) error {
	if err != nil {
		return err
	}
	if res != nil && !res.Valid {
		return reject(res.Message)
	}
	return nil
}

// findMPV finds the ModulePackageVersion of module in repo at version; returns (nil, name, nil) when not found.
func (v *moduleValidatorV2) findMPV(ctx context.Context, module *v1beta1.Module, repo, version string) (*v1alpha1.ModulePackageVersion, string, error) {
	// named as the module controller names it: the embedded repository keeps one version object
	name := fmt.Sprintf("%s-%s", repo, module.Name)
	if !module.IsEmbedded() {
		name = v1alpha1.MakeModulePackageVersionName(repo, module.Name, version)
	}

	mpv := new(v1alpha1.ModulePackageVersion)
	if err := v.client.Get(ctx, client.ObjectKey{Name: name}, mpv); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, name, nil
		}

		return nil, name, fmt.Errorf("get the '%s' module package version: %w", module.Name, err)
	}

	return mpv, name, nil
}

// moduleTarget is the Module a request is about and the package version it is validated at (checkedVersions).
type moduleTarget struct {
	module         *v1beta1.Module
	oldModule      *v1beta1.Module // nil on CREATE and DELETE
	mpv            *v1alpha1.ModulePackageVersion
	version        string
	versionChanged bool
	wasEnabled     bool
	enabled        bool
}

// newTarget describes the request; the package version it is validated at is set once found.
func (v *moduleValidatorV2) newTarget(module, oldModule *v1beta1.Module) *moduleTarget {
	scheduled := v.packages.IsPackageEnabled(module.Name)

	return &moduleTarget{
		module:    module,
		oldModule: oldModule,
		versionChanged: oldModule == nil ||
			oldModule.Spec.PackageVersion != module.Spec.PackageVersion ||
			oldModule.Spec.PackageRepositoryName != module.Spec.PackageRepositoryName,
		wasEnabled: scheduled || (oldModule != nil && enabledOr(oldModule, false)),
		enabled:    enabledOr(module, scheduled),
	}
}

// installed reports whether the selected version is activated (it may not have run yet), so its
// object can convert older settings.
func (t *moduleTarget) installed() bool {
	current := t.module.InstalledVersion()

	version := t.version
	if t.module.IsEmbedded() {
		version = t.mpv.Spec.PackageVersion
	}

	return current != "" && current == version
}

// dev reports whether the activated version is a dev build (registry.DevVersion): no package version
// publishes its schema, so only its object can check settings.
func (t *moduleTarget) dev() bool {
	current := t.module.Status.CurrentVersion

	return current != nil && registry.IsDevVersion(current.Version)
}

// ranBefore reports whether any version has run; one that never ran has frozen no immutable field.
func (t *moduleTarget) ranBefore() bool {
	return hasRun(t.module.Status.LastAppliedConfiguration)
}

// settingsChanged reports whether settings must be validated: on CREATE, on a version change, or when
// spec.settings or spec.settingsVersion changed relative to the stored object. An unchanged edit while
// a new version waits for activation has already been admitted by that version.
func (t *moduleTarget) settingsChanged() bool {
	return t.oldModule == nil ||
		t.versionChanged ||
		!settingsUnchanged(t.module.Spec.SettingsVersion, t.oldModule.Spec.SettingsVersion, t.module.Spec.Settings, t.oldModule.Spec.Settings)
}

// validateEnablement checks the enabled state the request moves to: enabling, or a disable to confirm.
func (v *moduleValidatorV2) validateEnablement(target *moduleTarget) error {
	switch {
	case !target.wasEnabled && target.enabled:
		return v.validateEnabling(target)
	case target.wasEnabled && !target.enabled && !target.disablingAllowed():
		var opts *v1alpha1.PackageDisableOptions
		if target.mpv.Status.PackageMetadata != nil {
			opts = target.mpv.Status.PackageMetadata.DisableOptions
		}
		return packageDisableRejection(opts, v1beta1.ModuleKind, fmt.Sprintf("the '%s' module", target.module.Name))
	}

	return nil
}

// disablingAllowed reports the allow-disabling annotation on the new or the previous spec.
func (t *moduleTarget) disablingAllowed() bool {
	return hasAllowDisablingAnnotation(t.module.Annotations) ||
		(t.oldModule != nil && hasAllowDisablingAnnotation(t.oldModule.Annotations))
}

// validateSettings checks the settings against the package version (or dev runtime object) and warns about pending updates.
func (v *moduleValidatorV2) validateSettings(ctx context.Context, target *moduleTarget, pending string) ([]string, error) {
	module, oldModule := target.module, target.oldModule

	if target.dev() {
		res, err := v.packages.ValidatePackageSettings(ctx, module.Name, module.Spec.SettingsVersion, module.Spec.Settings.GetMap())
		if errors.Is(err, engine.ErrPackageRestoring) {
			if oldModule != nil && oldModule.DisabledAtRest() {
				return nil, reject("settings cannot be validated while the dev module is disabled")
			}

			return nil, reject(err.Error())
		}

		if err != nil {
			return nil, fmt.Errorf("validate the '%s' module settings: %w", module.Name, err)
		}
		if !res.Valid {
			return nil, reject(res.Message)
		}
		return res.Warnings, nil
	}

	in := packageSettingsInput{
		name:            module.Name,
		runtimeName:     module.Name,
		schemas:         target.mpv.Status.PackageSchemas,
		settingsVersion: module.Spec.SettingsVersion,
		settings:        module.Spec.Settings.GetMap(),
		installed:       target.installed() && (oldModule == nil || !oldModule.DisabledAtRest()),
		runtime:         v.packages,
	}
	if oldModule != nil {
		in.hasOld = true
		in.oldVersion = oldModule.Spec.SettingsVersion
		in.oldSettings = oldModule.Spec.Settings.GetMap()
	}

	validated, err := validatePackageSettings(ctx, in)
	if err != nil {
		return nil, err
	}

	if oldModule != nil && target.ranBefore() && validated.schema != nil {
		if err := checkModuleImmutable(validated.schema, validated.converter, validated.values, oldModule); err != nil {
			return nil, err
		}
	}

	if pending != "" {
		if pendingMPV, _, err := v.findMPV(ctx, module, module.Spec.PackageRepositoryName, pending); err == nil && pendingMPV != nil {
			validated.warnings = append(validated.warnings, pendingUpdateWarnings(
				module.Name, pending, pendingMPV.Status.PackageSchemas, module.Spec.SettingsVersion, module.Spec.Settings.GetMap(),
			)...)
		}
	}

	return validated.warnings, nil
}

func checkModuleImmutable(schema *spec.Schema, converter *conversion.Converter, settings map[string]any, oldModule *v1beta1.Module) error {
	oldSettings, err := convertSettingsToLatest(converter, oldModule.Spec.SettingsVersion, oldModule.Spec.Settings.GetMap())
	if err != nil {
		return nil
	}

	validation.ApplyDefaults(oldSettings, schema)
	validation.ApplyDefaults(settings, schema)
	if errs := packageschema.CheckImmutable(schema, oldSettings, settings); len(errs) > 0 {
		return rejectf("spec.settings are not valid (version %d): %s", latestSettingsVersion(converter), errors.Join(errs...))
	}

	return nil
}

// validateEnabling runs the checks a disabled module must pass to be enabled: experimental gate, requirements, exclusive group.
func (v *moduleValidatorV2) validateEnabling(target *moduleTarget) error {
	name := target.module.Name

	meta := target.mpv.Status.PackageMetadata
	if meta == nil {
		return nil
	}

	if target.mpv.IsModuleExperimental() && !v.settings.ExperimentalModuleAllowed(name) {
		return reject(experimentalRejectMessage(name))
	}

	if err := v.checkRequirements(target); err != nil {
		return err
	}

	if meta.ExclusiveGroup != "" {
		if err := v.packages.ValidateModuleExclusiveGroup(meta.ExclusiveGroup); err != nil {
			return rejectf("can't enable module %q: exclusiveGroup %s: %v", name, meta.ExclusiveGroup, err)
		}
	}

	return nil
}

// validateVersionChange gates a spec version change of an UPDATE: between external versions by the compatibility
// rules (checkVersionCompatibility), and of a module that stays enabled by the requirements (enabling checks its own).
func (v *moduleValidatorV2) validateVersionChange(ctx context.Context, target *moduleTarget) error {
	module, oldModule := target.module, target.oldModule

	if oldModule == nil || !target.versionChanged {
		return nil
	}

	// an embedded module has no version to choose
	if !module.IsEmbedded() && !oldModule.IsEmbedded() {
		var rules *v1alpha1.PackageVersionCompatibilityRules
		if target.mpv.Status.PackageMetadata != nil {
			rules = target.mpv.Status.PackageMetadata.Compatibility
		}

		left := leftVersions(module.InstalledVersion(), oldModule.TargetVersion())
		if err := checkVersionCompatibility(ctx, left, target.version, rules, v.previousRules(oldModule), (*v1alpha1.PackageVersionCompatibilityRules).IsModuleCompatibleWith); err != nil {
			return rejectf("the '%s' module: %v", module.Name, err)
		}
	}

	if target.wasEnabled && target.enabled {
		return v.checkRequirements(target)
	}

	return nil
}

// checkRequirements rejects when the scheduler would not admit the requirements of the target version now;
// a version without metadata declares none.
func (v *moduleValidatorV2) checkRequirements(target *moduleTarget) error {
	meta := target.mpv.Status.PackageMetadata
	if meta == nil {
		return nil
	}

	constraints, err := meta.ToScheduleConstraints()
	if err != nil {
		return rejectf("the '%s' module requirements: %v", target.module.Name, err)
	}

	if err := v.packages.CheckConstraints(target.module.Name, constraints); err != nil {
		return rejectf("the '%s' module requirements are not met: %s", target.module.Name, gate.ConstraintMessage(err))
	}

	return nil
}

// previousRules reads the rules of a version the request leaves, from the repository the previous spec named.
func (v *moduleValidatorV2) previousRules(oldModule *v1beta1.Module) compatibilityRules {
	return func(ctx context.Context, version string) (*v1alpha1.PackageVersionCompatibilityRules, error) {
		mpv, _, err := v.findMPV(ctx, oldModule, oldModule.Spec.PackageRepositoryName, version)
		if err != nil || mpv == nil || mpv.Status.PackageMetadata == nil {
			return nil, err
		}

		return mpv.Status.PackageMetadata.Compatibility, nil
	}
}

// enabledOr resolves the module's enabled intent, falling back to def when it is unset.
func enabledOr(module *v1beta1.Module, def bool) bool {
	if module.Spec.Enabled == nil {
		return def
	}

	return *module.Spec.Enabled
}

// moduleSettings returns the settings as written, nil for no module or no settings.
func moduleSettings(module *v1beta1.Module) map[string]any {
	if module == nil || module.Spec.Settings.IsEmpty() {
		return nil
	}

	settings := module.Spec.Settings.GetMap()
	if len(settings) == 0 {
		return nil
	}

	return settings
}
