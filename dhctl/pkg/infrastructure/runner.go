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

package infrastructure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	"github.com/hashicorp/go-multierror"
	"github.com/name212/govalue"
	otattribute "go.opentelemetry.io/otel/attribute"
	ottrace "go.opentelemetry.io/otel/trace"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app/options"
	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
	infraexec "github.com/deckhouse/deckhouse/dhctl/pkg/infrastructure/exec"
	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructure/plan"
	"github.com/deckhouse/deckhouse/dhctl/pkg/state"
	"github.com/deckhouse/deckhouse/dhctl/pkg/state/cache"
	"github.com/deckhouse/deckhouse/dhctl/pkg/telemetry"
	"github.com/deckhouse/deckhouse/dhctl/pkg/util/fs"
	"github.com/deckhouse/deckhouse/dhctl/pkg/util/input"
)

const (
	deckhouseClusterStateSuffix = "-dhctl.*.tfstate"
	deckhousePlanSuffix         = "-dhctl.*.tfplan"
	deckhouseDebugPlanSuffix    = "-dhctl-debug.*.tfplan"
	varFileName                 = "cluster-config.auto.*.tfvars.json"
)

var (
	ErrRunnerStopped                 = errors.New("Infrastructure runner was stopped.")
	ErrInfrastructureApplyAborted    = errors.New("Infrastructure apply aborted.")
	ErrInfrastructurePipelineAborted = errors.New(`
Infrastructure pipeline aborted.
If you want to drop the cache and continue, please run dhctl with "--yes-i-want-to-drop-cache" flag.
`)
)

type (
	StateChecker       func([]byte) error
	VariablesRefresher func(context.Context) ([]byte, error)
)

type destructiveChangesReport struct {
	changes      *plan.DestructiveChanges
	hasVMChanges bool
}

type AutoApproveSettings struct {
	AutoApprove bool
}

type AutomaticSettings struct {
	AutoApproveSettings

	AutoDismissChanges     bool
	AutoDismissDestructive bool
}

type ChangeActionSettings struct {
	AutomaticSettings
	SkipChangesOnDeny bool
}

type Runner struct {
	name   string
	prefix string

	statePath     string
	planPath      string
	variablesPath string
	variablesData []byte

	changeSettings ChangeActionSettings

	allowedCachedState     bool
	changesInPlan          int
	planDestructiveChanges *plan.DestructiveChanges
	hasVMDestruction       bool
	stateCache             state.Cache

	stateSaver         *StateSaver
	stateChecker       StateChecker
	variablesRefresher VariablesRefresher

	confirm func() *input.Confirmation
	stopped bool

	// Atomic flag to check weather infrastructure utility is running. Do not manually change its values.
	// Odd number - infrastructure utility is running
	// Even number - runner is in standby mode
	infrastructureUtilityRunningCounter int32

	infraExecutor Executor

	hook InfraActionHook

	// useTfCache controls how the runner reacts when a previously cached
	// infrastructure state is found on disk. Empty string means "ask";
	// matches options.UseStateCache* values otherwise.
	useTfCache string

	// isDebug enables backup of intermediate state files written by the
	// state saver fsnotify handler.
	isDebug bool
}

// WithUseTfCache sets how the runner reacts to a cached infrastructure state.
// Pass options.UseStateCacheYes/No/Ask. Returns the runner for chaining.
func (r *Runner) WithUseTfCache(useTfCache string) *Runner {
	r.useTfCache = useTfCache
	return r
}

// WithDebug toggles debug-mode side effects (e.g. state file backups).
// Returns the runner for chaining.
func (r *Runner) WithDebug(d bool) *Runner {
	r.isDebug = d
	return r
}

func NewRunner(cfg *config.MetaConfig, stateCache state.Cache, executor Executor) *Runner {
	prefix := cfg.ClusterPrefix

	step := executor.Step()

	r := &Runner{
		prefix:         prefix,
		name:           string(step),
		confirm:        input.NewConfirmation,
		stateCache:     stateCache,
		changeSettings: ChangeActionSettings{},
		infraExecutor:  executor,
	}

	var destinations []SaverDestination
	cacheDest := getCacheDestination(r)
	if cacheDest != nil {
		destinations = []SaverDestination{cacheDest}
	}

	r.stateSaver = NewStateSaver(destinations)
	return r
}

