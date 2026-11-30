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

package dexauthenticator

import (
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
)

// fakeScopeDiscovery serves the resources of group versions ("v1" for the core group), or fails:
// all of it with err; the group versions in stale come in an ErrGroupDiscoveryFailed, without their
// resources, as client-go gives a version of an aggregated API whose service is down.
type fakeScopeDiscovery struct {
	resources map[string][]metav1.APIResource
	stale     map[string]bool
	err       error
	calls     int
}

func (f *fakeScopeDiscovery) ServerGroupsAndResources() ([]*metav1.APIGroup, []*metav1.APIResourceList, error) {
	f.calls++
	if f.err != nil {
		return nil, nil, f.err
	}
	var lists []*metav1.APIResourceList
	failed := map[schema.GroupVersion]error{}
	for _, groupVersion := range slices.Sorted(maps.Keys(f.resources)) {
		gv, err := schema.ParseGroupVersion(groupVersion)
		if err != nil {
			return nil, nil, err
		}
		if f.stale[groupVersion] {
			failed[gv] = discovery.StaleGroupVersionError{}
			continue
		}
		lists = append(lists, &metav1.APIResourceList{GroupVersion: groupVersion, APIResources: f.resources[groupVersion]})
	}
	if len(failed) > 0 {
		return nil, lists, &discovery.ErrGroupDiscoveryFailed{Groups: failed}
	}
	return nil, lists, nil
}

// testScopeDiscovery is a cluster where deckhouse.io prefers v2 and serves applications in
// v1alpha1 only, as Deckhouse does.
func testScopeDiscovery() *fakeScopeDiscovery {
	return &fakeScopeDiscovery{
		resources: map[string][]metav1.APIResource{
			"v1":                    {{Name: "pods", Namespaced: true}, {Name: "pods/log", Namespaced: true}, {Name: "nodes", Namespaced: false}},
			"deckhouse.io/v2":       {{Name: "projects", Namespaced: false}},
			"deckhouse.io/v1alpha1": {{Name: "applications", Namespaced: true}, {Name: "projects", Namespaced: false}},
			"storage.k8s.io/v1":     {{Name: "storageclasses", Namespaced: false}},
		},
	}
}

// fakeScopes is the scopes of the resources as the test sets them, by group/resource: "cluster",
// "namespaced", "unknown", or "unlisted" (cluster-scoped, as a resource the discovery does not
// list); a resource not set is namespaced.
type fakeScopes map[string]string

func (f fakeScopes) ClusterScoped(group, resource string) (bool, bool, bool) {
	switch f[group+"/"+resource] {
	case "cluster":
		return true, true, false
	case "unknown":
		return false, false, false
	case "unlisted":
		return true, true, true
	default:
		return false, true, false
	}
}

func TestResourceScopes(t *testing.T) {
	t.Parallel()

	scopes := NewResourceScopes(testScopeDiscovery())
	for _, tc := range []struct {
		group, resource   string
		cluster, unlisted bool
	}{
		{"", "nodes", true, false},
		{"", "pods", false, false},
		// Only in a version the group does not prefer.
		{"deckhouse.io", "applications", false, false},
		// The same scope in two versions.
		{"deckhouse.io", "projects", true, false},
		{"storage.k8s.io", "storageclasses", true, false},
		// Not listed: only a ClusterRoleBinding grants them.
		{"deckhouse.io", "foos", true, true},
		{"", "pod", true, true},
		{"example.com", "widgets", true, true},
	} {
		got, known, unlisted := scopes.ClusterScoped(tc.group, tc.resource)
		if got != tc.cluster || !known || unlisted != tc.unlisted {
			t.Errorf("%s/%s: cluster-scoped = %v, %v, unlisted %v; want %v, known, unlisted %v",
				tc.group, tc.resource, got, known, unlisted, tc.cluster, tc.unlisted)
		}
	}
}

// TestResourceScopes_Cache: an answer serves scopeTTL; a resource that changes its scope is seen
// after it; an API server that does not answer keeps the last answer.
func TestResourceScopes_Cache(t *testing.T) {
	t.Parallel()

	d := testScopeDiscovery()
	scopes := NewResourceScopes(d).(*discoveryScopes)
	start := time.Now()
	scopes.now = func() time.Time { return start }

	if cluster, _, _ := scopes.ClusterScoped("deckhouse.io", "projects"); !cluster {
		t.Fatal("projects is cluster-scoped")
	}
	scopes.ClusterScoped("deckhouse.io", "applications")
	scopes.ClusterScoped("", "pods")
	if d.calls != 1 {
		t.Errorf("%d calls within the TTL, want 1", d.calls)
	}

	// The CRD of projects is made again, namespaced.
	d.resources["deckhouse.io/v2"] = []metav1.APIResource{{Name: "projects", Namespaced: true}}
	d.resources["deckhouse.io/v1alpha1"] = []metav1.APIResource{{Name: "applications", Namespaced: true}, {Name: "projects", Namespaced: true}}
	scopes.now = func() time.Time { return start.Add(scopeTTL) }
	if cluster, _, _ := scopes.ClusterScoped("deckhouse.io", "projects"); cluster {
		t.Error("a resource that became namespaced is still cluster-scoped")
	}

	// The API server does not answer: the last answer stands.
	d.err = errors.New("connection refused")
	scopes.now = func() time.Time { return start.Add(2 * scopeTTL) }
	if cluster, known, _ := scopes.ClusterScoped("deckhouse.io", "projects"); cluster || !known {
		t.Error("an API server that does not answer lost the last answer")
	}
}

