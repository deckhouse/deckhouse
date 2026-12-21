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
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/release"
	admission "k8s.io/api/admissionregistration/v1"
	auth "k8s.io/api/authentication/v1"
	authorization "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	grants "controller/api/v1alpha2"
	"controller/apis/deckhouse.io/v1alpha2"
	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/helm"
	nsmanager "controller/internal/manager/namespace"
)

func TestNamespaceLinkFailure(t *testing.T) {
	t.Run("missing API reader", func(t *testing.T) {
		p, ns, _ := modeObjects()
		m, c, _ := adoptedProjectManager(t, "unexpected", p, ns)
		m.apiReader = nil
		before := storedProject(t, c)
		_, err := m.Handle(t.Context(), before.DeepCopy())
		require.ErrorContains(t, err, "without a direct API reader")
		require.Equal(t, before, storedProject(t, c))
	})

	for _, tc := range []struct {
		name   string
		err    error
		report bool
	}{
		{"invalid", &apierrors.StatusError{ErrStatus: metav1.Status{Reason: metav1.StatusReasonInvalid, Code: 422}}, true},
		{"forbidden", apierrors.NewForbidden(corev1.Resource("namespaces"), "proj", errors.New("denied")), true},
		{"unavailable", apierrors.NewServiceUnavailable("retry"), false},
		{"busy", apierrors.NewTooManyRequests("retry", 0), false},
		{"network", &net.OpError{Op: "write", Net: "tcp", Err: net.ErrClosed}, false},
		{"deadline", context.DeadlineExceeded, false},
		{"server timeout", apierrors.NewServerTimeout(corev1.Resource("namespaces"), "update", 1), false},
		{"legacy", apierrors.NewForbidden(corev1.Resource("namespaces"), "proj", errors.New("denied")), false},
		{"linked", apierrors.NewForbidden(corev1.Resource("namespaces"), "proj", errors.New("denied")), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			p, ns, _ := modeObjects()
			if tc.name != "linked" {
				delete(ns.Labels, v1alpha3.ResourceLabelProject)
			}
			m, c, _ := adoptedProjectManager(t, "unexpected", p, ns)
			if tc.name != "legacy" {
				registered := storedProject(t, c)
				registered.Spec = v1alpha3.ProjectSpec{}
				require.NoError(t, nsmanager.CompleteRegistration(ctx, c, c, registered))
			}
			start := storedProject(t, c)
			writes := 0
			m.client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
				Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
					if _, ok := obj.(*corev1.Namespace); ok {
						return tc.err
					}
					return cl.Update(ctx, obj, opts...)
				},
				SubResourceUpdate: func(ctx context.Context, cl client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
					if sub == "status" {
						writes++
					}
					return cl.SubResource(sub).Update(ctx, obj, opts...)
				},
			})
			for range 3 {
				result, err := m.Handle(ctx, storedProject(t, c))
				require.ErrorIs(t, err, tc.err)
				require.Zero(t, result)
			}
			got := storedProject(t, c)
			if !tc.report {
				require.Zero(t, writes)
				require.Equal(t, start.Status, got.Status)
				return
			}
			require.Equal(t, 1, writes)
			require.Equal(t, v1alpha3.ProjectStateError, got.Status.State)
			cond := conditionByType(got, v1alpha3.ProjectConditionManagementModeReady)
			require.NotNil(t, cond)
			require.Equal(t, corev1.ConditionFalse, cond.Status)
			require.Equal(t, v1alpha3.ProjectReasonApplyFailed, cond.Reason)
			m.client = c
			_, err := m.Handle(ctx, got)
			require.NoError(t, err)
			ready := storedProject(t, c)
			require.Equal(t, start.UID, ready.UID)
			require.Equal(t, string(ns.UID), ready.Status.NamespaceUID)
			require.Equal(t, v1alpha3.ProjectStateDeployed, ready.Status.State)
			require.True(t, ready.IsConditionTrue(v1alpha3.ProjectConditionManagementModeReady))
		})
	}
}

// A successful concurrent link or a new owner invalidates the refusal.
// A status conflict must restart from the pair, never just retry the PUT.
func TestNamespaceLinkFailureRechecksIdentity(t *testing.T) {
	for _, step := range []string{"linked", "other owner", "status conflict"} {
		t.Run(step, func(t *testing.T) {
			ctx := t.Context()
			p, ns, _ := modeObjects()
			delete(ns.Labels, v1alpha3.ResourceLabelProject)
			m, c, _ := adoptedProjectManager(t, "unexpected", p, ns)
			initial := storedProject(t, c)
			initial.Spec = v1alpha3.ProjectSpec{}
			require.NoError(t, nsmanager.CompleteRegistration(ctx, c, c, initial))
			registered := storedProject(t, c)
			setOwner := func(name string) {
				live := new(corev1.Namespace)
				require.NoError(t, c.Get(ctx, client.ObjectKey{Name: ns.Name}, live))
				if live.Labels == nil {
					live.Labels = map[string]string{}
				}
				live.Labels[v1alpha3.ResourceLabelProject] = name
				require.NoError(t, c.Update(ctx, live))
			}
			denied := apierrors.NewForbidden(corev1.Resource("namespaces"), ns.Name, errors.New("denied"))
			attempts := 0
			m.client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
				Update: func(_ context.Context, _ client.WithWatch, obj client.Object, _ ...client.UpdateOption) error {
					require.IsType(t, ns, obj)
					switch step {
					case "linked":
						setOwner(p.Name)
					case "other owner":
						setOwner("other")
					}
					return denied
				},
				SubResourceUpdate: func(q context.Context, cl client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
					require.Equal(t, "status conflict", step)
					attempts++
					require.Equal(t, 1, attempts)
					setOwner(p.Name)
					live := storedProject(t, c)
					live.Annotations["example.org/concurrent"] = "preserved"
					require.NoError(t, c.Update(ctx, live))
					err := cl.SubResource(sub).Update(q, obj, opts...)
					require.True(t, apierrors.IsConflict(err))
					return err
				},
			})
			_, err := m.Handle(ctx, registered.DeepCopy())
			require.ErrorIs(t, err, denied)
			after := storedProject(t, c)
			require.Equal(t, registered.Status, after.Status)
			if step == "status conflict" {
				require.Equal(t, 1, attempts)
				require.Equal(t, "preserved", after.Annotations["example.org/concurrent"])
			}
			m.client = c
			_, err = m.Handle(ctx, after)
			require.NoError(t, err)
			current := storedProject(t, c)
			if step == "other owner" {
				cond := conditionByType(current, v1alpha3.ProjectConditionManagementModeReady)
				require.NotNil(t, cond)
				require.Equal(t, v1alpha3.ProjectReasonIdentityConflict, cond.Reason)
				return
			}
			require.Equal(t, v1alpha3.ProjectStateDeployed, current.Status.State)
		})
	}
}