func NewRunnerFromConfig(cfg *config.MetaConfig, stateCache state.Cache, executor Executor) *Runner {
	return NewRunner(cfg, stateCache, executor)
}

func NewImmutableRunnerFromConfig(cfg *config.MetaConfig, executor Executor) *Runner {
	return NewRunner(cfg, cache.Dummy(), executor)
}

func (r *Runner) WithCache(cache state.Cache) *Runner {
	r.stateCache = cache
	return r
}

func (r *Runner) WithName(name string) *Runner {
	r.name = name
	return r
}

func (r *Runner) WithConfirm(confirm func() *input.Confirmation) *Runner {
	r.confirm = confirm
	return r
}

func (r *Runner) WithStatePath(statePath string) *Runner {
	r.statePath = statePath
	return r
}

func (r *Runner) WithStateChecker(checker StateChecker) *Runner {
	r.stateChecker = checker
	return r
}

func (r *Runner) WithHook(h InfraActionHook) *Runner {
	r.hook = h
	return r
}

func (r *Runner) WithState(stateData []byte) *Runner {
	step := r.infraExecutor.Step()

	ctx := context.Background()

	tmpFile, err := os.CreateTemp(r.infraExecutor.GetStatesDir(), string(step)+deckhouseClusterStateSuffix)
	if err != nil {
		dhlog.FromContext(ctx).ErrorContext(ctx, fmt.Sprintf("Can't save infrastructure state for runner %s: %s", step, err))
		return r
	}

	err = os.WriteFile(tmpFile.Name(), stateData, 0o600)
	if err != nil {
		dhlog.FromContext(ctx).ErrorContext(ctx, fmt.Sprintf("Can't write infrastructure state for runner %s: %s", step, err))
		return r
	}

	r.statePath = tmpFile.Name()
	return r
}

func (r *Runner) WithVariables(variablesData []byte) *Runner {
	step := r.infraExecutor.Step()

	ctx := context.Background()

	tmpFile, err := os.CreateTemp(r.infraExecutor.GetStatesDir(), varFileName)
	if err != nil {
		dhlog.FromContext(ctx).ErrorContext(ctx, fmt.Sprintf("Can't save infrastructure variables for runner %s: %s", step, err))
		return r
	}

	err = os.WriteFile(tmpFile.Name(), variablesData, 0o600)
	if err != nil {
		dhlog.FromContext(ctx).ErrorContext(ctx, fmt.Sprintf("Can't write infrastructure variables for runner %s: %s", step, err))
		return r
	}

	r.variablesPath = tmpFile.Name()

	dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("tfvars path: %s", r.variablesPath))
	r.variablesData = variablesData
	return r
}

func (r *Runner) WithVariablesRefresher(refresher VariablesRefresher) *Runner {
	r.variablesRefresher = refresher
	return r
}

func (r *Runner) WithAutoApprove(flag bool) *Runner {
	r.changeSettings.AutoApprove = flag
	return r
}

func (r *Runner) WithAutoDismissDestructiveChanges(flag bool) *Runner {
	r.changeSettings.AutoDismissDestructive = flag
	return r
}

func (r *Runner) WithAutoDismissChanges(flag bool) *Runner {
	r.changeSettings.AutoDismissChanges = flag
	return r
}

func (r *Runner) WithAllowedCachedState(flag bool) *Runner {
	r.allowedCachedState = flag
	return r
}

func (r *Runner) WithSkipChangesOnDeny(flag bool) *Runner {
	r.changeSettings.SkipChangesOnDeny = flag
	return r
}

// WithAdditionalStateSaverDestination
// by default we use intermediate save state to cache destination
func (r *Runner) WithAdditionalStateSaverDestination(destinations ...SaverDestination) *Runner {
	r.stateSaver.addDestinations(destinations...)
	return r
}

