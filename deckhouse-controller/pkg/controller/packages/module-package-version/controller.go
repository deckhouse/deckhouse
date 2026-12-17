// Copyright 2025 Flant JSC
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

package modulepackageversion

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/iancoleman/strcase"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metautils "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/registry"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1beta1"
	moduletypes "github.com/deckhouse/deckhouse/deckhouse-controller/pkg/controller/moduleloader/types"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/edition"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/helpers"
	"github.com/deckhouse/deckhouse/go_lib/dependency"
	"github.com/deckhouse/deckhouse/pkg/log"
)

const (
	controllerName = "d8-module-package-version-controller"

	// maxConcurrentReconciles is set to 1 to serialize status and label patches,
	// preventing conflicts on the same ModulePackageVersion resource.
	maxConcurrentReconciles = 1

	defaultRequeue = 15 * time.Second

	// defaultPathSegment is the registry sub-path for v2 module images.
	defaultPathSegment = "version"

	// legacyPathSegment is the registry sub-path for legacy module images
	// produced before the registry layout was unified under "version".
	legacyPathSegment = "release"

	// legacyOptionalSuffix marks a legacy module.yaml parentModules dependency as
	// conditional (skippable if the parent module is absent). See
	// go_lib/dependency/extenders/moduledependency for the original parser.
	legacyOptionalSuffix = "!optional"

	// embeddedRepositoryName is the reserved repository of the modules the image ships.
	embeddedRepositoryName = "embedded"
)

// RegisterController creates and registers the ModulePackageVersion controller.
// It watches ModulePackageVersion resources and reconciles draft versions by
// fetching metadata from the package registry and promoting them to non-draft status.
// A non-nil edition turns on auto-enabling: a Module is created for a module its bundle enables.
func RegisterController(runtimeManager manager.Manager, edit *edition.Edition, dc dependency.Container, logger *log.Logger) error {
	r := &reconciler{
		client:   runtimeManager.GetClient(),
		registry: registry.NewService(dc, logger),
		edition:  edit,
		dc:       dc,
		logger:   logger.Named(controllerName),
	}

	return ctrl.NewControllerManagedBy(runtimeManager).
		Named(controllerName).
		For(&v1alpha1.ModulePackageVersion{}).
		WithEventFilter(predicate.Funcs{UpdateFunc: shouldReconcileVersion}).
		WithOptions(controller.Options{MaxConcurrentReconciles: maxConcurrentReconciles}).
		Complete(r)
}

// shouldReconcileVersion skips the status notification triggered by marking a
// draft incomplete. Otherwise the notification immediately downloads it again.
// Changes to the draft, deletion and the scheduled retry remain actionable.
func shouldReconcileVersion(e event.UpdateEvent) bool {
	old, ok := e.ObjectOld.(*v1alpha1.ModulePackageVersion)
	if !ok {
		return true
	}
	next, ok := e.ObjectNew.(*v1alpha1.ModulePackageVersion)
	if !ok || !next.IsDraft() || !next.DeletionTimestamp.IsZero() {
		return true
	}

	if !hasMissingDefinition(next) || hasMissingDefinition(old) {
		return true
	}

	return old.UID != next.UID || old.Generation != next.Generation ||
		!maps.Equal(old.Labels, next.Labels) || !maps.Equal(old.Annotations, next.Annotations) ||
		!slices.Equal(old.Finalizers, next.Finalizers)
}

// hasMissingDefinition reports whether the current generation already records a missing definition.
func hasMissingDefinition(v *v1alpha1.ModulePackageVersion) bool {
	c := metautils.FindStatusCondition(v.Status.Conditions, v1alpha1.ModulePackageVersionConditionTypeMetadataLoaded)
	return c != nil && c.Status == metav1.ConditionFalse && c.ObservedGeneration == v.Generation &&
		c.Reason == v1alpha1.ModulePackageVersionConditionReasonDefinitionMissing
}

// reconciler promotes draft ModulePackageVersion resources by loading package
// metadata from the registry image and removing the draft label.
type reconciler struct {
	client   client.Client
	registry *registry.Service
	// edition is the active edition and bundle; nil disables auto-enabling.
	edition *edition.Edition
	dc      dependency.Container
	logger  *log.Logger
}

