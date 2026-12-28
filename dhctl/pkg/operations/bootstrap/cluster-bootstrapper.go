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

package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	libcon "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg"
	sshconfig "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg/ssh/config"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg/ssh/session"
	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/retry"
	"github.com/google/uuid"
	otattribute "go.opentelemetry.io/otel/attribute"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	validatev1 "github.com/deckhouse/deckhouse/go_lib/dhctl-provider-protocol/api/validate/v1"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app/options"
	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
	registry_config "github.com/deckhouse/deckhouse/dhctl/pkg/config/registry"
	"github.com/deckhouse/deckhouse/dhctl/pkg/global"
	"github.com/deckhouse/deckhouse/dhctl/pkg/immutable"
	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructure"
	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructureprovider"
	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructureprovider/cloud"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/actions"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/actions/entity"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/actions/resources"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/client"
	"github.com/deckhouse/deckhouse/dhctl/pkg/operations"
	"github.com/deckhouse/deckhouse/dhctl/pkg/operations/bootstrap/registry"
	"github.com/deckhouse/deckhouse/dhctl/pkg/operations/bootstrap/rpp"
	"github.com/deckhouse/deckhouse/dhctl/pkg/operations/converge/infrastructure/hook/controlplane"
	"github.com/deckhouse/deckhouse/dhctl/pkg/operations/converge/lock"
	"github.com/deckhouse/deckhouse/dhctl/pkg/operations/phases"
	preflight "github.com/deckhouse/deckhouse/dhctl/pkg/preflight"
	"github.com/deckhouse/deckhouse/dhctl/pkg/preflight/checks"
	"github.com/deckhouse/deckhouse/dhctl/pkg/preflight/suites"
	"github.com/deckhouse/deckhouse/dhctl/pkg/state"
	"github.com/deckhouse/deckhouse/dhctl/pkg/state/cache"
	"github.com/deckhouse/deckhouse/dhctl/pkg/system/helper"
	"github.com/deckhouse/deckhouse/dhctl/pkg/system/providerinitializer"
	"github.com/deckhouse/deckhouse/dhctl/pkg/telemetry"
	"github.com/deckhouse/deckhouse/dhctl/pkg/template"
	utilcache "github.com/deckhouse/deckhouse/dhctl/pkg/util/cache"
	"github.com/deckhouse/deckhouse/dhctl/pkg/util/input"
)

const (
	bootstrapAbortInvalidCacheMessage = `Create cache %s:
	Error: %v
	The Kubernetes cluster was probably bootstrapped successfully.
	Use the "dhctl destroy" command to delete the cluster.
`
	bootstrapAbortCheckMessage = `You will be asked for approval multiple times.
If you are confident in your actions, you can use the flag "--yes-i-am-sane-and-i-understand-what-i-am-doing" to skip approvals.
`
	cacheMessage = `Create cache %s:
	Error: %v

	The Kubernetes cluster was probably bootstrapped successfully.
	If you want to continue, please delete the cache folder manually.
`
)

// Params carries everything ClusterBootstrapper needs that is not derived from
// the cluster configuration files themselves. The Options field replaces the
// previous package-level dhctl/pkg/app globals; callers must populate it with a
// fresh *options.Options per operation to avoid sharing state between
// concurrent requests.
type Params struct {
	SSHProviderInitializer     *providerinitializer.SSHProviderInitializer
	KubeProvider               libcon.KubeProvider
	DirectKubeProvider         bool
	InitialState               phases.DhctlState
	ResetInitialState          bool
	DisableBootstrapClearCache bool
	OnPhaseFunc                phases.DefaultOnPhaseFunc
	OnProgressFunc             phases.OnProgressFunc
	CommanderMode              bool
	CommanderUUID              uuid.UUID
	InfrastructureContext      *infrastructure.Context

	TmpDir  string
	IsDebug bool

	// Options is the per-operation parsed configuration. Required.
	Options *options.Options

	*client.KubernetesInitParams
}

type ClusterBootstrapper struct {
	*Params
	PhasedExecutionContext phases.DefaultPhasedExecutionContext
	// TODO(dhctl-for-commander): pass stateCache externally using params as in Destroyer, this variable will be unneeded then
	lastState phases.DhctlState
}

func (b *ClusterBootstrapper) applyCommanderModeConfig(cfg *config.DeckhouseInstaller) {
	if b.CommanderMode {
		// FIXME(dhctl-for-commander): commander uuid currently optional, make it required later
		// if b.CommanderUUID == uuid.Nil {
		//	panic("CommanderUUID required for bootstrap operation in commander mode!")
		// }
		cfg.CommanderMode = b.CommanderMode
		cfg.CommanderUUID = b.CommanderUUID
	}
}

func (b *ClusterBootstrapper) commanderModeAction(action func() error, fallback func() error) error {
	if b.CommanderMode {
		if action != nil {
			return action()
		}
		return nil
	}
	if fallback != nil {
		return fallback()
	}
	return nil
}

func NewClusterBootstrapper(ctx context.Context, params *Params) *ClusterBootstrapper {
	if params.Options != nil && params.Options.Global.ProgressFilePath != "" {
		params.OnProgressFunc = phases.WriteProgress(params.Options.Global.ProgressFilePath)
	}

	return &ClusterBootstrapper{
		Params: params,
		PhasedExecutionContext: phases.NewDefaultPhasedExecutionContext(
			phases.OperationBootstrap, params.OnPhaseFunc, params.OnProgressFunc,
		),
		lastState: params.InitialState,
	}
}

func (b *ClusterBootstrapper) getCleanupFunc(ctx context.Context, metaConfig *config.MetaConfig) (func(), error) {
	if b.InfrastructureContext == nil {
		dhlog.FromContext(ctx).DebugContext(ctx, "InfrastructureContext is nil. Skipping cleanup.")
		return func() {}, nil
	}

	// A cluster whose control plane dhctl did not build never unpacks a cloud provider, so there is
	// nothing here to release. Asking for one anyway fails in GetFullUUID (config/meta.go): such a
	// cluster carries no UUID until InstallDeckhouse reads one out of the cluster itself.
	if !metaConfig.HasClusterConfiguration() {
		return func() {}, nil
	}

	provider, err := b.InfrastructureContext.CloudProviderGetter()(ctx, metaConfig)
	if err != nil {
		return nil, err
	}

	return func() {
		err = provider.Cleanup()
		if err != nil {
			dhlog.FromContext(ctx).ErrorContext(ctx, fmt.Sprintf("Cannot clean up provider: %v", err))
		}
	}, nil
}

type bootstrapContext struct {
	// only is the single node this run is restricted to, wholeTree for a full bootstrap. Set by
	// runPhases before the Preparation node runs, which is where it is read.
	only phases.OperationPhase
	// skipPhases are the --skip-phase targets, resolved and checked against the gates by the
	// Preparation node, and read by the walk that follows it.
	skipPhases                []phases.OperationPhase
	masterAddressesForSSH     map[string]string
	metaConfig                *config.MetaConfig
	stateCache                state.Cache
	configHash                string
	deckhouseInstallConfig    *config.DeckhouseInstaller
	bootstrapState            *State
	nodeIP                    string
	devicePath                string
	resourcesTemplateData     map[string]any
	resourcesToCreateBefore   template.Resources
	resourcesToCreateModules  template.Resources
	resourcesToCreateProvider template.Resources
	resourcesToCreateAfter    template.Resources
	installDeckhouseResult    *InstallDeckhouseResult
	cleanup                   func()
	registryStop              func()
	finishProgress            func()
	preflightRunner           *preflight.Preflight

	// The immutable master path, nil on every other bootstrap. Its fields live
	// with that path, in steps_immutable.go.
	immutable     *immutableBootstrap
	staticMasters *staticMastersBootstrap
}

// cacheOrGlobal is the cache to report phase state against. Until Preparation has run
// cache.InitWithOptions, stateCache is nil and reporting against it panics inside
// ExtractDhctlState; the global cache is a DummyCache at that point, so it reports nothing and
// becomes the very same cache as stateCache once Preparation has installed it.
func (c *bootstrapContext) cacheOrGlobal() state.Cache {
	if c.stateCache != nil {
		return c.stateCache
	}

	return cache.Global()
}

// isInteractive is input.IsInteractive behind a variable so the interactive branch below can be
// exercised. It reads os.Stdin, which under go test is never a terminal, so without the seam the
// one ordering guarantee interactive mode has - the phase context is replaced before the first
// phase is announced - would be untestable and could regress silently.
var isInteractive = input.IsInteractive

func (b *ClusterBootstrapper) Bootstrap(ctx context.Context) error {
	ctx, span := telemetry.StartSpan(ctx, "ClusterBootstrapper.Bootstrap")
	defer span.End()

	if b.Options.Bootstrap.PostBootstrapScriptPath != "" {
		dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Found post-bootstrap script: %s", b.Options.Bootstrap.PostBootstrapScriptPath))
		if err := ValidateScriptFile(ctx, b.Options.Bootstrap.PostBootstrapScriptPath); err != nil {
			return err
		}
	}

	if b.Options.Bootstrap.ResourcesPath != "" {
		dhlog.FromContext(ctx).WarnContext(ctx, "--resources flag is deprecated. Please use the --config flag multiple times for logical resource separation")
		b.Options.Global.ConfigPaths = append(b.Options.Global.ConfigPaths, b.Options.Bootstrap.ResourcesPath)
	}

	bctx := &bootstrapContext{
		masterAddressesForSSH: make(map[string]string),
	}

	// Interactive mode replaces the phase context, so it has to happen before the first phase is
	// announced: a phase announced on the context about to be thrown away is reported as skipped
	// by its replacement, and the sub-phases completed on it are dropped. Nothing here reads the
	// config, so nothing forces it any later than this.
	interactive := isInteractive() && !b.Options.Global.ShowProgress

	printBanner(ctx)

	if interactive {
		progressCh, finishProgress, err := phases.InitProgress(ctx, dhlog.FromContext(ctx), "Bootstrap cluster")
		if err != nil {
			return err
		}
		bctx.finishProgress = finishProgress

		onUpdateFunc := func(progress phases.Progress) error {
			// Non-blocking: the pipeline's deferred Finalize can emit after the consumer has
			// stopped and the channel is no longer drained; never block or panic on it.
			select {
			case progressCh <- progress:
			default:
			}
			return nil
		}

		b.PhasedExecutionContext = phases.NewDefaultPhasedExecutionContext(phases.OperationBootstrap, b.OnPhaseFunc, onUpdateFunc)
	}

	defer func() {
		if err := b.PhasedExecutionContext.Finalize(ctx, bctx.cacheOrGlobal()); err != nil {
			dhlog.FromContext(ctx).WarnContext(ctx, fmt.Sprintf("failed to finalize phased execution context: %v", err))
		}
		if bctx.finishProgress != nil {
			bctx.finishProgress()
		}
		bctx.stopImmutableTunnel()
		if bctx.cleanup != nil {
			bctx.cleanup()
		}
		// The bundle registry outlives the Preparation node that started it: in Local mode the
		// reverse tunnel to it is opened two phases later, from RunBashiblePipeline.
		if bctx.registryStop != nil {
			bctx.registryStop()
		}
	}()

	err := b.runPhases(ctx, bctx, b.bootstrapPhaseFuncs(), wholeTree)
	if err != nil {
		// A failed bootstrap needs the credentials most: the master runs no
		// sshd, and the success-path print at the end is never reached.
		b.printCollectedKubeconfig(ctx, bctx)
		// The other thing a failed bootstrap needs: how to remove what it created.
		b.printHowToCleanUp(ctx, bctx)
	}

	if m := bctx.metaConfig; m != nil {
		// Cloud context on the bootstrap operation span (one span in both CLI and
		// gRPC paths), set once the config is loaded.
		span.SetAttributes(telemetry.CloudSpanAttributes(m.ClusterType, m.OriginalProviderName, m.Layout, m.ClusterPrefix, m.UUID)...)
	}

	return err
}

