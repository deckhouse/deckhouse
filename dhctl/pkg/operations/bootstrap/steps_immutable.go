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
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"net/http/httptrace"
	"slices"
	"strings"
	"sync/atomic"

	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	libretry "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/retry"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
	"github.com/deckhouse/deckhouse/dhctl/pkg/global"
	"github.com/deckhouse/deckhouse/dhctl/pkg/immutable"
	dhctlkube "github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/client"
	"github.com/deckhouse/deckhouse/dhctl/pkg/operations/converge/infrastructure/hook/controlplane"
	"github.com/deckhouse/deckhouse/dhctl/pkg/operations/phases"
	preflight "github.com/deckhouse/deckhouse/dhctl/pkg/preflight"
	"github.com/deckhouse/deckhouse/dhctl/pkg/preflight/checks"
	"github.com/deckhouse/deckhouse/dhctl/pkg/state"
)

// immutableBootstrap is what this path carries between phases. A node on it
// runs no sshd and no bashible: dhctl hands it a cloud-init payload and then
// only talks to its API, over a bastion tunnel when there is one.
type immutableBootstrap struct {
	masterNodeName string
	// masterIP is where that API answers; the BaseInfra phase reports it.
	masterIP string
	// hosts is node name to address, from --master-host. Empty in a cloud, where
	// the infrastructure reports the addresses instead.
	hosts map[string]string
	// customizations is what the operator wrote about each machine, by node name.
	customizations map[string]immutable.Customization
	// kubeconfigPath is where the collected admin credentials were written, empty
	// until the node has handed them over.
	kubeconfigPath string
	tunnelStop     func()
	// maintenancePort is where the machines take their configuration; zero means
	// immutable.MaintenancePort, and only a test points it anywhere else.
	maintenancePort int
	// statusTokens are the bearers the documents dhctl handed out carry, by node
	// name: a machine reports its progress to whoever configured it and nobody
	// else. Empty for a node a rerun found already configured.
	statusTokens map[string]string
}

// maintenancePort is where the machines take their configuration.
func maintenancePort(bctx *bootstrapContext) int {
	if bctx.immutable.maintenancePort != 0 {
		return bctx.immutable.maintenancePort
	}
	return immutable.MaintenancePort
}

// stopImmutableTunnel closes the bastion tunnel the path opened, if it opened one.
func (c *bootstrapContext) stopImmutableTunnel() {
	if c.immutable == nil || c.immutable.tunnelStop == nil {
		return
	}
	c.immutable.tunnelStop()
}

// printCollectedKubeconfig says how to reach the cluster once the node has
// handed its credentials over. Silent until then, and on every other path.
func (b *ClusterBootstrapper) printCollectedKubeconfig(ctx context.Context, bctx *bootstrapContext) {
	if bctx.immutable == nil || bctx.immutable.kubeconfigPath == "" {
		return
	}
	b.printHowToReachTheCluster(ctx, bctx.immutable.kubeconfigPath, bctx)
}

// detectImmutableMaster decides how the very first node is created, so it runs
// before anything touches the infrastructure.
//
// The guards here are deliberately not preflight checks. They were taken out of preflight because
// every check was skippable then and --preflight-skip-all-checks turned the guards off with the
// rest; preflight has a non-skippable class now (Check.CannotBeSkipped), but this still runs
// earlier than any preflight phase does, which is what a decision about how the first node is
// created needs. The non-skippable class is for the guards that genuinely belong in a suite —
// immutable-supported-provider among them.
func (b *ClusterBootstrapper) detectImmutableMaster(ctx context.Context, bctx *bootstrapContext) error {
	if err := immutable.RefuseLegacySystemType(bctx.metaConfig); err != nil {
		return err
	}

	immutableMaster, err := immutable.IsImmutableMaster(ctx, bctx.metaConfig)
	if err != nil {
		return err
	}
	if !immutableMaster {
		// The flag is read nowhere else, so without this the machines an operator
		// named are ignored without a word and the bootstrap goes down the bashible
		// path — opening SSH to a machine that runs none.
		if len(b.Options.Bootstrap.MasterHostsRaw) > 0 {
			return errors.New(
				"--master-host names control-plane machines, and those exist only for a master NodeGroup with " +
					"systemType: DeckhouseEngine, which this configuration does not ask for: add it to the master NodeGroup, " +
					"or drop the flag")
		}
		return nil
	}

	// The documents describe machines the installer talks to, not objects to
	// create, so they leave the resources before anything else reads them.
	documents, rest := splitNodeCustomizations(bctx.metaConfig.ResourcesYAML)
	bctx.metaConfig.ResourcesYAML = rest

	customizations, err := immutable.ParseCustomizations(ctx, documents)
	if err != nil {
		return err
	}

	hosts, err := immutable.ParseHosts(b.Options.Bootstrap.MasterHostsRaw)
	if err != nil {
		return err
	}

	// Refused here rather than by a preflight: preflights can be skipped, and
	// the bootstrap this guards runs every phase to the end before dying on a
	// master address a non-cloud cluster never reports.
	if err := immutable.ValidateInputs(ctx, bctx.metaConfig, hosts); err != nil {
		return err
	}
	if err := refuseSharedAddresses(hosts); err != nil {
		return err
	}
	if err := b.refuseSSHHostOnImmutableStatic(ctx, bctx.metaConfig); err != nil {
		return err
	}

	matched, err := matchCustomizationsToHosts(bctx.metaConfig, hosts, customizations)
	if err != nil {
		return err
	}

	firstMaster, err := electFirstImmutableMaster(ctx, bctx, b.Options.Bootstrap.MasterHostsRaw, hosts)
	if err != nil {
		return err
	}

	reportImmutableAddressChange(ctx, bctx.stateCache, hosts)

	dhlog.FromContext(ctx).InfoContext(ctx, "Master NodeGroup asks for an immutable system: bootstrapping without SSH and bashible")
	bctx.immutable = &immutableBootstrap{
		masterNodeName: firstMaster,
		hosts:          hosts,
		customizations: matched,
	}

	return nil
}

// firstMasterCacheKey names the machine the cluster was started on. Named like the other keys of
// this path (pkg/immutable/constants.go).
const firstMasterCacheKey = "immutable-control-plane-first-master"

