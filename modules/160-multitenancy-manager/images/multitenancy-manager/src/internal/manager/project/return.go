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
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"controller/apis/deckhouse.io/v1alpha1"
	"controller/apis/deckhouse.io/v1alpha2"
	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/helm"
	nsmanager "controller/internal/manager/namespace"
)

var errReturnAdmission = errors.New("namespace return admission is unavailable")

type returnStep struct {
	plan    returnPlan
	ns      *corev1.Namespace
	release *unstructured.Unstructured
}

func (m *Manager) returnDependencies(ctx context.Context, p *v1alpha3.Project, ns *corev1.Namespace) error {
	if len(p.Spec.Quota) > 0 || len(p.Status.Usage) > 0 || ns.Labels["projects.deckhouse.io/quota"] != "" {
		return fmt.Errorf("remove the project quota before returning the namespace")
	}
	if p.Spec.Description != "" || len(p.Spec.Administrators) > 0 || !p.Spec.Grants.IsEmpty() {
		return fmt.Errorf("resolve the Project description, administrators and grants before returning the namespace")
	}
	if len(p.Status.KeptObjects)+len(p.Status.HandingOver)+len(p.Status.ManifestObjects) != 0 {
		return fmt.Errorf("the Project has retained resources or an unfinished transfer")
	}
	if len(p.Status.Namespaces) != 1 || p.Status.Namespaces[0].Kind != v1alpha3.NamespaceKindMain || p.Status.Namespaces[0].Name != p.Name {
		return fmt.Errorf("the Project must have exactly one main namespace")
	}
	var additional v1alpha3.ProjectNamespaceList
	if err := m.apiReader.List(ctx, &additional, client.InNamespace(p.Name), client.Limit(1)); err != nil {
		return fmt.Errorf("check additional namespaces: %w", err)
	}
	if len(additional.Items) != 0 {
		return fmt.Errorf("ProjectNamespace %q still belongs to the Project", additional.Items[0].Name)
	}
	var namespaces corev1.NamespaceList
	if err := m.apiReader.List(ctx, &namespaces, client.MatchingLabels{v1alpha3.ResourceLabelProject: p.Name}); err != nil {
		return fmt.Errorf("check namespace membership: %w", err)
	}
	if len(namespaces.Items) != 1 || namespaces.Items[0].UID != ns.UID {
		return fmt.Errorf("the namespace inventory does not contain just the main namespace")
	}
	for _, check := range []struct {
		key    client.ObjectKey
		object client.Object
	}{
		{client.ObjectKey{Name: p.Name}, new(v1alpha1.ProjectQuotaStatus)},
		{client.ObjectKey{Namespace: p.Name, Name: v1alpha3.ProjectQuotaName}, new(corev1.ResourceQuota)},
		{client.ObjectKey{Namespace: p.Name, Name: v1alpha3.ProjectAdministratorsBinding}, new(v1alpha3.ProjectRoleBinding)},
		{client.ObjectKey{Namespace: p.Name, Name: v1alpha3.ProjectManifestsBinding}, new(v1alpha3.ProjectRoleBinding)},
	} {
		err := m.apiReader.Get(ctx, check.key, check.object)
		if err == nil {
			return fmt.Errorf("resolve the existing %T %q before the transfer", check.object, check.key.String())
		}
		if !apierrors.IsNotFound(err) {
			return fmt.Errorf("check Project dependency %s: %w", check.key.String(), err)
		}
	}
	pl, nl := linkLabels(p, ns)
	return checkPolicySelectors(ctx, m.apiReader, p, ns, pl, nl)
}

