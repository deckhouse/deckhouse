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

// This one-shot migration hook keeps the CNI configuration source priority
// annotation on Secret/kube-system/d8-cni-configuration owned by the
// "deckhouse-hook" field manager, so nelm never prunes it.
//
// The annotation is written by the check_cni_configuration hooks of the CNI
// modules (cni-cilium, cni-flannel, cni-simple-bridge) and marks
// ModuleConfig/<cni> as the source of truth over the installation Secret.
// Every cloud-provider module renders the same Secret (templates/cni.yaml)
// WITHOUT the annotation, so a nelm apply of a cloud-provider release prunes
// the annotation whenever nelm considers it its own: the
// NELM_FEAT_ADOPT_DECKHOUSE_CONTROLLER_FIELDS gate folds fields owned by the
// legacy "deckhouse-controller" manager (the pre-1.75 hook client, named
// after the controller binary's user agent) into the helm entry and makes helm
// own f:metadata exclusively — an annotation missing from the rendered
// manifest is deleted. Fields owned by "kubectl-edit" (a manual `kubectl
// annotate` fix) are eaten the same way even without the gate. A lost
// annotation flips the CNI configuration source back to the Secret, which
// for clusters with diverged Secret/ModuleConfig settings means a
// configuration flip, restarts of CNI agents and a D8CNIMisconfigured alert
// that only a human can settle.
//
// Ownership is migrated in two merge patches sent by the hook client: the
// first sets the annotation to null — a field absent from the object is
// dropped from the FieldsV1 of every manager by the apiserver — and the
// second re-adds the annotation with the same value, leaving "deckhouse-hook"
// its sole owner. This delegates every FieldsV1 calculation to the apiserver.
// The window between the patches is benign: the cluster is in the pre-fix
// state for a moment, which check_cni_configuration heals on its next run.
// Re-applying the unchanged value instead cannot work: it does not transfer
// ownership of an unchanged field, and the legacy owner stays adoptable.
//
// The hook never creates or restores a missing annotation: on clusters where
// the annotation is absent check_cni_configuration decides whether to add it,
// and blindly forcing it here would mark unverified fresh installations as
// settled and suppress the D8CNIMisconfigured alert.
//
// OnStartup is the only binding that runs before the first converge — before
// any ModuleRun — so the claim lands before the first nelm apply of a
// cloud-provider release that could prune the annotation. That is why this is
// a global hook and not a hook in a CNI module: the cni-flannel and
// cni-simple-bridge modules weigh 35 and run after the 30-cloud-provider-*
// modules, so their OnBeforeHelm hooks cannot intercept the first provider
// apply of the startup converge. The legacy "deckhouse-controller" owner
// cannot reappear after the process started — every writer since 1.75 uses
// the "deckhouse-hook" field manager — so a single OnStartup migration per
// process start is complete: after the first no-op run every later start
// costs one GET.

package hooks

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/sdk"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	apitypes "k8s.io/apimachinery/pkg/types"

	"github.com/deckhouse/deckhouse/go_lib/dependency"
	"github.com/deckhouse/deckhouse/go_lib/dependency/k8s"
)

const (
	cniConfigurationNamespace = "kube-system"
	cniConfigurationSecret    = "d8-cni-configuration"

	// cniConfigSourcePriorityAnnotation marks the ModuleConfig of the CNI
	// module as the source of truth over the installation Secret.
	cniConfigSourcePriorityAnnotation = "network.deckhouse.io/cni-configuration-source-priority"

	// hookFieldManager matches shapp.KubeClientFieldManager set in
	// deckhouse-controller/cmd/deckhouse-controller/start.go. Fields owned by
	// it survive nelm's ownership handling.
	hookFieldManager = "deckhouse-hook"

	// annotationOwnershipPatchAttempts is how many times the re-add patch is
	// retried within one run. A failure of either patch is retried wholesale
	// by the next process start.
	annotationOwnershipPatchAttempts = 3
)

var secretGVR = schema.GroupVersionResource{Group: "", Version: "v1", Resource: "secrets"}

var _ = sdk.RegisterFunc(&go_hook.HookConfig{
	OnStartup: &go_hook.OrderedConfig{Order: 10},
}, dependency.WithExternalDependencies(handleForceCniSecretAnnotationOwnership))

