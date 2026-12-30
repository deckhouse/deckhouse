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

package controller

import (
	gocontext "context"
	"fmt"

	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"

	"github.com/deckhouse/deckhouse/dhctl/pkg/global"
	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructure"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/actions/entity"
	"github.com/deckhouse/deckhouse/dhctl/pkg/operations"
	"github.com/deckhouse/deckhouse/dhctl/pkg/operations/converge/context"
	infrastructurestate "github.com/deckhouse/deckhouse/dhctl/pkg/state/infrastructure"
	"github.com/deckhouse/deckhouse/dhctl/pkg/util/tomb"
)

type CloudPermanentNodeGroupController struct {
	*NodeGroupController
}

func NewCloudPermanentNodeGroupController(controller *NodeGroupController) *CloudPermanentNodeGroupController {
	cloudPermanentNodeGroupController := &CloudPermanentNodeGroupController{NodeGroupController: controller}
	cloudPermanentNodeGroupController.layoutStep = infrastructure.StaticNodeStep
	cloudPermanentNodeGroupController.nodeGroup = cloudPermanentNodeGroupController

	return cloudPermanentNodeGroupController
}

func (c *CloudPermanentNodeGroupController) Run(ctx *context.Context) error {
	metaConfig, err := ctx.MetaConfig()
	if err != nil {
		return err
	}

	c.desiredReplicas = metaConfig.GetReplicasByNodeGroupName(c.name)

	return c.NodeGroupController.Run(ctx)
}

func (c *CloudPermanentNodeGroupController) addNodes(ctx *context.Context) error {
	metaConfig, err := ctx.MetaConfig()
	if err != nil {
		return err
	}

	count := len(c.state.State)
	index := 0

	var (
		nodesToWait        []string
		nodesIndexToCreate []int
	)

	for c.desiredReplicas > count {
		candidateName := fmt.Sprintf("%s-%s-%v", metaConfig.ClusterPrefix, c.name, index)
		if _, ok := c.state.State[candidateName]; !ok {
			nodesIndexToCreate = append(nodesIndexToCreate, index)
			count++
		}
		index++
	}

	kubeClient, err := ctx.KubeClientCtx(ctx.Ctx())
	if err != nil {
		return fmt.Errorf("Could not get kube client: %w", err)
	}

	err = dhlog.RunProcess(ctx.Ctx(), dhlog.FromContext(ctx.Ctx()), fmt.Sprintf("Pipelines %s for %s-%s-%v", c.layoutStep, metaConfig.ClusterPrefix, c.name, nodesIndexToCreate), func(pipelineCtx gocontext.Context) error {
		if operations.IsSequentialNodesBootstrap(metaConfig) {
			nodesToWait = make([]string, 0, len(nodesIndexToCreate))
			for _, nodeIndex := range nodesIndexToCreate {
				if err := operations.BootstrapAdditionalNode(
					pipelineCtx, kubeClient, metaConfig, nodeIndex, c.layoutStep, c.name, c.cloudConfig,
					ctx.InfrastructureContext(metaConfig), c.globalOptions, c.payloadBuilder(ctx),
				); err != nil {
					return err
				}

				nodesToWait = append(nodesToWait, operations.NodeName(metaConfig, c.name, nodeIndex))
			}

			return nil
		}

		var err error
		nodesToWait, err = operations.ParallelBootstrapAdditionalNodes(
			ctx.Ctx(),
			kubeClient,
			metaConfig,
			nodesIndexToCreate,
			c.layoutStep,
			c.name,
			c.cloudConfig,
			ctx.InfrastructureContext(metaConfig),
			false,
			c.globalOptions,
			c.payloadBuilder(ctx),
		)
		return err
	})
	if err != nil {
		return err
	}
	return entity.WaitForNodesListBecomeReady(ctx.Ctx(), kubeClient, nodesToWait, nil)
}

func (c *CloudPermanentNodeGroupController) beforeUpdateNodes(*context.Context) error {
	return nil
}

