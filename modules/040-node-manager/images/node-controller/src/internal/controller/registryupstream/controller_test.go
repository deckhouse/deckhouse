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

package registryupstream

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/event"

	registryv1alpha1 "github.com/deckhouse/deckhouse/go_lib/registry/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/go_lib/registry/apis/upstreams"
)

// fakeProber answers with err and counts the probes. A registry that passes checks the
// credentials it is given, unless it is anonymous.
type fakeProber struct {
	err       error
	anonymous bool
	calls     int
	hosts     []string
}

func (p *fakeProber) Probe(_ context.Context, endpoint *registryv1alpha1.Endpoint) (Result, error) {
	p.calls++
	p.hosts = append(p.hosts, endpoint.Host)
	if p.err != nil {
		return Result{}, p.err
	}
	return Result{CredentialsChecked: !p.anonymous && !endpoint.Auth.IsEmpty()}, nil
}

func upstreamObject(t *testing.T, upstream *registryv1alpha1.RegistryUpstream) *unstructured.Unstructured {
	t.Helper()
	upstream.TypeMeta = metav1.TypeMeta{APIVersion: "deckhouse.io/v1alpha1", Kind: "RegistryUpstream"}
	if upstream.Name == "" {
		upstream.Name = "vendor"
	}
	if upstream.Generation == 0 {
		upstream.Generation = 1
	}
	if upstream.Spec.Match == "" {
		upstream.Spec = registryv1alpha1.RegistryUpstreamSpec{
			Match: "images.example.com",
			Upstream: registryv1alpha1.Upstream{Endpoint: registryv1alpha1.Endpoint{
				Host: "registry.example.com",
				Auth: &registryv1alpha1.Auth{Username: testUser, Password: testPassword},
			}},
		}
	}
	data, err := k8sruntime.DefaultUnstructuredConverter.ToUnstructured(upstream)
	require.NoError(t, err)
	return &unstructured.Unstructured{Object: data}
}

func newReconciler(t *testing.T, prober Prober, objects ...client.Object) (*Reconciler, client.Client) {
	t.Helper()
	statusOf := &unstructured.Unstructured{}
	statusOf.SetGroupVersionKind(registryUpstreamGVK)
	c := fake.NewClientBuilder().WithObjects(objects...).WithStatusSubresource(statusOf).Build()
	r := &Reconciler{Prober: prober}
	r.InjectClient(c)
	return r, c
}

func reconcileOnce(t *testing.T, r *Reconciler) ctrl.Result {
	t.Helper()
	result, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "vendor"}})
	require.NoError(t, err)
	return result
}

func readUpstream(t *testing.T, c client.Client) registryv1alpha1.RegistryUpstream {
	t.Helper()
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(registryUpstreamGVK)
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Name: "vendor"}, obj))
	upstream, err := toRegistryUpstream(obj)
	require.NoError(t, err)
	return upstream
}

func verifiedOf(t *testing.T, upstream registryv1alpha1.RegistryUpstream) *metav1.Condition {
	t.Helper()
	condition := apimeta.FindStatusCondition(upstream.Status.Conditions, registryv1alpha1.ConditionVerified)
	require.NotNil(t, condition, "no Verified condition")
	return condition
}

func TestVerifierRecordsAHostThatPasses(t *testing.T) {
	prober := &fakeProber{}
	r, c := newReconciler(t, prober, upstreamObject(t, &registryv1alpha1.RegistryUpstream{}))

	result := reconcileOnce(t, r)

	assert.Zero(t, result.RequeueAfter, "a host that passed is not probed again")
	assert.Equal(t, []string{"registry.example.com"}, prober.hosts, "the upstream host alone, not the mirrors")
	condition := verifiedOf(t, readUpstream(t, c))
	assert.Equal(t, metav1.ConditionTrue, condition.Status)
	assert.Equal(t, registryv1alpha1.ReasonVerified, condition.Reason)
	assert.Equal(t, int64(1), condition.ObservedGeneration)

	got := readUpstream(t, c)
	state, _ := upstreams.Verification(&got)
	assert.Equal(t, upstreams.VerificationPassed, state)
}