func handleForceCniSecretAnnotationOwnership(ctx context.Context, input *go_hook.HookInput, dc dependency.Container) error {
	client, err := dc.GetK8sClient()
	if err != nil {
		// Best-effort: never block the startup on ownership upkeep.
		input.Logger.Warn("force cni annotation ownership: get k8s client", slog.Any("error", err))
		return nil
	}

	if err := claimCniAnnotationOwnership(ctx, client); err != nil {
		// Best-effort: retried on the next process start.
		input.Logger.Warn("force cni annotation ownership: migrate annotation owner",
			slog.String("secret", cniConfigurationSecret), slog.Any("error", err))
	}

	return nil
}

// claimCniAnnotationOwnership moves the priority annotation — and only that
// annotation — from every foreign manager onto "deckhouse-hook" without
// changing its value, so nelm no longer prunes it.
func claimCniAnnotationOwnership(ctx context.Context, client k8s.Client) error {
	secrets := client.Dynamic().Resource(secretGVR).Namespace(cniConfigurationNamespace)

	live, err := secrets.Get(ctx, cniConfigurationSecret, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("get secret: %w", err)
	}

	value, exists, err := unstructured.NestedString(live.Object, "metadata", "annotations", cniConfigSourcePriorityAnnotation)
	if err != nil {
		return fmt.Errorf("read annotation: %w", err)
	}
	if !exists {
		// Removed meanwhile: check_cni_configuration owns adding it back.
		return nil
	}

	if !annotationOwnedByForeignManager(live.GetManagedFields()) {
		// Already owned by the hook manager: steady state, no churn.
		return nil
	}

	// Patch 1: drop the annotation. A field absent from the object is removed
	// from the FieldsV1 of every manager by the apiserver.
	removePatch := []byte(`{"metadata":{"annotations":{"` + cniConfigSourcePriorityAnnotation + `":null}}}`)
	if _, err := secrets.Patch(ctx, cniConfigurationSecret, apitypes.MergePatchType, removePatch, metav1.PatchOptions{FieldManager: hookFieldManager}); err != nil {
		return fmt.Errorf("remove annotation patch: %w", err)
	}

	// Patch 2: re-add the annotation. The live value wins: the only other
	// writer is check_cni_configuration, which never races this hook in
	// practice — it runs on module converges, this one before the first of
	// them.
	addPatch, err := json.Marshal(map[string]any{
		"metadata": map[string]any{
			"annotations": map[string]any{
				cniConfigSourcePriorityAnnotation: value,
			},
		},
	})
	if err != nil {
		return fmt.Errorf("marshal annotation patch: %w", err)
	}

	var addErr error
	for range annotationOwnershipPatchAttempts {
		_, addErr = secrets.Patch(ctx, cniConfigurationSecret, apitypes.MergePatchType, addPatch, metav1.PatchOptions{FieldManager: hookFieldManager})
		if addErr == nil {
			return nil
		}
	}

	return fmt.Errorf("re-add annotation patch: %w", addErr)
}

// annotationOwnedByForeignManager reports whether the annotation is owned on
// the main resource by any manager other than "deckhouse-hook". FieldsV1 map
// keys are the literal annotation keys, dots and slashes are not escaped.
func annotationOwnedByForeignManager(managedFields []metav1.ManagedFieldsEntry) bool {
	for _, entry := range managedFields {
		if entry.Manager == hookFieldManager || entry.Subresource != "" || entry.FieldsV1 == nil {
			continue
		}
		if fieldsV1OwnsAnnotation(entry.FieldsV1.Raw, cniConfigSourcePriorityAnnotation) {
			return true
		}
	}

	return false
}

// fieldsV1OwnsAnnotation reports whether a FieldsV1 blob owns
// f:metadata/f:annotations/f:<annotation>.
func fieldsV1OwnsAnnotation(raw []byte, annotation string) bool {
	metadataRaw, ok := fieldsV1Child(raw, "f:metadata")
	if !ok {
		return false
	}

	annotationsRaw, ok := fieldsV1Child(metadataRaw, "f:annotations")
	if !ok {
		return false
	}

	_, ok = fieldsV1Child(annotationsRaw, "f:"+annotation)
	return ok
}

// fieldsV1Child decodes a nested object of a FieldsV1 blob under the given key.
func fieldsV1Child(raw []byte, key string) ([]byte, bool) {
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, false
	}

	child, ok := fields[key]
	if !ok {
		return nil, false
	}

	return child, true
}
