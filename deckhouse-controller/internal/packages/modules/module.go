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

package modules

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/flant/addon-operator/pkg"
	addontypes "github.com/flant/addon-operator/pkg/hook/types"
	gohook "github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/pkg/module_manager/models/hooks/kind"
	bctx "github.com/flant/shell-operator/pkg/hook/binding_context"
	hookcontroller "github.com/flant/shell-operator/pkg/hook/controller"
	shtypes "github.com/flant/shell-operator/pkg/hook/types"
	objectpatch "github.com/flant/shell-operator/pkg/kube/object_patch"
	kubeeventsmanager "github.com/flant/shell-operator/pkg/kube_events_manager"
	schedulemanager "github.com/flant/shell-operator/pkg/schedule_manager"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"github.com/deckhouse/module-sdk/pkg/settingscheck"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/metrics"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/schedule"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/schedule/rule/script"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/hooks"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/nelm"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/values"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/registry"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/addonutils"
	"github.com/deckhouse/deckhouse/go_lib/configtools/conversion"
	"github.com/deckhouse/deckhouse/pkg/log"
	metricsstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
)

// Module represents a running instance of a package.
// It contains hooks, values storage, and configuration for execution.
//
// Thread Safety: The Module itself is not thread-safe, but its hooks and values
// storage components use internal synchronization.
type Module struct {
	name string // Package name
	path string // path to the package dir on fs

	// version is the parsed semver version of the package, derived from definition.Version.
	// Falls back to "0.0.0" if the version string cannot be parsed.
	version *semver.Version

	// running: OnStartup succeeded since the hooks were initialized; DisableHooks resets it, so
	// OnStartup runs once per enable.
	running atomic.Bool

	// initialized: the hook controllers are built; only the snapshots dump reads it. Guarded by
	// hooksMu.
	initialized bool
	// hooksMu guards the hook controllers and initialized against the debug snapshots dump:
	// InitializeHooks and DisableHooks write under it. Hook runs read the controllers without it,
	// which is safe because the lanes' stop (hooklane) waits for every run before DisableHooks.
	hooksMu sync.RWMutex
	// unlocked are the monitors whose events are unlocked, the only ones the snapshots dump reads;
	// guarded by hooksMu.
	unlocked hooks.Unlocked

	definition Definition            // Module definition
	digests    map[string]string     // Package digests
	repository registry.Remote       // Module repository
	embedded   bool                  // Package ships inside the Deckhouse image
	converter  *conversion.Converter // Schema version converter for settings

	hooks         *hooks.Storage      // Hook storage with indices
	values        *values.Storage     // Values storage with layering
	settingsCheck *kind.SettingsCheck // Hook to validate settings

	// maintenance is the package maintenance mode, set by Current on accept and read
	// by the nelm layer. Empty (Managed) means reconcile normally. Guarded by mu:
	// Global's webhook render reads it while Current may write it.
	mu          sync.Mutex
	maintenance nelm.MaintenanceState

	patcher           *objectpatch.ObjectPatcher
	scheduleManager   schedulemanager.ScheduleManager
	kubeEventsManager kubeeventsmanager.KubeEventsManager

	metricStorage metricsstorage.Storage

	globalValuesGetter   GlobalValuesGetter
	globalSettingsGetter GlobalValuesGetter

	logger *log.Logger
}

// Config holds configuration for creating a new Module instance.
type Config struct {
	Path         string            // Path to package dir
	StaticValues addonutils.Values // Static values from values.yaml files

	Definition Definition // Module definition

	Digests    map[string]string // Package images digests(images_digests.json)
	Repository registry.Remote   // Package repository options
	Embedded   bool              // Package ships inside the Deckhouse image

	ConfigSchema []byte // OpenAPI config schema (YAML)
	ValuesSchema []byte // OpenAPI values schema (YAML)

	Hooks []hooks.Hook // Discovered hooks

	SettingsCheck *kind.SettingsCheck
	Conversions   *conversion.Converter // Schema version converter

	Patcher           *objectpatch.ObjectPatcher
	ScheduleManager   schedulemanager.ScheduleManager
	KubeEventsManager kubeeventsmanager.KubeEventsManager

	MetricStorage metricsstorage.Storage

	GlobalValuesGetter   GlobalValuesGetter
	GlobalSettingsGetter GlobalValuesGetter // Global's settings, exposed to hooks as ConfigValues.global
}

type GlobalValuesGetter func() addonutils.Values

