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

package destroy

import (
	"context"
	"errors"
	"testing"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg/ssh/session"
	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	fakecorev1 "k8s.io/client-go/kubernetes/typed/core/v1/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app/options"
	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
	"github.com/deckhouse/deckhouse/dhctl/pkg/operations/commander"
	"github.com/deckhouse/deckhouse/dhctl/pkg/operations/destroy/deckhouse"
	"github.com/deckhouse/deckhouse/dhctl/pkg/operations/phases"
	"github.com/deckhouse/deckhouse/dhctl/pkg/tests"
	"github.com/deckhouse/deckhouse/dhctl/pkg/util/cache"
)

type staticMetaConfigPopulator struct{}

func (staticMetaConfigPopulator) PopulateMetaConfig(context.Context, *options.GlobalOptions) (*config.MetaConfig, error) {
	return &config.MetaConfig{ClusterType: config.StaticClusterType}, nil
}

type managedMetaConfigPopulator struct{}

func (managedMetaConfigPopulator) PopulateMetaConfig(context.Context, *options.GlobalOptions) (*config.MetaConfig, error) {
	return &config.MetaConfig{}, nil
}

// TestDestroy_ManagedClusterIsRefused pins the guard that stands between PopulateMetaConfig and the
// cluster-type dispatch. The guard returns before ClusterDestroyer touches d8Destroyer or
// infraProvider, so both may stay nil here.
func TestDestroy_ManagedClusterIsRefused(t *testing.T) {
	stateCache := cache.NewTestCache()
	pec := phases.NewDefaultPhasedExecutionContext(phases.OperationDestroy, nil, nil)

	destroyer := &ClusterDestroyer{
		stateCache:       stateCache,
		configPreparator: managedMetaConfigPopulator{},
		pipeline:         phases.NewDefaultPipelineWithStateCache(pec, stateCache, phases.WithPipelineName("managed destroy")),
	}

	err := destroyer.DestroyCluster(t.Context(), true)
	require.ErrorContains(t, err, "does not support managed Kubernetes clusters")
}

// TestDestroy_CommanderModeAnnouncesStaticPhases pins the order inside ClusterDestroyer.destroy:
// the cluster type must reach the tracker before CheckCommanderUUID announces its phase, or the
// phase list built with an empty cluster type — and shipped in every gRPC frame — loses every
// static-only phase.
func TestDestroy_CommanderModeAnnouncesStaticPhases(t *testing.T) {
	stateCache := cache.NewTestCache()
	kubeProvider := newFakeKubeClientProvider(testCreateFakeKubeClient())

	var frames []phases.Progress

	pec := phases.NewDefaultPhasedExecutionContext(phases.OperationDestroy, nil, func(progress phases.Progress) error {
		frames = append(frames, progress)

		return nil
	})

	pipeline := phases.NewDefaultPipelineWithStateCache(pec, stateCache, phases.WithPipelineName("commander destroy"))
	phaseActionProvider := phases.NewDefaultPhaseActionProviderFromPipeline(pipeline)

	destroyer := &ClusterDestroyer{
		stateCache:       stateCache,
		configPreparator: staticMetaConfigPopulator{},

		pipeline: pipeline,

		d8Destroyer: deckhouse.NewDestroyer(deckhouse.DestroyerParams{
			CommanderMode: true,
			CommanderUUID: uuid.Must(uuid.NewRandom()),

			State: deckhouse.NewState(stateCache),

			Logger:               dhlog.Discard(),
			KubeProvider:         kubeProvider,
			PhasedActionProvider: phaseActionProvider,
		}),

		infraProvider: &infraDestroyerProvider{
			stateCache:           stateCache,
			logger:               dhlog.Discard(),
			kubeProvider:         kubeProvider,
			phasesActionProvider: phaseActionProvider,
			commanderMode:        true,
			sshClientProvider:    testCreateDefaultTestSSHProvider(session.Host{Host: "127.0.0.2", Name: "master-0"}, false),
			tmpDir:               t.TempDir(),
		},
	}

	// The fake cluster has no master nodes, so the run stops in Prepare, right after the phase
	// this test looks at.
	require.Error(t, destroyer.DestroyCluster(t.Context(), true))

	require.NotEmpty(t, frames, "CheckCommanderUUID must announce a phase in commander mode")

	announced := make([]phases.OperationPhase, 0, len(frames[0].Phases))
	for _, p := range frames[0].Phases {
		announced = append(announced, p.Phase)
	}

	assert.Equal(t, []phases.OperationPhase{
		phases.CreateStaticDestroyerNodeUserPhase,
		phases.WaitStaticDestroyerNodeUserPhase,
		phases.DeleteResourcesPhase,
		phases.SetDeckhouseResourcesDeletedPhase,
		phases.UpdateStaticDestroyerIPs,
		phases.AllNodesPhase,
	}, announced)
}

