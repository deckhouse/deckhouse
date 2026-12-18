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

package helm

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/kube"
	kubefake "helm.sh/helm/v3/pkg/kube/fake"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/releaseutil"
	"helm.sh/helm/v3/pkg/storage"
	"helm.sh/helm/v3/pkg/storage/driver"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/discovery"
	fakediscovery "k8s.io/client-go/discovery/fake"
	"k8s.io/client-go/rest"
	clienttesting "k8s.io/client-go/testing"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/yaml"

	"controller/apis/deckhouse.io/v1alpha1"
	"controller/apis/deckhouse.io/v1alpha3"
)

// helmTextManifest is the manifest of a release rendered from a copy of the former default Helm
// text: an AuthorizationRule per administrator and the all-pods quota.
const helmTextManifest = `---
# Source: proj/templates/template.yaml
apiVersion: v1
kind: Namespace
metadata:
  name: proj
---
apiVersion: deckhouse.io/v1alpha1
kind: AuthorizationRule
metadata:
  name: alice
  namespace: proj
spec:
  accessLevel: Admin
---
apiVersion: v1
kind: ResourceQuota
metadata:
  name: all-pods
  namespace: proj
`

// helmTextRelease is a revision rendered from a Helm text: its chart renders templates/template.yaml,
// and the values carry the project the way buildValues lays it out.
func helmTextRelease(manifest string) *release.Release {
	return &release.Release{
		Name:    "proj",
		Version: 4,
		Chart: &chart.Chart{
			Metadata: &chart.Metadata{Name: "proj", Version: "0.0.1"},
			Templates: []*chart.File{
				{Name: "templates/_helpers.tpl"},
				{Name: helmTextChartTemplate, Data: []byte("{{- tpl .Values.projectTemplate.resourcesTemplate .Values.project }}")},
			},
		},
		Config: map[string]any{
			"projectTemplate": map[string]any{"resourcesTemplate": "kind: Namespace\n"},
			"project": map[string]any{
				"projectName":         "proj",
				"projectTemplateName": "custom",
				"parameters":          map[string]any{},
			},
		},
		Manifest: manifest,
		Info:     &release.Info{Status: release.StatusDeployed},
	}
}

func TestNewProjectRelease(t *testing.T) {
	t.Parallel()

	t.Run("a revision rendered from a Helm text", func(t *testing.T) {
		t.Parallel()
		got, err := newProjectRelease(helmTextRelease(helmTextManifest))
		require.NoError(t, err)

		assert.Equal(t, 4, got.Revision)
		assert.True(t, got.HelmText)
		assert.Equal(t, []ReleaseObject{
			{APIVersion: "deckhouse.io/v1alpha1", Kind: "AuthorizationRule", Namespace: "proj", Name: "alice"},
			{APIVersion: "v1", Kind: "Namespace", Name: "proj"},
			{APIVersion: "v1", Kind: "ResourceQuota", Namespace: "proj", Name: "all-pods"},
		}, got.Objects)
	})

	// The text read the administrators from .parameters as a list of {subject, name}; an entry of
	// another shape names nobody.
	t.Run("the administrators a Helm text was rendered with", func(t *testing.T) {
		t.Parallel()
		rel := helmTextRelease(helmTextManifest)
		rel.Config["project"].(map[string]any)["parameters"] = map[string]any{
			"administrators": []any{
				map[string]any{"subject": "User", "name": "alice"},
				map[string]any{"subject": "Group", "name": "admins", "accessLevel": "Editor"},
				map[string]any{"subject": "User"},
				map[string]any{"name": "nobody"},
				"carol",
			},
		}

		got, err := newProjectRelease(rel)
		require.NoError(t, err)
		assert.Equal(t, []v1alpha3.Administrator{{Kind: "User", Name: "alice"}, {Kind: "Group", Name: "admins"}}, got.Administrators)
	})

	t.Run("administrators of another shape", func(t *testing.T) {
		t.Parallel()
		rel := helmTextRelease(helmTextManifest)
		rel.Config["project"].(map[string]any)["parameters"] = map[string]any{"administrators": "alice"}

		got, err := newProjectRelease(rel)
		require.NoError(t, err)
		assert.Empty(t, got.Administrators)
	})

	t.Run("a natively rendered revision", func(t *testing.T) {
		t.Parallel()
		native := &release.Release{
			Name:     "proj",
			Version:  5,
			Chart:    buildEmptyChart("proj"),
			Config:   map[string]any{},
			Manifest: "---\napiVersion: v1\nkind: Namespace\nmetadata:\n  name: proj\n",
		}
		got, err := newProjectRelease(native)
		require.NoError(t, err)

		assert.False(t, got.HelmText)
		assert.Empty(t, got.Administrators)
		assert.Equal(t, []ReleaseObject{{APIVersion: "v1", Kind: "Namespace", Name: "proj"}}, got.Objects)
	})

	t.Run("the values of another chart are not read", func(t *testing.T) {
		t.Parallel()
		foreign := helmTextRelease("")
		foreign.Chart.Templates = []*chart.File{{Name: "templates/deployment.yaml"}}
		foreign.Config["project"].(map[string]any)["parameters"] = map[string]any{
			"administrators": []any{map[string]any{"subject": "User", "name": "alice"}},
		}

		got, err := newProjectRelease(foreign)
		require.NoError(t, err)
		assert.False(t, got.HelmText)
		assert.Empty(t, got.Administrators)
	})

	// The take-back of an object the release renders again restores what the manifest says.
	t.Run("the marks of the manifest", func(t *testing.T) {
		t.Parallel()
		manifest := "---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: labelled\n  namespace: proj\n" +
			"  labels:\n    heritage: multitenancy-manager\n" +
			"---\napiVersion: v1\nkind: PersistentVolumeClaim\nmetadata:\n  name: kept\n  namespace: proj\n" +
			"  annotations:\n    helm.sh/resource-policy: keep\n"
		got, err := newProjectRelease(helmTextRelease(manifest))
		require.NoError(t, err)
		assert.Equal(t, []ReleaseObject{
			{APIVersion: "v1", Kind: "ConfigMap", Namespace: "proj", Name: "labelled", Heritage: true},
			{APIVersion: "v1", Kind: "PersistentVolumeClaim", Namespace: "proj", Name: "kept", Keep: true},
		}, got.Objects)
	})

	t.Run("a manifest that is not YAML is an error", func(t *testing.T) {
		t.Parallel()
		_, err := newProjectRelease(helmTextRelease("---\nkind: [\n"))
		require.Error(t, err)
	})
}

