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

package providercheck

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/go-logr/logr"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlcontroller "sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"user-authn-controller/internal/controller"
)

// maxConcurrentReconciles is the in-flight LDAP/HTTP probe cap. Each worker
// runs one DexProviderCheck; 16 covers a large provider set without an
// unbounded goroutine pool. User reconcile uses a different controller and
// is not blocked by these workers.
const maxConcurrentReconciles = 16

// recorderName is the controller in the events it records.
const recorderName = "dexprovidercheck-controller"

// Reconciler keeps a System check for every enabled DexProvider and every TokenExchangeProvider
// and runs the connectivity checks.
type Reconciler struct {
	client    client.Client
	apiReader client.Reader
	// recorder records the events of the DexProviders the checks read; nil records none.
	recorder events.EventRecorder
	log      logr.Logger
	http     HTTPFactory
	ldap     LDAPDialer
	now      func() time.Time
	// deleted holds the checks deleted lately, which are not created again until recreateDelay passes.
	deleted *deletedChecks

	clusterDomain string
}

// New constructs a Reconciler. http/ldap/now default when nil.
// apiReader should bypass the informer cache so a namespaced Secret Get
// does not start a cluster-wide Secret informer (RBAC is get-only).
func New(c client.Client, apiReader client.Reader, log logr.Logger, http HTTPFactory, ldap LDAPDialer, now func() time.Time) *Reconciler {
	if now == nil {
		now = time.Now
	}
	if http == nil {
		http = NewDefaultHTTP()
	}
	if ldap == nil {
		ldap = NewDefaultLDAP()
	}
	if apiReader == nil {
		apiReader = c
	}
	return &Reconciler{
		client:    c,
		apiReader: apiReader,
		log:       log,
		http:      http,
		ldap:      ldap,
		now:       now,
		deleted:   newDeletedChecks(),
	}
}

// Register wires the DexProviderCheck reconciler onto the manager.
//
// Required RBAC:
//
//	dexproviderchecks: get, list, watch, create, update, patch, delete
//	dexproviderchecks/status: get, update, patch
//	dexproviders: get, list, watch
//	tokenexchangeproviders: get, list, watch (granted for the tokenexchangeprovider controller)
//	secrets: get (Kerberos keytab in d8-user-authn)
func Register(mgr manager.Manager, clusterDomain string) error {
	if err := AddToScheme(mgr.GetScheme()); err != nil {
		return fmt.Errorf("add dexprovidercheck types: %w", err)
	}
	if err := controller.RegisterSensitiveMetrics(); err != nil {
		return err
	}
	r := New(mgr.GetClient(), mgr.GetAPIReader(), mgr.GetLogger().WithName("dexprovidercheck"), nil, nil, nil)
	r.clusterDomain = clusterDomain
	r.recorder = mgr.GetEventRecorder(recorderName)
	if err := r.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("setup dexprovidercheck controller: %w", err)
	}
	return nil
}

// SetupWithManager registers watches for DexProviderCheck, DexProvider and TokenExchangeProvider.
// The deletion of a check is watched apart: it is recorded before the check is reconciled, so that
// the check is not created again at once.
func (r *Reconciler) SetupWithManager(mgr manager.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("dexprovidercheck").
		WithOptions(ctrlcontroller.Options{MaxConcurrentReconciles: maxConcurrentReconciles}).
		For(&DexProviderCheck{}, builder.WithPredicates(predicate.Funcs{
			DeleteFunc: func(event.DeleteEvent) bool { return false },
		})).
		Watches(&DexProviderCheck{}, handler.Funcs{DeleteFunc: r.onCheckDeleted}).
		Watches(controller.Object(controller.DexProviderGVK), handler.EnqueueRequestsFromMapFunc(mapDexProvider)).
		Watches(controller.Object(controller.TokenExchangeProviderGVK), handler.EnqueueRequestsFromMapFunc(mapTokenExchangeProvider)).
		Complete(r)
}

