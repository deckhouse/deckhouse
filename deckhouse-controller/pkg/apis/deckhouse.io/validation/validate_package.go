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
	"fmt"
	"net/http"
	"reflect"
	"strings"

	"github.com/flant/addon-operator/pkg/values/validation"
	"github.com/go-openapi/spec"
	kwhhttp "github.com/slok/kubewebhook/v2/pkg/http"
	kwhmodel "github.com/slok/kubewebhook/v2/pkg/model"
	kwhvalidating "github.com/slok/kubewebhook/v2/pkg/webhook/validating"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/deckhouse/module-sdk/pkg/settingscheck"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/values/schema/cel"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/registry"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/addonutils"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/go_lib/configtools/conversion"
)

// The checks the Application and the Module webhooks share: settings validation, compatibility of a version change,
// disable confirmation, and UPDATE old-object decoding.

// deckhouseServiceAccount is the identity Deckhouse writes its objects under.
const deckhouseServiceAccount = "system:serviceaccount:d8-system:deckhouse"

// rejectionError marks an admission denial, distinguishing user mistakes from internal errors.
type rejectionError struct {
	msg string
}

func (e rejectionError) Error() string { return e.msg }

func reject(msg string) error {
	return rejectionError{msg: msg}
}

func rejectf(format string, args ...any) error {
	return rejectionError{msg: fmt.Sprintf(format, args...)}
}

// newValidatingHandler wraps validate into a kubewebhook HTTP handler, mapping rejectionError to an admission denial.
func newValidatingHandler(
	id string,
	obj metav1.Object,
	validate func(ctx context.Context, review *kwhmodel.AdmissionReview, obj metav1.Object) ([]string, error),
) http.Handler {
	vf := kwhvalidating.ValidatorFunc(func(ctx context.Context, review *kwhmodel.AdmissionReview, o metav1.Object) (*kwhvalidating.ValidatorResult, error) {
		warnings, err := validate(ctx, review, o)
		if err == nil {
			return allowResult(warnings)
		}

		var rej rejectionError
		if errors.As(err, &rej) {
			return rejectResult(rej.Error())
		}

		return nil, err
	})

	wh, _ := kwhvalidating.NewWebhook(kwhvalidating.WebhookConfig{
		ID:        id,
		Validator: vf,
		// logger is nil, because webhook has Info level for reporting about http handler
		// and we get a log of useless spam here. So we decided to use Noop logger here
		Logger: nil,
		Obj:    obj,
	})

	return kwhhttp.MustHandlerFor(kwhhttp.HandlerConfig{Webhook: wh, Logger: nil})
}

// compatibilityRules reads the compatibility rules of a version a request leaves; nil, the defaults, when it is gone.
type compatibilityRules func(ctx context.Context, version string) (*v1alpha1.PackageVersionCompatibilityRules, error)

// leftVersions returns the versions the engine may move from: the running one, unless a dev build, and heading, the
// one it was heading to, which may be activated before the status shows it.
func leftVersions(running, heading string) []string {
	if running == "" || running == heading || registry.IsDevVersion(running) {
		return []string{heading}
	}

	return []string{running, heading}
}

// checkedVersions returns the version a request is validated at and the one it only warns about. A create or a version
// change (changed) is validated at target, the version the engine runs the package at (TargetVersion). A settings
// edit reaches the running version now, so it is validated there, and target, when another one, only warns: the
// settings reach it once it is installed.
func checkedVersions(changed bool, running, target string) (string, string) {
	if changed || running == "" {
		return target, ""
	}

	if running == target {
		return running, ""
	}

	return running, target
}

// checkVersionCompatibility gates a move to wanted by the rules of every version left, in either direction; an
// upgrade to a version whose rules, target, set upgrade.from is gated by that constraint instead, as the automatic
// update is.
func checkVersionCompatibility(ctx context.Context, left []string, wanted string, target *v1alpha1.PackageVersionCompatibilityRules, rulesOf compatibilityRules, compatible func(*v1alpha1.PackageVersionCompatibilityRules, string, string, *v1alpha1.PackageVersionCompatibilityRules) bool) error {
	for _, current := range left {
		if current == wanted {
			continue
		}

		rules, err := rulesOf(ctx, current)
		if err != nil {
			return err
		}

		if !compatible(rules, current, wanted, target) {
			return rejectf("incompatible version: current=%s target=%s", current, wanted)
		}
	}

	return nil
}

// pendingUpdateWarnings checks the settings of a settings edit against the version an automatic update is heading to,
// which runs them only once it is installed: settings it rejects do not break the running version, so they are
// admitted with a warning that they will block that update.
func pendingUpdateWarnings(name, pending string, schemas *v1alpha1.PackageVersionStatusSchemas, settingsVersion int, settings map[string]any) []string {
	if err := validateSettingsSchema(name, schemas, settingsVersion, settings); err != nil {
		return []string{fmt.Sprintf("spec.settings will block the update to %s: %v", pending, err)}
	}

	return nil
}