func (r *Runner) WithSingleShotMode(enabled bool) RunnerInterface {
	if enabled {
		return NewSingleShotRunner(r)
	}
	return r
}

func (r *Runner) switchInfrastructureUtilityIsRunning() {
	atomic.AddInt32(&r.infrastructureUtilityRunningCounter, 1)
}

func (r *Runner) checkInfrastructureUtilityIsRunning() bool {
	return (atomic.LoadInt32(&r.infrastructureUtilityRunningCounter) % 2) > 0
}

// traceStateAndVars is intentionally a no-op: tfvars and the state file contain
// plaintext secrets (cloud credentials, SSH keys, passwords, tokens) and must
// never be exported as span attributes/events to a telemetry collector.
func (r *Runner) traceStateAndVars(_ ottrace.Span) {}

func (r *Runner) Init(ctx context.Context) error {
	if r.stopped {
		return ErrRunnerStopped
	}

	ctx, span := telemetry.StartSpan(ctx, "runner.Init")
	defer span.End()
	span.SetAttributes(
		otattribute.String("runner.name", r.name),
		otattribute.String("runner.step", string(r.infraExecutor.Step())),
	)
	r.traceStateAndVars(span)

	if r.statePath == "" {
		// Save state directly in the cache to prevent state loss
		stateName := r.stateName()
		r.statePath = r.stateCache.GetPath(stateName)

		hasState, err := r.stateCache.InCache(ctx, stateName)
		if err != nil {
			return err
		}

		if hasState {
			dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf("Cached infrastructure state found:\n\t%s", r.statePath))
			if !r.allowedCachedState {
				var isConfirm bool
				switch r.useTfCache {
				case options.UseStateCacheYes:
					isConfirm = true
				case options.UseStateCacheNo:
					isConfirm = false
				default:
					isConfirm = r.confirm().
						WithMessage("Do you want to continue with infrastructure state from local cache?").
						WithYesByDefault().
						Ask()
				}

				if !isConfirm {
					return ErrInfrastructurePipelineAborted
				}
			}

			stateData, err := r.stateCache.Load(ctx, stateName)
			if err != nil {
				return err
			}

			if len(stateData) > 0 {
				err := fs.WriteContentIfNeed(r.statePath, stateData)
				if err != nil {
					err := fmt.Errorf("Can't write infrastructure state for runner %s: %s", r.infraExecutor.Step(), err)
					dhlog.FromContext(ctx).ErrorContext(ctx, fmt.Sprint(err))
					return err
				}
			}
		}
	}

	// If statePath still empty, it means that something wrong with cache. Let's create file for the state in tmp directory.
	if r.statePath == "" {
		r.WithState(nil)
	}

	return dhlog.RunProcess(ctx, dhlog.FromContext(ctx), "infrastructure init ...", func(ctx context.Context) error {
		_, err := r.execInfrastructureUtility(ctx, func(ctx context.Context) (int, error) {
			err := r.infraExecutor.Init(ctx)
			return 0, err
		})

		return err
	})
}

func (r *Runner) stateName() string {
	return fmt.Sprintf("%s.tfstate", r.name)
}

func (r *Runner) getHook() InfraActionHook {
	if govalue.IsNil(r.hook) {
		return &DummyHook{}
	}

	return r.hook
}

func (r *Runner) runBeforeActionAndWaitReady(ctx context.Context) error {
	hook := r.getHook()

	runPostAction, err := hook.BeforeAction(ctx, r)
	if err != nil {
		return err
	}

	if err := hook.IsReady(); err != nil {
		var resErr *multierror.Error
		resErr = multierror.Append(resErr, err)

		if runPostAction {
			// No infrastructure action ran: this is the readiness gate before one.
			err := hook.AfterAction(ctx, r, nil)
			if err != nil {
				resErr = multierror.Append(resErr, err)
			}
		}

		return resErr.ErrorOrNil()
	}

	return nil
}

