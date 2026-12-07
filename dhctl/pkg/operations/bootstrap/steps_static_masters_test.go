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

package bootstrap

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	libcon "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg/provider"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg/settings"
	sshconfig "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg/ssh/config"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg/ssh/session"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg/ssh/testssh"
	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app/options"
	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/client"
	"github.com/deckhouse/deckhouse/dhctl/pkg/state"
	"github.com/deckhouse/deckhouse/dhctl/pkg/system/providerinitializer"
	utilcache "github.com/deckhouse/deckhouse/dhctl/pkg/util/cache"
)

func newStaticMasterNode(name, internalIP, group string) *corev1.Node {
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: name,
			Labels: map[string]string{
				staticMasterNodeGroupLabelKey: group,
			},
		},
		Status: corev1.NodeStatus{
			NodeInfo: corev1.NodeSystemInfo{
				SystemUUID: "uuid-" + name,
				MachineID:  "machine-id-" + name,
			},
			Addresses: []corev1.NodeAddress{
				{Type: corev1.NodeInternalIP, Address: internalIP},
			},
			Conditions: []corev1.NodeCondition{
				{Type: corev1.NodeReady, Status: corev1.ConditionTrue},
			},
		},
	}
}

func makeExitError(t *testing.T, code int) error {
	t.Helper()

	err := exec.CommandContext(t.Context(), "sh", "-c", "exit "+strconv.Itoa(code)).Run()
	require.Error(t, err)

	return err
}

func addCleanHostAndPrivateUploadHandlers(
	t *testing.T,
	cl *testssh.Client,
	host string,
	remoteDir string,
	onBase func(),
	onMkPrivate func(),
	onChmodPrivate func(),
	onCleanup func(),
) {
	t.Helper()

	exit1 := makeExitError(t, 1)
	exit3 := makeExitError(t, systemdInactiveExitCode)

	cl.AddCommandProvider(host, func(_ testssh.Bastion, name string, args ...string) *testssh.Command {
		switch name {
		case "systemctl":
			if len(args) == 2 && args[0] == "is-active" && args[1] == "bashible.timer" {
				return testssh.NewCommand([]byte("inactive\n")).WithErr(exit3)
			}
		case "env":
			if len(args) == 3 && args[0] == "LC_ALL=C" && args[1] == "stat" {
				return testssh.NewCommand(nil).WithErr(exit1).WithStdErr([]byte("stat: cannot statx '" + args[2] + "': No such file or directory\n"))
			}
		case "mkdir":
			if len(args) >= 4 && args[len(args)-1] == "/opt/deckhouse/tmp" && onBase != nil {
				return testssh.NewCommand(nil).WithRun(onBase)
			}

			return testssh.NewCommand(nil)
		case "chmod":
			if len(args) == 2 && args[0] == "0700" && args[1] == remoteDir {
				cmd := testssh.NewCommand(nil)
				if onChmodPrivate != nil {
					cmd = cmd.WithRun(onChmodPrivate)
				}

				return cmd
			}

			return testssh.NewCommand(nil)
		case "mktemp":
			if len(args) == 2 && args[0] == "-d" && args[1] == "/opt/deckhouse/tmp/dhctl-bootstrap.XXXXXX" {
				if onMkPrivate != nil {
					onMkPrivate()
				}

				return testssh.NewCommand([]byte(remoteDir + "\n"))
			}
		case "rm":
			if len(args) == 2 && args[0] == "-rf" && args[1] == remoteDir {
				cmd := testssh.NewCommand(nil)
				if onCleanup != nil {
					cmd = cmd.WithRun(onCleanup)
				}

				return cmd
			}
		}

		return nil
	})
}

func TestPrepareStaticMasters_ElectionPinningAndRerun(t *testing.T) {
	t.Parallel()

	sett := settings.NewBaseProviders(settings.ProviderParams{Logger: dhlog.Discard()})
	port := 2222
	baseCfg := &sshconfig.ConnectionConfig{
		Config: &sshconfig.Config{User: "ubuntu", Port: &port},
		Hosts: []sshconfig.Host{
			{Host: "10.0.0.10"},
			{Host: "10.0.0.30"},
			{Host: "10.0.0.20"},
		},
	}

	stateCache := utilcache.NewTestCache()
	b := &ClusterBootstrapper{
		Params: &Params{
			SSHProviderInitializer: providerinitializer.NewSSHProviderInitializer(sett, baseCfg),
			Options:                &options.Options{},
		},
	}
	bctx := &bootstrapContext{
		metaConfig: bootstrappedMetaConfig(config.StaticClusterType),
		stateCache: stateCache,
	}

	require.NoError(t, b.prepareStaticMasters(t.Context(), bctx, baseCfg.Hosts))
	require.NotNil(t, bctx.staticMasters)
	assert.Equal(t, "10.0.0.10", bctx.staticMasters.firstMasterHost)
	assert.Equal(t, []string{"10.0.0.20", "10.0.0.30"}, bctx.staticMasters.additionalMasterHosts)

	touched, hasTouched, err := state.GetTouchedStaticHosts(t.Context(), stateCache)
	require.NoError(t, err)
	require.True(t, hasTouched)
	assert.Empty(t, touched)

	pinnedHosts := b.SSHProviderInitializer.GetConfig().Hosts
	require.Len(t, pinnedHosts, 1)
	assert.Equal(t, "10.0.0.10", pinnedHosts[0].Host)
	assert.NotNil(t, b.KubeProvider)

	cacheCfg := bctx.staticConnectionConfigForCache(b.SSHProviderInitializer.GetConfig())
	require.NoError(t, saveStaticConnectionToCache(t.Context(), stateCache, cacheCfg))

	cachedHosts, err := state.GetMasterHostsIPs(t.Context(), stateCache)
	require.NoError(t, err)
	require.Len(t, cachedHosts, 3)

	require.NoError(t, state.RecordTouchedStaticHost(t.Context(), stateCache, "10.0.0.10"))

	reorderedCfg := &sshconfig.ConnectionConfig{
		Config: &sshconfig.Config{User: "ubuntu", Port: &port},
		Hosts: []sshconfig.Host{
			{Host: "10.0.0.30"},
			{Host: "10.0.0.10"},
			{Host: "10.0.0.20"},
		},
	}
	directKP := provider.NewFakeKubeProvider(nil)
	rerunB := &ClusterBootstrapper{
		Params: &Params{
			SSHProviderInitializer: providerinitializer.NewSSHProviderInitializer(sett, reorderedCfg),
			KubeProvider:           directKP,
			DirectKubeProvider:     true,
			Options:                &options.Options{},
		},
	}
	rerunCtx := &bootstrapContext{
		metaConfig: bootstrappedMetaConfig(config.StaticClusterType),
		stateCache: stateCache,
	}

	require.NoError(t, rerunB.prepareStaticMasters(t.Context(), rerunCtx, reorderedCfg.Hosts))
	assert.Equal(t, "10.0.0.10", rerunCtx.staticMasters.firstMasterHost)
	assert.Equal(t, []string{"10.0.0.20", "10.0.0.30"}, rerunCtx.staticMasters.additionalMasterHosts)
	assert.Same(t, directKP, rerunB.KubeProvider, "explicit direct kube provider must not be overwritten")

	touchedAfterRerun, hasTouched, err := state.GetTouchedStaticHosts(t.Context(), stateCache)
	require.NoError(t, err)
	require.True(t, hasTouched)
	assert.Contains(t, touchedAfterRerun, "10.0.0.10")

	missingFirstHosts := []sshconfig.Host{{Host: "10.0.0.20"}, {Host: "10.0.0.30"}}
	err = rerunB.prepareStaticMasters(t.Context(), &bootstrapContext{
		metaConfig: bootstrappedMetaConfig(config.StaticClusterType),
		stateCache: stateCache,
	}, missingFirstHosts)
	require.ErrorContains(t, err, "10.0.0.10")
}

