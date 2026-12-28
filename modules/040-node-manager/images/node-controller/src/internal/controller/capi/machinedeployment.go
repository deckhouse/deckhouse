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

package capi

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"time"

	infrav1alpha1 "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	capiv1beta2 "github.com/deckhouse/node-controller/api/cluster.x-k8s.io/v1beta2"
	deckhousev1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	"github.com/deckhouse/node-controller/internal/bootstrap"
	"github.com/deckhouse/node-controller/internal/cloudprovider"
	"github.com/deckhouse/node-controller/internal/common"
	"github.com/deckhouse/node-controller/internal/controller/nodegroup/bashiblecontext"
	ngcommon "github.com/deckhouse/node-controller/internal/controller/nodegroup/common"
	"github.com/deckhouse/node-controller/internal/controller/nodegroup/derived_status"
	"github.com/deckhouse/node-controller/internal/register"
)

const (
	engineCAPI = "CAPI"
	engineMCM  = "MCM"

	// mdCleanupFinalizer holds the NodeGroup until its MachineDeployments are deleted.
	mdCleanupFinalizer = "node-manager.deckhouse.io/capi-md-cleanup"

	// resyncInterval bounds staleness of rendered MachineClass/MachineDeployment when an
	// input the controller does not watch (e.g. a provider-specific InstanceClass spec)
	// changes. The cloud-provider secret is watched directly for faster reaction.
	resyncInterval = 10 * time.Minute

	// cleanupRetryInterval re-checks a deleted NodeGroup whose MachineDeployments are still
	// terminating. The MachineDeployment Delete event drives the common case; this only backs
	// it up.
	cleanupRetryInterval = 15 * time.Second
)

// The primary object used to be the unstructured NodeGroup, because the rendered objects were
// hashed from the raw spec and reading the typed value and the raw spec from two informers gave
// two views of the same NodeGroup — under load they disagreed, and a spec hashed from the
// disagreeing half produced a transient MachineTemplate name, i.e. an extra node rollout.
//
// The element is now built from the typed spec (see specPassthrough), so there is only one view
// to begin with and the primary object is the typed NodeGroup.
func init() {
	register.RegisterController("capi-machine-deployment", &deckhousev1.NodeGroup{}, &MachineDeploymentReconciler{})
}

type MachineDeploymentReconciler struct {
	BaseWithReader
}

