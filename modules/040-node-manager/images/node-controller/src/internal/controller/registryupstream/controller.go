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

// Package registryupstream checks the upstream host of every RegistryUpstream: that it
// answers as a registry and accepts the credentials of the object.
//
// The answer is the Verified condition of the object, one per spec generation. Both
// arbitrators of the objects — registry-controller while the registry agent owns the nodes'
// registry.d, this binary's nodeconfig controller otherwise — read it in
// upstreams.Arbitrate, so a host is checked once whoever arbitrates, and an object routes
// nowhere until its host passes. This binary runs whatever the registry module's mode is,
// which is why the check is here.
//
// A generation that passed is not probed again: an outage of a registry it routes to must
// not take the route off every node, and bring it back after. A failed probe is repeated
// every retryInterval while the generation stays the same, so a registry that comes up, or
// an account that is created after the object, is picked up without an edit.
package registryupstream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"
	"unicode/utf8"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	registryv1alpha1 "github.com/deckhouse/deckhouse/go_lib/registry/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/go_lib/registry/apis/upstreams"

	"github.com/deckhouse/node-controller/internal/register"
)

// ControllerName is the name the controller is registered and disabled by.
const ControllerName = "registry-upstream-verifier"

// retryInterval is how often a failed generation is probed again. It also bounds how long
// one probe's answer is reused: a status write that lost a race is retried with the answer
// it had, not with a second probe.
const retryInterval = time.Minute

// maxMessage bounds the message of the condition: it quotes what the host answered, and the
// host is anyone's to name.
const maxMessage = 1024

// Read as unstructured, as the nodeconfig controller reads it: the kind is not in this
// binary's scheme, and every envtest manager would need it there.
var registryUpstreamGVK = schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha1", Kind: "RegistryUpstream"}

func init() {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(registryUpstreamGVK)
	register.RegisterController(ControllerName, obj, &Reconciler{})
}

// Reconciler probes the upstream host of a RegistryUpstream and records the answer.
type Reconciler struct {
	register.Base

	// Prober is set in tests; NewHTTPProber otherwise.
	Prober Prober
	// Now is set in tests; time.Now otherwise.
	Now func() time.Time

	mu      sync.Mutex
	answers map[string]answer
}

// answer is the last probe of an object. The UID tells an object from one created again under
// its name, which starts at the same generation.
type answer struct {
	uid        types.UID
	generation int64
	at         time.Time
	result     Result
	err        error
}

func (r *Reconciler) SetupWatches(register.Watcher) {}

// ForPredicates lets through the objects whose current generation has no answer recorded:
// the arbitrators' own status writes would otherwise each enqueue a probe. A deletion goes
// through whatever the status says, so that the last answer is forgotten with the object.
func (r *Reconciler) ForPredicates() []predicate.Predicate {
	unanswered := func(obj client.Object) bool {
		upstream, err := toRegistryUpstream(obj)
		if err != nil {
			return true
		}
		return needsRecord(&upstream)
	}
	return []predicate.Predicate{predicate.Funcs{
		CreateFunc:  func(e event.CreateEvent) bool { return unanswered(e.Object) },
		UpdateFunc:  func(e event.UpdateEvent) bool { return unanswered(e.ObjectNew) },
		DeleteFunc:  func(event.DeleteEvent) bool { return true },
		GenericFunc: func(e event.GenericEvent) bool { return unanswered(e.Object) },
	}}
}

// needsRecord is whether the current generation has no answer in the status yet. A generation
// accepted before the probe was introduced passes unprobed, and the condition says so.
func needsRecord(upstream *registryv1alpha1.RegistryUpstream) bool {
	state, condition := upstreams.Verification(upstream)
	return state != upstreams.VerificationPassed || condition == nil
}

