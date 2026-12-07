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
	"maps"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	libcon "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg/ssh/session"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg/ssh/testssh"
	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/retry"
	"github.com/stretchr/testify/require"

	v1 "github.com/deckhouse/deckhouse/dhctl/pkg/apis/deckhouse/v1"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/actions/entity"
	"github.com/deckhouse/deckhouse/dhctl/pkg/operations/phases"
	dhctlstate "github.com/deckhouse/deckhouse/dhctl/pkg/state"
	"github.com/deckhouse/deckhouse/dhctl/pkg/util/cache"
)

const connectedHost = "10.0.0.1"

// abortDestroyer builds a destroyer the way the abort path does: no Prepare, so no node user and no
// API-discovered master IPs. availableHosts defaults to the single host --ssh-host would give.
// cleaned counts the cleanup script per host.
func abortDestroyer(t *testing.T, cachedHosts map[string]string, availableHosts ...string) (*Destroyer, map[string]int) {
	t.Helper()

	return abortDestroyerWithCommands(t, cachedHosts, nil, availableHosts...)
}

// abortDestroyerWithCommands is abortDestroyer where a host from commands runs that cleanup command
// instead of the default successful one. cleaned does not count those hosts.
func abortDestroyerWithCommands(t *testing.T, cachedHosts map[string]string, commands map[string]*testssh.Command, availableHosts ...string) (*Destroyer, map[string]int) {
	t.Helper()

	stateCache := cache.NewTestCache()
	if cachedHosts != nil {
		require.NoError(t, dhctlstate.SaveMasterHosts(t.Context(), stateCache, cachedHosts))
	}

	cleaned := make(map[string]int)

	if len(availableHosts) == 0 {
		availableHosts = []string{connectedHost}
	}

	available := make([]session.Host, 0, len(availableHosts))
	for _, host := range availableHosts {
		available = append(available, session.Host{Host: host})
	}

	input := session.Input{
		User:           "user",
		Port:           "22",
		AvailableHosts: available,
	}
	sshProvider := testssh.NewSSHProvider(session.NewSession(input), true)

	for _, host := range append([]string{connectedHost}, slices.Collect(maps.Values(cachedHosts))...) {
		sshProvider.AddCommandProvider(host, func(_ testssh.Bastion, scriptPath string, _ ...string) *testssh.Command {
			if !strings.Contains(scriptPath, "cleanup_static_node.sh") {
				return nil
			}

			if c, ok := commands[host]; ok {
				return c
			}

			return testssh.NewCommand([]byte("ok")).WithRun(func() { cleaned[host]++ })
		})
	}

	destroyer := NewDestroyer(&DestroyerParams{
		SSHClientProvider: sshProvider,
		State:             NewDestroyState(stateCache),
		Logger:            dhlog.Discard(),
		Loops:             LoopsParams{DestroyMaster: retry.NewEmptyParams()},
	})

	return destroyer, cleaned
}

// TestDestroyerAbortCleansEveryCachedHost is the point of reading the cache at all: the user aborts
// naming the one master they can reach, and the other two have to be cleaned up too. With no
// --ssh-host the connection is opened over every host the cache lists instead, so all of them are
// excluded as connected, nothing lands in additionalMastersHosts, and the tail loop is the only
// thing left that can reach the masters other than the one the session happened to pick.
func TestDestroyerAbortCleansEveryCachedHost(t *testing.T) {
	for name, availableHosts := range map[string][]string{
		"only the master the user named is reachable": nil,
		"every master is reachable":                   {connectedHost, "10.0.0.2", "10.0.0.3"},
	} {
		t.Run(name, func(t *testing.T) {
			destroyer, cleaned := abortDestroyer(t, map[string]string{
				"first-master": connectedHost,
				"master-1":     "10.0.0.2",
				"master-2":     "10.0.0.3",
			}, availableHosts...)

			require.NoError(t, destroyer.destroyCluster(t.Context(), true))
			require.Equal(t, map[string]int{connectedHost: 1, "10.0.0.2": 1, "10.0.0.3": 1}, cleaned)
		})
	}
}

