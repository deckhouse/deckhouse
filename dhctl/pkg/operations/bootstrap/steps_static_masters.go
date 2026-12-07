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
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	libcon "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg"
	sshconfig "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg/ssh/config"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg/ssh/session"
	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app"
	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
	"github.com/deckhouse/deckhouse/dhctl/pkg/global"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/actions/entity"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/client"
	"github.com/deckhouse/deckhouse/dhctl/pkg/operations/bootstrap/rpp"
	"github.com/deckhouse/deckhouse/dhctl/pkg/operations/converge/infrastructure/hook/controlplane"
	"github.com/deckhouse/deckhouse/dhctl/pkg/state"
)

const (
	staticMasterBootstrapErrorLines    = 15
	staticMasterNodeGroupLabelKey      = "node.deckhouse.io/group"
	staticMasterRebootMarker           = "Rebooting the machine"
	staticMasterAlreadyJoinedMarker    = "already joined"
	staticMasterBashibleActiveExitCode = 2
	staticMasterAlreadyJoinedExitCode  = 1
	staticMasterSSHDisconnectExitCode  = 255
	staticMasterSIGKILLExitCode        = 137
	staticMasterSIGTERMExitCode        = 143
	systemdInactiveExitCode            = 3
	systemdNoSuchUnitExitCode          = 4
	staticMasterBootstrapScriptTimeout = 30 * time.Minute
)

type staticMasterDeps struct {
	waitRPP           func(ctx context.Context, kubeCl client.KubeClient) error
	fetchScript       func(ctx context.Context, kubeCl *client.KubernetesClient, expectedAPIServerHosts []string) ([]byte, error)
	openStandaloneSSH func(ctx context.Context, host string) (libcon.SSHClient, func(), error)
	waitReadiness     func(ctx context.Context, kubeCl *client.KubernetesClient, nodeName string) error
}

type staticMastersBootstrap struct {
	firstMasterHost       string
	additionalMasterHosts []string
	allHosts              []sshconfig.Host
	deps                  *staticMasterDeps
}

func (b *ClusterBootstrapper) defaultStaticMasterDeps() staticMasterDeps {
	return staticMasterDeps{
		waitRPP: rpp.WaitForInClusterProxy,
		fetchScript: func(ctx context.Context, kubeCl *client.KubernetesClient, expectedAPIServerHosts []string) ([]byte, error) {
			return entity.GetBootstrapScript(
				ctx,
				kubernetes.NewSimpleKubeClientGetter(kubeCl),
				global.MasterNodeGroupName,
				global.ShowDeckhouseLogs,
				expectedAPIServerHosts...,
			)
		},
		openStandaloneSSH: b.openStaticMasterStandaloneClient,
		waitReadiness:     waitForStaticMasterReadiness,
	}
}

func (b *ClusterBootstrapper) resolveStaticMasterDeps(sm *staticMastersBootstrap) staticMasterDeps {
	deps := b.defaultStaticMasterDeps()
	if sm == nil || sm.deps == nil {
		return deps
	}

	if sm.deps.waitRPP != nil {
		deps.waitRPP = sm.deps.waitRPP
	}

	if sm.deps.fetchScript != nil {
		deps.fetchScript = sm.deps.fetchScript
	}

	if sm.deps.openStandaloneSSH != nil {
		deps.openStandaloneSSH = sm.deps.openStandaloneSSH
	}

	if sm.deps.waitReadiness != nil {
		deps.waitReadiness = sm.deps.waitReadiness
	}

	return deps
}

func hasAdditionalStaticMasters(metaConfig *config.MetaConfig, immutableMaster bool, hosts []sshconfig.Host) bool {
	return metaConfig != nil && metaConfig.IsStatic() && !immutableMaster && len(hosts) >= 2
}

func (c *bootstrapContext) hasAdditionalStaticMasters() bool {
	return c != nil && c.staticMasters != nil && len(c.staticMasters.additionalMasterHosts) > 0
}

func (c *bootstrapContext) staticAdditionalMasterHosts() []string {
	if c == nil || c.staticMasters == nil {
		return nil
	}

	return c.staticMasters.additionalMasterHosts
}

func (c *bootstrapContext) staticMasterCount() int {
	if c == nil || c.staticMasters == nil {
		return 0
	}

	return len(c.staticMasters.allHosts)
}

func (c *bootstrapContext) staticConnectionConfigForCache(base *sshconfig.ConnectionConfig) *sshconfig.ConnectionConfig {
	if c == nil || c.staticMasters == nil || len(c.staticMasters.allHosts) == 0 {
		return base
	}

	var cfg *sshconfig.Config
	if base != nil {
		cfg = base.Config
	}

	return &sshconfig.ConnectionConfig{
		Config: cfg,
		Hosts:  append([]sshconfig.Host(nil), c.staticMasters.allHosts...),
	}
}