func TestVerifierRecordsAFailureAndRetriesIt(t *testing.T) {
	prober := &fakeProber{err: authFailed("registry.example.com refused the credentials with 401 Unauthorized")}
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	r, c := newReconciler(t, prober, upstreamObject(t, &registryv1alpha1.RegistryUpstream{}))
	r.Now = func() time.Time { return now }

	result := reconcileOnce(t, r)

	assert.Equal(t, retryInterval, result.RequeueAfter)
	condition := verifiedOf(t, readUpstream(t, c))
	assert.Equal(t, metav1.ConditionFalse, condition.Status)
	assert.Equal(t, registryv1alpha1.ReasonAuthFailed, condition.Reason)
	assert.Contains(t, condition.Message, "refused the credentials")

	// Events within the interval reuse the answer: the arbitrators' status writes each
	// enqueue the object.
	now = now.Add(retryInterval / 2)
	reconcileOnce(t, r)
	assert.Equal(t, 1, prober.calls)

	// The registry is fixed without an edit of the object.
	now = now.Add(retryInterval)
	prober.err = nil
	reconcileOnce(t, r)
	assert.Equal(t, 2, prober.calls)
	assert.Equal(t, metav1.ConditionTrue, verifiedOf(t, readUpstream(t, c)).Status)
}

// A generation that passed is not probed again, so an outage of the registry does not take its
// route off the nodes. The next generation is probed.
func TestVerifierProbesEachGenerationOnce(t *testing.T) {
	upstream := &registryv1alpha1.RegistryUpstream{}
	upstream.Generation = 2
	upstream.Status.Conditions = []metav1.Condition{{
		Type: registryv1alpha1.ConditionVerified, Status: metav1.ConditionTrue, ObservedGeneration: 2,
		Reason: registryv1alpha1.ReasonVerified, LastTransitionTime: metav1.Now(),
	}}
	prober := &fakeProber{err: unreachable("down")}
	r, c := newReconciler(t, prober, upstreamObject(t, upstream))

	reconcileOnce(t, r)
	assert.Zero(t, prober.calls)
	assert.False(t, r.ForPredicates()[0].Update(event.UpdateEvent{
		ObjectOld: upstreamObject(t, upstream.DeepCopy()), ObjectNew: upstreamObject(t, upstream.DeepCopy()),
	}), "a status write of an arbitrator does not enqueue a verified generation")

	edited := readUpstream(t, c)
	edited.Generation = 3
	assert.True(t, r.ForPredicates()[0].Update(event.UpdateEvent{
		ObjectOld: upstreamObject(t, upstream.DeepCopy()), ObjectNew: upstreamObject(t, edited.DeepCopy()),
	}))
}

// A generation accepted before the check was introduced keeps its route unprobed, and the
// condition says why.
func TestVerifierDoesNotProbeAGenerationAcceptedBefore(t *testing.T) {
	upstream := &registryv1alpha1.RegistryUpstream{}
	upstream.Status = registryv1alpha1.RegistryUpstreamStatus{Accepted: true, ObservedGeneration: 1}
	prober := &fakeProber{}
	r, c := newReconciler(t, prober, upstreamObject(t, upstream))

	reconcileOnce(t, r)

	assert.Zero(t, prober.calls)
	condition := verifiedOf(t, readUpstream(t, c))
	assert.Equal(t, metav1.ConditionTrue, condition.Status)
	assert.Equal(t, registryv1alpha1.ReasonAcceptedBeforeVerification, condition.Reason)
	assert.True(t, readUpstream(t, c).Status.Accepted, "the arbitrators' fields are left as they are")
}

// The arbitration rejects an invalid spec whatever the probe says, so it is not probed.
func TestVerifierDoesNotProbeAnInvalidSpec(t *testing.T) {
	upstream := &registryv1alpha1.RegistryUpstream{}
	upstream.Spec = registryv1alpha1.RegistryUpstreamSpec{
		Match:    "images.example.com",
		Upstream: registryv1alpha1.Upstream{Endpoint: registryv1alpha1.Endpoint{Host: "https://registry.example.com"}},
	}
	prober := &fakeProber{}
	r, c := newReconciler(t, prober, upstreamObject(t, upstream))

	reconcileOnce(t, r)

	assert.Zero(t, prober.calls)
	assert.Nil(t, apimeta.FindStatusCondition(readUpstream(t, c).Status.Conditions, registryv1alpha1.ConditionVerified))
}

