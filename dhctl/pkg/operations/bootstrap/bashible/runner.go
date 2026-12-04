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

package bashible

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"strconv"
	"strings"
	"time"

	libcon "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg"
	libconutils "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg/ssh/utils"
	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/retry"
	"go.opentelemetry.io/otel/trace"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app"
	"github.com/deckhouse/deckhouse/dhctl/pkg/app/options"
	"github.com/deckhouse/deckhouse/dhctl/pkg/telemetry"
	"github.com/deckhouse/deckhouse/dhctl/pkg/telemetry/relay"
)

const (
	endPipelineFileMark = app.NodeDeckhouseDirectoryPath + "/first-control-plane-bashible-ran"
)

var (
	alreadyRunDefaultOpts = retry.AttemptsWithWaitOpts(300, 1*time.Second)
	prepareDefaultOpts    = retry.AttemptsWithWaitOpts(300, 1*time.Second)
	// executeBundleDefaultOpts is how many times the whole bundle is started again. It was 100.
	//
	// A step that keeps failing is already bounded twice over — bashible stops it at
	// bashibleStepRetries, and lib-connection kills the bundle at its own limit of 10 repeats —
	// and BreakIf below stops the bundle being restarted for that reason at all. What is left
	// for this budget is a bundle that died for a reason a retry can fix: the SSH connection
	// dropping, the node rebooting, an upload failing. Ten attempts at those is generous, and
	// each one is a whole bundle run rather than a quick probe.
	executeBundleDefaultOpts   = retry.AttemptsWithWaitOpts(10, 1*time.Second)
	readFileForInfoDefaultOpts = retry.AttemptsWithWaitOpts(30, 1*time.Second)
)

// bashibleStepRetries is passed to bashible.sh as --max-retries, so a step that cannot succeed
// stops itself and says so:
//
//	ERROR: Failed to execute step 005_check_hostname, retry limit reached
//
// Without it MAX_RETRIES is unset and bashible's `until` loop around each step runs forever; the
// step ends only when lib-connection notices the step header repeating and kills the whole
// bundle, which surfaces as "Timeout step running" and names no step.
//
// It is below lib-connection's own limit of 10 on purpose: bashible has to reach its limit first,
// or the process is killed before it can report which step gave up.
const bashibleStepRetries = 8

type LoopsParams struct {
	AlreadyRun      retry.Params
	Prepare         retry.Params
	ExecuteBundle   retry.Params
	ReadFileForInfo retry.Params
}

type NodeInfo struct {
	NodeName string
	NodeIP   string
}

type Runner struct {
	logger        *slog.Logger
	nodeInterface libcon.Interface
	loopsParams   LoopsParams
}

func NewRunner(nodeInterface libcon.Interface, logger *slog.Logger) *Runner {
	return &Runner{
		nodeInterface: nodeInterface,
		logger:        logger,
	}
}

func (r *Runner) WithLoopParams(p LoopsParams) *Runner {
	r.loopsParams = p
	return r
}

func (r *Runner) Prepare(ctx context.Context) error {
	ctx, span := telemetry.StartSpan(ctx, "BashibleRunner.Prepare")
	defer span.End()

	if err := r.createDir(ctx, app.NodeDeckhouseDirectoryPath, "0755"); err != nil {
		return err
	}

	if err := r.createDir(ctx, app.DeckhouseNodeTmpPath, "1777"); err != nil {
		return err
	}

	// in end of pipeline steps bashible write "OK" to this file
	// we need creating it before because we do not want handle errors from cat
	return r.touchFile(ctx, endPipelineFileMark)
}

func (r *Runner) AlreadyRun(ctx context.Context) (bool, error) {
	loopParams := retry.SafeCloneOrNewParams(r.loopsParams.AlreadyRun, alreadyRunDefaultOpts...).
		Clone(
			retry.WithName("Checking whether Bashible already ran"),
			retry.WithLogger(dhlog.FromContext(ctx)),
		)

	isReady := false

	err := retry.NewLoopWithParams(loopParams).RunContext(ctx, func() error {
		cmd := r.nodeInterface.Command("cat", endPipelineFileMark)
		cmd.Sudo(ctx)
		cmd.WithTimeout(10 * time.Second)
		stdout, stderr, err := cmd.Output(ctx)
		if err != nil {
			return err
		}

		r.logger.DebugContext(ctx, fmt.Sprintf("cat %s stdout: '%s'; stderr: '%s'\n", endPipelineFileMark, stdout, stderr))

		isReady = strings.Contains(string(stdout), "OK")

		return nil
	})

	return isReady, err
}

func (r *Runner) ReadNodeInfo(ctx context.Context) (*NodeInfo, error) {
	res := NodeInfo{}

	infoFiles := map[string]*string{
		"/var/lib/bashible/discovered-node-name": &res.NodeName,
		"/var/lib/bashible/discovered-node-ip":   &res.NodeIP,
	}

	for fileName, resPointer := range infoFiles {
		loopParams := retry.SafeCloneOrNewParams(r.loopsParams.ReadFileForInfo, readFileForInfoDefaultOpts...).
			Clone(
				retry.WithName("Read info file %s", fileName),
				retry.WithLogger(dhlog.FromContext(ctx)),
			)

		err := retry.NewLoopWithParams(loopParams).
			RunContext(ctx, func() error {
				content, err := r.readFileWithSudo(ctx, fileName)
				if err != nil {
					return err
				}

				*resPointer = content

				return nil
			})

		if err != nil {
			return nil, err
		}
	}

	dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Got node info %+v", res))

	return &res, nil
}

