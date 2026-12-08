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
	"context"
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"controller/apis/deckhouse.io/v1alpha2"
	"controller/apis/deckhouse.io/v1alpha3"
)

// A reconcile of a template -- on a start, a change of leader or a change of the template -- writes no
// project: the project controller wakes the projects that fall behind it. It used to put the require-sync
// annotation on every project of the template, two writes and a reconcile each.
func TestHandle_WritesNoProject(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, v1alpha2.AddToScheme(scheme))
	require.NoError(t, v1alpha3.AddToScheme(scheme))
	template := &v1alpha2.ProjectTemplate{ObjectMeta: metav1.ObjectMeta{Name: "default", Generation: 2}}
	var projectWrites int
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&v1alpha2.ProjectTemplate{}).
		WithObjects(template,
			&v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "a", Labels: map[string]string{v1alpha3.ResourceLabelTemplate: "default"}}},
			&v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "b", Labels: map[string]string{v1alpha3.ResourceLabelTemplate: "default"}}},
		).
		WithInterceptorFuncs(interceptor.Funcs{
			Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
				if _, ok := obj.(*v1alpha3.Project); ok {
					projectWrites++
				}
				return c.Update(ctx, obj, opts...)
			},
			Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
				if _, ok := obj.(*v1alpha3.Project); ok {
					projectWrites++
				}
				return c.Patch(ctx, obj, patch, opts...)
			},
		}).Build()

	current := new(v1alpha2.ProjectTemplate)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "default"}, current))
	_, err := New(c, logr.Discard()).Handle(context.Background(), current)
	require.NoError(t, err)

	assert.Zero(t, projectWrites)
	got := new(v1alpha2.ProjectTemplate)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "default"}, got))
	assert.True(t, got.Status.Ready)
}