func (r *Runner) isSkipChanges(_ context.Context) (bool, error) {
	// first verify destructive change
	if r.changesInPlan == plan.HasDestructiveChanges && r.changeSettings.AutoDismissDestructive {
		// skip plan
		return true, nil
	}

	if r.changesInPlan == plan.HasNoChanges {
		// if plan has not changes we will run apply
		return false, nil
	}

	if r.changeSettings.AutoDismissChanges {
		return false, ErrInfrastructureApplyAborted
	}

	if !r.changeSettings.AutoApprove {
		if !r.confirm().WithMessage("Do you want to CHANGE objects state in the cloud?").Ask() {
			if r.changeSettings.SkipChangesOnDeny {
				return true, nil
			}
			return false, ErrInfrastructureApplyAborted
		}
	}

	return false, nil
}

// refreshVariablesAndReplanBeforeVMDestruction rebuilds a plan that destroys a VM
// with fresh variables, so the new VM gets an up-to-date cloud config. Plans
// that will not be applied anyway are left alone.
func (r *Runner) refreshVariablesAndReplanBeforeVMDestruction(ctx context.Context) error {
	if r.variablesRefresher == nil ||
		r.changesInPlan != plan.HasDestructiveChanges ||
		!r.hasVMDestruction ||
		r.changeSettings.AutoDismissDestructive ||
		r.changeSettings.AutoDismissChanges {
		return nil
	}

	if r.variablesPath == "" {
		return errors.New("cannot refresh infrastructure variables: variables path is empty")
	}

	variablesData, err := r.variablesRefresher(ctx)
	if err != nil {
		return fmt.Errorf("failed to refresh infrastructure variables before VM destruction: %w", err)
	}

	if len(variablesData) == 0 {
		return errors.New("refreshed infrastructure variables are empty")
	}

	if err := os.WriteFile(r.variablesPath, variablesData, 0o600); err != nil {
		return fmt.Errorf("failed to write refreshed infrastructure variables: %w", err)
	}

	r.variablesData = variablesData

	dhlog.FromContext(ctx).InfoContext(
		ctx,
		"Infrastructure variables refreshed; rebuilding plan before VM destruction. The rebuilt plan is the one to be applied.",
	)

	oldPlanPath := r.planPath
	if err := r.Plan(ctx, false, false); err != nil {
		return fmt.Errorf("failed to rebuild infrastructure plan with refreshed variables: %w", err)
	}

	if oldPlanPath != "" && oldPlanPath != r.planPath {
		if err := os.Remove(oldPlanPath); err != nil {
			dhlog.FromContext(ctx).WarnContext(ctx, fmt.Sprintf("Can't remove previous plan file '%s': %v", oldPlanPath, err))
		}
	}

	return nil
}

