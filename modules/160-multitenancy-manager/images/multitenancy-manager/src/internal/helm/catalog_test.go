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

package helm

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeDiscovery serves the given api versions and counts the reads.
type fakeDiscovery struct {
	mu       sync.Mutex
	versions map[string]struct{}
	reads    atomic.Int32
}

func (d *fakeDiscovery) fetch() (map[string]struct{}, map[string]struct{}, error) {
	d.reads.Add(1)
	d.mu.Lock()
	defer d.mu.Unlock()
	versions := make(map[string]struct{}, len(d.versions))
	for v := range d.versions {
		versions[v] = struct{}{}
	}
	return versions, map[string]struct{}{}, nil
}

func (d *fakeDiscovery) serve(version string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.versions[version] = struct{}{}
}

// A release reads discovery once per catalogTTL, not once per project.
func TestAPICatalog_ReusesDiscoveryForItsTTL(t *testing.T) {
	d := &fakeDiscovery{versions: map[string]struct{}{"v1/ConfigMap": {}}}
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	c := newAPICatalog(d.fetch)
	c.now = func() time.Time { return now }

	for range 3 {
		versions, _, err := c.get()
		require.NoError(t, err)
		assert.Contains(t, versions, "v1/ConfigMap")
	}
	assert.EqualValues(t, 1, d.reads.Load())

	now = now.Add(catalogTTL)
	_, _, err := c.get()
	require.NoError(t, err)
	assert.EqualValues(t, 2, d.reads.Load(), "read again once the TTL is over")
}

// A kind the catalog does not know makes it read discovery again, so that a custom resource installed a
// moment ago is served at once; a kind the cluster does not serve does not read discovery on every
// project, only once in catalogMissRefresh.
func TestAPICatalog_ReadsAgainForAnUnknownKind(t *testing.T) {
	d := &fakeDiscovery{versions: map[string]struct{}{"v1/ConfigMap": {}}}
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	c := newAPICatalog(d.fetch)
	c.now = func() time.Time { return now }
	_, _, err := c.get()
	require.NoError(t, err)

	now = now.Add(catalogMissRefresh)
	d.serve("deckhouse.io/v1alpha1/SecurityPolicy")
	assert.True(t, c.has("deckhouse.io/v1alpha1/SecurityPolicy"), "a custom resource installed since is seen")
	assert.EqualValues(t, 2, d.reads.Load())

	assert.False(t, c.has("example.com/v1/Missing"))
	assert.False(t, c.has("example.com/v1/Missing"))
	assert.EqualValues(t, 2, d.reads.Load(), "a kind the cluster does not serve is not read again within catalogMissRefresh")
	assert.True(t, c.has("v1/ConfigMap"))
	assert.EqualValues(t, 2, d.reads.Load())
}

// Parallel releases share the catalog.
func TestAPICatalog_IsSafeForConcurrentUse(t *testing.T) {
	d := &fakeDiscovery{versions: map[string]struct{}{"v1/ConfigMap": {}}}
	c := newAPICatalog(d.fetch)
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 100 {
				_, _, _ = c.get()
				c.has("v1/ConfigMap")
				c.has("example.com/v1/Missing")
			}
		}()
	}
	wg.Wait()
	assert.LessOrEqual(t, d.reads.Load(), int32(2), "one read, and at most one more for the unknown kind")
}
