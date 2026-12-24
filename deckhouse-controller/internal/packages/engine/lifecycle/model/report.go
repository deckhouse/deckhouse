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

package model

import (
	"time"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/nelm"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/addonutils"
)

// Report is the lifecycle half of a package's status (Engine.Report); the observed half is
// internal/packages/observed (Engine.Observed), and the projection builds the status from both.
// Each section has exactly one writer, and the blocking Stop keeps a stopped writer from writing
// again.
type Report struct {
	// Step is the active Current or Global worker step, for convergence diagnostics only.
	Step string `json:"-" yaml:"-"`
	// Kind identifies the owner of the snapshot returned by Engine.Report.
	Kind Kind `json:"-" yaml:"-"`
	// CurrentVersion is the activated version (status.currentVersion), written at activation, the
	// point of no return, and once when a restored package Reconciler starts. A value lagging
	// behind activation would make a restart restore the old version over a partly applied new one.
	CurrentVersion string          `json:"currentVersion" yaml:"currentVersion"`
	Current        CurrentReport   `json:"current" yaml:"current"`     // Current is owned by the Current goroutine after activation.
	Candidate      CandidateReport `json:"candidate" yaml:"candidate"` // Candidate is written only by the package Reconciler.
	Removed        bool            `json:"removed" yaml:"removed"`     // Removed: the package Reconciler's remove has finished.
	// RemoveError is the last failure of the by-name release delete of a remove without a Current;
	// cleared when the delete succeeds. While it is set, Removed stays false.
	RemoveError string `json:"removeError" yaml:"removeError"`
	// Notified is the notification sent for the pending update, written only by the package
	// Reconciler and cleared at activation or when the update is cancelled
	// (status.update.notified).
	Notified Notified `json:"notified" yaml:"notified"`
}

// Condition is one internal condition of the Current section. The zero value is "not reported":
// the projection keeps the existing external condition. Why: a restart is a reconciliation, not an
// install; a restored Current reports a condition only once an operation decides it, so Installed
// (and every other condition) never reads False for a moment after a restart. Build values with
// TrueCondition and FalseCondition.
type Condition struct {
	// RetryAt is the deadline for this failure, excluded from status and diagnostic dumps of the report.
	RetryAt time.Time       `json:"-" yaml:"-"`
	Status  ConditionStatus `json:"status" yaml:"status"`
	// Reason is empty unless False. For a failed step it is the reason its error names, else the
	// step's own. Which condition is false is always the step's, so the projection derives the
	// external reason from the condition and reads this one as detail.
	Reason  string `json:"reason" yaml:"reason"`
	Message string `json:"message" yaml:"message"`
}

// ConditionStatus is the status of a Condition; its zero value is ConditionUnknown.
type ConditionStatus string

const (
	ConditionUnknown ConditionStatus = "" // ConditionUnknown: not reported since the start.
	ConditionTrue    ConditionStatus = "True"
	ConditionFalse   ConditionStatus = "False"
)

// TrueCondition returns a True condition.
func TrueCondition() Condition {
	return Condition{Status: ConditionTrue}
}

// FalseCondition returns a False condition with its reason and message.
func FalseCondition(reason, message string) Condition {
	return Condition{Status: ConditionFalse, Reason: reason, Message: message}
}

// Reasons of the Current and Candidate sections. Invalid settings have one reason in both: the same
// check (the revision's ValidateSettings) produces it.
const (
	ReasonSettingsInvalid = "SettingsInvalid"
	// ReasonRequirementsNotMet: CheckConstraints, CheckDependents (an enabled dependent rejects the
	// version) or the activation's AddNode (a cycle found after the final gate) rejected the
	// revision.
	ReasonRequirementsNotMet = "RequirementsNotMet"
	ReasonWaitingWindow      = "WaitingWindow"
	// ReasonWaitingNotification: the update is not announced yet, or its notification's minimal
	// time has not passed.
	ReasonWaitingNotification = "WaitingNotification"
	// ReasonResolveFailed reports a registry failure before a revision is known.
	ReasonResolveFailed = "ResolveFailed"
	// ReasonAttachFailed: the attach step failed (download, verification and mount are one call).
	ReasonImageDownloadInterrupted = "ImageDownloadInterrupted"
	ReasonAttachFailed             = "AttachFailed"
	ReasonLoadFromFilesystemFailed = "LoadFromFilesystemFailed"
	// ReasonHookInitializationFailed: enabling or synchronizing the hook bindings failed.
	ReasonHookInitializationFailed = "HookInitializationFailed"
	ReasonHookFailed               = "HookFailed"
	ReasonManifestsApplyFailed     = "ManifestsApplyFailed"
	// ReasonScalingForbidden: the chart forbids the replicas a package's resource requests ask
	// for; the release service reports it under the same string.
	ReasonScalingForbidden = "ScalingForbidden"
	// ReasonApplyingManifests: ManifestsApplied is false while nelm applies a changed release.
	ReasonApplyingManifests   = "ApplyingManifests"
	ReasonReleaseDeleteFailed = "ReleaseDeleteFailed"
	// ReasonOrphansPurgeFailed: deleting what a removed application left beside its release failed.
	ReasonOrphansPurgeFailed = "OrphansPurgeFailed"
	// ReasonDisabled: Installed is false because the package is disabled.
	ReasonDisabled = "Disabled"
	// ReasonCRDsApplyFailed and ReasonWebhooksApplyFailed: a Global ensure step failed for a
	// module.
	ReasonCRDsApplyFailed     = "CRDsApplyFailed"
	ReasonWebhooksApplyFailed = "ConversionWebhooksApplyFailed"
)

