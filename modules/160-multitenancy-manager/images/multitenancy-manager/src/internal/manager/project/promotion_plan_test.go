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
	"testing"

	"github.com/stretchr/testify/require"
	authorization "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"controller/apis/deckhouse.io/v1alpha3"
	nsmanager "controller/internal/manager/namespace"
)

func TestPromotionConsentBindsEntireSnapshot(t *testing.T) {
	plan := promotionPlan{Project: "p", Namespace: "ns", Version: "project/version", Selection: "auto/selection", Objects: []promotionObject{
		{APIVersion: "networking.k8s.io/v1", Kind: "NetworkPolicy", Namespace: "team", Name: "isolated", UID: "np", Version: "opaque/revision"},
		{APIVersion: "v1", Kind: "LimitRange", Namespace: "team", Name: "limit", UID: "lr", Version: "another"},
	}}
	preview, err := plan.consent("", true)
	require.NoError(t, err)
	_, err = plan.consent("", false)
	require.Error(t, err)
	_, err = plan.consent(preview, false)
	require.NoError(t, err)
	for _, change := range []func(*promotionPlan){
		func(p *promotionPlan) { p.Project = "different" },
		func(p *promotionPlan) { p.Namespace = "different" },
		func(p *promotionPlan) { p.Selection = "manual/selection" },
		func(p *promotionPlan) { p.Version = "new" },
		func(p *promotionPlan) { p.Objects = p.Objects[:1] },
		func(p *promotionPlan) { p.Objects[1].UID = "replacement" },
		func(p *promotionPlan) { p.Objects[0].Version = "changed" },
	} {
		var updated promotionPlan
		require.NoError(t, json.Unmarshal([]byte(preview), &updated))
		change(&updated)
		_, err = updated.consent(preview, false)
		require.Error(t, err)
	}
	plan.Objects = nil
	_, err = plan.consent("", false)
	require.NoError(t, err)
	_, err = plan.consent(preview, false)
	require.Error(t, err)
}

func TestPromotionBoundaries(t *testing.T) {
	for _, variant := range []string{"cancel", "abort", "revoke", "delete before commit", "wrong receipt"} {
		t.Run(variant, func(t *testing.T) {
			ctx := t.Context()
			p, ns, tpl := modeObjects()
			p.Generation++
			p.Spec.ManagementMode = v1alpha3.ManagementModeProject
			p.Finalizers = []string{v1alpha3.ProjectFinalizer}
			p.Annotations[v1alpha3.ProjectAnnotationPromotion] = nsmanager.PromotionRecord(p, ns, tpl, p.Spec, false)
			if variant == "abort" {
				p.Annotations[v1alpha3.ProjectAnnotationPromotion] = nsmanager.CommittedPromotion + p.Annotations[v1alpha3.ProjectAnnotationPromotion]
				p.Status.State = v1alpha3.ProjectStateError
				p.Status.ObservedGeneration = p.Generation
				v1alpha3.SetConditionWithReason(&p.Status.Conditions, v1alpha3.ProjectConditionManagementModeReady, corev1.ConditionFalse, v1alpha3.ProjectReasonApplyFailed, "partial")
				delete(ns.Labels, v1alpha3.LabelManagedThroughNamespace)
			}
			m, c, applies := adoptedProjectManager(t, "unexpected", p, ns, tpl)
			h := &fakeHelmClient{noRelease: true}
			m.helmClient = h
			c = withPromotionReceipt(t, m, c, p, ns, tpl)
			current := storedProject(t, c)
			switch variant {
			case "delete before commit":
				require.NoError(t, c.Delete(ctx, ns))
				_, err := m.Handle(ctx, current)
				require.NoError(t, err)
				terminating := storedProject(t, c)
				require.NotNil(t, terminating.DeletionTimestamp)
				_, err = m.Delete(ctx, terminating)
				require.NoError(t, err)
				require.True(t, apierrors.IsNotFound(c.Get(ctx, client.ObjectKeyFromObject(p), new(v1alpha3.Project))))
			case "revoke", "wrong receipt":
				if variant == "revoke" {
					m.client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
						if review, ok := obj.(*authorization.SubjectAccessReview); ok {
							review.Status.Allowed = review.Spec.ResourceAttributes.Verb != "delete"
							return nil
						}
						return cl.Create(ctx, obj, opts...)
					}})
				} else {
					current.Annotations[v1alpha3.ProjectAnnotationPromotionReceipt] = "invalid"
					require.NoError(t, c.Update(ctx, current))
				}
				_, err := m.Handle(ctx, current)
				require.NoError(t, err)
				require.Equal(t, v1alpha3.ProjectStateError, storedProject(t, c).Status.State)
				require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(ns), ns))
				require.Equal(t, "true", ns.Labels[v1alpha3.LabelManagedThroughNamespace])
			default:
				command, other := v1alpha3.ProjectAnnotationCancel, v1alpha3.ProjectAnnotationAbort
				if variant == "abort" {
					command, other = other, command
				}
				token := string(p.UID) + "/" + string(ns.UID) + "/" + current.ResourceVersion
				_, err := StopPromotion(ctx, c, current, other, token, "", false)
				require.Error(t, err)
				_, err = StopPromotion(ctx, c, current, command, token+"old", "", false)
				require.Error(t, err)
				receipt, err := StopPromotion(ctx, c, current, command, token, "", false)
				require.NoError(t, err)
				_, err = StopPromotion(ctx, c, current, command, token, receipt, false)
				require.NoError(t, err)
				before := current.DeepCopy()
				current.Annotations[command] = token
				current.Annotations[v1alpha3.ProjectAnnotationPromotionReceipt] = receipt
				require.NoError(t, c.Update(ctx, current))
				_, err = m.Handle(ctx, before)
				require.NoError(t, err)
				require.Equal(t, current.ResourceVersion, storedProject(t, c).ResourceVersion)
				_, err = m.Handle(ctx, current)
				require.NoError(t, err)
				after := storedProject(t, c)
				require.Equal(t, v1alpha3.ManagementModeNamespace, after.Spec.ManagementMode)
				require.NotContains(t, after.Annotations, command)
				require.NotContains(t, after.Annotations, v1alpha3.ProjectAnnotationPromotionReceipt)
				require.Equal(t, p.UID, after.UID)
			}
			require.Empty(t, *applies)
			require.Zero(t, h.upgradeCalls)
			require.Zero(t, h.deleteCalls)
		})
	}
}