// electFirstImmutableMaster is the node the cluster starts on: the prefix names it in a cloud, and
// the operator's first --master-host where there is no prefix.
//
// Recorded rather than recomputed: the election reads the flag order while the cache identity
// sorts, so a rerun with the pairs reordered reused the cache, found no record for the machine now
// first and handed it a Bootstrap: true control plane beside the live one.
func electFirstImmutableMaster(ctx context.Context, bctx *bootstrapContext, raw []string, hosts map[string]string) (string, error) {
	if bctx.metaConfig.ClusterType == config.CloudClusterType {
		return firstMasterNodeName(bctx.metaConfig), nil
	}

	inCache, err := bctx.stateCache.InCache(ctx, firstMasterCacheKey)
	if err != nil {
		return "", fmt.Errorf("look up %s in the state cache: %w", firstMasterCacheKey, err)
	}

	if !inCache {
		// ParseHosts refused a nameless pair, ValidateInputs an empty list.
		name, _ := immutable.ParseHost(raw[0])
		if err := bctx.stateCache.Save(ctx, firstMasterCacheKey, []byte(name)); err != nil {
			return "", fmt.Errorf("record the first master in the state cache: %w", err)
		}

		return name, nil
	}

	recorded, err := bctx.stateCache.Load(ctx, firstMasterCacheKey)
	if err != nil {
		return "", fmt.Errorf("load %s from the state cache: %w", firstMasterCacheKey, err)
	}

	name := string(recorded)
	if _, given := hosts[name]; !given {
		return "", fmt.Errorf(
			"this cluster was started on %s and --master-host names only %s: the first master is where the "+
				"control plane already runs and the handoff material in the state cache is its own, so name %s too",
			name, strings.Join(slices.Sorted(maps.Keys(hosts)), ", "), name)
	}

	return name, nil
}

// immutableHostsCacheKey records the addresses the machines were reached at, for no other purpose
// than telling the operator they changed.
const immutableHostsCacheKey = "immutable-control-plane-hosts"

// reportImmutableAddressChange says which machines this run puts at other addresses than the last
// one did. The cluster is named by its machine names (cache_identity.go), so other addresses now
// share one working directory, and what it records as pushed was pushed to the addresses of then.
func reportImmutableAddressChange(ctx context.Context, stateCache state.Cache, hosts map[string]string) {
	if len(hosts) == 0 {
		return
	}

	previous, err := loadImmutableHosts(ctx, stateCache)
	if err != nil {
		dhlog.FromContext(ctx).WarnContext(ctx, fmt.Sprintf("Cannot read the addresses of the previous run: %v", err))
	}

	// A name gone from the list is a different identity and so a different directory: only an
	// address can differ here.
	moved := make([]string, 0, len(hosts))
	for _, name := range slices.Sorted(maps.Keys(hosts)) {
		was, known := previous[name]
		if !known || was == hosts[name] {
			continue
		}
		moved = append(moved, fmt.Sprintf("%s was %s, now %s", name, was, hosts[name]))
	}

	if len(moved) > 0 {
		dhlog.FromContext(ctx).WarnContext(ctx, fmt.Sprintf(
			"This cluster is named after its machines, so this run continues in the state cache of the run that "+
				"gave them other addresses (%s); what that run recorded as pushed, it pushed to the old ones",
			strings.Join(moved, "; ")))
	}

	if err := stateCache.SaveStruct(ctx, immutableHostsCacheKey, hosts); err != nil {
		dhlog.FromContext(ctx).WarnContext(ctx, fmt.Sprintf("Cannot record the addresses of the machines: %v", err))
	}
}

func loadImmutableHosts(ctx context.Context, stateCache state.Cache) (map[string]string, error) {
	inCache, err := stateCache.InCache(ctx, immutableHostsCacheKey)
	if err != nil {
		return nil, fmt.Errorf("look up %s in the state cache: %w", immutableHostsCacheKey, err)
	}
	if !inCache {
		return nil, nil
	}

	var hosts map[string]string
	if err := stateCache.LoadStruct(ctx, immutableHostsCacheKey, &hosts); err != nil {
		return nil, fmt.Errorf("load %s from the state cache: %w", immutableHostsCacheKey, err)
	}

	return hosts, nil
}

// remainingMasterNames are the machines that join the cluster the first master
// started, in a stable order: etcd takes members one at a time, and a bootstrap
// that picks a different order on a rerun is one nobody can follow.
func remainingMasterNames(bctx *bootstrapContext) []string {
	names := slices.Sorted(maps.Keys(bctx.immutable.hosts))
	return slices.DeleteFunc(names, func(name string) bool { return name == bctx.immutable.masterNodeName })
}

// refuseSharedAddresses refuses two node names pointing at one machine: the
// second payload would reach a machine already installed as the first node, and
// the cluster would then wait for a master nobody configured.
func refuseSharedAddresses(hosts map[string]string) error {
	// Sorted so the pair named in the message is the same on every run.
	named := make(map[string]string, len(hosts))
	for _, name := range slices.Sorted(maps.Keys(hosts)) {
		if taken, shared := named[hosts[name]]; shared {
			return fmt.Errorf("--master-host points both %s and %s at %s; every master needs a machine of its own",
				taken, name, hosts[name])
		}
		named[hosts[name]] = name
	}

	return nil
}

// staticBootstrapNeedsSSHHost reports whether the bootstrap has to be given an
// SSH host. An immutable machine runs no sshd and is named by --master-host
// instead, so the usual demand for one sends every later phase at a dead port.
func staticBootstrapNeedsSSHHost(metaConfig *config.MetaConfig, immutableMaster bool) bool {
	return metaConfig.IsStatic() && !immutableMaster
}

// refuseSSHHostOnImmutableStatic refuses an SSH host given alongside
// --master-host: with one set the static preflights reach for sshd, and they
// run after the first master has already been handed its configuration.
func (b *ClusterBootstrapper) refuseSSHHostOnImmutableStatic(ctx context.Context, metaConfig *config.MetaConfig) error {
	if metaConfig.ClusterType == config.CloudClusterType {
		return nil
	}
	if !b.SSHProviderInitializer.CheckHosts(ctx) {
		return nil
	}

	return errors.New(
		"an SSH host is configured, but the machines of an immutable cluster are named by --master-host and answer no sshd: " +
			"drop --ssh-host, or the SSHHost resource of --connection-config")
}

