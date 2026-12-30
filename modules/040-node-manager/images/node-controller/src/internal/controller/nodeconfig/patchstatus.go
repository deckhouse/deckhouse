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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	deckhousev1alpha1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1alpha1"
	internalv1alpha1 "github.com/deckhouse/node-controller/api/internal.deckhouse.io/v1alpha1"
	nodecommon "github.com/deckhouse/node-controller/internal/common"
)

// patchRequestStatusWithPrecondition writes status with UID and ResourceVersion JSON patch
// preconditions so a recreated or concurrently modified request is never overwritten blindly.
func patchRequestStatusWithPrecondition(ctx context.Context, c client.Client, obj client.Object, status any) error {
	ops := []map[string]any{
		{"op": "test", "path": "/metadata/uid", "value": string(obj.GetUID())},
		{"op": "test", "path": "/metadata/resourceVersion", "value": obj.GetResourceVersion()},
		{"op": "add", "path": "/status", "value": status},
	}
	patch, err := json.Marshal(ops)
	if err != nil {
		return fmt.Errorf("marshal status patch: %w", err)
	}
	if err := c.Status().Patch(ctx, obj, client.RawPatch(types.JSONPatchType, patch)); err != nil {
		return fmt.Errorf("patch status: %w", err)
	}
	return nil
}

// reconcilePatchStatuses updates statuses of all NodeGroupExtensionRequests and
// per-node NodeExtensionRequests (spec.nodeName != "") in one pass using the same
// compileNodePatches logic and cluster inputs as rendering.
func (r *Reconciler) reconcilePatchStatuses(ctx context.Context, logger logr.Logger, p *pass) error {
	ngers := &deckhousev1alpha1.NodeGroupExtensionRequestList{}
	if err := r.Client.List(ctx, ngers); err != nil {
		return fmt.Errorf("list NodeGroupExtensionRequests for status: %w", err)
	}
	ners := &deckhousev1alpha1.NodeExtensionRequestList{}
	if err := r.Client.List(ctx, ners); err != nil {
		return fmt.Errorf("list NodeExtensionRequests for patch status: %w", err)
	}

	var perNodeNERs []*deckhousev1alpha1.NodeExtensionRequest
	for i := range ners.Items {
		if ners.Items[i].Spec.IsPerNode() {
			perNodeNERs = append(perNodeNERs, &ners.Items[i])
		}
	}
	if len(ngers.Items) == 0 && len(perNodeNERs) == 0 {
		return nil
	}

	ngList := &v1.NodeGroupList{}
	if err := r.Client.List(ctx, ngList); err != nil {
		return fmt.Errorf("list NodeGroups for patch status: %w", err)
	}
	ngByName := make(map[string]*v1.NodeGroup, len(ngList.Items))
	var immutableGroups, mutableGroups []string
	for i := range ngList.Items {
		ng := &ngList.Items[i]
		ngByName[ng.Name] = ng
		if IsMutable(ng) {
			mutableGroups = append(mutableGroups, ng.Name)
		} else {
			immutableGroups = append(immutableGroups, ng.Name)
		}
	}
	slices.Sort(immutableGroups)
	slices.Sort(mutableGroups)

	nodes := &corev1.NodeList{}
	if err := r.Client.List(ctx, nodes); err != nil {
		return fmt.Errorf("list Nodes for patch status: %w", err)
	}
	nodeByName := make(map[string]*corev1.Node, len(nodes.Items))
	for i := range nodes.Items {
		nodeByName[nodes.Items[i].Name] = &nodes.Items[i]
	}

	f, err := r.readFleet(ctx, p)
	if err != nil {
		return fmt.Errorf("read fleet for patch statuses: %w", err)
	}

	// Share the same cluster inputs as rendering so preflight network/platform
	// verdicts agree 1:1 between render and status.
	in := clusterInputs{
		RawNGERs: slices.Clone(ngers.Items),
		RawNERs:  slices.Clone(ners.Items),
	}
	var readErrs []error
	if eps, epErr := r.sources.readAPIServerEndpoints(ctx); epErr != nil {
		readErrs = append(readErrs, fmt.Errorf("read API server endpoints for patch status: %w", epErr))
	} else {
		in.APIServerEndpoints = eps
	}
	if cidrs, cidrErr := r.sources.readInternalNetworkCIDRs(ctx); cidrErr != nil {
		readErrs = append(readErrs, fmt.Errorf("read internalNetworkCIDRs for patch status: %w", cidrErr))
	} else {
		in.InternalNetworkCIDRs = cidrs
	}
	var platformPkgs []internalv1alpha1.Extension
	needsPlatform := len(mutableGroups) > 0 && (slices.ContainsFunc(ngers.Items, func(g deckhousev1alpha1.NodeGroupExtensionRequest) bool {
		return hasPackageExtensions(g.Spec.Extensions)
	}) || slices.ContainsFunc(perNodeNERs, func(n *deckhousev1alpha1.NodeExtensionRequest) bool {
		return hasPackageExtensions(n.Spec.Extensions)
	}))
	if needsPlatform {
		pkgs, pErr := r.platformPackages(ctx)
		if pErr != nil {
			readErrs = append(readErrs, pErr)
		} else {
			platformPkgs = pkgs
		}
	}

	// Read Engine platform sysext digests per group so status budgets the exact
	// same platform artifact count as rendering (maxMergedExtensions = 128).
	sysextDigestsByGroup := make(map[string]map[string]string, len(immutableGroups))
	needsSysexts := len(immutableGroups) > 0 && (slices.ContainsFunc(ngers.Items, func(g deckhousev1alpha1.NodeGroupExtensionRequest) bool {
		return hasSystemExtensions(g.Spec.Extensions)
	}) || slices.ContainsFunc(perNodeNERs, func(n *deckhousev1alpha1.NodeExtensionRequest) bool {
		return hasSystemExtensions(n.Spec.Extensions)
	}))
	if needsSysexts {
		var (
			imagesRead bool
			images     map[string]map[string]string
		)
		for _, ngName := range immutableGroups {
			ng := ngByName[ngName]
			version, vErr := r.kubernetesVersion(ctx, ng, p)
			if vErr != nil {
				readErrs = append(readErrs, fmt.Errorf("read Kubernetes version for group %s in patch status: %w", ngName, vErr))
				continue
			}
			if p != nil {
				if cached, ok := p.inputs[version]; ok && cached.err == nil {
					sysextDigestsByGroup[ngName] = cached.inputs.SysextDigests
					continue
				}
			}
			if !imagesRead {
				var imgErr error
				images, imgErr = r.sources.readImagesDigests(ctx)
				if imgErr != nil {
					readErrs = append(readErrs, fmt.Errorf("read images digests for patch status: %w", imgErr))
					break
				}
				imagesRead = true
			}
			digests, dErr := sysextDigests(images, version)
			if dErr != nil {
				readErrs = append(readErrs, fmt.Errorf("read sysext digests for group %s (%s) in patch status: %w", ngName, version, dErr))
				continue
			}
			sysextDigestsByGroup[ngName] = digests
		}
	}
	if len(readErrs) > 0 {
		return errors.Join(readErrs...)
	}

	// Settle legacy conflicts globally so PatchV1 compilation sees the same legacy verdict.
	in.NodeExtensions, in.NodeExtensionConflicts = settleNERs(ners.Items, platformPkgs)

	// Compile per node once so every NGER and per-node NER sees the exact same verdict.
	compiledByNode := make(map[string]compiledNodePatch, len(nodes.Items))
	for i := range nodes.Items {
		node := &nodes.Items[i]
		ngName := node.Labels[nodecommon.NodeGroupLabel]
		ng := ngByName[ngName]
		if ng == nil {
			continue
		}
		var pkgs []internalv1alpha1.Extension
		nodeIn := in
		if IsMutable(ng) {
			pkgs = platformPkgs
		} else {
			nodeIn.SysextDigests = sysextDigestsByGroup[ngName]
		}
		compiledByNode[node.Name] = compileNodePatches(ng, node, f.configs[node.Name], nodeIn, pkgs)
	}

	var writeErrs []error
	for i := range ngers.Items {
		nger := &ngers.Items[i]
		if err := r.updateNGERStatus(ctx, nger, immutableGroups, mutableGroups, nodes.Items, f, compiledByNode); err != nil {
			logger.Error(err, "cannot update NodeGroupExtensionRequest status", "request", nger.Name)
			writeErrs = append(writeErrs, err)
		}
	}

	for _, ner := range perNodeNERs {
		if err := r.updatePerNodeNERStatus(ctx, ner, nodeByName, ngByName, f, compiledByNode); err != nil {
			logger.Error(err, "cannot update per-node NodeExtensionRequest status", "request", ner.Name)
			writeErrs = append(writeErrs, err)
		}
	}

	return errors.Join(writeErrs...)
}