// The revision an upgrade replaces is the one Helm diffs against: the latest deployed one, or the
// latest when it failed or was superseded and none is deployed. A release that never deployed
// anything installs anew.
func TestDeployedRevision(t *testing.T) {
	t.Parallel()

	revision := func(version int, status release.Status) *release.Release {
		return &release.Release{Version: version, Info: &release.Info{Status: status}}
	}
	tests := []struct {
		name     string
		releases []*release.Release
		expected int
	}{
		{name: "the latest is deployed", releases: []*release.Release{revision(3, release.StatusDeployed), revision(2, release.StatusSuperseded)}, expected: 3},
		{name: "the latest failed over a deployed one", releases: []*release.Release{revision(3, release.StatusFailed), revision(2, release.StatusDeployed)}, expected: 2},
		{name: "a pending upgrade over a deployed one", releases: []*release.Release{revision(3, release.StatusPendingUpgrade), revision(2, release.StatusDeployed)}, expected: 2},
		{name: "the only one failed", releases: []*release.Release{revision(1, release.StatusFailed)}, expected: 1},
		{name: "a pending install", releases: []*release.Release{revision(1, release.StatusPendingInstall)}},
		{name: "no revisions"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := deployedRevision(tt.releases)
			if tt.expected == 0 {
				assert.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			assert.Equal(t, tt.expected, got.Version)
		})
	}
}

// changeTemplate is a Helm text that renders a quota, a List with an AuthorizationRule and a
// ConfigMap in another project, an object of a kind the cluster does not serve, an unmanaged object
// and a second namespace.
const changeTemplate = `---
apiVersion: v1
kind: Namespace
metadata:
  name: {{ .projectName }}
---
apiVersion: v1
kind: Namespace
metadata:
  name: elsewhere
---
apiVersion: v1
kind: ResourceQuota
metadata:
  name: all-pods
spec:
  hard:
    pods: "10"
---
apiVersion: v1
kind: List
items:
  - apiVersion: deckhouse.io/v1alpha1
    kind: AuthorizationRule
    metadata:
      name: alice
    spec:
      accessLevel: Admin
      subjects:
        - kind: User
          name: alice
  - apiVersion: v1
    kind: ConfigMap
    metadata:
      name: moved
      namespace: another-project
---
apiVersion: example.com/v1
kind: Unserved
metadata:
  name: nothing
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: once
  labels:
    projects.deckhouse.io/unmanaged: "true"
`

// changeVersions are the kinds the cluster serves in the releaseChange tests.
var changeVersions = map[string]struct{}{
	"v1/Namespace":     {},
	"v1/ResourceQuota": {},
	"v1/ConfigMap":     {},
	"deckhouse.io/v1alpha1/AuthorizationRule": {},
}

// The targets of an upgrade are what the post-renderer passes of the render: List items on their
// own, every namespaced object pinned to a namespace of the project, the main namespace only, no
// kind the cluster does not serve and no unmanaged object, which an upgrade does not render.
func TestClient_ReleaseChange(t *testing.T) {
	t.Parallel()

	templates, err := parseHelmTemplates("../../helmlib")
	require.NoError(t, err)
	c := &Client{templates: templates, logger: ctrl.Log.WithName("test")}
	project := &v1alpha3.Project{}
	project.Name = "proj"
	project.Spec.ProjectTemplateName = "custom"
	template := &v1alpha1.ProjectTemplate{Spec: v1alpha1.ProjectTemplateSpec{ResourcesTemplate: changeTemplate}}

	t.Run("a Helm text", func(t *testing.T) {
		t.Parallel()
		values := buildValues(project, template, templateParameters(project, template))
		change, err := c.releaseChange(project, helmTextRelease(helmTextManifest), buildChart(templates, project.Name), values, "", "", changeVersions, false)
		require.NoError(t, err)

		assert.False(t, change.Native)
		assert.True(t, change.Deployed.HelmText)
		assert.Equal(t, []ReleaseObject{
			{APIVersion: "deckhouse.io/v1alpha1", Kind: "AuthorizationRule", Namespace: "proj", Name: "alice", Heritage: true},
			{APIVersion: "v1", Kind: "ConfigMap", Namespace: "proj", Name: "moved", Heritage: true},
			{APIVersion: "v1", Kind: "Namespace", Name: "proj", Heritage: true},
			{APIVersion: "v1", Kind: "ResourceQuota", Namespace: "proj", Name: "all-pods", Heritage: true},
		}, change.Targets)
		assert.Empty(t, project.Status.Resources, "the status of the project is the upgrade's to fill")
	})

	t.Run("native manifests", func(t *testing.T) {
		t.Parallel()
		manifests := "---\napiVersion: v1\nkind: Namespace\nmetadata:\n  name: proj\n---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: native\n"
		change, err := c.releaseChange(project, helmTextRelease(helmTextManifest), buildEmptyChart(project.Name), map[string]any{}, manifests, "", changeVersions, false)
		require.NoError(t, err)

		assert.True(t, change.Native)
		assert.Equal(t, []ReleaseObject{
			{APIVersion: "v1", Kind: "ConfigMap", Namespace: "proj", Name: "native", Heritage: true},
			{APIVersion: "v1", Kind: "Namespace", Name: "proj", Heritage: true},
		}, change.Targets)
		assert.Contains(t, change.Manifest, "name: native", "the manifest the targets are read from goes with them")
	})
}

