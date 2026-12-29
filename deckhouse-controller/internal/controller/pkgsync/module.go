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

package pkgsync

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"

	"github.com/Masterminds/semver/v3"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metautils "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/app"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/loader"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha2"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1beta1"
	"github.com/deckhouse/deckhouse/pkg/log"
)

// legacyModuleConditions are the conditions the addon-operator stack wrote. The package runtime
// owns the status now and never touches a condition type of its own, so they linger until dropped.
var legacyModuleConditions = []string{
	v1alpha1.ModuleConditionEnabledByModuleManager,
	v1alpha1.ModuleConditionEnabledByModuleConfig,
	v1alpha1.ModuleConditionIsReady,
	v1alpha1.ModuleConditionLastReleaseDeployed,
	v1alpha1.ModuleConditionIsOverridden,
}

// syncModules migrates deployed modules and synchronizes embedded modules on every start.
func (s *syncer) syncModules(ctx context.Context) error {
	ctx, span := startSpan(ctx, "SyncModules")
	defer span.End()

	// the released modules the passes below place; syncModuleConfigs gives them their channel
	s.placed = make(map[string]bool)

	if err := s.deleteUnresolvableModules(ctx); err != nil {
		return fmt.Errorf("delete unresolvable modules: %w", err)
	}

	if err := s.syncDeployedModules(ctx); err != nil {
		return fmt.Errorf("sync deployed modules: %w", err)
	}

	if err := s.syncEmbeddedModules(ctx); err != nil {
		return fmt.Errorf("sync embedded modules: %w", err)
	}

	if err := s.syncGlobalModule(ctx); err != nil {
		return fmt.Errorf("sync global module: %w", err)
	}

	if err := s.syncDevModules(ctx); err != nil {
		return fmt.Errorf("sync dev modules: %w", err)
	}

	if err := s.syncModuleConfigs(ctx); err != nil {
		return fmt.Errorf("sync module configs: %w", err)
	}

	if err := s.dropLegacyConditions(ctx); err != nil {
		return fmt.Errorf("drop legacy conditions: %w", err)
	}

	return nil
}

// getModuleConfigs reads the module configs the cluster carries.
// A config under deletion counts as gone: its settings are on their way out.
func (s *syncer) getModuleConfigs(ctx context.Context) (map[string]*v1alpha1.ModuleConfig, error) {
	moduleConfigList := new(v1alpha1.ModuleConfigList)
	if err := s.reader.List(ctx, moduleConfigList); err != nil {
		return nil, fmt.Errorf("list module configs: %w", err)
	}

	configs := make(map[string]*v1alpha1.ModuleConfig, len(moduleConfigList.Items))

	for _, config := range moduleConfigList.Items {
		if !config.DeletionTimestamp.IsZero() {
			continue
		}

		configs[config.Name] = &config
	}

	return configs, nil
}

// syncGlobalModule writes the Module of the global module, which the image ships at a reserved
// name and a dir of its own, so nothing is read from disk to name it.
func (s *syncer) syncGlobalModule(ctx context.Context) error {
	ctx, span := startSpan(ctx, "SyncGlobalModule")
	defer span.End()

	embeddedPackageVersion := v1beta1.EmbeddedModuleVersion

	if err := s.ensureModule(ctx, packageNameGlobal, repositoryNameEmbedded, embeddedPackageVersion); err != nil {
		return fmt.Errorf("ensure global module: %w", err)
	}

	return nil
}

// syncEmbeddedModules brings the Modules in line with the modules the running image ships: a shipped
// module without a Module gets one, and a stale embedded Module is migrated or removed.
func (s *syncer) syncEmbeddedModules(ctx context.Context) error {
	ctx, span := startSpan(ctx, "SyncEmbeddedModules")
	defer span.End()

	shipped, err := s.readEmbeddedModules()
	if err != nil {
		return fmt.Errorf("read embedded modules: %w", err)
	}

	if err := s.createEmbeddedModules(ctx, shipped); err != nil {
		return fmt.Errorf("create embedded modules: %w", err)
	}

	if err := s.dropStaleEmbeddedModules(ctx, shipped); err != nil {
		return fmt.Errorf("drop stale embedded modules: %w", err)
	}

	return nil
}

