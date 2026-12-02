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

package providercheck

import (
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// issuerServer is an https issuer: its handlers serve the discovery document and the key set, and
// caData is the PEM of its self-signed certificate, which the system roots do not trust.
type issuerServer struct {
	*httptest.Server
	caData string
}

func newIssuerServer(t *testing.T, routes map[string]http.HandlerFunc) *issuerServer {
	t.Helper()
	mux := http.NewServeMux()
	for path, h := range routes {
		mux.HandleFunc(path, h)
	}
	srv := httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)
	caData := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))
	return &issuerServer{Server: srv, caData: caData}
}

func serveJSON(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, body)
	}
}

// dexRouting answers the in-cluster Dex discovery from a fake and sends every other request
// through the real client, so that TLS, the CA and redirects are those of production.
type dexRouting struct {
	dex *fakeHTTP
}

func newDexRouting() dexRouting {
	dex := newFakeHTTP()
	dex.set(dexDiscoveryURL, http.StatusOK, `{"issuer":"https://dex.d8-user-authn"}`)
	return dexRouting{dex: dex}
}

func (d dexRouting) New(opts TLSOptions) (HTTPDoer, error) {
	real, err := NewDefaultHTTP().New(opts)
	if err != nil {
		return nil, err
	}
	return routedDoer{dex: d.dex, real: real}, nil
}

type routedDoer struct {
	dex  HTTPDoer
	real HTTPDoer
}

func (d routedDoer) Do(req *http.Request) (*http.Response, error) {
	if req.URL.Host == "dex.d8-user-authn" {
		return d.dex.Do(req)
	}
	return d.real.Do(req)
}

func discoveryProvider(issuer, discoveryURL, caData string) TokenExchangeProviderForCheck {
	return TokenExchangeProviderForCheck{
		ObjectMeta: metav1.ObjectMeta{Name: "ci", Generation: 4},
		Spec: TokenExchangeProviderSpecForCheck{
			Issuer: issuer,
			Keys: TokenExchangeKeysForCheck{
				Discovery: &TokenExchangeDiscoveryForCheck{URL: discoveryURL, CAData: caData},
			},
		},
		Conditions: []metav1.Condition{{Type: conditionReady, Status: metav1.ConditionTrue, ObservedGeneration: 4}},
	}
}

