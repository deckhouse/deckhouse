// Copyright 2021 Flant JSC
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

package operations

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"
	"sync"

	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	"github.com/hashicorp/go-multierror"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app/options"
	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
	"github.com/deckhouse/deckhouse/dhctl/pkg/global"
	"github.com/deckhouse/deckhouse/dhctl/pkg/immutable"
	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructure"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/actions/entity"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/client"
	"github.com/deckhouse/deckhouse/dhctl/pkg/state/cache"
	infrastructurestate "github.com/deckhouse/deckhouse/dhctl/pkg/state/infrastructure"
	"github.com/deckhouse/deckhouse/dhctl/pkg/util/tomb"
)

func IsSequentialNodesBootstrap(cfg *config.MetaConfig) bool {
	if os.Getenv("DHCTL_PARALLEL_CLOUD_PERMANENT_NODES_BOOTSTRAP") == "false" {
		return true
	}

	if cfg.InfraProvider != nil && cfg.InfraProvider.Spec.Cluster != nil &&
		cfg.InfraProvider.Spec.Cluster.NodeCreationPolicy != "" {
		return cfg.InfraProvider.Spec.Cluster.NodeCreationPolicy == v1alpha1.NodeCreationPolicySequential
	}

	// vcd doesn't support parallel creating nodes in same vapp
	// https://github.com/vmware/terraform-provider-vcd/issues/530
	return cfg.InfraProvider == nil && cfg.ProviderName == "vcd"
}

func NodeName(cfg *config.MetaConfig, nodeGroupName string, index int) string {
	return fmt.Sprintf("%s-%s-%d", cfg.ClusterPrefix, nodeGroupName, index)
}

// payloadBuilderFor returns the builder for one group: an immutable group boots
// with a document the installer renders, every other group with the cloud config
// the cluster publishes for it. The group alone decides; a caller that brings no
// builder to an immutable group would leave its machines in the installer for good.
func payloadBuilderFor(ng config.TerraNodeGroupSpec, build ImmutablePayloadBuilder) ImmutablePayloadBuilder {
	if !immutable.SystemTypeIsImmutable(ng.SystemType) {
		return nil
	}
	if build == nil {
		panic(fmt.Sprintf("no payload builder for the immutable node group %q", ng.Name))
	}
	return build
}

// groupCloudConfig is the cloud config the machines of the group boot with, and
// "" for an immutable group, whose machines each get one of their own: an
// immutable machine understands no bashible script, and asking the cluster for
// one waits out a timeout.
func groupCloudConfig(ctx context.Context, kubeCl *client.KubernetesClient, nodeGroupName string, build ImmutablePayloadBuilder) (string, error) {
	if build != nil {
		return "", nil
	}
	return entity.GetCloudConfig(ctx, kubernetes.NewSimpleKubeClientGetter(kubeCl), nodeGroupName, global.ShowDeckhouseLogs)
}

// ImmutablePayloadBuilder renders the document one machine of an immutable group
// boots with. The provider carries it in as the machine's cloud config, so it is
// built before the machine exists and asks for no address: the node expands the
// placeholder from its own. nil for a group that runs the cluster's bashible
// config.
type ImmutablePayloadBuilder func(ctx context.Context, kubeCl *client.KubernetesClient, nodeGroupName, nodeName string) (string, error)

// nodeCloudConfig is what this one machine boots with: the group's config, or
// the document rendered for this machine when the group is immutable.
func nodeCloudConfig(ctx context.Context, kubeCl *client.KubernetesClient, build ImmutablePayloadBuilder, nodeGroupName, nodeName, groupConfig string) (string, error) {
	if build == nil {
		return groupConfig, nil
	}
	return build(ctx, kubeCl, nodeGroupName, nodeName)
}

