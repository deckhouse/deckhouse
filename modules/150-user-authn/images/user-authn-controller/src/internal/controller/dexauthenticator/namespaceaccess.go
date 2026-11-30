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
	"fmt"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	// NamespaceAccessGroupVersion and namespaceAccessResource are the API of permission-browser
	// (user-authz, BE and EE with multitenancy) the instances check requiredAccess with.
	NamespaceAccessGroupVersion = "authorization.deckhouse.io/v1alpha1"
	namespaceAccessResource     = "namespaceaccessreviews"

	// namespaceAccessTTL is how long an answer of the discovery is used: the table reconciler
	// asks on every pass.
	namespaceAccessTTL = 30 * time.Second
	// namespaceAccessRecheck is when the tables are built again while an object asks for
	// requiredAccess: the API of permission-browser comes and goes with a setting of
	// user-authz, and no object of the cluster tells the reconciler.
	namespaceAccessRecheck = time.Minute
)

// NamespaceAccessAPI tells whether the cluster has the API requiredAccess is checked with.
type NamespaceAccessAPI interface {
	// Available reports whether the API is served. known is false when the API server could not
	// tell: the group is registered and does not answer, as an aggregated API does while its pods
	// restart.
	Available() (available, known bool)
}

// GroupVersionResources is the part of a discovery client the check needs.
type GroupVersionResources interface {
	ServerResourcesForGroupVersion(groupVersion string) (*metav1.APIResourceList, error)
}

// discoveryNamespaceAccess asks the discovery of the API server, and keeps a known answer for
// namespaceAccessTTL.
type discoveryNamespaceAccess struct {
	discovery GroupVersionResources
	now       func() time.Time

	mu        sync.Mutex
	available bool
	known     bool
	at        time.Time
}

// NewNamespaceAccessAPI returns the check of the API of permission-browser through discovery.
// Discovery is open to every authenticated client: no right is needed.
func NewNamespaceAccessAPI(discovery GroupVersionResources) NamespaceAccessAPI {
	return &discoveryNamespaceAccess{discovery: discovery, now: time.Now}
}

func (d *discoveryNamespaceAccess) Available() (bool, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.known && d.now().Sub(d.at) < namespaceAccessTTL {
		return d.available, true
	}
	available, err := d.ask()
	if err != nil {
		// An aggregated API whose pods do not answer is not an API that is gone: the last known
		// answer stands, and with none the caller cannot tell.
		return d.available, d.known
	}
	d.available, d.known, d.at = available, true, d.now()
	return available, true
}

func (d *discoveryNamespaceAccess) ask() (bool, error) {
	resources, err := d.discovery.ServerResourcesForGroupVersion(NamespaceAccessGroupVersion)
	if apierrors.IsNotFound(err) {
		// No APIService of the group: CE, or user-authz without multitenancy, or no user-authz.
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("discover %s: %w", NamespaceAccessGroupVersion, err)
	}
	for _, resource := range resources.APIResources {
		if resource.Name == namespaceAccessResource {
			return true, nil
		}
	}
	// A permission-browser of an older version, without the resource.
	return false, nil
}
