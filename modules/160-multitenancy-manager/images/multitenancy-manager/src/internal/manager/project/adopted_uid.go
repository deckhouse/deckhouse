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
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"controller/apis/deckhouse.io/v1alpha3"
)

// recordTheNamespaceTakenOver records the UID of the namespace a project made for an existing namespace
// has now: a namespace created under the name after the one the project was made for -- by an older
// controller during a rollout, or by an administrator -- is taken over by the project, as the project
// takes over its namespace created again, and its UID tells it from the next one. The namespace is read
// past the cache; one without the project label is labelled by the reconcile. A project made by hand
// records no UID and is left alone.
func (m *Manager) recordTheNamespaceTakenOver(ctx context.Context, project *v1alpha3.Project) error {
	recorded, ok := project.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID]
	if !ok || project.ManagedThroughNamespace() {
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