func (b *ClusterBootstrapper) prepareStaticMasters(
	ctx context.Context,
	bctx *bootstrapContext,
	allHosts []sshconfig.Host,
) error {
	if !hasAdditionalStaticMasters(bctx.metaConfig, bctx.immutable != nil, allHosts) {
		return nil
	}

	addresses, err := normalizeAndValidateStaticMasterHosts(allHosts)
	if err != nil {
		return err
	}

	if len(addresses)%2 == 0 {
		dhlog.FromContext(ctx).WarnContext(ctx, fmt.Sprintf(
			"Configured %d static master hosts (even number). An odd number of control-plane nodes (3, 5, ...) is recommended for etcd quorum fault tolerance.",
			len(addresses),
		))
	}

	firstHost, err := electFirstStaticMaster(ctx, bctx.stateCache, addresses)
	if err != nil {
		return err
	}

	additionalHosts := make([]string, 0, len(addresses)-1)
	for _, addr := range addresses {
		if addr != firstHost {
			additionalHosts = append(additionalHosts, addr)
		}
	}

	slices.Sort(additionalHosts)

	orderedAllHosts := make([]sshconfig.Host, 0, len(addresses))
	orderedAllHosts = append(orderedAllHosts, sshconfig.Host{Host: firstHost})

	for _, addr := range additionalHosts {
		orderedAllHosts = append(orderedAllHosts, sshconfig.Host{Host: addr})
	}

	bctx.staticMasters = &staticMastersBootstrap{
		firstMasterHost:       firstHost,
		additionalMasterHosts: additionalHosts,
		allHosts:              orderedAllHosts,
	}

	b.pinSSHAndKubeProviderToFirstMaster(ctx, firstHost)

	dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf(
		"Bootstrapping %d static masters: first master %s, additional masters [%s]",
		len(addresses), firstHost, strings.Join(additionalHosts, ", "),
	))

	return nil
}

func normalizeAndValidateStaticMasterHosts(hosts []sshconfig.Host) ([]string, error) {
	seen := make(map[string]struct{}, len(hosts))
	addresses := make([]string, 0, len(hosts))

	for _, h := range hosts {
		addr := strings.TrimSpace(h.Host)
		if addr == "" {
			return nil, errors.New("empty SSH host address in --ssh-host or --connection-config")
		}

		if _, dup := seen[addr]; dup {
			return nil, fmt.Errorf("duplicate static master SSH host %q: every master needs a distinct host address", addr)
		}

		seen[addr] = struct{}{}
		addresses = append(addresses, addr)
	}

	return addresses, nil
}

func electFirstStaticMaster(ctx context.Context, stateCache state.Cache, addresses []string) (string, error) {
	st, err := state.InitStaticBootstrapState(ctx, stateCache, addresses[0])
	if err != nil {
		return "", err
	}

	first := strings.TrimSpace(st.FirstMaster)
	if !slices.Contains(addresses, first) {
		return "", fmt.Errorf(
			"this static cluster was started on %s and --ssh-host names only %s: the first master is where the control plane already runs, so include %s too",
			first, strings.Join(addresses, ", "), first,
		)
	}

	return first, nil
}

// lib-connection rotates across AvailableHosts before the first dial and on retries,
// so pinning to firstHost isolates master-0 operations and rebuilds KubeProvider around it.
func (b *ClusterBootstrapper) pinSSHAndKubeProviderToFirstMaster(ctx context.Context, firstHost string) {
	if b.SSHProviderInitializer == nil {
		return
	}

	currentCfg := b.SSHProviderInitializer.GetConfig()
	pinnedCfg := &sshconfig.ConnectionConfig{
		Hosts: []sshconfig.Host{{Host: firstHost}},
	}

	if currentCfg != nil && currentCfg.Config != nil {
		pinnedCfg.Config = currentCfg.Config.Clone()
	}

	b.SSHProviderInitializer.Reinitialize(ctx, b.SSHProviderInitializer.GetSettings(), pinnedCfg)

	if b.DirectKubeProvider || (b.Options != nil && b.Options.Kube.IsDefined()) {
		return
	}

	if kp := b.SSHProviderInitializer.GetKubeProvider(ctx); kp != nil {
		b.KubeProvider = kp
	}
}

func (b *ClusterBootstrapper) bootstrapStaticAdditionalMasters(
	ctx context.Context,
	bctx *bootstrapContext,
	kubeCl *client.KubernetesClient,
) error {
	return dhlog.RunProcess(ctx, dhlog.FromContext(ctx), "Bootstrap additional static master nodes", func(ctx context.Context) error {
		deps := b.resolveStaticMasterDeps(bctx.staticMasters)

		if err := deps.waitRPP(ctx, kubeCl.KubeClient); err != nil {
			return err
		}

		expectedAPIServerHosts, existingNodes, err := discoverClusterMasters(ctx, kubeCl)
		if err != nil {
			return err
		}

		matchedNodes, err := b.seedFirstMasterNodeMatch(ctx, bctx.staticMasters.firstMasterHost, existingNodes)
		if err != nil {
			return err
		}

		for _, host := range bctx.staticMasters.additionalMasterHosts {
			joinedNodeName, joinedIP, err := b.bootstrapSingleStaticAdditionalMaster(
				ctx, bctx, kubeCl, deps, host, expectedAPIServerHosts, matchedNodes,
			)
			if err != nil {
				return err
			}

			if joinedNodeName != "" {
				matchedNodes[joinedNodeName] = host
			}

			if joinedIP != "" && !slices.Contains(expectedAPIServerHosts, joinedIP) {
				expectedAPIServerHosts = append(expectedAPIServerHosts, joinedIP)
			}
		}

		return nil
	})
}

