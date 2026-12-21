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
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"controller/apis/deckhouse.io/v1alpha3"
)

// ReadManagedNamespace reads both sides past the cache. A nil result ends the
// pass. A DELETE accepted while the namespace still carried its mode label
// takes precedence over a concurrent spec change or the first ProjectNamespace.
func ReadManagedNamespace(ctx context.Context, c client.Client, reader client.Reader, project *v1alpha3.Project) (*corev1.Namespace, error) {
	current, ns, err := readAdoptedPair(ctx, c, reader, project)
	if current == nil || !current.NamespaceManaged() {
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
	if current.UID != project.UID || (current.HasReleaseMarker() && !current.RecognizesNamespaceMode()) || current.Annotations[v1alpha3.ProjectAnnotationReleased] != project.Annotations[v1alpha3.ProjectAnnotationReleased] || !current.DeletionTimestamp.IsZero() ||
		current.Annotations[v1alpha3.ProjectAnnotationPromotionReceipt] != project.Annotations[v1alpha3.ProjectAnnotationPromotionReceipt] || current.Annotations[v1alpha3.ProjectAnnotationPromotion] != project.Annotations[v1alpha3.ProjectAnnotationPromotion] ||
		current.Generation != project.Generation || current.Spec.ManagementMode != project.Spec.ManagementMode || uid == "" ||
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

	if !current.NamespaceManaged() {
		return nil, nil, nil
	}
	// Once direct deletion has closed, the transfer must never delete
	// the project or its release on a missing namespace.
	if current.Spec.ManagementMode == v1alpha3.ManagementModeProject && strings.HasPrefix(current.Annotations[v1alpha3.ProjectAnnotationPromotion], CommittedPromotion) {
		return nil, nil, fmt.Errorf("namespace %q changed during transfer", current.Name)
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
		if current.HasReleaseMarker() {
			stopped = true
			return nil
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
func ClearResidualMode(ctx context.Context, c client.Client, reader client.Reader, project *v1alpha3.Project) error {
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

// MatchesNamespace recognizes the gap between the two writes of a pre-upgrade
// controller. It never stamps the generation of a concurrent user change.
func MatchesNamespace(project *v1alpha3.Project, ns *corev1.Namespace) bool {
	name := TemplateFor(ns)
	return project.Spec.ProjectTemplateName == name && sameParameters(project.Spec.Parameters, ParametersFor(ns, name))
}
