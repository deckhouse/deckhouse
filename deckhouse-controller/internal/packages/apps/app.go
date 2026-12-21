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

// Package apps provides the Application type representing a running package instance.
// It manages hooks, values, and execution lifecycle for a single application.
package apps

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/flant/addon-operator/pkg"
	"github.com/flant/addon-operator/pkg/hook/types"
	"github.com/flant/addon-operator/pkg/module_manager/models/hooks/kind"
	bctx "github.com/flant/shell-operator/pkg/hook/binding_context"
	hookcontroller "github.com/flant/shell-operator/pkg/hook/controller"
	shtypes "github.com/flant/shell-operator/pkg/hook/types"
	objectpatch "github.com/flant/shell-operator/pkg/kube/object_patch"
	kubeeventsmanager "github.com/flant/shell-operator/pkg/kube_events_manager"
	shkubetypes "github.com/flant/shell-operator/pkg/kube_events_manager/types"
	schedulemanager "github.com/flant/shell-operator/pkg/schedule_manager"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"github.com/deckhouse/module-sdk/pkg/settingscheck"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/metrics"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/schedule"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/grants"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/hooks"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/nelm"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/orphans"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/resourcesize"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/values"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/values/schema"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/registry"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/addonutils"
	"github.com/deckhouse/deckhouse/go_lib/configtools/conversion"
	"github.com/deckhouse/deckhouse/pkg/log"
	metricsstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
)

// d8aPrefix is reserved for application objects by the d8a-prefix.deckhouse.io
// admission policy.
const d8aPrefix = "d8a-"

// orphanResourcesValue is the values key under which a package declares the kinds of
// objects it leaves beside its release; see GetOrphanResources.
const orphanResourcesValue = "orphanResources"

// Application represents a running instance of a package.
// It contains hooks, values storage, and configuration for execution.
//
// Thread Safety: The Application itself is not thread-safe, but its hooks and values
// storage components use internal synchronization.
type Application struct {
	name      string // Package name(namespace.name)
	instance  string // Application instance name
	namespace string // Application instance namespace
	path      string // path to the package dir on fs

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

	definition Definition        // Application definition
	digests    map[string]string // Package digests
	repository registry.Remote   // Application repository

	hooks         *hooks.Storage        // Hook storage with indices
	values        *values.Storage       // Values storage with layering
	settingsCheck *kind.SettingsCheck   // Hook to validate settings
	converter     *conversion.Converter // Schema version converter for settings

	// maintenance is the package maintenance mode, set by Current on accept and read
	// by the nelm layer. Empty (Managed) means reconcile normally. Guarded by mu, as
	// for modules: a render outside Current's worker may read it while Current writes.
	mu          sync.Mutex
	maintenance nelm.MaintenanceState

	// resourceRequests are the per-workload replicas and container resources from
	// Application.spec.resourceRequests, set by Current on accept (SetResourceRequests) and read
	// by the nelm layer under mu.
	resourceRequests []resourcesize.Request

	// grantResolver resolves per-project cluster resource grants for settings
	// fields tagged with x-deckhouse-grantable-resource. Never nil (defaults to NoopResolver).
	grantResolver grants.Resolver

	patcher           *objectpatch.ObjectPatcher
	scheduleManager   schedulemanager.ScheduleManager
	kubeEventsManager kubeeventsmanager.KubeEventsManager

	metricStorage metricsstorage.Storage

	// globalValuesGetter returns the platform global values exposed to helm
	// templates under .Platform.
	globalValuesGetter GlobalValuesGetter

	logger *log.Logger
}

