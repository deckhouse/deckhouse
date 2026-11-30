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
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
)

const (
	// scopeTTL is how long an answer of the discovery is used.
	scopeTTL = 30 * time.Second
	// scopeRecheck is when the tables are built again while an object asks for requiredPermission:
	// a resource that changes its scope (a CRD made again) changes nothing the reconciler watches.
	scopeRecheck = time.Minute
)

// ResourceScopes tells whether a resource is cluster-scoped. The instance reviews the permission on
// such a resource without the namespace of the object, as the API server authorizes the real request
// to it: a RoleBinding in the namespace whose rule names the resource, or a rule with resources
// ["*"], grants nothing on it.
type ResourceScopes interface {
	// ClusterScoped reports whether resource of group is not namespaced, and whether that is known.
	// requiredPermission names no version, so every version the API server serves counts: the
	// resource is looked up in all of them, not only in the preferred one (deckhouse.io prefers v2,
	// and applications is served in v1alpha1 only). A resource that no version of a group the
	// discovery answers in full lists, as one of a group the API server does not serve, is taken as
	// cluster-scoped: reviewed in the namespace of the object, it would be granted by a RoleBinding
	// there whose rule has resources ["*"], and only a ClusterRoleBinding grants it this way. A group
	// with a version the discovery does not answer for, as an aggregated API whose service is down,
	// and versions that list the resource with different scopes keep the last answer about the
	// resource; without one the scope is unknown. unlisted tells that the discovery answers for the
	// group in full now and does not list the resource, as for a typo in the name of the resource.
	ClusterScoped(group, resource string) (cluster, known, unlisted bool)
}

// ScopeDiscovery is the part of a discovery client the scopes need. A group version it does not
// answer for comes in a *discovery.ErrGroupDiscoveryFailed along with the rest.
type ScopeDiscovery interface {
	ServerGroupsAndResources() ([]*metav1.APIGroup, []*metav1.APIResourceList, error)
}

// scopeAnswer is what the discovery tells about a resource.
type scopeAnswer int

const (
	// scopeUnknown: the discovery does not answer for the group of the resource, or its versions
	// disagree.
	scopeUnknown scopeAnswer = iota
	// scopeListed: the resource is listed with its scope.
	scopeListed
	// scopeNotListed: a full answer of the discovery does not list the resource.
	scopeNotListed
)

// resourceScope is how the versions of a group list a resource.
type resourceScope struct {
	namespaced, cluster bool
}

// discoveryScopes asks the discovery of the API server about every group and version and keeps the
// answer for scopeTTL.
type discoveryScopes struct {
	discovery ScopeDiscovery
	now       func() time.Time

	mu sync.Mutex
	at time.Time
	// answered is whether the discovery has answered at all.
	answered bool
	// scopes are the scopes the served versions list a resource with, by group and resource.
	scopes map[schema.GroupResource]resourceScope
	// failing are the groups with a version the discovery did not answer for.
	failing map[string]bool
	// last is the last scope told about a resource, by group and resource: it answers while the
	// discovery of the group does not.
	last map[schema.GroupResource]bool
}

// NewResourceScopes returns the scopes from the discovery of the API server. Discovery is open to
// every authenticated client: no right is needed.
func NewResourceScopes(d ScopeDiscovery) ResourceScopes {
	return &discoveryScopes{
		discovery: d,
		now:       time.Now,
		last:      map[schema.GroupResource]bool{},
	}
}

func (d *discoveryScopes) ClusterScoped(group, resource string) (bool, bool, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()

	key := schema.GroupResource{Group: group, Resource: resource}
	cluster, answer := d.ask(key)
	switch answer {
	case scopeListed:
		d.last[key] = cluster
		return cluster, true, false
	case scopeNotListed:
		d.last[key] = true
		return true, true, true
	default:
		cluster, known := d.last[key]
		return cluster, known, false
	}
}

// ask returns what the discovery tells about the resource now, with whether it is cluster-scoped
// when it is listed.
func (d *discoveryScopes) ask(key schema.GroupResource) (bool, scopeAnswer) {
	d.refresh()
	if !d.answered {
		return false, scopeUnknown
	}
	scope, listed := d.scopes[key]
	switch {
	case listed && scope.namespaced && scope.cluster:
		// Versions that disagree say nothing about the request the API server will authorize.
		return false, scopeUnknown
	case listed:
		return scope.cluster, scopeListed
	case d.failing[key.Group]:
		// The resource may be in the version that did not answer.
		return false, scopeUnknown
	default:
		return false, scopeNotListed
	}
}

// refresh asks the discovery again once scopeTTL is over. An API server that does not answer keeps
// what it told last.
func (d *discoveryScopes) refresh() {
	if d.answered && d.now().Sub(d.at) < scopeTTL {
		return
	}
	_, lists, err := d.discovery.ServerGroupsAndResources()
	failing := map[string]bool{}
	var partial *discovery.ErrGroupDiscoveryFailed
	switch {
	case err == nil:
	case errors.As(err, &partial):
		for gv := range partial.Groups {
			failing[gv.Group] = true
		}
	default:
		return
	}

	scopes := map[schema.GroupResource]resourceScope{}
	for _, list := range lists {
		gv, err := schema.ParseGroupVersion(list.GroupVersion)
		if err != nil {
			// The API server does not send a group version it cannot parse.
			continue
		}
		for _, r := range list.APIResources {
			key := schema.GroupResource{Group: gv.Group, Resource: r.Name}
			scope := scopes[key]
			if r.Namespaced {
				scope.namespaced = true
			} else {
				scope.cluster = true
			}
			scopes[key] = scope
		}
	}
	d.scopes, d.failing, d.at, d.answered = scopes, failing, d.now(), true
}
