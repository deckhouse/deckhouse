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

package static

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"

	libcon "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg/ssh/session"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg/ssh/testssh"
	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	"github.com/stretchr/testify/require"

	v1 "github.com/deckhouse/deckhouse/dhctl/pkg/apis/deckhouse/v1"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/actions/entity"
	"github.com/deckhouse/deckhouse/dhctl/pkg/operations/phases"
	"github.com/deckhouse/deckhouse/dhctl/pkg/util/cache"
	"github.com/deckhouse/deckhouse/dhctl/pkg/util/retry"
)

const connectedHost = "10.0.0.1"

func destroyerWithCommand(t *testing.T, command *testssh.Command, attempts int) (*Destroyer, libcon.SSHClient, session.Host) {
	t.Helper()

	host := session.Host{Host: connectedHost}
	sshProvider := testssh.NewSSHProvider(session.NewSession(session.Input{
		User:           "user",
		Port:           "22",
		AvailableHosts: []session.Host{host},
	}), true)
	sshProvider.AddCommandProvider(host.Host, func(_ testssh.Bastion, _ string, _ ...string) *testssh.Command {
		return command
	})

	sshClient, err := sshProvider.Client(context.Background())
	require.NoError(t, err)

	destroyer := NewDestroyer(&DestroyerParams{
		Logger: dhlog.Discard(),
		Loops: LoopsParams{
			DestroyMaster: retry.NewEmptyParams(
				retry.WithAttempts(attempts),
				retry.WithWait(time.Millisecond),
			),
		},
	})

	return destroyer, sshClient, host
}

// ssh exits 255 on its own failures: no connection, failed auth, or a dropped session. The cleanup
// script schedules its reboot and exits 0, so a 255 means that the host was not cleaned up.
func TestDestroyerFailsWhenSSHExits255(t *testing.T) {
	sshFailure := exec.Command("sh", "-c", "exit 255").Run()
	var exitErr *exec.ExitError
	require.ErrorAs(t, sshFailure, &exitErr)
	require.Equal(t, 255, exitErr.ExitCode())

	command := testssh.NewCommand(nil).
		WithStdErr([]byte(strings.Join([]string{
			"channel 0: open failed: connect failed: Connection refused",
			"stdio forwarding failed",
			"kex_exchange_identification: Connection closed by remote host",
			"Connection closed by UNKNOWN port 65535",
			"debug1: Exit status 255",
		}, "\n"))).
		WithErr(sshFailure)
	destroyer, sshClient, host := destroyerWithCommand(t, command, 1)

	err := destroyer.processStaticHost(context.Background(), sshClient, host, func(string) {}, "cleanup")
	require.ErrorContains(t, err, "exit status 255, last output: channel 0: open failed: connect failed: Connection refused | stdio forwarding failed")
	require.NotContains(t, err.Error(), "debug1")
}

// The executor reports a command killed by its timeout as a clean exit. Checking the attempt context
// catches that case, and the cleanup is not retried on a host that may already be partly cleaned.
func TestDestroyerFailsWhenCleanupOutlivesTimeout(t *testing.T) {
	defaultTimeout := cleanupAttemptTimeout
	cleanupAttemptTimeout = 10 * time.Millisecond
	t.Cleanup(func() { cleanupAttemptTimeout = defaultTimeout })

	attempts := 0
	command := testssh.NewCommand(nil).WithRun(func() {
		attempts++
		time.Sleep(100 * time.Millisecond)
	})
	destroyer, sshClient, host := destroyerWithCommand(t, command, 3)

	err := destroyer.processStaticHost(context.Background(), sshClient, host, func(string) {}, "cleanup")
	require.ErrorContains(t, err, "context deadline exceeded")
	require.Equal(t, 1, attempts)
}

type sudoEnforcingCommand struct {
	libcon.Command

	requireSudo bool
	sudo        bool
	timeout     time.Duration
	onOutput    func(sudo bool, timeout time.Duration)
}

func (c *sudoEnforcingCommand) Sudo(ctx context.Context) {
	c.sudo = true
	c.Command.Sudo(ctx)
}

func (c *sudoEnforcingCommand) WithTimeout(timeout time.Duration) {
	c.timeout = timeout
	c.Command.WithTimeout(timeout)
}

func (c *sudoEnforcingCommand) Output(ctx context.Context) ([]byte, []byte, error) {
	if c.onOutput != nil {
		c.onOutput(c.sudo, c.timeout)
	}

	if c.requireSudo && !c.sudo {
		return nil, []byte("cat: /var/lib/bashible/discovered-node-ip: Permission denied"), errors.New("exit status 1")
	}

	return c.Command.Output(ctx)
}

