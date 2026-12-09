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
	"strings"
	"sync"
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"controller/apis/deckhouse.io/v1alpha1"
	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/helm"
)

// helmByProject hands every call to the fake Helm client of the project it is about, so that the
// projects reconciled at once share no fake.
type helmByProject map[string]*fakeHelmClient

func (h helmByProject) Upgrade(ctx context.Context, project *v1alpha3.Project, template *v1alpha1.ProjectTemplate, before helm.BeforeUpgrade, reapply bool, applyOnce helm.ApplyNamespace) (helm.ReleaseOutcome, error) {
	return h[project.Name].Upgrade(ctx, project, template, before, reapply, applyOnce)
}

func (h helmByProject) UpgradeManifests(ctx context.Context, project *v1alpha3.Project, manifests string, before helm.BeforeUpgrade, reapply bool, applyOnce helm.ApplyNamespace) (helm.ReleaseOutcome, error) {
	return h[project.Name].UpgradeManifests(ctx, project, manifests, before, reapply, applyOnce)
}

func (h helmByProject) AnalyzeRendered(project *v1alpha3.Project, template *v1alpha1.ProjectTemplate) (helm.ReleaseOutcome, error) {
	return h[project.Name].AnalyzeRendered(project, template)
}

func (h helmByProject) AnalyzeManifests(project *v1alpha3.Project, manifests string) (helm.ReleaseOutcome, error) {
	return h[project.Name].AnalyzeManifests(project, manifests)
}

func (h helmByProject) RenderManifests(project *v1alpha3.Project, manifests string, schema map[string]any) (string, error) {
	return h[project.Name].RenderManifests(project, manifests, schema)
}

func (h helmByProject) RenderTemplate(project *v1alpha3.Project, template *v1alpha1.ProjectTemplate) (string, error) {
	return h[project.Name].RenderTemplate(project, template)
}

func (h helmByProject) ForgetKeptNamespaceObjects(ctx context.Context, name string, kept map[string]struct{}) error {
	return h[name].ForgetKeptNamespaceObjects(ctx, name, kept)
}

func (h helmByProject) ForgetMainNamespaceObjects(ctx context.Context, name string) error {
	return h[name].ForgetMainNamespaceObjects(ctx, name)
}

func (h helmByProject) CurrentRelease(ctx context.Context, name string) (*helm.ProjectRelease, error) {
	return h[name].CurrentRelease(ctx, name)
}

func (h helmByProject) Delete(ctx context.Context, name string) error {
	return h[name].Delete(ctx, name)
}

func (h helmByProject) ForgetNamespace(ctx context.Context, name string) error {
	return h[name].ForgetNamespace(ctx, name)
}

func (h helmByProject) ReleasedNamespace(ctx context.Context, name string) (*helm.ReleasedNamespace, error) {
	return h[name].ReleasedNamespace(ctx, name)
}

// applyingClients hands out the clients of the users of the projects over the fake cluster; they apply
// the way the API server does (emulateApply) and record nothing, so that they are safe for concurrent use.
type applyingClients struct {
	cluster client.WithWatch
}

func (a applyingClients) For(string) (client.Client, error) {
	return interceptor.NewClient(a.cluster, withApplyAsPatch(interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, object client.Object, patch client.Patch, opts ...client.PatchOption) error {
			applied, ok := object.(*unstructured.Unstructured)
			if patch.Type() != types.ApplyPatchType || !ok {
				return c.Patch(ctx, object, patch, opts...)
			}
			return emulateApply(ctx, c, applied)
		},
	})), nil
}

// renamedProject is a copy of the object of the fixture project proj, as an object of the project name.
func renamedProject[T client.Object](t *testing.T, object T, name string) T {
	t.Helper()
	raw, err := json.Marshal(object)
	require.NoError(t, err)
	text := strings.NewReplacer(`"proj"`, `"`+name+`"`, `"proj-extra"`, `"`+name+`-extra"`, `:project:proj"`, `:project:`+name+`"`).Replace(string(raw))
	renamed := object.DeepCopyObject().(T)
	require.NoError(t, json.Unmarshal([]byte(text), renamed))
	return renamed
}

// settingsOnly are manifests of a ConfigMap in the main namespace, the same for every project.
const settingsOnly = `
apiVersion: v1
kind: ConfigMap
metadata:
  name: settings
data:
  team: {{ .parameters.team | quote }}
`