// Config holds configuration for creating a new Application instance.
type Config struct {
	Path         string            // Path to package dir
	StaticValues addonutils.Values // Static values from values.yaml files

	Definition Definition // Application definition

	Digests    map[string]string // Package images digests(images_digests.json)
	Repository registry.Remote   // Package repository options

	ConfigSchema []byte // OpenAPI config schema (YAML)
	ValuesSchema []byte // OpenAPI values schema (YAML)

	Conversions *conversion.Converter // Schema version converter

	Hooks []hooks.Hook // Discovered hooks

	SettingsCheck *kind.SettingsCheck

	Patcher           *objectpatch.ObjectPatcher
	ScheduleManager   schedulemanager.ScheduleManager
	KubeEventsManager kubeeventsmanager.KubeEventsManager

	MetricStorage metricsstorage.Storage

	// GrantResolver resolves cluster resource grants for x-deckhouse-grantable-resource
	// settings fields. When nil, grant defaulting/validation is disabled.
	GrantResolver grants.Resolver

	// GlobalValuesGetter returns the platform global values exposed under
	// .Platform. When nil, .Platform is empty.
	GlobalValuesGetter GlobalValuesGetter
}

// GlobalValuesGetter returns the platform global values. With withPrefix=false the
// bare global tree is returned; withPrefix=true wraps it under a "global" key.
type GlobalValuesGetter func(withPrefix bool) addonutils.Values

// NewAppByConfig creates a new Application instance with the specified configuration.
// It initializes hook storage, adds all discovered hooks, and creates values storage.
//
// Returns error if hook initialization or values storage creation fails.
func NewAppByConfig(name string, cfg *Config, logger *log.Logger) (*Application, error) {
	a := new(Application)

	splits := strings.Split(name, ".")
	if len(splits) != 2 {
		return nil, fmt.Errorf("invalid application name: %s", name)
	}

	a.namespace = splits[0]
	a.instance = splits[1]

	a.name = name
	a.running = atomic.Bool{}

	a.path = cfg.Path
	a.definition = cfg.Definition
	a.digests = cfg.Digests
	a.repository = cfg.Repository
	a.settingsCheck = cfg.SettingsCheck
	a.converter = cfg.Conversions
	a.patcher = cfg.Patcher
	a.scheduleManager = cfg.ScheduleManager
	a.kubeEventsManager = cfg.KubeEventsManager
	a.metricStorage = cfg.MetricStorage
	a.grantResolver = cfg.GrantResolver
	if a.grantResolver == nil {
		a.grantResolver = grants.NoopResolver{}
	}
	a.globalValuesGetter = cfg.GlobalValuesGetter
	a.logger = logger

	parsed, err := semver.NewVersion(a.definition.Version)
	if err != nil {
		parsed = semver.MustParse("0.0.0")
	}

	a.version = parsed

	a.hooks = hooks.NewStorage()
	if err = a.addHooks(cfg.Hooks...); err != nil {
		return nil, fmt.Errorf("add hooks: %v", err)
	}

	a.values, err = values.NewStorage(a.definition.Name, cfg.StaticValues, cfg.ConfigSchema, cfg.ValuesSchema)
	if err != nil {
		return nil, fmt.Errorf("build values storage: %v", err)
	}

	return a, nil
}

// addHooks initializes and adds hooks to the application's hook storage.
// For each hook, it initializes the configuration and sets up logging/metrics labels.
func (a *Application) addHooks(found ...hooks.Hook) error {
	for _, hook := range found {
		if err := hook.InitializeHookConfig(); err != nil {
			return fmt.Errorf("initialize hook configuration: %w", err)
		}

		// Configure logging and metrics labels for Kubernetes event hooks
		for _, kubeCfg := range hook.GetHookConfig().OnKubernetesEvents {
			kubeCfg.Monitor.Metadata.LogLabels[pkg.LogKeyHook] = hook.GetName()
			kubeCfg.Monitor.Metadata.LogLabels["hook.type"] = "package"

			// module and namespace tell apart the series of same-named hooks of different
			// applications, and of one application installed in several namespaces.
			kubeCfg.Monitor.Metadata.MetricLabels = map[string]string{
				pkg.MetricKeyHook:      hook.GetName(),
				pkg.MetricKeyBinding:   kubeCfg.BindingName,
				metrics.LabelPackage:   a.GetName(),
				metrics.LabelNamespace: a.GetNamespace(),
				pkg.MetricKeyQueue:     kubeCfg.Queue,
				pkg.MetricKeyKind:      kubeCfg.Monitor.Kind,
			}
		}

		a.hooks.Add(hook)
	}

	return nil
}

