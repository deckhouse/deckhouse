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
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	authenticationv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	registryimagev1alpha1 "github.com/deckhouse/deckhouse/go_lib/registry/apis/registry.deckhouse.io/v1alpha1"
)

func TestMetricsHandlerRoutesAndAuthorization(t *testing.T) {
	var distributionPath string

	distribution := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		distributionPath = r.URL.Path
		_, _ = io.WriteString(w, "distribution")
	}))
	defer distribution.Close()

	client := fake.NewClientset()
	client.PrependReactor("create", "tokenreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		review := action.(k8stesting.CreateAction).GetObject().(*authenticationv1.TokenReview).DeepCopy()
		review.Status.Authenticated = true
		review.Status.User.Username = review.Spec.Token

		return true, review, nil
	})

	var accessReview *authorizationv1.SubjectAccessReview

	client.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		accessReview = action.(k8stesting.CreateAction).GetObject().(*authorizationv1.SubjectAccessReview).DeepCopy()
		accessReview.Status.Allowed = true

		return true, accessReview, nil
	})

	registry := prometheus.NewRegistry()
	testMetric := prometheus.NewCounter(prometheus.CounterOpts{Name: "syncer_test_total"})
	testMetric.Inc()
	registry.MustRegister(testMetric)

	index := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })

	handler, err := newMetricsHandler(client, registry, index, distribution.URL)
	require.NoError(t, err)

	for _, path := range []string{"/metrics", "/registry/metrics", registryimagev1alpha1.IndexPath} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
		assert.Equal(t, http.StatusUnauthorized, response.Code, path)
	}

	accessReview = nil
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil)
	request.Header.Set("Authorization", "Bearer dh-test-secret-0123456789abcdef")

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	require.Equal(t, http.StatusOK, response.Code)
	assert.Contains(t, response.Body.String(), "syncer_test_total 1")
	require.NotNil(t, accessReview)
	assert.Equal(t, &authorizationv1.ResourceAttributes{
		Namespace:   "d8-system",
		Verb:        "get",
		Group:       "apps",
		Version:     "v1",
		Resource:    "statefulsets",
		Subresource: "prometheus-metrics",
		Name:        "registry-storage",
	}, accessReview.Spec.ResourceAttributes)

	accessReview = nil
	request = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/registry/metrics", nil)
	request.Header.Set("Authorization", "Bearer dh-test-secret-0123456789abcde0")

	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	require.Equal(t, http.StatusOK, response.Code)
	assert.Equal(t, "distribution", response.Body.String())
	assert.Equal(t, "/metrics", distributionPath)
	require.NotNil(t, accessReview)
	assert.Equal(t, "statefulsets", accessReview.Spec.ResourceAttributes.Resource)
	assert.Equal(t, "prometheus-metrics", accessReview.Spec.ResourceAttributes.Subresource)
	assert.Equal(t, "registry-storage", accessReview.Spec.ResourceAttributes.Name)

	accessReview = nil
	request = httptest.NewRequestWithContext(t.Context(), http.MethodGet, registryimagev1alpha1.IndexPath, nil)
	request.Header.Set("Authorization", "Bearer dh-test-secret-0123456789abcde1")

	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	require.Equal(t, http.StatusNoContent, response.Code)
	require.NotNil(t, accessReview)
	assert.Equal(t, "images", accessReview.Spec.ResourceAttributes.Subresource)

	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/debug/pprof/", nil))
	assert.Equal(t, http.StatusNotFound, response.Code)
}

func TestStartMetricsServerPropagatesError(t *testing.T) {
	t.Run("cancels context and returns listener error", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		wantErr := errors.New("bind failed")
		errCh := startMetricsServer(ctx, cancel, func(context.Context) error {
			return wantErr
		})

		<-ctx.Done()
		require.ErrorIs(t, <-errCh, wantErr)
	})

	t.Run("returns nil on graceful shutdown", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())

		errCh := startMetricsServer(ctx, cancel, func(ctx context.Context) error {
			<-ctx.Done()

			return nil
		})

		cancel()
		require.NoError(t, <-errCh)
	})
}

func TestServeMetricsFailsWithoutCertificate(t *testing.T) {
	err := serveMetrics(
		t.Context(),
		slog.New(slog.DiscardHandler),
		"127.0.0.1:0",
		fake.NewClientset(),
		prometheus.NewRegistry(),
		nil,
	)
	require.Error(t, err)
}