// Reconcile handles a single ModulePackageVersion event. Draft resources are
// promoted by loading metadata; deleted resources have their finalizers removed
// once no Module uses them any more.
func (r *reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := r.logger.With(slog.String("name", req.Name))

	logger.Debug("reconcile resource")

	mpv := new(v1alpha1.ModulePackageVersion)
	if err := r.client.Get(ctx, req.NamespacedName, mpv); err != nil {
		if apierrors.IsNotFound(err) {
			logger.Debug("resource not found")

			return ctrl.Result{}, nil
		}

		logger.Warn("failed to get resource", log.Err(err))

		return ctrl.Result{}, err
	}

	// handle delete event
	if !mpv.DeletionTimestamp.IsZero() {
		return r.handleDelete(ctx, mpv)
	}

	// handle create/update events
	result, err := r.handleCreateOrUpdate(ctx, mpv)
	if err != nil {
		logger.Warn("failed to handle module package version", log.Err(err))
	}

	return result, err
}

// handleCreateOrUpdate processes draft ModulePackageVersions through a promotion pipeline:
//  1. Fetch the package image from the registry using the repository config and
//     either the default "version" sub-path or the legacy "release" sub-path
//  2. Extract metadata (package.yaml or module.yaml, changelog.yaml, version.json)
//     from the image tar
//  3. Populate status.packageMetadata with the extracted information
//  4. Set the MetadataLoaded condition to True
//  5. Check if the package image exists in the registry and label accordingly
//  6. Add a finalizer and remove the draft label, completing promotion
//
// Non-draft resources are skipped since they have already been promoted.
func (r *reconciler) handleCreateOrUpdate(ctx context.Context, mpv *v1alpha1.ModulePackageVersion) (ctrl.Result, error) {
	logger := r.logger.With(
		slog.String("name", mpv.Name),
		slog.String("package", mpv.Spec.PackageName),
		slog.String("version", mpv.Spec.PackageVersion),
		slog.String("repository", mpv.Spec.PackageRepositoryName))

	// Non-draft MPVs have already been promoted — only the bundle may still need its Module.
	if !mpv.IsDraft() {
		logger.Debug("package is not draft")

		return ctrl.Result{}, r.ensureModule(ctx, mpv)
	}

	repo := new(v1alpha1.PackageRepository)
	if err := r.client.Get(ctx, client.ObjectKey{Name: mpv.Spec.PackageRepositoryName}, repo); err != nil {
		original := mpv.DeepCopy()
		r.setMetadataLoadedConditionFalse(
			mpv,
			v1alpha1.ModulePackageVersionConditionReasonGetPackageRepoErr,
			fmt.Sprintf("failed to get repository '%s': %s", mpv.Spec.PackageRepositoryName, err.Error()),
		)

		if err := r.client.Status().Patch(ctx, mpv, client.MergeFrom(original)); err != nil {
			return ctrl.Result{}, fmt.Errorf("patch status '%s': %w", mpv.Name, err)
		}

		return ctrl.Result{}, fmt.Errorf("get repository '%s': %w", mpv.Spec.PackageRepositoryName, err)
	}

	// Pick "version" by default; legacy images live under "release".
	segment := defaultPathSegment
	if mpv.IsLegacy() {
		segment = legacyPathSegment
	}

	remote := registry.BuildRemote(repo)
	version := mpv.Spec.PackageVersion
	versionPath := filepath.Join(mpv.Spec.PackageName, segment)

	logger.Debug("registry path",
		slog.String("path", versionPath),
		slog.String("segment", segment))

	img, err := r.registry.GetImageReader(ctx, remote, versionPath, version)
	if err != nil {
		original := mpv.DeepCopy()
		r.setMetadataLoadedConditionFalse(
			mpv,
			v1alpha1.ModulePackageVersionConditionReasonGetImageErr,
			fmt.Sprintf("get image: %s", err.Error()),
		)

		if err := r.client.Status().Patch(ctx, mpv, client.MergeFrom(original)); err != nil {
			return ctrl.Result{}, fmt.Errorf("patch status '%s': %w", mpv.Name, err)
		}

		return ctrl.Result{}, fmt.Errorf("get image for '%s': %w", mpv.Name, err)
	}

	defer img.Close()

	meta, err := r.parseVersionMetadataByImage(ctx, img)
	if err != nil {
		original := mpv.DeepCopy()
		r.setMetadataLoadedConditionFalse(
			mpv,
			v1alpha1.ModulePackageVersionConditionReasonFetchErr,
			fmt.Sprintf("fetch package metadata: %s", err.Error()),
		)

		if err := r.client.Status().Patch(ctx, mpv, client.MergeFrom(original)); err != nil {
			return ctrl.Result{}, fmt.Errorf("patch status '%s': %w", mpv.Name, err)
		}

		return ctrl.Result{}, fmt.Errorf("fetch package metadata '%s': %w", mpv.Name, err)
	}

	original := mpv.DeepCopy()
	if !setPackageMetadata(mpv, meta) {
		return r.handleMissingDefinition(ctx, mpv, original, repo.EffectiveScanInterval())
	}

	r.setMetadataLoadedConditionTrue(mpv)

	if err = r.client.Status().Patch(ctx, mpv, client.MergeFrom(original)); err != nil {
		return ctrl.Result{}, fmt.Errorf("patch status '%s': %w", mpv.Name, err)
	}

	original = mpv.DeepCopy()

	if mpv.Labels == nil {
		mpv.Labels = make(map[string]string)
	}

	// Check whether the package image exists in the registry and label accordingly.
	// The image may legitimately not exist (e.g. metadata-only bundle), so both outcomes are valid.
	if _, err = r.registry.GetImageDigest(ctx, remote, mpv.Spec.PackageName, version); err != nil {
		mpv.Labels[v1alpha1.PackageLabelExistInRegistry] = "false"
	} else {
		mpv.Labels[v1alpha1.PackageLabelExistInRegistry] = "true"
	}

	// Finalizer prevents deletion while Modules reference this version.
	if !controllerutil.ContainsFinalizer(mpv, v1alpha1.ModulePackageVersionFinalizer) {
		controllerutil.AddFinalizer(mpv, v1alpha1.ModulePackageVersionFinalizer)
	}

	// The version lives and dies with its repository: a pre-created draft has no
	// owner until it is promoted here.
	if err = controllerutil.SetControllerReference(repo, mpv, r.client.Scheme()); err != nil {
		return ctrl.Result{}, fmt.Errorf("set controller reference '%s': %w", mpv.Name, err)
	}

	delete(mpv.Labels, v1alpha1.PackageLabelDraft)

	if err = r.client.Patch(ctx, mpv, client.MergeFrom(original)); err != nil {
		return ctrl.Result{}, fmt.Errorf("patch '%s': %w", mpv.Name, err)
	}

	return ctrl.Result{}, r.ensureModule(ctx, mpv)
}

