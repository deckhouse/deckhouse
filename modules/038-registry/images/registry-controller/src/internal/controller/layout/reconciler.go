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

// Package layout reconciles the configuration into the objects the data plane
// reads: one RegistryStorage and one RegistryNode per node.
//
// Both are produced by a single reconciler on purpose. The air-gap transition
// removes the upstream from the storage and from every node layout, and it must
// happen as one decision: split across two reconcilers, a cluster could end up
// with nodes pointing at an upstream the storage has already forgotten.
//
// Every input maps to the same request key — the RegistryConfig singleton — so
// reconciliations serialize and the layout is always computed from one coherent
// snapshot.
package layout

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	registryv1alpha1 "github.com/deckhouse/deckhouse/go_lib/registry/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/go_lib/registry/apis/mirrors"
	"github.com/deckhouse/deckhouse/go_lib/registry/apis/upstreams"
	constant "github.com/deckhouse/deckhouse/go_lib/registry/const"

	"github.com/deckhouse/registry-controller/internal/controller/config"
	"github.com/deckhouse/registry-controller/internal/layout"
	"github.com/deckhouse/registry-controller/internal/metrics"
	"github.com/deckhouse/registry-controller/internal/probe"
	"github.com/deckhouse/registry-controller/internal/register"
)

const (
	// ControllerName identifies this controller in logs, events and the
	// --disable-controllers flag.
	ControllerName = "registry-layout"

	// Namespace holds the module's in-cluster components.
	Namespace = "d8-system"

	// StorageAccessSecretName holds what a client needs to reach the storage: the
	// certificate authority of its serving certificate, the read credentials and the
	// replicas' addresses.
	//
	// An interim contract with the storage PKI work: the controller only consumes
	// it, and does not care whether a hook or a controller produced it.
	//
	// registry-storage-client rather than registry-storage-access, which carries the
	// same values beside the sync account and the upload signing secret of the storage
	// pod. The controller needs neither, and its Role grants this secret alone, so what
	// it can read is what every node already holds.
	StorageAccessSecretName = "registry-storage-client"

	storageAccessCAKey        = "ca.crt"
	storageAccessUsernameKey  = "username"
	storageAccessPasswordKey  = "password"
	storageAccessAddressesKey = "addresses"

	// masterNodeGroup is the node group whose maintenance windows place the garbage
	// collection, being the one the storage replicas run on.
	masterNodeGroup = "master"

	// syncerContainer is the storage pod's container that reports into RegistryStorage.status — see
	// leaderSyncerStarted.
	syncerContainer = "syncer"

	// StorageLeaseName is the election lease the storage replicas take to decide which
	// of them fills the cache, and the authority on which one leads.
	//
	// Read here rather than trusting the Role each replica writes about itself, because a
	// replica that has gone away cannot retract its claim. It must be the same name the
	// syncer's --lease-name defaults to.
	StorageLeaseName = "registry-storage"

	// probeRetryInterval is how often a rejected upstream is retried.
	//
	// A failed probe means "unreachable OR wrong", and the two cannot be told
	// apart from one attempt. Retrying means a registry that was merely down gets
	// picked up on its own, without the operator having to touch the object.
	probeRetryInterval = time.Minute

	// serviceRetryInterval: how soon the store's selectorless Service is looked for again once Helm may
	// have created it, after the previous implementation's Service went.
	serviceRetryInterval = 15 * time.Second
)

func init() {
	register.RegisterController(ControllerName, &registryv1alpha1.RegistryConfig{}, &Reconciler{})
}

// InjectStorePath satisfies register.NeedsStorePath.
func (r *Reconciler) InjectStorePath(path string) { r.StorePath = path }

// InjectAPIReader satisfies register.NeedsAPIReader.
func (r *Reconciler) InjectAPIReader(reader client.Reader) { r.Reader = reader }

// Reconciler compiles the configuration into the per-node and storage layout.
type Reconciler struct {
	register.Base

	// StorePath is where the store keeps its blobs on a node, as the module mounts it.
	// Injected, because a node with a read-only root filesystem has nowhere to put them
	// under /opt and only the module knows which kind of node this cluster's store runs
	// on. See register.NeedsStorePath.
	StorePath string

	// Reader reads past the cache, for the cluster-wide count of what still names the upstream.
	// See countUpstreamReferences. Unset, the count is not taken, which withholds the air-gap.
	Reader client.Reader

	// references keeps the last count for the reconciliations that follow it closely.
	references upstreamReferenceCounter

	// now is the clock the count is aged by. Left unset it is the real one.
	now func() time.Time

	// heldOnStaleReport is the lease holder whose stale report was last said to hold the upstream, so
	// that it is said once per hold. See logHeldOnAStaleReport.
	heldOnStaleReport atomic.Pointer[string]

	// Prober verifies a changed primary upstream before the cluster is switched
	// over to it. Injectable so the reconciliation is testable without a registry;
	// left unset it defaults to the real one.
	Prober probe.Prober
}

// prober defaults at the point of use rather than in a setup hook, so the
// reconciler is correct however it was constructed.
func (r *Reconciler) prober() probe.Prober {
	if r.Prober != nil {
		return r.Prober
	}
	return &probe.Registry{}
}

var _ register.Reconciler = (*Reconciler)(nil)

// SetupWatches funnels every input into the singleton request key.
func (r *Reconciler) SetupWatches(w register.Watcher) {
	toSingleton := handler.EnqueueRequestsFromMapFunc(
		func(_ context.Context, _ client.Object) []reconcile.Request {
			return []reconcile.Request{{
				NamespacedName: types.NamespacedName{Name: registryv1alpha1.SingletonName},
			}}
		},
	)

	// Nodes drive the set of RegistryNode objects.
	w.Watches(&corev1.Node{}, toSingleton)
	// The storage status carries the fill progress that gates the air-gap
	// transition, and its spec carries the last applied upstream.
	w.Watches(&registryv1alpha1.RegistryStorage{}, toSingleton)
	// Someone editing a node layout by hand must be corrected.
	w.Watches(&registryv1alpha1.RegistryNode{}, toSingleton)
	// Any writer may declare an additional upstream at any time.
	w.Watches(&registryv1alpha1.RegistryUpstream{}, toSingleton)
	// A mirror is laid out for the nodes its selector picks, so the nodes' labels are an input
	// too; the Node watch above carries those.
	w.Watches(&registryv1alpha1.RegistryMirror{}, toSingleton)
	// The storage lease, for who holds it: the publication endpoint follows the leader, and a push
	// sent to the previous one until something else happens to trigger a pass is a push the cluster
	// does not read. Renewals change the lease every few seconds and say nothing new, so only a
	// change of holder is let through.
	w.Watches(&coordinationv1.Lease{}, toSingleton, builder.WithPredicates(storageLeaseHolderChanged()))
	// The storage pods, for when the syncer on the leader's node started: without them a restart of
	// that syncer reaches status.safeToDropUpstream only with the next pass for another reason, and
	// the field keeps saying true on the previous process's report. Only what leaderSyncerStarted
	// reads is let through, not every status update of the pod.
	w.Watches(&corev1.Pod{}, toSingleton, builder.WithPredicates(storagePodSyncerChanged()))
}