// readEmbeddedModules returns the names of the modules the running image ships. A dir holding no
// readable definition is skipped with a warning.
func (s *syncer) readEmbeddedModules() ([]string, error) {
	dirEntries, err := os.ReadDir(s.embeddedModulesDir)
	if err != nil {
		return nil, fmt.Errorf("read embedded modules dir: %w", err)
	}

	modules := make([]string, 0, len(dirEntries))
	for _, dirEntry := range dirEntries {
		if !dirEntry.IsDir() || slices.Contains(app.DummyModules, dirEntry.Name()) {
			continue
		}

		moduleDir := filepath.Join(s.embeddedModulesDir, dirEntry.Name())

		def, err := loader.LoadEmbeddedDefinition(moduleDir)
		if err != nil {
			s.logger.Warn("module dir holds no readable definition, skip its module", slog.String("dir", moduleDir), log.Err(err))

			continue
		}

		modules = append(modules, def.Name)
	}

	return modules, nil
}

// createEmbeddedModules creates missing Modules and sets the embedded version selector on existing embedded Modules.
func (s *syncer) createEmbeddedModules(ctx context.Context, shipped []string) error {
	ctx, span := startSpan(ctx, "CreateEmbeddedModules")
	defer span.End()

	modules := new(v1beta1.ModuleList)
	if err := s.reader.List(ctx, modules); err != nil {
		return fmt.Errorf("list modules: %w", err)
	}

	byName := make(map[string]*v1beta1.Module, len(modules.Items))
	for i := range modules.Items {
		m := &modules.Items[i]
		byName[m.Name] = m
	}

	for _, name := range shipped {
		module := byName[name]
		if module == nil {
			if err := s.createModule(ctx, name, repositoryNameEmbedded, v1beta1.EmbeddedModuleVersion); err != nil {
				return fmt.Errorf("create embedded module %s: %w", name, err)
			}

			continue
		}

		if !module.IsEmbedded() || module.Spec.PackageVersion == v1beta1.EmbeddedModuleVersion {
			continue
		}

		if err := s.restoreEmbeddedSelector(ctx, name); err != nil {
			return fmt.Errorf("sync embedded module %s: %w", name, err)
		}
	}

	return nil
}

// restoreEmbeddedSelector rechecks ownership on every attempt since the module may have moved to an external repository.
func (s *syncer) restoreEmbeddedSelector(ctx context.Context, name string) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		module := new(v1beta1.Module)
		if err := s.reader.Get(ctx, client.ObjectKey{Name: name}, module); err != nil {
			if apierrors.IsNotFound(err) {
				return s.createModule(ctx, name, repositoryNameEmbedded, v1beta1.EmbeddedModuleVersion)
			}

			return err
		}

		if !module.IsEmbedded() || module.Spec.PackageVersion == v1beta1.EmbeddedModuleVersion {
			return nil
		}

		patch := client.MergeFromWithOptions(module.DeepCopy(), client.MergeFromWithOptimisticLock{})
		module.Spec.PackageVersion = v1beta1.EmbeddedModuleVersion

		return s.writer.Patch(ctx, module, patch)
	})
}

