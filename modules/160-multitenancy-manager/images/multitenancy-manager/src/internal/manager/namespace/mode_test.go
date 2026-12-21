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

package namespace

import (
	"context"
	"fmt"
	"strconv"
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

func reconcileMode(t *testing.T, mc *modeCluster) (*v1alpha3.Project, bool) {
	t.Helper()
	project, ok := mc.project(t)
	require.True(t, ok)
	gone, err := runLegacyModeWriter(context.Background(), mc, mc, logr.Discard(), project)
	require.NoError(t, err)
	return project, gone
}

func TestLegacyModeFixture_SynchronizesTheProjectAndKeepsTheMode(t *testing.T) {
	mc := newModeCluster(t, projectInMode(), namespaceInMode())

	_, gone := reconcileMode(t, mc)

	require.False(t, gone)
	stored, ok := mc.project(t)
	require.True(t, ok)
	assert.Equal(t, "Restricted", stored.Spec.Parameters["podSecurityProfile"], "the change made on the namespace is not lost")
	assert.Equal(t, "true", stored.Labels[modeKey])
	assert.Equal(t, "2", stored.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration])
	assert.Equal(t, "uid-proj", stored.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID])
	assert.Equal(t, "true", mc.namespace(t).Labels[modeKey])
	assert.Equal(t, []string{"update *v1alpha3.Project"}, mc.writes)

	mc.writes = nil
	_, gone = reconcileMode(t, mc)
	assert.False(t, gone)
	assert.Empty(t, mc.writes, "a second pass writes nothing")
}

func TestLegacyModeFixture_EndsTheModeWithoutTakingTheNamespace(t *testing.T) {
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

			_, gone := reconcileMode(t, mc)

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

func TestLegacyModeFixture_DeletesAProjectWhoseNamespaceWasDeletedThroughTheMode(t *testing.T) {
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

			_, gone := reconcileMode(t, mc)

			assert.True(t, gone)
			_, ok := mc.project(t)
			assert.False(t, ok, "the project is deleted")
			assert.Equal(t, []string{"delete *v1alpha3.Project"}, mc.writes, "nothing else is written")
		})
	}
}

// A spec change starts the exit. It cannot cancel an accepted namespace DELETE.
func TestLegacyModeFixture_DeletionWinsWhileExitIsPending(t *testing.T) {
	for _, state := range []string{"gone", "terminating", "replaced", "no generation", "already exited", "live"} {
		t.Run(state, func(t *testing.T) {
			p := projectInMode()
			p.Generation++
			ns := namespaceInMode()
			objects := []client.Object{p}
			switch state {
			case "terminating":
				now := metav1.Now()
				ns.DeletionTimestamp = &now
				ns.Finalizers = []string{"test.example.com/hold"}
				objects = append(objects, ns)
			case "replaced":
				ns.UID = "new"
				objects = append(objects, ns)
			case "no generation":
				delete(p.Annotations, v1alpha3.ProjectAnnotationAdoptedGeneration)
			case "already exited":
				delete(p.Labels, modeKey)
				delete(p.Annotations, v1alpha3.ProjectAnnotationAdoptedGeneration)
			case "live":
				objects = append(objects, ns)
			}
			mc := newModeCluster(t, objects...)
			_, gone := reconcileMode(t, mc)
			stored, found := mc.project(t)
			if state == "live" || state == "already exited" {
				require.False(t, gone)
				require.True(t, found)
				require.NotContains(t, stored.Labels, modeKey)
				require.NotContains(t, stored.Annotations, v1alpha3.ProjectAnnotationAdoptedGeneration)
				require.Equal(t, p.Spec, stored.Spec)
				require.Equal(t, "uid-proj", stored.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID])
				return
			}
			require.True(t, gone)
			require.False(t, found)
			require.Equal(t, []string{"delete *v1alpha3.Project"}, mc.writes)
		})
	}
}