func BootstrapAdditionalNode(
	ctx context.Context,
	kubeCl *client.KubernetesClient,
	cfg *config.MetaConfig,
	index int,
	step infrastructure.Step,
	nodeGroupName, cloudConfig string,
	infrastructureContext *infrastructure.Context,
	globalOptions *options.GlobalOptions,
	build ImmutablePayloadBuilder,
) error {
	nodeName := NodeName(cfg, nodeGroupName, index)

	err := checkNodeResourceExistsInClusterDuringBootstrap(ctx, checkNodeParams{
		node: infrastructurestate.HasNodeStateInClusterParams{
			NodeGroup: nodeGroupName,
			Name:      nodeName,
		},

		kubeCl: kubeCl,
	})
	if err != nil {
		return err
	}

	nodeGroupSettings, err := cfg.FindTerraNodeGroup(ctx, nodeGroupName)
	if err != nil {
		return err
	}

	cloudConfig, err = nodeCloudConfig(ctx, kubeCl, build, nodeGroupName, nodeName, cloudConfig)
	if err != nil {
		return err
	}

	// TODO pass cache as argument or better refact func
	runner, err := infrastructureContext.GetBootstrapNodeRunner(ctx, cfg, cache.Global(), infrastructure.BootstrapNodeRunnerOptions{
		NodeName:        nodeName,
		NodeGroupStep:   step,
		NodeGroupName:   nodeGroupName,
		NodeIndex:       index,
		NodeCloudConfig: cloudConfig,
		AdditionalStateSaverDestinations: []infrastructure.SaverDestination{
			infrastructurestate.NewNodeStateSaver(kubernetes.NewSimpleKubeClientGetter(kubeCl), nodeName, nodeGroupName, nodeGroupSettings),
		},
	})
	if err != nil {
		return err
	}

	outputs, err := infrastructure.ApplyPipeline(ctx, runner, nodeName, globalOptions, infrastructure.OnlyState)
	if err != nil {
		return err
	}

	if tomb.IsInterrupted() {
		return global.ErrConvergeInterrupted
	}

	err = infrastructurestate.SaveNodeInfrastructureState(ctx, kubeCl, nodeName, nodeGroupName, outputs.InfrastructureState, nodeGroupSettings)
	if err != nil {
		return err
	}

	return nil
}