func (r *Runner) Apply(ctx context.Context) error {
	if r.stopped {
		return ErrRunnerStopped
	}

	ctx, span := telemetry.StartSpan(ctx, "runner.Apply")
	defer span.End()
	span.SetAttributes(
		otattribute.String("runner.name", r.name),
		otattribute.String("runner.step", string(r.infraExecutor.Step())),
	)
	r.traceStateAndVars(span)

	return dhlog.RunProcess(ctx, dhlog.FromContext(ctx), "infrastructure apply ...", func(ctx context.Context) error {
		// The operator must confirm the plan that is applied, so the refreshed
		// plan is built and shown before the question.
		if err := r.refreshVariablesAndReplanBeforeVMDestruction(ctx); err != nil {
			return err
		}

		skip, err := r.isSkipChanges(ctx)
		if err != nil {
			return err
		}
		if skip {
			dhlog.FromContext(ctx).InfoContext(ctx, "Skipping infrastructure apply.")
			return nil
		}

		if !govalue.IsNil(r.stateChecker) {
			err = dhlog.RunProcess(ctx, dhlog.FromContext(ctx), "infrastructure state check before apply...", func(ctx context.Context) error {
				if r.statePath == "" {
					dhlog.FromContext(ctx).InfoContext(ctx, "Infrastructure state path is empty. Skipping infrastructure state check.")
					return nil
				}

				st, err := os.ReadFile(r.statePath)
				if err != nil {
					if os.IsNotExist(err) {
						dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("State file %s not found, probably applying with a new resource. Skipping check.", r.statePath))
						return nil
					}
					return err
				}

				return r.stateChecker(st)
			})
			if err != nil {
				return err
			}
		}

		if r.changesInPlan != plan.HasNoChanges {
			if err := r.runBeforeActionAndWaitReady(ctx); err != nil {
				return err
			}
		}

		err = r.stateSaver.Start(ctx, r)
		if err != nil {
			return err
		}
		defer r.stateSaver.Stop(ctx)

		_, err = r.execInfrastructureUtility(ctx, func(ctx context.Context) (int, error) {
			err := r.infraExecutor.Apply(ctx, ApplyOpts{
				StatePath:     r.statePath,
				PlanPath:      r.planPath,
				VariablesPath: r.variablesPath,
			})
			return 0, err
		})

		actionErr := err

		var errRes *multierror.Error
		errRes = multierror.Append(errRes, actionErr)

		// The post action runs even when the utility failed - a partial apply can still have
		// recreated the VM, and the bookkeeping that follows it has to happen either way - but
		// it is told what happened, so that the parts of it that wait on the action's result
		// can stand down. See InfraActionHook.AfterAction.
		err = r.getHook().AfterAction(ctx, r, actionErr)
		errRes = multierror.Append(errRes, err)

		return errRes.ErrorOrNil()
	})
}

func (r *Runner) ShowPlan(ctx context.Context) ([]byte, error) {
	if r.stopped {
		return nil, ErrRunnerStopped
	}

	rawPlan, err := r.infraExecutor.Show(ctx, ShowOpts{
		PlanPath: r.GetPlanPath(),
	})
	if err != nil {
		if ee, ok := errors.AsType[*exec.ExitError](err); ok {
			err = fmt.Errorf("%s\n%v", string(ee.Stderr), err)
		}
		return nil, fmt.Errorf("Can't get infrastructure plan for %q\n%v", r.GetPlanPath(), err)
	}

	return rawPlan, nil
}

func (r *Runner) Plan(ctx context.Context, destroy, noout bool) error {
	if r.stopped {
		return ErrRunnerStopped
	}

	r.changesInPlan = plan.HasNoChanges
	r.planDestructiveChanges = nil
	r.hasVMDestruction = false

	ctx, span := telemetry.StartSpan(ctx, "runner.Plan")
	defer span.End()
	span.SetAttributes(
		otattribute.String("runner.name", r.name),
		otattribute.String("runner.step", string(r.infraExecutor.Step())),
		otattribute.Bool("runner.destroy", destroy),
	)
	r.traceStateAndVars(span)

	return dhlog.RunProcess(ctx, dhlog.FromContext(ctx), "infrastructure plan ...", func(ctx context.Context) error {
		tmpFile, err := os.CreateTemp(r.infraExecutor.GetStatesDir(), string(r.infraExecutor.Step())+deckhousePlanSuffix)
		if err != nil {
			return fmt.Errorf("Can't create temp file for plan: %w", err)
		}
		// Only the name is needed: the infrastructure utility writes the plan itself.
		_ = tmpFile.Close()
		// A failed plan never becomes r.planPath, so nothing else would remove its file.
		defer func() {
			if r.planPath != tmpFile.Name() {
				_ = os.Remove(tmpFile.Name())
			}
		}()

		exitCode, err := r.execInfrastructureUtility(ctx, func(ctx context.Context) (int, error) {
			return r.infraExecutor.Plan(ctx, PlanOpts{
				StatePath:        r.statePath,
				Destroy:          destroy,
				VariablesPath:    r.variablesPath,
				OutPath:          tmpFile.Name(),
				DetailedExitCode: true,
				NoOutput:         noout,
			})
		})

		// todo need refactor
		if exitCode == infraexec.HasChangesExitCode {
			r.changesInPlan = plan.HasChanges
			if noout {
				destructiveChanged, err := r.planHasDestructiveChanges(ctx, tmpFile.Name())
				if err != nil {
					return err
				}
				if destructiveChanged {
					r.changesInPlan = plan.HasDestructiveChanges
				}
			} else {
				report, err := r.getPlanDestructiveChanges(ctx, tmpFile.Name())
				if err != nil {
					return err
				}
				if report.changes != nil {
					r.changesInPlan = plan.HasDestructiveChanges
					r.planDestructiveChanges = report.changes
					r.hasVMDestruction = report.hasVMChanges
				}
			}
		} else if err != nil {
			return err
		}

		r.planPath = tmpFile.Name()

		return nil
	})
}