// dropStaleEmbeddedModules migrates enabled modules with a ready external version and removes the rest.
func (s *syncer) dropStaleEmbeddedModules(ctx context.Context, shipped []string) error {
	ctx, span := startSpan(ctx, "DropStaleEmbeddedModules")
	defer span.End()

	modules := new(v1beta1.ModuleList)
	if err := s.reader.List(ctx, modules); err != nil {
		return fmt.Errorf("list modules: %w", err)
	}

	for i := range modules.Items {
		module := &modules.Items[i]
		if module.Name == packageNameGlobal || !module.IsEmbedded() || slices.Contains(shipped, module.Name) {
			continue
		}

		if isModuleEnabled(module) && module.DeletionTimestamp.IsZero() {
			version, err := s.getLatestModuleVersion(ctx, module.Name)
			if err != nil {
				return fmt.Errorf("get latest version of module %s: %w", module.Name, err)
			}
			if version != "" {
				if err := s.migrateModule(ctx, module, version); err != nil {
					return fmt.Errorf("migrate module %s: %w", module.Name, err)
				}
				continue
			}
		}

		if err := s.forceRemoveModule(ctx, module); err != nil {
			return fmt.Errorf("force-remove module %s: %w", module.Name, err)
		}
	}

	return nil
}

// isModuleEnabled reports whether the cluster runs the module, as status.enabled decided.
func isModuleEnabled(module *v1beta1.Module) bool {
	return module.Status.Enabled != nil && *module.Status.Enabled
}

// forceRemoveModule deletes the module force-removed: Boot skips it and the Module controller's
// remove deletes its release by name before the finalizer goes.
func (s *syncer) forceRemoveModule(ctx context.Context, module *v1beta1.Module) error {
	if module.Annotations[v1alpha1.PackageAnnotationForceRemove] != "true" {
		patch := client.MergeFrom(module.DeepCopy())
		setModuleAnnotation(module, v1alpha1.PackageAnnotationForceRemove)
		if err := s.writer.Patch(ctx, module, patch); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("mark module force-removed: %w", err)
		}
	}

	if err := s.writer.Delete(ctx, module); client.IgnoreNotFound(err) != nil {
		return fmt.Errorf("delete module: %w", err)
	}

	return nil
}

// migrateModule saves the restore version first so an interrupted migration still looks embedded.
func (s *syncer) migrateModule(ctx context.Context, module *v1beta1.Module, version string) error {
	if module.InstalledVersion() != "" {
		patch := client.MergeFrom(module.DeepCopy())
		module.Status.CurrentVersion = &v1beta1.ModuleStatusVersion{Version: version}
		if err := s.writer.Status().Patch(ctx, module, patch); err != nil {
			return fmt.Errorf("patch module current version: %w", err)
		}
	}

	patch := client.MergeFrom(module.DeepCopy())
	applyModuleVersion(module, repositoryNameDeckhouseModules, version)
	if err := s.writer.Patch(ctx, module, patch); err != nil {
		return fmt.Errorf("patch module: %w", err)
	}

	s.placed[module.Name] = true

	s.logger.Info("migrate module out of the image",
		slog.String("name", module.Name),
		slog.String("repository", repositoryNameDeckhouseModules),
		slog.String("version", version))

	return nil
}

// getLatestModuleVersion returns the highest ready version in deckhouse-modules or an empty string if none exists.
func (s *syncer) getLatestModuleVersion(ctx context.Context, moduleName string) (string, error) {
	versions := new(v1alpha1.ModulePackageVersionList)
	err := s.reader.List(ctx, versions, client.MatchingLabels{
		v1alpha1.PackageLabelRepository: repositoryNameDeckhouseModules,
		v1alpha1.PackageLabelPackage:    moduleName,
	})
	if err != nil {
		return "", fmt.Errorf("list module package versions: %w", err)
	}

	var (
		latest    string
		latestVer *semver.Version
	)

	for i := range versions.Items {
		mpv := &versions.Items[i]
		if mpv.IsDraft() || mpv.IsMissingFromRegistry() {
			continue
		}

		parsed, err := semver.NewVersion(mpv.Spec.PackageVersion)
		if err != nil {
			continue
		}

		if latestVer == nil || parsed.GreaterThan(latestVer) {
			latest, latestVer = mpv.Spec.PackageVersion, parsed
		}
	}

	return latest, nil
}

