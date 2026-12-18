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
)

// ReconcileMode synchronizes the Project before rendering. A stopped pass must
// not fall through to the ordinary path that creates or takes over a namespace.
func ReconcileMode(ctx context.Context, c client.Client, reader client.Reader, logger logr.Logger, project *v1alpha3.Project) (bool, error) {
	if !project.ManagedThroughNamespace() {
		return false, clearResidualMode(ctx, c, reader, project)
	}
	current, ns, err := readAdoptedPair(ctx, c, reader, project)
	if err != nil || ns == nil || !current.ManagedThroughNamespace() {
		return true, err
	}
	// The cache can contain our spec write but not its completed generation record.
	*project = *current
	stay, err := stillInMode(ctx, reader, project, ns)
	if err != nil {
		return false, err
	}
	if !stay {
		return LeaveMode(ctx, c, reader, project)
	}
	return false, takeNamespaceParameters(ctx, c, reader, logger, project, ns)
}

// ReadManagedNamespace reads both sides past the cache. A nil result ends the
// pass. A DELETE accepted while the namespace still carried its mode label
// takes precedence over a concurrent spec change or the first ProjectNamespace.
func ReadManagedNamespace(ctx context.Context, c client.Client, reader client.Reader, project *v1alpha3.Project) (*corev1.Namespace, error) {
	current, ns, err := readAdoptedPair(ctx, c, reader, project)
	if current == nil || !current.ManagedThroughNamespace() {
		return nil, err
	}
	return ns, err
}

// A matching live pair can have finished leaving the mode concurrently. Only
// LeaveMode may continue in that case. A lost pair always stops the caller.
func readAdoptedPair(ctx context.Context, c client.Client, reader client.Reader, project *v1alpha3.Project) (*v1alpha3.Project, *corev1.Namespace, error) {
	key := client.ObjectKey{Name: project.Name}
	current := new(v1alpha3.Project)
	if err := reader.Get(ctx, key, current); err != nil {
		return nil, nil, client.IgnoreNotFound(err)
	}
	uid := project.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID]
	if current.UID != project.UID || current.HasReleaseMarker() || !current.DeletionTimestamp.IsZero() || uid == "" ||
		current.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID] != uid {
		return nil, nil, nil
	}
	ns := new(corev1.Namespace)
	err := reader.Get(ctx, key, ns)
	switch {
	case err != nil && !apierrors.IsNotFound(err):
		return nil, nil, fmt.Errorf("get namespace %q: %w", project.Name, err)
	case err == nil && ns.DeletionTimestamp.IsZero() && string(ns.UID) == uid:
		return current, ns, nil
	}

	if !current.ManagedThroughNamespace() {
		return nil, nil, nil
	}

	// A concurrent exit or replacement must not delete the project now at this name.
	preconditions := client.Preconditions{UID: &project.UID, ResourceVersion: &current.ResourceVersion}
	if err := c.Delete(ctx, current, preconditions); err != nil && !apierrors.IsNotFound(err) {
		return nil, nil, fmt.Errorf("delete project %q after namespace deletion: %w", project.Name, err)
	}
	return nil, nil, nil
}

// LeaveMode closes direct DELETE on the namespace before dropping the marks on
// the Project. Every conflict restarts the live checks, including on the first
// ProjectNamespace. A lost pair stops the caller before it can create anything.
func LeaveMode(ctx context.Context, c client.Client, reader client.Reader, project *v1alpha3.Project) (bool, error) {
	stopped := false
	err := retry.OnError(retry.DefaultRetry, func(err error) bool {
		return apierrors.IsConflict(err) || apierrors.IsNotFound(err)
	}, func() error {
		current, ns, err := readAdoptedPair(ctx, c, reader, project)
		if ns == nil {
			stopped = err == nil
			return err
		}
		*project = *current
		// When another pass already unmarked this Project, finish removing
		// any residual namespace mark on the same live pair before proceeding.
		return unmarkNamespace(ctx, c, ns)
	})
	if err != nil || stopped || !project.ManagedThroughNamespace() {
		return stopped, err
	}
	return false, unmarkProject(ctx, c, project)
}

func unmarkNamespace(ctx context.Context, c client.Client, ns *corev1.Namespace) error {
	if _, marked := ns.Labels[v1alpha3.LabelManagedThroughNamespace]; !marked {
		return nil
	}
	delete(ns.Labels, v1alpha3.LabelManagedThroughNamespace)
	return c.Update(ctx, ns)
}