// storagePodSyncerChanged lets through a storage pod being created or deleted, and a change in what
// leaderSyncerStarted reads from it: its node, its deletion, and when its syncer started while Ready.
func storagePodSyncerChanged() predicate.Predicate {
	isStorage := func(object client.Object) bool {
		return object.GetNamespace() == Namespace && object.GetLabels()["app"] == storeAppLabel
	}
	changed := func(previous, current client.Object) bool {
		oldPod, okOld := previous.(*corev1.Pod)
		newPod, okNew := current.(*corev1.Pod)
		if !okOld || !okNew {
			return false
		}
		oldStarted, newStarted := syncerStarted(oldPod), syncerStarted(newPod)
		return oldPod.Spec.NodeName != newPod.Spec.NodeName ||
			(oldPod.DeletionTimestamp == nil) != (newPod.DeletionTimestamp == nil) ||
			(oldStarted == nil) != (newStarted == nil) ||
			(oldStarted != nil && !oldStarted.Equal(newStarted))
	}
	return predicate.Funcs{
		CreateFunc:  func(e event.CreateEvent) bool { return isStorage(e.Object) },
		DeleteFunc:  func(e event.DeleteEvent) bool { return isStorage(e.Object) },
		GenericFunc: func(event.GenericEvent) bool { return false },
		UpdateFunc: func(e event.UpdateEvent) bool {
			return isStorage(e.ObjectNew) && changed(e.ObjectOld, e.ObjectNew)
		},
	}
}

// storageLeaseHolderChanged lets through the storage lease being created, deleted, or changing hands.
func storageLeaseHolderChanged() predicate.Predicate {
	holder := func(object client.Object) string {
		lease, ok := object.(*coordinationv1.Lease)
		if !ok || lease.Spec.HolderIdentity == nil {
			return ""
		}
		return *lease.Spec.HolderIdentity
	}
	isStorage := func(object client.Object) bool {
		return object.GetNamespace() == Namespace && object.GetName() == StorageLeaseName
	}
	return predicate.Funcs{
		CreateFunc:  func(e event.CreateEvent) bool { return isStorage(e.Object) },
		DeleteFunc:  func(e event.DeleteEvent) bool { return isStorage(e.Object) },
		GenericFunc: func(event.GenericEvent) bool { return false },
		UpdateFunc: func(e event.UpdateEvent) bool {
			return isStorage(e.ObjectNew) && holder(e.ObjectOld) != holder(e.ObjectNew)
		},
	}
}