func (r *Reconciler) onCheckDeleted(
	_ context.Context,
	e event.DeleteEvent,
	q workqueue.TypedRateLimitingInterface[reconcile.Request],
) {
	if e.Object == nil || e.Object.GetName() == "" {
		return
	}
	r.deleted.record(e.Object.GetName(), r.now())
	q.Add(reconcile.Request{NamespacedName: types.NamespacedName{Name: e.Object.GetName()}})
}

func mapDexProvider(_ context.Context, obj client.Object) []reconcile.Request {
	if obj == nil || obj.GetName() == "" {
		return nil
	}
	return []reconcile.Request{{NamespacedName: types.NamespacedName{Name: obj.GetName()}}}
}

func mapTokenExchangeProvider(_ context.Context, obj client.Object) []reconcile.Request {
	if obj == nil || obj.GetName() == "" {
		return nil
	}
	return []reconcile.Request{{NamespacedName: types.NamespacedName{Name: tokenExchangeCheckName(obj.GetName())}}}
}

// Reconcile creates the System check of a provider that has none, deletes a check whose provider is
// gone, acknowledges a check as Pending, runs probes, and writes Succeeded/Failed. Fresh results
// are requeued after the 1h recheck interval.
func (r *Reconciler) Reconcile(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
	if err := ctx.Err(); err != nil {
		return reconcile.Result{}, err
	}

	check := &DexProviderCheck{}
	err := r.client.Get(ctx, req.NamespacedName, check)
	if apierrors.IsNotFound(err) {
		return r.ensureCheck(ctx, req.Name)
	}
	if err != nil {
		return reconcile.Result{}, fmt.Errorf("get dexprovidercheck %s: %w", req.Name, err)
	}
	r.deleted.forget(check.Name)

	if check.Spec.ProviderKind == providerKindTokenExchange {
		return r.reconcileTokenExchangeCheck(ctx, check)
	}
	if check.Spec.ProviderKind != "" && check.Spec.ProviderKind != dexProviderKind {
		return reconcile.Result{}, r.deleteCheck(ctx, check)
	}
	return r.reconcileDexProviderCheck(ctx, check)
}

func (r *Reconciler) reconcileDexProviderCheck(ctx context.Context, check *DexProviderCheck) (reconcile.Result, error) {
	provider, found, err := r.getProvider(ctx, check.Spec.ProviderName)
	if err != nil {
		return reconcile.Result{}, err
	}
	if !found || provider.Name == "" || check.Name != canonicalCheckName(provider.Name) {
		return reconcile.Result{}, r.deleteCheck(ctx, check)
	}
	// The controller keeps no check of a disabled provider. A check someone created runs and fails
	// at providerEnabled, as before.
	if check.Spec.InitiatorType == initiatorSystem && !dexProviderEnabled(provider.Spec.Enabled) {
		return reconcile.Result{}, r.deleteCheck(ctx, check)
	}
	return r.runCheck(ctx, check, provider.Generation, false, func(ctx context.Context) DexProviderCheckStatus {
		return r.execute(ctx, check, provider)
	})
}

func (r *Reconciler) reconcileTokenExchangeCheck(ctx context.Context, check *DexProviderCheck) (reconcile.Result, error) {
	provider, found, err := r.getTokenExchangeProvider(ctx, check.Spec.ProviderName)
	if err != nil {
		return reconcile.Result{}, err
	}
	// A provider being deleted is being revoked: its tokens stop working, there is nothing to check.
	if !found || provider.DeletionTimestamp != nil || check.Name != tokenExchangeCheckName(provider.Name) {
		return reconcile.Result{}, r.deleteCheck(ctx, check)
	}
	// A DexProvider named like the check owns the name: its check is the one the web UI reads.
	dexProvider, dexFound, err := r.getDexProviderMeta(ctx, check.Name)
	if err != nil {
		return reconcile.Result{}, err
	}
	if dexFound {
		r.log.Info("TokenExchangeProvider is not checked: a DexProvider has the name of its check",
			"tokenExchangeProvider", provider.Name, "dexProvider", dexProvider.GetName())
		return reconcile.Result{}, r.deleteCheck(ctx, check)
	}
	return r.runCheck(ctx, check, provider.Generation, readyStepChanged(check, provider), func(ctx context.Context) DexProviderCheckStatus {
		return r.executeTokenExchange(ctx, provider)
	})
}