// staticRESTClientGetter serves the discovery of a fixed set of kinds and no REST mapping.
type staticRESTClientGetter struct {
	resources []*metav1.APIResourceList
}

func (g staticRESTClientGetter) ToRESTConfig() (*rest.Config, error) { return &rest.Config{}, nil }

func (g staticRESTClientGetter) ToDiscoveryClient() (discovery.CachedDiscoveryInterface, error) {
	return cachedDiscovery{&fakediscovery.FakeDiscovery{Fake: &clienttesting.Fake{Resources: g.resources}}}, nil
}

func (g staticRESTClientGetter) ToRESTMapper() (meta.RESTMapper, error) {
	return meta.NewDefaultRESTMapper(nil), nil
}

// cachedDiscovery is a fake discovery that is always fresh.
type cachedDiscovery struct {
	*fakediscovery.FakeDiscovery
}

func (cachedDiscovery) Fresh() bool { return true }
func (cachedDiscovery) Invalidate() {}

// newReleaseClient is a client that releases into memory, over a cluster that serves Namespace and
// ConfigMap objects.
func newReleaseClient(t *testing.T) *Client {
	t.Helper()
	templates, err := parseHelmTemplates("../../helmlib")
	require.NoError(t, err)
	return &Client{
		templates: templates,
		logger:    ctrl.Log.WithName("test"),
		opts:      &options{HistoryMax: 3, Timeout: time.Second},
		conf: &action.Configuration{
			RESTClientGetter: staticRESTClientGetter{resources: []*metav1.APIResourceList{{
				GroupVersion: "v1",
				APIResources: []metav1.APIResource{{Name: "namespaces", Kind: "Namespace"}, {Name: "configmaps", Kind: "ConfigMap", Namespaced: true}},
			}}},
			Releases:     storage.Init(driver.NewMemory()),
			KubeClient:   &kubefake.PrintingKubeClient{Out: io.Discard},
			Capabilities: chartutil.DefaultCapabilities,
			Log:          func(string, ...any) {},
		},
	}
}

// BeforeUpgrade runs where an upgrade replaces a deployed revision, with that revision and the objects
// the release holds after the upgrade, and an error from it stops the upgrade. It does not run on the
// first install, nor on a reconcile that finds the release up to date.
func TestClient_ReleaseRunsBeforeUpgrade(t *testing.T) {
	t.Parallel()

	c := newReleaseClient(t)
	ctx := context.Background()
	project := &v1alpha3.Project{}
	project.Name = "proj"
	project.Spec.ProjectTemplateName = "custom"
	project.Annotations = map[string]string{v1alpha3.ProjectAnnotationNamespaceOutsideRelease: "true"}
	text := func(configMap string) *v1alpha1.ProjectTemplate {
		return &v1alpha1.ProjectTemplate{Spec: v1alpha1.ProjectTemplateSpec{
			ResourcesTemplate: "---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: " + configMap + "\n",
		}}
	}

	var changes []ReleaseChange
	record := func(_ context.Context, change ReleaseChange) error {
		changes = append(changes, change)
		return nil
	}

	_, err := c.Upgrade(ctx, project, text("first"), record, false, nil)
	require.NoError(t, err)
	assert.Empty(t, changes, "a first install replaces nothing")

	_, err = c.Upgrade(ctx, project, text("first"), record, false, nil)
	require.NoError(t, err)
	assert.Empty(t, changes, "a release that is up to date is not upgraded")

	outcome, err := c.Upgrade(ctx, project, text("second"), record, false, nil)
	require.NoError(t, err)
	assert.True(t, outcome.Applied)
	require.Len(t, changes, 1)
	assert.False(t, changes[0].Native)
	assert.True(t, changes[0].Deployed.HelmText)
	assert.Equal(t, 1, changes[0].Deployed.Revision)
	assert.Equal(t, 2, changes[0].NextRevision, "Helm stores the upgrade as one more than the newest revision")
	assert.Contains(t, changes[0].Deployed.Objects, ReleaseObject{APIVersion: "v1", Kind: "ConfigMap", Namespace: "proj", Name: "first", Heritage: true})
	assert.Equal(t, []ReleaseObject{
		{APIVersion: "v1", Kind: "ConfigMap", Namespace: "proj", Name: "second", Heritage: true},
	}, changes[0].Targets, "the namespace stays out of the release of the marked project")

	current, err := c.CurrentRelease(ctx, project.Name)
	require.NoError(t, err)
	require.NotNil(t, current)
	assert.Equal(t, 2, current.Revision)

	manifests := "---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: native\n"
	refused := errors.New("refused")
	_, err = c.UpgradeManifests(ctx, project, manifests, func(context.Context, ReleaseChange) error { return refused }, false, nil)
	require.ErrorIs(t, err, refused)
	current, err = c.CurrentRelease(ctx, project.Name)
	require.NoError(t, err)
	assert.Equal(t, 2, current.Revision, "an error before the upgrade leaves the release as it is")

	_, err = c.UpgradeManifests(ctx, project, manifests, record, false, nil)
	require.NoError(t, err)
	require.Len(t, changes, 2)
	assert.True(t, changes[1].Native)
	assert.Equal(t, 3, changes[1].NextRevision)
	assert.True(t, changes[1].Deployed.HelmText, "the revision replaced is the one the Helm text rendered")

	current, err = c.CurrentRelease(ctx, project.Name)
	require.NoError(t, err)
	assert.False(t, current.HelmText)
	assert.Equal(t, 3, current.Revision)

	missing, err := c.CurrentRelease(ctx, "no-such-project")
	require.NoError(t, err)
	assert.Nil(t, missing)
}

