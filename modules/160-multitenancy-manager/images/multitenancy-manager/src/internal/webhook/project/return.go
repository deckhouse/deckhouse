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
	"strings"

	admissionv1 "k8s.io/api/admission/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	"controller/apis/deckhouse.io/v1alpha3"
	projectmanager "controller/internal/manager/project"
	"controller/internal/rolebinding"
)

const returnWarning = "The controller will retire the project's Helm history without uninstalling resources. Retained NetworkPolicy and LimitRange objects will be editable according to namespace RBAC."

func (v *validator) checkReturn(ctx context.Context, req admission.Request, old, p *v1alpha3.Project) (string, error) {
	if err := v.checkTransferRights(ctx, req, old.Name, true); err != nil {
		return "", err
	}
	if err := v.gate.Check(ctx); err != nil {
		return "", fmt.Errorf("wait for project admission before returning this namespace: %w", err)
	}
	copy := p.DeepCopy()
	if copy.Annotations == nil {
		copy.Annotations = map[string]string{}
	}
	for _, name := range []string{v1alpha3.ProjectAnnotationReturn, v1alpha3.ProjectAnnotationReturnReceipt, v1alpha3.ProjectAnnotationReleased, v1alpha3.ProjectAnnotationLastModifiedBy} {
		setOrDelete(copy.Annotations, name, old.Annotations[name])
	}
	if old.ResourceVersion != p.ResourceVersion || old.UID != p.UID || !sameManagedProject(old, copy) || !equality.Semantic.DeepEqual(old.Status, p.Status) {
		return "", fmt.Errorf("change only the return-to-namespace annotation on the current Project")
	}
	return projectmanager.AdmitReturn(ctx, v.apiReader(), v.helmClient, old, p.Annotations[v1alpha3.ProjectAnnotationReturn], ptr.Deref(req.DryRun, false))
}

func (v *validator) mutateReturn(ctx context.Context, req admission.Request, old *v1alpha3.Project, obj map[string]any) admission.Response {
	var p v1alpha3.Project
	if err := json.Unmarshal(req.Object.Raw, &p); err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	receipt, err := v.checkReturn(ctx, req, old, &p)
	if err != nil {
		return admission.Denied(err.Error())
	}
	if supplied, ok := p.Annotations[v1alpha3.ProjectAnnotationReturnReceipt]; ok && supplied != receipt {
		return admission.Denied("Omit the return receipt. The controller records it after checking the transfer.")
	}
	if err := unstructured.SetNestedField(obj, receipt, "metadata", "annotations", v1alpha3.ProjectAnnotationReturnReceipt); err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	parts := strings.SplitN(p.Annotations[v1alpha3.ProjectAnnotationReturn], "/", 3)
	marker := old.ReleaseMarker("returning", parts[1])
	if supplied, ok := p.Annotations[v1alpha3.ProjectAnnotationReleased]; ok && supplied != marker {
		return admission.Denied("Omit the release marker.")
	}
	if err := unstructured.SetNestedField(obj, marker, "metadata", "annotations", v1alpha3.ProjectAnnotationReleased); err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	data, err := json.Marshal(obj)
	if err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	return admission.PatchResponseFromRaw(req.Object.Raw, data)
}