func hasEngineOnlySections(exts []deckhousev1alpha1.NodeExtension, kernel *deckhousev1alpha1.ExtensionKernel, storage *deckhousev1alpha1.ExtensionStorage, hasNet bool) bool {
	if kernel != nil && (len(kernel.Modules) > 0 || len(kernel.Sysctl) > 0) {
		return true
	}
	if storage != nil && len(storage.Mounts) > 0 {
		return true
	}
	if hasNet {
		return true
	}
	for _, ext := range exts {
		if ext.Kind == deckhousev1alpha1.ExtensionKindSystemExtension {
			return true
		}
	}
	return false
}

func hasPackageExtensions(exts []deckhousev1alpha1.NodeExtension) bool {
	for _, ext := range exts {
		if ext.Kind == deckhousev1alpha1.ExtensionKindPackage {
			return true
		}
	}
	return false
}

func (r *Reconciler) updateNGERStatus(
	ctx context.Context,
	nger *deckhousev1alpha1.NodeGroupExtensionRequest,
	immutableGroups, mutableGroups []string,
	nodes []corev1.Node,
	f fleet,
	compiledByNode map[string]compiledNodePatch,
) error {
	ref := patchRef{Kind: internalv1alpha1.ObjectOwnerKindNodeGroupExtensionRequest, Name: nger.Name}
	hasEngine := hasEngineOnlySections(nger.Spec.Extensions, nger.Spec.Kernel, nger.Spec.Storage, nger.Spec.Network != nil && len(nger.Spec.Network.Interfaces) > 0)
	hasPkg := hasPackageExtensions(nger.Spec.Extensions)

	var matchedGroups []string
	var selectedAll []string
	for _, g := range immutableGroups {
		if matchesNodeGroup(nger.Spec.NodeGroups, g) {
			selectedAll = append(selectedAll, g)
			if hasEngine {
				matchedGroups = append(matchedGroups, g)
			}
		}
	}
	for _, g := range mutableGroups {
		if matchesNodeGroup(nger.Spec.NodeGroups, g) {
			selectedAll = append(selectedAll, g)
			if hasPkg {
				matchedGroups = append(matchedGroups, g)
			}
		}
	}
	slices.Sort(matchedGroups)

	var matchedNodes []string
	for i := range nodes {
		g := nodes[i].Labels[nodecommon.NodeGroupLabel]
		if slices.Contains(matchedGroups, g) {
			matchedNodes = append(matchedNodes, nodes[i].Name)
		}
	}
	slices.Sort(matchedNodes)

	// "*" means "wherever it works", so having nowhere to go is not a fault; named groups
	// that support nothing of the request are.
	var refused nodePatchIssue
	if !slices.Contains(nger.Spec.NodeGroups, "*") && len(selectedAll) > 0 && len(matchedGroups) == 0 {
		refused = notDeliverableIssue()
	} else if len(matchedNodes) == 0 {
		refused = invalidNGERIssue(nger.Spec)
	}
	summary := evaluatePatchFleet(ref, matchedNodes, f, compiledByNode)

	desired := nger.Status.DeepCopy()
	desired.ObservedGeneration = nger.Generation
	desired.MatchedNodeGroups = matchedGroups
	desired.MatchedNodes = int32(len(matchedNodes))
	desired.AppliedNodes = summary.applied
	desired.FailedNodes = summary.failed
	desired.PendingNodes = summary.pending
	desired.Nodes = summary.nodes

	accepted, ready := buildPatchConditions(nger.Generation, refused, "", summary, len(matchedNodes))
	meta.SetStatusCondition(&desired.Conditions, accepted)
	meta.SetStatusCondition(&desired.Conditions, ready)
	desired.Phase = requestPhase(accepted, ready)

	if apiequality.Semantic.DeepEqual(&nger.Status, desired) {
		return nil
	}
	return patchRequestStatusWithPrecondition(ctx, r.Client, nger, desired)
}