// A pending revision is rolled back before BeforeUpgrade runs, so BeforeUpgrade sees the revision the
// upgrade replaces: the rollback deploys the latest revision that is not pending, here a failed one
// newer than the deployed one.
func TestClient_ReleaseRollsBackBeforeUpgrade(t *testing.T) {
	t.Parallel()

	c := newReleaseClient(t)
	ctx := context.Background()
	project := &v1alpha3.Project{}
	project.Name = "proj"
	project.Spec.ProjectTemplateName = "custom"
	project.Annotations = map[string]string{v1alpha3.ProjectAnnotationNamespaceOutsideRelease: "true"}
	text := func(configMap string) *v1alpha1.ProjectTemplate {
		return &v1alpha1.ProjectTemplate{Spec: v1alpha1.ProjectTemplateSpec{
			ResourcesTemplate: "---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: " + configMap + "\n",
		}}
	}
	_, err := c.Upgrade(ctx, project, text("first"), nil, false, nil)
	require.NoError(t, err)
	_, err = c.Upgrade(ctx, project, text("second"), nil, false, nil)
	require.NoError(t, err)

	deployed, err := c.conf.Releases.Get("proj", 2)
	require.NoError(t, err)
	revision := func(version int, status release.Status, configMap string) *release.Release {
		rel := *deployed
		rel.Version = version
		rel.Info = &release.Info{Status: status}
		rel.Manifest = "---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: " + configMap + "\n  namespace: proj\n"
		return &rel
	}
	require.NoError(t, c.conf.Releases.Create(revision(3, release.StatusFailed, "failed")))
	require.NoError(t, c.conf.Releases.Create(revision(4, release.StatusPendingUpgrade, "pending")))

	var changes []ReleaseChange
	_, err = c.UpgradeManifests(ctx, project, "---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: native\n", func(_ context.Context, change ReleaseChange) error {
		changes = append(changes, change)
		return nil
	}, false, nil)

	require.NoError(t, err)
	require.Len(t, changes, 1)
	assert.Equal(t, 5, changes[0].Deployed.Revision, "the revision the rollback deployed")
	assert.Contains(t, changes[0].Deployed.Objects, ReleaseObject{APIVersion: "v1", Kind: "ConfigMap", Namespace: "proj", Name: "failed"})
	assert.NotContains(t, changes[0].Deployed.Objects, ReleaseObject{APIVersion: "v1", Kind: "ConfigMap", Namespace: "proj", Name: "second"})
}

// A release that is up to date is upgraded all the same when the caller asks to reapply it: the hash
// covers only the render, so the objects of a release deleted from the cluster (a project namespace
// deleted directly) come back only through an upgrade.
//
// The fake kube client of the test cannot show that the upgrade creates the missing objects; the e2e
// test project-namespace-restored covers that.
func TestClient_ReleaseReappliesUpToDateRelease(t *testing.T) {
	t.Parallel()

	c := newReleaseClient(t)
	ctx := context.Background()
	project := &v1alpha3.Project{}
	project.Name = "proj"
	project.Spec.ProjectTemplateName = "custom"
	project.Annotations = map[string]string{v1alpha3.ProjectAnnotationNamespaceOutsideRelease: "true"}
	manifests := "---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: native\n"

	outcome, err := c.UpgradeManifests(ctx, project, manifests, nil, false, nil)
	require.NoError(t, err)
	require.True(t, outcome.Applied, "the first install applies the release")

	outcome, err = c.UpgradeManifests(ctx, project, manifests, nil, false, nil)
	require.NoError(t, err)
	assert.False(t, outcome.Applied, "an up-to-date release is not upgraded without reapply")

	outcome, err = c.UpgradeManifests(ctx, project, manifests, nil, true, nil)
	require.NoError(t, err)
	assert.True(t, outcome.Applied, "reapply upgrades an up-to-date release")

	current, err := c.CurrentRelease(ctx, project.Name)
	require.NoError(t, err)
	require.NotNil(t, current)
	assert.Equal(t, 2, current.Revision, "the reapply is a new revision")
}

