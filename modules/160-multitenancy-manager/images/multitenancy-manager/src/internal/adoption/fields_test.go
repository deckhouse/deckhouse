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
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	k8sfake "k8s.io/client-go/kubernetes/fake"

	"controller/internal/helm"
	"controller/internal/naming"
)

// After the namespace leaves the release, the apply of the controller removes a label or annotation the
// template stops rendering, as an upgrade of the release did, and only those: what the other writes of
// the controller and other managers set stays. The clientset keeps managedFields with the
// structured-merge-diff rules of the API server.
func TestTakeOverReleasedNamespaceFields_TheApplyRemovesWhatTheTemplateDrops(t *testing.T) {
	for _, appliedBefore := range []bool{false, true} {
		name := "the first apply comes after the move"
		if appliedBefore {
			name = "an apply ran before the move"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			namespaces := k8sfake.NewClientset().CoreV1().Namespaces()
			apply := func(labels, annotations map[string]string) {
				t.Helper()
				_, err := namespaces.Apply(ctx, corev1ac.Namespace("proj").WithLabels(labels).WithAnnotations(annotations),
					metav1.ApplyOptions{FieldManager: naming.NamespaceFieldOwner, Force: true})
				require.NoError(t, err)
			}

			// Helm installs the namespace of the release, under the name of the binary.
			_, err := namespaces.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
				Name: "proj",
				Labels: map[string]string{
					"heritage": "multitenancy-manager",
					"extended-monitoring.deckhouse.io/enabled": "",
				},
				Annotations: map[string]string{"scheduler.alpha.kubernetes.io/node-selector": "role=app"},
			}}, metav1.CreateOptions{FieldManager: naming.ReleaseFieldManager})
			require.NoError(t, err)
			// Another write of the controller, under the same manager, and a label of somebody else.
			live, err := namespaces.Get(ctx, "proj", metav1.GetOptions{})
			require.NoError(t, err)
			live.Labels["projects.deckhouse.io/quota"] = "pending"
			_, err = namespaces.Update(ctx, live, metav1.UpdateOptions{FieldManager: naming.ReleaseFieldManager})
			require.NoError(t, err)
			live, err = namespaces.Get(ctx, "proj", metav1.GetOptions{})
			require.NoError(t, err)
			live.Labels["team"] = "a"
			_, err = namespaces.Update(ctx, live, metav1.UpdateOptions{FieldManager: "kubectl-label"})
			require.NoError(t, err)

			if appliedBefore {
				apply(map[string]string{"heritage": "multitenancy-manager", "extended-monitoring.deckhouse.io/enabled": ""},
					map[string]string{"scheduler.alpha.kubernetes.io/node-selector": "role=app"})
			}

			live, err = namespaces.Get(ctx, "proj", metav1.GetOptions{})
			require.NoError(t, err)
			fields, moved, err := takeOverReleasedNamespaceFields(live.ManagedFields, &helm.ReleasedNamespace{
				Labels:      []string{"extended-monitoring.deckhouse.io/enabled", "heritage"},
				Annotations: []string{"scheduler.alpha.kubernetes.io/node-selector"},
			}, metav1.Now())
			require.NoError(t, err)
			require.True(t, moved)
			live.ManagedFields = fields
			_, err = namespaces.Update(ctx, live, metav1.UpdateOptions{FieldManager: naming.ReleaseFieldManager})
			require.NoError(t, err)

			// The template stops rendering the monitoring label and the node selector.
			apply(map[string]string{"heritage": "multitenancy-manager"}, nil)

			got, err := namespaces.Get(ctx, "proj", metav1.GetOptions{})
			require.NoError(t, err)
			assert.Equal(t, map[string]string{
				"heritage":                    "multitenancy-manager",
				"projects.deckhouse.io/quota": "pending",
				"team":                        "a",
			}, got.Labels)
			assert.Empty(t, got.Annotations)
		})
	}
}

