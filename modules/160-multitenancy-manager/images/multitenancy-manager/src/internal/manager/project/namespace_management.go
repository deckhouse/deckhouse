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
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	grants "controller/api/v1alpha2"
	"controller/apis/deckhouse.io/v1alpha2"
	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/helm"
	nsmanager "controller/internal/manager/namespace"
	"controller/internal/naming"
	"controller/internal/resolve"
)

// Re-read both objects before interpreting any marks. A cache miss must never
// send an adopted namespace down the create path.
func (m *Manager) reconcileNamespaceProject(ctx context.Context, cached *v1alpha3.Project) (ctrl.Result, error) {
	if m.apiReader == nil {
		return ctrl.Result{}, errors.New("cannot reconcile namespace management without a direct API reader")
	}
	p, err := readReconciledProject(ctx, m.apiReader, cached)
	if err != nil {
		return ctrl.Result{}, err
	}
	if !p.NamespaceManaged() {
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}
	if p.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID] == "" {
		return m.modeBlocked(ctx, p, v1alpha3.ProjectReasonIdentityConflict, "The adopted Namespace UID is missing. Verify the original Project and Namespace.")
	}
	ns, err := nsmanager.ReadManagedNamespace(ctx, m.client, m.apiReader, p)
	if err != nil || ns == nil {
		return ctrl.Result{}, err
	}
	if p.Spec.ManagementMode != v1alpha3.ManagementModeNamespace || !p.IsConditionTrue(v1alpha3.ProjectConditionManagementModeReady) {
		if err := m.gate.Check(ctx); err != nil {
			m.logger.V(1).Info("waiting for project admission", "reason", err.Error())
			return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
		}
	}
	if p.Spec.ManagementMode == v1alpha3.ManagementModeProject {
		return m.promote(ctx, p, ns)
	}
	if owner, ok := ns.Labels[v1alpha3.ResourceLabelProject]; ok && owner != p.Name {
		return m.modeBlocked(ctx, p, v1alpha3.ProjectReasonIdentityConflict, "The Namespace has a different project label. Check its owner.")
	}
	if _, ok := ns.Labels[v1alpha3.ResourceLabelProjectNamespace]; ok {
		return m.modeBlocked(ctx, p, v1alpha3.ProjectReasonIdentityConflict, "The Namespace is marked as an additional namespace. Check its ProjectNamespace.")
	}
	if p.Spec.ManagementMode == "" {
		if p.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration] == "" && p.NamespaceOutsideRelease() && p.Labels[v1alpha3.ResourceLabelProject] == p.Name &&
			equality.Semantic.DeepEqual(p.Spec, v1alpha3.ProjectSpec{}) && p.Status.State == "" {
			return ctrl.Result{RequeueAfter: time.Second}, nsmanager.CompleteRegistration(ctx, m.client, m.apiReader, p)
		}
		return m.migrateNamespaceProject(ctx, p, ns)
	}
	if p.Spec.ManagementMode != v1alpha3.ManagementModeNamespace || !equality.Semantic.DeepEqual(p.Spec, v1alpha3.ProjectSpec{ManagementMode: v1alpha3.ManagementModeNamespace}) {
		return m.modeBlocked(ctx, p, v1alpha3.ProjectReasonIdentityConflict, "The stored Project has conflicting settings. Verify the selected management mode.")
	}
	if p.Annotations[v1alpha3.ProjectAnnotationReleased] == p.ReleaseMarker("released", string(ns.UID)) && p.Status.NamespaceModeMigration != nil {
		if err := m.returnDependencies(ctx, p, ns); err != nil {
			return m.modeBlocked(ctx, p, v1alpha3.ProjectReasonAccessChange, err.Error())
		}
	}
	return m.linkNamespace(ctx, p, ns)
}

