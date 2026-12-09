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

package controllers

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strings"
	"sync"

	"github.com/prometheus/client_golang/prometheus"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"controller/api/v1alpha1"
	"controller/internal/engine"
	"controller/internal/jsonpath"
	"controller/internal/naming"
	"controller/internal/resolve"
)

// referenceUnbound is the series the GrantableClusterResourceReferenceUnbound alert reads: one per
// GrantableClusterResourceReference whose GrantableClusterResourceDefinition does not exist. A
// reference is shipped by the module that uses the resource, the definition by the module that owns
// it, so an unbound reference means the two disagree on the name (or the owner is not installed) and
// the fields the reference registers are neither checked nor defaulted. module is the module that
// shipped the reference, empty when it cannot be told.
var referenceUnbound = prometheus.NewGaugeVec(prometheus.GaugeOpts{
	Name: "d8_multitenancy_grantable_reference_unbound",
	Help: "A GrantableClusterResourceReference names a GrantableClusterResourceDefinition that does not exist.",
}, []string{"reference", "grantable_name", "module"})

func init() {
	metrics.Registry.MustRegister(referenceUnbound)
}

// helmReleaseNameAnnotation names the Helm release of an object; a Deckhouse module installs its
// templates as a release named after the module.
const helmReleaseNameAnnotation = "meta.helm.sh/release-name"

// referenceModule is the module that shipped the reference: the module label every module template
// carries (helm_lib_module_labels), else the Helm release name, else empty.
func referenceModule(ref *v1alpha1.GrantableClusterResourceReference) string {
	if m := ref.Labels[naming.ModuleLabel]; m != "" {
		return m
	}
	return ref.Annotations[helmReleaseNameAnnotation]
}

// publishedUnbound holds the labels of the series published for each unbound reference, so a
// reconcile that changes nothing keeps the series in place: dropping and re-adding it could let a
// scrape miss it and reset the pending time of the alert.
var publishedUnbound = struct {
	sync.Mutex
	labels map[string]prometheus.Labels
}{labels: map[string]prometheus.Labels{}}

// publishReferenceBinding sets the series of the reference: 1 when unbound, none when bound. The old
// series of the reference is dropped only when its labels change (a new definition name or module)
// or when the reference is bound.
func publishReferenceBinding(ref *v1alpha1.GrantableClusterResourceReference, bound bool) {
	var want prometheus.Labels
	if !bound {
		want = prometheus.Labels{
			"reference":      ref.Name,
			"grantable_name": ref.Spec.GrantableClusterResourceName,
			"module":         referenceModule(ref),
		}
	}

	publishedUnbound.Lock()
	defer publishedUnbound.Unlock()
	if prev, ok := publishedUnbound.labels[ref.Name]; !ok || !maps.Equal(prev, want) {
		referenceUnbound.DeletePartialMatch(prometheus.Labels{"reference": ref.Name})
		delete(publishedUnbound.labels, ref.Name)
	}
	if want == nil {
		return
	}
	referenceUnbound.With(want).Set(1)
	publishedUnbound.labels[ref.Name] = want
}

// clearReferenceBinding drops the series of the reference, for a reference that is gone.
func clearReferenceBinding(name string) {
	publishedUnbound.Lock()
	defer publishedUnbound.Unlock()
	referenceUnbound.DeletePartialMatch(prometheus.Labels{"reference": name})
	delete(publishedUnbound.labels, name)
}

// ReferenceReconciler keeps GrantableClusterResourceReference.status.bound in sync with whether the
// named GrantableClusterResourceDefinition exists, and reports in FieldPathsValid whether the stored
// spec passes the rules the GrantableClusterResourceReference webhook enforces. That webhook runs
// with failurePolicy: Ignore and ratchets on UPDATE, so an invalid reference can be stored; this
// condition is where it shows.
type ReferenceReconciler struct {
	client.Client
	// Factory must be the one /is-granted and /defaults use, so a path is judged as they read it.
	Factory jsonpath.Factory
}

