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
	"cmp"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	v1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	deckhousev1alpha1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1alpha1"
	internalv1alpha1 "github.com/deckhouse/node-controller/api/internal.deckhouse.io/v1alpha1"
)

const (
	// patchV1PublishedAnnotation persists PatchV1 publication provenance on the
	// NodeConfig itself so capability-loss freeze still holds even if all
	// per-node NERs are deleted while the agent is downgraded.
	patchV1PublishedAnnotation = "internal.deckhouse.io/patch-v1-published"
)

// Merged NodeConfig capacity limits mirroring nodelet's NodeConfig CRD.
const (
	maxMergedExtensions           = 128
	maxMergedKernelModules        = 64
	maxMergedSysctlKeys           = 60 // leaves headroom for 4 platform keys in renderKernel (64 total)
	maxMergedExtensionMounts      = 64
	maxMergedExtensionNetIfaces   = 16
	maxExtensionRouteDestinations = 16
)

var (
	sysctlKeyPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]+(\.[a-zA-Z0-9_-]+)+$`)
	bindToPattern    = regexp.MustCompile(`^/[A-Za-z0-9._/-]+$`)
)

// patchRef uniquely identifies a NodeGroupExtensionRequest or NodeExtensionRequest.
type patchRef struct {
	Kind string
	Name string
}

func (r patchRef) String() string {
	return r.Kind + "/" + r.Name
}

func (r patchRef) Owner() internalv1alpha1.ObjectOwner {
	return internalv1alpha1.ObjectOwner{Kind: r.Kind, Name: r.Name}
}

// patchEntry is a normalized view of one request (NGER, legacy NER, or per-node NER)
// participating in per-node compilation.
type patchEntry struct {
	Ref       patchRef
	CreatedAt metav1.Time
	Level     int // 1 = group (NGER + legacy NER), 2 = per-node (NER with spec.nodeName)
	IsLegacy  bool

	Extensions []deckhousev1alpha1.NodeExtension
	Kernel     *deckhousev1alpha1.ExtensionKernel
	Storage    *deckhousev1alpha1.ExtensionStorage
	Network    []deckhousev1alpha1.NodeExtensionNetworkInterface
}

// nodePatchIssue records why a request did not win or could not be applied on one node.
type nodePatchIssue struct {
	State   deckhousev1alpha1.RequestNodeState // Failed, Conflict, CleanupPending, Pending
	Reason  string
	Message string
}

// compiledNodePatch is the per-node compiled output of all matching NGERs and NERs.
type compiledNodePatch struct {
	Extensions       []internalv1alpha1.Extension
	KernelModules    []internalv1alpha1.KernelModule
	ModuleOrder      []string
	Sysctl           map[string]internalv1alpha1.SysctlValue
	ExtensionMounts  []internalv1alpha1.ExtensionMount
	ExtensionNetwork *internalv1alpha1.ExtensionNetwork

	// CapabilityFrozen is true when a previously PatchV1 node lost its capability
	// (e.g. agent downgrade) and its existing patch fields were preserved verbatim.
	CapabilityFrozen bool

	// HasPatchV1Content is true when the compiled output carries any PatchV1-originated
	// field (mounts, network, moduleOrder, sysctl, or non-legacy NGER/per-node-NER
	// extensions/modules), or while CapabilityFrozen keeps prior PatchV1 fields alive.
	HasPatchV1Content bool

	// Active* records the exact items each request owns (or shares via stateless dedup)
	// on this node so patchstatus can verify both spec presence and per-item status.
	ActiveExtensions map[patchRef][]deckhousev1alpha1.NodeExtension
	ActiveModules    map[patchRef][]deckhousev1alpha1.KernelModule
	ActiveSysctl     map[patchRef]map[string]string
	ActiveMounts     map[patchRef][]deckhousev1alpha1.ExtensionMountSpec
	ActiveNetwork    map[patchRef][]deckhousev1alpha1.NodeExtensionNetworkInterface

	// Shadowed records requests that matched this node and had all their keys
	// legitimately overridden by higher-priority Level-2 NER(s).
	Shadowed map[patchRef]bool

	// Issues records per-node validation refusals, key conflicts, cleanup waits, or
	// missing capability notices per request.
	Issues map[patchRef]nodePatchIssue
}

func newCompiledNodePatch() compiledNodePatch {
	return compiledNodePatch{
		Sysctl:           make(map[string]internalv1alpha1.SysctlValue),
		ActiveExtensions: make(map[patchRef][]deckhousev1alpha1.NodeExtension),
		ActiveModules:    make(map[patchRef][]deckhousev1alpha1.KernelModule),
		ActiveSysctl:     make(map[patchRef]map[string]string),
		ActiveMounts:     make(map[patchRef][]deckhousev1alpha1.ExtensionMountSpec),
		ActiveNetwork:    make(map[patchRef][]deckhousev1alpha1.NodeExtensionNetworkInterface),
		Shadowed:         make(map[patchRef]bool),
		Issues:           make(map[patchRef]nodePatchIssue),
	}
}

// nodeHasPatchV1 reports whether the node's running agent advertises NodeConfigPatchV1.
func nodeHasPatchV1(existing *internalv1alpha1.NodeConfig) bool {
	if existing == nil || existing.Status.Agent == nil {
		return false
	}
	return slices.Contains(existing.Status.Agent.Capabilities, internalv1alpha1.CapabilityNodeConfigPatchV1)
}

var basePlatformSysctlKeys = map[string]struct{}{
	"kernel.panic":         {},
	"kernel.panic_on_oops": {},
	"net.ipv4.ip_forward":  {},
	"vm.max_map_count":     {},
}

// nodeHadPublishedPatches reports whether a NodeConfig already carries any PatchV1-managed
// fields (persisted provenance annotation, mounts, network, moduleOrder, NGER/per-node-NER
// extensions, or non-default sysctl overrides).
func nodeHadPublishedPatches(existing *internalv1alpha1.NodeConfig, in clusterInputs) bool {
	if existing == nil {
		return false
	}
	if existing.Annotations[patchV1PublishedAnnotation] == "true" {
		return true
	}
	if len(existing.Spec.ExtensionMounts) > 0 ||
		existing.Spec.ExtensionNetwork != nil ||
		len(existing.Spec.Kernel.ModuleOrder) > 0 {
		return true
	}
	perNodeNERNames := make(map[string]struct{}, len(in.RawNERs))
	for i := range in.RawNERs {
		if in.RawNERs[i].Spec.IsPerNode() {
			perNodeNERNames[in.RawNERs[i].Name] = struct{}{}
		}
	}
	for _, ext := range existing.Spec.Extensions {
		if ext.RequestedBy == nil {
			continue
		}
		if ext.RequestedBy.Kind == internalv1alpha1.ObjectOwnerKindNodeGroupExtensionRequest {
			return true
		}
		if ext.RequestedBy.Kind == internalv1alpha1.ObjectOwnerKindNodeExtensionRequest {
			if _, isPerNode := perNodeNERNames[ext.RequestedBy.Name]; isPerNode {
				return true
			}
		}
	}
	for k, v := range existing.Spec.Kernel.Sysctl {
		if _, base := basePlatformSysctlKeys[k]; !base {
			return true
		}
		if k == "vm.max_map_count" && v != "262144" {
			return true
		}
	}
	return false
}

// matchesNodeGroup reports whether spec.nodeGroups (either ["*"] or named groups) matches ngName.
func matchesNodeGroup(nodeGroups []string, ngName string) bool {
	for _, g := range nodeGroups {
		if g == "*" || g == ngName {
			return true
		}
	}
	return false
}

// canonicalModuleName normalizes Linux kernel module aliases ('-' and '_' are identical).
func canonicalModuleName(name string) string {
	return strings.ReplaceAll(name, "-", "_")
}

// normalizeSysctlVal collapses whitespace the same way nodelet does before comparing sysctl values.
func normalizeSysctlVal(v string) string {
	return strings.Join(strings.Fields(v), " ")
}

// compileNodePatches compiles all matching NGERs and NERs for one node.
// When the node does not advertise NodeConfigPatchV1:
//   - if it previously had PatchV1 fields published, all published patch fields
//     (including sysctl overrides) are frozen verbatim to prevent destructive SSA prune;
//   - otherwise only legacy NERs are applied, and matching NGER/per-node NER get Pending.
func compileNodePatches(
	ng *v1.NodeGroup,
	node *corev1.Node,
	existing *internalv1alpha1.NodeConfig,
	in clusterInputs,
	platformPackages []internalv1alpha1.Extension,
) compiledNodePatch {
	out := newCompiledNodePatch()
	mutable := IsMutable(ng)
	kind := deckhousev1alpha1.ExtensionKindSystemExtension
	if mutable {
		kind = deckhousev1alpha1.ExtensionKindPackage
	}

	entries := matchingPatchEntries(ng.Name, node, in)

	if !nodeHasPatchV1(existing) {
		if nodeHadPublishedPatches(existing, in) {
			// Capability-loss freeze: keep all previously published patch sections
			// intact (including sysctl overlays) so an agent downgrade does not
			// silently prune mounts, network, moduleOrder, extensions or sysctls.
			out.CapabilityFrozen = true
			out.HasPatchV1Content = true
			out.ExtensionMounts = slices.Clone(existing.Spec.ExtensionMounts)
			if existing.Spec.ExtensionNetwork != nil {
				cp := *existing.Spec.ExtensionNetwork
				cp.Interfaces = slices.Clone(existing.Spec.ExtensionNetwork.Interfaces)
				out.ExtensionNetwork = &cp
			}
			out.KernelModules = slices.Clone(existing.Spec.Kernel.Modules)
			out.ModuleOrder = slices.Clone(existing.Spec.Kernel.ModuleOrder)
			for _, ext := range existing.Spec.Extensions {
				if ext.RequestedBy != nil {
					out.Extensions = append(out.Extensions, ext)
				}
			}
			for k, v := range existing.Spec.Kernel.Sysctl {
				if _, base := basePlatformSysctlKeys[k]; !base || (k == "vm.max_map_count" && v != "262144") {
					out.Sysctl[k] = v
				}
			}
			for _, e := range entries {
				if !e.IsLegacy {
					out.Issues[e.Ref] = nodePatchIssue{
						State:   deckhousev1alpha1.RequestNodeStateFailed,
						Reason:  "CapabilityLost",
						Message: "node agent no longer advertises NodeConfigPatchV1; patch sections are frozen to prevent destructive prune",
					}
				}
			}
			return out
		}

		// Pure legacy path: apply legacy NERs only; mark NGER and per-node NER as Pending.
		exts, mods := nodeExtensions(in, kind, node, ng.Name)
		out.Extensions = exts
		out.KernelModules = mods
		for _, e := range entries {
			if !e.IsLegacy {
				out.Issues[e.Ref] = nodePatchIssue{
					State:   deckhousev1alpha1.RequestNodeStatePending,
					Reason:  "CapabilityMissing",
					Message: "node agent does not advertise NodeConfigPatchV1 capability yet",
				}
			}
		}
		return out
	}

	// PatchV1 compilation: two levels (Level 1 = NGER + legacy NER, Level 2 = per-node NER).
	level1 := make([]patchEntry, 0, len(entries))
	level2 := make([]patchEntry, 0, len(entries))
	for _, e := range entries {
		if e.Level == 2 {
			level2 = append(level2, e)
		} else {
			level1 = append(level1, e)
		}
	}

	platformExtCount := len(in.SysextDigests)
	if mutable {
		platformExtCount = len(platformPackages)
	}
	acceptedExts := compileExtensionsSection(&out, kind, platformPackages, platformExtCount, level1, level2)
	if !mutable {
		compileKernelModulesSection(&out, acceptedExts, level1, level2)
		compileSysctlSection(&out, level1, level2)
		compileMountsSection(&out, existing, level1, level2)
		compileNetworkSection(&out, existing, in, level1, level2)
	}

	// Mark Level-1 requests whose requested keys were completely overridden by Level-2 NER(s).
	for _, e := range level1 {
		if e.IsLegacy {
			continue
		}
		if _, hasIssue := out.Issues[e.Ref]; hasIssue {
			continue
		}
		if len(out.ActiveExtensions[e.Ref]) == 0 &&
			len(out.ActiveModules[e.Ref]) == 0 &&
			len(out.ActiveSysctl[e.Ref]) == 0 &&
			len(out.ActiveMounts[e.Ref]) == 0 &&
			len(out.ActiveNetwork[e.Ref]) == 0 {
			out.Shadowed[e.Ref] = true
		}
	}

	// Record whether this compiled output carries any PatchV1-originated field so
	// NodeConfig can persist provenance independently of live per-node requests.
	if len(out.ExtensionMounts) > 0 ||
		out.ExtensionNetwork != nil ||
		len(out.ModuleOrder) > 0 ||
		len(out.Sysctl) > 0 {
		out.HasPatchV1Content = true
	} else {
		for _, e := range entries {
			if !e.IsLegacy && (len(out.ActiveExtensions[e.Ref]) > 0 || len(out.ActiveModules[e.Ref]) > 0) {
				out.HasPatchV1Content = true
				break
			}
		}
	}

	return out
}

func groupNetworkInterface(iface deckhousev1alpha1.GroupExtensionNetworkInterface) deckhousev1alpha1.NodeExtensionNetworkInterface {
	return deckhousev1alpha1.NodeExtensionNetworkInterface{
		Name:   iface.Name,
		Type:   iface.Type,
		VLAN:   iface.VLAN,
		MTU:    iface.MTU,
		DHCP4:  iface.DHCP4,
		Routes: iface.Routes,
	}
}

func matchingPatchEntries(ngName string, node *corev1.Node, in clusterInputs) []patchEntry {
	var entries []patchEntry

	for i := range in.RawNGERs {
		nger := &in.RawNGERs[i]
		if !matchesNodeGroup(nger.Spec.NodeGroups, ngName) {
			continue
		}
		var netIfaces []deckhousev1alpha1.NodeExtensionNetworkInterface
		if nger.Spec.Network != nil {
			for _, iface := range nger.Spec.Network.Interfaces {
				netIfaces = append(netIfaces, groupNetworkInterface(iface))
			}
		}
		entries = append(entries, patchEntry{
			Ref:        patchRef{Kind: internalv1alpha1.ObjectOwnerKindNodeGroupExtensionRequest, Name: nger.Name},
			CreatedAt:  nger.CreationTimestamp,
			Level:      1,
			Extensions: nger.Spec.Extensions,
			Kernel:     nger.Spec.Kernel,
			Storage:    nger.Spec.Storage,
			Network:    netIfaces,
		})
	}

	for i := range in.RawNERs {
		ner := &in.RawNERs[i]
		switch {
		case ner.Spec.IsLegacy():
			// Respect global legacy uniqueness arbitration so a globally rejected
			// legacy NER cannot install on PatchV1 nodes with disjoint selectors.
			if _, lost := in.NodeExtensionConflicts[ner.Name]; lost {
				continue
			}
			if !nerMatchesNode(ner, node, ngName) {
				continue
			}
			ext := *ner.Spec.Extension
			entries = append(entries, patchEntry{
				Ref:        patchRef{Kind: internalv1alpha1.ObjectOwnerKindNodeExtensionRequest, Name: ner.Name},
				CreatedAt:  ner.CreationTimestamp,
				Level:      1,
				IsLegacy:   true,
				Extensions: []deckhousev1alpha1.NodeExtension{ext},
			})
		case ner.Spec.IsPerNode():
			if ner.Spec.NodeName != node.Name {
				continue
			}
			var netIfaces []deckhousev1alpha1.NodeExtensionNetworkInterface
			if ner.Spec.Network != nil {
				netIfaces = ner.Spec.Network.Interfaces
			}
			entries = append(entries, patchEntry{
				Ref:        patchRef{Kind: internalv1alpha1.ObjectOwnerKindNodeExtensionRequest, Name: ner.Name},
				CreatedAt:  ner.CreationTimestamp,
				Level:      2,
				Extensions: ner.Spec.Extensions,
				Kernel:     ner.Spec.Kernel,
				Storage:    ner.Spec.Storage,
				Network:    netIfaces,
			})
		}
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Level != entries[j].Level {
			return entries[i].Level < entries[j].Level
		}
		ti, tj := entries[i].CreatedAt, entries[j].CreatedAt
		if !ti.Equal(&tj) {
			return ti.Before(&tj)
		}
		if entries[i].Ref.Kind != entries[j].Ref.Kind {
			return entries[i].Ref.Kind < entries[j].Ref.Kind
		}
		return entries[i].Ref.Name < entries[j].Ref.Name
	})

	return entries
}

func recordIssue(out *compiledNodePatch, ref patchRef, issue nodePatchIssue) {
	if existing, ok := out.Issues[ref]; ok {
		// Preserve higher-severity issues (Failed > Conflict > CleanupPending > Pending).
		if issueSeverity(existing.State) >= issueSeverity(issue.State) {
			return
		}
	}
	out.Issues[ref] = issue
}

func issueSeverity(state deckhousev1alpha1.RequestNodeState) int {
	switch state {
	case deckhousev1alpha1.RequestNodeStateFailed:
		return 4
	case deckhousev1alpha1.RequestNodeStateConflict:
		return 3
	case deckhousev1alpha1.RequestNodeStateCleanupPending:
		return 2
	case deckhousev1alpha1.RequestNodeStatePending:
		return 1
	default:
		return 0
	}
}

// --- Extensions section ---

type extClaim struct {
	ext    deckhousev1alpha1.NodeExtension
	owner  patchRef
	shared []patchRef
	level  int
}

func sameExtension(a, b deckhousev1alpha1.NodeExtension) bool {
	return a.Name == b.Name &&
		a.Digest == b.Digest &&
		a.Kind == b.Kind &&
		a.Repository == b.Repository &&
		a.Path == b.Path
}

func extensionIssue(ext deckhousev1alpha1.NodeExtension) nodePatchIssue {
	switch {
	case ext.Name == "" || ext.Digest == "":
		return nodePatchIssue{
			State:   deckhousev1alpha1.RequestNodeStateFailed,
			Reason:  reasonInvalidExtension,
			Message: "extension must set both name and digest",
		}
	case ext.Kind == deckhousev1alpha1.ExtensionKindPackage && len(ext.KernelModules) > 0:
		return nodePatchIssue{
			State:   deckhousev1alpha1.RequestNodeStateFailed,
			Reason:  reasonNotDeliverable,
			Message: "kernel modules load only from a SystemExtension",
		}
	case deckhousev1alpha1.IsReservedExtensionName(ext.Name):
		return nodePatchIssue{
			State:   deckhousev1alpha1.RequestNodeStateFailed,
			Reason:  reasonReservedName,
			Message: fmt.Sprintf("extension name %q is reserved for a platform extension", ext.Name),
		}
	}

	return nodePatchIssue{}
}

// compileExtensionsSection returns acceptedExts[ref][extName] so kernel module
// compilation only pulls embedded modules from winning/deduped SystemExtensions.
func compileExtensionsSection(
	out *compiledNodePatch,
	nodeKind deckhousev1alpha1.ExtensionKind,
	platformPackages []internalv1alpha1.Extension,
	platformExtCount int,
	level1, level2 []patchEntry,
) map[patchRef]map[string]struct{} {
	byName := make(map[string]*extClaim)
	byDigest := make(map[string]string) // digest -> extension name
	var order []string
	maxRequested := max(maxMergedExtensions-platformExtCount, 0)

	applyLevel := func(level int, entries []patchEntry) {
		for _, e := range entries {
			for _, ext := range e.Extensions {
				if ext.Kind != nodeKind {
					continue
				}
				if issue := extensionIssue(ext); issue.Reason != "" {
					recordIssue(out, e.Ref, issue)
					continue
				}
				if conflict, lost := platformConflict(ext, platformPackages); lost {
					recordIssue(out, e.Ref, nodePatchIssue{
						State:   deckhousev1alpha1.RequestNodeStateFailed,
						Reason:  conflict.reason,
						Message: conflictMessage(conflict),
					})
					continue
				}

				// Enforce digest uniqueness across ALL levels for distinct extension names:
				// a node cannot install the same digest under two different names.
				if existingName, taken := byDigest[ext.Digest]; taken && existingName != ext.Name {
					other := byName[existingName]
					if other != nil {
						recordIssue(out, e.Ref, nodePatchIssue{
							State:   deckhousev1alpha1.RequestNodeStateConflict,
							Reason:  reasonConflict,
							Message: fmt.Sprintf("extension digest %s is already used by %s as %q", ext.Digest, other.owner, existingName),
						})
						continue
					}
				}

				if cur, exists := byName[ext.Name]; exists {
					if cur.level == level {
						if sameExtension(cur.ext, ext) {
							// Stateless dedup: identical value on same level -> both win!
							cur.shared = append(cur.shared, e.Ref)
							continue
						}
						recordIssue(out, e.Ref, nodePatchIssue{
							State:   deckhousev1alpha1.RequestNodeStateConflict,
							Reason:  reasonConflict,
							Message: fmt.Sprintf("extension %q conflicts with %s", ext.Name, cur.owner),
						})
						continue
					}
					// Level 2 overrides Level 1 per-key.
					delete(byDigest, cur.ext.Digest)
					cur.ext = ext
					cur.owner = e.Ref
					cur.shared = []patchRef{e.Ref}
					cur.level = level
					byDigest[ext.Digest] = ext.Name
					continue
				}

				if len(byName) >= maxRequested {
					recordIssue(out, e.Ref, nodePatchIssue{
						State:   deckhousev1alpha1.RequestNodeStateFailed,
						Reason:  "CapacityExceeded",
						Message: fmt.Sprintf("merged extensions (including %d platform extensions) would exceed limit of %d", platformExtCount, maxMergedExtensions),
					})
					continue
				}
				byName[ext.Name] = &extClaim{
					ext:    ext,
					owner:  e.Ref,
					shared: []patchRef{e.Ref},
					level:  level,
				}
				byDigest[ext.Digest] = ext.Name
				order = append(order, ext.Name)
			}
		}
	}

	applyLevel(1, level1)
	applyLevel(2, level2)

	accepted := make(map[patchRef]map[string]struct{})
	for _, name := range order {
		c := byName[name]
		owner := c.owner.Owner()
		out.Extensions = append(out.Extensions, internalv1alpha1.Extension{
			Name:        c.ext.Name,
			Digest:      c.ext.Digest,
			Repository:  c.ext.Repository,
			Path:        c.ext.Path,
			RequestedBy: &owner,
		})
		for _, ref := range c.shared {
			out.ActiveExtensions[ref] = append(out.ActiveExtensions[ref], c.ext)
			if accepted[ref] == nil {
				accepted[ref] = make(map[string]struct{})
			}
			accepted[ref][c.ext.Name] = struct{}{}
		}
	}
	return accepted
}

// --- Kernel modules & topological moduleOrder section ---

type modClaim struct {
	name   string // original display name
	canon  string // canonical name ('-' -> '_')
	params []string
	owner  patchRef
	shared []patchRef
	level  int
}

func entryModules(e patchEntry, acceptedExts map[patchRef]map[string]struct{}) []deckhousev1alpha1.KernelModule {
	var mods []deckhousev1alpha1.KernelModule
	allowed := acceptedExts[e.Ref]
	for _, ext := range e.Extensions {
		if ext.Kind != deckhousev1alpha1.ExtensionKindSystemExtension {
			continue
		}
		if _, ok := allowed[ext.Name]; !ok {
			continue
		}
		mods = append(mods, ext.KernelModules...)
	}
	if e.Kernel != nil {
		mods = append(mods, e.Kernel.Modules...)
	}
	return mods
}

func graphHasCycle(adj map[string]map[string]struct{}) bool {
	color := make(map[string]int, len(adj))
	var dfs func(u string) bool
	dfs = func(u string) bool {
		color[u] = 1
		for v := range adj[u] {
			if color[v] == 1 {
				return true
			}
			if color[v] == 0 && dfs(v) {
				return true
			}
		}
		color[u] = 2
		return false
	}
	for u := range adj {
		if color[u] == 0 && dfs(u) {
			return true
		}
	}
	return false
}

func cloneGraph(src map[string]map[string]struct{}) map[string]map[string]struct{} {
	dst := make(map[string]map[string]struct{}, len(src))
	for u, outs := range src {
		cp := make(map[string]struct{}, len(outs))
		for v := range outs {
			cp[v] = struct{}{}
		}
		dst[u] = cp
	}
	return dst
}

func addChainEdges(adj map[string]map[string]struct{}, chain []string) {
	for i := 0; i < len(chain)-1; i++ {
		u, v := chain[i], chain[i+1]
		if u == v {
			continue
		}
		if adj[u] == nil {
			adj[u] = make(map[string]struct{})
		}
		adj[u][v] = struct{}{}
	}
}

func compileKernelModulesSection(
	out *compiledNodePatch,
	acceptedExts map[patchRef]map[string]struct{},
	level1, level2 []patchEntry,
) {
	byCanon := make(map[string]*modClaim)
	var firstSeen []string
	var level1Chains [][]string
	var level2Chains [][]string

	level1Edges := make(map[string]map[string]struct{})
	level2Edges := make(map[string]map[string]struct{})

	applyLevel := func(level int, entries []patchEntry, levelEdges map[string]map[string]struct{}, chains *[][]string) {
		for _, e := range entries {
			mods := entryModules(e, acceptedExts)
			if len(mods) == 0 {
				continue
			}

			// Validate param conflicts, capacity budget, and same-level order cycles atomically.
			var chain []string
			newModules := 0
			conflictFound := false
			for _, m := range mods {
				canon := canonicalModuleName(m.Name)
				chain = append(chain, canon)
				if cur, exists := byCanon[canon]; exists {
					if cur.level == level && !slices.Equal(cur.params, m.Params) {
						recordIssue(out, e.Ref, nodePatchIssue{
							State:   deckhousev1alpha1.RequestNodeStateConflict,
							Reason:  reasonModuleConflict,
							Message: fmt.Sprintf("kernel module %q has conflicting params with %s", m.Name, cur.owner),
						})
						conflictFound = true
						break
					}
				} else {
					newModules++
				}
			}
			if conflictFound {
				continue
			}
			if len(byCanon)+newModules > maxMergedKernelModules {
				recordIssue(out, e.Ref, nodePatchIssue{
					State:   deckhousev1alpha1.RequestNodeStateFailed,
					Reason:  "CapacityExceeded",
					Message: fmt.Sprintf("merged kernel modules would exceed limit of %d", maxMergedKernelModules),
				})
				continue
			}
			testAdj := cloneGraph(levelEdges)
			addChainEdges(testAdj, chain)
			if graphHasCycle(testAdj) {
				recordIssue(out, e.Ref, nodePatchIssue{
					State:   deckhousev1alpha1.RequestNodeStateConflict,
					Reason:  reasonModuleConflict,
					Message: "kernel module load order creates a cycle with an older request at the same level",
				})
				continue
			}

			// Commit modules and record chain.
			for _, m := range mods {
				canon := canonicalModuleName(m.Name)
				if cur, exists := byCanon[canon]; exists {
					if cur.level == level {
						cur.shared = append(cur.shared, e.Ref)
					} else {
						// Level 2 overrides params from Level 1.
						cur.name = m.Name
						cur.params = slices.Clone(m.Params)
						cur.owner = e.Ref
						cur.shared = []patchRef{e.Ref}
						cur.level = level
					}
				} else {
					byCanon[canon] = &modClaim{
						name:   m.Name,
						canon:  canon,
						params: slices.Clone(m.Params),
						owner:  e.Ref,
						shared: []patchRef{e.Ref},
						level:  level,
					}
					firstSeen = append(firstSeen, canon)
				}
			}
			addChainEdges(levelEdges, chain)
			*chains = append(*chains, chain)
		}
	}

	applyLevel(1, level1, level1Edges, &level1Chains)
	applyLevel(2, level2, level2Edges, &level2Chains)

	if len(firstSeen) == 0 {
		return
	}

	// Build final DAG with Level 2 order strictly winning over any conflicting Level 1 edge
	// (including indirect cycles such as Level 1 [a,b,c] vs Level 2 [c,a]).
	edges := cloneGraph(level2Edges)
	for _, chain := range level1Chains {
		for i := 0; i < len(chain)-1; i++ {
			u, v := chain[i], chain[i+1]
			if u == v {
				continue
			}
			trial := cloneGraph(edges)
			addChainEdges(trial, []string{u, v})
			if !graphHasCycle(trial) {
				edges = trial
			}
		}
	}

	// Stable Kahn topological sort respecting firstSeen tie-breaker.
	seenRank := make(map[string]int, len(firstSeen))
	inDeg := make(map[string]int, len(firstSeen))
	for i, c := range firstSeen {
		seenRank[c] = i
		inDeg[c] = 0
	}
	for u, outs := range edges {
		if _, ok := byCanon[u]; !ok {
			continue
		}
		for v := range outs {
			if _, ok := byCanon[v]; ok {
				inDeg[v]++
			}
		}
	}

	var ready []string
	for _, c := range firstSeen {
		if inDeg[c] == 0 {
			ready = append(ready, c)
		}
	}
	var ordered []string
	for len(ready) > 0 {
		sort.Slice(ready, func(i, j int) bool { return seenRank[ready[i]] < seenRank[ready[j]] })
		cur := ready[0]
		ready = ready[1:]
		ordered = append(ordered, cur)
		for next := range edges[cur] {
			if _, ok := byCanon[next]; !ok {
				continue
			}
			inDeg[next]--
			if inDeg[next] == 0 {
				ready = append(ready, next)
			}
		}
	}

	for _, canon := range ordered {
		c := byCanon[canon]
		km := internalv1alpha1.KernelModule{
			Name:   c.name,
			Params: c.params,
		}
		out.KernelModules = append(out.KernelModules, km)
		out.ModuleOrder = append(out.ModuleOrder, c.name)
		for _, ref := range c.shared {
			out.ActiveModules[ref] = append(out.ActiveModules[ref], deckhousev1alpha1.KernelModule{
				Name:   c.name,
				Params: slices.Clone(c.params),
			})
		}
	}
}

// --- Sysctl section (aligned with nodelet/internal/features/sysctl/controller.go) ---

var hardForbiddenSysctl = map[string]struct{}{
	"kernel.panic":                     {},
	"kernel.panic_on_oops":             {},
	"kernel.panic_on_warn":             {},
	"net.ipv4.ip_forward":              {},
	"net.core.bpf_jit_harden":          {},
	"vm.overcommit_memory":             {},
	"vm.min_free_kbytes":               {},
	"fs.aio-max-nr":                    {},
	"net.netfilter.nf_conntrack_max":   {},
	"net.nf_conntrack_max":             {},
	"kernel.modules_disabled":          {},
	"kernel.kexec_load_disabled":       {},
	"kernel.sysrq":                     {},
	"kernel.keys.root_maxkeys":         {},
	"kernel.keys.root_maxbytes":        {},
	"kernel.core_pattern":              {},
	"kernel.core_pipe_limit":           {},
	"kernel.modprobe":                  {},
	"kernel.hotplug":                   {},
	"kernel.poweroff_cmd":              {},
	"kernel.dmesg_restrict":            {},
	"kernel.kptr_restrict":             {},
	"kernel.unprivileged_bpf_disabled": {},
}

func isForbiddenSysctl(key, value string) (bool, string) {
	if !sysctlKeyPattern.MatchString(key) {
		return true, fmt.Sprintf("sysctl key %q must use dotted notation", key)
	}
	if strings.TrimSpace(value) == "" {
		return true, fmt.Sprintf("sysctl %q value must not be empty", key)
	}
	if _, bad := hardForbiddenSysctl[key]; bad {
		return true, fmt.Sprintf("sysctl %q is owned by the platform or restricted", key)
	}
	for _, prefix := range []string{"net.ipv6.", "kernel.yama.", "fs.protected_", "net.bridge.bridge-nf-call-"} {
		if strings.HasPrefix(key, prefix) {
			return true, fmt.Sprintf("sysctl %q under %q is restricted", key, prefix)
		}
	}
	if strings.HasPrefix(key, "net.ipv4.conf.") && (strings.HasSuffix(key, ".forwarding") || strings.HasSuffix(key, ".rp_filter")) {
		return true, fmt.Sprintf("sysctl %q is managed by CNI and cannot be overridden", key)
	}
	if key == "vm.max_map_count" {
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || n < 262144 {
			return true, fmt.Sprintf("vm.max_map_count=%q must be an integer >= 262144", value)
		}
	}
	return false, ""
}

type sysctlClaim struct {
	value  string
	owner  patchRef
	shared []patchRef
	level  int
}

func compileSysctlSection(out *compiledNodePatch, level1, level2 []patchEntry) {
	byKey := make(map[string]*sysctlClaim)

	applyLevel := func(level int, entries []patchEntry) {
		for _, e := range entries {
			if e.Kernel == nil || len(e.Kernel.Sysctl) == 0 {
				continue
			}
			keys := make([]string, 0, len(e.Kernel.Sysctl))
			for k := range e.Kernel.Sysctl {
				keys = append(keys, k)
			}
			sort.Strings(keys)

			for _, k := range keys {
				v := e.Kernel.Sysctl[k]
				if bad, msg := isForbiddenSysctl(k, v); bad {
					recordIssue(out, e.Ref, nodePatchIssue{
						State:   deckhousev1alpha1.RequestNodeStateFailed,
						Reason:  "ForbiddenSysctl",
						Message: msg,
					})
					continue
				}
				if cur, exists := byKey[k]; exists {
					if cur.level == level {
						if normalizeSysctlVal(cur.value) == normalizeSysctlVal(v) {
							cur.shared = append(cur.shared, e.Ref)
							continue
						}
						recordIssue(out, e.Ref, nodePatchIssue{
							State:   deckhousev1alpha1.RequestNodeStateConflict,
							Reason:  reasonConflict,
							Message: fmt.Sprintf("sysctl %q=%q conflicts with %s (%q)", k, v, cur.owner, cur.value),
						})
						continue
					}
					// Level 2 overrides Level 1 per-key.
					cur.value = v
					cur.owner = e.Ref
					cur.shared = []patchRef{e.Ref}
					cur.level = level
					continue
				}
				if len(byKey) >= maxMergedSysctlKeys {
					recordIssue(out, e.Ref, nodePatchIssue{
						State:   deckhousev1alpha1.RequestNodeStateFailed,
						Reason:  "CapacityExceeded",
						Message: fmt.Sprintf("merged sysctl keys would exceed limit of %d", maxMergedSysctlKeys),
					})
					continue
				}
				byKey[k] = &sysctlClaim{
					value:  v,
					owner:  e.Ref,
					shared: []patchRef{e.Ref},
					level:  level,
				}
			}
		}
	}

	applyLevel(1, level1)
	applyLevel(2, level2)

	for k, c := range byKey {
		out.Sysctl[k] = internalv1alpha1.SysctlValue(c.value)
		for _, ref := range c.shared {
			if out.ActiveSysctl[ref] == nil {
				out.ActiveSysctl[ref] = make(map[string]string)
			}
			out.ActiveSysctl[ref][k] = c.value
		}
	}
}

// --- ExtensionMounts section (aligned with nodelet/internal/core/config/loader.go) ---

var protectedMountRoots = []string{
	"/usr", "/opt", "/dev", "/proc", "/sys", "/run", "/boot", "/config",
	"/bin", "/sbin", "/lib", "/lib64", "/root", "/tmp",
	"/etc/kubernetes", "/etc/systemd", "/etc/ssl", "/etc/pki",
	"/etc/containerd", "/etc/cni", "/etc/ssh", "/etc/sudoers.d", "/etc/nodelet",
	"/var/lib/kubelet", "/var/lib/containerd", "/var/lib/cni",
	"/var/lib/etcd", "/var/lib/extensions", "/var/lib/nodelet", "/var/log",
	"/var/run", "/var/tmp",
}

func pathOverlap(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

func validateExtensionMountPaths(directory, bindTo string) error {
	if !strings.HasPrefix(directory, "/") || !strings.HasPrefix(bindTo, "/") {
		return fmt.Errorf("mount paths must be absolute")
	}
	if strings.Contains(directory, "..") || strings.Contains(bindTo, "..") {
		return fmt.Errorf("mount paths must not contain '..'")
	}
	cleanDir := path.Clean(directory)
	cleanBind := path.Clean(bindTo)
	if !strings.HasPrefix(cleanDir, "/var/") || cleanDir == "/var" {
		return fmt.Errorf("directory %q must be a subdirectory under /var", directory)
	}
	if cleanBind == "/" || !bindToPattern.MatchString(cleanBind) {
		return fmt.Errorf("bindTo %q must be a non-root clean path", bindTo)
	}
	if cleanBind == "/etc" || cleanBind == "/var" || cleanBind == "/var/lib" || cleanBind == "/mnt" {
		return fmt.Errorf("bindTo %q cannot target a top-level system root", bindTo)
	}
	for _, root := range protectedMountRoots {
		if pathOverlap(cleanDir, root) {
			return fmt.Errorf("directory %q conflicts with protected path %q", cleanDir, root)
		}
		if pathOverlap(cleanBind, root) {
			return fmt.Errorf("bindTo %q conflicts with protected path %q", cleanBind, root)
		}
	}
	if pathOverlap(cleanDir, cleanBind) {
		return fmt.Errorf("directory %q and bindTo %q must not overlap", cleanDir, cleanBind)
	}
	return nil
}

type mountClaim struct {
	spec   deckhousev1alpha1.ExtensionMountSpec
	owner  patchRef
	shared []patchRef
	level  int
}

func sameMountSpec(a, b deckhousev1alpha1.ExtensionMountSpec) bool {
	return a.Name == b.Name &&
		path.Clean(a.Directory) == path.Clean(b.Directory) &&
		path.Clean(a.BindTo) == path.Clean(b.BindTo) &&
		a.Mode == b.Mode
}

func compileMountsSection(
	out *compiledNodePatch,
	existing *internalv1alpha1.NodeConfig,
	level1, level2 []patchEntry,
) {
	byBind := make(map[string]*mountClaim)
	byName := make(map[string]string) // name -> cleanBindTo
	failedByName := make(map[string]patchRef)

	applyLevel := func(level int, entries []patchEntry) {
		for _, e := range entries {
			if e.Storage == nil {
				continue
			}
			for _, m := range e.Storage.Mounts {
				if err := validateExtensionMountPaths(m.Directory, m.BindTo); err != nil {
					recordIssue(out, e.Ref, nodePatchIssue{
						State:   deckhousev1alpha1.RequestNodeStateFailed,
						Reason:  "ForbiddenPath",
						Message: err.Error(),
					})
					failedByName[m.Name] = e.Ref
					continue
				}
				cleanBind := path.Clean(m.BindTo)
				if otherBind, nameTaken := byName[m.Name]; nameTaken && otherBind != cleanBind {
					other := byBind[otherBind]
					if other != nil && other.level == level {
						recordIssue(out, e.Ref, nodePatchIssue{
							State:   deckhousev1alpha1.RequestNodeStateConflict,
							Reason:  reasonConflict,
							Message: fmt.Sprintf("mount name %q conflicts with %s", m.Name, other.owner),
						})
						continue
					}
					delete(byBind, otherBind)
					delete(byName, m.Name)
				}

				if cur, exists := byBind[cleanBind]; exists {
					if cur.level == level {
						if sameMountSpec(cur.spec, m) {
							cur.shared = append(cur.shared, e.Ref)
							continue
						}
						recordIssue(out, e.Ref, nodePatchIssue{
							State:   deckhousev1alpha1.RequestNodeStateConflict,
							Reason:  reasonConflict,
							Message: fmt.Sprintf("mount bindTo %q conflicts with %s", cleanBind, cur.owner),
						})
						continue
					}
					delete(byName, cur.spec.Name)
					cur.spec = m
					cur.owner = e.Ref
					cur.shared = []patchRef{e.Ref}
					cur.level = level
					byName[m.Name] = cleanBind
					continue
				}

				byBind[cleanBind] = &mountClaim{
					spec:   m,
					owner:  e.Ref,
					shared: []patchRef{e.Ref},
					level:  level,
				}
				byName[m.Name] = cleanBind
			}
		}
	}

	applyLevel(1, level1)
	applyLevel(2, level2)

	// Index node's reported mount statuses to know which Absent tombstones are already Removed.
	statusByName := make(map[string]internalv1alpha1.MountStatus)
	if existing != nil {
		for _, ms := range existing.Status.Mounts {
			statusByName[ms.Name] = ms
		}
	}

	// Preserve Absent tombstones for removed or directory-changed mounts until node reports Removed.
	reservedBind := make(map[string]internalv1alpha1.ExtensionMount)
	reservedName := make(map[string]internalv1alpha1.ExtensionMount)
	liveExistingBind := make(map[string]bool)
	var tombstones []internalv1alpha1.ExtensionMount
	var preserved []internalv1alpha1.ExtensionMount

	if existing != nil {
		for _, old := range existing.Spec.ExtensionMounts {
			cleanOldBind := path.Clean(old.BindTo)
			desired, stillWanted := byBind[cleanOldBind]
			sameTargetAndSource := stillWanted &&
				desired.spec.Name == old.Name &&
				path.Clean(desired.spec.Directory) == path.Clean(old.Directory)
			if sameTargetAndSource && old.State == internalv1alpha1.ExtensionStatePresent {
				liveExistingBind[cleanOldBind] = true
				continue
			}
			// Keep a working Present mount intact if its current owner submitted an
			// invalid in-place edit (the edit is reported Failed, never tearing down
			// the live mount).
			if old.State == internalv1alpha1.ExtensionStatePresent && !stillWanted {
				if failedRef, failed := failedByName[old.Name]; failed &&
					old.RequestedBy.Kind == failedRef.Kind && old.RequestedBy.Name == failedRef.Name {
					if _, nameTaken := byName[old.Name]; !nameTaken {
						preserved = append(preserved, old)
						liveExistingBind[cleanOldBind] = true
						continue
					}
				}
			}

			if old.State == internalv1alpha1.ExtensionStateAbsent {
				if st, ok := statusByName[old.Name]; ok &&
					st.State == internalv1alpha1.MountStateRemoved &&
					st.ObservedGeneration >= existing.Generation &&
					existing.Status.AppliedGeneration >= existing.Generation {
					continue
				}
			}

			tomb := old
			tomb.State = internalv1alpha1.ExtensionStateAbsent
			tombstones = append(tombstones, tomb)
			reservedBind[cleanOldBind] = tomb
			reservedName[tomb.Name] = tomb
		}
	}

	result := make([]internalv1alpha1.ExtensionMount, 0, len(byBind)+len(tombstones)+len(preserved))
	result = append(result, tombstones...)
	result = append(result, preserved...)

	binds := make([]string, 0, len(byBind))
	for b := range byBind {
		binds = append(binds, b)
	}
	// Admit already-published live entries before newcomers so hitting the
	// merged capacity limit rejects the newcomer and never silently prunes a live mount.
	sort.Slice(binds, func(i, j int) bool {
		li, lj := liveExistingBind[binds[i]], liveExistingBind[binds[j]]
		if li != lj {
			return li
		}
		return binds[i] < binds[j]
	})

	for _, b := range binds {
		c := byBind[b]
		if tomb, busy := reservedBind[b]; busy {
			for _, ref := range c.shared {
				recordIssue(out, ref, nodePatchIssue{
					State:   deckhousev1alpha1.RequestNodeStateCleanupPending,
					Reason:  "CleanupPending",
					Message: fmt.Sprintf("waiting for previous mount %q on %s to unmount before binding %s", tomb.Name, b, c.spec.Directory),
				})
			}
			continue
		}
		if tomb, busy := reservedName[c.spec.Name]; busy {
			for _, ref := range c.shared {
				recordIssue(out, ref, nodePatchIssue{
					State:   deckhousev1alpha1.RequestNodeStateCleanupPending,
					Reason:  "CleanupPending",
					Message: fmt.Sprintf("waiting for previous mount %q on %s to finish cleanup", tomb.Name, tomb.BindTo),
				})
			}
			continue
		}
		if len(result) >= maxMergedExtensionMounts {
			for _, ref := range c.shared {
				recordIssue(out, ref, nodePatchIssue{
					State:   deckhousev1alpha1.RequestNodeStateFailed,
					Reason:  "CapacityExceeded",
					Message: fmt.Sprintf("merged extensionMounts (including %d pending tombstones) would exceed limit of %d", len(tombstones), maxMergedExtensionMounts),
				})
			}
			continue
		}
		result = append(result, internalv1alpha1.ExtensionMount{
			Name:        c.spec.Name,
			Directory:   path.Clean(c.spec.Directory),
			BindTo:      b,
			Mode:        c.spec.Mode,
			State:       internalv1alpha1.ExtensionStatePresent,
			RequestedBy: c.owner.Owner(),
		})
		for _, ref := range c.shared {
			out.ActiveMounts[ref] = append(out.ActiveMounts[ref], c.spec)
		}
	}

	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	if len(result) > 0 {
		out.ExtensionMounts = result
	}
}

// --- ExtensionNetwork section (preflight prefix overlap, IPv4-only & Absent tombstones) ---

type vlanKey struct {
	link string
	id   int32
}

type netClaim struct {
	spec   deckhousev1alpha1.NodeExtensionNetworkInterface
	owner  patchRef
	shared []patchRef
	level  int
}

func sameNetIface(a, b deckhousev1alpha1.NodeExtensionNetworkInterface) bool {
	if a.Name != b.Name || a.Type != b.Type || a.VLAN != b.VLAN || a.DHCP4 != b.DHCP4 {
		return false
	}
	if (a.MTU == nil) != (b.MTU == nil) || (a.MTU != nil && *a.MTU != *b.MTU) {
		return false
	}
	if !slices.Equal(a.Addresses, b.Addresses) {
		return false
	}
	if len(a.Routes) != len(b.Routes) {
		return false
	}
	for i := range a.Routes {
		if a.Routes[i].Name != b.Routes[i].Name ||
			a.Routes[i].Gateway != b.Routes[i].Gateway ||
			!uint32PtrEqual(a.Routes[i].Metric, b.Routes[i].Metric) ||
			!slices.Equal(a.Routes[i].Networks, b.Routes[i].Networks) {
			return false
		}
	}
	return true
}

func uint32PtrEqual(a, b *uint32) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func validateExtensionNetInterface(
	iface deckhousev1alpha1.NodeExtensionNetworkInterface,
	existing *internalv1alpha1.NodeConfig,
	in clusterInputs,
) error {
	if iface.Type != "VLAN" {
		return fmt.Errorf("extension network interface %q must have type VLAN", iface.Name)
	}
	if iface.VLAN.Link == "" || iface.VLAN.ID < 1 || iface.VLAN.ID > 4094 {
		return fmt.Errorf("extension network interface %q has invalid VLAN link/id", iface.Name)
	}

	var protectedPrefixes []netip.Prefix
	var apiIPs []netip.Addr
	for _, ep := range in.APIServerEndpoints {
		u, err := url.Parse(ep)
		if err != nil {
			continue
		}
		host := u.Hostname()
		if addr, err := netip.ParseAddr(host); err == nil {
			apiIPs = append(apiIPs, addr)
		} else if h, _, splitErr := net.SplitHostPort(ep); splitErr == nil {
			if addr, err := netip.ParseAddr(h); err == nil {
				apiIPs = append(apiIPs, addr)
			}
		}
	}
	for _, cidr := range in.InternalNetworkCIDRs {
		if p, err := netip.ParsePrefix(cidr); err == nil {
			protectedPrefixes = append(protectedPrefixes, p.Masked())
		}
	}

	machineNames := make(map[string]struct{})
	machineVLANs := make(map[vlanKey]string)
	if existing != nil {
		for _, mi := range existing.Spec.Network.Interfaces {
			machineNames[mi.Name] = struct{}{}
			if mi.VLAN != nil {
				machineVLANs[vlanKey{link: mi.VLAN.Link, id: mi.VLAN.ID}] = mi.Name
			}
			for _, addr := range mi.Addresses {
				if p, err := netip.ParsePrefix(addr); err == nil {
					protectedPrefixes = append(protectedPrefixes, p.Masked())
				}
			}
		}
	}

	if _, conflict := machineNames[iface.Name]; conflict {
		return fmt.Errorf("interface %q conflicts with machine interface", iface.Name)
	}
	if len(machineNames) > 0 {
		if _, parentExists := machineNames[iface.VLAN.Link]; !parentExists {
			return fmt.Errorf("interface %q references unknown parent link %q", iface.Name, iface.VLAN.Link)
		}
	}
	if owner, taken := machineVLANs[vlanKey{link: iface.VLAN.Link, id: iface.VLAN.ID}]; taken {
		return fmt.Errorf("VLAN %s.%d is already configured on machine interface %q", iface.VLAN.Link, iface.VLAN.ID, owner)
	}

	checkPrefix := func(cidr string, ipv4Only, allowDefault bool) error {
		p, err := netip.ParsePrefix(cidr)
		if err != nil {
			return fmt.Errorf("invalid CIDR %q on interface %q", cidr, iface.Name)
		}
		if ipv4Only && !p.Addr().Is4() {
			return fmt.Errorf("address %q on interface %q must be an IPv4 CIDR", cidr, iface.Name)
		}
		masked := p.Masked()
		if masked.Bits() == 0 {
			if allowDefault {
				return nil
			}
			return fmt.Errorf("default route prefix %q is forbidden on extension interface %q", cidr, iface.Name)
		}
		for _, ip := range apiIPs {
			if masked.Contains(ip) {
				return fmt.Errorf("prefix %q on interface %q overlaps API server endpoint %s", cidr, iface.Name, ip)
			}
		}
		for _, prot := range protectedPrefixes {
			if masked.Overlaps(prot) {
				return fmt.Errorf("prefix %q on interface %q overlaps protected cluster/machine prefix %s", cidr, iface.Name, prot)
			}
		}
		return nil
	}

	for _, addr := range iface.Addresses {
		if err := checkPrefix(addr, true, false); err != nil {
			return err
		}
	}
	for _, r := range iface.Routes {
		gw, err := netip.ParseAddr(r.Gateway)
		if err != nil || !gw.Is4() {
			return fmt.Errorf("route gateway %q on interface %q must be an IPv4 address", r.Gateway, iface.Name)
		}
		if len(r.Networks) > maxExtensionRouteDestinations {
			return fmt.Errorf("route on interface %q lists %d networks, at most %d are allowed", iface.Name, len(r.Networks), maxExtensionRouteDestinations)
		}
		for _, n := range r.Networks {
			if err := checkPrefix(n, true, true); err != nil {
				return err
			}
		}
	}
	return nil
}

func compileNetworkSection(
	out *compiledNodePatch,
	existing *internalv1alpha1.NodeConfig,
	in clusterInputs,
	level1, level2 []patchEntry,
) {
	byName := make(map[string]*netClaim)
	byVLAN := make(map[vlanKey]string) // (link, id) -> interface name
	failedByName := make(map[string]patchRef)

	applyLevel := func(level int, entries []patchEntry) {
		for _, e := range entries {
			for _, iface := range e.Network {
				if err := validateExtensionNetInterface(iface, existing, in); err != nil {
					recordIssue(out, e.Ref, nodePatchIssue{
						State:   deckhousev1alpha1.RequestNodeStateFailed,
						Reason:  "InvalidNetwork",
						Message: err.Error(),
					})
					failedByName[iface.Name] = e.Ref
					continue
				}
				vk := vlanKey{link: iface.VLAN.Link, id: iface.VLAN.ID}
				if otherName, taken := byVLAN[vk]; taken && otherName != iface.Name {
					other := byName[otherName]
					if other != nil && other.level == level {
						recordIssue(out, e.Ref, nodePatchIssue{
							State:   deckhousev1alpha1.RequestNodeStateConflict,
							Reason:  reasonConflict,
							Message: fmt.Sprintf("VLAN %s.%d conflicts with %s (%q)", vk.link, vk.id, other.owner, otherName),
						})
						continue
					}
					delete(byName, otherName)
					delete(byVLAN, vk)
				}

				if cur, exists := byName[iface.Name]; exists {
					if cur.level == level {
						if sameNetIface(cur.spec, iface) {
							cur.shared = append(cur.shared, e.Ref)
							continue
						}
						recordIssue(out, e.Ref, nodePatchIssue{
							State:   deckhousev1alpha1.RequestNodeStateConflict,
							Reason:  reasonConflict,
							Message: fmt.Sprintf("network interface %q conflicts with %s", iface.Name, cur.owner),
						})
						continue
					}
					delete(byVLAN, vlanKey{link: cur.spec.VLAN.Link, id: cur.spec.VLAN.ID})
					cur.spec = iface
					cur.owner = e.Ref
					cur.shared = []patchRef{e.Ref}
					cur.level = level
					byVLAN[vk] = iface.Name
					continue
				}

				byName[iface.Name] = &netClaim{
					spec:   iface,
					owner:  e.Ref,
					shared: []patchRef{e.Ref},
					level:  level,
				}
				byVLAN[vk] = iface.Name
			}
		}
	}

	applyLevel(1, level1)
	applyLevel(2, level2)

	// Index node's reported extension network interface statuses for Absent -> Removed cleanup.
	statusByName := make(map[string]internalv1alpha1.NetworkInterfaceStatus)
	if existing != nil && existing.Status.Network != nil {
		for _, ns := range existing.Status.Network.Interfaces {
			statusByName[ns.Name] = ns
		}
	}

	// Preserve Absent tombstones for removed, renamed, or re-tagged VLAN interfaces until
	// the node confirms Removed; reserve both interface name and (link, id) against live reuse.
	reservedName := make(map[string]internalv1alpha1.ExtensionNetworkInterface)
	reservedVLAN := make(map[vlanKey]internalv1alpha1.ExtensionNetworkInterface)
	liveExistingName := make(map[string]bool)
	var tombstones []internalv1alpha1.ExtensionNetworkInterface
	var preserved []internalv1alpha1.ExtensionNetworkInterface

	if existing != nil && existing.Spec.ExtensionNetwork != nil {
		for _, old := range existing.Spec.ExtensionNetwork.Interfaces {
			desired, stillWanted := byName[old.Name]
			sameVLANIdentity := stillWanted &&
				desired.spec.VLAN.Link == old.VLAN.Link &&
				desired.spec.VLAN.ID == old.VLAN.ID
			if sameVLANIdentity && old.State == internalv1alpha1.ExtensionStatePresent {
				liveExistingName[old.Name] = true
				continue
			}
			// Keep a working Present VLAN intact if its current owner submitted an
			// invalid in-place edit (reported Failed, without tearing down the VLAN).
			if old.State == internalv1alpha1.ExtensionStatePresent && !stillWanted {
				if failedRef, failed := failedByName[old.Name]; failed &&
					old.RequestedBy.Kind == failedRef.Kind && old.RequestedBy.Name == failedRef.Name {
					if _, vlanTaken := byVLAN[vlanKey{link: old.VLAN.Link, id: old.VLAN.ID}]; !vlanTaken {
						preserved = append(preserved, old)
						liveExistingName[old.Name] = true
						continue
					}
				}
			}
			if old.State == internalv1alpha1.ExtensionStateAbsent {
				if st, ok := statusByName[old.Name]; ok &&
					st.State == internalv1alpha1.NetworkInterfaceStateRemoved &&
					st.ObservedGeneration >= existing.Generation &&
					existing.Status.AppliedGeneration >= existing.Generation {
					continue
				}
			}
			tomb := old
			tomb.State = internalv1alpha1.ExtensionStateAbsent
			tombstones = append(tombstones, tomb)
			reservedName[tomb.Name] = tomb
			reservedVLAN[vlanKey{link: tomb.VLAN.Link, id: tomb.VLAN.ID}] = tomb
		}
	}

	result := make([]internalv1alpha1.ExtensionNetworkInterface, 0, len(byName)+len(tombstones)+len(preserved))
	result = append(result, tombstones...)
	result = append(result, preserved...)

	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	// Admit already-published live interfaces before newcomers so hitting the
	// 16-interface limit rejects the newcomer and never silently prunes a live VLAN.
	sort.Slice(names, func(i, j int) bool {
		li, lj := liveExistingName[names[i]], liveExistingName[names[j]]
		if li != lj {
			return li
		}
		return names[i] < names[j]
	})

	for _, name := range names {
		c := byName[name]
		if tomb, busy := reservedName[name]; busy {
			for _, ref := range c.shared {
				recordIssue(out, ref, nodePatchIssue{
					State:   deckhousev1alpha1.RequestNodeStateCleanupPending,
					Reason:  "CleanupPending",
					Message: fmt.Sprintf("waiting for previous interface %q (%s.%d) to finish teardown", tomb.Name, tomb.VLAN.Link, tomb.VLAN.ID),
				})
			}
			continue
		}
		vk := vlanKey{link: c.spec.VLAN.Link, id: c.spec.VLAN.ID}
		if tomb, busy := reservedVLAN[vk]; busy {
			for _, ref := range c.shared {
				recordIssue(out, ref, nodePatchIssue{
					State:   deckhousev1alpha1.RequestNodeStateCleanupPending,
					Reason:  "CleanupPending",
					Message: fmt.Sprintf("waiting for previous VLAN %s.%d (interface %q) to finish teardown", vk.link, vk.id, tomb.Name),
				})
			}
			continue
		}
		if len(result) >= maxMergedExtensionNetIfaces {
			for _, ref := range c.shared {
				recordIssue(out, ref, nodePatchIssue{
					State:   deckhousev1alpha1.RequestNodeStateFailed,
					Reason:  "CapacityExceeded",
					Message: fmt.Sprintf("merged extensionNetwork interfaces (including %d pending tombstones) would exceed limit of %d", len(tombstones), maxMergedExtensionNetIfaces),
				})
			}
			continue
		}

		var routes []internalv1alpha1.Route
		for _, r := range c.spec.Routes {
			var metric *uint32
			if r.Metric != nil {
				v := *r.Metric
				metric = &v
			}
			routes = append(routes, internalv1alpha1.Route{
				Name:     r.Name,
				Networks: slices.Clone(r.Networks),
				Gateway:  r.Gateway,
				Metric:   metric,
			})
		}
		var mtu *int32
		if c.spec.MTU != nil {
			v := *c.spec.MTU
			mtu = &v
		}
		result = append(result, internalv1alpha1.ExtensionNetworkInterface{
			Name: c.spec.Name,
			VLAN: internalv1alpha1.NetworkVLAN{
				ID:   c.spec.VLAN.ID,
				Link: c.spec.VLAN.Link,
			},
			MTU:         mtu,
			DHCP4:       c.spec.DHCP4,
			Addresses:   slices.Clone(c.spec.Addresses),
			Routes:      routes,
			State:       internalv1alpha1.ExtensionStatePresent,
			RequestedBy: c.owner.Owner(),
		})
		for _, ref := range c.shared {
			out.ActiveNetwork[ref] = append(out.ActiveNetwork[ref], c.spec)
		}
	}

	if len(result) > 0 {
		sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
		out.ExtensionNetwork = &internalv1alpha1.ExtensionNetwork{Interfaces: result}
	}
}

// sortStatusNodes orders RequestNodeStatus deterministically:
// Failed -> Conflict -> CleanupPending -> Pending, then by node name.
func sortStatusNodes(nodes []deckhousev1alpha1.RequestNodeStatus) {
	sort.Slice(nodes, func(i, j int) bool {
		si, sj := issueSeverity(nodes[i].State), issueSeverity(nodes[j].State)
		if si != sj {
			return si > sj
		}
		return cmp.Compare(nodes[i].Name, nodes[j].Name) < 0
	})
}