// validateSettingsSchema converts the settings to the latest settings version of a package version and validates them
// against its settings schema; none to validate without one.
func validateSettingsSchema(name string, schemas *v1alpha1.PackageVersionStatusSchemas, settingsVersion int, settings map[string]any) error {
	converter, err := settingsConverter(schemas)
	if err != nil {
		return err
	}

	converted, err := convertSettingsToLatest(converter, settingsVersion, settings)
	if err != nil {
		return err
	}

	storage, err := settingsSchemaStorage(schemas)
	if err != nil || storage == nil {
		return err
	}

	return storage.ValidateConfigValues(name, addonutils.Values{name: converted})
}

type settingsRuntime interface {
	ValidatePackageSettings(ctx context.Context, name string, settingsVersion int, settings addonutils.Values) (settingscheck.Result, error)
}

type packageSettingsInput struct {
	name            string
	runtimeName     string
	schemas         *v1alpha1.PackageVersionStatusSchemas
	settingsVersion int
	settings        map[string]any
	hasOld          bool
	oldVersion      int
	oldSettings     map[string]any
	installed       bool
	runtime         settingsRuntime
}

type validatedSettings struct {
	values    map[string]any
	schema    *spec.Schema
	converter *conversion.Converter
	warnings  []string
}

// validatePackageSettings converts settings to the latest version, validates against the runtime object (if
// installed) or schema, runs CEL transition rules on UPDATE, and returns converted values/schema for immutability checks.
func validatePackageSettings(ctx context.Context, in packageSettingsInput) (validatedSettings, error) {
	converter, err := settingsConverter(in.schemas)
	if err != nil {
		return validatedSettings{}, err
	}

	values, err := convertSettingsToLatest(converter, in.settingsVersion, in.settings)
	if err != nil {
		return validatedSettings{}, rejectf("spec.settings are not valid: %v", err)
	}

	warnings := obsoleteSettingsWarnings("spec.settingsVersion", in.settingsVersion, in.settings, converter)

	if in.installed && in.runtime != nil {
		res, err := in.runtime.ValidatePackageSettings(ctx, in.runtimeName, in.settingsVersion, in.settings)
		if errors.Is(err, engine.ErrPackageRestoring) {
			return validatedSettings{}, reject(err.Error())
		}

		if err != nil {
			return validatedSettings{}, fmt.Errorf("validate the '%s' settings: %w", in.name, err)
		}

		if !res.Valid {
			return validatedSettings{}, reject(res.Message)
		}

		warnings = append(warnings, res.Warnings...)
	}

	storage, err := settingsSchemaStorage(in.schemas)
	if err != nil || storage == nil {
		return validatedSettings{values: values, converter: converter, warnings: warnings}, err
	}

	if !in.installed {
		if err := storage.ValidateConfigValues(in.name, addonutils.Values{in.name: values}); err != nil {
			return validatedSettings{}, rejectf("spec.settings are not valid: %v", err)
		}
	}

	schema := storage.Schemas[validation.ConfigValuesSchema]
	if in.hasOld && schema != nil {
		// transition rules compare like with like; old settings the chain cannot convert have nothing to compare with
		if oldValues, err := convertSettingsToLatest(converter, in.oldVersion, in.oldSettings); err == nil {
			errs, celErr := cel.ValidateTransition(schema, values, oldValues)
			if celErr != nil {
				return validatedSettings{}, rejectf("cel transition validation: %v", celErr)
			}

			if len(errs) > 0 {
				return validatedSettings{}, rejectf("spec.settings are not valid (version %d): %s", latestSettingsVersion(converter), errors.Join(errs...))
			}
		}
	}

	return validatedSettings{
		values:    values,
		schema:    schema,
		converter: converter,
		warnings:  warnings,
	}, nil
}

// obsoleteSettingsWarnings tells about settings written for an older settings version than the
// latest of converter, or without a version (read as version 1); none for empty settings.
func obsoleteSettingsWarnings(field string, version int, settings map[string]any, converter *conversion.Converter) []string {
	if len(settings) == 0 {
		return nil
	}

	latest := latestSettingsVersion(converter)
	switch {
	case version == 0:
		return []string{fmt.Sprintf("%s is not set, spec.settings are read as version 1: set it, the latest version is %d", field, latest)}
	case version < latest:
		return []string{fmt.Sprintf("%s=%d is obsolete. Please migrate spec.settings to the latest version %d", field, version, latest)}
	default:
		return nil
	}
}

// settingsConverter builds the converter of the settings conversions a package version
// publishes; nil when it publishes none, its latest settings version being 1.
func settingsConverter(schemas *v1alpha1.PackageVersionStatusSchemas) (*conversion.Converter, error) {
	if schemas == nil || len(schemas.SettingsConversions) == 0 {
		return nil, nil
	}

	conversions := make(map[int][]string, len(schemas.SettingsConversions))
	for _, c := range schemas.SettingsConversions {
		conversions[c.Version] = c.Expr
	}

	converter, err := conversion.NewConverter(conversions)
	if err != nil {
		return nil, fmt.Errorf("build the settings converter: %w", err)
	}

	return converter, nil
}

