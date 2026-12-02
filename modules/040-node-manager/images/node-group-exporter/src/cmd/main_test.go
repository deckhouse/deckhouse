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

package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	authenticationv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func TestHTTPHandlerAuthentication(t *testing.T) {
	client := fake.NewClientset()
	client.PrependReactor("create", "tokenreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		review := action.(k8stesting.CreateAction).GetObject().(*authenticationv1.TokenReview).DeepCopy()
		review.Status.Authenticated = true
		review.Status.User.Username = "prometheus"

		return true, review, nil
	})

	var accessReview *authorizationv1.SubjectAccessReview

	client.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		accessReview = action.(k8stesting.CreateAction).GetObject().(*authorizationv1.SubjectAccessReview).DeepCopy()
		accessReview.Status.Allowed = true

		return true, accessReview, nil
	})

	handler, err := newHTTPHandler(client)
	if err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{"/health", "/healthz"} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))

		if response.Code != http.StatusOK {
			t.Fatalf("%s without a token: status %d", path, response.Code)
		}
	}

	if accessReview != nil {
		t.Fatal("a health endpoint triggered a SubjectAccessReview")
	}

	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil)
	request.Header.Set("Authorization", "Bearer dh-test-secret-0123456789abcdef")

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("metrics with a token: status %d", response.Code)
	}

	if accessReview == nil {
		t.Fatal("metrics did not trigger a SubjectAccessReview")
	}

	want := &authorizationv1.ResourceAttributes{
		Namespace:   "d8-cloud-instance-manager",
		Verb:        "get",
		Group:       "apps",
		Version:     "v1",
		Resource:    "deployments",
		Subresource: "prometheus-metrics",
		Name:        "node-group-exporter",
	}
	if *accessReview.Spec.ResourceAttributes != *want {
		t.Fatalf("resource attributes = %+v, want %+v", *accessReview.Spec.ResourceAttributes, *want)
	}
}
