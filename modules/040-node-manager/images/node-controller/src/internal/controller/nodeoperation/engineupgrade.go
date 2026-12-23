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

package nodeoperation

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/Masterminds/semver/v3"
	"github.com/go-logr/logr"
	"github.com/google/go-containerregistry/pkg/name"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	deckhousev1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	v1alpha1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1alpha1"
	internalv1alpha1 "github.com/deckhouse/node-controller/api/internal.deckhouse.io/v1alpha1"
	nodecommon "github.com/deckhouse/node-controller/internal/common"
)

const (
	engineModuleName             = "engine"
	defaultPackageRepositoryName = "deckhouse"
	moduleV2DevModeAnnotation    = "packages.deckhouse.io/dev-mode"
	engineReleaseConfigMapName   = "engine-release"
	cloudInstanceManagerNS       = "d8-cloud-instance-manager"
	osImageUpToDateCondition     = "OSImageUpToDate"
)

var (
	moduleGVK             = schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha1", Kind: "Module"}
	moduleV2GVK           = schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1beta1", Kind: "Module"}
	modulePullOverrideGVK = schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha2", Kind: "ModulePullOverride"}
	moduleSourceGVK       = schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha1", Kind: "ModuleSource"}
	packageRepositoryGVK  = schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha1", Kind: "PackageRepository"}
	nodeConfigGVK         = schema.GroupVersionKind{Group: "internal.deckhouse.io", Version: "v1alpha1", Kind: "NodeConfig"}
)

type NodeEngineState struct {
	Digest       string
	Version      string
	TrialDigest  string
	FailedDigest string
	NodeletReady bool
}

type EngineNodeClass string

const (
	EngineNodeTrialInProgress EngineNodeClass = "TrialInProgress"
	EngineNodeFailedTarget    EngineNodeClass = "FailedTarget"
	EngineNodeAlreadyUpToDate EngineNodeClass = "AlreadyUpToDate"
	EngineNodeNewerVersion    EngineNodeClass = "NewerVersion"
	EngineNodeOutdated        EngineNodeClass = "Outdated"
	EngineNodeUnknown         EngineNodeClass = "Unknown"
)

func ClassifyNodeEngine(state NodeEngineState, targetVersion, targetDigest string) EngineNodeClass {
	if state.TrialDigest != "" {
		return EngineNodeTrialInProgress
	}

	if state.FailedDigest != "" && targetDigest != "" && strings.EqualFold(state.FailedDigest, targetDigest) {
		return EngineNodeFailedTarget
	}

	if state.Digest != "" && targetDigest != "" && strings.EqualFold(state.Digest, targetDigest) {
		return EngineNodeAlreadyUpToDate
	}

	if targetVersion == "" {
		return EngineNodeUnknown
	}

	releaseVersion, releaseErr := semver.StrictNewVersion(normalizeVersion(targetVersion))
	if releaseErr != nil {
		// Non-SemVer target versions are only admitted by ResolveEngineRelease when
		// ModulePullOverride/engine is active; classify by digest in that dev/test path.
		if targetDigest == "" {
			return EngineNodeUnknown
		}
		return EngineNodeOutdated
	}

	if state.Version == "" {
		return EngineNodeUnknown
	}

	currentVersion, currentErr := semver.StrictNewVersion(normalizeVersion(state.Version))
	if currentErr != nil {
		return EngineNodeUnknown
	}

	switch currentVersion.Compare(releaseVersion) {
	case 0:
		if state.Digest != "" && targetDigest != "" && !strings.EqualFold(state.Digest, targetDigest) {
			return EngineNodeOutdated
		}
		return EngineNodeAlreadyUpToDate
	case 1:
		return EngineNodeNewerVersion
	default:
		return EngineNodeOutdated
	}
}