func (m *Manager) returnInputs(ctx context.Context, p *v1alpha3.Project, request string) (*corev1.Namespace, *v1alpha2.ProjectTemplate, error) {
	if p.NamespaceManaged() || p.IsVirtual() || !p.DeletionTimestamp.IsZero() || p.UID == "" || p.Annotations[v1alpha3.ProjectAnnotationPromotion] != "" || !p.NamespaceOutsideRelease() ||
		p.Labels[v1alpha3.ResourceLabelProject] != p.Name || p.Labels[v1alpha3.ResourceLabelTemplate] != p.Spec.ProjectTemplateName || len(p.OwnerReferences) != 0 || !slices.Equal(p.Finalizers, []string{v1alpha3.ProjectFinalizer}) {
		return nil, nil, fmt.Errorf("check the Project owner, finalizers, template and namespace outside the release")
	}
	ns := new(corev1.Namespace)
	if err := m.apiReader.Get(ctx, client.ObjectKey{Name: p.Name}, ns); err != nil {
		return nil, nil, fmt.Errorf("read the main namespace: %w", err)
	}
	_, additional := ns.Labels[v1alpha3.ResourceLabelProjectNamespace]
	if !strings.HasPrefix(request, string(p.UID)+"/"+string(ns.UID)+"/") || ns.UID == "" || !ownsNamespace(p, ns) || !ns.DeletionTimestamp.IsZero() || len(ns.OwnerReferences)+len(ns.Finalizers) > 0 || additional || ns.Labels[v1alpha3.LabelManagedThroughNamespace] == "true" ||
		ns.Labels[v1alpha3.ResourceLabelHeritage] != v1alpha3.ResourceHeritageMultitenancy || ns.Labels[v1alpha3.NamespaceLabelOutsideRelease] != "true" || ns.Labels[v1alpha3.ResourceLabelTemplate] != p.Spec.ProjectTemplateName ||
		(p.Status.NamespaceUID != "" && p.Status.NamespaceUID != string(ns.UID)) {
		return nil, nil, fmt.Errorf("the main namespace UID, labels or ownership do not match this Project")
	}
	if err := m.returnDependencies(ctx, p, ns); err != nil {
		return nil, nil, err
	}
	tpl := new(v1alpha2.ProjectTemplate)
	if err := m.apiReader.Get(ctx, client.ObjectKey{Name: p.Spec.ProjectTemplateName}, tpl); err != nil {
		return nil, nil, fmt.Errorf("read ProjectTemplate: %w", err)
	}
	if tpl.UID == "" || tpl.Generation != p.Status.TemplateGeneration || !tpl.DeletionTimestamp.IsZero() || tpl.Spec.HasManifests() {
		return nil, nil, fmt.Errorf("check the template generation and resolve any spec.manifests resources")
	}
	return ns, tpl, nil
}

func (m *Manager) planReturn(ctx context.Context, p *v1alpha3.Project, request string, accepted *returnPlan) (returnStep, error) {
	var step returnStep
	ns, tpl, err := m.returnInputs(ctx, p, request)
	if err != nil {
		return step, err
	}
	r, err := renderTransfer(m.helmClient, p, ns, tpl)
	if err != nil {
		return step, err
	}
	data, err := json.Marshal([]any{p.Spec, p.Labels, ns.Labels, ns.Annotations, tpl.Generation, r.raw})
	if err != nil {
		return step, fmt.Errorf("encode return inputs: %w", err)
	}
	step.ns = ns
	plan := &step.plan
	plan.Request = request
	plan.TemplateUID = string(tpl.UID)
	plan.Generation = p.Generation
	plan.Inputs = fmt.Sprintf("%x", sha256.Sum256(data))
	started := accepted != nil && p.Status.NamespaceModeMigration != nil
	if accepted != nil && (plan.TemplateUID != accepted.TemplateUID || plan.Inputs != accepted.Inputs || len(accepted.Objects) != len(r.children)) {
		return step, fmt.Errorf("the accepted Project, Namespace or template inputs changed")
	}
	for i, key := range slices.Sorted(maps.Keys(r.children)) {
		want := r.children[key]
		if _, err := transferSpec(want); err != nil {
			return step, err
		}
		obj := new(unstructured.Unstructured)
		obj.SetGroupVersionKind(want.GroupVersionKind())
		if err := m.apiReader.Get(ctx, client.ObjectKeyFromObject(want), obj); err != nil {
			return step, fmt.Errorf("read %s: %w", key, err)
		}
		if err := matchTransferObject(want, obj); err != nil {
			return step, err
		}
		id := returnedObject{Kind: obj.GetKind(), Name: obj.GetName(), UID: string(obj.GetUID()), Version: obj.GetResourceVersion()}
		if id.UID == "" || id.Version == "" {
			return step, fmt.Errorf("missing identity of %s", key)
		}
		if started && freeChild(obj) && id.UID == accepted.Objects[i].UID {
			if len(plan.Objects) > 0 {
				return step, fmt.Errorf("unexpected transfer order for %s", key)
			}
			continue
		}
		if !ownedChild(p, obj) || obj.GetAnnotations()[helm.ResourcePolicy] != "" || accepted != nil && accepted.Objects[i] != id {
			return step, fmt.Errorf("ownership, UID or version of %s changed", key)
		}
		plan.Objects = append(plan.Objects, id)
		if step.release == nil {
			step.release = obj
		}
	}
	h, err := m.inspectRevisions(ctx, p, ns, 0, func(_ string, sec *corev1.Secret) (int, bool, error) {
		h, _ := m.helmClient.(*helm.Client)
		n, raw, err := h.ReturnRevision(p, r.legacy, r.raw, sec)
		if err != nil {
			return 0, false, err
		}
		return n, false, r.checkManifest(p, raw)
	})
	if err != nil {
		return step, err
	}
	plan.Revisions = h.records
	if started && len(plan.Revisions) != 0 && len(plan.Objects) != len(accepted.Objects) {
		return step, fmt.Errorf("release ownership changed before retiring history")
	}
	if !started && len(plan.Revisions) == 0 {
		return step, fmt.Errorf("no deployed project history proves ownership")
	}
	if accepted != nil {
		i := len(accepted.Revisions) - len(plan.Revisions)
		if i < 0 || (!started && i != 0) || !slices.Equal(accepted.Revisions[i:], plan.Revisions) {
			return step, fmt.Errorf("the accepted project release history changed")
		}
	}
	return step, nil
}

