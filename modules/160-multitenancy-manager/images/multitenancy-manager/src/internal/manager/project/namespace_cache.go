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

package project

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	toolscache "k8s.io/client-go/tools/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// namespaceFieldOwners are the field managers of the applies the controller makes to the main namespace of
// a project that stays out of its release.
var namespaceFieldOwners = []string{mainNamespaceFieldOwner, mainNamespaceCreateFieldOwner, keepFieldOwner}

// NamespaceCacheTransform is the cache transform of the namespaces. A Namespace keeps no managedFields in
// the cache: a whole-object update that carried part of them would replace the managedFields of the
// namespace with that part. The metadata of a namespace (metav1.PartialObjectMetadata, a cache of its own
// that nothing writes back) keeps the entries of the field managers of the controller, so that
// namespaceApplied can tell an apply that would change nothing without a request, and
// createdButNeverApplied a namespace the controller created and the apply never reached.
func NamespaceCacheTransform() toolscache.TransformFunc {
	return func(in any) (any, error) {
		object, err := meta.Accessor(in)
		if err != nil || object.GetManagedFields() == nil {
			return in, nil
		}
		if _, metadata := in.(*metav1.PartialObjectMetadata); !metadata {
			object.SetManagedFields(nil)
			return in, nil
		}
		var own []metav1.ManagedFieldsEntry
		for _, entry := range object.GetManagedFields() {
			if slices.Contains(namespaceFieldOwners, entry.Manager) {
				own = append(own, entry)
			}
		}
		object.SetManagedFields(own)
		return in, nil
	}
}

// namespaceApplied reports whether the namespace as the cache has it is what an apply of namespace for the
// UID under the field manager owner would make it, so that the apply is not needed: see appliedAlready.
// The metadata comes from an informer of its own, while a change of the namespace wakes the project
// through the informer of the Namespaces: the metadata counts only when it is of the resourceVersion of
// the Namespace, or the pass that a change woke would judge by the namespace before the change. Any
// doubt, a read error included, means that the apply runs.
func (m *Manager) namespaceApplied(ctx context.Context, namespace *unstructured.Unstructured, uid types.UID, owner string) bool {
	key := client.ObjectKey{Name: namespace.GetName()}
	typed := new(corev1.Namespace)
	if err := m.client.Get(ctx, key, typed); err != nil {
		return false
	}
	live := new(metav1.PartialObjectMetadata)
	live.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("Namespace"))
	if err := m.client.Get(ctx, key, live); err != nil {
		return false
	}
	if live.ResourceVersion == "" || live.ResourceVersion != typed.ResourceVersion {
		return false
	}
	return appliedAlready(live, namespace, uid, owner)
}

// appliedAlready reports whether a server-side apply of want for the UID under the field manager owner
// would leave live as it is: live has the UID, every label and annotation of want with its value, and the
// apply entry of owner owns exactly those labels and annotations. The apply then sets no value, takes no
// field over and takes none off, and the API server would not write the namespace either. want must carry
// nothing but its name, labels and annotations; anything else means that the apply runs.
func appliedAlready(live *metav1.PartialObjectMetadata, want *unstructured.Unstructured, uid types.UID, owner string) bool {
	if uid == "" || live.UID != uid || !onlyNameLabelsAnnotations(want) {
		return false
	}
	for key, value := range want.GetLabels() {
		if have, ok := live.Labels[key]; !ok || have != value {
			return false
		}
	}
	for key, value := range want.GetAnnotations() {
		if have, ok := live.Annotations[key]; !ok || have != value {
			return false
		}
	}

	var entry *metav1.ManagedFieldsEntry
	for i := range live.ManagedFields {
		candidate := &live.ManagedFields[i]
		if candidate.Manager == owner && candidate.Operation == metav1.ManagedFieldsOperationApply && candidate.Subresource == "" {
			entry = candidate
			break
		}
	}
	labels, annotations, ok := ownedMetadataKeys(entry)
	return ok && sameKeys(labels, want.GetLabels()) && sameKeys(annotations, want.GetAnnotations())
}