// Transport failures and optimistic conflicts need a new read, not a
// durable ownership decision or a warning on the Project.
func retryManagement(err error) bool {
	var transport net.Error
	return errors.Is(err, errProjectEnded) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.As(err, &transport) || apierrors.IsConflict(err) || apierrors.IsServiceUnavailable(err) ||
		apierrors.IsTooManyRequests(err) || apierrors.IsServerTimeout(err) || apierrors.IsTimeout(err) || apierrors.IsInternalError(err)
}

func (m *Manager) modeBlocked(ctx context.Context, p *v1alpha3.Project, reason, message string) (ctrl.Result, error) {
	p.Status.State = v1alpha3.ProjectStateError
	p.Status.ObservedGeneration = p.Generation
	changed := v1alpha3.SetConditionWithReason(&p.Status.Conditions, v1alpha3.ProjectConditionManagementModeReady, corev1.ConditionFalse, reason, message)
	if err := m.updateProjectStatus(ctx, p); err != nil {
		return ctrl.Result{}, err
	}
	if changed && m.recorder != nil {
		m.recorder.Event(p, corev1.EventTypeWarning, reason, message)
	}
	return ctrl.Result{RequeueAfter: time.Minute}, nil
}

func (m *Manager) migrateNamespaceProject(ctx context.Context, p *v1alpha3.Project, ns *corev1.Namespace) (ctrl.Result, error) {
	recorded, err := strconv.ParseInt(p.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration], 10, 64)
	if err != nil || recorded <= 0 || recorded > p.Generation {
		return m.modeBlocked(ctx, p, v1alpha3.ProjectReasonIdentityConflict, "Cannot verify the generation recorded at adoption. Check the project history.")
	}
	var additional v1alpha3.ProjectNamespaceList
	if err := m.apiReader.List(ctx, &additional, client.InNamespace(p.Name), client.Limit(1)); err != nil {
		return ctrl.Result{}, fmt.Errorf("check additional namespaces: %w", err)
	}
	if len(additional.Items) != 0 || (p.Generation > recorded && !nsmanager.MatchesNamespace(p, ns)) {
		// An exit already requested on the previous version must complete.
		_, err = nsmanager.LeaveMode(ctx, m.client, m.apiReader, p)
		return ctrl.Result{RequeueAfter: time.Second}, err
	}
	if ns.Labels[v1alpha3.LabelManagedThroughNamespace] != "true" || p.Generation != recorded {
		return m.modeBlocked(ctx, p, v1alpha3.ProjectReasonIdentityConflict, "The previous controller did not finish updating the mode. Verify both objects and the last Project edit.")
	}
	if !safeLegacyStatus(p) || p.Spec.Description != "" || len(p.Spec.Administrators) > 0 || len(p.Spec.Quota) > 0 || !p.Spec.Grants.IsEmpty() {
		return m.modeBlocked(ctx, p, v1alpha3.ProjectReasonReleaseResourcesPresent, "The Project still has managed resources or settings. Verify their ownership before continuing.")
	}
	if err := m.checkAccess(ctx, p, ns); err != nil {
		if retryManagement(err) {
			return ctrl.Result{}, err
		}
		return m.modeBlocked(ctx, p, v1alpha3.ProjectReasonAccessChange, err.Error())
	}
	if err := m.retireHistory(ctx, p, ns); err != nil {
		if retryManagement(err) {
			return ctrl.Result{}, err
		}
		if errors.Is(err, helm.ErrReleaseResourcesPresent) {
			return m.modeBlocked(ctx, p, v1alpha3.ProjectReasonReleaseResourcesPresent, "The release contains resources or hooks. Verify their ownership before migrating the project.")
		}
		return m.modeBlocked(ctx, p, v1alpha3.ProjectReasonReleaseOwnershipUnknown, err.Error())
	}
	// Status recording and the guarded keep may have advanced both versions.
	current, err := readReconciledProject(ctx, m.apiReader, p)
	if err != nil {
		return ctrl.Result{}, err
	}
	if current.Generation != p.Generation || !current.ManagedThroughNamespace() {
		return ctrl.Result{}, errProjectEnded
	}
	live, err := nsmanager.ReadManagedNamespace(ctx, m.client, m.apiReader, p)
	if err != nil || live == nil {
		return ctrl.Result{}, err
	}
	return m.linkNamespace(ctx, current, live)
}