// bootstrapPhase is a top-level node of the bootstrap tree made runnable. The tree owns the
// order and the gates; this owns the body and whether the node is critical.
type bootstrapPhase struct {
	critical bool
	// validate reports whether the inputs the body dereferences are present, and names the phase
	// that produces every missing one. It belongs next to run rather than on the tree node because
	// what a node consumes is a property of the body: the tree is shared with converge and destroy
	// and knows nothing about bootstrapContext. Nodes that consume nothing leave it nil.
	validate func(ctx context.Context, bctx *bootstrapContext) error
	run      func(ctx context.Context, bctx *bootstrapContext) error
}

// bootstrapPhaseFuncs pairs every top-level node of the bootstrap tree with its function.
//
// The tree (pkg/operations/phases) stays the single source of truth for which nodes exist, in
// what order and under which gates; this map only says what each one does. Keying by name and
// not by position is what keeps the two from drifting apart: a declared node with no function
// here is a bug that runPhases reports, instead of a phase announced to Commander that nothing
// ever executes.
func (b *ClusterBootstrapper) bootstrapPhaseFuncs() map[phases.OperationPhase]bootstrapPhase {
	return map[phases.OperationPhase]bootstrapPhase{
		// Preparation carries no critical flag because nothing reads one: the flag marks an
		// announcement Commander may stop and resume from, and this is the one node announced
		// progress-only, so Commander is never told about it. Stopping before it would be
		// meaningless anyway - it produces the state cache a resume would have to read.
		phases.PreparationPhase:         {run: b.bootstrapPreparation},
		phases.PreInfraPreflightsPhase:  {critical: true, run: b.bootstrapPreflight},
		phases.BaseInfraPhase:           {run: b.bootstrapBaseInfra},
		phases.FirstMasterPhase:         {run: b.bootstrapFirstMaster},
		phases.PostInfraPreflightsPhase: {validate: b.validatePostInfraPreflightsInputs, run: b.bootstrapPostInfraPreflights},
		// Neither is critical: a critical announcement is a stop point Commander may resume from, and
		// both nodes are local, idempotent work that costs nothing to repeat - stopping there buys
		// the operator nothing the node before them does not already offer.
		phases.ParseResourcesPhase:                    {run: b.bootstrapParseResources},
		phases.WaitForSSHOnMasterPhase:                {run: b.bootstrapWaitForSSHOnMaster},
		phases.InstallKubernetesPhase:                 {validate: b.validateKubernetesInputs, run: b.bootstrapKubernetes},
		phases.InstallDeckhousePhase:                  {validate: b.validateDeckhouseInputs, run: b.bootstrapDeckhouse},
		phases.InstallAdditionalMastersAndStaticNodes: {critical: true, validate: b.validateAdditionalNodesInputs, run: b.bootstrapAdditionalNodes},
		// Not critical, unlike the cloud-only node it was split out of: it is announced on every
		// cluster, and a critical announcement is a stop point for Commander, so marking it would
		// hand static bootstrap a stop point it never had.
		phases.WaitForControlPlaneManagerReadinessPhase: {validate: b.validateKubeProviderInput, run: b.bootstrapWaitControlPlaneManager},
		phases.CreateResourcesPhase:                     {validate: b.validateCreateResourcesInputs, run: b.bootstrapCreateResources},
		phases.ExecPostBootstrapPhase:                   {run: b.bootstrapPostBootstrap},
		phases.FinalizationPhase:                        {validate: b.validateFinalizeInputs, run: b.bootstrapFinalize},
	}
}

// wholeTree is the only value of runPhases' last parameter that runs a full bootstrap; any phase
// name restricts the walk to that single node, which is what the standalone phase commands are.
const wholeTree phases.OperationPhase = ""

// runsAlongside reports whether a phase runs even though the walk was restricted to another one.
//
// Only the preflights do. `bootstrap-phase base-infra` creates the cloud infrastructure of the
// cluster, and it used to create it with nothing checked at all: the configuration checks are a
// node of the tree, and restricting the walk to BaseInfra skipped them along with everything else.
// A mistyped image name or a registry that cannot be reached then surfaced as a failed apply with
// infrastructure already half created and its state in the cache — which is exactly what the
// checks exist to come before.
func runsAlongside(declared, only phases.OperationPhase) bool {
	return declared == phases.PreInfraPreflightsPhase && only == phases.BaseInfraPhase
}

// refuseIfExcluded refuses a phase a standalone phase command asked to run by name, but that the
// gates keep out of this particular run. Silence is the alternative worth avoiding: a command
// that announces nothing, does nothing and exits zero reports success for work it never did.
//
// Called from Preparation the moment the cluster type is known, and not only from the walk that
// follows it: everything the rest of Preparation does - the confirmation a static bootstrap asks
// for, the state cache, the cluster UUID - would otherwise happen on a run already destined to be
// refused, and would answer with the wrong message on top of that.
func refuseIfExcluded(only phases.OperationPhase, cfg phases.ClusterConfig) error {
	if only == wholeTree || !excludedFromBootstrap(only, cfg) {
		return nil
	}

	return fmt.Errorf("phase %q was requested explicitly, but it is excluded from the bootstrap of %s", only, clusterKind(cfg))
}

// clusterKind names the cluster the two refusals above and below were resolved against. A cluster
// dhctl did not create carries no ClusterConfiguration and therefore no type at all, and printing
// the empty string as one asks the user which "" cluster they meant.
func clusterKind(cfg phases.ClusterConfig) string {
	if cfg.ClusterType == "" {
		return "this cluster"
	}

	return fmt.Sprintf("a %q cluster", cfg.ClusterType)
}

// refuseIfSkipExcluded refuses a --skip-phase name the gates already keep out of this run. It
// says the opposite of the refusal above and has to: the user asked for the phase not to run, so
// telling them they requested it explicitly points them at the standalone phase commands they
// never invoked, and naming the flag is what makes the message actionable.
//
// Called from Preparation as well as from the walk, for the reason given above.
func refuseIfSkipExcluded(skip []phases.OperationPhase, cfg phases.ClusterConfig) error {
	for _, phase := range skip {
		if excludedFromBootstrap(phase, cfg) {
			return fmt.Errorf("--skip-phase %q names a phase that is not part of the bootstrap of %s", phase, clusterKind(cfg))
		}
	}

	return nil
}

// refuseSkippingImmutableMasters refuses the --skip-phase that would leave the machines past the
// first one of an immutable static cluster unconfigured. Nothing downstream notices: they answer
// no SSH and register no node, so the bootstrap ends with a single-member control plane and exit
// code 0. Refused before anything is announced, like the other two contradictions above.
func refuseSkippingImmutableMasters(cfg phases.ClusterConfig, masterHosts []string, skip []phases.OperationPhase) error {
	if !cfg.ImmutableMaster || cfg.ClusterType == config.CloudClusterType {
		return nil
	}

	if len(masterHosts) < 2 || !slices.Contains(skip, phases.InstallAdditionalMastersAndStaticNodes) {
		return nil
	}

	return fmt.Errorf(
		"--skip-phase %q would leave %d of the %d machines named by --master-host without a configuration: it is the only phase that hands them one, and nothing later reports them missing",
		phases.InstallAdditionalMastersAndStaticNodes, len(masterHosts)-1, len(masterHosts),
	)
}

func refuseSkippingStaticAdditionalMasters(cfg phases.ClusterConfig, totalMasterHosts int, skip []phases.OperationPhase) error {
	if !cfg.AdditionalStaticMasters || totalMasterHosts < 2 {
		return nil
	}

	if !slices.Contains(skip, phases.InstallAdditionalMastersAndStaticNodes) {
		return nil
	}

	return fmt.Errorf(
		"--skip-phase %q would leave %d of the %d static master machines named by --ssh-host (or SSHHost) unbootstrapped: it is the only phase that joins them, and nothing later reports them missing",
		phases.InstallAdditionalMastersAndStaticNodes, totalMasterHosts-1, totalMasterHosts,
	)
}

func excludedFromBootstrap(phase phases.OperationPhase, cfg phases.ClusterConfig) bool {
	tree := phases.PhasesFor(phases.OperationBootstrap, cfg)

	return !slices.ContainsFunc(tree, func(n phases.PhaseWithSubPhases) bool { return n.Phase == phase })
}

// phaseClusterConfig is the one place the bootstrap package builds the gate inputs, so that the
// tree the walk resolves for itself cannot disagree with the one the progress tracker announces.
func phaseClusterConfig(metaConfig *config.MetaConfig, immutableMaster, additionalStaticMasters bool) phases.ClusterConfig {
	return phases.ClusterConfig{
		ClusterType:             metaConfig.ClusterType,
		HasClusterConfiguration: metaConfig.HasClusterConfiguration(),
		ImmutableMaster:         immutableMaster,
		AdditionalStaticMasters: additionalStaticMasters,
	}
}

// setControlPlaneInstallFlags follows the second gate axis, because both flags pin the Deckhouse
// Deployment to the control plane dhctl builds: a node-role.kubernetes.io/control-plane nodeSelector
// and the apiserver at the pod's own status.hostIP:6443 (manifests.ParameterizeDeckhouseDeployment).
// A cluster dhctl did not create carries neither that node label nor an apiserver on that address.
func setControlPlaneInstallFlags(installConfig *config.DeckhouseInstaller, metaConfig *config.MetaConfig) {
	installConfig.KubeadmBootstrap = metaConfig.HasClusterConfiguration()
	installConfig.MasterNodeSelector = metaConfig.HasClusterConfiguration()
}

// requireControlPlaneNetwork follows the second gate axis too. Both CIDRs lost their
// ClusterConfiguration schema requirement now that they may live in ModuleConfig instead (see
// RequireNetwork), so bootstrap refuses here — before any infrastructure is created — rather than
// render an empty --service-cluster-ip-range into a master manifest. A cluster dhctl did not create
// gets no such manifest, and its CIDRs are the provider's, not ours to declare.
func requireControlPlaneNetwork(metaConfig *config.MetaConfig) error {
	if !metaConfig.HasClusterConfiguration() {
		return nil
	}

	return metaConfig.RequireNetwork()
}

// runPreparation runs the first node outside the walk below. It produces the cluster type every
// gate reads, so it cannot be selected by a tree that does not exist until it has run.
func (b *ClusterBootstrapper) runPreparation(ctx context.Context, bctx *bootstrapContext, funcs map[phases.OperationPhase]bootstrapPhase, only phases.OperationPhase) error {
	preparation, ok := funcs[phases.PreparationPhase]
	if !ok {
		return fmt.Errorf("Internal error: bootstrap declares phase %q, but nothing implements it", phases.PreparationPhase)
	}

	// Progress only, unlike every other node: reporting a phase publishes a snapshot of the state
	// cache, and this node is what creates it - so reporting it hands Commander a state with no
	// cluster uuid in it, and Commander fails the bootstrap over that empty uuid before the node
	// that would have written it has run. The first phase Commander is told about stays
	// PreInfraPreflights, whose snapshot already carries the uuid, as it is on main.
	b.PhasedExecutionContext.StartPhaseProgressOnly(ctx, phases.PreparationPhase)

	// Read back by the node itself: it resolves the cluster type the restriction is checked
	// against, and refuses there rather than here, before the rest of it runs.
	bctx.only = only

	return preparation.run(ctx, bctx)
}

