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

package cache

import (
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/mod/semver"
)

// EmbeddedVersions are the minor versions of Deckhouse (v1.NN) whose
// documentation of an embedded module the public site keeps in its bucket.
// They come from the history file the site copies from the bucket into a
// ConfigMap, {"latest": [modules], "v1.NN": [modules]}. The file is mounted
// with subPath and stays the same for the life of the pod: a change of the
// ConfigMap restarts the pod (pod-reloader.deckhouse.io/auto watches the
// ConfigMaps of its volumes). So it is read once it is read well; a failed
// read is tried again on the next request.
type EmbeddedVersions struct {
	path string

	mu      sync.Mutex
	history *embeddedHistory
}

// embeddedHistory is the history file by module.
type embeddedHistory struct {
	// byModule are the versions of a module, the newest first.
	byModule map[string][]string
	// newest is the newest version of the file, of any module.
	newest string
}

// NewEmbeddedVersions lists the versions from the history file at path.
func NewEmbeddedVersions(path string) *EmbeddedVersions {
	return &EmbeddedVersions{path: path}
}

func (e *EmbeddedVersions) read() (*embeddedHistory, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.history == nil {
		history, err := readEmbeddedHistory(e.path)
		if err != nil {
			return nil, err
		}
		e.history = history
	}

	return e.history, nil
}

// List returns the versions of the module, the newest first; none for a
// module that was never embedded. The slice is shared: callers must not
// change it.
func (e *EmbeddedVersions) List(module string) ([]string, error) {
	history, err := e.read()
	if err != nil {
		return nil, err
	}

	return history.byModule[module], nil
}

// MostStable returns the version the address of the module without a version
// leads to when the version of the Stable channel of Deckhouse has no such
// module: the most stable of the versions newer than that of the Stable
// channel; empty when there is none. A release channel never has a newer
// version than a less stable one, so it is the oldest of the run of minor
// versions that ends with the newest version of the history: the version
// the module appeared in. The run cannot reach the Stable channel, whose
// version has no such module. A module the newest version does not have is
// one Deckhouse has no longer: its versions are older than that of the
// Stable channel (Rock Solid and before), and the address never leads there.
func (e *EmbeddedVersions) MostStable(module string) (string, error) {
	history, err := e.read()
	if err != nil {
		return "", err
	}

	versions := history.byModule[module]
	if len(versions) == 0 || versions[0] != history.newest {
		return "", nil
	}
	stable := versions[0]
	for _, version := range versions[1:] {
		if embeddedMinor(version) != embeddedMinor(stable)-1 {
			break
		}
		stable = version
	}

	return stable, nil
}

// embeddedMinor is NN of a version of the history, v1.NN.
func embeddedMinor(version string) int {
	minor, _ := strconv.Atoi(strings.TrimPrefix(version, "v1."))

	return minor
}

func readEmbeddedHistory(path string) (*embeddedHistory, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var history map[string][]string
	if err := json.Unmarshal(raw, &history); err != nil {
		return nil, err
	}

	byModule := make(map[string][]string)
	newest := ""
	for version, modules := range history {
		// Minor versions of 1 only, those nginx serves (v1\.[0-9]+): latest
		// is the main branch, served under its own address.
		if !semver.IsValid(version) || semver.Canonical(version) != version+".0" || semver.Major(version) != "v1" {
			continue
		}
		if newest == "" || semver.Compare(version, newest) > 0 {
			newest = version
		}
		for _, module := range modules {
			byModule[module] = append(byModule[module], version)
		}
	}
	for module, versions := range byModule {
		slices.SortFunc(versions, func(a, b string) int { return semver.Compare(b, a) })
		// A module listed twice under one version.
		byModule[module] = slices.Compact(versions)
	}

	return &embeddedHistory{byModule: byModule, newest: newest}, nil
}
