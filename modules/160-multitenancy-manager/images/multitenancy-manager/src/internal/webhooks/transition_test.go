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

package webhooks

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	admission "k8s.io/api/admission/v1"
	authentication "k8s.io/api/authentication/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"controller/api/v1alpha1"
)

type transitionWriter struct{ client.Writer }

func (transitionWriter) Create(_ context.Context, obj client.Object, _ ...client.CreateOption) error {
	token := obj.(*authentication.TokenReview)
	if token.Spec.Token == "unavailable" {
		return apierrors.NewServiceUnavailable(token.Spec.Token)
	}
	if token.Spec.Token == "test" {
		token.Status.Authenticated = true
		token.Status.User.Username = "system:serviceaccount:d8-multitenancy-manager:multitenancy-manager-grant-admission"
		token.Status.Audiences = []string{"grant-admission.multitenancy.deckhouse.io"}
	}
	return nil
}

type forbiddenReads struct{ client.Reader }

func (forbiddenReads) List(context.Context, client.ObjectList, ...client.ListOption) error {
	return apierrors.NewForbidden(schema.GroupResource{Resource: "resources"}, "", nil)
}

func TestTransitionAdmission(t *testing.T) {
	objects := []client.Object{projectNS("proj", map[string]string{"env": "prod"}), lbDef(v1alpha1.AvailabilityNone), lbRef(v1alpha1.DefaultingFillEmpty), lbGrant()}
	mux := http.NewServeMux()
	mux.Handle("/defaults", defaults(t, objects...))
	mux.Handle("/is-granted", isGranted(t, objects...))
	server := httptest.NewTLSServer(AuthenticatedTransition(transitionWriter{}, mux))
	defer server.Close()
	calls := 0
	retry := func(ctx context.Context, path string, r *admission.AdmissionReview) (*admission.AdmissionResponse, error) {
		calls++
		return reviewWithController(ctx, server.Client(), "test", server.URL+path, r)
	}
	validator := isGranted(t, objects...)
	mutator := defaults(t, objects...)
	validator.TransitionReview = retry
	mutator.TransitionReview = retry
	request := func(value string) admission.AdmissionReview {
		return review(admission.Create, svcGVR, svcGVK, "proj", "s", lbService(value, "LoadBalancer"), nil)
	}
	require.False(t, serve(t, validator, "/is-granted", request("forbidden")).Allowed)
	require.Zero(t, calls, "a policy denial must never trigger a retry")
	validator.cl = forbiddenReads{}
	mutator.cl = forbiddenReads{}
	require.False(t, serve(t, validator, "/is-granted", request("forbidden")).Allowed)
	require.True(t, serve(t, validator, "/is-granted", request("external")).Allowed)
	require.NotEmpty(t, serve(t, mutator, "/defaults", request("")).Patch)
	require.Equal(t, 3, calls)
	r := request("external")
	_, err := reviewWithController(t.Context(), server.Client(), "invalid", server.URL+"/is-granted", &r)
	require.ErrorContains(t, err, "403")
	_, err = reviewWithController(t.Context(), server.Client(), "unavailable", server.URL+"/is-granted", &r)
	require.EqualError(t, err, "controller admission status 503")
	server.Close()
	_, err = retry(t.Context(), "/is-granted", &r)
	require.Error(t, err)
}