// Reconcile sets the reference's Bound and FieldPathsValid status.
func (r *ReferenceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	ref := &v1alpha1.GrantableClusterResourceReference{}
	if err := r.Get(ctx, req.NamespacedName, ref); err != nil {
		if k8serrors.IsNotFound(err) {
			clearReferenceBinding(req.Name)
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	def := &v1alpha1.GrantableClusterResourceDefinition{}
	err := r.Get(ctx, types.NamespacedName{Name: ref.Spec.GrantableClusterResourceName}, def)
	bound := err == nil
	if err != nil && !k8serrors.IsNotFound(err) {
		return ctrl.Result{}, fmt.Errorf("get definition %s: %w", ref.Spec.GrantableClusterResourceName, err)
	}

	cond := metav1.Condition{Type: "Bound", ObservedGeneration: ref.Generation}
	if bound {
		cond.Status = metav1.ConditionTrue
		cond.Reason = "Resolved"
		cond.Message = fmt.Sprintf("GrantableClusterResourceDefinition %q exists.", ref.Spec.GrantableClusterResourceName)
	} else {
		cond.Status = metav1.ConditionFalse
		cond.Reason = "UnknownResource"
		cond.Message = fmt.Sprintf("GrantableClusterResourceDefinition %q not found.", ref.Spec.GrantableClusterResourceName)
	}

	// The whole object, without ratcheting: the webhook forgives what it saw before, this does not.
	valid := metav1.Condition{Type: "FieldPathsValid", ObservedGeneration: ref.Generation}
	if problems := engine.ReferenceProblems(r.Factory, ref.Spec); len(problems) > 0 {
		valid.Status = metav1.ConditionFalse
		valid.Reason = "InvalidFieldPaths"
		valid.Message = strings.Join(problems, "; ")
	} else {
		valid.Status = metav1.ConditionTrue
		valid.Reason = "Valid"
		valid.Message = "All fieldPaths are valid and cover spec.rule."
	}

	// The metric goes before the status write: it reflects the cluster, not whether the status got
	// through, and a failed write is retried anyway. A reference being deleted (held by a finalizer)
	// is on its way out, nothing to alert on.
	publishReferenceBinding(ref, bound || ref.DeletionTimestamp != nil)

	ref.Status.Bound = bound
	ref.Status.ObservedGeneration = ref.Generation
	apimeta.SetStatusCondition(&ref.Status.Conditions, cond)
	apimeta.SetStatusCondition(&ref.Status.Conditions, valid)
	if err := r.Status().Update(ctx, ref); err != nil {
		return ctrl.Result{}, fmt.Errorf("update reference status: %w", err)
	}
	return ctrl.Result{}, nil
}

// SetupWithManager wires the reference reconciler; a definition change re-evaluates references naming it.
func (r *ReferenceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	enqueueNamingRefs := handler.EnqueueRequestsFromMapFunc(
		func(ctx context.Context, obj client.Object) []reconcile.Request {
			refList := &v1alpha1.GrantableClusterResourceReferenceList{}
			if err := r.List(ctx, refList); err != nil {
				return nil
			}
			var reqs []reconcile.Request
			for i := range refList.Items {
				if refList.Items[i].Spec.GrantableClusterResourceName == obj.GetName() {
					reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Name: refList.Items[i].Name}})
				}
			}
			return reqs
		},
	)
	return ctrl.NewControllerManagedBy(mgr).
		For(&v1alpha1.GrantableClusterResourceReference{}).
		Watches(&v1alpha1.GrantableClusterResourceDefinition{}, enqueueNamingRefs).
		Named("reference-binding").
		Complete(r)
}

// DefinitionReconciler maintains GrantableClusterResourceDefinition.status.references — the reverse
// index of references bound to it — and reports whether the stored spec passes the rules the
// GrantableClusterResourceDefinition webhook enforces: GrantedResourceValid for the scope of
// spec.grantedResource, CatalogFieldsValid for spec.catalogFields. That webhook runs with
// failurePolicy: Ignore and ratchets on UPDATE, so an invalid definition can be stored; these
// conditions are where it shows.
type DefinitionReconciler struct {
	client.Client
	// Factory must be the one the catalog projection uses, so a path is judged as it is read. Required.
	Factory jsonpath.Factory
	// Mapper must be the one the catalog reconciler resolves with, so a kind is judged as it is
	// resolved. Required.
	Mapper apimeta.RESTMapper
}

