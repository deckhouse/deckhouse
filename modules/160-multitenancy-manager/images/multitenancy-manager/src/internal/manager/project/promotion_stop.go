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
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"controller/apis/deckhouse.io/v1alpha3"
	nsmanager "controller/internal/manager/namespace"
)

// StopPromotion accepts a stop request against the same resourceVersion as
// the commit operation. A receipt for a previous transfer cannot stop a new one.
func StopPromotion(ctx context.Context, r client.Reader, p *v1alpha3.Project, command, value, receipt string, dry bool) (string, error) {
	if !p.RecognizesNamespaceMode() || p.Spec.ManagementMode != v1alpha3.ManagementModeProject || p.ResourceVersion == "" || !p.DeletionTimestamp.IsZero() {
		return "", fmt.Errorf("only a current transfer to Project can be stopped")
	}
	ns := new(corev1.Namespace)
	if err := r.Get(ctx, client.ObjectKey{Name: p.Name}, ns); err != nil {
		return "", fmt.Errorf("read the main namespace: %w", err)
	}
	if ns.UID == "" || string(ns.UID) != p.Status.NamespaceUID || !ns.DeletionTimestamp.IsZero() || ns.Labels[v1alpha3.ResourceLabelProject] != p.Name || value != string(p.UID)+"/"+string(ns.UID)+"/"+p.ResourceVersion {
		return "", fmt.Errorf("confirm the original Project UID, Namespace UID and current Project resourceVersion")
	}
	record := p.Annotations[v1alpha3.ProjectAnnotationPromotion]
	committed := promotionSelection(record) != record
	switch command {
	case v1alpha3.ProjectAnnotationCancel:
		if committed || ns.Labels[v1alpha3.LabelManagedThroughNamespace] != "true" {
			return "", fmt.Errorf("application has started. If it fails, ask a platform administrator to abort the transfer")
		}
	case v1alpha3.ProjectAnnotationAbort:
		failed := false
		for _, c := range p.Status.Conditions {
			if c.Type == v1alpha3.ProjectConditionManagementModeReady && c.Status == corev1.ConditionFalse && c.Reason == v1alpha3.ProjectReasonApplyFailed {
				failed = true
			}
		}
		if !committed || p.Status.ObservedGeneration != p.Generation || p.Status.State != v1alpha3.ProjectStateError || !failed {
			return "", fmt.Errorf("only a transfer that failed during application can be aborted. Before application use cancel-promotion")
		}
		pl, nl := linkLabels(p, ns)
		if err := checkPolicySelectors(ctx, r, p, ns, pl, nl); err != nil {
			return "", err
		}
	default:
		return "", fmt.Errorf("unknown transfer command")
	}
	aead, err := ticketCipher(ctx, r)
	if err != nil {
		return "", err
	}
	t, err := openPromotion(aead, p.Annotations[v1alpha3.ProjectAnnotationPromotionReceipt])
	if err != nil {
		return "", err
	}
	if t.Stop != "" || t.Plan.Project != string(p.UID) || t.Plan.Namespace != string(ns.UID) || t.Plan.Selection != promotionSelection(p.Annotations[v1alpha3.ProjectAnnotationPromotion]) {
		return "", fmt.Errorf("the original transfer is no longer pending")
	}
	t.Stop = command
	t.Confirmation = value
	if dry {
		return "preview", nil
	}
	if receipt != "" {
		accepted, err := openPromotion(aead, receipt)
		if err != nil {
			return "", err
		}
		a, _ := json.Marshal(accepted)
		b, _ := json.Marshal(t)
		if string(a) != string(b) {
			return "", fmt.Errorf("the stop request changed. Read the current Project again")
		}
		return receipt, nil
	}
	return t.seal(aead)
}

type retainedObject struct {
	promotionObject
	State string `json:"state"`
}