func (r *Reconciler) updatePerNodeNERStatus(
	ctx context.Context,
	ner *deckhousev1alpha1.NodeExtensionRequest,
	nodeByName map[string]*corev1.Node,
	ngByName map[string]*v1.NodeGroup,
	f fleet,
	compiledByNode map[string]compiledNodePatch,
) error {
	ref := patchRef{Kind: internalv1alpha1.ObjectOwnerKindNodeExtensionRequest, Name: ner.Name}
	hasEngine := hasEngineOnlySections(ner.Spec.Extensions, ner.Spec.Kernel, ner.Spec.Storage, ner.Spec.Network != nil && len(ner.Spec.Network.Interfaces) > 0)
	hasPkg := hasPackageExtensions(ner.Spec.Extensions)

	var matchedGroups []string
	var matchedNodes []string
	var refused nodePatchIssue
	missingTargetNode := ""

	if node, exists := nodeByName[ner.Spec.NodeName]; exists {
		ngName := node.Labels[nodecommon.NodeGroupLabel]
		if ng := ngByName[ngName]; ng != nil {
			deliverableOnNode := (!IsMutable(ng) && hasEngine) || (IsMutable(ng) && hasPkg)
			if deliverableOnNode {
				matchedGroups = []string{ngName}
				matchedNodes = []string{node.Name}
			} else {
				refused = notDeliverableIssue()
			}
		} else {
			missingTargetNode = ner.Spec.NodeName
		}
	} else {
		missingTargetNode = ner.Spec.NodeName
	}

	summary := evaluatePatchFleet(ref, matchedNodes, f, compiledByNode)
	if missingTargetNode != "" {
		summary.pending = 1
		summary.nodes = []deckhousev1alpha1.RequestNodeStatus{{
			Name:    missingTargetNode,
			State:   deckhousev1alpha1.RequestNodeStatePending,
			Message: fmt.Sprintf("target node %q does not exist or has no NodeGroup yet", missingTargetNode),
		}}
	}

	desired := ner.Status.DeepCopy()
	desired.ObservedGeneration = ner.Generation
	desired.MatchedNodeGroups = matchedGroups
	desired.MatchedNodes = int32(len(matchedNodes))
	desired.AppliedNodes = summary.applied
	desired.FailedNodes = summary.failed
	desired.PendingNodes = summary.pending
	desired.Nodes = summary.nodes

	accepted, ready := buildPatchConditions(ner.Generation, refused, missingTargetNode, summary, len(matchedNodes))
	meta.SetStatusCondition(&desired.Conditions, accepted)
	meta.SetStatusCondition(&desired.Conditions, ready)
	desired.Phase = requestPhase(accepted, ready)

	if apiequality.Semantic.DeepEqual(&ner.Status, desired) {
		return nil
	}
	return patchRequestStatusWithPrecondition(ctx, r.Client, ner, desired)
}

