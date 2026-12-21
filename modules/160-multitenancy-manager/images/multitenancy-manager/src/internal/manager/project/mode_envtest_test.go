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
	"bytes"
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	admission "k8s.io/api/admissionregistration/v1"
	authentication "k8s.io/api/authentication/v1"
	authorization "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	ext "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	coreapply "k8s.io/client-go/applyconfigurations/core/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/structured-merge-diff/v6/fieldpath"
	"sigs.k8s.io/yaml"

	grants "controller/api/v1alpha2"
	"controller/apis/deckhouse.io/v1alpha1"
	"controller/apis/deckhouse.io/v1alpha2"
	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/adoption"
	"controller/internal/controllers/projectnamespace"
	"controller/internal/helm"
	namespacemanager "controller/internal/manager/namespace"
	"controller/internal/naming"
)

// A fake client cannot prove the preconditions of SSA or generation on a CRD.
// Run with KUBEBUILDER_ASSETS pointing to local kube-apiserver and etcd binaries.
func TestNamespaceModeAPI(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("local envtest binaries are required")
	}
	env := &envtest.Environment{
		UseExistingCluster: ptr.To(false),
		CRDDirectoryPaths: []string{
			"../../../../../../crds/multitenancy.deckhouse.io_clusterresourcegrantpolicies.yaml",
			"../../../../../../crds/projects.yaml",
			"../../../../../../crds/projectnamespaces.yaml",
			"../../../../../../crds/projectquotastatuses.yaml",
		},
		ErrorIfCRDPathMissing: true,
	}
	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, env.Stop()) })
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, v1alpha1.AddToScheme(scheme))
	require.NoError(t, v1alpha3.AddToScheme(scheme))
	require.NoError(t, grants.AddToScheme(scheme))
	require.NoError(t, netv1.AddToScheme(scheme))
	c, err := client.NewWithWatch(cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)
	kube, err := kubernetes.NewForConfig(cfg)
	require.NoError(t, err)
	ctx := t.Context()
	t.Run("reject unlinked mode before new webhooks serve", func(t *testing.T) {
		fake := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "unlinked"}, Spec: v1alpha3.ProjectSpec{ManagementMode: "Namespace"}}
		require.True(t, apierrors.IsInvalid(c.Create(ctx, fake)), "the CRD must reject Namespace on a user CREATE even while the old webhook serves")
	})
	// During a direct upgrade the old webhook skips template validation if
	// the name is empty. The new mutator may not be serving yet.
	t.Run("rollout refuses unvalidated parameters", func(t *testing.T) {
		p := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "unresolved-template"}, Spec: v1alpha3.ProjectSpec{Parameters: map[string]any{"requiredRequests": "invalid"}}}
		err := c.Create(ctx, p)
		require.True(t, apierrors.IsInvalid(err), "accepted unvalidated parameters while the mutator was absent: %v", err)
		p.Spec.ProjectTemplateName = "simple"
		p.Spec.Parameters["requiredRequests"] = false
		require.NoError(t, c.Create(ctx, p))
		p.Spec.ProjectTemplateName = ""
		p.Spec.Parameters["requiredRequests"] = "invalid"
		require.True(t, apierrors.IsInvalid(c.Update(ctx, p)))
	})
	t.Run("rollout refuses direct promotion of a legacy pair", func(t *testing.T) {
		p := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "legacy-transfer", Labels: map[string]string{v1alpha3.LabelManagedThroughNamespace: "true"}}, Spec: v1alpha3.ProjectSpec{ProjectTemplateName: "simple"}}
		require.NoError(t, c.Create(ctx, p))
		p.Spec.ManagementMode = "Project"
		require.True(t, apierrors.IsInvalid(c.Update(ctx, p)), "a legacy webhook cannot authorize a transfer")
		// An ordinary CREATE remains valid with an explicit choice.
		explicit := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "explicit-full"}, Spec: p.Spec}
		require.NoError(t, c.Create(ctx, explicit))
		invalid := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "explicit-empty"}, Spec: v1alpha3.ProjectSpec{ManagementMode: "Project"}}
		require.True(t, apierrors.IsInvalid(c.Create(ctx, invalid)))
	})
	t.Run("register via status then manage only the link", func(t *testing.T) {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "owner-data", Labels: map[string]string{"team": "owner"}}}
		require.NoError(t, c.Create(ctx, ns))
		_, err := namespacemanager.New(c, logr.Discard()).Adopt(ctx, ns)
		require.NoError(t, err)
		p := new(v1alpha3.Project)
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(ns), p))
		require.Equal(t, v1alpha3.ProjectSpec{ManagementMode: "Namespace"}, p.Spec)
		require.Equal(t, string(ns.UID), p.Status.NamespaceUID)
		// The previous controller uses this generation to distinguish a
		// change it made from an explicit change by a project administrator.
		require.Equal(t, fmt.Sprint(p.Generation), p.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration])
		m := New(c, &fakeHelmClient{}, logr.Discard())
		_, err = m.Handle(ctx, p)
		require.NoError(t, err)
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(ns), p))
		require.True(t, p.IsConditionTrue(v1alpha3.ProjectConditionManagementModeReady))
		require.Equal(t, fmt.Sprint(p.Generation), p.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration])
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(ns), ns))
		require.Equal(t, "owner", ns.Labels["team"])
		require.Equal(t, ns.Name, ns.Labels[v1alpha3.ResourceLabelProject])
	})
	for _, tc := range []struct {
		state  string
		denial metav1.StatusReason
	}{
		{"gone", ""}, {"terminating", ""}, {"successor", ""},
		{"gone", metav1.StatusReasonInvalid}, {"terminating", metav1.StatusReasonForbidden}, {"successor", metav1.StatusReasonInvalid},
	} {
		state := tc.state
		name := "registration-before-link-" + state
		if tc.denial != "" {
			name += "-" + strings.ToLower(string(tc.denial))
		}
		t.Run(name, func(t *testing.T) {
			key := client.ObjectKey{Name: name}
			getProject := func() *v1alpha3.Project {
				t.Helper()
				p := new(v1alpha3.Project)
				require.NoError(t, c.Get(ctx, key, p))
				return p
			}
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: key.Name}}
			require.NoError(t, c.Create(ctx, ns))
			adopter := namespacemanager.New(c, logr.Discard())
			_, err := adopter.Adopt(ctx, ns)
			require.NoError(t, err)
			p := getProject()
			require.Equal(t, int64(2), p.Generation)
			require.Equal(t, "2", p.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration])
			require.Equal(t, p.ReleaseMarker("namespace", string(ns.UID)), p.Annotations[v1alpha3.ProjectAnnotationReleased])
			require.Equal(t, v1alpha3.ProjectStatus{NamespaceUID: string(ns.UID)}, p.Status)

			h := &fakeHelmClient{}
			m := New(c, h, logr.Discard())
			if tc.denial != "" {
				denyFirstNamespaceLink(t, kube, ns, tc.denial)
				_, err = m.Handle(ctx, p)
				require.ErrorContains(t, err, "deny initial link")
				require.Equal(t, tc.denial, apierrors.ReasonForError(err))
				p = getProject()
				require.Equal(t, v1alpha3.ProjectStateError, p.Status.State)
				require.Equal(t, p.Generation, p.Status.ObservedGeneration)
				require.Len(t, p.Status.Conditions, 1)
				require.True(t, p.IsConditionFalse(v1alpha3.ProjectConditionManagementModeReady))
				require.Equal(t, v1alpha3.ProjectReasonApplyFailed, p.Status.Conditions[0].Reason)
				require.NoError(t, c.Get(ctx, key, ns))
				require.NotContains(t, ns.Labels, v1alpha3.ResourceLabelProject)
			}

			// The owner deletes the namespace before its first successful link.
			require.NoError(t, c.Delete(ctx, ns))
			finalize := func() {
				t.Helper()
				// envtest has no namespace controller.
				live, err := kube.CoreV1().Namespaces().Get(ctx, key.Name, metav1.GetOptions{})
				require.NoError(t, err)
				require.Equal(t, ns.UID, live.UID)
				live.Spec.Finalizers = nil
				_, err = kube.CoreV1().Namespaces().Finalize(ctx, live, metav1.UpdateOptions{})
				require.NoError(t, err)
			}
			if state != "terminating" {
				finalize()
			}
			next := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: key.Name, Labels: map[string]string{"owner": "new"}}}
			if state == "successor" {
				require.NoError(t, c.Create(ctx, next))
			}
			_, err = m.Handle(ctx, p)
			require.NoError(t, err)
			deleting := getProject()
			require.False(t, deleting.DeletionTimestamp.IsZero())
			require.Equal(t, p.Generation+1, deleting.Generation)
			require.Contains(t, deleting.Finalizers, v1alpha3.ProjectFinalizer)
			require.Equal(t, p.Status, deleting.Status)
			t.Logf("Project %s registration generation=%d, DELETE generation=%d, observed=%d, conditions=%v", p.UID, p.Generation, deleting.Generation, deleting.Status.ObservedGeneration, deleting.Status.Conditions)
			for range 3 {
				result, err := m.Delete(ctx, deleting.DeepCopy())
				require.NoError(t, err)
				require.Zero(t, result)
			}
			left := new(v1alpha3.Project)
			err = c.Get(ctx, key, left)
			assert.True(t, apierrors.IsNotFound(err), "old Project UID=%s finalizers=%v err=%v", left.UID, left.Finalizers, err)
			if state == "terminating" {
				finalize()
			}
			if state != "successor" {
				require.NoError(t, c.Create(ctx, next))
			}
			live := new(corev1.Namespace)
			require.NoError(t, c.Get(ctx, key, live))
			require.NotEqual(t, ns.UID, live.UID)
			require.Equal(t, next.UID, live.UID)
			require.Equal(t, next.ResourceVersion, live.ResourceVersion)
			_, err = adopter.Adopt(ctx, next)
			require.NoError(t, err)
			registered := getProject()
			require.NotEqual(t, p.UID, registered.UID)
			require.Equal(t, string(next.UID), registered.Status.NamespaceUID)
			require.NoError(t, c.Get(ctx, key, live))
			_, err = m.Delete(ctx, deleting)
			require.NoError(t, err)
			after := new(corev1.Namespace)
			require.NoError(t, c.Get(ctx, key, after))
			require.Equal(t, next.UID, after.UID)
			require.Equal(t, live.ResourceVersion, after.ResourceVersion)
			require.Equal(t, registered.ResourceVersion, getProject().ResourceVersion)
			t.Logf("stale Delete: successor Namespace %s RV=%s, Project %s RV=%s unchanged", after.UID, after.ResourceVersion, registered.UID, registered.ResourceVersion)
			_, err = m.Handle(ctx, registered)
			require.NoError(t, err)
			require.True(t, getProject().IsConditionTrue(v1alpha3.ProjectConditionManagementModeReady))
			require.Zero(t, h.deleteCalls)
			require.Zero(t, h.upgradeCalls)
		})
	}
	pair := func(t *testing.T, name string) (*v1alpha3.Project, *corev1.Namespace) {
		t.Helper()
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Labels:      map[string]string{v1alpha3.LabelManagedThroughNamespace: "true"},
			Annotations: map[string]string{naming.TemplateLabelsAnnotation: "{}"},
		}}
		require.NoError(t, c.Create(ctx, ns))
		p := adoptedProject(string(ns.UID))
		p.Name = name
		p.Labels = map[string]string{v1alpha3.LabelManagedThroughNamespace: "true"}
		p.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration] = "1"
		p.Spec.ProjectTemplateName = "simple"
		require.NoError(t, c.Create(ctx, p))
		t.Logf("Project UID=%s Namespace UID=%s RV=%s", p.UID, ns.UID, ns.ResourceVersion)
		return p, ns
	}

	for _, shared := range []bool{false, true} {
		name := fmt.Sprintf("legacy-fields-%t", shared)
		t.Run(name, func(t *testing.T) {
			p, ns := pair(t, name)
			values := map[string]string{"security.deckhouse.io/pod-policy": "restricted", "extended-monitoring.deckhouse.io/enabled": "false", "security-scanning.deckhouse.io/enabled": ""}
			ann := map[string]string{naming.NodeSelectorAnnotation: "pool=infra", naming.TolerationsAnnotation: "[]"}
			for k, v := range values {
				ns.Labels[k] = v
			}
			for k, v := range ann {
				ns.Annotations[k] = v
			}
			require.NoError(t, c.Update(ctx, ns, client.FieldOwner(naming.ReleaseFieldManager)))
			if shared {
				cfg := coreapply.Namespace(name).WithLabels(values).WithAnnotations(ann)
				_, err := kube.CoreV1().Namespaces().Apply(ctx, cfg, metav1.ApplyOptions{FieldManager: "external-owner"})
				require.NoError(t, err)
			}
			h := &fakeHelmClient{namespaceInRelease: true, releasedNamespace: &helm.ReleasedNamespace{Labels: naming.TemplateParameterLabels, Annotations: naming.TemplateParameterAnnotations}}
			require.NoError(t, adoption.TakeNamespaceOutOfRelease(ctx, c, c, h, logr.Discard(), p))
			require.Equal(t, 1, h.forgotNamespace)
			rendered := renderedAdoptedNamespace()
			rendered.SetName(name)
			rendered.SetLabels(map[string]string{v1alpha3.ResourceLabelProject: name, v1alpha3.LabelManagedThroughNamespace: "true"})
			m := New(c, h, logr.Discard())
			require.NoError(t, m.applyNamespaceAs(ctx, p, rendered, ns.UID, naming.NamespaceFieldOwner))
			var live corev1.Namespace
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(ns), &live))
			require.Equal(t, ns.UID, live.UID)
			for k, v := range values {
				assert.Contains(t, live.Labels, k)
				assert.Equal(t, v, live.Labels[k], k)
			}
			for k, v := range ann {
				assert.Equal(t, v, live.Annotations[k], k)
			}
			t.Logf("same UID %s shared=%t labels=%v annotations=%v", live.UID, shared, live.Labels, live.Annotations)
		})
	}
	for _, step := range []string{"keep", "metadata", "second-apply"} {
		for _, state := range []string{"terminating", "gone", "successor"} {
			name := step + "-" + state
			t.Run(name, func(t *testing.T) {
				p, ns := pair(t, name)
				_, _, tpl := modeObjects()
				rendered := renderedAdoptedNamespace()
				rendered.SetName(name)
				h := &fakeHelmClient{namespaceInRelease: true, applyResult: helm.ReleaseOutcome{Applied: true, Namespace: rendered}}
				var successor *corev1.Namespace
				replaced := false
				inject := func() {
					require.False(t, replaced)
					replaced = true
					require.NoError(t, c.Delete(ctx, ns))
					if state == "terminating" {
						return
					}
					live, err := kube.CoreV1().Namespaces().Get(ctx, name, metav1.GetOptions{})
					require.NoError(t, err)
					live.Spec.Finalizers = nil
					_, err = kube.CoreV1().Namespaces().Finalize(ctx, live, metav1.UpdateOptions{})
					require.NoError(t, err)
					if state == "successor" {
						successor = &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{"owner": "new"}}}
						require.NoError(t, c.Create(ctx, successor))
					}
				}
				confirmed := false
				hooked := interceptor.NewClient(c, interceptor.Funcs{
					Apply: func(q context.Context, cl client.WithWatch, cfg runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
						if step == "second-apply" && h.upgradeCalls == 2 && !replaced {
							inject()
						}
						err := cl.Apply(q, cfg, opts...)
						if err == nil && step == "keep" && !replaced {
							inject()
						}
						return err
					},
					Get: func(q context.Context, cl client.WithWatch, k client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
						live, isNS := obj.(*corev1.Namespace)
						if step == "metadata" && isNS && confirmed && !replaced {
							inject()
						}
						err := cl.Get(q, k, obj, opts...)
						if isNS && live.Annotations[helm.ResourcePolicy] == helm.ResourcePolicyKeep {
							confirmed = true
						}
						return err
					},
				})
				m := New(hooked, h, logr.Discard())
				_, err := m.upgradeResources(ctx, p, tpl)
				require.True(t, replaced, "missed injection: %v", err)
				t.Logf("%s error=%v forget=%d attempts=%d", name, err, h.forgotNamespace, h.upgradeCalls)
				if successor != nil {
					var live corev1.Namespace
					require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(ns), &live))
					require.Equal(t, successor.UID, live.UID)
					require.Equal(t, successor.ResourceVersion, live.ResourceVersion)
				}
				if step != "second-apply" {
					assert.Zero(t, h.forgotNamespace)
				}
				require.ErrorIs(t, err, errProjectEnded)
				require.True(t, apierrors.IsNotFound(c.Get(ctx, client.ObjectKeyFromObject(p), new(v1alpha3.Project))))
			})
		}
	}

	for _, mode := range []string{"sync", "generation-error", "user-spec"} {
		t.Run(mode, func(t *testing.T) {
			p, ns := pair(t, mode)
			ns.Labels["extended-monitoring.deckhouse.io/enabled"] = ""
			ns.Labels["security-scanning.deckhouse.io/enabled"] = "false"
			require.NoError(t, c.Update(ctx, ns))
			writes := 0
			hooked := interceptor.NewClient(c, interceptor.Funcs{
				Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
					writes++
					if writes == 1 && mode == "user-spec" {
						edit := p.DeepCopy()
						edit.Spec.ProjectTemplateName = "user-template"
						require.NoError(t, c.Update(ctx, edit))
					}
					if writes == 2 && mode == "generation-error" {
						require.Equal(t, "2", obj.GetAnnotations()[v1alpha3.ProjectAnnotationAdoptedGeneration])
						return apierrors.NewServiceUnavailable("generation write interrupted")
					}
					return cl.Update(ctx, obj, opts...)
				},
			})
			// Simulate the previous controller's two independent writes.
			update := p.DeepCopy()
			update.Spec.ProjectTemplateName = namespacemanager.TemplateFor(ns)
			update.Spec.Parameters = namespacemanager.ParametersFor(ns, update.Spec.ProjectTemplateName)
			syncErr := hooked.Update(ctx, update)
			if syncErr == nil {
				update.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration] = "2"
				syncErr = hooked.Update(ctx, update)
			}
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(p), p))
			require.Equal(t, int64(2), p.Generation)
			switch mode {
			case "generation-error":
				require.True(t, apierrors.IsServiceUnavailable(syncErr))
				require.Equal(t, "1", p.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration])
				require.Equal(t, "secure", p.Spec.ProjectTemplateName)
			case "user-spec":
				require.True(t, apierrors.IsConflict(syncErr))
				require.Equal(t, "user-template", p.Spec.ProjectTemplateName)
			case "sync":
				require.NoError(t, syncErr)
				require.Equal(t, "2", p.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration])
				require.Equal(t, true, p.Spec.Parameters["extendedMonitoringEnabled"])
				require.Equal(t, true, p.Spec.Parameters["securityScanningEnabled"])
				ns.Labels["extended-monitoring.deckhouse.io/enabled"] = "false"
				ns.Labels["security-scanning.deckhouse.io/enabled"] = ""
				require.NoError(t, c.Update(ctx, ns))
			}
			m := New(c, &fakeHelmClient{}, logr.Discard())
			initial := p.DeepCopy()
			for range 2 {
				_, err := m.Handle(ctx, p)
				require.NoError(t, err)
				require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(p), p))
				var live corev1.Namespace
				require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(ns), &live))
				switch mode {
				case "sync":
					require.Equal(t, int64(3), p.Generation)
					require.Equal(t, "3", p.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration])
					require.Equal(t, v1alpha3.ProjectSpec{ManagementMode: "Namespace"}, p.Spec)
					require.True(t, p.IsConditionTrue(v1alpha3.ProjectConditionManagementModeReady))
					require.Equal(t, "true", live.Labels[v1alpha3.LabelManagedThroughNamespace])
				case "user-spec":
					require.Equal(t, initial.Spec, p.Spec)
					require.False(t, p.ManagedThroughNamespace())
					require.NotContains(t, live.Labels, v1alpha3.LabelManagedThroughNamespace)
				case "generation-error":
					require.Equal(t, "1", p.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration])
					require.True(t, p.IsConditionFalse(v1alpha3.ProjectConditionManagementModeReady))
					require.True(t, p.ManagedThroughNamespace())
					require.Equal(t, initial.Spec, p.Spec)
				}
				if mode == "user-spec" {
					break
				}
			}
		})
	}

	for _, tc := range []struct {
		name     string
		owners   []string
		preserve bool
	}{
		{"absent", nil, false},
		{"release", []string{mainNamespaceFieldOwner}, false},
		{"dedicated", []string{keepFieldOwner}, false},
		{"during-handover", []string{mainNamespaceFieldOwner, keepFieldOwner}, false},
		{"creation", []string{mainNamespaceCreateFieldOwner, mainNamespaceFieldOwner}, false},
		{"creation-dedicated", []string{mainNamespaceCreateFieldOwner, keepFieldOwner}, false},
		{"concurrent-helm", []string{mainNamespaceFieldOwner}, true},
		{"helm", []string{"helm"}, true},
		{"external", []string{"owner"}, true},
		{"shared-old", []string{mainNamespaceFieldOwner, "helm"}, true},
		{"shared-new", []string{keepFieldOwner, "helm"}, true},
		{"unknown", []string{"unrecorded"}, true},
	} {
		t.Run("migrate-keep-"+tc.name, func(t *testing.T) {
			name := "keep-" + tc.name
			p, ns := pair(t, name)
			ns.Labels[v1alpha3.ResourceLabelProject] = name
			ns.Labels[v1alpha3.ResourceLabelTemplate] = "simple"
			ns.Annotations[helm.ResourceAnnotationReleaseName] = "external"
			ns.Annotations["meta.helm.sh/release-namespace"] = "external-system"
			require.NoError(t, c.Update(ctx, ns))
			for _, owner := range tc.owners {
				_, err := kube.CoreV1().Namespaces().Apply(ctx, coreapply.Namespace(name).WithAnnotations(map[string]string{helm.ResourcePolicy: helm.ResourcePolicyKeep}), metav1.ApplyOptions{FieldManager: owner, Force: true})
				require.NoError(t, err)
			}
			key := client.ObjectKeyFromObject(ns)
			live := new(corev1.Namespace)
			require.NoError(t, c.Get(ctx, key, live))
			owners := func(n *corev1.Namespace) []string {
				var owners []string
				for _, e := range n.ManagedFields {
					fields := fieldpath.NewSet()
					require.NoError(t, fields.FromJSON(bytes.NewReader(e.FieldsV1.Raw)))
					if fields.Has(fieldpath.MakePathOrDie("metadata", "annotations", helm.ResourcePolicy)) {
						owners = append(owners, e.Manager)
					}
				}
				return owners
			}
			require.ElementsMatch(t, tc.owners, owners(live))
			reader := client.Reader(c)
			if tc.name == "unknown" {
				reader = interceptor.NewClient(c, interceptor.Funcs{Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					err := cl.Get(ctx, key, obj, opts...)
					if _, ok := obj.(*corev1.Namespace); ok {
						obj.SetManagedFields(nil)
					}
					return err
				}})
			}
			h := &fakeHelmClient{noRelease: true}
			writer := client.Client(c)
			expected := tc.owners
			if tc.name == "concurrent-helm" {
				// The API has accepted the same value from Helm after our GET.
				// A stale removal must fail and the retry must retain both owners.
				writer = interceptor.NewClient(c, interceptor.Funcs{Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
					if _, ok := obj.(*corev1.Namespace); ok && len(expected) == 1 {
						_, err := kube.CoreV1().Namespaces().Apply(ctx, coreapply.Namespace(name).WithAnnotations(map[string]string{helm.ResourcePolicy: helm.ResourcePolicyKeep}), metav1.ApplyOptions{FieldManager: "helm"})
						require.NoError(t, err)
						expected = append(expected, "helm")
						err = cl.Update(ctx, obj, opts...)
						require.True(t, apierrors.IsConflict(err), "%v", err)
						return err
					}
					return cl.Update(ctx, obj, opts...)
				}})
			}
			m := New(writer, h, logr.Discard(), WithAPIReader(reader))
			for range 2 {
				_, err := m.Handle(ctx, p)
				require.NoError(t, err)
				require.NoError(t, c.Get(ctx, key, p))
			}
			require.Equal(t, "Namespace", p.Spec.ManagementMode)
			require.Equal(t, "Deployed", p.Status.State)
			require.NoError(t, c.Get(ctx, key, live))
			require.Equal(t, ns.UID, live.UID)
			require.Equal(t, "external", live.Annotations[helm.ResourceAnnotationReleaseName])
			require.Equal(t, "external-system", live.Annotations["meta.helm.sh/release-namespace"])
			if tc.preserve {
				require.Equal(t, helm.ResourcePolicyKeep, live.Annotations[helm.ResourcePolicy])
				require.ElementsMatch(t, expected, owners(live))
			} else {
				require.NotContains(t, live.Annotations, helm.ResourcePolicy)
				require.Empty(t, owners(live))
			}
			require.Zero(t, h.upgradeCalls)
			require.Zero(t, h.deleteCalls)
			t.Logf("keep before %v after %v, namespace UID %s", tc.owners, owners(live), live.UID)
		})
	}

	for _, automatic := range []bool{true, false} {
		for _, checkpoint := range []string{"before", "after-get", "before-write"} {
			name := fmt.Sprintf("transfer-%t-%s", automatic, checkpoint)
			t.Run(name, func(t *testing.T) {
				p, ns := pair(t, name)
				ns.Labels[v1alpha3.ResourceLabelProject] = name
				require.NoError(t, c.Update(ctx, ns))
				require.NoError(t, namespacemanager.ConfirmNamespace(ctx, c, p, ns))
				// The transfer starts from the registered pair, never from a
				// legacy object whose migration has not yet completed.
				p.Spec = v1alpha3.ProjectSpec{ManagementMode: v1alpha3.ManagementModeNamespace}
				require.NoError(t, c.Update(ctx, p))
				p.Spec.ProjectTemplateName = "simple"
				template := &v1alpha2.ProjectTemplate{ObjectMeta: metav1.ObjectMeta{Name: "simple", UID: "current", Generation: 1}}
				p.Spec.ManagementMode = v1alpha3.ManagementModeProject
				p.Annotations[v1alpha3.ProjectAnnotationPromotion] = namespacemanager.PromotionRecord(p, ns, template, p.Spec, automatic)
				// Supply the admission prerequisites. All reads and conditional
				// writes of the tested pair go to the local API server.
				keyReader := interceptor.NewClient(c, interceptor.Funcs{Get: func(ctx context.Context, cl client.WithWatch, k client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					switch o := obj.(type) {
					case *admission.ValidatingWebhookConfiguration:
						o.Webhooks = []admission.ValidatingWebhook{{Name: "project-return.multitenancy-webhook.deckhouse.io", FailurePolicy: ptr.To(admission.Fail), ClientConfig: admission.WebhookClientConfig{CABundle: []byte("local"), Service: &admission.ServiceReference{Namespace: returnNamespace, Name: "multitenancy-manager", Path: ptr.To(ReturnWebhookPath)}}}}
						return nil
					case *corev1.Secret:
						if k.Name == returnKeyName && k.Namespace == returnNamespace {
							o.Immutable = ptr.To(true)
							o.Data = map[string][]byte{"key": make([]byte, 32)}
							return nil
						}
					}
					return cl.Get(ctx, k, obj, opts...)
				}})
				p.Annotations[v1alpha3.ProjectAnnotationReleased] = p.ReleaseMarker("promoting", string(ns.UID))
				ticket := promotionTicket{Actor: authentication.UserInfo{Username: "operator"}, Version: "v1alpha3", Target: p.Spec, Plan: promotionPlan{Project: string(p.UID), Namespace: string(ns.UID), Version: p.ResourceVersion, Selection: p.Annotations[v1alpha3.ProjectAnnotationPromotion]}}
				h := &fakeHelmClient{noRelease: true}
				rendered, e := renderTransfer(h, p, ns, template)
				require.NoError(t, e)
				require.NoError(t, ticket.inventory(ctx, c, rendered))
				aead, e := ticketCipher(ctx, keyReader)
				require.NoError(t, e)
				p.Annotations[v1alpha3.ProjectAnnotationPromotionReceipt], e = ticket.seal(aead)
				require.NoError(t, e)
				require.NoError(t, c.Update(ctx, p))
				lastRV := p.ResourceVersion
				var accepted, conflict, deleted bool
				remove := func() {
					require.NoError(t, c.Delete(ctx, ns))
					accepted = true
				}
				if checkpoint == "before" {
					remove()
				}
				hooked := interceptor.NewClient(keyReader, interceptor.Funcs{
					Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
						if target, ok := obj.(*v1alpha2.ProjectTemplate); ok {
							*target = *template
							return nil
						}
						err := cl.Get(ctx, key, obj, opts...)
						if _, ok := obj.(*corev1.Namespace); ok && !accepted && checkpoint == "after-get" && err == nil {
							remove()
						}
						return err
					},
					Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
						if cur, ok := obj.(*v1alpha3.Project); ok {
							require.Equal(t, p.UID, cur.UID)
							require.Equal(t, lastRV, cur.ResourceVersion)
							require.Equal(t, p.Spec, cur.Spec)
							require.NoError(t, cl.Update(ctx, cur, opts...))
							lastRV = cur.ResourceVersion
							return nil
						}
						require.IsType(t, &corev1.Namespace{}, obj)
						if !accepted {
							remove()
						}
						err := cl.Update(ctx, obj, opts...)
						require.True(t, apierrors.IsConflict(err), "%v", err)
						conflict = true
						return err
					},
					Create: func(_ context.Context, _ client.WithWatch, obj client.Object, _ ...client.CreateOption) error {
						if sar, ok := obj.(*authorization.SubjectAccessReview); ok {
							sar.Status.Allowed = true
							return nil
						}
						return fmt.Errorf("unexpected create of %T", obj)
					},
					Delete: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
						require.IsType(t, &v1alpha3.Project{}, obj)
						pre := (new(client.DeleteOptions).ApplyOptions(opts)).Preconditions
						require.NotNil(t, pre)
						require.Equal(t, &p.UID, pre.UID)
						require.Equal(t, &lastRV, pre.ResourceVersion)
						deleted = true
						return cl.Delete(ctx, obj, opts...)
					},
				})
				m := New(hooked, h, logr.Discard(), WithAPIReader(hooked))
				_, err := m.Handle(ctx, p.DeepCopy())
				require.NoError(t, err)
				require.True(t, deleted)
				require.Equal(t, checkpoint != "before", conflict)
				require.Zero(t, h.upgradeCalls)
				require.Zero(t, h.deleteCalls)
				require.True(t, apierrors.IsNotFound(c.Get(ctx, client.ObjectKeyFromObject(p), new(v1alpha3.Project))))
				t.Logf("accepted namespace DELETE, stale update conflict=%t, retired only Project UID=%s RV=%s", conflict, p.UID, p.ResourceVersion)
			})
		}
	}

	for _, firstPN := range []bool{false, true} {
		for _, atUpdate := range []bool{false, true} {
			name := fmt.Sprintf("pn-%t-update-%t", firstPN, atUpdate)
			t.Run(name, func(t *testing.T) {
				p, ns := pair(t, name)
				pn := &v1alpha3.ProjectNamespace{ObjectMeta: metav1.ObjectMeta{Name: "extra", Namespace: name}, Spec: v1alpha3.ProjectNamespaceSpec{Name: "extra"}}
				if firstPN {
					require.NoError(t, c.Create(ctx, pn))
				} else {
					p.Spec.ProjectTemplateName = "default"
					require.NoError(t, c.Update(ctx, p))
					require.Equal(t, int64(2), p.Generation)
				}
				var deleted, conflict, checkedUID bool
				var reads int
				remove := func() {
					require.NoError(t, c.Delete(ctx, ns))
					current := new(corev1.Namespace)
					require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(ns), current))
					require.NotNil(t, current.DeletionTimestamp)
					deleted = true
				}
				hooked := interceptor.NewClient(c, interceptor.Funcs{
					Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
						err := cl.Get(ctx, key, obj, opts...)
						if _, ok := obj.(*corev1.Namespace); ok && key.Name == name && err == nil {
							reads++
							if !deleted && !atUpdate {
								remove()
							}
						}
						return err
					},
					Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
						if _, ok := obj.(*corev1.Namespace); ok {
							if !deleted {
								remove()
							}
							err := cl.Update(ctx, obj, opts...)
							require.True(t, apierrors.IsConflict(err), "stale update: %v", err)
							t.Logf("namespace UPDATE rejected with conflict: %v", err)
							conflict = true
							return err
						}
						return cl.Update(ctx, obj, opts...)
					},
					Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
						if _, ok := obj.(*corev1.Namespace); ok {
							t.Errorf("unexpected namespace CREATE %s, DELETE accepted=%t", obj.GetName(), deleted)
						}
						return cl.Create(ctx, obj, opts...)
					},
					Delete: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
						options := new(client.DeleteOptions).ApplyOptions(opts)
						require.NotNil(t, options.Preconditions)
						require.Equal(t, &p.UID, options.Preconditions.UID)
						checkedUID = true
						return cl.Delete(ctx, obj, opts...)
					},
				})
				if firstPN {
					r := projectnamespace.Reconciler{Client: hooked}
					_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pn)})
					require.NoError(t, err)
				} else {
					stop, err := namespacemanager.LeaveMode(ctx, hooked, hooked, p)
					require.NoError(t, err)
					require.True(t, stop)
				}
				require.True(t, deleted && checkedUID)
				require.GreaterOrEqual(t, reads, 2)
				if atUpdate {
					require.True(t, conflict)
				}
				require.True(t, apierrors.IsNotFound(c.Get(ctx, client.ObjectKeyFromObject(p), new(v1alpha3.Project))))
				require.True(t, apierrors.IsNotFound(c.Get(ctx, client.ObjectKey{Name: name + "-extra"}, new(corev1.Namespace))))
				t.Logf("live reads=%d conflict=%t checked DELETE UID=%t", reads, conflict, checkedUID)
			})
		}
	}

	for _, action := range []string{"gone", "replace", "concurrent"} {
		t.Run("apply-"+action, func(t *testing.T) {
			p, ns := pair(t, "ssa-"+action)
			var expected corev1.Namespace
			var applyErr error
			hooked := interceptor.NewClient(c, interceptor.Funcs{
				Apply: func(ctx context.Context, cl client.WithWatch, config runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
					if action != "concurrent" {
						require.NoError(t, c.Delete(ctx, ns))
						current, err := kube.CoreV1().Namespaces().Get(ctx, ns.Name, metav1.GetOptions{})
						require.NoError(t, err)
						// envtest runs no namespace controller.
						current.Spec.Finalizers = nil
						_, err = kube.CoreV1().Namespaces().Finalize(ctx, current, metav1.UpdateOptions{})
						require.NoError(t, err)
						if action == "gone" {
							applyErr = cl.Apply(ctx, config, opts...)
							return applyErr
						}
						fresh := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns.Name, Labels: map[string]string{"owner": "new"}}}
						require.NoError(t, c.Create(ctx, fresh))
						require.NotEqual(t, ns.UID, fresh.UID)
					} else {
						ns.Labels["owner"] = "concurrent"
						require.NoError(t, c.Update(ctx, ns))
					}
					require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(ns), &expected))
					applyErr = cl.Apply(ctx, config, opts...)
					return applyErr
				},
			})
			m := New(hooked, &fakeHelmClient{}, logr.Discard())
			m.apiReader = c
			desired := renderedAdoptedNamespace()
			desired.SetName(ns.Name)
			err := m.applyNamespaceAs(ctx, p, desired, ns.UID, mainNamespaceFieldOwner)
			require.Error(t, err)
			if action == "gone" {
				require.Error(t, applyErr)
				require.True(t, apierrors.IsNotFound(c.Get(ctx, client.ObjectKeyFromObject(ns), new(corev1.Namespace))))
				return
			}
			require.True(t, apierrors.IsConflict(applyErr), "server rejected stale SSA: %v", applyErr)
			var got corev1.Namespace
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(ns), &got))
			require.Equal(t, expected, got)
			t.Logf("SSA conflict, live UID=%s RV=%s unchanged: %v", got.UID, got.ResourceVersion, applyErr)
		})
	}
}