type sudoEnforcingSSHClient struct {
	libcon.SSHClient

	onCatDiscoveredIP func(sudo bool, timeout time.Duration)
}

func (c *sudoEnforcingSSHClient) Command(name string, args ...string) libcon.Command {
	base := c.SSHClient.Command(name, args...)
	if name == "cat" && len(args) == 1 && args[0] == "/var/lib/bashible/discovered-node-ip" {
		return &sudoEnforcingCommand{
			Command:     base,
			requireSudo: true,
			onOutput:    c.onCatDiscoveredIP,
		}
	}

	return base
}

type sudoEnforcingSSHProvider struct {
	libcon.SSHProvider

	onCatDiscoveredIP func(sudo bool, timeout time.Duration)
}

func (p *sudoEnforcingSSHProvider) Client(ctx context.Context) (libcon.SSHClient, error) {
	client, err := p.SSHProvider.Client(ctx)
	if err != nil {
		return nil, err
	}

	return &sudoEnforcingSSHClient{
		SSHClient:         client,
		onCatDiscoveredIP: p.onCatDiscoveredIP,
	}, nil
}

func TestDestroyerReadsDiscoveredNodeIPWithSudo(t *testing.T) {
	const (
		passedMasterHost = "203.0.113.10"
		master0Internal  = "10.0.0.1"
		master1Internal  = "10.0.0.2"
	)

	input := session.Input{
		User:           "user",
		Port:           "22",
		AvailableHosts: []session.Host{{Host: passedMasterHost}},
	}
	baseProvider := testssh.NewSSHProvider(session.NewSession(input), true)

	cleaned := make(map[string]int)

	for _, host := range []string{passedMasterHost, master0Internal, master1Internal} {
		baseProvider.AddCommandProvider(host, func(_ testssh.Bastion, scriptPath string, _ ...string) *testssh.Command {
			if strings.Contains(scriptPath, "cleanup_static_node.sh") {
				return testssh.NewCommand([]byte("ok")).WithRun(func() { cleaned[host]++ })
			}

			return nil
		})
	}

	baseProvider.AddCommandProvider(passedMasterHost, func(_ testssh.Bastion, name string, args ...string) *testssh.Command {
		if name == "cat" && len(args) == 1 && args[0] == "/var/lib/bashible/discovered-node-ip" {
			return testssh.NewCommand([]byte("SUDO-SUCCESS\n" + master0Internal + "\n"))
		}

		return nil
	})
	baseProvider.SetFileProvider(passedMasterHost, func(testssh.Bastion) *testssh.File {
		return testssh.NewFile(nil, func(string) ([]byte, error) {
			return nil, errors.New("scp: /var/lib/bashible/discovered-node-ip: Permission denied")
		})
	})

	var (
		catCalled  bool
		catSudo    bool
		catTimeout time.Duration
	)

	provider := &sudoEnforcingSSHProvider{
		SSHProvider: baseProvider,
		onCatDiscoveredIP: func(sudo bool, timeout time.Duration) {
			catCalled = true
			catSudo = sudo
			catTimeout = timeout
		},
	}

	stateCache := cache.NewTestCache()
	pipeline := phases.NewDummyDefaultPipelineProviderOpts()()
	destroyer := NewDestroyer(&DestroyerParams{
		SSHClientProvider:    provider,
		State:                NewDestroyState(stateCache),
		Logger:               dhlog.Discard(),
		PhasedActionProvider: phases.NewDefaultPhaseActionProviderFromPipeline(pipeline),
		TmpDir:               t.TempDir(),
		Loops:                LoopsParams{DestroyMaster: retry.NewEmptyParams()},
	})
	destroyer.nodesWithCredentials = &NodesWithCredentials{
		NodeUser: &v1.NodeUserCredentials{
			Name:       "d8-destroyer",
			Password:   "test-password",
			PrivateKey: "test-private-key",
		},
		IPs: []entity.NodeIP{
			{NodeName: "master-0", InternalIP: master0Internal},
			{NodeName: "master-1", InternalIP: master1Internal},
		},
	}

	err := pipeline.Run(t.Context(), func(phases.DefaultPipelinePhaseSwitcher) error {
		return destroyer.destroyCluster(t.Context(), true)
	})
	require.NoError(t, err)
	require.True(t, catCalled)
	require.True(t, catSudo)
	require.Equal(t, 10*time.Second, catTimeout)
	require.Equal(t, map[string]int{passedMasterHost: 1, master1Internal: 1}, cleaned)
}