func TestNamespaceManagementDoesNotRender(t *testing.T) {
	for _, form := range []string{"new", "self", "absent", "extra", "ahead"} {
		t.Run(form, func(t *testing.T) {
			p, ns, _ := modeObjects()
			p.Generation = 33
			p.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration] = "33"
			if form == "ahead" {
				p.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration] = "34"
			}
			if form == "new" {
				p.Spec = v1alpha3.ProjectSpec{}
				require.NoError(t, json.Unmarshal([]byte(`{"managementMode":"Namespace"}`), &p.Spec))
				delete(p.Annotations, v1alpha3.ProjectAnnotationAdoptedGeneration)
			} else if form != "absent" {
				p.Status.Resources = map[string]map[string]v1alpha3.ResourceKind{"v1": {"Namespace": {Installed: true, Names: []string{p.Name}}}}
				if form == "extra" {
					p.Status.Resources["v1"]["Service"] = v1alpha3.ResourceKind{Installed: true, Names: []string{"work"}}
				}
			}
			m, c, applies := adoptedProjectManager(t, "unexpected", p, ns)
			h := &fakeHelmClient{noRelease: true}
			m.helmClient = h
			for range 3 {
				_, err := m.Handle(t.Context(), storedProject(t, c))
				require.NoError(t, err)
			}
			got := storedProject(t, c)
			require.Empty(t, *applies)
			require.Zero(t, h.upgradeCalls)
			require.Zero(t, h.deleteCalls)
			if form == "ahead" {
				require.Equal(t, "Error", got.Status.State)
				require.Equal(t, p.Spec, got.Spec)
				require.Equal(t, p.Annotations, got.Annotations)
				for _, cond := range got.Status.Conditions {
					if cond.Type == v1alpha3.ProjectConditionManagementModeReady {
						require.Equal(t, v1alpha3.ProjectReasonIdentityConflict, cond.Reason)
						return
					}
				}
				t.Fatal("missing identity conflict condition")
			}
			if form == "extra" {
				require.Equal(t, "Error", got.Status.State)
				require.Equal(t, p.Spec, got.Spec)
				require.Equal(t, p.Status.Resources, got.Status.Resources)
				return
			}
			data, err := json.Marshal(got.Spec)
			require.NoError(t, err)
			require.JSONEq(t, `{"managementMode":"Namespace"}`, string(data))
			require.Equal(t, "Deployed", got.Status.State)
			require.True(t, got.IsConditionTrue("ManagementModeReady"))
			require.Equal(t, got.Generation, got.Status.ObservedGeneration)
			require.Equal(t, []v1alpha3.NamespaceStatus{{Name: p.Name, Kind: "Main"}}, got.Status.Namespaces)
			require.Empty(t, got.Status.Resources)
			live := new(corev1.Namespace)
			require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(ns), live))
			require.Equal(t, ns.UID, live.UID)
			require.Equal(t, "restricted", live.Labels["security.deckhouse.io/pod-policy"])
			require.NotContains(t, live.Labels, v1alpha3.ResourceLabelTemplate)
			require.NotContains(t, live.Labels, v1alpha3.ResourceLabelProjectNamespace)
			require.Equal(t, p.Name, live.Labels[v1alpha3.ResourceLabelProject])
			_, err = m.Handle(t.Context(), got.DeepCopy())
			require.NoError(t, err)
			require.Equal(t, got.ResourceVersion, storedProject(t, c).ResourceVersion)
		})
	}
}

func withPromotionReceipt(t *testing.T, m *Manager, c client.Client, p *v1alpha3.Project, ns *corev1.Namespace, tpl *v1alpha2.ProjectTemplate) client.Client {
	t.Helper()
	require.NoError(t, admission.AddToScheme(c.Scheme()))
	require.NoError(t, authorization.AddToScheme(c.Scheme()))
	cfg := &admission.ValidatingWebhookConfiguration{ObjectMeta: metav1.ObjectMeta{Name: "d8-multitenancy-manager-webhook"}, Webhooks: []admission.ValidatingWebhook{{Name: "project-return.multitenancy-webhook.deckhouse.io", FailurePolicy: ptr.To(admission.Fail), ClientConfig: admission.WebhookClientConfig{CABundle: []byte("local"), Service: &admission.ServiceReference{Namespace: returnNamespace, Name: "multitenancy-manager", Path: ptr.To(ReturnWebhookPath)}}}}}
	require.NoError(t, c.Create(t.Context(), cfg))
	require.NoError(t, ensureReturnKey(t.Context(), c, c))
	current := storedProject(t, c)
	current.Status.NamespaceUID = current.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID]
	require.NoError(t, c.Status().Update(t.Context(), current))
	current.Annotations[v1alpha3.ProjectAnnotationReleased] = current.ReleaseMarker("promoting", current.Status.NamespaceUID)
	aead, err := ticketCipher(t.Context(), c)
	require.NoError(t, err)
	ticket := promotionTicket{Actor: auth.UserInfo{Username: "operator"}, Version: "v1alpha3", Target: p.Spec, Plan: promotionPlan{Project: string(p.UID), Namespace: current.Status.NamespaceUID, Version: current.ResourceVersion, Selection: strings.TrimPrefix(p.Annotations[v1alpha3.ProjectAnnotationPromotion], nsmanager.CommittedPromotion)}}
	r, err := renderTransfer(m.helmClient, p, ns, tpl)
	require.NoError(t, err)
	require.NoError(t, ticket.inventory(t.Context(), c, r))
	current.Annotations[v1alpha3.ProjectAnnotationPromotionReceipt], err = ticket.seal(aead)
	require.NoError(t, err)
	require.NoError(t, c.Update(t.Context(), current))
	m.client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		if sar, ok := obj.(*authorization.SubjectAccessReview); ok {
			require.Equal(t, "operator", sar.Spec.User)
			sar.Status.Allowed = true
			return nil
		}
		return cl.Create(ctx, obj, opts...)
	}})
	return m.client
}

