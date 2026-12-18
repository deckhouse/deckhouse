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
	"fmt"
	"os"
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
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

	"controller/apis/deckhouse.io/v1alpha1"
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
	c, err := client.NewWithWatch(cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)
	kube, err := kubernetes.NewForConfig(cfg)
	require.NoError(t, err)
	ctx := t.Context()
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

	for _, mode := range []string{"sync", "lost-response", "user-spec"} {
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
					if writes == 1 && mode == "lost-response" {
						require.NoError(t, cl.Update(ctx, obj, opts...))
						return apierrors.NewServiceUnavailable("response lost after persisting project")
					}
					return cl.Update(ctx, obj, opts...)
				},
			})
			_, syncErr := namespacemanager.ReconcileMode(ctx, hooked, c, logr.Discard(), p)
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(p), p))
			require.Equal(t, int64(2), p.Generation)
			require.Equal(t, 1, writes)
			switch mode {
			case "lost-response":
				require.True(t, apierrors.IsServiceUnavailable(syncErr))
				require.Equal(t, "2", p.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration])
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
			rv := p.ResourceVersion
			spec := p.DeepCopy().Spec
			for range 2 {
				stopped, err := namespacemanager.ReconcileMode(ctx, c, c, logr.Discard(), p)
				require.NoError(t, err)
				require.False(t, stopped)
				require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(p), p))
				require.Equal(t, spec, p.Spec)
				require.Equal(t, mode != "user-spec", p.ManagedThroughNamespace())
				live := new(corev1.Namespace)
				require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(ns), live))
				require.Equal(t, mode != "user-spec", live.Labels[v1alpha3.LabelManagedThroughNamespace] == "true")
				if mode != "user-spec" {
					require.Equal(t, rv, p.ResourceVersion)
				}
			}
		})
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
					stop, err := namespacemanager.ReconcileMode(ctx, hooked, hooked, logr.Discard(), p)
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