// NewModuleByConfig creates a new Module instance with the specified configuration.
// It initializes hook storage, adds all discovered hooks, and creates values storage.
//
// Returns error if hook initialization or values storage creation fails.
func NewModuleByConfig(name string, cfg *Config, logger *log.Logger) (*Module, error) {
	m := new(Module)

	m.name = name
	m.running = atomic.Bool{}

	m.path = cfg.Path
	m.definition = cfg.Definition
	m.digests = cfg.Digests
	m.repository = cfg.Repository
	m.embedded = cfg.Embedded
	m.settingsCheck = cfg.SettingsCheck
	m.converter = cfg.Conversions
	m.patcher = cfg.Patcher
	m.metricStorage = cfg.MetricStorage
	m.scheduleManager = cfg.ScheduleManager
	m.kubeEventsManager = cfg.KubeEventsManager
	m.globalValuesGetter = cfg.GlobalValuesGetter
	m.globalSettingsGetter = cfg.GlobalSettingsGetter
	m.logger = logger

	parsed, err := semver.NewVersion(m.definition.Version)
	if err != nil {
		parsed = semver.MustParse("0.0.0")
	}

	m.version = parsed

	m.hooks = hooks.NewStorage()
	if err = m.addHooks(cfg.Hooks...); err != nil {
		return nil, fmt.Errorf("add hooks: %v", err)
	}

	m.values, err = values.NewStorage(m.name, cfg.StaticValues, cfg.ConfigSchema, cfg.ValuesSchema)
	if err != nil {
		return nil, fmt.Errorf("build values storage: %v", err)
	}

	if cfg.Repository.Repository != "" {
		// TODO(ipaqsa): get rid of it after migration to module v2
		m.values.InjectRegistryValue(cfg.Repository)
	}

	return m, nil
}

// addHooks initializes and adds hooks to the module's hook storage.
// For each hook, it initializes the configuration and sets up logging/metrics labels.
func (m *Module) addHooks(found ...hooks.Hook) error {
	for _, hook := range found {
		if err := hook.InitializeHookConfig(); err != nil {
			return fmt.Errorf("initialize hook configuration: %w", err)
		}

		// Configure logging and metrics labels for Kubernetes event hooks
		for _, kubeCfg := range hook.GetHookConfig().OnKubernetesEvents {
			kubeCfg.Monitor.Metadata.LogLabels[pkg.LogKeyHook] = hook.GetName()
			kubeCfg.Monitor.Metadata.LogLabels["hook.type"] = "package"

			// package tells apart the series of same-named hooks of different packages.
			kubeCfg.Monitor.Metadata.MetricLabels = map[string]string{
				pkg.MetricKeyHook:    hook.GetName(),
				pkg.MetricKeyBinding: kubeCfg.BindingName,
				metrics.LabelPackage: m.GetName(),
				pkg.MetricKeyQueue:   kubeCfg.Queue,
				pkg.MetricKeyKind:    kubeCfg.Monitor.Kind,
			}
		}

		m.hooks.Add(hook)
	}

	return nil
}

// RuntimeValues holds runtime values that are not part of schema.
// These values are passed to helm templates under .Runtime prefix.
type RuntimeValues struct {
	Package addonutils.Values `json:"Package"`
}

// getRuntimeValues returns values that are not part of schema.
// Instance contains name and namespace of the running instance.
// Package contains package metadata (name, version, digests, registry).
func (m *Module) getRuntimeValues() RuntimeValues {
	return RuntimeValues{
		Package: addonutils.Values{
			"Name":     m.definition.Name,
			"Digests":  m.digests,
			"Registry": m.repository,
			"Version":  m.definition.Version,
			"Embedded": m.embedded,
		},
	}
}

// GetRuntimeValues returns runtime values in string format
func (m *Module) GetRuntimeValues() string {
	runtimeValues := m.getRuntimeValues()
	marshalled, _ := json.Marshal(runtimeValues)

	marshalledGlobal, _ := json.Marshal(m.globalValuesGetter())

	return fmt.Sprintf("Module=%s,Platform=%s", marshalled, marshalledGlobal)
}

// GetDigests returns the image digests of the package (images_digests.json); Global publishes
// them into the global values for every render.
func (m *Module) GetDigests() map[string]string {
	return m.digests
}

// GetName returns the full module identifier.
func (m *Module) GetName() string {
	return m.name
}

// GetVersion return the package version
func (m *Module) GetVersion() *semver.Version {
	return m.version
}