// A rendered Namespace in status is not evidence of membership in the Helm release.
func safeLegacyStatus(p *v1alpha3.Project) bool {
	s := p.Status
	if len(s.HandingOver)+len(s.KeptObjects)+len(s.ManifestObjects) > 0 || len(s.Usage) > 0 {
		return false
	}
	for _, n := range s.Namespaces {
		if n.Name != p.Name {
			return false
		}
	}
	if len(s.Resources) == 0 {
		return true
	}
	r := s.Resources["v1"]["Namespace"]
	return len(s.Resources) == 1 && len(s.Resources["v1"]) == 1 && r.Installed && len(r.Names) == 1 && r.Names[0] == p.Name
}

func (m *Manager) checkAccess(ctx context.Context, p *v1alpha3.Project, ns *corev1.Namespace) error {
	pl, nl := linkLabels(p, ns)
	if maps.Equal(p.Labels, pl) && maps.Equal(ns.Labels, nl) {
		return nil
	}
	// Repeated retries of a blocked migration must not keep listing every
	// policy from the API server. The informer can postpone a retry, but
	// only a live check may allow a change of access-sensitive labels.
	for _, cond := range p.Status.Conditions {
		if cond.Type == v1alpha3.ProjectConditionManagementModeReady && cond.Status == corev1.ConditionFalse &&
			cond.Reason == v1alpha3.ProjectReasonAccessChange {
			if err := checkPolicySelectors(ctx, m.client, p, ns, pl, nl); err != nil {
				return err
			}
			break
		}
	}
	return checkPolicySelectors(ctx, m.apiReader, p, ns, pl, nl)
}

func checkPolicySelectors(ctx context.Context, reader client.Reader, p *v1alpha3.Project, ns *corev1.Namespace, pl, nl map[string]string) error {
	var list grants.ClusterResourceGrantPolicyList
	if err := reader.List(ctx, &list); err != nil {
		return fmt.Errorf("check access before removing the template labels: %w", err)
	}
	for i := range list.Items {
		policy := &list.Items[i]
		match := resolve.PolicyMatches(policy, p.Labels, ns.Labels)
		if match != resolve.PolicyMatches(policy, pl, ns.Labels) || match != resolve.PolicyMatches(policy, p.Labels, nl) || match != resolve.PolicyMatches(policy, pl, nl) {
			return fmt.Errorf("changing the project labels would change access under ClusterResourceGrantPolicy %q. Update the matching selector before migration", policy.Name)
		}
	}
	if maps.Equal(ns.Labels, nl) {
		return nil
	}
	// A policy in any namespace can refer to this namespace. Compare the
	// actual match of each selector before removing a template label.
	var policies netv1.NetworkPolicyList
	if err := reader.List(ctx, &policies); err != nil {
		return fmt.Errorf("check network policy selectors: %w", err)
	}
	for i := range policies.Items {
		policy := &policies.Items[i]
		if namespaceMatchChanged(policy, ns.Labels, nl) {
			return fmt.Errorf("changing the namespace labels would affect NetworkPolicy %s/%s. Update the namespace selector before migrating", policy.Namespace, policy.Name)
		}
	}
	return nil
}

func namespaceMatchChanged(policy *netv1.NetworkPolicy, before, after labels.Set) bool {
	changed := func(peer netv1.NetworkPolicyPeer) bool {
		if peer.NamespaceSelector == nil {
			return false
		}
		selector, err := metav1.LabelSelectorAsSelector(peer.NamespaceSelector)
		return err != nil || selector.Matches(before) != selector.Matches(after)
	}
	for _, rule := range policy.Spec.Ingress {
		if slices.ContainsFunc(rule.From, changed) {
			return true
		}
	}
	for _, rule := range policy.Spec.Egress {
		if slices.ContainsFunc(rule.To, changed) {
			return true
		}
	}
	return false
}