func (b *ClusterBootstrapper) seedFirstMasterNodeMatch(
	ctx context.Context,
	firstMasterHost string,
	existingNodes []corev1.Node,
) (map[string]string, error) {
	var getFirstClient func(context.Context) (libcon.SSHClient, error)
	if b.SSHProviderInitializer != nil {
		getFirstClient = func(ctx context.Context) (libcon.SSHClient, error) {
			sshProvider, err := b.SSHProviderInitializer.GetSSHProvider(ctx)
			if err != nil {
				return nil, fmt.Errorf("resolve first master %s node name: %w", firstMasterHost, err)
			}

			if sshProvider == nil {
				return nil, nil
			}

			firstCl, err := sshProvider.Client(ctx)
			if err != nil {
				return nil, fmt.Errorf("connect to first master %s to identify its Node: %w", firstMasterHost, err)
			}

			return firstCl, nil
		}
	}

	return seedFirstMasterNodeMatchWithSSH(ctx, firstMasterHost, existingNodes, getFirstClient)
}

func seedFirstMasterNodeMatchWithSSH(
	ctx context.Context,
	firstMasterHost string,
	existingNodes []corev1.Node,
	getFirstClient func(context.Context) (libcon.SSHClient, error),
) (map[string]string, error) {
	matchedNodes := make(map[string]string, len(existingNodes)+2)
	if len(existingNodes) == 0 {
		return matchedNodes, nil
	}

	existingByName := make(map[string]struct{}, len(existingNodes))
	for i := range existingNodes {
		existingByName[existingNodes[i].Name] = struct{}{}
		for _, addr := range existingNodes[i].Status.Addresses {
			if (addr.Type == corev1.NodeInternalIP || addr.Type == corev1.NodeExternalIP) && addr.Address == firstMasterHost {
				matchedNodes[existingNodes[i].Name] = firstMasterHost
				return matchedNodes, nil
			}
		}
	}

	if getFirstClient != nil {
		firstCl, err := getFirstClient(ctx)
		if err != nil {
			return nil, err
		}

		if firstCl != nil {
			name, err := discoverStaticMasterNodeName(ctx, firstCl)
			if err != nil {
				return nil, fmt.Errorf("discover first master %s node name: %w", firstMasterHost, err)
			}

			if _, ok := existingByName[name]; !ok {
				return nil, fmt.Errorf(
					"first static master %s reported node name %q, which is not among the %d existing master Nodes in the cluster",
					firstMasterHost, name, len(existingNodes),
				)
			}

			matchedNodes[name] = firstMasterHost

			return matchedNodes, nil
		}
	}

	return nil, fmt.Errorf(
		"cannot map first static master %s to any of the %d existing master Nodes in the cluster",
		firstMasterHost, len(existingNodes),
	)
}

func (b *ClusterBootstrapper) bootstrapSingleStaticAdditionalMaster(
	ctx context.Context,
	bctx *bootstrapContext,
	kubeCl *client.KubernetesClient,
	deps staticMasterDeps,
	host string,
	expectedAPIServerHosts []string,
	matchedNodes map[string]string,
) (string, string, error) {
	sshCl, stopClient, err := deps.openStandaloneSSH(ctx, host)
	if err != nil {
		return "", "", fmt.Errorf("connect to additional static master %s: %w", host, err)
	}

	stopped := false

	closeSSH := func() {
		if !stopped && stopClient != nil {
			stopped = true

			stopClient()
		}
	}
	defer closeSSH()

	nodeName, err := discoverStaticMasterNodeName(ctx, sshCl)
	if err != nil {
		return "", "", fmt.Errorf("discover node name on static master %s: %w", host, err)
	}

	if prevHost, dup := matchedNodes[nodeName]; dup && prevHost != host {
		return "", "", fmt.Errorf(
			"static master %s resolved to node name %q, which already belongs to master %s: check hostname and /var/lib/bashible/discovered-node-name",
			host, nodeName, prevHost,
		)
	}

	remoteID, err := readRemoteMachineIdentity(ctx, sshCl)
	if err != nil {
		return "", "", fmt.Errorf("read machine identity on static master %s: %w", host, err)
	}

	existingNode, err := lookupStaticMasterNodeInCluster(ctx, kubeCl, nodeName)
	if err != nil {
		return "", "", fmt.Errorf("check node %q (%s) in cluster: %w", nodeName, host, err)
	}

	if existingNode != nil {
		if err := verifyRemoteMatchesExistingNode(host, remoteID, existingNode); err != nil {
			return "", "", err
		}

		dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf(
			"Static master node %q (%s) is already registered in this cluster; skipping bootstrap script and waiting for readiness",
			nodeName, host,
		))
		closeSSH()

		if err := deps.waitReadiness(ctx, kubeCl, nodeName); err != nil {
			return "", "", err
		}

		ip, err := resolveMasterInternalIP(ctx, kubeCl, nodeName, nodeInternalIP(existingNode))
		return nodeName, ip, err
	}

	if err := verifyStaticMasterNotForeignCluster(ctx, sshCl, host, nodeName); err != nil {
		return "", "", err
	}

	scriptBytes, err := deps.fetchScript(ctx, kubeCl, expectedAPIServerHosts)
	if err != nil {
		return "", "", fmt.Errorf("fetch master bootstrap script for %s (%s): %w", nodeName, host, err)
	}

	if err := state.RecordTouchedStaticHost(ctx, bctx.stateCache, host); err != nil {
		return "", "", fmt.Errorf("record touched static host %s in state cache: %w", host, err)
	}

	runRes, runErr := runStaticMasterBootstrapScript(ctx, sshCl, b.TmpDir, host, scriptBytes, staticMasterBootstrapScriptTimeout)
	if runErr != nil {
		if err := classifyStaticBootstrapScriptError(ctx, kubeCl, nodeName, host, remoteID, runRes, runErr); err != nil {
			return "", "", err
		}
	} else if updatedName := readDiscoveredNodeNameBestEffort(ctx, sshCl); updatedName != "" && updatedName != nodeName {
		if prevHost, dup := matchedNodes[updatedName]; dup && prevHost != host {
			return "", "", fmt.Errorf(
				"static master %s reported discovered node name %q after bootstrap.sh, which already belongs to master %s",
				host, updatedName, prevHost,
			)
		}

		if updatedNode, err := lookupStaticMasterNodeInCluster(ctx, kubeCl, updatedName); err != nil {
			return "", "", fmt.Errorf("check updated node %q (%s) in cluster: %w", updatedName, host, err)
		} else if updatedNode != nil {
			if err := verifyRemoteMatchesExistingNode(host, remoteID, updatedNode); err != nil {
				return "", "", err
			}
		}

		nodeName = updatedName
	}

	// Stop the standalone SSH client before waiting on a possible first-run reboot so keepalive does not spin.
	closeSSH()

	if err := deps.waitReadiness(ctx, kubeCl, nodeName); err != nil {
		return "", "", err
	}

	ip, err := resolveMasterInternalIP(ctx, kubeCl, nodeName, "")
	return nodeName, ip, err
}