// GetPath returns path to the package dir
func (m *Module) GetPath() string {
	return m.path
}

// GetEnabledScriptDescriptor returns the enabled script descriptor for the package
func (m *Module) GetEnabledScriptDescriptor() *script.Descriptor {
	path := filepath.Join(m.path, "enabled")
	if _, err := os.Stat(path); err != nil {
		return nil
	}

	return &script.Descriptor{
		Path:     path,
		Settings: m.GetSettings(),
		Values: addonutils.MergeValues(
			addonutils.Values{"global": m.globalValuesGetter()},
			addonutils.Values{addonutils.ModuleNameToValuesKey(m.name): m.values.GetValues()},
		),
	}
}

// GetHooksQueues returns package queues from all hooks
func (m *Module) GetHooksQueues() []string {
	var res []string //nolint:prealloc
	scheduleHooks := m.hooks.GetHooksByBinding(shtypes.Schedule)
	for _, hook := range scheduleHooks {
		for _, hookBinding := range hook.GetHookConfig().Schedules {
			res = append(res, hookBinding.Queue)
		}
	}

	kubeEventsHooks := m.hooks.GetHooksByBinding(shtypes.OnKubernetesEvent)
	for _, hook := range kubeEventsHooks {
		for _, hookBinding := range hook.GetHookConfig().OnKubernetesEvents {
			res = append(res, hookBinding.Queue)
		}
	}

	slices.Sort(res)
	return slices.Compact(res)
}

// GetHookSnapshotsDump returns the snapshots of the hooks' unlocked monitors (hooks.SnapshotsDump).
func (m *Module) GetHookSnapshotsDump() map[string]any {
	m.hooksMu.RLock()
	defer m.hooksMu.RUnlock()

	snapshots := make(map[string]any)
	if !m.initialized {
		return snapshots
	}

	for _, hook := range m.hooks.GetHooks() {
		snapshots[hook.GetName()] = hooks.SnapshotsDump(hook.GetHookConfig().OnKubernetesEvents, m.kubeEventsManager, m.unlocked)
	}

	return snapshots
}

// GetValuesChecksum returns a checksum of the current values.
// Used to detect if values changed after hook execution.
func (m *Module) GetValuesChecksum() string {
	return m.values.GetValuesChecksum()
}

// ValidateSettings converts settings to the latest schema version (if a converter
// is available), then validates against OpenAPI schema and calls the settings check
// hook if defined.
func (m *Module) ValidateSettings(ctx context.Context, settingsVersion int, settings addonutils.Values) (settingscheck.Result, error) {
	settings, err := m.convertSettings(settingsVersion, settings)
	if err != nil {
		return settingscheck.Result{Message: err.Error()}, nil
	}

	if err = m.values.ValidateSettings(settings); err != nil {
		return settingscheck.Result{Message: err.Error()}, nil
	}

	// apply defaults from config values spec
	settings = m.values.ApplySettingsDefaults(settings)

	// no need to call the settings check if nothing changed
	if m.values.GetSettingsChecksum() == settings.Checksum() {
		return settingscheck.Result{Valid: true}, nil
	}

	if m.settingsCheck != nil {
		return m.settingsCheck.Check(ctx, settings)
	}

	return settingscheck.Result{
		Valid: true,
	}, nil
}

// GetValues returns values with hooks patches.
//
// Module values are exposed both flat (.Values.replicas) and under the module's
// camelCase key (.Values.<moduleName>.replicas) so templates written for the old
// addon-operator layout keep working.
func (m *Module) GetValues() addonutils.Values {
	moduleValues := m.values.GetValues()
	return addonutils.MergeValues(
		addonutils.Values{"global": m.globalValuesGetter()},
		moduleValues,
		addonutils.Values{addonutils.ModuleNameToValuesKey(m.name): moduleValues},
	)
}

// getHookConfigValues exposes settings with schema defaults flat and, as addon-operator did, under the module key and global.
func (m *Module) getHookConfigValues() addonutils.Values {
	settings := m.values.GetSettings()

	global := addonutils.Values{}
	if m.globalSettingsGetter != nil {
		global = m.globalSettingsGetter()
	}

	return addonutils.MergeValues(
		settings,
		addonutils.Values{"global": global},
		addonutils.Values{addonutils.ModuleNameToValuesKey(m.name): settings},
	)
}

