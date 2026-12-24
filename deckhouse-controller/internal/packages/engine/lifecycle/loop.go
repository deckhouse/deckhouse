// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// The package Reconciler loop, the update decision and the final gate's settings memo.

package lifecycle

import (
	"context"
	"errors"
	"time"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/lifecycle/configstate"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/lifecycle/gate"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/lifecycle/model"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/lifecycle/retry"
)

// loop wakes on an input, operation completion or its timer, reads the latest inbox state and
// pushes the latest configuration and event to Current (which ignores repeats, so the package
// Reconciler keeps no record of them), then reconciles. It blocks only in the gates' checks, the
// activation, remove and shutdown.
func (r *Reconciler) loop(ctx context.Context) {
	defer close(r.done)
	defer r.cancel()
	defer r.wake.Stop()

	for {
		select {
		case <-ctx.Done():
			r.shutdown(ctx)
			return
		case <-r.in.Ready():
		case res := <-r.resolver.Done():
			r.resolver.Finish(res)
		case res := <-r.preparationDone():
			r.preparationFinished(res)
		case res := <-r.notificationDone():
			r.notificationFinished(res)
		case <-r.wake.C():
		}

		in := r.in.Load()

		if ctx.Err() != nil {
			r.shutdown(ctx)
			return
		}

		if in.removing {
			r.resolver.Stop()
			// An event of Current's revision only signals that the boot gate is open (Global
			// synchronized, or addon-operator converged): the uninstall may start the hooks, which
			// read the global values. Wait for it before RemoveNode, after which none arrives.
			// Nothing is pushed meanwhile, so Current cannot run.
			if r.current != nil && (in.event == nil || in.event.Version != r.current.Revision().Image.Version) {
				continue
			}

			r.remove(ctx)

			return
		}

		if !r.syncDesired(ctx, in) {
			continue
		}

		if r.current != nil {
			r.current.Push(r.config, r.configChecksum, in.event)
		}

		if in.desired != nil {
			r.reconcile(ctx, in)
		}
	}
}

// syncDesired handles the latest desired state once. It returns false if the input became
// obsolete while the loop was stopping work for the previous source.
func (r *Reconciler) syncDesired(ctx context.Context, in reconcilerInput) bool {
	if in.sourceGeneration != r.appliedSourceGeneration {
		if !r.resetSource(ctx, in) {
			return false
		}
	}

	// Each Apply supplies a new Desired. Other wakes reuse the same configuration.
	desired := in.desired
	if desired == nil || r.config == &desired.Configuration {
		return true
	}

	r.config = &desired.Configuration
	r.configChecksum = configstate.Key(r.config)
	if desired.DevTag != "" {
		r.resolver.Resolve(ctx, r.deps.Registry, desired.Source, desired.DevTag)
	}

	return true
}

// resetSource discards pending work for the old source while keeping Current running.
func (r *Reconciler) resetSource(ctx context.Context, in reconcilerInput) bool {
	r.resolver.Stop()
	r.dropNotification()
	r.stopCandidate(ctx)
	if !r.sourceCurrent(ctx, in) {
		return false
	}

	r.appliedSourceGeneration = in.sourceGeneration
	r.clearNotified()
	r.reporter.SetCandidate(model.CandidateReport{})
	r.wake.Stop()

	return true
}

// sourceCurrent checks for superseding input after a blocking operation.
func (r *Reconciler) sourceCurrent(ctx context.Context, in reconcilerInput) bool {
	latest := r.in.Load()
	return ctx.Err() == nil && !latest.removing && latest.sourceGeneration == in.sourceGeneration
}

// resolvedDesired returns a copy with a concrete version for the gates.
// A pending first lookup or a failed lookup leaves Current running.
func (r *Reconciler) resolvedDesired(ctx context.Context, in reconcilerInput) (model.Desired, bool) {
	desired := *in.desired
	if desired.DevTag == "" {
		return desired, true
	}

	result := r.resolver.Result()
	if result.Err != nil {
		r.stopCandidate(ctx)
		r.wake.Stop()
		if r.sourceCurrent(ctx, in) {
			r.reporter.SetCandidate(model.CandidateReport{
				DevTag:     desired.DevTag,
				Repository: desired.Source.Repository.Name,
				Step:       "resolve",
				Reason:     model.ReasonResolveFailed,
				Message:    result.Err.Error(),
			})
		}
		return model.Desired{}, false
	}
	if result.Version == "" {
		return model.Desired{}, false
	}

	desired.Version = result.Version
	return desired, true
}