// RuntimeValues holds runtime values that are not part of schema.
// These values are passed to helm templates under .Application prefix.
type RuntimeValues struct {
	Instance addonutils.Values `json:"Instance"`
	Package  addonutils.Values `json:"Package"`
	Settings addonutils.Values `json:"Settings"`
}

// getRuntimeValues returns values that are not part of schema.
// Instance contains name and namespace of the running instance.
// Package contains package metadata (name, version, digests, registry).
func (a *Application) getRuntimeValues() RuntimeValues {
	images := make(map[string]string, len(a.digests))
	for name, tag := range a.digests {
		image := fmt.Sprintf("%s/%s@%s", a.repository.Repository, a.definition.Name, tag)
		images[name] = image
	}

	return RuntimeValues{
		Instance: addonutils.Values{
			"Name":      a.instance,
			"Namespace": a.namespace,
		},
		Package: addonutils.Values{
			"Name":     a.definition.Name,
			"Images":   images,
			"Registry": a.repository,
			"Version":  a.definition.Version,
		},
		Settings: a.values.GetSettings(),
	}
}

// GetRuntimeValues returns runtime values in string format
func (a *Application) GetRuntimeValues() string {
	runtimeValues := a.getRuntimeValues()
	marshalled, _ := json.Marshal(runtimeValues)

	// .Platform exposes the platform global values as-is, so a chart can read
	// global.<path> as .Platform.<path>.
	var global addonutils.Values
	if a.globalValuesGetter != nil {
		global = a.globalValuesGetter(false)
	}
	marshalledPlatform, _ := json.Marshal(global)

	return fmt.Sprintf("Application=%s,Platform=%s", marshalled, marshalledPlatform)
}

// GetName returns the full application identifier in format "namespace.name".
func (a *Application) GetName() string {
	return a.name
}

// BuildName returns the full application identifier in format "namespace.name".
func BuildName(namespace, name string) string {
	return fmt.Sprintf("%s.%s", namespace, name)
}

// GetInstance returns the application instance name.
func (a *Application) GetInstance() string {
	return a.instance
}

// GetPackage returns the application package name.
func (a *Application) GetPackage() string {
	return a.definition.Name
}

// GetNamespace returns the application namespace.
func (a *Application) GetNamespace() string {
	return a.namespace
}

// objectPrefix is forced onto the name of every object an application hook
// creates or patches; package templates spell the same prefix by hand.
func (a *Application) objectPrefix() string {
	return d8aPrefix + a.instance
}

// GetVersion return the package version
func (a *Application) GetVersion() *semver.Version {
	return a.version
}

// GetPath returns path to the package dir
func (a *Application) GetPath() string {
	return a.path
}

// GetHooksQueues returns package queues from all hooks
func (a *Application) GetHooksQueues() []string {
	var res []string //nolint:prealloc
	scheduleHooks := a.hooks.GetHooksByBinding(shtypes.Schedule)
	for _, hook := range scheduleHooks {
		for _, hookBinding := range hook.GetHookConfig().Schedules {
			res = append(res, hookBinding.Queue)
		}
	}

	kubeEventsHooks := a.hooks.GetHooksByBinding(shtypes.OnKubernetesEvent)
	for _, hook := range kubeEventsHooks {
		for _, hookBinding := range hook.GetHookConfig().OnKubernetesEvents {
			res = append(res, hookBinding.Queue)
		}
	}

	slices.Sort(res)
	return slices.Compact(res)
}