// prepareEngineUpgrade validates preconditions for an UpgradeEngine operation and pins the
// target Deckhouse Engine release into status.engineUpgrade before the node is cordoned or
// drained. Once pinned, subsequent passes keep the pinned target even if engine-release changes.
func (r *Reconciler) prepareEngineUpgrade(ctx context.Context, op *v1alpha1.NodeOperation, node *corev1.Node, logger logr.Logger) (bool, error) {
	if op.Status.EngineUpgrade != nil {
		return false, nil
	}

	systemType := deckhousev1.SystemType(node.Labels[nodecommon.NodeSystemTypeLabel])
	if !deckhousev1.IsDeckhouseEngine(systemType) {
		return true, r.fail(ctx, op, "UnsupportedSystemType",
			fmt.Sprintf("node %s is not a DeckhouseEngine node (%s=%q)", node.Name, nodecommon.NodeSystemTypeLabel, node.Labels[nodecommon.NodeSystemTypeLabel]),
			logger)
	}

	target, reason, message, err := ResolveEngineRelease(ctx, r.apiReader)
	if err != nil {
		return false, err
	}

	matches, err := r.matchesGroupEngineRelease(ctx, op, target)
	if err != nil {
		return false, err
	}

	if !matches {
		return true, r.fail(ctx, op, "ReleaseChanged", "The current Deckhouse Engine release differs from the NodeGroupOperation snapshot", logger)
	}

	if reason != "" {
		return true, r.fail(ctx, op, reason, message, logger)
	}

	running, err := ReadNodeEngineState(ctx, r.apiReader, node.Name)
	if err != nil {
		return false, err
	}

	if !running.NodeletReady {
		return true, r.fail(ctx, op, "NodeletNotReady",
			fmt.Sprintf("node %s has not applied the current nodelet extension yet; wait for nodelet to update before upgrading Deckhouse Engine", node.Name), logger)
	}

	switch ClassifyNodeEngine(running, target.Version, target.RootFS.Digest) {
	case EngineNodeTrialInProgress:
		return true, r.fail(ctx, op, "TrialInProgress",
			fmt.Sprintf("node %s already has an unsettled OS image trial (%s); wait for the node to reboot and settle before starting another upgrade", node.Name, running.TrialDigest), logger)
	case EngineNodeAlreadyUpToDate:
		return true, r.setStatus(ctx, op, v1alpha1.NodeOperationPhaseCompleted, "AlreadyUpToDate",
			fmt.Sprintf("Node %s already runs Deckhouse Engine %s", node.Name, target.Version), logger)
	case EngineNodeNewerVersion:
		return true, r.fail(ctx, op, "DowngradeForbidden",
			fmt.Sprintf("node %s runs Deckhouse Engine %s, which is newer than the module release %s; downgrades are forbidden", node.Name, running.Version, target.Version), logger)
	case EngineNodeFailedTarget:
		return true, r.fail(ctx, op, "OSImageQuarantined",
			fmt.Sprintf("node %s previously rolled back or rejected Deckhouse Engine %s (%s)", node.Name, target.Version, target.RootFS.Digest), logger)
	case EngineNodeUnknown:
		return true, r.fail(ctx, op, "EngineVersionUnknown",
			fmt.Sprintf("node %s has not reported a valid Deckhouse Engine version in NodeConfig status", node.Name), logger)
	}

	return false, r.patchStatus(ctx, op, fmt.Sprintf("pin Deckhouse Engine target on %s", op.Name), func() {
		op.Status.EngineUpgrade = target
	})
}

func (r *Reconciler) matchesGroupEngineRelease(ctx context.Context, op *v1alpha1.NodeOperation, target *v1alpha1.NodeOperationEngineUpgradeStatus) (bool, error) {
	owner := metav1.GetControllerOfNoCopy(op)
	if owner == nil || owner.Kind != "NodeGroupOperation" || owner.APIVersion != v1alpha1.GroupVersion.String() {
		return true, nil
	}

	if target == nil {
		return false, nil
	}

	parent := &v1alpha1.NodeGroupOperation{}
	if err := r.apiReader.Get(ctx, client.ObjectKey{Name: owner.Name}, parent); err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}

		return false, fmt.Errorf("read owning NodeGroupOperation %s: %w", owner.Name, err)
	}

	snapshot, err := EncodeEngineReleaseSnapshot(target)
	if err != nil {
		return false, err
	}

	return parent.UID == owner.UID && parent.Annotations[v1alpha1.NodeGroupOperationEngineSnapshotAnnotation] == snapshot, nil
}

