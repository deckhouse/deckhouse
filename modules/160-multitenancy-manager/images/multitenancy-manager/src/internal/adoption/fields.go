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

package adoption

import (
	"bytes"
	"fmt"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/structured-merge-diff/v6/fieldpath"

	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/helm"
	"controller/internal/naming"
)

// These are the old release keys transferred during migration of an unmanaged namespace.
// Keep is transferred out of the old Helm Update entry as well. The dedicated keep
// Apply already owns it when the namespace Apply relinquishes its temporary share.
var (
	unmanagedNamespaceLabels = []string{
		v1alpha3.ResourceLabelProject,
		v1alpha3.ResourceLabelTemplate,
		v1alpha3.NamespaceLabelOutsideRelease,
		v1alpha3.NamespaceLabelAdopted,
	}
	unmanagedNamespaceAnnotations = []string{helm.ResourcePolicy}
)

// takeOverReleasedNamespaceFields moves the ownership of the labels and annotations that the release of
// the project applied to its main namespace from the field manager of the release to the field manager
// the controller applies the namespace with, and returns the managed fields after the move and whether
// anything moved.
//
// Helm writes with Update operations, under the name of the binary (naming.ReleaseFieldManager). A
// server-side apply removes a field it stops setting only when no other manager owns it, so without the
// move a label or annotation that the template no longer renders would stay on the namespace for good,
// where an upgrade of the release used to remove it. Only the keys the stored revisions hold move: the
// other writes of the controller to the namespace go under the same manager name, and their fields stay
// where they are. Of a namespace the template renders as unmanaged only the keys of the module move, as
// only they are applied on every reconcile. The Helm ownership metadata never moves: it goes with the
// stamp of the release. Nothing else in the entries changes.
func takeOverReleasedNamespaceFields(entries []metav1.ManagedFieldsEntry, released *helm.ReleasedNamespace, now metav1.Time) ([]metav1.ManagedFieldsEntry, bool, error) {
	wanted := releasedFieldSet(released)
	if wanted.Empty() {
		return entries, false, nil
	}

	result := make([]metav1.ManagedFieldsEntry, 0, len(entries)+1)
	taken := fieldpath.NewSet()
	for _, entry := range entries {
		if entry.Manager != naming.ReleaseFieldManager || entry.Operation != metav1.ManagedFieldsOperationUpdate || entry.Subresource != "" {
			result = append(result, entry)
			continue
		}
		owned, err := decodeFields(entry)
		if err != nil {
			return nil, false, err
		}
		moved := owned.Intersection(wanted)
		if moved.Empty() {
			result = append(result, entry)
			continue
		}
		taken = taken.Union(moved)
		rest := owned.Difference(moved)
		if rest.Empty() {
			// An entry that owns nothing more is left out, as the API server leaves it out.
			continue
		}
		if err := encodeFields(&entry, rest); err != nil {
			return nil, false, err
		}
		result = append(result, entry)
	}
	if taken.Empty() {
		return entries, false, nil
	}

	target := slices.IndexFunc(result, func(entry metav1.ManagedFieldsEntry) bool {
		return entry.Manager == naming.NamespaceFieldOwner && entry.Operation == metav1.ManagedFieldsOperationApply && entry.Subresource == ""
	})
	if target < 0 {
		result = append(result, metav1.ManagedFieldsEntry{
			Manager:    naming.NamespaceFieldOwner,
			Operation:  metav1.ManagedFieldsOperationApply,
			APIVersion: "v1",
			Time:       &now,
			FieldsType: "FieldsV1",
		})
		target = len(result) - 1
	} else {
		owned, err := decodeFields(result[target])
		if err != nil {
			return nil, false, err
		}
		taken = owned.Union(taken)
	}
	if err := encodeFields(&result[target], taken); err != nil {
		return nil, false, err
	}
	return result, true, nil
}

// releasedFieldSet is the set of the label and annotation fields of the released namespace that move.
func releasedFieldSet(released *helm.ReleasedNamespace) *fieldpath.Set {
	wanted := fieldpath.NewSet()
	if released == nil {
		return wanted
	}
	for _, key := range released.Labels {
		if key == helm.ResourceLabelManagedBy || released.Unmanaged && !slices.Contains(unmanagedNamespaceLabels, key) {
			continue
		}
		wanted.Insert(fieldpath.MakePathOrDie("metadata", "labels", key))
	}
	for _, key := range released.Annotations {
		if strings.HasPrefix(key, "meta.helm.sh/") || released.Unmanaged && !slices.Contains(unmanagedNamespaceAnnotations, key) {
			continue
		}
		wanted.Insert(fieldpath.MakePathOrDie("metadata", "annotations", key))
	}
	return wanted
}

func decodeFields(entry metav1.ManagedFieldsEntry) (*fieldpath.Set, error) {
	set := fieldpath.NewSet()
	if entry.FieldsV1 == nil {
		return set, nil
	}
	if err := set.FromJSON(bytes.NewReader(entry.FieldsV1.Raw)); err != nil {
		return nil, fmt.Errorf("decode the fields of the %s manager: %w", entry.Manager, err)
	}
	return set, nil
}

func encodeFields(entry *metav1.ManagedFieldsEntry, set *fieldpath.Set) error {
	raw, err := set.ToJSON()
	if err != nil {
		return fmt.Errorf("encode the fields of the %s manager: %w", entry.Manager, err)
	}
	entry.FieldsV1 = &metav1.FieldsV1{Raw: raw}
	return nil
}
