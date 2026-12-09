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
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"controller/apis/deckhouse.io/v1alpha3"
	namespacemanager "controller/internal/manager/namespace"
)

// ExitNamespaceMode takes a project out of the management through its namespace that an earlier version
// left on it (the projects.deckhouse.io/managed-through-namespace label and the
// projects.deckhouse.io/adopted-generation annotation), before the project reconcile writes anything to
// the namespace. It does what the earlier version would have done on its next reconcile, and then ends
// the mode for good:
//
//  1. a project still in the mode -- its spec unchanged since the controller last wrote it, its namespace
//     labelled, no ProjectNamespace -- takes the template and the parameters its namespace gives into its
//     spec, once, so that a change made on the namespace is not lost to the next render;
//  2. the mode label leaves the namespace first and the Project second, with the annotation.
//
// A project in the mode whose namespace is gone, terminating or created again with another UID, as read
// past the cache, was deleted through its namespace before the update: it is deleted, on its UID, as the
// earlier version would have done, and ExitNamespaceMode reports it gone. The namespace created again is
// adopted once the project is gone (namespacemanager.Adopt). A project that had left the mode -- its spec
// changed after the controller wrote it -- leaves it as it is, and the reconcile creates its namespace
// or takes over the one created again, as for any project.
//
// A namespace that carries the label while its Project does not, which an earlier version left when the
// mode ended halfway, loses the label. A project without either mark costs one read of the cache.
// reader reads past the cache; writes go on the resourceVersion read, and a conflict is returned for
// the reconcile to repeat.
func ExitNamespaceMode(ctx context.Context, c client.Client, reader client.Reader, logger logr.Logger, project *v1alpha3.Project) (bool, error) {
	_, labelled := project.Labels[v1alpha3.LabelManagedThroughNamespace]
	_, recorded := project.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration]
	if !labelled && !recorded {
		return false, leaveNamespaceIfLabelled(ctx, c, reader, project.Name)
	}

	namespace := new(corev1.Namespace)
	switch err := reader.Get(ctx, client.ObjectKey{Name: project.Name}, namespace); {
	case apierrors.IsNotFound(err):
		namespace = nil
	case err != nil:
		return false, fmt.Errorf("get the '%s' namespace: %w", project.Name, err)
	}

	replaced := namespace != nil && project.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID] != string(namespace.UID)
	namespaceLive := namespace != nil && namespace.DeletionTimestamp.IsZero() && !replaced
	if !namespaceLive && specWrittenInMode(project) {
		logger.Info("the namespace of the project managed through it was deleted before the update, delete the project", "project", project.Name, "replaced", replaced)
		uid := project.UID
		if err := c.Delete(ctx, project, client.Preconditions{UID: &uid}); err != nil && !apierrors.IsNotFound(err) && !apierrors.IsConflict(err) {
			return false, fmt.Errorf("delete the '%s' project: %w", project.Name, err)
		}
		return true, nil
	}
	if project.Labels[v1alpha3.LabelManagedThroughNamespace] == "true" && namespaceLive {
		inMode, err := stillInMode(ctx, c, project, namespace)
		if err != nil {
			return false, err
		}
		if inMode {
			if err := takeNamespaceParameters(ctx, c, logger, project, namespace); err != nil {
				return false, err
			}
		}
	}

	logger.Info("the project is no longer managed through its namespace", "project", project.Name)
	if err := leaveNamespace(ctx, c, reader, project.Name); err != nil {
		return false, err
	}
	updated := project.DeepCopy()
	delete(updated.Labels, v1alpha3.LabelManagedThroughNamespace)
	delete(updated.Annotations, v1alpha3.ProjectAnnotationAdoptedGeneration)
	if err := c.Update(ctx, updated); err != nil {
		return false, fmt.Errorf("take the mode label off the '%s' project: %w", project.Name, err)
	}
	*project = *updated
	return false, nil
}

// specWrittenInMode reports whether the project was in the mode with a spec the controller last wrote:
// the mode label, and metadata.generation not above the recorded one. The earlier version deleted such a
// project with its namespace, on its next reconcile.
func specWrittenInMode(project *v1alpha3.Project) bool {
	if project.Labels[v1alpha3.LabelManagedThroughNamespace] != "true" {
		return false
	}
	generation, err := strconv.ParseInt(project.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration], 10, 64)
	return err == nil && project.Generation <= generation
}

// stillInMode reports whether the project was still managed through its namespace, as the earlier
// version decided it: the namespace carries the mode label, the spec was last written by the controller
// (metadata.generation is the recorded one; a missing or unreadable record ends the mode), and the
// project has no ProjectNamespace.
func stillInMode(ctx context.Context, c client.Client, project *v1alpha3.Project, namespace *corev1.Namespace) (bool, error) {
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
	template := namespacemanager.TemplateFor(namespace)
	parameters := namespacemanager.ParametersFor(namespace, template)
	if project.Spec.ProjectTemplateName == template && sameParameters(project.Spec.Parameters, parameters) {
		return nil
	}
	logger.Info("take the template parameters of the namespace into the project before it leaves the mode", "project", project.Name, "template", template)
	updated := project.DeepCopy()
	updated.Spec.ProjectTemplateName = template
	updated.Spec.Parameters = parameters
	if err := c.Update(ctx, updated); err != nil {
		return fmt.Errorf("write the template parameters of the '%s' namespace into its project: %w", project.Name, err)
	}
	*project = *updated
	return nil
}

// leaveNamespaceIfLabelled takes the mode label off the namespace when the cache shows it there.
func leaveNamespaceIfLabelled(ctx context.Context, c client.Client, reader client.Reader, name string) error {
	namespace := new(corev1.Namespace)
	switch err := c.Get(ctx, client.ObjectKey{Name: name}, namespace); {
	case apierrors.IsNotFound(err):
		return nil
	case err != nil:
		return fmt.Errorf("get the '%s' namespace: %w", name, err)
	}
	if _, ok := namespace.Labels[v1alpha3.LabelManagedThroughNamespace]; !ok {
		return nil
	}
	return leaveNamespace(ctx, c, reader, name)
}

// leaveNamespace takes the mode label off the namespace, read past the cache and written on the
// resourceVersion read.
func leaveNamespace(ctx context.Context, c client.Client, reader client.Reader, name string) error {
	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		namespace := new(corev1.Namespace)
		if err := reader.Get(ctx, client.ObjectKey{Name: name}, namespace); err != nil {
			return client.IgnoreNotFound(err)
		}
		if _, ok := namespace.Labels[v1alpha3.LabelManagedThroughNamespace]; !ok {
			return nil
		}
		delete(namespace.Labels, v1alpha3.LabelManagedThroughNamespace)
		return c.Update(ctx, namespace)
	}); err != nil {
		return fmt.Errorf("take the mode label off the '%s' namespace: %w", name, err)
	}
	return nil
}

// sameParameters compares the parameters of a spec with the ones the namespace gives, a missing map and
// an empty one alike. They are compared as JSON: the spec comes from the API server as decoded JSON,
// while the derived parameters are built in Go, with other types for the same values.
func sameParameters(spec, derived map[string]any) bool {
	if len(spec) == 0 && len(derived) == 0 {
		return true
	}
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
