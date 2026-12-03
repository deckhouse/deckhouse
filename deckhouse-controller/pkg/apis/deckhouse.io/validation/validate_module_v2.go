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

	"github.com/flant/addon-operator/pkg/values/validation"
	kwhhttp "github.com/slok/kubewebhook/v2/pkg/http"
	kwhmodel "github.com/slok/kubewebhook/v2/pkg/model"
	kwhvalidating "github.com/slok/kubewebhook/v2/pkg/webhook/validating"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/deckhouse/module-sdk/pkg/settingscheck"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/lifecycle/gate"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/schedule"
	packageschema "github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/values/schema"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/values/schema/cel"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/registry"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/addonutils"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1beta1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/helpers"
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

	wh, _ := kwhvalidating.NewWebhook(kwhvalidating.WebhookConfig{
		ID:        "module-operations",
		Validator: kwhvalidating.ValidatorFunc(validator.validate),
		// logger is nil, because webhook has Info level for reporting about http handler
		// and we get a log of useless spam here. So we decided to use Noop logger here
		Logger: nil,
		Obj:    &v1beta1.Module{},
	})

	return kwhhttp.MustHandlerFor(kwhhttp.HandlerConfig{Webhook: wh, Logger: nil})
}

// validate is the admission entrypoint.
func (v *moduleValidatorV2) validate(ctx context.Context, review *kwhmodel.AdmissionReview, obj metav1.Object) (*kwhvalidating.ValidatorResult, error) {
	module, ok := obj.(*v1beta1.Module)
	if !ok {
		return nil, fmt.Errorf("expect Module as unstructured, got %T", obj)
	}

	switch review.Operation {
	case kwhmodel.OperationDelete:
		return v.validateDelete(ctx, module)

	case kwhmodel.OperationConnect, kwhmodel.OperationUnknown:
		return rejectResult(fmt.Sprintf("operation '%s' is not applicable", review.Operation))
	}

	// no sense to check an already deleted module
	if !module.DeletionTimestamp.IsZero() {
		return allowResult(nil)
	}

	var oldModule *v1beta1.Module
	if review.Operation == kwhmodel.OperationUpdate {
		oldModule = new(v1beta1.Module)
		if err := decodeOldObject(review.OldObjectRaw, oldModule); err != nil {
			return nil, err
		}
	}

	if res, err := v.validateApplyGuards(ctx, module, oldModule); res != nil || err != nil {
		return res, err
	}

	at, pending := checkedVersions(module, oldModule)

	// unlike a ModuleConfig, a Module names its version, so a version that does not exist is the user's mistake
	version, reason, err := v.versionFor(ctx, module, at)
	if err != nil {
		return nil, err
	}
	if version == nil {
		return rejectResult(reason)
	}

	target := &moduleTarget{module: module, version: version, at: at}

	warnings, res, err := v.validatePackage(ctx, target, oldModule)
	if res != nil || err != nil {
		return res, err
	}

	warnings = append(warnings, v.pendingModuleUpdateWarnings(ctx, module, pending)...)

	if res, err := v.validateVersionChange(ctx, target, oldModule); res != nil || err != nil {
		return res, err
	}

	return allowResult(warnings)
}

// validateDelete runs the control-plane-manager guards and the disable confirmation.
func (v *moduleValidatorV2) validateDelete(ctx context.Context, module *v1beta1.Module) (*kwhvalidating.ValidatorResult, error) {
	if res, err := v.validateDeleteGuards(ctx, module); res != nil || err != nil {
		return res, err
	}

	if hasAllowDisablingAnnotation(module.Annotations) || !v.packages.IsPackageEnabled(module.Name) {
		return allowResult(nil)
	}

	version, _, err := v.versionFor(ctx, module, module.TargetVersion())
	if err != nil {
		return nil, err
	}
	if version == nil {
		return allowResult(nil)
	}

	if res, err := confirmationRejection(&moduleTarget{module: module, version: version, at: module.TargetVersion()}); res != nil || err != nil {
		return res, err
	}

	return allowResult(nil)
}