// AdmitReturn performs no writes. Dry-run responses never include a usable receipt.
func AdmitReturn(ctx context.Context, r client.Reader, h *helm.Client, p *v1alpha3.Project, request string, dry bool) (string, error) {
	if p.Status.State != v1alpha3.ProjectStateDeployed || p.Status.ObservedGeneration != p.Generation || p.Status.NamespaceModeMigration != nil || p.ResourceVersion == "" || !strings.HasSuffix(request, "/"+p.ResourceVersion) {
		return "", fmt.Errorf("provide both current UIDs and the resourceVersion of a Deployed Project at its observed generation")
	}
	key, err := returnKey(ctx, r)
	if err != nil {
		return "", err
	}
	m := &Manager{apiReader: r, helmClient: h}
	step, err := m.planReturn(ctx, p, request, nil)
	if err != nil {
		return "", err
	}
	if request != string(p.UID)+"/"+string(step.ns.UID)+"/"+p.ResourceVersion {
		return "", fmt.Errorf("confirm the current Project UID, Namespace UID and Project resourceVersion")
	}
	if dry {
		return "preview", nil
	}
	return signPlan(step.plan, key)
}

func (m *Manager) returnNamespace(ctx context.Context, cached *v1alpha3.Project) (ctrl.Result, error) {
	if m.apiReader == nil {
		return ctrl.Result{}, fmt.Errorf("cannot return without a direct API reader")
	}
	if err := m.gate.Check(ctx); err != nil {
		return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
	}
	work := func() error { return m.returnLocked(ctx, cached) }
	var err error
	if locker, ok := m.helmClient.(interface {
		WithReleaseLock(string, func() error) error
	}); ok {
		err = locker.WithReleaseLock(cached.Name, work)
	} else {
		err = work()
	}
	if err != nil && !retryManagement(err) {
		live, readErr := readReconciledProject(ctx, m.apiReader, cached)
		if readErr != nil {
			return ctrl.Result{}, readErr
		}
		if live.Annotations[v1alpha3.ProjectAnnotationReturnReceipt] != cached.Annotations[v1alpha3.ProjectAnnotationReturnReceipt] {
			return ctrl.Result{}, nil
		}
		reason := "NamespaceReturnBlocked"
		if errors.Is(err, errReturnAdmission) {
			reason = "NamespaceReturnAdmissionUnavailable"
		}
		return m.modeBlocked(ctx, live, reason, err.Error())
	}
	return ctrl.Result{RequeueAfter: time.Second}, err
}