func TestExplicitTransfer(t *testing.T) {
	for _, step := range []string{"apply", "owner", "finalizer", "changed", "unrelated", "committed", "template", "replacement"} {
		t.Run(step, func(t *testing.T) {
			p, ns, tpl := modeObjects()
			p.Spec.ManagementMode = v1alpha3.ManagementModeProject
			p.Generation++
			p.Annotations[v1alpha3.ProjectAnnotationPromotion] = nsmanager.PromotionRecord(p, ns, tpl, p.Spec, false)
			switch step {
			case "owner":
				ns.OwnerReferences = []metav1.OwnerReference{{Name: "external", UID: "original"}}
			case "finalizer":
				ns.Finalizers = []string{"example.org/cleanup"}
			case "changed":
				p.Annotations[v1alpha3.ProjectAnnotationPromotion] = nsmanager.PromotionRecord(p, ns, tpl, p.Spec, true)
				ns.Labels["security.deckhouse.io/pod-policy"] = "baseline"
			case "template":
				tpl.Generation++
			case "unrelated":
				ns.Annotations = map[string]string{"owner.example/key": "other"}
			case "committed", "replacement":
				delete(ns.Labels, v1alpha3.LabelManagedThroughNamespace)
				p.Annotations[v1alpha3.ProjectAnnotationPromotion] = nsmanager.CommittedPromotion + p.Annotations[v1alpha3.ProjectAnnotationPromotion]
				if step == "replacement" {
					ns.UID = "other"
				}
			}
			m, c, applies := adoptedProjectManager(t, "unexpected", p, ns, tpl)
			h := &fakeHelmClient{noRelease: true, applyResult: helm.ReleaseOutcome{Applied: true, Namespace: renderedAdoptedNamespace()}}
			m.helmClient = h
			c = withPromotionReceipt(t, m, c, p, ns, tpl)
			_, err := m.Handle(t.Context(), storedProject(t, c))
			got := storedProject(t, c)
			if step == "replacement" {
				require.Empty(t, *applies)
				require.Zero(t, h.upgradeCalls)
				require.True(t, got.ManagedThroughNamespace())
				return
			}
			require.NoError(t, err)
			if step == "changed" || step == "template" || step == "owner" || step == "finalizer" {
				require.Equal(t, "2", got.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration])
				require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(ns), ns))
				require.Equal(t, "true", ns.Labels[v1alpha3.LabelManagedThroughNamespace])
				require.Empty(t, *applies)
				require.Zero(t, h.upgradeCalls)
				require.True(t, got.IsConditionFalse(v1alpha3.ProjectConditionManagementModeReady))
				return
			}
			require.Equal(t, "Deployed", got.Status.State, "%+v", got.Status.Conditions)
			require.False(t, got.NamespaceManaged())
			require.NotContains(t, got.Annotations, v1alpha3.ProjectAnnotationAdoptedGeneration)
			require.True(t, got.IsConditionTrue(v1alpha3.ProjectConditionManagementModeReady))
			require.Equal(t, 1, h.upgradeCalls)
			require.NotEmpty(t, *applies)
		})
	}
}

func retainedRevisions(t *testing.T, variant string) []client.Object {
	t.Helper()
	var objs []client.Object
	for n := 33; n <= 35; n++ {
		st := "superseded"
		if n == 35 {
			st = "deployed"
		}
		r := release.Release{Name: "proj", Version: n, Info: &release.Info{Status: release.Status(st)}, Chart: &chart.Chart{Metadata: &chart.Metadata{Name: "proj", Version: "0.0.1"}, Templates: []*chart.File{{Name: "templates/manifests.yaml", Data: []byte("# rendered natively by the controller; see internal/render\n")}}}}
		if n == 33 {
			switch variant {
			case "partial document":
				r.Manifest = "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: proj\n---\napiVersion: v1\nmetadata:\n  name: other\n"
			case "namespace only":
				r.Manifest = "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: proj\n"
			case "old object":
				r.Manifest = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: work\n"
			case "foreign":
				r.Chart.Metadata.Name = "other"
			case "pending":
				r.Info.Status = release.StatusPendingInstall
			case "hooks":
				r.Hooks = []*release.Hook{{Name: "work"}}
			}
		}
		raw, err := json.Marshal(r)
		require.NoError(t, err)
		ver := strconv.Itoa(n)
		sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "sh.helm.release.v1.proj.v" + ver, UID: types.UID("rev" + ver), Namespace: helm.ReleaseStorageNamespace, CreationTimestamp: metav1.Now(), Labels: map[string]string{"owner": "helm", "name": "proj", "status": st, "version": ver, "hashsum": strings.Repeat("a", 32)}}, Type: "helm.sh/release.v1", Data: map[string][]byte{"release": []byte(base64.StdEncoding.EncodeToString(raw))}}
		if n == 33 && variant == "corrupt" {
			sec.Data["release"] = []byte("broken")
		}
		if n == 33 && (variant == "missing labels" || variant == "late missing labels") {
			sec.Labels = nil
		}
		objs = append(objs, sec)
	}
	return objs
}