// runPhases walks the bootstrap tree: every node the gates keep is announced, run, and left
// completed by the announcement of the next one; the pipeline is completed once, after the last.
// Passing anything but wholeTree restricts the walk to that one node - Preparation still runs,
// because nothing downstream of it, the gates included, works without what it loads. The nodes
// named by --skip-phase are left out of the walk entirely, the way converge skips its own phases:
// a node that is never announced is reported skipped by the progress tracker on its own.
//
// Preparation is walked apart from the rest, and not by preference: the gates read the cluster
// type, and the cluster type is what Preparation produces. So the tree is not resolvable until
// its first node has run, and that first node is therefore ungated by construction. Everything
// the announcement itself needs - the phase context in its final, possibly interactive, form -
// is settled by Bootstrap before this is called.
func (b *ClusterBootstrapper) runPhases(ctx context.Context, bctx *bootstrapContext, funcs map[phases.OperationPhase]bootstrapPhase, only phases.OperationPhase) error {
	// Resolved before anything is announced, and not taken from the flag parser: the gRPC server
	// fills Options itself and never runs the PreAction that checks them, so for that path this
	// is the only check the values get.
	skip, err := phases.ResolveSkipPhases(phases.BootstrapPhases(), b.Options.Bootstrap.SkipPhases)
	if err != nil {
		return err
	}

	bctx.skipPhases = skip

	if err := b.runPreparation(ctx, bctx, funcs, only); err != nil {
		return err
	}

	immutableMaster, err := immutable.IsImmutableMaster(ctx, bctx.metaConfig)
	if err != nil {
		return err
	}

	staticHostCount := bctx.staticMasterCount()
	if staticHostCount == 0 {
		staticHostCount = len(connectionHosts(b.SSHProviderInitializer))
	}

	additionalStaticMasters := bctx.hasAdditionalStaticMasters() ||
		hasAdditionalStaticMasters(bctx.metaConfig, immutableMaster, connectionHosts(b.SSHProviderInitializer))

	clusterConfig := phaseClusterConfig(bctx.metaConfig, immutableMaster, additionalStaticMasters)

	tree := phases.PhasesFor(phases.OperationBootstrap, clusterConfig)
	if len(tree) == 0 || tree[0].Phase != phases.PreparationPhase {
		return fmt.Errorf("Internal error: the bootstrap tree must start with phase %q", phases.PreparationPhase)
	}

	if err := refuseIfExcluded(only, clusterConfig); err != nil {
		return err
	}

	if err := refuseIfSkipExcluded(bctx.skipPhases, clusterConfig); err != nil {
		return err
	}

	// requireSplitResources refuses this same pair of inputs, but only at the first consumer - on a
	// cloud cluster after BaseInfra and FirstMaster have provisioned. Both are known here, before
	// any node past Preparation has run, so the contradiction is answered before anything exists.
	if bctx.metaConfig.ResourcesYAML != "" && slices.Contains(bctx.skipPhases, phases.ParseResourcesPhase) {
		return fmt.Errorf(
			"--skip-phase %q leaves the configured resources with nothing to queue them: drop the flag or the resource document",
			phases.ParseResourcesPhase,
		)
	}

	// The same contradiction for the third queue. InstallAdditionalMastersAndStaticNodes is the
	// only phase that applies the CloudPermanent NodeGroups and the instance classes they
	// reference - it has to, it builds nodes from them - so skipping it on a cluster whose nodes
	// come from the resource document drops those objects with no signal at all: an unapplied
	// queue is silent, createResources reports an empty one as success, and converge then reads
	// the node count back from objects that never reached the cluster. Refused here rather than
	// at the node, which on a cloud cluster is only reached once BaseInfra, FirstMaster and
	// Deckhouse itself have been paid for.
	if bctx.metaConfig.ResourcesYAML != "" && nodesComeFromResources(bctx.metaConfig) &&
		slices.Contains(bctx.skipPhases, phases.InstallAdditionalMastersAndStaticNodes) {
		return fmt.Errorf(
			"--skip-phase %q would drop the CloudPermanent NodeGroups and instance classes of the resource document: it is the only phase that applies them, and converge reads the node count back from them",
			phases.InstallAdditionalMastersAndStaticNodes,
		)
	}

	if err := refuseSkippingImmutableMasters(clusterConfig, b.Options.Bootstrap.MasterHostsRaw, bctx.skipPhases); err != nil {
		return err
	}

	if err := refuseSkippingStaticAdditionalMasters(clusterConfig, staticHostCount, bctx.skipPhases); err != nil {
		return err
	}

	// Preparation is already announced and open, so every remaining node closes its predecessor
	// with SwitchPhase and none of them starts the pipeline again.
	for _, declared := range tree[1:] {
		if only != wholeTree && declared.Phase != only && !runsAlongside(declared.Phase, only) {
			continue
		}

		if slices.Contains(bctx.skipPhases, declared.Phase) {
			continue
		}

		phase, ok := funcs[declared.Phase]
		if !ok {
			return fmt.Errorf("Internal error: bootstrap declares phase %q, but nothing implements it", declared.Phase)
		}

		stop, err := b.runDeclaredPhase(ctx, bctx, declared.Phase, phase)
		if err != nil {
			return err
		}
		if stop {
			return nil
		}
	}

	return b.PhasedExecutionContext.CompletePhaseAndPipeline(ctx, bctx.stateCache, nil)
}

// runDeclaredPhase announces one node of the walk, checks what it consumes and runs it. It
// reports whether the phase context asked the run to stop, which leaves the pipeline open on
// purpose: completing it would report a run that was asked to stop as finished.
func (b *ClusterBootstrapper) runDeclaredPhase(ctx context.Context, bctx *bootstrapContext, name phases.OperationPhase, phase bootstrapPhase) (bool, error) {
	shouldStop, err := b.PhasedExecutionContext.SwitchPhase(ctx, name, phase.critical, bctx.stateCache, nil)
	if err != nil {
		return false, err
	}
	if shouldStop {
		return true, nil
	}

	// Checked here and not in every node: the state cache is the one input all of them share,
	// and the exemption the check needs - Preparation produces it, so it may not demand it - is
	// exactly the split between this walk and the node run before it.
	if err := requireStateCache(bctx); err != nil {
		return false, fmt.Errorf("phase %q: %w", name, err)
	}

	if phase.validate != nil {
		if err := phase.validate(ctx, bctx); err != nil {
			return false, fmt.Errorf("phase %q: %w", name, err)
		}
	}

	return false, phase.run(ctx, bctx)
}

// requireStateCache rejects a run whose state cache is the DummyCache the process starts with.
// That cache accepts every write and returns nothing, so a node running against it rediscovers an
// empty world at every step and leaves nothing for the next process to resume from - a bootstrap
// that repeats infrastructure it has already created rather than one that fails.
func requireStateCache(bctx *bootstrapContext) error {
	_, dummy := bctx.stateCache.(*utilcache.DummyCache)
	if bctx.stateCache == nil || dummy {
		return fmt.Errorf("state cache is not initialized: phase %q produces it", phases.PreparationPhase)
	}

	return nil
}

// isCloudCluster also answers "is the cluster type known at all": the gates in the tree only ever
// let a cloud-only node through on a cloud cluster, and validate is called on a context whose
// metaConfig may be missing entirely.
func isCloudCluster(bctx *bootstrapContext) bool {
	return bctx.metaConfig != nil && bctx.metaConfig.ClusterType == config.CloudClusterType
}

// validateKubeProviderInput guards every node that opens a Kubernetes client. The provider has two
// different producers, which is why the message picks between them: on a cloud cluster it is built
// by FirstMaster around the master it has just created, on a static one it arrives ready-made in
// Params from the connection flags of the command line.
func (b *ClusterBootstrapper) validateKubeProviderInput(_ context.Context, bctx *bootstrapContext) error {
	if b.KubeProvider != nil {
		return nil
	}

	producer := "the connection flags of the command line (--ssh-host, --kubeconfig)"
	if isCloudCluster(bctx) {
		producer = fmt.Sprintf("phase %q", phases.FirstMasterPhase)
	}

	return fmt.Errorf("kube provider is not initialized: %s produces it", producer)
}

// validatePostInfraPreflightsInputs checks the runner only. The other input of this node, the
// connection host it records as the first master, has no producer to name: a static cluster
// bootstrapped on the machine dhctl runs on legitimately has none, so the node guards the read by
// the length of the host list instead of demanding one.
func (b *ClusterBootstrapper) validatePostInfraPreflightsInputs(_ context.Context, bctx *bootstrapContext) error {
	if bctx.preflightRunner == nil {
		return fmt.Errorf("preflight runner is not initialized: phase %q produces it", phases.PreInfraPreflightsPhase)
	}

	return nil
}

// validateKubernetesInputs checks what bashible is pointed at. The node IP is cloud-only, and
// genuinely absent everywhere else: no cluster configuration carries one, so on a static cluster the
// bundle is rendered without it and bashible discovers the node's own IP on the node itself
// (RunBashiblePipeline refuses an empty discovered IP). The other input of the node, the kubernetes
// data device path, is not checked - an empty path is a normal outcome the bundle passes on to
// bashible, which then autodetects an unused disk.
func (b *ClusterBootstrapper) validateKubernetesInputs(_ context.Context, bctx *bootstrapContext) error {
	if !isCloudCluster(bctx) {
		return nil
	}

	if bctx.nodeIP == "" {
		return fmt.Errorf("master node IP is empty: phase %q produces it", phases.FirstMasterPhase)
	}

	return nil
}

func (b *ClusterBootstrapper) validateDeckhouseInputs(ctx context.Context, bctx *bootstrapContext) error {
	if err := b.validateKubeProviderInput(ctx, bctx); err != nil {
		return err
	}

	// An empty CloudDiscovery is not refused by the installer: it writes the discovery Secret
	// empty, and the cloud provider module then rolls out with nothing to discover.
	if isCloudCluster(bctx) && (bctx.deckhouseInstallConfig == nil || len(bctx.deckhouseInstallConfig.CloudDiscovery) == 0) {
		return fmt.Errorf("cloud discovery data is empty: phase %q produces it", phases.BaseInfraPhase)
	}

	return requireSplitResources(bctx)
}

// validateAdditionalNodesInputs also demands the split, unlike the other kube-provider consumers:
// this node creates the CloudPermanent NodeGroups and instance classes it is about to build nodes
// from, and that queue is produced by ParseResources like the other two.
func (b *ClusterBootstrapper) validateAdditionalNodesInputs(ctx context.Context, bctx *bootstrapContext) error {
	if err := b.validateKubeProviderInput(ctx, bctx); err != nil {
		return err
	}

	return requireSplitResources(bctx)
}

func (b *ClusterBootstrapper) validateCreateResourcesInputs(ctx context.Context, bctx *bootstrapContext) error {
	if err := b.validateKubeProviderInput(ctx, bctx); err != nil {
		return err
	}

	if err := requireSplitResources(bctx); err != nil {
		return err
	}

	return requireInstallDeckhouseResult(bctx)
}

func (b *ClusterBootstrapper) validateFinalizeInputs(ctx context.Context, bctx *bootstrapContext) error {
	if err := b.validateKubeProviderInput(ctx, bctx); err != nil {
		return err
	}

	return requireInstallDeckhouseResult(bctx)
}

// requireSplitResources tells "the producer never ran" apart from "there is nothing to create".
// Empty queues are the normal state of a bootstrap without a resource document, so what is checked
// is not their length but the disagreement: a resource document that was never split.
func requireSplitResources(bctx *bootstrapContext) error {
	if bctx.metaConfig == nil || bctx.metaConfig.ResourcesYAML == "" {
		return nil
	}

	if len(bctx.resourcesToCreateBefore)+len(bctx.resourcesToCreateModules)+len(bctx.resourcesToCreateProvider)+len(bctx.resourcesToCreateAfter) == 0 {
		return fmt.Errorf("resources are configured but none are queued for creation: phase %q produces the queues", phases.ParseResourcesPhase)
	}

	return nil
}