// matchCustomizationsToHosts pairs what the operator wrote about a machine with
// where that machine is. A document nobody named is a typo in the node name,
// and letting it pass would boot the machine with defaults it was written to
// replace.
func matchCustomizationsToHosts(metaConfig *config.MetaConfig, hosts map[string]string, customizations []immutable.Customization) (map[string]immutable.Customization, error) {
	// In a cloud there are no machines to name: the master NodeGroup's
	// instanceClass describes them, so a document there is in the wrong file.
	if metaConfig.ClusterType == config.CloudClusterType {
		if len(customizations) == 0 {
			return nil, nil
		}
		return nil, fmt.Errorf(
			"the configuration describes node %s, but in a cloud the machines are described by the instanceClass of the master NodeGroup: drop the document",
			customizations[0].NodeName)
	}

	matched := make(map[string]immutable.Customization, len(customizations))

	for _, customization := range customizations {
		if _, named := hosts[customization.NodeName]; !named {
			return nil, fmt.Errorf(
				"the configuration describes node %s, but no --master-host names it: add --master-host %s=<address>, or drop the document",
				customization.NodeName, customization.NodeName)
		}
		// Keyed by node name, so a second document about one machine would replace
		// the first without a word, and the machine boots with the half nobody
		// meant. Same refusal as two --master-host values for one name.
		if _, described := matched[customization.NodeName]; described {
			return nil, fmt.Errorf("the configuration describes node %s twice: keep one document per machine", customization.NodeName)
		}
		matched[customization.NodeName] = customization
	}

	return matched, nil
}

// isStaticImmutableCluster reports the machines dhctl has to hand their payloads
// to itself: they exist already, and there is no terraform here to carry the
// document into a machine it creates.
func isStaticImmutableCluster(bctx *bootstrapContext) bool {
	if bctx.immutable == nil {
		return false
	}
	return bctx.metaConfig.ClusterType != config.CloudClusterType
}

// disableChecksImmutableMasterCannotAnswer turns off the checks that cannot mean anything on a
// master with no sshd. Which checks an immutable master is left with is decided by the suites
// preflightSuites builds, and not by a list of names subtracted here; this is only for the ones
// that travel inside a suite shared with every other cloud bootstrap.
func (b *ClusterBootstrapper) disableChecksImmutableMasterCannotAnswer(runner *preflight.Preflight, bctx *bootstrapContext) {
	if bctx.immutable == nil {
		return
	}

	// An immutable machine runs no sshd. Every check that reaches it over SSH — and the cloud API
	// check, which tunnels through it — has nothing to ask and no way to ask it. They are named
	// rather than dropped from a suite because the cloud suites are shared with every other cloud
	// bootstrap, and each reason travels with its name so the record says who turned it off: a
	// line indistinguishable from one the operator skipped themselves would have them hunting for
	// a flag they never passed.
	const reason = "an immutable master runs no sshd for dhctl to ask this over"

	runner.DisableCheckWithReason(
		checks.CloudAPICheckName.String(),
		"an immutable master has no sshd to tunnel the cloud API request through",
	)
	for _, name := range []preflight.CheckName{
		checks.BastionAvailabilityCheckName,
		// In the cloud suite since the credential had to be checked before anything tunnels
		// through it — which an immutable master has no sshd to do.
		checks.SSHCredentialCheckName,
		checks.SudoInstalledCheckName,
		checks.SudoAllowedCheckName,
		checks.DeckhouseUserCheckName,
		checks.PythonCheckName,
		checks.LocalhostDomainCheckName,
		checks.TimeDriftCheckName,
		checks.HostNetworkCIDRIntersectionCheckName,
		checks.NodeCiliumRoutingCheckName,
		checks.NodeHostnameCheckName,
		checks.NodeLeftoversCheckName,
		checks.NodeCRIRequirementsCheckName,
		checks.NodeKernelModulesCheckName,
		checks.NodeSELinuxToolsCheckName,
		checks.NodeDiskSpaceCheckName,
		checks.StaticFreeDiskSpaceCheckName,
		checks.NodeInternalNetworkCheckName,
		checks.NodeOSSupportedCheckName,
		checks.NodeXFSFtypeCheckName,
		checks.NodeResolveHostnameCheckName,
		checks.NodeSystemRequirementsCheckName,
		checks.RegistryFromMasterCheckName,
		checks.CloudKubeDataDeviceCheckName,
	} {
		runner.DisableCheckWithReason(name.String(), reason)
	}
}

// disableChecksWithoutSSHHost turns off the checks that need an SSH connection when dhctl was
// given no host to make one to.
//
// That is the local mode of a static bootstrap: the operator ran dhctl on the machine that is
// about to become the master and confirmed "bootstrap the cluster on the current host". There is
// no SSH connection to check, and helper.GetNodeInterface hands back a local interface — so the
// checks about the connection itself have nothing to ask, while the checks about the machine are
// asking about the right machine and stay.
//
// Naming them here is what makes the difference visible. Left to themselves they each reported
// not-applicable with their own wording, which is the same sentence six times; and the ones that
// did not — anything that probes the node interface without noticing it is local — would have
// examined the installer's own container and printed a ✓ about it.
func (b *ClusterBootstrapper) disableChecksWithoutSSHHost(ctx context.Context, runner *preflight.Preflight, bctx *bootstrapContext) {
	// An immutable master has no sshd either, and is handled by its own function with its own
	// reason; a cloud cluster gets its hosts from the infrastructure it is about to create.
	if bctx.immutable != nil || bctx.metaConfig == nil || bctx.metaConfig.ClusterType == config.CloudClusterType {
		return
	}
	if b.SSHProviderInitializer.CheckHosts(ctx) {
		return
	}

	const reason = "dhctl was given no --ssh-host and is bootstrapping the machine it runs on"

	for _, name := range []preflight.CheckName{
		checks.SSHConnectivityCheckName,
		checks.SSHCredentialCheckName,
		checks.SSHTunnelCheckName,
		checks.SingleSSHHostCheckName,
		checks.BastionAvailabilityCheckName,
		checks.StaticInstancesSSHAccessCheckName,
		checks.RegistryProxyCheckName,
		checks.RegistryFromMasterCheckName,
		checks.CloudKubeDataDeviceCheckName,
	} {
		runner.DisableCheckWithReason(name.String(), reason)
	}
}