// Compare the exact target of both writes, including a previously incomplete
// link. A negative selector may match even in just one intermediate state.
func linkLabels(p *v1alpha3.Project, ns *corev1.Namespace) (map[string]string, map[string]string) {
	pl, nl := map[string]string{}, map[string]string{}
	maps.Copy(pl, p.Labels)
	maps.Copy(nl, ns.Labels)
	for _, labels := range []map[string]string{pl, nl} {
		labels[v1alpha3.ResourceLabelProject] = p.Name
		labels[v1alpha3.LabelManagedThroughNamespace] = "true"
		delete(labels, v1alpha3.ResourceLabelTemplate)
	}
	nl[v1alpha3.NamespaceLabelAdopted] = "true"
	nl[v1alpha3.NamespaceLabelOutsideRelease] = "true"
	if _, ok := nl[v1alpha3.ResourceLabelHeritage]; !ok {
		nl[v1alpha3.ResourceLabelHeritage] = v1alpha3.ResourceHeritageMultitenancy
	}
	return pl, nl
}

const linkDenialMessage = "The API server rejected the Namespace update that links it to this Project. Check admission policies and controller permissions. The controller retries automatically."

// Save the denial once against the original pair. On a conflict the next
// reconcile must recheck both UIDs before it tries the link again.
func (m *Manager) recordLinkDenial(ctx context.Context, p *v1alpha3.Project, original *metav1.ObjectMeta) error {
	changed := v1alpha3.SetConditionWithReason(&p.Status.Conditions, v1alpha3.ProjectConditionManagementModeReady, corev1.ConditionFalse, v1alpha3.ProjectReasonApplyFailed, linkDenialMessage)
	if !changed && p.Status.State == v1alpha3.ProjectStateError && p.Status.ObservedGeneration == p.Generation {
		return nil
	}
	live := new(corev1.Namespace)
	if err := m.apiReader.Get(ctx, client.ObjectKey{Name: p.Name}, live); err != nil {
		return client.IgnoreNotFound(err)
	}
	if live.UID != original.UID || live.ResourceVersion != original.ResourceVersion || !live.DeletionTimestamp.IsZero() {
		return nil
	}
	p.Status.State = v1alpha3.ProjectStateError
	p.Status.ObservedGeneration = p.Generation
	if err := m.client.Status().Update(ctx, p); err != nil {
		return fmt.Errorf("record namespace link failure: %w", err)
	}
	if changed && m.recorder != nil {
		m.recorder.Event(p, corev1.EventTypeWarning, v1alpha3.ProjectReasonApplyFailed, linkDenialMessage)
	}
	return nil
}

