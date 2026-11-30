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
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// fakeDiscovery answers the discovery of the group version with resources, or with err.
type fakeDiscovery struct {
	resources []string
	err       error
	calls     int
}

func (f *fakeDiscovery) ServerResourcesForGroupVersion(groupVersion string) (*metav1.APIResourceList, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	list := &metav1.APIResourceList{GroupVersion: groupVersion}
	for _, name := range f.resources {
		list.APIResources = append(list.APIResources, metav1.APIResource{Name: name})
	}
	return list, nil
}

// fakeNamespaceAccess is the API of permission-browser as the test sets it.
type fakeNamespaceAccess struct{ available, known bool }

func (f fakeNamespaceAccess) Available() (bool, bool) { return f.available, f.known }

func TestNamespaceAccessAPI(t *testing.T) {
	t.Parallel()

	notFound := apierrors.NewNotFound(schema.GroupResource{Group: "authorization.deckhouse.io"}, "v1alpha1")
	unavailable := apierrors.NewServiceUnavailable("the APIService is not available")

	tests := []struct {
		name      string
		discovery *fakeDiscovery
		available bool
		known     bool
	}{
		{"served", &fakeDiscovery{resources: []string{"bulksubjectaccessreviews", "namespaceaccessreviews", "namespaceaccessreviews/nonself"}}, true, true},
		{"an older permission-browser", &fakeDiscovery{resources: []string{"bulksubjectaccessreviews"}}, false, true},
		{"no APIService", &fakeDiscovery{err: notFound}, false, true},
		{"an APIService that does not answer", &fakeDiscovery{err: unavailable}, false, false},
		{"an error of the connection", &fakeDiscovery{err: errors.New("connection refused")}, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			available, known := NewNamespaceAccessAPI(tt.discovery).Available()
			if available != tt.available || known != tt.known {
				t.Errorf("Available() = %v, %v; want %v, %v", available, known, tt.available, tt.known)
			}
		})
	}
}

// TestNamespaceAccessAPI_KeepsTheLastAnswer: a known answer is used for namespaceAccessTTL, and an
// API that stops answering keeps the answer it gave last.
func TestNamespaceAccessAPI_KeepsTheLastAnswer(t *testing.T) {
	t.Parallel()

	discovery := &fakeDiscovery{resources: []string{"namespaceaccessreviews"}}
	check := NewNamespaceAccessAPI(discovery).(*discoveryNamespaceAccess)
	start := time.Now()
	check.now = func() time.Time { return start }

	if available, known := check.Available(); !available || !known {
		t.Fatalf("first answer: %v, %v", available, known)
	}
	check.Available()
	if discovery.calls != 1 {
		t.Errorf("%d calls within the TTL, want 1", discovery.calls)
	}

	// The pods of permission-browser restart: the APIService does not answer.
	discovery.err = apierrors.NewServiceUnavailable("the APIService is not available")
	check.now = func() time.Time { return start.Add(namespaceAccessTTL) }
	if available, known := check.Available(); !available || !known || discovery.calls != 2 {
		t.Errorf("an API that does not answer: %v, %v after %d calls; want the last answer", available, known, discovery.calls)
	}

	// The APIService is gone.
	discovery.err = apierrors.NewNotFound(schema.GroupResource{Group: "authorization.deckhouse.io"}, "v1alpha1")
	if available, known := check.Available(); available || !known {
		t.Errorf("an API that is gone: %v, %v", available, known)
	}
}