// checkMachinesAreAvailable is the preflight body: every machine named with
// --master-host answers its maintenance port, and the hardware it reports
// matches the document written for it. Both are read from one inventory call,
// which is the same request the push does — so a machine that passes here is a
// machine the push can talk to.
//
// The wait is short by design. This is not the wait for a machine to boot (the
// push has that one, minutes long); it is the check that the operator named
// machines that exist. A typo in an address costs a minute here instead of ten.
func (b *ClusterBootstrapper) checkMachinesAreAvailable(ctx context.Context, bctx *bootstrapContext) error {
	if bctx.immutable == nil || len(bctx.immutable.hosts) == 0 {
		// A cloud bootstrap of immutable masters names none: the provider creates the machines.
		// Returning nil here printed a ✓ under the line "the machines named with --master-host
		// answer and match the configuration written for them" — a claim about hardware that
		// does not exist, and one the operator cannot tell from a real one. Seen live on
		// bootstrap_dh_engine_dvp.
		return preflight.NotApplicable("this bootstrap names no machines with --master-host; the provider creates the masters")
	}

	port := maintenancePort(bctx)

	// The first master first, not whichever name sorts first: building a document
	// mints the run's one handoff certificate, and it is issued to the node the
	// first build names. Sorted order is the flag order only by luck, and the
	// collection later dials with the first master's name in ServerName.
	names := append([]string{bctx.immutable.masterNodeName}, remainingMasterNames(bctx)...)
	for _, name := range names {
		if err := b.checkMachineIsAvailable(ctx, bctx, name, bctx.immutable.hosts[name], port); err != nil {
			return err
		}
	}
	return nil
}

// checkMachineIsAvailable reaches one machine and reads it against its document.
func (b *ClusterBootstrapper) checkMachineIsAvailable(ctx context.Context, bctx *bootstrapContext, name, address string, port int) error {
	loop := libretry.NewSilentLoop(fmt.Sprintf("Reaching %s", name), checkMachinesAvailable.attempts, checkMachinesAvailable.interval)

	var inventory *immutable.Inventory
	var alreadyANode bool
	err := retryWithFreshChannel(ctx, loop,
		func(ctx context.Context) (string, func(), error) {
			return b.openImmutableChannelTo(ctx, address, port, "machine check")
		},
		func(endpoint string) error {
			// Bounded per try, not per check: the tunnel is up by now, and what is
			// left to fail is the machine at the other end of it.
			tryCtx, cancel := context.WithTimeout(ctx, checkMachineTimeout)
			defer cancel()

			// Whichever server holds the port answers this, and a machine that is
			// already a node has nothing here to check: no inventory to read, and a
			// document it took long ago. Asked before the inventory, because the
			// agent refuses that one and the refusal reads like a broken machine.
			// The machine is asked rather than the state cache: a run killed
			// mid-push leaves a record behind, and only the machine knows what it
			// took.
			agent, err := immutable.AgentHoldsPort(tryCtx, endpoint)
			if err != nil {
				return err
			}
			if agent {
				alreadyANode = true
				return nil
			}

			fetched, err := immutable.FetchInventory(tryCtx, endpoint)
			if err != nil {
				return err
			}
			inventory = fetched
			return nil
		})
	if err != nil {
		// Two different jobs for the operator, so two different sentences: a machine
		// that never answered is an address, a power state or a boot; a machine that
		// answered badly is on the line and running something else.
		if errors.Is(err, immutable.ErrInventoryUnusable) {
			return fmt.Errorf("%s at %s answers, but neither as a machine waiting for a configuration nor as a "+
				"node of this cluster: %w. Check the address, and that the machine booted the immutable image. "+
				"To go on regardless: --preflight-skip-check %s",
				name, address, err, checks.ImmutableMachinesAvailabilityCheckName)
		}
		return fmt.Errorf("could not reach %s at %s: %w. Check the address, that the machine is powered on, "+
			"and that it booted the immutable image and is waiting for a configuration", name, address, err)
	}

	if alreadyANode {
		dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf(
			"%s at %s is already a node: it is holding a configuration and is not checked against one", name, address))
		return nil
	}

	// Built after the inventory, not before: the document names the interface the
	// cluster reaches the node on, and that interface is chosen from what the
	// machine reports about itself.
	_, nodeConfig, err := b.buildImmutableMasterPayload(ctx, bctx, name, inventory)
	if err != nil {
		return fmt.Errorf("build the document of %s to check it against the machine: %w", name, err)
	}

	// An image too old to serve one leaves nothing to check against. Said here,
	// once, rather than warned about in the middle of the install.
	if inventory == nil {
		dhlog.FromContext(ctx).WarnContext(ctx, fmt.Sprintf(
			"%s at %s serves no inventory (an older image): its document is not checked against the machine", name, address))
		return nil
	}

	if err := immutable.CheckDocumentAgainstInventory(ctx, nodeConfig, inventory); err != nil {
		return fmt.Errorf("the configuration of %s does not match the machine at %s: %w", name, address, err)
	}
	return nil
}

// buildImmutableMasterPayload renders the cloud-init the first master boots
// with, and "" on every other path. A progress line of its own: it decides what
// the machine will be, and it runs before the machine exists.
func (b *ClusterBootstrapper) buildImmutableMasterPayload(ctx context.Context, bctx *bootstrapContext, nodeName string, inventory *immutable.Inventory) (string, []byte, error) {
	if bctx.immutable == nil {
		return "", nil, nil
	}

	var (
		cloudConfig string
		nodeConfig  []byte
	)

	err := dhlog.RunProcess(ctx, dhlog.FromContext(ctx), "Prepare immutable master payload", func(ctx context.Context) error {
		var err error
		cloudConfig, nodeConfig, err = immutable.BuildMasterPayload(ctx, immutable.MasterPayloadInput{
			NodeName:      nodeName,
			MetaConfig:    bctx.metaConfig,
			StateCache:    bctx.stateCache,
			CandiDir:      b.Options.Global.CandiDir,
			GlobalOptions: &b.Options.Global,
			Customization: immutableCustomization(bctx, nodeName),
			Inventory:     inventory,
			PushAddress:   bctx.immutable.hosts[nodeName],
		})
		return err
	})

	return cloudConfig, nodeConfig, err
}

// immutableCustomization is what the operator wrote about this machine, and nil
// when nothing was written: only a nil tells the render to keep every value it
// put there itself.
func immutableCustomization(bctx *bootstrapContext, nodeName string) *immutable.Customization {
	described, ok := bctx.immutable.customizations[nodeName]
	if !ok {
		return nil
	}
	return &described
}

