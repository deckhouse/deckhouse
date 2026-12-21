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
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"controller/apis/deckhouse.io/v1alpha3"
	nsmanager "controller/internal/manager/namespace"
)

// A marker alone is a stop signal. Finalization requires independent evidence
// of the pair, including when the namespace disappeared during registration.
func (m *Manager) protectReleasedProject(ctx context.Context, cached *v1alpha3.Project) (bool, error) {
	if m.apiReader == nil {
		return true, fmt.Errorf("cannot check the release marker without a direct API reader")
	}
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
	if p.ResourceVersion != cached.ResourceVersion {
		return true, nil
	}
	if p.DeletionTimestamp.IsZero() && (p.ReturningToNamespace() || p.RecognizesNamespaceMode()) {
		return false, nil
	}
	blocked := func(reason string) (bool, error) {
		m.logger.Info("project template management suspended", "project", p.Name, "reason", reason)
		// Do not overwrite the evidence needed for a later retry.
		if m.recorder != nil && p.DeletionTimestamp.IsZero() && p.Spec.ManagementMode == "" {
			m.recorder.Event(p, corev1.EventTypeWarning, v1alpha3.ProjectReasonIdentityConflict, reason+". Check the original Project and Namespace UIDs, generation and protected labels before retrying.")
		}
		return true, nil
	}
	uid := p.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID]
	fields := strings.Split(p.Annotations[v1alpha3.ProjectAnnotationReleased], "/")
	if len(fields) != 4 || fields[0] != "v1" || fields[2] != string(p.UID) || p.UID == "" || uid == "" || fields[3] != uid {
		return blocked("unknown release marker or inconsistent Project and Namespace UIDs")
	}
	initial := fields[1] == "namespace" && deletingInitialRegistration(p, uid)
	switch fields[1] {
	case "promoting":
		// A direct Namespace DELETE can win while the user can still
		// cancel. Only an authenticated, uncommitted transfer attests that
		// the controller has not begun applying the Project.
		if p.DeletionTimestamp.IsZero() || strings.HasPrefix(p.Annotations[v1alpha3.ProjectAnnotationPromotion], nsmanager.CommittedPromotion) {
			return blocked("management transfer in progress")
		}
		if _, err := m.verifiedPromotion(ctx, p, uid); err != nil {
			return true, fmt.Errorf("verify the interrupted transfer: %w", err)
		}
	case "returning":
		return blocked("management transfer in progress")
	case "namespace", "released", "aborted":
		if (!initial && !confirmedRelease(p)) || (p.Status.NamespaceUID != "" && p.Status.NamespaceUID != uid) {
			return blocked("no confirmed namespace management for this project generation")
		}
	default:
		return blocked("unknown release state")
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
	case initial && !ns.DeletionTimestamp.IsZero() && awaitingFirstLink(ns):
		// Adopt marked the namespace before creating the Project. The other
		// labels are written together by linkNamespace on its first pass.
	default:
		_, additional := ns.Labels[v1alpha3.ResourceLabelProjectNamespace]
		if ns.Labels[v1alpha3.LabelManagedThroughNamespace] != "true" || ns.Labels[v1alpha3.ResourceLabelProject] != p.Name ||
			ns.Labels[v1alpha3.NamespaceLabelOutsideRelease] != "true" || ns.Labels[v1alpha3.NamespaceLabelAdopted] != "true" || additional {
			return blocked("the live namespace does not match the confirmed pair")
		}
		if ns.DeletionTimestamp.IsZero() {
			if !p.DeletionTimestamp.IsZero() {
				return true, nil
			}
			if !canRestoreMode(p, ns) {
				return blocked("the confirmed namespace link has conflicting settings or an unfinished transfer")
			}
		}
	}
	if !controllerutil.ContainsFinalizer(p, v1alpha3.ProjectFinalizer) {
		return blocked("the project finalizer is missing")
	}
	var additional v1alpha3.ProjectNamespaceList
	if err := m.apiReader.List(ctx, &additional, client.InNamespace(p.Name), client.Limit(1)); err != nil {
		return true, fmt.Errorf("check additional namespaces for the protected project: %w", err)
	}
	if len(additional.Items) > 0 {
		return blocked("a ProjectNamespace still belongs to this project")
	}
	if string(ns.UID) == uid && ns.DeletionTimestamp.IsZero() {
		return true, m.restoreMode(ctx, p, ns)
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

// CREATE starts at generation 1. CompleteRegistration stores only the UID
// in status and changes mode once. DELETE must be the very next generation.
// A migrated or transferred Project must still pass confirmedRelease.
func deletingInitialRegistration(p *v1alpha3.Project, uid string) bool {
	const registeredGeneration = 2
	if p.DeletionTimestamp.IsZero() || p.ResourceVersion == "" || p.Generation != registeredGeneration+1 ||
		p.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration] != strconv.Itoa(registeredGeneration) ||
		!p.ManagedThroughNamespace() || !p.NamespaceOutsideRelease() || p.Labels[v1alpha3.ResourceLabelProject] != p.Name ||
		!equality.Semantic.DeepEqual(p.Spec, v1alpha3.ProjectSpec{ManagementMode: v1alpha3.ManagementModeNamespace}) {
		return false
	}
	// Only recordLinkDenial can explain an error before the first link.
	// ApplyFailed alone also describes a failed template application.
	expected := v1alpha3.ProjectStatus{NamespaceUID: uid}
	if len(p.Status.Conditions) == 1 {
		c := p.Status.Conditions[0]
		if c.Type != v1alpha3.ProjectConditionManagementModeReady || c.Status != corev1.ConditionFalse ||
			c.Reason != v1alpha3.ProjectReasonApplyFailed || c.Message != linkDenialMessage {
			return false
		}
		expected.State = v1alpha3.ProjectStateError
		expected.ObservedGeneration = registeredGeneration
		expected.Conditions = p.Status.Conditions
	}
	if !equality.Semantic.DeepEqual(p.Status, expected) {
		return false
	}
	for _, key := range []string{v1alpha3.ProjectAnnotationPromotion, v1alpha3.ProjectAnnotationPromotionReceipt,
		v1alpha3.ProjectAnnotationPlan, v1alpha3.ProjectAnnotationAcceptance, v1alpha3.ProjectAnnotationCancel,
		v1alpha3.ProjectAnnotationAbort, v1alpha3.ProjectAnnotationReturn, v1alpha3.ProjectAnnotationReturnReceipt,
		v1alpha3.ProjectAnnotationRetained} {
		if _, present := p.Annotations[key]; present {
			return false
		}
	}
	_, additional := p.Labels[v1alpha3.ResourceLabelProjectNamespace]
	_, template := p.Labels[v1alpha3.ResourceLabelTemplate]
	return !additional && !template
}

