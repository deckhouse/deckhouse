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

package migration

import (
	"context"
	"fmt"
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"controller/apis/deckhouse.io/v1alpha3"
)

const modeKey = v1alpha3.LabelManagedThroughNamespace

// modeCluster is a fake cluster that records the writes made to it, in order.
type modeCluster struct {
	client.Client
	writes []string
}

func newModeCluster(t *testing.T, objects ...client.Object) *modeCluster {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, v1alpha3.AddToScheme(scheme))
	mc := &modeCluster{}
	mc.Client = fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).
		WithInterceptorFuncs(interceptor.Funcs{
			Update: func(ctx context.Context, c client.WithWatch, object client.Object, opts ...client.UpdateOption) error {
				mc.writes = append(mc.writes, fmt.Sprintf("update %T", object))
				return c.Update(ctx, object, opts...)
			},
			Delete: func(ctx context.Context, c client.WithWatch, object client.Object, opts ...client.DeleteOption) error {
				mc.writes = append(mc.writes, fmt.Sprintf("delete %T", object))
				return c.Delete(ctx, object, opts...)
			},
		}).Build()
	return mc
}

func (mc *modeCluster) project(t *testing.T) (*v1alpha3.Project, bool) {
	t.Helper()
	project := new(v1alpha3.Project)
	err := mc.Get(context.Background(), client.ObjectKey{Name: "proj"}, project)
	if apierrors.IsNotFound(err) {
		return nil, false
	}
	require.NoError(t, err)
	return project, true
}

func (mc *modeCluster) namespace(t *testing.T) *corev1.Namespace {
	t.Helper()
	namespace := new(corev1.Namespace)
	require.NoError(t, mc.Get(context.Background(), client.ObjectKey{Name: "proj"}, namespace))
	return namespace
}

// projectInMode is a project an earlier version made for the uid-proj namespace and manages through it,
// with the spec the controller wrote at generation 2.
func projectInMode() *v1alpha3.Project {
	return &v1alpha3.Project{
		ObjectMeta: metav1.ObjectMeta{
			Name: "proj", UID: "proj-uid", Generation: 2,
			Labels: map[string]string{modeKey: "true"},
			Annotations: map[string]string{
				v1alpha3.ProjectAnnotationAdoptedNamespaceUID: "uid-proj",
				v1alpha3.ProjectAnnotationAdoptedGeneration:   "2",
			},
		},
		Spec: v1alpha3.ProjectSpec{ProjectTemplateName: "default", Parameters: map[string]any{
			"networkPolicy": "NotRestricted", "podSecurityProfile": "Baseline",
			"extendedMonitoringEnabled": false, "requiredRequests": false,
		}},
	}
}

// namespaceInMode is the namespace of projectInMode, whose pod policy was changed to restricted on the
// namespace after the controller last took it into the project.
func namespaceInMode() *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: "proj", UID: "uid-proj",
		Labels: map[string]string{
			modeKey: "true", v1alpha3.ResourceLabelProject: "proj",
			"security.deckhouse.io/pod-policy": "restricted",
		},
	}}
}

func exit(t *testing.T, mc *modeCluster) (*v1alpha3.Project, bool) {
	t.Helper()
	project, ok := mc.project(t)
	require.True(t, ok)
	gone, err := ExitNamespaceMode(context.Background(), mc, mc, logr.Discard(), project)
	require.NoError(t, err)
	return project, gone
}

func TestExitNamespaceMode_TakesTheNamespaceIntoTheProjectOnceAndEndsTheMode(t *testing.T) {
	mc := newModeCluster(t, projectInMode(), namespaceInMode())

	_, gone := exit(t, mc)

	require.False(t, gone)
	stored, ok := mc.project(t)
	require.True(t, ok)
	assert.Equal(t, "Restricted", stored.Spec.Parameters["podSecurityProfile"], "the change made on the namespace is not lost")
	assert.NotContains(t, stored.Labels, modeKey)
	assert.NotContains(t, stored.Annotations, v1alpha3.ProjectAnnotationAdoptedGeneration)
	assert.Equal(t, "uid-proj", stored.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID], "the UID of the namespace stays")
	assert.NotContains(t, mc.namespace(t).Labels, modeKey)
	assert.Equal(t, []string{"update *v1alpha3.Project", "update *v1.Namespace", "update *v1alpha3.Project"}, mc.writes,
		"the spec first, then the namespace leaves the mode before the project")

	mc.writes = nil
	_, gone = exit(t, mc)
	assert.False(t, gone)
	assert.Empty(t, mc.writes, "a second pass writes nothing")
}