func TestMigrateRetainedRevisions(t *testing.T) {
	for _, variant := range []string{"empty", "late missing labels", "old object", "foreign", "corrupt", "pending", "hooks", "missing labels", "replaced", "appended", "partial document"} {
		t.Run(variant, func(t *testing.T) {
			ctx := t.Context()
			p, ns, _ := modeObjects()
			p.Generation = 33
			p.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration] = "33"
			p.CreationTimestamp = metav1.NewTime(time.Now().Add(-time.Hour))
			ns.CreationTimestamp = p.CreationTimestamp
			objs := []client.Object{p, ns}
			objs = append(objs, retainedRevisions(t, variant)...)
			m, c, _ := adoptedProjectManager(t, "unexpected", objs...)
			if variant == "late missing labels" {
				sec := objs[2].(*corev1.Secret)
				require.NoError(t, c.Delete(ctx, sec))
				_, err := m.inspectHistory(ctx, p, ns)
				require.NoError(t, err)
				sec.ResourceVersion = ""
				require.NoError(t, c.Create(ctx, sec))
			}
			if variant == "appended" {
				once := true
				m.client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
					if err := c.SubResource(sub).Update(ctx, obj, opts...); err != nil {
						return err
					}
					if once && obj.(*v1alpha3.Project).Status.NamespaceModeMigration != nil {
						once = false
						extra := objs[4].DeepCopyObject().(*corev1.Secret)
						extra.ResourceVersion = ""
						extra.Name = "sh.helm.release.v1.proj.v36"
						extra.UID = "new"
						extra.Labels["version"] = "36"
						require.NoError(t, c.Create(ctx, extra))
					}
					return nil
				}})
			}
			if variant == "replaced" {
				m.client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
					if obj.GetName() == "sh.helm.release.v1.proj.v33" {
						other := objs[3].DeepCopyObject().(*corev1.Secret)
						require.NoError(t, c.Delete(ctx, other))
						other.ResourceVersion = ""
						other.UID = "replacement"
						require.NoError(t, c.Create(ctx, other))
					}
					return c.Delete(ctx, obj, opts...)
				}})
			}
			for range 3 {
				_, err := m.Handle(ctx, storedProject(t, c))
				require.NoError(t, err)
			}
			p = storedProject(t, c)
			var list corev1.SecretList
			require.NoError(t, c.List(ctx, &list))
			if variant == "empty" {
				require.Empty(t, list.Items)
				require.Equal(t, "Namespace", p.Spec.ManagementMode)
				require.Equal(t, "Deployed", p.Status.State)
				return
			}
			require.Equal(t, "Error", p.Status.State)
			require.Empty(t, p.Spec.ManagementMode)
			reason := "ReleaseOwnershipUnknown"
			if variant == "hooks" || variant == "old object" {
				reason = "ReleaseResourcesPresent"
			}
			require.Equal(t, reason, conditionByType(p, v1alpha3.ProjectConditionManagementModeReady).Reason)
			if variant == "replaced" {
				require.Len(t, list.Items, 2)
			} else if variant == "appended" {
				require.Len(t, list.Items, 4)
			} else {
				require.Len(t, list.Items, 3)
			}
		})
	}
}

func TestTransferRefusesUnrelatedRelease(t *testing.T) {
	p, ns, tpl := modeObjects()
	p.Status.NamespaceUID = string(ns.UID)
	p.Spec.ManagementMode = v1alpha3.ManagementModeProject
	p.Annotations[v1alpha3.ProjectAnnotationPromotion] = nsmanager.PromotionRecord(p, ns, tpl, p.Spec, false)
	old := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "sh.helm.release.v1.proj.v4", Namespace: helm.ReleaseStorageNamespace, UID: "older", Labels: map[string]string{"name": "proj", "owner": "helm"}}}
	m, c, applies := adoptedProjectManager(t, "unexpected", p, ns, tpl, old)
	h := &fakeHelmClient{noRelease: true, applyResult: helm.ReleaseOutcome{Applied: true, Namespace: renderedAdoptedNamespace()}}
	m.helmClient = h
	_, err := m.Handle(t.Context(), storedProject(t, c))
	require.NoError(t, err)
	require.Zero(t, h.upgradeCalls)
	require.Empty(t, *applies)
	require.Equal(t, "Error", storedProject(t, c).Status.State)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(ns), ns))
	require.Equal(t, "true", ns.Labels[v1alpha3.LabelManagedThroughNamespace])
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(old), old))
}

func TestTransferAnnotationCannotAuthorizeNamespaceDeletion(t *testing.T) {
	p, _, _ := modeObjects()
	delete(p.Labels, v1alpha3.LabelManagedThroughNamespace)
	delete(p.Annotations, v1alpha3.ProjectAnnotationAdoptedGeneration)
	p.Annotations[v1alpha3.ProjectAnnotationPromotion] = "unrelated"
	_, c, _ := adoptedProjectManager(t, "unexpected", p)
	_, err := nsmanager.ReadManagedNamespace(t.Context(), c, c, storedProject(t, c))
	require.NoError(t, err)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(p), p))
	require.True(t, p.DeletionTimestamp.IsZero())
}