func BootstrapSequentialTerraNodes(
	ctx context.Context,
	kubeCl *client.KubernetesClient,
	metaConfig *config.MetaConfig,
	terraNodeGroups []config.TerraNodeGroupSpec,
	infrastructureContext *infrastructure.Context,
	globalOptions *options.GlobalOptions,
	build ImmutablePayloadBuilder,
) error {
	for _, ng := range terraNodeGroups {
		err := dhlog.RunProcess(ctx, dhlog.FromContext(ctx), fmt.Sprintf("Create %s NodeGroup", ng.Name), func(ctx context.Context) error {
			err := entity.CreateNodeGroup(ctx, kubeCl, ng.Name, metaConfig.NodeGroupManifest(ng))
			if err != nil {
				return err
			}

			buildNodePayload := payloadBuilderFor(ng, build)

			cloudConfig, err := groupCloudConfig(ctx, kubeCl, ng.Name, buildNodePayload)
			if err != nil {
				return err
			}

			for i := 0; i < ng.Replicas; i++ {
				err = BootstrapAdditionalNode(ctx, kubeCl, metaConfig, i, infrastructure.StaticNodeStep, ng.Name, cloudConfig, infrastructureContext, globalOptions, buildNodePayload)
				if err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func BootstrapAdditionalNodeForParallelRun(
	ctx context.Context,
	kubeCl *client.KubernetesClient,
	cfg *config.MetaConfig,
	index int,
	step infrastructure.Step,
	nodeGroupName, cloudConfig string,
	infrastructureContext *infrastructure.Context,
	globalOptions *options.GlobalOptions,
	build ImmutablePayloadBuilder,
) error {
	nodeName := NodeName(cfg, nodeGroupName, index)
	nodeGroupSettings, err := cfg.FindTerraNodeGroup(ctx, nodeGroupName)
	if err != nil {
		return err
	}

	cloudConfig, err = nodeCloudConfig(ctx, kubeCl, build, nodeGroupName, nodeName, cloudConfig)
	if err != nil {
		return err
	}

	// TODO pass cache as argument or better refact func
	runner, err := infrastructureContext.GetBootstrapNodeRunner(ctx, cfg, cache.Global(), infrastructure.BootstrapNodeRunnerOptions{
		NodeName:        nodeName,
		NodeGroupStep:   step,
		NodeGroupName:   nodeGroupName,
		NodeIndex:       index,
		NodeCloudConfig: cloudConfig,
		AdditionalStateSaverDestinations: []infrastructure.SaverDestination{
			infrastructurestate.NewNodeStateSaver(kubernetes.NewSimpleKubeClientGetter(kubeCl), nodeName, nodeGroupName, nodeGroupSettings),
		},
		// allow use state cache because in parallel run we cannot get correct output from user
		AllowUseStateCache: true,
	})
	if err != nil {
		return err
	}

	outputs, err := infrastructure.ApplyPipeline(ctx, runner, nodeName, globalOptions, infrastructure.OnlyState)
	if err != nil {
		return err
	}

	if tomb.IsInterrupted() {
		return global.ErrConvergeInterrupted
	}

	err = infrastructurestate.SaveNodeInfrastructureState(ctx, kubeCl, nodeName, nodeGroupName, outputs.InfrastructureState, nodeGroupSettings)
	if err != nil {
		return err
	}

	return nil
}

func ParallelBootstrapAdditionalNodes(
	ctx context.Context,
	kubeCl *client.KubernetesClient,
	cfg *config.MetaConfig,
	nodesIndexToCreate []int,
	step infrastructure.Step,
	nodeGroupName, cloudConfig string,
	infrastructureContext *infrastructure.Context,
	saveLogToBuffer bool,
	globalOptions *options.GlobalOptions,
	build ImmutablePayloadBuilder,
) ([]string, error) {
	var (
		nodesToWait []string
		wg          sync.WaitGroup
		mu          sync.Mutex
	)

	type checkResult struct {
		name        string
		buffNodeLog *bytes.Buffer
		err         error
	}

	var nodesCheckErrors *multierror.Error

	for _, indexCandidate := range nodesIndexToCreate {
		candidateName := NodeName(cfg, nodeGroupName, indexCandidate)

		err := checkNodeResourceExistsInClusterDuringBootstrap(ctx, checkNodeParams{
			node: infrastructurestate.HasNodeStateInClusterParams{
				NodeGroup: nodeGroupName,
				Name:      candidateName,
			},

			kubeCl: kubeCl,
		})
		if err != nil {
			nodesCheckErrors = multierror.Append(nodesCheckErrors, err)
		}
	}

	if err := nodesCheckErrors.ErrorOrNil(); err != nil {
		return nil, fmt.Errorf("error checking existing nodes in cluster: %w", err)
	}

	if len(nodesIndexToCreate) > 1 && !saveLogToBuffer {
		dhlog.FromContext(ctx).WarnContext(ctx, fmt.Sprintf("Many pipelines will run in parallel, infrastructure utility output for nodes %s-%v will be displayed after main execution.", nodeGroupName, nodesIndexToCreate[1:]))
	}

	resultsChan := make(chan checkResult, len(nodesIndexToCreate))
	for i, indexCandidate := range nodesIndexToCreate {
		candidateName := fmt.Sprintf("%s-%s-%v", cfg.ClusterPrefix, nodeGroupName, indexCandidate)
		wg.Add(1)
		go func(i, indexCandidate int, candidateName string, saveLogToBuffer bool) {
			defer wg.Done()
			var buffNodeLog bytes.Buffer

			nodeCtx := dhlog.ToContext(ctx, dhlog.NewBufferLogger(&buffNodeLog))
			if i == 0 && !saveLogToBuffer {
				nodeCtx = ctx
			}
			err := BootstrapAdditionalNodeForParallelRun(
				nodeCtx,
				kubeCl,
				cfg,
				indexCandidate,
				step,
				nodeGroupName,
				cloudConfig,
				infrastructureContext,
				globalOptions,
				build,
			)

			resultsChan <- checkResult{
				name:        candidateName,
				buffNodeLog: &buffNodeLog,
				err:         err,
			}
			mu.Lock()
			nodesToWait = append(nodesToWait, candidateName)
			mu.Unlock()
		}(i, indexCandidate, candidateName, saveLogToBuffer)
	}

	wg.Wait()
	close(resultsChan)

	var bootstrapErrors *multierror.Error

	for candidate := range resultsChan {
		if candidate.err != nil {
			bootstrapErrors = multierror.Append(
				bootstrapErrors,
				fmt.Errorf("Node %s error: %w", candidate.name, candidate.err),
			)
			// always output from logger
		}

		if candidate.buffNodeLog.Len() == 0 {
			continue
		}

		dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf("Output for node %s:", candidate.name))

		scanner := bufio.NewScanner(candidate.buffNodeLog)
		for scanner.Scan() {
			dhlog.FromContext(ctx).InfoContext(ctx, scanner.Text())
		}
	}

	if err := bootstrapErrors.ErrorOrNil(); err != nil {
		return nodesToWait, err
	}

	return nodesToWait, nil
}

func ParallelCreateNodeGroup(
	ctx context.Context,
	kubeCl *client.KubernetesClient,
	metaConfig *config.MetaConfig,
	terraNodeGroups []config.TerraNodeGroupSpec,
	infrastructureContext *infrastructure.Context,
	globalOptions *options.GlobalOptions,
	build ImmutablePayloadBuilder,
) error {
	var msg strings.Builder
	msg.WriteString("Create NodeGroups ")
	for _, group := range terraNodeGroups {
		fmt.Fprintf(&msg, "%s (replicas: %v)️; ", group.Name, group.Replicas)
	}

	return dhlog.RunProcess(ctx, dhlog.FromContext(ctx), msg.String(), func(ctx context.Context) error {
		var (
			mu sync.Mutex
			wg sync.WaitGroup
		)
		type checkResult struct {
			name    string
			buffLog *bytes.Buffer
			err     error
		}
		ngWaitMap := make(map[string]int)
		resultsChan := make(chan checkResult, len(terraNodeGroups))
		for i, group := range terraNodeGroups {
			wg.Add(1)
			go func(i int, group config.TerraNodeGroupSpec) {
				defer wg.Done()

				var (
					buffNGLog       bytes.Buffer
					saveLogToBuffer bool
				)

				ngCtx := ctx
				if i == 0 {
					saveLogToBuffer = false
				} else {
					saveLogToBuffer = true
					ngCtx = dhlog.ToContext(ctx, dhlog.NewBufferLogger(&buffNGLog))
				}

				err := entity.CreateNodeGroup(ngCtx, kubeCl, group.Name, metaConfig.NodeGroupManifest(group))
				if err != nil {
					resultsChan <- checkResult{
						name:    group.Name,
						buffLog: &buffNGLog,
						err:     err,
					}
					return
				}

				buildNodePayload := payloadBuilderFor(group, build)

				groupConfig, err := groupCloudConfig(ngCtx, kubeCl, group.Name, buildNodePayload)
				if err != nil {
					resultsChan <- checkResult{
						name:    group.Name,
						buffLog: &buffNGLog,
						err:     err,
					}
					return
				}

				var nodesIndexToCreate []int
				for i := 0; i < group.Replicas; i++ {
					nodesIndexToCreate = append(nodesIndexToCreate, i)
				}

				_, err = ParallelBootstrapAdditionalNodes(ngCtx, kubeCl, metaConfig, nodesIndexToCreate, infrastructure.StaticNodeStep, group.Name, groupConfig, infrastructureContext, saveLogToBuffer, globalOptions, buildNodePayload)

				resultsChan <- checkResult{
					name:    group.Name,
					buffLog: &buffNGLog,
					err:     err,
				}
				mu.Lock()
				ngWaitMap[group.Name] = group.Replicas
				mu.Unlock()
			}(i, group)
		}

		wg.Wait()
		close(resultsChan)

		var bootstrapErrors *multierror.Error

		for ng := range resultsChan {
			if ng.err != nil {
				bootstrapErrors = multierror.Append(
					bootstrapErrors,
					fmt.Errorf("Node group %s errors:\n%w", ng.name, ng.err),
				)
				// always output from logger
			}

			if ng.buffLog.Len() == 0 {
				continue
			}
			_ = dhlog.RunProcess(ctx, dhlog.FromContext(ctx), fmt.Sprintf("Output NG [%s] log", ng.name), func(ctx context.Context) error {
				scanner := bufio.NewScanner(ng.buffLog)
				for scanner.Scan() {
					dhlog.FromContext(ctx).InfoContext(ctx, scanner.Text())
				}
				return nil
			})
		}

		if err := bootstrapErrors.ErrorOrNil(); err != nil {
			return err
		}

		return entity.WaitForNodesBecomeReady(ctx, kubeCl, ngWaitMap)
	})
}

func BootstrapAdditionalMasterNode(
	ctx context.Context,
	kubeCl *client.KubernetesClient,
	cfg *config.MetaConfig,
	index int,
	cloudConfig string,
	infrastructureContext *infrastructure.Context,
	globalOptions *options.GlobalOptions,
) (*infrastructure.PipelineOutputs, error) {
	nodeGroupName := global.MasterNodeGroupName
	nodeName := NodeName(cfg, nodeGroupName, index)

	err := checkNodeResourceExistsInClusterDuringBootstrap(ctx, checkNodeParams{
		node: infrastructurestate.HasNodeStateInClusterParams{
			NodeGroup: nodeGroupName,
			Name:      nodeName,
		},

		kubeCl: kubeCl,
	})
	if err != nil {
		return nil, err
	}

	// TODO pass cache as argument or better refact func
	runner, err := infrastructureContext.GetBootstrapNodeRunner(ctx, cfg, cache.Global(), infrastructure.BootstrapNodeRunnerOptions{
		NodeName:        nodeName,
		NodeGroupStep:   infrastructure.MasterNodeStep,
		NodeGroupName:   global.MasterNodeGroupName,
		NodeIndex:       index,
		NodeCloudConfig: cloudConfig,
		AdditionalStateSaverDestinations: []infrastructure.SaverDestination{
			infrastructurestate.NewNodeStateSaver(kubernetes.NewSimpleKubeClientGetter(kubeCl), nodeName, global.MasterNodeGroupName, nil),
		},
	})
	if err != nil {
		return nil, err
	}

	outputs, err := infrastructure.ApplyPipeline(ctx, runner, nodeName, globalOptions, infrastructure.GetMasterNodeResult)
	if err != nil {
		return nil, err
	}

	if tomb.IsInterrupted() {
		return nil, global.ErrConvergeInterrupted
	}

	err = infrastructurestate.SaveMasterNodeInfrastructureState(ctx, kubeCl, nodeName, outputs.InfrastructureState, []byte(outputs.KubeDataDevicePath))
	if err != nil {
		return outputs, err
	}

	return outputs, err
}

type checkNodeParams struct {
	kubeCl *client.KubernetesClient
	node   infrastructurestate.HasNodeStateInClusterParams
}

func checkNodeResourceExistsInClusterDuringBootstrap(ctx context.Context, params checkNodeParams) error {
	kubeCl := params.kubeCl
	nodeName := params.node.Name

	hasState, err := infrastructurestate.HasNodeStateInCluster(ctx, kubeCl, params.node)
	if err != nil {
		return fmt.Errorf("Cannot check state in cluster for %s: %w", nodeName, err)
	}

	if hasState {
		// we skip in because we need check node only when state not in cluster
		// during bootstrap we always call bootstrap additional nodes
		// and if client restart bootstrap we can get situation:
		// - infra utility creates partially vm
		// - but vm was registered in cluster
		// this case could happen in dvp:
		// - infra utility creates vm
		// - infra utility fail with wait timeout
		// - client fix cloud issue (like extend quota)
		// - vm started and registered
		// - client restart bootstrap
		dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Has node state in cluster for '%s'. Skipping node resource check in cluster", nodeName))
		return nil
	}

	nodeExists, err := entity.IsNodeExistsInCluster(ctx, kubeCl, nodeName)
	if err != nil {
		return fmt.Errorf("Cannot check whether node resource exists for %s: %w", nodeName, err)
	}

	if nodeExists {
		return fmt.Errorf("Node with name %s exists in cluster", nodeName)
	}

	return nil
}
