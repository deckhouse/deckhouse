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

// Package k8sversions exposes the Kubernetes versions shipped in the Candi version map.
package k8sversions

import (
	_ "embed"
	"fmt"
	"slices"
	"sync"

	"golang.org/x/mod/semver"
	"gopkg.in/yaml.v3"
)

//go:embed versions_generated.yml
var versionMap []byte

// Status is the support status declared in the Candi version map.
type Status string

const (
	StatusAvailable Status = "available"
	StatusEndOfLife Status = "end-of-life"
	StatusPreview   Status = "preview"
)

// Version describes a shipped Kubernetes minor and its full patch version.
type Version struct {
	MajorMinor string
	Full       string
	Status     Status
	Default    bool
}

type kubernetesVersions struct {
	versions       []Version
	defaultVersion Version
}

// Default returns the version selected by Automatic.
func Default() Version { return shipped().defaultVersion }

// Oldest returns the oldest shipped version, even if it is EOL.
func Oldest() Version { return shipped().versions[0] }

// Newest returns the newest shipped version, regardless of its status.
func Newest() Version {
	versions := shipped().versions
	return versions[len(versions)-1]
}

// All lists all shipped versions in ascending order.
func All() []Version { return slices.Clone(shipped().versions) }

// Available lists versions marked available, not the set of allowed user pins.
func Available() []Version { return shipped().byStatus(StatusAvailable) }

// EndOfLife lists shipped versions marked end-of-life.
func EndOfLife() []Version { return shipped().byStatus(StatusEndOfLife) }

// Preview lists shipped versions marked preview.
func Preview() []Version { return shipped().byStatus(StatusPreview) }

func (k kubernetesVersions) byStatus(status Status) []Version {
	var matches []Version
	for _, v := range k.versions {
		if v.Status == status {
			matches = append(matches, v)
		}
	}
	return matches
}

var shipped = sync.OnceValue(func() kubernetesVersions {
	versions, err := parseKubernetesVersions(versionMap)
	if err != nil {
		panic(fmt.Errorf("k8sversions: versions_generated.yml: %w", err))
	}
	return versions
})

func parseKubernetesVersions(raw []byte) (kubernetesVersions, error) {
	var m struct {
		K8s map[string]struct {
			Default bool   `yaml:"default"`
			Status  Status `yaml:"status"`
			Patch   *int   `yaml:"patch"`
		} `yaml:"k8s"`
	}
	var result kubernetesVersions
	if err := yaml.Unmarshal(raw, &m); err != nil {
		return result, err
	}
	for minor, entry := range m.K8s {
		if semver.MajorMinor("v"+minor) != "v"+minor {
			return result, fmt.Errorf("invalid Kubernetes minor %q", minor)
		}
		if entry.Patch == nil || *entry.Patch < 0 {
			return result, fmt.Errorf("missing or invalid patch for Kubernetes %s", minor)
		}
		v := Version{
			MajorMinor: minor,
			Full:       fmt.Sprintf("%s.%d", minor, *entry.Patch),
			Status:     entry.Status,
			Default:    entry.Default,
		}
		result.versions = append(result.versions, v)
		if v.Default {
			if result.defaultVersion.Default {
				return result, fmt.Errorf("multiple default Kubernetes versions")
			}
			result.defaultVersion = v
		}
	}
	if !result.defaultVersion.Default {
		return result, fmt.Errorf("missing default Kubernetes version")
	}

	slices.SortFunc(result.versions, func(a, b Version) int {
		return semver.Compare("v"+a.MajorMinor, "v"+b.MajorMinor)
	})
	return result, nil
}
