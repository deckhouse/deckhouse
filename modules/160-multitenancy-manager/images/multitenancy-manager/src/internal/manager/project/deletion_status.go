/*
Copyright 2024 Flant JSC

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

package project

import (
	"context"
	"errors"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"controller/apis/deckhouse.io/v1alpha3"
)

// A failed status update must not prevent cleanup or replace the error that triggers its retry.
// Keep the previous failure until the step succeeds, without toggling conditions on each poll.
func (m *Manager) reportDeletion(ctx context.Context, project *v1alpha3.Project, typ, reason, message string) {
	err := m.recordInStatus(ctx, project, func(status *v1alpha3.ProjectStatus) bool {
		changed := status.State != v1alpha3.ProjectStateDeleting
		status.State = v1alpha3.ProjectStateDeleting
		if typ == "" {
			return changed
		}
		other := v1alpha3.ProjectConditionDeletionComplete
		if typ == other {
			other = v1alpha3.ProjectConditionNamespaceDeleted
		}
		removed := v1alpha3.RemoveCondition(&status.Conditions, other)
		return v1alpha3.SetConditionWithReason(&status.Conditions, typ, corev1.ConditionFalse, reason, message) || removed || changed
	})
	if err != nil && !errors.Is(err, errProjectEnded) {
		m.logger.Error(err, "failed to report project deletion", "project", project.Name)
	}
}

func (m *Manager) deletionFailure(ctx context.Context, project *v1alpha3.Project, reason, step string, err error) error {
	// A Helm error may include rendered content. Publish only the operation and the API reason.
	msg := fmt.Sprintf("failed to %s for project %q", step, project.Name)
	if why := apierrors.ReasonForError(err); why != "" && why != "Unknown" {
		msg += ": " + string(why)
	}
	m.reportDeletion(ctx, project, v1alpha3.ProjectConditionDeletionComplete, reason, msg)
	return err
}

func (m *Manager) reportOtherFinalizers(ctx context.Context, project *v1alpha3.Project) {
	if len(project.Finalizers) == 0 || project.DeletionTimestamp.IsZero() {
		return
	}
	m.reportDeletion(ctx, project, v1alpha3.ProjectConditionDeletionComplete, "WaitingForFinalizers",
		"waiting for project finalizers: "+strings.Join(project.Finalizers, ", "))
}

// Prefer a reported failure over remaining content, and name a blocking finalizer when known.
func namespaceDeletionReason(ns *corev1.Namespace) string {
	reason := "NamespaceTerminating"
	for _, c := range ns.Status.Conditions {
		if c.Status != corev1.ConditionTrue {
			continue
		}
		switch c.Type {
		case corev1.NamespaceDeletionDiscoveryFailure, corev1.NamespaceDeletionContentFailure, corev1.NamespaceDeletionGVParsingFailure:
			return string(c.Type)
		case corev1.NamespaceFinalizersRemaining:
			reason = string(c.Type)
		case corev1.NamespaceContentRemaining:
			if reason == "NamespaceTerminating" {
				reason = string(c.Type)
			}
		}
	}
	return reason
}