func (r *Runner) DebugPlanTarget(ctx context.Context, destroy bool, step, target string) (string, error) {
	if r.stopped {
		return "", ErrRunnerStopped
	}

	executorStep := string(r.infraExecutor.Step())

	if destroy {
		dhlog.FromContext(ctx).InfoContext(ctx, strings.TrimRight(fmt.Sprintf(
			"Skipping debug plan for destroy: passed step %s; executor step %s; target '%s'\n",
			step,
			executorStep,
			target,
		), "\n"))
		return "", nil
	}

	if step != executorStep || target == "" {
		dhlog.FromContext(ctx).InfoContext(ctx, strings.TrimRight(fmt.Sprintf(
			"Skipping debug plan: passed step %s; executor step %s; target '%s'\n",
			step,
			executorStep,
			target,
		), "\n"))
		return "", nil
	}

	processName := fmt.Sprintf("infrastructure debug plan for %s...", target)

	res := ""
	return res, dhlog.RunProcess(ctx, dhlog.FromContext(ctx), processName, func(ctx context.Context) error {
		tmpFile, err := os.CreateTemp(r.infraExecutor.GetStatesDir(), string(r.infraExecutor.Step())+deckhouseDebugPlanSuffix)
		if err != nil {
			return fmt.Errorf("Can't create temp file for debug plan: %w", err)
		}

		tmpFileName := tmpFile.Name()

		defer func() {
			if err := os.Remove(tmpFileName); err != nil {
				dhlog.FromContext(ctx).WarnContext(ctx, fmt.Sprintf("Can't remove debug plan file '%s' for target %s: %v", tmpFileName, target, err))
			}
		}()

		planExitCode, err := r.execInfrastructureUtility(ctx, func(ctx context.Context) (int, error) {
			return r.infraExecutor.Plan(ctx, PlanOpts{
				StatePath:     r.statePath,
				Destroy:       false,
				VariablesPath: r.variablesPath,
				OutPath:       tmpFileName,
				Target:        target,
			})
		})
		if err != nil {
			return fmt.Errorf("Can't get infrastructure plan for %s: '%w'. Exit code %d", target, err, planExitCode)
		}

		resBytes, err := r.infraExecutor.Show(ctx, ShowOpts{
			PlanPath:      tmpFileName,
			ShowSensitive: true,
		})
		if err != nil {
			return fmt.Errorf("Can't show infrastructure plan for %s: %w\nOutput:\n%s\n", target, err, string(resBytes))
		}

		res = string(resBytes)

		return nil
	})
}

func (r *Runner) GetInfrastructureOutput(ctx context.Context, output string) ([]byte, error) {
	if r.stopped {
		return nil, ErrRunnerStopped
	}

	if r.statePath == "" {
		return nil, fmt.Errorf("No state found, try running infrastructure apply first")
	}

	var result []byte

	_, err := r.execInfrastructureUtility(ctx, func(ctx context.Context) (int, error) {
		res, err := r.infraExecutor.Output(ctx, OutputOpts{
			StatePath: r.statePath,
			OutFields: []string{output},
		})
		if err != nil {
			return -1, err
		}

		result = res
		return 0, nil
	})
	if err != nil {
		if ee, ok := errors.AsType[*exec.ExitError](err); ok {
			err = fmt.Errorf("%s\n%v", string(ee.Stderr), err)
		}
		return nil, fmt.Errorf("Can't get infrastructure output for %q\n%v", output, err)
	}

	return result, nil
}

