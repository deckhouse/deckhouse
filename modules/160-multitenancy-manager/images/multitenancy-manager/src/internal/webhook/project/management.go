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
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"

	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	"controller/apis/deckhouse.io/v1alpha2"
	"controller/apis/deckhouse.io/v1alpha3"
	nsmanager "controller/internal/manager/namespace"
	projectmanager "controller/internal/manager/project"
	"controller/internal/webhook/rolebinding"
)

type modeMutator struct {
	reader    client.Reader
	validator *validator
}

// Preserve the original JSON, including parameters that need lossless validation.
func (m modeMutator) Handle(ctx context.Context, req admission.Request) admission.Response {
	old, updated, err := decodeProjects(req)
	if err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	stored := storedProject(req)
	if req.Operation == admissionv1.Update && stored == nil {
		return admission.Denied("Cannot read the stored Project. Read it again before updating it.")
	}
	if stored != nil && m.validator != nil {
		for _, k := range []string{v1alpha3.ProjectAnnotationCancel, v1alpha3.ProjectAnnotationAbort} {
			if val := stringAnnotations(updated)[k]; val != "" && val != stored.Annotations[k] {
				return m.validator.stopPromotion(ctx, req, stored, true)
			}
		}
	}
	if stored != nil && !stored.ReturningToNamespace() && stringAnnotations(updated)[v1alpha3.ProjectAnnotationReturn] != "" && stringAnnotations(updated)[v1alpha3.ProjectAnnotationReturn] != stored.Annotations[v1alpha3.ProjectAnnotationReturn] {
		return m.validator.mutateReturn(ctx, req, stored, updated)
	}
	spec, _, err := unstructured.NestedMap(updated, "spec")
	if err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	if spec == nil {
		spec = map[string]any{}
	}
	mode, _ := spec["managementMode"].(string)
	_, named := spec["projectTemplateName"]
	if stored == nil || !stored.NamespaceManaged() {
		if isPrivileged(req.UserInfo.Username) && (len(spec) == 0 || spec["parameters"] == nil) {
			return admission.Allowed("")
		}
		if (named && spec["projectTemplateName"] != "") || mode == v1alpha3.ManagementModeNamespace {
			return admission.Allowed("")
		}
		spec["projectTemplateName"] = nsmanager.TemplateSimple
	} else {
		// Even a platform service account requesting a transfer must
		// pass the same permission checks and receive a signed plan.
		if mode != v1alpha3.ManagementModeProject || req.UserInfo.Username == rolebinding.ControllerServiceAccount {
			return admission.Allowed("")
		}
		if stored.Spec.ManagementMode == mode && !canRequestPromotion(stored) {
			return admission.Allowed("")
		}
		if !canRequestPromotion(stored) {
			return admission.Denied("Wait for the current management operation to finish before changing this Project.")
		}
		ns, err := promotionNamespace(ctx, m.reader, stored)
		if err != nil {
			return admission.Denied(err.Error())
		}
		annotations := stringAnnotations(updated)
		if annotations == nil {
			annotations = map[string]string{}
		}
		proof := annotations[v1alpha3.ProjectAnnotationPromotion]
		oldProof := stringAnnotations(old)[v1alpha3.ProjectAnnotationPromotion]
		oldSpec, _, _ := unstructured.NestedMap(old, "spec")
		if named && strings.HasPrefix(oldProof, "auto/") && proof == oldProof && reflect.DeepEqual(oldSpec, spec) {
			return admission.Denied("The previous automatic selection is stale. To repeat it, set projectTemplateName and parameters to null, or choose new settings explicitly.")
		}
		// A second invocation sees the template supplied by the first one.
		auto := !named || (strings.HasPrefix(proof, "auto/") && proof != oldProof)
		if !named {
			if _, ok := spec["parameters"]; ok {
				return admission.Denied("Choose a projectTemplateName when supplying parameters, or omit both for automatic selection.")
			}
			name := nsmanager.TemplateFor(ns)
			spec["projectTemplateName"] = name
			if params := nsmanager.ParametersFor(ns, name); len(params) > 0 {
				spec["parameters"] = params
			}
		}
		name, _ := spec["projectTemplateName"].(string)
		tpl, err := promotionTemplate(ctx, m.reader, name)
		if err != nil {
			return admission.Denied(err.Error())
		}
		data, err := json.Marshal(spec)
		if err != nil {
			return admission.Errored(http.StatusBadRequest, err)
		}
		var target v1alpha3.ProjectSpec
		if err := json.Unmarshal(data, &target); err != nil {
			return admission.Errored(http.StatusBadRequest, err)
		}
		annotations[v1alpha3.ProjectAnnotationPromotion] = nsmanager.PromotionRecord(stored, ns, tpl, target, auto)
		if m.validator != nil {
			// Inspect existing resources only after the requester passed the
			// ordinary transfer checks. Never trust a receipt from another cycle.
			if err := m.validator.checkTransferRights(ctx, req, stored.Name, false); err != nil {
				return admission.Denied(err.Error())
			}
			dry := ptr.Deref(req.DryRun, false)
			desired := stored.DeepCopy()
			desired.Spec = target
			desired.Annotations = annotations
			annotations[v1alpha3.ProjectAnnotationReleased] = stored.ReleaseMarker("promoting", string(ns.UID))
			previous := annotations[v1alpha3.ProjectAnnotationPromotionReceipt]
			if previous == stored.Annotations[v1alpha3.ProjectAnnotationPromotionReceipt] {
				previous = ""
			}
			proof, err := projectmanager.PromotionProof(ctx, m.validator.apiReader(), m.validator.helmClient, desired, ns, tpl, req.UserInfo, requestVersion(req), dry, previous, stored.Annotations[v1alpha3.ProjectAnnotationReleased])
			if err != nil {
				return admission.Denied(err.Error())
			}
			delete(annotations, v1alpha3.ProjectAnnotationPromotionReceipt)
			delete(annotations, v1alpha3.ProjectAnnotationPlan)
			if dry {
				annotations[v1alpha3.ProjectAnnotationPlan] = proof
			} else {
				annotations[v1alpha3.ProjectAnnotationPromotionReceipt] = proof
			}
		}
		if err := unstructured.SetNestedStringMap(updated, annotations, "metadata", "annotations"); err != nil {
			return admission.Errored(http.StatusBadRequest, err)
		}
	}
	updated["spec"] = spec
	data, err := json.Marshal(updated)
	if err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	return admission.PatchResponseFromRaw(req.Object.Raw, data)
}

