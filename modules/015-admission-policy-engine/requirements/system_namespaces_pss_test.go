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

package requirements

import (
	"strings"
	"testing"
	"time"
)

type auditValueGetter struct {
	value   any
	version string
}

func (g auditValueGetter) Get(key string) (any, bool) {
	if key == "global.deckhouseVersion" {
		return g.version, g.version != ""
	}
	return g.value, g.value != nil
}

func TestSystemNamespacesPSSRequirement(t *testing.T) {
	now := time.Now()
	for _, tt := range []struct {
		name      string
		value     any
		wantError string
	}{
		{name: "clean audit", value: SystemNamespacesPSSAudit{AuditedAt: now}},
		{name: "missing snapshot", wantError: "first"},
		{name: "stale audit", value: SystemNamespacesPSSAudit{AuditedAt: now.Add(-11 * time.Minute)}, wantError: "fresh"},
		{name: "future audit", value: SystemNamespacesPSSAudit{AuditedAt: now.Add(time.Hour)}, wantError: "fresh"},
		{name: "violations", value: SystemNamespacesPSSAudit{AuditedAt: now, Problem: "reports 205 violations"}, wantError: "reports 205 violations"},
		{name: "incomplete audit", value: SystemNamespacesPSSAudit{AuditedAt: now, Problem: "waiting for a completed audit"}, wantError: "waiting for a completed audit"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			passed, err := checkSystemNamespacesPSS("true", auditValueGetter{value: tt.value, version: "v1.78.5"})
			if tt.wantError == "" {
				if !passed || err != nil {
					t.Fatalf("expected release to pass, got %v, %v", passed, err)
				}
				return
			}
			if passed || err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("expected release to be blocked with %q, got %v, %v", tt.wantError, passed, err)
			}
		})
	}
}

func TestMigrationOnlyOnUpgrade(t *testing.T) {
	for version, want := range map[string]bool{"v1.78.5": false, "unknown": false, "": false, "v1.79.0": false, "1.79.3": false, "v1.80.0": true} {
		t.Run(version, func(t *testing.T) {
			passed, err := checkSystemNamespacesPSS("true", auditValueGetter{version: version})
			if passed != want || (err == nil) != want {
				t.Fatalf("installed %q: passed=%t, err=%v", version, passed, err)
			}
		})
	}
}