// runCheck runs the probes unless the check has a result for the generation of the provider that is
// younger than the recheck interval and stale is false.
func (r *Reconciler) runCheck(
	ctx context.Context,
	check *DexProviderCheck,
	generation int64,
	stale bool,
	probe func(context.Context) DexProviderCheckStatus,
) (reconcile.Result, error) {
	now := r.now()
	if !stale && checkCompleted(check) && checkUpToDate(check, generation, now) {
		return reconcile.Result{RequeueAfter: requeueRemaining(check.Status.CompletedAt.Time, now)}, nil
	}

	if err := r.markPending(ctx, check, generation); err != nil {
		return reconcile.Result{}, err
	}

	probeCtx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	status := probe(probeCtx)

	if err := ctx.Err(); err != nil {
		return reconcile.Result{}, err
	}

	check.Status = status
	if err := r.client.Status().Update(ctx, check); err != nil {
		return reconcile.Result{}, fmt.Errorf("update dexprovidercheck %s status: %w", check.Name, err)
	}
	return reconcile.Result{RequeueAfter: recheckInterval}, nil
}

// ensureCheck creates the System check named name if a provider needs one. A check deleted lately
// is created only after recreateDelay: whoever deleted it may be creating it anew. A check someone
// created in between is kept as it is.
func (r *Reconciler) ensureCheck(ctx context.Context, name string) (reconcile.Result, error) {
	spec, found, err := r.systemCheckSpec(ctx, name)
	if err != nil {
		return reconcile.Result{}, err
	}
	if !found {
		r.deleted.forget(name)
		return reconcile.Result{}, nil
	}
	if wait := r.deleted.remaining(name, r.now()); wait > 0 {
		return reconcile.Result{RequeueAfter: wait}, nil
	}

	check := &DexProviderCheck{
		TypeMeta: metav1.TypeMeta{
			APIVersion: dexProviderCheckGV.String(),
			Kind:       dexProviderCheckKind,
		},
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:       spec,
	}
	err = r.client.Create(ctx, check)
	if apierrors.IsAlreadyExists(err) {
		return reconcile.Result{}, nil
	}
	if err != nil {
		return reconcile.Result{}, fmt.Errorf("create dexprovidercheck %s: %w", name, err)
	}
	r.deleted.forget(name)
	r.log.Info("created dexprovidercheck", "name", name, "providerKind", spec.ProviderKind, "provider", spec.ProviderName)
	return reconcile.Result{}, nil
}

// systemCheckSpec returns the spec of the System check named name: that of an enabled DexProvider
// of the name, else that of a TokenExchangeProvider whose check has the name. A DexProvider of the
// name, enabled or not, leaves the TokenExchangeProvider without a check.
func (r *Reconciler) systemCheckSpec(ctx context.Context, name string) (DexProviderCheckSpec, bool, error) {
	dexProvider, found, err := r.getDexProviderMeta(ctx, name)
	if err != nil {
		return DexProviderCheckSpec{}, false, err
	}
	if found {
		r.logTokenExchangeShadowed(ctx, name)
		enabled, has, _ := unstructured.NestedBool(dexProvider.Object, "spec", "enabled")
		if has && !enabled {
			return DexProviderCheckSpec{}, false, nil
		}
		return DexProviderCheckSpec{
			ProviderName:  name,
			ProviderKind:  dexProviderKind,
			InitiatorType: initiatorSystem,
		}, true, nil
	}

	providerName, ok := strings.CutPrefix(name, tokenExchangeCheckPrefix)
	if !ok || providerName == "" {
		return DexProviderCheckSpec{}, false, nil
	}
	provider, found, err := r.getTokenExchangeProvider(ctx, providerName)
	if err != nil || !found || provider.DeletionTimestamp != nil {
		return DexProviderCheckSpec{}, false, err
	}
	return DexProviderCheckSpec{
		ProviderName:  providerName,
		ProviderKind:  providerKindTokenExchange,
		InitiatorType: initiatorSystem,
	}, true, nil
}

