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
	"bytes"
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"

	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/releaseutil"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	"controller/apis/deckhouse.io/v1alpha3"
)

const (
	// nativeChartTemplate is the only template of the chart a natively rendered release is built
	// from (see buildEmptyChart).
	nativeChartTemplate = "templates/manifests.yaml"
	// helmTextChartTemplate is the template of the chart a Helm text is rendered with: it passes the
	// resourcesTemplate text from the release values through the Helm template engine (helmlib).
	helmTextChartTemplate = "templates/template.yaml"

	// ResourcePolicy is the annotation Helm reads before it deletes an object that left the release;
	// with ResourcePolicyKeep it leaves the object in place.
	ResourcePolicy     = "helm.sh/resource-policy"
	ResourcePolicyKeep = "keep"
)

// ProjectRelease is what the project manager reads of a deployed revision of a project release: how
// it was rendered and which objects its manifest holds.
type ProjectRelease struct {
	// Revision is the version of the release.
	Revision int
	// HelmText reports that the revision was rendered from the resourcesTemplate of a template, by
	// the chart of helmlib. A natively rendered revision is not, and neither is one of another chart.
	HelmText bool
	// Administrators are the administrators in the parameters a Helm text was rendered with, which a
	// text written for the v1alpha2 Project layout read as a list of {subject, name}. They are empty
	// for any other revision, and for parameters of another shape.
	Administrators []v1alpha3.Administrator
	// Objects are the objects of the manifest, as the post-renderer pinned them.
	Objects []ReleaseObject
}

// ReleaseObject identifies one object of a release manifest, and says how the manifest marks it.
type ReleaseObject struct {
	APIVersion string
	Kind       string
	Namespace  string
	Name       string
	// Heritage reports that the manifest labels the object heritage: multitenancy-manager, the way the
	// post-renderer labels every object it does not skip.
	Heritage bool
	// Keep reports that the manifest annotates the object helm.sh/resource-policy: keep.
	Keep bool
}

// ReleaseChange is what an upgrade does to a deployed release: the revision it replaces, and the
// objects the release holds once it is upgraded, the way the post-renderer passes them. Helm deletes
// every object of the deployed revision that is not among the targets, unless the live object carries
// helm.sh/resource-policy: keep.
type ReleaseChange struct {
	Deployed *ProjectRelease
	Targets  []ReleaseObject
	// Manifest is the post-rendered manifest the targets are read from: the objects as the upgrade
	// writes them.
	Manifest string
	// Native reports that the upgrade renders the release natively, from the structured fields of a
	// template.
	Native bool
	// NextRevision is the version Helm will store for this upgrade: one more than the newest revision
	// already in the history. It is known before the upgrade runs. Zero means the caller did not fill
	// it, and a handover recorded with zero is rolled back rather than treated as deployed.
	NextRevision int
}

// BeforeUpgrade runs where an upgrade is about to replace a deployed revision, and an error stops the
// upgrade. It does not run on a first install, nor on a reconcile that finds the release up to date.
type BeforeUpgrade func(ctx context.Context, change ReleaseChange) error

// newProjectRelease reads a revision of a project release: which chart rendered it, the administrators
// of a Helm text, and the objects of the manifest.
func newProjectRelease(rel *release.Release) (*ProjectRelease, error) {
	summary := &ProjectRelease{Revision: rel.Version}
	if rel.Chart != nil {
		summary.HelmText = slices.ContainsFunc(rel.Chart.Templates, func(file *chart.File) bool {
			return file.Name == helmTextChartTemplate
		})
	}
	if summary.HelmText {
		// The values are those of buildValues: the project under project, keyed by its yaml tags.
		parameters, _, _ := unstructured.NestedFieldNoCopy(rel.Config, "project", "parameters")
		fields, _ := parameters.(map[string]any)
		summary.Administrators = ParameterAdministrators(fields)
	}

	objects, err := manifestObjects(rel.Manifest)
	if err != nil {
		return nil, fmt.Errorf("read the manifest of the '%s' release revision %d: %w", rel.Name, rel.Version, err)
	}
	summary.Objects = objects
	return summary, nil
}

// ParameterAdministrators reads the administrators parameter of the v1alpha2 Project layout: a list of
// {subject, name}. An entry of another shape names no administrator; keys next to subject and name
// are not read.
func ParameterAdministrators(parameters map[string]any) []v1alpha3.Administrator {
	entries, _ := parameters["administrators"].([]any)
	var administrators []v1alpha3.Administrator
	for _, entry := range entries {
		fields, _ := entry.(map[string]any)
		kind, _ := fields["subject"].(string)
		name, _ := fields["name"].(string)
		if kind == "" || name == "" {
			continue
		}
		administrators = append(administrators, v1alpha3.Administrator{Kind: kind, Name: name})
	}
	return administrators
}