func TestExitNamespaceMode_EndsTheModeWithoutTakingTheNamespace(t *testing.T) {
	changedSpec := projectInMode()
	changedSpec.Generation = 3
	unrecorded := projectInMode()
	delete(unrecorded.Annotations, v1alpha3.ProjectAnnotationAdoptedGeneration)
	unlabelledNamespace := namespaceInMode()
	delete(unlabelledNamespace.Labels, modeKey)
	withProjectNamespace := &v1alpha3.ProjectNamespace{ObjectMeta: metav1.ObjectMeta{Name: "extra", Namespace: "proj"}}

	tests := []struct {
		name    string
		objects []client.Object
	}{
		{name: "the spec was changed after the controller wrote it", objects: []client.Object{changedSpec, namespaceInMode()}},
		{name: "no generation is recorded", objects: []client.Object{unrecorded, namespaceInMode()}},
		{name: "the namespace left the mode first", objects: []client.Object{projectInMode(), unlabelledNamespace}},
		{name: "the project has a ProjectNamespace", objects: []client.Object{projectInMode(), namespaceInMode(), withProjectNamespace}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mc := newModeCluster(t, tt.objects...)

			_, gone := exit(t, mc)

			require.False(t, gone)
			stored, ok := mc.project(t)
			require.True(t, ok)
			assert.Equal(t, "Baseline", stored.Spec.Parameters["podSecurityProfile"], "the spec stays as it is")
			assert.NotContains(t, stored.Labels, modeKey)
			assert.NotContains(t, stored.Annotations, v1alpha3.ProjectAnnotationAdoptedGeneration)
			assert.NotContains(t, mc.namespace(t).Labels, modeKey)
		})
	}
}

func TestExitNamespaceMode_DeletesAProjectWhoseNamespaceWasDeletedThroughTheMode(t *testing.T) {
	terminating := namespaceInMode()
	now := metav1.Now()
	terminating.DeletionTimestamp = &now
	terminating.Finalizers = []string{"kubernetes"}
	createdAgain := namespaceInMode()
	createdAgain.UID = "uid-new"
	delete(createdAgain.Labels, modeKey)

	tests := []struct {
		name    string
		objects []client.Object
	}{
		{name: "the namespace is gone", objects: []client.Object{projectInMode()}},
		{name: "the namespace is terminating", objects: []client.Object{projectInMode(), terminating}},
		{name: "the namespace was created again", objects: []client.Object{projectInMode(), createdAgain}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mc := newModeCluster(t, tt.objects...)

			_, gone := exit(t, mc)

			assert.True(t, gone)
			_, ok := mc.project(t)
			assert.False(t, ok, "the project is deleted")
			assert.Equal(t, []string{"delete *v1alpha3.Project"}, mc.writes, "nothing else is written")
		})
	}
}

// A project whose spec was changed after the controller last wrote it had left the mode: the namespace
// it no longer has does not take it away.
func TestExitNamespaceMode_KeepsAProjectThatHadLeftTheModeWithoutItsNamespace(t *testing.T) {
	changedSpec := projectInMode()
	changedSpec.Generation = 3
	unrecorded := projectInMode()
	delete(unrecorded.Annotations, v1alpha3.ProjectAnnotationAdoptedGeneration)

	for name, project := range map[string]*v1alpha3.Project{"the spec was changed": changedSpec, "no generation is recorded": unrecorded} {
		t.Run(name, func(t *testing.T) {
			mc := newModeCluster(t, project)

			_, gone := exit(t, mc)

			assert.False(t, gone)
			stored, ok := mc.project(t)
			require.True(t, ok, "the project stays")
			assert.NotContains(t, stored.Labels, modeKey)
			assert.NotContains(t, stored.Annotations, v1alpha3.ProjectAnnotationAdoptedGeneration)
		})
	}
}

func TestExitNamespaceMode_TakesTheLabelOffANamespaceItsProjectLeftBehind(t *testing.T) {
	project := projectInMode()
	delete(project.Labels, modeKey)
	delete(project.Annotations, v1alpha3.ProjectAnnotationAdoptedGeneration)
	mc := newModeCluster(t, project, namespaceInMode())

	_, gone := exit(t, mc)

	assert.False(t, gone)
	assert.NotContains(t, mc.namespace(t).Labels, modeKey)
	assert.Equal(t, []string{"update *v1.Namespace"}, mc.writes)
}

func TestExitNamespaceMode_WritesNothingWithoutTheMode(t *testing.T) {
	project := projectInMode()
	delete(project.Labels, modeKey)
	delete(project.Annotations, v1alpha3.ProjectAnnotationAdoptedGeneration)
	namespace := namespaceInMode()
	delete(namespace.Labels, modeKey)
	mc := newModeCluster(t, project, namespace)

	_, gone := exit(t, mc)

	assert.False(t, gone)
	assert.Empty(t, mc.writes)
}