func (r *Runner) Destroy(ctx context.Context) error {
	if r.stopped {
		return ErrRunnerStopped
	}

	if r.statePath == "" {
		return fmt.Errorf("No state found, try running infrastructure apply first")
	}

	if r.changeSettings.AutoDismissChanges {
		return ErrInfrastructureApplyAborted
	}

	if r.changeSettings.AutoDismissDestructive {
		dhlog.FromContext(ctx).InfoContext(ctx, "Infrastructure destroy skipped.")
		return nil
	}

	_, err := r.execInfrastructureUtility(ctx, func(ctx context.Context) (int, error) {
		_, err := r.infraExecutor.Plan(ctx, PlanOpts{
			Destroy:       true,
			StatePath:     r.statePath,
			VariablesPath: r.variablesPath,
		})

		return 0, err
	})
	if err != nil {
		return fmt.Errorf("Cannot prepare terraform destroy plan: %w", err)
	}

	if !r.changeSettings.AutoApprove {
		if !r.confirm().WithMessage("Do you want to DELETE objects from the cloud?").Ask() {
			return fmt.Errorf("Infrastructure destroy aborted.")
		}
	}

	err = r.runBeforeActionAndWaitReady(ctx)
	if err != nil {
		return err
	}

	return dhlog.RunProcess(ctx, dhlog.FromContext(ctx), "infrastructure destroy ...", func(ctx context.Context) error {
		err := r.stateSaver.Start(ctx, r)
		if err != nil {
			return err
		}
		defer r.stateSaver.Stop(ctx)

		_, err = r.execInfrastructureUtility(ctx, func(ctx context.Context) (int, error) {
			err := r.infraExecutor.Destroy(ctx, DestroyOpts{
				StatePath:     r.statePath,
				VariablesPath: r.variablesPath,
			})

			return 0, err
		})

		actionErr := err

		var errRes *multierror.Error
		errRes = multierror.Append(errRes, actionErr)

		// The post action runs even when the utility failed - a partial apply can still have
		// recreated the VM, and the bookkeeping that follows it has to happen either way - but
		// it is told what happened, so that the parts of it that wait on the action's result
		// can stand down. See InfraActionHook.AfterAction.
		err = r.getHook().AfterAction(ctx, r, actionErr)
		errRes = multierror.Append(errRes, err)

		return errRes.ErrorOrNil()
	})
}

func (r *Runner) ResourcesQuantityInState() int {
	if r.statePath == "" {
		return 0
	}

	ctx := context.Background()

	data, err := os.ReadFile(r.statePath)
	if err != nil {
		dhlog.FromContext(ctx).ErrorContext(ctx, fmt.Sprint(err))
		return 0
	}

	var st struct {
		Resources []json.RawMessage `json:"resources"`
	}
	err = json.Unmarshal(data, &st)
	if err != nil {
		dhlog.FromContext(ctx).ErrorContext(ctx, fmt.Sprintf("ResourcesQuantityInState cannot parse state: %v", err))
		return 0
	}

	return len(st.Resources)
}

func (r *Runner) GetState() ([]byte, error) {
	return os.ReadFile(r.statePath)
}

func (r *Runner) GetStep() Step {
	return r.infraExecutor.Step()
}

func (r *Runner) GetChangesInPlan() int {
	return r.changesInPlan
}

func (r *Runner) HasVMDestruction() bool {
	return r.hasVMDestruction
}

func (r *Runner) GetPlanDestructiveChanges() *plan.DestructiveChanges {
	return r.planDestructiveChanges
}

func (r *Runner) GetPlanPath() string {
	return r.planPath
}