// A bootstrap that stops before PostInfraPreflights never records its hosts, and that is the most
// common thing an abort undoes. It cleans up what it was given, and nothing else.
func TestDestroyerAbortWithoutCachedHostsCleansTheGivenHost(t *testing.T) {
	destroyer, cleaned := abortDestroyer(t, nil)

	require.NoError(t, destroyer.destroyCluster(t.Context(), true))
	require.Equal(t, map[string]int{connectedHost: 1}, cleaned)
}

// ssh exits 255 on its own failures: no connection, failed auth, a dropped session. The cleanup
// script never exits 255, so a 255 means the host was not cleaned up and destroy has to fail.
func TestDestroyerFailsWhenSSHExits255(t *testing.T) {
	sshFailure := exec.Command("sh", "-c", "exit 255").Run()
	var exitErr *exec.ExitError
	require.ErrorAs(t, sshFailure, &exitErr)
	require.Equal(t, 255, exitErr.ExitCode())

	destroyer, _ := abortDestroyerWithCommands(t, nil, map[string]*testssh.Command{
		// what ssh prints when a master behind the first one as bastion refuses the connection
		connectedHost: testssh.NewCommand(nil).
			WithStdErr([]byte(strings.Join([]string{
				"channel 0: open failed: connect failed: Connection refused",
				"stdio forwarding failed",
				"kex_exchange_identification: Connection closed by remote host",
				"Connection closed by UNKNOWN port 65535",
				"debug1: Exit status 255",
			}, "\n"))).
			WithErr(sshFailure),
	})

	err := destroyer.destroyCluster(t.Context(), true)
	require.ErrorContains(t, err, "exit status 255, last output: channel 0: open failed: connect failed: Connection refused | stdio forwarding failed")
	require.NotContains(t, err.Error(), "debug1")
}

// lib-connection stops a command that outlives its timeout and reports the stop as a clean exit, so
// a cleanup killed halfway would pass for a finished one. The fake command returns nil after the
// deadline the same way.
func TestDestroyerFailsWhenCleanupOutlivesTimeout(t *testing.T) {
	defaultTimeout := cleanupAttemptTimeout
	cleanupAttemptTimeout = 10 * time.Millisecond
	t.Cleanup(func() { cleanupAttemptTimeout = defaultTimeout })

	attempts := 0
	destroyer, _ := abortDestroyerWithCommands(t, nil, map[string]*testssh.Command{
		connectedHost: testssh.NewCommand(nil).WithRun(func() {
			attempts++
			time.Sleep(100 * time.Millisecond)
		}),
	})
	destroyer.params.Loops.DestroyMaster = retry.NewEmptyParams(retry.WithAttempts(3), retry.WithWait(time.Millisecond))

	require.ErrorContains(t, destroyer.destroyCluster(t.Context(), true), "context deadline exceeded")
	// the script was killed partway, so it is not run again on the half-cleaned host
	require.Equal(t, 1, attempts)
}

// TestDestroyerAbortRefusesCacheOfAnotherCluster guards the mine every static cluster shares: one
// cache identity for all of them, so a cache that does not mention the connected host describes
// somebody else's masters.
func TestDestroyerAbortRefusesCacheOfAnotherCluster(t *testing.T) {
	destroyer, cleaned := abortDestroyer(t, map[string]string{
		"first-master": "10.9.9.1",
		"master-1":     "10.9.9.2",
	})

	err := destroyer.destroyCluster(t.Context(), true)
	require.ErrorContains(t, err, "another cluster")
	require.Empty(t, cleaned)
}

func TestDestroyerAbortSkipsAllHostsOnEarlyAbortWithEmptyTouched(t *testing.T) {
	stateCache := cache.NewTestCache()
	_, err := dhctlstate.InitStaticBootstrapState(t.Context(), stateCache, connectedHost)
	require.NoError(t, err)
	require.NoError(t, dhctlstate.SaveMasterHosts(t.Context(), stateCache, map[string]string{
		"first-master": connectedHost,
		"master-1":     "10.0.0.2",
		"master-2":     "10.0.0.3",
	}))

	cleaned := make(map[string]int)
	sshProvider := testssh.NewSSHProvider(session.NewSession(session.Input{
		User:           "user",
		Port:           "22",
		AvailableHosts: []session.Host{{Host: connectedHost}},
	}), true)

	for _, host := range []string{connectedHost, "10.0.0.2", "10.0.0.3"} {
		h := host
		sshProvider.AddCommandProvider(h, func(_ testssh.Bastion, _ string, _ ...string) *testssh.Command {
			return testssh.NewCommand([]byte("ok")).WithRun(func() { cleaned[h]++ })
		})
	}

	destroyer := NewDestroyer(&DestroyerParams{
		SSHClientProvider: sshProvider,
		State:             NewDestroyState(stateCache),
		Logger:            dhlog.Discard(),
		Loops:             LoopsParams{DestroyMaster: retry.NewEmptyParams()},
	})

	require.NoError(t, destroyer.destroyCluster(t.Context(), true))
	require.Empty(t, cleaned)
}

