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
	"context"
	"fmt"

	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"

	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructure"
	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructure/plan"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes"
	infra_utils "github.com/deckhouse/deckhouse/dhctl/pkg/operations/converge/infrastructure/utils"
)

type HookForDestroyPipeline struct {
	getter        kubernetes.KubeClientProviderWithCtx
	nodeToDestroy string
	commanderMode bool
}

func NewHookForDestroyPipeline(getter kubernetes.KubeClientProviderWithCtx, nodeToDestroy string, commanderMode bool) *HookForDestroyPipeline {
	return &HookForDestroyPipeline{
		getter:        getter,
		nodeToDestroy: nodeToDestroy,
		commanderMode: commanderMode,
	}
}

func (h *HookForDestroyPipeline) BeforeAction(ctx context.Context, runner infrastructure.RunnerInterface) (bool, error) {
	kubeClient, err := h.getter.KubeClientCtx(ctx)
	if err != nil {
		return false, fmt.Errorf("Could not get kube client: %w", err)
	}
	err = infra_utils.TryToDrainNode(ctx, kubeClient, h.nodeToDestroy, infra_utils.GetDrainConfirmation(h.commanderMode), infra_utils.DrainOptions{Force: false})
	if err != nil {
		return false, err
	}

	err = infra_utils.DeleteNodeObjectFromCluster(ctx, kubeClient, h.nodeToDestroy)
	if err != nil {
		return false, fmt.Errorf("failed to delete node object '%s' from cluster: %v\n", h.nodeToDestroy, err)
	}
	return false, nil
}

func (h *HookForDestroyPipeline) IsReady() error {
	return nil
}

func (h *HookForDestroyPipeline) AfterAction(context.Context, infrastructure.RunnerInterface, error) error {
	return nil
}

type hookForUpdatePipeline struct {
	getter   kubernetes.KubeClientProviderWithCtx
	nodeName string
}

func newHookForUpdatePipeline(getter kubernetes.KubeClientProviderWithCtx, nodeName string) *hookForUpdatePipeline {
	return &hookForUpdatePipeline{
		getter:   getter,
		nodeName: nodeName,
	}
}

func (h *hookForUpdatePipeline) BeforeAction(ctx context.Context, runner infrastructure.RunnerInterface) (bool, error) {
	if runner.GetChangesInPlan() != plan.HasDestructiveChanges {
		return false, nil
	}

	if !runner.HasVMDestruction() {
		dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf("Plan has destructive changes, but not for node %q VM. Skipping node deletion.", h.nodeName))
		return false, nil
	}

	kubeClient, err := h.getter.KubeClientCtx(ctx)
	if err != nil {
		return false, fmt.Errorf("Could not get kube client: %w", err)
	}

	err = infra_utils.DeleteNodeObjectFromCluster(ctx, kubeClient, h.nodeName)
	if err != nil {
		return false, fmt.Errorf("failed to delete node object '%s' from cluster: %w", h.nodeName, err)
	}

	return false, nil
}

func (h *hookForUpdatePipeline) IsReady() error {
	return nil
}

func (h *hookForUpdatePipeline) AfterAction(context.Context, infrastructure.RunnerInterface, error) error {
	return nil
}