// deployedRevision is the revision an upgrade replaces and diffs against, picked the way Helm picks
// it: the latest deployed one, or else the latest when it failed or was superseded. Without one the
// upgrade installs anew. releases are sorted newest first.
func deployedRevision(releases []*release.Release) *release.Release {
	if len(releases) == 0 {
		return nil
	}
	for _, revision := range releases {
		if revision.Info != nil && revision.Info.Status == release.StatusDeployed {
			return revision
		}
	}
	if latest := releases[0]; latest.Info != nil &&
		(latest.Info.Status == release.StatusFailed || latest.Info.Status == release.StatusSuperseded) {
		return latest
	}
	return nil
}

// releaseChange reads the deployed revision and lists the objects the release holds once it is
// upgraded from the chart and the values, or from the native manifests: what the post-renderer
// passes of their render, a kind the cluster does not serve left out as the upgrade leaves it out.
// The post-renderer runs on a copy of the project, so the status the upgrade fills stays as it is.
// firstInstall renders as a first install does, for the upgrade that finishes a cut-off one.
func (c *Client) releaseChange(
	project *v1alpha3.Project,
	deployed *release.Release,
	ch *chart.Chart,
	values map[string]any,
	manifests string,
	frozen string,
	versions map[string]struct{},
	firstInstall bool,
) (ReleaseChange, error) {
	summary, err := newProjectRelease(deployed)
	if err != nil {
		return ReleaseChange{}, err
	}

	rendered := ""
	if manifests == "" {
		if rendered, err = renderChart(ch, values, project.Name); err != nil {
			return ReleaseChange{}, err
		}
	}
	post := newPostRenderer(project.DeepCopy(), versions, c.logger, firstInstall)
	post.manifests = manifests
	post.frozen = frozen
	out, err := post.Run(bytes.NewBufferString(rendered))
	if err != nil {
		return ReleaseChange{}, fmt.Errorf("post render: %w", err)
	}
	manifest := out.String()
	targets, err := manifestObjects(manifest)
	if err != nil {
		return ReleaseChange{}, fmt.Errorf("read the post-rendered manifests: %w", err)
	}
	return ReleaseChange{Deployed: summary, Targets: targets, Manifest: manifest, Native: manifests != ""}, nil
}

// frozenObjects is what an upgrade from the deployed revision carries over as it is: its objects in the
// namespaces the project dropped, in an edition where a project has only its main namespace. The
// controller stops managing them but does not delete them: the upgrade leaves them as they are, a
// change of the template does not reach them, and a switch back to an edition with additional
// namespaces renders them again.
func (c *Client) frozenObjects(ctx context.Context, project string, deployed *release.Release) (string, error) {
	if c.dropped == nil || deployed == nil {
		return "", nil
	}
	dropped, err := c.dropped(ctx, project)
	if err != nil {
		return "", fmt.Errorf("read the namespaces the project dropped: %w", err)
	}
	return frozenManifests(deployed.Manifest, dropped)
}

// frozenManifests returns the documents of the manifest whose objects are in one of the namespaces, in
// the order of the manifest, each one after its separator.
func frozenManifests(manifest string, namespaces map[string]struct{}) (string, error) {
	if len(namespaces) == 0 {
		return "", nil
	}
	docs := releaseutil.SplitManifests(manifest)
	keys := make([]string, 0, len(docs))
	for key := range docs {
		keys = append(keys, key)
	}
	sort.Sort(releaseutil.BySplitManifestsOrder(keys))

	var builder strings.Builder
	for _, key := range keys {
		var head struct {
			Kind     string `json:"kind"`
			Metadata struct {
				Namespace string `json:"namespace"`
			} `json:"metadata"`
		}
		if err := yaml.Unmarshal([]byte(docs[key]), &head); err != nil {
			return "", fmt.Errorf("parse a manifest document: %w", err)
		}
		if _, ok := namespaces[head.Metadata.Namespace]; head.Kind == "" || !ok {
			continue
		}
		builder.WriteString("\n---\n")
		builder.WriteString(docs[key])
	}
	return builder.String(), nil
}

// withoutObjects returns the manifest without the objects drop picks by kind and namespace, keeping the
// order of the other documents, and whether it dropped any.
func withoutObjects(manifest string, drop func(kind, namespace string) bool) (string, bool, error) {
	return withoutReleaseDocuments(manifest, func(doc string) (bool, error) {
		var head struct {
			Kind     string
			Metadata struct{ Namespace string }
		}
		if err := yaml.Unmarshal([]byte(doc), &head); err != nil {
			return false, err
		}
		return drop(head.Kind, head.Metadata.Namespace), nil
	})
}

func withoutReleaseDocuments(manifest string, drop func(string) (bool, error)) (string, bool, error) {
	docs := releaseutil.SplitManifests(manifest)
	keys := make([]string, 0, len(docs))
	for key := range docs {
		keys = append(keys, key)
	}
	sort.Sort(releaseutil.BySplitManifestsOrder(keys))

	dropped := false
	var builder strings.Builder
	for _, key := range keys {
		omit, err := drop(docs[key])
		if err != nil {
			return "", false, fmt.Errorf("read release document: %w", err)
		}
		if omit {
			dropped = true
			continue
		}
		builder.WriteString("\n---\n")
		builder.WriteString(docs[key])
	}
	return builder.String(), dropped, nil
}