func (r *MachineDeploymentReconciler) SetupWatches(w register.Watcher) {
	mcmMD := &unstructured.Unstructured{}
	mcmMD.SetGroupVersionKind(schema.GroupVersionKind{
		Group: "machine.sapcloud.io", Version: "v1alpha1", Kind: "MachineDeployment",
	})
	// Re-enqueue only on spec/generation changes — status updates (e.g. from
	// capi-controller-manager) must not trigger a re-apply, otherwise reconcile loops.
	// Create events are also dropped: the only creator of these MachineDeployments is this
	// controller's own SSA apply, and re-running the full render right after creating the
	// object doubles the work of a NodeGroup burst for nothing. A deleted MD is restored
	// via the Delete event; resyncInterval covers anything else.
	mdEventFilter := predicate.And(
		predicate.GenerationChangedPredicate{},
		predicate.Funcs{CreateFunc: func(event.CreateEvent) bool { return false }},
	)
	w.Watches(mcmMD, handler.EnqueueRequestsFromMapFunc(mdToNodeGroup),
		builder.WithPredicates(mdEventFilter))
	w.Watches(&capiv1beta2.MachineDeployment{}, handler.EnqueueRequestsFromMapFunc(mdToNodeGroup),
		builder.WithPredicates(mdEventFilter))
	// A change to a registration Secret (provider defaults, instanceClassKind, zones) changes what
	// the NodeGroups of that provider render, so they are re-enqueued — and only they, unless the
	// change is one that moves NodeGroups between providers. Rendering a MachineDeployment is not
	// cheap, and a cluster has one registration per provider plus its legacy copy.
	w.Watches(&corev1.Secret{}, cloudprovider.NodeGroupHandler(r.Client),
		builder.WithPredicates(cloudprovider.RegistrationSecretPredicate()))
	w.Watches(&infrav1alpha1.InfraProvider{}, handler.EnqueueRequestsFromMapFunc(r.enqueueAllNodeGroups),
		builder.WithPredicates(predicate.Funcs{UpdateFunc: cloudprovider.InfraProviderChanged}))
	// A change to the cloud-provider secret (provider defaults, instanceClassKind, zones)
	// can change every rendered MachineClass/MachineDeployment, so re-enqueue all NodeGroups.
	cloudprovider.WatchInputs(w, handler.EnqueueRequestsFromMapFunc(r.enqueueAllNodeGroups))
	// The MCM machine-class Secret carries the same cloud-init as the bootstrap Secrets and is
	// built from the same three inputs, so the watches that keep those fresh are needed here too
	// (bootstrapsecrets/controller.go SetupWatches explains each one).
	w.Watches(&corev1.ConfigMap{}, handler.EnqueueRequestsFromMapFunc(r.enqueueAllNodeGroups),
		builder.WithPredicates(named(common.MachineNamespace, bootstrap.TemplatesConfigMapName)))
	w.Watches(&corev1.ConfigMap{}, handler.EnqueueRequestsFromMapFunc(r.enqueueAllNodeGroups),
		builder.WithPredicates(named(common.MachineNamespace, bootstrap.ImagesDigestsConfigMapName)))
	w.Watches(&corev1.Secret{}, handler.EnqueueRequestsFromMapFunc(r.enqueueAllNodeGroups),
		builder.WithPredicates(named(common.MachineNamespace, bashiblecontext.PackagesProxyTokenSecretName)))
	// The InstanceClass is what the MachineClass and the machine template are rendered from,
	// and its checksum names the template — an edit here is exactly what must re-render. Without
	// this watch the change waits for the resync, so the cloud keeps handing out the previous
	// instance type for up to resyncInterval. The source is deferred, not built from a
	// setup-time list: the kind and version come from the provider registration Secret, which
	// may appear only after this pod started.
	w.WatchesRawSource(cloudprovider.LazyInstanceClassSource(r.Cache,
		handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, obj client.Object) []reconcile.Request {
			return cloudprovider.InstanceClassToNodeGroups(ctx, r.Client, obj)
		}),
		predicate.GenerationChangedPredicate{}))
}

// ForPredicates filters NodeGroup events: the rendered MachineDeployments depend only on
// the spec (generation) and annotations (use-mcm, manual-rollout-id) — the engine is derived
// in Reconcile, so status writes, finalizer patches and cleanup metadata must not re-enqueue
// every NodeGroup. resyncInterval still bounds staleness of anything filtered.
func (r *MachineDeploymentReconciler) ForPredicates() []predicate.Predicate {
	return []predicate.Predicate{predicate.Funcs{UpdateFunc: func(e event.UpdateEvent) bool {
		if e.ObjectOld.GetGeneration() != e.ObjectNew.GetGeneration() {
			return true
		}

		before := e.ObjectOld.GetAnnotations()

		after := e.ObjectNew.GetAnnotations()
		for key := range before {
			if !cleanupMetadataAnnotation(key) && before[key] != after[key] {
				return true
			}
		}

		for key := range after {
			if !cleanupMetadataAnnotation(key) && before[key] != after[key] {
				return true
			}
		}

		return false
	}}}
}

func cleanupMetadataAnnotation(key string) bool {
	return key == cleanupEngineAnnotation || key == cleanupTemplateGVKAnnotation || key == cleanupMachineClassKindAnnotation
}

func mdToNodeGroup(_ context.Context, obj client.Object) []reconcile.Request {
	ng, ok := obj.GetLabels()[ngcommon.MachineDeploymentNodeGroupLabel]
	if !ok || ng == "" {
		return nil
	}

	return []reconcile.Request{{NamespacedName: types.NamespacedName{Name: ng}}}
}

