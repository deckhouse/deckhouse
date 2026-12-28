// Copyright 2024 Flant JSC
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

package converge

import (
	gocontext "context"
	"fmt"
	"strings"

	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	"github.com/google/uuid"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app/options"
	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
	"github.com/deckhouse/deckhouse/dhctl/pkg/global"
	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructure"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/actions/deckhouse"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/actions/manager"
	"github.com/deckhouse/deckhouse/dhctl/pkg/operations"
	"github.com/deckhouse/deckhouse/dhctl/pkg/operations/check"
	convergecontext "github.com/deckhouse/deckhouse/dhctl/pkg/operations/converge/context"
	"github.com/deckhouse/deckhouse/dhctl/pkg/operations/converge/controller"
	"github.com/deckhouse/deckhouse/dhctl/pkg/operations/converge/lock"
	"github.com/deckhouse/deckhouse/dhctl/pkg/operations/converge/utils"
	"github.com/deckhouse/deckhouse/dhctl/pkg/operations/phases"
	"github.com/deckhouse/deckhouse/dhctl/pkg/state"
	infrastructurestate "github.com/deckhouse/deckhouse/dhctl/pkg/state/infrastructure"
	"github.com/deckhouse/deckhouse/dhctl/pkg/util/input"
	"github.com/deckhouse/deckhouse/dhctl/pkg/util/tomb"
)

const (
	noNodesConfirmationMessage = `Cluster has no nodes created by infrastructure utility. Do you want to continue and create nodes?`
)

type runner struct {
	excludedNodes map[string]bool
	skipPhases    map[phases.OperationPhase]bool
	commanderUUID uuid.UUID

	lockRunner *lock.InLockRunner
	switcher   *convergecontext.KubeClientSwitcher
}

func newRunner(inLockRunner *lock.InLockRunner, switcher *convergecontext.KubeClientSwitcher) *runner {
	return &runner{
		excludedNodes: make(map[string]bool),
		skipPhases:    make(map[phases.OperationPhase]bool),

		lockRunner: inLockRunner,
		switcher:   switcher,
	}
}

func (r *runner) WithExcludedNodes(nodes []string) *runner {
	newMap := make(map[string]bool)
	for _, n := range nodes {
		if n == "" {
			continue
		}
		newMap[n] = true
	}

	r.excludedNodes = newMap
	return r
}

func (r *runner) WithCommanderUUID(id uuid.UUID) *runner {
	r.commanderUUID = id
	return r
}

func (r *runner) WithSkipPhases(phs []phases.OperationPhase) *runner {
	newMap := make(map[phases.OperationPhase]bool)
	for _, n := range phs {
		if n == "" {
			continue
		}
		newMap[n] = true
	}

	r.skipPhases = newMap
	return r
}

func (r *runner) isSkip(phase phases.OperationPhase) bool {
	_, ok := r.skipPhases[phase]
	return ok
}

func (r *runner) RunConverge(ctx *convergecontext.Context) error {
	if r.lockRunner != nil {
		err := r.lockRunner.Run(ctx.Ctx(), func() error {
			return r.converge(ctx)
		})
		if err != nil {
			return fmt.Errorf("failed to start lock runner: %w", err)
		}

		return nil
	}

	return r.converge(ctx)
}

func (r *runner) RunConvergeMigration(ctx *convergecontext.Context, checkHasTerraformStateBeforeMigration bool) error {
	if r.lockRunner != nil {
		err := r.lockRunner.Run(ctx.Ctx(), func() error {
			return r.convergeMigration(ctx, checkHasTerraformStateBeforeMigration)
		})
		if err != nil {
			return fmt.Errorf("failed to start lock runner: %w", err)
		}

		return nil
	}

	return r.convergeMigration(ctx, checkHasTerraformStateBeforeMigration)
}