func (m *Manager) linkNamespace(ctx context.Context, p *v1alpha3.Project, ns *corev1.Namespace) (ctrl.Result, error) {
	// Update only the link. A full SSA replacement would prune fields the old
	// renderer used to own, including the owner's scheduling preferences.
	original := ns.ObjectMeta.DeepCopy()
	pl, nl := linkLabels(p, ns)
	ns.Labels = nl
	if p.Annotations[v1alpha3.ProjectAnnotationReleased] != "" && helm.HasOwnReleaseStamp(ns, helm.ReleaseName(p.Name)) {
		helm.RemoveReleaseStamp(ns)
	}
	delete(ns.Annotations, naming.TemplateLabelsAnnotation)
	if ns.Annotations[helm.ResourcePolicy] == helm.ResourcePolicyKeep && controllerOwnsKeep(ns.ManagedFields) {
		delete(ns.Annotations, helm.ResourcePolicy)
	}
	if !equality.Semantic.DeepEqual(original, &ns.ObjectMeta) {
		if err := m.client.Update(ctx, ns); err != nil {
			if apierrors.IsConflict(err) || apierrors.IsNotFound(err) {
				_, readErr := nsmanager.ReadManagedNamespace(ctx, m.client, m.apiReader, p)
				if readErr != nil {
					return ctrl.Result{}, readErr
				}
				return ctrl.Result{RequeueAfter: time.Second}, nil
			}
			// Keep returning the link error so the project queue retains its backoff.
			if _, linked := original.Labels[v1alpha3.ResourceLabelProject]; !linked && p.Spec.ManagementMode == v1alpha3.ManagementModeNamespace &&
				p.Status.NamespaceUID == string(original.UID) && (apierrors.IsInvalid(err) || apierrors.IsForbidden(err)) {
				err = errors.Join(err, m.recordLinkDenial(ctx, p, original))
			}
			return ctrl.Result{}, fmt.Errorf("link namespace %q: %w", ns.Name, err)
		}
	}
	live, err := nsmanager.ReadManagedNamespace(ctx, m.client, m.apiReader, p)
	if err != nil || live == nil {
		return ctrl.Result{}, err
	}
	if err := nsmanager.ConfirmNamespace(ctx, m.client, p, live); err != nil {
		return ctrl.Result{}, err
	}
	stored := p.DeepCopy()
	nsmanager.SetNamespaceMode(p)
	if !p.HasReleaseMarker() {
		p.Annotations[v1alpha3.ProjectAnnotationReleased] = p.ReleaseMarker("namespace", string(live.UID))
	}
	p.Labels = pl
	p.Annotations[v1alpha3.ProjectAnnotationNamespaceOutsideRelease] = "true"
	nsmanager.MirrorNamespaceOwners(p, &corev1.Namespace{})
	controllerutil.AddFinalizer(p, v1alpha3.ProjectFinalizer)
	if !equality.Semantic.DeepEqual(stored, p) {
		if err := m.client.Update(ctx, p); err != nil {
			return ctrl.Result{}, fmt.Errorf("record namespace management: %w", err)
		}
	}
	p.Status = v1alpha3.ProjectStatus{NamespaceUID: string(live.UID), State: v1alpha3.ProjectStateDeployed, ObservedGeneration: p.Generation, Namespaces: []v1alpha3.NamespaceStatus{{Name: p.Name, Kind: v1alpha3.NamespaceKindMain}}}
	p.SetConditionTrue(v1alpha3.ProjectConditionManagementModeReady)
	return ctrl.Result{}, m.updateProjectStatus(ctx, p)
}

func (m *Manager) releaseNamespaceProject(ctx context.Context, p *v1alpha3.Project) (ctrl.Result, error) {
	current, err := readReconciledProject(ctx, m.apiReader, p)
	if errors.Is(err, errProjectEnded) {
		return ctrl.Result{}, nil
	}
	if err != nil {
		return ctrl.Result{}, err
	}
	if !current.NamespaceManaged() || current.HasReleaseMarker() || current.DeletionTimestamp.IsZero() || !controllerutil.ContainsFinalizer(current, v1alpha3.ProjectFinalizer) {
		return ctrl.Result{}, nil
	}
	// Access checks can stop migration before the first journal entry.
	// Keep the Project (and thus its name) until its empty history is retired.
	if current.Spec.ManagementMode == "" {
		if err := m.retireHistory(ctx, current, nil); err != nil {
			if errors.Is(err, errProjectEnded) {
				return ctrl.Result{}, nil
			}
			if !retryManagement(err) {
				m.reportDeletion(ctx, current, v1alpha3.ProjectConditionDeletionComplete, v1alpha3.ProjectReasonReleaseOwnershipUnknown,
					"Cannot verify the empty project release. Check the original namespace UID and all Helm revisions before retrying deletion.")
			}
			return ctrl.Result{}, fmt.Errorf("retire the deleting project's empty history: %w", err)
		}
	}
	m.Forget(p.Name)
	before := current.DeepCopy()
	controllerutil.RemoveFinalizer(current, v1alpha3.ProjectFinalizer)
	patch := client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})
	return ctrl.Result{}, client.IgnoreNotFound(m.client.Patch(ctx, current, patch))
}