// syncDeployedModules writes a Module for every module running a deployed release;
// syncModuleConfigs gives it its channel.
func (s *syncer) syncDeployedModules(ctx context.Context) error {
	ctx, span := startSpan(ctx, "SyncDeployedModules")
	defer span.End()

	deployed, err := s.getDeployedModuleReleases(ctx)
	if err != nil {
		return fmt.Errorf("get deployed module releases: %w", err)
	}

	for _, release := range deployed {
		moduleName := release.GetModuleName()
		repositoryName := packageRepositoryNameForModuleSource(release.GetModuleSource())

		if err := s.ensureModule(ctx, moduleName, repositoryName, release.GetModuleVersion()); err != nil {
			return fmt.Errorf("ensure module %s: %w", moduleName, err)
		}

		s.placed[moduleName] = true
	}

	if err := s.deleteModuleReleases(ctx); err != nil {
		return fmt.Errorf("delete module releases: %w", err)
	}

	return nil
}

// getDeployedModuleReleases reads the deployed release of every module.
// A release naming no module source is skipped with a warning: it resolves to no repository.
func (s *syncer) getDeployedModuleReleases(ctx context.Context) ([]*v1alpha1.ModuleRelease, error) {
	releases := new(v1alpha1.ModuleReleaseList)
	if err := s.reader.List(ctx, releases); err != nil {
		return nil, fmt.Errorf("list module releases: %w", err)
	}

	deployed := make([]*v1alpha1.ModuleRelease, 0, len(releases.Items))
	for _, release := range releases.Items {
		if release.Status.Phase != v1alpha1.ModuleReleasePhaseDeployed || !release.DeletionTimestamp.IsZero() {
			continue
		}

		if release.GetModuleSource() == "" {
			s.logger.Warn("release has no module source, skip its module", slog.String("release", release.Name))

			continue
		}

		deployed = append(deployed, &release)
	}

	return deployed, nil
}

// deleteModuleReleases deletes every module release once its module has taken the version over. The
// module owns the version from here on, so a release left behind would roll it back on the next
// start. No release controller runs here to release the finalizers, so they are dropped first.
func (s *syncer) deleteModuleReleases(ctx context.Context) error {
	releases := new(v1alpha1.ModuleReleaseList)
	if err := s.reader.List(ctx, releases); err != nil {
		return fmt.Errorf("list module releases: %w", err)
	}

	for _, release := range releases.Items {
		if err := s.dropModuleReleaseFinalizers(ctx, &release); err != nil {
			return fmt.Errorf("drop finalizers of the '%s' module release: %w", release.Name, err)
		}

		if err := s.writer.Delete(ctx, &release); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("delete the '%s' module release: %w", release.Name, err)
		}

		s.logger.Debug("module release deleted", slog.String("name", release.Name))
	}

	return nil
}

// dropModuleReleaseFinalizers removes the finalizers of the old release controller. A release
// carrying none is not patched.
func (s *syncer) dropModuleReleaseFinalizers(ctx context.Context, release *v1alpha1.ModuleRelease) error {
	patch := client.MergeFrom(release.DeepCopy())

	controllerutil.RemoveFinalizer(release, v1alpha1.ModuleReleaseFinalizerExistOnFs)
	controllerutil.RemoveFinalizer(release, v1alpha1.ModuleReleaseFinalizerMetricsRegistered)

	patchData, err := patch.Data(release)
	if err != nil {
		return fmt.Errorf("build the patch: %w", err)
	}

	if string(patchData) == "{}" {
		return nil
	}

	if err = s.writer.Patch(ctx, release, client.RawPatch(patch.Type(), patchData)); client.IgnoreNotFound(err) != nil {
		return fmt.Errorf("patch: %w", err)
	}

	return nil
}