// Registered independently of the ordinary project validation exclusions.
// A legacy request without a receipt has no effect and can be removed.
func (v *validator) validateReturn(ctx context.Context, req admission.Request) admission.Response {
	var p v1alpha3.Project
	if req.Operation == admissionv1.Delete {
		if err := json.Unmarshal(req.OldObject.Raw, &p); err != nil {
			return admission.Errored(http.StatusBadRequest, err)
		}
		if p.ReturningToNamespace() || p.Annotations[v1alpha3.ProjectAnnotationReleased] != "" && p.Status.NamespaceModeMigration != nil {
			return admission.Denied("Wait for the namespace return to finish. Check ManagementModeReady.")
		}
		return admission.Allowed("")
	}
	if err := json.Unmarshal(req.Object.Raw, &p); err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	old := storedProject(req)
	if old == nil {
		return admission.Denied("Omit return service annotations when creating a Project.")
	}
	request, receipt, mark := v1alpha3.ProjectAnnotationReturn, v1alpha3.ProjectAnnotationReturnReceipt, v1alpha3.ProjectAnnotationReleased
	if req.UserInfo.Username == rolebinding.ControllerServiceAccount {
		if annotationChanged(old, &p, receipt) || annotationChanged(old, &p, request) {
			if !old.ReturningToNamespace() || old.Status.NamespaceModeMigration == nil || p.Annotations[receipt] != "" || p.Annotations[request] != "" || !p.RecognizesNamespaceMode() {
				return admission.Denied("Only a verified return may clear the controller receipt.")
			}
		}
		return admission.Allowed("")
	}
	if req.SubResource == "status" && (old.HasReleaseMarker() || old.NamespaceManaged()) {
		return admission.Denied("Only the project controller may update the status during namespace management or a transfer.")
	}
	if old.HasReleaseMarker() && removesExternalFinalizers(req) {
		// The dedicated guard sees the same update as the Project webhook.
		// An external controller can finish deletion without changing grants.
		return v.v1alpha2GrantsErasure(ctx, req, &p)
	}
	if stopChanged(old, &p) {
		return v.stopPromotion(ctx, req, old, false)
	}
	if old.ReturningToNamespace() {
		return admission.Denied("Wait for the accepted namespace return to finish. Check ManagementModeReady before changing this Project.")
	}
	if old.NamespaceManaged() && p.Spec.ManagementMode == v1alpha3.ManagementModeProject && !sameManagedProject(old, &p) {
		if err := v.authorizePromotion(ctx, req, old, &p); err != nil {
			return admission.Denied(err.Error())
		}
		return admission.Allowed("")
	}
	for _, k := range []string{v1alpha3.ProjectAnnotationPromotionReceipt, v1alpha3.ProjectAnnotationAcceptance, v1alpha3.ProjectAnnotationPlan, v1alpha3.ProjectAnnotationRetained} {
		if annotationChanged(old, &p, k) {
			return admission.Denied("Keep the service annotations for the current transfer.")
		}
	}
	if old.HasReleaseMarker() && !sameManagedProject(old, &p) {
		return admission.Denied("Keep the protected Project unchanged until the transfer has finished. Use the transfer command to stop it.")
	}
	if annotationChanged(old, &p, mark) && !p.ReturningToNamespace() {
		return admission.Denied("Keep the protected release marker on the Project.")
	}
	if !old.NamespaceManaged() && p.Spec.ManagementMode == v1alpha3.ManagementModeNamespace {
		return admission.Denied("Do not change managementMode directly. Ask a platform administrator to request a namespace return.")
	}
	if !annotationChanged(old, &p, request) || p.Annotations[request] == "" {
		if annotationChanged(old, &p, receipt) {
			return admission.Denied("The return receipt belongs to the controller.")
		}
		return admission.Allowed("")
	}
	expected, err := v.checkReturn(ctx, req, old, &p)
	if err != nil {
		return admission.Denied(err.Error())
	}
	if p.Annotations[receipt] != expected || p.Annotations[mark] != p.ReleaseMarker("returning", strings.SplitN(p.Annotations[request], "/", 3)[1]) {
		return admission.Denied("The return inputs changed or admission is unavailable. Read the pair and confirm again.")
	}
	return admission.Allowed("").WithWarnings(returnWarning)
}

func stopChanged(old, p *v1alpha3.Project) bool {
	return annotationChanged(old, p, v1alpha3.ProjectAnnotationCancel) || annotationChanged(old, p, v1alpha3.ProjectAnnotationAbort)
}

// The mutating and validating paths verify the same command and use the same
// snapshot. A controller advancing the transfer wins a stale stop by RV.
func (v *validator) stopPromotion(ctx context.Context, req admission.Request, old *v1alpha3.Project, mutate bool) admission.Response {
	var p v1alpha3.Project
	if err := json.Unmarshal(req.Object.Raw, &p); err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	abort, cancel, receipt := v1alpha3.ProjectAnnotationAbort, v1alpha3.ProjectAnnotationCancel, v1alpha3.ProjectAnnotationPromotionReceipt
	key := cancel
	if annotationChanged(old, &p, abort) {
		key = abort
	}
	if p.Annotations[key] == "" || old.Annotations[abort] != "" || old.Annotations[cancel] != "" {
		return admission.Denied("Confirm one pending transfer with the current object identifiers and resource version.")
	}
	copy := p.DeepCopy()
	for _, k := range []string{key, receipt, v1alpha3.ProjectAnnotationLastModifiedBy} {
		setOrDelete(copy.Annotations, k, old.Annotations[k])
	}
	if old.UID != p.UID || old.ResourceVersion != p.ResourceVersion || !sameManagedProject(old, copy) || !equality.Semantic.DeepEqual(old.Status, p.Status) {
		return admission.Denied("Add only the stop annotation to the current Project.")
	}
	if err := v.checkTransferRights(ctx, req, old.Name, key == abort); err != nil {
		return admission.Denied(err.Error())
	}
	if err := v.gate.Check(ctx); err != nil {
		return admission.Denied("Wait for project admission to be ready before stopping a transfer.")
	}
	previous := p.Annotations[receipt]
	if previous == old.Annotations[receipt] {
		previous = ""
	}
	expected, err := projectmanager.StopPromotion(ctx, v.apiReader(), old, key, p.Annotations[key], previous, ptr.Deref(req.DryRun, false))
	if err != nil {
		return admission.Denied(err.Error())
	}
	if !mutate {
		if expected != p.Annotations[receipt] {
			return admission.Denied("The stop request has not passed admission. Read the current Project and confirm again.")
		}
		response := admission.Allowed("")
		if key == abort {
			return response.WithWarnings("Resources from the incomplete transfer will remain in the namespace. Check the retained-resources annotation after the transfer stops.")
		}
		return response
	}
	_, updated, err := decodeProjects(req)
	if err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	if err := unstructured.SetNestedField(updated, expected, "metadata", "annotations", receipt); err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	data, err := json.Marshal(updated)
	if err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	return admission.PatchResponseFromRaw(req.Object.Raw, data)
}
