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

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"controller/apis/deckhouse.io/v1alpha3"
)

// LeaveManagedThroughNamespace ends the management of the project through its namespace. The mode label
// leaves the namespace first and the Project second: the admission policies let the namespace be
// deleted directly while the namespace carries the label, and a project that has already left the mode
// must not lose its namespace that way. A failure in between leaves the namespace without the label and
// the Project with it, which the next reconcile reads as a mode that is ending and finishes. reader
// reads the objects before each write; a write is made on the resourceVersion read.
func LeaveManagedThroughNamespace(ctx context.Context, c client.Client, reader client.Reader, expected *v1alpha3.Project) error {
	projectName := expected.Name
	readProject := func() (*v1alpha3.Project, error) {
		p := new(v1alpha3.Project)
		if err := reader.Get(ctx, client.ObjectKey{Name: projectName}, p); err != nil {
			return nil, err
		}
		if p.UID != expected.UID || p.HasReleaseMarker() {
			return nil, fmt.Errorf("project %q was replaced or reserved for a newer controller", projectName)
		}
		return p, nil
	}
	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		namespace := new(corev1.Namespace)
		if err := reader.Get(ctx, client.ObjectKey{Name: projectName}, namespace); err != nil {
			return client.IgnoreNotFound(err)
		}
		if _, ok := namespace.Labels[v1alpha3.LabelManagedThroughNamespace]; !ok {
			return nil
		}
		p, err := readProject()
		if err != nil {
			return err
		}
		if MadeForAnotherNamespace(p, namespace) {
			return fmt.Errorf("the namespace of project %q was replaced", projectName)
		}
		delete(namespace.Labels, v1alpha3.LabelManagedThroughNamespace)
		return c.Update(ctx, namespace)
	}); err != nil {
		return fmt.Errorf("take the mode label off the '%s' namespace: %w", projectName, err)
	}

	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		project, err := readProject()
		if err != nil {
			return err
		}
		_, labelled := project.Labels[v1alpha3.LabelManagedThroughNamespace]
		_, recorded := project.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration]
		if !labelled && !recorded {
			return nil
		}
		delete(project.Labels, v1alpha3.LabelManagedThroughNamespace)
		delete(project.Annotations, v1alpha3.ProjectAnnotationAdoptedGeneration)
		return c.Update(ctx, project)
	}); err != nil {
		return fmt.Errorf("take the mode label off the '%s' project: %w", projectName, err)
	}
	return nil
}

// ManagedThroughNamespaceEnds reports why the project, still labelled as managed through its namespace,
// leaves the mode, or "" when it stays in it:
//   - its namespace no longer carries the mode label: the mode is ending, as it ends on the namespace
//     first;
//   - its spec changed after the last write of the controller: metadata.generation is larger than the
//     generation the controller recorded, or nothing is recorded, or the record does not parse. A doubt
//     ends the mode rather than hide a change somebody made;
//   - namespace is nil: it is checked elsewhere.
func ManagedThroughNamespaceEnds(project *v1alpha3.Project, namespace *corev1.Namespace) string {
	if namespace != nil && namespace.Labels[v1alpha3.LabelManagedThroughNamespace] != "true" {
		return "the namespace is no longer managed through itself"
	}
	recorded, err := strconv.ParseInt(project.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration], 10, 64)
	if err != nil {
		return "the generation the controller wrote the spec at is not recorded"
	}
	if project.Generation > recorded {
		return "the spec of the project was changed"
	}
	return ""
}

// MadeForAnotherNamespace reports whether the project, managed through its namespace, was made for another
// namespace than this one: the namespace was created under the name after the one the project was made for
// was deleted. The reconcile of the project deletes it then, and the namespace becomes a project of its own
// again. A project that records no UID counts as made for another namespace.
func MadeForAnotherNamespace(project *v1alpha3.Project, namespace *corev1.Namespace) bool {
	return project.ManagedThroughNamespace() && project.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID] != string(namespace.UID)
}
