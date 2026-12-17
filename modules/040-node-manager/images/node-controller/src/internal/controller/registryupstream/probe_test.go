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

package registryupstream

import (
	"context"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	registryv1alpha1 "github.com/deckhouse/deckhouse/go_lib/registry/apis/deckhouse.io/v1alpha1"
)

const (
	testUser     = "username"
	testPassword = "dh-test-secret-0123456789abcdef"
	testToken    = "dh-test-secret-token"
)

// registryStub answers /v2/ the way a registry does: 200 to anyone, or 401 with a Basic or a
// Bearer challenge, and a token service for Bearer that takes testUser and testPassword.
type registryStub struct {
	// auth is "", "basic" or "bearer".
	auth string
	// versionStatus, when set, is what /v2/ answers to everyone.
	versionStatus int
	// otherChallenge, when set, is offered on a WWW-Authenticate line before the registry's own.
	otherChallenge string
	// tokenRequests records the query of each token request.
	tokenRequests []url.Values
}

func (s *registryStub) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/v2/", func(w http.ResponseWriter, r *http.Request) {
		if s.versionStatus != 0 {
			w.WriteHeader(s.versionStatus)
			return
		}
		if s.otherChallenge != "" && s.auth != "" {
			w.Header().Add("WWW-Authenticate", s.otherChallenge)
		}
		switch s.auth {
		case "basic":
			if user, password, ok := r.BasicAuth(); ok && user == testUser && password == testPassword {
				return
			}
			w.Header().Add("WWW-Authenticate", `Basic realm="registry"`)
			w.WriteHeader(http.StatusUnauthorized)
		case "bearer":
			if r.Header.Get("Authorization") == "Bearer "+testToken {
				return
			}
			scheme := "http"
			if r.TLS != nil {
				scheme = "https"
			}
			w.Header().Add("WWW-Authenticate",
				fmt.Sprintf(`Bearer realm="%s://%s/token",service="registry.example.com"`, scheme, r.Host))
			w.WriteHeader(http.StatusUnauthorized)
		}
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		s.tokenRequests = append(s.tokenRequests, r.URL.Query())
		if user, password, ok := r.BasicAuth(); !ok || user != testUser || password != testPassword {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = fmt.Fprintf(w, `{"token":%q}`, testToken)
	})
	return mux
}

func (s *registryStub) start(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(s.handler())
	t.Cleanup(server.Close)
	return server
}

func endpointOf(server *httptest.Server, auth *registryv1alpha1.Auth) *registryv1alpha1.Endpoint {
	return &registryv1alpha1.Endpoint{
		Scheme: registryv1alpha1.SchemeHTTP,
		Host:   strings.TrimPrefix(server.URL, "http://"),
		Auth:   auth,
	}
}

func credentials(user, password string) *registryv1alpha1.Auth {
	return &registryv1alpha1.Auth{Username: user, Password: password}
}

// errOf is the error of a probe, for the tests that look at it alone.
func errOf(_ Result, err error) error { return err }

func probeFailure(t *testing.T, err error) *Failure {
	t.Helper()
	require.Error(t, err)
	var failure *Failure
	require.True(t, errors.As(err, &failure), "%v is not a *Failure", err)
	return failure
}

func TestProbeAcceptsCredentialsTheRegistryTakes(t *testing.T) {
	for _, scheme := range []string{"basic", "bearer"} {
		t.Run(scheme, func(t *testing.T) {
			server := (&registryStub{auth: scheme}).start(t)
			prober := &HTTPProber{Timeout: 5 * time.Second}

			result, err := prober.Probe(context.Background(), endpointOf(server, credentials(testUser, testPassword)))
			assert.NoError(t, err)
			assert.True(t, result.CredentialsChecked)

			encoded := base64.StdEncoding.EncodeToString([]byte(testUser + ":" + testPassword))
			assert.NoError(t, errOf(prober.Probe(context.Background(), endpointOf(server, &registryv1alpha1.Auth{Auth: encoded}))),
				"the pre-encoded form")
		})
	}
}

func TestProbeRefusesCredentialsTheRegistryRejects(t *testing.T) {
	for _, scheme := range []string{"basic", "bearer"} {
		t.Run(scheme, func(t *testing.T) {
			server := (&registryStub{auth: scheme}).start(t)
			prober := &HTTPProber{Timeout: 5 * time.Second}

			failure := probeFailure(t, errOf(prober.Probe(context.Background(), endpointOf(server, credentials(testUser, "wrong")))))
			assert.Equal(t, registryv1alpha1.ReasonAuthFailed, failure.Reason)
			assert.Contains(t, failure.Message, "401")
		})
	}
}