type patchFleetSummary struct {
	applied        int32
	failed         int32
	pending        int32
	conflictCount  int32
	nodes          []deckhousev1alpha1.RequestNodeStatus
	failedDetails  map[string]string
	pendingDetails []deckhousev1alpha1.RequestNodeStatus
}

func evaluatePatchFleet(
	ref patchRef,
	matchedNodes []string,
	f fleet,
	compiledByNode map[string]compiledNodePatch,
) patchFleetSummary {
	res := patchFleetSummary{
		failedDetails: make(map[string]string),
	}
	var allUnapplied []deckhousev1alpha1.RequestNodeStatus

	for _, nodeName := range matchedNodes {
		compiled := compiledByNode[nodeName]
		nc := f.configs[nodeName]

		if issue, hasIssue := compiled.Issues[ref]; hasIssue {
			st := deckhousev1alpha1.RequestNodeStatus{
				Name:    nodeName,
				State:   issue.State,
				Message: nodecommon.Truncate(issue.Message, maxConditionMessage),
			}
			allUnapplied = append(allUnapplied, st)
			switch issue.State {
			case deckhousev1alpha1.RequestNodeStateFailed:
				res.failed++
				res.failedDetails[nodeName] = issue.Message
			case deckhousev1alpha1.RequestNodeStateConflict:
				res.failed++
				res.conflictCount++
				res.failedDetails[nodeName] = issue.Message
			default:
				res.pending++
				res.pendingDetails = append(res.pendingDetails, st)
			}
			continue
		}

		if nc == nil {
			st := deckhousev1alpha1.RequestNodeStatus{
				Name:    nodeName,
				State:   deckhousev1alpha1.RequestNodeStatePending,
				Message: "the node has no NodeConfig yet",
			}
			res.pending++
			allUnapplied = append(allUnapplied, st)
			res.pendingDetails = append(res.pendingDetails, st)
			continue
		}

		verdict := evaluateNodePatchState(ref, nc, f, compiled)
		switch verdict.state {
		case "Applied":
			res.applied++
		case string(deckhousev1alpha1.RequestNodeStateFailed):
			res.failed++
			res.failedDetails[nodeName] = verdict.message
			allUnapplied = append(allUnapplied, deckhousev1alpha1.RequestNodeStatus{
				Name:    nodeName,
				State:   deckhousev1alpha1.RequestNodeStateFailed,
				Message: nodecommon.Truncate(verdict.message, maxConditionMessage),
			})
		case string(deckhousev1alpha1.RequestNodeStateCleanupPending):
			res.pending++
			st := deckhousev1alpha1.RequestNodeStatus{
				Name:    nodeName,
				State:   deckhousev1alpha1.RequestNodeStateCleanupPending,
				Message: nodecommon.Truncate(verdict.message, maxConditionMessage),
			}
			allUnapplied = append(allUnapplied, st)
			res.pendingDetails = append(res.pendingDetails, st)
		default:
			res.pending++
			st := deckhousev1alpha1.RequestNodeStatus{
				Name:    nodeName,
				State:   deckhousev1alpha1.RequestNodeStatePending,
				Message: nodecommon.Truncate(verdict.message, maxConditionMessage),
			}
			allUnapplied = append(allUnapplied, st)
			res.pendingDetails = append(res.pendingDetails, st)
		}
	}

	sortStatusNodes(allUnapplied)
	if len(allUnapplied) > deckhousev1alpha1.MaxStatusNodes {
		allUnapplied = allUnapplied[:deckhousev1alpha1.MaxStatusNodes]
	}
	res.nodes = allUnapplied
	return res
}

type nodeVerdict struct {
	state   string // "Applied", "Failed", "CleanupPending", "Pending"
	message string
}