func EncodeEngineReleaseSnapshot(target *v1alpha1.NodeOperationEngineUpgradeStatus) (string, error) {
	snapshot := struct {
		Version    string `json:"version"`
		Repository string `json:"repository"`
		Path       string `json:"path"`
		Digest     string `json:"digest"`
	}{Version: target.Version, Repository: target.Repository, Path: target.Path, Digest: target.RootFS.Digest}

	data, err := json.Marshal(snapshot)
	if err != nil {
		return "", fmt.Errorf("encode engine release snapshot: %w", err)
	}

	return string(data), nil
}

func ResolveEngineRelease(ctx context.Context, apiReader client.Reader) (*v1alpha1.NodeOperationEngineUpgradeStatus, string, string, error) {
	repo, allowNonSemver, reason, message, err := resolveEngineRepository(ctx, apiReader)
	if err != nil {
		return nil, "", "", err
	}

	if reason != "" {
		return nil, reason, message, nil
	}

	cm := &corev1.ConfigMap{}
	if err := apiReader.Get(ctx, types.NamespacedName{Namespace: cloudInstanceManagerNS, Name: engineReleaseConfigMapName}, cm); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, "EngineModuleNotReady",
				fmt.Sprintf("ConfigMap %s/%s was not found; ensure the engine module is enabled and Ready", cloudInstanceManagerNS, engineReleaseConfigMapName), nil
		}

		return nil, "", "", fmt.Errorf("read %s/%s: %w", cloudInstanceManagerNS, engineReleaseConfigMapName, err)
	}

	target, invalidMsg := parseEngineRelease(cm.Data, repo, allowNonSemver)
	if invalidMsg != "" {
		return nil, "InvalidEngineRelease", invalidMsg, nil
	}

	return target, "", "", nil
}

func hasEnginePullOverride(ctx context.Context, apiReader client.Reader) (bool, error) {
	mpo := &unstructured.Unstructured{}
	mpo.SetGroupVersionKind(modulePullOverrideGVK)

	if err := apiReader.Get(ctx, types.NamespacedName{Name: engineModuleName}, mpo); err != nil {
		if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
			return false, nil
		}
		return false, fmt.Errorf("read ModulePullOverride/%s: %w", engineModuleName, err)
	}

	return mpo.GetDeletionTimestamp().IsZero(), nil
}

// resolveEngineRepository reads Module/engine via the uncached API reader (the ClusterRole
// grants name-scoped get, which cannot authorize an informer) and returns its repository URL
// and whether non-SemVer dev/override versions are permitted. It prefers v1beta1.Module
// (Module v2) and falls back to v1alpha1.Module (Module v1).
func resolveEngineRepository(ctx context.Context, apiReader client.Reader) (string, bool, string, string, error) {
	modV2 := &unstructured.Unstructured{}
	modV2.SetGroupVersionKind(moduleV2GVK)

	err := apiReader.Get(ctx, types.NamespacedName{Name: engineModuleName}, modV2)
	if err == nil {
		state, _, _ := unstructured.NestedString(modV2.Object, "status", "summary", "state")
		if state != "Ready" {
			return "", false, "EngineModuleNotReady", fmt.Sprintf("Module/engine is not Ready (state %q)", state), nil
		}

		sourceName, _, _ := unstructured.NestedString(modV2.Object, "spec", "packageRepositoryName")
		sourceName = strings.TrimSpace(sourceName)
		if sourceName == "" {
			sourceName = defaultPackageRepositoryName
		}

		devMode := strings.EqualFold(strings.TrimSpace(modV2.GetAnnotations()[moduleV2DevModeAnnotation]), "true")

		repo, reason, message, err := resolveSourceRepository(ctx, apiReader, sourceName)
		if err != nil || reason != "" {
			return "", false, reason, message, err
		}
		return repo, devMode, "", "", nil
	}
	if !apierrors.IsNotFound(err) && !meta.IsNoMatchError(err) {
		return "", false, "", "", fmt.Errorf("read Module/%s (v1beta1): %w", engineModuleName, err)
	}

	mod := &unstructured.Unstructured{}
	mod.SetGroupVersionKind(moduleGVK)

	if err := apiReader.Get(ctx, types.NamespacedName{Name: engineModuleName}, mod); err != nil {
		if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
			return "", false, "EngineModuleNotReady", "Module/engine was not found; enable the engine module before upgrading", nil
		}
		return "", false, "", "", fmt.Errorf("read Module/%s: %w", engineModuleName, err)
	}

	phase, _, _ := unstructured.NestedString(mod.Object, "status", "phase")
	if phase != "Ready" {
		return "", false, "EngineModuleNotReady", fmt.Sprintf("Module/engine is not Ready (phase %q)", phase), nil
	}

	sourceName, _, _ := unstructured.NestedString(mod.Object, "properties", "source")
	if sourceName == "" {
		return "", false, "EngineModuleNotReady", "Module/engine has no properties.source set", nil
	}

	allowNonSemver, err := hasEnginePullOverride(ctx, apiReader)
	if err != nil {
		return "", false, "", "", err
	}

	repo, reason, message, err := resolveSourceRepository(ctx, apiReader, sourceName)
	if err != nil || reason != "" {
		return "", false, reason, message, err
	}
	return repo, allowNonSemver, "", "", nil
}