// GetHookSnapshotsDump returns the snapshots of the hooks' unlocked monitors (hooks.SnapshotsDump).
func (a *Application) GetHookSnapshotsDump() map[string]any {
	a.hooksMu.RLock()
	defer a.hooksMu.RUnlock()

	snapshots := make(map[string]any)
	if !a.initialized {
		return snapshots
	}

	for _, hook := range a.hooks.GetHooks() {
		snapshots[hook.GetName()] = hooks.SnapshotsDump(hook.GetHookConfig().OnKubernetesEvents, a.kubeEventsManager, a.unlocked)
	}

	return snapshots
}

// GetValuesChecksum returns a checksum of the current values.
// Used to detect if values changed after hook execution.
func (a *Application) GetValuesChecksum() string {
	return a.values.GetValuesChecksum()
}

// ValidateSettings converts settings to the latest schema version (if a converter
// is available), validates them against openAPI and calls the settings check if exists.
func (a *Application) ValidateSettings(ctx context.Context, settingsVersion int, settings addonutils.Values) (settingscheck.Result, error) {
	settings, err := a.convertSettings(settingsVersion, settings)
	if err != nil {
		return settingscheck.Result{Message: err.Error()}, nil
	}

	if err := a.values.ValidateSettings(settings); err != nil {
		return settingscheck.Result{Message: err.Error()}, nil
	}

	// Validate x-deckhouse-grantable-resource fields against what the project may use.
	// This is read-only: it must not mutate the running app's values. An unavailable value is
	// an error, not a verdict: it depends on the grants, which may be given later.
	if err := a.validateGrants(ctx, settings); err != nil {
		return settingscheck.Result{}, err
	}

	// apply defaults from config values spec
	settings = a.values.ApplySettingsDefaults(settings)

	// no need to call the settings check if nothing changed
	if a.values.GetSettingsChecksum() == settings.Checksum() {
		return settingscheck.Result{Valid: true}, nil
	}

	if a.settingsCheck != nil {
		return a.settingsCheck.Check(ctx, settings)
	}

	return settingscheck.Result{
		Valid: true,
	}, nil
}

// GetValues returns values for hook rendering
func (a *Application) GetValues() addonutils.Values {
	return a.values.GetValues()
}

// ApplySettings converts settings to the latest schema version (if a converter
// is available) and applies them to application. Before persisting the user config
// it resolves per-project grant defaults from AvailableClusterResource and stores
// them for the grantDefaultsTransformer.
func (a *Application) ApplySettings(ctx context.Context, settingsVersion int, settings addonutils.Values) error {
	settings, err := a.convertSettings(settingsVersion, settings)
	if err != nil {
		return err
	}

	if err = a.resolveGrantDefaults(ctx); err != nil {
		return err
	}

	return a.values.ApplySettings(settings)
}

// convertSettings converts settings to the latest schema version.
// A zero settingsVersion (Application without spec.settingsVersion) is read as version 1:
// the chain is what materializes fields the latest schema requires, so skipping it
// leaves an unversioned config permanently invalid.
func (a *Application) convertSettings(settingsVersion int, settings addonutils.Values) (addonutils.Values, error) {
	if a.converter == nil {
		return settings, nil
	}

	if settingsVersion == 0 {
		settingsVersion = 1
	}

	// nothing converts back, and settings of a later version left as written would be read in this one
	if latest := a.converter.LatestVersion(); settingsVersion > latest {
		return nil, fmt.Errorf("settings version %d is newer than the latest %d", settingsVersion, latest)
	}

	// the converter skips a nil document, and an absent spec.settings is exactly
	// the case the chain has to fill in
	if settings == nil {
		settings = addonutils.Values{}
	}

	_, converted, err := a.converter.ConvertToLatest(settingsVersion, settings)
	if err != nil {
		return nil, fmt.Errorf("convert settings: %w", err)
	}

	return converted, nil
}

// LatestSettingsVersion returns the latest settings-schema version, the one effective settings
// are in; 0 without a converter.
func (a *Application) LatestSettingsVersion() int {
	if a.converter == nil {
		return 0
	}

	return a.converter.LatestVersion()
}