// The arbitrators' condition stays in the list the Verified condition is written into.
func TestVerifierKeepsTheOtherConditions(t *testing.T) {
	upstream := &registryv1alpha1.RegistryUpstream{}
	upstream.Status.Conditions = []metav1.Condition{{
		Type: registryv1alpha1.ConditionAccepted, Status: metav1.ConditionFalse, ObservedGeneration: 1,
		Reason: registryv1alpha1.ReasonVerificationPending, LastTransitionTime: metav1.Now(),
	}}
	r, c := newReconciler(t, &fakeProber{}, upstreamObject(t, upstream))

	reconcileOnce(t, r)

	got := readUpstream(t, c)
	assert.NotNil(t, apimeta.FindStatusCondition(got.Status.Conditions, registryv1alpha1.ConditionAccepted))
	assert.NotNil(t, apimeta.FindStatusCondition(got.Status.Conditions, registryv1alpha1.ConditionVerified))
}

func TestVerifierForgetsADeletedObject(t *testing.T) {
	r, _ := newReconciler(t, &fakeProber{})
	r.answers = map[string]answer{"vendor": {generation: 1}}

	reconcileOnce(t, r)

	assert.Empty(t, r.answers)
}

// An object deleted and created again under the same name starts at the same generation; it is
// probed for itself, not given the answer of the one before it.
func TestVerifierProbesAnObjectCreatedAgainUnderTheSameName(t *testing.T) {
	upstream := &registryv1alpha1.RegistryUpstream{}
	upstream.UID = "second"
	prober := &fakeProber{err: unreachable("unreachable-target.invalid did not answer")}
	r, c := newReconciler(t, prober, upstreamObject(t, upstream))
	r.answers = map[string]answer{"vendor": {uid: "first", generation: 1, at: time.Now()}}

	reconcileOnce(t, r)

	assert.Equal(t, 1, prober.calls)
	assert.Equal(t, metav1.ConditionFalse, verifiedOf(t, readUpstream(t, c)).Status)
}

// Once a pass is recorded, nothing is left to reuse, and a deletion is let through whatever the
// status says, so the answers do not outlive the objects.
func TestVerifierDropsTheAnswerOfAPassAndOfADeletion(t *testing.T) {
	r, _ := newReconciler(t, &fakeProber{}, upstreamObject(t, &registryv1alpha1.RegistryUpstream{}))

	reconcileOnce(t, r)
	assert.Empty(t, r.answers)

	verified := &registryv1alpha1.RegistryUpstream{}
	verified.Status.Conditions = []metav1.Condition{{
		Type: registryv1alpha1.ConditionVerified, Status: metav1.ConditionTrue, ObservedGeneration: 1,
		Reason: registryv1alpha1.ReasonVerified, LastTransitionTime: metav1.Now(),
	}}
	assert.True(t, r.ForPredicates()[0].Delete(event.DeleteEvent{Object: upstreamObject(t, verified)}))
}

// A registry that answers an anonymous client takes no credentials, and the condition does not
// say it took them.
func TestVerifierSaysWhenTheCredentialsWereNotChecked(t *testing.T) {
	r, c := newReconciler(t, &fakeProber{anonymous: true}, upstreamObject(t, &registryv1alpha1.RegistryUpstream{}))

	reconcileOnce(t, r)

	condition := verifiedOf(t, readUpstream(t, c))
	assert.Equal(t, metav1.ConditionTrue, condition.Status)
	assert.Contains(t, condition.Message, "credentials were not checked")
}

// The message quotes the host's answer, and the host is anyone's: it is cut short.
func TestVerifierCutsALongMessage(t *testing.T) {
	// A rune of three bytes, so that the limit falls inside one.
	prober := &fakeProber{err: authFailed("asks for %s", strings.Repeat("€", 4096))}
	r, c := newReconciler(t, prober, upstreamObject(t, &registryv1alpha1.RegistryUpstream{}))

	reconcileOnce(t, r)

	message := verifiedOf(t, readUpstream(t, c)).Message
	assert.LessOrEqual(t, len(message), maxMessage)
	assert.True(t, utf8.ValidString(message))
	assert.True(t, strings.HasSuffix(message, "…"))
}
