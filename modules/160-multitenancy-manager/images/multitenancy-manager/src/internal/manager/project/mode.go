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
	"strconv"

	"github.com/prometheus/client_golang/prometheus"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/metrics"

	"controller/apis/deckhouse.io/v1alpha3"
	namespacemanager "controller/internal/manager/namespace"
)

// The operations of directNamespaceChanges.
const (
	directChangeDelete = "delete"
	directChangeUpdate = "update"
)

// directNamespaceChanges counts the changes made to a project through its namespace: a namespace deleted
// directly, which deletes the project, and a template parameter set on the namespace, which goes into the
// project. Only the leader counts; the series of both operations start at zero, so that the first change
// is an increase. The namespace is not a label, as its names come and go without bound: the controller
// log names it, in a line with "changed directly".
var directNamespaceChanges = prometheus.NewCounterVec(prometheus.CounterOpts{
	Name: "d8_multitenancy_manager_adopted_namespace_direct_changes_total",
	Help: "The changes made to a project managed through its namespace by deleting the namespace (delete) or by changing a template parameter on it (update).",
}, []string{"operation"})

func init() {
	metrics.Registry.MustRegister(directNamespaceChanges)
	directNamespaceChanges.WithLabelValues(directChangeDelete)
	directNamespaceChanges.WithLabelValues(directChangeUpdate)
}

// handleNamespaceMode handles a project managed through its namespace (v1alpha3.LabelManagedThroughNamespace)
// and reports whether the reconcile is done. In this order, before anything that could create the
// namespace again:
//
//  1. a namespace that is gone or terminating, as read past the cache, was deleted directly: the
//     project is deleted, on its UID. A cache that has not seen the namespace yet does not count;
//  2. a namespace that is there but is not the one the project was made for -- created under the name
//     after that one was deleted -- is not deleted with the project: the project leaves the mode;
//  3. the project leaves the mode when its spec was changed by anybody but the controller, when its
//     namespace no longer carries the mode label, or when it has a ProjectNamespace;
//  4. otherwise the template parameters on the namespace go into the spec of the project.
func (m *Manager) handleNamespaceMode(ctx context.Context, project *v1alpha3.Project) (bool, error) {
	if !project.DeletionTimestamp.IsZero() {
		return false, nil
	}
	if !project.ManagedThroughNamespace() {
		if err := m.endNamespaceModeOfTheNamespace(ctx, project); err != nil {
			return false, err
		}
		return false, m.recordTheNamespaceTakenOver(ctx, project)
	}

	namespace := new(corev1.Namespace)
	switch err := m.apiReader.Get(ctx, client.ObjectKey{Name: project.Name}, namespace); {
	case apierrors.IsNotFound(err):
		namespace = nil
	case err != nil:
		return true, fmt.Errorf("get the '%s' namespace: %w", project.Name, err)
	}

	// A namespace there with another UID than the one the project was made for was created under the name
	// after that one was deleted: the project goes as with a deleted namespace, the namespace is left to
	// itself -- the deletion of the project goes by the UID -- and becomes a project of its own again.
	replaced := namespace != nil && namespacemanager.MadeForAnotherNamespace(project, namespace)
	if namespace == nil || !namespace.DeletionTimestamp.IsZero() || replaced {
		m.logger.Info("the namespace of the project managed through it was deleted, delete the project", "project", project.Name, "replaced", replaced)
		uid := project.UID
		switch err := m.client.Delete(ctx, project, client.Preconditions{UID: &uid, ResourceVersion: &project.ResourceVersion}); {
		case err == nil:
			directNamespaceChanges.WithLabelValues(directChangeDelete).Inc()
			m.logger.Info("the namespace of the project managed through it was changed directly: deleted, the project is deleted", "project", project.Name, "namespace", project.Name)
		case !apierrors.IsNotFound(err) && !apierrors.IsConflict(err):
			return true, fmt.Errorf("delete the '%s' project: %w", project.Name, err)
		}
		return true, nil
	}

	reason := namespacemanager.ManagedThroughNamespaceEnds(project, namespace)
	if reason == "" {
		has, err := m.hasProjectNamespace(ctx, project.Name)
		if err != nil {
			return true, err
		}
		if has {
			reason = "the project has a ProjectNamespace"
		}
	}
	if reason != "" {
		m.logger.Info("the project is no longer managed through its namespace", "project", project.Name, "reason", reason)
		if err := namespacemanager.LeaveManagedThroughNamespace(ctx, m.client, m.apiReader, project); err != nil {
			return true, err
		}
		delete(project.Labels, v1alpha3.LabelManagedThroughNamespace)
		delete(project.Annotations, v1alpha3.ProjectAnnotationAdoptedGeneration)
		return false, nil
	}

	return false, m.syncFromNamespace(ctx, project, namespace)
}

