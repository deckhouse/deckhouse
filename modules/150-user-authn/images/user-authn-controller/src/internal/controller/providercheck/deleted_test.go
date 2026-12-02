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

package providercheck

import (
	"testing"
	"time"
)

func TestDeletedChecks(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 8, 13, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name   string
		record bool
		forget bool
		now    time.Time
		want   time.Duration
	}{
		{name: "never deleted", now: at, want: 0},
		{name: "just deleted", record: true, now: at, want: recreateDelay},
		{name: "within the delay", record: true, now: at.Add(10 * time.Second), want: recreateDelay - 10*time.Second},
		{name: "the delay passed", record: true, now: at.Add(recreateDelay), want: 0},
		{name: "forgotten", record: true, forget: true, now: at, want: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d := newDeletedChecks()
			if tt.record {
				d.record("github", at)
			}
			if tt.forget {
				d.forget("github")
			}
			if got := d.remaining("github", tt.now); got != tt.want {
				t.Fatalf("remaining = %s, want %s", got, tt.want)
			}
			if got := d.remaining("gitlab", tt.now); got != 0 {
				t.Fatalf("another name waits %s", got)
			}
		})
	}
}