func (m *Manager) promote(ctx context.Context, p *v1alpha3.Project, ns *corev1.Namespace) (ctrl.Result, error) {
	proof := p.Annotations[v1alpha3.ProjectAnnotationPromotion]
	if proof == "" || !p.ManagedThroughNamespace() || !p.NamespaceOutsideRelease() || len(p.OwnerReferences) > 0 || ns.Labels[v1alpha3.ResourceLabelProject] != p.Name {
		return m.modeBlocked(ctx, p, v1alpha3.ProjectReasonIdentityConflict, "The original project and namespace link is incomplete. Check the transfer request.")
	}
	if _, additional := ns.Labels[v1alpha3.ResourceLabelProjectNamespace]; additional {
		return m.modeBlocked(ctx, p, v1alpha3.ProjectReasonIdentityConflict, "The namespace is already assigned to a ProjectNamespace.")
	}
	closing := strings.HasPrefix(proof, nsmanager.ClosingPromotion)
	committed := strings.HasPrefix(proof, nsmanager.CommittedPromotion)
	blocked := func(err error) (ctrl.Result, error) {
		if retryManagement(err) {
			return ctrl.Result{}, err
		}
		reason := v1alpha3.ProjectReasonPromotionInputChanged
		if committed || closing {
			reason = v1alpha3.ProjectReasonApplyFailed
		}
		return m.modeBlocked(ctx, p, reason, err.Error())
	}
	if p.Annotations[v1alpha3.ProjectAnnotationCancel] != "" || p.Annotations[v1alpha3.ProjectAnnotationAbort] != "" {
		ticket, err := m.admittedPromotion(ctx, p, ns)
		if err != nil {
			return blocked(err)
		}
		return m.stopTransfer(ctx, p, ns, ticket)
	}
	if !committed {
		h, err := m.inspectRevisions(ctx, p, ns, 0, helm.CheckRevision)
		if retryManagement(err) {
			return ctrl.Result{}, err
		}
		if err != nil || len(h.records) != 0 {
			return m.modeBlocked(ctx, p, v1alpha3.ProjectReasonReleaseOwnershipUnknown, "The release name is not free. Check the existing history before transferring control.")
		}
	}
	ticket, err := m.admittedPromotion(ctx, p, ns)
	if err != nil {
		return blocked(err)
	}
	tpl := new(v1alpha2.ProjectTemplate)
	if err := m.apiReader.Get(ctx, client.ObjectKey{Name: p.Spec.ProjectTemplateName}, tpl); err != nil {
		return blocked(fmt.Errorf("check promotion template: %w", err))
	}
	if !committed && !closing {
		if ns.Labels[v1alpha3.LabelManagedThroughNamespace] != "true" {
			return blocked(fmt.Errorf("the original namespace mode label is missing"))
		}
		if err := m.recheckPromotion(ctx, p, ns, tpl, ticket, false); err != nil {
			return blocked(err)
		}
		// The same Project RV arbitrates cancellation and commit. Never
		// close namespace deletion on the strength of an earlier GET.
		p.Annotations[v1alpha3.ProjectAnnotationPromotion] = nsmanager.ClosingPromotion + proof
		if err := m.client.Update(ctx, p); err != nil {
			return ctrl.Result{}, fmt.Errorf("commit project management: %w", err)
		}
		closing = true
	}
	if ns.Labels[v1alpha3.LabelManagedThroughNamespace] == "true" {
		if err := m.recheckPromotion(ctx, p, ns, tpl, ticket, false); err != nil {
			return blocked(err)
		}
		delete(ns.Labels, v1alpha3.LabelManagedThroughNamespace)
		if err := m.client.Update(ctx, ns); err != nil {
			if apierrors.IsConflict(err) || apierrors.IsNotFound(err) {
				// A direct deletion which won this write takes priority.
				// Read both objects again, including any concurrent stop.
				current, readErr := nsmanager.ReadManagedNamespace(ctx, m.client, m.apiReader, p)
				if current == nil || readErr != nil {
					return ctrl.Result{}, readErr
				}
				return ctrl.Result{RequeueAfter: time.Second}, nil
			}
			return blocked(fmt.Errorf("close direct namespace deletion: %w", err))
		}
	}
	if closing {
		p.Annotations[v1alpha3.ProjectAnnotationPromotion] = nsmanager.CommittedPromotion + ticket.Plan.Selection
		if err := m.client.Update(ctx, p); err != nil {
			return ctrl.Result{}, fmt.Errorf("record the closed namespace before applying: %w", err)
		}
	}
	if err := m.recheckPromotion(ctx, p, ns, tpl, ticket, true); err != nil {
		return blocked(err)
	}
	result, applyErr := m.handleFull(ctx, p)
	if retryManagement(applyErr) {
		return result, applyErr
	}
	live, err := nsmanager.ReadManagedNamespace(ctx, m.client, m.apiReader, p)
	if err != nil || live == nil {
		return ctrl.Result{}, err
	}
	current, err := readReconciledProject(ctx, m.apiReader, p)
	if err != nil {
		return ctrl.Result{}, err
	}
	if current.Annotations[v1alpha3.ProjectAnnotationPromotionReceipt] != p.Annotations[v1alpha3.ProjectAnnotationPromotionReceipt] || current.Generation != p.Generation || current.Annotations[v1alpha3.ProjectAnnotationPromotion] != p.Annotations[v1alpha3.ProjectAnnotationPromotion] {
		return ctrl.Result{}, errProjectEnded
	}
	if applyErr != nil || current.Status.State == v1alpha3.ProjectStateError {
		// Report a bounded reason. Raw client and renderer errors can carry
		// object contents, so retain detailed diagnostics in the controller log.
		cause := "Check the template and project conditions."
		if applyErr != nil {
			m.logger.Error(applyErr, "failed to apply project settings after transfer", "project", current.Name)
			switch {
			case apierrors.IsForbidden(applyErr):
				cause = "Check the controller permissions."
			case apierrors.IsInvalid(applyErr):
				cause = "Check the template and its parameters."
			case apierrors.IsNotFound(applyErr):
				cause = "Check that the template and its dependencies still exist."
			default:
				cause = "Check the project conditions and controller log for the failed operation."
			}
		}
		return m.modeBlocked(ctx, current, v1alpha3.ProjectReasonApplyFailed, "The project has taken control but could not apply its settings. "+cause+" The controller retries automatically.")
	}
	if current.Status.State != v1alpha3.ProjectStateDeployed || current.Status.ObservedGeneration != current.Generation || live.Labels[v1alpha3.LabelManagedThroughNamespace] == "true" {
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}
	delete(current.Annotations, v1alpha3.ProjectAnnotationAcceptance)
	delete(current.Annotations, v1alpha3.ProjectAnnotationPromotionReceipt)
	delete(current.Annotations, v1alpha3.ProjectAnnotationRetained)
	delete(current.Annotations, v1alpha3.ProjectAnnotationPromotion)
	delete(current.Annotations, v1alpha3.ProjectAnnotationReleased)
	delete(current.Labels, v1alpha3.LabelManagedThroughNamespace)
	delete(current.Annotations, v1alpha3.ProjectAnnotationAdoptedGeneration)
	if err := m.client.Update(ctx, current); err != nil {
		return ctrl.Result{}, fmt.Errorf("finish project management: %w", err)
	}
	current.Status.NamespaceUID = ""
	current.SetConditionTrue(v1alpha3.ProjectConditionManagementModeReady)
	return result, m.updateProjectStatus(ctx, current)
}

