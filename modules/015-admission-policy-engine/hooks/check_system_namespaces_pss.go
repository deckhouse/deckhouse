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

package hooks

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/sdk"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/dynamic"

	"github.com/deckhouse/deckhouse/go_lib/dependency"
	"github.com/deckhouse/deckhouse/go_lib/dependency/requirements"
	apeRequirements "github.com/deckhouse/deckhouse/modules/015-admission-policy-engine/requirements"
)

var systemNamespacesPSSConstraints = apeRequirements.SystemNamespacesPSSConstraints

var _ = sdk.RegisterFunc(&go_hook.HookConfig{
	Queue:    "/modules/admission-policy-engine/system-namespaces-pss-audit",
	Schedule: []go_hook.ScheduleConfig{{Name: "system_namespaces_pss_audit", Crontab: "* * * * *"}},
}, dependency.WithExternalDependencies(checkSystemNamespacesPSSAudit))

func checkSystemNamespacesPSSAudit(ctx context.Context, _ *go_hook.HookInput, dc dependency.Container) error {
	client, err := dc.GetK8sClient()
	if err != nil {
		requirements.SaveValue(apeRequirements.SystemNamespacesPSSKey, apeRequirements.SystemNamespacesPSSAudit{
			Problem: fmt.Sprintf("cannot read Gatekeeper constraints: %v", err),
		})
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	storeSystemNamespacesPSSAudit(ctx, client.Dynamic(), wait.Jitter(3*time.Second, 1))
	return nil
}

func storeSystemNamespacesPSSAudit(ctx context.Context, client dynamic.Interface, retryDelay time.Duration) {
	audit, retry := readSystemNamespacesPSSAudit(ctx, client)
	// Block immediately while the independently published statuses converge.
	requirements.SaveValue(apeRequirements.SystemNamespacesPSSKey, audit)
	if !retry {
		return
	}

	// Shift the retry away from both the minute tick and the current status writes.
	timer := time.NewTimer(retryDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-timer.C:
	}
	if ctx.Err() != nil {
		return
	}
	audit, _ = readSystemNamespacesPSSAudit(ctx, client)
	if ctx.Err() == nil {
		requirements.SaveValue(apeRequirements.SystemNamespacesPSSKey, audit)
	}
}

func readSystemNamespacesPSSAudit(ctx context.Context, client dynamic.Interface) (apeRequirements.SystemNamespacesPSSAudit, bool) {
	var audit apeRequirements.SystemNamespacesPSSAudit
	var pending, violation string
	completions := make(map[string]time.Time)
	for _, standard := range []string{"baseline", "restricted"} {
		name := "d8-pod-security-" + standard + "-system"
		for _, kind := range systemNamespacesPSSConstraints[standard] {
			resource := schema.GroupVersionResource{
				Group: "constraints.gatekeeper.sh", Version: "v1beta1", Resource: strings.ToLower(kind),
			}
			constraint, err := client.Resource(resource).Get(ctx, name, metav1.GetOptions{})
			if err != nil {
				if pending == "" {
					pending = fmt.Sprintf("waiting for %s/%s: %v", kind, name, err)
				}
				continue
			}
			currentCycle, completedAt, count, err := readSystemPSSAuditEvidence(constraint)
			if err != nil {
				if pending == "" {
					pending = fmt.Sprintf("waiting for a completed audit of %s/%s: %v", kind, name, err)
				}
				continue
			}
			if len(completions) == 0 {
				audit.AuditedAt = completedAt
			}
			if previous, found := completions[currentCycle]; found && !previous.Equal(completedAt) {
				if pending == "" {
					pending = "waiting for all system constraints to report the same audit cycle and completion time"
				}
			} else {
				completions[currentCycle] = completedAt
			}
			if count > 0 && violation == "" {
				violation = fmt.Sprintf("%s/%s reports %d PSS violations%s. Update the workload or apply a SecurityPolicyException",
					kind, name, count, firstSystemPSSViolation(constraint))
			}
		}
	}
	switch {
	case violation != "":
		audit.Problem = violation
	case pending != "":
		audit.Problem = pending
	case len(completions) > 1:
		audit.Problem = "waiting for all system constraints to report the same audit cycle"
		return audit, true
	}
	return audit, false
}

func readSystemPSSAuditEvidence(constraint *unstructured.Unstructured) (string, time.Time, int64, error) {
	evidence, found, err := unstructured.NestedMap(constraint.Object, "status", "d8Audit")
	if err != nil || !found {
		return "", time.Time{}, 0, fmt.Errorf("Gatekeeper has no scoped audit result")
	}
	uid, _, _ := unstructured.NestedString(evidence, "constraintUID")
	generation, _, _ := unstructured.NestedInt64(evidence, "observedGeneration")
	if uid == "" || uid != string(constraint.GetUID()) || generation < 1 || generation != constraint.GetGeneration() {
		return "", time.Time{}, 0, fmt.Errorf("audit did not evaluate the current constraint generation")
	}
	cycle, _, _ := unstructured.NestedString(evidence, "cycle")
	startedAt, startErr := time.Parse(time.RFC3339Nano, cycle)
	completion, _, _ := unstructured.NestedString(evidence, "completedAt")
	completedAt, completionErr := time.Parse(time.RFC3339Nano, completion)
	if startErr != nil || completionErr != nil || startedAt.IsZero() ||
		startedAt.Before(constraint.GetCreationTimestamp().Time) || completedAt.Before(startedAt) {
		return "", time.Time{}, 0, fmt.Errorf("invalid audit start or completion time")
	}
	count, found, err := unstructured.NestedInt64(evidence, "totalViolations")
	legacyCount, legacyFound, legacyErr := unstructured.NestedInt64(constraint.Object, "status", "totalViolations")
	legacyTimestamp, _, _ := unstructured.NestedString(constraint.Object, "status", "auditTimestamp")
	if err != nil || !found || count < 0 || legacyErr != nil || !legacyFound ||
		legacyCount != count || legacyTimestamp != startedAt.UTC().Format(time.RFC3339) {
		return "", time.Time{}, 0, fmt.Errorf("violation count does not belong to the completed audit")
	}
	return cycle, completedAt, count, nil
}

func firstSystemPSSViolation(constraint *unstructured.Unstructured) string {
	violations, _, _ := unstructured.NestedSlice(constraint.Object, "status", "violations")
	if len(violations) > 0 {
		if record, ok := violations[0].(map[string]interface{}); ok {
			namespace, _, _ := unstructured.NestedString(record, "namespace")
			name, _, _ := unstructured.NestedString(record, "name")
			kind, _, _ := unstructured.NestedString(record, "kind")
			if namespace != "" && name != "" && kind != "" {
				return fmt.Sprintf(" (for example %s %s/%s)", kind, namespace, name)
			}
		}
	}
	return ""
}
