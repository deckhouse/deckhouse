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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	toolscache "k8s.io/client-go/tools/cache"

	"controller/internal/helm"
)

// The cache keeps no managedFields of a Namespace, which a whole-object update would write back, and keeps
// in the metadata of a namespace only the apply entries of the field managers of the controller.
func TestNamespaceCacheTransform(t *testing.T) {
	entries := func() []metav1.ManagedFieldsEntry {
		update := applyEntry(mainNamespaceCreateFieldOwner, map[string]string{"a": "b"}, nil)
		update.Operation = metav1.ManagedFieldsOperationUpdate
		return []metav1.ManagedFieldsEntry{
			applyEntry("kubectl", map[string]string{"a": "b"}, nil),
			applyEntry(mainNamespaceFieldOwner, map[string]string{"a": "b"}, nil),
			update,
			applyEntry(keepFieldOwner, nil, map[string]string{helm.ResourcePolicy: helm.ResourcePolicyKeep}),
		}
	}
	transform := NamespaceCacheTransform()

	typed, err := transform(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", ManagedFields: entries()}})
	require.NoError(t, err)
	assert.Nil(t, typed.(*corev1.Namespace).ManagedFields, "a Namespace keeps none")

	object := new(unstructured.Unstructured)
	object.SetManagedFields(entries())
	plain, err := transform(object)
	require.NoError(t, err)
	assert.Nil(t, plain.(*unstructured.Unstructured).GetManagedFields(), "an unstructured Namespace keeps none")

	metadata, err := transform(&metav1.PartialObjectMetadata{ObjectMeta: metav1.ObjectMeta{Name: "proj", ManagedFields: entries()}})
	require.NoError(t, err)
	kept := metadata.(*metav1.PartialObjectMetadata).ManagedFields
	require.Len(t, kept, 3, "the entries of the controller, the one of the create included")
	assert.Equal(t, mainNamespaceFieldOwner, kept[0].Manager)
	assert.Equal(t, mainNamespaceCreateFieldOwner, kept[1].Manager)
	assert.Equal(t, keepFieldOwner, kept[2].Manager)

	gone := toolscache.DeletedFinalStateUnknown{Key: "proj"}
	same, err := transform(gone)
	require.NoError(t, err)
	assert.Equal(t, gone, same)
}

// appliedAlready takes an apply for one that changes nothing only when nothing else can be.
func TestAppliedAlready(t *testing.T) {
	want := func() *unstructured.Unstructured {
		object := new(unstructured.Unstructured)
		object.SetAPIVersion("v1")
		object.SetKind("Namespace")
		object.SetName("proj")
		object.SetLabels(map[string]string{"a": "b"})
		return object
	}
	live := func(entries ...metav1.ManagedFieldsEntry) *metav1.PartialObjectMetadata {
		return &metav1.PartialObjectMetadata{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "uid", Labels: map[string]string{"a": "b"}, ManagedFields: entries}}
	}
	raw := func(fields string) metav1.ManagedFieldsEntry {
		return metav1.ManagedFieldsEntry{Manager: mainNamespaceFieldOwner, Operation: metav1.ManagedFieldsOperationApply, FieldsType: "FieldsV1", FieldsV1: &metav1.FieldsV1{Raw: []byte(fields)}}
	}

	tests := []struct {
		name string
		live *metav1.PartialObjectMetadata
		want *unstructured.Unstructured
		uid  string
		ok   bool
	}{
		{name: "the entry owns the label", live: live(raw(`{"f:metadata":{"f:labels":{"f:a":{}}}}`)), want: want(), ok: true},
		{name: "the set markers of the API server", live: live(raw(`{".":{},"f:metadata":{".":{},"f:labels":{".":{},"f:a":{}}}}`)), want: want(), ok: true},
		{name: "the entry owns a field besides", live: live(raw(`{"f:metadata":{"f:labels":{"f:a":{}},"f:finalizers":{}}}`)), want: want()},
		{name: "the entry owns the spec", live: live(raw(`{"f:metadata":{"f:labels":{"f:a":{}}},"f:spec":{}}`)), want: want()},
		{name: "fields that do not read", live: live(raw(`{"f:metadata":[]}`)), want: want()},
		{
			name: "the apply carries more than metadata",
			live: live(raw(`{"f:metadata":{"f:labels":{"f:a":{}}}}`)),
			want: func() *unstructured.Unstructured {
				object := want()
				object.Object["spec"] = map[string]any{"finalizers": []any{"kubernetes"}}
				return object
			}(),
		},
		{name: "no entry and nothing to apply", live: live(), want: func() *unstructured.Unstructured { o := want(); o.SetLabels(nil); return o }(), ok: true},
		{name: "no entry", live: live(), want: want()},
		{name: "no UID to apply for", live: live(raw(`{"f:metadata":{"f:labels":{"f:a":{}}}}`)), want: want(), uid: "-"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			uid := "uid"
			if tt.uid == "-" {
				uid = ""
			}
			assert.Equal(t, tt.ok, appliedAlready(tt.live, tt.want, types.UID(uid), mainNamespaceFieldOwner))
		})
	}
}
