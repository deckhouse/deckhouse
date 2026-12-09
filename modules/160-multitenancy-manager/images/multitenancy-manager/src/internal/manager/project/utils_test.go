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
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	"k8s.io/apimachinery/pkg/types"
	clienttesting "k8s.io/client-go/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"controller/apis/deckhouse.io/v1alpha1"
	"controller/apis/deckhouse.io/v1alpha2"
	"controller/apis/deckhouse.io/v1alpha3"
)

// ownershipFixture uses the field sets recorded by the test's API-server emulation.
func ownershipFixture(scheme *runtime.Scheme) *fake.ClientBuilder {
	tracker := clienttesting.NewObjectTracker(scheme, serializer.NewCodecFactory(scheme).UniversalDecoder())
	return fake.NewClientBuilder().WithScheme(scheme).WithObjectTracker(tracker).WithReturnManagedFields()
}

// withApplyAsPatch routes unstructured Apply calls through the same simulated API
// request as an apply PATCH, including the field manager and ownership options.
func withApplyAsPatch(f interceptor.Funcs) interceptor.Funcs {
	f.Apply = func(ctx context.Context, c client.WithWatch, config runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
		u, ok := config.(runtime.Unstructured)
		if !ok {
			return fmt.Errorf("unexpected apply configuration %T", config)
		}
		obj := &unstructured.Unstructured{Object: u.UnstructuredContent()}
		data, err := json.Marshal(obj)
		if err != nil {
			return err
		}
		options := (&client.ApplyOptions{}).ApplyOptions(opts)
		return f.Patch(ctx, c, obj, client.RawPatch(types.ApplyPatchType, data),
			&client.PatchOptions{FieldManager: options.FieldManager, Force: options.Force, DryRun: options.DryRun})
	}
	return f
}

// writes counts the requests that would write an object or its status -- creates, updates, patches and
// deletes, a delete of an object that is not there included -- once counting is on.
type writes struct {
	counting bool
	made     []string
}

// funcs counts the writes and passes every request on to next, or to the client where next has no
// function for it.
func (w *writes) funcs(next interceptor.Funcs) interceptor.Funcs {
	record := func(verb string, object client.Object) {
		if w.counting {
			w.made = append(w.made, fmt.Sprintf("%s %T %s", verb, object, object.GetName()))
		}
	}
	return withApplyAsPatch(interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, object client.Object, opts ...client.CreateOption) error {
			record("create", object)
			if next.Create != nil {
				return next.Create(ctx, c, object, opts...)
			}
			return c.Create(ctx, object, opts...)
		},
		Update: func(ctx context.Context, c client.WithWatch, object client.Object, opts ...client.UpdateOption) error {
			record("update", object)
			if next.Update != nil {
				return next.Update(ctx, c, object, opts...)
			}
			return c.Update(ctx, object, opts...)
		},
		Patch: func(ctx context.Context, c client.WithWatch, object client.Object, patch client.Patch, opts ...client.PatchOption) error {
			record("patch", object)
			if next.Patch != nil {
				return next.Patch(ctx, c, object, patch, opts...)
			}
			return c.Patch(ctx, object, patch, opts...)
		},
		Delete: func(ctx context.Context, c client.WithWatch, object client.Object, opts ...client.DeleteOption) error {
			record("delete", object)
			if next.Delete != nil {
				return next.Delete(ctx, c, object, opts...)
			}
			return c.Delete(ctx, object, opts...)
		},
		SubResourceUpdate: func(ctx context.Context, c client.Client, subResource string, object client.Object, opts ...client.SubResourceUpdateOption) error {
			record("update "+subResource, object)
			return c.SubResource(subResource).Update(ctx, object, opts...)
		},
		SubResourcePatch: func(ctx context.Context, c client.Client, subResource string, object client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
			record("patch "+subResource, object)
			return c.SubResource(subResource).Patch(ctx, object, patch, opts...)
		},
	})
}

// countingManager builds a manager over the given objects whose client counts the writes made once counting
// is on.
func countingManager(t *testing.T, objs ...client.Object) (*Manager, client.Client, *writes) {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, rbacv1.AddToScheme, v1alpha1.AddToScheme, v1alpha2.AddToScheme, v1alpha3.AddToScheme} {
		require.NoError(t, add(scheme))
	}
	counted := new(writes)
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).
		WithStatusSubresource(&v1alpha3.Project{}).
		WithInterceptorFuncs(counted.funcs(interceptor.Funcs{})).Build()
	return New(c, nil, logr.Discard()), c, counted
}

// A virtual project that is as it should be is not written on a start of the controller; one that is not
// is.
func TestEnsureProject_WritesOnlyAChangedProject(t *testing.T) {
	ctx := context.Background()
	desired := func() *v1alpha3.Project {
		return &v1alpha3.Project{
			ObjectMeta: metav1.ObjectMeta{Name: DefaultProjectName, Labels: map[string]string{v1alpha3.ProjectLabelVirtualProject: "true"}},
			Spec:       v1alpha3.ProjectSpec{ProjectTemplateName: VirtualTemplate, Description: "This is a virtual project"},
		}
	}
	m, c, counted := countingManager(t, desired())
	counted.counting = true

	require.NoError(t, m.ensureProject(ctx, desired()))
	assert.Equal(t, []string{"create *v1alpha3.Project default"}, counted.made, "only the create that finds the project")

	changed := desired()
	changed.Spec.Description = "changed"
	counted.made = nil
	require.NoError(t, m.ensureProject(ctx, changed))
	assert.Equal(t, []string{"create *v1alpha3.Project default", "update *v1alpha3.Project default"}, counted.made)
	got := new(v1alpha3.Project)
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: DefaultProjectName}, got))
	assert.Equal(t, "changed", got.Spec.Description)
}

