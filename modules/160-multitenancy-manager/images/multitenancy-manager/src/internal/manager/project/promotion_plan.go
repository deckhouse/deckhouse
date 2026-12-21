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
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	authentication "k8s.io/api/authentication/v1"
	authorization "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"controller/apis/deckhouse.io/v1alpha2"
	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/helm"
	nsmanager "controller/internal/manager/namespace"
)

// Keep API versions and resource versions opaque. A name, a digest of the
// template or an object count cannot authorize an adoption by themselves.
type promotionObject struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Namespace  string `json:"namespace"`
	Name       string `json:"name"`
	UID        string `json:"uid"`
	Version    string `json:"resourceVersion"`
}

type promotionPlan struct {
	Project   string            `json:"projectUID"`
	Namespace string            `json:"namespaceUID"`
	Version   string            `json:"resourceVersion"`
	Selection string            `json:"selection"`
	Objects   []promotionObject `json:"objects"`
}

type promotionTicket struct {
	Stop           string                  `json:"stop"`
	Confirmation   string                  `json:"confirmation"`
	OriginalMarker string                  `json:"originalMarker"`
	Plan           promotionPlan           `json:"plan"`
	Actor          authentication.UserInfo `json:"actor"`
	Version        string                  `json:"version"`
	Target         v1alpha3.ProjectSpec    `json:"target"`
	Render         string                  `json:"render"`
	Inventory      []promotionObject       `json:"inventory"`
}

func (plan promotionPlan) consent(value string, dry bool) (string, error) {
	raw, err := json.Marshal(plan)
	if err != nil {
		return "", fmt.Errorf("encode the transfer plan: %w", err)
	}
	if value != "" && (len(plan.Objects) == 0 || value != string(raw)) {
		return "", fmt.Errorf("the accepted objects or transfer inputs changed. Repeat the server dry-run and review the complete list")
	}
	if len(plan.Objects) > 0 && !dry && value == "" {
		return "", fmt.Errorf("existing resources require consent. Review the promotion-plan from a server dry-run and submit its entire value as accept-existing")
	}
	return string(raw), nil
}

func transferObject(o *unstructured.Unstructured) promotionObject {
	return promotionObject{o.GetAPIVersion(), o.GetKind(), o.GetNamespace(), o.GetName(), string(o.GetUID()), o.GetResourceVersion()}
}

// Encrypt the authenticated identity (including groups and extra attributes)
// before persisting it. Re-read permissions with SAR at the commit point.
func ticketCipher(ctx context.Context, reader client.Reader) (cipher.AEAD, error) {
	key, err := returnKey(ctx, reader)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("initialize the transfer key: %w", err)
	}
	return cipher.NewGCMWithRandomNonce(block)
}

const ticketScope = "projects.deckhouse.io/promotion-receipt/v1"

func (t *promotionTicket) seal(aead cipher.AEAD) (string, error) {
	raw, err := json.Marshal(t)
	if err != nil {
		return "", fmt.Errorf("encode transfer receipt: %w", err)
	}
	return base64.RawStdEncoding.EncodeToString(aead.Seal(nil, nil, raw, []byte(ticketScope))), nil
}

func openPromotion(aead cipher.AEAD, value string) (promotionTicket, error) {
	var t promotionTicket
	data, err := base64.RawStdEncoding.DecodeString(value)
	if err != nil {
		return t, fmt.Errorf("invalid transfer receipt")
	}
	raw, err := aead.Open(nil, nil, data, []byte(ticketScope))
	if err != nil || json.Unmarshal(raw, &t) != nil || t.Actor.Username == "" || t.Plan.Version == "" {
		return t, fmt.Errorf("cannot verify the admitted transfer")
	}
	return t, nil
}

func (t *promotionTicket) inventory(ctx context.Context, r client.Reader, rendered returnRender) error {
	t.Render = fmt.Sprintf("%x", sha256.Sum256([]byte(rendered.raw)))
	t.Plan.Objects = []promotionObject{}
	for _, key := range slices.Sorted(maps.Keys(rendered.children)) {
		want := rendered.children[key]
		obj := new(unstructured.Unstructured)
		obj.SetGroupVersionKind(want.GroupVersionKind())
		err := r.Get(ctx, client.ObjectKeyFromObject(want), obj)
		if apierrors.IsNotFound(err) {
			t.Inventory = append(t.Inventory, transferObject(want))
			continue
		}
		if err != nil {
			return fmt.Errorf("check %s before transferring control: %w", key, err)
		}
		if err := matchTransferObject(want, obj); err != nil {
			return err
		}
		if !freeChild(obj) || obj.GetUID() == "" || obj.GetResourceVersion() == "" {
			return fmt.Errorf("%s has conflicting ownership or missing identity", key)
		}
		t.Plan.Objects = append(t.Plan.Objects, transferObject(obj))
		t.Inventory = append(t.Inventory, transferObject(obj))
	}
	return nil
}