func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)

	if req.Name != registryv1alpha1.SingletonName {
		return ctrl.Result{}, nil
	}

	cfg := &registryv1alpha1.RegistryConfig{}
	if err := r.Client.Get(ctx, req.NamespacedName, cfg); err != nil {
		if apierrors.IsNotFound(err) {
			// No configuration means nothing to compile. Existing objects are left
			// alone: the components keep serving images from what they already have,
			// which is what makes the data plane survive a dead control plane.
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	// A spec that does not validate is not projected. Compiling a broken
	// configuration into the node layouts would push the mistake all the way to
	// containerd, where it is far more expensive to undo.
	if errs := config.Validate(cfg); len(errs) > 0 {
		log.Info("skipping layout: the configuration is invalid", "errors", errs.ToAggregate().Error())
		return ctrl.Result{}, nil
	}

	inputs, err := r.collectInputs(ctx, cfg)
	if err != nil {
		return ctrl.Result{}, err
	}

	// The additional upstreams are arbitrated before the layout is computed, so a
	// rejected one never reaches a node.
	verdicts, err := r.arbitrateUpstreams(ctx, cfg, &inputs)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("arbitrating RegistryUpstream objects: %w", err)
	}

	mirrorVerdicts, err := r.arbitrateMirrors(ctx, &inputs)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("arbitrating RegistryMirror objects: %w", err)
	}

	probeFailure := r.probeUpstream(ctx, cfg, &inputs)

	desired := layout.Compute(inputs)

	if desired.DropUpstream {
		// Logged once per transition: DropUpstream is set only while an upstream is still in
		// effect, which with air-gap configured is the applied one, so the line names what is cut.
		var dropped string
		if inputs.AppliedUpstream != nil {
			dropped = inputs.AppliedUpstream.Host
		}
		log.Info("the storage leader holds the expected set; dropping the upstream and going air-gap",
			"upstream", dropped)
	}

	// The one transition in the design that can cut every node off from images, and the
	// one place a wait leaves no trace in any object: the configuration says air-gap, the
	// layout still holds an upstream, and both look settled. Recorded so the wait itself
	// can be alerted on.
	observeAirGapWait(cfg.Spec.Primary.Upstream == nil, desired.HeldUpstream != nil)
	observeRejections(verdicts)
	observeMirrorRejections(mirrorVerdicts)

	// Before anything that references them. The layouts below name keys in this Secret
	// instead of carrying credentials, so an agent that reads a layout whose key is not
	// there yet authenticates with nothing and gets a 401 that explains none of this.
	// serviceAwaited: the cache runs and the Service is not yet the store's selectorless one, which
	// nothing watched here announces (Services are not watched); asked again rather than left empty.
	serviceAwaited := false
	if err := r.applyAuthSecret(ctx, desired.Credentials); err != nil {
		return ctrl.Result{}, fmt.Errorf("applying the resolved auth Secret: %w", err)
	}
	if err := r.applyStorage(ctx, desired.Storage, inputs.UpstreamReferences); err != nil {
		return ctrl.Result{}, fmt.Errorf("applying RegistryStorage: %w", err)
	}
	if desired.Storage != nil {
		// Where a push goes follows where the cluster reads from: the same leader the agents were
		// just pointed at. See applyPushEndpoint.
		storage := &registryv1alpha1.RegistryStorage{}
		if err := r.Client.Get(ctx, types.NamespacedName{Name: registryv1alpha1.SingletonName}, storage); err != nil {
			return ctrl.Result{}, fmt.Errorf("reading RegistryStorage: %w", err)
		}
		if err := r.applyPushEndpoint(ctx, storage, inputs.StorageAccess.Leader); err != nil {
			return ctrl.Result{}, err
		}
		// And where a pod reads: the replica the nodes read from, by the same choice. See
		// applyServiceEndpoint.
		pointed, err := r.applyServiceEndpoint(ctx, storage, layout.StorageEndpoint(inputs.StorageAccess))
		if err != nil {
			return ctrl.Result{}, err
		}
		serviceAwaited = !pointed
	}
	if err := r.applyNodes(ctx, desired.Nodes, cfg.UID); err != nil {
		return ctrl.Result{}, fmt.Errorf("applying RegistryNode objects: %w", err)
	}

	// The status is written last, so it describes a layout that is already in
	// place rather than one that was merely intended.
	// The digest of the credentials that went into the Secret alongside this upstream, so
	// the record says which credentials are in effect without being able to disclose them.
	heldAuth := desired.Credentials[constant.AuthKeyUpstream]
	recorded, recordedDigest := desired.HeldUpstream, heldAuth.AuthDigest()
	if probeFailure != nil {
		// Only a probe that passed changes the record. The record is what unchangedUpstream
		// compares with to skip the next probe, so writing an upstream that just failed — which
		// a fresh cluster runs on regardless, see layout.Inputs.NothingApplied — would turn one
		// failure into "Probed" on the following pass and never probe it again.
		recorded, recordedDigest = cfg.Status.EffectiveUpstream, cfg.Status.EffectiveUpstreamAuthDigest
	}
	if err := r.patchConfigStatus(
		ctx, cfg, recorded, recordedDigest, probeFailure,
	); err != nil {
		return ctrl.Result{}, fmt.Errorf("patching status of RegistryConfig: %w", err)
	}
	if err := r.patchUpstreamVerdicts(ctx, verdicts); err != nil {
		return ctrl.Result{}, fmt.Errorf("patching status of RegistryUpstream objects: %w", err)
	}
	if err := r.patchMirrorVerdicts(ctx, mirrorVerdicts); err != nil {
		return ctrl.Result{}, fmt.Errorf("patching status of RegistryMirror objects: %w", err)
	}

	// Last, and only once every node reports that the agent serves the pull path: what the previous
	// implementation left answering the in-cluster address is removed here rather than by Helm. See
	// legacy_cleanup.go for what happens when it goes too early — it cost a cluster.
	//
	// The statuses are re-read rather than taken from `desired`: that describes what was just
	// applied, while the decision needs what the agents have reported back, which is a later fact.
	applied := &registryv1alpha1.RegistryNodeList{}
	if err := r.Client.List(ctx, applied); err != nil {
		return ctrl.Result{}, fmt.Errorf("listing RegistryNode objects: %w", err)
	}
	if err := r.removeLegacyPullPath(ctx, applied.Items); err != nil {
		return ctrl.Result{}, err
	}

	if probeFailure != nil {
		// Retry: the upstream may be down rather than wrong, and the operator should
		// not have to touch anything for a recovered registry to be picked up.
		return ctrl.Result{RequeueAfter: probeRetryInterval}, nil
	}
	if cfg.Spec.Primary.Upstream == nil && desired.HeldUpstream != nil && inputs.LeaderFull {
		// Held only on what still names the upstream, and nothing watched here changes when a
		// rollout elsewhere finishes. Asked again rather than left to the next unrelated event.
		return ctrl.Result{RequeueAfter: referenceScanInterval}, nil
	}
	if serviceAwaited {
		return ctrl.Result{RequeueAfter: serviceRetryInterval}, nil
	}
	return ctrl.Result{}, nil
}

// arbitrateUpstreams resolves the additional upstreams and puts the accepted ones
// into the layout inputs.
func (r *Reconciler) arbitrateUpstreams(
	ctx context.Context, cfg *registryv1alpha1.RegistryConfig, inputs *layout.Inputs,
) (map[string]upstreams.Verdict, error) {
	list := &registryv1alpha1.RegistryUpstreamList{}
	if err := r.Client.List(ctx, list); err != nil {
		return nil, err
	}

	result := upstreams.Arbitrate(cfg.Spec.Primary.Upstream, list.Items)
	inputs.Routes = result.Routes
	return result.Verdicts, nil
}

// arbitrateMirrors decides which mirrors take effect on which nodes, and puts them into the layout
// inputs.
func (r *Reconciler) arbitrateMirrors(
	ctx context.Context, inputs *layout.Inputs,
) (map[string]mirrors.Verdict, error) {
	list := &registryv1alpha1.RegistryMirrorList{}
	if err := r.Client.List(ctx, list); err != nil {
		return nil, err
	}
	if len(list.Items) == 0 {
		return nil, nil
	}

	nodes := &corev1.NodeList{}
	if err := r.Client.List(ctx, nodes); err != nil {
		return nil, fmt.Errorf("listing nodes: %w", err)
	}
	candidates := make([]mirrors.Node, 0, len(nodes.Items))
	for i := range nodes.Items {
		candidates = append(candidates, mirrors.Node{Name: nodes.Items[i].Name, Labels: nodes.Items[i].Labels})
	}

	result := mirrors.Arbitrate(list.Items, candidates)
	inputs.Mirrors = result.Nodes
	return result.Verdicts, nil
}

// patchMirrorVerdicts tells each RegistryMirror whether, and for how many nodes, it took effect.
func (r *Reconciler) patchMirrorVerdicts(ctx context.Context, verdicts map[string]mirrors.Verdict) error {
	for name, verdict := range verdicts {
		mirror := &registryv1alpha1.RegistryMirror{}
		if err := r.Client.Get(ctx, types.NamespacedName{Name: name}, mirror); err != nil {
			if apierrors.IsNotFound(err) {
				// Deleted between the arbitration and now; nothing to tell anyone.
				continue
			}
			return err
		}

		patch := client.MergeFromWithOptions(mirror.DeepCopy(), client.MergeFromWithOptimisticLock{})

		condition := metav1.Condition{
			Type:               registryv1alpha1.ConditionAccepted,
			ObservedGeneration: mirror.Generation,
			Reason:             verdict.Reason,
		}
		if verdict.Accepted {
			condition.Status = metav1.ConditionTrue
			condition.Message = fmt.Sprintf("The mirror is laid out for %d node(s).", verdict.MatchedNodes)
		} else {
			condition.Status = metav1.ConditionFalse
			condition.Message = verdict.Message
		}

		unchanged := mirror.Status.MatchedNodes == verdict.MatchedNodes &&
			mirror.Status.ObservedGeneration == mirror.Generation

		mirror.Status.MatchedNodes = verdict.MatchedNodes
		mirror.Status.ObservedGeneration = mirror.Generation
		changed := apimeta.SetStatusCondition(&mirror.Status.Conditions, condition)

		if unchanged && !changed {
			continue
		}
		if err := r.Client.Status().Patch(ctx, mirror, patch); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}

	return nil
}