// resolveGrantDefaults resolves the per-project default for every
// x-deckhouse-grantable-resource settings field and stores the results on the
// values storage. Resources without an available default (multitenancy disabled,
// no catalog, or an empty default) are skipped.
func (a *Application) resolveGrantDefaults(ctx context.Context) error {
	refs, err := a.values.GrantRefs()
	if err != nil {
		return fmt.Errorf("collect grant refs: %w", err)
	}
	if len(refs) == 0 {
		return nil
	}

	catalogs, err := a.resolveCatalogs(ctx, refs)
	if err != nil {
		return err
	}

	defaults := make([]values.GrantDefault, 0, len(refs))
	for _, ref := range refs {
		catalog := catalogs[ref.Resource]
		if !catalog.Found || catalog.Default == "" {
			continue
		}
		defaults = append(defaults, values.GrantDefault{Path: ref.Path, Value: catalog.Default})
	}

	a.values.SetGrantDefaults(defaults)
	return nil
}

// validateGrants rejects settings whose x-deckhouse-grantable-resource field
// carries a value that is not available to the project. Resources without a
// resolved catalog are skipped (the feature is inactive for them).
func (a *Application) validateGrants(ctx context.Context, settings addonutils.Values) error {
	refs, err := a.values.GrantRefs()
	if err != nil {
		return fmt.Errorf("collect grant refs: %w", err)
	}
	if len(refs) == 0 {
		return nil
	}

	catalogs, err := a.resolveCatalogs(ctx, refs)
	if err != nil {
		return err
	}

	for _, ref := range refs {
		catalog := catalogs[ref.Resource]
		if !catalog.Found {
			continue
		}

		value, ok := stringAtPath(settings, ref.Path)
		if !ok || value == "" {
			continue
		}

		if !catalog.IsAvailable(value) {
			return fmt.Errorf("field %q: %q is not available to this project for resource %q (available: %v)",
				strings.Join(ref.Path, "."), value, ref.Resource, catalog.Available)
		}
	}

	return nil
}

// resolveCatalogs resolves the catalog for every distinct resource referenced by
// refs, deduplicating resolver calls.
func (a *Application) resolveCatalogs(ctx context.Context, refs []schema.GrantRef) (map[string]grants.Catalog, error) {
	catalogs := make(map[string]grants.Catalog)
	for _, ref := range refs {
		if _, done := catalogs[ref.Resource]; done {
			continue
		}

		catalog, err := a.grantResolver.Resolve(ctx, a.namespace, ref.Resource)
		if err != nil {
			return nil, fmt.Errorf("resolve grant %q: %w", ref.Resource, err)
		}

		catalogs[ref.Resource] = catalog
	}

	return catalogs, nil
}

// stringAtPath returns the string value at path in values, or ok=false if the
// path is missing or the leaf is not a string.
func stringAtPath(values addonutils.Values, path []string) (string, bool) {
	var cur map[string]interface{} = values
	for i, key := range path {
		v, ok := cur[key]
		if !ok {
			return "", false
		}
		if i == len(path)-1 {
			str, isStr := v.(string)
			return str, isStr
		}
		next, isMap := v.(map[string]interface{})
		if !isMap {
			return "", false
		}
		cur = next
	}

	return "", false
}

// GetSettings returns the effective settings: user config merged with
// config-schema defaults. Same payload exposed to templates as .Application.Settings.
func (a *Application) GetSettings() addonutils.Values {
	return a.values.GetSettings()
}

// SetMaintenance records the application maintenance mode. Called by Current on accept.
func (a *Application) SetMaintenance(state nelm.MaintenanceState) {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.maintenance = state
}

// SetResourceRequests records the per-workload resource overrides so the nelm
// layer can overlay them on the rendered manifests.
func (a *Application) SetResourceRequests(requests []resourcesize.Request) {
	a.resourceRequests = requests
}