// handleMissingDefinition keeps the version in draft and retries in case the tag is corrected.
func (r *reconciler) handleMissingDefinition(ctx context.Context, mpv, original *v1alpha1.ModulePackageVersion, interval time.Duration) (ctrl.Result, error) {
	retry := ctrl.Result{RequeueAfter: interval}
	if hasMissingDefinition(mpv) {
		return retry, nil
	}

	r.setMetadataLoadedConditionFalse(mpv, v1alpha1.ModulePackageVersionConditionReasonDefinitionMissing,
		"The version image has no non-empty package.yaml or module.yaml")
	if err := r.client.Status().Patch(ctx, mpv, client.MergeFrom(original)); err != nil {
		return ctrl.Result{}, fmt.Errorf("patch status %q: %w", mpv.Name, err)
	}

	return retry, nil
}

// ensureModule creates the Module of a module the active bundle enables, at the latest version of
// its repository, when the cluster carries none. The Module leaves spec.enabled unset, so the
// scheduler's bundle rule enables it and spec.enabled=false still turns it off; the requirements
// are checked by the engine, and the webhook admits the controller's own writes.
func (r *reconciler) ensureModule(ctx context.Context, mpv *v1alpha1.ModulePackageVersion) error {
	// the embedded modules get their Modules from the startup sync
	if r.edition == nil || mpv.Spec.PackageRepositoryName == embeddedRepositoryName || mpv.Status.PackageMetadata == nil {
		return nil
	}

	logger := r.logger.With(
		slog.String("name", mpv.Name),
		slog.String("package", mpv.Spec.PackageName),
		slog.String("version", mpv.Spec.PackageVersion))

	licensing := toEditionLicensing(mpv.Status.PackageMetadata.Licensing)
	if !r.edition.IsAvailable(licensing) || !r.edition.IsEnabled(licensing) {
		return nil
	}

	module := new(v1beta1.Module)
	if err := r.client.Get(ctx, client.ObjectKey{Name: mpv.Spec.PackageName}, module); err == nil {
		return nil
	} else if !apierrors.IsNotFound(err) {
		return fmt.Errorf("get module '%s': %w", mpv.Spec.PackageName, err)
	}

	release, err := r.isReleaseVersion(ctx, mpv)
	if err != nil {
		return err
	}

	// a later version decides once it is promoted
	if !release {
		return nil
	}

	module = &v1beta1.Module{
		ObjectMeta: metav1.ObjectMeta{Name: mpv.Spec.PackageName},
		Spec: v1beta1.ModuleSpec{
			PackageRepositoryName: mpv.Spec.PackageRepositoryName,
			PackageVersion:        mpv.Spec.PackageVersion,
		},
	}

	if err = r.client.Create(ctx, module); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return nil
		}

		return fmt.Errorf("create module '%s': %w", module.Name, err)
	}

	logger.Info("module enabled by bundle created", slog.String("bundle", r.edition.Bundle))

	return nil
}