// TestResourceScopes_Unknown: a resource that no answered version lists, in a group with a version
// the discovery did not answer for, is unknown without an earlier answer, and keeps the earlier
// answer with one. A resource that an answered version lists is known whatever the other versions.
func TestResourceScopes_Unknown(t *testing.T) {
	t.Parallel()

	t.Run("the group is partly stale at the start", func(t *testing.T) {
		t.Parallel()
		d := testScopeDiscovery()
		d.stale = map[string]bool{"deckhouse.io/v1alpha1": true}
		scopes := NewResourceScopes(d)
		if _, known, _ := scopes.ClusterScoped("deckhouse.io", "applications"); known {
			t.Error("a resource only in the stale version, without a cache: known")
		}
		if cluster, known, _ := scopes.ClusterScoped("deckhouse.io", "projects"); !cluster || !known {
			t.Error("a resource in an answered version of the group is not answered")
		}
		if cluster, known, _ := scopes.ClusterScoped("", "nodes"); !cluster || !known {
			t.Error("another group is not answered as usual")
		}
		if _, _, unlisted := scopes.ClusterScoped("deckhouse.io", "foos"); unlisted {
			t.Error("a resource of a group the discovery does not answer for in full: unlisted")
		}
	})

	t.Run("the group becomes partly stale", func(t *testing.T) {
		t.Parallel()
		d := testScopeDiscovery()
		scopes := NewResourceScopes(d).(*discoveryScopes)
		start := time.Now()
		scopes.now = func() time.Time { return start }
		scopes.ClusterScoped("deckhouse.io", "applications")

		d.stale = map[string]bool{"deckhouse.io/v1alpha1": true}
		scopes.now = func() time.Time { return start.Add(scopeTTL) }
		if cluster, known, _ := scopes.ClusterScoped("deckhouse.io", "applications"); cluster || !known {
			t.Errorf("a resource only in the stale version, with a cache: %v, %v; want the last answer", cluster, known)
		}
	})

	t.Run("no discovery at the start", func(t *testing.T) {
		t.Parallel()
		scopes := NewResourceScopes(&fakeScopeDiscovery{err: errors.New("connection refused")})
		if _, known, _ := scopes.ClusterScoped("deckhouse.io", "applications"); known {
			t.Error("no discovery, without a cache: known")
		}
	})

	t.Run("the versions disagree", func(t *testing.T) {
		t.Parallel()
		d := testScopeDiscovery()
		d.resources["deckhouse.io/v2"] = []metav1.APIResource{{Name: "projects", Namespaced: true}}
		scopes := NewResourceScopes(d)
		if _, known, _ := scopes.ClusterScoped("deckhouse.io", "projects"); known {
			t.Error("versions that disagree, without a cache: known")
		}
	})
}

// TestResourceScopes_LastAnswer: the last answer about a resource stands while its group is stale,
// and a resource that stops being listed is cluster-scoped, never namespaced.
func TestResourceScopes_LastAnswer(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		change      func(d *fakeScopeDiscovery)
		wantCluster bool
	}{
		{
			name: "every version of the group is stale",
			change: func(d *fakeScopeDiscovery) {
				d.stale = map[string]bool{"deckhouse.io/v1alpha1": true, "deckhouse.io/v2": true}
			},
			wantCluster: false,
		},
		{
			name: "the group is gone",
			change: func(d *fakeScopeDiscovery) {
				delete(d.resources, "deckhouse.io/v1alpha1")
				delete(d.resources, "deckhouse.io/v2")
			},
			wantCluster: true,
		},
		{
			name:        "the version that served it is gone",
			change:      func(d *fakeScopeDiscovery) { delete(d.resources, "deckhouse.io/v1alpha1") },
			wantCluster: true,
		},
		{
			name: "the resource is in another version with another scope",
			change: func(d *fakeScopeDiscovery) {
				delete(d.resources, "deckhouse.io/v1alpha1")
				d.resources["deckhouse.io/v2"] = []metav1.APIResource{{Name: "applications", Namespaced: false}}
			},
			wantCluster: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			d := testScopeDiscovery()
			scopes := NewResourceScopes(d).(*discoveryScopes)
			start := time.Now()
			scopes.now = func() time.Time { return start }
			if cluster, known, _ := scopes.ClusterScoped("deckhouse.io", "applications"); cluster || !known {
				t.Fatalf("applications: %v, %v", cluster, known)
			}

			tc.change(d)
			scopes.now = func() time.Time { return start.Add(scopeTTL) }
			if cluster, known, _ := scopes.ClusterScoped("deckhouse.io", "applications"); cluster != tc.wantCluster || !known {
				t.Errorf("applications after the change: %v, %v; want %v, known", cluster, known, tc.wantCluster)
			}
		})
	}
}