func canRequestPromotion(old *v1alpha3.Project) bool {
	if !old.DeletionTimestamp.IsZero() || !old.ManagedThroughNamespace() {
		return false
	}
	if old.Spec.ManagementMode == v1alpha3.ManagementModeNamespace {
		return old.Status.ObservedGeneration == old.Generation && old.Status.State == v1alpha3.ProjectStateDeployed && old.IsConditionTrue(v1alpha3.ProjectConditionManagementModeReady)
	}
	for _, cond := range old.Status.Conditions {
		if cond.Type == v1alpha3.ProjectConditionManagementModeReady && cond.Reason == v1alpha3.ProjectReasonPromotionInputChanged && old.Status.ObservedGeneration == old.Generation {
			return true
		}
	}
	return false
}

func promotionNamespace(ctx context.Context, reader client.Reader, p *v1alpha3.Project) (*corev1.Namespace, error) {
	ns := new(corev1.Namespace)
	if err := reader.Get(ctx, client.ObjectKey{Name: p.Name}, ns); err != nil {
		return nil, fmt.Errorf("read the original Namespace before switching management: %w", err)
	}
	_, additional := ns.Labels[v1alpha3.ResourceLabelProjectNamespace]
	if ns.UID == "" || string(ns.UID) != p.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID] || !ns.DeletionTimestamp.IsZero() || ns.Labels[v1alpha3.ResourceLabelProject] != p.Name || additional || ns.Labels[v1alpha3.LabelManagedThroughNamespace] != "true" {
		return nil, fmt.Errorf("the original Namespace is no longer available for transfer. Check its UID and project labels")
	}
	return ns, nsmanager.CheckPromotionOwnership(ns)
}