// requireInstallDeckhouseResult guards the two nodes that carry out what the installation left
// unfinished: without the result both silently do nothing at all, so the module configs that
// depend on Deckhouse being up are never applied and the bootstrap still reports success.
func requireInstallDeckhouseResult(bctx *bootstrapContext) error {
	if bctx.installDeckhouseResult == nil {
		return fmt.Errorf("deckhouse installation result is missing: phase %q produces it", phases.InstallDeckhousePhase)
	}

	return nil
}

// bootstrapPreparation is everything bootstrap does before it touches the cluster: fetch the
// images, parse and validate the config, open the state cache and the pipeline. It used to run
// unannounced, which is why a bootstrap that died here reported no phase at all.
func (b *ClusterBootstrapper) bootstrapPreparation(ctx context.Context, bctx *bootstrapContext) error {
	ctx, preparationSpan := telemetry.StartSpan(ctx, "ClusterBootstrapper.Bootstrap.Preparation")
	defer preparationSpan.End()

	// Registry shoud run before LoadConfigFromFile
	registryStop, err := registry.InitFromConfig(
		ctx,
		dhlog.FromContext(ctx),
		b.Options.Global.ConfigPaths,
		b.Options.Registry.ImgBundlePath,
	)
	if err != nil {
		return err
	}
	// Parked on the context rather than stopped here: in Local mode this is the server holding
	// the image bundle, and the tunnel to it is opened two phases later, inside InstallKubernetes.
	// Bootstrap stops it when the whole operation is over.
	bctx.registryStop = registryStop

	b.PhasedExecutionContext.CompleteSubPhase(ctx, phases.PreparationSubPhaseImagesDownload)

	// first, parse and check cluster config
	metaConfig, err := config.LoadConfigFromFile(
		ctx,
		b.Options.Global.ConfigPaths,
		infrastructureprovider.MetaConfigValidatorProvider(),
		&b.Options.Global,
		config.ValidateOptionValidateExtensions(true),
		config.ValidateOptionOperation(infrastructureprovider.DhctlOperationBootstrap),
	)
	if err != nil {
		return err
	}

	dhlog.FromContext(ctx).DebugContext(ctx, "MetaConfig was loaded")

	if err := requireControlPlaneNetwork(metaConfig); err != nil {
		return err
	}

	if err := config.ApplyCNIBootstrap(ctx, metaConfig, &b.Options.Global); err != nil {
		return fmt.Errorf("apply cni bootstrap: %w", err)
	}

	b.PhasedExecutionContext.CompleteSubPhase(ctx, phases.PreparationSubPhaseConfigValidation)

	immutableMaster, err := immutable.IsImmutableMaster(ctx, metaConfig)
	if err != nil {
		return err
	}

	allSSHHosts := connectionHosts(b.SSHProviderInitializer)
	additionalStaticMasters := hasAdditionalStaticMasters(metaConfig, immutableMaster, allSSHHosts)

	clusterConfig := phaseClusterConfig(metaConfig, immutableMaster, additionalStaticMasters)

	b.PhasedExecutionContext.SetClusterConfig(clusterConfig)

	if err := refuseIfExcluded(bctx.only, clusterConfig); err != nil {
		return err
	}

	if err := refuseIfSkipExcluded(bctx.skipPhases, clusterConfig); err != nil {
		return err
	}

	if err := refuseSkippingStaticAdditionalMasters(clusterConfig, len(allSSHHosts), bctx.skipPhases); err != nil {
		return err
	}

	// Check if static cluster without ssh-host
	if staticBootstrapNeedsSSHHost(metaConfig, immutableMaster) && !b.SSHProviderInitializer.CheckHosts(ctx) {
		if input.IsInteractive() {
			confirmation := input.NewConfirmation().
				WithMessage("Do you really want to bootstrap the cluster on the current host?")
			if !confirmation.Ask() {
				return fmt.Errorf("Bootstrap canceled by user")
			}
		} else {
			return fmt.Errorf("Static cluster bootstrap requires --ssh-host option when not running in an interactive terminal. Please use --ssh-host option or pass --connection-config with SSHHost resource to bootstrap the cluster")
		}
	}

	providerGetter := infrastructureprovider.CloudProviderGetter(infrastructureprovider.CloudProviderGetterParams{
		TmpDir:           b.TmpDir,
		GlobalOptions:    &b.Options.Global,
		AdditionalParams: cloud.ProviderAdditionalParams{},
		IsDebug:          b.IsDebug,
	})

	b.InfrastructureContext = infrastructure.NewContextWithProvider(providerGetter).
		WithUseTfCache(b.Options.Cache.UseTfCache).
		WithDebug(b.Options.Global.IsDebug)

	// next init cache
	cachePath := cacheIdentity(ctx, metaConfig, connectionHosts(b.SSHProviderInitializer), b.Options.Bootstrap.MasterHostsRaw, b.Options.Kube, b.Options.Cache.Dir)
	if err = cache.InitWithOptions(ctx, cachePath, cache.CacheOptions{InitialState: b.InitialState, ResetInitialState: b.ResetInitialState, Cache: b.Options.Cache}); err != nil {
		// TODO: it's better to ask for confirmation here
		return fmt.Errorf(cacheMessage, cachePath, err)
	}

	stateCache := cache.Global()

	if b.Options.Cache.DropCache {
		stateCache.Clean(ctx)
		stateCache.Delete(ctx, state.TombstoneKey)
		dhlog.FromContext(ctx).DebugContext(ctx, "Cache was dropped")
	}

	b.PhasedExecutionContext.CompleteSubPhase(ctx, phases.PreparationSubPhaseCachePreparation)

	if err := b.PhasedExecutionContext.InitPipeline(ctx, stateCache); err != nil {
		return err
	}
	// TODO(dhctl-for-commander): pass stateCache externally using params as in Destroyer, this variable will be unneeded then
	b.lastState = nil

	configHash := state.ConfigHash(ctx, b.Options.Global.ConfigPaths)

	if additionalStaticMasters {
		addresses, err := normalizeAndValidateStaticMasterHosts(allSSHHosts)
		if err != nil {
			return err
		}

		// Record the initial static bootstrap state (with an empty touched-hosts set) before
		// publishing the cluster UUID so an abort after a failure in Preparation does not
		// fall back to cleaning unmodified hosts.
		if _, err := electFirstStaticMaster(ctx, stateCache, addresses); err != nil {
			return err
		}
	}

	metaConfig.UUID, err = generateClusterUUID(ctx, stateCache, metaConfig)
	if err != nil {
		return err
	}

	// The cleanup releases the cloud provider this node has just built, so it belongs here rather
	// than in the preflight node it used to live in: a run restricted to a single phase leaves the
	// preflights out, and the provider root dir - the infrastructure utility and its plugins -
	// would then survive the process that unpacked it.
	cleanup, err := b.getCleanupFunc(ctx, metaConfig)
	if err != nil {
		return err
	}
	bctx.cleanup = cleanup

	metaConfig.ResourceManagementTimeout = b.Options.Cache.ResourceManagementTimeout

	deckhouseInstallConfig, err := prepareBootstrapInstallConfig(ctx, metaConfig, &b.Options.Global)
	if err != nil {
		return err
	}

	b.applyCommanderModeConfig(deckhouseInstallConfig)

	setControlPlaneInstallFlags(deckhouseInstallConfig, metaConfig)

	bootstrapState := NewBootstrapState(stateCache)

	bctx.metaConfig = metaConfig
	bctx.stateCache = stateCache
	bctx.configHash = configHash
	bctx.deckhouseInstallConfig = deckhouseInstallConfig
	bctx.bootstrapState = bootstrapState

	b.PhasedExecutionContext.CompleteSubPhase(ctx, phases.PreparationSubPhaseStatePreparation)

	if err := b.detectImmutableMaster(ctx, bctx); err != nil {
		return err
	}

	return b.prepareStaticMasters(ctx, bctx, allSSHHosts)
}

// firstMasterNodeName is what the node the cluster starts from registers under.
func firstMasterNodeName(metaConfig *config.MetaConfig) string {
	return fmt.Sprintf("%s-master-0", metaConfig.ClusterPrefix)
}

func (b *ClusterBootstrapper) bootstrapPreflight(ctx context.Context, bctx *bootstrapContext) error {
	ctx, preflightSpan := telemetry.StartSpan(ctx, "ClusterBootstrapper.Bootstrap.PreInfraPreflights")
	defer preflightSpan.End()

	checkSuites := b.preflightSuites(bctx)

	// The single assignment of the runner: PostInfraPreflights runs it again for its own phase
	// (validatePostInfraPreflightsInputs), so a selection branch that builds one and forgets to
	// park it here nil-derefs a node later.
	preflightRunner := preflight.New(checkSuites...)
	preflightRunner.UseCache(bctx.bootstrapState)
	// The installer's own identity is part of the key, not just the configuration files: the
	// same config run from an installer of a different version or edition is a different
	// question, and dhctl-edition is exactly the check that would otherwise answer it from a
	// cache written by the installer it is meant to catch.
	preflightRunner.SetCacheSalt(fmt.Sprintf("%s-%s-%s",
		bctx.configHash, b.Options.BuildInfo.AppVersion, b.Options.BuildInfo.AppEdition))
	// The checks a bootstrap's own work makes fail are remembered per machine, so that a run
	// interrupted after it started on the node can be resumed with the same command. Asked only
	// when such a check runs, which is after the node is reachable.
	if b.SSHProviderInitializer != nil {
		initializer := b.SSHProviderInitializer
		preflightRunner.SetNodeIdentity(checks.NodeHostKeysIdentity(func(ctx context.Context) (libcon.Interface, error) {
			return checks.ResolveNodeInterface(ctx, initializer)
		}))
	}
	preflightRunner.DisableChecks(b.Options.Preflight.DisabledChecks()...)
	preflightRunner.SetFailFast(b.Options.Preflight.FailFast)
	preflightRunner.SetSkippedAll(b.Options.Preflight.SkipAll)
	if b.Options.Preflight.NoCache {
		preflightRunner.DisableCache()
	}
	b.disableChecksImmutableMasterCannotAnswer(preflightRunner, bctx)
	b.disableChecksWithoutSSHHost(ctx, preflightRunner, bctx)
	bctx.preflightRunner = preflightRunner

	return preflightRunner.Run(ctx, preflight.PhasePreInfra)
}

