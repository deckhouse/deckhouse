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

package nodegroup

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	infrav1alpha1 "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	capiv1beta2 "github.com/deckhouse/node-controller/api/cluster.x-k8s.io/v1beta2"
	v1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	internalv1alpha1 "github.com/deckhouse/node-controller/api/internal.deckhouse.io/v1alpha1"
	mcmv1alpha1 "github.com/deckhouse/node-controller/api/machine.sapcloud.io/v1alpha1"
	"github.com/deckhouse/node-controller/internal/cloudprovider"
	nodecommon "github.com/deckhouse/node-controller/internal/common"
	cloudstatus "github.com/deckhouse/node-controller/internal/controller/nodegroup/cloud_status"
	ngcommon "github.com/deckhouse/node-controller/internal/controller/nodegroup/common"
	ngconditions "github.com/deckhouse/node-controller/internal/controller/nodegroup/conditions"
	calcconditions "github.com/deckhouse/node-controller/internal/controller/nodegroup/conditionscalc"
	derivedstatus "github.com/deckhouse/node-controller/internal/controller/nodegroup/derived_status"
	nodestatus "github.com/deckhouse/node-controller/internal/controller/nodegroup/node_status"
	processedstatus "github.com/deckhouse/node-controller/internal/controller/nodegroup/processed_status"
	"github.com/deckhouse/node-controller/internal/register"
)

// statusResyncInterval bounds staleness of status inputs the controller does not watch
// (cluster configuration, InstanceClasses); the For-predicate suppresses the manager resync.
const statusResyncInterval = 10 * time.Minute

func init() {
	register.RegisterController("nodegroup-status", &v1.NodeGroup{}, &Status{})
}

type Status struct {
	register.Base
	cache              cache.Cache
	watchInfraProvider bool
	conditionService   ngconditions.Service

	// sweepMu guards the two flags below and nothing else; it is never held across a sweep.
	sweepMu    sync.Mutex
	sweeping   bool
	sweepDirty bool
	// unstorableConsumers holds, per kind, when its accepted consumers patch last failed to come
	// back in the response; the kind is skipped for statusResyncInterval and then retried. Only a
	// sweep touches it, and the flags above keep sweeps from overlapping.
	unstorableConsumers map[schema.GroupVersionKind]time.Time
	// now reads the clock for that cooldown; nil means time.Now.
	now func() time.Time
}

func (r *Status) Setup(_ context.Context, mgr ctrl.Manager) error {
	r.cache = mgr.GetCache()
	_, err := mgr.GetClient().IsObjectNamespaced(&infrav1alpha1.InfraProvider{})
	if err != nil && !runtime.IsNotRegisteredError(err) && !meta.IsNoMatchError(err) && !apierrors.IsNotFound(err) {
		return fmt.Errorf("check InfraProvider availability: %w", err)
	}

	r.watchInfraProvider = err == nil
	return nil
}

// ForPredicates: the status is derived from the NodeGroup spec plus Node/Machine/MD state
// (watched separately below); the controller's own status writes must not re-enqueue the
// NodeGroup — during a burst that echo multiplied reconciles ~40x per NodeGroup.
func (r *Status) ForPredicates() []predicate.Predicate {
	return []predicate.Predicate{predicate.Or(
		predicate.GenerationChangedPredicate{},
		predicate.AnnotationChangedPredicate{},
	)}
}