// ApplySettings converts settings to the latest schema version (if a converter
// is available), then applies them to the values storage.
func (m *Module) ApplySettings(_ context.Context, settingsVersion int, settings addonutils.Values) error {
	settings, err := m.convertSettings(settingsVersion, settings)
	if err != nil {
		return err
	}

	return m.values.ApplySettings(settings)
}

// convertSettings converts settings to the latest schema version.
// A zero settingsVersion (ModuleConfig without spec.version) is read as version 1:
// the chain is what materializes fields the latest schema requires, so skipping it
// leaves an unversioned config permanently invalid.
func (m *Module) convertSettings(settingsVersion int, settings addonutils.Values) (addonutils.Values, error) {
	if m.converter == nil {
		return settings, nil
	}

	if settingsVersion == 0 {
		settingsVersion = 1
	}

	// nothing converts back, and settings of a later version left as written would be read in this one
	if latest := m.converter.LatestVersion(); settingsVersion > latest {
		return nil, fmt.Errorf("settings version %d is newer than the latest %d", settingsVersion, latest)
	}

	// the converter skips a nil document, and an absent spec.settings is exactly
	// the case the chain has to fill in
	if settings == nil {
		settings = addonutils.Values{}
	}

	_, converted, err := m.converter.ConvertToLatest(settingsVersion, settings)
	if err != nil {
		return nil, fmt.Errorf("convert settings: %w", err)
	}

	return converted, nil
}

// LatestSettingsVersion returns the latest settings-schema version, the one effective settings
// are in; 0 without a converter.
func (m *Module) LatestSettingsVersion() int {
	if m.converter == nil {
		return 0
	}

	return m.converter.LatestVersion()
}

// GetSettings returns the effective settings: user config merged with
// config-schema defaults. Same payload exposed to templates as .Module.Settings.
func (m *Module) GetSettings() addonutils.Values {
	return m.values.GetSettings()
}

// SetMaintenance records the module maintenance mode from Module.spec.maintenance.
func (m *Module) SetMaintenance(state nelm.MaintenanceState) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.maintenance = state
}

// GetMaintenance returns the module maintenance mode. Empty (Managed) means the
// module reconciles normally.
func (m *Module) GetMaintenance() nelm.MaintenanceState {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.maintenance
}

// GetConstraints returns scheduler checks, their determine if an module should be enabled/disabled
func (m *Module) GetConstraints() schedule.Constraints {
	return m.definition.Constraints()
}

// IsCritical reports the critical flag declared in the module image.
func (m *Module) IsCritical() bool { return m.definition.Critical }

// IsDeprecated reports the stage declared by the loaded module image.
func (m *Module) IsDeprecated() bool { return m.definition.Stage == "Deprecated" }

// GetDisableConfirmation returns the running image's confirmation message and whether it is required.
func (m *Module) GetDisableConfirmation() (string, bool) {
	options := m.definition.DisableOptions
	return options.Messages.En, options.Confirmation
}

// GetExclusiveGroup returns the module's exclusive group, if any.
func (m *Module) GetExclusiveGroup() string {
	return m.definition.ExclusiveGroup
}

// GetHooks returns all hooks for this module in arbitrary order.
func (m *Module) GetHooks() []hooks.Hook {
	return m.hooks.GetHooks()
}

// InitializeHooks initializes hook controllers and bind them to Kubernetes events and schedules
func (m *Module) InitializeHooks() {
	m.hooksMu.Lock()
	defer m.hooksMu.Unlock()

	for _, hook := range m.hooks.GetHooks() {
		hookCtrl := hookcontroller.NewHookController()
		hookCtrl.InitKubernetesBindings(hook.GetHookConfig().OnKubernetesEvents, m.kubeEventsManager, m.logger)
		hookCtrl.InitScheduleBindings(hook.GetHookConfig().Schedules, m.scheduleManager)

		hook.WithHookController(hookCtrl)
		hook.WithTmpDir(os.TempDir())
	}

	m.initialized = true
}