// bootstrapImmutableFirstMaster hands the machine the cluster starts on its
// payload. The machines of a static cluster exist already and are named with
// --master-host.
func (b *ClusterBootstrapper) bootstrapImmutableFirstMaster(ctx context.Context, bctx *bootstrapContext) error {
	nodeName := bctx.immutable.masterNodeName

	// The name is read out of the same --master-host list as the addresses, so
	// this only fires if the two stop being read the same way — and an empty
	// address means pushing at whatever answers on the machine dhctl runs on.
	address, named := bctx.immutable.hosts[nodeName]
	if !named {
		return fmt.Errorf("no --master-host names the first master %s", nodeName)
	}

	return b.handFirstMasterItsPayload(ctx, bctx, nodeName, address)
}

// handFirstMasterItsPayload renders the first master's document and hands it to
// the machine at address, whoever created it.
func (b *ClusterBootstrapper) handFirstMasterItsPayload(ctx context.Context, bctx *bootstrapContext, nodeName, address string) error {
	dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf("First master: %s at %s (no SSH access)", nodeName, address))

	// Every phase replays on a rerun and the push is not idempotent: a machine
	// that already has its configuration answers the next one as an installed
	// node, which is terminal. Only this record tells that from a wrong address.
	pushed, err := payloadAlreadyPushed(ctx, bctx.stateCache, nodeName, address)
	if err != nil {
		return err
	}
	if pushed {
		// The machine holds a configuration now, so it serves no inventory and the
		// interface cannot be chosen a second time: where it answers is read back
		// from what the attempt that configured it recorded.
		installed, err := loadNodeAddress(ctx, bctx.stateCache, nodeName, address)
		if err != nil {
			return err
		}
		dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf(
			"An earlier attempt already handed %s its configuration; continuing with the node at %s", nodeName, installed,
		))
		bctx.immutable.masterIP = installed
		return nil
	}

	document, err := b.pushRecordedPayload(ctx, bctx, nodeName, address, b.masterDocumentBuilder(bctx, nodeName, address))
	if err != nil {
		return err
	}

	// The machine is configured at one address and, when the cluster reaches it on
	// another interface, answers elsewhere from the moment it has installed itself.
	if document.address != address {
		dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf(
			"%s answers at %s once it has installed itself; everything after the push goes there, not to %s",
			nodeName, document.address, address))
	}

	bctx.immutable.masterIP = document.address
	return nil
}

// immutableDocument is what one machine was handed, and what dhctl keeps about
// it afterwards: where the node answers once it is installed, and the bearer its
// progress is read with.
type immutableDocument struct {
	payload     []byte
	nodeConfig  []byte
	address     string
	statusToken string
	// builtAgainstInventory records that the machine reported its hardware while
	// this was rendered. Without it the cluster interface was chosen blind and
	// nothing was checked, so a later attempt has to render again.
	builtAgainstInventory bool
}

// buildDocument renders a machine's payload against what the machine reports
// about itself. A function rather than bytes, because only the attempt that
// reaches the machine has an inventory to choose the cluster interface from.
type buildDocument func(ctx context.Context, inventory *immutable.Inventory) (immutableDocument, error)

// masterDocumentBuilder renders what the machine the cluster starts on boots with.
func (b *ClusterBootstrapper) masterDocumentBuilder(bctx *bootstrapContext, nodeName, address string) buildDocument {
	return func(ctx context.Context, inventory *immutable.Inventory) (immutableDocument, error) {
		payload, nodeConfig, err := b.buildImmutableMasterPayload(ctx, bctx, nodeName, inventory)
		if err != nil {
			return immutableDocument{}, err
		}
		return newImmutableDocument(bctx, nodeName, address, inventory, payload, nodeConfig)
	}
}

// joinDocumentBuilder renders what a machine joining the running cluster boots with.
func (b *ClusterBootstrapper) joinDocumentBuilder(bctx *bootstrapContext, kubeCl *client.KubernetesClient, nodeName, address string) buildDocument {
	return func(ctx context.Context, inventory *immutable.Inventory) (immutableDocument, error) {
		payload, nodeConfig, err := immutable.BuildJoinPayloadFromCluster(ctx, kubeCl, bctx.metaConfig, nodeName,
			immutableCustomization(bctx, nodeName), inventory, address, global.MasterNodeGroupName)
		if err != nil {
			return immutableDocument{}, err
		}
		return newImmutableDocument(bctx, nodeName, address, inventory, payload, nodeConfig)
	}
}

// newImmutableDocument decodes a rendered payload and works out what dhctl has
// to remember about the machine it goes to.
func newImmutableDocument(bctx *bootstrapContext, nodeName, address string, inventory *immutable.Inventory, payload string, nodeConfig []byte) (immutableDocument, error) {
	decoded, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return immutableDocument{}, fmt.Errorf("decode the payload of %s: %w", nodeName, err)
	}

	// The same choice the document was built from, over the same inventory: the
	// address dhctl dials next cannot be another interface than the one the
	// document marks.
	installed, err := immutable.NodeAddressAfterInstall(
		bctx.metaConfig, immutableCustomization(bctx, nodeName), inventory, address)
	if err != nil {
		return immutableDocument{}, err
	}

	return immutableDocument{
		payload:     decoded,
		nodeConfig:  nodeConfig,
		address:     installed,
		statusToken: immutable.StatusTokenOf(nodeConfig),
	}, nil
}

// bootstrapImmutableAdditionalMasters gives the rest of the control plane its
// payloads, one machine at a time: each carries the current bootstrap token and
// the apiservers that answer now, so the payload is rendered per node and only
// when its turn comes.
func (b *ClusterBootstrapper) bootstrapImmutableAdditionalMasters(ctx context.Context, bctx *bootstrapContext, kubeCl *client.KubernetesClient) error {
	for _, nodeName := range remainingMasterNames(bctx) {
		if err := b.handImmutableJoinPayload(ctx, bctx, kubeCl, nodeName); err != nil {
			return err
		}

		// The Node appears when kubelet starts, and until it does the machine is the
		// only thing that knows why it has not: a node that could not decide which
		// of its interfaces the cluster reaches it on never registers at all.
		if err := waitForImmutableMasterNode(ctx, kubeCl, nodeName, b.immutableNodeStatusProbe(bctx, nodeName)); err != nil {
			return err
		}

		// etcd takes members one at a time, so the next machine is only handed
		// anything once this one is a working control-plane member.
		if err := waitForImmutableMasterControlPlane(ctx, kubeCl, nodeName); err != nil {
			return err
		}
	}

	return nil
}

