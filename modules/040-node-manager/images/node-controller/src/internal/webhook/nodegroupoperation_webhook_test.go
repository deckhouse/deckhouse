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
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"

	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	v1alpha1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1alpha1"
)

func TestNodeGroupOperationValidator(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}

	op := &v1alpha1.NodeGroupOperation{
		ObjectMeta: metav1.ObjectMeta{Name: "new-upgrade"},
		Spec:       v1alpha1.NodeGroupOperationSpec{NodeGroup: "workers", Type: v1alpha1.NodeOperationTypeUpgradeEngine},
	}

	raw, err := json.Marshal(op)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name        string
		group       string
		phase       v1alpha1.NodeGroupOperationPhase
		operation   admissionv1.Operation
		badObject   bool
		listErr     error
		wantCode    int32
		wantMessage string
	}{
		{name: "first operation", operation: admissionv1.Create},
		{name: "pending", group: "workers", phase: v1alpha1.NodeGroupOperationPhasePending, operation: admissionv1.Create, wantCode: http.StatusForbidden},
		{name: "in progress", group: "workers", phase: v1alpha1.NodeGroupOperationPhaseInProgress, operation: admissionv1.Create, wantCode: http.StatusForbidden},
		{name: "empty phase", group: "workers", operation: admissionv1.Create, wantCode: http.StatusForbidden},
		{name: "completed", group: "workers", phase: v1alpha1.NodeGroupOperationPhaseCompleted, operation: admissionv1.Create},
		{name: "failed", group: "workers", phase: v1alpha1.NodeGroupOperationPhaseFailed, operation: admissionv1.Create},
		{name: "different group", group: "masters", phase: v1alpha1.NodeGroupOperationPhaseInProgress, operation: admissionv1.Create},
		{name: "update", group: "workers", phase: v1alpha1.NodeGroupOperationPhaseInProgress, operation: admissionv1.Update},
		{name: "malformed object", operation: admissionv1.Create, badObject: true, wantCode: http.StatusBadRequest},
		{name: "list failure", operation: admissionv1.Create, listErr: errors.New("test list failure"), wantCode: http.StatusInternalServerError, wantMessage: "list NodeGroupOperations: test list failure"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			builder := fake.NewClientBuilder().WithScheme(scheme)
			if tc.group != "" {
				builder.WithObjects(&v1alpha1.NodeGroupOperation{
					ObjectMeta: metav1.ObjectMeta{Name: "earlier-upgrade"},
					Spec:       v1alpha1.NodeGroupOperationSpec{NodeGroup: tc.group},
					Status:     v1alpha1.NodeGroupOperationStatus{Phase: tc.phase},
				})
			}

			if tc.listErr != nil {
				builder.WithInterceptorFuncs(interceptor.Funcs{List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
					return tc.listErr
				}})
			}

			req := admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
				Name: op.Name, Operation: tc.operation, Object: runtime.RawExtension{Raw: raw},
			}}
			if tc.badObject {
				req.Object.Raw = []byte(`{`)
			}

			w := &nodeGroupOperationValidator{apiReader: builder.Build(), decoder: admission.NewDecoder(scheme)}

			resp := w.Handle(t.Context(), req)
			if resp.Allowed != (tc.wantCode == 0) || tc.wantCode != 0 && (resp.Result == nil || resp.Result.Code != tc.wantCode) {
				t.Fatalf("admission response: %+v; want allowed=%t or rejection code %d", resp.Result, tc.wantCode == 0, tc.wantCode)
			}

			wantMessage := tc.wantMessage
			if tc.wantCode == http.StatusForbidden {
				wantMessage = fmt.Sprintf("NodeGroup %q already has an active NodeGroupOperation %q (phase %q)", tc.group, "earlier-upgrade", tc.phase)
			}

			if wantMessage != "" && denyMessage(resp) != wantMessage {
				t.Fatalf("message = %q, want %q", denyMessage(resp), wantMessage)
			}
		})
	}
}