func (b *ClusterBootstrapper) openStaticMasterStandaloneClient(
	ctx context.Context,
	host string,
) (libcon.SSHClient, func(), error) {
	sshProvider, err := b.SSHProviderInitializer.GetSSHProvider(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("get SSH provider: %w", err)
	}

	return openStandaloneClientForHost(ctx, sshProvider, host)
}

func openStandaloneClientForHost(
	ctx context.Context,
	sshProvider libcon.SSHProvider,
	host string,
) (libcon.SSHClient, func(), error) {
	standaloneProvider, ok := sshProvider.(libcon.StandaloneClientProvider)
	if !ok {
		return nil, nil, errors.New("SSH provider does not support standalone clients")
	}

	sess := session.NewSession(session.Input{
		AvailableHosts: []session.Host{{Host: host, Name: host}},
	})
	key := "bootstrap-static-master/" + host

	stopFn := func() {
		stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()

		standaloneProvider.StopStandaloneClientFor(stopCtx, key)
	}

	sshCl, err := standaloneProvider.StandaloneClientFor(
		ctx,
		key,
		sess,
		nil,
		libcon.SSHClientWithSetFromDefaultsIfNeeded(),
	)
	if err != nil {
		// Abort any background creation that may still be running under the provider context.
		stopFn()
		return nil, nil, fmt.Errorf("open standalone SSH client for %s: %w", host, err)
	}

	return sshCl, stopFn, nil
}

func trimSudoSuccessMarker(raw string) string {
	if idx := strings.LastIndex(raw, "SUDO-SUCCESS"); idx >= 0 {
		raw = raw[idx+len("SUDO-SUCCESS"):]
	}

	return strings.TrimSpace(raw)
}

// runSudoCommandOutput captures stdout and stderr while preserving Sudo() across both gossh and legacy clissh.
// clissh.Command.Output rebuilds the command without Sudo(), whereas Sudo() + Run() keeps it.
func runSudoCommandOutput(
	ctx context.Context,
	sshCl libcon.SSHClient,
	name string,
	args ...string,
) (string, string, error) {
	cmdCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	cmd := sshCl.Command(name, args...)
	cmd.Sudo(cmdCtx)
	cmd.WithTimeout(15 * time.Second)

	var (
		mu          sync.Mutex
		stdoutLines []string
		stderrLines []string
	)

	cmd.WithStdoutHandler(func(line string) {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			return
		}

		mu.Lock()
		stdoutLines = append(stdoutLines, trimmed)
		mu.Unlock()
	})
	cmd.WithStderrHandler(func(line string) {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			return
		}

		mu.Lock()
		stderrLines = append(stderrLines, trimmed)
		mu.Unlock()
	})

	err := cmd.Run(cmdCtx)

	mu.Lock()
	stdout := trimSudoSuccessMarker(strings.Join(stdoutLines, "\n"))
	stderr := strings.TrimSpace(strings.Join(stderrLines, "\n"))
	mu.Unlock()

	if stdout == "" {
		stdout = trimSudoSuccessMarker(string(cmd.StdoutBytes()))
	}

	if stderr == "" {
		stderr = strings.TrimSpace(string(cmd.StderrBytes()))
	}

	if cmdCtx.Err() != nil {
		if err != nil {
			return stdout, stderr, fmt.Errorf("%w: %w", cmdCtx.Err(), err)
		}

		return stdout, stderr, cmdCtx.Err()
	}

	return stdout, stderr, err
}