func awaitingFirstLink(ns *corev1.Namespace) bool {
	for _, key := range []string{v1alpha3.ResourceLabelProject, v1alpha3.ResourceLabelProjectNamespace,
		v1alpha3.ResourceLabelTemplate, v1alpha3.NamespaceLabelAdopted, v1alpha3.NamespaceLabelOutsideRelease} {
		if _, present := ns.Labels[key]; present {
			return false
		}
	}
	return ns.Labels[v1alpha3.LabelManagedThroughNamespace] == "true"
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

// A metadata write through a schema without managementMode and namespaceUID
// can leave defaults in place of the original spec. Only the protected pair,
// its observed generation and its ready condition establish the prior mode.
// Never use a template name to infer that a project was adopted.
func canRestoreMode(p *v1alpha3.Project, ns *corev1.Namespace) bool {
	if p.Spec.ManagementMode != "" || p.Status.NamespaceModeMigration != nil || !safeLegacyStatus(p) {
		return false
	}
	if _, ok := p.Labels[v1alpha3.ResourceLabelTemplate]; ok {
		return false
	}
	if _, ok := ns.Labels[v1alpha3.ResourceLabelTemplate]; ok {
		return false
	}
	for _, key := range []string{v1alpha3.ProjectAnnotationPromotion, v1alpha3.ProjectAnnotationPromotionReceipt,
		v1alpha3.ProjectAnnotationCancel, v1alpha3.ProjectAnnotationAbort, v1alpha3.ProjectAnnotationReturn, v1alpha3.ProjectAnnotationReturnReceipt} {
		if _, present := p.Annotations[key]; present {
			return false
		}
	}
	return equality.Semantic.DeepEqual(p.Spec, v1alpha3.ProjectSpec{}) ||
		equality.Semantic.DeepEqual(p.Spec, v1alpha3.ProjectSpec{ProjectTemplateName: MinimalTemplate})
}

func (m *Manager) restoreMode(ctx context.Context, p *v1alpha3.Project, ns *corev1.Namespace) error {
	if err := m.gate.Check(ctx); err != nil {
		return fmt.Errorf("wait for project admission before restoring namespace management: %w", err)
	}
	// The CRD requires the identity in status before accepting Namespace.
	// Retain the original receipt and recheck both versions after that write.
	if err := nsmanager.ConfirmNamespace(ctx, m.client, p, ns); err != nil {
		return err
	}
	live := new(corev1.Namespace)
	if err := m.apiReader.Get(ctx, client.ObjectKeyFromObject(ns), live); err != nil {
		return client.IgnoreNotFound(err)
	}
	if live.UID != ns.UID || live.ResourceVersion != ns.ResourceVersion || !live.DeletionTimestamp.IsZero() {
		return nil
	}
	before := p.DeepCopy()
	nsmanager.SetNamespaceMode(p)
	patch := client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})
	if err := m.client.Patch(ctx, p, patch); err != nil {
		return fmt.Errorf("restore confirmed namespace management: %w", err)
	}
	return nil
}