// Stop interrupts the current runner command and sets
// a flag to prevent executions of next runner commands.
func (r *Runner) Stop() {
	if r.checkInfrastructureUtilityIsRunning() && !r.stopped {
		ctx := context.Background()
		dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Runner Stop is called for %s.", r.name))
		r.infraExecutor.Stop()
	}
	r.stopped = true
	// Wait until the running infra utility command stops.
	for r.checkInfrastructureUtilityIsRunning() {
		time.Sleep(50 * time.Millisecond)
	}
	// Wait until the StateSaver saves the Secret for Apply and Destroy commands.
	if r.stateSaver.IsStarted() {
		<-r.stateSaver.DoneCh()
	}
}

func (r *Runner) execInfrastructureUtility(ctx context.Context, executor func(ctx context.Context) (int, error)) (int, error) {
	if r.checkInfrastructureUtilityIsRunning() {
		return 0, fmt.Errorf("Infrastructure utility has already been executed.")
	}

	r.switchInfrastructureUtilityIsRunning()
	defer r.switchInfrastructureUtilityIsRunning()
	exitCode, err := executor(ctx)
	dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf("Infrastructure runner %q process exited.", r.infraExecutor.Step()))

	return exitCode, err
}

func (r *Runner) getPlanDestructiveChanges(ctx context.Context, planFile string) (*destructiveChangesReport, error) {
	var result []byte
	var providerName string
	var hasVMChange bool

	_, err := r.execInfrastructureUtility(ctx, func(ctx context.Context) (int, error) {
		res, err := r.infraExecutor.Show(ctx, ShowOpts{
			PlanPath: planFile,
		})
		if err != nil {
			return 0, err
		}

		result = res
		return 0, nil
	})
	if err != nil {
		if ee, ok := errors.AsType[*exec.ExitError](err); ok {
			err = fmt.Errorf("%s\n%v", string(ee.Stderr), err)
		}
		return nil, fmt.Errorf("Can't get infrastructure plan for %q\n%v", planFile, err)
	}

	var pl plan.InfrastructurePlan
	if err := json.Unmarshal(result, &pl); err != nil {
		return nil, err
	}

	var destructiveChanges *plan.DestructiveChanges
	getOrCreateDestructiveChanges := func() *plan.DestructiveChanges {
		if destructiveChanges == nil {
			destructiveChanges = &plan.DestructiveChanges{}
		}
		return destructiveChanges
	}

	for _, resource := range pl.ResourceChanges {
		if resource.HasAction(plan.ActionDelete) {
			if providerName == "" && resource.ProviderName != "" {
				providerName = resource.ProviderName
			}
			if !hasVMChange {
				hasVMChange = r.infraExecutor.IsVMChange(resource)
			}
			if resource.HasAction(plan.ActionCreate) {
				// recreate
				getOrCreateDestructiveChanges().ResourcesRecreated = append(getOrCreateDestructiveChanges().ResourcesRecreated, plan.ValueChange{
					CurrentValue: resource.Change.Before,
					NextValue:    resource.Change.After,
					Type:         resource.Type,
				})
			} else {
				getOrCreateDestructiveChanges().ResourcesDeleted = append(getOrCreateDestructiveChanges().ResourcesDeleted, plan.ValueChange{
					CurrentValue: resource.Change.Before,
					Type:         resource.Type,
				})
			}
		}
	}
	dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("HasVMDestruction: %v", hasVMChange))
	return &destructiveChangesReport{
		changes:      destructiveChanges,
		hasVMChanges: hasVMChange,
	}, nil
}

func (r *Runner) planHasDestructiveChanges(ctx context.Context, planFile string) (bool, error) {
	var result []string

	_, err := r.execInfrastructureUtility(ctx, func(ctx context.Context) (int, error) {
		res, err := r.infraExecutor.GetActions(ctx, planFile)
		if err != nil {
			return 0, err
		}

		result = res
		return 0, nil
	})
	if err != nil {
		if ee, ok := errors.AsType[*exec.ExitError](err); ok {
			err = fmt.Errorf("%s\n%v", string(ee.Stderr), err)
		}
		return false, fmt.Errorf("can't get infrastructure plan for %q\n%v", planFile, err)
	}

	if slices.Contains(result, "delete") {
		return true, nil
	}

	return false, nil
}
