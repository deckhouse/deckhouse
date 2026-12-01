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

// Package fixture holds what every providertest mechanism shares: where a provider module is, the
// data a provider test renders it with, and the helpers that edit that data.
//
// It knows nothing about CAPI, MCM or the legacy renderers, so each of those packages can depend on
// it and none of them on another.
package fixture

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// The fixed inputs every rendered comparison uses. They are exported because a provider's own
// edge-case tests assert on values derived from them: openstack renders the cluster UUID into its
// tags, and the zone into its availability zone.
const (
	ClusterUUID = "aa11bb22-cc33-dd44-ee55-ff6677889900"
	PodSubnet   = "10.111.0.0/16"
	NodeGroup   = "worker"
	Zone        = "zone-a"
)

// Module is a provider module on disk.
type Module struct {
	// Provider is the provider's cloud type: the key in the cloud-provider Secret, and the name its
	// tests report under.
	Provider string
	// Dir is the module root. It defaults to "..", where a provider's template_tests package sees it.
	Dir string
}

// Path joins parts onto the module root.
func (m Module) Path(parts ...string) string {
	dir := m.Dir
	if dir == "" {
		dir = ".."
	}
	return filepath.Join(append([]string{dir}, parts...)...)
}

// Exists reports whether a file of the module is there.
func (m Module) Exists(parts ...string) bool {
	_, err := os.Stat(m.Path(parts...))
	return err == nil
}

// Read reads a file the module must ship and fails the test when it does not.
func (m Module) Read(t *testing.T, parts ...string) []byte {
	t.Helper()

	data, err := os.ReadFile(m.Path(parts...))
	require.NoError(t, err, "%s must ship %s", m.Provider, filepath.Join(parts...))
	return data
}

// TryRead reads a file the module may ship. The second result is false when it is not there.
func (m Module) TryRead(t *testing.T, parts ...string) ([]byte, bool) {
	t.Helper()

	data, err := os.ReadFile(m.Path(parts...))
	if os.IsNotExist(err) {
		return nil, false
	}
	require.NoError(t, err)
	return data, true
}

// Data is what a provider renders its templates with.
type Data struct {
	// ProviderConfig is the provider's subtree of the d8-node-manager-cloud-provider Secret.
	ProviderConfig map[string]any
	// InstanceClass is a representative InstanceClass spec: every field the provider's template
	// reads, set to a value a user could really write.
	InstanceClass map[string]any
}
