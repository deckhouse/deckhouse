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

package template

import (
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/tools/cache"
)

func TestInformerTransforms(t *testing.T) {
	spec := map[string]any{"registry": map[string]any{
		"repo": "registry.example.io/modules",
		"ca":   "-----BEGIN CERTIFICATE-----",
	}}
	newObject := func() *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "deckhouse.io/v1alpha1",
			"kind":       "ModuleSource",
			"metadata": map[string]any{
				"name":          "example",
				"managedFields": []any{map[string]any{"manager": "deckhouse"}},
			},
			"spec":   spec,
			"status": map[string]any{"modules": []any{"a", "b"}},
		}}
	}

	tests := []struct {
		name       string
		transform  cache.TransformFunc
		keepStatus bool
	}{
		{name: "managedFields", transform: dropManagedFields, keepStatus: true},
		{name: "managedFields and status", transform: dropManagedFieldsAndStatus},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			obj, err := tt.transform(newObject())
			require.NoError(t, err)

			got := obj.(*unstructured.Unstructured)
			require.Nil(t, got.GetManagedFields())
			require.Equal(t, "example", got.GetName())
			require.Equal(t, spec, got.Object["spec"])
			_, hasStatus := got.Object["status"]
			require.Equal(t, tt.keepStatus, hasStatus)

			var ms ModuleSource
			require.NoError(t, fromUnstructured(got, &ms))
			require.Equal(t, "-----BEGIN CERTIFICATE-----", ms.Spec.Registry.CA)
		})
	}
}