// PromotionProof returns the exact preview, or an authenticated receipt
// bound to the selection, actor and original resourceVersion for a real write.
func PromotionProof(ctx context.Context, r client.Reader, h *helm.Client, p *v1alpha3.Project, ns *corev1.Namespace, tpl *v1alpha2.ProjectTemplate, actor authentication.UserInfo, version string, dry bool, receipt, originalMarker string) (string, error) {
	if tpl.Spec.HasManifests() {
		return "", fmt.Errorf("choose a template without spec.manifests: the project cannot verify independent resource ownership")
	}
	rendered, err := renderTransfer(h, p, ns, tpl)
	if err != nil {
		return "", err
	}
	t := promotionTicket{OriginalMarker: originalMarker, Actor: actor, Version: version, Target: p.Spec, Plan: promotionPlan{Project: string(p.UID), Namespace: string(ns.UID), Version: p.ResourceVersion, Selection: p.Annotations[v1alpha3.ProjectAnnotationPromotion]}}
	if err := t.inventory(ctx, r, rendered); err != nil {
		return "", err
	}
	preview, err := t.Plan.consent(p.Annotations[v1alpha3.ProjectAnnotationAcceptance], dry)
	if err != nil || dry {
		return preview, err
	}
	if p.ResourceVersion == "" || p.UID == "" || ns.UID == "" {
		return "", fmt.Errorf("confirm the current Project and Namespace identities")
	}
	aead, err := ticketCipher(ctx, r)
	if err != nil {
		return "", err
	}
	if receipt != "" {
		accepted, err := openPromotion(aead, receipt)
		if err != nil {
			return "", err
		}
		before, _ := json.Marshal(accepted)
		now, _ := json.Marshal(t)
		if string(before) != string(now) {
			return "", fmt.Errorf("the confirmed transfer changed. Review the current plan")
		}
		return receipt, nil
	}
	return t.seal(aead)
}

// CheckTransferRights is shared by admission and the last controller check.
func CheckTransferRights(ctx context.Context, w client.Writer, user authentication.UserInfo, version, name string, returning bool) error {
	extra := make(map[string]authorization.ExtraValue, len(user.Extra))
	for k, values := range user.Extra {
		extra[k] = authorization.ExtraValue(values)
	}
	actions := []authorization.ResourceAttributes{
		{Group: v1alpha3.SchemeGroupVersion.Group, Version: version, Resource: "projects", Verb: "create"},
		{Version: "v1", Resource: "namespaces", Name: name, Namespace: name, Verb: "update"},
		{Version: "v1", Resource: "namespaces", Name: name, Namespace: name, Verb: "delete"},
	}
	if returning {
		actions = append([]authorization.ResourceAttributes{{Group: v1alpha3.SchemeGroupVersion.Group, Version: version, Resource: "projects", Subresource: "returntonamespace", Name: name, Verb: "update"}}, actions...)
	}
	for _, action := range actions {
		target := action.Resource
		if action.Subresource != "" {
			target += "/" + action.Subresource
		}
		review := &authorization.SubjectAccessReview{Spec: authorization.SubjectAccessReviewSpec{User: user.Username, UID: user.UID, Groups: user.Groups, Extra: extra, ResourceAttributes: &action}}
		if err := w.Create(ctx, review); err != nil {
			return fmt.Errorf("cannot check %s on %s. Retry when authorization is available: %w", action.Verb, target, err)
		}
		if !review.Status.Allowed || review.Status.Denied || review.Status.EvaluationError != "" {
			return fmt.Errorf("switching management for %q requires %s on %s. Ask a platform administrator to perform the switch", name, action.Verb, target)
		}
	}
	return nil
}

func promotionSelection(record string) string {
	if selection, closing := strings.CutPrefix(record, nsmanager.ClosingPromotion); closing {
		return selection
	}
	return strings.TrimPrefix(record, nsmanager.CommittedPromotion)
}

func (m *Manager) admittedPromotion(ctx context.Context, p *v1alpha3.Project, ns *corev1.Namespace) (promotionTicket, error) {
	return m.verifiedPromotion(ctx, p, string(ns.UID))
}

func (m *Manager) verifiedPromotion(ctx context.Context, p *v1alpha3.Project, uid string) (promotionTicket, error) {
	key, err := ticketCipher(ctx, m.apiReader)
	if err != nil {
		return promotionTicket{}, err
	}
	t, err := openPromotion(key, p.Annotations[v1alpha3.ProjectAnnotationPromotionReceipt])
	if err != nil {
		return promotionTicket{}, err
	}
	if !equality.Semantic.DeepEqual(t.Target, p.Spec) || t.Plan.Project != string(p.UID) || t.Plan.Namespace != uid || t.Plan.Selection != promotionSelection(p.Annotations[v1alpha3.ProjectAnnotationPromotion]) || !p.RecognizesNamespaceMode() {
		return promotionTicket{}, fmt.Errorf("the confirmation belongs to a different pair or selection")
	}
	if _, err := t.Plan.consent(p.Annotations[v1alpha3.ProjectAnnotationAcceptance], false); err != nil {
		return promotionTicket{}, err
	}
	return t, nil
}