func loadNodesState(ctx *convergecontext.Context) (map[string]state.NodeGroupInfrastructureState, error) {
	kubeCl, err := ctx.KubeClientCtx(ctx.Ctx())
	if err != nil {
		return nil, fmt.Errorf("Could not get kube client: %w", err)
	}
	// NOTE: Nodes state loaded from target kubernetes cluster in default dhctl-converge.
	// NOTE: In the commander mode nodes state should exist in the local state cache.
	if ctx.CommanderMode() {
		metaConfig, err := ctx.MetaConfig()
		if err != nil {
			return nil, nil
		}

		nodesState, err := check.LoadNodesStateForCommanderMode(ctx.Ctx(), ctx.StateCache(), metaConfig, kubeCl)
		if err != nil {
			return nil, fmt.Errorf("unable to load nodes state: %w", err)
		}

		return nodesState, nil
	}

	nodesState, err := infrastructurestate.GetNodesStateFromCluster(ctx.Ctx(), kubeCl)
	if err != nil {
		return nil, fmt.Errorf("infrastructure nodes state in Kubernetes cluster not found: %w", err)
	}

	return nodesState, nil
}

func populateNodesState(ctx *convergecontext.Context) (map[string]state.NodeGroupInfrastructureState, error) {
	var nodesState map[string]state.NodeGroupInfrastructureState
	err := dhlog.RunProcess(ctx.Ctx(), dhlog.FromContext(ctx.Ctx()), "Gather Nodes infrastructure state", func(gocontext.Context) error {
		var err error
		nodesState, err = loadNodesState(ctx)
		return err
	})
	if err != nil {
		return nil, err
	}

	return nodesState, nil
}

func (r *runner) migrateTerraNodes(ctx *convergecontext.Context, metaConfig *config.MetaConfig, nodesState map[string]state.NodeGroupInfrastructureState) error {
	if shouldStop, err := ctx.StarExecutionPhase(ctx.Ctx(), phases.AllNodesPhase, true); err != nil {
		return err
	} else if shouldStop {
		return nil
	}

	terraNodeGroups := metaConfig.GetTerraNodeGroups()

	desiredQuantity := metaConfig.MasterNodeGroupSpec.Replicas
	for _, group := range terraNodeGroups {
		desiredQuantity += group.Replicas
	}

	var nodeGroupsWithStateInCluster []string

	for _, group := range terraNodeGroups {
		// Skip if node group infrastructure state exists, we will update node group state below
		if _, ok := nodesState[group.Name]; ok {
			nodeGroupsWithStateInCluster = append(nodeGroupsWithStateInCluster, group.Name)
			continue
		}
	}

	for _, nodeGroupName := range utils.SortNodeGroupsStateKeys(nodesState, nodeGroupsWithStateInCluster) {
		ngState := nodesState[nodeGroupName]

		dhlog.FromContext(ctx.Ctx()).DebugContext(ctx.Ctx(), fmt.Sprintf("NodeGroup for converge %v", nodeGroupName))

		rr := controller.NewNodeGroupControllerRunner(nodeGroupName, ngState, r.excludedNodes, true, r.switcher.GetGlobalOptions())
		err := rr.Run(ctx)
		if err != nil {
			return err
		}
	}

	return ctx.CompleteExecutionPhase(ctx.Ctx(), nil)
}