// validateApplyGuards runs the control-plane-manager migration guards on CREATE and UPDATE.
func (v *moduleValidatorV2) validateApplyGuards(ctx context.Context, module, oldModule *v1beta1.Module) (*kwhvalidating.ValidatorResult, error) {
	if module.Name != controlPlaneManagerModuleName {
		return nil, nil
	}

	settings, oldSettings := moduleSettings(module), moduleSettings(oldModule)
	if res, err := v.shared.validateControlPlaneManagerKubernetesVersion(ctx, settings, oldSettings); res != nil || err != nil {
		return res, err
	}
	if res, err := v.shared.validateControlPlaneManagerNetwork(ctx, settings, oldSettings, module.Annotations); res != nil || err != nil {
		return res, err
	}

	return v.shared.validateControlPlaneManagerClusterDomain(ctx, settings, oldSettings)
}

// validateDeleteGuards runs the control-plane-manager migration guards on DELETE.
func (v *moduleValidatorV2) validateDeleteGuards(ctx context.Context, module *v1beta1.Module) (*kwhvalidating.ValidatorResult, error) {
	if module.Name != controlPlaneManagerModuleName {
		return nil, nil
	}

	settings := moduleSettings(module)
	if res, err := v.shared.validateControlPlaneManagerKubernetesVersion(ctx, nil, settings); res != nil || err != nil {
		return res, err
	}
	if res, err := v.shared.validateControlPlaneManagerNetwork(ctx, nil, settings, module.Annotations); res != nil || err != nil {
		return res, err
	}

	return v.shared.validateControlPlaneManagerClusterDomainDelete(ctx, settings)
}

// checkedVersions returns the version a request is validated at and the one it only warns about. A create or a version
// change is validated at the version the engine runs the Module at (Module.TargetVersion). A settings edit reaches the
// running version now, so it is validated there, and the automatic update's version, when another one, only warns:
// the settings reach it once it is installed. A dev build has no package version, so the target one stands for it.
func checkedVersions(module, oldModule *v1beta1.Module) (string, string) {
	target := module.TargetVersion()

	var running string
	if module.Status.CurrentVersion != nil {
		running = module.Status.CurrentVersion.Version
	}

	if versionChanged(module, oldModule) || running == "" || registry.IsDevVersion(running) || module.IsEmbedded() {
		return target, ""
	}

	if running == target {
		return running, ""
	}

	return running, target
}

// versionChanged reports a create or a change of the version spec names (repository or version).
func versionChanged(module, oldModule *v1beta1.Module) bool {
	return oldModule == nil ||
		oldModule.Spec.PackageVersion != module.Spec.PackageVersion ||
		oldModule.Spec.PackageRepositoryName != module.Spec.PackageRepositoryName
}

// versionFor finds the package version of the Module at version; a nil version comes with the reason it is missing.
func (v *moduleValidatorV2) versionFor(ctx context.Context, module *v1beta1.Module, version string) (*v1alpha1.ModulePackageVersion, string, error) {
	// named as the module controller names it: the embedded repository keeps one version object
	versionName := fmt.Sprintf("%s-%s", module.Spec.PackageRepositoryName, module.Name)
	if !module.IsEmbedded() {
		versionName = fmt.Sprintf("%s-%s", versionName, version)
	}

	mpv := new(v1alpha1.ModulePackageVersion)
	if err := v.client.Get(ctx, client.ObjectKey{Name: versionName}, mpv); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Sprintf("the '%s' module package version '%s' not found", module.Name, versionName), nil
		}

		return nil, "", fmt.Errorf("get the '%s' module package version: %w", module.Name, err)
	}

	return mpv, "", nil
}

// moduleTarget is the Module a request is about and the package version it is validated at (checkedVersions).
type moduleTarget struct {
	module  *v1beta1.Module
	version *v1alpha1.ModulePackageVersion
	// at is the version the package version stands for.
	at string
}