// handImmutableJoinPayload renders what this machine joins the running cluster
// with and hands it over, unless an earlier attempt already did: a machine that
// has its configuration answers the next one as an installed node, terminally.
func (b *ClusterBootstrapper) handImmutableJoinPayload(ctx context.Context, bctx *bootstrapContext, kubeCl *client.KubernetesClient, nodeName string) error {
	// The name came out of the hosts map, so the address is there.
	address := bctx.immutable.hosts[nodeName]

	pushed, err := payloadAlreadyPushed(ctx, bctx.stateCache, nodeName, address)
	if err != nil {
		return err
	}
	if pushed {
		dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf(
			"An earlier attempt already handed %s its configuration; continuing with the node at %s", nodeName, address,
		))
		return nil
	}

	_, err = b.pushRecordedPayload(ctx, bctx, nodeName, address, b.joinDocumentBuilder(bctx, kubeCl, nodeName, address))
	return err
}

// pushRecordedPayload records the machine dhctl is about to hand a document to, and then hands it
// over. The record goes first because the Deckhouse Engine init closes the port the moment it
// accepts the document (constants.go): a reply lost on the way back would otherwise read as a
// machine that was never pushed to, and the rerun's second document is refused by the installed
// agent for good.
func (b *ClusterBootstrapper) pushRecordedPayload(ctx context.Context, bctx *bootstrapContext, nodeName, address string, build buildDocument) (immutableDocument, error) {
	if err := savePushedPayload(ctx, bctx.stateCache, nodeName, address); err != nil {
		return immutableDocument{}, err
	}

	document, handedOver, err := b.pushImmutablePayload(ctx, bctx, nodeName, address, build)

	// The record answers one question — may this machine be holding a document of ours — and only
	// the push knows. A run where no attempt ever handed one over took nothing from dhctl: the
	// record has to go, or the rerun reads it, skips the machine and waits out the install budget
	// on a master nobody configured. Where one did, the record stays whatever the last attempt
	// answered: an accepted push is followed by a 401 from the agent that comes up behind it, and
	// retracting on that is what sent the rerun back to push a third time and dead-end.
	if err != nil {
		if !handedOver {
			bctx.stateCache.Delete(ctx, pushedPayloadCacheKey(nodeName))
		}
		return document, err
	}

	rememberStatusToken(bctx, nodeName, document.statusToken)

	return document, saveNodeAddress(ctx, bctx.stateCache, nodeName, document.address)
}

// rememberStatusToken keeps the bearer of the document this run handed out, so
// the wait that follows can ask the machine what it is doing.
func rememberStatusToken(bctx *bootstrapContext, nodeName, token string) {
	if token == "" {
		return
	}
	if bctx.immutable.statusTokens == nil {
		bctx.immutable.statusTokens = make(map[string]string, 1)
	}
	bctx.immutable.statusTokens[nodeName] = token
}

// nodeAddressCacheKey names the record of where a machine answers once it is
// installed. Kept because it cannot be recomputed: the choice reads the machine's
// inventory, and a machine holding a configuration serves none. Named like the
// other keys of this path (pkg/immutable/constants.go).
func nodeAddressCacheKey(nodeName string) string {
	return "immutable-control-plane-node-address-" + nodeName
}

func saveNodeAddress(ctx context.Context, stateCache state.Cache, nodeName, address string) error {
	if err := stateCache.Save(ctx, nodeAddressCacheKey(nodeName), []byte(address)); err != nil {
		return fmt.Errorf("record where %s answers once it is installed: %w", nodeName, err)
	}
	return nil
}

// loadNodeAddress reads that record back, falling back to the address the
// machine was configured at: a run from before the record existed left none, and
// the machine most often answers where it was pushed to.
func loadNodeAddress(ctx context.Context, stateCache state.Cache, nodeName, pushAddress string) (string, error) {
	key := nodeAddressCacheKey(nodeName)

	inCache, err := stateCache.InCache(ctx, key)
	if err != nil {
		return "", fmt.Errorf("look up %s in the state cache: %w", key, err)
	}
	if !inCache {
		return pushAddress, nil
	}

	recorded, err := stateCache.Load(ctx, key)
	if err != nil {
		return "", fmt.Errorf("load %s from the state cache: %w", key, err)
	}
	if len(recorded) == 0 {
		return pushAddress, nil
	}
	return string(recorded), nil
}

// pushedPayloadCacheKey names the record of the machine that already took this
// node's payload. Per node: every master is pushed to, and one shared key would
// let the last record answer for all of them. Named like the other keys of this
// path (pkg/immutable/constants.go).
func pushedPayloadCacheKey(nodeName string) string {
	return "immutable-control-plane-pushed-payload-" + nodeName
}

// savePushedPayload records the machine dhctl hands the payload to, written before the push and
// retracted only where nothing was taken (pushRecordedPayload). Returned rather than warned:
// without the record every rerun walks into the terminal refusal of an installed node, and
// nothing on disk says why. The address is the record so a rerun with a corrected --master-host
// pushes again instead of waiting on a machine that never got anything.
func savePushedPayload(ctx context.Context, stateCache state.Cache, nodeName, address string) error {
	if err := stateCache.Save(ctx, pushedPayloadCacheKey(nodeName), []byte(address)); err != nil {
		return fmt.Errorf("record the configuration handed to %s in the state cache: %w", nodeName, err)
	}
	return nil
}

// payloadAlreadyPushed reports that this very machine took this node's payload
// in an earlier attempt.
func payloadAlreadyPushed(ctx context.Context, stateCache state.Cache, nodeName, address string) (bool, error) {
	key := pushedPayloadCacheKey(nodeName)

	inCache, err := stateCache.InCache(ctx, key)
	if err != nil {
		return false, fmt.Errorf("look up %s in the state cache: %w", key, err)
	}
	if !inCache {
		return false, nil
	}

	recorded, err := stateCache.Load(ctx, key)
	if err != nil {
		return false, fmt.Errorf("load %s from the state cache: %w", key, err)
	}
	return string(recorded) == address, nil
}