// Mirrors bb-discover-node-name for Static nodeType in candi/bashible/lib.sh.tpl.
func discoverStaticMasterNodeName(ctx context.Context, sshCl libcon.SSHClient) (string, error) {
	if discovered := readDiscoveredNodeNameBestEffort(ctx, sshCl); discovered != "" {
		return discovered, nil
	}

	cmdCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	cmd := sshCl.Command("hostname")
	cmd.WithTimeout(30 * time.Second)

	stdout, stderr, err := cmd.Output(cmdCtx)
	if err != nil {
		return "", fmt.Errorf("run hostname: %w (stderr: %s)", err, strings.TrimSpace(string(stderr)))
	}

	if cmdCtx.Err() != nil {
		return "", cmdCtx.Err()
	}

	name := strings.TrimSpace(string(stdout))
	if name == "" {
		return "", errors.New("hostname command returned empty output")
	}

	return name, nil
}

func readDiscoveredNodeNameBestEffort(ctx context.Context, sshCl libcon.SSHClient) string {
	out, _, err := runSudoCommandOutput(ctx, sshCl, "cat", "/var/lib/bashible/discovered-node-name")
	if err != nil {
		return ""
	}

	return strings.TrimSpace(out)
}

type remoteMachineIdentity struct {
	systemUUID string
	machineID  string
}

func readRemoteMachineIdentity(ctx context.Context, sshCl libcon.SSHClient) (remoteMachineIdentity, error) {
	var id remoteMachineIdentity

	uuidOut, _, err := runSudoCommandOutput(ctx, sshCl, "cat", "/sys/class/dmi/id/product_uuid")
	if err != nil && ctx.Err() != nil {
		return id, ctx.Err()
	}

	if err == nil {
		id.systemUUID = strings.TrimSpace(uuidOut)
	}

	machineIDOut, _, err := runSudoCommandOutput(ctx, sshCl, "cat", "/etc/machine-id")
	if err != nil && ctx.Err() != nil {
		return id, ctx.Err()
	}

	if err == nil {
		id.machineID = strings.TrimSpace(machineIDOut)
	}

	return id, nil
}

func lookupStaticMasterNodeInCluster(ctx context.Context, kubeCl *client.KubernetesClient, nodeName string) (*corev1.Node, error) {
	node, err := kubeCl.CoreV1().Nodes().Get(ctx, nodeName, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}

		return nil, err
	}

	group := node.Labels[staticMasterNodeGroupLabelKey]
	if group != global.MasterNodeGroupName {
		return nil, fmt.Errorf(
			"node %q already exists in this cluster with %s=%q, expected %q",
			nodeName, staticMasterNodeGroupLabelKey, group, global.MasterNodeGroupName,
		)
	}

	return node, nil
}

func verifyRemoteMatchesExistingNode(host string, remoteID remoteMachineIdentity, existingNode *corev1.Node) error {
	nodeUUID := strings.TrimSpace(existingNode.Status.NodeInfo.SystemUUID)
	nodeMachineID := strings.TrimSpace(existingNode.Status.NodeInfo.MachineID)

	if nodeUUID == "" && nodeMachineID == "" {
		for _, addr := range existingNode.Status.Addresses {
			if (addr.Type == corev1.NodeInternalIP || addr.Type == corev1.NodeExternalIP) && addr.Address == host {
				return nil
			}
		}

		return fmt.Errorf(
			"static master %s resolved to existing cluster node %q, but the Node has no systemUUID or machineID and none of its addresses match %s",
			host, existingNode.Name, host,
		)
	}

	matched := false

	if nodeUUID != "" && remoteID.systemUUID != "" {
		if !strings.EqualFold(remoteID.systemUUID, nodeUUID) {
			return fmt.Errorf(
				"static master %s resolved to existing cluster node %q, but remote systemUUID %q does not match node systemUUID %q: remove stale /var/lib/bashible/discovered-node-name or fix duplicate hostname",
				host, existingNode.Name, remoteID.systemUUID, nodeUUID,
			)
		}

		matched = true
	}

	if nodeMachineID != "" && remoteID.machineID != "" {
		if !strings.EqualFold(remoteID.machineID, nodeMachineID) {
			return fmt.Errorf(
				"static master %s resolved to existing cluster node %q, but remote machine-id %q does not match node machineID %q: remove stale /var/lib/bashible/discovered-node-name or fix duplicate hostname",
				host, existingNode.Name, remoteID.machineID, nodeMachineID,
			)
		}

		matched = true
	}

	if !matched {
		return fmt.Errorf(
			"static master %s resolved to existing cluster node %q, but neither systemUUID nor machine-id could be verified on the remote host",
			host, existingNode.Name,
		)
	}

	return nil
}

func isInactiveSystemdState(out string) bool {
	switch strings.ToLower(strings.TrimSpace(out)) {
	case "inactive", "unknown", "failed", "deactivating", "not-found":
		return true
	default:
		return false
	}
}