func named(namespace, name string) predicate.Predicate {
	return predicate.NewPredicateFuncs(func(obj client.Object) bool {
		return obj.GetNamespace() == namespace && obj.GetName() == name
	})
}

func (r *MachineDeploymentReconciler) enqueueAllNodeGroups(ctx context.Context, _ client.Object) []reconcile.Request {
	ngList := &deckhousev1.NodeGroupList{}
	if err := r.Client.List(ctx, ngList); err != nil {
		return nil
	}

	reqs := make([]reconcile.Request, 0, len(ngList.Items))
	for i := range ngList.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Name: ngList.Items[i].Name}})
	}

	return reqs
}

func (r *MachineDeploymentReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	ng := &deckhousev1.NodeGroup{}
	if err := r.Client.Get(ctx, req.NamespacedName, ng); err != nil {
		if client.IgnoreNotFound(err) == nil {
			return ctrl.Result{}, nil
		}

		return ctrl.Result{}, fmt.Errorf("get NodeGroup: %w", err)
	}

	// NodeGroup master is never held and never torn down: a deleted one is restored, and the
	// machines of the control plane must outlive the deletion. A finalizer from an older release goes.
	if ng.Name == common.MasterNodeGroupName {
		if err := r.releaseMaster(ctx, ng); err != nil {
			return ctrl.Result{}, err
		}

		if !ng.DeletionTimestamp.IsZero() {
			return ctrl.Result{}, nil
		}
	}

	if !ng.DeletionTimestamp.IsZero() {
		registrations, err := r.registrationForCleanup(ctx, ng)
		if err != nil {
			return ctrl.Result{}, err
		}

		done, err := r.cleanupMachineDeploymentsForTargets(ctx, ng.Name, registrations)
		if err != nil {
			return ctrl.Result{}, err
		}

		if !done {
			// The finalizer holds until the MCM MachineDeployments are really gone: the
			// MachineClass carrying the cloud credentials may only be deleted after them, and
			// once the NodeGroup disappears there is no reconcile left to do it.
			return ctrl.Result{RequeueAfter: cleanupRetryInterval}, nil
		}

		if err := r.removeFinalizer(ctx, ng); err != nil {
			return ctrl.Result{}, err
		}

		return ctrl.Result{}, nil
	}

	pCatalog, err := cloudprovider.GetCatalogWithSecrets(ctx, r.Client, cloudprovider.SecretReader{Reader: r.APIReader})
	if err != nil {
		return ctrl.Result{}, err
	}

	if err := r.ensureFinalizer(ctx, ng); err != nil {
		return ctrl.Result{}, err
	}

	registration := pCatalog.ByNodeGroup(ng)

	switch ng.Spec.NodeType {
	case deckhousev1.NodeTypeCloudEphemeral:
		if registration.IsStatic() {
			logger.V(1).Info("skipping: cloud provider is not registered yet")
			return ctrl.Result{RequeueAfter: resyncInterval}, nil
		}

		provider, err := (cloudprovider.Source{Reader: r.Client}).Load(ctx, registration)
		if err != nil {
			return ctrl.Result{}, err
		}
		// Derive the engine instead of waiting for the status controller to publish
		// status.engine: with the derived value the MachineDeployment is rendered in the
		// first reconcile right after the NodeGroup is created. status.engine, once set,
		// stays the pin (ResolveNodeGroup prefers it).
		// Resolved once here and handed down: the engine branch and the rendered element must
		// agree within one pass, and the snapshot behind ResolveNodeGroup already carries it.
		ds := &derived_status.Service{Client: r.Client}

		resolved, validationErr, err := ds.ResolveNodeGroup(ctx, ng, registration)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("resolve NodeGroup %s: %w", ng.Name, err)
		}

		gateEngine := strings.ToLower(resolved.Engine)
		if gateEngine != cloudprovider.EngineCAPI && gateEngine != cloudprovider.EngineMCM {
			gateEngine = ""
		}

		if gateEngine != "" && !cloudprovider.NewOperationGate(registration.Snapshot, gateEngine).AllowCreateUpdate() {
			logger.V(1).Info("provider operation gate blocks MachineDeployment create or update", "nodeGroup", ng.Name, "engine", gateEngine)
			return ctrl.Result{RequeueAfter: resyncInterval}, nil
		}

		if gateEngine != "" && validationErr == "" && len(resolved.Zones) > 0 {
			if err := r.persistCleanupMetadata(ctx, ng, gateEngine, registration); err != nil {
				return ctrl.Result{}, err
			}
		}

		switch resolved.Engine {
		case engineCAPI:
			if err := r.reconcileCloudMDsRendered(ctx, ng, provider, resolved, validationErr); err != nil {
				return ctrl.Result{}, err
			}
		case engineMCM:
			if err := r.reconcileCloudMCMs(ctx, ng, provider, resolved, validationErr); err != nil {
				return ctrl.Result{}, err
			}
		default:
			logger.V(1).Info("skipping: engine not resolvable", "statusEngine", ng.Status.Engine)
		}
	case deckhousev1.NodeTypeStatic, deckhousev1.NodeTypeCloudStatic:
		if ng.Spec.StaticInstances != nil {
			if err := r.reconcileStaticMDRendered(ctx, ng); err != nil {
				return ctrl.Result{}, err
			}
		}
	}

	return ctrl.Result{RequeueAfter: resyncInterval}, nil
}