func TestDestroy_DeleteResourcesProgress(t *testing.T) {
	for _, tt := range []struct {
		clusterType      string
		beforeResources  []phases.OperationPhase
		resourceProgress []float64
		finalPhase       phases.OperationPhase
	}{
		{
			clusterType: "Static",
			beforeResources: []phases.OperationPhase{
				phases.CreateStaticDestroyerNodeUserPhase,
				phases.WaitStaticDestroyerNodeUserPhase,
			},
			resourceProgress: []float64{2.0 / 6, 9.0 / 24, 10.0 / 24, 11.0 / 24, 0.5},
			finalPhase:       phases.AllNodesPhase,
		},
		{
			clusterType:      "Cloud",
			resourceProgress: []float64{0, 1.0 / 16, 2.0 / 16, 3.0 / 16, 0.25},
			finalPhase:       phases.BaseInfraPhase,
		},
	} {
		t.Run(tt.clusterType, func(t *testing.T) {
			ctx := t.Context()
			stateCache := cache.NewTestCache()
			var frames []phases.Progress
			pec := phases.NewDefaultPhasedExecutionContext(phases.OperationDestroy, nil, func(progress phases.Progress) error {
				frames = append(frames, progress)
				return nil
			})
			pec.SetClusterConfig(phases.ClusterConfig{ClusterType: tt.clusterType, HasClusterConfiguration: true})
			pipeline := phases.NewDefaultPipelineWithStateCache(pec, stateCache)
			actionProvider := phases.NewDefaultPhaseActionProviderFromPipeline(pipeline)
			destroyer := deckhouse.NewDestroyer(deckhouse.DestroyerParams{
				State:                deckhouse.NewState(stateCache),
				Logger:               dhlog.Discard(),
				KubeProvider:         newFakeKubeClientProvider(testCreateFakeKubeClient()),
				PhasedActionProvider: actionProvider,
			})
			run := func(phase phases.OperationPhase, body func() error) error {
				return actionProvider().Run(ctx, phase, false, func() (phases.DefaultContextType, error) {
					return nil, body()
				})
			}
			noop := func() error { return nil }
			require.NoError(t, pipeline.Run(ctx, func(phases.DefaultPipelinePhaseSwitcher) error {
				for _, phase := range tt.beforeResources {
					require.NoError(t, run(phase, noop))
				}
				require.NoError(t, destroyer.CheckAndDeleteResources(ctx))
				require.NoError(t, destroyer.Finalize(ctx))
				require.NoError(t, run(phases.AllNodesPhase, func() error {
					if tt.clusterType == "Static" {
						return run(phases.UpdateStaticDestroyerIPs, noop)
					}
					return nil
				}))
				if tt.clusterType == "Cloud" {
					return run(phases.BaseInfraPhase, noop)
				}
				return nil
			}))

			require.NotEmpty(t, frames)
			last := frames[len(frames)-1]
			assert.Equal(t, 1.0, last.Progress)
			assert.Equal(t, tt.finalPhase, last.CompletedPhase)
			assert.Empty(t, last.CurrentPhase)
			assert.Empty(t, last.CurrentSubPhase)

			var completed []phases.OperationSubPhase
			var progress []float64
			for i, frame := range frames {
				if i > 0 {
					assert.GreaterOrEqual(t, frame.Progress, frames[i-1].Progress)
				}
				if frame.CurrentPhase == phases.DeleteResourcesPhase {
					completed = append(completed, frame.CompletedSubPhase)
					progress = append(progress, frame.Progress)
				}
			}
			require.Equal(t, []phases.OperationSubPhase{
				"", "DeleteDeckhouseController", "DeleteServices", "DeleteStorageResources", "DeleteMachineManagementResources",
			}, completed, "DeleteResources must report each completed subphase once")
			assert.InDeltaSlice(t, tt.resourceProgress, progress, 1e-9)
		})
	}
}