// unchangedUpstream answers whether the configured upstream is the one already in effect.
//
// Compared in two parts because the record holds only one of them. The addresses are
// compared directly; the credentials are compared through the digest that was recorded
// beside them, since recording the credentials themselves would put a license key in a
// cluster-scoped resource. Both halves matter: a rotated license under an unchanged address
// is exactly the change that has to be probed before the cluster is switched onto it.
func unchangedUpstream(
	desired, effective *registryv1alpha1.Upstream, effectiveDigest string,
) bool {
	if desired == nil || effective == nil {
		return false
	}

	// Compared without credentials on either side: the recorded copy has none, so leaving
	// them in would make every comparison unequal.
	withoutAuth := func(upstream *registryv1alpha1.Upstream) *registryv1alpha1.Upstream {
		stripped := upstream.DeepCopy()
		stripped.Endpoint.Auth = nil
		for i := range stripped.Mirrors {
			stripped.Mirrors[i].Auth = nil
		}
		return stripped
	}

	if !equality.Semantic.DeepEqual(withoutAuth(desired), withoutAuth(effective)) {
		return false
	}
	return desired.Endpoint.Auth.AuthDigest() == effectiveDigest
}

// probeUpstream verifies a CHANGED primary upstream before the cluster is switched
// to it, and returns the failure that must hold the switch back.
//
// Only a change is probed. Probing an unchanged upstream on every reconciliation
// would turn a transient outage of the registry into a configuration rollback,
// which is the opposite of what this is for.
func (r *Reconciler) probeUpstream(
	ctx context.Context, cfg *registryv1alpha1.RegistryConfig, inputs *layout.Inputs,
) error {
	log := ctrl.LoggerFrom(ctx)

	desired := cfg.Spec.Primary.Upstream
	if desired == nil {
		// Air-gap is not probed: it is gated on cache completeness instead.
		return nil
	}
	if unchangedUpstream(desired, cfg.Status.EffectiveUpstream, cfg.Status.EffectiveUpstreamAuthDigest) {
		return nil
	}

	if err := r.prober().Probe(ctx, desired); err != nil {
		// Deliberately not returned as a reconcile error: the layout still has to be
		// applied, holding the previous upstream. Failing the whole reconciliation
		// would leave the rest of the cluster unconverged over an unreachable
		// registry.
		log.Info("the configured primary upstream did not pass its preflight probe; holding the last known good one",
			"host", desired.Host, "error", err.Error())
		inputs.UpstreamProbeFailed = true
		metrics.UpstreamProbes.WithLabelValues(probeOutcome(err)).Inc()
		return err
	}

	log.Info("the configured primary upstream passed its preflight probe", "host", desired.Host)
	metrics.UpstreamProbes.WithLabelValues(metrics.OutcomeAccepted).Inc()
	return nil
}

// observeAirGapWait records whether the cluster is waiting to become air-gapped.
func observeAirGapWait(wantAirGap, stillHoldingUpstream bool) {
	if wantAirGap && stillHoldingUpstream {
		metrics.AirGapHeld.Set(1)
		return
	}
	metrics.AirGapHeld.Set(0)
}

// observeRejections records how many additional registries arbitration refused.
//
// Reset each pass rather than accumulated: a reason that no longer applies has to go away,
// or the gauge would keep reporting a conflict an operator has already resolved.
func observeRejections(verdicts map[string]upstreams.Verdict) {
	counts := map[string]float64{}
	for _, verdict := range verdicts {
		if verdict.Accepted {
			continue
		}
		counts[verdict.Reason]++
	}

	metrics.UpstreamsRejected.Reset()
	for reason, count := range counts {
		metrics.UpstreamsRejected.WithLabelValues(reason).Set(count)
	}
}

// observeMirrorRejections records how many mirrors arbitration refused, reset each pass like
// observeRejections.
func observeMirrorRejections(verdicts map[string]mirrors.Verdict) {
	counts := map[string]float64{}
	for _, verdict := range verdicts {
		if verdict.Accepted {
			continue
		}
		counts[verdict.Reason]++
	}

	metrics.MirrorsRejected.Reset()
	for reason, count := range counts {
		metrics.MirrorsRejected.WithLabelValues(reason).Set(count)
	}
}

// probeOutcome names why a probe refused, since the reconciler treats the three the same
// and an operator does not: unreachable is a network or a registry, rejected credentials
// are a license, and a missing sentinel is the wrong repository path.
func probeOutcome(err error) string {
	failure, ok := probe.AsFailure(err)
	if !ok {
		return metrics.OutcomeUnreachable
	}

	switch failure.Kind {
	case probe.FailureAuth:
		return metrics.OutcomeAuth
	case probe.FailureSentinel:
		return metrics.OutcomeSentinel
	default:
		return metrics.OutcomeUnreachable
	}
}

// patchConfigStatus records which upstream is in effect and why, which is what
// makes a held upstream explainable instead of looking like the change was lost.
func (r *Reconciler) patchConfigStatus(
	ctx context.Context, cfg *registryv1alpha1.RegistryConfig,
	heldUpstream *registryv1alpha1.Upstream, heldAuthDigest string, probeFailure error,
) error {
	// Locked for the same reason as the storage summary below, plus one of its own: the conditions
	// of this object are written by two reconcilers, and a merge patch of a list replaces the whole
	// list — so an unlocked write from either would drop whatever the other had just recorded.
	patch := client.MergeFromWithOptions(cfg.DeepCopy(), client.MergeFromWithOptimisticLock{})

	condition := metav1.Condition{
		Type:               registryv1alpha1.ConditionUpstreamValid,
		ObservedGeneration: cfg.Generation,
	}
	switch {
	case probeFailure != nil:
		condition.Status = metav1.ConditionFalse
		condition.Reason = registryv1alpha1.ReasonProbeFailed
		condition.Message = probeFailure.Error()
		if failure, ok := probe.AsFailure(probeFailure); ok {
			condition.Reason = failure.Reason()
		}
	case cfg.Spec.Primary.Upstream == nil:
		condition.Status = metav1.ConditionTrue
		condition.Reason = registryv1alpha1.ReasonAirGap
		condition.Message = "No upstream is configured; the cache is the source of images."
	default:
		condition.Status = metav1.ConditionTrue
		condition.Reason = registryv1alpha1.ReasonProbed
		condition.Message = "The primary upstream is reachable, accepts the credentials and serves Deckhouse content."
	}

	previous := cfg.Status.EffectiveUpstream
	previousDigest := cfg.Status.EffectiveUpstreamAuthDigest
	cfg.Status.EffectiveUpstream = heldUpstream.DeepCopy()
	cfg.Status.EffectiveUpstreamAuthDigest = heldAuthDigest

	changed := apimeta.SetStatusCondition(&cfg.Status.Conditions, condition)
	if !changed &&
		equality.Semantic.DeepEqual(previous, cfg.Status.EffectiveUpstream) &&
		previousDigest == cfg.Status.EffectiveUpstreamAuthDigest {
		return nil
	}

	return r.Client.Status().Patch(ctx, cfg, patch)
}

