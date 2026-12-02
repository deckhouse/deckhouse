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

package featuregates

import (
	"slices"
	"strconv"
	"strings"
)

// KubernetesVersion represents a major.minor Kubernetes version string (e.g. "1.35").
type KubernetesVersion string

// Normalize trims whitespace, strips an optional leading "v"/"V", and keeps only "major.minor".
func (v KubernetesVersion) Normalize() KubernetesVersion {
	return KubernetesVersion(normalizeRaw(string(v)))
}

// IsGreaterThan reports whether v is strictly greater than other by major.minor numeric comparison.
func (v KubernetesVersion) IsGreaterThan(other KubernetesVersion) bool {
	major1, minor1, _, ok1 := parseMajorMinor(string(v))
	major2, minor2, _, ok2 := parseMajorMinor(string(other))
	if !ok1 || !ok2 {
		return false
	}

	return isGreater(major1, minor1, major2, minor2)
}

// Available lists sorted feature gates supported by each control plane component and kubelet.
type Available struct {
	APIServer             []string `json:"apiserver,omitempty" yaml:"apiserver,omitempty"`
	KubeControllerManager []string `json:"kubeControllerManager,omitempty" yaml:"kubeControllerManager,omitempty"`
	KubeScheduler         []string `json:"kubeScheduler,omitempty" yaml:"kubeScheduler,omitempty"`
	Kubelet               []string `json:"kubelet,omitempty" yaml:"kubelet,omitempty"`
}

// Status describes available, currently deprecated, forbidden, and future-deprecated feature gates
// for a Kubernetes version.
type Status struct {
	Available                  Available         `json:"available" yaml:"available"`
	Deprecated                 []string          `json:"deprecated,omitempty" yaml:"deprecated,omitempty"`
	Forbidden                  []string          `json:"forbidden,omitempty" yaml:"forbidden,omitempty"`
	DeprecatedInFutureVersions map[string]string `json:"deprecatedInFutureVersions,omitempty" yaml:"deprecatedInFutureVersions,omitempty"`
}

// IsDeprecatedInFutureVersions reports whether featureName is marked deprecated in any version
// strictly greater than currentVersion in ByVersion, returning the earliest such version.
func IsDeprecatedInFutureVersions(currentVersion KubernetesVersion, featureName string) (bool, KubernetesVersion) {
	curMajor, curMinor, _, ok := parseMajorMinor(string(currentVersion))
	if !ok {
		return false, ""
	}

	var (
		earliest      KubernetesVersion
		earliestMajor int
		earliestMinor int
	)
	for version, features := range ByVersion {
		if !features.IsDeprecated(featureName) {
			continue
		}
		major, minor, norm, ok := parseMajorMinor(version)
		if !ok || !isGreater(major, minor, curMajor, curMinor) {
			continue
		}
		if earliest == "" || isGreater(earliestMajor, earliestMinor, major, minor) {
			earliest = KubernetesVersion(norm)
			earliestMajor = major
			earliestMinor = minor
		}
	}

	return earliest != "", earliest
}

// StatusForVersion builds a sorted feature gates catalog from ByVersion for the given
// Kubernetes version (e.g. "1.35" or "v1.35.2"). Returns nil if the version is invalid or unknown.
func StatusForVersion(version string) *Status {
	_, _, normalized, ok := parseMajorMinor(version)
	if !ok {
		return nil
	}

	currentFeatures, ok := ByVersion[normalized]
	if !ok {
		return nil
	}

	available := Available{
		APIServer:             filterAvailable(&currentFeatures, currentFeatures.APIServer),
		KubeControllerManager: filterAvailable(&currentFeatures, currentFeatures.KubeControllerManager),
		KubeScheduler:         filterAvailable(&currentFeatures, currentFeatures.KubeScheduler),
		Kubelet:               filterAvailable(&currentFeatures, currentFeatures.Kubelet),
	}

	var futureDeprecated map[string]string
	currentVer := KubernetesVersion(normalized)
	for _, list := range [][]string{
		available.APIServer,
		available.KubeControllerManager,
		available.KubeScheduler,
		available.Kubelet,
	} {
		for _, gate := range list {
			if _, recorded := futureDeprecated[gate]; recorded {
				continue
			}
			if ok, depVer := IsDeprecatedInFutureVersions(currentVer, gate); ok {
				if futureDeprecated == nil {
					futureDeprecated = make(map[string]string)
				}
				futureDeprecated[gate] = string(depVer)
			}
		}
	}

	return &Status{
		Available:                  available,
		Deprecated:                 sortedClone(currentFeatures.Deprecated),
		Forbidden:                  sortedClone(currentFeatures.Forbidden),
		DeprecatedInFutureVersions: futureDeprecated,
	}
}

func filterAvailable(cf *ComponentFeatures, gates []string) []string {
	var res []string
	for _, gate := range gates {
		if cf.IsForbidden(gate) || cf.IsDeprecated(gate) {
			continue
		}
		res = append(res, gate)
	}
	slices.Sort(res)
	return res
}

func sortedClone(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	cp := slices.Clone(items)
	slices.Sort(cp)
	return cp
}

func normalizeRaw(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "v") || strings.HasPrefix(s, "V") {
		s = s[1:]
	}
	if dot1 := strings.IndexByte(s, '.'); dot1 >= 0 {
		if dot2 := strings.IndexByte(s[dot1+1:], '.'); dot2 >= 0 {
			return s[:dot1+1+dot2]
		}
	}
	return s
}

func parseMajorMinor(s string) (int, int, string, bool) {
	normalized := normalizeRaw(s)
	majorStr, minorStr, found := strings.Cut(normalized, ".")
	if !found {
		return 0, 0, "", false
	}

	major, err := strconv.Atoi(majorStr)
	if err != nil {
		return 0, 0, "", false
	}

	minor, err := strconv.Atoi(minorStr)
	if err != nil {
		return 0, 0, "", false
	}

	return major, minor, normalized, true
}

func isGreater(major1, minor1, major2, minor2 int) bool {
	return major1 > major2 || (major1 == major2 && minor1 > minor2)
}