// getUpdatePolicies reads the module update policies by name.
// A module naming no policy, or one the cluster has lost, falls back to the settings of Deckhouse.
func (s *syncer) getUpdatePolicies(ctx context.Context) (map[string]*v1alpha2.ModuleUpdatePolicy, error) {
	updatePolicyList := new(v1alpha2.ModuleUpdatePolicyList)
	if err := s.reader.List(ctx, updatePolicyList); err != nil {
		return nil, fmt.Errorf("list module update policies: %w", err)
	}

	updatePolicies := make(map[string]*v1alpha2.ModuleUpdatePolicy, len(updatePolicyList.Items))

	for index := range updatePolicyList.Items {
		updatePolicy := &updatePolicyList.Items[index]
		updatePolicies[updatePolicy.Name] = updatePolicy
	}

	return updatePolicies, nil
}

// moduleUpdateOf returns the channel and the update settings of the policy the config names; with no
// config or policy, none, so the module follows the Deckhouse ones as they change.
func moduleUpdateOf(config *v1alpha1.ModuleConfig, policies map[string]*v1alpha2.ModuleUpdatePolicy) (string, *v1beta1.ModuleUpdate) {
	if config == nil {
		return "", nil
	}

	policy, ok := policies[config.Spec.UpdatePolicy]
	if !ok {
		return "", nil
	}

	return policy.Spec.ReleaseChannel, moduleUpdateFromPolicy(policy)
}

// moduleUpdateFromPolicy converts the update settings of the policy into the module ones.
// The Ignore mode has no module counterpart, so it yields none and the Deckhouse settings apply.
func moduleUpdateFromPolicy(policy *v1alpha2.ModuleUpdatePolicy) *v1beta1.ModuleUpdate {
	if policy.Spec.Update.Mode == v1alpha2.ModuleUpdatePolicyModeIgnore {
		return nil
	}

	update := &v1beta1.ModuleUpdate{Mode: policy.Spec.Update.Mode}

	for _, window := range policy.Spec.Update.Windows {
		update.Windows = append(update.Windows, v1beta1.ModuleUpdateWindow{
			From: window.From,
			To:   window.To,
			Days: window.Days,
		})
	}

	return update
}

// ensureModule brings the module in line with the files it runs, creating it when
// the cluster carries none. The module has other writers, so a patch with no drift is not sent.
func (s *syncer) ensureModule(ctx context.Context, moduleName, repositoryName, packageVersion string) error {
	module := new(v1beta1.Module)

	if err := s.reader.Get(ctx, client.ObjectKey{Name: moduleName}, module); err != nil {
		if !apierrors.IsNotFound(err) {
			return fmt.Errorf("get the '%s' module: %w", moduleName, err)
		}

		return s.createModule(ctx, moduleName, repositoryName, packageVersion)
	}

	patch := client.MergeFrom(module.DeepCopy())

	applyModuleVersion(module, repositoryName, packageVersion)

	patchData, err := patch.Data(module)
	if err != nil {
		return fmt.Errorf("build the patch for the '%s' module: %w", moduleName, err)
	}

	if string(patchData) == "{}" {
		return nil
	}

	if err = s.writer.Patch(ctx, module, client.RawPatch(patch.Type(), patchData)); err != nil {
		return fmt.Errorf("patch the '%s' module: %w", moduleName, err)
	}

	s.logger.Debug("module synced", slog.String("name", moduleName), slog.String("version", packageVersion))

	return nil
}

// createModule writes a module the cluster does not carry yet.
func (s *syncer) createModule(ctx context.Context, moduleName, repositoryName, packageVersion string) error {
	module := &v1beta1.Module{ObjectMeta: metav1.ObjectMeta{Name: moduleName}}

	applyModuleVersion(module, repositoryName, packageVersion)

	if err := s.writer.Create(ctx, module); err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("create the '%s' module: %w", moduleName, err)
	}

	s.logger.Debug("module created", slog.String("name", moduleName), slog.String("version", packageVersion))

	return nil
}