// finishAppliedPromotion recognizes a transfer already completed by a controller
// that dropped the mode field and both labels but left the promotion record.
// Never run a template or acquire a namespace on the strength of this record.
func (m *Manager) finishAppliedPromotion(ctx context.Context, cached *v1alpha3.Project) (ctrl.Result, error) {
	if m.apiReader == nil {
		return ctrl.Result{}, errors.New("cannot verify project management without a direct API reader")
	}
	p, err := readReconciledProject(ctx, m.apiReader, cached)
	if err != nil {
		return ctrl.Result{}, err
	}
	proof := strings.TrimPrefix(p.Annotations[v1alpha3.ProjectAnnotationPromotion], nsmanager.CommittedPromotion)
	if p.NamespaceManaged() || proof == "" {
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}
	if !p.NamespaceOutsideRelease() || p.UID == "" || p.Status.State != v1alpha3.ProjectStateDeployed || p.Generation != p.Status.ObservedGeneration || p.Spec.ProjectTemplateName == "" || !p.DeletionTimestamp.IsZero() || p.Status.NamespaceModeMigration != nil {
		return ctrl.Result{}, errors.New("cannot finish the transfer until the original project deployment is verified")
	}
	ns := new(corev1.Namespace)
	key := client.ObjectKey{Name: p.Name}
	if err := m.apiReader.Get(ctx, key, ns); err != nil {
		return ctrl.Result{}, fmt.Errorf("read transferred namespace: %w", err)
	}
	_, additional := ns.Labels[v1alpha3.ResourceLabelProjectNamespace]
	if ns.UID == "" || string(ns.UID) != p.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID] || !ns.DeletionTimestamp.IsZero() || additional ||
		ns.Labels[v1alpha3.LabelManagedThroughNamespace] == "true" || ns.Labels[v1alpha3.ResourceLabelProject] != p.Name ||
		(p.Status.NamespaceUID != "" && p.Status.NamespaceUID != string(ns.UID)) {
		return ctrl.Result{}, errors.New("the transferred namespace no longer matches the original project")
	}
	tpl := new(v1alpha2.ProjectTemplate)
	if err := m.apiReader.Get(ctx, client.ObjectKey{Name: p.Spec.ProjectTemplateName}, tpl); err != nil {
		return ctrl.Result{}, fmt.Errorf("read transferred template: %w", err)
	}
	target := p.Spec
	target.ManagementMode = v1alpha3.ManagementModeProject
	if !tpl.DeletionTimestamp.IsZero() || tpl.Generation != p.Status.TemplateGeneration || proof != nsmanager.PromotionRecord(p, ns, tpl, target, strings.HasPrefix(proof, "auto/")) {
		return ctrl.Result{}, errors.New("the deployed configuration no longer matches the confirmed transfer")
	}
	h, err := m.inspectRevisions(ctx, p, ns, 0, helm.CheckRevision)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("verify the transferred release history: %w", err)
	}
	if len(h.records) == 0 || h.holdsNamespace {
		return ctrl.Result{}, errors.New("cannot verify the deployed project release outside the namespace")
	}
	current := new(corev1.Namespace)
	if err := m.apiReader.Get(ctx, key, current); err != nil {
		return ctrl.Result{}, err
	}
	if current.UID != ns.UID || current.ResourceVersion != ns.ResourceVersion {
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}
	// A full project without an explicit mode already runs in Project mode.
	// Keep its spec and generation intact, just acknowledge the completed request.
	delete(p.Annotations, v1alpha3.ProjectAnnotationPromotion)
	delete(p.Annotations, v1alpha3.ProjectAnnotationAdoptedGeneration)
	if err := m.client.Update(ctx, p); err != nil {
		return ctrl.Result{}, fmt.Errorf("finish the verified transfer: %w", err)
	}
	return ctrl.Result{RequeueAfter: time.Second}, nil
}