// logTokenExchangeShadowed logs a TokenExchangeProvider left without a check because a DexProvider
// has the name of its check.
func (r *Reconciler) logTokenExchangeShadowed(ctx context.Context, name string) {
	providerName, ok := strings.CutPrefix(name, tokenExchangeCheckPrefix)
	if !ok || providerName == "" {
		return
	}
	if _, found, err := r.getTokenExchangeProvider(ctx, providerName); err == nil && found {
		r.log.Info("TokenExchangeProvider is not checked: a DexProvider has the name of its check",
			"tokenExchangeProvider", providerName, "dexProvider", name)
	}
}

func dexProviderEnabled(enabled *bool) bool {
	return enabled == nil || *enabled
}

func (r *Reconciler) getProvider(ctx context.Context, name string) (DexProviderForCheck, bool, error) {
	if name == "" {
		return DexProviderForCheck{}, false, nil
	}
	obj := controller.Object(controller.DexProviderGVK)
	// The secrets of the provider are sensitive data, the check signs in with them.
	err := controller.GetUnmasked(ctx, r.client, r.apiReader, r.recorder, types.NamespacedName{Name: name}, obj)
	if apierrors.IsNotFound(err) {
		return DexProviderForCheck{}, false, nil
	}
	if err != nil {
		return DexProviderForCheck{}, false, fmt.Errorf("get dexprovider %s: %w", name, err)
	}
	provider, err := decodeProvider(obj)
	if err != nil {
		return DexProviderForCheck{}, false, err
	}
	return provider, true, nil
}

// getDexProviderMeta reads a DexProvider for its name and spec.enabled only; its secrets are not
// needed, so a masked copy from the cache does.
func (r *Reconciler) getDexProviderMeta(ctx context.Context, name string) (*unstructured.Unstructured, bool, error) {
	obj := controller.Object(controller.DexProviderGVK)
	err := r.client.Get(ctx, types.NamespacedName{Name: name}, obj)
	if apierrors.IsNotFound(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("get dexprovider %s: %w", name, err)
	}
	return obj, true, nil
}

// getTokenExchangeProvider reads a TokenExchangeProvider. It has no secrets: caData is a public CA.
func (r *Reconciler) getTokenExchangeProvider(ctx context.Context, name string) (TokenExchangeProviderForCheck, bool, error) {
	if name == "" {
		return TokenExchangeProviderForCheck{}, false, nil
	}
	obj := controller.Object(controller.TokenExchangeProviderGVK)
	err := r.client.Get(ctx, types.NamespacedName{Name: name}, obj)
	if apierrors.IsNotFound(err) {
		return TokenExchangeProviderForCheck{}, false, nil
	}
	if err != nil {
		return TokenExchangeProviderForCheck{}, false, fmt.Errorf("get tokenexchangeprovider %s: %w", name, err)
	}
	provider, err := decodeTokenExchangeProvider(obj)
	if err != nil {
		return TokenExchangeProviderForCheck{}, false, err
	}
	return provider, true, nil
}

func (r *Reconciler) deleteCheck(ctx context.Context, check *DexProviderCheck) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := r.client.Delete(ctx, check); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete dexprovidercheck %s: %w", check.Name, err)
	}
	r.log.Info("deleted dexprovidercheck", "name", check.Name)
	return nil
}

func (r *Reconciler) markPending(ctx context.Context, check *DexProviderCheck, generation int64) error {
	if check.Status.Phase == DexProviderCheckPhasePending &&
		check.Status.ObservedDexProviderGeneration == generation &&
		len(check.Status.Checks) == 0 &&
		check.Status.CompletedAt == nil {
		return nil
	}

	check.Status.Phase = DexProviderCheckPhasePending
	check.Status.Message = pendingMessage
	check.Status.ObservedDexProviderGeneration = generation
	check.Status.Checks = nil
	check.Status.CompletedAt = nil
	if err := r.client.Status().Update(ctx, check); err != nil {
		return fmt.Errorf("update dexprovidercheck %s pending status: %w", check.Name, err)
	}
	return nil
}
