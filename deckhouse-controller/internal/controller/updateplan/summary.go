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
	"cmp"

	"github.com/Masterminds/semver/v3"

	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha2"
)

// Summary describes the reachable end of a plan and the steps awaiting approval.
type Summary struct {
	End         string
	ManualSteps int
	MajorGap    uint64
}

// Summarize describes the path returned by Next. A requested target may lie beyond its end.
func Summarize(mode v1alpha2.UpdateMode, current, target, automatic string, plan []string) Summary {
	end := cmp.Or(automatic, current)
	if len(plan) > 0 {
		end = plan[len(plan)-1]
	}

	summary := Summary{End: end, ManualSteps: manualSteps(mode, current, target, plan)}
	from, errFrom := semver.NewVersion(current)
	to, errTo := semver.NewVersion(end)
	if errFrom == nil && errTo == nil && to.Major() > from.Major() {
		summary.MajorGap = to.Major() - from.Major()
	}
	return summary
}

// manualSteps excludes requested versions and patch transitions covered by AutoPatch.
func manualSteps(mode v1alpha2.UpdateMode, current, target string, plan []string) int {
	if mode != v1alpha2.UpdateModeManual && mode != v1alpha2.UpdateModeAutoPatch {
		return 0
	}
	if Newer(target, current) {
		current = target
	}

	previous, err := semver.NewVersion(current)
	if err != nil {
		return 0
	}

	count := 0
	for _, step := range plan {
		next, err := semver.NewVersion(step)
		if err != nil || !next.GreaterThan(previous) {
			continue
		}
		if mode == v1alpha2.UpdateModeManual || next.Major() != previous.Major() || next.Minor() != previous.Minor() {
			count++
		}
		previous = next
	}
	return count
}
