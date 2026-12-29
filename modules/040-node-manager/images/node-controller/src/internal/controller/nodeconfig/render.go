/*
Copyright 2026 Flant JSC

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package nodeconfig

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	internalv1alpha1 "github.com/deckhouse/node-controller/api/internal.deckhouse.io/v1alpha1"
	nodecommon "github.com/deckhouse/node-controller/internal/common"
)

// nodeRenderInputsChanged reports whether an update touched anything the render
// reads. An event missing either side is passed through: a pass that renders the
// same spec costs a read, and one that never runs costs a node its config.
func nodeRenderInputsChanged(before, after client.Object) bool {
	if before == nil || after == nil {
		return true
	}
	if before.GetUID() != after.GetUID() {
		return true
	}
	createdBefore := before.GetCreationTimestamp()
	createdAfter := after.GetCreationTimestamp()
	if !createdBefore.Equal(&createdAfter) {
		return true
	}
	return !maps.Equal(before.GetLabels(), after.GetLabels())
}

// renderSpec turns a NodeGroup plus cluster state into one node's desired state
// without an existing NodeConfig snapshot (used for bootstrap rendering and tests).
func renderSpec(ng *v1.NodeGroup, node *corev1.Node, in clusterInputs) internalv1alpha1.NodeSpec {
	return renderSpecForNode(ng, node, nil, in)
}

// renderSpecForNode turns a NodeGroup plus cluster state and the node's existing
// NodeConfig (for PatchV1 capability detection, machine network preflight and
// Absent mount/interface tombstones) into one node's desired state.
func renderSpecForNode(ng *v1.NodeGroup, node *corev1.Node, existing *internalv1alpha1.NodeConfig, in clusterInputs) internalv1alpha1.NodeSpec {
	spec, _ := renderSpecForNodeWithMeta(ng, node, existing, in)
	return spec
}

func renderSpecForNodeWithMeta(ng *v1.NodeGroup, node *corev1.Node, existing *internalv1alpha1.NodeConfig, in clusterInputs) (internalv1alpha1.NodeSpec, bool) {
	compiled := compileNodePatches(ng, node, existing, in, nil)
	staticPods := nodeStaticPods(in.NodeStaticPodRequests, in.NodeStaticPodRequestsRejected, ng.Name)

	kernel := renderKernel(ng)
	kernel.Modules = compiled.KernelModules
	kernel.ModuleOrder = compiled.ModuleOrder
	for k, v := range compiled.Sysctl {
		kernel.Sysctl[k] = v
	}
	runtime := renderContainerRuntime(ng, in, staticPods)

	return internalv1alpha1.NodeSpec{
		SystemType:           internalv1alpha1.SystemTypeDeckhouseEngine,
		NodeName:             node.Name,
		OSImage:              in.OSImage,
		APIServerEndpoints:   in.APIServerEndpoints,
		InternalNetworkCIDRs: in.InternalNetworkCIDRs,
		Extensions:           mergeExtensions(filterNodeletDowngrade(renderExtensions(in.SysextDigests), existing, in.NodeletVersion), compiled.Extensions),
		StaticPods:           staticPods,
		// A NodeGroup has no disk field; without a selector the boot path refuses
		// outright ("neither device nor diskSelector set"). Only a new machine gets
		// it: the apply of an existing object leaves storage to the machine.
		Storage:          internalv1alpha1.Storage{Disk: internalv1alpha1.Disk{DiskSelector: &internalv1alpha1.DiskSelector{Size: systemDiskSelectorSize}}},
		Kernel:           kernel,
		Network:          renderNetwork(ng, in.BootTimeNTPServers),
		Kubelet:          renderKubelet(ng, node, in),
		ContainerRuntime: runtime,
		// Every node, not only control-plane: containerd pulls the pause image
		// itself with no imagePullSecret, and in a closed network that image
		// lives in a private registry. The routes follow the node's own owner of
		// registry.d rather than the module's intent: a node the agent has not
		// reached yet keeps routing them itself.
		Registry:              nodeRegistry(in, runtime.RegistryConfigOwner == internalv1alpha1.RegistryConfigOwnerRegistryAgent),
		UpdatePolicy:          renderUpdatePolicy(ng),
		RegistryPackagesProxy: internalv1alpha1.RegistryPackagesProxy{AccessToken: in.RegistryPackagesProxyToken},
		ExtensionMounts:       compiled.ExtensionMounts,
		ExtensionNetwork:      compiled.ExtensionNetwork,
	}, compiled.HasPatchV1Content
}

// withoutMachineFields is the part of a spec node-controller owns once the object exists: the
// status token, registration taints, network (but the NTP servers with ownNTP) and storage are
// the machine's. The bootstrap token is never applied: the apply removes a copied one.
func withoutMachineFields(spec internalv1alpha1.NodeSpec, ownNTP bool) internalv1alpha1.NodeSpec {
	ntp := spec.Network.NTP

	spec.StatusToken = ""
	spec.Kubelet.RegisterWithTaints = nil
	spec.Kubelet.BootstrapToken = ""
	spec.Network = internalv1alpha1.Network{}
	spec.Storage = internalv1alpha1.Storage{}

	if ownNTP {
		spec.Network.NTP = ntp
	}
	return spec
}

// renderKernel publishes the cluster-decided sysctl keys — the same four dhctl
// writes into the first master's payload (dhctl/pkg/immutable/nodeconfig.go).
// Load tuning lives in the OS image (/usr/lib/sysctl.d/50-deckhouse.conf).
func renderKernel(ng *v1.NodeGroup) internalv1alpha1.Kernel {
	return internalv1alpha1.Kernel{
		Sysctl: map[string]internalv1alpha1.SysctlValue{
			// kubelet refuses to start without panic_on_oops (protect-kernel-defaults);
			// its kernel.panic check is patched out, so fencing is free to change
			// the delay.
			"kernel.panic":         kernelPanic(ng),
			"kernel.panic_on_oops": "1",
			// Pod traffic is routed through the node; mmap count for
			// Elasticsearch and friends. Both exist on every kernel the image
			// can run, so publishing them cannot fail a configuration pass.
			"net.ipv4.ip_forward": "1",
			"vm.max_map_count":    "262144",
		},
	}
}

// kernelPanic is the reboot delay after a panic. A fenced node has to stay down:
// the watchdog panics it once the cluster has given it up, and a node that came
// back on its own would race the controller deleting it. The same rule as
// candi/bashible/common-steps/all/041_configure_sysctl_tuner.sh.tpl: every
// fencing mode but Disabled arms the watchdog. Watchdog is deprecated and works as Slow.
func kernelPanic(ng *v1.NodeGroup) internalv1alpha1.SysctlValue {
	if ng.Spec.Fencing == nil {
		return "10"
	}
	switch ng.Spec.Fencing.Mode {
	case v1.FencingModeNormal, v1.FencingModeSlow, v1.FencingModeCritical, v1.FencingModeWatchdog:
		return "0"
	}
	return "10"
}

func renderNetwork(ng *v1.NodeGroup, bootTimeNTPServers []string) internalv1alpha1.Network {
	return internalv1alpha1.Network{
		NTP:        renderNTP(ng, bootTimeNTPServers),
		Interfaces: []internalv1alpha1.NetworkInterface{{Name: "eth0", DHCP: true}},
	}
}

// renderNTP gives the NTP servers of the boot-time clock step to the masters alone, as
// modules/470-chrony/templates/early-time-sync.yaml does on bashible nodes.
func renderNTP(ng *v1.NodeGroup, servers []string) internalv1alpha1.NTP {
	if ng.Name != nodecommon.MasterNodeGroupName {
		return internalv1alpha1.NTP{}
	}
	return internalv1alpha1.NTP{Servers: servers}
}

func renderExtensions(digests map[string]string) []internalv1alpha1.Extension {
	names := slices.Sorted(maps.Keys(digests))
	extensions := make([]internalv1alpha1.Extension, 0, len(names))
	for _, name := range names {
		// No requestedBy: these are the platform's own.
		extensions = append(extensions, internalv1alpha1.Extension{
			Name:   name,
			Digest: digests[name],
		})
	}
	return extensions
}

// renderKubelet maps the NodeGroup's kubelet settings onto the node. Settings
// a Deckhouse Engine node cannot honour are clamped (a refused config leaves the node
// with none) and reported as Warning events (recordClampedSettings).
func renderKubelet(ng *v1.NodeGroup, node *corev1.Node, in clusterInputs) internalv1alpha1.Kubelet {
	kubelet := internalv1alpha1.Kubelet{
		ClusterDomain: in.ClusterDomain,
		NodeLabels:    renderNodeLabels(ng),
		// kubelet reads the CA from disk on every start, and on an immutable
		// node that file is on tmpfs. Without the CA in the config the node
		// cannot rewrite it after a reboot and kubelet never comes back.
		ClusterCABundle: in.KubernetesCA,
		// Without it the node never gets a providerID from the cloud-controller-manager.
		// CAPI also cannot match a Machine to the Node without the providerID.
		ExternalCloudProvider: isCloudNodeType(ng.Spec.NodeType),
		// A setting the group leaves unset is left unset: the node holds the
		// default. maxPods is a cluster decision, not a default: it follows the
		// pod subnet the way bashible's does.
		KubernetesVersion:   in.KubernetesVersion,
		MaxPods:             in.DefaultMaxPods,
		ResourceReservation: renderResourceReservation(ng),
	}
	if in.ClusterDNS != "" {
		kubelet.ClusterDNS = []string{in.ClusterDNS}
	}

	if ng.Spec.Kubelet != nil {
		if maxPods, ok := configuredMaxPods(ng); ok {
			kubelet.MaxPods = clampMaxPods(maxPods)
		}
		if positiveQuantity(ng.Spec.Kubelet.ContainerLogMaxSize) {
			kubelet.ContainerLogMaxSize = ng.Spec.Kubelet.ContainerLogMaxSize
		}
		if ng.Spec.Kubelet.ContainerLogMaxFiles != nil {
			kubelet.ContainerLogMaxFiles = int(*ng.Spec.Kubelet.ContainerLogMaxFiles)
		}
	}

	// Taints only take effect while the node registers itself; afterwards the
	// node-template controller owns them, and the apply of an existing object
	// leaves them to the machine.
	if node.CreationTimestamp.IsZero() {
		kubelet.RegisterWithTaints = renderTaints(ng)
	}

	return kubelet
}

func configuredMaxPods(ng *v1.NodeGroup) (int, bool) {
	if ng.Spec.Kubelet == nil || ng.Spec.Kubelet.MaxPods == nil {
		return 0, false
	}
	return int(*ng.Spec.Kubelet.MaxPods), true
}

// clampMaxPods holds the group's number inside what the agent's schema accepts
// (Minimum=1, Maximum=maxPodsCeiling). Outside it the API server rejects the
// whole config and the node is left without one; the clamp is reported.
func clampMaxPods(maxPods int) int {
	return min(max(maxPods, 1), maxPodsCeiling)
}

// positiveQuantity mirrors the CEL rule the agent's schema puts on
// containerLogMaxSize (isQuantity && sign > 0). The NodeGroup pattern is
// unanchored and takes "50Mib" and "0Mi", which that rule refuses outright.
func positiveQuantity(value string) bool {
	quantity, err := resource.ParseQuantity(value)
	return err == nil && quantity.Sign() > 0
}

// renderResourceReservation maps the group's kubeReserved policy onto the node.
// Static is clamped to Auto — the node's schema takes only Auto or Off, and Auto
// is nearer to what was asked for; the clamp is reported (recordClampedSettings).
func renderResourceReservation(ng *v1.NodeGroup) *internalv1alpha1.ResourceReservation {
	mode := resourceReservationModeAuto
	if configured := configuredReservationMode(ng); configured != "" {
		mode = configured
	}
	if mode == resourceReservationModeStatic {
		mode = resourceReservationModeAuto
	}
	return &internalv1alpha1.ResourceReservation{Mode: mode}
}

func configuredReservationMode(ng *v1.NodeGroup) string {
	if ng.Spec.Kubelet == nil || ng.Spec.Kubelet.ResourceReservation == nil {
		return ""
	}
	return ng.Spec.Kubelet.ResourceReservation.Mode
}

// recordClampedSettings tells the operator which NodeGroup settings the render
// did not carry over as written: the agent's schema refuses the value, and
// silent narrowing would leave the group running something nobody configured.
func (r *Reconciler) recordClampedSettings(ng *v1.NodeGroup) {
	// Every warning below names a limit of an Engine node; bashible has none of them.
	if IsMutable(ng) {
		return
	}
	if maxPods, ok := configuredMaxPods(ng); ok && clampMaxPods(maxPods) != maxPods {
		r.Recorder.Event(ng, corev1.EventTypeWarning, settingClampedEvent,
			fmt.Sprintf("kubelet.maxPods %d is outside the range 1..%d allowed on Deckhouse Engine nodes. The nodes of this group are configured with %d",
				maxPods, maxPodsCeiling, clampMaxPods(maxPods)))
	}
	if ng.Spec.Disruptions != nil && ng.Spec.Disruptions.ApprovalMode == v1.DisruptionApprovalModeRollingUpdate {
		r.Recorder.Event(ng, corev1.EventTypeWarning, settingClampedEvent,
			fmt.Sprintf("disruptions.approvalMode %s is not supported on Deckhouse Engine nodes. The nodes of this group are configured with %s",
				v1.DisruptionApprovalModeRollingUpdate, v1.DisruptionApprovalModeAutomatic))
	}
	if configuredReservationMode(ng) == resourceReservationModeStatic {
		r.Recorder.Event(ng, corev1.EventTypeWarning, settingClampedEvent,
			fmt.Sprintf("kubelet.resourceReservation.mode %s is not supported on Deckhouse Engine nodes: they reserve resources by capacity or not at all. The nodes of this group are configured with %s",
				resourceReservationModeStatic, resourceReservationModeAuto))
	}
	for _, key := range effectlessTaints(ng) {
		r.Recorder.Event(ng, corev1.EventTypeWarning, settingClampedEvent,
			fmt.Sprintf("nodeTemplate.taints: taint %q has an empty effect, and kubelet cannot register a node with such a taint. The nodes of this group do not get it",
				key))
	}
}

// renderNodeLabels returns the labels kubelet registers the node with: the
// group it belongs to, its type, the cgroup layout it runs, and whatever the
// operator asked for.
func renderNodeLabels(ng *v1.NodeGroup) map[string]internalv1alpha1.NodeLabelValue {
	labels := map[string]internalv1alpha1.NodeLabelValue{
		nodecommon.NodeGroupLabel: internalv1alpha1.NodeLabelValue(ng.Name),
		nodecommon.NodeTypeLabel:  internalv1alpha1.NodeLabelValue(ng.Spec.NodeType),
		// masternodegroup creates the master group DeckhouseEngine from it; the installer sets it on the first master.
		nodecommon.NodeSystemTypeLabel: internalv1alpha1.NodeLabelValue(v1.SystemTypeDeckhouseEngine),
		// A Deckhouse Engine node is cgroup v2 by construction, and the cluster learns
		// that from this label alone (node-manager raises alerts otherwise).
		// The installer sets it on the first master; the render must keep it.
		cgroupLabel: cgroupV2Value,
	}
	if ng.Spec.NodeTemplate != nil {
		for key, value := range ng.Spec.NodeTemplate.Labels {
			if !kubeletMaySetLabel(key) {
				continue
			}
			labels[key] = internalv1alpha1.NodeLabelValue(value)
		}
	}
	return labels
}

// kubeletMaySetLabel reports whether kubelet accepts the label on --node-labels.
// kubelet exits on a refused label, so one such label leaves the node with no
// kubelet; filtered labels still reach the Node via the node-template controller.
func kubeletMaySetLabel(key string) bool {
	namespace, _, found := strings.Cut(key, "/")
	if !found {
		return true
	}
	// kubelet compares by suffix, so a label under a sub-namespace of a listed
	// one is judged the same way. Matching by equality here dropped legal labels
	// silently — the operator sets one and it is simply not on the node.
	under := func(known string) bool {
		return namespace == known || strings.HasSuffix(namespace, "."+known)
	}
	if !slices.ContainsFunc(reservedLabelNamespaces, under) {
		return true
	}
	if slices.ContainsFunc(kubeletLabelNamespaces, under) {
		return true
	}
	_, allowed := kubeletAllowedLabels[key]
	return allowed
}

func renderTaints(ng *v1.NodeGroup) []internalv1alpha1.Taint {
	if ng.Spec.NodeTemplate == nil || len(ng.Spec.NodeTemplate.Taints) == 0 {
		return nil
	}
	taints := make([]internalv1alpha1.Taint, 0, len(ng.Spec.NodeTemplate.Taints))
	for _, taint := range ng.Spec.NodeTemplate.Taints {
		// kubelet registers no taint without an effect: it exits, and the node
		// never joins. Dropped here and reported (recordClampedSettings).
		if taint.Effect == "" {
			continue
		}
		taints = append(taints, internalv1alpha1.Taint{
			Key:    taint.Key,
			Value:  taint.Value,
			Effect: string(taint.Effect),
		})
	}
	return taints
}

// effectlessTaints names the taints of a group that kubelet cannot register a
// node with. A NodeGroup leaves effect optional (crds/node_group.yaml:1944), so
// a taint written without one reaches the render.
func effectlessTaints(ng *v1.NodeGroup) []string {
	if ng.Spec.NodeTemplate == nil {
		return nil
	}
	var keys []string
	for _, taint := range ng.Spec.NodeTemplate.Taints {
		if taint.Effect == "" {
			keys = append(keys, taint.Key)
		}
	}
	return keys
}

// isControlPlaneNode reports whether the node runs the control plane. The label
// is set by the node itself as it brings its apiserver up, and later by the
// node-template controller.
func isControlPlaneNode(node *corev1.Node) bool {
	_, ok := node.Labels[controlPlaneRoleLabel]
	return ok
}

// isCloudNodeType reports whether the cloud-controller-manager initializes a
// node, including a manually provisioned CloudStatic node.
func isCloudNodeType(t v1.NodeType) bool {
	return t == v1.NodeTypeCloudEphemeral || t == v1.NodeTypeCloudPermanent || t == v1.NodeTypeCloudStatic
}

// renderContainerRuntime carries over the only containerd knob a NodeGroup
// exposes; the runtime itself is a platform-chosen system extension, and so is
// pause, which is why sandboxImage stays empty. Unset settings stay unset: the
// node holds the defaults.
func renderContainerRuntime(
	ng *v1.NodeGroup, in clusterInputs, staticPods []internalv1alpha1.StaticPod,
) internalv1alpha1.ContainerRuntime {
	var runtime internalv1alpha1.ContainerRuntime
	// The agent owns the whole directory or none of it: nodelet writing
	// spec.registry there would put an explicit host directory over the agent's
	// _default and route the platform registry past the agent.
	//
	// Two things have to be true, and the second is about this node rather than about
	// the cluster. The registry module saying it owns the pull path is an intent, and
	// on a bashible node the step that acts on it installs the agent in the same pass.
	// This render is for Deckhouse Engine groups only, where there is no such step:
	// the agent arrives as a static pod or not at all. Releasing registry.d for an agent
	// that is not in this node's own spec leaves the node with no registry configuration
	// and no way to pull the agent that would write one — an end state, not a race, since
	// the object may have been refused (a reserved name, a conflict, the per-group cap)
	// and never arrive.
	if in.RegistryAgentMode && hasStaticPod(staticPods, registryAgentStaticPodName) {
		runtime.RegistryConfigOwner = internalv1alpha1.RegistryConfigOwnerRegistryAgent
	}
	if ng.Spec.CRI == nil {
		return runtime
	}
	switch {
	case ng.Spec.CRI.ContainerdV2 != nil && ng.Spec.CRI.ContainerdV2.MaxConcurrentDownloads != nil:
		runtime.MaxConcurrentDownloads = ptr.To(*ng.Spec.CRI.ContainerdV2.MaxConcurrentDownloads)
	case ng.Spec.CRI.Containerd != nil && ng.Spec.CRI.Containerd.MaxConcurrentDownloads != nil:
		runtime.MaxConcurrentDownloads = ptr.To(*ng.Spec.CRI.Containerd.MaxConcurrentDownloads)
	}
	return runtime
}

// hasStaticPod reports whether a rendered spec carries the named manifest.
func hasStaticPod(pods []internalv1alpha1.StaticPod, name string) bool {
	return slices.ContainsFunc(pods, func(pod internalv1alpha1.StaticPod) bool {
		return pod.Name == name
	})
}

// renderUpdatePolicy maps the group's disruption settings onto the windows the
// node may apply disruptive updates in.
func renderUpdatePolicy(ng *v1.NodeGroup) internalv1alpha1.UpdatePolicy {
	policy := internalv1alpha1.UpdatePolicy{Mode: string(v1.DisruptionApprovalModeAutomatic)}
	if ng.Spec.Disruptions == nil {
		return policy
	}
	// RollingUpdate has no counterpart on the node — the agent only knows
	// Manual and Automatic. Passing it through renders a NodeConfig the API
	// server rejects, leaving the node with none at all.
	if mode := ng.Spec.Disruptions.ApprovalMode; mode != "" && mode != v1.DisruptionApprovalModeRollingUpdate {
		policy.Mode = string(mode)
	}

	for _, window := range disruptionWindows(ng) {
		policy.Windows = append(policy.Windows, internalv1alpha1.UpdateWindow{
			From: window.From,
			To:   window.To,
			Days: uniqueDays(window.Days),
		})
	}
	return policy
}

// uniqueDays drops repeated days: a NodeGroup takes [Mon, Mon], and the node's
// schema keeps days as a set and refuses the whole document over a duplicate.
func uniqueDays(days []string) []string {
	var unique []string
	for _, day := range days {
		if !slices.Contains(unique, day) {
			unique = append(unique, day)
		}
	}
	return unique
}

func disruptionWindows(ng *v1.NodeGroup) []v1.DisruptionWindow {
	if ng.Spec.Disruptions == nil {
		return nil
	}
	if ng.Spec.Disruptions.Automatic != nil {
		return ng.Spec.Disruptions.Automatic.Windows
	}
	if ng.Spec.Disruptions.RollingUpdate != nil {
		return ng.Spec.Disruptions.RollingUpdate.Windows
	}
	return nil
}

// newNodeConfig builds the object for a node, owned by that node so it is
// garbage-collected together with it.
func newNodeConfig(ng *v1.NodeGroup, node *corev1.Node, spec internalv1alpha1.NodeSpec) *internalv1alpha1.NodeConfig {
	return &internalv1alpha1.NodeConfig{
		ObjectMeta: metav1.ObjectMeta{
			Name: node.Name,
			Labels: map[string]string{
				nodecommon.NodeGroupLabel: ng.Name,
				managedByLabel:            managedByValue,
			},
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: corev1.SchemeGroupVersion.String(),
				Kind:       "Node",
				Name:       node.Name,
				UID:        node.UID,
			}},
		},
		Spec: spec,
	}
}