// GetResourceRequests returns the per-workload resource overrides. Nil means the
// chart's own sizing stands.
func (a *Application) GetResourceRequests() []resourcesize.Request {
	return a.resourceRequests
}

// GetOrphanResources returns the kinds of objects the application leaves beside its
// release — created at runtime by its workloads or hooks, or rendered objects the uninstall
// does not delete, such as release hooks and objects owned by anyone — which a removal
// deletes once the release is uninstalled. The package declares them under orphanResources
// in its values, typically as the default of that field in openapi/values.yaml:
//
//	orphanResources:
//	  - kind: Job
//	    version: v1
func (a *Application) GetOrphanResources() ([]orphans.Resource, error) {
	declared, ok := a.values.GetValues()[orphanResourcesValue]
	if !ok || declared == nil {
		return nil, nil
	}

	// values hold plain JSON types, so a round trip is what decodes them
	raw, err := json.Marshal(declared)
	if err != nil {
		return nil, fmt.Errorf("marshal %s: %w", orphanResourcesValue, err)
	}

	var resources []orphans.Resource
	if err = json.Unmarshal(raw, &resources); err != nil {
		return nil, fmt.Errorf("unmarshal %s: %w", orphanResourcesValue, err)
	}

	return resources, nil
}

// GetMaintenance returns the application maintenance mode. Empty (Managed) means
// the application reconciles normally.
func (a *Application) GetMaintenance() nelm.MaintenanceState {
	a.mu.Lock()
	defer a.mu.Unlock()

	return a.maintenance
}

// GetConstraints returns scheduler checks, their determine if an app should be enabled/disabled
func (a *Application) GetConstraints() schedule.Constraints {
	return a.definition.Constraints()
}

// GetDisableConfirmation returns the running image's confirmation message and whether it is required.
func (a *Application) GetDisableConfirmation() (string, bool) {
	options := a.definition.DisableOptions
	return options.Messages.En, options.Confirmation
}

// InitializeHooks initializes hook controllers and bind them to Kubernetes events and schedules
func (a *Application) InitializeHooks() {
	a.hooksMu.Lock()
	defer a.hooksMu.Unlock()

	namespace := a.GetNamespace()
	for _, hook := range a.hooks.GetHooks() {
		kubeSubs := make([]shtypes.OnKubernetesEventConfig, 0, len(hook.GetHookConfig().OnKubernetesEvents))
		for _, sub := range hook.GetHookConfig().OnKubernetesEvents {
			sub.Monitor.NamespaceSelector = &shkubetypes.NamespaceSelector{
				NameSelector: &shkubetypes.NameSelector{MatchNames: []string{namespace}},
			}

			kubeSubs = append(kubeSubs, sub)
		}
		hookCtrl := hookcontroller.NewHookController()
		hookCtrl.InitKubernetesBindings(kubeSubs, a.kubeEventsManager, a.logger)
		hookCtrl.InitScheduleBindings(hook.GetHookConfig().Schedules, a.scheduleManager)

		hook.WithHookController(hookCtrl)
		hook.WithTmpDir(os.TempDir())
	}

	a.initialized = true
}

// DisableHooks tears down all active hook bindings and clears the hook registry.
// Called by the hook lanes' stop once every lane exited.
//
// Cleanup order: schedule bindings are disabled first (stops cron triggers),
// then Kubernetes monitors are stopped (stops informer watches), and finally
// the hook registry is cleared so a subsequent InitializeHooks starts fresh.
func (a *Application) DisableHooks() {
	a.hooksMu.Lock()
	defer a.hooksMu.Unlock()

	a.initialized = false
	a.unlocked = nil

	// Disable all schedule-based hooks
	schHooks := a.hooks.GetHooksByBinding(shtypes.Schedule)
	for _, hook := range schHooks {
		if hook.GetHookController() != nil {
			hook.GetHookController().DisableScheduleBindings()
		}
	}

	// Stop all Kubernetes event monitors
	kubeHooks := a.hooks.GetHooksByBinding(shtypes.OnKubernetesEvent)
	for _, hook := range kubeHooks {
		if hook.GetHookController() != nil {
			hook.GetHookController().DisableKubernetesBindings()
		}
	}

	// Detach the controllers, so the next InitializeHooks starts fresh.
	for _, hook := range a.hooks.GetHooks() {
		hook.WithHookController(nil)
	}

	a.running.Store(false)
}