func TestLegacyModeFixture_TakesTheLabelOffANamespaceItsProjectLeftBehind(t *testing.T) {
	project := projectInMode()
	delete(project.Labels, modeKey)
	delete(project.Annotations, v1alpha3.ProjectAnnotationAdoptedGeneration)
	mc := newModeCluster(t, project, namespaceInMode())

	_, gone := reconcileMode(t, mc)

	assert.False(t, gone)
	assert.NotContains(t, mc.namespace(t).Labels, modeKey)
	assert.Equal(t, []string{"update *v1.Namespace"}, mc.writes)
}

func TestLegacyModeFixture_WritesNothingWithoutTheMode(t *testing.T) {
	project := projectInMode()
	delete(project.Labels, modeKey)
	delete(project.Annotations, v1alpha3.ProjectAnnotationAdoptedGeneration)
	namespace := namespaceInMode()
	delete(namespace.Labels, modeKey)
	mc := newModeCluster(t, project, namespace)

	_, gone := reconcileMode(t, mc)

	assert.False(t, gone)
	assert.Empty(t, mc.writes)
}

func TestModeExitRetriesOnTheOriginalPair(t *testing.T) {
	for _, firstPN := range []bool{false, true} {
		for _, event := range []string{"gone", "terminating", "replaced", "conflict", "between marks", "read error"} {
			t.Run(fmt.Sprintf("pn=%t/%s", firstPN, event), func(t *testing.T) {
				ctx := t.Context()
				p, ns := projectInMode(), namespaceInMode()
				if !firstPN {
					p.Generation++
				}
				if event == "terminating" {
					ns.Finalizers = []string{"test.example.com/hold"}
				}
				mc := newModeCluster(t, p, ns)
				original := mc.Client.(client.WithWatch)
				var mutated bool
				var updates int
				mc.Client = interceptor.NewClient(original, interceptor.Funcs{
					Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
						if _, ok := obj.(*corev1.Namespace); ok && event == "read error" {
							return apierrors.NewServiceUnavailable("read failed")
						}
						return cl.Get(ctx, key, obj, opts...)
					},
					Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
						switch obj.(type) {
						case *v1alpha3.Project:
							if event == "between marks" && !mutated {
								mutated = true
								return apierrors.NewServiceUnavailable("interrupted")
							}
						case *corev1.Namespace:
							updates++
							if !mutated && event != "between marks" {
								mutated = true
								if event == "conflict" {
									fresh := mc.namespace(t)
									fresh.Labels["concurrent"] = "kept"
									require.NoError(t, cl.Update(ctx, fresh))
								} else {
									require.NoError(t, cl.Delete(ctx, ns))
									if event == "replaced" {
										fresh := namespaceInMode()
										fresh.UID = "new"
										require.NoError(t, cl.Create(ctx, fresh))
									}
								}
							}
						}
						return cl.Update(ctx, obj, opts...)
					},
				})
				run := func() (bool, error) {
					current, found := mc.project(t)
					require.True(t, found)
					if firstPN {
						return LeaveMode(ctx, mc, mc, current)
					}
					return runLegacyModeWriter(ctx, mc, mc, logr.Discard(), current)
				}
				stopped, err := run()
				if event == "read error" {
					require.True(t, apierrors.IsServiceUnavailable(err))
					require.Empty(t, mc.writes)
					return
				}
				if event == "between marks" {
					require.True(t, apierrors.IsServiceUnavailable(err))
					require.NotContains(t, mc.namespace(t).Labels, modeKey)
					before, ok := mc.project(t)
					require.True(t, ok && before.ManagedThroughNamespace())
					stopped, err = run()
				}
				require.NoError(t, err)
				stored, found := mc.project(t)
				if event == "conflict" || event == "between marks" {
					require.False(t, stopped)
					require.True(t, found)
					require.False(t, stored.ManagedThroughNamespace())
					require.Equal(t, p.Spec, stored.Spec)
					if event == "conflict" {
						require.Equal(t, 2, updates)
						require.Equal(t, "kept", mc.namespace(t).Labels["concurrent"])
					}
					return
				}
				require.True(t, stopped)
				require.False(t, found)
				if event == "replaced" {
					require.Equal(t, "true", mc.namespace(t).Labels[modeKey])
					require.Equal(t, "new", string(mc.namespace(t).UID))
				}
			})
		}
	}
}