// specCarriesActivePatch verifies that nc.Spec actually holds the compiled values
// for ref (e.g. a rollout slot hold leaves nc.Spec on an older value even when
// the old generation is Applied).
func specCarriesActivePatch(ref patchRef, nc *internalv1alpha1.NodeConfig, compiled compiledNodePatch) (bool, string) {
	if len(compiled.ActiveExtensions[ref]) > 0 {
		byName := make(map[string]internalv1alpha1.Extension, len(nc.Spec.Extensions))
		for _, e := range nc.Spec.Extensions {
			byName[e.Name] = e
		}
		for _, want := range compiled.ActiveExtensions[ref] {
			got, ok := byName[want.Name]
			if !ok || got.Digest != want.Digest || got.Repository != want.Repository || got.Path != want.Path {
				return false, fmt.Sprintf("NodeConfig spec does not yet include extension %q (%s)", want.Name, want.Digest)
			}
		}
	}

	if len(compiled.ActiveModules[ref]) > 0 {
		byCanon := make(map[string]internalv1alpha1.KernelModule, len(nc.Spec.Kernel.Modules))
		for _, m := range nc.Spec.Kernel.Modules {
			byCanon[canonicalModuleName(m.Name)] = m
		}
		for _, want := range compiled.ActiveModules[ref] {
			got, ok := byCanon[canonicalModuleName(want.Name)]
			if !ok || !slices.Equal(got.Params, want.Params) {
				return false, fmt.Sprintf("NodeConfig spec does not yet include kernel module %q with requested params", want.Name)
			}
		}
		if len(compiled.ModuleOrder) > 0 && !slices.Equal(nc.Spec.Kernel.ModuleOrder, compiled.ModuleOrder) {
			return false, "NodeConfig spec does not yet include updated kernel.moduleOrder"
		}
	}

	for key, wantVal := range compiled.ActiveSysctl[ref] {
		gotVal, ok := nc.Spec.Kernel.Sysctl[key]
		if !ok || normalizeSysctlVal(string(gotVal)) != normalizeSysctlVal(wantVal) {
			return false, fmt.Sprintf("NodeConfig spec does not yet include sysctl %q=%q", key, wantVal)
		}
	}

	if len(compiled.ActiveMounts[ref]) > 0 {
		byName := make(map[string]internalv1alpha1.ExtensionMount, len(nc.Spec.ExtensionMounts))
		for _, m := range nc.Spec.ExtensionMounts {
			byName[m.Name] = m
		}
		for _, want := range compiled.ActiveMounts[ref] {
			got, ok := byName[want.Name]
			if !ok ||
				got.State != internalv1alpha1.ExtensionStatePresent ||
				path.Clean(got.Directory) != path.Clean(want.Directory) ||
				path.Clean(got.BindTo) != path.Clean(want.BindTo) ||
				got.Mode != want.Mode {
				return false, fmt.Sprintf("NodeConfig spec does not yet include extension mount %q", want.Name)
			}
		}
	}

	if len(compiled.ActiveNetwork[ref]) > 0 {
		byName := make(map[string]internalv1alpha1.ExtensionNetworkInterface)
		if nc.Spec.ExtensionNetwork != nil {
			for _, iface := range nc.Spec.ExtensionNetwork.Interfaces {
				byName[iface.Name] = iface
			}
		}
		for _, want := range compiled.ActiveNetwork[ref] {
			got, ok := byName[want.Name]
			if !ok ||
				got.State != internalv1alpha1.ExtensionStatePresent ||
				got.VLAN.Link != want.VLAN.Link ||
				got.VLAN.ID != want.VLAN.ID ||
				got.DHCP4 != want.DHCP4 ||
				!mtuEqual(got.MTU, want.MTU) ||
				!slices.Equal(got.Addresses, want.Addresses) ||
				!extensionRoutesEqual(got.Routes, want.Routes) {
				return false, fmt.Sprintf("NodeConfig spec does not yet include network interface %q", want.Name)
			}
		}
	}

	return true, ""
}

func mtuEqual(a, b *int32) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func extensionRoutesEqual(got []internalv1alpha1.Route, want []deckhousev1alpha1.ExtensionRoute) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i].Name != want[i].Name ||
			got[i].Gateway != want[i].Gateway ||
			!uint32PtrEqual(got[i].Metric, want[i].Metric) ||
			!slices.Equal(got[i].Networks, want[i].Networks) {
			return false
		}
	}
	return true
}

// specCarriesCompiledOutput verifies that nc.Spec matches the winning compiled
// output for the node (used when a Level-1 NGER is completely shadowed by Level-2).
func specCarriesCompiledOutput(nc *internalv1alpha1.NodeConfig, compiled compiledNodePatch) bool {
	if len(compiled.Extensions) > 0 {
		byName := make(map[string]internalv1alpha1.Extension, len(nc.Spec.Extensions))
		for _, e := range nc.Spec.Extensions {
			byName[e.Name] = e
		}
		for _, want := range compiled.Extensions {
			got, ok := byName[want.Name]
			if !ok || got.Digest != want.Digest || got.Repository != want.Repository || got.Path != want.Path {
				return false
			}
		}
	}
	if len(compiled.KernelModules) > 0 {
		byCanon := make(map[string]internalv1alpha1.KernelModule, len(nc.Spec.Kernel.Modules))
		for _, m := range nc.Spec.Kernel.Modules {
			byCanon[canonicalModuleName(m.Name)] = m
		}
		for _, want := range compiled.KernelModules {
			got, ok := byCanon[canonicalModuleName(want.Name)]
			if !ok || !slices.Equal(got.Params, want.Params) {
				return false
			}
		}
	}
	for k, want := range compiled.Sysctl {
		if got, ok := nc.Spec.Kernel.Sysctl[k]; !ok || normalizeSysctlVal(string(got)) != normalizeSysctlVal(string(want)) {
			return false
		}
	}
	if len(compiled.ModuleOrder) > 0 && !slices.Equal(nc.Spec.Kernel.ModuleOrder, compiled.ModuleOrder) {
		return false
	}
	if len(compiled.ExtensionMounts) > 0 && !apiequality.Semantic.DeepEqual(nc.Spec.ExtensionMounts, compiled.ExtensionMounts) {
		return false
	}
	if compiled.ExtensionNetwork != nil && !apiequality.Semantic.DeepEqual(nc.Spec.ExtensionNetwork, compiled.ExtensionNetwork) {
		return false
	}
	return true
}