// applyModuleVersion writes the package coordinates: the repository and the version.
func applyModuleVersion(module *v1beta1.Module, repositoryName, packageVersion string) {
	module.Spec.PackageRepositoryName = repositoryName
	module.Spec.PackageVersion = packageVersion
}

// setModuleAnnotation marks the key true, allocating the map when the module carries none.
func setModuleAnnotation(module *v1beta1.Module, key string) {
	if module.Annotations == nil {
		module.Annotations = make(map[string]string, 1)
	}

	module.Annotations[key] = "true"
}

// syncModuleConfigs carries what the module configs decide into the modules, after the passes above
// created and deleted them; it is the only pass that reads the configs. A released module the sync
// placed (from its release or out of the image) follows the channel and the update settings of the
// update policy its config names; with none, no channel of its own, so it follows Deckhouse. A config
// not migrated yet is migrated into the module of the same name, the CNI secret along with the config of
// its CNI. The config is not written here: the ModuleConfig controller marks it migrated when it first mirrors the module, so the start never waits on the
// ModuleConfig webhook. A module being deleted is left as is.
func (s *syncer) syncModuleConfigs(ctx context.Context) error {
	ctx, span := startSpan(ctx, "SyncModuleConfigs")
	defer span.End()

	configs, err := s.getModuleConfigs(ctx)
	if err != nil {
		return fmt.Errorf("get module configs: %w", err)
	}

	modules := new(v1beta1.ModuleList)
	if err := s.reader.List(ctx, modules); err != nil {
		return fmt.Errorf("list modules: %w", err)
	}

	updatePolicies, err := s.getUpdatePolicies(ctx)
	if err != nil {
		return fmt.Errorf("get update policies: %w", err)
	}

	cniSecret, err := s.getCNISecret(ctx)
	if err != nil {
		return fmt.Errorf("get the CNI secret: %w", err)
	}

	cniEnabled := hasExplicitCNI(modules.Items, configs)

	for i := range modules.Items {
		module := &modules.Items[i]
		if !module.DeletionTimestamp.IsZero() {
			continue
		}

		config, ok := configs[module.Name]

		if s.placed[module.Name] {
			channel, update := moduleUpdateOf(config, updatePolicies)
			if err := s.patchModule(ctx, module, func() { module.Spec.ReleaseChannel, module.Spec.Update = channel, update }); err != nil {
				return fmt.Errorf("set the channel of the '%s' module: %w", module.Name, err)
			}
		}

		if !ok || isMigrated(config) {
			continue
		}

		migrate := func() {
			applyModuleConfig(module, config)
			s.applyCNISecret(module, config, cniSecret, cniEnabled)
		}

		if err := s.patchModule(ctx, module, migrate); err != nil {
			return fmt.Errorf("migrate the '%s' module config: %w", module.Name, err)
		}

		// The spec patch may already have succeeded on a previous boot. Keep a
		// checkpoint written before the ModuleConfig controller marked the migration.
		if module.Name == packageNameGlobal && len(module.Status.LastAppliedConfiguration.Raw) == 0 {
			if err := s.seedGlobalCheckpoint(ctx, module); err != nil {
				return fmt.Errorf("seed global checkpoint: %w", err)
			}
		}

		s.logger.Debug("module config migrated into its module", slog.String("name", module.Name))
	}

	return nil
}

// seedGlobalCheckpoint makes the migrated settings available to enabled scripts before the first reconcile.
// TODO: Remove this helper and the PrepareGlobalCheckpoint callback when the
// ModuleConfig to Module V2 migration is removed. Normal reconciliation already saves the checkpoint.
func (s *syncer) seedGlobalCheckpoint(ctx context.Context, module *v1beta1.Module) error {
	settings, version, err := s.prepareGlobal(module.Spec.SettingsVersion, module.Spec.Settings.GetMap())
	if err != nil {
		return fmt.Errorf("prepare settings: %w", err)
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		return fmt.Errorf("encode settings: %w", err)
	}

	patch := client.MergeFrom(module.DeepCopy())
	module.Status.LastAppliedConfiguration.Raw = raw
	module.Status.LastAppliedConfigurationVersion = version
	if err := s.writer.Status().Patch(ctx, module, patch); err != nil {
		return fmt.Errorf("patch status: %w", err)
	}
	return nil
}