// manifestObjects lists the objects of a manifest, sorted by kind, namespace and name.
func manifestObjects(manifest string) ([]ReleaseObject, error) {
	docs := releaseutil.SplitManifests(manifest)
	objects := make([]ReleaseObject, 0, len(docs))
	for _, doc := range docs {
		var head struct {
			APIVersion string `json:"apiVersion"`
			Kind       string `json:"kind"`
			Metadata   struct {
				Name        string            `json:"name"`
				Namespace   string            `json:"namespace"`
				Labels      map[string]string `json:"labels"`
				Annotations map[string]string `json:"annotations"`
			} `json:"metadata"`
		}
		if err := yaml.Unmarshal([]byte(doc), &head); err != nil {
			return nil, fmt.Errorf("parse a manifest document: %w", err)
		}
		if head.Kind == "" {
			continue
		}
		objects = append(objects, ReleaseObject{
			APIVersion: head.APIVersion,
			Kind:       head.Kind,
			Namespace:  head.Metadata.Namespace,
			Name:       head.Metadata.Name,
			Heritage:   head.Metadata.Labels[v1alpha3.ResourceLabelHeritage] == v1alpha3.ResourceHeritageMultitenancy,
			Keep:       head.Metadata.Annotations[ResourcePolicy] == ResourcePolicyKeep,
		})
	}
	slices.SortFunc(objects, func(a, b ReleaseObject) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Name, b.Name))
	})
	return objects, nil
}

// NamespaceKeptIn reports whether the manifests a project template renders keep the main namespace of
// the project when the project is deleted: the Namespace named like the project carries the
// projects.deckhouse.io/unmanaged label or the helm.sh/resource-policy: keep annotation, the marks a
// Helm release left such an object alone by. It is read from the render of the template, not from the
// live namespace, where anybody who may update the namespace could put either mark.
func NamespaceKeptIn(manifests, projectName string) (bool, error) {
	for _, doc := range releaseutil.SplitManifests(manifests) {
		object := new(unstructured.Unstructured)
		if err := yaml.Unmarshal([]byte(doc), &object.Object); err != nil {
			return false, fmt.Errorf("parse a manifest document: %w", err)
		}
		objects := []unstructured.Unstructured{*object}
		if object.IsList() {
			list, err := object.ToList()
			if err != nil {
				return false, fmt.Errorf("read a list in the manifests: %w", err)
			}
			objects = list.Items
		}
		for _, item := range objects {
			if item.GetKind() != "Namespace" || item.GetName() != projectName {
				continue
			}
			if _, unmanaged := item.GetLabels()[v1alpha3.ResourceLabelUnmanaged]; unmanaged {
				return true, nil
			}
			if item.GetAnnotations()[ResourcePolicy] == ResourcePolicyKeep {
				return true, nil
			}
		}
	}
	return false, nil
}

// ReleasedNamespace is the main namespace of a project as the stored revisions of its release hold it:
// the keys of the labels and annotations Helm applied to it from the manifests of the revisions, and
// whether any revision renders it as unmanaged (the projects.deckhouse.io/unmanaged label), in which case
// its labels and annotations are the template's once, not the release's for good. Any revision counts:
// an upgrade of an earlier version replaced an unmanaged main namespace with the bare one in the later
// revisions, and the template renders it as unmanaged all the same.
type ReleasedNamespace struct {
	Labels      []string
	Annotations []string
	Unmanaged   bool
}

// releasedNamespace collects the keys of the labels and annotations of the Namespace objects in the
// manifests of the revisions, each key once and sorted. It is nil when no revision holds a Namespace.
func releasedNamespace(revisions []*release.Release) (*ReleasedNamespace, error) {
	var released *ReleasedNamespace
	labels, annotations := map[string]struct{}{}, map[string]struct{}{}
	for _, revision := range revisions {
		if revision == nil || !strings.Contains(revision.Manifest, "Namespace") {
			continue
		}
		for _, doc := range releaseutil.SplitManifests(revision.Manifest) {
			var head struct {
				Kind     string `json:"kind"`
				Metadata struct {
					Labels      map[string]string `json:"labels"`
					Annotations map[string]string `json:"annotations"`
				} `json:"metadata"`
			}
			if err := yaml.Unmarshal([]byte(doc), &head); err != nil {
				return nil, fmt.Errorf("parse a manifest document of revision %d: %w", revision.Version, err)
			}
			if head.Kind != "Namespace" {
				continue
			}
			if released == nil {
				released = new(ReleasedNamespace)
			}
			if _, unmanaged := head.Metadata.Labels[v1alpha3.ResourceLabelUnmanaged]; unmanaged {
				released.Unmanaged = true
			}
			for key := range head.Metadata.Labels {
				labels[key] = struct{}{}
			}
			for key := range head.Metadata.Annotations {
				annotations[key] = struct{}{}
			}
		}
	}
	if released == nil {
		return nil, nil
	}
	released.Labels = slices.Sorted(maps.Keys(labels))
	released.Annotations = slices.Sorted(maps.Keys(annotations))
	return released, nil
}