// patchUpstreamVerdicts tells each writer whether their upstream took effect.
func (r *Reconciler) patchUpstreamVerdicts(
	ctx context.Context, verdicts map[string]upstreams.Verdict,
) error {
	for name, verdict := range verdicts {
		upstream := &registryv1alpha1.RegistryUpstream{}
		if err := r.Client.Get(ctx, types.NamespacedName{Name: name}, upstream); err != nil {
			if apierrors.IsNotFound(err) {
				// Deleted between the arbitration and now; nothing to tell anyone.
				continue
			}
			return err
		}
		if !verdict.IsFor(upstream.UID, upstream.Generation) {
			// Created again or edited since the arbitration listed it; its own event brings
			// a verdict for what it is now.
			continue
		}

		patch := client.MergeFromWithOptions(upstream.DeepCopy(), client.MergeFromWithOptimisticLock{})

		condition := metav1.Condition{
			Type:               registryv1alpha1.ConditionAccepted,
			ObservedGeneration: upstream.Generation,
			Reason:             verdict.Reason,
		}
		if verdict.Accepted {
			condition.Status = metav1.ConditionTrue
			condition.Message = "The upstream is routed on every node."
		} else {
			condition.Status = metav1.ConditionFalse
			condition.Message = verdict.Conflict
		}

		unchanged := upstream.Status.Accepted == verdict.Accepted &&
			upstream.Status.Conflict == verdict.Conflict &&
			upstream.Status.ObservedGeneration == upstream.Generation

		upstream.Status.Accepted = verdict.Accepted
		upstream.Status.Conflict = verdict.Conflict
		upstream.Status.ObservedGeneration = upstream.Generation
		changed := apimeta.SetStatusCondition(&upstream.Status.Conditions, condition)

		if unchanged && !changed {
			continue
		}
		if err := r.Client.Status().Patch(ctx, upstream, patch); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}

	return nil
}

func (r *Reconciler) collectInputs(
	ctx context.Context, cfg *registryv1alpha1.RegistryConfig,
) (layout.Inputs, error) {
	inputs := layout.Inputs{
		Config:    cfg.Spec,
		StorePath: r.StorePath,
		// The controller's own record of what is in effect. Taken from the status
		// rather than from RegistryStorage.spec so that the hold works identically
		// with the cache off, where no storage object exists to remember anything.
		AppliedUpstream: cfg.Status.EffectiveUpstream,
	}

	// Where an operator has already said disruption is acceptable, which is where the
	// garbage collection goes unless they said otherwise. Read best-effort: a cluster
	// without those windows, or without permission to read them, gets the night default
	// rather than no collection at all.
	inputs.MaintenanceWindows = r.maintenanceWindows(ctx)

	// Where agents are pointed first. See layout.LeaderAddress.
	var leaderAddress string
	var leaseHolder string

	storage := &registryv1alpha1.RegistryStorage{}
	err := r.Client.Get(ctx, types.NamespacedName{Name: registryv1alpha1.SingletonName}, storage)
	switch {
	case err == nil:
		leaseHolder = r.storageLeaseHolder(ctx)
		inputs.LeaderFull = layout.LeaderFull(storage.Status.Replicas, leaseHolder)
		inputs.LeaderCurrent = layout.LeaderReportCurrent(
			storage.Status.Replicas, leaseHolder, r.leaderSyncerStarted(ctx, leaseHolder))
		// Kept for the storage access below, which is assembled later in this function and would
		// otherwise overwrite it.
		leaderAddress = layout.LeaderAddress(storage.Status.Replicas, leaseHolder)
		if inputs.AppliedUpstream == nil {
			// Nothing recorded yet, which is what an upgrade from a release without
			// the status field looks like. The upstream the storage is running on is
			// the truth in that case.
			inputs.AppliedUpstream = storage.Spec.Upstream
		}
		inputs.UpstreamReferences = r.upstreamReferences(ctx, cfg, inputs.AppliedUpstream, inputs.LeaderFull)
		r.logHeldOnAStaleReport(ctx, cfg, inputs, storage.Status.Replicas, leaseHolder)
	case apierrors.IsNotFound(err):
		inputs.NothingApplied = cfg.Status.EffectiveUpstream == nil
	default:
		return inputs, fmt.Errorf("reading RegistryStorage: %w", err)
	}

	// What this module wrote last time, for the upstream it may now be holding without any
	// credentials of its own. See layout.Inputs.PersistedCredentials.
	inputs.PersistedCredentials = r.persistedCredentials(ctx)

	nodes := &corev1.NodeList{}
	if err := r.Client.List(ctx, nodes); err != nil {
		return inputs, fmt.Errorf("listing nodes: %w", err)
	}
	inputs.Nodes = make([]string, 0, len(nodes.Items))
	for i := range nodes.Items {
		inputs.Nodes = append(inputs.Nodes, nodes.Items[i].Name)
	}
	// Where a storage replica is expected: the nodes the StatefulSet is placed on, selected the same
	// way (helm_lib_node_selector "master").
	storageNodes := layout.StorageNodes(nodes.Items)
	if storage.Name != "" {
		inputs.FollowersBehind = layout.FollowersBehind(
			storage.Status.Replicas, leaseHolder, storageNodes)
	}

	if cfg.Spec.Storage.Cache {
		access, err := r.storageAccess(ctx, storage.Status.Replicas)
		if err != nil {
			return inputs, err
		}
		access.Leader = leaderAddress
		if leaderAddress == "" {
			// No leader to name, so the endpoint stays where the nodes already have it until a
			// new one reports. See layout.StorageEndpointInUse.
			//
			// Into the access only, not into Leader: the publication endpoint is not kept the same
			// way. A push has to land on the leader, the replica the others replicate from, and with
			// the lease empty nothing says which replica that will be, so it is refused instead.
			access.Previous, err = r.storageEndpointInUse(ctx, access.Addresses)
			if err != nil {
				return inputs, err
			}
		}
		inputs.StorageAccess = access
	}

	return inputs, nil
}