func TestExecuteTokenExchange_Discovery(t *testing.T) {
	t.Parallel()

	const oneKey = `{"keys":[{"kty":"RSA","kid":"a","n":"AQAB","e":"AQAB"}]}`

	tests := []struct {
		name string
		// routes get the URL of the server to name itself in the documents.
		routes func(base string) map[string]http.HandlerFunc
		// provider builds the provider from the URL and the CA of the server.
		provider func(base, caData string) TokenExchangeProviderForCheck
		want     map[string]string
		wantMsg  string
		phase    DexProviderCheckPhase
	}{
		{
			name: "the issuer serves its keys",
			routes: func(base string) map[string]http.HandlerFunc {
				return map[string]http.HandlerFunc{
					"/.well-known/openid-configuration": serveJSON(fmt.Sprintf(`{"issuer":%q,"jwks_uri":%q}`, base, base+"/keys")),
					"/keys":                             serveJSON(oneKey),
				}
			},
			provider: func(base, caData string) TokenExchangeProviderForCheck { return discoveryProvider(base, "", caData) },
			want: map[string]string{
				"providerExists":             stepSucceeded,
				stepTokenExchangeReady:       stepSucceeded,
				"dexReady":                   stepSucceeded,
				stepTokenExchangeCABundle:    stepSucceeded,
				stepTokenExchangeCertificate: stepSucceeded,
				stepTokenExchangeDiscovery:   stepSucceeded,
				stepTokenExchangeIssuerMatch: stepSucceeded,
				stepTokenExchangeJWKS:        stepSucceeded,
			},
			phase: DexProviderCheckPhaseSucceeded,
		},
		{
			name: "the issuer differs by a trailing slash",
			routes: func(base string) map[string]http.HandlerFunc {
				return map[string]http.HandlerFunc{
					"/.well-known/openid-configuration": serveJSON(fmt.Sprintf(`{"issuer":%q,"jwks_uri":%q}`, base, base+"/keys")),
					"/keys":                             serveJSON(oneKey),
				}
			},
			provider: func(base, caData string) TokenExchangeProviderForCheck { return discoveryProvider(base+"/", "", caData) },
			want: map[string]string{
				stepTokenExchangeDiscovery:   stepSucceeded,
				stepTokenExchangeIssuerMatch: stepFailed,
				stepTokenExchangeJWKS:        stepSucceeded,
			},
			wantMsg: "names the issuer",
			phase:   DexProviderCheckPhaseFailed,
		},
		{
			name: "spec.keys.discovery.url is read instead of the issuer",
			routes: func(base string) map[string]http.HandlerFunc {
				return map[string]http.HandlerFunc{
					"/custom/discovery": serveJSON(fmt.Sprintf(`{"issuer":"https://ci.example.com","jwks_uri":%q}`, base+"/keys")),
					"/keys":             serveJSON(oneKey),
				}
			},
			provider: func(base, caData string) TokenExchangeProviderForCheck {
				return discoveryProvider("https://ci.example.com", base+"/custom/discovery", caData)
			},
			want: map[string]string{
				stepTokenExchangeDiscovery:   stepSucceeded,
				stepTokenExchangeIssuerMatch: stepSucceeded,
				stepTokenExchangeJWKS:        stepSucceeded,
			},
			phase: DexProviderCheckPhaseSucceeded,
		},
		{
			name: "jwks_uri over plain http",
			routes: func(base string) map[string]http.HandlerFunc {
				return map[string]http.HandlerFunc{
					"/.well-known/openid-configuration": serveJSON(fmt.Sprintf(
						`{"issuer":%q,"jwks_uri":%q}`, base, strings.Replace(base, "https://", "http://", 1)+"/keys")),
				}
			},
			provider: func(base, caData string) TokenExchangeProviderForCheck { return discoveryProvider(base, "", caData) },
			want: map[string]string{
				stepTokenExchangeDiscovery: stepSucceeded,
				stepTokenExchangeJWKS:      stepFailed,
			},
			wantMsg: "is not an https URL",
			phase:   DexProviderCheckPhaseFailed,
		},
		{
			name: "an empty key set",
			routes: func(base string) map[string]http.HandlerFunc {
				return map[string]http.HandlerFunc{
					"/.well-known/openid-configuration": serveJSON(fmt.Sprintf(`{"issuer":%q,"jwks_uri":%q}`, base, base+"/keys")),
					"/keys":                             serveJSON(`{"keys":[]}`),
				}
			},
			provider: func(base, caData string) TokenExchangeProviderForCheck { return discoveryProvider(base, "", caData) },
			want:     map[string]string{stepTokenExchangeJWKS: stepFailed},
			wantMsg:  "has no keys",
			phase:    DexProviderCheckPhaseFailed,
		},
		{
			name: "no jwks_uri",
			routes: func(base string) map[string]http.HandlerFunc {
				return map[string]http.HandlerFunc{
					"/.well-known/openid-configuration": serveJSON(fmt.Sprintf(`{"issuer":%q}`, base)),
				}
			},
			provider: func(base, caData string) TokenExchangeProviderForCheck { return discoveryProvider(base, "", caData) },
			want:     map[string]string{stepTokenExchangeDiscovery: stepFailed},
			wantMsg:  "has no jwks_uri",
			phase:    DexProviderCheckPhaseFailed,
		},
		{
			name: "a redirect to plain http is not followed",
			routes: func(base string) map[string]http.HandlerFunc {
				return map[string]http.HandlerFunc{
					"/.well-known/openid-configuration": func(w http.ResponseWriter, r *http.Request) {
						http.Redirect(w, r, "http://127.0.0.1:1/.well-known/openid-configuration", http.StatusFound)
					},
				}
			},
			provider: func(base, caData string) TokenExchangeProviderForCheck { return discoveryProvider(base, "", caData) },
			want:     map[string]string{stepTokenExchangeDiscovery: stepFailed},
			wantMsg:  "only https is followed",
			phase:    DexProviderCheckPhaseFailed,
		},
		{
			name: "the certificate does not chain to caData",
			routes: func(base string) map[string]http.HandlerFunc {
				return map[string]http.HandlerFunc{
					"/.well-known/openid-configuration": serveJSON(fmt.Sprintf(`{"issuer":%q,"jwks_uri":%q}`, base, base+"/keys")),
				}
			},
			provider: func(base, _ string) TokenExchangeProviderForCheck { return discoveryProvider(base, "", "") },
			want: map[string]string{
				stepTokenExchangeCABundle:    stepSkipped,
				stepTokenExchangeCertificate: stepFailed,
				stepTokenExchangeDiscovery:   stepFailed,
			},
			wantMsg: "certificate",
			phase:   DexProviderCheckPhaseFailed,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := newIssuerServer(t, map[string]http.HandlerFunc{
				"/": func(w http.ResponseWriter, r *http.Request) {
					h, ok := tt.routes("https://" + r.Host)[r.URL.Path]
					if !ok {
						http.NotFound(w, r)
						return
					}
					h(w, r)
				},
			})
			base := srv.URL

			r := &Reconciler{http: newDexRouting(), ldap: &fakeLDAP{}, now: time.Now}
			status := r.executeTokenExchange(t.Context(), tt.provider(base, srv.caData))

			if status.Phase != tt.phase {
				t.Fatalf("phase = %q, want %q; checks = %+v", status.Phase, tt.phase, status.Checks)
			}
			if status.ObservedDexProviderGeneration != 4 {
				t.Fatalf("observed generation = %d, want 4", status.ObservedDexProviderGeneration)
			}
			for step, want := range tt.want {
				if got := findStep(status.Checks, step); got.Status != want {
					t.Fatalf("step %s = %+v, want %s; checks = %+v", step, got, want, status.Checks)
				}
			}
			if tt.wantMsg != "" && !strings.Contains(status.Message, tt.wantMsg) {
				t.Fatalf("message = %q, want it to contain %q", status.Message, tt.wantMsg)
			}
		})
	}
}

