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
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/deckhouse/deckhouse/go_lib/dependency/requirements"
	apeRequirements "github.com/deckhouse/deckhouse/modules/015-admission-policy-engine/requirements"
)

func TestReadSystemNamespacesPSSAudit(t *testing.T) {
	completedAt := time.Now().Add(-time.Minute).UTC().Truncate(time.Second).Add(123 * time.Millisecond)
	// The audit took more than the maximum result age. Freshness starts at completion.
	startedAt := completedAt.Add(-12 * time.Minute)
	for _, tt := range []struct {
		name             string
		removeConstraint bool
		change           func(*unstructured.Unstructured, map[string]any, map[string]any)
		wantProblem      string
		wantRetry        bool
	}{
		{name: "clean long audit"},
		{name: "missing constraint", removeConstraint: true, wantProblem: "waiting for D8HostNetwork"},
		{name: "legacy zero without scoped result", change: func(_ *unstructured.Unstructured, status, _ map[string]any) {
			delete(status, "d8Audit")
		}, wantProblem: "no scoped audit result"},
		{name: "OPA evaluated an older generation", change: func(c *unstructured.Unstructured, _, _ map[string]any) {
			c.SetGeneration(3)
		}, wantProblem: "current constraint generation"},
		{name: "constraint recreated with the same generation", change: func(c *unstructured.Unstructured, _, _ map[string]any) {
			c.SetUID("new-constraint")
		}, wantProblem: "current constraint generation"},
		{name: "mixed audit cycles in the same second", change: func(_ *unstructured.Unstructured, _, evidence map[string]any) {
			evidence["cycle"] = startedAt.Truncate(time.Second).Format(time.RFC3339Nano)
		}, wantProblem: "same audit cycle", wantRetry: true},
		{name: "mixed completion times", change: func(_ *unstructured.Unstructured, _, evidence map[string]any) {
			evidence["completedAt"] = completedAt.Add(time.Second).Format(time.RFC3339Nano)
		}, wantProblem: "same audit cycle"},
		{name: "completion before start", change: func(_ *unstructured.Unstructured, _, evidence map[string]any) {
			evidence["completedAt"] = startedAt.Add(-time.Second).Format(time.RFC3339Nano)
		}, wantProblem: "invalid audit start or completion time"},
		{name: "missing completion", change: func(_ *unstructured.Unstructured, _, evidence map[string]any) {
			delete(evidence, "completedAt")
		}, wantProblem: "invalid audit start or completion time"},
		{name: "legacy writer advanced the status", change: func(_ *unstructured.Unstructured, status, _ map[string]any) {
			status["auditTimestamp"] = startedAt.Add(time.Minute).Format(time.RFC3339)
		}, wantProblem: "does not belong to the completed audit"},
		{name: "missing scoped total", change: func(_ *unstructured.Unstructured, _, evidence map[string]any) {
			delete(evidence, "totalViolations")
		}, wantProblem: "does not belong to the completed audit"},
		{name: "violations beyond report limit", change: func(_ *unstructured.Unstructured, status, evidence map[string]any) {
			status["totalViolations"], evidence["totalViolations"] = int64(205), int64(205)
			status["violations"] = []any{map[string]any{"namespace": "d8-cert-manager", "kind": "Pod", "name": "dns-webhook"}}
		}, wantProblem: "reports 205 PSS violations (for example Pod d8-cert-manager/dns-webhook)"},
		{name: "violations without details", change: func(_ *unstructured.Unstructured, status, evidence map[string]any) {
			status["totalViolations"], evidence["totalViolations"] = int64(1), int64(1)
		}, wantProblem: "reports 1 PSS violations"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client := fake.NewSimpleDynamicClient(runtime.NewScheme())
			ctx := context.Background()
			for standard, kinds := range systemNamespacesPSSConstraints {
				for _, kind := range kinds {
					if tt.removeConstraint && kind == "D8HostNetwork" {
						continue
					}
					resource, constraint, status, evidence := systemPSSAuditFixture(standard, kind, startedAt, completedAt)
					if kind == "D8HostNetwork" && tt.change != nil {
						tt.change(constraint, status, evidence)
					}
					if _, err := client.Resource(resource).Create(ctx, constraint, metav1.CreateOptions{}); err != nil {
						t.Fatal(err)
					}
				}
			}
			got, retry := readSystemNamespacesPSSAudit(ctx, client)
			if retry != tt.wantRetry {
				t.Fatalf("expected retry=%t, got %t (%+v)", tt.wantRetry, retry, got)
			}
			if tt.wantProblem == "" {
				if got.Problem != "" || !got.AuditedAt.Equal(completedAt) {
					t.Fatalf("expected the completion time of a clean audit, got %+v", got)
				}
			} else if !strings.Contains(got.Problem, tt.wantProblem) {
				t.Fatalf("expected %q, got %+v", tt.wantProblem, got)
			}
		})
	}
}

