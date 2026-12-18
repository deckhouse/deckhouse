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

	admissionv1 "k8s.io/api/admission/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/webhook"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/validate"
	rolebindingwebhook "controller/internal/webhook/rolebinding"
)

// AdoptedNamespacePath is the path of the project mutating webhook that keeps the keys of the module on a
// project.
const AdoptedNamespacePath = "/mutate/v1alpha3/projects/adopted-namespace"

// RegisterAdoptedNamespace installs the project mutating webhook that keeps the keys of the module on a
// project through every update.
func RegisterAdoptedNamespace(runtimeManager manager.Manager) {
	runtimeManager.GetWebhookServer().Register(AdoptedNamespacePath, &webhook.Admission{Handler: adoptedNamespaceMutator{}})
}

// projectModuleAnnotations and projectModuleLabels are the annotations and labels of a Project the
// controller alone writes.
var (
	projectModuleAnnotations = []string{
		v1alpha3.ProjectAnnotationReleasedFromTemplate,
		v1alpha3.ProjectAnnotationAdoptedNamespaceUID,
		v1alpha3.ProjectAnnotationNamespaceOutsideRelease,
		v1alpha3.ProjectAnnotationAdoptedGeneration,
	}
	projectModuleLabels = []string{v1alpha3.LabelManagedThroughNamespace}
)

// adoptedNamespaceMutator keeps on every update of a Project, whatever its verb, the keys the controller
// alone writes, as the stored project has them: the projects.deckhouse.io/adopted-namespace-uid
// annotation of a project made for an existing namespace, and the marks of a project managed through its
// namespace (the projects.deckhouse.io/managed-through-namespace label and the
// projects.deckhouse.io/adopted-generation annotation). A manifest that replaces the whole Project
// (kubectl replace, Argo CD with Replace=true) leaves them out, and a change by hand (kubectl annotate,
// label, edit, apply) would point the project at another namespace or end the mode on the project before
// its namespace: either is dropped, and the response warns about each key, so that the user sees it. A
// change of the spec ends the mode, through the controller. The project webhook still refuses such a
// change when this webhook was not reached, as its failures are ignored.
type adoptedNamespaceMutator struct{}

func (adoptedNamespaceMutator) Handle(_ context.Context, req admission.Request) admission.Response {
	if req.Operation != admissionv1.Update {
		return admission.Allowed("")
	}
	// The webhook configuration skips the controller and Deckhouse already; this is the handler-level
	// backstop, so that the controller can still record the UID of a new namespace or drop the
	// annotation.
	if req.UserInfo.Username == rolebindingwebhook.ControllerServiceAccount || req.UserInfo.Username == rolebindingwebhook.DeckhouseServiceAccount {
		return admission.Allowed("")
	}

	var old, updated map[string]any
	if err := json.Unmarshal(req.OldObject.Raw, &old); err != nil {
		return admission.Errored(http.StatusBadRequest, fmt.Errorf("decode the stored project: %w", err))
	}
	if err := json.Unmarshal(req.Object.Raw, &updated); err != nil {
		return admission.Errored(http.StatusBadRequest, fmt.Errorf("decode the project: %w", err))
	}
	reverted, err := validate.RevertKeys(old, updated, "annotations", projectModuleAnnotations)
	if err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	revertedLabels, err := validate.RevertKeys(old, updated, "labels", projectModuleLabels)
	if err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	reverted = append(reverted, revertedLabels...)
	if len(reverted) == 0 {
		return admission.Allowed("")
	}
	// Do not turn a combined edit into an apparently valid finalizer removal
	// by silently restoring the marker before validation.
	stored := &unstructured.Unstructured{Object: old}
	_, marked := stored.GetAnnotations()[v1alpha3.ProjectAnnotationReleasedFromTemplate]
	if marked && !stored.GetDeletionTimestamp().IsZero() {
		return admission.Denied("cannot change protected keys on a terminating project marked with released-from-template")
	}

	patched, err := json.Marshal(updated)
	if err != nil {
		return admission.Errored(http.StatusInternalServerError, fmt.Errorf("encode the project: %w", err))
	}
	warnings := make([]string, 0, len(reverted))
	for _, key := range reverted {
		warnings = append(warnings, validate.RevertedKeyWarning(key))
	}
	// The patch is computed against the raw object, which is decoded as a map rather than a Project,
	// so a field this version of the controller does not know is not removed by the patch.
	return admission.PatchResponseFromRaw(req.Object.Raw, patched).WithWarnings(warnings...)
}