func TestPrepareStaticMasters_PreservesExplicitCLIOptionsKube(t *testing.T) {
	t.Parallel()

	sett := settings.NewBaseProviders(settings.ProviderParams{Logger: dhlog.Discard()})
	cfg := &sshconfig.ConnectionConfig{
		Config: &sshconfig.Config{User: "ubuntu"},
		Hosts:  []sshconfig.Host{{Host: "10.0.0.10"}, {Host: "10.0.0.20"}},
	}

	explicitKP := provider.NewFakeKubeProvider(nil)
	b := &ClusterBootstrapper{
		Params: &Params{
			SSHProviderInitializer: providerinitializer.NewSSHProviderInitializer(sett, cfg),
			KubeProvider:           explicitKP,
			Options: &options.Options{
				Kube: options.KubeOptions{Config: "/tmp/kubeconfig"},
			},
		},
	}
	bctx := &bootstrapContext{
		metaConfig: bootstrappedMetaConfig(config.StaticClusterType),
		stateCache: utilcache.NewTestCache(),
	}

	require.NoError(t, b.prepareStaticMasters(t.Context(), bctx, cfg.Hosts))
	assert.Same(t, explicitKP, b.KubeProvider)
}

func TestPrepareStaticMasters_RejectsDuplicatesAndSkipsSingleHost(t *testing.T) {
	t.Parallel()

	b := &ClusterBootstrapper{Params: &Params{Options: &options.Options{}}}
	bctx := &bootstrapContext{
		metaConfig: bootstrappedMetaConfig(config.StaticClusterType),
		stateCache: utilcache.NewTestCache(),
	}

	require.NoError(t, b.prepareStaticMasters(t.Context(), bctx, []sshconfig.Host{{Host: "10.0.0.10"}}))
	assert.Nil(t, bctx.staticMasters)

	err := b.prepareStaticMasters(t.Context(), bctx, []sshconfig.Host{
		{Host: "10.0.0.10"},
		{Host: " 10.0.0.10 "},
	})
	require.ErrorContains(t, err, "duplicate static master SSH host")
}