// pushImmutablePayload waits for the machine to open its maintenance port and
// hands it document, the cloud-init. The wait is generous: the machine may still
// be POSTing. nodeConfig is the document inside it, checked against the hardware.
func (b *ClusterBootstrapper) pushImmutablePayload(ctx context.Context, bctx *bootstrapContext, nodeName, address string, build buildDocument) (immutableDocument, bool, error) {
	port := maintenancePort(bctx)

	var document immutableDocument
	var handedOver bool
	err := dhlog.RunProcess(ctx, dhlog.FromContext(ctx), fmt.Sprintf("Hand %s its configuration", nodeName), func(ctx context.Context) error {
		// A channel per attempt: this wait starts while the machine is still
		// powering on, so an early dial hangs to gossh's deadline, which ends the
		// tunnel's accept loop for good and leaves a bound port nobody serves.
		openChannel := func(ctx context.Context) (string, func(), error) {
			return b.openImmutableChannelTo(ctx, address, port, "maintenance")
		}
		loop := libretry.NewLoop(fmt.Sprintf("Waiting for %s to ask for a configuration", nodeName), waitMaintenancePort.attempts, waitMaintenancePort.interval).
			BreakIf(pushGaveUp)

		err := retryWithFreshChannel(ctx, loop, openChannel, func(endpoint string) error {
			// The document is built inside the loop, because the loop is the wait: a
			// machine still powering on reports no hardware to choose its cluster
			// interface from, and the attempt that reaches it is the last moment
			// before it takes the document. Rendered again while the machine reports
			// none, so an image that answers late is still checked against its own.
			if !document.builtAgainstInventory {
				built, err := buildAgainstMachine(ctx, endpoint, build)
				if err != nil {
					return err
				}
				document = built
			}
			taken, err := pushDocument(ctx, endpoint, document.payload)
			handedOver = handedOver || taken
			return err
		})

		// Reached only where the state cache holds no record of a push to this machine, so it was
		// installed by something else. Nothing here can undo that, and the message has to say what
		// can — the refusal alone reads as a dhctl that painted itself into a corner.
		if errors.Is(err, immutable.ErrMaintenanceTokenRequired) {
			return fmt.Errorf(
				"%w; dhctl handed %s no configuration at %s: point --master-host at a machine waiting in maintenance, or re-image this one",
				err, nodeName, address)
		}

		return err
	})

	return document, handedOver, err
}

// buildAgainstMachine reads what the machine says about its own hardware and
// renders its document against it, refusing one the machine cannot satisfy.
func buildAgainstMachine(ctx context.Context, endpoint string, build buildDocument) (immutableDocument, error) {
	inventory, err := machineInventory(ctx, endpoint)
	if err != nil {
		return immutableDocument{}, err
	}

	built, err := build(ctx, inventory)
	if err != nil {
		// The machine grows no second NIC while the loop retries, and a document
		// that cannot be built for it will not build on the next attempt either.
		return immutableDocument{}, fmt.Errorf("%w: %w", errDocumentUnfitForMachine, err)
	}

	if inventory == nil {
		dhlog.FromContext(ctx).WarnContext(ctx, fmt.Sprintf(
			"the machine at %s serves no inventory (an older image); the document is not checked against it", endpoint))
		return built, nil
	}
	if err := immutable.CheckDocumentAgainstInventory(ctx, built.nodeConfig, inventory); err != nil {
		return immutableDocument{}, fmt.Errorf("%w: %w", errDocumentUnfitForMachine, err)
	}

	built.builtAgainstInventory = true
	return built, nil
}

// machineInventory reads what a machine says about its own hardware, and nil
// where it cannot say: an older image serves none, and an answer that does not
// parse is a check nobody can run. A machine that does not answer at all is the
// wait itself, and comes back as an error for the loop to retry.
func machineInventory(ctx context.Context, endpoint string) (*immutable.Inventory, error) {
	inventory, err := immutable.FetchInventory(ctx, endpoint)
	if err == nil {
		return inventory, nil
	}
	if !errors.Is(err, immutable.ErrInventoryUnusable) {
		return nil, err
	}

	dhlog.FromContext(ctx).WarnContext(ctx, fmt.Sprintf(
		"%v; the document is built and checked without it", err))
	return nil, nil
}

// pushDocument hands the machine its document and reports whether the machine may now be holding
// it. Two outcomes mean it may: the machine took it, or it took the whole request and the
// connection died before it answered — the Deckhouse Engine init closes the port the moment it
// accepts a document, so an accepted push looks exactly like a lost reply. Anything else is the
// machine refusing, or dhctl never reaching it, and both are proof it holds nothing of ours.
func pushDocument(ctx context.Context, endpoint string, document []byte) (bool, error) {
	// The transport writes and reads on goroutines of its own, so these two are read back from a
	// third once it has given up on the request.
	var sent, answered atomic.Bool
	traced := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		WroteRequest:         func(info httptrace.WroteRequestInfo) { sent.Store(info.Err == nil) },
		GotFirstResponseByte: func() { answered.Store(true) },
	})

	err := immutable.PushNodeConfig(traced, endpoint, document)
	if err == nil {
		return true, nil
	}
	return sent.Load() && !answered.Load(), err
}

// errDocumentUnfitForMachine marks the refusal so the wait ends on it: the
// machine will not grow another disk while the loop retries, and the operator
// has to read the refusal now, not ten minutes from now.
var errDocumentUnfitForMachine = errors.New("the configuration does not fit this machine")

// pushGaveUp reports the answers no waiting changes: the port is held by the
// agent of a node that is installed already and may not be handed a second
// configuration, or the document contradicts the hardware of the machine.
func pushGaveUp(err error) bool {
	return errors.Is(err, immutable.ErrMaintenanceTokenRequired) || errors.Is(err, errDocumentUnfitForMachine)
}