// storageEndpointInUse reads the Storage endpoint the node layouts carry now. See
// layout.StorageEndpointInUse.
//
// An error rather than an empty answer. Empty means "no endpoint to keep", and the layout then moves
// every node to the first address — the very rewrite this exists to avoid, made because a list
// failed. applyNodes lists the same objects a moment later and would fail on the same error anyway.
func (r *Reconciler) storageEndpointInUse(ctx context.Context, addresses []string) (string, error) {
	existing := &registryv1alpha1.RegistryNodeList{}
	if err := r.Client.List(ctx, existing); err != nil {
		return "", fmt.Errorf("listing RegistryNode objects: %w", err)
	}

	specs := make([]registryv1alpha1.RegistryNodeSpec, 0, len(existing.Items))
	for i := range existing.Items {
		specs = append(specs, existing.Items[i].Spec)
	}
	return layout.StorageEndpointInUse(specs, addresses), nil
}

// persistedCredentials reads back the credentials this module wrote last time.
//
// Best-effort, and nil on any failure: they exist to give a held upstream back the credentials
// it was working with, and a hold arriving without them is the state this repairs rather than a
// reason to abandon the reconciliation.
//
// A plain Get, which reaches the API rather than a cache, because the manager excludes Secrets
// from its cache: the role granting this one is scoped by resourceNames, and such a rule cannot
// authorize the list an informer needs.
func (r *Reconciler) persistedCredentials(ctx context.Context) map[string]registryv1alpha1.Auth {
	secret := &corev1.Secret{}
	key := types.NamespacedName{Namespace: Namespace, Name: constant.AuthSecretName}
	if err := r.Client.Get(ctx, key, secret); err != nil {
		return nil
	}

	out := make(map[string]registryv1alpha1.Auth, len(secret.Data))
	for name := range secret.Data {
		// The pre-encoded form, which is the only form applyAuthSecret writes.
		if value := string(secret.Data[name]); value != "" {
			out[name] = registryv1alpha1.Auth{Auth: value}
		}
	}
	return out
}

// storageLeaseHolder is the node whose replica currently fills the cache, or empty when
// nobody holds the lease and when it cannot be read.
//
// Empty on failure rather than an error, and empty is the safe answer: without a known leader
// nothing reports as complete, so the cluster keeps its upstream. The alternative — falling
// back to the Role a replica wrote about itself — is what this exists to avoid, since a replica
// that has gone away leaves that claim behind.
func (r *Reconciler) storageLeaseHolder(ctx context.Context) string {
	lease := &coordinationv1.Lease{}
	key := types.NamespacedName{Namespace: Namespace, Name: StorageLeaseName}
	if err := r.Client.Get(ctx, key, lease); err != nil {
		return ""
	}
	if lease.Spec.HolderIdentity == nil {
		return ""
	}
	return *lease.Spec.HolderIdentity
}

// logHeldOnAStaleReport says, once per hold, that the upstream is held for nothing but the leader's
// report not being the running syncer's — see layout.LeaderReportCurrent. Nothing else in any object
// says so: the leader reads full and nothing names the upstream. The hold ends with the report that
// stamps it, which wakes this controller, or is looked at again on the referenceScanInterval requeue
// while the pod is not Ready.
//
// A report with no stamp at all is said apart, because it has a second cause that does not settle on
// its own: a syncer from before the stamp existed, on the leader during a module update. The
// storage-update controller replaces the leader last, and not while any replica is missing or not
// serving, so that hold lasts until the leader's pod runs the new syncer — or until someone deletes
// that pod, which is safe while the upstream is held.
func (r *Reconciler) logHeldOnAStaleReport(
	ctx context.Context, cfg *registryv1alpha1.RegistryConfig, inputs layout.Inputs,
	replicas []registryv1alpha1.StorageReplicaStatus, holder string,
) {
	// UpstreamReferences is counted only while the leader is full and an upstream is held.
	held := cfg.Spec.Primary.Upstream == nil && inputs.LeaderFull && !inputs.LeaderCurrent &&
		inputs.UpstreamReferences != nil && *inputs.UpstreamReferences == 0
	if !held {
		r.heldOnStaleReport.Store(nil)
		return
	}
	if last := r.heldOnStaleReport.Load(); last != nil && *last == holder {
		return
	}
	r.heldOnStaleReport.Store(&holder)
	for i := range replicas {
		if replicas[i].Node == holder && replicas[i].SyncerStartedAt == nil {
			ctrl.LoggerFrom(ctx).Info("the upstream is held: the storage leader's report has no syncerStartedAt; "+
				"its syncer has not read its store since it started, or predates that field and stamps nothing "+
				"until its pod is replaced", "leader", holder)
			return
		}
	}
	ctrl.LoggerFrom(ctx).Info("the upstream is held: the storage leader's report predates the syncer running "+
		"on its node, or that syncer's pod is not Ready; waiting for it to read its store", "leader", holder)
}

// leaderSyncerStarted is when the syncer container started in the storage pod on the lease holder's
// node, or nil when no pod there can say: none, more than one, one that is not Ready, or one whose
// syncer is not running. Nil holds the upstream — see layout.LeaderReportCurrent.
//
// Read from the cache, as the lease is. A pod lags its container by the kubelet's report and the
// informer's, a second or two in which a container that has just died still reads as running; the
// report accepted then is the one its process wrote about a store it had in hand.
//
// The identity in the lease is the node name, which is the pod's spec.nodeName — see NODE_NAME in the
// StatefulSet. A pod on its way out is not counted: beside it, its replacement is the one that will
// run there.
func (r *Reconciler) leaderSyncerStarted(ctx context.Context, holder string) *metav1.Time {
	if holder == "" {
		return nil
	}
	pods := &corev1.PodList{}
	if err := r.Client.List(ctx, pods,
		client.InNamespace(Namespace), client.MatchingLabels{"app": storeAppLabel}); err != nil {
		ctrl.LoggerFrom(ctx).Error(err, "cannot list the storage pods; the upstream is held until they can be read")
		return nil
	}

	var leader *corev1.Pod
	for i := range pods.Items {
		pod := &pods.Items[i]
		if pod.Spec.NodeName != holder || pod.DeletionTimestamp != nil {
			continue
		}
		if leader != nil {
			return nil
		}
		leader = pod
	}
	if leader == nil {
		return nil
	}
	return syncerStarted(leader)
}