func TestModeRecordedGeneration(t *testing.T) {
	for _, recorded := range []string{"invalid", "1", "2", "3"} {
		t.Run(recorded, func(t *testing.T) {
			p := projectInMode()
			p.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration] = recorded
			mc := newModeCluster(t, p, namespaceInMode())
			current, stopped := reconcileMode(t, mc)
			require.False(t, stopped)
			require.Equal(t, recorded == "2" || recorded == "3", current.ManagedThroughNamespace())
		})
	}
}

// Simulate the writer deployed before the upgrade to exercise interrupted exits.
// The legacy controller synchronizes the Project before rendering. A stopped pass must
// not fall through to the ordinary path that creates or takes over a namespace.
func runLegacyModeWriter(ctx context.Context, c client.Client, reader client.Reader, logger logr.Logger, project *v1alpha3.Project) (bool, error) {
	if !project.ManagedThroughNamespace() {
		return false, ClearResidualMode(ctx, c, reader, project)
	}
	current, ns, err := readAdoptedPair(ctx, c, reader, project)
	if err != nil || ns == nil || !current.ManagedThroughNamespace() {
		return true, err
	}
	*project = *current
	stay, err := stillInMode(ctx, reader, project, ns)
	if err != nil {
		return false, err
	}
	if !stay {
		return LeaveMode(ctx, c, reader, project)
	}
	return false, takeNamespaceParameters(ctx, c, logger, project, ns)
}

func specWrittenInMode(project *v1alpha3.Project) bool {
	if project.Labels[v1alpha3.LabelManagedThroughNamespace] != "true" {
		return false
	}
	generation, err := strconv.ParseInt(project.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration], 10, 64)
	return err == nil && project.Generation <= generation
}

func stillInMode(ctx context.Context, c client.Reader, project *v1alpha3.Project, namespace *corev1.Namespace) (bool, error) {
	if namespace.Labels[v1alpha3.LabelManagedThroughNamespace] != "true" {
		return false, nil
	}
	if !specWrittenInMode(project) {
		return false, nil
	}
	list := new(v1alpha3.ProjectNamespaceList)
	if err := c.List(ctx, list, client.InNamespace(project.Name), client.Limit(1)); err != nil {
		return false, fmt.Errorf("list the project namespaces of the '%s' project: %w", project.Name, err)
	}
	return len(list.Items) == 0, nil
}

// takeNamespaceParameters writes into the spec of the project the template and the parameters its
// namespace gives, as the adoption of the namespace would. A spec that already says so is not written.
func takeNamespaceParameters(ctx context.Context, c client.Client, logger logr.Logger, project *v1alpha3.Project, namespace *corev1.Namespace) error {
	template := TemplateFor(namespace)
	parameters := ParametersFor(namespace, template)
	if project.Spec.ProjectTemplateName == template && sameParameters(project.Spec.Parameters, parameters) {
		return nil
	}
	logger.Info("take the template parameters of the namespace into the project", "project", project.Name, "template", template)
	updated := project.DeepCopy()
	updated.Spec.ProjectTemplateName = template
	updated.Spec.Parameters = parameters
	if err := c.Update(ctx, updated); err != nil {
		return fmt.Errorf("write the template parameters of the '%s' namespace into its project: %w", project.Name, err)
	}
	// Use the generation returned by this write. A concurrent user edit
	// conflicts with the second Update and must never be claimed as ours.
	generation := strconv.FormatInt(updated.Generation, 10)
	if updated.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration] != generation {
		if updated.Annotations == nil {
			updated.Annotations = make(map[string]string)
		}
		updated.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration] = generation
		if err := c.Update(ctx, updated); err != nil {
			return fmt.Errorf("record the generation of project %q: %w", project.Name, err)
		}
	}
	*project = *updated
	return nil
}