// DisableHooks tears down all active hook bindings and clears the hook registry.
// Called by the hook lanes' stop once every lane exited.
//
// Cleanup order: schedule bindings are disabled first (stops cron triggers),
// then Kubernetes monitors are stopped (stops informer watches), and finally
// the hook registry is cleared so a subsequent InitializeHooks starts fresh.
func (m *Module) DisableHooks() {
	m.hooksMu.Lock()
	defer m.hooksMu.Unlock()

	m.initialized = false
	m.unlocked = nil

	// Disable all schedule-based hooks
	schHooks := m.hooks.GetHooksByBinding(shtypes.Schedule)
	for _, hook := range schHooks {
		if hook.GetHookController() != nil {
			hook.GetHookController().DisableScheduleBindings()
		}
	}

	// Stop all Kubernetes event monitors
	kubeHooks := m.hooks.GetHooksByBinding(shtypes.OnKubernetesEvent)
	for _, hook := range kubeHooks {
		if hook.GetHookController() != nil {
			hook.GetHookController().DisableKubernetesBindings()
		}
	}

	// Detach the controllers: a module's Go hooks are SDK-registry singletons shared by every
	// load, so the next revision must find none.
	for _, hook := range m.hooks.GetHooks() {
		hook.WithHookController(nil)
	}

	m.running.Store(false)
}

// applyBindingActions replaces the hook's monitors under hooksMu, so the snapshots dump never reads
// a monitor half replaced; a recreated monitor is unlocked.
func (m *Module) applyBindingActions(h hooks.Hook, actions []gohook.BindingAction) error {
	m.hooksMu.Lock()
	defer m.hooksMu.Unlock()

	if m.unlocked == nil {
		m.unlocked = make(hooks.Unlocked)
	}

	return hooks.ApplyBindingActions(h.GetHookConfig().OnKubernetesEvents, h.GetHookController(), actions, m.unlocked)
}

// UnlockKubernetesMonitors is called after a binding's synchronization ran, so its events flow.
func (m *Module) UnlockKubernetesMonitors(hook string, monitors ...string) {
	h := m.hooks.GetHookByName(hook)
	if h == nil {
		return
	}

	for _, monitorID := range monitors {
		h.GetHookController().UnlockKubernetesEventsFor(monitorID)
	}

	// Recorded after the unlock: a dump in between skips the monitor rather than read it locked.
	m.hooksMu.Lock()
	defer m.hooksMu.Unlock()

	if m.unlocked == nil {
		m.unlocked = make(hooks.Unlocked, len(monitors))
	}

	for _, monitorID := range monitors {
		m.unlocked[monitorID] = struct{}{}
	}
}

// GetHooksByBinding returns all hooks for the specified binding type, sorted by order.
func (m *Module) GetHooksByBinding(binding shtypes.BindingType) []hooks.ControllableHook {
	return hooks.ToControllable(m.hooks.GetHooksByBinding(binding))
}

// RunHooksByBinding executes all hooks for a specific binding type in order.
// It creates a binding context with snapshots for BeforeHelm/AfterHelm/BeforeDeleteHelm/AfterDeleteHelm hooks.
func (m *Module) RunHooksByBinding(ctx context.Context, binding shtypes.BindingType) error {
	ctx, span := otel.Tracer(m.GetName()).Start(ctx, "RunHooksByBinding")
	defer span.End()

	span.SetAttributes(attribute.String("binding", string(binding)))

	if binding == shtypes.OnStartup && m.running.Load() {
		return nil
	}

	started := time.Now()

	for _, hook := range m.hooks.GetHooksByBinding(binding) {
		bc := bctx.BindingContext{
			Binding: string(binding),
		}
		// Update kubernetes snapshots just before execute m hook
		if binding == addontypes.BeforeHelm || binding == addontypes.AfterHelm ||
			binding == addontypes.BeforeDeleteHelm || binding == addontypes.AfterDeleteHelm {
			bc.Snapshots = hook.GetHookController().KubernetesSnapshots()
			bc.Metadata.IncludeAllSnapshots = true
		}
		bc.Metadata.BindingType = binding

		if err := m.runHook(ctx, hook, []bctx.BindingContext{bc}); err != nil {
			span.SetStatus(codes.Error, err.Error())
			return fmt.Errorf("run hook '%s': %w", hook.GetName(), err)
		}
	}

	if binding == shtypes.OnStartup {
		m.running.Store(true)
	}

	hooks.RecordPhase(m.metricStorage, m.GetName(), binding, time.Since(started))

	return nil
}

// RunHookByName executes a specific hook by name with the provided binding context.
// Returns nil if hook is not found (silent no-op).
func (m *Module) RunHookByName(ctx context.Context, name string, bctx []bctx.BindingContext) error {
	ctx, span := otel.Tracer(m.GetName()).Start(ctx, "RunHookByName")
	defer span.End()

	span.SetAttributes(attribute.String("hook", name))

	hook := m.hooks.GetHookByName(name)
	if hook == nil {
		return nil
	}

	// Update kubernetes snapshots just before execute m hook
	bctx = hook.GetHookController().UpdateSnapshots(bctx)

	return m.runHook(ctx, hook, bctx)
}