// syncerStarted is when the pod's syncer container started, or nil when the pod is not Ready or its
// syncer is not running.
func syncerStarted(pod *corev1.Pod) *metav1.Time {
	if !podReady(pod) {
		return nil
	}
	for i := range pod.Status.ContainerStatuses {
		status := &pod.Status.ContainerStatuses[i]
		if status.Name != syncerContainer {
			continue
		}
		if status.State.Running == nil || status.State.Running.StartedAt.IsZero() {
			return nil
		}
		started := status.State.Running.StartedAt
		return &started
	}
	return nil
}

// podReady reports whether the pod is running and its Ready condition is true.
func podReady(pod *corev1.Pod) bool {
	if pod.Status.Phase != corev1.PodRunning {
		return false
	}
	for i := range pod.Status.Conditions {
		if pod.Status.Conditions[i].Type == corev1.PodReady {
			return pod.Status.Conditions[i].Status == corev1.ConditionTrue
		}
	}
	return false
}

// maintenanceWindows reads the disruption windows of the master node group.
//
// Read as unstructured, so this controller takes no dependency on the node manager's Go types for
// four strings. Failures are swallowed on purpose: this only decides a default hour, and a cluster
// where it cannot be read should collect at night rather than never.
func (r *Reconciler) maintenanceWindows(ctx context.Context) []layout.MaintenanceWindow {
	group := &unstructured.Unstructured{}
	group.SetGroupVersionKind(schema.GroupVersionKind{
		Group: "deckhouse.io", Version: "v1", Kind: "NodeGroup",
	})

	if err := r.Client.Get(ctx, types.NamespacedName{Name: masterNodeGroup}, group); err != nil {
		return nil
	}

	raw, found, err := unstructured.NestedSlice(group.Object, "spec", "disruptions", "automatic", "windows")
	if err != nil || !found {
		return nil
	}

	windows := make([]layout.MaintenanceWindow, 0, len(raw))
	for _, item := range raw {
		entry, ok := item.(map[string]any)
		if !ok {
			continue
		}

		window := layout.MaintenanceWindow{}
		window.From, _, _ = unstructured.NestedString(entry, "from")
		window.To, _, _ = unstructured.NestedString(entry, "to")
		if days, ok, _ := unstructured.NestedStringSlice(entry, "days"); ok {
			window.Days = days
		}
		windows = append(windows, window)
	}
	return windows
}

// storageAccess reads how agents reach the storage.
//
// The secret names the replicas' node addresses; the port of each comes from what that replica
// reported, `replicas`. See layout.StorageAddresses.
//
// A missing secret is an error rather than a reason to proceed: writing a layout
// without the certificate authority and credentials would leave every agent
// unable to pull from the cache, and the node layout is exactly the thing that is
// expensive to get wrong.
func (r *Reconciler) storageAccess(
	ctx context.Context, replicas []registryv1alpha1.StorageReplicaStatus,
) (layout.Access, error) {
	secret := &corev1.Secret{}
	key := types.NamespacedName{Namespace: Namespace, Name: StorageAccessSecretName}

	if err := r.Client.Get(ctx, key, secret); err != nil {
		return layout.Access{}, fmt.Errorf("reading secret %s: %w", key, err)
	}

	access := layout.Access{CA: string(secret.Data[storageAccessCAKey])}
	if username := string(secret.Data[storageAccessUsernameKey]); username != "" {
		access.Auth = &registryv1alpha1.Auth{
			Username: username,
			Password: string(secret.Data[storageAccessPasswordKey]),
		}
	}

	var addresses []string
	for _, address := range strings.Split(string(secret.Data[storageAccessAddressesKey]), ",") {
		if trimmed := strings.TrimSpace(address); trimmed != "" {
			addresses = append(addresses, trimmed)
		}
	}
	access.Addresses = layout.StorageAddresses(addresses, replicas)

	if access.CA == "" {
		return layout.Access{}, fmt.Errorf("secret %s has no %s", key, storageAccessCAKey)
	}
	if len(access.Addresses) == 0 {
		// Refused rather than worked around. Without an address the cache cannot be
		// reached, and a layout that named the Service instead would look right and fail
		// on every node: an agent runs in the host network, where a cluster DNS name does
		// not resolve.
		return layout.Access{}, fmt.Errorf("secret %s has no %s", key, storageAccessAddressesKey)
	}
	return access, nil
}

// applyAuthSecret persists the credentials the layouts reference.
//
// One Secret for the whole module, keyed by what each credential belongs to. One object
// rather than one per registry because the node agent has to read it, and a single name can
// be granted by resourceNames — so a node's kubelet reaches exactly this and nothing else,
// instead of reading credentials out of every RegistryNode in the cluster.
//
// Replaced rather than merged: a key that is gone from the layout is a credential nothing
// references any more, and leaving it behind would keep a rotated license readable for as
// long as the cluster lives.
func (r *Reconciler) applyAuthSecret(
	ctx context.Context, credentials map[string]registryv1alpha1.Auth,
) error {
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      constant.AuthSecretName,
			Namespace: Namespace,
		},
	}

	// Emptied rather than deleted, and that is about what this module is allowed to do.
	//
	// The Role grants get, update and patch on this Secret by name, and delete is granted nowhere —
	// a rule restricted by resourceNames cannot authorize create either, which is why create is
	// granted separately and unnamed. Authorization is decided before the object is looked up, so a
	// delete comes back 403 whether or not the Secret is there, and an IsNotFound check never sees
	// it. This call stands ahead of applying the storage and the node layouts, so that error aborted
	// the whole reconcile — on a cluster with an anonymous upstream and no cache there are no
	// credentials to resolve at all, which is how the community edition is configured, and not one
	// RegistryNode was ever created.
	//
	// An empty Secret says the same thing to every reader: the layouts name keys in it, and a key
	// that is not there is a credential nothing references — which is exactly what deleting it meant.
	data := make(map[string][]byte, len(credentials))
	for key := range credentials {
		auth := credentials[key]
		// The pre-encoded form, which is what a containerd hosts.toml wants and what
		// every reader of this ultimately produces. Storing the pair separately would
		// mean each reader re-encoding it, and a credential containing a colon would
		// then decode differently in different readers.
		data[key] = []byte(auth.Encoded())
	}

	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, secret, func() error {
		secret.Type = corev1.SecretTypeOpaque
		secret.Data = data
		if secret.Labels == nil {
			secret.Labels = map[string]string{}
		}
		secret.Labels["heritage"] = "deckhouse"
		secret.Labels["module"] = "registry"
		return nil
	})
	return err
}