func TestDestroyerAbortSkipsUntouchedHostsWhenTouchedRecorded(t *testing.T) {
	stateCache := cache.NewTestCache()
	_, err := dhctlstate.InitStaticBootstrapState(t.Context(), stateCache, connectedHost)
	require.NoError(t, err)
	require.NoError(t, dhctlstate.SaveMasterHosts(t.Context(), stateCache, map[string]string{
		"first-master": connectedHost,
		"master-1":     "10.0.0.2",
		"master-2":     "10.0.0.3",
	}))
	require.NoError(t, dhctlstate.RecordTouchedStaticHost(t.Context(), stateCache, connectedHost))
	require.NoError(t, dhctlstate.RecordTouchedStaticHost(t.Context(), stateCache, "10.0.0.2"))

	cleaned := make(map[string]int)
	// Connect only to connectedHost so 10.0.0.2 (touched) and 10.0.0.3 (untouched) exercise the
	// additionalMastersHosts loop rather than masterHosts alone.
	sshProvider := testssh.NewSSHProvider(session.NewSession(session.Input{
		User:           "user",
		Port:           "22",
		AvailableHosts: []session.Host{{Host: connectedHost}},
	}), true)

	for _, host := range []string{connectedHost, "10.0.0.2", "10.0.0.3"} {
		h := host
		sshProvider.AddCommandProvider(h, func(_ testssh.Bastion, scriptPath string, _ ...string) *testssh.Command {
			if !strings.Contains(scriptPath, "cleanup_static_node.sh") {
				return nil
			}

			require.Contains(t, scriptPath, "removing partial bootstrap artifacts")

			return testssh.NewCommand([]byte("ok")).WithRun(func() { cleaned[h]++ })
		})
	}

	destroyer := NewDestroyer(&DestroyerParams{
		SSHClientProvider: sshProvider,
		State:             NewDestroyState(stateCache),
		Logger:            dhlog.Discard(),
		Loops:             LoopsParams{DestroyMaster: retry.NewEmptyParams()},
	})

	require.NoError(t, destroyer.destroyCluster(t.Context(), true))
	require.Equal(t, map[string]int{connectedHost: 1, "10.0.0.2": 1}, cleaned)
}

func TestDestroyerAbortLegacyCacheWithoutTouchedStateDoesNotUsePartialRmRf(t *testing.T) {
	stateCache := cache.NewTestCache()
	require.NoError(t, dhctlstate.SaveMasterHosts(t.Context(), stateCache, map[string]string{
		"first-master": connectedHost,
	}))

	var seenCmd string

	sshProvider := testssh.NewSSHProvider(session.NewSession(session.Input{
		User:           "user",
		Port:           "22",
		AvailableHosts: []session.Host{{Host: connectedHost}},
	}), true)
	sshProvider.AddCommandProvider(connectedHost, func(_ testssh.Bastion, scriptPath string, _ ...string) *testssh.Command {
		seenCmd = scriptPath
		return testssh.NewCommand([]byte("ok"))
	})

	destroyer := NewDestroyer(&DestroyerParams{
		SSHClientProvider: sshProvider,
		State:             NewDestroyState(stateCache),
		Logger:            dhlog.Discard(),
		Loops:             LoopsParams{DestroyMaster: retry.NewEmptyParams()},
	})

	require.NoError(t, destroyer.destroyCluster(t.Context(), true))
	require.Contains(t, seenCmd, "cleanup_static_node.sh")
	require.NotContains(t, seenCmd, "rm -rf /var/lib/bashible")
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