func hasSystemExtensions(exts []deckhousev1alpha1.NodeExtension) bool {
	for _, e := range exts {
		if e.Kind == deckhousev1alpha1.ExtensionKindSystemExtension {
			return true
		}
	}
	return false
}

func evaluateNodePatchState(
	ref patchRef,
	nc *internalv1alpha1.NodeConfig,
	f fleet,
	compiled compiledNodePatch,
) nodeVerdict {
	if refusal, refused := nodeRefusal(nc, f.approvals[nc.Name]); refused {
		return nodeVerdict{state: string(deckhousev1alpha1.RequestNodeStateFailed), message: refusal}
	}

	// Verify that nc.Spec actually carries this request's compiled desired state before
	// checking NodeConfig.Status; prevents mistaking an old applied generation for convergence.
	if carries, why := specCarriesActivePatch(ref, nc, compiled); !carries {
		return nodeVerdict{
			state:   string(deckhousev1alpha1.RequestNodeStatePending),
			message: patchPendingReason(f, nc, why),
		}
	}

	// If every key of this Level-1 NGER was legitimately overridden by a Level-2 NER on this node,
	// ensure the winning overriding spec is published and converged before marking Applied.
	if compiled.Shadowed[ref] {
		if !specCarriesCompiledOutput(nc, compiled) || !applied(nc) {
			return nodeVerdict{
				state:   string(deckhousev1alpha1.RequestNodeStatePending),
				message: patchPendingReason(f, nc, "overridden by per-node NodeExtensionRequest; waiting for node convergence"),
			}
		}
		extStatusByName := make(map[string]internalv1alpha1.ExtensionStatus, len(nc.Status.Extensions))
		for _, s := range nc.Status.Extensions {
			extStatusByName[s.Name] = s
		}
		for _, want := range compiled.Extensions {
			got, ok := extStatusByName[want.Name]
			if !ok || got.Digest != want.Digest || got.State != extensionStateReady {
				return nodeVerdict{
					state:   string(deckhousev1alpha1.RequestNodeStatePending),
					message: patchPendingReason(f, nc, fmt.Sprintf("overridden by per-node NodeExtensionRequest; waiting for extension %q convergence", want.Name)),
				}
			}
		}
		return nodeVerdict{state: "Applied"}
	}

	extByName := make(map[string]internalv1alpha1.ExtensionStatus, len(nc.Status.Extensions))
	for _, s := range nc.Status.Extensions {
		extByName[s.Name] = s
	}
	for _, want := range compiled.ActiveExtensions[ref] {
		got, ok := extByName[want.Name]
		if !ok || got.Digest != want.Digest {
			return nodeVerdict{
				state:   string(deckhousev1alpha1.RequestNodeStatePending),
				message: patchPendingReason(f, nc, fmt.Sprintf("waiting for extension %q (%s)", want.Name, want.Digest)),
			}
		}
		if got.State == extensionStateFailed {
			return nodeVerdict{
				state:   string(deckhousev1alpha1.RequestNodeStateFailed),
				message: fmt.Sprintf("extension %q failed: %s", want.Name, got.Message),
			}
		}
		if got.State != extensionStateReady {
			return nodeVerdict{
				state:   string(deckhousev1alpha1.RequestNodeStatePending),
				message: patchPendingReason(f, nc, fmt.Sprintf("extension %q is %s", want.Name, got.State)),
			}
		}
	}

	modByCanon := make(map[string]internalv1alpha1.KernelModuleStatus, len(nc.Status.KernelModules))
	for _, m := range nc.Status.KernelModules {
		modByCanon[canonicalModuleName(m.Name)] = m
	}
	for _, want := range compiled.ActiveModules[ref] {
		canon := canonicalModuleName(want.Name)
		got, ok := modByCanon[canon]
		if !ok || got.ObservedGeneration < nc.Generation {
			return nodeVerdict{
				state:   string(deckhousev1alpha1.RequestNodeStatePending),
				message: patchPendingReason(f, nc, fmt.Sprintf("waiting for kernel module %q at generation %d", canon, nc.Generation)),
			}
		}
		if !got.Loaded {
			return nodeVerdict{
				state:   string(deckhousev1alpha1.RequestNodeStateFailed),
				message: fmt.Sprintf("kernel module %q failed: %s", got.Name, cmp.Or(got.Message, "not loaded")),
			}
		}
	}

	sysctlByName := make(map[string]internalv1alpha1.SysctlStatus, len(nc.Status.Sysctl))
	for _, s := range nc.Status.Sysctl {
		sysctlByName[s.Name] = s
	}
	for key := range compiled.ActiveSysctl[ref] {
		got, ok := sysctlByName[key]
		if !ok || got.ObservedGeneration < nc.Generation {
			return nodeVerdict{
				state:   string(deckhousev1alpha1.RequestNodeStatePending),
				message: patchPendingReason(f, nc, fmt.Sprintf("waiting for sysctl %q at generation %d", key, nc.Generation)),
			}
		}
		if !got.Applied {
			return nodeVerdict{
				state:   string(deckhousev1alpha1.RequestNodeStateFailed),
				message: fmt.Sprintf("sysctl %q failed (%s): %s", key, cmp.Or(got.Reason, "ReconcileFailed"), got.Message),
			}
		}
	}

	mountByName := make(map[string]internalv1alpha1.MountStatus, len(nc.Status.Mounts))
	for _, m := range nc.Status.Mounts {
		mountByName[m.Name] = m
	}
	for _, want := range compiled.ActiveMounts[ref] {
		got, ok := mountByName[want.Name]
		if !ok || got.ObservedGeneration < nc.Generation {
			return nodeVerdict{
				state:   string(deckhousev1alpha1.RequestNodeStatePending),
				message: patchPendingReason(f, nc, fmt.Sprintf("waiting for mount %q at generation %d", want.Name, nc.Generation)),
			}
		}
		switch got.State {
		case internalv1alpha1.MountStateMounted:
			// ok
		case internalv1alpha1.MountStateFailed:
			return nodeVerdict{
				state:   string(deckhousev1alpha1.RequestNodeStateFailed),
				message: fmt.Sprintf("mount %q failed (%s): %s", want.Name, cmp.Or(got.Reason, "ReconcileFailed"), got.Message),
			}
		case internalv1alpha1.MountStatePending:
			if got.Reason == "CleanupPending" {
				return nodeVerdict{
					state:   string(deckhousev1alpha1.RequestNodeStateCleanupPending),
					message: cmp.Or(got.Message, fmt.Sprintf("mount %q waiting for cleanup", want.Name)),
				}
			}
			return nodeVerdict{
				state:   string(deckhousev1alpha1.RequestNodeStatePending),
				message: patchPendingReason(f, nc, cmp.Or(got.Message, fmt.Sprintf("mount %q is Pending", want.Name))),
			}
		default:
			return nodeVerdict{
				state:   string(deckhousev1alpha1.RequestNodeStatePending),
				message: patchPendingReason(f, nc, fmt.Sprintf("mount %q is %s", want.Name, got.State)),
			}
		}
	}

	netByName := make(map[string]internalv1alpha1.NetworkInterfaceStatus)
	if nc.Status.Network != nil {
		for _, iface := range nc.Status.Network.Interfaces {
			netByName[iface.Name] = iface
		}
	}
	for _, want := range compiled.ActiveNetwork[ref] {
		got, ok := netByName[want.Name]
		if !ok || got.ObservedGeneration < nc.Generation {
			return nodeVerdict{
				state:   string(deckhousev1alpha1.RequestNodeStatePending),
				message: patchPendingReason(f, nc, fmt.Sprintf("waiting for network interface %q at generation %d", want.Name, nc.Generation)),
			}
		}
		switch got.State {
		case internalv1alpha1.NetworkInterfaceStateConfigured:
			// ok
		case internalv1alpha1.NetworkInterfaceStateFailed:
			return nodeVerdict{
				state:   string(deckhousev1alpha1.RequestNodeStateFailed),
				message: fmt.Sprintf("network interface %q failed (%s): %s", want.Name, cmp.Or(got.Reason, "ReconcileFailed"), got.Message),
			}
		default:
			return nodeVerdict{
				state:   string(deckhousev1alpha1.RequestNodeStatePending),
				message: patchPendingReason(f, nc, cmp.Or(got.Message, fmt.Sprintf("network interface %q is %s", want.Name, got.State))),
			}
		}
	}

	// Honest generation + ConfigurationApplied=True ack gate.
	if !applied(nc) {
		return nodeVerdict{
			state:   string(deckhousev1alpha1.RequestNodeStatePending),
			message: patchPendingReason(f, nc, fmt.Sprintf("waiting for NodeConfig generation %d to be applied (appliedGeneration=%d)", nc.Generation, nc.Status.AppliedGeneration)),
		}
	}

	return nodeVerdict{state: "Applied"}
}