func (m *Manager) recheckPromotion(ctx context.Context, p *v1alpha3.Project, ns *corev1.Namespace, tpl *v1alpha2.ProjectTemplate, t promotionTicket, applying bool) error {
	if ns.UID == "" || string(ns.UID) != t.Plan.Namespace || !ns.DeletionTimestamp.IsZero() || ns.Labels[v1alpha3.ResourceLabelProject] != p.Name {
		return fmt.Errorf("check the identity and ownership of the main namespace")
	}
	if err := nsmanager.CheckPromotionOwnership(ns); err != nil {
		return err
	}
	auto := strings.HasPrefix(t.Plan.Selection, "auto/")
	if !tpl.DeletionTimestamp.IsZero() || t.Plan.Selection != nsmanager.PromotionRecord(p, ns, tpl, p.Spec, auto) {
		return fmt.Errorf("the selected template or namespace inputs changed")
	}
	rendered, err := renderTransfer(m.helmClient, p, ns, tpl)
	if err != nil {
		return err
	}
	if t.Render != fmt.Sprintf("%x", sha256.Sum256([]byte(rendered.raw))) {
		return fmt.Errorf("the rendered resources changed")
	}
	if err := CheckTransferRights(ctx, m.client, t.Actor, t.Version, p.Name, false); err != nil {
		return err
	}
	live, err := readReconciledProject(ctx, m.apiReader, p)
	if err != nil {
		return err
	}
	if t.Stop != "" || live.ResourceVersion != p.ResourceVersion || live.Annotations[v1alpha3.ProjectAnnotationAbort] != "" || live.Annotations[v1alpha3.ProjectAnnotationCancel] != "" {
		return errProjectEnded
	}
	if !applying {
		var now promotionTicket
		if err := now.inventory(ctx, m.apiReader, rendered); err != nil {
			return err
		}
		if !slices.Equal(now.Inventory, t.Inventory) {
			return fmt.Errorf("the resource inventory changed. Request a new promotion-plan")
		}
		return nil
	}
	// Retry only previously approved identities. Each claim changes metadata
	// on the exact object read, guarded by both UID and resourceVersion.
	var claims []*unstructured.Unstructured
	for _, id := range t.Inventory {
		want := rendered.children[id.APIVersion+"/"+id.Kind+"/"+id.Name]
		if want == nil {
			return fmt.Errorf("the confirmed object %s disappeared from the template", id.Name)
		}
		obj := new(unstructured.Unstructured)
		obj.SetGroupVersionKind(want.GroupVersionKind())
		err := m.apiReader.Get(ctx, client.ObjectKeyFromObject(want), obj)
		if apierrors.IsNotFound(err) && id.UID == "" {
			continue
		}
		if err != nil {
			return fmt.Errorf("verify %s: %w", id.Name, err)
		}
		if id.UID != "" && id.UID != string(obj.GetUID()) {
			return fmt.Errorf("the approved %s has a new UID", id.Name)
		}
		if err := matchTransferObject(want, obj); err != nil {
			return err
		}
		if ownedChild(p, obj) && obj.GetAnnotations()[helm.ResourcePolicy] == "" {
			continue
		}
		if !freeChild(obj) || id.UID == "" || id.Version != obj.GetResourceVersion() {
			return fmt.Errorf("unconfirmed owner or version of %s", id.Name)
		}
		claims = append(claims, obj)
	}
	for _, obj := range claims {
		labels, a := obj.GetLabels(), obj.GetAnnotations()
		if labels == nil {
			labels = map[string]string{}
		}
		if a == nil {
			a = map[string]string{}
		}
		labels[helm.ResourceLabelManagedBy] = helm.ManagedByHelm
		labels[v1alpha3.ResourceLabelHeritage] = v1alpha3.ResourceHeritageMultitenancy
		labels[v1alpha3.ResourceLabelProject] = p.Name
		labels[v1alpha3.ResourceLabelTemplate] = p.Spec.ProjectTemplateName
		a[helm.ResourceAnnotationReleaseName] = helm.ReleaseName(p.Name)
		a[helm.ResourceAnnotationReleaseNamespace] = ""
		obj.SetLabels(labels)
		obj.SetAnnotations(a)
		if err := m.client.Update(ctx, obj); err != nil {
			return fmt.Errorf("claim the approved %s %q: %w", obj.GetKind(), obj.GetName(), err)
		}
	}
	return nil
}