// preflightSuites picks the checks by what dhctl is about to build, which is why the second axis is
// asked first: a cluster with no ClusterConfiguration has a control plane dhctl did not create, so
// there is no infrastructure to check the parameters of and no node of ours to reach over SSH, and
// the global suite is all that applies. The static suite is not a safe default there - it is built
// over the node interface helper.GetNodeInterface hands back when no SSH provider can be made,
// which is the installer container itself, and its checks would create users and probe sudo in it.
func (b *ClusterBootstrapper) preflightSuites(bctx *bootstrapContext) []preflight.Suite {
	globalSuite := suites.NewGlobalSuite(suites.GlobalDeps{
		MetaConfig:    bctx.metaConfig,
		InstallConfig: bctx.deckhouseInstallConfig,
		BuildInfo:     b.Options.BuildInfo,
	})

	// The immutable suite goes directly after the global one, ahead of anything that crosses a
	// network: its checks read the configuration and the flags, answer in microseconds, and
	// guard assumptions the rest of the bootstrap is written against. Running them last meant
	// paying for two registry round trips before hearing that the registry mode rules the whole
	// run out.
	suiteList := []preflight.Suite{globalSuite}
	if bctx.immutable != nil {
		suiteList = append(suiteList, suites.NewImmutableSuite(suites.ImmutableDeps{
			MetaConfig:    bctx.metaConfig,
			BootstrapOpts: &b.Options.Bootstrap,
			GlobalOpts:    &b.Options.Global,
			CommanderMode: b.CommanderMode,
			MachinesAvailability: func(ctx context.Context) error {
				return b.checkMachinesAreAvailable(ctx, bctx)
			},
		}))
	}

	if !bctx.metaConfig.HasClusterConfiguration() {
		return suiteList
	}

	// For the same reason, and not by subtracting names from the static suite: a machine named by
	// --master-host answers no sshd, so this path guarantees the very SSH provider that suite is
	// built over cannot be made.
	if isStaticImmutableCluster(bctx) {
		return append(suiteList, suites.NewImmutableStaticSuite(bctx.metaConfig))
	}

	if bctx.metaConfig.ClusterType != config.CloudClusterType {
		staticSuite := suites.NewStaticSuite(suites.StaticDeps{
			SSHProviderInitializer: b.SSHProviderInitializer,
			MetaConfig:             bctx.metaConfig,
			InstallConfig:          bctx.deckhouseInstallConfig,
			LegacyMode:             b.SSHProviderInitializer.IsLegacyMode(),
			GlobalOpts:             &b.Options.Global,
			AdditionalMasterHosts:  bctx.staticAdditionalMasterHosts(),
		})

		return append(suiteList, staticSuite)
	}

	cloudSuite := suites.NewCloudSuite(suites.CloudDeps{
		InstallConfig:          bctx.deckhouseInstallConfig,
		MetaConfig:             bctx.metaConfig,
		SSHProviderInitializer: b.SSHProviderInitializer,
	})
	// No SSH provider is built here. The post-infra cloud checks run after the master has been
	// created; a provider built now — before base infrastructure — carries no hosts, and
	// lib-connection copies the host list at construction, so the one captured here would still
	// have none when the check finally ran.
	postCloudSuite := suites.NewPostCloudSuite(suites.PostCloudDeps{
		MetaConfig:             bctx.metaConfig,
		InstallConfig:          bctx.deckhouseInstallConfig,
		GlobalOpts:             &b.Options.Global,
		SSHProviderInitializer: b.SSHProviderInitializer,
		// Read when the check runs: the first master phase, which produces this, runs between
		// this suite being built and the node checks being asked.
		KubeDataDevicePath: func() string { return bctx.devicePath },
		MasterAPIEndpoint:  b.masterAPIEndpoint(bctx),
	})

	return append(suiteList, cloudSuite, postCloudSuite)
}

func (b *ClusterBootstrapper) bootstrapBaseInfra(ctx context.Context, bctx *bootstrapContext) error {
	ctx, baseInfraSpan := telemetry.StartSpan(ctx, "ClusterBootstrapper.Bootstrap.BaseInfra")
	defer baseInfraSpan.End()

	// No cluster-type check here: the node is gated by includeIf in the tree, so on a static
	// cluster the walk never calls this at all.
	return dhlog.RunProcess(ctx, dhlog.FromContext(ctx), "Cloud infrastructure", func(ctx context.Context) error {
		ctx, span := telemetry.StartSpan(ctx, "ClusterBootstrapper.Bootstrap.CloudInfra")
		defer span.End()

		baseRunner, err := b.InfrastructureContext.GetBootstrapBaseInfraRunner(ctx, bctx.metaConfig, bctx.stateCache)
		if err != nil {
			return err
		}

		baseOutputs, err := infrastructure.ApplyPipeline(ctx, baseRunner, "Kubernetes cluster", &b.Options.Global,
			func(ctx context.Context, runner infrastructure.RunnerInterface, globalOptions *options.GlobalOptions) (*infrastructure.PipelineOutputs, error) {
				return infrastructure.GetBaseInfraResultWithProviderBundle(ctx, runner, globalOptions, bctx.metaConfig.ProviderBundleDir)
			})
		if err != nil {
			return err
		}

		dhlog.FromContext(ctx).DebugContext(ctx, "Base infrastructure was created")
		b.PhasedExecutionContext.CompleteSubPhase(ctx, phases.BaseInfraSubPhaseBaseInfra)

		var cloudDiscoveryData map[string]any
		err = json.Unmarshal(baseOutputs.CloudDiscovery, &cloudDiscoveryData)
		if err != nil {
			return err
		}

		bctx.resourcesTemplateData = map[string]any{
			"cloudDiscovery": cloudDiscoveryData,
		}

		bctx.deckhouseInstallConfig.CloudDiscovery = baseOutputs.CloudDiscovery
		bctx.deckhouseInstallConfig.InfrastructureState = baseOutputs.InfrastructureState

		if baseOutputs.BastionHost != "" {
			// The bastion stays here because baseOutputs does: it is an output of this node, not of
			// the next one. Writing it through is safe because GetConfig hands out the initializer's
			// own config pointer, so this is the very object FirstMaster passes to Reinitialize.
			connectionConfig := b.SSHProviderInitializer.GetConfig()
			connectionConfig.Config.BastionHost = baseOutputs.BastionHost

			if err := SaveBastionHostToCache(ctx, bctx.stateCache, baseOutputs.BastionHost); err != nil {
				dhlog.FromContext(ctx).WarnContext(ctx, fmt.Sprintf("Cannot save bastion host to cache %v", err))
			}
		}

		return nil
	})
}

// bootstrapFirstMaster creates master-0 and rebuilds the SSH and Kubernetes providers around it.
//
// It is a node of its own rather than the tail of BaseInfra because it is the last point at which
// nothing but cloud infrastructure exists. Reported as a sub-phase it was invisible as a stop
// point - CompleteSubPhase leaves CurrentPhase alone, so master creation announced itself as
// BaseInfra - and its infrastructure spans hung off the base-infrastructure span next door.
func (b *ClusterBootstrapper) bootstrapFirstMaster(ctx context.Context, bctx *bootstrapContext) error {
	ctx, firstMasterSpan := telemetry.StartSpan(ctx, "ClusterBootstrapper.Bootstrap.FirstMaster")
	defer firstMasterSpan.End()

	masterNodeName := firstMasterNodeName(bctx.metaConfig)

	// A static cluster of immutable machines has nothing to create: the machines exist and
	// wait for their configuration, and handing the first one its payload is what the cloud
	// path asks terraform for.
	if isStaticImmutableCluster(bctx) {
		return b.bootstrapImmutableFirstMaster(ctx, bctx)
	}

	// In a cloud the provider carries the document in as the machine's cloud config, the
	// way it carries every other node's. The maintenance port is the static cluster's
	// transport, where no provider exists to hand a document to bare metal; reaching for
	// it here would buy an address, a push and a record of it for nothing.
	masterCloudConfig, _, err := b.buildImmutableMasterPayload(ctx, bctx, masterNodeName, nil)
	if err != nil {
		return err
	}

	masterRunner, err := b.Params.InfrastructureContext.GetBootstrapNodeRunner(ctx, bctx.metaConfig, bctx.stateCache, infrastructure.BootstrapNodeRunnerOptions{
		NodeName:        masterNodeName,
		NodeGroupStep:   infrastructure.MasterNodeStep,
		NodeGroupName:   "master",
		NodeIndex:       0,
		NodeCloudConfig: masterCloudConfig,
	})
	if err != nil {
		return err
	}

	masterOutputs, err := infrastructure.ApplyPipeline(ctx, masterRunner, masterNodeName, &b.Options.Global, infrastructure.GetMasterNodeResult)
	if err != nil {
		return err
	}

	dhlog.FromContext(ctx).DebugContext(ctx, "First control-plane node was created")
	return b.configureCloudFirstMaster(ctx, bctx, masterNodeName, masterOutputs)
}

func (b *ClusterBootstrapper) configureCloudFirstMaster(ctx context.Context, bctx *bootstrapContext, masterNodeName string, masterOutputs *infrastructure.PipelineOutputs) error {
	baseSettings := b.SSHProviderInitializer.GetSettings()
	connectionConfig := b.SSHProviderInitializer.GetConfig()

	// An immutable master is deliberately not registered as an SSH host: CheckHosts
	// would send later phases down the SSH path. The Kubernetes client is built in
	// bootstrapKubernetes against the node's API server.
	if bctx.immutable == nil {
		// Preflight may have loaded every master from the cache on a resumed bootstrap.
		// The installation phases must connect to the first master.
		connectionConfig.Hosts = []sshconfig.Host{{Host: masterOutputs.MasterIPForSSH}}
	}

	b.SSHProviderInitializer.Reinitialize(
		ctx,
		baseSettings,
		connectionConfig,
	)

	if bctx.immutable == nil {
		b.KubeProvider = b.SSHProviderInitializer.GetKubeProvider(ctx)
	}

	bctx.nodeIP = masterOutputs.NodeInternalIP
	bctx.devicePath = masterOutputs.KubeDataDevicePath

	bctx.deckhouseInstallConfig.NodesInfrastructureState = make(map[string][]byte)
	bctx.deckhouseInstallConfig.NodesInfrastructureState[masterNodeName] = masterOutputs.InfrastructureState

	// An immutable master answers no sshd and its document is already aboard: there is
	// nothing to register and nothing left to hand over.
	if bctx.immutable != nil {
		address, err := immutableCloudMasterAddress(masterNodeName, masterOutputs)
		if err != nil {
			return err
		}
		bctx.immutable.masterIP = address
		return nil
	}

	bctx.masterAddressesForSSH[masterNodeName] = masterOutputs.MasterIPForSSH
	state.SaveMasterHostsToCache(ctx, bctx.stateCache, bctx.masterAddressesForSSH)

	if isInteractive() && !b.Options.Global.ShowProgress {
		dhlog.FromContext(ctx).InfoContext(ctx,
			fmt.Sprintf("First master connection string: %s", masterConnectionString(connectionConfig, masterOutputs.MasterIPForSSH)))
	}

	return nil
}

// masterConnectionString is the ssh command line that reaches the master dhctl has just created.
//
// It is built from the configuration rather than from a live client. Asking the provider for one
// here used to open the connection — Client() starts it — so a machine that had not finished
// booting, or an --ssh-user the image does not have, failed this phase after fifty attempts two
// seconds apart. The bootstrap then ended on "Failed: Get SSH client", two minutes before the
// preflight that exists to explain exactly that had a chance to run.
//
// Nothing in the string needs a connection: it is the user, the host, the port and the bastion,
// all of which are inputs. session.String renders them, so the wording stays in one place.
func masterConnectionString(connectionConfig *sshconfig.ConnectionConfig, masterIP string) string {
	input := session.Input{AvailableHosts: []session.Host{{Host: masterIP}}}
	if connectionConfig != nil && connectionConfig.Config != nil {
		cfg := connectionConfig.Config
		input.User = cfg.User
		input.BastionHost = cfg.BastionHost
		input.BastionUser = cfg.BastionUser
		if cfg.Port != nil {
			input.Port = strconv.Itoa(*cfg.Port)
		}
		if cfg.BastionPort != nil {
			input.BastionPort = strconv.Itoa(*cfg.BastionPort)
		}
	}

	return session.NewSession(input).String()
}

// immutableCloudMasterAddress is the address everything after this phase reaches the first
// master at. NodeInternalIP is private: with no bastion the channel goes straight to it and
// dhctl outside the cloud network cannot route there at all.
func immutableCloudMasterAddress(nodeName string, outputs *infrastructure.PipelineOutputs) (string, error) {
	if outputs.MasterIPForSSH == "" {
		return "", fmt.Errorf("the infrastructure reported no address for the first master %s to be reached at", nodeName)
	}
	return outputs.MasterIPForSSH, nil
}