func (r *runner) convergeTerraNodes(ctx *convergecontext.Context, metaConfig *config.MetaConfig, nodesState map[string]state.NodeGroupInfrastructureState) error {
	if shouldStop, err := ctx.StarExecutionPhase(ctx.Ctx(), phases.AllNodesPhase, true); err != nil {
		return err
	} else if shouldStop {
		return nil
	}

	terraNodeGroups := metaConfig.GetTerraNodeGroups()

	desiredQuantity := metaConfig.MasterNodeGroupSpec.Replicas
	for _, group := range terraNodeGroups {
		desiredQuantity += group.Replicas
	}

	// dhctl has nodes to create, and there are no nodes in the cluster.
	if len(nodesState) == 0 && desiredQuantity > 0 {
		confirmation := input.NewConfirmation().WithYesByDefault().WithMessage(noNodesConfirmationMessage)
		if !ctx.ChangesSettings().AutoApprove && !confirmation.Ask() {
			dhlog.FromContext(ctx.Ctx()).InfoContext(ctx.Ctx(), "Aborted")
			return nil
		}
	}

	var nodeGroupsWithStateInCluster []string
	var nodeGroupsWithoutStateInCluster []config.TerraNodeGroupSpec

	for _, group := range terraNodeGroups {
		// Skip if node group infrastructure state exists, we will update node group state below
		if _, ok := nodesState[group.Name]; ok {
			nodeGroupsWithStateInCluster = append(nodeGroupsWithStateInCluster, group.Name)
			continue
		}

		nodeGroupsWithoutStateInCluster = append(nodeGroupsWithoutStateInCluster, group)
	}

	dhlog.FromContext(ctx.Ctx()).DebugContext(ctx.Ctx(), fmt.Sprintf("NodeGroups for creating %v", nodeGroupsWithoutStateInCluster))

	bootstrapNewNodeGroups := operations.ParallelCreateNodeGroup
	if operations.IsSequentialNodesBootstrap(metaConfig) {
		bootstrapNewNodeGroups = operations.BootstrapSequentialTerraNodes
	}

	kubeCl, err := ctx.KubeClientCtx(ctx.Ctx())
	if err != nil {
		return fmt.Errorf("Could not get kube client: %w", err)
	}

	if err := bootstrapNewNodeGroups(
		ctx.Ctx(),
		kubeCl,
		metaConfig,
		nodeGroupsWithoutStateInCluster,
		ctx.InfrastructureContext(metaConfig),
		r.switcher.GetGlobalOptions(),
		// A group added after bootstrap has no state and is created here, while the same
		// group with state goes through the controller and gets this very builder. It
		// reaches only the groups whose systemType is DeckhouseEngine.
		controller.NewImmutablePayloadBuilder(ctx),
	); err != nil {
		return err
	}

	for _, nodeGroupName := range utils.SortNodeGroupsStateKeys(nodesState, nodeGroupsWithStateInCluster) {
		ngState := nodesState[nodeGroupName]

		dhlog.FromContext(ctx.Ctx()).DebugContext(ctx.Ctx(), strings.TrimRight(fmt.Sprintf("NodeGroup for converge %v", nodeGroupName), "\n"))

		rr := controller.NewNodeGroupControllerRunner(nodeGroupName, ngState, r.excludedNodes, false, r.switcher.GetGlobalOptions())
		err := rr.Run(ctx)
		if err != nil {
			return err
		}
	}

	return ctx.CompleteExecutionPhase(ctx.Ctx(), nil)
}

func (r *runner) convergeDeckhouseConfiguration(ctx *convergecontext.Context, commanderUUID uuid.UUID) error {
	metaConfig, err := ctx.MetaConfig()
	if err != nil {
		return err
	}

	if shouldStop, err := ctx.StarExecutionPhase(ctx.Ctx(), phases.InstallDeckhousePhase, false); err != nil {
		return err
	} else if shouldStop {
		return nil
	}

	kubeCl, err := ctx.KubeClientCtx(ctx.Ctx())
	if err != nil {
		return fmt.Errorf("Could not get kube client: %w", err)
	}

	if err := deckhouse.ConvergeDeckhouseConfigurationForCommander(ctx.Ctx(), kubeCl, commanderUUID, metaConfig); err != nil {
		return fmt.Errorf("unable to update deckhouse configuration: %w", err)
	}

	return ctx.CompleteExecutionPhase(ctx.Ctx(), nil)
}