// The status is written only when it changes. A condition that keeps its status keeps the
// lastTransitionTime of the stored one, and the lastProbeTime too when its message is the same.
func TestUpdateProjectStatus_WritesOnlyAChange(t *testing.T) {
	hourAgo := metav1.NewTime(time.Now().Add(-time.Hour).Truncate(time.Second))
	stored := func() *v1alpha3.Project {
		return &v1alpha3.Project{
			ObjectMeta: metav1.ObjectMeta{Name: "proj"},
			Status: v1alpha3.ProjectStatus{
				State: v1alpha3.ProjectStateDeployed,
				Conditions: []v1alpha3.Condition{
					{Type: v1alpha3.ProjectConditionProjectValidated, Status: corev1.ConditionTrue, LastTransitionTime: hourAgo, LastProbeTime: hourAgo},
					{Type: v1alpha3.ProjectConditionTemplateRolesAllowed, Status: corev1.ConditionFalse, Message: "refused", LastTransitionTime: hourAgo, LastProbeTime: hourAgo},
				},
			},
		}
	}

	tests := []struct {
		name string
		// pass sets the conditions as a pass does, from scratch
		pass  func(project *v1alpha3.Project)
		write bool
		// transitioned and probed are the conditions whose lastTransitionTime and lastProbeTime move
		transitioned, probed []string
		// gone is a condition the pass no longer sets
		gone string
	}{
		{
			name: "the same conditions",
			pass: func(project *v1alpha3.Project) {
				project.SetConditionTrue(v1alpha3.ProjectConditionProjectValidated)
				project.SetConditionFalse(v1alpha3.ProjectConditionTemplateRolesAllowed, "refused")
			},
		},
		{
			name: "a condition changes its status",
			pass: func(project *v1alpha3.Project) {
				project.SetConditionFalse(v1alpha3.ProjectConditionProjectValidated, "invalid")
				project.SetConditionFalse(v1alpha3.ProjectConditionTemplateRolesAllowed, "refused")
			},
			write:        true,
			transitioned: []string{v1alpha3.ProjectConditionProjectValidated},
			probed:       []string{v1alpha3.ProjectConditionProjectValidated},
		},
		{
			name: "a condition changes its message only",
			pass: func(project *v1alpha3.Project) {
				project.SetConditionTrue(v1alpha3.ProjectConditionProjectValidated)
				project.SetConditionFalse(v1alpha3.ProjectConditionTemplateRolesAllowed, "refused again")
			},
			write:  true,
			probed: []string{v1alpha3.ProjectConditionTemplateRolesAllowed},
		},
		{
			name: "a condition is no longer set",
			pass: func(project *v1alpha3.Project) {
				project.SetConditionTrue(v1alpha3.ProjectConditionProjectValidated)
			},
			write: true,
			gone:  v1alpha3.ProjectConditionTemplateRolesAllowed,
		},
		{
			name: "the state changes",
			pass: func(project *v1alpha3.Project) {
				project.SetConditionTrue(v1alpha3.ProjectConditionProjectValidated)
				project.SetConditionFalse(v1alpha3.ProjectConditionTemplateRolesAllowed, "refused")
				project.SetState(v1alpha3.ProjectStateError)
			},
			write: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			m, c, counted := countingManager(t, stored())
			project := storedProject(t, c)
			project.ClearConditions()
			tt.pass(project)

			counted.counting = true
			require.NoError(t, m.updateProjectStatus(ctx, project))

			if tt.write {
				assert.Equal(t, []string{"update status *v1alpha3.Project proj"}, counted.made)
			} else {
				assert.Empty(t, counted.made, "nothing changed")
			}
			got := storedProject(t, c)
			if tt.gone != "" {
				assert.Nil(t, conditionByType(got, tt.gone))
			}
			for _, cond := range got.Status.Conditions {
				assert.Equal(t, !cond.LastTransitionTime.Equal(&hourAgo), slices.Contains(tt.transitioned, cond.Type), "lastTransitionTime of %s", cond.Type)
				assert.Equal(t, !cond.LastProbeTime.Equal(&hourAgo), slices.Contains(tt.probed, cond.Type), "lastProbeTime of %s", cond.Type)
			}
		})
	}
}

// A project that has its labels and the finalizer is not written; one without them is.
func TestPrepareProject_WritesOnlyAProjectWithoutTheLabels(t *testing.T) {
	ctx := context.Background()
	project := &v1alpha3.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "proj"},
		Spec:       v1alpha3.ProjectSpec{ProjectTemplateName: "tmpl"},
	}
	m, c, counted := countingManager(t, project)
	counted.counting = true

	require.NoError(t, m.prepareProject(ctx, storedProject(t, c)))
	assert.Equal(t, []string{"update *v1alpha3.Project proj"}, counted.made, "the first pass labels the project")
	got := storedProject(t, c)
	assert.Equal(t, "tmpl", got.Labels[v1alpha3.ResourceLabelTemplate])
	assert.Equal(t, "proj", got.Labels[v1alpha3.ResourceLabelProject])
	assert.Contains(t, got.Finalizers, v1alpha3.ProjectFinalizer)

	counted.made = nil
	require.NoError(t, m.prepareProject(ctx, storedProject(t, c)))
	assert.Empty(t, counted.made, "the next pass finds the project labelled")
}