func patchPendingReason(f fleet, nc *internalv1alpha1.NodeConfig, fallback string) string {
	if disruptionRequested(nc) {
		base := approvalWait(f.approvals[nc.Name])
		if cond := meta.FindStatusCondition(nc.Status.Conditions, internalv1alpha1.NodeConfigConditionTypeDisruptionApproved); cond != nil && cond.Message != "" {
			return base + " (" + cond.Message + ")"
		}
		return base
	}
	if budget, ok := f.rollouts[nc.Labels[nodecommon.NodeGroupLabel]]; ok && !budget.hasSlot(nc.Name) {
		return "waiting for a rollout slot held by node(s) " + strings.Join(budget.holders(), ", ")
	}
	return fallback
}

func notDeliverableIssue() nodePatchIssue {
	return nodePatchIssue{Reason: reasonNotDeliverable, Message: "none of the selected NodeGroups supports the requested patch sections"}
}

func invalidNGERIssue(spec deckhousev1alpha1.NodeGroupExtensionRequestSpec) nodePatchIssue {
	type digestKey struct {
		kind   deckhousev1alpha1.ExtensionKind
		digest string
	}

	byDigest := make(map[digestKey]string)

	for _, ext := range spec.Extensions {
		if issue := extensionIssue(ext); issue.Reason != "" {
			return issue
		}

		key := digestKey{kind: ext.Kind, digest: ext.Digest}
		if name, taken := byDigest[key]; taken && name != ext.Name {
			return nodePatchIssue{
				Reason:  reasonConflict,
				Message: fmt.Sprintf("extension digest %s is already used by extension %q", ext.Digest, name),
			}
		}

		byDigest[key] = ext.Name
	}

	if spec.Kernel != nil {
		for _, k := range slices.Sorted(maps.Keys(spec.Kernel.Sysctl)) {
			if bad, msg := isForbiddenSysctl(k, spec.Kernel.Sysctl[k]); bad {
				return nodePatchIssue{Reason: "ForbiddenSysctl", Message: msg}
			}
		}

		if len(spec.Kernel.Sysctl) > maxMergedSysctlKeys {
			return nodePatchIssue{
				Reason:  "CapacityExceeded",
				Message: fmt.Sprintf("merged sysctl keys would exceed limit of %d", maxMergedSysctlKeys),
			}
		}
	}

	if spec.Storage != nil {
		byBind := make(map[string]deckhousev1alpha1.ExtensionMountSpec)

		for _, m := range spec.Storage.Mounts {
			if err := validateExtensionMountPaths(m.Directory, m.BindTo); err != nil {
				return nodePatchIssue{Reason: "ForbiddenPath", Message: err.Error()}
			}

			cleanBind := path.Clean(m.BindTo)
			if other, exists := byBind[cleanBind]; exists && !sameMountSpec(other, m) {
				return nodePatchIssue{
					Reason:  reasonConflict,
					Message: fmt.Sprintf("mount bindTo %q conflicts with mount %q", cleanBind, other.Name),
				}
			}

			byBind[cleanBind] = m
		}
	}

	if spec.Network != nil {
		byVLAN := make(map[vlanKey]string)

		for _, iface := range spec.Network.Interfaces {
			if err := validateExtensionNetInterface(groupNetworkInterface(iface), nil, clusterInputs{}); err != nil {
				return nodePatchIssue{Reason: "InvalidNetwork", Message: err.Error()}
			}

			vk := vlanKey{link: iface.VLAN.Link, id: iface.VLAN.ID}
			if otherName, taken := byVLAN[vk]; taken && otherName != iface.Name {
				return nodePatchIssue{
					Reason:  reasonConflict,
					Message: fmt.Sprintf("VLAN %s.%d conflicts with interface %q", vk.link, vk.id, otherName),
				}
			}

			byVLAN[vk] = iface.Name
		}
	}

	return nodePatchIssue{}
}

