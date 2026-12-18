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

package phases

import (
	"context"
	"errors"
	"fmt"
	"strings"

	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"

	dstate "github.com/deckhouse/deckhouse/dhctl/pkg/state"
)

type OnPhaseFuncData[OperationPhaseDataT any] struct {
	CompletedPhase      OperationPhase
	CompletedPhaseState DhctlState
	CompletedPhaseData  OperationPhaseDataT
	NextPhase           OperationPhase
	NextPhaseCritical   bool
}

type DefaultContextType = any

type (
	OnPhaseFunc[OperationPhaseDataT any] func(data OnPhaseFuncData[OperationPhaseDataT]) error

	PhasedExecutionContext[OperationPhaseDataT any] interface {
		InitPipeline(ctx context.Context, stateCache dstate.Cache) error
		Finalize(ctx context.Context, stateCache dstate.Cache) error
		StartPhase(ctx context.Context, phase OperationPhase, isCritical bool, stateCache dstate.Cache) (bool, error)
		StartPhaseProgressOnly(ctx context.Context, phase OperationPhase)
		CompletePhase(ctx context.Context, stateCache dstate.Cache, completedPhaseData OperationPhaseDataT) error
		CompletePipeline(ctx context.Context, stateCache dstate.Cache) error
		SwitchPhase(ctx context.Context, phase OperationPhase, isCritical bool, stateCache dstate.Cache, completedPhaseData OperationPhaseDataT) (bool, error)
		CompleteSubPhase(ctx context.Context, completedSubPhase OperationSubPhase)
		CompletePhaseAndPipeline(ctx context.Context, stateCache dstate.Cache, completedPhaseData OperationPhaseDataT) error
		GetLastState() DhctlState
		SetClusterConfig(cfg ClusterConfig)
	}

	DefaultPhasedExecutionContext PhasedExecutionContext[DefaultContextType]
	DefaultOnPhaseFunc            OnPhaseFunc[DefaultContextType]
)

type phasedExecutionContext[OperationPhaseDataT any] struct {
	onPhaseFunc               OnPhaseFunc[OperationPhaseDataT]
	lastState                 DhctlState
	completedPhase            OperationPhase
	completedPhaseData        OperationPhaseDataT
	currentPhase              OperationPhase
	runDepth                  int
	stopOperationCondition    bool
	pipelineCompletionCounter int

	progressTracker *ProgressTracker
}

func NewDefaultPhasedExecutionContext(
	operation Operation, onPhaseFunc DefaultOnPhaseFunc, onProgressFunc OnProgressFunc,
) *phasedExecutionContext[DefaultContextType] {
	return NewPhasedExecutionContext[DefaultContextType](operation, OnPhaseFunc[DefaultContextType](onPhaseFunc), onProgressFunc)
}

func NewPhasedExecutionContext[OperationPhaseDataT any](
	operation Operation, onPhaseFunc OnPhaseFunc[OperationPhaseDataT], onProgressFunc OnProgressFunc,
) *phasedExecutionContext[OperationPhaseDataT] {
	return &phasedExecutionContext[OperationPhaseDataT]{
		onPhaseFunc:     onPhaseFunc,
		progressTracker: NewProgressTracker(operation, onProgressFunc),
	}
}

func (pec *phasedExecutionContext[OperationPhaseDataT]) setLastState(ctx context.Context, stateCache dstate.Cache) error {
	state, err := ExtractDhctlState(ctx, stateCache)
	if err != nil {
		return fmt.Errorf("unable to extract dhctl state: %w", err)
	}
	pec.lastState = state
	return nil
}