func TestMigrationConsidersIntermediatePolicyMatches(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, grants.AddToScheme(scheme))
	require.NoError(t, netv1.AddToScheme(scheme))
	template := v1alpha3.ResourceLabelTemplate
	has := &metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{{Key: template, Operator: metav1.LabelSelectorOpExists}}}
	absent := &metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{{Key: template, Operator: metav1.LabelSelectorOpDoesNotExist}}}
	notDefault := &metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{{Key: template, Operator: metav1.LabelSelectorOpNotIn, Values: []string{"default"}}}}
	all := &metav1.LabelSelector{}
	byName := &metav1.LabelSelector{MatchLabels: map[string]string{v1alpha3.ResourceLabelProject: "proj"}}
	for _, tc := range []struct {
		name               string
		project, namespace *metav1.LabelSelector
		partial, blocked   bool
	}{
		{"lost by project", has, nil, false, true},
		{"lost by namespace", nil, has, false, true},
		{"added by namespace", all, absent, false, true},
		{"added by project", notDefault, all, false, true},
		{"transient project match", absent, has, false, true},
		{"transient namespace match", has, absent, false, true},
		{"incomplete project link", byName, nil, true, true},
		{"incomplete namespace link", nil, byName, true, true},
		{"unrelated", byName, all, false, false},
		{"unconditional", all, all, false, false},
		{"library", nil, nil, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, ns, _ := modeObjects()
			if tc.partial {
				delete(ns.Labels, v1alpha3.ResourceLabelProject)
			} else {
				p.Labels[template] = "default"
				p.Labels[v1alpha3.ResourceLabelProject] = p.Name
				ns.Labels[template] = "default"
			}
			policy := &grants.ClusterResourceGrantPolicy{ObjectMeta: metav1.ObjectMeta{Name: "check"}, Spec: grants.ClusterResourceGrantPolicySpec{ProjectSelector: tc.project, NamespaceSelector: tc.namespace}}
			m := &Manager{apiReader: fake.NewClientBuilder().WithScheme(scheme).WithObjects(policy).Build()}
			err := m.checkAccess(t.Context(), p, ns)
			if tc.blocked {
				require.ErrorContains(t, err, "check")
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestMigrationTemporaryInventoryFailure(t *testing.T) {
	p, ns, _ := modeObjects()
	m, c, _ := adoptedProjectManager(t, "unexpected", p, ns)
	m.apiReader = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{List: func(ctx context.Context, cl client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
		if _, ok := list.(*metav1.PartialObjectMetadataList); ok {
			return apierrors.NewServiceUnavailable("unavailable")
		}
		return cl.List(ctx, list, opts...)
	}})
	_, err := m.Handle(t.Context(), storedProject(t, c))
	require.True(t, apierrors.IsServiceUnavailable(err), "%v", err)
	require.Equal(t, p.Status, storedProject(t, c).Status)
}

func TestTransferFailureAndLostFinalStatus(t *testing.T) {
	for _, step := range []string{"apply", "status", "unavailable"} {
		t.Run(step, func(t *testing.T) {
			p, ns, tpl := modeObjects()
			p.Status.NamespaceUID = string(ns.UID)
			p.Spec.ManagementMode = v1alpha3.ManagementModeProject
			delete(ns.Labels, v1alpha3.LabelManagedThroughNamespace)
			p.Annotations[v1alpha3.ProjectAnnotationPromotion] = nsmanager.CommittedPromotion + nsmanager.PromotionRecord(p, ns, tpl, p.Spec, false)
			m, c, _ := adoptedProjectManager(t, "unexpected", p, ns, tpl)
			h := &fakeHelmClient{noRelease: true, applyResult: helm.ReleaseOutcome{Applied: true, Namespace: renderedAdoptedNamespace()}}
			m.helmClient = h
			c = withPromotionReceipt(t, m, c, p, ns, tpl)
			switch step {
			case "apply":
				h.upgradeErr = errors.New("simulated apply failure")
			case "unavailable":
				h.upgradeErr = apierrors.NewServiceUnavailable("unavailable")
			case "status":
				m.client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{SubResourceUpdate: func(ctx context.Context, cl client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
					if cur, ok := obj.(*v1alpha3.Project); ok && sub == "status" && !cur.NamespaceManaged() {
						return errors.New("lost status write")
					}
					return cl.SubResource(sub).Update(ctx, obj, opts...)
				}})
			}
			_, err := m.Handle(t.Context(), storedProject(t, c))
			current := storedProject(t, c)
			if step == "unavailable" {
				require.True(t, apierrors.IsServiceUnavailable(err), "%v", err)
				return
			}
			if step == "apply" {
				cond := conditionByType(current, v1alpha3.ProjectConditionManagementModeReady)
				require.NotNil(t, cond)
				require.Equal(t, "ApplyFailed", cond.Reason)
				require.NotEmpty(t, current.Annotations[v1alpha3.ProjectAnnotationPromotion])
				return
			}
			require.ErrorContains(t, err, "lost status write")
			require.False(t, current.NamespaceManaged())
			require.NotEmpty(t, current.Status.NamespaceUID)
			m = New(c, h, m.logger)
			_, err = m.Handle(t.Context(), current)
			require.NoError(t, err)
			current = storedProject(t, c)
			require.Empty(t, current.Status.NamespaceUID)
			require.Nil(t, current.Status.NamespaceModeMigration)
			require.True(t, current.IsConditionTrue(v1alpha3.ProjectConditionManagementModeReady))
		})
	}
}

func TestMigrationProtectsNamespaceSelectors(t *testing.T) {
	for _, direction := range []string{"ingress", "egress", "unchanged"} {
		t.Run(direction, func(t *testing.T) {
			p, ns, _ := modeObjects()
			ns.Labels[v1alpha3.ResourceLabelTemplate] = "default"
			policy := &netv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Name: "peers", Namespace: "other"}}
			selector := &metav1.LabelSelector{MatchLabels: map[string]string{v1alpha3.ResourceLabelTemplate: "default"}}
			if direction == "unchanged" {
				selector.MatchLabels = map[string]string{v1alpha3.ResourceLabelProject: p.Name}
			}
			peers := []netv1.NetworkPolicyPeer{{NamespaceSelector: selector}}
			if direction == "ingress" {
				policy.Spec.Ingress = []netv1.NetworkPolicyIngressRule{{From: peers}}
			} else {
				policy.Spec.Egress = []netv1.NetworkPolicyEgressRule{{To: peers}}
			}
			scheme := runtime.NewScheme()
			require.NoError(t, grants.AddToScheme(scheme))
			require.NoError(t, netv1.AddToScheme(scheme))
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(policy).Build()
			m := &Manager{apiReader: c, client: c}
			err := m.checkAccess(t.Context(), p, ns)
			if direction == "unchanged" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, "NetworkPolicy")
			}
		})
	}
}

func TestRepeatedAccessCheckNeverTrustsAnAllowFromCache(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, grants.AddToScheme(scheme))
	require.NoError(t, netv1.AddToScheme(scheme))
	p, ns, _ := modeObjects()
	ns.Labels[v1alpha3.ResourceLabelTemplate] = "simple"
	policy := &netv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Name: "other-policy", Namespace: "other"}}
	policy.Spec.Ingress = []netv1.NetworkPolicyIngressRule{{From: []netv1.NetworkPolicyPeer{{NamespaceSelector: &metav1.LabelSelector{
		MatchLabels: map[string]string{v1alpha3.ResourceLabelTemplate: "simple"},
	}}}}}
	cache := fake.NewClientBuilder().WithScheme(scheme).WithObjects(policy.DeepCopy()).Build()
	lists := 0
	live := fake.NewClientBuilder().WithScheme(scheme).WithObjects(policy.DeepCopy()).WithInterceptorFuncs(interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			lists++
			return c.List(ctx, list, opts...)
		},
	}).Build()
	m := &Manager{apiReader: live, client: cache}
	require.ErrorContains(t, m.checkAccess(t.Context(), p, ns), "other-policy")
	require.Equal(t, 2, lists)
	v1alpha3.SetConditionWithReason(&p.Status.Conditions, v1alpha3.ProjectConditionManagementModeReady, corev1.ConditionFalse, v1alpha3.ProjectReasonAccessChange, "blocked")
	lists = 0
	require.ErrorContains(t, m.checkAccess(t.Context(), p, ns), "other-policy")
	require.Zero(t, lists, "a known blocker still in the cache needs no direct LIST")
	require.NoError(t, cache.Delete(t.Context(), policy.DeepCopy()))
	require.ErrorContains(t, m.checkAccess(t.Context(), p, ns), "other-policy")
	require.Equal(t, 2, lists, "a cache miss cannot authorize migration")
	require.NoError(t, live.Delete(t.Context(), policy.DeepCopy()))
	require.NoError(t, m.checkAccess(t.Context(), p, ns))
	require.Equal(t, 4, lists)
}