func (c *CloudPermanentNodeGroupController) updateNode(ctx *context.Context, nodeName string, nodeIndex int) error {
	metaConfig, err := ctx.MetaConfig()
	if err != nil {
		return err
	}

	// NOTE: In the commander mode nodes state should exist in the local state cache, no need to pass state explicitly.
	var nodeState []byte
	if !ctx.CommanderMode() {
		nodeState = c.state.State[nodeName]
	}

	kubeClient, err := ctx.KubeClientCtx(ctx.Ctx())
	if err != nil {
		return fmt.Errorf("Could not get kube client: %w", err)
	}

	nodeGroupName := c.name

	// Node group settings are only for the static node.
	nodeGroupSettingsFromConfig, err := metaConfig.FindTerraNodeGroup(ctx.Ctx(), c.name)
	if err != nil {
		return err
	}

	// The payload only reaches the machine when the VM is recreated: the cloud-init
	// secret is immutable and its name carries the plan's destructive hash. Building it
	// here means a recreated node joins with a live token and live apiservers.
	cloudConfig := c.cloudConfig
	if c.immutable {
		cloudConfig, err = immutableNodePayload(ctx, c.name, nodeName)
		if err != nil {
			return err
		}
	}

	nodeRunner, err := ctx.InfrastructureContext(metaConfig).GetConvergeNodeRunner(ctx.Ctx(), metaConfig, infrastructure.NodeRunnerOptions{
		NodeName:        nodeName,
		NodeGroupName:   c.name,
		NodeGroupStep:   c.layoutStep,
		NodeIndex:       nodeIndex,
		NodeState:       nodeState,
		NodeCloudConfig: cloudConfig,
		CommanderMode:   ctx.CommanderMode(),
		StateCache:      ctx.StateCache(),
		AdditionalStateSaverDestinations: []infrastructure.SaverDestination{
			infrastructurestate.NewNodeStateSaver(ctx, nodeName, nodeGroupName, nodeGroupSettingsFromConfig),
		},
		Hook: newHookForUpdatePipeline(ctx, nodeName),
	}, ctx.ChangesSettings().AutomaticSettings)
	if err != nil {
		return err
	}

	outputs, err := infrastructure.ApplyPipeline(ctx.Ctx(), nodeRunner, nodeName, c.globalOptions, infrastructure.OnlyState)
	if err != nil {
		dhlog.FromContext(ctx.Ctx()).ErrorContext(ctx.Ctx(), fmt.Sprintf("Infrastructure utility exited with an error:\n%s", err.Error()))
		return err
	}

	if tomb.IsInterrupted() {
		return global.ErrConvergeInterrupted
	}

	err = infrastructurestate.SaveNodeInfrastructureState(ctx.Ctx(), kubeClient, nodeName, c.name, outputs.InfrastructureState, nodeGroupSettingsFromConfig)
	if err != nil {
		return err
	}

	return entity.WaitForSingleNodeBecomeReady(ctx.Ctx(), kubeClient, nodeName)
}

func (c *CloudPermanentNodeGroupController) deleteNodes(
	ctx *context.Context,
	nodesToDeleteInfo []nodeToDeleteInfo,
) error {
	title := fmt.Sprintf(
		"Delete Nodes from NodeGroup %s (replicas: %v)",
		c.name,
		c.desiredReplicas,
	)

	return dhlog.RunProcess(
		ctx.Ctx(),
		dhlog.FromContext(ctx.Ctx()),
		title,
		func(gocontext.Context) error {
			return c.deleteRedundantNodes(
				ctx,
				c.state.Settings,
				nodesToDeleteInfo,
				func(nodeName string) infrastructure.InfraActionHook {
					return NewHookForDestroyPipeline(
						ctx,
						nodeName,
						ctx.CommanderMode(),
					)
				},
				nil,
			)
		},
	)
}

// payloadBuilder renders the document each machine of this group boots with, and nil
// for a group whose machines run the cloud config the cluster publishes for it.
func (c *CloudPermanentNodeGroupController) payloadBuilder(ctx *context.Context) operations.ImmutablePayloadBuilder {
	if !c.immutable {
		return nil
	}
	return NewImmutablePayloadBuilder(ctx)
}
