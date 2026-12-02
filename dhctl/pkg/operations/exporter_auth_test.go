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

package operations

import (
	"net/http"
	"net/http/httptest"
	"testing"

	klient "github.com/flant/kube-client/client"
	"github.com/stretchr/testify/require"
	authenticationv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	dhclient "github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/client"
)

func TestConvergeExporterHTTPHandlerAuthentication(t *testing.T) {
	kubeClient := dhclient.NewFakeKubernetesClient()
	clientset := kubeClient.KubeClient.(*klient.Client).Interface.(*fake.Clientset)
	clientset.PrependReactor("create", "tokenreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		review := action.(k8stesting.CreateAction).GetObject().(*authenticationv1.TokenReview).DeepCopy()
		review.Status.Authenticated = true
		review.Status.User.Username = "prometheus"

		return true, review, nil
	})

	var accessReview *authorizationv1.SubjectAccessReview

	clientset.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		accessReview = action.(k8stesting.CreateAction).GetObject().(*authorizationv1.SubjectAccessReview).DeepCopy()
		accessReview.Status.Allowed = true

		return true, accessReview, nil
	})

	exporter := &ConvergeExporter{
		kubeCl:      kubeClient,
		MetricsPath: "/metrics",
	}
	handler, err := exporter.httpHandler()
	require.NoError(t, err)

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/healthz", nil))
	require.Equal(t, http.StatusOK, response.Code)
	require.Nil(t, accessReview)

	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil)
	request.Header.Set("Authorization", "Bearer dh-test-secret-0123456789abcdef")

	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	require.Equal(t, http.StatusOK, response.Code)
	require.NotNil(t, accessReview)
	require.Equal(t, &authorizationv1.ResourceAttributes{
		Namespace:   "d8-system",
		Verb:        "get",
		Group:       "apps",
		Version:     "v1",
		Resource:    "deployments",
		Subresource: "prometheus-metrics",
		Name:        "terraform-state-exporter",
	}, accessReview.Spec.ResourceAttributes)
}