// Reconcile rebuilds the definition's reference list and sets its GrantedResourceValid and
// CatalogFieldsValid conditions.
func (r *DefinitionReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	def := &v1alpha1.GrantableClusterResourceDefinition{}
	if err := r.Get(ctx, req.NamespacedName, def); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	refList := &v1alpha1.GrantableClusterResourceReferenceList{}
	if err := r.List(ctx, refList); err != nil {
		return ctrl.Result{}, fmt.Errorf("list references: %w", err)
	}
	var bindings []v1alpha1.ResourceReferenceBinding
	for i := range refList.Items {
		ref := &refList.Items[i]
		if ref.Spec.GrantableClusterResourceName != def.Name {
			continue
		}
		bindings = append(bindings, v1alpha1.ResourceReferenceBinding{
			Name:      ref.Name,
			Resources: ref.Spec.Rule.Resources,
		})
	}
	sort.Slice(bindings, func(i, j int) bool { return bindings[i].Name < bindings[j].Name })

	// The whole object, without ratcheting: the webhook forgives what it saw before, this does not.
	// A definition without catalogFields is valid too, and says so: every definition then carries the
	// condition, and a missing one can only mean "not reconciled yet".
	valid := metav1.Condition{Type: "CatalogFieldsValid", ObservedGeneration: def.Generation}
	if problems := engine.DefinitionProblems(r.Factory, def); len(problems) > 0 {
		valid.Status = metav1.ConditionFalse
		valid.Reason = "InvalidCatalogFields"
		valid.Message = strings.Join(problems, "; ")
	} else {
		valid.Status = metav1.ConditionTrue
		valid.Reason = "Valid"
		valid.Message = "All catalogFields are valid."
		if len(def.Spec.CatalogFields) == 0 {
			valid.Message = "No catalogFields are declared."
		}
	}

	granted, result := r.grantedResourceCondition(def)
	defaultFrom := r.defaultFromCondition(ctx, def)

	def.Status.References = bindings
	def.Status.ReferenceCount = len(bindings)
	def.Status.ObservedGeneration = def.Generation
	apimeta.SetStatusCondition(&def.Status.Conditions, granted)
	apimeta.SetStatusCondition(&def.Status.Conditions, valid)
	if defaultFrom != nil {
		apimeta.SetStatusCondition(&def.Status.Conditions, *defaultFrom)
	} else {
		apimeta.RemoveStatusCondition(&def.Status.Conditions, DefaultFromResolvedCondition)
	}
	if err := r.Status().Update(ctx, def); err != nil {
		return ctrl.Result{}, fmt.Errorf("update definition status: %w", err)
	}
	return result, nil
}

// grantedResourceCondition says whether spec.grantedResource can be resolved. A condition of its own,
// not a part of CatalogFieldsValid: a namespaced kind breaks the whole definition (no catalog, no
// check), not only its catalogFields, and a definition without catalogFields has it too. When the
// scope cannot be told (the kind is not served yet, discovery failed) the condition is Unknown. The
// definition is requeued after ResyncInterval whatever the answer: nothing else triggers it when the
// CRD of the kind gets installed or removed. No error is returned for an Unknown scope, so the rest
// of the status is still written.
func (r *DefinitionReconciler) grantedResourceCondition(def *v1alpha1.GrantableClusterResourceDefinition) (metav1.Condition, ctrl.Result) {
	cond := metav1.Condition{Type: "GrantedResourceValid", ObservedGeneration: def.Generation}
	problem, err := resolve.GrantedResourceProblem(r.Mapper, def)
	switch {
	case problem != "":
		cond.Status = metav1.ConditionFalse
		cond.Reason = "Namespaced"
		cond.Message = problem + ". The definition is not resolved: no project gets its catalog, and the grant webhooks skip the references to it."
	case err != nil:
		cond.Status = metav1.ConditionUnknown
		cond.Reason = "MappingFailed"
		if apimeta.IsNoMatchError(err) {
			cond.Reason = "KindNotServed"
		}
		cond.Message = err.Error()
	case def.IsValueBacked():
		cond.Status = metav1.ConditionTrue
		cond.Reason = "ValueBacked"
		cond.Message = "No grantedResource is set: the definition is value-backed."
	default:
		cond.Status = metav1.ConditionTrue
		cond.Reason = "ClusterScoped"
		gk := schema.GroupKind{Group: def.Spec.GrantedResource.APIGroup, Kind: def.Spec.GrantedResource.Kind}
		cond.Message = fmt.Sprintf("grantedResource %s is cluster-scoped.", gk)
	}
	return cond, ctrl.Result{RequeueAfter: ResyncInterval}
}