func (pec *phasedExecutionContext[OperationPhaseDataT]) callOnPhase(ctx context.Context, completedPhase OperationPhase, completedPhaseState DhctlState, completedPhaseData OperationPhaseDataT, nextPhase OperationPhase, nextPhaseIsCritical bool, stateCache dstate.Cache) (bool, error) {
	lastCompletedPhase, skipped := pec.progressTracker.FindLastCompletedPhase(completedPhase, nextPhase)
	opts := ProgressOpts{}
	if skipped {
		opts.Action = ProgressActionSkip
	}

	err := pec.progressTracker.Progress(lastCompletedPhase, nextPhase, "", opts)
	if err != nil {
		dhlog.FromContext(ctx).ErrorContext(ctx, strings.TrimRight(fmt.Sprintf("Failed to write progress for phase %v: %v", completedPhase, err), "\n"))
	}

	if pec.onPhaseFunc == nil {
		return false, nil
	}

	onPhaseErr := pec.onPhaseFunc(OnPhaseFuncData[OperationPhaseDataT]{
		CompletedPhase:      completedPhase,
		CompletedPhaseState: completedPhaseState,
		CompletedPhaseData:  completedPhaseData,
		NextPhase:           nextPhase,
		NextPhaseCritical:   nextPhaseIsCritical,
	})

	if onPhaseErr != nil {
		if err := pec.setLastState(ctx, stateCache); err != nil {
			return false, err
		}

		pec.stopOperationCondition = true

		if errors.Is(onPhaseErr, ErrStopOperationCondition) {
			return true, nil
		} else {
			return false, onPhaseErr
		}
	}

	return false, nil
}

// SetClusterConfig sets the cluster config and syncs the progress phase list.
// Call as soon as meta config is parsed, before any phase is reported.
func (pec *phasedExecutionContext[OperationPhaseDataT]) SetClusterConfig(cfg ClusterConfig) {
	pec.progressTracker.SetClusterConfig(cfg)
}

// InitPipeline initializes phasedExecutionContext before usage.
// It is not possible to use phasedExecutionContext before InitPipeline called.
func (pec *phasedExecutionContext[OperationPhaseDataT]) InitPipeline(ctx context.Context, stateCache dstate.Cache) error {
	if err := pec.setLastState(ctx, stateCache); err != nil {
		return err
	}
	pec.pipelineCompletionCounter++
	return nil
}

// Finalize supposed to always be called when errors or no errors have occurred (use defer pec.Finalize() for example).
// Call Finalize in the same scope where InitPipeline has been called.
//
// It is not possible to use phasedExecutionContext after Finalize called.
func (pec *phasedExecutionContext[OperationPhaseDataT]) Finalize(ctx context.Context, stateCache dstate.Cache) error {
	if pec.stopOperationCondition {
		return nil
	}

	// Finalize also runs when cleanup fails. Keep the last DeleteResources
	// snapshot so the caller can see the interrupted step.
	if pec.currentPhase == DeleteResourcesPhase && pec.pipelineCompletionCounter > 0 {
		return pec.setLastState(ctx, stateCache)
	}

	err := pec.progressTracker.Complete(pec.completedPhase)
	if err != nil {
		dhlog.FromContext(ctx).ErrorContext(ctx, strings.TrimRight(fmt.Sprintf("Failed to complete progress: %v", err), "\n"))
	}

	return pec.setLastState(ctx, stateCache)
}

// StartPhase starts a new phase of some process behind current phasedExecutionContext.
// StartPhase could be called either after InitPipeline to start first phase or after CompletePhase to start N-th phase.
func (pec *phasedExecutionContext[OperationPhaseDataT]) StartPhase(ctx context.Context, phase OperationPhase, isCritical bool, stateCache dstate.Cache) (bool, error) {
	if pec.stopOperationCondition {
		return true, nil
	}

	if err := pec.setLastState(ctx, stateCache); err != nil {
		return false, err
	}

	pec.currentPhase = phase
	return pec.callOnPhase(ctx, pec.completedPhase, pec.lastState, pec.completedPhaseData, phase, isCritical, stateCache)
}

// StartPhaseProgressOnly announces a phase to the progress tracker without reporting it through
// onPhaseFunc. It exists for a phase that runs before any state cache does: reporting a phase
// publishes a snapshot of the cache, and the phase that creates the cache can only publish an
// empty one - which Commander reads as a cluster with no uuid and fails the operation over.
//
// The phase still becomes the current one, so the CompletePhase inside the next SwitchPhase
// records it as completed rather than leaving it to be reported as skipped.
func (pec *phasedExecutionContext[OperationPhaseDataT]) StartPhaseProgressOnly(ctx context.Context, phase OperationPhase) {
	if pec.stopOperationCondition {
		return
	}

	lastCompletedPhase, skipped := pec.progressTracker.FindLastCompletedPhase(pec.completedPhase, phase)
	opts := ProgressOpts{}
	if skipped {
		opts.Action = ProgressActionSkip
	}

	if err := pec.progressTracker.Progress(lastCompletedPhase, phase, "", opts); err != nil {
		dhlog.FromContext(ctx).ErrorContext(ctx, strings.TrimRight(fmt.Sprintf("Failed to write progress for phase %v: %v", phase, err), "\n"))
	}

	pec.currentPhase = phase
}