func TestRecoverAppliedPromotion(t *testing.T) {
	for _, scenario := range []string{"selected", "committed", "namespace replaced", "changed target", "missing release", "still managed", "changed template", "foreign history"} {
		t.Run(scenario, func(t *testing.T) {
			p, ns, tpl := modeObjects()
			delete(p.Labels, v1alpha3.LabelManagedThroughNamespace)
			delete(ns.Labels, v1alpha3.LabelManagedThroughNamespace)
			delete(p.Annotations, v1alpha3.ProjectAnnotationAdoptedGeneration)
			tpl.UID = "template"
			tpl.Generation = 1
			p.CreationTimestamp = metav1.NewTime(time.Now().Add(-time.Hour))
			ns.CreationTimestamp = p.CreationTimestamp
			p.Status.ObservedGeneration = p.Generation
			p.Status.TemplateGeneration = tpl.Generation
			p.Status.State = v1alpha3.ProjectStateDeployed
			p.SetConditionTrue(v1alpha3.ProjectConditionManagementModeReady)
			target := p.Spec
			target.ManagementMode = v1alpha3.ManagementModeProject
			proof := nsmanager.PromotionRecord(p, ns, tpl, target, false)
			if scenario == "committed" {
				proof = nsmanager.CommittedPromotion + proof
			}
			p.Annotations[v1alpha3.ProjectAnnotationPromotion] = proof
			r := release.Release{Name: "proj", Version: 1, Info: &release.Info{Status: release.StatusDeployed}, Chart: &chart.Chart{Metadata: &chart.Metadata{Name: "proj", Version: "0.0.1"}, Templates: []*chart.File{{Name: "templates/manifests.yaml", Data: []byte("# rendered natively by the controller; see internal/render\n")}}}}
			data, err := json.Marshal(r)
			require.NoError(t, err)
			sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "sh.helm.release.v1.proj.v1", Namespace: helm.ReleaseStorageNamespace, UID: "v1", CreationTimestamp: metav1.Now(), Labels: map[string]string{"owner": "helm", "name": "proj", "status": "deployed", "version": "1", "hashsum": strings.Repeat("a", 32)}}, Type: "helm.sh/release.v1", Data: map[string][]byte{"release": []byte(base64.StdEncoding.EncodeToString(data))}}
			objs := []client.Object{p, ns, tpl, sec}
			switch scenario {
			case "namespace replaced":
				ns.UID = "successor"
			case "changed target":
				p.Spec.Description = "user edit"
			case "missing release":
				objs = objs[:3]
			case "still managed":
				ns.Labels[v1alpha3.LabelManagedThroughNamespace] = "true"
			case "changed template":
				tpl.Generation++
			case "foreign history":
				sec.Labels["owner"] = "other"
			}
			m, c, h := adoptedProjectManager(t, "unexpected", objs...)
			before := storedProject(t, c)
			_, err = m.Handle(t.Context(), before.DeepCopy())
			got := storedProject(t, c)
			require.Equal(t, before.Spec, got.Spec)
			require.Empty(t, *h)
			if scenario == "selected" || scenario == "committed" {
				require.NoError(t, err)
				require.Empty(t, got.Annotations[v1alpha3.ProjectAnnotationPromotion])
				require.False(t, got.NamespaceManaged())
			} else {
				require.Equal(t, proof, got.Annotations[v1alpha3.ProjectAnnotationPromotion])
			}
			if scenario != "missing release" {
				kept := new(corev1.Secret)
				require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(sec), kept))
				require.Equal(t, sec.Data, kept.Data)
			}
		})
	}
}