// The workers of the project controller reconcile different projects at once, through the manifests of
// the template, the handover of an object the release drops to them and, for every other project, the
// switch from a Helm text that leaves a workload of the release in place, next to the virtual project
// that lists the namespaces they make; run under -race, nothing they share races, and every project
// ends as one reconciled alone would.
func TestHandle_DifferentProjectsAtOnce(t *testing.T) {
	ctx := context.Background()
	const projects = 8

	var objects []client.Object
	names := make([]string, 0, projects)
	for i := range projects {
		name := fmt.Sprintf("p%d", i)
		names = append(names, name)
		fixture := append(manifestsCluster(settingsOnly), releasedConfigMap("settings"))
		if i%2 == 1 {
			// a project that switches from a Helm text, whose release holds a workload the new render drops
			fixture = append(fixture, &appsv1.StatefulSet{ObjectMeta: releaseMeta("database")})
		}
		for _, object := range fixture {
			if object.GetNamespace() == "" && object.GetName() != "proj" && object.GetName() != "proj-extra" {
				if i == 0 {
					objects = append(objects, object) // the template and the cluster role, once
				}
				continue
			}
			objects = append(objects, renamedProject(t, object, name))
		}
	}
	objects = append(objects,
		&v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: DefaultProjectName}, Spec: v1alpha3.ProjectSpec{ProjectTemplateName: VirtualTemplate}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "unowned"}},
	)

	m, c := newTransitionManager(t, objects...)
	cluster, ok := c.(client.WithWatch)
	require.True(t, ok)
	m.manifestsClients = applyingClients{cluster: cluster}
	renderer, err := helm.NewRenderOnly("../../../helmlib", logr.Discard())
	require.NoError(t, err)
	fakes := make(helmByProject, projects)
	for i, name := range names {
		namespace := helm.ReleaseObject{APIVersion: "v1", Kind: "Namespace", Name: name}
		deployed := &helm.ProjectRelease{Revision: 4, Objects: []helm.ReleaseObject{
			namespace, {APIVersion: "v1", Kind: "ConfigMap", Namespace: name, Name: "settings"},
		}}
		if i%2 == 1 {
			deployed.HelmText = true
			deployed.Objects = append(deployed.Objects, helm.ReleaseObject{APIVersion: "apps/v1", Kind: "StatefulSet", Namespace: name, Name: "database"})
		}
		fakes[name] = &fakeHelmClient{
			applyResult: helm.ReleaseOutcome{Applied: true},
			renderer:    renderer,
			change:      &helm.ReleaseChange{Deployed: deployed, Targets: []helm.ReleaseObject{namespace}, Native: true},
		}
		t.Cleanup(func() { m.Forget(name) })
	}
	m.helmClient = fakes

	var wg sync.WaitGroup
	errs := make(chan error, 2*projects+4)
	for _, name := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 2 {
				project := new(v1alpha3.Project)
				if err := c.Get(ctx, client.ObjectKey{Name: name}, project); err != nil {
					errs <- err
					return
				}
				if _, err := m.Handle(ctx, project); err != nil {
					errs <- fmt.Errorf("%s: %w", name, err)
				}
			}
		}()
	}
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			virtual := new(v1alpha3.Project)
			if err := c.Get(ctx, client.ObjectKey{Name: DefaultProjectName}, virtual); err != nil {
				errs <- err
				return
			}
			if _, err := m.HandleVirtual(ctx, virtual); err != nil {
				errs <- fmt.Errorf("virtual: %w", err)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		assert.NoError(t, err)
	}

	for i, name := range names {
		stored := new(v1alpha3.Project)
		require.NoError(t, c.Get(ctx, client.ObjectKey{Name: name}, stored))
		assert.Equal(t, v1alpha3.ProjectStateDeployed, stored.Status.State, name)
		if i%2 == 1 {
			database := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Namespace: name, Name: "database"}}
			require.True(t, exists(t, c, database), name)
			assert.Equal(t, helmResourcePolicyKeep, database.Annotations[helmResourcePolicy], "%s: the switch leaves the workload", name)
			assert.Equal(t, "true", database.Labels[v1alpha3.ResourceLabelKeptFromHelmTemplate], name)
			assert.Equal(t, name, database.Labels[v1alpha3.ResourceLabelProject], name)
		} else {
			assert.Empty(t, stored.Status.KeptObjects, name)
		}
		assert.Equal(t, []v1alpha3.ManifestObject{{APIVersion: "v1", Kind: "ConfigMap", Namespace: name, Name: "settings"}},
			stored.Status.ManifestObjects, name)
		settings := configMap(name, "settings")
		require.True(t, exists(t, c, settings), name)
		assert.Equal(t, map[string]string{"team": "platform"}, settings.Data, name)
	}
	virtual := new(v1alpha3.Project)
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: DefaultProjectName}, virtual))
	assert.Equal(t, []v1alpha3.NamespaceStatus{{Name: "unowned"}}, virtual.Status.Namespaces, "the namespaces of the projects are theirs")
}