func (r *MachineDeploymentReconciler) ensureFinalizer(ctx context.Context, ng *deckhousev1.NodeGroup) error {
	if ng.Name == common.MasterNodeGroupName {
		return nil
	}

	if controllerutil.ContainsFinalizer(ng, mdCleanupFinalizer) {
		return nil
	}

	updated := ng.DeepCopy()
	controllerutil.AddFinalizer(updated, mdCleanupFinalizer)

	if err := r.Client.Patch(ctx, updated, client.MergeFrom(ng)); err != nil {
		return fmt.Errorf("add finalizer to NodeGroup %s: %w", ng.Name, err)
	}

	*ng = *updated

	return nil
}

// releaseMaster takes the finalizer off NodeGroup master. The lock keeps the patch, which rewrites
// the whole finalizer list, from dropping the one masternodegroup puts on the same object.
func (r *MachineDeploymentReconciler) releaseMaster(ctx context.Context, ng *deckhousev1.NodeGroup) error {
	if !controllerutil.ContainsFinalizer(ng, mdCleanupFinalizer) {
		return nil
	}

	patch := client.MergeFromWithOptions(ng.DeepCopy(), client.MergeFromWithOptimisticLock{})
	controllerutil.RemoveFinalizer(ng, mdCleanupFinalizer)

	if err := r.Client.Patch(ctx, ng, patch); err != nil {
		return fmt.Errorf("remove finalizer from NodeGroup %s: %w", ng.Name, err)
	}

	return nil
}

func (r *MachineDeploymentReconciler) removeFinalizer(ctx context.Context, ng *deckhousev1.NodeGroup) error {
	if !controllerutil.ContainsFinalizer(ng, mdCleanupFinalizer) {
		return nil
	}

	updated := ng.DeepCopy()
	controllerutil.RemoveFinalizer(updated, mdCleanupFinalizer)

	if err := r.Client.Patch(ctx, updated, client.MergeFrom(ng)); err != nil {
		return fmt.Errorf("remove finalizer from NodeGroup %s: %w", ng.Name, err)
	}

	*ng = *updated

	return nil
}

// cleanupMachineDeployments deletes the CAPI and MCM MachineDeployments belonging to the NodeGroup
// and reports whether the cleanup is finished. A CAPI deployment needs nothing else from us — the
// node drain runs asynchronously under capi/caps-controller-manager finalizers. An MCM one does:
// its MachineClass holds the cloud credentials the deletion itself needs, so the class outlives
// the deployment and the NodeGroup stays finalized until both are gone (see pruneStaleMCMs).
func (r *MachineDeploymentReconciler) cleanupMachineDeployments(
	ctx context.Context,
	ngName string,
	registration cloudprovider.Registration,
) (bool, error) {
	return r.cleanupMachineDeploymentsForTargets(ctx, ngName, []cloudprovider.Registration{registration})
}

