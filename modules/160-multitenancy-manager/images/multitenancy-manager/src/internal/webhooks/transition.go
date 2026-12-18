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
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"

	admissionv1 "k8s.io/api/admission/v1"
	authentication "k8s.io/api/authentication/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The informer can see a new registration before the API server authorizes
// the grant service account to read its objects. In this window ask the
// controller to decide the entire review with live reads. Only admission decisions travel back.
type TransitionReviewer func(context.Context, string, *admissionv1.AdmissionReview) (*admissionv1.AdmissionResponse, error)

func ReviewDuringRBACChange(ctx context.Context, path string, review *admissionv1.AdmissionReview) (*admissionv1.AdmissionResponse, error) {
	ca, err := os.ReadFile("/controller-ca/ca.crt")
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return nil, fmt.Errorf("invalid controller CA")
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}, DisableKeepAlives: true}
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	token, err := os.ReadFile("/controller-ca/token")
	if err != nil {
		return nil, err
	}
	return reviewWithController(ctx, client, string(token), "https://multitenancy-manager.d8-multitenancy-manager.svc:9443/transition"+path, review)
}

func reviewWithController(ctx context.Context, client *http.Client, token, endpoint string, review *admissionv1.AdmissionReview) (*admissionv1.AdmissionResponse, error) {
	body, err := json.Marshal(review)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("controller admission status %d", res.StatusCode)
	}
	var result admissionv1.AdmissionReview
	if err := json.NewDecoder(io.LimitReader(res.Body, maxAdmissionRequestBytes)).Decode(&result); err != nil {
		return nil, err
	}
	if result.Response == nil || result.Response.UID != review.Request.UID {
		return nil, fmt.Errorf("missing or mismatched controller decision")
	}
	return result.Response, nil
}

// Only dedicated replicas can ask the controller to perform uncached reviews.
// The projected token cannot authenticate to the Kubernetes API.
func AuthenticatedTransition(writer client.Writer, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const audience = "grant-admission.multitenancy.deckhouse.io"
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || token == "" {
			http.Error(w, "missing token", http.StatusUnauthorized)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), webhookDecisionTimeout)
		defer cancel()
		review := &authentication.TokenReview{Spec: authentication.TokenReviewSpec{Token: token, Audiences: []string{audience}}}
		if err := writer.Create(ctx, review); err != nil {
			// API errors can include the submitted TokenReview.
			http.Error(w, "TokenReview API unavailable", http.StatusServiceUnavailable)
			return
		}
		if !review.Status.Authenticated || review.Status.User.Username != "system:serviceaccount:d8-multitenancy-manager:multitenancy-manager-grant-admission" || !slices.Contains(review.Status.Audiences, audience) {
			http.Error(w, "invalid token", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