func TestBootstrapStaticAdditionalMasters_SequentialFlowAndAPIServerEndpoints(t *testing.T) {
	t.Parallel()

	kubeCl := client.NewFakeKubernetesClient()
	master0 := newStaticMasterNode("master-0", "192.168.10.10", "master")
	master0.Status.Addresses = append(master0.Status.Addresses, corev1.NodeAddress{
		Type:    corev1.NodeExternalIP,
		Address: "10.0.0.10",
	})
	_, err := kubeCl.CoreV1().Nodes().Create(t.Context(), master0, metav1.CreateOptions{})
	require.NoError(t, err)

	stateCache := utilcache.NewTestCache()

	var (
		events               []string
		fetchedExpectedHosts [][]string
	)

	stoppedClients := make(map[string]int)

	hostConfigs := map[string]struct {
		nodeName   string
		internalIP string
		remoteDir  string
	}{
		"10.0.0.20": {nodeName: "master-1", internalIP: "192.168.10.20", remoteDir: "/opt/deckhouse/tmp/dhctl-bootstrap.111111"},
		"10.0.0.30": {nodeName: "master-2", internalIP: "192.168.10.30", remoteDir: "/opt/deckhouse/tmp/dhctl-bootstrap.222222"},
	}

	bctx := &bootstrapContext{
		metaConfig: bootstrappedMetaConfig(config.StaticClusterType),
		stateCache: stateCache,
		staticMasters: &staticMastersBootstrap{
			firstMasterHost:       "10.0.0.10",
			additionalMasterHosts: []string{"10.0.0.20", "10.0.0.30"},
			deps: &staticMasterDeps{
				waitRPP: func(context.Context, client.KubeClient) error {
					events = append(events, "wait-rpp")
					return nil
				},
				fetchScript: func(_ context.Context, _ *client.KubernetesClient, expected []string) ([]byte, error) {
					fetchedExpectedHosts = append(fetchedExpectedHosts, append([]string(nil), expected...))
					events = append(events, "fetch-script")

					return []byte("#!/bin/bash\necho joined\n"), nil
				},
				openStandaloneSSH: func(ctx context.Context, host string) (libcon.SSHClient, func(), error) {
					info := hostConfigs[host]
					sess := session.NewSession(session.Input{
						User:           "ubuntu",
						Port:           "22",
						AvailableHosts: []session.Host{{Host: host, Name: host}},
					})
					cl := testssh.NewClient(sess, nil)
					require.NoError(t, cl.Start(ctx))

					addCleanHostAndPrivateUploadHandlers(
						t, cl, host, info.remoteDir,
						func() { events = append(events, "prep-base:"+host) },
						func() { events = append(events, "mk-private:"+host) },
						func() { events = append(events, "chmod-private:"+host) },
						func() { events = append(events, "rm-private:"+host) },
					)

					cl.AddCommandProvider(host, func(_ testssh.Bastion, name string, _ ...string) *testssh.Command {
						if name == "cat" {
							return testssh.NewCommand(nil).WithErr(errors.New("not found"))
						}

						if name == "hostname" {
							return testssh.NewCommand([]byte(info.nodeName + "\n"))
						}

						return nil
					})
					cl.AddScriptProvider(host, func(_ testssh.Bastion, scriptPath string, _ ...string) *testssh.Script {
						if strings.HasSuffix(scriptPath, "bootstrap.sh") {
							return testssh.NewScript([]byte("bootstrapping " + info.nodeName + "\n")).WithRun(func() {
								st, statErr := os.Stat(scriptPath)
								require.NoError(t, statErr)
								assert.Equal(t, os.FileMode(0o700), st.Mode().Perm())

								events = append(events, "exec:"+host)
								_, createErr := kubeCl.CoreV1().Nodes().Create(ctx, newStaticMasterNode(info.nodeName, info.internalIP, "master"), metav1.CreateOptions{})
								require.NoError(t, createErr)
							})
						}

						return nil
					})

					return cl, func() {
						stoppedClients[host]++
						events = append(events, "stop-ssh:"+host)
					}, nil
				},
				waitReadiness: func(_ context.Context, _ *client.KubernetesClient, nodeName string) error {
					events = append(events, "ready:"+nodeName)
					return nil
				},
			},
		},
	}

	b := &ClusterBootstrapper{Params: &Params{TmpDir: t.TempDir(), Options: &options.Options{}}}
	require.NoError(t, b.bootstrapStaticAdditionalMasters(t.Context(), bctx, kubeCl))

	assert.Equal(t, [][]string{
		{"192.168.10.10"},
		{"192.168.10.10", "192.168.10.20"},
	}, fetchedExpectedHosts)

	assert.Equal(t, []string{
		"wait-rpp",
		"fetch-script",
		"prep-base:10.0.0.20",
		"mk-private:10.0.0.20",
		"chmod-private:10.0.0.20",
		"exec:10.0.0.20",
		"rm-private:10.0.0.20",
		"stop-ssh:10.0.0.20",
		"ready:master-1",
		"fetch-script",
		"prep-base:10.0.0.30",
		"mk-private:10.0.0.30",
		"chmod-private:10.0.0.30",
		"exec:10.0.0.30",
		"rm-private:10.0.0.30",
		"stop-ssh:10.0.0.30",
		"ready:master-2",
	}, events)

	assert.Equal(t, map[string]int{"10.0.0.20": 1, "10.0.0.30": 1}, stoppedClients)

	touched, hasTouched, err := state.GetTouchedStaticHosts(t.Context(), stateCache)
	require.NoError(t, err)
	require.True(t, hasTouched)
	assert.Contains(t, touched, "10.0.0.20")
	assert.Contains(t, touched, "10.0.0.30")
}