// A main namespace the template renders as unmanaged gets the labels of the template once, and every
// later apply carries only the keys of the module: the move hands over only those, and the labels of the
// template stay on the namespace after the apply.
func TestTakeOverReleasedNamespaceFields_AnUnmanagedNamespaceKeepsTheLabelsOfTheTemplate(t *testing.T) {
	ctx := context.Background()
	namespaces := k8sfake.NewClientset().CoreV1().Namespaces()
	_, err := namespaces.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: "proj",
		Labels: map[string]string{
			"projects.deckhouse.io/project":          "proj",
			"projects.deckhouse.io/project-template": "tmpl",
			"projects.deckhouse.io/unmanaged":        "",
			"security.deckhouse.io/pod-policy":       "restricted",
		},
		Annotations: map[string]string{helm.ResourcePolicy: helm.ResourcePolicyKeep},
	}}, metav1.CreateOptions{FieldManager: naming.ReleaseFieldManager})
	require.NoError(t, err)

	_, err = namespaces.Apply(ctx, corev1ac.Namespace("proj").WithAnnotations(map[string]string{helm.ResourcePolicy: helm.ResourcePolicyKeep}),
		metav1.ApplyOptions{FieldManager: naming.KeepFieldOwner, Force: true})
	require.NoError(t, err)
	live, err := namespaces.Get(ctx, "proj", metav1.GetOptions{})
	require.NoError(t, err)
	fields, moved, err := takeOverReleasedNamespaceFields(live.ManagedFields, &helm.ReleasedNamespace{
		Labels: []string{"projects.deckhouse.io/project", "projects.deckhouse.io/project-template",
			"projects.deckhouse.io/unmanaged", "security.deckhouse.io/pod-policy"},
		Annotations: []string{helm.ResourcePolicy},
		Unmanaged:   true,
	}, metav1.Now())
	require.NoError(t, err)
	require.True(t, moved)
	live.ManagedFields = fields
	_, err = namespaces.Update(ctx, live, metav1.UpdateOptions{FieldManager: naming.ReleaseFieldManager})
	require.NoError(t, err)

	// the apply of every reconcile of such a project: the keys of the module only
	_, err = namespaces.Apply(ctx, corev1ac.Namespace("proj").
		WithLabels(map[string]string{"projects.deckhouse.io/project": "proj", "projects.deckhouse.io/project-template": "tmpl",
			"projects.deckhouse.io/namespace-outside-release": "true"}),
		metav1.ApplyOptions{FieldManager: naming.NamespaceFieldOwner, Force: true})
	require.NoError(t, err)

	got, err := namespaces.Get(ctx, "proj", metav1.GetOptions{})
	require.NoError(t, err)
	assert.Equal(t, "restricted", got.Labels["security.deckhouse.io/pod-policy"], "the labels of the template stay")
	require.Equal(t, helm.ResourcePolicyKeep, got.Annotations[helm.ResourcePolicy])
	keep, err := corev1ac.ExtractNamespace(got, naming.KeepFieldOwner)
	require.NoError(t, err)
	require.Equal(t, helm.ResourcePolicyKeep, keep.Annotations[helm.ResourcePolicy])
	applied, err := corev1ac.ExtractNamespace(got, naming.NamespaceFieldOwner)
	require.NoError(t, err)
	require.NotContains(t, applied.Annotations, helm.ResourcePolicy)
	assert.Contains(t, got.Labels, "projects.deckhouse.io/unmanaged")
}