// In an edition where a project has only its main namespace, an upgrade leaves the objects of a
// namespace the project dropped as the deployed revision has them: the release keeps them, so Helm does
// not delete them, and a change of the template does not reach them. A switch back, where the namespace
// is the project's again, renders them anew.
func TestClient_ReleaseLeavesTheObjectsOfDroppedNamespaces(t *testing.T) {
	t.Parallel()

	c := newReleaseClient(t)
	ctx := context.Background()
	var dropped map[string]struct{}
	c.SetDroppedNamespaces(func(context.Context, string) (map[string]struct{}, error) { return dropped, nil })
	project := &v1alpha3.Project{}
	project.Name = "proj"
	project.Spec.ProjectTemplateName = "custom"
	project.Annotations = map[string]string{v1alpha3.ProjectAnnotationNamespaceOutsideRelease: "true"}
	policy := func(namespace, version string) string {
		return "---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: policy\n  namespace: " + namespace + "\ndata:\n  version: " + version + "\n"
	}
	both := []v1alpha3.NamespaceStatus{{Name: "proj", Kind: v1alpha3.NamespaceKindMain}, {Name: "proj-db", Kind: v1alpha3.NamespaceKindAdditional}}
	// deployedPolicy is the version of the policy in the namespace, as the deployed revision holds it,
	// empty when it holds none.
	deployedPolicy := func(namespace string) string {
		t.Helper()
		last, err := c.conf.Releases.Last(ReleaseName(project.Name))
		require.NoError(t, err)
		for _, doc := range releaseutil.SplitManifests(last.Manifest) {
			var object struct {
				Kind     string `json:"kind"`
				Metadata struct {
					Name      string `json:"name"`
					Namespace string `json:"namespace"`
				} `json:"metadata"`
				Data map[string]string `json:"data"`
			}
			require.NoError(t, yaml.Unmarshal([]byte(doc), &object))
			if object.Kind == "ConfigMap" && object.Metadata.Name == "policy" && object.Metadata.Namespace == namespace {
				return object.Data["version"]
			}
		}
		return ""
	}

	// A commercial edition: the template renders into both namespaces.
	project.Status.Namespaces = both
	_, err := c.UpgradeManifests(ctx, project, policy("proj", "1")+policy("proj-db", "1"), nil, false, nil)
	require.NoError(t, err)
	require.Equal(t, "1", deployedPolicy("proj-db"))

	// CE: proj-db is dropped, the template changes and renders into the main namespace alone.
	project.Status.Namespaces = both[:1]
	dropped = map[string]struct{}{"proj-db": {}}
	_, err = c.UpgradeManifests(ctx, project, policy("proj", "2"), nil, false, nil)
	require.NoError(t, err)
	assert.Equal(t, "2", deployedPolicy("proj"))
	assert.Equal(t, "1", deployedPolicy("proj-db"), "the object stays in the release as it was")

	// Back to a commercial edition: proj-db is the project's again and follows the template.
	project.Status.Namespaces = both
	dropped = nil
	_, err = c.UpgradeManifests(ctx, project, policy("proj", "3")+policy("proj-db", "3"), nil, false, nil)
	require.NoError(t, err)
	assert.Equal(t, "3", deployedPolicy("proj-db"))
}

// frozenManifests keeps the documents of the given namespaces, in the order of the manifest, and
// nothing without namespaces to keep.
func TestFrozenManifests(t *testing.T) {
	t.Parallel()

	doc := func(kind, name, namespace string) string {
		return "---\napiVersion: v1\nkind: " + kind + "\nmetadata:\n  name: " + name + "\n  namespace: " + namespace + "\n"
	}
	manifest := doc("ConfigMap", "a", "proj") + doc("ConfigMap", "b", "proj-db") + doc("Secret", "c", "proj-cache") + doc("ConfigMap", "d", "proj-db")

	frozen, err := frozenManifests(manifest, map[string]struct{}{"proj-db": {}})
	require.NoError(t, err)
	objects, err := manifestObjects(frozen)
	require.NoError(t, err)
	assert.Equal(t, []ReleaseObject{
		{APIVersion: "v1", Kind: "ConfigMap", Namespace: "proj-db", Name: "b"},
		{APIVersion: "v1", Kind: "ConfigMap", Namespace: "proj-db", Name: "d"},
	}, objects)
	assert.Less(t, strings.Index(frozen, "name: b"), strings.Index(frozen, "name: d"))

	frozen, err = frozenManifests(manifest, nil)
	require.NoError(t, err)
	assert.Empty(t, frozen)
}

func TestForgetNamespace_AllStoredRevisions(t *testing.T) {
	c := newReleaseClient(t)
	const namespace = "---\napiVersion: v1\nkind: Namespace\nmetadata:\n  name: proj\n"
	expected := make(map[int]string)
	for i := 1; i <= 3; i++ {
		status := release.StatusSuperseded
		if i == 3 {
			status = release.StatusDeployed
		}
		expected[i] = fmt.Sprintf("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: control\n  namespace: proj\ndata:\n  revision: %q\n", fmt.Sprint(i))
		manifest := expected[i]
		if i != 2 {
			manifest += namespace
		}
		r := &release.Release{Name: ReleaseName("proj"), Version: i, Manifest: manifest, Info: &release.Info{Status: status}}
		require.NoError(t, c.conf.Releases.Create(r))
		t.Logf("before revision=%d status=%s namespace=%t hash=%x", i, status, i != 2, sha256.Sum256([]byte(manifest)))
	}
	for pass := 1; pass <= 2; pass++ {
		require.NoError(t, c.ForgetNamespace(t.Context(), "proj"))
		history, err := c.conf.Releases.History(ReleaseName("proj"))
		require.NoError(t, err)
		require.Len(t, history, 3)
		for _, r := range history {
			want := release.StatusSuperseded
			if r.Version == 3 {
				want = release.StatusDeployed
			}
			require.Equal(t, want, r.Info.Status)
			require.NotContains(t, r.Manifest, "kind: Namespace")
			require.Equal(t, strings.TrimSpace(expected[r.Version]), strings.TrimPrefix(strings.TrimSpace(r.Manifest), "---\n"))
			t.Logf("pass=%d revision=%d status=%s hash=%x", pass, r.Version, r.Info.Status, sha256.Sum256([]byte(r.Manifest)))
		}
	}
}

