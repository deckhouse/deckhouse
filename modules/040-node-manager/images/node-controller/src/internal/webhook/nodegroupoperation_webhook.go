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

package webhook

import (
	"context"
	"fmt"
	"net/http"

	admissionv1 "k8s.io/api/admission/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	v1alpha1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1alpha1"
)

type nodeGroupOperationValidator struct {
	apiReader client.Reader
	decoder   admission.Decoder
}

func (w *nodeGroupOperationValidator) Handle(ctx context.Context, req admission.Request) admission.Response {
	if req.Operation != admissionv1.Create {
		return admission.Allowed("")
	}

	op := &v1alpha1.NodeGroupOperation{}
	if err := w.decoder.Decode(req, op); err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}

	var operations v1alpha1.NodeGroupOperationList
	if err := w.apiReader.List(ctx, &operations); err != nil {
		return admission.Errored(http.StatusInternalServerError, fmt.Errorf("list NodeGroupOperations: %w", err))
	}

	for _, existing := range operations.Items {
		if existing.Spec.NodeGroup != op.Spec.NodeGroup || existing.Status.Phase == v1alpha1.NodeGroupOperationPhaseCompleted || existing.Status.Phase == v1alpha1.NodeGroupOperationPhaseFailed {
			continue
		}

		return admission.Denied(fmt.Sprintf("NodeGroup %q already has an active NodeGroupOperation %q (phase %q)",
			op.Spec.NodeGroup, existing.Name, existing.Status.Phase))
	}

	return admission.Allowed("")
}
