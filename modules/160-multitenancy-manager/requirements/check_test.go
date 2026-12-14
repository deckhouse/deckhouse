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
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/go_lib/dependency/requirements"
	"github.com/deckhouse/deckhouse/go_lib/set"
)

// getter reads what the module recorded, the same way the release check reads it in a cluster.
type getter struct{}

func (getter) Get(key string) (any, bool) { return requirements.GetValue(key) }

// The cases share the store of the package, so they run one after another.
func TestCheck(t *testing.T) {
	// The case the check exists for: the release that adopts the namespaces must not install while
	// a process that creates and deletes namespaces by itself still manages some of them.
	t.Run("namespaces of Argo CD, Pulumi and CI outside projects", func(t *testing.T) {
		requirements.RemoveValue(NamespacesToBeAdoptedKey)
		requirements.SaveValue(NamespacesToBeAdoptedKey, []string{"argocd", "billing-dev-4f2a9c1", "review-1234"})

		ok, err := check("false", getter{})
		require.Error(t, err)
		assert.False(t, ok)
		assert.Contains(t, err.Error(), "3 namespaces belong to no project: argocd, billing-dev-4f2a9c1, review-1234;")
		assert.Contains(t, err.Error(), "either disable the multitenancy-manager module if the cluster does not use projects (check with d8 k get projects; the default and deckhouse projects do not count)")
		assert.Contains(t, err.Error(), "or change these tools to manage Project objects and only then add the projects.deckhouse.io/adopt annotation to the namespaces, not both;")
		assert.Contains(t, err.Error(), "the D8NamespaceToBeAdopted alert shows how to list the namespaces")
	})

	t.Run("a single namespace outside projects", func(t *testing.T) {
		requirements.RemoveValue(NamespacesToBeAdoptedKey)
		requirements.SaveValue(NamespacesToBeAdoptedKey, []string{"argocd"})

		ok, err := check("false", getter{})
		require.Error(t, err)
		assert.False(t, ok)
		assert.Contains(t, err.Error(), "namespace argocd belongs to no project; this release turns it into a project,")
		assert.Contains(t, err.Error(), "annotation to the namespace, not both;")
	})

	t.Run("more namespaces than the refusal names", func(t *testing.T) {
		names := make([]string, 0, 25)
		for i := range 25 {
			names = append(names, fmt.Sprintf("review-%02d", i))
		}
		requirements.RemoveValue(NamespacesToBeAdoptedKey)
		requirements.SaveValue(NamespacesToBeAdoptedKey, names)

		ok, err := check("false", getter{})
		require.Error(t, err)
		assert.False(t, ok)
		assert.Contains(t, err.Error(), "25 namespaces belong to no project: review-00, review-01, review-02, review-03, review-04, review-05, review-06, review-07, review-08, review-09 and 15 more;")
		assert.NotContains(t, err.Error(), "review-10")
	})

	// Every namespace is a project, a system one or adopted already: nothing changes on update.
	t.Run("no namespace outside projects", func(t *testing.T) {
		requirements.RemoveValue(NamespacesToBeAdoptedKey)
		requirements.SaveValue(NamespacesToBeAdoptedKey, []string{})

		ok, err := check("false", getter{})
		require.NoError(t, err)
		assert.True(t, ok)
	})

	t.Run("a release that allows namespaces outside projects", func(t *testing.T) {
		requirements.RemoveValue(NamespacesToBeAdoptedKey)
		requirements.SaveValue(NamespacesToBeAdoptedKey, []string{"argocd"})

		ok, err := check("true", getter{})
		require.NoError(t, err)
		assert.True(t, ok)
	})

	// A cluster with no recorded value has not run the hook since Deckhouse started, or runs a version
	// that no longer records it; stranding it on missing information is worse than letting it through.
	t.Run("a cluster that has recorded nothing", func(t *testing.T) {
		requirements.RemoveValue(NamespacesToBeAdoptedKey)

		ok, err := check("false", getter{})
		require.NoError(t, err)
		assert.True(t, ok)
	})

	t.Run("a value of an unknown form", func(t *testing.T) {
		requirements.RemoveValue(NamespacesToBeAdoptedKey)
		requirements.SaveValue(NamespacesToBeAdoptedKey, "argocd")

		ok, err := check("false", getter{})
		require.NoError(t, err)
		assert.True(t, ok)
	})

	t.Run("an unparsable requirement value", func(t *testing.T) {
		requirements.RemoveValue(NamespacesToBeAdoptedKey)
		requirements.SaveValue(NamespacesToBeAdoptedKey, []string{"argocd"})

		ok, err := check("maybe", getter{})
		require.Error(t, err)
		assert.False(t, ok)
	})
}

// TestCheckRequirement goes through the entry point of the release controller, which skips the checks
// of a disabled module. A cluster that disables the module, as the alert suggests, updates even if the
// value recorded while the module was enabled is still in memory.
func TestCheckRequirement(t *testing.T) {
	requirements.RemoveValue(NamespacesToBeAdoptedKey)
	requirements.SaveValue(NamespacesToBeAdoptedKey, []string{"argocd"})
	t.Cleanup(func() { requirements.RemoveValue(NamespacesToBeAdoptedKey) })

	t.Run("the module is enabled", func(t *testing.T) {
		ok, err := requirements.CheckRequirement(NamespacesToBeAdoptedKey, "false", set.New("deckhouse", "multitenancy-manager"))
		require.Error(t, err)
		assert.False(t, ok)
	})

	t.Run("the module is disabled", func(t *testing.T) {
		ok, err := requirements.CheckRequirement(NamespacesToBeAdoptedKey, "false", set.New("deckhouse"))
		require.NoError(t, err)
		assert.True(t, ok)
	})
}