// CompletePhase stops previously started phase and saves current snapshot of state::Cache into the phasedExecutionContext.
func (pec *phasedExecutionContext[OperationPhaseDataT]) CompletePhase(ctx context.Context, stateCache dstate.Cache, completedPhaseData OperationPhaseDataT) error {
	if pec.stopOperationCondition {
		return nil
	}
	pec.completedPhase = pec.currentPhase
	pec.completedPhaseData = completedPhaseData
	return pec.setLastState(ctx, stateCache)
}

// enterRunScope opens a PhaseAction.Run scope and returns the function that closes it.
//
// A phase started inside another Run is nested (static destroy runs UpdateStaticDestroyerIPs
// inside AllNodes) and must not become the current phase of the enclosing one: otherwise the
// enclosing CompletePhase and CompletePipeline both record the inner phase as completed, the
// final Complete cannot find it where it expects and reports zero progress for a successful run.
//
// Restoring the phase in CompletePhase instead would be wrong: a phase can be left open on
// purpose. Commander converge starts Check and never completes it, so from the context alone
// every later phase looks nested. Only Run pairs a start with its completion.
func (pec *phasedExecutionContext[OperationPhaseDataT]) enterRunScope() func() {
	pec.runDepth++

	if pec.runDepth == 1 {
		return func() { pec.runDepth-- }
	}

	enclosingPhase := pec.currentPhase

	return func() {
		pec.runDepth--
		pec.currentPhase = enclosingPhase
	}
}

// CompleteSubPhase completes specified sub phase.
func (pec *phasedExecutionContext[OperationPhaseDataT]) CompleteSubPhase(ctx context.Context, completedSubPhase OperationSubPhase) {
	err := pec.progressTracker.Progress("", "", completedSubPhase, ProgressOpts{})
	if err != nil {
		dhlog.FromContext(ctx).ErrorContext(ctx, strings.TrimRight(fmt.Sprintf("Failed to write progress for sub phase %v: %v", completedSubPhase, err), "\n"))
	}
}

// CompletePipeline stops whole phased process execution pipeline (onPhaseFunc will be called).
// CompletePipeline or CompletePhaseAndPipeline could be called only once for a given phasedExecutionContext.
// CompletePipeline or CompletePhaseAndPipeline should be called in the same scope where InitPipeline has been called.
func (pec *phasedExecutionContext[OperationPhaseDataT]) CompletePipeline(ctx context.Context, stateCache dstate.Cache) error {
	pec.pipelineCompletionCounter--
	if pec.stopOperationCondition {
		return nil
	}

	pec.completedPhase = pec.currentPhase

	if pec.completedPhase == "" {
		return nil
	}
	if pec.pipelineCompletionCounter == 0 {
		_, err := pec.callOnPhase(ctx, pec.completedPhase, pec.lastState, pec.completedPhaseData, "", false, stateCache)
		return err
	}
	return nil
}

// SwitchPhase is a shortcut to complete current phase & start next phase in one-step.
func (pec *phasedExecutionContext[OperationPhaseDataT]) SwitchPhase(ctx context.Context, phase OperationPhase, isCritical bool, stateCache dstate.Cache, completedPhaseData OperationPhaseDataT) (bool, error) {
	if err := pec.CompletePhase(ctx, stateCache, completedPhaseData); err != nil {
		return false, err
	}
	return pec.StartPhase(ctx, phase, isCritical, stateCache)
}

// CompletePhaseAndPipeline is a shortcut to commit current phase & complete phasedExecutionContext phased process execution pipeline.
// Complete or CompletePhaseAndPipeline could be called only once for a given phasedExecutionContext.
// Complete or CompletePhaseAndPipeline should be called in the same scope where InitPipeline has been called.
func (pec *phasedExecutionContext[OperationPhaseDataT]) CompletePhaseAndPipeline(ctx context.Context, stateCache dstate.Cache, completedPhaseData OperationPhaseDataT) error {
	if err := pec.CompletePhase(ctx, stateCache, completedPhaseData); err != nil {
		return err
	}
	return pec.CompletePipeline(ctx, stateCache)
}

// GetLastState gets last committed state from phasedExecutionContext.
func (pec *phasedExecutionContext[OperationPhaseDataT]) GetLastState() DhctlState {
	return pec.lastState
}
