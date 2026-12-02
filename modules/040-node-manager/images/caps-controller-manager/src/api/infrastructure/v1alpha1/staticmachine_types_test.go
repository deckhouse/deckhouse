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

package v1alpha1

import (
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestSanitizeLegacyConditionsDropsEntriesWithoutReason(t *testing.T) {
	machine := &StaticMachine{
		Status: StaticMachineStatus{
			Conditions: []metav1.Condition{
				{Type: "Ready", Status: metav1.ConditionTrue, LastTransitionTime: metav1.Now()},
				{Type: "StaticInstanceReady", Status: metav1.ConditionTrue, Reason: "InstanceReady", LastTransitionTime: metav1.Now()},
			},
		},
	}

	machine.SanitizeLegacyConditions()

	require.Len(t, machine.Status.Conditions, 1,
		"a legacy condition with empty Reason must be dropped to let the next patch pass CRD validation")
	require.Equal(t, "StaticInstanceReady", machine.Status.Conditions[0].Type,
		"only the condition carrying a Reason must survive")
}

func TestSanitizeLegacyConditionsIsNoOpWhenAllReasonsPresent(t *testing.T) {
	original := []metav1.Condition{
		{Type: "Ready", Status: metav1.ConditionTrue, Reason: "InstanceReady", LastTransitionTime: metav1.Now()},
		{Type: "StaticInstanceReady", Status: metav1.ConditionTrue, Reason: "InstanceReady", LastTransitionTime: metav1.Now()},
	}
	machine := &StaticMachine{
		Status: StaticMachineStatus{
			Conditions: append([]metav1.Condition(nil), original...),
		},
	}

	machine.SanitizeLegacyConditions()

	require.Equal(t, original, machine.Status.Conditions,
		"objects created after the migration must not be touched, otherwise sanitize would produce a diff every reconcile")
}

func TestSanitizeLegacyConditionsHandlesEmptyConditions(t *testing.T) {
	machine := &StaticMachine{}

	require.NotPanics(t, func() { machine.SanitizeLegacyConditions() },
		"sanitize must be safe on freshly created objects that have no conditions yet")
	require.Empty(t, machine.Status.Conditions)
}