func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx).WithValues("registryUpstream", req.Name)

	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(registryUpstreamGVK)
	if err := r.Client.Get(ctx, req.NamespacedName, obj); err != nil {
		if apierrors.IsNotFound(err) {
			r.forget(req.Name)
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}
	upstream, err := toRegistryUpstream(obj)
	if err != nil {
		// The arbitrators leave such an object out too; nothing to probe.
		logger.Info("cannot read the object", "error", err.Error())
		return ctrl.Result{}, nil
	}

	state, condition := upstreams.Verification(&upstream)
	switch {
	case state == upstreams.VerificationPassed && condition == nil:
		return ctrl.Result{}, r.record(ctx, obj, &upstream, metav1.Condition{
			Status: metav1.ConditionTrue,
			Reason: registryv1alpha1.ReasonAcceptedBeforeVerification,
			Message: "This generation was accepted before the upstream host was checked, and is not checked. " +
				"The next generation is.",
		})
	case state == upstreams.VerificationPassed:
		r.forget(req.Name)
		return ctrl.Result{}, nil
	}

	// The shape first, as the arbitration judges it: a probe cannot fix it, and the object
	// is rejected for it whatever the probe says.
	if upstream.Spec.Upstream.Host == "" || upstreams.ValidateMatch(upstream.Spec.Match) != nil ||
		upstreams.ValidateUpstream(&upstream.Spec.Upstream) != nil {
		return ctrl.Result{}, nil
	}

	result, probeErr := r.probe(ctx, &upstream)
	verified := metav1.Condition{
		Status:  metav1.ConditionTrue,
		Reason:  registryv1alpha1.ReasonVerified,
		Message: "The upstream host answered and accepted the credentials.",
	}
	switch {
	case upstream.Spec.Upstream.Auth.IsEmpty():
		verified.Message = "The upstream host answered. No credentials are set, so none were checked."
	case !result.CredentialsChecked:
		verified.Message = "The upstream host answered without asking for authentication, so the credentials were not checked."
	}
	var failure *Failure
	switch {
	case probeErr == nil:
	case errors.As(probeErr, &failure):
		verified = metav1.Condition{Status: metav1.ConditionFalse, Reason: failure.Reason, Message: failure.Message}
	default:
		verified = metav1.Condition{Status: metav1.ConditionFalse, Reason: registryv1alpha1.ReasonProbeFailed, Message: probeErr.Error()}
	}
	if err := r.record(ctx, obj, &upstream, verified); err != nil {
		return ctrl.Result{}, err
	}
	if probeErr != nil {
		logger.Info("the upstream host failed the check", "host", upstream.Spec.Upstream.Host,
			"reason", verified.Reason, "message", verified.Message)
		return ctrl.Result{RequeueAfter: retryInterval}, nil
	}
	// Recorded: the generation is not probed again, and the answer has nothing left to save.
	r.forget(req.Name)
	logger.Info("the upstream host passed the check", "host", upstream.Spec.Upstream.Host)
	return ctrl.Result{}, nil
}

// probe returns the answer for the object's generation, probing when there is none younger
// than retryInterval.
func (r *Reconciler) probe(ctx context.Context, upstream *registryv1alpha1.RegistryUpstream) (Result, error) {
	now := r.now()
	r.mu.Lock()
	last, known := r.answers[upstream.Name]
	r.mu.Unlock()
	if known && last.uid == upstream.UID && last.generation == upstream.Generation && now.Sub(last.at) < retryInterval {
		return last.result, last.err
	}

	prober := r.Prober
	if prober == nil {
		prober = NewHTTPProber()
	}
	result, err := prober.Probe(ctx, &upstream.Spec.Upstream.Endpoint)

	r.mu.Lock()
	if r.answers == nil {
		r.answers = map[string]answer{}
	}
	r.answers[upstream.Name] = answer{uid: upstream.UID, generation: upstream.Generation, at: now, result: result, err: err}
	r.mu.Unlock()
	return result, err
}

func (r *Reconciler) forget(name string) {
	r.mu.Lock()
	delete(r.answers, name)
	r.mu.Unlock()
}

func (r *Reconciler) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// record writes the Verified condition for the object's generation. The patch carries the
// resourceVersion: it sends the whole list of conditions, and the arbitrators write theirs
// into the same list.
func (r *Reconciler) record(
	ctx context.Context, obj *unstructured.Unstructured, upstream *registryv1alpha1.RegistryUpstream, condition metav1.Condition,
) error {
	condition.Type = registryv1alpha1.ConditionVerified
	condition.ObservedGeneration = upstream.Generation
	condition.Message = truncate(condition.Message, maxMessage)
	conditions := upstream.Status.Conditions
	if !apimeta.SetStatusCondition(&conditions, condition) {
		return nil
	}
	patch, err := json.Marshal(map[string]any{
		"metadata": map[string]any{"resourceVersion": obj.GetResourceVersion()},
		"status":   map[string]any{"conditions": conditions},
	})
	if err != nil {
		return err
	}
	if err := r.Client.Status().Patch(ctx, obj, client.RawPatch(types.MergePatchType, patch)); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("write the Verified condition of RegistryUpstream %s: %w", upstream.Name, err)
	}
	return nil
}

// truncate cuts s to at most limit bytes, on a rune boundary, and marks the cut.
func truncate(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	const mark = "…"
	cut := limit - len(mark)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + mark
}

func toRegistryUpstream(obj client.Object) (registryv1alpha1.RegistryUpstream, error) {
	var upstream registryv1alpha1.RegistryUpstream
	u, ok := obj.(*unstructured.Unstructured)
	if !ok {
		return upstream, fmt.Errorf("%T is not unstructured", obj)
	}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &upstream); err != nil {
		return upstream, fmt.Errorf("read RegistryUpstream %s: %w", u.GetName(), err)
	}
	return upstream, nil
}