// addNamespaceToRevisions puts the main namespace of the project into every stored revision of its
// release, as a controller that keeps the namespace in the release writes them.
func addNamespaceToRevisions(t *testing.T, c *Client, name string) {
	t.Helper()
	history, err := c.conf.Releases.History(ReleaseName(name))
	require.NoError(t, err)
	for _, revision := range history {
		revision.Manifest += "---\napiVersion: v1\nkind: Namespace\nmetadata:\n  name: " + name +
			"\n  labels:\n    " + v1alpha3.ResourceLabelHeritage + ": " + v1alpha3.ResourceHeritageMultitenancy + "\n"
		require.NoError(t, c.conf.Releases.Update(revision))
	}
}

// The main namespace of a project marked to keep it out of the release -- made for a namespace that
// already existed, or new -- stays out of the release: the release does not hold it, so neither an
// upgrade nor an uninstall can delete it, and the render hands it to the project manager to apply
// instead, with the outside-release label and the keep annotation. The namespace of a project made
// before stays in the release, and a project without a release and the mark is not installed.
func TestClient_ReleaseKeepsTheNamespaceOfAMarkedProjectOut(t *testing.T) {
	t.Parallel()

	manifests := "---\napiVersion: v1\nkind: Namespace\nmetadata:\n  name: proj\n  labels:\n    security.deckhouse.io/pod-policy: baseline\n" +
		"---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: settings\n"
	project := func(marked, adopted bool) *v1alpha3.Project {
		p := &v1alpha3.Project{}
		p.Name = "proj"
		p.Spec.ProjectTemplateName = "custom"
		p.Annotations = map[string]string{}
		if marked {
			p.Annotations[v1alpha3.ProjectAnnotationNamespaceOutsideRelease] = "true"
		}
		if adopted {
			p.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID] = "uid-proj"
		}
		return p
	}

	for _, adopted := range []bool{true, false} {
		t.Run(fmt.Sprintf("marked, adopted %v", adopted), func(t *testing.T) {
			t.Parallel()
			c := newReleaseClient(t)
			outcome, err := c.UpgradeManifests(context.Background(), project(true, adopted), manifests, nil, false, nil)
			require.NoError(t, err)

			current, err := c.CurrentRelease(context.Background(), "proj")
			require.NoError(t, err)
			assert.NotContains(t, current.Objects, ReleaseObject{APIVersion: "v1", Kind: "Namespace", Name: "proj", Heritage: true})
			assert.Contains(t, current.Objects, ReleaseObject{APIVersion: "v1", Kind: "ConfigMap", Namespace: "proj", Name: "settings", Heritage: true})

			require.NotNil(t, outcome.Namespace, "the render hands the namespace to the project manager")
			want := map[string]string{
				"security.deckhouse.io/pod-policy":    "baseline",
				v1alpha3.ResourceLabelHeritage:        v1alpha3.ResourceHeritageMultitenancy,
				v1alpha3.ResourceLabelProject:         "proj",
				v1alpha3.ResourceLabelTemplate:        "custom",
				v1alpha3.NamespaceLabelOutsideRelease: "true",
			}
			if adopted {
				want[v1alpha3.NamespaceLabelAdopted] = "true"
			}
			assert.Equal(t, want, outcome.Namespace.GetLabels())
			assert.NotContains(t, outcome.Namespace.GetAnnotations(), ResourcePolicy, "keep has a field manager of its own in the project manager")
			assert.Nil(t, outcome.NamespaceOnce)

			analyzed, err := c.AnalyzeManifests(project(true, adopted), manifests)
			require.NoError(t, err)
			require.NotNil(t, analyzed.Namespace, "a reconcile that finds the release up to date applies the namespace as well")
			assert.Equal(t, outcome.Namespace.GetLabels(), analyzed.Namespace.GetLabels())
		})
	}

	// The stored release of a marked project holds the namespace: an older controller wrote it during a
	// rollout. An upgrade deletes what left the release, so nothing is rendered until the namespace
	// leaves every stored revision (ForgetNamespace), and Helm never sees it go.
	t.Run("marked, the stored release holds the namespace", func(t *testing.T) {
		t.Parallel()
		c := newReleaseClient(t)
		recorder := &buildRecorder{PrintingKubeClient: &kubefake.PrintingKubeClient{Out: io.Discard}}
		c.conf.KubeClient = recorder
		_, err := c.UpgradeManifests(context.Background(), project(true, false), manifests, nil, false, nil)
		require.NoError(t, err)
		addNamespaceToRevisions(t, c, "proj")
		recorder.built = nil

		more := manifests + "---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: more\n"
		_, err = c.UpgradeManifests(context.Background(), project(true, false), more, nil, false, nil)
		require.ErrorIs(t, err, ErrNamespaceInRelease)
		assert.Empty(t, recorder.built, "nothing is rendered while a revision holds the namespace")

		require.NoError(t, c.ForgetNamespace(context.Background(), "proj"))
		_, err = c.UpgradeManifests(context.Background(), project(true, false), more, nil, false, nil)
		require.NoError(t, err)
		for _, built := range recorder.built {
			assert.NotContains(t, built, "kind: Namespace", "the upgrade must not see the namespace in any revision")
		}
		history, err := c.conf.Releases.History("proj")
		require.NoError(t, err)
		for _, revision := range history {
			assert.NotContains(t, revision.Manifest, "kind: Namespace", "revision %d", revision.Version)
		}
	})

	// A project on a template that renders nothing but the namespace has an empty release once the
	// namespace stays out of it: Helm installs it and finds it up to date afterwards.
	t.Run("marked, nothing but the namespace", func(t *testing.T) {
		t.Parallel()
		c := newReleaseClient(t)
		only := "---\napiVersion: v1\nkind: Namespace\nmetadata:\n  name: proj\n"
		outcome, err := c.UpgradeManifests(context.Background(), project(true, false), only, nil, false, nil)
		require.NoError(t, err)
		assert.True(t, outcome.Applied)
		require.NotNil(t, outcome.Namespace)

		current, err := c.CurrentRelease(context.Background(), "proj")
		require.NoError(t, err)
		require.NotNil(t, current)
		assert.Empty(t, current.Objects)

		again, err := c.UpgradeManifests(context.Background(), project(true, false), only, nil, false, nil)
		require.NoError(t, err)
		assert.False(t, again.Applied, "the empty release is up to date")
	})

	// A project without the mark and without a release is not installed: the project manager marks it
	// first. Nothing is stored.
	t.Run("a new project without the mark", func(t *testing.T) {
		t.Parallel()
		c := newReleaseClient(t)
		_, err := c.UpgradeManifests(context.Background(), project(false, false), manifests, nil, false, nil)
		require.ErrorIs(t, err, ErrNoRelease)
		_, err = c.conf.Releases.History("proj")
		assert.ErrorIs(t, err, driver.ErrReleaseNotFound, "nothing is stored")
	})

	// A project an earlier version installed -- before this version, or during a rollout -- has a release
	// and no mark. Nothing is rendered: the project manager takes the namespace out of the release and
	// marks the project first, whether a revision holds the namespace or not.
	t.Run("installed by an earlier version", func(t *testing.T) {
		for _, held := range []bool{true, false} {
			t.Run(fmt.Sprintf("a revision holds the namespace %v", held), func(t *testing.T) {
				t.Parallel()
				c := newReleaseClient(t)
				recorder := &buildRecorder{PrintingKubeClient: &kubefake.PrintingKubeClient{Out: io.Discard}}
				c.conf.KubeClient = recorder
				_, err := c.UpgradeManifests(context.Background(), project(true, false), manifests, nil, false, nil)
				require.NoError(t, err)
				if held {
					addNamespaceToRevisions(t, c, "proj")
				}
				recorder.built = nil

				_, err = c.UpgradeManifests(context.Background(), project(false, false), manifests+"---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: more\n", nil, false, nil)
				require.ErrorIs(t, err, ErrNamespaceInRelease)
				assert.Empty(t, recorder.built, "nothing is rendered before the project is marked")
			})
		}
	})

	// A main namespace that the template renders as unmanaged is applied in full only where the render
	// creates the unmanaged objects; every apply carries only the keys of the module, so a later render,
	// which skips the namespace, does not take the labels of the template off it.
	t.Run("marked, an unmanaged namespace", func(t *testing.T) {
		t.Parallel()
		c := newReleaseClient(t)
		unmanaged := "---\napiVersion: v1\nkind: Namespace\nmetadata:\n  name: proj\n  labels:\n    " + v1alpha3.ResourceLabelUnmanaged + ": \"true\"\n    team: a\n" +
			"---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: settings\n"
		module := map[string]string{
			v1alpha3.ResourceLabelProject:         "proj",
			v1alpha3.ResourceLabelTemplate:        "custom",
			v1alpha3.NamespaceLabelOutsideRelease: "true",
		}

		first, err := c.UpgradeManifests(context.Background(), project(true, false), unmanaged, nil, false, nil)
		require.NoError(t, err)
		require.NotNil(t, first.NamespaceOnce, "the first install applies the namespace as the template makes it")
		assert.Equal(t, "a", first.NamespaceOnce.GetLabels()["team"])
		assert.NotContains(t, first.NamespaceOnce.GetLabels(), v1alpha3.ResourceLabelHeritage)
		require.NotNil(t, first.Namespace)
		assert.Equal(t, module, first.Namespace.GetLabels())

		later, err := c.UpgradeManifests(context.Background(), project(true, false), unmanaged+"---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: more\n", nil, false, nil)
		require.NoError(t, err)
		assert.Nil(t, later.NamespaceOnce)
		require.NotNil(t, later.Namespace)
		assert.Equal(t, module, later.Namespace.GetLabels(), "a later render keeps to the keys of the module")
		assert.NotContains(t, later.Namespace.GetAnnotations(), ResourcePolicy, "keep has a field manager of its own in the project manager")

		restored, err := c.UpgradeManifests(context.Background(), project(true, false), unmanaged+"---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: more\n", nil, true, nil)
		require.NoError(t, err)
		require.NotNil(t, restored.NamespaceOnce, "a namespace that is gone is restored as the template makes it")
	})
}

