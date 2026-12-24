/*
Copyright 2024 Flant JSC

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

package releaseupdater

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"go.opentelemetry.io/otel"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/app"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/metrics"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1beta1"
	"github.com/deckhouse/deckhouse/go_lib/dependency/extenders"
	"github.com/deckhouse/deckhouse/go_lib/dependency/extenders/kubernetesversion"
	"github.com/deckhouse/deckhouse/go_lib/dependency/requirements"
	"github.com/deckhouse/deckhouse/go_lib/set"
	"github.com/deckhouse/deckhouse/pkg/log"
	metricsstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
)

const (
	deckhouseClusterKubernetesConfigMap = "d8-cluster-kubernetes"
	k8sAutomaticUpdateMode              = "Automatic"
	reqCheckerServiceName               = "requirements-checker"
)

type RequirementsChecker[T any] interface {
	MetRequirements(ctx context.Context, v *T) []NotMetReason
}

type Check[T any] interface {
	GetName() string
	Verify(ctx context.Context, v *T) error
}

type NotMetReason struct {
	Reason  string
	Message string
}

// CheckerOption represents an option for configuring a Checker
type CheckerOption func(*CheckerConfig)

// CheckerConfig holds configuration for a Checker
type CheckerConfig struct {
	logger *log.Logger
}

// WithLogger sets the logger for the checker
func WithLogger(logger *log.Logger) CheckerOption {
	return func(config *CheckerConfig) {
		config.logger = logger
	}
}

// applyOptions applies the given options to the config
func applyOptions(options []CheckerOption) *CheckerConfig {
	config := &CheckerConfig{}
	for _, option := range options {
		option(config)
	}
	return config
}

var _ RequirementsChecker[v1alpha1.DeckhouseRelease] = (*Checker[v1alpha1.DeckhouseRelease])(nil)

type Checker[T any] struct {
	fns []Check[T]

	logger *log.Logger
}

func (c *Checker[T]) MetRequirements(ctx context.Context, v *T) []NotMetReason {
	ctx, span := otel.Tracer(reqCheckerServiceName).Start(ctx, "met-requirements")
	defer span.End()

	reasons := make([]NotMetReason, 0)

	for _, fn := range c.fns {
		err := fn.Verify(ctx, v)
		if err != nil {
			reasons = append(reasons, NotMetReason{
				Reason:  fn.GetName(),
				Message: err.Error(),
			})
		}
	}

	return reasons
}

// NewDeckhouseReleaseRequirementsChecker returns DeckhouseRelease checker with this checks:
//
// 1) deckhouse version check
// 2) deckhouse requirements check
// 3) deckhouse kubernetes version check
// 4) migrated modules check
// 5) module v2 check
//
// for more checks information - look at extenders
func NewDeckhouseReleaseRequirementsChecker(k8sclient client.Client, enabledModules []string, exts extenders.IExtendersStack, metricStorage metricsstorage.Storage, options ...CheckerOption) (*Checker[v1alpha1.DeckhouseRelease], error) {
	config := applyOptions(options)

	if config.logger == nil {
		config.logger = log.NewLogger().Named("deckhouse-release-requirements-checker")
	}

	k8sCheck, err := newKubernetesVersionCheck(k8sclient, enabledModules)
	if err != nil {
		return nil, err
	}

	return &Checker[v1alpha1.DeckhouseRelease]{
		fns: []Check[v1alpha1.DeckhouseRelease]{
			newDeckhouseVersionCheck(enabledModules, exts),
			newDeckhouseRequirementsCheck(enabledModules, exts),
			k8sCheck,
			newMigratedModulesCheck(k8sclient, metricStorage, config.logger),
			newModuleV2Check(),
		},
		logger: config.logger,
	}, nil
}

type deckhouseVersionCheck struct {
	name string
	exts extenders.IExtendersStack

	enabledModules set.Set
}

func newDeckhouseVersionCheck(enabledModules []string, exts extenders.IExtendersStack) *deckhouseVersionCheck {
	return &deckhouseVersionCheck{
		name:           "deckhouse version check",
		enabledModules: set.New(enabledModules...),
		exts:           exts,
	}
}

func (c *deckhouseVersionCheck) GetName() string {
	return c.name
}

func (c *deckhouseVersionCheck) Verify(_ context.Context, dr *v1alpha1.DeckhouseRelease) error {
	releaseName, err := c.exts.GetDeckhouseVersion().ValidateBaseVersion(dr.GetVersion().String())
	if err != nil {
		// invalid deckhouse version in deckhouse release
		// or an enabled module has requirements
		// prevent deckhouse release from becoming predicted
		if releaseName == "" || c.enabledModules.Has(releaseName) {
			return fmt.Errorf("validate base version: %w", err)
		}
	}

	return nil
}

type kubernetesVersionCheck struct {
	name string

	enabledModules              set.Set
	clusterKubernetesUpdateMode string

	k8sclient client.Client
}

func newKubernetesVersionCheck(k8sclient client.Client, enabledModules []string) (*kubernetesVersionCheck, error) {
	c := &kubernetesVersionCheck{
		name:           "kubernetes version check",
		enabledModules: set.New(enabledModules...),
		k8sclient:      k8sclient,
	}

	err := c.initClusterKubernetesVersion(context.TODO())
	// if discovery failed, we musn't suspend the release
	if err != nil {
		return nil, fmt.Errorf("getting cluster kubernetes version: %w", err)
	}

	return c, nil
}

func (c *kubernetesVersionCheck) GetName() string {
	return c.name
}

func (c *kubernetesVersionCheck) Verify(_ context.Context, dr *v1alpha1.DeckhouseRelease) error {
	if c.isKubernetesVersionAutomatic() && len(dr.GetRequirements()["autoK8sVersion"]) > 0 {
		if moduleName, err := kubernetesversion.Instance().ValidateBaseVersion(dr.GetRequirements()["autoK8sVersion"]); err != nil {
			// invalid auto kubernetes version in deckhouse release
			// or an enabled module has requirements
			// prevent deckhouse release from becoming predicted
			if moduleName == "" || c.enabledModules.Has(moduleName) {
				return fmt.Errorf("validate base version: %w", err)
			}
		}
	}

	return nil
}

func (c *kubernetesVersionCheck) isKubernetesVersionAutomatic() bool {
	return c.clusterKubernetesUpdateMode == k8sAutomaticUpdateMode
}

type clusterKubernetesSpec struct {
	UpdateMode string `json:"updateMode"`
}

// The ConfigMap rather than values, which belong to the addon-operator process and are not visible
// here. A missing ConfigMap or empty updateMode is non-Automatic (fail-open): this checker must not
// block Deckhouse updates on cold start.
func (c *kubernetesVersionCheck) initClusterKubernetesVersion(ctx context.Context) error {
	key := client.ObjectKey{Namespace: app.NamespaceKubeSystem, Name: deckhouseClusterKubernetesConfigMap}
	cm := new(corev1.ConfigMap)
	if err := c.k8sclient.Get(ctx, key, cm); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("failed to get the %q ConfigMap: %w", deckhouseClusterKubernetesConfigMap, err)
	}

	specRaw, ok := cm.Data["spec"]
	if !ok || specRaw == "" {
		return nil
	}

	spec := new(clusterKubernetesSpec)
	if err := yaml.Unmarshal([]byte(specRaw), spec); err != nil {
		// Degrade rather than fail: this error reaches both the DeckhouseRelease reconciler and its
		// webhook, so one hand-broken key would stop all release processing cluster-wide.
		log.Warn("cannot parse the cluster kubernetes ConfigMap spec, treating the update mode as unknown",
			slog.String("config_map", deckhouseClusterKubernetesConfigMap), log.Err(err))
		return nil
	}
	c.clusterKubernetesUpdateMode = spec.UpdateMode
	return nil
}

type deckhouseRequirementsCheck struct {
	name string
	exts extenders.IExtendersStack

	enabledModules set.Set
}

func newDeckhouseRequirementsCheck(enabledModules []string, exts extenders.IExtendersStack) *deckhouseRequirementsCheck {
	return &deckhouseRequirementsCheck{
		name:           "deckhouse requirements check",
		exts:           exts,
		enabledModules: set.New(enabledModules...),
	}
}

func (c *deckhouseRequirementsCheck) GetName() string {
	return c.name
}

func (c *deckhouseRequirementsCheck) Verify(_ context.Context, dr *v1alpha1.DeckhouseRelease) error {
	for key, value := range dr.GetRequirements() {
		// these fields are checked by extenders in module release controller
		if c.exts.IsExtendersField(key) {
			continue
		}

		passed, err := requirements.CheckRequirement(key, value, c.enabledModules)
		if !passed {
			msg := fmt.Sprintf("%q requirement for DeckhouseRelease %q not met: %s", key, dr.GetVersion(), err)

			return errors.New(msg)
		}
	}

	return nil
}

// NewPreApplyChecker returns Release checker with this checks:
//
// 1) disruption check
func NewPreApplyChecker(settings *Settings, logger *log.Logger) *Checker[v1alpha1.Release] {
	return &Checker[v1alpha1.Release]{
		fns: []Check[v1alpha1.Release]{
			newDisruptionCheck(settings),
		},
		logger: logger,
	}
}

type disruptionCheck struct {
	name     string
	settings *Settings
}

// check: release disruptions (hard lock)
func newDisruptionCheck(settings *Settings) *disruptionCheck {
	return &disruptionCheck{
		name:     "release disruption check",
		settings: settings,
	}
}

func (c *disruptionCheck) GetName() string {
	return c.name
}

func (c *disruptionCheck) Verify(_ context.Context, pointer *v1alpha1.Release) error {
	release := *pointer

	if !c.settings.InDisruptionApprovalMode() {
		return nil
	}

	for _, key := range release.GetDisruptions() {
		hasDisruptionUpdate, reason := requirements.HasDisruption(key)
		if hasDisruptionUpdate && !release.GetDisruptionApproved() {
			return fmt.Errorf("(`kubectl annotate DeckhouseRelease %s release.deckhouse.io/disruption-approved=true`): %s", release.GetName(), reason)
		}
	}

	return nil
}

// NewModuleReleaseRequirementsChecker returns ModuleRelease checker with this checks:
//
// 1) module release requirements check
//
// for more checks information - look at extenders
func NewModuleReleaseRequirementsChecker(exts extenders.IExtendersStack, options ...CheckerOption) (*Checker[v1alpha1.ModuleRelease], error) {
	config := applyOptions(options)

	if config.logger == nil {
		config.logger = log.NewLogger().Named("module-release-requirements-checker")
	}

	return &Checker[v1alpha1.ModuleRelease]{
		fns: []Check[v1alpha1.ModuleRelease]{
			newModuleRequirementsCheck(exts),
		},
		logger: config.logger,
	}, nil
}

type moduleRequirementsCheck struct {
	name string
	exts extenders.IExtendersStack
}

func newModuleRequirementsCheck(exts extenders.IExtendersStack) *moduleRequirementsCheck {
	return &moduleRequirementsCheck{
		name: "deckhouse requirements check",
		exts: exts,
	}
}

func (c *moduleRequirementsCheck) GetName() string {
	return c.name
}

func (c *moduleRequirementsCheck) Verify(_ context.Context, mr *v1alpha1.ModuleRelease) error {
	err := c.exts.CheckModuleReleaseRequirements(mr.GetModuleName(), mr.GetName(), mr.GetVersion(), mr.GetModuleReleaseRequirements())
	if err != nil {
		return fmt.Errorf("check module release requirements: %w", err)
	}

	return nil
}

// moduleV2RequirementKey is the release.yaml requirement of a release that runs only with Module v2.
//
// The check is evaluated by the version already INSTALLED, and a version without it lets the key
// through. So it ships one release ahead of the release that sets the key.
const moduleV2RequirementKey = "moduleV2"

// moduleV2Check keeps a release that requires Module v2 off a cluster that runs without it.
type moduleV2Check struct {
	name string
}

func newModuleV2Check() *moduleV2Check {
	return &moduleV2Check{name: "module v2 check"}
}

func (c *moduleV2Check) GetName() string {
	return c.name
}

func (c *moduleV2Check) Verify(_ context.Context, dr *v1alpha1.DeckhouseRelease) error {
	if dr.GetRequirements()[moduleV2RequirementKey] == "true" && !app.ModuleV2Enabled() {
		return fmt.Errorf(
			"DeckhouseRelease %q requires Module v2, and the cluster runs without it: "+
				"set `moduleV2Enabled: true` in the settings of the `global` ModuleConfig",
			dr.GetVersion())
	}

	return nil
}

type migratedModulesCheck struct {
	name string

	k8sclient     client.Client
	metricStorage metricsstorage.Storage
	logger        *log.Logger
}

func newMigratedModulesCheck(k8sclient client.Client, metricStorage metricsstorage.Storage, logger *log.Logger) *migratedModulesCheck {
	return &migratedModulesCheck{
		name:          "migrated modules check",
		k8sclient:     k8sclient,
		metricStorage: metricStorage,
		logger:        logger,
	}
}

func (c *migratedModulesCheck) GetName() string {
	return c.name
}

func (c *migratedModulesCheck) Verify(ctx context.Context, dr *v1alpha1.DeckhouseRelease) error {
	c.metricStorage.Grouped().ExpireGroupMetrics(metrics.MigratedModuleNotFoundGroup)
	c.metricStorage.Grouped().ExpireGroupMetrics(metrics.MigratedModuleNotDownloadedGroup)

	modules := dr.GetMigratedModules()
	if len(modules) == 0 {
		return nil
	}

	c.logger.Debug("checking migrated modules", slog.Any("modules", modules))

	if app.ModuleV2Enabled() {
		return c.verifyV2(ctx, modules)
	}

	// Fetch ModuleConfigs and ModuleSources
	moduleList := &v1alpha1.ModuleList{}
	if err := c.k8sclient.List(ctx, moduleList); err != nil {
		return fmt.Errorf("failed to list Modules: %w", err)
	}

	releaseList := &v1alpha1.ModuleReleaseList{}
	if err := c.k8sclient.List(ctx, releaseList); err != nil {
		return fmt.Errorf("failed to list ModuleReleases: %w", err)
	}

	sourceList := &v1alpha1.ModuleSourceList{}
	if err := c.k8sclient.List(ctx, sourceList); err != nil {
		return fmt.Errorf("failed to list ModuleSources: %w", err)
	}

	for _, moduleName := range modules {
		moduleEnabled := false
		// Check if module exists in ModuleList and is enabled
		for _, module := range moduleList.Items {
			if module.Name == moduleName {
				if module.IsCondition(v1alpha1.ModuleConditionEnabledByModuleManager, corev1.ConditionTrue) {
					c.logger.Debug("migrated module is enabled", slog.String("module", moduleName))
					moduleEnabled = true
				} else {
					c.logger.Debug("migrated module is disabled", slog.String("module", moduleName))
				}
				break
			}
		}
		if !moduleEnabled {
			continue
		}

		// An enabled migrated module must already be pre-staged on the filesystem
		// before the upgrade drops its embedded copy. A Deployed ModuleRelease means
		// the module is downloaded and present on disk, so the upgrade will not race
		// a registry download that could leave the module unavailable.
		if c.hasDeployedRelease(moduleName, releaseList) {
			c.logger.Debug("migrated module is pre-downloaded", slog.String("module", moduleName))
			continue
		}

		// No Deployed ModuleRelease - the upgrade is blocked either way, but the two
		// causes need different operator actions, so distinguish them with separate
		// metrics/alerts:
		if !c.isAvailableInAnySource(moduleName, sourceList) {
			// Terminal: no ModuleSource offers the module at all. Waiting will not
			// help - the operator must publish it in a ModuleSource (or fix the
			// module's configured source) before upgrading.
			c.setMigratedModuleNotFoundAlert(moduleName)
			c.logger.Warn("migrated module is not available in any ModuleSource registry", slog.String("module", moduleName))

			return fmt.Errorf(`migrated module '%s' not found in any ModuleSource registry: publish it in a ModuleSource (or fix the module's source) before upgrading`, moduleName)
		}

		// Transient: a ModuleSource offers the module, but it has not been downloaded
		// yet. Waiting for the source controller to pre-stage it resolves this, so this
		// is not the terminal "not found" case and gets its own metric/alert.
		c.setMigratedModuleNotDownloadedAlert(moduleName)
		c.logger.Warn("migrated module has no Deployed ModuleRelease, it is not pre-downloaded yet", slog.String("module", moduleName))

		return fmt.Errorf(`migrated module '%s' is not pre-downloaded yet: no Deployed ModuleRelease found, wait for the module to be downloaded from a ModuleSource before upgrading`, moduleName)
	}

	c.logger.Debug("all migrated modules validation passed")

	return nil
}

// verifyV2 waits for enabled modules to finish switching to an external repository before upgrading Deckhouse.
func (c *migratedModulesCheck) verifyV2(ctx context.Context, modules []string) error {
	list := new(v1beta1.ModuleList)
	if err := c.k8sclient.List(ctx, list); err != nil {
		return fmt.Errorf("list modules: %w", err)
	}

	enabled := make(map[string]*v1beta1.Module, len(list.Items))
	for i := range list.Items {
		m := &list.Items[i]
		if m.Status.Enabled != nil && *m.Status.Enabled {
			enabled[m.Name] = m
		}
	}

	for _, name := range modules {
		m := enabled[name]
		if m == nil {
			continue
		}
		if m.IsEmbedded() || m.Spec.PackageRepositoryName == "" {
			c.setMigratedModuleNotFoundAlert(name)
			return fmt.Errorf("switch module %q to an external repository before upgrading Deckhouse", name)
		}
		if err := checkExternalModule(m); err != nil {
			c.setMigratedModuleNotDownloadedAlert(name)
			return err
		}
	}
	return nil
}

// checkExternalModule checks activation and readiness because the previous revision can still report Ready.
func checkExternalModule(m *v1beta1.Module) error {
	target := m.TargetVersion()
	current := m.InstalledVersion()
	activated := current != "" && current == target
	if m.IsDevMode() {
		// Dev tags resolve to digests. Any active dev image proves the module has left the Deckhouse image.
		activated = v1beta1.IsDevModuleVersion(current)
	}
	if !activated {
		return fmt.Errorf("module %q is waiting for external version %q to activate", m.Name, target)
	}
	if update := apimeta.FindStatusCondition(m.Status.Conditions, "UpdateInstalled"); update != nil && update.Status != metav1.ConditionTrue {
		return fmt.Errorf("external version %q of module %q is not yet installed", target, m.Name)
	}
	if !apimeta.IsStatusConditionTrue(m.Status.Conditions, "Ready") {
		return fmt.Errorf("module %q is not ready on external version %q", m.Name, target)
	}
	return nil
}

// hasDeployedRelease reports whether the module has a Deployed ModuleRelease,
// i.e. the module is downloaded and present on the filesystem.
func (c *migratedModulesCheck) hasDeployedRelease(moduleName string, releaseList *v1alpha1.ModuleReleaseList) bool {
	for _, release := range releaseList.Items {
		if release.GetModuleName() == moduleName && release.Status.Phase == v1alpha1.ModuleReleasePhaseDeployed {
			return true
		}
	}
	return false
}

// isAvailableInAnySource reports whether at least one ModuleSource advertises the
// module without a pull error. It distinguishes a module that simply has not been
// downloaded yet (available, transient) from one that no source offers at all
// (terminal).
func (c *migratedModulesCheck) isAvailableInAnySource(moduleName string, sourceList *v1alpha1.ModuleSourceList) bool {
	for i := range sourceList.Items {
		if c.isModuleAvailableInSource(moduleName, &sourceList.Items[i]) {
			return true
		}
	}
	return false
}

// isModuleAvailableInSource checks if a module is available in a specific ModuleSource.
func (c *migratedModulesCheck) isModuleAvailableInSource(moduleName string, source *v1alpha1.ModuleSource) bool {
	for _, availableModule := range source.Status.AvailableModules {
		if availableModule.Name == moduleName {
			// a pull error means the module is not actually available
			return availableModule.Error == ""
		}
	}
	return false
}

// setMigratedModuleNotFoundAlert reports a missing source in V1 or a missing external selection in V2.
func (c *migratedModulesCheck) setMigratedModuleNotFoundAlert(moduleName string) {
	// Set the metric value to 1 to trigger alert
	c.metricStorage.Grouped().GaugeSet(
		metrics.MigratedModuleNotFoundGroup,
		metrics.MigratedModuleNotFoundMetricName,
		1,
		map[string]string{
			metrics.LabelModule: moduleName,
		})
}

// setMigratedModuleNotDownloadedAlert reports a pending download in V1 or an incomplete migration in V2.
func (c *migratedModulesCheck) setMigratedModuleNotDownloadedAlert(moduleName string) {
	// Set the metric value to 1 to trigger alert
	c.metricStorage.Grouped().GaugeSet(
		metrics.MigratedModuleNotDownloadedGroup,
		metrics.MigratedModuleNotDownloadedMetricName,
		1,
		map[string]string{
			metrics.LabelModule: moduleName,
		})
}