func TestTakeOverReleasedNamespaceFields(t *testing.T) {
	fields := func(raw string) *metav1.FieldsV1 { return &metav1.FieldsV1{Raw: []byte(raw)} }
	released := &helm.ReleasedNamespace{Labels: []string{"a"}, Annotations: []string{"n"}}
	now := metav1.Now()
	release := naming.ReleaseFieldManager

	t.Run("nothing of the release is owned", func(t *testing.T) {
		entries := []metav1.ManagedFieldsEntry{
			{Manager: release, Operation: metav1.ManagedFieldsOperationUpdate, APIVersion: "v1", FieldsType: "FieldsV1",
				FieldsV1: fields(`{"f:metadata":{"f:labels":{"f:other":{}}}}`)},
			{Manager: "kubectl", Operation: metav1.ManagedFieldsOperationUpdate, APIVersion: "v1", FieldsType: "FieldsV1",
				FieldsV1: fields(`{"f:metadata":{"f:labels":{"f:a":{}}}}`)},
		}
		got, moved, err := takeOverReleasedNamespaceFields(entries, released, now)
		require.NoError(t, err)
		assert.False(t, moved)
		assert.Equal(t, entries, got)
	})

	t.Run("no release", func(t *testing.T) {
		entries := []metav1.ManagedFieldsEntry{{Manager: release, Operation: metav1.ManagedFieldsOperationUpdate,
			FieldsV1: fields(`{"f:metadata":{"f:labels":{"f:a":{}}}}`)}}
		got, moved, err := takeOverReleasedNamespaceFields(entries, nil, now)
		require.NoError(t, err)
		assert.False(t, moved)
		assert.Equal(t, entries, got)
	})

	t.Run("moved into the apply entry, the rest stays", func(t *testing.T) {
		entries := []metav1.ManagedFieldsEntry{
			{Manager: release, Operation: metav1.ManagedFieldsOperationUpdate, APIVersion: "v1", FieldsType: "FieldsV1",
				FieldsV1: fields(`{"f:metadata":{"f:annotations":{"f:n":{}},"f:labels":{"f:a":{},"f:other":{}}}}`)},
			{Manager: naming.NamespaceFieldOwner, Operation: metav1.ManagedFieldsOperationApply, APIVersion: "v1", FieldsType: "FieldsV1",
				FieldsV1: fields(`{"f:metadata":{"f:labels":{"f:heritage":{}}}}`)},
			{Manager: release, Operation: metav1.ManagedFieldsOperationUpdate, APIVersion: "v1", FieldsType: "FieldsV1", Subresource: "status",
				FieldsV1: fields(`{"f:metadata":{"f:labels":{"f:a":{}}}}`)},
		}
		got, moved, err := takeOverReleasedNamespaceFields(entries, released, now)
		require.NoError(t, err)
		require.True(t, moved)
		require.Len(t, got, 3)
		assert.JSONEq(t, `{"f:metadata":{"f:labels":{"f:other":{}}}}`, string(got[0].FieldsV1.Raw))
		assert.JSONEq(t, `{"f:metadata":{"f:annotations":{"f:n":{}},"f:labels":{"f:a":{},"f:heritage":{}}}}`, string(got[1].FieldsV1.Raw))
		assert.Equal(t, entries[2], got[2], "an entry of a subresource is not the release's")
	})

	t.Run("an entry left with nothing goes, and the apply entry is made", func(t *testing.T) {
		entries := []metav1.ManagedFieldsEntry{
			{Manager: release, Operation: metav1.ManagedFieldsOperationUpdate, APIVersion: "v1", FieldsType: "FieldsV1",
				FieldsV1: fields(`{"f:metadata":{"f:labels":{"f:a":{}}}}`)},
		}
		got, moved, err := takeOverReleasedNamespaceFields(entries, released, now)
		require.NoError(t, err)
		require.True(t, moved)
		require.Len(t, got, 1)
		assert.Equal(t, naming.NamespaceFieldOwner, got[0].Manager)
		assert.Equal(t, metav1.ManagedFieldsOperationApply, got[0].Operation)
		assert.Equal(t, "v1", got[0].APIVersion)
		assert.Equal(t, "FieldsV1", got[0].FieldsType)
		assert.JSONEq(t, `{"f:metadata":{"f:labels":{"f:a":{}}}}`, string(got[0].FieldsV1.Raw))
	})

	t.Run("the Helm ownership metadata is not handed over", func(t *testing.T) {
		entries := []metav1.ManagedFieldsEntry{
			{Manager: release, Operation: metav1.ManagedFieldsOperationUpdate, APIVersion: "v1", FieldsType: "FieldsV1",
				FieldsV1: fields(`{"f:metadata":{"f:labels":{"f:app.kubernetes.io/managed-by":{}}}}`)},
		}
		got, moved, err := takeOverReleasedNamespaceFields(entries,
			&helm.ReleasedNamespace{Labels: []string{"app.kubernetes.io/managed-by"}}, now)
		require.NoError(t, err)
		assert.False(t, moved)
		assert.Equal(t, entries, got)
	})

	t.Run("an entry that does not decode", func(t *testing.T) {
		entries := []metav1.ManagedFieldsEntry{{Manager: release, Operation: metav1.ManagedFieldsOperationUpdate,
			FieldsV1: fields(`not json`)}}
		_, _, err := takeOverReleasedNamespaceFields(entries, released, now)
		require.Error(t, err)
	})
}
