/*
Copyright 2025 Flant JSC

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
	kwhmodel "github.com/slok/kubewebhook/v2/pkg/model"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/apps"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/lifecycle/gate"
	packageschema "github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/values/schema"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/validation/resourcerequests"
	"github.com/deckhouse/deckhouse/go_lib/configtools/conversion"
)

const (
	// maxApplicationNameLength limits the instance name: it prefixes the name of every object
	// the application creates, and those must fit the 63-character Kubernetes name limit.
	maxApplicationNameLength = 24

	// namespaceControllerServiceAccount deletes the applications of a namespace being deleted.
	namespaceControllerServiceAccount = "system:serviceaccount:kube-system:namespace-controller"
)

type applicationValidator struct {
	client   client.Client
	packages packageManager
}

// applicationValidationHandler validates Application create, update and delete requests.
func applicationValidationHandler(cli client.Client, manager packageManager) http.Handler {
	validator := &applicationValidator{
		client:   cli,
		packages: manager,
	}

	return newValidatingHandler("application-operations", &v1alpha1.Application{}, validator.validate)
}

func (v *applicationValidator) validate(ctx context.Context, review *kwhmodel.AdmissionReview, obj metav1.Object) ([]string, error) {
	app, ok := obj.(*v1alpha1.Application)
	if !ok {
		return nil, fmt.Errorf("expect Application as unstructured, got %T", obj)
	}

	if review.Operation == kwhmodel.OperationDelete {
		return nil, v.validateDelete(ctx, review, app)
	}

	// The previously stored object is what immutable settings fields are frozen
	// against. It is only present on UPDATE; on CREATE every field is still free.
	oldApp, err := decodeOldOnUpdate[v1alpha1.Application](review)
	if err != nil {
		return nil, err
	}
	if oldApp != nil && reflect.DeepEqual(app.Spec, oldApp.Spec) &&
		(!app.DeletionTimestamp.IsZero() || app.Annotations[v1alpha1.PackageAnnotationForceRemove] == "true") {
		return nil, nil
	}

	if len(app.Name) > maxApplicationNameLength {
		return nil, rejectf("Application name '%s' must be no longer than %d characters", app.Name, maxApplicationNameLength)
	}

	// The autoscaling ranges relate several fields, so they are checked here rather than in
	// the CRD schema: the error names the workload and says how to fix it.
	if problems := resourcerequests.Validate(app.Spec.ResourceRequests); len(problems) > 0 {
		return nil, rejectf("Application '%s/%s' has invalid spec.resourceRequests: %s",
			app.Namespace, app.Name, strings.Join(problems, "; "))
	}

	ap := new(v1alpha1.ApplicationPackage)
	if err := v.client.Get(ctx, client.ObjectKey{Name: app.Spec.PackageName}, ap); err != nil {
		return nil, rejectf("get application package: %v", err)
	}

	adm := newAdmission(app, oldApp)

	warnings, err := v.validateAgainstVersion(ctx, adm)
	if err != nil {
		var rej rejectionError
		if errors.As(err, &rej) {
			// The denial message is the only feedback `kubectl apply` prints, and
			// it arrives without the object it belongs to: name the Application
			// and the package version whose requirements were evaluated, so the
			// rejection is traceable when several manifests are applied at once.
			return nil, rejectf("Application '%s/%s' (package '%s' version '%s'): %s",
				app.Namespace, app.Name, app.Spec.PackageName, adm.version, rej.Error())
		}
		return nil, err
	}

	return warnings, nil
}

// validateDelete rejects deleting a running application whose version asks for disable confirmation,
// unless the application carries the allow-disabling annotation.
func (v *applicationValidator) validateDelete(ctx context.Context, review *kwhmodel.AdmissionReview, app *v1alpha1.Application) error {
	// the controller and the namespace teardown delete applications on their own, a confirmed or a terminating one is let go
	user := review.UserInfo.Username
	if user == deckhouseServiceAccount || user == namespaceControllerServiceAccount ||
		hasAllowDisablingAnnotation(app.Annotations) || !app.DeletionTimestamp.IsZero() {
		return nil
	}

	running := app.InstalledVersion()
	if running == "" {
		return nil
	}

	apv, err := v.findAPV(ctx, app.Spec.PackageRepositoryName, app.Spec.PackageName, running)
	if err != nil || apv == nil || apv.Status.PackageMetadata == nil {
		return err
	}

	subject := fmt.Sprintf("the '%s/%s' application", app.Namespace, app.Name)
	return packageDisableRejection(apv.Status.PackageMetadata.DisableOptions, v1alpha1.ApplicationKind, subject)
}

// admission is what a request is validated against, decided once per request.
type admission struct {
	app *v1alpha1.Application
	// oldApp is the stored object the request replaces; nil on CREATE.
	oldApp *v1alpha1.Application
	// version is the version the engine runs the application at (Application.TargetVersion) on a create and on a spec
	// version change, the running version on any other update: a settings edit reaches the running version now.
	version string
	// pending is the version the automatic update heads to on a settings edit, when it is not the running one: the
	// settings reach it only once it is installed, so it is checked for a warning only.
	pending string
	// installed reports whether version runs, so its object validates the settings instead of the schema.
	installed bool
	// versionChanged reports a create or a spec version change, which gates the step and the requirements.
	versionChanged bool
	// settingsChanged reports whether settings must be validated: on CREATE, on a version change, or when
	// spec.settings or spec.settingsVersion changed relative to the stored object.
	settingsChanged bool
}

// newAdmission decides what the request is validated against.
func newAdmission(app, oldApp *v1alpha1.Application) admission {
	running := app.InstalledVersion()
	versionChanged := oldApp == nil ||
		v1alpha1.MakeApplicationPackageVersionName(oldApp.Spec.PackageRepositoryName, oldApp.Spec.PackageName, oldApp.Spec.PackageVersion) !=
			v1alpha1.MakeApplicationPackageVersionName(app.Spec.PackageRepositoryName, app.Spec.PackageName, app.Spec.PackageVersion)
	version, pending := checkedVersions(versionChanged, running, app.TargetVersion())
	settingsChanged := versionChanged ||
		!settingsUnchanged(app.Spec.SettingsVersion, oldApp.Spec.SettingsVersion, app.Spec.Settings, oldApp.Spec.Settings)

	return admission{
		app:             app,
		oldApp:          oldApp,
		version:         version,
		pending:         pending,
		installed:       running != "" && running == version,
		versionChanged:  versionChanged,
		settingsChanged: settingsChanged,
	}
}

// validateAgainstVersion validates the request against the package version it admits: the settings, and on a create
// or a version change the step and the requirements. The warnings tell about settings of an older settings version.
func (v *applicationValidator) validateAgainstVersion(ctx context.Context, adm admission) ([]string, error) {
	app := adm.app
	apvName := v1alpha1.MakeApplicationPackageVersionName(app.Spec.PackageRepositoryName, app.Spec.PackageName, adm.version)

	apv := new(v1alpha1.ApplicationPackageVersion)
	if err := v.client.Get(ctx, client.ObjectKey{Name: apvName}, apv); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, rejectf("get application package version: %v", err)
		}
		return nil, fmt.Errorf("get application package version: %w", err)
	}

	if apv.IsDraft() {
		return nil, rejectf("application package version '%s' is draft", apvName)
	}

	var warnings []string
	if adm.settingsChanged {
		var err error
		warnings, err = v.validateSettings(ctx, apv, adm)
		if err != nil {
			return nil, err
		}
	}

	// Unmet requirements of a version admitted earlier are the engine's (the Candidate is Blocked), and a
	// settings-only edit must still reach the running version, as in the Module webhook.
	if !adm.versionChanged {
		return warnings, nil
	}

	metadata := apv.Status.PackageMetadata
	if metadata == nil {
		metadata = new(v1alpha1.ApplicationPackageVersionStatusMetadata)
	}

	// Only a spec version change is gated, so the controller's own patches never trip it; nothing is installed on create.
	if adm.oldApp != nil && adm.oldApp.Spec.PackageVersion != app.Spec.PackageVersion {
		left := leftVersions(app.InstalledVersion(), adm.oldApp.TargetVersion())
		if err := checkVersionCompatibility(ctx, left, adm.version, metadata.Compatibility, v.previousRules(adm.oldApp), (*v1alpha1.PackageVersionCompatibilityRules).IsCompatibleWith); err != nil {
			return nil, err
		}
	}

	constraints, err := metadata.Requirements.ToScheduleConstraints()
	if err != nil {
		return nil, reject(err.Error())
	}

	// The name is the scheduler-side identifier (namespace.name) used by the cycle simulation;
	// admission shows the scheduler's message, without the reason prefix.
	if err := v.packages.CheckConstraints(apps.BuildName(app.Namespace, app.Name), constraints); err != nil {
		return nil, reject(gate.ConstraintMessage(err))
	}

	return warnings, nil
}

func (v *applicationValidator) validateSettings(ctx context.Context, apv *v1alpha1.ApplicationPackageVersion, adm admission) ([]string, error) {
	app := adm.app

	in := packageSettingsInput{
		name:            app.Spec.PackageName,
		runtimeName:     apps.BuildName(app.Namespace, app.Name),
		schemas:         apv.Status.PackageSchemas,
		settingsVersion: app.Spec.SettingsVersion,
		settings:        app.Spec.Settings.GetMap(),
		installed:       adm.installed,
		runtime:         v.packages,
	}
	if adm.oldApp != nil {
		in.hasOld = true
		in.oldVersion = adm.oldApp.Spec.SettingsVersion
		in.oldSettings = adm.oldApp.Spec.Settings.GetMap()
	}

	validated, err := validatePackageSettings(ctx, in)
	if err != nil {
		return nil, err
	}

	if err := v.checkImmutableSettings(ctx, validated.schema, validated.converter, validated.values, app, adm.oldApp); err != nil {
		return nil, err
	}

	if adm.pending != "" {
		if pendingAPV, err := v.findAPV(ctx, app.Spec.PackageRepositoryName, app.Spec.PackageName, adm.pending); err == nil && pendingAPV != nil {
			validated.warnings = append(validated.warnings, pendingUpdateWarnings(
				app.Spec.PackageName, adm.pending, pendingAPV.Status.PackageSchemas, app.Spec.SettingsVersion, app.Spec.Settings.GetMap(),
			)...)
		}
	}

	return validated.warnings, nil
}

// previousRules reads the rules of a version the request leaves, from the repository the previous spec named.
func (v *applicationValidator) previousRules(oldApp *v1alpha1.Application) compatibilityRules {
	return func(ctx context.Context, version string) (*v1alpha1.PackageVersionCompatibilityRules, error) {
		apv, err := v.findAPV(ctx, oldApp.Spec.PackageRepositoryName, oldApp.Spec.PackageName, version)
		if err != nil {
			return nil, fmt.Errorf("get previous application package version: %w", err)
		}
		if apv == nil || apv.Status.PackageMetadata == nil {
			return nil, nil
		}

		return apv.Status.PackageMetadata.Compatibility, nil
	}
}

// findAPV returns the package version of the repository, package and version; nil when it is gone.
func (v *applicationValidator) findAPV(ctx context.Context, repo, pkg, version string) (*v1alpha1.ApplicationPackageVersion, error) {
	apv := new(v1alpha1.ApplicationPackageVersion)
	if err := v.client.Get(ctx, client.ObjectKey{Name: v1alpha1.MakeApplicationPackageVersionName(repo, pkg, version)}, apv); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}

		return nil, err
	}

	return apv, nil
}

// checkImmutableSettings rejects an update that changes a settings field marked
// x-deckhouse-immutable. Skipped when there is no previous object to compare against.
// newSettings are the update's settings converted to the latest version of converter,
// the target package version's chain.
func (v *applicationValidator) checkImmutableSettings(
	ctx context.Context,
	settingsSchema *spec.Schema,
	converter *conversion.Converter,
	newSettings map[string]any,
	app, oldApp *v1alpha1.Application,
) error {
	if oldApp == nil || settingsSchema == nil {
		return nil
	}

	// Nothing applied, nothing frozen: an install whose first run failed (an immutable field
	// with a typo) is fixed in place. status.currentVersion is no signal: it is written at
	// activation, before the first run.
	if !hasRun(oldApp.Status.LastAppliedConfiguration) {
		return nil
	}

	oldSettings := make(map[string]any)
	if err := json.Unmarshal(oldApp.Status.LastAppliedConfiguration.Raw, &oldSettings); err != nil {
		// Same direction as a failed decode of the old object: this is the value
		// immutability is measured against, so guessing at it is not an option.
		return fmt.Errorf("unmarshal last applied configuration: %w", err)
	}

	// The effective settings are in the latest version of the package that applied them,
	// which a version change may have moved past or behind: bring them to the target's
	// latest. A later version cannot be converted back, so after a downgrade of the
	// settings schema there is nothing to compare like with like.
	latest := latestSettingsVersion(converter)
	applied, err := v.appliedSettingsVersion(ctx, app, oldApp, latest)
	if err != nil {
		return err
	}

	if applied > latest {
		return nil
	}

	if oldSettings, err = convertSettings(converter, applied, latest, oldSettings); err != nil {
		return rejectf("convert the last applied settings: %v", err)
	}

	// The manifest the user last wrote is compared at the latest version too; one the chain
	// cannot convert is taken as written.
	oldManifest := oldApp.Spec.Settings.GetMap()
	if converted, err := convertSettingsToLatest(converter, oldApp.Spec.SettingsVersion, oldManifest); err == nil {
		oldManifest = converted
	}

	// Defaults go on both sides so that a key left out of the manifest compares equal
	// to the value the application actually runs with — otherwise dropping the key
	// would read as "never set" and slip past the check. ApplyDefaults mutates in
	// place, which is safe here because both maps are freshly decoded or converted.
	validation.ApplyDefaults(oldSettings, settingsSchema)
	validation.ApplyDefaults(newSettings, settingsSchema)
	dropUnsetGrants(settingsSchema, oldSettings, newSettings, oldManifest)

	errs := packageschema.CheckImmutable(settingsSchema, oldSettings, newSettings)
	if len(errs) == 0 {
		return nil
	}

	msgs := make([]string, 0, len(errs))
	for _, err := range errs {
		msgs = append(msgs, err.Error())
	}

	return reject(strings.Join(msgs, "; "))
}

// appliedSettingsVersion is the settings version status.lastAppliedConfiguration is in: the latest
// version of the package version that applied it, status.currentVersion. targetLatest stands for
// the target package version itself and for a current version whose package version is gone.
func (v *applicationValidator) appliedSettingsVersion(ctx context.Context, app, oldApp *v1alpha1.Application, targetLatest int) (int, error) {
	current := oldApp.Status.CurrentVersion
	if current == nil || current.Version == "" || current.Version == app.Spec.PackageVersion {
		return targetLatest, nil
	}

	// the current version came from the repository the previous spec named
	apv, err := v.findAPV(ctx, oldApp.Spec.PackageRepositoryName, oldApp.Spec.PackageName, current.Version)
	if err != nil {
		return 0, fmt.Errorf("get current application package version: %w", err)
	}

	if apv == nil {
		return targetLatest, nil
	}

	converter, err := settingsConverter(apv.Status.PackageSchemas)
	if err != nil {
		return 0, fmt.Errorf("current application package version: %w", err)
	}

	return latestSettingsVersion(converter), nil
}

// dropUnsetGrants removes from oldSettings every grantable field that neither manifest
// spells out. The controller fills those from the project, so the effective old side
// holds a value the manifest never named: compared as-is, an edit to an unrelated field
// would read as a change to a field nobody touched. oldManifest is spec.settings as the
// user last wrote it, undefaulted, which is the only place an explicit choice shows.
func dropUnsetGrants(settingsSchema *spec.Schema, oldSettings, newSettings, oldManifest map[string]any) {
	refs, err := packageschema.CollectGrantRefs(settingsSchema)
	if err != nil {
		return
	}

	for _, ref := range refs {
		// Absent and empty are one case: the grant transformer fills both.
		newValue := valueAtPath(newSettings, ref.Path)
		if newValue != nil && newValue != "" {
			continue
		}

		// What the stored settings hold here was resolved by the controller, not chosen
		// by the user, so it may be dropped only while the manifest keeps saying what it
		// said before. An empty string is a choice like any other: it cancels out against
		// an empty string, never against a value the update is deleting.
		if !reflect.DeepEqual(valueAtPath(oldManifest, ref.Path), newValue) {
			continue
		}

		deleteAtPath(oldSettings, ref.Path)
	}
}

// valueAtPath returns the value at a property path, or nil when any segment is missing.
func valueAtPath(settings map[string]any, path []string) any {
	var value any = settings
	for _, segment := range path {
		parent, ok := value.(map[string]any)
		if !ok {
			return nil
		}

		value = parent[segment]
	}

	return value
}

// deleteAtPath removes the key at a property path, leaving the objects above it in place.
func deleteAtPath(settings map[string]any, path []string) {
	if len(path) == 0 {
		return
	}

	parent, ok := valueAtPath(settings, path[:len(path)-1]).(map[string]any)
	if !ok {
		return
	}

	delete(parent, path[len(path)-1])
}