func (r *Status) SetupWatches(w register.Watcher) {
	w.Watches(&corev1.Node{}, handler.EnqueueRequestsFromMapFunc(ngcommon.NodeToNodeGroup), builder.WithPredicates(ngcommon.NodeHasGroupLabelPredicate()))
	w.Watches(&mcmv1alpha1.Machine{}, handler.EnqueueRequestsFromMapFunc(ngcommon.MachineToNodeGroup))
	w.Watches(ngcommon.NewUnstructured(ngcommon.MCMMachineDeploymentGVK), handler.EnqueueRequestsFromMapFunc(ngcommon.MachineDeploymentToNodeGroup))
	w.Watches(&capiv1beta2.Machine{}, handler.EnqueueRequestsFromMapFunc(ngcommon.MachineToNodeGroup))
	w.Watches(ngcommon.NewUnstructured(ngcommon.CAPIMachineDeploymentGVK), handler.EnqueueRequestsFromMapFunc(ngcommon.MachineDeploymentToNodeGroup))
	w.Watches(&corev1.Secret{}, handler.EnqueueRequestsFromMapFunc(r.secretToAllNodeGroups), builder.WithPredicates(nodecommon.ChecksumSecretPredicate()))
	// A Deckhouse Engine node reports its rollout in its NodeConfig, not on the Node; the object
	// carries the group label the mapper reads.
	w.Watches(&internalv1alpha1.NodeConfig{}, handler.EnqueueRequestsFromMapFunc(ngcommon.MachineToNodeGroup),
		builder.WithPredicates(predicate.Funcs{UpdateFunc: nodestatus.NodeConfigChanged}))
	// Not every NodeGroup on every registration event: the handler narrows a payload change down
	// to the groups of that provider, because one pass through this Reconcile lists every Machine
	// and MachineDeployment in the cluster.
	w.Watches(&corev1.Secret{}, cloudprovider.NodeGroupHandler(r.Client), builder.WithPredicates(cloudprovider.RegistrationSecretPredicate()))
	if r.watchInfraProvider {
		w.Watches(&infrav1alpha1.InfraProvider{}, handler.EnqueueRequestsFromMapFunc(r.infraProviderToNodeGroups),
			builder.WithPredicates(predicate.Funcs{UpdateFunc: cloudprovider.InfraProviderChanged}))
	}
	// status.error and the capacity checks are computed from the InstanceClass, so a class
	// that appears, changes or is deleted must refresh the status of the NodeGroups pointing
	// at it instead of leaving a stale error until the resync. The source is deferred: the kind
	// and version come from the provider registration Secret, which may appear only after this
	// pod started.
	w.WatchesRawSource(cloudprovider.LazyInstanceClassSource(r.cache, handler.EnqueueRequestsFromMapFunc(
		func(ctx context.Context, obj client.Object) []reconcile.Request {
			return cloudprovider.InstanceClassToNodeGroups(ctx, r.Client, obj)
		})))
}

func (r *Status) secretToAllNodeGroups(ctx context.Context, _ client.Object) []reconcile.Request {
	return nodecommon.SecretToAllNodeGroups(ctx, r.Client)
}

func (r *Status) infraProviderToNodeGroups(ctx context.Context, _ client.Object) []reconcile.Request {
	groups := &v1.NodeGroupList{}
	if err := r.Client.List(ctx, groups); err != nil {
		log.FromContext(ctx).Error(err, "list NodeGroups for an InfraProvider event")
		return nil
	}

	requests := make([]reconcile.Request, 0, len(groups.Items))
	for _, group := range groups.Items {
		if group.Spec.NodeType == v1.NodeTypeCloudEphemeral {
			requests = append(requests, reconcile.Request{NamespacedName: types.NamespacedName{Name: group.Name}})
		}
	}

	return requests
}