// latestSettingsVersion is the latest settings version of converter's chain; 1 without one.
func latestSettingsVersion(converter *conversion.Converter) int {
	if converter == nil {
		return 1
	}

	return converter.LatestVersion()
}

// convertSettingsToLatest converts settings written for version (0 reads as 1) to the latest
// settings version of converter, rejecting a version the chain does not know.
func convertSettingsToLatest(converter *conversion.Converter, version int, settings map[string]any) (map[string]any, error) {
	if version == 0 {
		version = 1
	}

	latest := latestSettingsVersion(converter)
	if version < 1 || version > latest {
		return nil, fmt.Errorf("settings version %d is not supported, the latest is %d", version, latest)
	}

	return convertSettings(converter, version, latest, settings)
}

// convertSettings converts settings from version to the later version to; the same version is a no-op.
func convertSettings(converter *conversion.Converter, from, to int, settings map[string]any) (map[string]any, error) {
	if converter == nil || from == to {
		return settings, nil
	}

	// the converter skips a nil document, and an absent spec.settings is exactly
	// the case the chain has to fill in
	if settings == nil {
		settings = make(map[string]any)
	}

	_, converted, err := converter.ConvertTo(from, to, settings)
	if err != nil {
		return nil, fmt.Errorf("convert settings from version %d: %w", from, err)
	}

	return converted, nil
}

// settingsSchemaStorage builds a schema storage from a package version's settings schema; nil when it publishes none.
func settingsSchemaStorage(schemas *v1alpha1.PackageVersionStatusSchemas) (*validation.SchemaStorage, error) {
	if schemas == nil || schemas.SettingsSchema == nil || schemas.SettingsSchema.OpenAPIV3Schema == nil {
		return nil, nil
	}

	rawSchema, err := json.Marshal(schemas.SettingsSchema.OpenAPIV3Schema)
	if err != nil {
		return nil, fmt.Errorf("get settings schema: %w", err)
	}

	storage, err := validation.NewSchemaStorage(rawSchema, nil)
	if err != nil {
		return nil, fmt.Errorf("create storage schema: %w", err)
	}

	return storage, nil
}

// hasRun reports whether a package has run: status.lastAppliedConfiguration is the checkpoint
// written after a successful run. Present means any bytes, so {} (no settings) counts;
// status.currentVersion is no signal: it is written at activation, before the first run.
func hasRun(lastApplied runtime.RawExtension) bool {
	return len(lastApplied.Raw) > 0
}

// packageDisableRejection rejects disabling a package whose options ask for confirmation; kind names the object to annotate.
func packageDisableRejection(options *v1alpha1.PackageDisableOptions, kind, subject string) error {
	if options == nil || !options.Confirmation {
		return nil
	}

	reason := subject + " requires confirmation to be disabled"
	if options.Messages != nil && strings.TrimSpace(options.Messages.En) != "" {
		reason = strings.TrimSpace(options.Messages.En)
	}

	if !strings.HasSuffix(reason, ".") {
		reason += "."
	}

	return rejectf("%s Please annotate %s with `%s=true` if you're sure that you want to disable it.", reason, kind, v1alpha1.PackageAnnotationAllowDisabling)
}

// hasAllowDisablingAnnotation reports whether the package object confirms disabling.
func hasAllowDisablingAnnotation(annotations map[string]string) bool {
	_, ok := annotations[v1alpha1.PackageAnnotationAllowDisabling]
	return ok
}

// decodeOldObject decodes the stored object an UPDATE replaces; failing is the safe direction.
func decodeOldObject(raw []byte, into any) error {
	if len(raw) == 0 {
		return errors.New("update review carries no old object")
	}

	if err := json.Unmarshal(raw, into); err != nil {
		return fmt.Errorf("unmarshal old object: %w", err)
	}

	return nil
}

// decodeOldOnUpdate decodes the stored object on UPDATE; returns nil on other operations.
func decodeOldOnUpdate[T any](review *kwhmodel.AdmissionReview) (*T, error) {
	if review == nil || review.Operation != kwhmodel.OperationUpdate {
		return nil, nil
	}

	oldObj := new(T)
	if err := decodeOldObject(review.OldObjectRaw, oldObj); err != nil {
		return nil, err
	}

	return oldObj, nil
}

// settingsUnchanged reports whether spec.settingsVersion and spec.settings match the stored object.
func settingsUnchanged(version, oldVersion int, settings, oldSettings *v1alpha1.MappedFields) bool {
	return version == oldVersion && reflect.DeepEqual(settings.GetMap(), oldSettings.GetMap())
}