// CurrentReport is the Current section. The projection maps it to the external conditions
// (ConfigurationApplied = Configured and HooksProcessed and ManifestsApplied). Current writes it
// only when it changes. A condition no operation has decided since the start is ConditionUnknown
// (see Condition).
type CurrentReport struct {
	// DeleteFailed marks a failed disable or finalizer uninstall.
	DeleteFailed bool `json:"deleteFailed,omitempty" yaml:"deleteFailed,omitempty"`

	// Version is the revision (Image.Version) of the Current whose operation last wrote
	// HooksProcessed, ManifestsApplied and Installed; "" until one did. The section outlives a
	// Current, so after an activation these conditions are the previous revision's until Version
	// equals Report.CurrentVersion: the projection keeps the update phase until then. Accepts and
	// decisions do not move it, they say nothing about the new revision's operation.
	Version string `json:"version" yaml:"version"`

	Configured       Condition `json:"configured" yaml:"configured"`             // Configured: the latest pushed configuration was accepted.
	HooksProcessed   Condition `json:"hooksProcessed" yaml:"hooksProcessed"`     // HooksProcessed: the hooks of the last operation succeeded.
	ManifestsApplied Condition `json:"manifestsApplied" yaml:"manifestsApplied"` // ManifestsApplied: the release of the last operation was applied.
	Installed        Condition `json:"installed" yaml:"installed"`               // Installed: the release is installed; false only once disabled, never on a failure.

	// AcceptedValues are the effective settings in force, written on every successful accept,
	// before any run. Why beside the checkpoint: other components read the settings of deckhouse
	// and global as soon as they are in force, and a failing first run must not block them.
	AcceptedValues addonutils.Values `json:"acceptedValues" yaml:"acceptedValues"`
	// AcceptedChecksum is the effective values' checksum (with the maintenance mode and, for an
	// application, the resource requests); Global's covers the values alone.
	AcceptedChecksum string `json:"acceptedChecksum" yaml:"acceptedChecksum"`
	// Maintenance is the maintenance mode of the accepted configuration; the composition root
	// publishes the maintenance metric from it.
	Maintenance nelm.MaintenanceState `json:"maintenance" yaml:"maintenance"`

	// Decision is the scheduler's verdict or an explicit disable before activation. The
	// projection derives RequirementsMet and status.enabled from it.
	Decision *Decision `json:"decision" yaml:"decision"`

	// The settings checkpoint, written after a successful run, and after the disable and every
	// later accept while disabled.
	//
	// AppliedValues are the effective settings of the checkpoint (status.lastAppliedConfiguration).
	AppliedValues addonutils.Values `json:"appliedValues" yaml:"appliedValues"`
	// AppliedSettingsVersion identifies the schema of AppliedValues even after a new revision activates.
	AppliedSettingsVersion int `json:"appliedSettingsVersion" yaml:"appliedSettingsVersion"`
	// AppliedChecksum is the checkpoint's effective values' checksum, as AcceptedChecksum.
	AppliedChecksum string `json:"appliedChecksum" yaml:"appliedChecksum"`
}

// Decision is the scheduler's decision about one node (Event.Enabled, Reason, Message).
type Decision struct {
	Enabled bool   `json:"enabled" yaml:"enabled"`
	Reason  string `json:"reason" yaml:"reason"` // Reason is empty when enabled.
	Message string `json:"message" yaml:"message"`
}

// CandidateReport is the Candidate section: the preparation of the candidate, its blockers and
// failures (the UpdateInstalled condition). Written only by the package Reconciler and cleared when
// no update is needed or at activation. At most one of Blocked and Step is set.
type CandidateReport struct {
	// RetryAt is set for a failed preparation waiting for its next attempt.
	RetryAt time.Time `json:"-" yaml:"-"`
	Version string    `json:"version" yaml:"version"` // Version is the desired version being evaluated.
	// Blocked is the reason of the gate that blocks: ReasonSettingsInvalid,
	// ReasonRequirementsNotMet, ReasonWaitingNotification or ReasonWaitingWindow. Nothing is broken; the world must change.
	Blocked string `json:"blocked" yaml:"blocked"`
	// DevTag and Repository identify the requested source before Version is known.
	DevTag     string `json:"devTag,omitempty" yaml:"devTag,omitempty"`
	Repository string `json:"repository,omitempty" yaml:"repository,omitempty"`
	// Step is the failed step. Apply retries resolve, the package loop retries attach and load.
	Step string `json:"step" yaml:"step"`
	// Reason is the failed step's own reason (AttachFailed, LoadFromFilesystemFailed); the
	// projection derives the external reason from Step. For Blocked=RequirementsNotMet it is the scheduler's reason
	// (ConstraintError.Reason, e.g. DependencyNotEnabled), which modules show as is.
	Reason  string `json:"reason" yaml:"reason"`
	Message string `json:"message" yaml:"message"`
}

// IsZero reports whether there is no candidate or resolution failure to report.
func (c CandidateReport) IsZero() bool {
	return c == CandidateReport{}
}