// lostUpdates is a release driver whose next lose updates fail, as a write to an API server that goes
// away does: the request is not retried and leaves no trace on the server. It stores copies, as the
// secrets in the API server are: the memory driver keeps the release it is given, and a change Helm
// makes to it afterwards would reach the storage without a write.
type lostUpdates struct {
	driver.Driver
	lose int
}

func (d *lostUpdates) Create(key string, rls *release.Release) error {
	return d.Driver.Create(key, storedCopy(rls))
}

func (d *lostUpdates) Update(key string, rls *release.Release) error {
	if d.lose > 0 {
		d.lose--
		return errors.New("the API server went away")
	}
	return d.Driver.Update(key, storedCopy(rls))
}

// storedCopy copies the release down to its info, the part a write changes.
func storedCopy(rls *release.Release) *release.Release {
	stored := *rls
	if rls.Info != nil {
		info := *rls.Info
		stored.Info = &info
	}
	return &stored
}

// Helm swallows a failure of the last write of an install, the one that records the revision as
// deployed, and reports success: the revision stays pending-install, and the project was Deployed over a
// release the next reconcile took for a cut-off install. The install is read back past any cache and
// recorded again; a write that fails again fails the install.
func TestClient_ReleaseConfirmsTheInstalledRevision(t *testing.T) {
	t.Parallel()

	// every subtest renders its own project: the post-renderer fills its status
	project := func() *v1alpha3.Project {
		project := &v1alpha3.Project{}
		project.Name = "proj"
		project.Spec.ProjectTemplateName = "custom"
		project.Annotations = map[string]string{v1alpha3.ProjectAnnotationNamespaceOutsideRelease: "true"}
		return project
	}
	text := &v1alpha1.ProjectTemplate{Spec: v1alpha1.ProjectTemplateSpec{
		ResourcesTemplate: "---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: settings\n",
	}}

	t.Run("the lost write is recorded again", func(t *testing.T) {
		t.Parallel()
		c := newReleaseClient(t)
		c.conf.Releases = storage.Init(&lostUpdates{Driver: driver.NewMemory(), lose: 1})

		_, err := c.Upgrade(context.Background(), project(), text, nil, false, nil)
		require.NoError(t, err)

		stored, err := c.conf.Releases.Get("proj", 1)
		require.NoError(t, err)
		assert.Equal(t, release.StatusDeployed, stored.Info.Status, "the installed revision is recorded as deployed")
	})

	t.Run("a write that fails again fails the install", func(t *testing.T) {
		t.Parallel()
		c := newReleaseClient(t)
		c.conf.Releases = storage.Init(&lostUpdates{Driver: driver.NewMemory(), lose: 2})

		_, err := c.Upgrade(context.Background(), project(), text, nil, false, nil)
		require.Error(t, err, "the project is not Deployed over a revision that is not recorded")
		assert.ErrorContains(t, err, "the API server went away")
	})
}