func unmarkProject(ctx context.Context, c client.Client, project *v1alpha3.Project) error {
	updated := project.DeepCopy()
	delete(updated.Labels, v1alpha3.LabelManagedThroughNamespace)
	delete(updated.Annotations, v1alpha3.ProjectAnnotationAdoptedGeneration)
	if err := c.Update(ctx, updated); err != nil {
		return fmt.Errorf("remove mode marks from project %q: %w", project.Name, err)
	}
	*project = *updated
	return nil
}

// A failed adoption can leave a marked namespace next to an ordinary Project.
// Never remove a new pair's label based on the old Project in the cache.
func clearResidualMode(ctx context.Context, c client.Client, reader client.Reader, project *v1alpha3.Project) error {
	key := client.ObjectKey{Name: project.Name}
	cached := new(corev1.Namespace)
	if err := c.Get(ctx, key, cached); err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	if _, marked := cached.Labels[v1alpha3.LabelManagedThroughNamespace]; marked {
		live := new(corev1.Namespace)
		if err := reader.Get(ctx, key, live); err != nil {
			return client.IgnoreNotFound(err)
		}
		current := new(v1alpha3.Project)
		if err := reader.Get(ctx, key, current); err != nil {
			return client.IgnoreNotFound(err)
		}
		if live.UID == cached.UID && live.DeletionTimestamp.IsZero() && current.UID == project.UID && !current.HasReleaseMarker() && !current.ManagedThroughNamespace() {
			if err := unmarkNamespace(ctx, c, live); err != nil {
				return err
			}
		}
	}
	_, labelled := project.Labels[v1alpha3.LabelManagedThroughNamespace]
	_, recorded := project.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration]
	if labelled || recorded {
		return unmarkProject(ctx, c, project)
	}
	return nil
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
func takeNamespaceParameters(ctx context.Context, c client.Client, reader client.Reader, logger logr.Logger, project *v1alpha3.Project, namespace *corev1.Namespace) error {
	template := TemplateFor(namespace)
	parameters := ParametersFor(namespace, template)
	if project.Spec.ProjectTemplateName == template && sameParameters(project.Spec.Parameters, parameters) {
		return nil
	}
	logger.Info("take the template parameters of the namespace into the project", "project", project.Name, "template", template)
	updated := project.DeepCopy()
	updated.Spec.ProjectTemplateName = template
	updated.Spec.Parameters = parameters
	// A spec change increments the CRD generation by one. Record it in the
	// same resourceVersion-guarded update: after a restart or a lost response,
	// an unmarked spec change would look like a user taking over the project.
	if updated.Annotations == nil {
		updated.Annotations = make(map[string]string)
	}
	updated.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration] = strconv.FormatInt(project.Generation+1, 10)
	if err := c.Update(ctx, updated); err != nil {
		return fmt.Errorf("write the template parameters of the '%s' namespace into its project: %w", project.Name, err)
	}
	// Normalization can leave the stored spec unchanged. Never let a
	// speculative marker hide the next user edit.
	if updated.Generation > 0 && updated.Generation == project.Generation {
		if err := correctGeneration(ctx, c, reader, updated); err != nil {
			return fmt.Errorf("align the recorded generation of project %q: %w", project.Name, err)
		}
	}
	*project = *updated
	return nil
}

// Only the marker is ours to correct. A user may have edited the spec while
// the second write was in flight. Keep the original generation in that case,
// so the next reconcile recognizes that edit and leaves the mode.
func correctGeneration(ctx context.Context, c client.Client, reader client.Reader, updated *v1alpha3.Project) error {
	const key = v1alpha3.ProjectAnnotationAdoptedGeneration
	expected := strconv.FormatInt(updated.Generation+1, 10)
	recorded := strconv.FormatInt(updated.Generation, 10)
	current := updated
	var conflict error
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		if conflict != nil {
			current = new(v1alpha3.Project)
			if err := reader.Get(ctx, client.ObjectKeyFromObject(updated), current); err != nil {
				return err
			}
			if current.UID != updated.UID || !current.DeletionTimestamp.IsZero() || !current.ManagedThroughNamespace() ||
				current.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID] != updated.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID] {
				return nil
			}
		}
		if current.Annotations[key] != expected {
			return nil
		}
		base := current.DeepCopy()
		current.Annotations[key] = recorded
		if err := c.Patch(ctx, current, client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{})); err != nil {
			conflict = err
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	// Always restart from the live pair after a conflict.
	return conflict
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
