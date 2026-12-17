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

package updateplan

import (
	"testing"

	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha2"
)

// TestManualSteps checks automatic patches on both sides of a requested minor transition.
func TestManualSteps(t *testing.T) {
	plan := []string{"v1.2.4", "v1.3.0", "v1.3.1", "v2.0.0"}
	for _, tc := range []struct {
		mode   v1alpha2.UpdateMode
		target string
		want   int
	}{
		{v1alpha2.UpdateModeAutoPatch, "v1.2.3", 2},
		{v1alpha2.UpdateModeAutoPatch, "v1.3.0", 1},
		{v1alpha2.UpdateModeManual, "v1.3.0", 2},
		{v1alpha2.UpdateModeAuto, "v1.2.3", 0},
	} {
		if got := Summarize(tc.mode, "v1.2.3", tc.target, "", plan).ManualSteps; got != tc.want {
			t.Errorf("%s target %s: got %d, want %d", tc.mode, tc.target, got, tc.want)
		}
	}
}

// TestPlanEnd checks the reachable version independently of the requested target.
func TestPlanEnd(t *testing.T) {
	for _, tc := range []struct {
		automatic string
		plan      []string
		want      Summary
	}{
		{"", nil, Summary{End: "v1.0.0"}},
		{"v2.0.0", nil, Summary{End: "v2.0.0", MajorGap: 1}},
		{"v2.0.0", []string{"v3.0.0"}, Summary{End: "v3.0.0", MajorGap: 2}},
	} {
		got := Summarize(v1alpha2.UpdateModeAuto, "v1.0.0", "v4.0.0", tc.automatic, tc.plan)
		if got != tc.want {
			t.Errorf("automatic %q, plan %v: got %+v, want %+v", tc.automatic, tc.plan, got, tc.want)
		}
	}
}