func TestBootstrapStaticAdditionalMasters_RerunSkipsAlreadyJoinedMaster(t *testing.T) {
	t.Parallel()

	kubeCl := client.NewFakeKubernetesClient()
	_, err := kubeCl.CoreV1().Nodes().Create(t.Context(), newStaticMasterNode("master-0", "10.0.0.10", "master"), metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = kubeCl.CoreV1().Nodes().Create(t.Context(), newStaticMasterNode("master-1", "192.168.10.20", "master"), metav1.CreateOptions{})
	require.NoError(t, err)

	var (
		executed         []string
		readinessChecked []string
	)

	bctx := &bootstrapContext{
		metaConfig: bootstrappedMetaConfig(config.StaticClusterType),
		stateCache: utilcache.NewTestCache(),
		staticMasters: &staticMastersBootstrap{
			firstMasterHost:       "10.0.0.10",
			additionalMasterHosts: []string{"10.0.0.20", "10.0.0.30"},
			deps: &staticMasterDeps{
				waitRPP: func(context.Context, client.KubeClient) error { return nil },
				fetchScript: func(context.Context, *client.KubernetesClient, []string) ([]byte, error) {
					return []byte("#!/bin/bash\necho ok\n"), nil
				},
				openStandaloneSSH: func(ctx context.Context, host string) (libcon.SSHClient, func(), error) {
					nodeName := "master-1"
					if host == "10.0.0.30" {
						nodeName = "master-2"
					}

					sess := session.NewSession(session.Input{
						User:           "ubuntu",
						Port:           "22",
						AvailableHosts: []session.Host{{Host: host, Name: host}},
					})
					cl := testssh.NewClient(sess, nil)
					require.NoError(t, cl.Start(ctx))
					addCleanHostAndPrivateUploadHandlers(t, cl, host, "/opt/deckhouse/tmp/dhctl-bootstrap.abc123", nil, nil, nil, nil)
					cl.AddCommandProvider(host, func(_ testssh.Bastion, name string, args ...string) *testssh.Command {
						if name == "cat" && len(args) == 1 {
							switch args[0] {
							case "/var/lib/bashible/discovered-node-name":
								return testssh.NewCommand([]byte(nodeName + "\n"))
							case "/sys/class/dmi/id/product_uuid":
								return testssh.NewCommand([]byte("uuid-" + nodeName + "\n"))
							case "/etc/machine-id":
								return testssh.NewCommand([]byte("machine-id-" + nodeName + "\n"))
							}
						}

						return nil
					})
					cl.AddScriptProvider(host, func(_ testssh.Bastion, scriptPath string, _ ...string) *testssh.Script {
						if strings.HasSuffix(scriptPath, "bootstrap.sh") {
							return testssh.NewScript([]byte("ok\n")).WithRun(func() {
								executed = append(executed, host)
								_, createErr := kubeCl.CoreV1().Nodes().Create(ctx, newStaticMasterNode(nodeName, "192.168.10.30", "master"), metav1.CreateOptions{})
								require.NoError(t, createErr)
							})
						}

						return nil
					})

					return cl, func() {}, nil
				},
				waitReadiness: func(_ context.Context, _ *client.KubernetesClient, nodeName string) error {
					readinessChecked = append(readinessChecked, nodeName)
					return nil
				},
			},
		},
	}

	b := &ClusterBootstrapper{Params: &Params{TmpDir: t.TempDir(), Options: &options.Options{}}}
	require.NoError(t, b.bootstrapStaticAdditionalMasters(t.Context(), bctx, kubeCl))

	assert.Equal(t, []string{"10.0.0.30"}, executed)
	assert.Equal(t, []string{"master-1", "master-2"}, readinessChecked)
}

func TestBootstrapStaticAdditionalMasters_ForeignClusterRefusedBeforeTouched(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		setupCmds func(t *testing.T, cl *testssh.Client, host string)
		wantErr   string
	}{
		{
			name: "active bashible.timer",
			setupCmds: func(_ *testing.T, cl *testssh.Client, host string) {
				cl.AddCommandProvider(host, func(_ testssh.Bastion, name string, args ...string) *testssh.Command {
					if name == "systemctl" && len(args) == 2 && args[0] == "is-active" {
						return testssh.NewCommand([]byte("active\n"))
					}

					return nil
				})
			},
			wantErr: "bashible.timer active",
		},
		{
			name: "systemctl exit 0 with reloading or empty output is refused",
			setupCmds: func(_ *testing.T, cl *testssh.Client, host string) {
				cl.AddCommandProvider(host, func(_ testssh.Bastion, name string, args ...string) *testssh.Command {
					if name == "systemctl" && len(args) == 2 && args[0] == "is-active" {
						return testssh.NewCommand([]byte("reloading\n"))
					}

					return nil
				})
			},
			wantErr: "bashible.timer active",
		},
		{
			name: "existing admin.conf",
			setupCmds: func(t *testing.T, cl *testssh.Client, host string) {
				exit1 := makeExitError(t, 1)
				exit3 := makeExitError(t, systemdInactiveExitCode)
				cl.AddCommandProvider(host, func(_ testssh.Bastion, name string, args ...string) *testssh.Command {
					if name == "systemctl" {
						return testssh.NewCommand([]byte("inactive\n")).WithErr(exit3)
					}

					if name == "env" && len(args) == 3 && args[2] == "/etc/kubernetes/kubelet.conf" {
						return testssh.NewCommand(nil).WithErr(exit1).WithStdErr([]byte("stat: cannot statx '/etc/kubernetes/kubelet.conf': No such file or directory\n"))
					}

					if name == "env" && len(args) == 3 && args[2] == "/etc/kubernetes/admin.conf" {
						return testssh.NewCommand([]byte("File: /etc/kubernetes/admin.conf\n"))
					}

					return nil
				})
			},
			wantErr: "/etc/kubernetes/admin.conf",
		},
		{
			name: "unrelated No such file or directory fails closed",
			setupCmds: func(t *testing.T, cl *testssh.Client, host string) {
				exit1 := makeExitError(t, 1)
				exit3 := makeExitError(t, systemdInactiveExitCode)
				cl.AddCommandProvider(host, func(_ testssh.Bastion, name string, args ...string) *testssh.Command {
					if name == "systemctl" {
						return testssh.NewCommand([]byte("inactive\n")).WithErr(exit3)
					}

					if name == "env" && len(args) == 3 && args[1] == "stat" {
						return testssh.NewCommand(nil).WithErr(exit1).WithStdErr([]byte("env: 'stat': No such file or directory\n"))
					}

					return nil
				})
			},
			wantErr: "env: 'stat': No such file or directory",
		},
		{
			name: "deadline exceeded wrapping exit status fails closed",
			setupCmds: func(t *testing.T, cl *testssh.Client, host string) {
				exit3 := makeExitError(t, systemdInactiveExitCode)
				cl.AddCommandProvider(host, func(_ testssh.Bastion, name string, _ ...string) *testssh.Command {
					if name == "systemctl" {
						return testssh.NewCommand([]byte("inactive\n")).WithErr(errors.Join(context.DeadlineExceeded, exit3))
					}

					return nil
				})
			},
			wantErr: context.DeadlineExceeded.Error(),
		},
		{
			name: "sudo exit 1 without No such file or directory fails closed",
			setupCmds: func(t *testing.T, cl *testssh.Client, host string) {
				exit1 := makeExitError(t, 1)
				exit3 := makeExitError(t, systemdInactiveExitCode)
				cl.AddCommandProvider(host, func(_ testssh.Bastion, name string, args ...string) *testssh.Command {
					if name == "systemctl" {
						return testssh.NewCommand([]byte("inactive\n")).WithErr(exit3)
					}

					if name == "env" && len(args) == 3 && args[1] == "stat" {
						return testssh.NewCommand(nil).WithErr(exit1).WithStdErr([]byte("sudo: a password is required\n"))
					}

					return nil
				})
			},
			wantErr: "sudo: a password is required",
		},
		{
			name: "fail-closed on SSH/sudo error during foreign-cluster check",
			setupCmds: func(_ *testing.T, cl *testssh.Client, host string) {
				cl.AddCommandProvider(host, func(_ testssh.Bastion, name string, _ ...string) *testssh.Command {
					if name == "systemctl" {
						return testssh.NewCommand(nil).WithErr(errors.New("sudo failed"))
					}

					return nil
				})
			},
			wantErr: "sudo failed",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			kubeCl := client.NewFakeKubernetesClient()
			_, err := kubeCl.CoreV1().Nodes().Create(t.Context(), newStaticMasterNode("master-0", "10.0.0.10", "master"), metav1.CreateOptions{})
			require.NoError(t, err)

			stateCache := utilcache.NewTestCache()
			_, err = state.InitStaticBootstrapState(t.Context(), stateCache, "10.0.0.10")
			require.NoError(t, err)

			scriptUploaded := false

			bctx := &bootstrapContext{
				metaConfig: bootstrappedMetaConfig(config.StaticClusterType),
				stateCache: stateCache,
				staticMasters: &staticMastersBootstrap{
					firstMasterHost:       "10.0.0.10",
					additionalMasterHosts: []string{"10.0.0.20"},
					deps: &staticMasterDeps{
						waitRPP: func(context.Context, client.KubeClient) error { return nil },
						fetchScript: func(context.Context, *client.KubernetesClient, []string) ([]byte, error) {
							return []byte("#!/bin/bash\n"), nil
						},
						openStandaloneSSH: func(ctx context.Context, host string) (libcon.SSHClient, func(), error) {
							sess := session.NewSession(session.Input{
								User:           "ubuntu",
								Port:           "22",
								AvailableHosts: []session.Host{{Host: host, Name: host}},
							})
							cl := testssh.NewClient(sess, nil)
							require.NoError(t, cl.Start(ctx))
							tc.setupCmds(t, cl, host)
							cl.AddCommandProvider(host, func(_ testssh.Bastion, name string, _ ...string) *testssh.Command {
								if name == "cat" {
									return testssh.NewCommand(nil).WithErr(errors.New("not found"))
								}

								if name == "hostname" {
									return testssh.NewCommand([]byte("foreign-node\n"))
								}

								return nil
							})
							cl.AddScriptProvider(host, func(_ testssh.Bastion, _ string, _ ...string) *testssh.Script {
								scriptUploaded = true
								return testssh.NewScript(nil)
							})

							return cl, func() {}, nil
						},
						waitReadiness: func(context.Context, *client.KubernetesClient, string) error { return nil },
					},
				},
			}

			b := &ClusterBootstrapper{Params: &Params{TmpDir: t.TempDir(), Options: &options.Options{}}}
			err = b.bootstrapStaticAdditionalMasters(t.Context(), bctx, kubeCl)
			require.ErrorContains(t, err, tc.wantErr)
			assert.False(t, scriptUploaded)

			touched, hasTouched, err := state.GetTouchedStaticHosts(t.Context(), stateCache)
			require.NoError(t, err)
			require.True(t, hasTouched)
			assert.Empty(t, touched, "foreign or unverified host must never be recorded as touched for abort")
		})
	}
}