// runHook runs the hook (execHook) and records the run: its duration and, for an event run, its
// outcome (hooks.RecordRun).
func (m *Module) runHook(ctx context.Context, h hooks.Hook, bctx []bctx.BindingContext) error {
	queue, allowFailure := hooks.RunBinding(h, bctx)

	usageLabels := map[string]string{
		metrics.LabelPackage: m.GetName(),
		pkg.MetricKeyHook:    h.GetName(),
		pkg.MetricKeyBinding: hooks.BindingType(bctx),
		pkg.MetricKeyQueue:   queue,
	}

	started := time.Now()
	err := m.execHook(ctx, h, bctx, usageLabels)
	hooks.RecordRun(ctx, m.metricStorage, hooks.ModuleRunMetrics, usageLabels, bctx, allowFailure, time.Since(started), err)

	return err
}

// execHook executes a single hook with the specified binding context.
// It prepares hook values, executes the hook, applies patches, and handles errors.
//
// Process:
//  1. Prepare config values and full values for the hook
//  2. Execute the hook script/binary
//  3. Apply Kubernetes object patches (even if hook fails)
//  4. Apply values patches to storage
//
// Returns error if hook execution or patch fails.
func (m *Module) execHook(ctx context.Context, h hooks.Hook, bctx []bctx.BindingContext, usageLabels map[string]string) error {
	ctx, span := otel.Tracer(m.GetName()).Start(ctx, "runHook")
	defer span.End()

	span.SetAttributes(attribute.String("hook", h.GetName()))
	span.SetAttributes(attribute.String("package", m.GetName()))

	hookConfigValues := m.getHookConfigValues()
	hookValues := m.GetValues()
	hookVersion := h.GetConfigVersion()

	// The metrics the hook emits carry only hook and module, as under addon-operator, apart from
	// usageLabels so that a run label never changes their series.
	hookMetricLabels := map[string]string{
		pkg.MetricKeyHook:   h.GetName(),
		pkg.MetricKeyModule: m.GetName(),
	}

	hookResult, err := h.Execute(ctx, hookVersion, bctx, m.GetName(), hookConfigValues, hookValues, make(map[string]string))

	if hookResult != nil && hookResult.Usage != nil {
		m.metricStorage.HistogramObserve(metrics.ModuleHookRunSysCPUSeconds, hookResult.Usage.Sys.Seconds(), usageLabels, nil)
		m.metricStorage.HistogramObserve(metrics.ModuleHookRunUserCPUSeconds, hookResult.Usage.User.Seconds(), usageLabels, nil)
		m.metricStorage.GaugeSet(metrics.ModuleHookRunMaxRSSBytes, float64(hookResult.Usage.MaxRss)*1024, usageLabels)
	}

	if hookResult != nil && len(hookResult.Metrics) > 0 {
		metricsErr := m.metricStorage.ApplyBatchOperations(hookResult.Metrics, hookMetricLabels)
		if metricsErr != nil {
			return metricsErr
		}
	}

	if err != nil {
		// we have to check if there are some status patches to apply
		if hookResult != nil && len(hookResult.ObjectPatcherOperations) > 0 {
			patchErr := m.patcher.ExecuteOperations(hookResult.ObjectPatcherOperations)
			if patchErr != nil {
				return fmt.Errorf("exec hook: %w, and exec operations: %w", err, patchErr)
			}
		}

		return fmt.Errorf("exec hook '%s': %w", h.GetName(), err)
	}

	if len(hookResult.ObjectPatcherOperations) > 0 {
		if err = m.patcher.ExecuteOperations(hookResult.ObjectPatcherOperations); err != nil {
			return fmt.Errorf("exec operations: %w", err)
		}
	}

	if valuesPatch, has := hookResult.Patches[addonutils.MemoryValuesPatch]; has && valuesPatch != nil {
		if err = m.values.ApplyValuesPatchWithLegacyRoot(*valuesPatch); err != nil {
			return fmt.Errorf("apply hook values patch: %w", err)
		}
	}

	if len(hookResult.BindingActions) > 0 {
		if err = m.applyBindingActions(h, hookResult.BindingActions); err != nil {
			return fmt.Errorf("apply binding actions: %w", err)
		}
	}

	return nil
}