func (r *Runner) readFileWithSudo(ctx context.Context, path string) (string, error) {
	cmd := r.nodeInterface.Command("cat", path)
	cmd.Sudo(ctx)
	cmd.WithTimeout(10 * time.Second)

	stdout, stderr, err := cmd.Output(ctx)
	if err != nil {
		return "", fmt.Errorf("read remote file %s: %w; stderr: %s", path, err, strings.TrimSpace(string(stderr)))
	}

	// gossh prefixes sudo stdout with SUDO-SUCCESS\n; strip before trimming whitespace.
	output := string(stdout)
	if idx := strings.LastIndex(output, "SUDO-SUCCESS"); idx >= 0 {
		output = output[idx+len("SUDO-SUCCESS"):]
	}

	return strings.TrimSpace(output), nil
}

type ExecuteBundleParams struct {
	BundleDir     string
	CommanderMode bool
	GlobalOpts    *options.GlobalOptions
}

func (r *Runner) ExecuteBundle(ctx context.Context, params ExecuteBundleParams) error {
	ctx, span := telemetry.StartSpan(ctx, "BashibleRunner.ExecuteBundle")
	defer span.End()

	loopParams := retry.SafeCloneOrNewParams(r.loopsParams.ExecuteBundle, executeBundleDefaultOpts...).
		Clone(
			retry.WithName("Execute bundle"),
			retry.WithLogger(dhlog.FromContext(ctx)),
		)

	var relaySpanUpdater = func(trace.Span) {}

	if telemetry.IsEnabled() {
		stopRelay, updateRelaySpan, err := relay.InitRelay(ctx, relay.RelayParams{
			TracerName: "bashible",
			Span:       span,
			Node:       r.nodeInterface,
			Logger:     r.logger,
			GlobalOpts: params.GlobalOpts,
		})
		if err != nil {
			return fmt.Errorf("init OTel relay: %w", err)
		}
		defer stopRelay()
		relaySpanUpdater = updateRelaySpan

		telemetryEnvs := fmt.Sprintf(
			"DHCTL_TELEMETRY_ENABLED=%t\nOTEL_RELAY_ADDRESS=%s\n",
			telemetry.IsEnabled(),
			fmt.Sprintf("http://%s:%s", relay.RelayAddress, relay.RelayPort),
		)
		writeTelemetryCmd := r.nodeInterface.Command(fmt.Sprintf("echo -e %q > /var/lib/bashible/telemetry.env", telemetryEnvs))
		writeTelemetryCmd.Sudo(ctx)

		if err := writeTelemetryCmd.Run(ctx); err != nil {
			r.logger.ErrorContext(ctx, fmt.Sprintf("failed to write telemetry.env: %v", err))
		}
	}

	return retry.NewLoopWithParams(loopParams).
		// lib-connection kills the bundle once one step has repeated more than its own limit, and
		// says so with ErrBundleTimeout. Restarting the bundle then runs the same step into the
		// same wall again: with the hundred bundle attempts this loop used to allow, that is a
		// thousand runs of the same failing step, and where the hundreds of identical
		// "FAIL Hostname '…'" lines come from (issue #15623). The error is worth reporting once,
		// and retrying not at all.
		//
		// The predicate is written out rather than built with retry.IsErr, which compares the
		// other way round and does not see through the wrapping attemptExecuteBundle adds.
		BreakIf(func(err error) bool { return errors.Is(err, libconutils.ErrBundleTimeout) }).
		RunContext(ctx, func() error {
			// we do not need to restart tunnel because we have HealthMonitor
			logger := r.logger

			logger.DebugContext(ctx, "Stopping Bashible if needed")

			if err := r.cleanupPreviousBashibleIfNeed(ctx); err != nil {
				return err
			}

			logger.DebugContext(ctx, "Starting Bashible bundle execution routine")

			return r.attemptExecuteBundle(ctx, params, relaySpanUpdater)
		})
}

func (r *Runner) attemptExecuteBundle(
	ctx context.Context,
	params ExecuteBundleParams,
	spanUpdater func(trace.Span),
) error {
	ctx, span := telemetry.StartSpan(ctx, "BashibleRunner.attemptExecuteBundle")
	defer span.End()

	// we need this, due to not create relay in every attempt, but we need to correct hook data from bashible
	spanUpdater(span)

	bundleCmd := r.nodeInterface.UploadScript("bashible.sh", "--local",
		"--max-retries", strconv.Itoa(bashibleStepRetries))
	bundleCmd.WithCleanupAfterExec(false)
	bundleCmd.Sudo()
	parentDir := params.BundleDir + "/var/lib"
	bundleDir := "bashible"

	_, err := bundleCmd.ExecuteBundle(ctx, parentDir, bundleDir)
	if err != nil {
		if ee, ok := errors.AsType[*exec.ExitError](err); ok {
			return fmt.Errorf("bundle '%s' error: %w\nstderr: %s", bundleDir, err, string(ee.Stderr))
		}

		return fmt.Errorf("bundle '%s' error: %w", bundleDir, err)
	}
	return nil
}