// patchModule applies mutate to the module spec and patches it, sending no patch without drift.
func (s *syncer) patchModule(ctx context.Context, module *v1beta1.Module, mutate func()) error {
	patch := client.MergeFrom(module.DeepCopy())
	mutate()

	patchData, err := patch.Data(module)
	if err != nil {
		return fmt.Errorf("build the patch: %w", err)
	}

	if string(patchData) == "{}" {
		return nil
	}

	if err = s.writer.Patch(ctx, module, client.RawPatch(patch.Type(), patchData)); err != nil {
		return fmt.Errorf("patch the module: %w", err)
	}

	return nil
}

// isMigrated reports whether the config was migrated into its module.
func isMigrated(config *v1alpha1.ModuleConfig) bool {
	_, ok := config.Annotations[v1alpha1.ModuleConfigAnnotationMigrated]
	return ok
}

// applyModuleConfig mirrors the module config into the module spec.
func applyModuleConfig(module *v1beta1.Module, config *v1alpha1.ModuleConfig) {
	module.Spec.Enabled = config.Spec.Enabled
	module.Spec.Settings = config.Spec.Settings
	module.Spec.SettingsVersion = config.Spec.Version
	module.Spec.Maintenance = config.Spec.Maintenance

	if module.Name == "control-plane-manager" {
		module.Spec.Settings = migrateControlPlaneManagerSettings(config.Spec.Settings)
	}
}

// The kube-apiserver template always enables these two plugins. Older configs could also list them as additional plugins.
func migrateControlPlaneManagerSettings(fields *v1alpha1.MappedFields) *v1alpha1.MappedFields {
	settings := fields.GetMap()
	apiserver, _ := settings["apiserver"].(map[string]any)
	plugins, _ := apiserver["admissionPlugins"].([]any)
	additional := slices.DeleteFunc(plugins, func(plugin any) bool {
		return plugin == "PodNodeSelector" || plugin == "PodTolerationRestriction"
	})
	if len(additional) == len(plugins) {
		return fields
	}

	apiserver["admissionPlugins"] = additional
	return v1alpha1.MakeMappedFields(settings)
}

// deleteUnresolvableModules deletes the modules the old module stack left without a package: no
// repository and no version. It runs before the passes that place modules, so a shipped or released
// module is recreated with its coordinates, and one never downloaded is gone: nothing can install it.
func (s *syncer) deleteUnresolvableModules(ctx context.Context) error {
	ctx, span := startSpan(ctx, "DeleteUnresolvableModules")
	defer span.End()

	modules := new(v1beta1.ModuleList)
	if err := s.reader.List(ctx, modules); err != nil {
		return fmt.Errorf("list modules: %w", err)
	}

	for i := range modules.Items {
		module := &modules.Items[i]
		if module.Name == packageNameGlobal ||
			module.Spec.PackageRepositoryName != "" || module.Spec.PackageVersion != "" {
			continue
		}

		if err := s.writer.Delete(ctx, module); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("delete the '%s' module: %w", module.Name, err)
		}

		s.logger.Info("module without a repository and a version deleted", slog.String("name", module.Name))
	}

	return nil
}

