/*
Copyright 2024 Flant JSC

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
	"errors"
	"fmt"
	"maps"

	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"controller/apis/deckhouse.io/v1alpha2"
	"controller/apis/deckhouse.io/v1alpha3"
	namespacemanager "controller/internal/manager/namespace"
)

func (m *Manager) updateVirtualProject(ctx context.Context, project *v1alpha3.Project, namespaces []string) error {
	namespaceStatuses := make([]v1alpha3.NamespaceStatus, 0, len(namespaces))
	for _, name := range namespaces {
		namespaceStatuses = append(namespaceStatuses, v1alpha3.NamespaceStatus{Name: name})
	}
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		if err := m.client.Get(ctx, client.ObjectKey{Name: project.Name}, project); err != nil {
			return fmt.Errorf("get the '%s' project: %w", project.Name, err)
		}
		if sameVirtualNamespaces(project.Status.Namespaces, namespaces) &&
			project.Status.State == v1alpha3.ProjectStateDeployed {
			return nil
		}
		project.Status.Conditions = nil
		project.Status.Namespaces = namespaceStatuses
		project.Status.TemplateGeneration = 1
		project.Status.ObservedGeneration = project.Generation
		project.Status.State = v1alpha3.ProjectStateDeployed
		return m.client.Status().Update(ctx, project)
	})
}

func sameVirtualNamespaces(have []v1alpha3.NamespaceStatus, want []string) bool {
	if len(have) != len(want) {
		return false
	}
	seen := make(map[string]struct{}, len(have))
	for _, ns := range have {
		seen[ns.Name] = struct{}{}
	}
	for _, name := range want {
		if _, ok := seen[name]; !ok {
			return false
		}
	}
	return true
}

// ensureVirtualProjects creates or updates the deckhouse and default virtual projects. Like every
// Project they carry their own name in projects.deckhouse.io/project; grant policies still never apply
// to their namespaces, which the grant webhooks and the catalog do not reach.
func (m *Manager) ensureVirtualProjects(ctx context.Context) error {
	deckhouseProject := &v1alpha3.Project{
		TypeMeta: metav1.TypeMeta{
			APIVersion: v1alpha3.SchemeGroupVersion.String(),
			Kind:       v1alpha3.ProjectKind,
		},
		ObjectMeta: metav1.ObjectMeta{
			Name: DeckhouseProjectName,
			Labels: map[string]string{
				v1alpha3.ResourceLabelHeritage:      v1alpha3.ResourceHeritageDeckhouse,
				v1alpha3.ProjectLabelVirtualProject: "true",
				v1alpha3.ResourceLabelProject:       DeckhouseProjectName,
			},
		},
		Spec: v1alpha3.ProjectSpec{
			ProjectTemplateName: VirtualTemplate,
			Description:         "This is a virtual project",
		},
	}

	if err := m.ensureProject(ctx, deckhouseProject); err != nil {
		return err
	}

	defaultProject := &v1alpha3.Project{
		TypeMeta: metav1.TypeMeta{
			APIVersion: v1alpha3.SchemeGroupVersion.String(),
			Kind:       v1alpha3.ProjectKind,
		},
		ObjectMeta: metav1.ObjectMeta{
			Name: DefaultProjectName,
			Labels: map[string]string{
				v1alpha3.ResourceLabelHeritage:      v1alpha3.ResourceHeritageDeckhouse,
				v1alpha3.ProjectLabelVirtualProject: "true",
				v1alpha3.ResourceLabelProject:       DefaultProjectName,
			},
		},
		Spec: v1alpha3.ProjectSpec{
			ProjectTemplateName: VirtualTemplate,
			Description:         "This is a virtual project",
		},
	}

	return m.ensureProject(ctx, defaultProject)
}

func (m *Manager) ensureProject(ctx context.Context, project *v1alpha3.Project) error {
	m.logger.Info("ensuring the project", "project", project.Name)
	if err := m.client.Create(ctx, project); err != nil {
		if apierrors.IsAlreadyExists(err) {
			m.logger.Info("the project already exists, try to update it")
			err = retry.RetryOnConflict(retry.DefaultRetry, func() error {
				existingProject := new(v1alpha3.Project)
				if err = m.client.Get(ctx, client.ObjectKey{Name: project.Name}, existingProject); err != nil {
					return fmt.Errorf("get the '%s' project: %w", project.Name, err)
				}
				// every start of the controller ensures the virtual projects: one that is as it should be
				// is not written
				if equality.Semantic.DeepEqual(existingProject.Spec, project.Spec) &&
					maps.Equal(existingProject.Labels, project.Labels) &&
					maps.Equal(existingProject.Annotations, project.Annotations) {
					return nil
				}

				existingProject.Spec = project.Spec
				existingProject.Labels = project.Labels
				existingProject.Annotations = project.Annotations

				return m.client.Update(ctx, existingProject)
			})
			if err != nil {
				return fmt.Errorf("update the '%s' project: %w", project.Name, err)
			}
		} else {
			return fmt.Errorf("create the '%s' project: %w", project.Name, err)
		}
	}

	m.logger.Info("the project ensured", "project", project.Name)
	return nil
}

// projectTemplateByName fetches the schema-based (v1alpha2) ProjectTemplate — the storage version, so
// its structured fields and fromParam leaves are visible. The caller decides how to render it:
// natively (structured fields, see internal/render) or through the legacy helm engine (a template that
// still carries a resourcesTemplate string).
func (m *Manager) projectTemplateByName(ctx context.Context, name string) (*v1alpha2.ProjectTemplate, error) {
	if name == "" {
		return new(v1alpha2.ProjectTemplate), nil
	}

	template := new(v1alpha2.ProjectTemplate)
	if err := m.client.Get(ctx, client.ObjectKey{Name: name}, template); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("get the '%s' project template: %w", name, err)
	}

	return template, nil
}

var errProjectEnded = errors.New("the project being reconciled is gone, replaced or terminating")

// readReconciledProject keeps retries tied to the UID that started this reconcile.
// A deletion reconcile can still report progress on the same terminating Project.
func readReconciledProject(ctx context.Context, reader client.Reader, project *v1alpha3.Project) (*v1alpha3.Project, error) {
	var current v1alpha3.Project
	if err := reader.Get(ctx, client.ObjectKeyFromObject(project), &current); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, errProjectEnded
		}
		return nil, fmt.Errorf("get the '%s' project: %w", project.Name, err)
	}
	if current.UID != project.UID || (project.DeletionTimestamp.IsZero() && !current.DeletionTimestamp.IsZero()) {
		return nil, errProjectEnded
	}
	return &current, nil
}

// updateProjectStatus writes the status of the project unless the stored one is the same. Every pass clears
// the conditions and sets them again at the current time, so a condition that keeps its status keeps the
// lastTransitionTime of the stored one, and its lastProbeTime too when its message is the same (see
// keepConditionTimes): a pass that finds the project as it was, such as the one of every project after a
// start of the controller, writes nothing.
func (m *Manager) updateProjectStatus(ctx context.Context, project *v1alpha3.Project) error {
	return retry.OnError(retry.DefaultRetry, apierrors.IsServiceUnavailable, func() error {
		return retry.RetryOnConflict(retry.DefaultRetry, func() error {
			reader := client.Reader(m.client)
			if project.ReturningToNamespace() || project.NamespaceManaged() || project.Spec.ManagementMode != "" {
				reader = m.apiReader
			}
			existingProject, err := readReconciledProject(ctx, reader, project)
			if err != nil {
				return err
			}

			if project.Annotations[v1alpha3.ProjectAnnotationPromotionReceipt] != existingProject.Annotations[v1alpha3.ProjectAnnotationPromotionReceipt] || project.Annotations[v1alpha3.ProjectAnnotationReturnReceipt] != existingProject.Annotations[v1alpha3.ProjectAnnotationReturnReceipt] || project.Annotations[v1alpha3.ProjectAnnotationReleased] != existingProject.Annotations[v1alpha3.ProjectAnnotationReleased] {
				return errProjectEnded
			}
			if (project.NamespaceManaged() || existingProject.NamespaceManaged() || project.Spec.ManagementMode != "") &&
				(existingProject.Generation != project.Generation || existingProject.Spec.ManagementMode != project.Spec.ManagementMode || existingProject.Annotations[v1alpha3.ProjectAnnotationPromotion] != project.Annotations[v1alpha3.ProjectAnnotationPromotion]) {
				return errProjectEnded
			}
			keepConditionTimes(project.Status.Conditions, existingProject.Status.Conditions)
			if equality.Semantic.DeepEqual(existingProject.Status, project.Status) {
				return nil
			}
			existingProject.Status = project.Status

			return m.client.Status().Update(ctx, existingProject)
		})
	})
}

// keepConditionTimes gives every condition that has the status of the stored condition of its type the
// lastTransitionTime of the stored one, as meta.SetStatusCondition does for metav1.Condition: the time
// says when the status last changed. A condition whose message is the same as well keeps the lastProbeTime
// of the stored one too, so that the probe time alone does not make a write; it moves when the condition
// changes.
func keepConditionTimes(conditions, stored []v1alpha3.Condition) {
	for i := range conditions {
		for _, old := range stored {
			if old.Type != conditions[i].Type {
				continue
			}
			if old.Status == conditions[i].Status {
				conditions[i].LastTransitionTime = old.LastTransitionTime
				if old.Reason == conditions[i].Reason && old.Message == conditions[i].Message {
					conditions[i].LastProbeTime = old.LastProbeTime
				}
			}
			break
		}
	}
}

// prepareProject sets the template and project labels and the finalizer. The project label carries the
// project's own name, the same key every namespace of the project carries, so a
// ClusterResourceGrantPolicy can select a project by name through its projectSelector. A project that
// already has them is not written.
func (m *Manager) prepareProject(ctx context.Context, project *v1alpha3.Project) error {
	return retry.OnError(retry.DefaultRetry, apierrors.IsServiceUnavailable, func() error {
		return retry.RetryOnConflict(retry.DefaultRetry, func() error {
			reader := client.Reader(m.client)
			if project.ManagedThroughNamespace() {
				reader = m.apiReader
			}
			current, err := readReconciledProject(ctx, reader, project)
			if err != nil {
				return err
			}
			if current.Annotations[v1alpha3.ProjectAnnotationPromotionReceipt] != project.Annotations[v1alpha3.ProjectAnnotationPromotionReceipt] || current.ReturningToNamespace() || current.NamespaceManaged() != project.NamespaceManaged() {
				return errProjectEnded
			}
			if project.ManagedThroughNamespace() && (!current.ManagedThroughNamespace() || current.Annotations[v1alpha3.ProjectAnnotationPromotion] != project.Annotations[v1alpha3.ProjectAnnotationPromotion] ||
				current.Generation != project.Generation || current.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID] != project.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID]) {
				return errProjectEnded
			}
			*project = *current
			stored := project.ObjectMeta.DeepCopy()

			if len(project.Labels) == 0 {
				project.Labels = make(map[string]string, 1)
			}
			project.Labels[v1alpha3.ResourceLabelTemplate] = project.Spec.ProjectTemplateName
			project.Labels[v1alpha3.ResourceLabelProject] = project.Name

			delete(project.Annotations, v1alpha3.ProjectAnnotationRequireSync)

			// The Project of an adopted namespace keeps the owners of the namespace, also when it was
			// adopted before the copy was made or the owners changed since (see MirrorNamespaceOwners).
			namespace, err := m.mainNamespace(ctx, project)
			switch {
			case err == nil:
				if project.Spec.ManagementMode != v1alpha3.ManagementModeProject {
					namespacemanager.MirrorNamespaceOwners(project, namespace)
				}
			case !apierrors.IsNotFound(err):
				return fmt.Errorf("get the '%s' namespace: %w", project.Name, err)
			}

			if !controllerutil.ContainsFinalizer(project, v1alpha3.ProjectFinalizer) {
				controllerutil.AddFinalizer(project, v1alpha3.ProjectFinalizer)
			}

			if equality.Semantic.DeepEqual(*stored, project.ObjectMeta) {
				return nil
			}
			return m.client.Update(ctx, project)
		})
	})
}

func (m *Manager) removeFinalizer(ctx context.Context, project *v1alpha3.Project) error {
	return retry.OnError(retry.DefaultRetry, apierrors.IsServiceUnavailable, func() error {
		return retry.RetryOnConflict(retry.DefaultRetry, func() error {
			current, err := readReconciledProject(ctx, m.apiReader, project)
			if err != nil {
				return err
			}
			*project = *current
			if !controllerutil.ContainsFinalizer(project, v1alpha3.ProjectFinalizer) {
				return nil
			}
			controllerutil.RemoveFinalizer(project, v1alpha3.ProjectFinalizer)
			return m.client.Update(ctx, project)
		})
	})
}