// resolveSourceRepository reads spec.registry.repo from PackageRepository (Module v2)
// first, falling back to ModuleSource (Module v1) when PackageRepository is absent or
// the CRD is not installed in the cluster.
func resolveSourceRepository(ctx context.Context, apiReader client.Reader, sourceName string) (string, string, string, error) {
	pr := &unstructured.Unstructured{}
	pr.SetGroupVersionKind(packageRepositoryGVK)

	err := apiReader.Get(ctx, types.NamespacedName{Name: sourceName}, pr)
	if err == nil {
		repo, _, _ := unstructured.NestedString(pr.Object, "spec", "registry", "repo")
		repo = strings.TrimSpace(repo)
		if repo == "" {
			return "", "EngineModuleNotReady", fmt.Sprintf("PackageRepository/%s has no spec.registry.repo set", sourceName), nil
		}
		return repo, "", "", nil
	}
	if !apierrors.IsNotFound(err) && !meta.IsNoMatchError(err) {
		return "", "", "", fmt.Errorf("read PackageRepository/%s: %w", sourceName, err)
	}

	ms := &unstructured.Unstructured{}
	ms.SetGroupVersionKind(moduleSourceGVK)

	if err := apiReader.Get(ctx, types.NamespacedName{Name: sourceName}, ms); err != nil {
		if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
			return "", "EngineModuleNotReady", fmt.Sprintf("PackageRepository or ModuleSource %q referenced by Module/engine was not found", sourceName), nil
		}
		return "", "", "", fmt.Errorf("read ModuleSource/%s: %w", sourceName, err)
	}

	repo, _, _ := unstructured.NestedString(ms.Object, "spec", "registry", "repo")
	repo = strings.TrimSpace(repo)
	if repo == "" {
		return "", "EngineModuleNotReady", fmt.Sprintf("ModuleSource/%s has no spec.registry.repo set", sourceName), nil
	}
	return repo, "", "", nil
}

const (
	maxEngineVersionLen    = 64
	maxEngineRepositoryLen = 253
	maxEnginePathLen       = 253
)

var (
	validOCIPathRe         = regexp.MustCompile(`^[a-z0-9]+([._-][a-z0-9]+)*(/[a-z0-9]+([._-][a-z0-9]+)*)*$`)
	validOverrideVersionRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)
)