func TestDeleteInitialRegistrationRequiresExactPair(t *testing.T) {
	for _, variant := range []string{
		"registered", "linked before status", "live original", "stale cache", "other project UID", "other namespace UID",
		"missing status UID", "different status UID", "missing generation", "different generation", "later registration",
		"no mode", "not outside", "wrong project label", "additional label", "template label", "extra settings",
		"additional namespace", "no NS mode", "partial NS link", "NS with owner", "additional NS label",
		"observed", "migration", "released", "aborted", "returning", "committed", "receipt", "return request", "promotion plan",
		"denied/registered", "denied/live original", "denied/different status UID", "denied/no mode", "denied/additional namespace",
		"denied/committed", "denied/returning", "denied/migration", "denied/later registration", "denied/wrong observation",
		"denied/other error", "denied/other reason", "denied/duplicate", "denied/partial resources", "denied/missing condition",
	} {
		t.Run(variant, func(t *testing.T) {
			p, ns, _ := modeObjects()
			if strings.HasPrefix(variant, "denied/") {
				p.Status.State = v1alpha3.ProjectStateError
				p.Status.ObservedGeneration = p.Generation
				v1alpha3.SetConditionWithReason(&p.Status.Conditions, v1alpha3.ProjectConditionManagementModeReady, corev1.ConditionFalse, v1alpha3.ProjectReasonApplyFailed, linkDenialMessage)
			}
			variant := strings.TrimPrefix(variant, "denied/")
			now := metav1.Now()
			p.DeletionTimestamp = &now
			p.Finalizers = []string{"example.org/retain", v1alpha3.ProjectFinalizer}
			p.Generation++
			p.Labels[v1alpha3.ResourceLabelProject] = p.Name
			p.Spec = v1alpha3.ProjectSpec{ManagementMode: v1alpha3.ManagementModeNamespace}
			p.Status.NamespaceUID = string(ns.UID)
			p.Annotations[v1alpha3.ProjectAnnotationReleased] = p.ReleaseMarker("namespace", string(ns.UID))
			ns.DeletionTimestamp = &now
			ns.Finalizers = []string{"example.org/wait"}
			ns.Labels = map[string]string{v1alpha3.LabelManagedThroughNamespace: "true"}
			objs := []client.Object{p, ns}
			switch variant {
			case "linked before status":
				_, ns.Labels = linkLabels(p, ns)
			case "live original":
				ns.DeletionTimestamp = nil
			case "other project UID":
				p.UID = "other"
			case "other namespace UID":
				p.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID] = "other"
			case "missing status UID":
				p.Status.NamespaceUID = ""
			case "different status UID":
				p.Status.NamespaceUID = "other"
			case "missing generation":
				delete(p.Annotations, v1alpha3.ProjectAnnotationAdoptedGeneration)
			case "different generation":
				p.Generation--
			case "later registration":
				p.Generation++
				p.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration] = "3"
			case "no mode":
				delete(p.Labels, v1alpha3.LabelManagedThroughNamespace)
			case "not outside":
				delete(p.Annotations, v1alpha3.ProjectAnnotationNamespaceOutsideRelease)
			case "wrong project label":
				p.Labels[v1alpha3.ResourceLabelProject] = "other"
			case "additional label":
				p.Labels[v1alpha3.ResourceLabelProjectNamespace] = ""
			case "template label":
				p.Labels[v1alpha3.ResourceLabelTemplate] = "simple"
			case "extra settings":
				p.Spec.ProjectTemplateName = "simple"
			case "additional namespace":
				objs = append(objs, &v1alpha3.ProjectNamespace{ObjectMeta: metav1.ObjectMeta{Name: "extra", Namespace: p.Name}})
			case "no NS mode":
				ns.Labels = nil
			case "partial NS link":
				ns.Labels[v1alpha3.NamespaceLabelAdopted] = "true"
			case "NS with owner":
				ns.Labels[v1alpha3.ResourceLabelProject] = "other"
			case "additional NS label":
				ns.Labels[v1alpha3.ResourceLabelProjectNamespace] = ""
			case "wrong observation":
				p.Status.ObservedGeneration--
			case "other error":
				p.Status.Conditions[0].Message = "The project has taken control but could not apply its settings."
			case "other reason":
				p.Status.Conditions[0].Reason = v1alpha3.ProjectReasonAccessChange
			case "duplicate":
				p.Status.Conditions = append(p.Status.Conditions, p.Status.Conditions[0])
			case "partial resources":
				p.Status.ManifestObjects = []v1alpha3.ManifestObject{{Kind: "NetworkPolicy", Name: "partial"}}
			case "missing condition":
				p.Status.Conditions = nil
			case "observed":
				p.Status.ObservedGeneration = 2
			case "migration":
				p.Status.NamespaceModeMigration = &v1alpha3.NamespaceModeMigration{ProjectUID: string(p.UID)}
			case "released", "aborted", "returning":
				p.Annotations[v1alpha3.ProjectAnnotationReleased] = p.ReleaseMarker(variant, string(ns.UID))
			case "committed":
				p.Annotations[v1alpha3.ProjectAnnotationPromotion] = nsmanager.CommittedPromotion + "manual"
			case "receipt":
				p.Annotations[v1alpha3.ProjectAnnotationPromotionReceipt] = ""
			case "return request":
				p.Annotations[v1alpha3.ProjectAnnotationReturn] = "request"
			case "promotion plan":
				p.Annotations[v1alpha3.ProjectAnnotationPlan] = "plan"
			}
			m, c, applies := adoptedProjectManager(t, "unexpected", objs...)
			before := storedProject(t, c)
			cached := before.DeepCopy()
			if variant == "stale cache" {
				cached.ResourceVersion = "1"
			}
			_, err := m.Delete(t.Context(), cached)
			require.NoError(t, err)
			require.Empty(t, *applies)
			require.Empty(t, *m.helmClient.(*fakeHelmClient))
			after := storedProject(t, c)
			if variant == "registered" || variant == "linked before status" {
				require.Equal(t, []string{"example.org/retain"}, after.Finalizers)
			} else {
				require.Equal(t, before, after)
			}
		})
	}
}

func TestDeleteUnmigratedNamespaceProject(t *testing.T) {
	for _, variant := range []string{"empty", "terminating", "successor", "old object", "namespace only", "foreign", "missing labels", "wrong generation", "changed record", "lost reply", "append", "older", "newer", "same live UID", "additional"} {
		t.Run(variant, func(t *testing.T) {
			ctx := t.Context()
			p, ns, _ := modeObjects()
			p.Generation++ // DELETE increments generation even if spec does not change.
			p.Labels[v1alpha3.ResourceLabelProject] = p.Name
			p.Finalizers = []string{v1alpha3.ProjectFinalizer}
			p.CreationTimestamp = metav1.NewTime(time.Now().Add(-time.Hour))
			ns.CreationTimestamp = p.CreationTimestamp
			ns.Labels[v1alpha3.NamespaceLabelAdopted] = "true"
			now := metav1.Now()
			p.DeletionTimestamp = &now
			p.Status.State = v1alpha3.ProjectStateError
			p.Status.ObservedGeneration = p.Generation - 1
			v1alpha3.SetConditionWithReason(&p.Status.Conditions, v1alpha3.ProjectConditionManagementModeReady, corev1.ConditionFalse, v1alpha3.ProjectReasonAccessChange, "access changed")
			records := retainedRevisions(t, variant)
			for _, rec := range records {
				rec.SetCreationTimestamp(metav1.NewTime(time.Now().Add(-time.Minute)))
			}
			objs := append([]client.Object{p}, records...)
			switch variant {
			case "older":
				records[0].SetCreationTimestamp(metav1.NewTime(time.Now().Add(-time.Hour * 2)))
			case "newer":
				records[2].SetCreationTimestamp(metav1.NewTime(time.Now().Add(time.Minute)))
			case "wrong generation":
				p.Generation++
			case "additional":
				objs = append(objs, &v1alpha3.ProjectNamespace{ObjectMeta: metav1.ObjectMeta{Name: "extra", Namespace: p.Name}})
			case "successor", "terminating", "same live UID":
				if variant == "successor" {
					ns.UID = "another"
					ns.CreationTimestamp = now
					ns.Labels = map[string]string{"owner": "other"}
				} else if variant == "terminating" {
					ns.Finalizers = []string{"owner.example/wait"}
					ns.DeletionTimestamp = &now
				}
				objs = append(objs, ns)
			}
			m, c, applies := adoptedProjectManager(t, "unexpected", objs...)
			before := new(corev1.Namespace)
			haveNS := c.Get(ctx, client.ObjectKeyFromObject(p), before) == nil
			deletes := 0
			m.client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{Delete: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				require.IsType(t, &corev1.Secret{}, obj)
				options := (&client.DeleteOptions{}).ApplyOptions(opts)
				require.NotNil(t, options.Preconditions)
				current := new(corev1.Secret)
				require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(obj), current))
				require.Equal(t, current.UID, *options.Preconditions.UID)
				require.Equal(t, current.ResourceVersion, *options.Preconditions.ResourceVersion)
				if deletes == 0 && variant == "changed record" {
					newer := records[1].(*corev1.Secret).DeepCopy()
					require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(newer), newer))
					newer.Annotations = map[string]string{"example.com/writer": "concurrent"}
					require.NoError(t, cl.Update(ctx, newer))
				}
				if deletes == 0 && variant == "append" {
					extra := current.DeepCopy()
					extra.Name = "sh.helm.release.v1.proj.v36"
					extra.ResourceVersion = ""
					extra.UID = "new"
					extra.Labels = nil
					require.NoError(t, cl.Create(ctx, extra))
				}
				deletes++
				err := cl.Delete(ctx, obj, opts...)
				if err == nil && deletes == 1 && variant == "lost reply" {
					return context.DeadlineExceeded
				}
				return err
			}})
			_, err := m.Delete(ctx, storedProject(t, c))
			if variant == "lost reply" {
				require.ErrorIs(t, err, context.DeadlineExceeded)
				require.NotNil(t, storedProject(t, c).Status.NamespaceModeMigration)
				_, err = m.Delete(ctx, storedProject(t, c))
			}
			list := new(corev1.SecretList)
			require.NoError(t, c.List(ctx, list))
			require.Empty(t, *applies)
			require.Zero(t, m.helmClient.(*fakeHelmClient).deleteCalls)
			if haveNS {
				after := new(corev1.Namespace)
				require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(p), after))
				require.Equal(t, before, after)
			}
			switch variant {
			case "empty", "terminating", "successor", "lost reply":
				require.NoError(t, err)
				require.Empty(t, list.Items)
				require.True(t, apierrors.IsNotFound(c.Get(ctx, client.ObjectKeyFromObject(p), new(v1alpha3.Project))))
				next, live, _ := modeObjects()
				next.UID = "next"
				next.CreationTimestamp = metav1.Now()
				live.UID = "another"
				live.CreationTimestamp = next.CreationTimestamp
				h, err := m.inspectHistory(ctx, next, live)
				require.NoError(t, err)
				require.Empty(t, h.records)
			default:
				require.Error(t, err)
				require.Contains(t, storedProject(t, c).Finalizers, v1alpha3.ProjectFinalizer)
				if variant == "changed record" || variant == "append" {
					require.Equal(t, 1, deletes)
				} else {
					require.Zero(t, deletes)
				}
			}
		})
	}
}