func promotionTemplate(ctx context.Context, reader client.Reader, name string) (*v1alpha2.ProjectTemplate, error) {
	if name == "" || name == v1alpha3.VirtualProjectTemplateName {
		return nil, fmt.Errorf("choose a nonempty, nonvirtual ProjectTemplate name or omit the name for automatic selection")
	}
	tpl := new(v1alpha2.ProjectTemplate)
	if err := reader.Get(ctx, client.ObjectKey{Name: name}, tpl); err != nil {
		return nil, fmt.Errorf("choose an available ProjectTemplate: %w", err)
	}
	if !tpl.DeletionTimestamp.IsZero() {
		return nil, fmt.Errorf("the ProjectTemplate is terminating. Choose another template")
	}
	return tpl, nil
}

// An update of a read-only projection must not provide a cheaper way to start
// a release or take control of a namespace than creating a project directly.
func (v *validator) authorizePromotion(ctx context.Context, req admission.Request, old, p *v1alpha3.Project) error {
	if !canRequestPromotion(old) || p.Spec.ManagementMode != v1alpha3.ManagementModeProject {
		return fmt.Errorf("Project %q is read-only. Change the Namespace or explicitly switch managementMode to Project once ready", old.Name)
	}
	check := p.DeepCopy()
	if check.Annotations == nil {
		check.Annotations = map[string]string{}
	}
	check.Spec.ManagementMode = old.Spec.ManagementMode
	check.Spec.ProjectTemplateName = old.Spec.ProjectTemplateName
	check.Spec.Parameters = old.Spec.Parameters
	for _, key := range []string{v1alpha3.ProjectAnnotationPromotion, v1alpha3.ProjectAnnotationAcceptance, v1alpha3.ProjectAnnotationPlan, v1alpha3.ProjectAnnotationPromotionReceipt, v1alpha3.ProjectAnnotationReleased, v1alpha3.ProjectAnnotationCreatedBy, v1alpha3.ProjectAnnotationLastModifiedBy} {
		setOrDelete(check.Annotations, key, old.Annotations[key])
	}
	if !sameManagedProject(old, check) || len(p.OwnerReferences) > 0 {
		return fmt.Errorf("change only the management mode, template and parameters. Resolve project ownership separately")
	}
	if err := v.checkTransferRights(ctx, req, old.Name, false); err != nil {
		return err
	}
	ns, err := promotionNamespace(ctx, v.apiReader(), old)
	if err != nil {
		return err
	}
	tpl, err := promotionTemplate(ctx, v.apiReader(), p.Spec.ProjectTemplateName)
	if err != nil {
		return err
	}
	proof := p.Annotations[v1alpha3.ProjectAnnotationPromotion]
	auto := strings.HasPrefix(proof, "auto/")
	if proof != nsmanager.PromotionRecord(old, ns, tpl, p.Spec, auto) || (auto && !nsmanager.MatchesNamespace(p, ns)) {
		return fmt.Errorf("the transfer inputs changed. Read the Project and Namespace and retry the request")
	}
	dry := ptr.Deref(req.DryRun, false)
	receipt := p.Annotations[v1alpha3.ProjectAnnotationPromotionReceipt]
	if !dry && (receipt == "" || p.Annotations[v1alpha3.ProjectAnnotationReleased] != p.ReleaseMarker("promoting", string(ns.UID)) || p.ResourceVersion != old.ResourceVersion || p.UID != old.UID) {
		return fmt.Errorf("request the transfer through the current management admission handler")
	}
	expected, err := projectmanager.PromotionProof(ctx, v.apiReader(), v.helmClient, p, ns, tpl, req.UserInfo, requestVersion(req), dry, receipt, old.Annotations[v1alpha3.ProjectAnnotationReleased])
	if err != nil {
		return err
	}
	if dry && p.Annotations[v1alpha3.ProjectAnnotationPlan] != "" && p.Annotations[v1alpha3.ProjectAnnotationPlan] != expected {
		return fmt.Errorf("the preview changed. Request a new plan")
	}
	return nil
}

func (v *validator) checkTransferRights(ctx context.Context, req admission.Request, name string, returning bool) error {
	return projectmanager.CheckTransferRights(ctx, v.client, req.UserInfo, requestVersion(req), name, returning)
}

func requestVersion(req admission.Request) string {
	if writtenThroughV1alpha2(req) {
		return v1alpha2.SchemeGroupVersion.Version
	}
	return v1alpha3.SchemeGroupVersion.Version
}