// bootstrapPostInfraPreflights runs the post-infrastructure checks and, on a static cluster,
// records the connection they were run over. The preflight run is unconditional: it used to sit
// identically in both arms of a cluster-type branch, and the runner it consumes already carries the
// suites that differ between cloud and static (bootstrapPreflight).
func (b *ClusterBootstrapper) bootstrapPostInfraPreflights(ctx context.Context, bctx *bootstrapContext) error {
	defer checks.StopStandaloneClients(
		ctx,
		b.SSHProviderInitializer,
		suites.StaticPreflightStandaloneKeys(b.SSHProviderInitializer, bctx.staticAdditionalMasterHosts()),
	)

	if err := bctx.preflightRunner.Run(ctx, preflight.PhasePostInfra); err != nil {
		return err
	}

	if bctx.metaConfig.ClusterType == config.CloudClusterType {
		return nil
	}

	return saveStaticConnectionToCache(ctx, bctx.stateCache, bctx.staticConnectionConfigForCache(b.SSHProviderInitializer.GetConfig()))
}

// bootstrapParseResources renders the resource document and splits it into what is created before
// Deckhouse and what is created after. It is a node of its own rather than the tail of the
// preflight node it was split out of because it is the sole producer of both queues
// (requireSplitResources): folded into a node that can be left out of a run, it would take the
// user's resources with it, and createResources reports an empty queue as success.
func (b *ClusterBootstrapper) bootstrapParseResources(ctx context.Context, bctx *bootstrapContext) error {
	// NodeConfig documents describe machines, not objects to create. A full bootstrap
	// took them out already; a run of this phase alone gets here with them still in.
	// Refused, not dropped, where no immutable master exists to push them to.
	if documents, rest := splitNodeCustomizations(bctx.metaConfig.ResourcesYAML); len(documents) > 0 {
		immutableMaster, err := immutable.IsImmutableMaster(ctx, bctx.metaConfig)
		if err != nil {
			return err
		}
		if !immutableMaster {
			return fmt.Errorf("the resources carry %d NodeConfig document(s), which describe immutable machines, "+
				"and the master NodeGroup is not immutable: add systemType: DeckhouseEngine to it, or drop the documents", len(documents))
		}
		bctx.metaConfig.ResourcesYAML = rest
	}
	if bctx.metaConfig.ResourcesYAML == "" {
		return nil
	}

	parsedResources, err := template.ParseResourcesContent(ctx, bctx.metaConfig.ResourcesYAML, bctx.resourcesTemplateData)
	if err != nil {
		return err
	}

	before, modules, provider, after := splitResourcesOnPreAndPostDeckhouseInstall(
		ctx, parsedResources, nodesComeFromResources(bctx.metaConfig), bctx.metaConfig.ProviderName,
	)

	applyMasterNodeGroupDefaults(provider)

	bctx.resourcesToCreateBefore = before
	bctx.resourcesToCreateModules = modules
	bctx.resourcesToCreateProvider = provider
	bctx.resourcesToCreateAfter = after

	return nil
}

// bootstrapWaitForSSHOnMaster waits until the master answers SSH, which is what InstallKubernetes
// then runs the bashible bundle over. A bootstrap with no connection hosts skips it: a static
// cluster bootstrapped on the machine dhctl runs on has no master to wait for.
func (b *ClusterBootstrapper) bootstrapWaitForSSHOnMaster(ctx context.Context, _ *bootstrapContext) error {
	if !b.SSHProviderInitializer.CheckHosts(ctx) {
		return nil
	}

	sshProvider, err := b.SSHProviderInitializer.GetSSHProvider(ctx)
	if err != nil {
		return err
	}

	sshClient, err := sshProvider.Client(ctx)
	if err != nil {
		return err
	}

	if err := WaitForSSHConnectionOnMaster(ctx, sshClient); err != nil {
		return fmt.Errorf("failed to wait for SSH connection on master: %w", err)
	}

	return nil
}

// saveStaticConnectionToCache records the connection a static bootstrap was given, which is the only
// record of it there is: nothing on a static cluster discovers master hosts the way the cloud flow
// does, so abort has nowhere else to learn which hosts this bootstrap touched. Every host goes in,
// not just the first one - the ones left out keep a half-installed control plane running and never
// get cleaned up. A failed write is returned rather than logged for the same reason.
//
// Guarded by the length of the host slice and not by CheckHosts: CheckHosts is also true when the
// hosts were found in the state cache and never landed in the connection config
// (providerinitializer lateHosts). There is nothing to record in that case anyway - the cache is
// where this writes to.
func saveStaticConnectionToCache(ctx context.Context, stateCache state.Cache, connectionConfig *sshconfig.ConnectionConfig) error {
	if connectionConfig == nil || len(connectionConfig.Hosts) == 0 {
		return nil
	}

	if connectionConfig.Config.BastionHost != "" {
		if err := SaveBastionHostToCache(ctx, stateCache, connectionConfig.Config.BastionHost); err != nil {
			return fmt.Errorf("save bastion host to cache: %w", err)
		}
	}

	hosts := make(map[string]string, len(connectionConfig.Hosts))

	for i, host := range connectionConfig.Hosts {
		name := fmt.Sprintf("master-%d", i)
		if i == 0 {
			name = "first-master"
		}

		hosts[name] = host.Host
	}

	if err := state.SaveMasterHosts(ctx, stateCache, hosts); err != nil {
		return fmt.Errorf("save master hosts to cache: %w", err)
	}

	return nil
}

// bashibleNodeInterface picks the node the bundle is executed on, without the silent fall back to
// the local one.
//
// helper.GetNodeInterface returns the local node interface whenever the SSH provider cannot be
// built, which is correct only where local execution was actually asked for: a static cluster with
// no connection hosts, bootstrapped on the machine dhctl runs on after the confirmation in
// Preparation. Everywhere else that fallback installs the whole Kubernetes bundle inside the
// installer container instead of on the master, and reports it as a successful bootstrap. The gate
// is here rather than in the helper because every other call site of the helper is a preflight
// check, where running locally produces a check result, not a cluster built in the wrong place.
func (b *ClusterBootstrapper) bashibleNodeInterface(ctx context.Context, bctx *bootstrapContext) (libcon.Interface, error) {
	if isCloudCluster(bctx) || b.SSHProviderInitializer.CheckHosts(ctx) {
		if _, err := b.SSHProviderInitializer.GetSSHProvider(ctx); err != nil {
			return nil, fmt.Errorf("get ssh provider: %w", err)
		}
	}

	return helper.GetNodeInterface(ctx, b.SSHProviderInitializer, b.SSHProviderInitializer.GetSettings())
}

func (b *ClusterBootstrapper) bootstrapKubernetes(ctx context.Context, bctx *bootstrapContext) error {
	// An immutable node installs Kubernetes from the payload it booted with, so
	// there is nothing to push: dhctl only waits for its API server and builds
	// a client for the phases that follow.
	if bctx.immutable != nil {
		return b.connectToImmutableMaster(ctx, bctx)
	}

	ctx, bashibleBundleSpan := telemetry.StartSpan(ctx, "ClusterBootstrapper.Bootstrap.BashibleBundle")
	defer bashibleBundleSpan.End()

	nodeInterface, err := b.bashibleNodeInterface(ctx, bctx)
	if err != nil {
		return fmt.Errorf("Could not get NodeInterface: %w", err)
	}

	// Taking the method value below dereferences the interface, so a nil one panics here rather
	// than reaching the guard in BashiblePipelineParams.Validate that exists for exactly this.
	pec := b.PhasedExecutionContext
	if pec == nil {
		return fmt.Errorf("Internal error: ClusterBootstrapper PhasedExecutionContext is nil")
	}

	if bctx.staticMasters != nil {
		if err := state.RecordTouchedStaticHost(ctx, bctx.stateCache, bctx.staticMasters.firstMasterHost); err != nil {
			return fmt.Errorf("record touched first static master in state cache: %w", err)
		}
	}

	err = RunBashiblePipeline(ctx, &BashiblePipelineParams{
		Node:             nodeInterface,
		NodeIP:           bctx.nodeIP,
		DevicePath:       bctx.devicePath,
		MetaConfig:       bctx.metaConfig,
		CommanderMode:    b.CommanderMode,
		GlobalOpts:       &b.Options.Global,
		CompleteSubPhase: pec.CompleteSubPhase,
	})

	if err != nil {
		return err
	}

	bashibleBundleSpan.End()

	return nil
}

func (b *ClusterBootstrapper) bootstrapDeckhouse(ctx context.Context, bctx *bootstrapContext) error {
	ctx, installDeckhouseSpan := telemetry.StartSpan(ctx, "ClusterBootstrapper.Bootstrap.InstallDeckhouse")
	defer installDeckhouseSpan.End()

	kubeCl, err := b.KubeProvider.Client(ctx)
	if err != nil {
		return err
	}

	b.PhasedExecutionContext.CompleteSubPhase(ctx, phases.InstallDeckhouseSubPhaseConnect)

	// An immutable master runs no bashible, so the step that uploads the registry PKI on every
	// other cluster never runs, and the installation below reads that secret back.
	if bctx.immutable != nil {
		if err := registry_config.EnsureInitSecret(ctx, kubeCl); err != nil {
			return err
		}
	}

	installParams := InstallDeckhouseParams{
		BeforeDeckhouseTask: func() error {
			return createResources(
				ctx,
				&client.KubernetesClient{KubeClient: kubeCl},
				bctx.resourcesToCreateBefore,
				nil,
				true,
				b.Options.Bootstrap.ResourcesTimeout,
			)
		},
		AfterManifestsTask: func() error {
			return createResources(
				ctx,
				&client.KubernetesClient{KubeClient: kubeCl},
				bctx.resourcesToCreateModules,
				nil,
				true,
				b.Options.Bootstrap.ResourcesTimeout,
			)
		},
		DeckhouseTimeout: b.Options.Bootstrap.DeckhouseTimeout,
	}

	// With the node interface attached, because installing Deckhouse is where the store on the first
	// master is handed over to the cluster, and that is done by running commands on that node.
	//
	// Constructing the client with only KubeClient set — which is what every call here used to do —
	// left NodeInterface nil, and the handover skipped both of its steps without saying so.
	nodeInterface, err := helper.GetNodeInterface(ctx, b.SSHProviderInitializer, b.SSHProviderInitializer.GetSettings())
	if err != nil {
		return fmt.Errorf("Could not get NodeInterface: %w", err)
	}

	installDeckhouseResult, err := InstallDeckhouse(
		ctx,
		(&client.KubernetesClient{KubeClient: kubeCl}).WithNodeInterface(nodeInterface),
		bctx.deckhouseInstallConfig,
		installParams,
	)
	if err != nil {
		return err
	}
	bctx.installDeckhouseResult = installDeckhouseResult

	// Preparation mints no UUID for a cluster dhctl did not create, so the cache holds none, and
	// commander.ParseMetaConfig reads exactly this key on every later operation. InstallDeckhouse
	// has just settled the real one against kube-system/d8-cluster-uuid, which is the earliest
	// point a value here is the cluster's own rather than whatever the run arrived carrying.
	if !bctx.metaConfig.HasClusterConfiguration() {
		if err := bctx.stateCache.Save(ctx, "uuid", []byte(bctx.deckhouseInstallConfig.UUID)); err != nil {
			return fmt.Errorf("save cluster uuid to the state cache: %w", err)
		}
	}

	b.PhasedExecutionContext.CompleteSubPhase(ctx, phases.InstallDeckhouseSubPhaseInstall)

	// Paired with the gate on the sub-phase: announcing a wait that cannot happen is what the
	// second axis is for, and completing a sub-phase the tree does not declare warns instead.
	if !bctx.metaConfig.HasClusterConfiguration() {
		return nil
	}

	if err := WaitForFirstMasterNodeBecomeReady(ctx, &client.KubernetesClient{KubeClient: kubeCl}); err != nil {
		return err
	}

	b.PhasedExecutionContext.CompleteSubPhase(ctx, phases.InstallDeckhouseSubPhaseWait)

	return nil
}

