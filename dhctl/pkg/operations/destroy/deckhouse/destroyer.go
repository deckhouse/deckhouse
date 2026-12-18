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

package deckhouse

import (
	"context"
	"fmt"
	"log/slog"

	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	"github.com/google/uuid"

	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/actions/deckhouse"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/client"
	"github.com/deckhouse/deckhouse/dhctl/pkg/operations/commander"
	"github.com/deckhouse/deckhouse/dhctl/pkg/operations/phases"
)

type DestroyerParams struct {
	CommanderMode bool
	CommanderUUID uuid.UUID
	SkipResources bool

	State *State

	Logger               *slog.Logger
	KubeProvider         kubernetes.KubeClientProviderWithCtx
	PhasedActionProvider phases.DefaultActionProvider
}

type Destroyer struct {
	DestroyerParams
}

func NewDestroyer(opts DestroyerParams) *Destroyer {
	return &Destroyer{
		DestroyerParams: opts,
	}
}

func (d *Destroyer) CheckCommanderUUID(ctx context.Context) error {
	logger := d.logger()

	if !d.CommanderMode {
		logger.DebugContext(ctx, "Check commander UUID skipped. No in commander mode")
		return nil
	}

	if d.isSkipResources(ctx, "CheckCommanderUUID") {
		return nil
	}

	uuidInCache, err := d.State.CommanderUUID(ctx)
	if err != nil {
		return err
	}

	passedUUID := d.CommanderUUID.String()

	if uuidInCache != "" {
		if uuidInCache == passedUUID {
			logger.DebugContext(ctx, "Commander UUID found and correct. Skipping commander UUID check")
			return nil
		}

		return fmt.Errorf("Commander UUID found but incorrect. UUID in cache '%s' - UUID passed '%s'\n", uuidInCache, passedUUID)
	}

	kubeCl, err := d.KubeProvider.KubeClientCtx(ctx)
	if err != nil {
		return err
	}

	_, err = commander.CheckShouldUpdateCommanderUUID(ctx, kubeCl, d.CommanderUUID)
	if err != nil {
		return fmt.Errorf("UUID consistency check failed: %w", err)
	}

	return d.PhasedActionProvider().Run(ctx, phases.CommanderUUIDWasChecked, false, func() (phases.DefaultContextType, error) {
		return nil, d.State.SetCommanderUUID(ctx, passedUUID)
	})
}

func (d *Destroyer) CheckAndDeleteResources(ctx context.Context) error {
	logger := d.logger()

	if d.isSkipResources(ctx, "DeleteResources") {
		return nil
	}

	return d.PhasedActionProvider().Run(ctx, phases.DeleteResourcesPhase, false, func() (phases.DefaultContextType, error) {
		return nil, d.deleteResources(ctx, logger)
	})
}

func (d *Destroyer) Finalize(ctx context.Context) error {
	if d.isSkipResources(ctx, "Finalize") {
		return nil
	}

	alreadyDestroyed, err := d.State.IsResourcesDestroyed(ctx)
	if err != nil {
		return err
	}

	logger := d.logger()

	if alreadyDestroyed {
		logger.DebugContext(ctx, "Resources already destroyed. Skip set as destroyed")
		return nil
	}

	err = d.PhasedActionProvider().Run(ctx, phases.SetDeckhouseResourcesDeletedPhase, false, func() (phases.DefaultContextType, error) {
		return nil, d.State.SetResourcesDestroyed(ctx)
	})

	if err != nil {
		return err
	}

	logger.DebugContext(ctx, "Resources were destroyed set")
	return nil
}

func (d *Destroyer) deleteResources(ctx context.Context, logger *slog.Logger) error {
	resourcesDestroyed, err := d.State.IsResourcesDestroyed(ctx)
	if err != nil {
		return err
	}

	if resourcesDestroyed {
		logger.WarnContext(ctx, "Resources was destroyed. Skip it")
		return nil
	}

	kubeCl, err := d.KubeProvider.KubeClientCtx(ctx)
	if err != nil {
		return err
	}

	return dhlog.RunProcess(ctx, logger, "Delete resources from the Kubernetes cluster", func(ctx context.Context) error {
		return d.deleteEntities(ctx, kubeCl)
	})
}

func (d *Destroyer) deleteEntities(ctx context.Context, kubeCl *client.KubernetesClient) error {
	action := d.PhasedActionProvider()

	err := deckhouse.DeleteValidatingWebhookConfigurations(ctx, kubeCl)
	if err != nil {
		return err
	}

	err = deckhouse.DeleteDeckhouseDeployment(ctx, kubeCl)
	if err != nil {
		return err
	}

	err = deckhouse.WaitForDeckhouseDeploymentDeletion(ctx, kubeCl)
	if err != nil {
		return err
	}

	if err := action.CompleteSub(ctx, phases.DeleteResourcesSubPhaseDeckhouseController); err != nil {
		return err
	}

	err = deckhouse.DeletePDBs(ctx, kubeCl)
	if err != nil {
		return err
	}

	// ALB gateway-controller stays running after Deckhouse deletion and recreates owned LoadBalancer Services until its CRs are deleted.
	err = deckhouse.DeleteAllD8ALBResources(ctx, kubeCl)
	if err != nil {
		return err
	}

	err = deckhouse.DeleteServices(ctx, kubeCl)
	if err != nil {
		return err
	}

	err = deckhouse.WaitForServicesDeletion(ctx, kubeCl)
	if err != nil {
		return err
	}

	if err := action.CompleteSub(ctx, phases.DeleteResourcesSubPhaseServices); err != nil {
		return err
	}

	err = deckhouse.DeleteAllD8StorageResources(ctx, kubeCl)
	if err != nil {
		return err
	}

	err = deckhouse.DeleteStorageClasses(ctx, kubeCl)
	if err != nil {
		return err
	}

	err = deckhouse.DeletePVC(ctx, kubeCl)
	if err != nil {
		return err
	}

	err = deckhouse.DeletePods(ctx, kubeCl)
	if err != nil {
		return err
	}

	err = deckhouse.WaitForPVCDeletion(ctx, kubeCl)
	if err != nil {
		return err
	}

	err = deckhouse.WaitForPVDeletion(ctx, kubeCl)
	if err != nil {
		return err
	}

	if err := action.CompleteSub(ctx, phases.DeleteResourcesSubPhaseStorage); err != nil {
		return err
	}

	err = deckhouse.DeleteNodeControllerDeployment(ctx, kubeCl)
	if err != nil {
		return err
	}

	err = deckhouse.WaitForNodeControllerDeploymentDeletion(ctx, kubeCl)
	if err != nil {
		return err
	}

	err = deckhouse.DeleteMachinesIfResourcesExist(ctx, kubeCl)
	if err != nil {
		return err
	}

	err = deckhouse.DeleteClusters(ctx, kubeCl)
	if err != nil {
		return err
	}

	err = deckhouse.WaitForClustersDeletion(ctx, kubeCl)
	if err != nil {
		return err
	}

	err = deckhouse.DeleteValidatingWebhookConfigurations(ctx, kubeCl)
	if err != nil {
		return err
	}

	return action.CompleteSub(ctx, phases.DeleteResourcesSubPhaseMachineManagement)
}

func (d *Destroyer) isSkipResources(ctx context.Context, phase string) bool {
	if d.SkipResources {
		d.logger().InfoContext(ctx, fmt.Sprintf("Deckhouse resources destroyer '%s': skipped by flag", phase))
		return true
	}

	return false
}

func (d *Destroyer) logger() *slog.Logger {
	return d.Logger
}