// endNamespaceModeOfTheNamespace takes the mode label off the namespace of a project that is not managed
// through it. The label lets the namespace be deleted directly, which a project managed through the
// Project must not allow; it stays behind when the adoption labelled the namespace and the Project of the
// name turned out to be made by somebody else, or when a project left the mode halfway. The namespace is
// read from the cache: the label it shows is the one to take off.
func (m *Manager) endNamespaceModeOfTheNamespace(ctx context.Context, project *v1alpha3.Project) error {
	namespace := new(corev1.Namespace)
	switch err := m.client.Get(ctx, client.ObjectKey{Name: project.Name}, namespace); {
	case apierrors.IsNotFound(err):
		return nil
	case err != nil:
		return fmt.Errorf("get the '%s' namespace: %w", project.Name, err)
	}
	if _, ok := namespace.Labels[v1alpha3.LabelManagedThroughNamespace]; !ok {
		return nil
	}
	m.logger.Info("the namespace of a project managed through the Project carries the mode label, take it off", "project", project.Name)
	return namespacemanager.LeaveManagedThroughNamespace(ctx, m.client, m.apiReader, project)
}

// recordTheNamespaceTakenOver records the UID of the namespace a project made for an existing namespace,
// and managed through the Project, has now: a namespace created under the name after the one the project
// was made for -- by an older controller during a rollout, or by an administrator -- is taken over by the
// project, as the project takes over its namespace created again, and its UID tells it from the next one.
// The namespace is read past the cache; one without the project label is labelled by the reconcile.
func (m *Manager) recordTheNamespaceTakenOver(ctx context.Context, project *v1alpha3.Project) error {
	recorded, ok := project.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID]
	if !ok {
		return nil
	}
	namespace := new(corev1.Namespace)
	switch err := m.apiReader.Get(ctx, client.ObjectKey{Name: project.Name}, namespace); {
	case apierrors.IsNotFound(err):
		return nil
	case err != nil:
		return fmt.Errorf("get the '%s' namespace: %w", project.Name, err)
	}
	if !namespace.DeletionTimestamp.IsZero() || recorded == string(namespace.UID) {
		return nil
	}
	m.logger.Info("the project takes over the namespace created again under its name", "project", project.Name, "namespace", namespace.UID)
	updated := project.DeepCopy()
	updated.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID] = string(namespace.UID)
	if err := m.client.Update(ctx, updated); err != nil {
		return fmt.Errorf("record the UID of the '%s' namespace: %w", project.Name, err)
	}
	*project = *updated
	return nil
}

// hasProjectNamespace reports whether a ProjectNamespace is in the main namespace of the project.
func (m *Manager) hasProjectNamespace(ctx context.Context, projectName string) (bool, error) {
	list := new(v1alpha3.ProjectNamespaceList)
	if err := m.client.List(ctx, list, client.InNamespace(projectName), client.Limit(1)); err != nil {
		return false, fmt.Errorf("list the project namespaces of the '%s' project: %w", projectName, err)
	}
	return len(list.Items) > 0, nil
}

// syncFromNamespace writes into the spec of a project managed through its namespace the template and the
// parameters the namespace says, what the adoption of the namespace would give: the template parameters
// on the namespace are the source. A spec that already says so is not written, so a reconcile after
// the write changes nothing. The spec is written on the resourceVersion of the project the mode was
// checked on, and the generation the write produced is recorded by a second write: a change somebody
// makes in between fails the first write, and a failure of the second leaves a generation larger than
// the record, which takes the project out of the mode rather than hide a change.
func (m *Manager) syncFromNamespace(ctx context.Context, project *v1alpha3.Project, namespace *corev1.Namespace) error {
	template := namespacemanager.TemplateFor(namespace)
	parameters := namespacemanager.ParametersFor(namespace, template)
	if project.Spec.ProjectTemplateName == template && sameParameters(project.Spec.Parameters, parameters) {
		return nil
	}

	m.logger.Info("take the template parameters of the namespace into the project managed through it",
		"project", project.Name, "template", template)
	updated := project.DeepCopy()
	updated.Spec.ProjectTemplateName = template
	updated.Spec.Parameters = parameters
	if err := m.client.Update(ctx, updated); err != nil {
		return fmt.Errorf("write the template parameters of the '%s' namespace into its project: %w", project.Name, err)
	}
	directNamespaceChanges.WithLabelValues(directChangeUpdate).Inc()
	m.logger.Info("the namespace of the project managed through it was changed directly: its template parameters went into the project", "project", project.Name, "namespace", namespace.Name)

	if updated.Annotations == nil {
		updated.Annotations = map[string]string{}
	}
	updated.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration] = strconv.FormatInt(updated.Generation, 10)
	if err := m.client.Update(ctx, updated); err != nil {
		return fmt.Errorf("record the generation of the '%s' project: %w", project.Name, err)
	}
	*project = *updated
	return nil
}

// sameParameters compares the parameters of a spec with the ones the namespace gives, a missing map and
// an empty one alike.
func sameParameters(spec, derived map[string]any) bool {
	if len(spec) == 0 && len(derived) == 0 {
		return true
	}
	// Compared as JSON: the spec comes from the API server as decoded JSON, while the derived parameters
	// are built in Go, with other types for the same values.
	specJSON, err := json.Marshal(spec)
	if err != nil {
		return false
	}
	derivedJSON, err := json.Marshal(derived)
	if err != nil {
		return false
	}
	var a, b any
	if json.Unmarshal(specJSON, &a) != nil || json.Unmarshal(derivedJSON, &b) != nil {
		return false
	}
	return equality.Semantic.DeepEqual(a, b)
}
