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

package dhctl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"

	libcon "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg"
	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	"github.com/google/uuid"
	otcodes "go.opentelemetry.io/otel/codes"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/deckhouse/deckhouse/dhctl/pkg/operations/bootstrap"
	"github.com/deckhouse/deckhouse/dhctl/pkg/operations/phases"
	pb "github.com/deckhouse/deckhouse/dhctl/pkg/server/pb/dhctl"
	"github.com/deckhouse/deckhouse/dhctl/pkg/server/pkg/fsm"
	"github.com/deckhouse/deckhouse/dhctl/pkg/server/pkg/helper"
	"github.com/deckhouse/deckhouse/dhctl/pkg/server/pkg/logger"
	"github.com/deckhouse/deckhouse/dhctl/pkg/server/pkg/util"
	"github.com/deckhouse/deckhouse/dhctl/pkg/server/pkg/util/callback"
	"github.com/deckhouse/deckhouse/dhctl/pkg/system/providerinitializer"
	"github.com/deckhouse/deckhouse/dhctl/pkg/telemetry"
)

type bootstrapParams struct {
	request      *pb.BootstrapStart
	switchPhase  phases.DefaultOnPhaseFunc
	sendProgress phases.OnProgressFunc
	sendCh       chan *pb.BootstrapResponse
}

func (p *bootstrapParams) loggerWidth() int {
	return int(p.request.Options.LogWidth)
}

func (p *bootstrapParams) loggerOptions(ctx context.Context) logger.Options {
	return initLoggerOptions(ctx, &initLoggerOptionsParams[*pb.BootstrapResponse]{
		sendCh: p.sendCh,
		consumer: func(lines []string) *pb.BootstrapResponse {
			return &pb.BootstrapResponse{Message: &pb.BootstrapResponse_Logs{Logs: &pb.Logs{Logs: lines}}}
		},
		attributesProvider: p,
	})
}

func (s *Service) Bootstrap(server pb.DHCTL_BootstrapServer) error {
	ctx, cancel := operationCtx(server)
	defer cancel()

	logger.L(ctx).Info("started")

	f := fsm.New("initial", s.bootstrapServerTransitions())

	doneCh := make(chan struct{})
	internalErrCh := make(chan error, internalErrChBufferSize)
	receiveCh := make(chan *pb.BootstrapRequest)
	sendCh := make(chan *pb.BootstrapResponse)
	phaseSwitcher := &fsmPhaseSwitcher[*pb.BootstrapResponse, any]{
		f: f, dataFunc: s.bootstrapSwitchPhaseData, sendCh: sendCh, next: make(chan error),
	}
	pt := progressTracker[*pb.BootstrapResponse]{
		sendCh: sendCh,
		dataFunc: func(progress phases.Progress) *pb.BootstrapResponse {
			return &pb.BootstrapResponse{Message: &pb.BootstrapResponse_Progress{Progress: convertProgress(progress)}}
		},
	}

	startReceiver[*pb.BootstrapRequest, *pb.BootstrapResponse](server, receiveCh, doneCh, internalErrCh)
	startSender[*pb.BootstrapRequest, *pb.BootstrapResponse](server, sendCh, internalErrCh)

connectionProcessor:
	for {
		select {
		case <-doneCh:
			logger.L(ctx).Info("finished")
			return nil

		case err := <-internalErrCh:
			logger.L(ctx).Error("finished with internal error", logger.Err(err))
			return status.Errorf(codes.Internal, "%s", err)

		case request := <-receiveCh:
			logger.L(ctx).Info(
				"processing BootstrapRequest",
				slog.String("message", fmt.Sprintf("%T", request.Message)),
			)
			switch message := request.Message.(type) {
			case *pb.BootstrapRequest_Start:
				err := f.Event("start")
				if err != nil {
					logger.L(ctx).Error("got unprocessable message",
						logger.Err(err), slog.String("message", fmt.Sprintf("%T", message)))
					continue connectionProcessor
				}
				go func() {
					result := s.bootstrapSafe(ctx, &bootstrapParams{
						request:      message.Start,
						switchPhase:  phaseSwitcher.switchPhase(ctx),
						sendProgress: pt.sendProgress(ctx),
						sendCh:       sendCh,
					})
					_ = sendResponse(server.Context(), sendCh, &pb.BootstrapResponse{Message: &pb.BootstrapResponse_Result{Result: result}})
				}()

			case *pb.BootstrapRequest_Continue:
				err := f.Event("toNextPhase")
				if err != nil {
					logger.L(ctx).Error("got unprocessable message",
						logger.Err(err), slog.String("message", fmt.Sprintf("%T", message)))
					continue connectionProcessor
				}
				switch message.Continue.Continue {
				case pb.Continue_CONTINUE_UNSPECIFIED:
					sendPhaseSwitch(ctx, phaseSwitcher.next, errors.New("bad continue message"))
				case pb.Continue_CONTINUE_NEXT_PHASE:
					sendPhaseSwitch(ctx, phaseSwitcher.next, nil)
				case pb.Continue_CONTINUE_STOP_OPERATION:
					sendPhaseSwitch(ctx, phaseSwitcher.next, phases.ErrStopOperationCondition)
				case pb.Continue_CONTINUE_ERROR:
					sendPhaseSwitch(ctx, phaseSwitcher.next, errors.New(message.Continue.Err))
				}

			case *pb.BootstrapRequest_Cancel:
				cancel()

			default:
				logger.L(ctx).Error("got unprocessable message",
					slog.String("message", fmt.Sprintf("%T", message)))
				continue connectionProcessor
			}
		}
	}
}