const DefaultFromResolvedCondition = "DefaultFromResolved"

func (r *DefinitionReconciler) defaultFromCondition(ctx context.Context, def *v1alpha1.GrantableClusterResourceDefinition) *metav1.Condition {
	keys := resolve.DefaultFromKeys(def.Spec.DefaultFrom)
	if len(keys) == 0 || def.IsValueBacked() {
		return nil
	}
	cond := &metav1.Condition{Type: DefaultFromResolvedCondition, ObservedGeneration: def.Generation}
	kind := def.Spec.GrantedResource.Kind
	found, err := resolve.FindClusterDefault(ctx, r.Client, r.Mapper, def)
	switch {
	case err != nil:
		cond.Status = metav1.ConditionUnknown
		cond.Reason = "ListFailed"
		cond.Message = fmt.Sprintf("The %s objects cannot be read to find the cluster-wide default: %v", kind, err)
	case len(found.Marked) == 0:
		cond.Status = metav1.ConditionFalse
		cond.Reason = "NoDefault"
		cond.Message = fmt.Sprintf("No %s has %s set to \"true\". A project gets a default only from a ClusterResourceGrantPolicy.",
			kind, annotationList(keys))
	case len(found.Marked) == 1:
		cond.Status = metav1.ConditionTrue
		cond.Reason = "Found"
		cond.Message = fmt.Sprintf("%s %q is the cluster-wide default. A project uses it when no ClusterResourceGrantPolicy sets a default for the project and the project may use it.",
			kind, found.Name)
	default:
		cond.Status = metav1.ConditionTrue
		cond.Reason = "SeveralDefaults"
		cond.Message = fmt.Sprintf("%d %s objects are marked as the cluster-wide default: %s. The newest, %q, is used, as Kubernetes does for StorageClass. A project uses it when no ClusterResourceGrantPolicy sets a default for the project and the project may use it.",
			len(found.Marked), kind, strings.Join(found.Marked, ", "), found.Name)
	}
	return cond
}

func annotationList(keys []string) string {
	if len(keys) == 1 {
		return "the annotation " + keys[0]
	}
	return "any of the annotations " + strings.Join(keys, ", ")
}

// SetupWithManager wires the definition reconciler; a reference change re-evaluates the definition it names.
func (r *DefinitionReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.Factory == nil || r.Mapper == nil {
		return errors.New("definition reconciler: Factory and Mapper are required")
	}
	enqueueNamedDef := handler.EnqueueRequestsFromMapFunc(
		func(ctx context.Context, obj client.Object) []reconcile.Request {
			ref, ok := obj.(*v1alpha1.GrantableClusterResourceReference)
			if !ok || ref.Spec.GrantableClusterResourceName == "" {
				return nil
			}
			return []reconcile.Request{{NamespacedName: types.NamespacedName{Name: ref.Spec.GrantableClusterResourceName}}}
		},
	)
	return ctrl.NewControllerManagedBy(mgr).
		For(&v1alpha1.GrantableClusterResourceDefinition{}).
		Watches(&v1alpha1.GrantableClusterResourceReference{}, enqueueNamedDef).
		Named("definition-references").
		Complete(r)
}