// setModuleVersion reads the module version from the registry and writes it into the module spec.
func (r *reconciler) isReleaseVersion(ctx context.Context, mpv *v1alpha1.ModulePackageVersion) (bool, error) {
	repo := new(v1alpha1.PackageRepository)
	if err := r.client.Get(ctx, client.ObjectKey{Name: mpv.Spec.PackageRepositoryName}, repo); err != nil {
		return false, fmt.Errorf("get package repository: %w", err)
	}

	releaseChannel, err := helpers.GetDeckhouseReleaseChannel(ctx, r.client, r.logger)
	if err != nil {
		return false, fmt.Errorf("get deckhouse release channel: %w", err)
	}

	// Channels are published as kebab-case tags: EarlyAccess is early-access.
	releaseChannel = strcase.ToKebab(releaseChannel)

	versionPath := fmt.Sprintf("%s/version", mpv.Spec.PackageName)
	if mpv.IsLegacy() {
		versionPath = fmt.Sprintf("%s/release", mpv.Spec.PackageName)
	}

	raw, err := r.registry.GetFileContent(ctx, registry.BuildRemote(repo), versionPath, releaseChannel, "version.json")
	if err != nil {
		return false, fmt.Errorf("get module version from the registry: %w", err)
	}

	version := struct {
		Version string `json:"version"`
	}{}

	if err := json.Unmarshal(raw, &version); err != nil {
		return false, fmt.Errorf("unmarshal version file: %w", err)
	}

	return version.Version == mpv.Spec.PackageVersion, nil
}

// toEditionLicensing maps the published licensing onto the shape the edition resolves against.
func toEditionLicensing(licensing *v1alpha1.PackageLicensing) edition.Licensing {
	if licensing == nil || len(licensing.Editions) == 0 {
		return edition.Licensing{}
	}

	editions := make(map[string]edition.EditionLicense, len(licensing.Editions))
	for name, e := range licensing.Editions {
		editions[name] = edition.EditionLicense{
			Available:        e.Available,
			EnabledInBundles: e.EnabledInBundles,
		}
	}

	return edition.Licensing{Editions: editions}
}