// The token service is asked the way `docker login` asks it: the service of the challenge,
// the account, and no scope.
func TestProbeAsksTheTokenServiceForTheAccount(t *testing.T) {
	stub := &registryStub{auth: "bearer"}
	server := stub.start(t)

	require.NoError(t, errOf((&HTTPProber{}).Probe(context.Background(), endpointOf(server, credentials(testUser, testPassword)))))

	require.Len(t, stub.tokenRequests, 1)
	assert.Equal(t, url.Values{"service": {"registry.example.com"}, "account": {testUser}}, stub.tokenRequests[0])
}

// Without credentials there is nothing to check but that the host answers as a registry: a
// registry asking for authentication may still serve public repositories anonymously.
func TestProbeWithoutCredentialsChecksTheAnswerOnly(t *testing.T) {
	for _, scheme := range []string{"", "basic", "bearer"} {
		t.Run("challenge "+scheme, func(t *testing.T) {
			stub := &registryStub{auth: scheme}
			server := stub.start(t)

			assert.NoError(t, errOf((&HTTPProber{}).Probe(context.Background(), endpointOf(server, nil))))
			assert.Empty(t, stub.tokenRequests)
		})
	}
}

// An anonymous registry takes any credentials: nothing refuses them.
func TestProbeAcceptsAnAnonymousRegistry(t *testing.T) {
	server := (&registryStub{}).start(t)

	result, err := (&HTTPProber{}).Probe(context.Background(), endpointOf(server, credentials(testUser, "anything")))
	assert.NoError(t, err)
	assert.False(t, result.CredentialsChecked, "nothing asked for them")
}

func TestProbeRefusesAHostThatIsNotARegistry(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusInternalServerError, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := (&registryStub{versionStatus: status}).start(t)

			failure := probeFailure(t, errOf((&HTTPProber{}).Probe(context.Background(), endpointOf(server, nil))))
			assert.Equal(t, registryv1alpha1.ReasonUnreachable, failure.Reason)
			assert.Contains(t, failure.Message, fmt.Sprint(status))
		})
	}
}

func TestProbeRefusesAHostThatDoesNotAnswer(t *testing.T) {
	server := (&registryStub{}).start(t)
	endpoint := endpointOf(server, nil)
	server.Close()

	failure := probeFailure(t, errOf((&HTTPProber{Timeout: 5 * time.Second}).Probe(context.Background(), endpoint)))
	assert.Equal(t, registryv1alpha1.ReasonUnreachable, failure.Reason)
	assert.Contains(t, failure.Message, "did not answer")
	assert.NotContains(t, failure.Message, `Get "`, "the URL is named once")
}

// The authority of the object verifies the registry, as it does on the nodes; without it the
// registry's certificate is not trusted.
func TestProbeTrustsTheAuthorityOfTheObject(t *testing.T) {
	server := httptest.NewTLSServer((&registryStub{auth: "bearer"}).handler())
	t.Cleanup(server.Close)
	ca := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	endpoint := &registryv1alpha1.Endpoint{
		Scheme: registryv1alpha1.SchemeHTTPS,
		Host:   strings.TrimPrefix(server.URL, "https://"),
		Auth:   credentials(testUser, testPassword),
	}
	prober := &HTTPProber{Timeout: 5 * time.Second}

	failure := probeFailure(t, errOf(prober.Probe(context.Background(), endpoint)))
	assert.Equal(t, registryv1alpha1.ReasonUnreachable, failure.Reason)
	assert.Contains(t, failure.Message, "certificate")

	endpoint.CA = ca
	assert.NoError(t, errOf(prober.Probe(context.Background(), endpoint)))
}

func TestProbeGoesThroughTheProxy(t *testing.T) {
	server := (&registryStub{}).start(t)
	var proxied []string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxied = append(proxied, r.URL.String())
	}))
	t.Cleanup(proxy.Close)
	proxyURL, err := url.Parse(proxy.URL)
	require.NoError(t, err)

	prober := &HTTPProber{Proxy: http.ProxyURL(proxyURL)}
	require.NoError(t, errOf(prober.Probe(context.Background(), endpointOf(server, nil))))

	assert.Equal(t, []string{server.URL + "/v2/"}, proxied)
}

func TestProxyFromEnvironmentReadsTheProbeVariablesOnly(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://general.example.com:3128")
	t.Setenv(envHTTPSProxy, "")
	t.Setenv(envHTTPProxy, "")
	assert.Nil(t, proxyFromEnvironment(), "the standard variables are not the probe's")

	t.Setenv(envHTTPSProxy, "http://proxy.example.com:3128")
	t.Setenv(envNoProxy, "internal.example.com")
	proxyFor := proxyFromEnvironment()
	require.NotNil(t, proxyFor)

	for target, want := range map[string]string{
		"https://registry.example.com/v2/": "http://proxy.example.com:3128",
		"https://internal.example.com/v2/": "",
	} {
		request, err := http.NewRequest(http.MethodGet, target, nil)
		require.NoError(t, err)
		got, err := proxyFor(request)
		require.NoError(t, err)
		if want == "" {
			assert.Nil(t, got, target)
			continue
		}
		require.NotNil(t, got, target)
		assert.Equal(t, want, got.String(), target)
	}
}

