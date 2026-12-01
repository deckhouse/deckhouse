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
	"fmt"
	"net/http"

	kwhhttp "github.com/slok/kubewebhook/v2/pkg/http"
	kwhmodel "github.com/slok/kubewebhook/v2/pkg/model"
	kwhvalidating "github.com/slok/kubewebhook/v2/pkg/webhook/validating"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/registry"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1beta1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/helpers"
	metricsstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
)

// deckhouseServiceAccount is the identity Deckhouse writes its objects under.
const deckhouseServiceAccount = "system:serviceaccount:d8-system:deckhouse"

// moduleValidationHandlerV2 validates Module admission requests against the package version the Module selects.
func moduleValidationHandlerV2(
	cli client.Client,
	packages modulePackageManager,
	metricStorage metricsstorage.Storage,
	settings *helpers.DeckhouseSettingsContainer,
) http.Handler {
	validator := &moduleValidatorV2Handler{moduleValidatorV2: newModuleValidatorV2(cli, packages, metricStorage, settings)}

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

// moduleValidatorV2Handler validates a Module edit; the deckhouse service account is excluded by the webhook configuration.
type moduleValidatorV2Handler struct {
	*moduleValidatorV2
}

// moduleRequestFrom reads a Module; nil stays nil.
func moduleRequestFrom(module *v1beta1.Module) *moduleRequest {
	if module == nil {
		return nil
	}

	return &moduleRequest{
		name:            module.Name,
		enabled:         module.Spec.Enabled,
		settingsVersion: module.Spec.SettingsVersion,
		versionField:    "spec.settingsVersion",
		kind:            v1beta1.ModuleGVK.Kind,
		settings:        module.Spec.Settings,
		annotations:     module.Annotations,
	}
}

// validate is the admission entrypoint.
func (v *moduleValidatorV2Handler) validate(ctx context.Context, review *kwhmodel.AdmissionReview, obj metav1.Object) (*kwhvalidating.ValidatorResult, error) {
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

	req, oldReq := moduleRequestFrom(module), moduleRequestFrom(oldModule)
	if res, err := v.validateApplyGuards(ctx, req, oldReq); res != nil || err != nil {
		return res, err
	}

	// unlike a ModuleConfig, a Module names its version, so a version that does not exist is the user's mistake
	version, reason, err := v.versionFor(ctx, module)
	if err != nil {
		return nil, err
	}
	if version == nil {
		return rejectResult(reason)
	}

	warnings, res, err := v.validatePackage(ctx, req, oldReq, &moduleTarget{module: module, version: version})
	if res != nil || err != nil {
		return res, err
	}

	if res, err := v.validateVersionChange(ctx, module, oldModule, version); res != nil || err != nil {
		return res, err
	}

	return allowResult(warnings)
}

// validateVersionChange gates a change of spec.packageVersion by the compatibility rules of every version the engine
// may leave for the one it is to run, in either direction; an upgrade to a version whose rules set upgrade.from is
// gated by that constraint instead, as the automatic update is. An embedded module has no version to choose.
func (v *moduleValidatorV2Handler) validateVersionChange(ctx context.Context, module, oldModule *v1beta1.Module, target *v1alpha1.ModulePackageVersion) (*kwhvalidating.ValidatorResult, error) {
	if oldModule == nil || module.IsEmbedded() || oldModule.IsEmbedded() ||
		(oldModule.Spec.PackageVersion == module.Spec.PackageVersion && oldModule.Spec.PackageRepositoryName == module.Spec.PackageRepositoryName) {
		return nil, nil
	}

	var rules *v1alpha1.PackageVersionCompatibilityRules
	if target.Status.PackageMetadata != nil {
		rules = target.Status.PackageMetadata.Compatibility
	}

	wanted := module.TargetVersion()

	for _, current := range moduleLeftVersions(module, oldModule) {
		if current == wanted {
			continue
		}

		previous, err := v.previousModuleCompatibility(ctx, oldModule, current)
		if err != nil {
			return nil, err
		}

		if !previous.IsCompatibleWith(current, wanted, rules) {
			return rejectResult(fmt.Sprintf("incompatible version: current=%s target=%s", current, wanted))
		}
	}

	return nil, nil
}

// moduleLeftVersions returns the versions the engine may move from: the running one, unless a dev build, and the one
// it was heading to, which may be activated before the status shows it.
func moduleLeftVersions(module, oldModule *v1beta1.Module) []string {
	heading := oldModule.TargetVersion()

	running := module.Status.CurrentVersion
	if running == nil || running.Version == "" || running.Version == heading || registry.IsDevVersion(running.Version) {
		return []string{heading}
	}

	return []string{running.Version, heading}
}

// previousModuleCompatibility reads the rules of a version the request leaves, from the repository the previous spec
// named; a vanished version yields nil, so the defaults apply.
func (v *moduleValidatorV2Handler) previousModuleCompatibility(ctx context.Context, oldModule *v1beta1.Module, previous string) (*v1alpha1.PackageVersionCompatibilityRules, error) {
	name := v1alpha1.MakeModulePackageVersionName(oldModule.Spec.PackageRepositoryName, oldModule.Name, previous)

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

// validateDelete runs the control-plane-manager guards and the disable confirmation.
func (v *moduleValidatorV2Handler) validateDelete(ctx context.Context, module *v1beta1.Module) (*kwhvalidating.ValidatorResult, error) {
	req := moduleRequestFrom(module)
	if res, err := v.validateDeleteGuards(ctx, req); res != nil || err != nil {
		return res, err
	}

	if hasAllowDisablingAnnotation(module.Annotations) || !v.packages.IsPackageEnabled(module.Name) {
		return allowResult(nil)
	}

	version, _, err := v.versionFor(ctx, module)
	if err != nil {
		return nil, err
	}
	if version == nil {
		return allowResult(nil)
	}

	if res, err := confirmationRejectionV2(req, &moduleTarget{module: module, version: version}); res != nil || err != nil {
		return res, err
	}

	return allowResult(nil)
}