// bootstrapAdditionalNodes creates the remaining masters and the cloud-permanent nodes. The
// cluster-type check that used to wrap it is now the includeIf on its node: a static cluster of
// classic nodes does not reach this function at all.
func (b *ClusterBootstrapper) bootstrapAdditionalNodes(ctx context.Context, bctx *bootstrapContext) error {
	ctx, additionalNodesSpan := telemetry.StartSpan(ctx, "ClusterBootstrapper.Bootstrap.AdditionalNodes")
	defer additionalNodesSpan.End()

	kubeCl, err := b.KubeProvider.Client(ctx)
	if err != nil {
		return err
	}

	// On a static cluster the machines exist already; only their configuration has to be
	// delivered, and there is no infrastructure below to create anything from. It is this node
	// and not the wait after it because a joining master needs a token only a running cluster
	// can issue, and because a skipped wait must not drop the machines nobody configured yet.
	if isStaticImmutableCluster(bctx) {
		if err := b.bootstrapImmutableAdditionalMasters(ctx, bctx, &client.KubernetesClient{KubeClient: kubeCl}); err != nil {
			return err
		}

		b.PhasedExecutionContext.CompleteSubPhase(ctx, phases.InstallAdditionalMastersAndStaticNodesSubPhaseAdditionalMasters)

		return nil
	}

	if bctx.hasAdditionalStaticMasters() {
		if err := b.bootstrapStaticAdditionalMasters(ctx, bctx, &client.KubernetesClient{KubeClient: kubeCl}); err != nil {
			return err
		}

		b.PhasedExecutionContext.CompleteSubPhase(ctx, phases.InstallAdditionalMastersAndStaticNodesSubPhaseAdditionalMasters)

		return nil
	}

	if err := b.createProviderResources(ctx, bctx, &client.KubernetesClient{KubeClient: kubeCl}); err != nil {
		return err
	}

	inClusterLock := func(action func() error) error {
		if b.CommanderMode {
			return action()
		}

		return lock.NewInLockLocalRunner(
			ctx,
			kubernetes.NewSimpleKubeClientGetter(&client.KubernetesClient{KubeClient: kubeCl}),
			"local-bootstraper",
			b.Options.SSH.User,
		).Run(ctx, action)
	}

	// A machine of an immutable group boots from a document rendered for it, carried in by
	// the provider: in a cloud it has no customization and no address yet. Whether a group
	// boots this way is its own systemType, never the master's: see payloadBuilderFor.
	buildNodePayload := func(ctx context.Context, kubeCl *client.KubernetesClient, nodeGroupName, nodeName string) (string, error) {
		payload, _, err := immutable.BuildJoinPayloadFromCluster(ctx, kubeCl, bctx.metaConfig, nodeName, nil, nil, "", nodeGroupName)
		return payload, err
	}

	// An immutable master boots from a payload rendered per node, and it is tracked by no SSH
	// address: converge builds its session from that cache and an unreachable host stalls it.
	var buildPayload masterPayloadBuilder
	if bctx.immutable != nil {
		buildPayload = func(ctx context.Context, kubeCl *client.KubernetesClient, metaConfig *config.MetaConfig, nodeName string) (string, error) {
			payload, _, err := immutable.BuildJoinPayloadFromCluster(ctx, kubeCl, metaConfig, nodeName, nil, nil, "", global.MasterNodeGroupName)
			return payload, err
		}
	}

	return inClusterLock(func() error {
		return bootstrapAdditionalNodesForCloudCluster(
			ctx,
			&client.KubernetesClient{KubeClient: kubeCl},
			bctx.metaConfig,
			bctx.masterAddressesForSSH,
			b.InfrastructureContext,
			&b.Options.Global,
			b.PhasedExecutionContext,
			buildPayload,
			buildNodePayload,
		)
	})
}

// bootstrapWaitControlPlaneManager waits for control-plane-manager to become ready on every
// master. It is a node of its own rather than the tail of bootstrapAdditionalNodes because it runs
// on every cluster dhctl builds a control plane for, while that node builds nodes: as a sub-phase
// it was completed on static clusters against a phase that had never started.
func (b *ClusterBootstrapper) bootstrapWaitControlPlaneManager(ctx context.Context, _ *bootstrapContext) error {
	kubeCl, err := b.KubeProvider.Client(ctx)
	if err != nil {
		return err
	}

	return controlplane.
		NewManagerReadinessChecker(kubernetes.NewSimpleKubeClientGetter(&client.KubernetesClient{KubeClient: kubeCl})).
		IsReadyAll(ctx)
}

// createProviderResources puts the CloudPermanent NodeGroups and the instance
// classes they reference in the cluster before dhctl builds any node from them.
// Converge later reads the node count back from those same objects.
func (b *ClusterBootstrapper) createProviderResources(ctx context.Context, bctx *bootstrapContext, kubeCl *client.KubernetesClient) error {
	return createResources(
		ctx,
		kubeCl,
		bctx.resourcesToCreateProvider,
		nil,
		true,
		b.Options.Bootstrap.ResourcesTimeout,
	)
}

func (b *ClusterBootstrapper) bootstrapCreateResources(ctx context.Context, bctx *bootstrapContext) error {
	kubeCl, err := b.KubeProvider.Client(ctx)
	if err != nil {
		return err
	}

	err = createResources(
		ctx,
		&client.KubernetesClient{KubeClient: kubeCl},
		bctx.resourcesToCreateAfter,
		bctx.installDeckhouseResult,
		false,
		b.Options.Bootstrap.ResourcesTimeout,
	)
	if err != nil {
		return err
	}

	return nil
}
func (b *ClusterBootstrapper) bootstrapPostBootstrap(ctx context.Context, bctx *bootstrapContext) error {
	if bctx.immutable != nil {
		return nil
	}

	if b.SSHProviderInitializer.CheckHosts(ctx) && b.Options.Bootstrap.PostBootstrapScriptPath != "" {
		ctx, postBootstrapSpan := telemetry.StartSpan(ctx, "ClusterBootstrapper.Bootstrap.PostBootstrap")
		defer postBootstrapSpan.End()

		postScriptExecutor := NewPostBootstrapScriptExecutor(b.SSHProviderInitializer, b.Options.Bootstrap.PostBootstrapScriptPath, bctx.bootstrapState).
			WithTimeout(b.Options.Bootstrap.PostBootstrapScriptTimeout)

		if err := postScriptExecutor.Execute(ctx); err != nil {
			return err
		}
	}

	return nil
}

func (b *ClusterBootstrapper) bootstrapFinalize(ctx context.Context, bctx *bootstrapContext) error {
	kubeCl, err := b.KubeProvider.Client(ctx)
	if err != nil {
		return err
	}

	if err := RunPostInstallTasks(ctx, &client.KubernetesClient{KubeClient: kubeCl}, bctx.installDeckhouseResult); err != nil {
		return err
	}

	b.printCollectedKubeconfig(ctx, bctx)

	if !b.DisableBootstrapClearCache {
		_ = dhlog.RunProcess(ctx, dhlog.FromContext(ctx), "Clear cache", func(ctx context.Context) error {
			ctx, span := telemetry.StartSpan(ctx, "ClusterBootstrapper.Bootstrap.ClearCache")
			defer span.End()

			cache.Global().CleanWithExceptions(
				ctx,
				state.MasterHostsCacheKey,
				BastionHostCacheKey,
				PostBootstrapResultCacheKey,
			)
			dhlog.FromContext(ctx).WarnContext(ctx, `Next run of "dhctl bootstrap" will create a new Kubernetes cluster.`)

			return nil
		})
	}

	dhlog.FromContext(ctx).InfoContext(ctx, "Deckhouse cluster created successfully!", dhlog.ShowInCompacted())

	if bctx.metaConfig.ClusterType == config.CloudClusterType && bctx.immutable == nil {
		_ = dhlog.RunProcess(ctx, dhlog.FromContext(ctx), "Kubernetes Master Node addresses for SSH", func(ctx context.Context) error {
			ctx, span := telemetry.StartSpan(ctx, "ClusterBootstrapper.Bootstrap.KubernetesMasterNodeAddressesForSSH")
			defer span.End()

			sshProvider, err := b.SSHProviderInitializer.GetSSHProvider(ctx)
			if err != nil {
				return err
			}

			sshClient, err := sshProvider.Client(ctx)
			if err != nil {
				return err
			}
			for nodeName, address := range bctx.masterAddressesForSSH {
				fakeSession := sshClient.Session().Copy()
				fakeSession.SetAvailableHosts([]session.Host{{Host: address, Name: nodeName}})
				dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf("%s | %s", nodeName, fakeSession.String()), dhlog.ShowInCompacted())
			}

			return nil
		})
	}

	return nil
}

func (b *ClusterBootstrapper) GetLastState() phases.DhctlState {
	if b.lastState != nil {
		return b.lastState
	}

	return b.PhasedExecutionContext.GetLastState()
}

func printBanner(ctx context.Context) {
	dhlog.PrintBanner(ctx)
}

// generateClusterUUID returns the UUID dhctl owns for this bootstrap, minting one on the first run
// and reusing the cached one on every next. A cluster whose control plane dhctl did not create
// gets none - see resolveClusterUUID, which owns that rule.
func generateClusterUUID(ctx context.Context, stateCache state.Cache, m *config.MetaConfig) (string, error) {
	if !m.HasClusterConfiguration() {
		return "", nil
	}

	var clusterUUID string

	return clusterUUID, dhlog.RunProcess(ctx, dhlog.FromContext(ctx), "Cluster UUID", func(ctx context.Context) error {
		ok, err := stateCache.InCache(ctx, "uuid")
		if err != nil {
			return err
		}

		if !ok {
			genClusterUUID, err := uuid.NewRandom()
			if err != nil {
				return fmt.Errorf("can't create cluster UUID: %w", err)
			}

			clusterUUID = genClusterUUID.String()
			err = stateCache.Save(ctx, "uuid", []byte(clusterUUID))
			if err != nil {
				return err
			}
			dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf("Generated cluster UUID: %s", clusterUUID))
		} else {
			clusterUUIDBytes, err := stateCache.Load(ctx, "uuid")
			if err != nil {
				return err
			}
			clusterUUID = string(clusterUUIDBytes)
			dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf("Cluster UUID from cache: %s", clusterUUID))
		}
		return nil
	})
}