func (r *MachineDeploymentReconciler) cleanupMachineDeploymentsForTargets(
	ctx context.Context,
	ngName string,
	registrations []cloudprovider.Registration,
) (bool, error) {
	logger := log.FromContext(ctx)

	capiMDs := &unstructured.UnstructuredList{}
	capiMDs.SetGroupVersionKind(schema.GroupVersionKind{
		Group: "cluster.x-k8s.io", Version: "v1beta2", Kind: "MachineDeploymentList",
	})

	if err := r.APIReader.List(ctx, capiMDs,
		client.InNamespace(common.MachineNamespace),
		client.MatchingLabels{ngcommon.MachineDeploymentNodeGroupLabel: ngName},
	); err != nil && client.IgnoreNotFound(err) != nil {
		return false, fmt.Errorf("list CAPI MachineDeployments for NodeGroup %s: %w", ngName, err)
	}

	for i := range capiMDs.Items {
		md := &capiMDs.Items[i]
		if !md.GetDeletionTimestamp().IsZero() {
			continue
		}

		if err := r.Client.Delete(ctx, md); err != nil && !apierrors.IsNotFound(err) {
			return false, fmt.Errorf("delete MachineDeployment %s: %w", md.GetName(), err)
		}

		logger.V(1).Info("deleted MachineDeployment for removed NodeGroup", "name", md.GetName(), "ng", ngName)
	}

	for _, registration := range registrations {
		if err := r.deleteInfraMachineTemplates(ctx, ngName, registration); err != nil {
			return false, err
		}
	}

	staleMCMs := 0
	hasMachineClassTarget := false

	for _, registration := range registrations {
		if registration.MachineClassKind == "" {
			continue
		}

		hasMachineClassTarget = true

		stale, err := r.pruneStaleMCMs(ctx, r.APIReader, ngName, registration.MachineClassKind, nil, nil)
		if err != nil {
			return false, err
		}

		staleMCMs = max(staleMCMs, stale)
	}

	if !hasMachineClassTarget {
		stale, err := r.pruneStaleMCMs(ctx, r.APIReader, ngName, "", nil, nil)
		if err != nil {
			return false, err
		}

		staleMCMs = stale
	}

	// The StaticMachineTemplate is named after the NodeGroup and nothing else removes it: helm
	// no longer renders it, set_keep_policy_on_capi_resources marks staticmachinetemplates
	// resource-policy: keep, and an ownerReference is not durable either — caps-controller-manager
	// replaces it with one pointing at the CAPI Cluster, so garbage collection never ties the
	// template back to the NodeGroup. Delete it explicitly, or a NodeGroup recreated under the
	// same name silently adopts the stale labelSelector.
	smt := newUnstructured("infrastructure.cluster.x-k8s.io", "v1alpha1", "StaticMachineTemplate")
	smt.SetName(ngName)
	smt.SetNamespace(common.MachineNamespace)

	if err := r.Client.Delete(ctx, smt); err != nil && !apierrors.IsNotFound(err) && !meta.IsNoMatchError(err) {
		return false, fmt.Errorf("delete StaticMachineTemplate %s: %w", ngName, err)
	}

	logger.V(1).Info("deleted StaticMachineTemplate for removed NodeGroup", "name", ngName)

	// The bootstrap template of an immutable group. Its per-machine clones and
	// their secrets are owned by the Machines and go with them; the template is
	// ours to remove. Deleting one the group never had is a no-op.
	tmpl := newUnstructured("bootstrap.deckhouse.io", "v1alpha1", "NodeBootstrapConfigTemplate")
	tmpl.SetName(ngName)
	tmpl.SetNamespace(common.MachineNamespace)

	switch err := r.Client.Delete(ctx, tmpl); {
	case err == nil:
		logger.V(1).Info("deleted NodeBootstrapConfigTemplate for removed NodeGroup", "name", ngName)
	case !apierrors.IsNotFound(err) && !meta.IsNoMatchError(err):
		return false, fmt.Errorf("delete NodeBootstrapConfigTemplate %s: %w", ngName, err)
	}

	if staleMCMs > 0 {
		logger.V(1).Info("waiting for MCM MachineDeployments to go away before deleting their MachineClasses",
			"ng", ngName, "remaining", staleMCMs)

		return false, nil
	}

	return true, nil
}