// installed reports whether the selected version is activated (it may not have run yet), so its
// object can convert older settings.
func (t *moduleTarget) installed() bool {
	current := t.module.Status.CurrentVersion

	return current != nil && current.Version != "" && current.Version == t.at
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

// validatePackage runs the package version checks: draft, settings, then the enabling or disabling transition.
func (v *moduleValidatorV2) validatePackage(ctx context.Context, target *moduleTarget, oldModule *v1beta1.Module) ([]string, *kwhvalidating.ValidatorResult, error) {
	module := target.module

	if target.version.IsDraft() {
		reject, err := rejectResult(fmt.Sprintf("the '%s' module package version '%s' is draft", module.Name, target.version.Name))
		return nil, reject, err
	}

	warnings, res, err := v.validateSettings(ctx, target, oldModule)
	if res != nil || err != nil {
		return nil, res, err
	}

	currentEnabled := v.packages.IsPackageEnabled(module.Name)
	oldEnabled := currentEnabled || (oldModule != nil && enabledOr(oldModule, false))
	newEnabled := enabledOr(module, currentEnabled)

	if !oldEnabled && newEnabled {
		if res, err := v.validateEnabling(target); res != nil || err != nil {
			return nil, res, err
		}
	}

	if oldEnabled && !newEnabled && !hasAllowDisablingAnnotation(module.Annotations) && (oldModule == nil || !hasAllowDisablingAnnotation(oldModule.Annotations)) {
		if res, err := confirmationRejection(target); res != nil || err != nil {
			return nil, res, err
		}
	}

	return warnings, nil, nil
}

// validateSettings checks the settings against the package version: they are converted from the
// request's settings version to the latest one by the conversions the version publishes, then checked
// against its schema and, on UPDATE, its transition rules, both sides at the latest version.
func (v *moduleValidatorV2) validateSettings(ctx context.Context, target *moduleTarget, oldModule *v1beta1.Module) ([]string, *kwhvalidating.ValidatorResult, error) {
	module := target.module

	if target.dev() {
		return v.validateByObject(ctx, module)
	}

	converter, err := settingsConverter(target.version.Status.PackageSchemas)
	if err != nil {
		return nil, nil, fmt.Errorf("the '%s' module settings conversions: %w", module.Name, err)
	}

	settings, err := convertSettingsToLatest(converter, module.Spec.SettingsVersion, module.Spec.Settings.GetMap())
	if err != nil {
		reject, err := rejectResult(fmt.Sprintf("spec.settings are not valid: %v", err))
		return nil, reject, err
	}

	warnings := obsoleteSettingsWarnings("spec.settingsVersion", module.Spec.SettingsVersion, module.Spec.Settings.GetMap(), converter)
	if target.installed() {
		objectWarnings, res, err := v.validateByObject(ctx, module)
		if res != nil || err != nil {
			return nil, res, err
		}

		warnings = append(warnings, objectWarnings...)
	}

	storage, err := settingsSchemaStorage(target.version.Status.PackageSchemas)
	if err != nil {
		return nil, nil, fmt.Errorf("the '%s' module settings schema: %w", module.Name, err)
	}
	if storage == nil {
		return warnings, nil, nil
	}

	// a running version is checked by its object, which converts older settings with the same chain
	if !target.installed() {
		if err := storage.ValidateConfigValues(module.Name, addonutils.Values{module.Name: settings}); err != nil {
			reject, err := rejectResult(fmt.Sprintf("spec.settings are not valid: %v", err))
			return nil, reject, err
		}
	}

	schema := storage.Schemas[validation.ConfigValuesSchema]
	if oldModule == nil || schema == nil {
		return warnings, nil, nil
	}

	// transition rules compare like with like, so both sides go to the latest version; old settings
	// the chain cannot convert (written for a later version) have nothing to compare with
	oldSettings, err := convertSettingsToLatest(converter, oldModule.Spec.SettingsVersion, oldModule.Spec.Settings.GetMap())
	if err != nil {
		return warnings, nil, nil
	}

	// checked here even for an installed version: its object validates nothing while the engine holds none, as after
	// a restart, so the transition rules would be skipped
	errs, celErr := cel.ValidateTransition(schema, settings, oldSettings)
	if celErr != nil {
		reject, err := rejectResult(fmt.Sprintf("cel transition validation: %v", celErr))
		return nil, reject, err
	}

	if target.ranBefore() {
		validation.ApplyDefaults(oldSettings, schema)
		validation.ApplyDefaults(settings, schema)
		errs = append(errs, packageschema.CheckImmutable(schema, oldSettings, settings)...)
	}

	if len(errs) > 0 {
		reject, err := rejectResult(fmt.Sprintf("spec.settings are not valid (version %d): %s", latestSettingsVersion(converter), errors.Join(errs...)))
		return nil, reject, err
	}

	return warnings, nil, nil
}

// validateByObject checks the settings with the activated object, which converts older settings.
func (v *moduleValidatorV2) validateByObject(ctx context.Context, module *v1beta1.Module) ([]string, *kwhvalidating.ValidatorResult, error) {
	res, err := v.packages.ValidatePackageSettings(ctx, module.Name, module.Spec.SettingsVersion, module.Spec.Settings.GetMap())
	if err != nil {
		return nil, nil, fmt.Errorf("validate the '%s' module settings: %w", module.Name, err)
	}

	if !res.Valid {
		reject, err := rejectResult(res.Message)
		return nil, reject, err
	}

	return res.Warnings, nil, nil
}

// validateEnabling runs the checks a disabled module must pass to be enabled: experimental gate, requirements, exclusive group.
func (v *moduleValidatorV2) validateEnabling(target *moduleTarget) (*kwhvalidating.ValidatorResult, error) {
	name := target.module.Name

	meta := target.version.Status.PackageMetadata
	if meta == nil {
		return nil, nil
	}

	if target.version.IsModuleExperimental() && !v.settings.ExperimentalModuleAllowed(name) {
		return rejectResult(experimentalRejectMessage(name))
	}

	constraints, err := meta.ToScheduleConstraints()
	if err != nil {
		return rejectResult(fmt.Sprintf("the '%s' module requirements: %v", name, err))
	}

	if err := v.packages.CheckConstraints(name, constraints); err != nil {
		return rejectResult(fmt.Sprintf("the '%s' module requirements are not met: %s", name, gate.ConstraintMessage(err)))
	}

	if meta.ExclusiveGroup != "" {
		if err := v.packages.ValidateModuleExclusiveGroup(meta.ExclusiveGroup); err != nil {
			return rejectResult(fmt.Sprintf("can't enable module %q: exclusiveGroup %s: %v", name, meta.ExclusiveGroup, err))
		}
	}

	return nil, nil
}

// validateVersionChange gates a change of spec.packageVersion by the compatibility rules (checkVersionCompatibility).
// An embedded module has no version to choose.
func (v *moduleValidatorV2) validateVersionChange(ctx context.Context, target *moduleTarget, oldModule *v1beta1.Module) (*kwhvalidating.ValidatorResult, error) {
	module := target.module

	if oldModule == nil || module.IsEmbedded() || oldModule.IsEmbedded() || !versionChanged(module, oldModule) {
		return nil, nil
	}

	var rules *v1alpha1.PackageVersionCompatibilityRules
	if target.version.Status.PackageMetadata != nil {
		rules = target.version.Status.PackageMetadata.Compatibility
	}

	var running string
	if module.Status.CurrentVersion != nil {
		running = module.Status.CurrentVersion.Version
	}

	left := leftVersions(running, oldModule.TargetVersion())
	if err := checkVersionCompatibility(ctx, left, target.at, rules, v.previousRules(oldModule)); err != nil {
		return rejectResult(fmt.Sprintf("the '%s' module: %v", module.Name, err))
	}

	return nil, nil
}

// pendingModuleUpdateWarnings warns when the settings will block the update the automatic update heads to
// (pendingUpdateWarnings); none without one, or when its package version is gone or cannot be read.
func (v *moduleValidatorV2) pendingModuleUpdateWarnings(ctx context.Context, module *v1beta1.Module, pending string) []string {
	if pending == "" {
		return nil
	}

	version, _, err := v.versionFor(ctx, module, pending)
	if err != nil || version == nil {
		return nil
	}

	return pendingUpdateWarnings(module.Name, pending, version.Status.PackageSchemas, module.Spec.SettingsVersion, module.Spec.Settings.GetMap())
}

// previousRules reads the rules of a version the request leaves, from the repository the previous spec named.
func (v *moduleValidatorV2) previousRules(oldModule *v1beta1.Module) compatibilityRules {
	return func(ctx context.Context, version string) (*v1alpha1.PackageVersionCompatibilityRules, error) {
		name := v1alpha1.MakeModulePackageVersionName(oldModule.Spec.PackageRepositoryName, oldModule.Name, version)

		mpv := new(v1alpha1.ModulePackageVersion)
		if err := v.client.Get(ctx, client.ObjectKey{Name: name}, mpv); err != nil {
			if apierrors.IsNotFound(err) {
				return nil, nil
			}

			return nil, fmt.Errorf("get previous module package version '%s': %w", name, err)
		}

		if mpv.Status.PackageMetadata == nil {
			return nil, nil
		}

		return mpv.Status.PackageMetadata.Compatibility, nil
	}
}

// confirmationRejection rejects when the package version asks for disable confirmation.
func confirmationRejection(target *moduleTarget) (*kwhvalidating.ValidatorResult, error) {
	if target.version.Status.PackageMetadata == nil {
		return nil, nil
	}

	subject := fmt.Sprintf("the '%s' module", target.module.Name)

	return packageDisableRejection(target.version.Status.PackageMetadata.DisableOptions, v1beta1.ModuleKind, subject)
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