func bootstrapAdditionalNodesForCloudCluster(
	ctx context.Context,
	kubeCl *client.KubernetesClient,
	metaConfig *config.MetaConfig,
	masterAddressesForSSH map[string]string,
	infrastructureContext *infrastructure.Context,
	globalOptions *options.GlobalOptions,
	pec phases.DefaultPhasedExecutionContext,
	buildMasterPayload masterPayloadBuilder,
	buildNodePayload operations.ImmutablePayloadBuilder,
) error {
	ctx, span := telemetry.StartSpan(ctx, "ClusterBootstrapper.Bootstrap.AdditionalNodesForCloudCluster")
	defer span.End()

	// Machines this node builds cannot boot without registry-packages-proxy: rpp-get comes from
	// a master's bootstrap port, and that port is published by the module alone. A joining node
	// keeps asking until it answers, but a module that never comes up leaves it asking forever,
	// so the module is a precondition for building them.
	//
	// On the ordinary path the install phase has already waited for Deckhouse, and a critical
	// module's pods are up by the time that wait returns - this costs nothing there. It is here
	// for the path where that phase is skipped, which --skip-phase allows: nothing else stands
	// between a skipped install and the machines.
	//
	// It deliberately proves only that the module runs, not that a machine's subnet can reach
	// the port. Which of the two failed is a question for the node's own log; see
	// bb-rpp-get-report in lib.sh.tpl.
	if err := rpp.WaitForInClusterProxy(ctx, kubeCl.KubeClient); err != nil {
		return err
	}

	if err := BootstrapAdditionalMasterNodes(ctx, kubeCl, metaConfig, masterAddressesForSSH, infrastructureContext, cache.Global(), globalOptions, buildMasterPayload); err != nil {
		return err
	}

	terraNodeGroups := metaConfig.GetTerraNodeGroups()
	bootstrapAdditionalTerraNodeGroups := BootstrapTerraNodes
	if operations.IsSequentialNodesBootstrap(metaConfig) {
		bootstrapAdditionalTerraNodeGroups = operations.BootstrapSequentialTerraNodes
	}

	pec.CompleteSubPhase(ctx, phases.InstallAdditionalMastersAndStaticNodesSubPhaseAdditionalMasters)

	if err := bootstrapAdditionalTerraNodeGroups(ctx, kubeCl, metaConfig, terraNodeGroups, infrastructureContext, globalOptions, buildNodePayload); err != nil {
		return err
	}

	return dhlog.RunProcess(ctx, dhlog.FromContext(ctx), "Waiting for node groups to become ready", func(ctx context.Context) error {
		ctx, span := telemetry.StartSpan(ctx, "ClusterBootstrapper.Bootstrap.AdditionalNodesForCloudCluster.WaitForNodesBecomeReady")
		defer span.End()

		ngs := map[string]int{"master": metaConfig.MasterNodeGroupSpec.Replicas}
		for _, ng := range terraNodeGroups {
			if ng.Replicas > 0 {
				ngs[ng.Name] = ng.Replicas
			}
		}
		if err := entity.WaitForNodesBecomeReady(ctx, kubeCl, ngs); err != nil {
			return err
		}

		pec.CompleteSubPhase(ctx, phases.InstallAdditionalMastersAndStaticNodeSubPhaseStaticNodes)

		return nil
	})
}

// nodesComeFromResources reports whether dhctl builds this cluster's cloud nodes
// from the user's resources. Only the ModuleConfig flow does: a static cluster
// builds no cloud nodes, a legacy one builds them from ProviderClusterConfiguration.
func nodesComeFromResources(metaConfig *config.MetaConfig) bool {
	return metaConfig.ClusterType == config.CloudClusterType && !metaConfig.HasLegacyProviderConfig()
}

// The module queue is separate from the node queue because the two are applied at different
// moments: the modules while the controller is still starting, the nodes once it is Ready. Joined,
// the provider module stayed behind the readiness wait its own cloud-controller-manager clears.
func splitResourcesOnPreAndPostDeckhouseInstall(ctx context.Context, resourcesToCreate template.Resources, nodesFromResources bool, providerName string) (template.Resources, template.Resources, template.Resources, template.Resources) {
	before := make(template.Resources, 0, len(resourcesToCreate))
	modules := make(template.Resources, 0)
	provider := make(template.Resources, 0, len(resourcesToCreate))
	after := make(template.Resources, 0, len(resourcesToCreate))

	providerModule := config.CloudProviderModuleName(providerName)

	for _, resource := range resourcesToCreate {
		annotations := resource.Object.GetAnnotations()
		hasBeforeAnnotation := annotations != nil && annotations["dhctl.deckhouse.io/bootstrap-resource-place"] == "before-deckhouse"

		if hasBeforeAnnotation || isCloudProviderCredentialSecret(resource) {
			dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Add resource %s - %s to before queue", resource.String(), resource.Object.GetName()))
			before = append(before, resource)
			continue
		}

		if isModuleQueueDocument(resource, providerModule) {
			dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Add resource %s - %s to module queue", resource.String(), resource.Object.GetName()))
			modules = append(modules, resource)

			continue
		}

		if nodesFromResources && isProviderNodeResource(resource) {
			dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Add resource %s - %s to provider queue", resource.String(), resource.Object.GetName()))
			provider = append(provider, resource)
			continue
		}

		dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Add resource %s - %s to after queue", resource.String(), resource.Object.GetName()))
		after = append(after, resource)
	}

	before = prependMissingNamespaces(before)

	slices.SortStableFunc(modules, func(a, b *template.Resource) int {
		return moduleApplyOrder(a) - moduleApplyOrder(b)
	})

	return before, modules, provider, after
}

// A ModuleSource is an address and a ModulePullOverride pins a tag; neither enables a module, so
// both travel early unconditionally, which also puts them ahead of any ModuleConfig naming them.
// Enabling is what has to wait, and only this cluster's provider module cannot: it ships the
// cloud-controller-manager that clears node.cloudprovider.kubernetes.io/uninitialized, and a
// ModuleConfig reaching these documents at all means the image does not carry that module.
func isModuleQueueDocument(resource *template.Resource, providerModule string) bool {
	if resource.GVK.Group != config.ModuleConfigGroup {
		return false
	}

	switch resource.GVK.Kind {
	case config.ModuleSourceKind, config.ModulePullOverrideKind:
		return true
	case config.ModuleConfigKind:
		return resource.Object.GetName() == providerModule
	}

	return false
}

// The order the controllers consume these in: scanning the source creates the Module the override
// controller looks up, and the release controller skips a module that already has an override, so
// an override applied last gets the channel build deployed first and then replaced.
func moduleApplyOrder(resource *template.Resource) int {
	switch resource.GVK.Kind {
	case config.ModuleSourceKind:
		return 0
	case config.ModulePullOverrideKind:
		return 1
	default:
		return 2
	}
}

// isProviderNodeResource reports the objects dhctl builds cloud nodes from. They
// describe what is about to be built, so they reach the cluster before the build
// rather than with the rest of the user's resources once it is over.
func isProviderNodeResource(resource *template.Resource) bool {
	if resource.GVK.Group != "deckhouse.io" {
		return false
	}
	if strings.HasSuffix(resource.GVK.Kind, "InstanceClass") {
		return true
	}
	return resource.GVK.Kind == "NodeGroup" && config.IsCloudPermanentNodeGroup(resource.Object.Object)
}

// applyMasterNodeGroupDefaults fills in the control-plane defaults that
// node-manager's CreateIfNotExists hook never corrects once dhctl has already
// written the object. Absent keys only: what the user set stays.
func applyMasterNodeGroupDefaults(resources template.Resources) {
	for _, resource := range resources {
		if resource.GVK.Kind != "NodeGroup" || resource.GVK.Group != "deckhouse.io" {
			continue
		}
		if resource.Object.GetName() != global.MasterNodeGroupName {
			continue
		}

		if _, found, _ := unstructured.NestedString(resource.Object.Object, "spec", "disruptions", "approvalMode"); !found {
			_ = unstructured.SetNestedField(resource.Object.Object, "Manual", "spec", "disruptions", "approvalMode")
		}

		// NestedMap preserves non-string label values instead of NestedStringMap's
		// all-or-nothing error, so a stray non-string label doesn't get wiped below.
		if labels, _, err := unstructured.NestedMap(resource.Object.Object, "spec", "nodeTemplate", "labels"); err == nil {
			if labels == nil {
				labels = map[string]interface{}{}
			}
			for _, key := range []string{"node-role.kubernetes.io/control-plane", "node-role.kubernetes.io/master"} {
				if _, ok := labels[key]; !ok {
					labels[key] = ""
				}
			}
			_ = unstructured.SetNestedMap(resource.Object.Object, labels, "spec", "nodeTemplate", "labels")
		}

		if _, found, _ := unstructured.NestedFieldNoCopy(resource.Object.Object, "spec", "nodeTemplate", "taints"); !found {
			_ = unstructured.SetNestedSlice(resource.Object.Object, []any{map[string]any{
				"key":    "node-role.kubernetes.io/control-plane",
				"effect": "NoSchedule",
			}}, "spec", "nodeTemplate", "taints")
		}
	}
}

// isCloudProviderCredentialSecret returns true for Secret resources carrying
// the cloud-provider.deckhouse.io/credentials type. Such Secrets must reach
// the cluster before the cloud-provider-<name> module rolls out, otherwise the
// module's credentials hook sees an empty snapshot and the cloud-controller
// boots with empty credentials.
func isCloudProviderCredentialSecret(resource *template.Resource) bool {
	if resource.GVK.GroupKind() != (schema.GroupKind{Group: "", Kind: "Secret"}) {
		return false
	}
	secretType, _, _ := unstructured.NestedString(resource.Object.Object, "type")
	return secretType == validatev1.CredentialsSecretType
}

// prependMissingNamespaces inserts a minimal Namespace stub for every distinct
// namespace referenced by the given resources, unless a Namespace with that
// name is already present in the slice. The cloud-provider-<name> module owns
// the namespace via its helm chart; the stub created here gets enriched with
// labels via merge-patch when the module rolls out.
func prependMissingNamespaces(resources template.Resources) template.Resources {
	needed := make(map[string]struct{})
	present := make(map[string]struct{})
	for _, r := range resources {
		if r.GVK.GroupKind() == (schema.GroupKind{Group: "", Kind: "Namespace"}) {
			present[r.Object.GetName()] = struct{}{}
			continue
		}
		if ns := r.Object.GetNamespace(); ns != "" {
			needed[ns] = struct{}{}
		}
	}

	missing := make([]string, 0, len(needed))
	for ns := range needed {
		if _, ok := present[ns]; ok {
			continue
		}
		missing = append(missing, ns)
	}
	// Deterministic order: ranging a map yields a random namespace-stub order.
	sort.Strings(missing)

	stubs := make(template.Resources, 0, len(missing))
	for _, ns := range missing {
		stub := unstructured.Unstructured{}
		stub.SetAPIVersion("v1")
		stub.SetKind("Namespace")
		stub.SetName(ns)
		stubs = append(stubs, &template.Resource{
			GVK:    schema.FromAPIVersionAndKind("v1", "Namespace"),
			Object: stub,
		})
	}

	return append(stubs, resources...)
}

func createResources(
	ctx context.Context,
	kubeCl *client.KubernetesClient,
	resourcesToCreate template.Resources,
	result *InstallDeckhouseResult,
	skipChecks bool,
	timeout time.Duration,
) error {
	ctx, span := telemetry.StartSpan(ctx, "ClusterBootstrapper.Bootstrap.createResources")
	defer span.End()

	tasks := make([]actions.ModuleConfigTask, 0)
	if result != nil {
		dhlog.FromContext(ctx).WarnContext(
			ctx,
			"Core module deckhouse has been installed.\n"+
				"The resources provided by your configuration will now be applied.",
		)

		tasks = result.ManifestResult.WithResourcesMCTasks

		span.SetAttributes(otattribute.Int("tasks_count", len(tasks)))

		if len(resourcesToCreate) == 0 {
			for _, task := range tasks {
				loopParams := retry.NewEmptyParams(
					retry.WithName("%s", task.Title),
					retry.WithAttempts(300),
					retry.WithWait(1*time.Second),
					retry.WithWhitelist(actions.ErrManifestTaskTransient),
				)

				if err := retry.NewLoopWithParams(loopParams).RunContext(ctx, func() error {
					return task.Do(kubeCl)
				}); err != nil {
					return err
				}
			}

			return nil
		}
	}

	if len(resourcesToCreate) == 0 {
		return nil
	}

	span.SetAttributes(otattribute.Int("resources_count", len(resourcesToCreate)))

	return dhlog.RunProcess(ctx, dhlog.FromContext(ctx), "Create Resources", func(ctx context.Context) error {
		var err error
		checkers := make([]resources.Checker, 0)
		if !skipChecks {
			checkers, err = resources.GetCheckers(ctx, kubeCl, resourcesToCreate, nil)
			if err != nil {
				return err
			}
		}

		return resources.CreateResourcesLoop(ctx, kubeCl, resourcesToCreate, checkers, tasks, timeout)
	})
}