// Deny only the link UPDATE of this UID. A replacement with the same name
// must be able to register while this policy remains in effect.
func denyFirstNamespaceLink(t *testing.T, kube kubernetes.Interface, ns *corev1.Namespace, reason metav1.StatusReason) {
	t.Helper()
	ctx := t.Context()
	api := kube.AdmissionregistrationV1()
	policy := &admission.ValidatingAdmissionPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: ns.Name},
		Spec: admission.ValidatingAdmissionPolicySpec{
			MatchConstraints: &admission.MatchResources{ResourceRules: []admission.NamedRuleWithOperations{{
				ResourceNames: []string{ns.Name},
				RuleWithOperations: admission.RuleWithOperations{
					Operations: []admission.OperationType{admission.Update},
					Rule:       admission.Rule{APIGroups: []string{""}, APIVersions: []string{"v1"}, Resources: []string{"namespaces"}},
				},
			}}},
			Validations: []admission.Validation{{
				Expression: fmt.Sprintf("oldObject.metadata.uid != '%s' || !('%s' in object.metadata.labels)", ns.UID, v1alpha3.ResourceLabelProject),
				Reason:     &reason, Message: "deny initial link",
			}},
		},
	}
	_, err := api.ValidatingAdmissionPolicies().Create(ctx, policy, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = api.ValidatingAdmissionPolicyBindings().Create(ctx, &admission.ValidatingAdmissionPolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Name: ns.Name},
		Spec:       admission.ValidatingAdmissionPolicyBindingSpec{PolicyName: ns.Name, ValidationActions: []admission.ValidationAction{admission.Deny}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	original, err := kube.CoreV1().Namespaces().Get(ctx, ns.Name, metav1.GetOptions{})
	require.NoError(t, err)
	original.Labels[v1alpha3.ResourceLabelProject] = ns.Name
	require.Eventually(t, func() bool {
		_, err := kube.CoreV1().Namespaces().Update(ctx, original, metav1.UpdateOptions{DryRun: []string{metav1.DryRunAll}})
		return apierrors.ReasonForError(err) == reason && strings.Contains(err.Error(), "deny initial link")
	}, 10*time.Second, 100*time.Millisecond)
}

// Store a Project while the previous schema still permits parameters with an
// explicitly empty template. Upgrade the schema before the first reconcile.
func TestLegacyTemplateBeforeFirstUpdate(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("local envtest binaries are required")
	}
	data, err := os.ReadFile("../../../../../../crds/projects.yaml")
	require.NoError(t, err)
	var crd ext.CustomResourceDefinition
	require.NoError(t, yaml.Unmarshal(data, &crd))
	current := crd.DeepCopy()
	for i := range crd.Spec.Versions {
		props := crd.Spec.Versions[i].Schema.OpenAPIV3Schema.Properties
		spec := props["spec"]
		spec.AnyOf = nil
		props["spec"] = spec
	}
	env := &envtest.Environment{UseExistingCluster: ptr.To(false), CRDs: []*ext.CustomResourceDefinition{&crd}}
	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, env.Stop()) })
	scheme := runtime.NewScheme()
	require.NoError(t, ext.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, v1alpha3.AddToScheme(scheme))
	c, err := client.NewWithWatch(cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)
	ctx := t.Context()
	p := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "legacy-empty"}, Spec: v1alpha3.ProjectSpec{Parameters: map[string]any{"requiredRequests": false}}}
	require.NoError(t, c.Create(ctx, p))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(current), &crd))
	crd.Spec.Versions = current.Spec.Versions
	require.NoError(t, c.Update(ctx, &crd))
	require.Eventually(t, func() bool {
		probe := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "probe"}, Spec: p.Spec}
		return apierrors.IsInvalid(c.Create(ctx, probe, client.DryRunAll))
	}, 10*time.Second, 100*time.Millisecond)
	first := true
	writer := interceptor.NewClient(c, interceptor.Funcs{Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
		if first {
			first = false
			require.Equal(t, MinimalTemplate, obj.(*v1alpha3.Project).Spec.ProjectTemplateName, "normalize on or before the first metadata write, independently of API validation ratcheting")
		}
		return cl.Update(ctx, obj, opts...)
	}})
	m := New(writer, &fakeHelmClient{}, logr.Discard())
	// This isolated API has no template CRD. Stop at template resolution.
	_, err = m.Handle(ctx, p)
	require.ErrorContains(t, err, "project template")
	require.False(t, first)
	saved := new(v1alpha3.Project)
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(p), saved))
	require.Equal(t, MinimalTemplate, saved.Spec.ProjectTemplateName)
	require.Equal(t, false, saved.Spec.Parameters["requiredRequests"])
	require.Contains(t, saved.Finalizers, v1alpha3.ProjectFinalizer)
}

