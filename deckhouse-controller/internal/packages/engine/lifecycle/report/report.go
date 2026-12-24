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

// Package report stores the Report of one package or of Global.
package report

import (
	"reflect"
	"sync"
	"time"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/lifecycle/model"
)

// Reporter stores one Report and calls notify after every change, outside the lock. Before
// activation the package Reconciler owns the whole report. After activation Current or Global
// owns the Current section (UpdateCurrent), the package Reconciler the rest. Safe for concurrent use.
type Reporter struct {
	mu     sync.Mutex
	report model.Report
	notify func() // notify must not block.
}

// New returns an empty Reporter; notify nil notifies nobody.
func New(notify func()) *Reporter {
	return &Reporter{notify: notify}
}

// SetStep updates diagnostics without notifying the Kubernetes status writer.
func (r *Reporter) SetStep(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.report.Step = name

	// New inputs can start a run before the previous failure's deadline.
	if name != "" {
		r.report.Current.HooksProcessed.RetryAt = time.Time{}
		r.report.Current.ManifestsApplied.RetryAt = time.Time{}
	}
}

// UpdateCurrent applies f to the Current section under the lock, so a loop and its worker (the
// ApplyingManifests mark) never lose each other's write.
func (r *Reporter) UpdateCurrent(f func(*model.CurrentReport)) {
	r.write(func(rep *model.Report) bool {
		next := rep.Current
		f(&next)

		// A new retry deadline alone does not change Kubernetes status.
		rep.Current.Configured.RetryAt = next.Configured.RetryAt
		rep.Current.HooksProcessed.RetryAt = next.HooksProcessed.RetryAt
		rep.Current.ManifestsApplied.RetryAt = next.ManifestsApplied.RetryAt
		changed := !reflect.DeepEqual(next, rep.Current)
		rep.Current = next

		return changed
	})
}

// SetDisabled reports an explicit disable before activation, when no scheduler node can report it.
func (r *Reporter) SetDisabled() {
	r.write(func(rep *model.Report) bool {
		if rep.Current.Decision != nil {
			return false
		}

		rep.Candidate = model.CandidateReport{}
		rep.Current.Decision = &model.Decision{Reason: model.ReasonDisabled}
		rep.Current.Installed = model.FalseCondition(model.ReasonDisabled, "")

		return true
	})
}

// SetCandidate replaces the Candidate section; a repeated blocker or failure changes nothing.
func (r *Reporter) SetCandidate(ur model.CandidateReport) {
	r.write(func(rep *model.Report) bool {
		rep.Candidate.RetryAt = ur.RetryAt
		changed := rep.Candidate != ur
		if rep.CurrentVersion == "" && rep.Current.Decision != nil {
			// A new candidate supersedes the disable reported before activation.
			rep.Current = model.CurrentReport{}
			changed = true
		}

		rep.Candidate = ur

		return changed
	})
}

// SetActivated records the activated version and clears the Candidate section and the notification
// in one write, so no reader sees the activated version as a pending candidate or still announced.
func (r *Reporter) SetActivated(version string) {
	r.write(func(rep *model.Report) bool {
		changed := rep.CurrentVersion != version || !rep.Candidate.IsZero() || !rep.Notified.IsZero()

		// Conditions survive activation, but the old worker will never retry.
		rep.Current.Configured.RetryAt = time.Time{}
		rep.Current.HooksProcessed.RetryAt = time.Time{}
		rep.Current.ManifestsApplied.RetryAt = time.Time{}
		rep.CurrentVersion = version
		rep.Candidate = model.CandidateReport{}
		rep.Notified = model.Notified{}

		return changed
	})
}

// SetNotified records the notification sent for the pending update.
func (r *Reporter) SetNotified(notified model.Notified) {
	r.write(func(rep *model.Report) bool {
		changed := rep.Notified.Version != notified.Version || !rep.Notified.At.Equal(notified.At)
		rep.Notified = notified

		return changed
	})
}

// SetRemoved marks the package removed.
func (r *Reporter) SetRemoved() {
	r.write(func(rep *model.Report) bool {
		changed := !rep.Removed
		rep.Removed = true

		return changed
	})
}

// SetRemoveError replaces RemoveError; "" clears it.
func (r *Reporter) SetRemoveError(msg string) {
	r.write(func(rep *model.Report) bool {
		changed := rep.RemoveError != msg
		rep.RemoveError = msg

		return changed
	})
}

// Snapshot returns a copy of the Report.
func (r *Reporter) Snapshot() model.Report {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.report
}

// write applies f under the lock and notifies outside it when f reports a change.
func (r *Reporter) write(f func(*model.Report) bool) {
	r.mu.Lock()
	changed := f(&r.report)
	r.mu.Unlock()

	if changed && r.notify != nil {
		r.notify()
	}
}