func TestBootstrapStaticAdditionalMasters_RefusesDuplicateOrMismatchedNodeIdentity(t *testing.T) {
	t.Parallel()

	t.Run("cloned host claiming master-0 discovered-node-name is refused", func(t *testing.T) {
		t.Parallel()

		kubeCl := client.NewFakeKubernetesClient()
		_, err := kubeCl.CoreV1().Nodes().Create(t.Context(), newStaticMasterNode("master-0", "10.0.0.10", "master"), metav1.CreateOptions{})
		require.NoError(t, err)

		bctx := &bootstrapContext{
			metaConfig: bootstrappedMetaConfig(config.StaticClusterType),
			stateCache: utilcache.NewTestCache(),
			staticMasters: &staticMastersBootstrap{
				firstMasterHost:       "10.0.0.10",
				additionalMasterHosts: []string{"10.0.0.20"},
				deps: &staticMasterDeps{
					waitRPP: func(context.Context, client.KubeClient) error { return nil },
					openStandaloneSSH: func(ctx context.Context, host string) (libcon.SSHClient, func(), error) {
						sess := session.NewSession(session.Input{
							User:           "ubuntu",
							Port:           "22",
							AvailableHosts: []session.Host{{Host: host, Name: host}},
						})
						cl := testssh.NewClient(sess, nil)
						require.NoError(t, cl.Start(ctx))
						cl.AddCommandProvider(host, func(_ testssh.Bastion, name string, _ ...string) *testssh.Command {
							if name == "cat" {
								return testssh.NewCommand([]byte("master-0\n"))
							}

							return nil
						})

						return cl, func() {}, nil
					},
					waitReadiness: func(context.Context, *client.KubernetesClient, string) error { return nil },
				},
			},
		}

		b := &ClusterBootstrapper{Params: &Params{TmpDir: t.TempDir(), Options: &options.Options{}}}
		err = b.bootstrapStaticAdditionalMasters(t.Context(), bctx, kubeCl)
		require.ErrorContains(t, err, `already belongs to master 10.0.0.10`)
	})

	t.Run("systemUUID mismatch against existing master node is refused", func(t *testing.T) {
		t.Parallel()

		kubeCl := client.NewFakeKubernetesClient()
		_, err := kubeCl.CoreV1().Nodes().Create(t.Context(), newStaticMasterNode("master-0", "10.0.0.10", "master"), metav1.CreateOptions{})
		require.NoError(t, err)
		_, err = kubeCl.CoreV1().Nodes().Create(t.Context(), newStaticMasterNode("master-1", "192.168.10.20", "master"), metav1.CreateOptions{})
		require.NoError(t, err)

		bctx := &bootstrapContext{
			metaConfig: bootstrappedMetaConfig(config.StaticClusterType),
			stateCache: utilcache.NewTestCache(),
			staticMasters: &staticMastersBootstrap{
				firstMasterHost:       "10.0.0.10",
				additionalMasterHosts: []string{"10.0.0.20"},
				deps: &staticMasterDeps{
					waitRPP: func(context.Context, client.KubeClient) error { return nil },
					openStandaloneSSH: func(ctx context.Context, host string) (libcon.SSHClient, func(), error) {
						sess := session.NewSession(session.Input{
							User:           "ubuntu",
							Port:           "22",
							AvailableHosts: []session.Host{{Host: host, Name: host}},
						})
						cl := testssh.NewClient(sess, nil)
						require.NoError(t, cl.Start(ctx))
						cl.AddCommandProvider(host, func(_ testssh.Bastion, name string, args ...string) *testssh.Command {
							if name == "cat" && len(args) == 1 && args[0] == "/var/lib/bashible/discovered-node-name" {
								return testssh.NewCommand([]byte("master-1\n"))
							}

							if name == "cat" && len(args) == 1 && args[0] == "/sys/class/dmi/id/product_uuid" {
								return testssh.NewCommand([]byte("different-machine-uuid\n"))
							}

							return nil
						})

						return cl, func() {}, nil
					},
					waitReadiness: func(context.Context, *client.KubernetesClient, string) error { return nil },
				},
			},
		}

		b := &ClusterBootstrapper{Params: &Params{TmpDir: t.TempDir(), Options: &options.Options{}}}
		err = b.bootstrapStaticAdditionalMasters(t.Context(), bctx, kubeCl)
		require.ErrorContains(t, err, "does not match node systemUUID")
	})

	t.Run("unreadable systemUUID and machine-id fails closed instead of skipping join", func(t *testing.T) {
		t.Parallel()

		existing := newStaticMasterNode("master-1", "192.168.10.20", "master")
		err := verifyRemoteMatchesExistingNode("10.0.0.20", remoteMachineIdentity{}, existing)
		require.ErrorContains(t, err, "neither systemUUID nor machine-id could be verified")
	})

	t.Run("existing node without systemUUID or machineID requires IP match", func(t *testing.T) {
		t.Parallel()

		noInfoNode := &corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: "master-1"},
			Status: corev1.NodeStatus{
				Addresses: []corev1.NodeAddress{
					{Type: corev1.NodeInternalIP, Address: "10.0.0.20"},
				},
			},
		}

		require.NoError(t, verifyRemoteMatchesExistingNode("10.0.0.20", remoteMachineIdentity{}, noInfoNode))
		require.ErrorContains(t, verifyRemoteMatchesExistingNode("10.0.0.99", remoteMachineIdentity{}, noInfoNode), "none of its addresses match")
	})

	t.Run("machine-id positive match succeeds when DMI product_uuid is absent", func(t *testing.T) {
		t.Parallel()

		existing := newStaticMasterNode("master-1", "192.168.10.20", "master")
		sess := session.NewSession(session.Input{
			User:           "ubuntu",
			Port:           "22",
			AvailableHosts: []session.Host{{Host: "10.0.0.20", Name: "10.0.0.20"}},
		})
		cl := testssh.NewClient(sess, nil)
		require.NoError(t, cl.Start(t.Context()))
		cl.AddCommandProvider("10.0.0.20", func(_ testssh.Bastion, name string, args ...string) *testssh.Command {
			if name == "cat" && len(args) == 1 && args[0] == "/sys/class/dmi/id/product_uuid" {
				return testssh.NewCommand(nil).WithErr(errors.New("no DMI"))
			}

			if name == "cat" && len(args) == 1 && args[0] == "/etc/machine-id" {
				return testssh.NewCommand([]byte("SudoPassword SUDO-SUCCESS\nmachine-id-master-1\n"))
			}

			return nil
		})

		remoteID, err := readRemoteMachineIdentity(t.Context(), cl)
		require.NoError(t, err)
		assert.Equal(t, "machine-id-master-1", remoteID.machineID)
		require.NoError(t, verifyRemoteMatchesExistingNode("10.0.0.20", remoteID, existing))
	})

	t.Run("seedFirstMasterNodeMatch errors when single or multiple nodes cannot be mapped", func(t *testing.T) {
		t.Parallel()

		b := &ClusterBootstrapper{Params: &Params{Options: &options.Options{}}}
		singleNode := []corev1.Node{
			*newStaticMasterNode("master-0", "192.168.10.10", "master"),
		}
		_, err := b.seedFirstMasterNodeMatch(t.Context(), "10.0.0.10", singleNode)
		require.ErrorContains(t, err, "cannot map first static master 10.0.0.10")

		nodes := []corev1.Node{
			*newStaticMasterNode("master-0", "192.168.10.10", "master"),
			*newStaticMasterNode("master-1", "192.168.10.20", "master"),
		}

		_, err = b.seedFirstMasterNodeMatch(t.Context(), "10.0.0.10", nodes)
		require.ErrorContains(t, err, "cannot map first static master 10.0.0.10")
	})

	t.Run("seedFirstMasterNodeMatchWithSSH verifies discovered node name belongs to existingNodes", func(t *testing.T) {
		t.Parallel()

		nodes := []corev1.Node{
			*newStaticMasterNode("master-0", "192.168.10.10", "master"),
		}

		makeClient := func(hostname string) func(context.Context) (libcon.SSHClient, error) {
			return func(ctx context.Context) (libcon.SSHClient, error) {
				sess := session.NewSession(session.Input{
					User:           "ubuntu",
					Port:           "22",
					AvailableHosts: []session.Host{{Host: "10.0.0.10", Name: "10.0.0.10"}},
				})
				cl := testssh.NewClient(sess, nil)
				require.NoError(t, cl.Start(ctx))
				cl.AddCommandProvider("10.0.0.10", func(_ testssh.Bastion, name string, _ ...string) *testssh.Command {
					if name == "cat" {
						return testssh.NewCommand(nil).WithErr(errors.New("not found"))
					}

					if name == "hostname" {
						return testssh.NewCommand([]byte(hostname + "\n"))
					}

					return nil
				})

				return cl, nil
			}
		}

		_, err := seedFirstMasterNodeMatchWithSSH(t.Context(), "10.0.0.10", nodes, makeClient("foreign-master"))
		require.ErrorContains(t, err, `not among the 1 existing master Nodes`)

		matched, err := seedFirstMasterNodeMatchWithSSH(t.Context(), "10.0.0.10", nodes, makeClient("master-0"))
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"master-0": "10.0.0.10"}, matched)
	})

	t.Run("non-master existing node is refused", func(t *testing.T) {
		t.Parallel()

		kubeCl := client.NewFakeKubernetesClient()
		_, err := kubeCl.CoreV1().Nodes().Create(t.Context(), newStaticMasterNode("worker-0", "192.168.10.20", "worker"), metav1.CreateOptions{})
		require.NoError(t, err)

		_, err = lookupStaticMasterNodeInCluster(t.Context(), kubeCl, "worker-0")
		require.ErrorContains(t, err, `expected "master"`)
	})
}