func parseEngineRelease(data map[string]string, repository string, allowNonSemver bool) (*v1alpha1.NodeOperationEngineUpgradeStatus, string) {
	version := strings.TrimSpace(data["version"])
	digest := strings.TrimSpace(data["osImageDigest"])
	path := strings.TrimSpace(data["repository"])

	if version == "" {
		return nil, fmt.Sprintf("ConfigMap %s/%s is missing data.version", cloudInstanceManagerNS, engineReleaseConfigMapName)
	}
	if len(version) > maxEngineVersionLen {
		return nil, fmt.Sprintf("ConfigMap %s/%s data.version exceeds %d characters", cloudInstanceManagerNS, engineReleaseConfigMapName, maxEngineVersionLen)
	}
	if _, err := semver.StrictNewVersion(normalizeVersion(version)); err != nil {
		if !allowNonSemver || !validOverrideVersionRe.MatchString(version) {
			return nil, fmt.Sprintf("ConfigMap %s/%s has invalid SemVer data.version %q", cloudInstanceManagerNS, engineReleaseConfigMapName, version)
		}
	}
	if repository == "" || len(repository) > maxEngineRepositoryLen || strings.ContainsAny(repository, " \t\r\n?#@") {
		return nil, fmt.Sprintf("engine module repository %q is invalid or exceeds %d characters", repository, maxEngineRepositoryLen)
	}
	if path == "" || len(path) > maxEnginePathLen || !validOCIPathRe.MatchString(path) {
		return nil, fmt.Sprintf("ConfigMap %s/%s has invalid data.repository %q", cloudInstanceManagerNS, engineReleaseConfigMapName, path)
	}
	if _, err := name.NewRepository(fmt.Sprintf("%s/%s", repository, path)); err != nil {
		return nil, fmt.Sprintf("engine module OCI repository %q/%q is invalid: %v", repository, path, err)
	}
	if !isSHA256Digest(digest) {
		return nil, fmt.Sprintf("ConfigMap %s/%s has invalid data.osImageDigest %q", cloudInstanceManagerNS, engineReleaseConfigMapName, digest)
	}

	return &v1alpha1.NodeOperationEngineUpgradeStatus{
		Version:    version,
		Repository: repository,
		Path:       path,
		RootFS: &v1alpha1.NodeOperationEngineUpgradeRootFS{
			Digest: strings.ToLower(digest),
		},
	}, ""
}

// ReadNodeEngineState uses an uncached reader for the node's latest boot state.
// Read unstructured to preserve status.osImage.version from older nodelet builds.
func ReadNodeEngineState(ctx context.Context, apiReader client.Reader, nodeName string) (NodeEngineState, error) {
	nc := &unstructured.Unstructured{}
	nc.SetGroupVersionKind(nodeConfigGVK)

	if err := apiReader.Get(ctx, types.NamespacedName{Name: nodeName}, nc); err != nil {
		if apierrors.IsNotFound(err) {
			return NodeEngineState{NodeletReady: true}, nil
		}

		return NodeEngineState{}, fmt.Errorf("read NodeConfig/%s: %w", nodeName, err)
	}

	return NodeEngineState{
		Digest: firstNestedString(nc.Object, []string{"status", "osImage", "digest"}),
		Version: firstNestedString(nc.Object,
			[]string{"status", "engine", "rootfs", "version"},
			[]string{"status", "osImage", "version"},
		),
		TrialDigest:  firstNestedString(nc.Object, []string{"status", "osImage", "trialDigest"}),
		FailedDigest: firstNestedString(nc.Object, []string{"status", "osImage", "failedDigest"}),
		NodeletReady: nodeletExtensionReady(nc.Object),
	}, nil
}

// nodeletExtensionReady reports whether the node has applied the desired nodelet
// sysext extension for the current NodeConfig generation.
func nodeletExtensionReady(obj map[string]any) bool {
	gen, _, _ := unstructured.NestedInt64(obj, "metadata", "generation")
	appliedGen, _, _ := unstructured.NestedInt64(obj, "status", "appliedGeneration")
	if gen > 0 && appliedGen < gen {
		return false
	}

	specExts, found, _ := unstructured.NestedSlice(obj, "spec", "extensions")
	if !found {
		return false
	}

	var wantDigest string
	for _, raw := range specExts {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if name, _ := m["name"].(string); name == "nodelet" {
			wantDigest, _ = m["digest"].(string)
			break
		}
	}
	if wantDigest == "" {
		return false
	}

	statusExts, _, _ := unstructured.NestedSlice(obj, "status", "extensions")
	for _, raw := range statusExts {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		name, _ := m["name"].(string)
		digest, _ := m["digest"].(string)
		state, _ := m["state"].(string)
		if name == "nodelet" && digest == wantDigest && state == "Ready" {
			return true
		}
	}

	return false
}

func firstNestedString(obj map[string]any, paths ...[]string) string {
	for _, p := range paths {
		if v, _, _ := unstructured.NestedString(obj, p...); v != "" {
			return v
		}
	}
	return ""
}