// applyStorage converges RegistryStorage on the desired spec and refreshes the
// aggregate half of its status, or removes the object when no storage is needed.
//
// The per-replica entries in the status are NOT touched: each syncer owns its
// own, and reports what it actually wrote. Only the cluster-wide summary is
// derived here, because no single replica can know whether the others are done.
func (r *Reconciler) applyStorage(
	ctx context.Context, spec *registryv1alpha1.RegistryStorageSpec, upstreamReferences *int32,
) error {
	storage := &registryv1alpha1.RegistryStorage{
		ObjectMeta: metav1.ObjectMeta{Name: registryv1alpha1.SingletonName},
	}

	if spec == nil {
		// With the cache off there is no storage to describe. The blobs on disk are
		// untouched, so turning the cache back on refills from what is already
		// there instead of from scratch.
		if err := r.Client.Delete(ctx, storage); err != nil && !apierrors.IsNotFound(err) {
			return err
		}
		return nil
	}

	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, storage, func() error {
		storage.Spec = *spec
		return nil
	}); err != nil {
		return err
	}

	return r.patchStorageStatus(ctx, storage, upstreamReferences)
}

func (r *Reconciler) patchStorageStatus(
	ctx context.Context, storage *registryv1alpha1.RegistryStorage, upstreamReferences *int32,
) error {
	// Under an optimistic lock, because this write is a CONCLUSION drawn from what the replicas
	// reported, and the replicas report into this same object while the controller reads it from a
	// cache. Without the lock the conclusion could be written from a report the cluster had already
	// replaced — `safeToDropUpstream: true` beside a leader's own entry saying it does not hold the
	// set — the one permission in this module that must never rest on a stale fact, since
	// what it authorizes is cutting the cluster off from its upstream.
	//
	// A refused write is returned as the conflict it is. The reconciliation is requeued, reads what
	// the cluster actually holds, and agrees with it.
	patch := client.MergeFromWithOptions(storage.DeepCopy(), client.MergeFromWithOptimisticLock{})

	holder := r.storageLeaseHolder(ctx)
	aggregate := layout.Aggregate(
		&storage.Spec, storage.Status.Replicas, holder, upstreamReferences, r.leaderSyncerStarted(ctx, holder),
	)
	aggregate.ObservedGeneration = storage.Generation
	// Conditions are merged rather than replaced, so an entry another writer owns
	// is not dropped.
	aggregate.Conditions = storage.Status.Conditions

	converged := metav1.Condition{
		Type:               registryv1alpha1.ConditionStorageConverged,
		ObservedGeneration: storage.Generation,
	}
	switch aggregate.Phase {
	case registryv1alpha1.StoragePhaseReady:
		converged.Status = metav1.ConditionTrue
		converged.Reason = registryv1alpha1.ReasonConverged
		converged.Message = "The storage leader holds the expected set."
	case registryv1alpha1.StoragePhaseFailed:
		converged.Status = metav1.ConditionFalse
		converged.Reason = registryv1alpha1.ReasonFillFailed
		converged.Message = "A fill or verification task failed, so the upstream is kept."
	default:
		converged.Status = metav1.ConditionFalse
		converged.Reason = registryv1alpha1.ReasonFillInProgress
		converged.Message = fmt.Sprintf("The storage is %s.", aggregate.Phase)
	}

	previous := storage.Status
	storage.Status = aggregate
	conditionChanged := apimeta.SetStatusCondition(&storage.Status.Conditions, converged)
	writable := layout.StoreWritable(storage.Status.Replicas, storage.Generation)
	conditionChanged = apimeta.SetStatusCondition(&storage.Status.Conditions, writable) || conditionChanged

	if !conditionChanged && equality.Semantic.DeepEqual(previous, storage.Status) {
		// Skip the write when nothing changed: this object is watched by every
		// syncer, so needless churn wakes the whole storage tier.
		return nil
	}

	return r.Client.Status().Patch(ctx, storage, patch)
}

// applyNodes converges one RegistryNode per node and removes the leftovers of
// nodes that are gone.
//
// Every layout is stamped with the uid of the RegistryConfig it was compiled from. The
// RegistryConfig exists only while the module manages the pull path, so its uid is new each
// time the module starts managing it again and stays the same until it stops. The layouts
// themselves outlive that gap, together with the status the last agents wrote into them, and
// the layout compiled on return is usually the same one. Without the stamp nothing about such an
// object would change, its generation would not move, and an agent's report from the earlier
// period would keep matching it: the hook publishing the in-cluster address reads exactly that
// report, and would publish the address before bashible has put an agent back on any node. The stamp
// changes the spec once, on the first reconcile of the new period, and never within one.
//
// Stamped here rather than in layout.Compute, which stays a pure function of the inputs it is
// given.
func (r *Reconciler) applyNodes(
	ctx context.Context, desired map[string]registryv1alpha1.RegistryNodeSpec, configUID types.UID,
) error {
	existing := &registryv1alpha1.RegistryNodeList{}
	if err := r.Client.List(ctx, existing); err != nil {
		return fmt.Errorf("listing RegistryNode objects: %w", err)
	}

	for name, spec := range desired {
		node := &registryv1alpha1.RegistryNode{ObjectMeta: metav1.ObjectMeta{Name: name}}

		if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, node, func() error {
			node.Spec = spec
			node.Spec.ConfigUID = string(configUID)
			return r.setNodeOwner(ctx, node)
		}); err != nil {
			return fmt.Errorf("node %s: %w", name, err)
		}
	}

	for i := range existing.Items {
		leftover := &existing.Items[i]
		if _, wanted := desired[leftover.Name]; wanted {
			continue
		}
		// The owner reference on the Node collects these too, but only once the
		// Node object is gone. Removing them here also covers the case of a node
		// dropping out of the desired set while its Node still exists.
		if err := r.Client.Delete(ctx, leftover); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("deleting the layout of the removed node %s: %w", leftover.Name, err)
		}
	}

	return nil
}

// setNodeOwner ties a layout to its Node so that a removed node takes its layout
// with it, without the controller having to notice.
func (r *Reconciler) setNodeOwner(ctx context.Context, layoutObj *registryv1alpha1.RegistryNode) error {
	node := &corev1.Node{}
	if err := r.Client.Get(ctx, types.NamespacedName{Name: layoutObj.Name}, node); err != nil {
		if apierrors.IsNotFound(err) {
			// The node disappeared between the list and now. Leaving the layout
			// unowned is fine: the next reconciliation deletes it as a leftover.
			return nil
		}
		return err
	}

	return controllerutil.SetControllerReference(node, layoutObj, r.Client.Scheme())
}