func TestOpenStandaloneClientForHost_TargetsRequestedHostAndStops(t *testing.T) {
	t.Parallel()

	sshProvider := testssh.NewSSHProvider(session.NewSession(session.Input{
		User:           "ubuntu",
		Port:           "22",
		AvailableHosts: []session.Host{{Host: "10.0.0.10", Name: "10.0.0.10"}},
	}), true)

	sshProvider.AddCommandProvider("10.0.0.20", func(_ testssh.Bastion, name string, _ ...string) *testssh.Command {
		if name == "cat" {
			return testssh.NewCommand(nil).WithErr(errors.New("not found"))
		}

		if name == "hostname" {
			return testssh.NewCommand([]byte("master-1\n"))
		}

		return nil
	})

	cl, stopFn, err := openStandaloneClientForHost(t.Context(), sshProvider, "10.0.0.20")
	require.NoError(t, err)
	require.NotNil(t, stopFn)

	hosts := cl.Session().AvailableHosts()
	require.Len(t, hosts, 1)
	assert.Equal(t, "10.0.0.20", hosts[0].Host)
	assert.Equal(t, "ubuntu", cl.Session().User)
	assert.True(t, cl.Live())

	name, err := discoverStaticMasterNodeName(t.Context(), cl)
	require.NoError(t, err)
	assert.Equal(t, "master-1", name)

	stopFn()
	assert.False(t, cl.Live(), "stopFn must stop the standalone client created by openStandaloneClientForHost")
}