func (r *Status) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)
	logger.V(1).Info("reconciling nodegroup status", "name", req.Name)

	// A cluster-wide sweep, so it runs before the NodeGroup read: on a delete event the object
	// is already gone and the class it referenced still has to be cleared.
	r.sweepInstanceClassConsumers(ctx)

	ng, err := nodecommon.GetNodeGroup(ctx, r.Client, req.Name)
	if err != nil {
		if apierrors.IsNotFound(err) {
			logger.V(1).Info("NodeGroup not found, skipping", "name", req.Name)
			cloudprovider.ClearNodeGroupMetrics(req.Name)
			derivedstatus.ClearCapacityMissing(req.Name)
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	// The MachineDeployment list goes first and in a patch of its own: every step below can fail
	// and return, and the MachineDeployments are created and deleted by another controller, so a
	// status stuck on an error must not freeze the list cluster-autoscaler is configured from.
	// The other way round too: a list that cannot be published stays as it was and does not hold
	// back the rest of the status. Every return below hands its error back, joined to the error of
	// the step that failed if one did, so the reconcile is retried.
	inventoryErr := r.publishInventory(ctx, ng)
	if inventoryErr != nil {
		logger.Error(inventoryErr, "failed to publish nodegroup machineDeployments", "nodeGroup", ng.Name)
	}

	// One provider read per reconcile, shared by both services below: each used to fetch the
	// registration Secret of its own.
	pCatalog, err := cloudprovider.GetCatalog(ctx, r.Client)
	if err != nil {
		logger.Error(err, "failed to load cloud provider registrations", "nodeGroup", ng.Name)
		return ctrl.Result{}, errors.Join(err, inventoryErr)
	}

	provider := pCatalog.ByNodeGroup(ng)
	cloudprovider.TrackNodeGroupMetrics(ng, provider)

	logger.V(1).Info("computing node status", "nodeGroup", ng.Name, "nodeType", ng.Spec.NodeType)
	nodeService := nodestatus.Service{Client: r.Client}
	nodeResult, err := nodeService.Compute(ctx, ng)
	if err != nil {
		logger.Error(err, "failed to compute node status", "nodeGroup", ng.Name)
		return ctrl.Result{}, errors.Join(err, inventoryErr)
	}

	cloudService := cloudstatus.Service{Client: r.Client}
	cloudResult, err := cloudService.Compute(ctx, ng, provider)
	if err != nil {
		logger.Error(err, "failed to compute cloud status", "nodeGroup", ng.Name)
		return ctrl.Result{}, errors.Join(err, inventoryErr)
	}
	logger.V(1).Info("status computed",
		"nodeGroup", ng.Name,
		"nodes", nodeResult.NodesCount,
		"ready", nodeResult.ReadyCount,
		"upToDate", nodeResult.UpToDateCount,
		"desired", cloudResult.Desired,
		"instances", cloudResult.Instances,
	)

	ds := derivedstatus.Service{Client: r.Client}
	derivedResult, validationResult, err := ds.ComputeWithCloudChecks(ctx, ng, provider)
	if err != nil {
		logger.Error(err, "failed to compute derived nodegroup status", "nodeGroup", ng.Name)
		return ctrl.Result{}, errors.Join(err, inventoryErr)
	}
	derivedstatus.TrackCapacityMissing(ng.Name, validationResult)
	// status.error is one line; the machine-side check owns it until a declaration verdict appears.
	statusError := validationResult.Error

	var conditionErrors []string
	if validationResult.Error != "" {
		conditionErrors = append(conditionErrors, validationResult.Error)
	}
	if cloudResult.LatestError != "" {
		conditionErrors = append(conditionErrors, cloudResult.LatestError)
	}

	eventMsg := fmt.Sprintf("%s %s", validationResult.Error, cloudResult.LatestError)
	eventMsg = strings.TrimSpace(eventMsg)
	if len(eventMsg) > 1024 {
		eventMsg = eventMsg[:1024]
	}

	r.conditionService.Recorder = r.Recorder
	var statusMsg string
	if eventMsg != "" {
		r.conditionService.CreateEventIfChanged(ng, eventMsg)
		statusMsg = "Machine creation failed. Check events for details."
	}

	if err := cloudprovider.ValidateNodeGroupPType(ng, provider); err != nil {
		providerError := err.Error()
		// Each assignment is the only path to its field: conditionErrors feeds the Error condition,
		// statusMsg is the whole input of CalculateConditionSummary (which ignores the conditions),
		// and statusError is the ERROR column of `kubectl get nodegroup`.
		conditionErrors = append([]string{providerError}, conditionErrors...)
		statusMsg = providerError
		statusError = providerError
	}

	ngForConditions := calcconditions.NodeGroup{
		Type:                       ng.Spec.NodeType,
		Desired:                    cloudResult.Desired,
		Instances:                  cloudResult.Instances,
		HasFrozenMachineDeployment: cloudResult.IsFrozen,
	}
	// A warning goes to the Error condition only: the group works, so neither status.error, the
	// condition summary nor an event says otherwise.
	if validationResult.CapacityWarning != "" {
		ngForConditions.Warnings = append(ngForConditions.Warnings, calcconditions.Warning{
			Reason:  calcconditions.ReasonCapacityMissing,
			Message: validationResult.CapacityWarning,
		})
	}
	existingConditions := ngcommon.ConvertToCalcConditions(ng.Status.Conditions)
	calculated := calcconditions.CalculateNodeGroupConditions(
		ngForConditions,
		nodeResult.NodesForConditions,
		existingConditions,
		conditionErrors,
		int(cloudResult.Min),
	)
	newConditions := ngcommon.ConvertFromCalcConditions(calculated)
	conditionSummary := ngconditions.CalculateConditionSummary(newConditions, statusMsg)

	// The lock turns a status read from a cache that has not seen the previous write into a
	// conflict and a fresh pass: a merge patch from that stale base leaves out a condition
	// that only went back to its old value, and the stale one stays on the server.
	patch := client.MergeFromWithOptions(ng.DeepCopy(), client.MergeFromWithOptimisticLock{})
	statusBefore := ng.Status
	ng.Status.Nodes = nodeResult.NodesCount
	ng.Status.Ready = nodeResult.ReadyCount
	ng.Status.UpToDate = nodeResult.UpToDateCount
	ng.Status.Error = statusError
	ng.Status.KubernetesVersion = derivedResult.KubernetesVersion
	ng.Status.Conditions = newConditions
	ng.Status.ConditionSummary = conditionSummary

	if ng.Spec.NodeType == v1.NodeTypeCloudEphemeral {
		ng.Status.Desired = cloudResult.Desired
		ng.Status.Min = cloudResult.Min
		ng.Status.Max = cloudResult.Max
		ng.Status.Instances = cloudResult.Instances
		ng.Status.LastMachineFailures = ngcommon.EnsureNonNilMachineFailures(
			cloudstatus.ConvertMachineFailures(cloudResult.Failures),
		)
	} else {
		ng.Status.Desired = 0
		ng.Status.Min = 0
		ng.Status.Max = 0
		ng.Status.Instances = 0
		ng.Status.LastMachineFailures = nil
	}

	// Persist status.engine, which get_crds used to write and which the
	// MachineDeployment reconciler gates on. Only a definitive engine is
	// written: "None" (provider info absent yet, or genuinely engineless) is
	// left empty so a later reconcile — re-triggered by the cloud-provider
	// secret watch — can fill it, instead of getting stuck on a sticky "None".
	if ng.Status.Engine == "" {
		engine := derivedResult.Engine
		if engine != "" && engine != "None" {
			ng.Status.Engine = engine
		}
	}

	if !apiequality.Semantic.DeepEqual(statusBefore, ng.Status) {
		if err := r.Client.Status().Patch(ctx, ng, patch); err != nil {
			if apierrors.IsConflict(err) {
				logger.Info("nodegroup status patch conflict, likely concurrent update", "name", ng.Name)
			}
			logger.Error(err, "failed to patch nodegroup status")
			return ctrl.Result{}, errors.Join(err, inventoryErr)
		}
		logger.V(1).Info("patched nodegroup status", "name", ng.Name)
	} else {
		logger.V(1).Info("nodegroup status unchanged, patch skipped", "name", ng.Name)
	}

	// The engine was unknown when the list was published at the top; publish it now, so the
	// readers get the list together with the engine rather than on the next MachineDeployment event.
	if statusBefore.Engine == "" && ng.Status.Engine != "" {
		if err := r.publishInventory(ctx, ng); err != nil {
			logger.Error(err, "failed to publish nodegroup machineDeployments", "nodeGroup", ng.Name)
			inventoryErr = errors.Join(inventoryErr, err)
		}
	}

	processedService := processedstatus.Service{Client: r.Client}
	if err := processedService.PatchProcessedStatus(ctx, ng.Name); err != nil {
		logger.Error(err, "failed to patch nodegroup processed status", "name", ng.Name)
	}

	logger.V(1).Info("updated nodegroup status", "name", ng.Name, "nodes", nodeResult.NodesCount, "ready", nodeResult.ReadyCount, "upToDate", nodeResult.UpToDateCount)
	if inventoryErr != nil {
		// A returned error is requeued with backoff, and controller-runtime drops RequeueAfter
		// when one is present.
		return ctrl.Result{}, inventoryErr
	}
	// The For-predicate filters this controller's own status-write echoes, which also
	// suppresses the manager resync; the periodic requeue keeps unwatched status inputs
	// (cluster configuration, a later-created InstanceClass) from going stale forever.
	return ctrl.Result{RequeueAfter: statusResyncInterval}, nil
}