// buildPatchConditions settles both conditions; a refused issue with a reason means the
// request as a whole is not accepted.
func buildPatchConditions(
	gen int64,
	refused nodePatchIssue,
	missingTargetNode string,
	summary patchFleetSummary,
	matchedCount int,
) (metav1.Condition, metav1.Condition) {
	accepted := metav1.Condition{
		Type:               acceptedConditionType,
		ObservedGeneration: gen,
		Status:             metav1.ConditionTrue,
		Reason:             reasonAccepted,
		Message:            "the patch request is accepted",
	}
	if refused.Reason != "" {
		accepted.Status = metav1.ConditionFalse
		accepted.Reason = refused.Reason
		accepted.Message = refused.Message
	} else if summary.conflictCount > 0 && summary.applied == 0 && summary.pending == 0 {
		accepted.Status = metav1.ConditionFalse
		accepted.Reason = reasonConflict
		accepted.Message = nodecommon.Truncate(refusalMessage(summary.failedDetails), maxConditionMessage)
	}

	ready := metav1.Condition{
		Type:               readyConditionType,
		ObservedGeneration: gen,
		Status:             metav1.ConditionFalse,
	}
	switch {
	case accepted.Status != metav1.ConditionTrue:
		ready.Reason = reasonNotAccepted
		ready.Message = "the request is not accepted: " + accepted.Reason
	case missingTargetNode != "":
		ready.Reason = reasonRolloutInProgress
		ready.Message = fmt.Sprintf("waiting for target node %q to join a NodeGroup", missingTargetNode)
	case summary.failed > 0:
		ready.Reason = reasonRefusedByNodes
		ready.Message = nodecommon.Truncate(
			fmt.Sprintf("%d of %d node(s) failed or conflicted, %d applied: %s",
				summary.failed, matchedCount, summary.applied, refusalMessage(summary.failedDetails)),
			maxConditionMessage,
		)
	case matchedCount == 0:
		ready.Status = metav1.ConditionTrue
		ready.Reason = reasonNoNodesSelected
		ready.Message = "no matching nodes currently exist"
	case summary.pending > 0:
		ready.Reason = reasonRolloutInProgress
		msg := fmt.Sprintf("%d of %d node(s) applied; %d pending", summary.applied, matchedCount, summary.pending)
		if pm := pendingMessage(summary.pendingDetails); pm != "" {
			msg += ": " + pm
		}
		ready.Message = nodecommon.Truncate(msg, maxConditionMessage)
	default:
		ready.Status = metav1.ConditionTrue
		ready.Reason = reasonAllNodesApplied
		ready.Message = fmt.Sprintf("%d of %d node(s) applied", summary.applied, matchedCount)
	}
	return accepted, ready
}