func TestDestroy_InterruptedDeleteResourcesKeepsProgress(t *testing.T) {
	for _, tt := range []struct {
		name          string
		failServices  bool
		wantErr       error
		frames        int
		progress      float64
		completedStep phases.OperationSubPhase
		currentStep   phases.OperationSubPhase
	}{
		{
			name:          "during resource deletion",
			failServices:  true,
			wantErr:       context.Canceled,
			frames:        2,
			progress:      1.0 / 16,
			completedStep: phases.DeleteResourcesSubPhaseDeckhouseController,
			currentStep:   phases.DeleteResourcesSubPhaseServices,
		},
		{
			name:          "after resource deletion",
			wantErr:       errors.New("could not load cloud infrastructure state"),
			frames:        5,
			progress:      0.25,
			completedStep: phases.DeleteResourcesSubPhaseMachineManagement,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			stateCache := cache.NewTestCache()
			var frames []phases.Progress
			pec := phases.NewDefaultPhasedExecutionContext(phases.OperationDestroy, nil, func(progress phases.Progress) error {
				frames = append(frames, progress)
				return nil
			})
			pec.SetClusterConfig(phases.ClusterConfig{ClusterType: "Cloud", HasClusterConfiguration: true})
			pipeline := phases.NewDefaultPipelineWithStateCache(pec, stateCache)
			kubeCl := testCreateFakeKubeClient()
			if tt.failServices {
				coreClient := kubeCl.CoreV1().(*fakecorev1.FakeCoreV1)
				coreClient.PrependReactor("list", "services", func(k8stesting.Action) (bool, runtime.Object, error) {
					cancel()
					return true, nil, ctx.Err()
				})
			}
			destroyer := deckhouse.NewDestroyer(deckhouse.DestroyerParams{
				State:                deckhouse.NewState(stateCache),
				Logger:               dhlog.Discard(),
				KubeProvider:         newFakeKubeClientProvider(kubeCl),
				PhasedActionProvider: phases.NewDefaultPhaseActionProviderFromPipeline(pipeline),
			})

			require.ErrorIs(t, pipeline.Run(ctx, func(phases.DefaultPipelinePhaseSwitcher) error {
				if err := destroyer.CheckAndDeleteResources(ctx); err != nil {
					return err
				}
				// Cloud still has to load infrastructure state before starting the next phase.
				require.False(t, tt.failServices, "deleting services should have failed")
				return tt.wantErr
			}), tt.wantErr)

			require.Len(t, frames, tt.frames)
			last := frames[len(frames)-1]
			assert.Equal(t, tt.progress, last.Progress)
			assert.Equal(t, phases.DeleteResourcesPhase, last.CurrentPhase)
			assert.Equal(t, tt.completedStep, last.CompletedSubPhase)
			assert.Equal(t, tt.currentStep, last.CurrentSubPhase)
		})
	}
}

// DestroyCluster runs the node access preflights first. A loader that dialled the cluster while the
// destroyer is built would spend the SSH retry budget on a key the preflight refuses in a second.
func TestInitStateLoader_CommanderParsesOnFirstUse(t *testing.T) {
	tests.StubDeliveredProviderBundle(t, options.DefaultTmpDir(), "yandex")
	stateCache := cache.NewTestCache()
	require.NoError(t, stateCache.Save(t.Context(), "uuid", []byte(uuid.Must(uuid.NewRandom()).String())))

	loader, _, err := initStateLoader(t.Context(), &stateLoaderParams{
		commanderMode:   true,
		commanderParams: commander.NewCommanderModeParams([]byte(cloudClusterGenericConfigYAML), []byte(providerConfigYAML)),
		stateCache:      stateCache,
	}, newKubeClientErrorProvider("the cluster is not dialled yet"))
	require.NoError(t, err)

	_, err = loader.PopulateMetaConfig(t.Context(), nil)
	require.ErrorContains(t, err, "the cluster is not dialled yet")
}