func (m *Manager) retainedInventory(ctx context.Context, t promotionTicket) (string, error) {
	inventory := make([]retainedObject, 0, len(t.Inventory))
	for _, expected := range t.Inventory {
		obj := new(unstructured.Unstructured)
		obj.SetGroupVersionKind(schema.FromAPIVersionAndKind(expected.APIVersion, expected.Kind))
		err := m.apiReader.Get(ctx, client.ObjectKey{Namespace: expected.Namespace, Name: expected.Name}, obj)
		item := retainedObject{promotionObject: expected, State: "Missing"}
		switch {
		case apierrors.IsNotFound(err):
		case err != nil:
			return "", fmt.Errorf("read retained %s %q: %w", expected.Kind, expected.Name, err)
		default:
			item.promotionObject = transferObject(obj)
			item.State = "Present"
			if expected.UID != "" && expected.UID != string(obj.GetUID()) {
				item.State = "Replaced"
			}
			if obj.GetDeletionTimestamp() != nil {
				item.State = "Terminating"
			}
		}
		inventory = append(inventory, item)
	}
	data, err := json.Marshal(inventory)
	if err != nil {
		return "", fmt.Errorf("encode retained objects: %w", err)
	}
	return string(data), nil
}

func (m *Manager) stopTransfer(ctx context.Context, p *v1alpha3.Project, ns *corev1.Namespace, t promotionTicket) (ctrl.Result, error) {
	if t.Stop == "" || t.Confirmation == "" || t.Confirmation != p.Annotations[t.Stop] {
		return ctrl.Result{}, fmt.Errorf("missing confirmation for the current transfer")
	}
	marker := t.OriginalMarker
	if marker == "" {
		marker = p.ReleaseMarker("namespace", string(ns.UID))
	}
	switch t.Stop {
	case v1alpha3.ProjectAnnotationAbort:
		// Never call Helm or write to the listed objects. In particular, a
		// failed install may have created only a prefix of the desired resources.
		pl, nl := linkLabels(p, ns)
		if err := checkPolicySelectors(ctx, m.apiReader, p, ns, pl, nl); err != nil {
			return m.modeBlocked(ctx, p, v1alpha3.ProjectReasonAccessChange, err.Error())
		}
		inventory, err := m.retainedInventory(ctx, t)
		if err != nil {
			return ctrl.Result{}, err
		}
		p.Annotations[v1alpha3.ProjectAnnotationRetained] = inventory
		marker = p.ReleaseMarker("aborted", string(ns.UID))
	case v1alpha3.ProjectAnnotationCancel:
		if promotionSelection(p.Annotations[v1alpha3.ProjectAnnotationPromotion]) != p.Annotations[v1alpha3.ProjectAnnotationPromotion] || ns.Labels[v1alpha3.LabelManagedThroughNamespace] != "true" {
			return ctrl.Result{}, fmt.Errorf("application already started")
		}
	default:
		return ctrl.Result{}, fmt.Errorf("unknown stop operation")
	}
	current := new(corev1.Namespace)
	if err := m.apiReader.Get(ctx, client.ObjectKey{Name: p.Name}, current); err != nil {
		return ctrl.Result{}, err
	}
	if current.ResourceVersion != ns.ResourceVersion || current.UID != ns.UID || !current.DeletionTimestamp.IsZero() {
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}
	p.Spec = v1alpha3.ProjectSpec{}
	nsmanager.SetNamespaceMode(p)
	p.Labels, _ = linkLabels(p, ns)
	p.Annotations[v1alpha3.ProjectAnnotationReleased] = marker
	for _, key := range []string{v1alpha3.ProjectAnnotationCancel, v1alpha3.ProjectAnnotationAbort, v1alpha3.ProjectAnnotationPromotion, v1alpha3.ProjectAnnotationPromotionReceipt, v1alpha3.ProjectAnnotationAcceptance} {
		delete(p.Annotations, key)
	}
	if err := m.client.Update(ctx, p); err != nil {
		return ctrl.Result{}, fmt.Errorf("record direct namespace management: %w", err)
	}
	return ctrl.Result{RequeueAfter: time.Second}, nil
}
