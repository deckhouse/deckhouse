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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"controller/apis/deckhouse.io/v1alpha3"
)

// manualProject is a project made by hand: it records no UID of its namespace.
func manualProject() *v1alpha3.Project {
	return &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "proj-uid"}}
}

// labelledNamespace is the main namespace of the project, with the project label, of the UID.
func labelledNamespace(uid types.UID) *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name:   "proj",
		UID:    uid,
		Labels: map[string]string{v1alpha3.ResourceLabelProject: "proj"},
	}}
}

func TestOwnsNamespace(t *testing.T) {
	tests := []struct {
		name     string
		project  *v1alpha3.Project
		expected bool
	}{
		{name: "adopted project, the recorded namespace", project: adoptedProject("uid-new"), expected: true},
		{name: "adopted project, a namespace created again under the name", project: adoptedProject("uid-old"), expected: false},
		{name: "project made by hand, by the label", project: manualProject(), expected: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, ownsNamespace(tt.project, labelledNamespace("uid-new")))
		})
	}
}

func TestRecordTheNamespaceTakenOver_RecordsTheUIDOfANamespaceCreatedAgain(t *testing.T) {
	ctx := context.Background()
	m, c := newManager(t, adoptedProject("uid-old"), labelledNamespace("uid-new"))
	m.apiReader = c
	project := new(v1alpha3.Project)
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: "proj"}, project))

	require.NoError(t, m.recordTheNamespaceTakenOver(ctx, project))

	stored := new(v1alpha3.Project)
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: "proj"}, stored))
	assert.Equal(t, "uid-new", stored.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID])
	assert.Equal(t, "uid-new", project.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID],
		"the reconcile goes on with the project it wrote")
}

func TestRecordTheNamespaceTakenOver_LeavesTheProjectAlone(t *testing.T) {
	terminating := labelledNamespace("uid-new")
	now := metav1.Now()
	terminating.DeletionTimestamp = &now
	terminating.Finalizers = []string{"kubernetes"}

	tests := []struct {
		name    string
		objects []client.Object
	}{
		{name: "no namespace", objects: []client.Object{adoptedProject("uid-old")}},
		{name: "the recorded namespace", objects: []client.Object{adoptedProject("uid-old"), labelledNamespace("uid-old")}},
		{name: "a terminating namespace", objects: []client.Object{adoptedProject("uid-old"), terminating}},
		{name: "a project made by hand", objects: []client.Object{manualProject(), labelledNamespace("uid-new")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			m, c := newManager(t, tt.objects...)
			m.apiReader = c
			project := new(v1alpha3.Project)
			require.NoError(t, c.Get(ctx, client.ObjectKey{Name: "proj"}, project))
			before := project.ResourceVersion

			require.NoError(t, m.recordTheNamespaceTakenOver(ctx, project))

			stored := new(v1alpha3.Project)
			require.NoError(t, c.Get(ctx, client.ObjectKey{Name: "proj"}, stored))
			assert.Equal(t, before, stored.ResourceVersion, "nothing is written")
		})
	}
}