func TestExecuteTokenExchange_PinnedKeysReadNoNetwork(t *testing.T) {
	t.Parallel()

	httpFake := newFakeHTTP()
	httpFake.set(dexDiscoveryURL, http.StatusOK, `{"issuer":"https://dex.d8-user-authn"}`)
	r := &Reconciler{http: httpFake, ldap: &fakeLDAP{}, now: time.Now}
	provider := TokenExchangeProviderForCheck{
		ObjectMeta: metav1.ObjectMeta{Name: "ci", Generation: 1},
		Spec: TokenExchangeProviderSpecForCheck{
			Issuer: "https://ci.example.com",
			Keys: TokenExchangeKeysForCheck{
				JWKS: &TokenExchangeJWKSForCheck{Keys: []json.RawMessage{json.RawMessage(`{"kty":"RSA"}`)}},
			},
		},
		Conditions: []metav1.Condition{{Type: conditionReady, Status: metav1.ConditionTrue, ObservedGeneration: 1}},
	}

	status := r.executeTokenExchange(t.Context(), provider)

	if status.Phase != DexProviderCheckPhaseSucceeded {
		t.Fatalf("phase = %q, want Succeeded; checks = %+v", status.Phase, status.Checks)
	}
	if got := findStep(status.Checks, stepTokenExchangeDiscovery); got.Status != stepSkipped || !strings.Contains(got.Message, "1 keys are pinned") {
		t.Fatalf("discovery step = %+v, want Skipped for pinned keys", got)
	}
	for _, step := range []string{stepTokenExchangeCABundle, stepTokenExchangeCertificate, stepTokenExchangeIssuerMatch, stepTokenExchangeJWKS} {
		if got := findStep(status.Checks, step); got.Name != "" {
			t.Fatalf("pinned keys need no step %s, got %+v", step, got)
		}
	}
	if httpFake.callCount() != 1 {
		t.Fatalf("requests = %v, want the Dex discovery only", httpFake.lastURL)
	}
}

func TestReadyStep(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		conds   []metav1.Condition
		want    string
		wantMsg string
	}{
		{name: "no condition", want: stepSkipped, wantMsg: "not reported"},
		{
			name:    "condition of an older generation",
			conds:   []metav1.Condition{{Type: conditionReady, Status: metav1.ConditionFalse, Reason: "PrefixConflict", ObservedGeneration: 1}},
			want:    stepSkipped,
			wantMsg: "generation 1",
		},
		{
			name:  "ready",
			conds: []metav1.Condition{{Type: conditionReady, Status: metav1.ConditionTrue, ObservedGeneration: 2}},
			want:  stepSucceeded,
		},
		{
			name:    "discovery failed is left to the discovery steps",
			conds:   []metav1.Condition{{Type: conditionReady, Status: metav1.ConditionFalse, Reason: reasonDiscoveryFailed, ObservedGeneration: 2}},
			want:    stepSkipped,
			wantMsg: "discovery steps",
		},
		{
			name: "prefix conflict",
			conds: []metav1.Condition{{
				Type: conditionReady, Status: metav1.ConditionFalse, Reason: "PrefixConflict",
				Message: "overlaps ci-old", ObservedGeneration: 2,
			}},
			want:    stepFailed,
			wantMsg: "(PrefixConflict): overlaps ci-old",
		},
		{
			name:    "unknown status",
			conds:   []metav1.Condition{{Type: conditionReady, Status: metav1.ConditionUnknown, Reason: "ApplyError", ObservedGeneration: 2}},
			want:    stepFailed,
			wantMsg: "ApplyError",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			provider := TokenExchangeProviderForCheck{ObjectMeta: metav1.ObjectMeta{Generation: 2}, Conditions: tt.conds}
			got := readyStep(provider)
			if got.Name != stepTokenExchangeReady || got.Status != tt.want || !strings.Contains(got.Message, tt.wantMsg) {
				t.Fatalf("readyStep = %+v, want %q containing %q", got, tt.want, tt.wantMsg)
			}
		})
	}
}

func TestRefuseNonHTTPSRedirect(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		target  string
		via     int
		wantErr string
	}{
		{name: "https is followed", target: "https://issuer.example.com/doc"},
		{name: "http is refused", target: "http://issuer.example.com/doc", wantErr: "only https is followed"},
		{name: "the fifth redirect is refused", target: "https://issuer.example.com/doc", via: maxRedirects, wantErr: "too many redirects"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, tt.target, nil)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			err = refuseNonHTTPSRedirect(req, make([]*http.Request, tt.via))
			switch {
			case tt.wantErr == "" && err != nil:
				t.Fatalf("refuseNonHTTPSRedirect: %v", err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Fatalf("refuseNonHTTPSRedirect = %v, want %q", err, tt.wantErr)
			}
		})
	}
}