// buildStaticMD renders the cluster.x-k8s.io/v1beta2 MachineDeployment for a
// Static/CloudStatic NodeGroup.
func buildStaticMD(ng *deckhousev1.NodeGroup) *unstructured.Unstructured {
	var replicas int32
	if ng.Spec.StaticInstances.Count != nil {
		replicas = *ng.Spec.StaticInstances.Count
	}

	commonLabels := map[string]interface{}{
		"heritage":                               "deckhouse",
		"module":                                 "node-manager",
		ngcommon.MachineDeploymentNodeGroupLabel: ng.Name,
		"app":                                    "caps-controller",
	}

	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "cluster.x-k8s.io/v1beta2",
		"kind":       "MachineDeployment",
		"metadata": map[string]interface{}{
			"name":      ng.Name,
			"namespace": common.MachineNamespace,
			"labels":    commonLabels,
		},
		"spec": map[string]interface{}{
			"clusterName": "static",
			"replicas":    int64(replicas),
			"rollout": map[string]interface{}{
				"strategy": map[string]interface{}{
					"type": "RollingUpdate",
					"rollingUpdate": map[string]interface{}{
						"maxSurge":       int64(1),
						"maxUnavailable": int64(0),
					},
				},
			},
			"template": map[string]interface{}{
				"metadata": map[string]interface{}{
					"labels": map[string]interface{}{
						"cluster.x-k8s.io/cluster-name":    "static",
						"cluster.x-k8s.io/deployment-name": ng.Name,
					},
					"annotations": machineDeletionAnnotations(),
				},
				"spec": map[string]interface{}{
					"clusterName": "static",
					"bootstrap": map[string]interface{}{
						"dataSecretName": fmt.Sprintf("manual-bootstrap-for-%s", ng.Name),
					},
					"infrastructureRef": map[string]interface{}{
						"apiGroup": "infrastructure.cluster.x-k8s.io",
						"kind":     "StaticMachineTemplate",
						"name":     ng.Name,
					},
				},
			},
			"selector": map[string]interface{}{
				"matchLabels": map[string]interface{}{
					"cluster.x-k8s.io/cluster-name":    "static",
					"cluster.x-k8s.io/deployment-name": ng.Name,
				},
			},
		},
	}}
}

func getMinMax(ng *deckhousev1.NodeGroup) (int32, int32) {
	if ng.Spec.StaticInstances != nil && ng.Spec.StaticInstances.Count != nil {
		count := *ng.Spec.StaticInstances.Count
		return count, count
	}

	if ng.Spec.CloudInstances != nil {
		return ng.Spec.CloudInstances.MinPerZone, ng.Spec.CloudInstances.MaxPerZone
	}

	return 0, 0
}

func calculateReplicas(current, min, max int32) int32 {
	switch {
	case min >= max:
		return max
	case current == 0:
		return min
	case current <= min:
		return min
	case current > max:
		return max
	default:
		return current
	}
}

func sha256Hash(input string) string {
	h := sha256.Sum256([]byte(input))
	return fmt.Sprintf("%x", h)[:8]
}

// intOrDefault mirrors the helm `| default` these values were rendered with before the
// migration: go templates treat 0 as falsy, so an explicit maxSurgePerZone: 0 (the CRD allows
// it) fell back to the default too. Keeping that matters for maxSurge — 0 together with the
// default maxUnavailable: 0 describes a rollout that can never make progress.
func intOrDefault(ptr *int32, def int) int {
	if ptr != nil && *ptr != 0 {
		return int(*ptr)
	}

	return def
}