// handleDelete removes the finalizer from the ModulePackageVersion once no Module uses
// it any more. While it is still used, the reconcile is requeued every 15 seconds to
// wait for the Module to release it.
func (r *reconciler) handleDelete(ctx context.Context, mpv *v1alpha1.ModulePackageVersion) (ctrl.Result, error) {
	logger := r.logger.With(
		slog.String("name", mpv.Name),
		slog.String("package", mpv.Spec.PackageName),
		slog.String("version", mpv.Spec.PackageVersion),
		slog.String("repository", mpv.Spec.PackageRepositoryName))

	if mpv.Status.Used {
		return ctrl.Result{RequeueAfter: defaultRequeue}, nil
	}

	if controllerutil.ContainsFinalizer(mpv, v1alpha1.ModulePackageVersionFinalizer) {
		logger.Debug("removing finalizer from module package version")

		original := mpv.DeepCopy()

		controllerutil.RemoveFinalizer(mpv, v1alpha1.ModulePackageVersionFinalizer)

		if err := r.client.Patch(ctx, mpv, client.MergeFrom(original)); err != nil {
			logger.Warn("failed to remove finalizer", log.Err(err))

			return ctrl.Result{}, fmt.Errorf("remove finalizer from '%s': %w", mpv.Name, err)
		}
	}

	return ctrl.Result{}, nil
}

// setMetadataLoadedConditionTrue sets the MetadataLoaded condition to True, clearing reason and message.
func (r *reconciler) setMetadataLoadedConditionTrue(mpv *v1alpha1.ModulePackageVersion) {
	mpv.Status.ObservedGeneration = mpv.Generation

	metautils.SetStatusCondition(&mpv.Status.Conditions, metav1.Condition{
		Type:               v1alpha1.ModulePackageVersionConditionTypeMetadataLoaded,
		Status:             metav1.ConditionTrue,
		Reason:             "Succeeded",
		ObservedGeneration: mpv.Generation,
		LastTransitionTime: metav1.NewTime(r.dc.GetClock().Now()),
	})
}

// setMetadataLoadedConditionFalse sets the MetadataLoaded condition to False with a reason and message.
func (r *reconciler) setMetadataLoadedConditionFalse(mpv *v1alpha1.ModulePackageVersion, reason, message string) {
	mpv.Status.ObservedGeneration = mpv.Generation

	metautils.SetStatusCondition(&mpv.Status.Conditions, metav1.Condition{
		Type:               v1alpha1.ModulePackageVersionConditionTypeMetadataLoaded,
		Status:             metav1.ConditionFalse,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: mpv.Generation,
		LastTransitionTime: metav1.NewTime(r.dc.GetClock().Now()),
	})
}

// setPackageMetadata projects parsed module metadata onto the ModulePackageVersion
// status. It returns false when neither definition was present in the image.
func setPackageMetadata(mpv *v1alpha1.ModulePackageVersion, meta *moduleMetadata) bool {
	switch {
	case meta.packageDefinition != nil:
		mpv.Status.PackageMetadata = meta.packageDefinition.ConvertToStatusMetadata()
	case meta.moduleDefinition != nil:
		setFromModuleDefinition(mpv, meta.moduleDefinition)
	default:
		return false
	}

	mpv.Status.PackageMetadata.Changelog = &v1alpha1.PackageChangelog{
		Features: meta.changelog.Features,
		Fixes:    meta.changelog.Fixes,
	}

	mpv.Status.PackageSchemas = meta.schemas

	return true
}

// setFromModuleDefinition projects a legacy module.yaml onto the MPV status.
// The legacy format carries flat deckhouse/kubernetes strings and a single
// parentModules map. Dependencies whose constraint ends in the "!optional"
// suffix are surfaced as conditional; the rest become mandatory.
func setFromModuleDefinition(mpv *v1alpha1.ModulePackageVersion, def *moduletypes.Definition) {
	mpv.Status.PackageMetadata = &v1alpha1.ModulePackageVersionStatusMetadata{
		Stage: def.Stage,
	}

	if def.Descriptions != nil {
		mpv.Status.PackageMetadata.Description = &v1alpha1.PackageDescription{
			Ru: def.Descriptions.Ru,
			En: def.Descriptions.En,
		}
	}

	if def.Requirements != nil {
		mpv.Status.PackageMetadata.Requirements = legacyRequirementsToCR(def.Requirements)
	}

	mpv.Status.PackageMetadata.Licensing = legacyAccessibilityToCR(def.Accessibility)
	mpv.Status.PackageMetadata.DisableOptions = legacyDisableOptionsToCR(def.DisableOptions)

	mpv.Status.PackageMetadata.Weight = int32(def.Weight)
	mpv.Status.PackageMetadata.Critical = def.Critical
	mpv.Status.PackageMetadata.ExclusiveGroup = def.ExclusiveGroup
}