// keep named return to keep same defered recover behavior
//
//nolint:nonamedreturns
func (s *Service) bootstrapSafe(ctx context.Context, p *bootstrapParams) (result *pb.BootstrapResult) {
	defer func() {
		if r := recover(); r != nil {
			lastState, err := panicResult(ctx, r)
			result = &pb.BootstrapResult{State: string(lastState), Err: err.Error()}
		}
	}()

	return s.bootstrap(ctx, p)
}

func (s *Service) bootstrap(ctx context.Context, p *bootstrapParams) *pb.BootstrapResult {
	ctx, span := telemetry.StartSpan(ctx, "grpc.bootstrap")
	defer span.End()

	// grpc.bootstrap is the root span of a commander-driven run; tag it with the
	// commander identity so the whole trace is filterable by it.
	span.SetAttributes(telemetry.CommanderSpanAttributes(
		p.request.Options.CommanderMode,
		p.request.Options.CommanderUuid,
	)...)

	var err error

	cleanuper := callback.NewCallback()
	defer func() { _ = cleanuper.Call() }()

	ctx = initDhctlLoggerCtx(ctx, p)

	opts, err := newRequestOptions(
		s.params.CacheDir,
		p.request.Options.CommonOptions,
		p.request.Options.ResourcesTimeout.AsDuration(),
		p.request.Options.DeckhouseTimeout.AsDuration(),
	)
	if err != nil {
		return &pb.BootstrapResult{Err: err.Error()}
	}

	logBeforeExit := logInformationAboutInstance(ctx, s.params)
	defer logBeforeExit()

	loggerFor.LogErrorF(
		"CONFIGS!, %s\n\n%s\n\n%s\n\n%s\n\n%s\n\n",
		p.request.ClusterConfig,
		p.request.InitConfig,
		p.request.ProviderSpecificClusterConfig,
		p.request.InitResources,
		p.request.Resources,
	)

	var (
		configPaths             []string
		configPath              string
		postBootstrapScriptPath string
		cleanup                 func() error
	)
	err = dhlog.RunProcess(ctx, dhlog.FromContext(ctx), "Preparing configuration", func(ctx context.Context) error {
		for _, cfg := range []string{
			p.request.ClusterConfig,
			p.request.InitConfig,
			p.request.ProviderSpecificClusterConfig,
			p.request.InitResources,
			p.request.Resources,
		} {
			if len(cfg) == 0 {
				continue
			}

			configPath, cleanup, err = util.WriteDefaultTempFile([]byte(cfg))
			cleanuper.Add(cleanup)
			if err != nil {
				return fmt.Errorf("failed to write configuration: %w", err)
			}

			configPaths = append(configPaths, configPath)
		}

		postBootstrapScriptPath, cleanup, err = preparePostBootstrapScript(p.request.PostBootstrapScript)
		cleanuper.Add(cleanup)
		if err != nil {
			return err
		}

		return nil
	})
	if err != nil {
		return &pb.BootstrapResult{Err: err.Error()}
	}

	var initialState phases.DhctlState
	err = dhlog.RunProcess(ctx, dhlog.FromContext(ctx), "Preparing DHCTL state", func(ctx context.Context) error {
		if p.request.State != "" {
			err = json.Unmarshal([]byte(p.request.State), &initialState)
			if err != nil {
				return fmt.Errorf("unmarshalling dhctl state: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return &pb.BootstrapResult{Err: err.Error()}
	}

	var sshProviderInitializer *providerinitializer.SSHProviderInitializer
	var kubeProvider libcon.KubeProvider
	err = dhlog.RunProcess(ctx, dhlog.FromContext(ctx), "Preparing SSH client", func(ctx context.Context) error {
		sshProviderInitializer, kubeProvider, cleanup, err = helper.CreateProviders(ctx, p.request.ConnectionConfig, s.params.IsDebug, s.params.TmpDir, helper.AllowMissingHostsFromCache(), helper.AllowMissingConnectionConfig(), helper.WithKubeConfig(p.request.Kubeconfig))
		if err != nil {
			return fmt.Errorf("preparing providers: %w", err)
		}
		cleanuper.Add(cleanup)

		return nil
	})
	if err != nil {
		return &pb.BootstrapResult{Err: err.Error()}
	}

	var commanderUUID uuid.UUID
	if p.request.Options.CommanderUuid != "" {
		commanderUUID, err = uuid.Parse(p.request.Options.CommanderUuid)
		if err != nil {
			return &pb.BootstrapResult{Err: fmt.Errorf("unable to parse commander uuid: %w", err).Error()}
		}
	}

	opts.Global.ConfigPaths = configPaths
	opts.Bootstrap.PostBootstrapScriptPath = postBootstrapScriptPath
	opts.Bootstrap.SkipPhases = p.request.Options.SkipPhases

	span.SetAttributes(opts.ToSpanAttributes()...)

	bootstrapper := bootstrap.NewClusterBootstrapper(ctx, &bootstrap.Params{
		InitialState:               initialState,
		ResetInitialState:          true,
		DisableBootstrapClearCache: true,
		OnPhaseFunc:                p.switchPhase,
		OnProgressFunc:             p.sendProgress,
		CommanderMode:              p.request.Options.CommanderMode,
		CommanderUUID:              commanderUUID,
		KubernetesInitParams:       nil,
		TmpDir:                     s.params.TmpDir,
		IsDebug:                    s.params.IsDebug,
		SSHProviderInitializer:     sshProviderInitializer,
		KubeProvider:               kubeProvider,
		Options:                    opts,
	})

	bootstrapErr := bootstrapper.Bootstrap(ctx)
	state, stateErr := extractLastState(ctx)

	err = errors.Join(bootstrapErr, stateErr)

	if err != nil {
		span.SetStatus(otcodes.Error, err.Error())
	} else {
		span.SetStatus(otcodes.Ok, "")
	}

	return &pb.BootstrapResult{State: string(state), Err: util.ErrToString(err)}
}

func (s *Service) bootstrapServerTransitions() []fsm.Transition {
	return []fsm.Transition{
		{
			Event:       "start",
			Sources:     []fsm.State{"initial"},
			Destination: "running",
		},
		{
			Event:       "wait",
			Sources:     []fsm.State{"running"},
			Destination: "waiting",
		},
		{
			Event:       "toNextPhase",
			Sources:     []fsm.State{"waiting"},
			Destination: "running",
		},
	}
}

func (s *Service) bootstrapSwitchPhaseData(onPhaseData phases.OnPhaseFuncData[any]) (*pb.BootstrapResponse, error) {
	return &pb.BootstrapResponse{
		Message: &pb.BootstrapResponse_PhaseEnd{
			PhaseEnd: &pb.BootstrapPhaseEnd{
				CompletedPhase:      string(onPhaseData.CompletedPhase),
				CompletedPhaseState: onPhaseData.CompletedPhaseState,
				NextPhase:           string(onPhaseData.NextPhase),
				NextPhaseCritical:   onPhaseData.NextPhaseCritical,
			},
		},
	}, nil
}

func preparePostBootstrapScript(script string) (string, func() error, error) {
	if strings.TrimSpace(script) == "" {
		return "", nil, nil
	}

	path, cleanup, err := util.WriteDefaultTempFile([]byte(script))
	if err != nil {
		return "", cleanup, fmt.Errorf("failed to write post bootstrap script: %w", err)
	}

	if err := os.Chmod(path, 0o555); err != nil {
		return "", cleanup, fmt.Errorf("failed to chmod post bootstrap script: %w", err)
	}

	return path, cleanup, nil
}
