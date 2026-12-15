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

// Package updateplan computes the automatic update of a package: the update path and the version it installs next.
package updateplan

import (
	"slices"

	"github.com/Masterminds/semver/v3"

	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha2"
)

// Version is a package version of the package as the plan sees it.
type Version struct {
	// Version is the version of the package.
	Version string
	// Rules are the compatibility rules the version publishes; nil, the defaults, without metadata.
	Rules *v1alpha1.PackageVersionCompatibilityRules
	// Installable is false for a draft and for a version gone from the registry.
	Installable bool
}

// Progress is the state of the automatic update on its way.
type Progress struct {
	// Current is status.currentVersion.
	Current string
	// Automatic is the previous status.update.automaticVersion.
	Automatic string
	// Holding is set while the version on its way is not installed and ready yet.
	Holding bool
	// AllowMajorZeroToOne enables the legacy module upgrade from major 0 to major 1.
	AllowMajorZeroToOne bool
}

// candidate is a version on the way of the plan, with its rules: their upgrade.from bounds the step to it, their step
// the next step from it.
type candidate struct {
	version *semver.Version
	rules   *v1alpha1.PackageVersionCompatibilityRules
}

// Next returns the update path after the automatic version, in every mode, and the version the automatic update
// installs next, empty in the Manual mode. An empty ceiling sets no limit.
func Next(mode v1alpha2.UpdateMode, ceiling string, progress Progress, versions []Version) ([]string, string) {
	var automatic string
	if mode != v1alpha2.UpdateModeManual {
		automatic = AutoVersion(progress, plan(mode, progress.Current, ceiling, versions, progress.AllowMajorZeroToOne), InstallableVersions(versions))
	}

	from := progress.Current
	if Newer(automatic, from) {
		from = automatic
	}

	// Auto, unlike AutoPatch, does not stop at the current minor: the whole path.
	return plan(v1alpha2.UpdateModeAuto, from, ceiling, versions, progress.AllowMajorZeroToOne), automatic
}

// Plan returns the update path from current to the newest version the steps and the upgrade.from constraints
// reach, through every version on the way; each step is the newest version from which that end is still reached.
// Versions that are not installable, newer than ceiling when it is set, or on AutoPatch outside the current minor
// are skipped. An unparsable current or ceiling yields no plan.
func Plan(mode v1alpha2.UpdateMode, current, ceiling string, versions []Version) []string {
	return plan(mode, current, ceiling, versions, false)
}

// plan finds the update path using the package's compatibility policy.
func plan(mode v1alpha2.UpdateMode, current, ceiling string, versions []Version, allowMajorZeroToOne bool) []string {
	from, err := semver.NewVersion(current)
	if err != nil {
		return nil
	}

	var limit *semver.Version
	if ceiling != "" {
		if limit, err = semver.NewVersion(ceiling); err != nil {
			return nil
		}
	}

	// The current version is the first node, the newer candidates follow it oldest first.
	nodes := []candidate{{version: from, rules: versionRules(from, versions)}}
	for _, v := range versions {
		if !v.Installable {
			continue
		}

		version, err := semver.NewVersion(v.Version)
		if err != nil || !version.GreaterThan(from) {
			continue
		}

		if limit != nil && version.GreaterThan(limit) {
			continue
		}

		if mode == v1alpha2.UpdateModeAutoPatch && (version.Major() != from.Major() || version.Minor() != from.Minor()) {
			continue
		}

		nodes = append(nodes, candidate{version: version, rules: v.Rules})
	}

	slices.SortFunc(nodes[1:], func(a, b candidate) int {
		return a.version.Compare(b.version)
	})

	// end[i] is the newest node reached from node i, next[i] the newest step from it towards end[i], -1 for none. A
	// step only goes up, so the search ends; each node is searched once, and only when a step reaches it.
	end := make([]int, len(nodes))
	next := make([]int, len(nodes))
	searched := make([]bool, len(nodes))

	var search func(i int)
	search = func(i int) {
		searched[i] = true
		end[i], next[i] = i, -1

		for j := len(nodes) - 1; j > i && end[i] < len(nodes)-1; j-- {
			// A searched node that reaches no further cannot move the end.
			if searched[j] && end[j] <= end[i] {
				continue
			}

			if !canStep(nodes[i], nodes[j], allowMajorZeroToOne) {
				continue
			}

			if !searched[j] {
				search(j)
			}

			if end[j] > end[i] {
				end[i], next[i] = end[j], j
			}
		}
	}

	search(0)

	var plan []string
	for i := next[0]; i >= 0; i = next[i] {
		plan = append(plan, nodes[i].version.Original())
	}

	return plan
}

// AutoVersion returns the version the automatic update moves the package to: the previous automatic version until
// the current version reaches it, while it is still installable; the current version while holding; otherwise the
// first step of the plan. So every step installs and gets ready before the next one is chosen. It never falls below
// the current version.
func AutoVersion(progress Progress, plan []string, installable map[string]bool) string {
	// The engine may have activated it already while the status still shows the previous step.
	if Newer(progress.Automatic, progress.Current) && installable[progress.Automatic] {
		return progress.Automatic
	}

	if progress.Holding || len(plan) == 0 || !Newer(plan[0], progress.Current) {
		return progress.Current
	}

	return plan[0]
}

// InstallableVersions returns the versions that may be installed.
func InstallableVersions(versions []Version) map[string]bool {
	installable := make(map[string]bool, len(versions))
	for _, v := range versions {
		if v.Installable {
			installable[v.Version] = true
		}
	}

	return installable
}

// Newer reports whether version is greater than current; unparsable versions are not.
func Newer(version, current string) bool {
	v, err := semver.NewVersion(version)
	if err != nil {
		return false
	}

	c, err := semver.NewVersion(current)
	if err != nil {
		return false
	}

	return v.GreaterThan(c)
}

// canStep reports whether the plan may go from one version straight to a newer one: the upgrade.from of the newer
// version decides when it sets one, the step of the version left otherwise.
func canStep(from, to candidate, allowMajorZeroToOne bool) bool {
	if allowMajorZeroToOne {
		return from.rules.IsModuleCompatibleWith(from.version.Original(), to.version.Original(), to.rules)
	}

	return from.rules.IsCompatibleWith(from.version.Original(), to.version.Original(), to.rules)
}

// versionRules returns the compatibility rules of version; nil, the defaults, when it is gone.
func versionRules(version *semver.Version, versions []Version) *v1alpha1.PackageVersionCompatibilityRules {
	for _, v := range versions {
		if parsed, err := semver.NewVersion(v.Version); err == nil && parsed.Equal(version) {
			return v.Rules
		}
	}

	return nil
}