// Check before recording touchedHosts so a host belonging to another cluster is refused
// before bootstrap modifies or marks it for abort cleanup. Fails closed on SSH/sudo/timeout errors.
func verifyStaticMasterNotForeignCluster(ctx context.Context, sshCl libcon.SSHClient, host, nodeName string) error {
	out, stderr, err := runSudoCommandOutput(ctx, sshCl, "systemctl", "is-active", "bashible.timer")
	if err == nil {
		return fmt.Errorf(
			"static master %s (%s) already has bashible.timer active (status %q), but node %q is not a master of this cluster: clean up the host or point --ssh-host at a clean machine",
			host, nodeName, strings.TrimSpace(out), nodeName,
		)
	}

	status, hasStatus := commandExitStatus(err)
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
		!hasStatus || (status != systemdInactiveExitCode && status != systemdNoSuchUnitExitCode) || !isInactiveSystemdState(out) {
		return fmt.Errorf(
			"check bashible.timer on static master %s (%s): %w (stdout: %q, stderr: %q)",
			host, nodeName, err, out, stderr,
		)
	}

	for _, markerPath := range []string{"/etc/kubernetes/kubelet.conf", "/etc/kubernetes/admin.conf"} {
		statOut, statErrOut, statErr := runSudoCommandOutput(ctx, sshCl, "env", "LC_ALL=C", "stat", markerPath)
		if statErr == nil {
			return fmt.Errorf(
				"static master %s (%s) already has %s, but node %q is not a master of this cluster: clean up the host or point --ssh-host at a clean machine",
				host, nodeName, markerPath, nodeName,
			)
		}

		statStatus, hasStatStatus := commandExitStatus(statErr)
		missing := (strings.Contains(statErrOut, markerPath) && strings.Contains(statErrOut, "No such file or directory")) ||
			(strings.Contains(statOut, markerPath) && strings.Contains(statOut, "No such file or directory"))

		if errors.Is(statErr, context.DeadlineExceeded) || errors.Is(statErr, context.Canceled) ||
			!hasStatStatus || statStatus != 1 || !missing {
			return fmt.Errorf(
				"check %s on static master %s (%s): %w (stdout: %q, stderr: %q)",
				markerPath, host, nodeName, statErr, statOut, statErrOut,
			)
		}
	}

	return nil
}

