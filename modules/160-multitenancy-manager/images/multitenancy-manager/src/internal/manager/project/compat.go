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
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"controller/apis/deckhouse.io/v1alpha3"
)

// checkTransfer runs before any legacy work, including a pending Helm handover or uninstall.
// A stale event must not operate on a successor or resume a project released by another controller.
func (m *Manager) checkTransfer(ctx context.Context, project *v1alpha3.Project) (bool, error) {
	live := new(v1alpha3.Project)
	if err := m.apiReader.Get(ctx, client.ObjectKeyFromObject(project), live); err != nil {
		return true, client.IgnoreNotFound(err)
	}
	if live.UID != project.UID {
		return true, nil
	}
	if !live.HasReleaseMarker() {
		return project.HasReleaseMarker() || live.DeletionTimestamp.IsZero() != project.DeletionTimestamp.IsZero(), nil
	}

	reason, err := m.checkReleasedPair(ctx, live)
	if err != nil {
		return true, err
	}
	if reason != "" {
		m.logger.Info("skip project reconciliation", "project", live.Name, "reason", reason)
		return true, nil
	}

	// A verified pair lost its namespace. Issue only the Project deletion and recheck
	// the entire proof on the deletion event before dropping our own finalizer.
	if live.DeletionTimestamp.IsZero() {
		err := m.client.Delete(ctx, live, client.Preconditions{UID: &live.UID, ResourceVersion: &live.ResourceVersion})
		return true, client.IgnoreNotFound(err)
	}
	original := live.DeepCopy()
	if !controllerutil.RemoveFinalizer(live, v1alpha3.ProjectFinalizer) {
		return true, nil
	}
	// A full Update would erase fields unknown to this version.
	patch := client.MergeFromWithOptions(original, client.MergeFromWithOptimisticLock{})
	return true, client.IgnoreNotFound(m.client.Patch(ctx, live, patch))
}

func (m *Manager) checkReleasedPair(ctx context.Context, p *v1alpha3.Project) (string, error) {
	if reason := releaseEvidence(p); reason != "" {
		return reason, nil
	}
	ns := new(corev1.Namespace)
	err := m.apiReader.Get(ctx, client.ObjectKey{Name: p.Name}, ns)
	switch {
	case apierrors.IsNotFound(err):
	case err != nil:
		return "", fmt.Errorf("read namespace of released project %q: %w", p.Name, err)
	case ns.UID == "":
		return "the main namespace has no UID", nil
	case string(ns.UID) != p.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID]:
		// The original namespace is gone. The replacement belongs to neither
		// this Project nor its release. Only finish the verified old Project.
	default:
		if !mainNamespaceLabels(ns.Labels, p.Name) || ns.Labels[v1alpha3.NamespaceLabelOutsideRelease] != "true" || ns.Labels[v1alpha3.NamespaceLabelAdopted] != "true" {
			return "the main namespace lacks the protected labels", nil
		}
		if ns.DeletionTimestamp.IsZero() {
			return "the released namespace is active", nil
		}
	}
	var claims v1alpha3.ProjectNamespaceList
	if err := m.apiReader.List(ctx, &claims, client.InNamespace(p.Name), client.Limit(1)); err != nil {
		return "", fmt.Errorf("check additional namespaces of released project %q: %w", p.Name, err)
	}
	if len(claims.Items) > 0 {
		return "the released project has a ProjectNamespace", nil
	}
	return "", nil
}

func mainNamespaceLabels(labels map[string]string, name string) bool {
	_, additional := labels[v1alpha3.ResourceLabelProjectNamespace]
	return !additional && labels[v1alpha3.ResourceLabelProject] == name && labels[v1alpha3.LabelManagedThroughNamespace] == "true"
}

// The marker alone is never proof. Earlier versions allowed users to write this annotation.
// Only a completed transfer confirmed through the status subresource permits finalization.
func releaseEvidence(p *v1alpha3.Project) string {
	parts := strings.Split(p.Annotations[v1alpha3.ProjectAnnotationReleasedFromTemplate], "/")
	if len(parts) != 4 || parts[0] != "v1" {
		return "invalid release marker format"
	}
	switch parts[1] {
	case "namespace", "released", "aborted":
	case "promoting", "returning":
		return "project transfer is in progress"
	default:
		return "unknown release state"
	}
	if parts[2] == "" || parts[2] != string(p.UID) || parts[3] == "" || parts[3] != p.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID] {
		return "release marker UID mismatch"
	}
	if !controllerutil.ContainsFinalizer(p, v1alpha3.ProjectFinalizer) {
		return "the controller finalizer is missing"
	}
	if p.ResourceVersion == "" || !mainNamespaceLabels(p.Labels, p.Name) || !p.NamespaceOutsideRelease() {
		return "missing project ownership evidence"
	}
	generation := p.Generation
	// The API server increments generation when it sets deletionTimestamp.
	if !p.DeletionTimestamp.IsZero() {
		generation--
	}
	if generation < 1 || p.Status.ObservedGeneration != generation || p.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration] != strconv.FormatInt(generation, 10) {
		return "release generation mismatch"
	}
	if p.Status.State != v1alpha3.ProjectStateDeployed || !transferConfirmed(p) {
		return "project transfer was not confirmed by the controller"
	}
	ns := p.Status.Namespaces
	if len(ns) != 1 || ns[0].Name != p.Name || (ns[0].Kind != "" && ns[0].Kind != v1alpha3.NamespaceKindMain) {
		return "the project status does not identify a single main namespace"
	}
	return ""
}

// Conditions in the older CRD are an ordinary array. Even two positive
// entries are ambiguous, so never use just the first matching condition.
func transferConfirmed(p *v1alpha3.Project) bool {
	ready := false
	for _, condition := range p.Status.Conditions {
		if condition.Type != "ManagementModeReady" {
			continue
		}
		if ready || condition.Status != corev1.ConditionTrue {
			return false
		}
		ready = true
	}
	return ready
}

// Recheck the live object at write boundaries and on retries. A transfer may
// have started while we were rendering a template or reading Helm history.
func (m *Manager) legacyProject(ctx context.Context, expected *v1alpha3.Project) (*v1alpha3.Project, error) {
	current := new(v1alpha3.Project)
	if err := m.apiReader.Get(ctx, client.ObjectKeyFromObject(expected), current); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, errProjectEnded
		}
		return nil, fmt.Errorf("read project %q: %w", expected.Name, err)
	}
	if current.UID != expected.UID || current.HasReleaseMarker() || current.DeletionTimestamp.IsZero() != expected.DeletionTimestamp.IsZero() {
		return nil, errProjectEnded
	}
	return current, nil
}