func (r *runner) convergeMigration(ctx *convergecontext.Context, checkHasTerraformStateBeforeMigration bool) error {
	dhlog.FromContext(ctx.Ctx()).InfoContext(ctx.Ctx(), "Converge migration start")
	defer dhlog.FromContext(ctx.Ctx()).InfoContext(ctx.Ctx(), "Converge migration finished")

	metaConfig, err := ctx.MetaConfig()
	if err != nil {
		return err
	}

	providersGetter := ctx.ProviderGetter()
	if providersGetter == nil {
		return fmt.Errorf("Provider getter not set for converge migration")
	}

	provider, err := providersGetter(ctx.Ctx(), metaConfig)
	if err != nil {
		return err
	}

	if !provider.NeedToUseTofu() {
		dhlog.FromContext(ctx.Ctx()).InfoContext(ctx.Ctx(), fmt.Sprintf("Skipping migration. Provider %s does not support opentofu now", metaConfig.ProviderName))
		return nil
	}

	kubeCl, err := ctx.KubeClientCtx(ctx.Ctx())
	if err != nil {
		return fmt.Errorf("Could not get kube client: %w", err)
	}

	if checkHasTerraformStateBeforeMigration {
		// Decide from the stored states first: planning an already migrated cluster
		// can fail on its own and must not block the migrator.
		if !ctx.CommanderMode() {
			hasTerraformState, err := infrastructurestate.HasTerraformStateInCluster(ctx.Ctx(), kubeCl)
			if err != nil {
				return err
			}
			if !hasTerraformState {
				dhlog.FromContext(ctx.Ctx()).InfoContext(ctx.Ctx(), "Cluster does not have terraform state. Skipping migration")
				return nil
			}
		}

		stats, hasTerraFormState, err := check.CheckState(ctx.Ctx(), kubeCl, metaConfig, ctx.InfrastructureContext(metaConfig), check.CheckStateOptions{
			CommanderMode: ctx.CommanderMode(),
			StateCache:    ctx.StateCache(),
		},
			false,
			r.switcher.GetGlobalOptions(),
		)
		if err != nil {
			return err
		}

		if !hasTerraFormState {
			dhlog.FromContext(ctx.Ctx()).InfoContext(ctx.Ctx(), "Cluster does not have terraform state. Skipping migration")
			return nil
		}

		commanderError := ""
		if ctx.CommanderMode() {
			commanderError = " To migrate to opentofu, please " +
				"detach the cluster from commander, converge on the previous installer version manually, and attach the cluster to commander again. " +
				"See the complete guide in the D8NeedMigrateStateToOpenTofu alert"
		}

		if stats.Cluster.Status != check.OKStatus {
			return fmt.Errorf("Cluster state does not have an OK status.%s", commanderError)
		}

		for _, node := range stats.Node {
			if node.Status != check.OKStatus {
				return fmt.Errorf("Node %s state does not have an OK status.%s", node.Name, commanderError)
			}
		}
	}

	dhlog.FromContext(ctx.Ctx()).DebugContext(ctx.Ctx(), "Starting backup of infrastructure states")

	var commanderMode *infrastructurestate.TofuBackupCommanderMode
	if ctx.CommanderMode() {
		commanderMode = &infrastructurestate.TofuBackupCommanderMode{
			Cache:      ctx.StateCache(),
			MetaConfig: metaConfig,
		}
	}
	err = infrastructurestate.NewTofuMigrationStateBackuper(ctx.KubeProvider()).
		WithCommanderMode(commanderMode).
		BackupStates(ctx.Ctx())
	if err != nil {
		return err
	}

	dhlog.FromContext(ctx.Ctx()).DebugContext(ctx.Ctx(), "Finished backup of infrastructure states")

	if err := r.updateClusterState(ctx, metaConfig); err != nil {
		return err
	}

	nodesStates, err := populateNodesState(ctx)
	if err != nil {
		return err
	}

	if err := r.migrateTerraNodes(ctx, metaConfig, nodesStates); err != nil {
		return err
	}

	dhlog.FromContext(ctx.Ctx()).DebugContext(ctx.Ctx(), "Restarting infrastructure manager deployments")

	err = manager.RestartStateExporter(ctx.Ctx(), ctx.KubeProvider())
	if err != nil {
		return err
	}

	if !checkHasTerraformStateBeforeMigration {
		err = manager.RestartAutoConverger(ctx.Ctx(), ctx.KubeProvider())
		if err != nil {
			return err
		}
	} else {
		dhlog.FromContext(ctx.Ctx()).InfoContext(ctx.Ctx(), "Skipping restart of autoconverger")
	}

	dhlog.FromContext(ctx.Ctx()).DebugContext(ctx.Ctx(), "Restarting infrastructure manager deployments finished")

	return nil
}