// reconcile decides over one input (gate.Decide) and acts. A blocked decision keeps the
// preparation of the desired revision: it stays valid, and a failed attempt is still retried. A
// package that turns from embedded to external, or back, is not handled: Boot looks for the
// recorded version where the new kind is served from, and fails.
func (r *Reconciler) reconcile(ctx context.Context, in reconcilerInput) {
	desired, ok := r.resolvedDesired(ctx, in)
	if !ok {
		return
	}

	gi := r.gateInput(desired)

	// The gate checks settings only for a prepared candidate, so only with one; the memo goes with it.
	deps := gate.Deps{Scheduler: r.deps.Scheduler}
	if r.candidate != nil {
		deps.Settings = &r.candidate.settings
	}

	d := gate.Decide(ctx, gi, deps)

	// Only the notification gate asks for a send; any other decision makes it moot.
	if !d.Notify {
		r.stopNotification()
	}

	// Both the gate and stopping a notification can block while Apply changes the source.
	if !r.sourceCurrent(ctx, in) {
		return
	}

	var windowAt time.Time

	switch d.Kind {
	case gate.Disabled, gate.UpToDate:
		r.stopCandidate(ctx)
		if r.current == nil {
			r.reporter.SetDisabled()
		} else {
			r.reporter.SetCandidate(model.CandidateReport{})
		}
		r.clearNotified()
	case gate.Prepare:
		r.prepare(ctx, desired)
		r.reporter.SetCandidate(model.CandidateReport{
			Version: desired.Version,
			Step:    d.Step,
			RetryAt: r.candidate.backoff.Until(),
			Reason:  d.Reason,
			Message: d.Message,
		})
	case gate.Blocked:
		if r.preparing(desired) {
			r.prepare(ctx, desired)
		} else {
			r.stopCandidate(ctx)
		}

		windowAt = d.WakeAt
		message := d.Message

		if d.Notify {
			r.notify(ctx, desired, d.ApplyAt)

			if err := r.notification.failure; err != nil {
				message = "send the update notification: " + err.Error()
			}
		}

		r.reporter.SetCandidate(model.CandidateReport{Version: desired.Version, Blocked: d.Reason, Reason: d.Cause, Message: message})
	case gate.Activate:
		r.activate(ctx, r.config, r.configChecksum)
	}

	r.resetWake(windowAt, gi.Now)
}

// resetWake sets the one timer to the earliest of the notification or window gate's wake, the
// retry of a failed preparation, the retry of a settings check that failed to decide and the retry
// of a failed notification, or stops it. now is the time the gates decided at.
func (r *Reconciler) resetWake(windowAt, now time.Time) {
	at := windowAt

	if retryAt := r.notificationRetry(); !retryAt.IsZero() && (at.IsZero() || retryAt.Before(at)) {
		at = retryAt
	}

	if c := r.candidate; c != nil {
		if retryAt := c.backoff.Until(); c.op == nil && c.outcome().Step != "" && (at.IsZero() || retryAt.Before(at)) {
			at = retryAt
		}

		// Only ahead: a deadline that passed while the final gate was not reached waits for it.
		if retryAt := retry.Earliest(now, c.settings.backoff); !retryAt.IsZero() && (at.IsZero() || retryAt.Before(at)) {
			at = retryAt
		}
	}

	retry.Arm(r.wake, r.clock, at)
}

// gateInput copies what the decision reads; the preparation counts only when it is of the desired
// revision.
func (r *Reconciler) gateInput(desired model.Desired) gate.Input {
	gi := gate.Input{
		Name:     r.name,
		Desired:  desired,
		Settings: r.config.Settings,
		Notified: r.notified,
		Now:      r.clock.Now(),
	}

	if r.current != nil {
		img := r.current.Revision().Image
		gi.Current = &img
	}

	if r.preparing(gi.Desired) {
		outcome := r.candidate.outcome()
		gi.Prepared = &outcome
	}

	return gi
}

// settingsCheck memoizes the final gate's last verdict: a blocked Candidate is checked on every
// wake, and ValidateSettings may run a hook. A failure to decide is not memoized: it is retried
// with backoff, like a failed preparation. The checksum is the whole key: the memo lives in the
// candidate and goes with it.
type settingsCheck struct {
	clock    retry.Clock
	checksum string // checksum is empty when no verdict is memoized.
	rejected error  // rejected is the verdict's rejection; nil when the settings are valid.
	// failure is the last failure to decide; backoff holds its retry, keyed by the checksum.
	failure error
	backoff retry.Backoff
}

// CheckSettings is the final gate's settings check over the memo: why object rejects settings, or
// why it could not decide; nil when it accepts them.
func (v *settingsCheck) CheckSettings(ctx context.Context, object model.Package, settings model.Settings, now time.Time) error {
	sum := configstate.Key(settings)
	if v.checksum == sum {
		return v.rejected
	}

	if v.backoff.Holds(sum, now) {
		return v.failure
	}

	var obj packageObject = object

	res, err := obj.ValidateSettings(ctx, settings.SchemaVersion, settings.Values)
	if err != nil {
		// From when the check returned: a check slower than the delay must not retry back to back.
		v.failure = err
		v.backoff.Failed(sum, v.clock.Now())

		return v.failure
	}

	v.failure = nil
	v.backoff.Succeeded()

	var rejected error
	if !res.Valid {
		rejected = errors.New(res.Message)
	}

	v.checksum, v.rejected = sum, rejected

	return rejected
}
