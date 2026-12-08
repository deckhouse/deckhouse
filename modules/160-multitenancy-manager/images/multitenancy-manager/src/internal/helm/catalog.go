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
	"time"
)

const (
	// catalogTTL is how long the api versions of the cluster are reused before they are read again.
	catalogTTL = 30 * time.Second
	// catalogMissRefresh is the shortest interval between two reads forced by a kind the catalog does not
	// know: a render of a kind the cluster does not serve, which is skipped, does not read discovery on
	// every project.
	catalogMissRefresh = 5 * time.Second
)

// apiCatalog keeps the api versions the cluster serves, as discoverAPI reads them, for catalogTTL, so that
// a release does not read the whole discovery of the cluster, which it did on every project. A kind it
// does not know makes it read discovery again, at most once in catalogMissRefresh, so that a custom
// resource installed a moment ago is not taken for one the cluster does not serve. It is safe for
// concurrent use.
type apiCatalog struct {
	fetch func() (versions, clusterScoped map[string]struct{}, err error)
	now   func() time.Time

	mu            sync.Mutex
	fetched       time.Time
	versions      map[string]struct{}
	clusterScoped map[string]struct{}
}

func newAPICatalog(fetch func() (map[string]struct{}, map[string]struct{}, error)) *apiCatalog {
	return &apiCatalog{fetch: fetch, now: time.Now}
}

// get returns the api versions and, of them, the cluster-scoped ones, read again when they are older than
// catalogTTL. The maps are shared and must not be changed.
func (a *apiCatalog) get() (map[string]struct{}, map[string]struct{}, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.versions == nil || a.now().Sub(a.fetched) >= catalogTTL {
		if err := a.refresh(); err != nil {
			return nil, nil, err
		}
	}
	return a.versions, a.clusterScoped, nil
}

// has reports whether the cluster serves the api version (apiVersion/Kind). A version it does not know
// makes it read discovery again, unless it did so within catalogMissRefresh.
func (a *apiCatalog) has(version string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.versions[version]; ok {
		return true
	}
	if a.versions != nil && a.now().Sub(a.fetched) < catalogMissRefresh {
		return false
	}
	if err := a.refresh(); err != nil {
		return false
	}
	_, ok := a.versions[version]
	return ok
}

// refresh reads discovery; the caller holds the lock.
func (a *apiCatalog) refresh() error {
	versions, clusterScoped, err := a.fetch()
	if err != nil {
		return err
	}
	a.versions, a.clusterScoped, a.fetched = versions, clusterScoped, a.now()
	return nil
}
