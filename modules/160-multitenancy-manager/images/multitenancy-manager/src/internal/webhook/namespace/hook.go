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

// Package namespace keeps the labels and annotations the module owns on a project namespace through a
// write that replaces the whole Namespace.
package namespace

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	admissionv1 "k8s.io/api/admission/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/webhook"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/helm"
	"controller/internal/naming"
	"controller/internal/rolebinding"
	"controller/internal/validate"
)

// Path is the path of the namespace mutating webhook.
const Path = "/mutate/v1/namespaces/project-keys"

// Register installs the namespace mutating webhook.
func Register(runtimeManager manager.Manager) {
	runtimeManager.GetWebhookServer().Register(Path, &webhook.Admission{Handler: mutator{}})
}

// mutator keeps on every update of a project namespace, whatever its verb, the labels and annotations the
// module owns, as the stored namespace has them: the keys of naming.ManagedNamespaceLabels and
// naming.ManagedNamespaceAnnotations on a namespace of the module (the heritage label), and the labels that
// mark the main namespace of a project outside its release and the helm.sh/resource-policy: keep
// annotation on such a namespace, whether it carries the heritage label or not. A Namespace
// manifest that a GitOps tool or kubectl replace writes as a whole leaves them out, and a change by hand
// (kubectl label, annotate, edit, apply) would change them: either is dropped, and the response warns
// about each key, so that the user sees it; the rest of the request goes through. The admission policies
// still refuse such a change when this webhook was not reached, as its failures are ignored. On the main
// namespace of a project outside its release (the projects.deckhouse.io/namespace-outside-release label)
// the Helm ownership metadata (app.kubernetes.io/managed-by, meta.helm.sh/*) is not kept: the metadata
// belongs to whoever created the namespace. On the namespace of a project whose release holds it, it is
// kept as any key of the module, and keep is not: a chart may take its own keep off. A namespace that had
// no keep may get one.
type mutator struct{}

func (mutator) Handle(_ context.Context, req admission.Request) admission.Response {
	if req.Operation != admissionv1.Update {
		return admission.Allowed("")
	}
	// The webhook configuration skips the controller and Deckhouse already; this is the handler-level
	// backstop, so that the controller can still take its keys off.
	if req.UserInfo.Username == rolebinding.ControllerServiceAccount || req.UserInfo.Username == rolebinding.DeckhouseServiceAccount {
		return admission.Allowed("")
	}

	var old, updated map[string]any
	if err := json.Unmarshal(req.OldObject.Raw, &old); err != nil {
		return admission.Errored(http.StatusBadRequest, fmt.Errorf("decode the stored namespace: %w", err))
	}
	if err := json.Unmarshal(req.Object.Raw, &updated); err != nil {
		return admission.Errored(http.StatusBadRequest, fmt.Errorf("decode the namespace: %w", err))
	}
	reverted, err := revertModuleKeys(old, updated)
	if err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	if len(reverted) == 0 {
		return admission.Allowed("")
	}
	patched, err := json.Marshal(updated)
	if err != nil {
		return admission.Errored(http.StatusInternalServerError, fmt.Errorf("encode the namespace: %w", err))
	}
	warnings := make([]string, 0, len(reverted))
	for _, key := range reverted {
		warnings = append(warnings, validate.RevertedKeyWarning(key))
	}
	// The patch is computed against the raw object, which is decoded as a map, so a field this version
	// of the controller does not know is not removed by the patch.
	return admission.PatchResponseFromRaw(req.Object.Raw, patched).WithWarnings(warnings...)
}

// revertModuleKeys puts back into updated the module keys of old and returns them. old is the namespace
// of a project when it carries the project label, and a namespace of the module when it carries the
// heritage label; a template may leave the heritage label off the namespace of a project.
func revertModuleKeys(old, updated map[string]any) ([]string, error) {
	oldLabels, _, err := unstructured.NestedStringMap(old, "metadata", "labels")
	if err != nil {
		return nil, fmt.Errorf("read the labels of the stored namespace: %w", err)
	}
	_, ofProject := oldLabels[naming.ProjectLabel]
	ofModule := oldLabels[naming.HeritageLabel] == v1alpha3.ResourceHeritageMultitenancy
	// A namespace of a project that is gone is its own: whoever may update it takes the keys of the
	// module off, which makes it a project of its own (see v1alpha3.NamespaceLabelOrphaned).
	orphaned := oldLabels[v1alpha3.NamespaceLabelOrphaned] != ""
	if !ofProject && !ofModule || orphaned {
		return nil, nil
	}
	oldAnnotations, _, err := unstructured.NestedStringMap(old, "metadata", "annotations")
	if err != nil {
		return nil, fmt.Errorf("read the annotations of the stored namespace: %w", err)
	}

	// On the main namespace of a project outside its release the Helm ownership metadata is its creator's,
	// and on the namespace of a project managed through it the template parameters are the namespace's
	// own: an update may change or remove them.
	outsideRelease := oldLabels[v1alpha3.NamespaceLabelOutsideRelease] == "true"
	throughNamespace := oldLabels[v1alpha3.LabelManagedThroughNamespace] == "true"
	var labelKeys, annotationKeys []string
	if ofModule || throughNamespace {
		for _, key := range naming.ManagedNamespaceLabels {
			if !ofModule && key == naming.HeritageLabel || outsideRelease && key == helm.ResourceLabelManagedBy || throughNamespace && slices.Contains(naming.TemplateParameterLabels, key) {
				continue
			}
			labelKeys = append(labelKeys, key)
		}
		for _, key := range naming.ManagedNamespaceAnnotations {
			if outsideRelease && strings.HasPrefix(key, "meta.helm.sh/") || throughNamespace && slices.Contains(naming.TemplateParameterAnnotations, key) {
				continue
			}
			annotationKeys = append(annotationKeys, key)
		}
	}
	if ofProject && outsideRelease {
		if !ofModule && !throughNamespace {
			labelKeys = append(labelKeys, v1alpha3.NamespaceLabelOutsideRelease, v1alpha3.NamespaceLabelAdopted)
		}
		if !throughNamespace && oldLabels[naming.ProjectLabel] != "" && oldAnnotations[helm.ResourcePolicy] == helm.ResourcePolicyKeep {
			annotationKeys = append(annotationKeys, helm.ResourcePolicy)
		}
	}

	labels, err := validate.RevertKeys(old, updated, "labels", labelKeys)
	if err != nil {
		return nil, err
	}
	annotations, err := validate.RevertKeys(old, updated, "annotations", annotationKeys)
	if err != nil {
		return nil, err
	}
	return append(labels, annotations...), nil
}