func TestParseChallenge(t *testing.T) {
	ch := parseChallenge(`Bearer realm="https://auth.example.com/token?x=1,2",service="registry.example.com", scope="repository:a/b:pull"`)
	assert.Equal(t, "bearer", ch.scheme)
	assert.Equal(t, map[string]string{
		"realm":   "https://auth.example.com/token?x=1,2",
		"service": "registry.example.com",
		"scope":   "repository:a/b:pull",
	}, ch.params)

	ch = parseChallenge(`Basic realm=registry`)
	assert.Equal(t, "basic", ch.scheme)
	assert.Equal(t, "registry", ch.params["realm"])

	assert.Equal(t, "", parseChallenge("").scheme)
}

// A registry may offer a challenge it does not need on a line of its own before Basic or
// Bearer; the probe answers the one it can, as containerd does.
func TestProbeAnswersTheChallengeItCan(t *testing.T) {
	for _, scheme := range []string{"basic", "bearer"} {
		t.Run(scheme, func(t *testing.T) {
			server := (&registryStub{auth: scheme, otherChallenge: "Negotiate"}).start(t)

			result, err := (&HTTPProber{}).Probe(context.Background(), endpointOf(server, credentials(testUser, testPassword)))
			assert.NoError(t, err)
			assert.True(t, result.CredentialsChecked)
		})
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Add("WWW-Authenticate", "Negotiate")
		w.Header().Add("WWW-Authenticate", "Digest realm=registry")
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)
	failure := probeFailure(t, errOf((&HTTPProber{}).Probe(context.Background(), endpointOf(server, credentials(testUser, testPassword)))))
	assert.Equal(t, registryv1alpha1.ReasonAuthFailed, failure.Reason)
	assert.Contains(t, failure.Message, "Negotiate, Digest realm=registry")
}

// The token service of the registry's own host is named once.
func TestProbeNamesTheTokenServiceOfTheRegistryOnce(t *testing.T) {
	server := (&registryStub{auth: "bearer"}).start(t)
	endpoint := endpointOf(server, credentials(testUser, "wrong"))

	failure := probeFailure(t, errOf((&HTTPProber{}).Probe(context.Background(), endpoint)))
	assert.Contains(t, failure.Message, "the token service of "+endpoint.Host+" refused")
}

// plainRecorder is a plain HTTP server that records what reaches it.
func plainRecorder(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL.Path+" "+r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)
	return server, &requests
}

func tlsEndpoint(t *testing.T, handler http.Handler) *registryv1alpha1.Endpoint {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	return &registryv1alpha1.Endpoint{
		Scheme: registryv1alpha1.SchemeHTTPS,
		Host:   strings.TrimPrefix(server.URL, "https://"),
		CA:     string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})),
		Auth:   credentials(testUser, testPassword),
	}
}

// The credentials of a registry asked over HTTPS are not sent to a token service over plain
// HTTP.
func TestProbeDoesNotSendTheCredentialsToAPlainTokenService(t *testing.T) {
	plain, requests := plainRecorder(t)
	endpoint := tlsEndpoint(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm="%s/token",service="registry.example.com"`, plain.URL))
		w.WriteHeader(http.StatusUnauthorized)
	}))

	failure := probeFailure(t, errOf((&HTTPProber{}).Probe(context.Background(), endpoint)))
	assert.Equal(t, registryv1alpha1.ReasonAuthFailed, failure.Reason)
	assert.Contains(t, failure.Message, "plain HTTP")
	assert.Empty(t, *requests)
}

// A redirect from HTTPS to plain HTTP is not followed: the request may carry the credentials.
func TestProbeDoesNotFollowARedirectToPlainHTTP(t *testing.T) {
	plain, requests := plainRecorder(t)
	endpoint := tlsEndpoint(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			w.Header().Set("WWW-Authenticate", `Basic realm="registry"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		http.Redirect(w, r, plain.URL+"/v2/", http.StatusFound)
	}))

	failure := probeFailure(t, errOf((&HTTPProber{}).Probe(context.Background(), endpoint)))
	assert.Equal(t, registryv1alpha1.ReasonUnreachable, failure.Reason)
	assert.Contains(t, failure.Message, "redirected from HTTPS")
	assert.Empty(t, *requests)
}