// syncDevModules transfers each override before releasing its finalizer.
func (s *syncer) syncDevModules(ctx context.Context) error {
	ctx, span := startSpan(ctx, "SyncDevModules")
	defer span.End()

	overrides := new(v1alpha2.ModulePullOverrideList)
	if err := s.reader.List(ctx, overrides); err != nil {
		return fmt.Errorf("list module pull overrides: %w", err)
	}

	for i := range overrides.Items {
		override := &overrides.Items[i]
		if !override.DeletionTimestamp.IsZero() {
			if err := s.deleteModulePullOverride(ctx, override); err != nil {
				return err
			}
			continue
		}

		module := new(v1beta1.Module)
		if err := s.reader.Get(ctx, client.ObjectKey{Name: override.Name}, module); err != nil {
			if apierrors.IsNotFound(err) {
				s.logger.Warn("skip the module pull override of a missing module", slog.String("name", override.Name))
				continue
			}

			return fmt.Errorf("get the '%s' module: %w", override.Name, err)
		}

		if module.Name == packageNameGlobal || module.IsEmbedded() {
			s.logger.Warn("skip the module pull override of an embedded module", slog.String("name", override.Name))
			continue
		}

		if override.Spec.ImageTag == "" || !module.DeletionTimestamp.IsZero() {
			continue
		}

		if !module.IsDevMode() || module.Spec.PackageVersion != override.Spec.ImageTag {
			patch := client.MergeFrom(module.DeepCopy())
			setModuleAnnotation(module, v1alpha1.PackageAnnotationDevMode)
			module.Spec.PackageVersion = override.Spec.ImageTag
			if err := s.writer.Patch(ctx, module, patch); err != nil {
				return fmt.Errorf("transfer override to module %q: %w", module.Name, err)
			}
		}

		if err := s.deleteModulePullOverride(ctx, override); err != nil {
			return err
		}
	}

	return nil
}

// deleteModulePullOverride removes the legacy finalizer and requests deletion unless already underway.
func (s *syncer) deleteModulePullOverride(ctx context.Context, override *v1alpha2.ModulePullOverride) error {
	if controllerutil.ContainsFinalizer(override, v1alpha2.ModulePullOverrideFinalizer) {
		patch := client.MergeFrom(override.DeepCopy())
		controllerutil.RemoveFinalizer(override, v1alpha2.ModulePullOverrideFinalizer)
		if err := s.writer.Patch(ctx, override, patch); err != nil {
			return client.IgnoreNotFound(fmt.Errorf("release override %q: %w", override.Name, err))
		}
	}

	if !override.DeletionTimestamp.IsZero() {
		return nil
	}

	if err := s.writer.Delete(ctx, override); client.IgnoreNotFound(err) != nil {
		return fmt.Errorf("delete override %q: %w", override.Name, err)
	}

	return nil
}

// dropLegacyConditions removes the conditions of the old module stack from all modules.
func (s *syncer) dropLegacyConditions(ctx context.Context) error {
	ctx, span := startSpan(ctx, "DropLegacyConditions")
	defer span.End()

	modules := new(v1beta1.ModuleList)
	if err := s.reader.List(ctx, modules); err != nil {
		return fmt.Errorf("list modules: %w", err)
	}

	for _, module := range modules.Items {
		if err := s.dropModuleLegacyConditions(ctx, &module); err != nil {
			return fmt.Errorf("drop legacy conditions for the '%s' module: %w", module.Name, err)
		}
	}

	return nil
}

// dropModuleLegacyConditions removes the conditions of the old module stack from a module the package
// runtime now owns. A module carrying none is not patched.
func (s *syncer) dropModuleLegacyConditions(ctx context.Context, module *v1beta1.Module) error {
	patch := client.MergeFrom(module.DeepCopy())

	for _, conditionType := range legacyModuleConditions {
		metautils.RemoveStatusCondition(&module.Status.Conditions, conditionType)
	}

	patchData, err := patch.Data(module)
	if err != nil {
		return fmt.Errorf("build the status patch for the '%s' module: %w", module.Name, err)
	}

	if string(patchData) == "{}" {
		return nil
	}

	if err = s.writer.Status().Patch(ctx, module, client.RawPatch(patch.Type(), patchData)); err != nil {
		return fmt.Errorf("patch the status of the '%s' module: %w", module.Name, err)
	}

	s.logger.Debug("legacy module conditions dropped", slog.String("name", module.Name))

	return nil
}