// validationProbe records how Helm builds manifests without needing API discovery.
type validationProbe struct {
	*kubefake.PrintingKubeClient
	validation []bool
}

func (p *validationProbe) Build(r io.Reader, validate bool) (kube.ResourceList, error) {
	p.validation = append(p.validation, validate)
	return p.PrintingKubeClient.Build(r, validate)
}

func TestReleaseBuildsManifestsWithoutOpenAPIValidation(t *testing.T) {
	c := newReleaseClient(t)
	probe := &validationProbe{PrintingKubeClient: &kubefake.PrintingKubeClient{Out: io.Discard}}
	c.conf.KubeClient = probe
	project := releaseProject("proj")
	for _, operation := range []string{"install", "upgrade"} {
		t.Run(operation, func(t *testing.T) {
			probe.validation = nil
			outcome, err := c.Upgrade(context.Background(), project, configMapTemplate(operation), nil, false, nil)
			require.NoError(t, err)
			require.True(t, outcome.Applied)
			require.NotEmpty(t, probe.validation)
			assert.NotContains(t, probe.validation, true)
		})
	}
}

func TestReleasedNamespace(t *testing.T) {
	revision := func(version int, manifest string) *release.Release {
		return &release.Release{Version: version, Manifest: manifest}
	}
	namespace := func(labels string) string {
		return "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: proj\n  labels:\n" + labels + "  annotations:\n    note: x\n"
	}
	configMap := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm\n  namespace: proj\n  labels:\n    cm: x\n"

	t.Run("no revision holds a namespace", func(t *testing.T) {
		released, err := releasedNamespace([]*release.Release{revision(1, configMap)})
		require.NoError(t, err)
		assert.Nil(t, released)
	})
	t.Run("the keys of every revision", func(t *testing.T) {
		released, err := releasedNamespace([]*release.Release{
			revision(2, namespace("    b: x\n")+"---\n"+configMap),
			revision(1, namespace("    a: x\n    projects.deckhouse.io/unmanaged: \"\"\n")),
		})
		require.NoError(t, err)
		require.NotNil(t, released)
		assert.Equal(t, []string{"a", "b", "projects.deckhouse.io/unmanaged"}, released.Labels, "the labels of the ConfigMap are not the namespace's")
		assert.Equal(t, []string{"note"}, released.Annotations)
		assert.True(t, released.Unmanaged, "an earlier revision renders the namespace as unmanaged")
	})
	t.Run("no revision renders the namespace as unmanaged", func(t *testing.T) {
		released, err := releasedNamespace([]*release.Release{
			revision(1, namespace("    a: x\n")),
			revision(2, namespace("    b: x\n")),
		})
		require.NoError(t, err)
		assert.False(t, released.Unmanaged)
	})
}