func TestRecoverConfirmedNamespaceLink(t *testing.T) {
	for _, variant := range []string{"namespace", "released", "aborted", "status saved", "concurrent edit", "changed UID", "different namespace", "unconfirmed", "generation", "template", "other settings", "in progress", "missing NS label", "additional", "conflicting role", "old marker"} {
		t.Run(variant, func(t *testing.T) {
			ctx := t.Context()
			p, ns, _ := modeObjects()
			p.Labels[v1alpha3.ResourceLabelProject] = p.Name
			p.Finalizers = []string{v1alpha3.ProjectFinalizer}
			p.Spec = v1alpha3.ProjectSpec{ProjectTemplateName: MinimalTemplate}
			ns.Labels[v1alpha3.NamespaceLabelAdopted] = "true"
			p.Status.ObservedGeneration = p.Generation
			p.Status.Namespaces = []v1alpha3.NamespaceStatus{{Name: p.Name, Kind: v1alpha3.NamespaceKindMain}}
			p.Status.State = v1alpha3.ProjectStateDeployed
			p.SetConditionTrue(v1alpha3.ProjectConditionManagementModeReady)
			state := "namespace"
			objs := []client.Object{p, ns}
			switch variant {
			case "released", "aborted":
				state = variant
			case "status saved":
				p.Status.NamespaceUID = string(ns.UID)
			case "changed UID":
				p.Status.NamespaceUID = "other"
			case "different namespace":
				ns.UID = "other"
			case "unconfirmed":
				p.Status.Conditions = nil
			case "generation":
				p.Generation++
			case "template":
				p.Spec.ProjectTemplateName = "other"
			case "other settings":
				p.Spec.Description = "leave intact"
			case "in progress":
				state = "promoting"
			case "missing NS label":
				delete(ns.Labels, v1alpha3.NamespaceLabelAdopted)
			case "additional":
				objs = append(objs, &v1alpha3.ProjectNamespace{ObjectMeta: metav1.ObjectMeta{Name: "extra", Namespace: p.Name}})
			case "conflicting role":
				ns.Labels[v1alpha3.ResourceLabelProjectNamespace] = ""
			}
			p.Annotations[v1alpha3.ProjectAnnotationReleased] = p.ReleaseMarker(state, p.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID])
			if variant == "old marker" {
				p.Annotations[v1alpha3.ProjectAnnotationReleased] = "v0/stale"
			}
			m, c, applies := adoptedProjectManager(t, "unexpected", objs...)
			before := storedProject(t, c)
			if variant == "concurrent edit" {
				m.client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{SubResourceUpdate: func(ctx context.Context, cl client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
					if err := cl.SubResource(sub).Update(ctx, obj, opts...); err != nil {
						return err
					}
					edited := storedProject(t, c)
					edited.Spec.Description = "concurrent"
					return cl.Update(ctx, edited)
				}})
			}
			_, err := m.Handle(ctx, before.DeepCopy())
			got := storedProject(t, c)
			require.Empty(t, *applies)
			require.Zero(t, m.helmClient.(*fakeHelmClient).upgradeCalls)
			require.Equal(t, before.Annotations[v1alpha3.ProjectAnnotationReleased], got.Annotations[v1alpha3.ProjectAnnotationReleased])
			if variant == "concurrent edit" {
				require.True(t, err == nil || apierrors.IsConflict(err))
				require.Equal(t, "concurrent", got.Spec.Description)
				require.Empty(t, got.Spec.ManagementMode)
				return
			}
			require.NoError(t, err)
			switch variant {
			case "different namespace":
				// A successor proves the original was deleted. Only the old
				// project may terminate, never rebind to the successor.
				require.False(t, got.DeletionTimestamp.IsZero())
				require.Empty(t, got.Spec.ManagementMode)
				require.Empty(t, got.Status.NamespaceUID)
			case "namespace", "released", "aborted", "status saved":
				require.True(t, got.RecognizesNamespaceMode())
				require.Equal(t, v1alpha3.ProjectSpec{ManagementMode: v1alpha3.ManagementModeNamespace}, got.Spec)
				require.Equal(t, "3", got.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration])
				require.Equal(t, string(ns.UID), got.Status.NamespaceUID)
			default:
				require.Equal(t, before, got)
			}
		})
	}
}