// legacyDisableOptionsToCR projects the legacy disable options onto the package
// shape. A language without its own message falls back to the deprecated single
// message field; empty options yield nil.
func legacyDisableOptionsToCR(opts *v1alpha1.ModuleDisableOptions) *v1alpha1.PackageDisableOptions {
	if opts == nil {
		return nil
	}

	// the deprecated single message is the documented fallback for a language
	// without its own text
	fallback := opts.Message //nolint:staticcheck

	ru := opts.Messages.Ru
	if ru == "" {
		ru = fallback
	}

	en := opts.Messages.En
	if en == "" {
		en = fallback
	}

	var messages *v1alpha1.PackageDisableMessages
	if ru != "" || en != "" {
		messages = &v1alpha1.PackageDisableMessages{Ru: ru, En: en}
	}

	if !opts.Confirmation && messages == nil {
		return nil
	}

	return &v1alpha1.PackageDisableOptions{
		Confirmation: opts.Confirmation,
		Messages:     messages,
	}
}

// legacyAccessibilityToCR projects legacy module.yaml accessibility onto package licensing.
func legacyAccessibilityToCR(access *moduletypes.ModuleAccessibility) *v1alpha1.PackageLicensing {
	if access == nil || len(access.Editions) == 0 {
		return nil
	}

	editions := make(map[string]v1alpha1.PackageEditionLicense, len(access.Editions))
	for name, e := range access.Editions {
		editions[name] = v1alpha1.PackageEditionLicense{
			Available:        e.Available,
			EnabledInBundles: slices.Clone(e.EnabledInBundles),
		}
	}

	return &v1alpha1.PackageLicensing{Editions: editions}
}

// legacyRequirementsToCR projects legacy module.yaml requirements (flat strings
// plus a name to constraint map) onto the PackageRequirements CR shape. A constraint
// ending in "!optional" maps to a conditional dependency; the suffix is stripped from
// the surfaced constraint string.
func legacyRequirementsToCR(req *v1alpha1.ModuleRequirements) *v1alpha1.PackageRequirements {
	kubernetes := versionConstraintToCR(req.Kubernetes)
	deckhouse := versionConstraintToCR(req.Deckhouse)

	var moduleReqs *v1alpha1.PackageModulesRequirements
	if len(req.ParentModules) > 0 {
		var (
			mandatory   []v1alpha1.PackageModuleDependency
			conditional []v1alpha1.PackageModuleDependency
		)

		// sorted names keep the projection deterministic: map order changes
		// between runs, and the status is compared order-sensitively
		for _, name := range slices.Sorted(maps.Keys(req.ParentModules)) {
			raw, optional := strings.CutSuffix(req.ParentModules[name], legacyOptionalSuffix)
			dep := v1alpha1.PackageModuleDependency{
				Name:       name,
				Constraint: strings.TrimSpace(raw),
			}

			if optional {
				conditional = append(conditional, dep)
			} else {
				mandatory = append(mandatory, dep)
			}
		}

		if len(mandatory) > 0 || len(conditional) > 0 {
			moduleReqs = &v1alpha1.PackageModulesRequirements{
				Mandatory:   mandatory,
				Conditional: conditional,
			}
		}
	}

	if kubernetes == nil && deckhouse == nil && moduleReqs == nil {
		return nil
	}

	return &v1alpha1.PackageRequirements{
		Kubernetes: kubernetes,
		Deckhouse:  deckhouse,
		Modules:    moduleReqs,
	}
}

// versionConstraintToCR wraps a raw semver constraint string into the v1alpha1
// VersionConstraint CR shape, returning nil when the string is empty.
func versionConstraintToCR(raw string) *v1alpha1.VersionConstraint {
	if len(raw) == 0 {
		return nil
	}

	return &v1alpha1.VersionConstraint{Constraint: raw}
}