// UnlockKubernetesMonitors is called after a binding's synchronization ran, so its events flow.
func (a *Application) UnlockKubernetesMonitors(hook string, monitors ...string) {
	h := a.hooks.GetHookByName(hook)
	if h == nil {
		return
	}

	for _, monitorID := range monitors {
		h.GetHookController().UnlockKubernetesEventsFor(monitorID)
	}

	// Recorded after the unlock: a dump in between skips the monitor rather than read it locked.
	a.hooksMu.Lock()
	defer a.hooksMu.Unlock()

	if a.unlocked == nil {
		a.unlocked = make(hooks.Unlocked, len(monitors))
	}

	for _, monitorID := range monitors {
		a.unlocked[monitorID] = struct{}{}
	}
}

// GetHooksByBinding returns all hooks for the specified binding type, sorted by order.
func (a *Application) GetHooksByBinding(binding shtypes.BindingType) []hooks.ControllableHook {
	return hooks.ToControllable(a.hooks.GetHooksByBinding(binding))
}

// RunHooksByBinding executes all hooks for a specific binding type in order.
// It creates a binding context with snapshots for BeforeHelm/AfterHelm/BeforeDeleteHelm/AfterDeleteHelm hooks.
func (a *Application) RunHooksByBinding(ctx context.Context, binding shtypes.BindingType) error {
	ctx, span := otel.Tracer(a.GetName()).Start(ctx, "RunHooksByBinding")
	defer span.End()

	span.SetAttributes(attribute.String("binding", string(binding)))

	if binding == shtypes.OnStartup && a.running.Load() {
		return nil
	}

	started := time.Now()

	for _, hook := range a.hooks.GetHooksByBinding(binding) {
		bc := bctx.BindingContext{
			Binding: string(binding),
		}
		// Update kubernetes snapshots just before execute a hook
		if binding == types.BeforeHelm || binding == types.AfterHelm ||
			binding == types.BeforeDeleteHelm || binding == types.AfterDeleteHelm {
			bc.Snapshots = hook.GetHookController().KubernetesSnapshots()
			bc.Metadata.IncludeAllSnapshots = true
		}
		bc.Metadata.BindingType = binding

		if err := a.runHook(ctx, hook, []bctx.BindingContext{bc}); err != nil {
			span.SetStatus(codes.Error, err.Error())
			return fmt.Errorf("run hook '%s': %w", hook.GetName(), err)
		}
	}

	if binding == shtypes.OnStartup {
		a.running.Store(true)
	}

	hooks.RecordPhase(a.metricStorage, a.GetName(), binding, time.Since(started))

	return nil
}

// RunHookByName executes a specific hook by name with the provided binding context.
// Returns nil if hook is not found (silent no-op).
func (a *Application) RunHookByName(ctx context.Context, name string, bctx []bctx.BindingContext) error {
	ctx, span := otel.Tracer(a.GetName()).Start(ctx, "RunHookByName")
	defer span.End()

	span.SetAttributes(attribute.String("hook", name))

	hook := a.hooks.GetHookByName(name)
	if hook == nil {
		return nil
	}

	// Update kubernetes snapshots just before execute a hook
	bctx = hook.GetHookController().UpdateSnapshots(bctx)

	return a.runHook(ctx, hook, bctx)
}