func TestRunStaticMasterBootstrapScript_MarkersNoDuplicatesAndDeadlineCheck(t *testing.T) {
	t.Parallel()

	t.Run("captures markers without duplicating lastLines", func(t *testing.T) {
		t.Parallel()

		const (
			host      = "10.0.0.20"
			remoteDir = "/opt/deckhouse/tmp/dhctl-bootstrap.xyz789"
		)

		sess := session.NewSession(session.Input{
			User:           "ubuntu",
			Port:           "22",
			AvailableHosts: []session.Host{{Host: host, Name: host}},
		})
		cl := testssh.NewClient(sess, nil)
		require.NoError(t, cl.Start(t.Context()))

		cleanupRan := false
		addCleanHostAndPrivateUploadHandlers(t, cl, host, remoteDir, nil, nil, nil, func() { cleanupRan = true })

		cl.AddScriptProvider(host, func(_ testssh.Bastion, scriptPath string, _ ...string) *testssh.Script {
			if strings.HasSuffix(scriptPath, "bootstrap.sh") {
				return testssh.NewScript([]byte("line A\nRebooting the machine\nalready joined\nline C\n")).WithError(errors.New("connection reset"))
			}

			return nil
		})

		res, err := runStaticMasterBootstrapScript(t.Context(), cl, t.TempDir(), host, []byte("#!/bin/bash\n"), staticMasterBootstrapScriptTimeout)
		require.Error(t, err)
		assert.True(t, res.sawReboot)
		assert.True(t, res.sawAlreadyJoined)
		assert.Equal(t, []string{"line A", "Rebooting the machine", "already joined", "line C"}, res.lastLines)
		assert.True(t, cleanupRan)
	})

	t.Run("expired internal runCtx deadline returns error even if script returns nil", func(t *testing.T) {
		t.Parallel()

		const (
			host      = "10.0.0.20"
			remoteDir = "/opt/deckhouse/tmp/dhctl-bootstrap.timeout"
		)

		sess := session.NewSession(session.Input{
			User:           "ubuntu",
			Port:           "22",
			AvailableHosts: []session.Host{{Host: host, Name: host}},
		})
		cl := testssh.NewClient(sess, nil)
		require.NoError(t, cl.Start(t.Context()))
		addCleanHostAndPrivateUploadHandlers(t, cl, host, remoteDir, nil, nil, nil, nil)

		cl.AddScriptProvider(host, func(_ testssh.Bastion, scriptPath string, _ ...string) *testssh.Script {
			if strings.HasSuffix(scriptPath, "bootstrap.sh") {
				return testssh.NewScript([]byte("Rebooting the machine\n")).WithRun(func() {
					time.Sleep(40 * time.Millisecond)
				})
			}

			return nil
		})

		_, err := runStaticMasterBootstrapScript(t.Context(), cl, t.TempDir(), host, []byte("#!/bin/bash\n"), 15*time.Millisecond)
		require.ErrorIs(t, err, context.DeadlineExceeded)
	})
}