// verifyEngineUpgradeAfterReboot confirms that a node returning from an UpgradeEngine reboot
// actually converged onto the pinned digest rather than rolling back in initramfs.
func (r *Reconciler) verifyEngineUpgradeAfterReboot(ctx context.Context, op *v1alpha1.NodeOperation, node *corev1.Node, logger logr.Logger) (bool, error) {
	if op.Status.EngineUpgrade == nil || op.Status.EngineUpgrade.RootFS == nil {
		return true, r.fail(ctx, op, "InvalidEngineRelease",
			fmt.Sprintf("NodeOperation %s has no pinned status.engineUpgrade.rootfs to verify after reboot", op.Name),
			logger)
	}

	running, err := ReadNodeEngineState(ctx, r.apiReader, node.Name)
	if err != nil {
		return false, err
	}

	wantDigest := op.Status.EngineUpgrade.RootFS.Digest

	// Attribute rollback strictly to the pinned rootfs digest so a stale rollback condition
	// from an earlier release cannot fail a subsequent upgrade before NodeConfig refreshes.
	if running.FailedDigest != "" && strings.EqualFold(running.FailedDigest, wantDigest) {
		return true, r.fail(ctx, op, "EngineUpgradeRolledBack",
			fmt.Sprintf("Node %s rolled back Deckhouse Engine upgrade to %s after reboot", node.Name, op.Status.EngineUpgrade.Version),
			logger)
	}

	// Require trialDigest to be cleared so a node still running an unconfirmed trial slot
	// is not released as Succeeded before nodelet confirms the boot.
	if wantDigest != "" && running.Digest != "" && strings.EqualFold(running.Digest, wantDigest) && running.TrialDigest == "" {
		return true, r.setStatus(ctx, op, v1alpha1.NodeOperationPhaseCompleted, "Succeeded",
			fmt.Sprintf("Node %s upgraded Deckhouse Engine to %s and is Ready", node.Name, op.Status.EngineUpgrade.Version),
			logger)
	}

	return false, nil
}

// engineUpgradesAwaitingConfig returns live UpgradeEngine operations waiting on the node's
// NodeConfig after a reboot.
func (r *Reconciler) engineUpgradesAwaitingConfig(ctx context.Context, nodeName string) []reconcile.Request {
	ops := &v1alpha1.NodeOperationList{}
	if err := r.Client.List(ctx, ops, client.MatchingFields{v1alpha1.NodeOperationNodeNameField: nodeName}); err != nil {
		log.FromContext(ctx).Error(err, "list UpgradeEngine operations of a node whose NodeConfig changed", "node", nodeName)
		return nil
	}
	var requests []reconcile.Request
	for i := range ops.Items {
		op := &ops.Items[i]
		if op.Spec.Type == v1alpha1.NodeOperationTypeUpgradeEngine &&
			op.Status.Phase == v1alpha1.NodeOperationPhaseInProgress &&
			op.Status.Reason == reasonRebooting {
			requests = append(requests, reconcile.Request{NamespacedName: types.NamespacedName{Name: op.Name}})
		}
	}
	return requests
}

func engineUpgradeWatchChanged(before, after client.Object) bool {
	oldNC, okOld := before.(*internalv1alpha1.NodeConfig)
	newNC, okNew := after.(*internalv1alpha1.NodeConfig)
	if !okOld || !okNew {
		return true
	}
	if !equality.Semantic.DeepEqual(oldNC.Status.Engine, newNC.Status.Engine) ||
		!equality.Semantic.DeepEqual(oldNC.Status.OSImage, newNC.Status.OSImage) {
		return true
	}
	oldCond := meta.FindStatusCondition(oldNC.Status.Conditions, osImageUpToDateCondition)
	newCond := meta.FindStatusCondition(newNC.Status.Conditions, osImageUpToDateCondition)
	if (oldCond == nil) != (newCond == nil) {
		return true
	}
	if oldCond != nil && (oldCond.Status != newCond.Status || oldCond.Reason != newCond.Reason) {
		return true
	}
	return false
}

func normalizeVersion(v string) string {
	return strings.TrimPrefix(strings.TrimSpace(v), "v")
}

func isSHA256Digest(s string) bool {
	hex, ok := strings.CutPrefix(s, "sha256:")
	return ok && isHex64(hex)
}

func isHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}