func discoverClusterMasters(ctx context.Context, kubeCl *client.KubernetesClient) ([]string, []corev1.Node, error) {
	nodes, err := kubeCl.CoreV1().Nodes().List(ctx, metav1.ListOptions{
		LabelSelector: staticMasterNodeGroupLabelKey + "=" + global.MasterNodeGroupName,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("list existing master nodes: %w", err)
	}

	seen := make(map[string]struct{}, len(nodes.Items))
	ips := make([]string, 0, len(nodes.Items))

	for i := range nodes.Items {
		ip := nodeInternalIP(&nodes.Items[i])
		if ip == "" {
			continue
		}

		if _, ok := seen[ip]; ok {
			continue
		}

		seen[ip] = struct{}{}
		ips = append(ips, ip)
	}

	slices.Sort(ips)

	return ips, nodes.Items, nil
}

func nodeInternalIP(node *corev1.Node) string {
	if node == nil {
		return ""
	}

	for _, addr := range node.Status.Addresses {
		if addr.Type == corev1.NodeInternalIP && addr.Address != "" {
			return addr.Address
		}
	}

	return ""
}

func resolveMasterInternalIP(ctx context.Context, kubeCl *client.KubernetesClient, nodeName, fallback string) (string, error) {
	node, err := kubeCl.CoreV1().Nodes().Get(ctx, nodeName, metav1.GetOptions{})
	if err != nil {
		if fallback != "" {
			return fallback, nil
		}

		return "", fmt.Errorf("read internal IP of joined master %q: %w", nodeName, err)
	}

	if ip := nodeInternalIP(node); ip != "" {
		return ip, nil
	}

	if fallback != "" {
		return fallback, nil
	}

	return "", fmt.Errorf("joined master %q has no InternalIP address", nodeName)
}

type bootstrapScriptRunResult struct {
	lastLines        []string
	sawReboot        bool
	sawAlreadyJoined bool
}

// Create a private 0700 subdirectory owned by the SSH user under /opt/deckhouse/tmp so that even
// when gossh uploads bootstrap.sh with mode 0755, other local users cannot traverse or read the
// bootstrap token embedded in the script. Avoids sh -c quoting quirks across gossh and clissh.
func prepareStaticMasterPrivateUploadDir(ctx context.Context, sshCl libcon.SSHClient) (string, error) {
	for _, spec := range []struct {
		name string
		args []string
	}{
		{name: "mkdir", args: []string{"-p", "-m", "0755", app.NodeDeckhouseDirectoryPath}},
		{name: "mkdir", args: []string{"-p", "-m", "1777", app.DeckhouseNodeTmpPath}},
		{name: "chmod", args: []string{"1777", app.DeckhouseNodeTmpPath}},
	} {
		cmd := sshCl.Command(spec.name, spec.args...)
		cmd.Sudo(ctx)
		cmd.WithTimeout(30 * time.Second)

		if err := cmd.Run(ctx); err != nil {
			return "", fmt.Errorf("prepare remote upload base directory %s: %w", app.DeckhouseNodeTmpPath, err)
		}
	}

	templateArg := app.DeckhouseNodeTmpPath + "/dhctl-bootstrap.XXXXXX"

	mkCtx, cancelMk := context.WithTimeout(ctx, 30*time.Second)
	defer cancelMk()

	dirCmd := sshCl.Command("mktemp", "-d", templateArg)
	dirCmd.WithTimeout(30 * time.Second)

	stdout, stderr, err := dirCmd.Output(mkCtx)
	if err != nil {
		return "", fmt.Errorf("create private remote upload directory under %s: %w (stderr: %s)",
			app.DeckhouseNodeTmpPath, err, strings.TrimSpace(string(stderr)))
	}

	if mkCtx.Err() != nil {
		return "", fmt.Errorf("create private remote upload directory under %s: %w", app.DeckhouseNodeTmpPath, mkCtx.Err())
	}

	remoteDir := strings.TrimSpace(string(stdout))
	expectedPrefix := app.DeckhouseNodeTmpPath + "/dhctl-bootstrap."

	if remoteDir == "" || strings.ContainsAny(remoteDir, "\r\n \t") || !strings.HasPrefix(remoteDir, expectedPrefix) {
		return "", fmt.Errorf("unexpected private remote upload directory %q", remoteDir)
	}

	chmodCmd := sshCl.Command("chmod", "0700", remoteDir)
	chmodCmd.WithTimeout(30 * time.Second)

	if err := chmodCmd.Run(ctx); err != nil {
		cleanupStaticMasterRemoteUploadDir(ctx, sshCl, remoteDir)
		return "", fmt.Errorf("restrict permissions on private remote upload directory %s: %w", remoteDir, err)
	}

	return remoteDir, nil
}

func cleanupStaticMasterRemoteUploadDir(ctx context.Context, sshCl libcon.SSHClient, remoteDir string) {
	if remoteDir == "" {
		return
	}

	cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()

	cmd := sshCl.Command("rm", "-rf", remoteDir)
	cmd.WithTimeout(10 * time.Second)
	_ = cmd.Run(cleanCtx)
}

func runStaticMasterBootstrapScript(
	ctx context.Context,
	sshCl libcon.SSHClient,
	baseTmpDir string,
	host string,
	scriptBytes []byte,
	scriptTimeout time.Duration,
) (bootstrapScriptRunResult, error) {
	remoteUploadDir, err := prepareStaticMasterPrivateUploadDir(ctx, sshCl)
	if err != nil {
		return bootstrapScriptRunResult{}, err
	}
	defer cleanupStaticMasterRemoteUploadDir(ctx, sshCl, remoteUploadDir)

	tmpDir, err := os.MkdirTemp(baseTmpDir, "dhctl-static-master-bootstrap-")
	if err != nil {
		return bootstrapScriptRunResult{}, fmt.Errorf("create temp directory for bootstrap script: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	scriptPath := filepath.Join(tmpDir, "bootstrap.sh")
	if err := os.WriteFile(scriptPath, scriptBytes, 0o700); err != nil {
		return bootstrapScriptRunResult{}, fmt.Errorf("write bootstrap script: %w", err)
	}

	logger := dhlog.FromContext(ctx)

	var (
		mu            sync.Mutex
		streamedLines int
		result        bootstrapScriptRunResult
	)

	consumeChunk := func(raw string, logLine bool) {
		for line := range strings.SplitSeq(raw, "\n") {
			if logLine && line != "" {
				logger.LogAttrs(ctx, slog.LevelInfo, fmt.Sprintf("[%s] %s", host, line), dhlog.FileOnly())
			}

			trimmed := strings.TrimSpace(line)
			if trimmed == "" {
				continue
			}

			mu.Lock()
			if logLine {
				streamedLines++
			}

			if strings.Contains(trimmed, staticMasterRebootMarker) {
				result.sawReboot = true
			}

			if strings.Contains(strings.ToLower(trimmed), staticMasterAlreadyJoinedMarker) {
				result.sawAlreadyJoined = true
			}

			result.lastLines = append(result.lastLines, trimmed)
			if len(result.lastLines) > staticMasterBootstrapErrorLines {
				result.lastLines = result.lastLines[len(result.lastLines)-staticMasterBootstrapErrorLines:]
			}
			mu.Unlock()
		}
	}

	runCtx, cancel := context.WithTimeout(ctx, scriptTimeout)
	defer cancel()

	err = dhlog.RunProcess(runCtx, logger, fmt.Sprintf("Execute bootstrap.sh on static master %s", host), func(ctx context.Context) error {
		script := sshCl.UploadScript(scriptPath)
		script.Sudo()
		script.WithExecuteUploadDir(remoteUploadDir)
		script.WithCleanupAfterExec(true)
		script.WithTimeout(scriptTimeout)
		script.WithStdoutHandler(func(raw string) { consumeChunk(raw, true) })

		stdout, runErr := script.Execute(ctx)

		mu.Lock()
		hadStream := streamedLines > 0
		mu.Unlock()

		if !hadStream && len(stdout) > 0 {
			consumeChunk(string(stdout), false)
		}

		if runCtx.Err() != nil {
			if runErr != nil {
				return fmt.Errorf("%w: %w", runCtx.Err(), runErr)
			}

			return runCtx.Err()
		}

		return runErr
	})
	if err != nil {
		return result, err
	}

	return result, nil
}

// Mirrors exit-code semantics in modules/040-node-manager/images/node-controller/src/internal/bootstrap/cloudconfig.go
// and first-run reboot behavior in candi/bashible/common-steps/all/099_reboot.sh.tpl.
func classifyStaticBootstrapScriptError(
	ctx context.Context,
	kubeCl *client.KubernetesClient,
	nodeName string,
	host string,
	remoteID remoteMachineIdentity,
	res bootstrapScriptRunResult,
	runErr error,
) error {
	if errors.Is(runErr, context.DeadlineExceeded) || errors.Is(runErr, context.Canceled) {
		if len(res.lastLines) > 0 {
			return fmt.Errorf("execute bootstrap.sh on static master %s (%s): %w\nlast output:\n%s",
				host, nodeName, runErr, strings.Join(res.lastLines, "\n"))
		}

		return fmt.Errorf("execute bootstrap.sh on static master %s (%s): %w", host, nodeName, runErr)
	}

	status, hasStatus := commandExitStatus(runErr)

	if hasStatus && status == staticMasterBashibleActiveExitCode {
		existingNode, err := lookupStaticMasterNodeInCluster(ctx, kubeCl, nodeName)
		if err != nil {
			return fmt.Errorf("verify node %q (%s) after bootstrap.sh exit 2: %w", nodeName, host, err)
		}

		if existingNode != nil {
			if err := verifyRemoteMatchesExistingNode(host, remoteID, existingNode); err != nil {
				return err
			}

			dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf(
				"Static master %q (%s) already has bashible.timer active and belongs to this cluster; continuing to readiness checks",
				nodeName, host,
			))

			return nil
		}

		return fmt.Errorf(
			"static master %s (%s) already has bashible.timer active (exit 2), but node %q is not a master of this cluster: clean up the host or point --ssh-host at a clean machine",
			host, nodeName, nodeName,
		)
	}

	if hasStatus && status == staticMasterAlreadyJoinedExitCode && res.sawAlreadyJoined {
		existingNode, err := lookupStaticMasterNodeInCluster(ctx, kubeCl, nodeName)
		if err != nil {
			return fmt.Errorf("verify node %q (%s) after bootstrap.sh exit 1: %w", nodeName, host, err)
		}

		if existingNode != nil {
			if err := verifyRemoteMatchesExistingNode(host, remoteID, existingNode); err != nil {
				return err
			}

			dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf(
				"Static master %q (%s) already joined this cluster; continuing to readiness checks",
				nodeName, host,
			))

			return nil
		}

		return fmt.Errorf(
			"static master %s (%s) already has /etc/kubernetes/kubelet.conf (exit 1), but node %q is not a master of this cluster: clean up the host or point --ssh-host at a clean machine",
			host, nodeName, nodeName,
		)
	}

	if isRebootDisconnect(ctx, res, runErr, status, hasStatus) {
		dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf(
			"SSH session to static master %q (%s) ended after reboot was scheduled (%v); waiting for node to join and become ready",
			nodeName, host, runErr,
		))

		return nil
	}

	if len(res.lastLines) > 0 {
		return fmt.Errorf("execute bootstrap.sh on static master %s (%s): %w\nlast output:\n%s",
			host, nodeName, runErr, strings.Join(res.lastLines, "\n"))
	}

	return fmt.Errorf("execute bootstrap.sh on static master %s (%s): %w", host, nodeName, runErr)
}