func (r *runner) converge(ctx *convergecontext.Context) error {
	dhlog.FromContext(ctx.Ctx()).DebugContext(ctx.Ctx(), "Converge start")
	defer dhlog.FromContext(ctx.Ctx()).DebugContext(ctx.Ctx(), "Converge finished")

	metaConfig, err := ctx.MetaConfig()
	if err != nil {
		return err
	}

	skipInfrastructure := metaConfig.ClusterType == config.StaticClusterType

	if !skipInfrastructure && !r.isSkip(phases.BaseInfraPhase) {
		if err := r.updateClusterState(ctx, metaConfig); err != nil {
			return err
		}
	} else {
		dhlog.FromContext(ctx.Ctx()).InfoContext(ctx.Ctx(), "Skipping converge of base infrastructure")
	}

	kubeClientSwitched := false

	if !skipInfrastructure && !r.isSkip(phases.AllNodesPhase) {
		nodesStates, err := populateNodesState(ctx)
		if err != nil {
			return err
		}

		// An immutable control plane answers no sshd: there is no node user to create and
		// no master to rebuild the client through, and the node phases run against the
		// client converge already holds.
		immutableMasters, err := masterGroupIsImmutable(ctx.Ctx(), ctx)
		if err != nil {
			return err
		}

		if !immutableMasters {
			err = r.switcher.SwitchToNodeUser(ctx.Ctx(), nodesStates[global.MasterNodeGroupName].State)
			if err != nil {
				return err
			}
		}

		kubeClientSwitched = true

		if err := r.convergeTerraNodes(ctx, metaConfig, nodesStates); err != nil {
			return err
		}
	} else {
		dhlog.FromContext(ctx.Ctx()).InfoContext(ctx.Ctx(), "Skipping converge of nodes")
	}

	if !r.isSkip(phases.DeckhouseConfigurationPhase) {
		err = r.convergeDeckhouseConfiguration(ctx, r.commanderUUID)
		if err != nil {
			return err
		}
	} else {
		dhlog.FromContext(ctx.Ctx()).InfoContext(ctx.Ctx(), "Skipping converge of deckhouse configuration")
	}

	if kubeClientSwitched {
		return r.switcher.CleanupNodeUser()
	}

	return nil
}

func (r *runner) updateClusterState(ctx *convergecontext.Context, metaConfig *config.MetaConfig) error {
	if shouldStop, err := ctx.StarExecutionPhase(ctx.Ctx(), phases.BaseInfraPhase, true); err != nil {
		return err
	} else if shouldStop {
		return nil
	}

	kubeCl, err := ctx.KubeClientCtx(ctx.Ctx())
	if err != nil {
		return fmt.Errorf("Could not get kube client: %w", err)
	}

	err = dhlog.RunProcess(ctx.Ctx(), dhlog.FromContext(ctx.Ctx()), "Update Cluster infrastructure state", func(gocontext.Context) error {
		var clusterState []byte
		var err error
		// NOTE: Cluster state loaded from target kubernetes cluster in default dhctl-converge.
		// NOTE: In the commander mode cluster state should exist in the local state cache.
		if !ctx.CommanderMode() {
			clusterState, err = infrastructurestate.GetClusterStateFromCluster(ctx.Ctx(), kubeCl)
			if err != nil {
				return fmt.Errorf("infrastructure cluster state in Kubernetes cluster not found: %w", err)
			}
			if clusterState == nil {
				return fmt.Errorf("kubernetes cluster has no state")
			}
		}

		baseRunner, err := ctx.InfrastructureContext(metaConfig).GetConvergeBaseInfraRunner(ctx.Ctx(), metaConfig, infrastructure.BaseInfraRunnerOptions{
			StateCache:                       ctx.StateCache(),
			ClusterState:                     clusterState,
			AdditionalStateSaverDestinations: []infrastructure.SaverDestination{infrastructurestate.NewClusterStateSaver(ctx)},
		}, ctx.ChangesSettings().AutomaticSettings)
		if err != nil {
			return err
		}

		//nolint:contextcheck // ctx.Ctx() is the inherited converge operation context.
		outputs, err := infrastructure.ApplyPipeline(ctx.Ctx(), baseRunner, "Kubernetes cluster", r.switcher.GetGlobalOptions(),
			func(ctx gocontext.Context, runner infrastructure.RunnerInterface, globalOptions *options.GlobalOptions) (*infrastructure.PipelineOutputs, error) {
				return infrastructure.GetBaseInfraResultWithProviderBundle(ctx, runner, globalOptions, metaConfig.ProviderBundleDir)
			})
		if err != nil {
			return err
		}

		if tomb.IsInterrupted() {
			return global.ErrConvergeInterrupted
		}

		return infrastructurestate.SaveClusterInfrastructureState(ctx.Ctx(), kubeCl, metaConfig, outputs)
	})

	if err != nil {
		return err
	}

	return ctx.CompleteExecutionPhase(ctx.Ctx(), nil)
}