// connectToImmutableMaster collects the cluster credentials from the node and
// hands the rest of the bootstrap a Kubernetes client. No bashible pipeline:
// dhctl never sees a cluster key until the node gives it one.
func (b *ClusterBootstrapper) connectToImmutableMaster(ctx context.Context, bctx *bootstrapContext) error {
	if bctx.immutable.masterIP == "" {
		return errors.New("the first master address is unknown: rerun the bootstrap so the BaseInfra phase reports it")
	}

	complete, err := b.reuseCollectedKubeconfig(ctx, bctx)
	if err != nil {
		return err
	}

	// The tunnel behind it stays open for the rest of the bootstrap.
	address, stop, err := b.openImmutableChannel(ctx, bctx, immutable.APIServerPort, "API server")
	if err != nil {
		return err
	}
	bctx.immutable.tunnelStop = stop
	server := "https://" + address

	if complete == nil {
		complete, err = b.collectImmutableCredentials(ctx, bctx)
		if err != nil {
			return err
		}
	}
	// Done either way: a rerun that found the credentials in the cache waited for
	// nothing, and a bar that never marks the step it skipped reads as stuck.
	b.PhasedExecutionContext.CompleteSubPhase(ctx, phases.InstallKubernetesSubPhaseWaitForMasterInstall)

	content, err := immutable.RetargetKubeconfig(ctx, complete, server, bctx.immutable.masterNodeName)
	if err != nil {
		return err
	}

	restConfig, err := immutable.RESTConfigFromKubeconfig(content, "")
	if err != nil {
		return err
	}
	b.PhasedExecutionContext.CompleteSubPhase(ctx, phases.InstallKubernetesSubPhaseGetClusterAccess)

	kubeProvider, err := newKubeconfigKubeProvider(ctx, b, restConfig)
	if err != nil {
		return err
	}
	b.KubeProvider = kubeProvider

	kubeCl, err := b.KubeProvider.Client(ctx)
	if err != nil {
		return fmt.Errorf("connect to the API server of the immutable master at %s: %w", server, err)
	}

	// The credentials are stored and proven to work, so the node may stop
	// offering them. Attempted on a rerun too: a node that was already told
	// answers that it was.
	b.confirmImmutableHandoff(ctx, bctx)

	return waitForImmutableMasterNode(ctx, kubeCl, bctx.immutable.masterNodeName, nil)
}

// waitForImmutableMasterControlPlane waits until control-plane-manager reports
// this master ready, etcd member included: the Node appears when kubelet starts,
// long before that, and the machine has its whole install ahead of it.
func waitForImmutableMasterControlPlane(ctx context.Context, kubeCl *client.KubernetesClient, nodeName string) error {
	return controlplane.NewManagerReadinessChecker(dhctlkube.NewSimpleKubeClientGetter(kubeCl)).WaitReady(ctx, nodeName)
}

// reuseCollectedKubeconfig returns the credentials an earlier attempt collected,
// or nil when there are none. A rerun does not come back through the channel:
// once an attempt has collected them the channel is closed and what it served is
// on disk, which beats waiting on a listener that is gone.
func (b *ClusterBootstrapper) reuseCollectedKubeconfig(ctx context.Context, bctx *bootstrapContext) ([]byte, error) {
	complete, collectedPath, err := adminKubeconfigFromCache(ctx, bctx.stateCache)
	if err != nil || collectedPath == "" {
		return nil, err
	}

	bctx.immutable.kubeconfigPath = collectedPath
	dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf(
		"A previous attempt already collected the credentials; reusing the admin kubeconfig at %s", collectedPath,
	))

	// The collecting branch is the only other writer of --kubeconfig-out and a
	// rerun skips it, so a path named for the first time on this run is written
	// here or nowhere. saveAdminKubeconfig says where it wrote them.
	out := b.Options.Bootstrap.KubeconfigOut
	if out != "" && out != collectedPath {
		return complete, b.saveAdminKubeconfig(ctx, complete, bctx)
	}

	// The other prints fire on a phase error and at the end of a successful run,
	// so a rerun going on to sit in a long wait would say nothing at all — as one
	// live rerun did. Guarded by TestConnectLineIsPrintedOnTheReusePath.
	b.printHowToReachTheCluster(ctx, collectedPath, bctx)

	return complete, nil
}

// waitForImmutableMasterNode waits until kubelet has registered the node. The
// node also creates the bootstrap RBAC, the control-plane label and taint and
// the d8-pki Secret on its own; dhctl creates none of them.
func waitForImmutableMasterNode(ctx context.Context, kubeCl kubernetes.Interface, nodeName string, probe func(context.Context) error) error {
	return libretry.NewLoop(fmt.Sprintf("Waiting for the master node %s to register", nodeName), waitNodeRegistered.attempts, waitNodeRegistered.interval).
		BreakIf(func(err error) bool { return errors.Is(err, errNodeReportedFailure) }).
		RunContext(ctx, func() error {
			_, err := kubeCl.CoreV1().Nodes().Get(ctx, nodeName, metav1.GetOptions{})
			if err == nil {
				return nil
			}
			// The machine answers long before kubelet does, and it is the only thing
			// that knows a failure no waiting fixes.
			if probe != nil {
				if reported := probe(ctx); reported != nil {
					return reported
				}
			}
			return fmt.Errorf("get node %s: %w", nodeName, err)
		})
}

// errNodeReportedFailure marks what the machine itself said: the wait ends on
// it rather than sitting out its budget on a node that will never register.
var errNodeReportedFailure = errors.New("the machine reports it will not join")

// immutableNodeStatusProbe asks a machine what it is doing with the document it
// took, and answers with the reason no waiting will fix. nil where dhctl holds
// no status token for the node: a rerun that skipped the push never built its
// document, and the machine answers nobody else.
func (b *ClusterBootstrapper) immutableNodeStatusProbe(bctx *bootstrapContext, nodeName string) func(context.Context) error {
	token := bctx.immutable.statusTokens[nodeName]
	address := bctx.immutable.hosts[nodeName]
	if token == "" || address == "" {
		return nil
	}
	port := maintenancePort(bctx)

	return func(ctx context.Context) error {
		endpoint, stop, err := b.openImmutableChannelTo(ctx, address, port, "node status")
		if err != nil {
			// A channel that cannot be opened is not the node's answer: the wait goes
			// on, and the Node read it wraps reports why it is still waiting.
			return nil
		}
		defer stop()

		status, err := immutable.FetchNodeStatus(ctx, endpoint, token)
		if err != nil {
			return nil
		}
		return nodeStatusFailure(nodeName, status)
	}
}

// nodeStatusFailure is the reason the node will never register, and nil while it
// is still working.
func nodeStatusFailure(nodeName string, status *immutable.NodeStatus) error {
	if status.Phase == immutable.PhaseFailed {
		return fmt.Errorf("%w: %s reports %s", errNodeReportedFailure, nodeName, immutable.DescribeNodeStatus(status))
	}

	resolved := status.Condition(immutable.ConditionAddressResolved)
	if resolved == nil || resolved.Status != immutable.ConditionFalse {
		return nil
	}
	return fmt.Errorf("%w: %s could not decide which of its interfaces the cluster reaches it on (%s): %s",
		errNodeReportedFailure, nodeName, resolved.Reason, resolved.Message)
}