func (m *Manager) returnLocked(ctx context.Context, cached *v1alpha3.Project) error {
	p, err := readReconciledProject(ctx, m.apiReader, cached)
	if err != nil {
		return err
	}
	if p.Annotations[v1alpha3.ProjectAnnotationReturnReceipt] != cached.Annotations[v1alpha3.ProjectAnnotationReturnReceipt] {
		return errProjectEnded
	}
	key, err := returnKey(ctx, m.apiReader)
	if err != nil {
		return fmt.Errorf("%w: %w", errReturnAdmission, err)
	}
	accepted, err := verifyPlan(p, key)
	if err != nil {
		return err
	}
	if p.Annotations[v1alpha3.ProjectAnnotationReleased] != p.ReleaseMarker("returning", strings.SplitN(accepted.Request, "/", 3)[1]) {
		return fmt.Errorf("the release marker does not match the admitted pair")
	}
	step, err := m.planReturn(ctx, p, accepted.Request, &accepted)
	if err != nil {
		return err
	}
	journal := p.Status.NamespaceModeMigration
	if journal == nil {
		p.Status.NamespaceUID = string(step.ns.UID)
		p.Status.NamespaceModeMigration = &v1alpha3.NamespaceModeMigration{ProjectUID: string(p.UID), NamespaceUID: string(step.ns.UID), Generation: p.Generation, Revisions: accepted.Revisions}
		p.Status.State = "Pending"
		v1alpha3.SetConditionWithReason(&p.Status.Conditions, v1alpha3.ProjectConditionManagementModeReady, corev1.ConditionUnknown, "NamespaceReturnPending", "Verifying the project release and transferring its resources.")
		return m.client.Status().Update(ctx, p)
	}
	if journal.ProjectUID != string(p.UID) || journal.NamespaceUID != string(step.ns.UID) || journal.Generation != p.Generation || !slices.Equal(journal.Revisions, accepted.Revisions) {
		return fmt.Errorf("the recorded return belongs to different objects or revisions")
	}
	if p.Status.State == v1alpha3.ProjectStateError && slices.ContainsFunc(p.Status.Conditions, func(c v1alpha3.Condition) bool {
		return c.Type == v1alpha3.ProjectConditionManagementModeReady && c.Reason == "NamespaceReturnAdmissionUnavailable"
	}) {
		// Inputs have been verified again. Make resumption visible before
		// advancing the journal, especially after admission was unavailable.
		p.Status.State = "Pending"
		v1alpha3.SetConditionWithReason(&p.Status.Conditions, v1alpha3.ProjectConditionManagementModeReady, corev1.ConditionUnknown, "NamespaceReturnPending", "Resuming the verified namespace transfer.")
		return m.client.Status().Update(ctx, p)
	}
	// One conditional write per pass. Rebuild and compare the entire plan on
	// every retry, including after a lost response or a change of leader.
	current, err := readReconciledProject(ctx, m.apiReader, p)
	if err != nil {
		return err
	}
	if current.ResourceVersion != p.ResourceVersion {
		return errProjectEnded
	}
	live := new(corev1.Namespace)
	if err := m.apiReader.Get(ctx, client.ObjectKey{Name: p.Name}, live); err != nil {
		return fmt.Errorf("verify main namespace: %w", err)
	}
	if live.UID != step.ns.UID || live.ResourceVersion != step.ns.ResourceVersion {
		return fmt.Errorf("the namespace changed during the transfer")
	}
	// Retire all verified records before detaching any child. On a
	// restart no retained Helm revision may still claim a detached object.
	if len(step.plan.Revisions) > 0 {
		rev := step.plan.Revisions[0]
		uid := types.UID(rev.UID)
		obj := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: rev.Name, Namespace: helm.ReleaseStorageNamespace}}
		return m.client.Delete(ctx, obj, client.Preconditions{UID: &uid, ResourceVersion: &rev.ResourceVersion})
	}
	if step.release != nil {
		releaseChild(step.release)
		return m.client.Update(ctx, step.release)
	}
	p.Spec = v1alpha3.ProjectSpec{}
	nsmanager.SetNamespaceMode(p)
	p.Labels, _ = linkLabels(p, live)
	p.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID] = string(live.UID)
	p.Annotations[v1alpha3.ProjectAnnotationReleased] = p.ReleaseMarker("released", string(live.UID))
	delete(p.Annotations, v1alpha3.ProjectAnnotationReturn)
	delete(p.Annotations, v1alpha3.ProjectAnnotationReturnReceipt)
	return m.client.Update(ctx, p)
}