func isRebootDisconnect(ctx context.Context, res bootstrapScriptRunResult, runErr error, status int, hasStatus bool) bool {
	if !res.sawReboot || ctx.Err() != nil {
		return false
	}

	if errors.Is(runErr, context.DeadlineExceeded) || errors.Is(runErr, context.Canceled) {
		return false
	}

	if !hasStatus {
		return true
	}

	return status == staticMasterSSHDisconnectExitCode ||
		status == staticMasterSIGKILLExitCode ||
		status == staticMasterSIGTERMExitCode
}

func commandExitStatus(err error) (int, bool) {
	var withExitStatus interface{ ExitStatus() int }
	if errors.As(err, &withExitStatus) {
		return withExitStatus.ExitStatus(), true
	}

	var withExitCode interface{ ExitCode() int }
	if errors.As(err, &withExitCode) {
		return withExitCode.ExitCode(), true
	}

	return 0, false
}

func waitForStaticMasterReadiness(
	ctx context.Context,
	kubeCl *client.KubernetesClient,
	nodeName string,
) error {
	if err := entity.WaitForSingleNodeBecomeReady(ctx, kubeCl, nodeName); err != nil {
		return err
	}

	kubeGetter := kubernetes.NewSimpleKubeClientGetter(kubeCl)

	if err := controlplane.NewManagerReadinessChecker(kubeGetter).WaitReady(ctx, nodeName); err != nil {
		return err
	}

	return controlplane.WaitEtcdHasMember(ctx, kubeGetter, nodeName)
}