// A metadata-only update can persist the defaults and pruning of the serving
// schema. The namespace link must be recoverable without adopting a new UID.
func TestNamespaceLinkAfterMetadataWrite(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("local envtest binaries are required")
	}
	env := &envtest.Environment{
		UseExistingCluster:    ptr.To(false),
		CRDDirectoryPaths:     []string{"../../../../../../crds/projects.yaml", "../../../../../../crds/projectnamespaces.yaml"},
		ErrorIfCRDPathMissing: true,
	}
	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, env.Stop()) })
	scheme := runtime.NewScheme()
	require.NoError(t, ext.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, v1alpha3.AddToScheme(scheme))
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)
	ctx := t.Context()
	m := New(c, &fakeHelmClient{}, logr.Discard())
	get := func(name string) *v1alpha3.Project {
		t.Helper()
		p := new(v1alpha3.Project)
		require.NoError(t, c.Get(ctx, client.ObjectKey{Name: name}, p))
		return p
	}
	for _, name := range []string{"edited", "untouched"} {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
		require.NoError(t, c.Create(ctx, ns))
		_, err = namespacemanager.New(c, logr.Discard()).Adopt(ctx, ns)
		require.NoError(t, err)
		_, err = m.Handle(ctx, get(name))
		require.NoError(t, err)
		require.True(t, confirmedRelease(get(name)))
	}
	orig := get("edited")
	current := new(ext.CustomResourceDefinition)
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: "projects.deckhouse.io"}, current))
	legacy := current.DeepCopy()
	for i := range legacy.Spec.Versions {
		v := &legacy.Spec.Versions[i]
		if !v.Storage {
			continue
		}
		root := v.Schema.OpenAPIV3Schema
		root.XValidations = slices.DeleteFunc(root.XValidations, func(rule ext.ValidationRule) bool { return strings.Contains(rule.Rule, "managementMode") })
		spec := root.Properties["spec"]
		delete(spec.Properties, "managementMode")
		tpl := spec.Properties["projectTemplateName"]
		tpl.Default = &ext.JSON{Raw: []byte(`"simple"`)}
		spec.Properties["projectTemplateName"] = tpl
		delete(root.Properties["status"].Properties, "namespaceUID")
	}
	change := func(next *ext.CustomResourceDefinition, mode string) {
		t.Helper()
		live := new(ext.CustomResourceDefinition)
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(current), live))
		live.Spec.Versions = next.Spec.Versions
		require.NoError(t, c.Update(ctx, live))
		require.Eventually(t, func() bool { return get("untouched").Spec.ManagementMode == mode }, 10*time.Second, 100*time.Millisecond)
	}
	change(legacy, "")
	edited := get("edited")
	before := edited.DeepCopy()
	edited.Labels["example.com/team"] = "one"
	require.NoError(t, c.Patch(ctx, edited, client.MergeFrom(before)))
	change(current, v1alpha3.ManagementModeNamespace)
	pruned := get("edited")
	require.Empty(t, pruned.Spec.ManagementMode)
	require.Empty(t, pruned.Status.NamespaceUID)
	require.Equal(t, MinimalTemplate, pruned.Spec.ProjectTemplateName)
	require.Equal(t, orig.Generation, pruned.Generation)
	require.True(t, get("untouched").RecognizesNamespaceMode())
	for range 2 {
		_, err = m.Handle(ctx, get("edited"))
		require.NoError(t, err)
	}
	restored := get("edited")
	require.True(t, confirmedRelease(restored))
	require.True(t, restored.RecognizesNamespaceMode())
	require.Equal(t, orig.Spec, restored.Spec)
	require.Equal(t, orig.Status.NamespaceUID, restored.Status.NamespaceUID)
	require.Equal(t, orig.UID, restored.UID)
	require.Equal(t, orig.Annotations[v1alpha3.ProjectAnnotationReleased], restored.Annotations[v1alpha3.ProjectAnnotationReleased])
	require.Equal(t, "one", restored.Labels["example.com/team"])
}
