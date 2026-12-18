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
	"errors"
	"fmt"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"controller/apis/deckhouse.io/v1alpha3"
)

// A marker alone is a stop signal. Only a completed, independently attested
// pair may follow the deletion of its original namespace. In particular,
// neither an empty template nor a release name proves ownership.
func (m *Manager) protectReleasedProject(ctx context.Context, cached *v1alpha3.Project) (bool, error) {
	p, err := readReconciledProject(ctx, m.apiReader, cached)
	if errors.Is(err, errProjectEnded) {
		return true, nil
	}
	if err != nil {
		return true, err
	}
	if !p.HasReleaseMarker() {
		return cached.HasReleaseMarker() || cached.DeletionTimestamp.IsZero() != p.DeletionTimestamp.IsZero(), nil
	}
	blocked := func(reason string) (bool, error) {
		m.logger.Info("project template management suspended", "project", p.Name, "reason", reason)
		return true, nil
	}
	uid := p.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID]
	fields := strings.Split(p.Annotations[v1alpha3.ProjectAnnotationReleased], "/")
	if len(fields) != 4 || fields[0] != "v1" || fields[2] != string(p.UID) || p.UID == "" || uid == "" || fields[3] != uid {
		return blocked("unknown release marker or inconsistent Project and Namespace UIDs")
	}
	switch fields[1] {
	case "promoting", "returning":
		return blocked("management transfer in progress")
	case "namespace", "released", "aborted":
	default:
		return blocked("unknown release state")
	}
	if !confirmedRelease(p) {
		return blocked("no confirmed namespace management for this project generation")
	}
	ns := new(corev1.Namespace)
	err = m.apiReader.Get(ctx, client.ObjectKey{Name: p.Name}, ns)
	switch {
	case apierrors.IsNotFound(err):
	case err != nil:
		return true, fmt.Errorf("read released namespace: %w", err)
	case ns.UID == "":
		return blocked("the live namespace UID is missing")
	case string(ns.UID) != uid:
		// A successor proves the confirmed original is gone. Nothing on the
		// successor belongs to this reconcile, including its labels and owners.
	default:
		_, additional := ns.Labels[v1alpha3.ResourceLabelProjectNamespace]
		if ns.Labels[v1alpha3.LabelManagedThroughNamespace] != "true" || ns.Labels[v1alpha3.ResourceLabelProject] != p.Name ||
			ns.Labels[v1alpha3.NamespaceLabelOutsideRelease] != "true" || ns.Labels[v1alpha3.NamespaceLabelAdopted] != "true" || additional {
			return blocked("the live namespace does not match the confirmed pair")
		}
		if ns.DeletionTimestamp.IsZero() {
			return true, nil
		}
	}
	if !controllerutil.ContainsFinalizer(p, v1alpha3.ProjectFinalizer) {
		return true, nil
	}
	var additional v1alpha3.ProjectNamespaceList
	if err := m.apiReader.List(ctx, &additional, client.InNamespace(p.Name), client.Limit(1)); err != nil {
		return true, fmt.Errorf("check additional namespaces before completing project deletion: %w", err)
	}
	if len(additional.Items) > 0 {
		return blocked("a ProjectNamespace still belongs to this project")
	}
	if p.DeletionTimestamp.IsZero() {
		return true, client.IgnoreNotFound(m.client.Delete(ctx, p, client.Preconditions{UID: &p.UID, ResourceVersion: &p.ResourceVersion}))
	}
	// The namespace owner is already deleting it. Never call Helm, modify
	// retained objects, or issue a second namespace deletion by name.
	before := p.DeepCopy()
	controllerutil.RemoveFinalizer(p, v1alpha3.ProjectFinalizer)
	// Patch only our finalizer. A typed update could drop newer fields.
	patch := client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})
	return true, client.IgnoreNotFound(m.client.Patch(ctx, p, patch))
}

func confirmedRelease(p *v1alpha3.Project) bool {
	status := &p.Status
	ready := false
	for _, condition := range status.Conditions {
		if condition.Type != "ManagementModeReady" {
			continue
		}
		if ready || condition.Status != corev1.ConditionTrue {
			return false
		}
		ready = true
	}
	_, additional := p.Labels[v1alpha3.ResourceLabelProjectNamespace]
	if additional || !p.ManagedThroughNamespace() || !p.NamespaceOutsideRelease() || p.Labels[v1alpha3.ResourceLabelProject] != p.Name || p.ResourceVersion == "" ||
		status.State != v1alpha3.ProjectStateDeployed || !ready || status.ObservedGeneration <= 0 ||
		p.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration] != strconv.FormatInt(status.ObservedGeneration, 10) ||
		len(status.Namespaces) != 1 || status.Namespaces[0].Name != p.Name || status.Namespaces[0].Kind != "" && status.Namespaces[0].Kind != v1alpha3.NamespaceKindMain {
		return false
	}
	// Setting deletionTimestamp increments the generation of the Project.
	generation := p.Generation
	if !p.DeletionTimestamp.IsZero() {
		generation--
	}
	return status.ObservedGeneration == generation
}