// runHook runs the hook (execHook) and records the run: its duration and, for an event run, its
// outcome (hooks.RecordRun).
func (a *Application) runHook(ctx context.Context, h hooks.Hook, bctx []bctx.BindingContext) error {
	queue, allowFailure := hooks.RunBinding(h, bctx)

	// namespace tells apart one application installed in several namespaces.
	usageLabels := map[string]string{
		metrics.LabelPackage:   a.GetName(),
		metrics.LabelNamespace: a.GetNamespace(),
		pkg.MetricKeyHook:      h.GetName(),
		pkg.MetricKeyBinding:   hooks.BindingType(bctx),
		pkg.MetricKeyQueue:     queue,
	}

	started := time.Now()
	err := a.execHook(ctx, h, bctx, usageLabels)
	hooks.RecordRun(ctx, a.metricStorage, hooks.ModuleRunMetrics, usageLabels, bctx, allowFailure, time.Since(started), err)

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
// Returns error if hook execution or patch application fails.
func (a *Application) execHook(ctx context.Context, h hooks.Hook, bctx []bctx.BindingContext, usageLabels map[string]string) error {
	ctx, span := otel.Tracer(a.GetName()).Start(ctx, "runHook")
	defer span.End()

	span.SetAttributes(attribute.String("hook", h.GetName()))
	span.SetAttributes(attribute.String("package", a.GetName()))

	hookConfigValues := a.values.GetSettings()
	hookValues := a.values.GetValues()
	hookVersion := h.GetConfigVersion()

	// The metrics the hook emits carry only what identifies the application, apart from usageLabels
	// so that a run label never changes their series.
	hookMetricLabels := map[string]string{
		pkg.MetricKeyHook:      h.GetName(),
		pkg.MetricKeyModule:    a.GetName(),
		metrics.LabelNamespace: a.GetNamespace(),
	}

	hookResult, err := h.Execute(ctx, hookVersion, bctx, a.GetName(), hookConfigValues, hookValues, make(map[string]string))

	if hookResult != nil && hookResult.Usage != nil {
		a.metricStorage.HistogramObserve(metrics.ModuleHookRunSysCPUSeconds, hookResult.Usage.Sys.Seconds(), usageLabels, nil)
		a.metricStorage.HistogramObserve(metrics.ModuleHookRunUserCPUSeconds, hookResult.Usage.User.Seconds(), usageLabels, nil)
		a.metricStorage.GaugeSet(metrics.ModuleHookRunMaxRSSBytes, float64(hookResult.Usage.MaxRss)*1024, usageLabels)
	}

	if hookResult != nil && len(hookResult.Metrics) > 0 {
		metricsErr := a.metricStorage.ApplyBatchOperations(hookResult.Metrics, hookMetricLabels)
		if metricsErr != nil {
			return metricsErr
		}
	}

	if err != nil {
		// we have to check if there are some status patches to apply
		if hookResult != nil && len(hookResult.ObjectPatcherOperations) > 0 {
			for _, op := range hookResult.ObjectPatcherOperations {
				op.SetObjectPrefix(a.objectPrefix())
			}
			patchErr := a.patcher.ExecuteOperations(hookResult.ObjectPatcherOperations)
			if patchErr != nil {
				return fmt.Errorf("exec hook: %w, and exec operations: %w", err, patchErr)
			}
		}

		return fmt.Errorf("exec hook '%s': %w", h.GetName(), err)
	}

	if len(hookResult.ObjectPatcherOperations) > 0 {
		for _, op := range hookResult.ObjectPatcherOperations {
			op.SetObjectPrefix(a.objectPrefix())
		}
		if err = a.patcher.ExecuteOperations(hookResult.ObjectPatcherOperations); err != nil {
			return fmt.Errorf("exec operations: %w", err)
		}
	}

	if valuesPatch, has := hookResult.Patches[addonutils.MemoryValuesPatch]; has && valuesPatch != nil {
		if err = a.values.ApplyValuesPatch(*valuesPatch); err != nil {
			return fmt.Errorf("apply hook values patch: %w", err)
		}
	}

	return nil
}