func TestStoreSystemNamespacesPSSAuditRetriesMixedCycle(t *testing.T) {
	const constraintCount = 15
	key := apeRequirements.SystemNamespacesPSSKey
	completedAt := time.Now().Add(-time.Minute).UTC()
	startedAt := completedAt.Add(-time.Second)
	for _, tt := range []struct {
		name        string
		mixedRetry  bool
		violation   bool
		cancel      bool
		wantReads   int
		wantProblem string
	}{
		{name: "mixed cycle converges", wantReads: 2 * constraintCount},
		{name: "retry is still mixed", mixedRetry: true, wantReads: 2 * constraintCount, wantProblem: "same audit cycle"},
		{name: "violation prevents retry", violation: true, wantReads: constraintCount, wantProblem: "reports 1 PSS violations"},
		{name: "canceled context prevents retry", cancel: true, wantReads: constraintCount, wantProblem: "same audit cycle"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			requirements.SaveValue(key, apeRequirements.SystemNamespacesPSSAudit{AuditedAt: completedAt.Add(-2 * time.Minute)})
			t.Cleanup(func() { requirements.RemoveValue(key) })
			client := fake.NewSimpleDynamicClient(runtime.NewScheme())
			for standard, kinds := range systemNamespacesPSSConstraints {
				for _, kind := range kinds {
					resource, constraint, _, _ := systemPSSAuditFixture(standard, kind, startedAt, completedAt)
					if err := client.Tracker().Create(resource, constraint, ""); err != nil {
						t.Fatal(err)
					}
				}
			}

			reads := 0
			client.PrependReactor("get", "*", func(action k8stesting.Action) (bool, runtime.Object, error) {
				reads++
				if reads == constraintCount+1 {
					value, _ := requirements.GetValue(key)
					published, ok := value.(apeRequirements.SystemNamespacesPSSAudit)
					if !ok || !strings.Contains(published.Problem, "same audit cycle") {
						t.Fatalf("expected a blocking result before the second read, got %+v", value)
					}
				}
				if tt.cancel && reads == constraintCount {
					cancel()
				}

				kind := action.GetResource().Resource
				if kind == "d8hostnetwork" && (reads <= constraintCount || tt.mixedRetry) {
					_, older, _, _ := systemPSSAuditFixture("baseline", "D8HostNetwork", startedAt.Add(-time.Minute), completedAt.Add(-time.Minute))
					return true, older, nil
				}
				if kind == "d8allowprivilegeescalation" && tt.violation {
					_, failing, status, evidence := systemPSSAuditFixture("restricted", "D8AllowPrivilegeEscalation", startedAt, completedAt)
					status["totalViolations"], evidence["totalViolations"] = int64(1), int64(1)
					return true, failing, nil
				}
				return false, nil, nil
			})

			storeSystemNamespacesPSSAudit(ctx, client, 0)
			if reads != tt.wantReads {
				t.Fatalf("expected %d constraint reads, got %d", tt.wantReads, reads)
			}
			value, _ := requirements.GetValue(key)
			result, ok := value.(apeRequirements.SystemNamespacesPSSAudit)
			if !ok {
				t.Fatalf("expected an audit result, got %+v", value)
			}
			if tt.wantProblem == "" {
				if result.Problem != "" || !result.AuditedAt.Equal(completedAt) {
					t.Fatalf("expected the new clean audit and its completion time, got %+v", result)
				}
			} else if !strings.Contains(result.Problem, tt.wantProblem) {
				t.Fatalf("expected %q, got %+v", tt.wantProblem, result)
			}
		})
	}
}

func systemPSSAuditFixture(standard, kind string, startedAt, completedAt time.Time) (schema.GroupVersionResource, *unstructured.Unstructured, map[string]any, map[string]any) {
	name := "d8-pod-security-" + standard + "-system"
	uid := name + "-" + kind
	evidence := map[string]any{
		"cycle": startedAt.Format(time.RFC3339Nano), "completedAt": completedAt.Format(time.RFC3339Nano),
		"constraintUID": uid, "observedGeneration": int64(2), "totalViolations": int64(0),
	}
	status := map[string]any{
		"auditTimestamp": startedAt.Format(time.RFC3339), "totalViolations": int64(0), "d8Audit": evidence,
	}
	constraint := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "constraints.gatekeeper.sh/v1beta1",
		"kind":       kind, "status": status,
	}}
	constraint.SetName(name)
	constraint.SetUID(types.UID(uid))
	constraint.SetGeneration(2)
	constraint.SetCreationTimestamp(metav1.NewTime(startedAt.Add(-time.Hour)))
	resource := schema.GroupVersionResource{
		Group: "constraints.gatekeeper.sh", Version: "v1beta1", Resource: strings.ToLower(kind),
	}
	return resource, constraint, status, evidence
}
