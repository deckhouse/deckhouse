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

package upstreams

import (
	"fmt"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	registryv1alpha1 "github.com/deckhouse/deckhouse/go_lib/registry/apis/deckhouse.io/v1alpha1"
)

// VerificationState is where the probe of an object's upstream host stands for the object's
// current generation, as its status records it.
type VerificationState int

const (
	// VerificationPending: no probe has answered for this generation yet.
	VerificationPending VerificationState = iota
	// VerificationPassed: the host answered and accepted the credentials, or the generation
	// was accepted before the probe was introduced.
	VerificationPassed
	// VerificationFailed: the host did not answer, or refused the credentials.
	VerificationFailed
)

// Verification reads the probe of an object's upstream host for its current generation.
//
// The probe is node-manager's, one per generation, and its answer is the Verified condition:
// both arbitrators read it here, so the verdict stays the same whichever of them arbitrates.
//
// A generation already accepted without the condition passes. It was accepted before the
// probe was introduced, and holding it back until a probe answers would take a working route
// off every node on the upgrade.
func Verification(upstream *registryv1alpha1.RegistryUpstream) (VerificationState, *metav1.Condition) {
	condition := apimeta.FindStatusCondition(upstream.Status.Conditions, registryv1alpha1.ConditionVerified)
	switch {
	case condition == nil:
		if upstream.Status.Accepted && upstream.Status.ObservedGeneration == upstream.Generation {
			return VerificationPassed, nil
		}
		return VerificationPending, nil
	case condition.ObservedGeneration != upstream.Generation:
		return VerificationPending, condition
	case condition.Status == metav1.ConditionTrue:
		return VerificationPassed, condition
	case condition.Status == metav1.ConditionFalse:
		return VerificationFailed, condition
	default:
		return VerificationPending, condition
	}
}

// verificationVerdict is the rejection of an object whose host has not passed the probe, or
// nil when it has.
func verificationVerdict(upstream *registryv1alpha1.RegistryUpstream) *Verdict {
	state, condition := Verification(upstream)
	switch state {
	case VerificationPassed:
		return nil
	case VerificationFailed:
		reason := condition.Reason
		if reason == "" {
			reason = registryv1alpha1.ReasonProbeFailed
		}
		return &Verdict{
			Conflict: fmt.Sprintf("spec.upstream.host %q failed the check: %s", upstream.Spec.Upstream.Host, condition.Message),
			Reason:   reason,
		}
	default:
		return &Verdict{
			Conflict: fmt.Sprintf("spec.upstream.host %q is not checked yet: node-manager probes whether it answers "+
				"and accepts the credentials", upstream.Spec.Upstream.Host),
			Reason: registryv1alpha1.ReasonVerificationPending,
		}
	}
}