// onlyNameLabelsAnnotations reports whether the object carries nothing but its apiVersion, kind, name,
// labels, annotations and UID.
func onlyNameLabelsAnnotations(object *unstructured.Unstructured) bool {
	for key := range object.Object {
		if key != "apiVersion" && key != "kind" && key != "metadata" {
			return false
		}
	}
	metadata, _ := object.Object["metadata"].(map[string]any)
	for key := range metadata {
		switch key {
		case "name", "labels", "annotations", "uid":
		default:
			return false
		}
	}
	return true
}

// ownedMetadataKeys returns the label and annotation keys a managedFields entry owns. The bool is false
// when the entry owns anything else, or its fields cannot be read. A missing entry owns nothing.
func ownedMetadataKeys(entry *metav1.ManagedFieldsEntry) ([]string, []string, bool) {
	if entry == nil || entry.FieldsV1 == nil || len(entry.FieldsV1.Raw) == 0 {
		return nil, nil, entry == nil || entry.FieldsType == "" || entry.FieldsType == "FieldsV1"
	}
	if entry.FieldsType != "FieldsV1" {
		return nil, nil, false
	}
	var fields map[string]map[string]map[string]any
	if err := json.Unmarshal(entry.FieldsV1.Raw, &fields); err != nil {
		return nil, nil, false
	}
	var labels, annotations []string
	for key, value := range fields {
		if key == "." {
			continue
		}
		if key != "f:metadata" {
			return nil, nil, false
		}
		for field, keys := range value {
			var owned *[]string
			switch field {
			case ".":
				continue
			case "f:labels":
				owned = &labels
			case "f:annotations":
				owned = &annotations
			default:
				return nil, nil, false
			}
			for key := range keys {
				if key == "." {
					continue
				}
				name, found := strings.CutPrefix(key, "f:")
				if !found {
					return nil, nil, false
				}
				*owned = append(*owned, name)
			}
		}
	}
	return labels, annotations, true
}

// sameKeys reports whether keys are exactly the keys of values.
func sameKeys(keys []string, values map[string]string) bool {
	if len(keys) != len(values) {
		return false
	}
	for _, key := range keys {
		if _, ok := values[key]; !ok {
			return false
		}
	}
	return true
}

// A delayed metadata informer can still show the create after the release was applied.
// Confirm any restore against the API server. Matching caches on a settled namespace cost no request.
func (m *Manager) createdButNeverApplied(ctx context.Context, namespace *corev1.Namespace) (bool, error) {
	key := client.ObjectKeyFromObject(namespace)
	cached := new(metav1.PartialObjectMetadata)
	cached.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("Namespace"))
	if err := m.client.Get(ctx, key, cached); err == nil && cached.UID == namespace.UID &&
		cached.ResourceVersion == namespace.ResourceVersion && !onlyCreated(cached.ManagedFields) {
		return false, nil
	}
	live := new(corev1.Namespace)
	if err := m.apiReader.Get(ctx, key, live); err != nil {
		return false, err
	}
	if live.UID != namespace.UID || !live.DeletionTimestamp.IsZero() {
		return false, errNamespaceReplaced
	}
	return onlyCreated(live.ManagedFields), nil
}

func onlyCreated(entries []metav1.ManagedFieldsEntry) bool {
	created, applied := false, false
	for _, entry := range entries {
		switch {
		case entry.Subresource != "":
		case entry.Manager == mainNamespaceCreateFieldOwner && entry.Operation == metav1.ManagedFieldsOperationUpdate:
			created = true
		case entry.Manager == mainNamespaceFieldOwner && entry.Operation == metav1.ManagedFieldsOperationApply:
			applied = true
		}
	}
	return created && !applied
}