func TestRunStaticMasterBootstrapScript_UploadDirFailureStopsBeforeUpload(t *testing.T) {
	t.Parallel()

	const host = "10.0.0.20"

	sess := session.NewSession(session.Input{
		User:           "ubuntu",
		Port:           "22",
		AvailableHosts: []session.Host{{Host: host, Name: host}},
	})
	cl := testssh.NewClient(sess, nil)
	require.NoError(t, cl.Start(t.Context()))

	uploadCalled := false

	cl.AddCommandProvider(host, func(_ testssh.Bastion, name string, _ ...string) *testssh.Command {
		if name == "mkdir" {
			return testssh.NewCommand(nil).WithErr(errors.New("sudo failed"))
		}

		return nil
	})
	cl.AddScriptProvider(host, func(_ testssh.Bastion, _ string, _ ...string) *testssh.Script {
		uploadCalled = true
		return testssh.NewScript(nil)
	})

	_, err := runStaticMasterBootstrapScript(t.Context(), cl, t.TempDir(), host, []byte("#!/bin/bash\n"), staticMasterBootstrapScriptTimeout)
	require.ErrorContains(t, err, "/opt/deckhouse/tmp")
	assert.False(t, uploadCalled)
}

func TestClassifyStaticBootstrapScriptError(t *testing.T) {
	t.Parallel()

	kubeCl := client.NewFakeKubernetesClient()
	_, err := kubeCl.CoreV1().Nodes().Create(t.Context(), newStaticMasterNode("master-1", "192.168.10.20", "master"), metav1.CreateOptions{})
	require.NoError(t, err)

	exit2 := makeExitError(t, 2)
	exit1 := makeExitError(t, 1)
	exit255 := makeExitError(t, 255)
	master1ID := remoteMachineIdentity{systemUUID: "uuid-master-1", machineID: "machine-id-master-1"}

	t.Run("exit 2 succeeds when node is already master in this cluster with matching identity", func(t *testing.T) {
		t.Parallel()

		err := classifyStaticBootstrapScriptError(t.Context(), kubeCl, "master-1", "10.0.0.20", master1ID, bootstrapScriptRunResult{}, exit2)
		require.NoError(t, err)
	})

	t.Run("exit 2 fails when remote machine identity mismatches existing master", func(t *testing.T) {
		t.Parallel()

		wrongID := remoteMachineIdentity{systemUUID: "other-uuid", machineID: "other-machine"}
		err := classifyStaticBootstrapScriptError(t.Context(), kubeCl, "master-1", "10.0.0.20", wrongID, bootstrapScriptRunResult{}, exit2)
		require.ErrorContains(t, err, "does not match node systemUUID")
	})

	t.Run("deadline exceeded takes priority over exit 2 and exit 1 already joined", func(t *testing.T) {
		t.Parallel()

		combined2 := errors.Join(context.DeadlineExceeded, exit2)
		require.ErrorIs(t, classifyStaticBootstrapScriptError(t.Context(), kubeCl, "master-1", "10.0.0.20", master1ID, bootstrapScriptRunResult{}, combined2), context.DeadlineExceeded)

		combined1 := errors.Join(context.DeadlineExceeded, exit1)
		require.ErrorIs(t, classifyStaticBootstrapScriptError(t.Context(), kubeCl, "master-1", "10.0.0.20", master1ID, bootstrapScriptRunResult{sawAlreadyJoined: true}, combined1), context.DeadlineExceeded)
	})

	t.Run("exit 2 fails when node belongs to another cluster", func(t *testing.T) {
		t.Parallel()

		err := classifyStaticBootstrapScriptError(t.Context(), kubeCl, "foreign-node", "10.0.0.99", remoteMachineIdentity{}, bootstrapScriptRunResult{}, exit2)
		require.ErrorContains(t, err, "not a master of this cluster")
	})

	t.Run("exit 1 already joined succeeds for cluster master and fails for foreign host", func(t *testing.T) {
		t.Parallel()

		res := bootstrapScriptRunResult{sawAlreadyJoined: true}
		require.NoError(t, classifyStaticBootstrapScriptError(t.Context(), kubeCl, "master-1", "10.0.0.20", master1ID, res, exit1))

		err := classifyStaticBootstrapScriptError(t.Context(), kubeCl, "foreign-node", "10.0.0.99", remoteMachineIdentity{}, res, exit1)
		require.ErrorContains(t, err, "not a master of this cluster")
	})

	t.Run("SSH drop or exit 255 after reboot marker is tolerated", func(t *testing.T) {
		t.Parallel()

		res := bootstrapScriptRunResult{sawReboot: true}
		require.NoError(t, classifyStaticBootstrapScriptError(t.Context(), kubeCl, "master-2", "10.0.0.30", remoteMachineIdentity{}, res, errors.New("connection reset by peer")))
		require.NoError(t, classifyStaticBootstrapScriptError(t.Context(), kubeCl, "master-2", "10.0.0.30", remoteMachineIdentity{}, res, exit255))
	})

	t.Run("timeout or ordinary script exit after reboot marker is NOT masked", func(t *testing.T) {
		t.Parallel()

		res := bootstrapScriptRunResult{sawReboot: true, lastLines: []string{"Rebooting the machine", "failed"}}
		require.Error(t, classifyStaticBootstrapScriptError(t.Context(), kubeCl, "master-2", "10.0.0.30", remoteMachineIdentity{}, res, context.DeadlineExceeded))
		require.Error(t, classifyStaticBootstrapScriptError(t.Context(), kubeCl, "master-2", "10.0.0.30", remoteMachineIdentity{}, res, exit1))
	})

	t.Run("ordinary failure includes tailed output", func(t *testing.T) {
		t.Parallel()

		res := bootstrapScriptRunResult{lastLines: []string{"line 1", "ERROR: boom"}}
		err := classifyStaticBootstrapScriptError(t.Context(), kubeCl, "master-2", "10.0.0.30", remoteMachineIdentity{}, res, exit1)
		require.ErrorContains(t, err, "ERROR: boom")
	})
}

func TestResolveMasterInternalIP_ErrorsWhenEmpty(t *testing.T) {
	t.Parallel()

	kubeCl := client.NewFakeKubernetesClient()
	_, err := kubeCl.CoreV1().Nodes().Create(t.Context(), &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "no-ip-master"},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	_, err = resolveMasterInternalIP(t.Context(), kubeCl, "no-ip-master", "")
	require.ErrorContains(t, err, "has no InternalIP")
}