func (r *Runner) cleanupPreviousBashibleIfNeed(ctx context.Context) error {
	return dhlog.RunProcess(ctx, r.logger, "Clean up previous Bashible run if needed", func(context.Context) error {
		r.logger.DebugContext(ctx, "Getting Bashible PIDs")
		pids, err := r.getBashiblePIDs(ctx)
		if err != nil {
			return err
		}

		r.logger.DebugContext(ctx, fmt.Sprintf("Got Bashible PIDs: %v\n", pids))
		if len(pids) == 0 {
			r.logger.InfoContext(ctx, "Bashible instance not found. Starting it!")
			return nil
		}

		if err := r.killBashible(ctx, pids); err != nil {
			return err
		}

		return r.unlockBashible(ctx)
	})
}

func (r *Runner) getBashiblePIDs(ctx context.Context) ([]string, error) {
	logger := r.logger

	var psStrings []string
	h := func(l string) {
		psStrings = append(psStrings, l)
	}

	bashCmd := `ps a --no-headers -o args:64 -o "|%p"`
	cmd := r.nodeInterface.Command("bash", "-c", bashCmd)
	cmd.WithStdoutHandler(h)
	if err := r.runCmd(ctx, cmd, bashCmd); err != nil {
		return nil, err
	}

	var res []string
	for _, l := range psStrings {
		logger.DebugContext(ctx, fmt.Sprintf("ps string: '%s'\n", l))

		parts := strings.SplitN(l, "|", 2)
		if len(parts) < 2 {
			logger.DebugContext(ctx, "Skipping ps line without PID")
			continue
		}

		if !strings.Contains(parts[0], "bashible.sh") {
			continue
		}

		pid := strings.TrimSpace(parts[1])
		logger.DebugContext(ctx, fmt.Sprintf("Found bashible PID: %s\n", pid))

		res = append(res, pid)
	}

	return res, nil
}

func (r *Runner) killBashible(ctx context.Context, pids []string) error {
	cmd := r.nodeInterface.Command("kill", pids...)
	return r.runCmd(ctx, cmd, "kill"+strings.Join(pids, " "))
}

func (r *Runner) runCmd(ctx context.Context, cmd libcon.Command, desc string) error {
	cmd.Sudo(ctx)
	cmd.WithTimeout(10 * time.Second)
	if err := cmd.Run(ctx); err != nil {
		// ssh exits with the exit status of the remote command or with 255 if an error occurred.
		if ee, ok := errors.AsType[*exec.ExitError](err); ok {
			r.logger.DebugContext(ctx, fmt.Sprintf("'%s' got exit code: %d and stderr %s", desc, ee.ExitCode(), string(ee.Stderr)))
			if ee.ExitCode() == 255 {
				return err
			}

			return nil
		}
	}

	return nil
}

func (r *Runner) unlockBashible(ctx context.Context) error {
	cmd := r.nodeInterface.Command("rm", "-f", "/var/lock/bashible")
	return r.runCmd(ctx, cmd, "remove lock file")
}

func (r *Runner) createDir(ctx context.Context, dir, access string) error {
	loopParams := r.prepareLoopParams(ctx, dir)

	bashCmd := withUmask("mkdir -p -m %s %s", access, dir)

	err := retry.NewLoopWithParams(loopParams).RunContext(ctx, func() error {
		return r.runWithSH(ctx, bashCmd)
	})
	if err != nil {
		return fmt.Errorf("Cannot create %s directory: %w", dir, err)
	}

	return nil
}

func (r *Runner) touchFile(ctx context.Context, file string) error {
	loopParams := r.prepareLoopParams(ctx, file)

	bashCmd := withUmask("touch %s", file)

	err := retry.NewLoopWithParams(loopParams).RunContext(ctx, func() error {
		return r.runWithSH(ctx, bashCmd)
	})
	if err != nil {
		return fmt.Errorf("Cannot touch %s file: %w", file, err)
	}

	return nil
}

func (r *Runner) runWithSH(ctx context.Context, bashCmd string) error {
	cmd := r.nodeInterface.Command("sh", "-c", bashCmd)
	cmd.Sudo(ctx)
	cmd.WithTimeout(10 * time.Second)
	if err := cmd.Run(ctx); err != nil {
		return fmt.Errorf("ssh: %s: %w", bashCmd, err)
	}

	return nil
}

func (r *Runner) prepareLoopParams(ctx context.Context, target string) retry.Params {
	return retry.SafeCloneOrNewParams(r.loopsParams.Prepare, prepareDefaultOpts...).
		Clone(
			retry.WithName("Prepare %s", target),
			retry.WithLogger(dhlog.FromContext(ctx)),
		)
}

func withUmask(f string, args ...any) string {
	return fmt.Sprintf("umask 0022 ; "+f, args...)
}
