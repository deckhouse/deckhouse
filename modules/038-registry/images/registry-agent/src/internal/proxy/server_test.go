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

package proxy

import (
	"context"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	registryv1alpha1 "github.com/deckhouse/deckhouse/go_lib/registry/apis/deckhouse.io/v1alpha1"
	constant "github.com/deckhouse/deckhouse/go_lib/registry/const"

	"github.com/deckhouse/registry-agent/internal/metrics"
)

// registryStub is a registry just complete enough to be proxied to: it records what it
// was asked for and answers what the test told it to.
type registryStub struct {
	name string

	// challenge selects the authentication it demands: "", "basic" or "bearer".
	challenge string

	// username and password it accepts.
	username, password string

	// public has the token service issue a token to anyone, as a registry does for a public
	// repository.
	public bool

	// status of the manifest response, and its body.
	status int
	body   string

	// answer, when set, gives the status and the body for a path in place of the two above: a
	// registry that holds some repositories and not others. Asked once the request is authorized.
	answer func(path string) (int, string)

	// delay before answering, to exercise the timeout.
	delay time.Duration

	// tls serves over TLS, with a certificate of the test server's own authority, which nothing
	// trusts unless told to: an upstream behind a private authority.
	tls bool

	server *httptest.Server

	// requests records the paths asked for, queries their query strings, and headers records the
	// manifest request's headers.
	requests atomic.Value
	queries  atomic.Value
	headers  atomic.Value
	tokens   atomic.Int32

	// scopes records what each token was asked for, which is the difference between a
	// token that authorizes the request and one that does not.
	scopes atomic.Value
}

func (s *registryStub) start(t *testing.T) *registryStub {
	t.Helper()

	s.requests.Store([]string{})
	s.queries.Store([]string{})
	s.scopes.Store([]string{})
	mux := http.NewServeMux()

	mux.HandleFunc("/v2/", func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/v2/" {
			if s.challenge == "" {
				writer.WriteHeader(http.StatusOK)
				return
			}
			s.demandAuth(writer)
			return
		}

		s.requests.Store(append(s.requests.Load().([]string), request.URL.Path))
		s.queries.Store(append(s.queries.Load().([]string), request.URL.RawQuery))
		s.headers.Store(request.Header.Clone())

		if s.delay > 0 {
			time.Sleep(s.delay)
		}

		if !s.authorized(request) {
			// A real registry names its scheme on every 401, not only on the version
			// endpoint, which is how a client knows what to answer with.
			s.demandAuth(writer)
			return
		}

		status, body := s.status, s.body
		if s.answer != nil {
			status, body = s.answer(request.URL.Path)
		}
		if status == 0 {
			status = http.StatusOK
		}
		writer.Header().Set("Docker-Content-Digest", "sha256:"+s.name)
		writer.WriteHeader(status)
		_, _ = writer.Write([]byte(body))
	})

	mux.HandleFunc("/token", func(writer http.ResponseWriter, request *http.Request) {
		s.tokens.Add(1)
		s.scopes.Store(append(s.scopes.Load().([]string), request.URL.Query().Get("scope")))

		username, password, ok := request.BasicAuth()
		if !s.public && (!ok || username != s.username || password != s.password) {
			writer.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = writer.Write([]byte(`{"token":"issued-` + s.name + `","expires_in":300}`))
	})

	if s.tls {
		s.server = httptest.NewTLSServer(mux)
	} else {
		s.server = httptest.NewServer(mux)
	}
	t.Cleanup(s.server.Close)
	return s
}

// demandAuth answers with the challenge this registry expects.
func (s *registryStub) demandAuth(writer http.ResponseWriter) {
	switch s.challenge {
	case "bearer":
		writer.Header().Set("WWW-Authenticate",
			fmt.Sprintf(`Bearer realm="%s/token",service="registry"`, s.server.URL))
	case "basic":
		writer.Header().Set("WWW-Authenticate", `Basic realm="registry"`)
	}
	writer.WriteHeader(http.StatusUnauthorized)
}

func (s *registryStub) authorized(request *http.Request) bool {
	switch s.challenge {
	case "bearer":
		return request.Header.Get("Authorization") == "Bearer issued-"+s.name
	case "basic":
		username, password, ok := request.BasicAuth()
		return ok && username == s.username && password == s.password
	default:
		return true
	}
}

func (s *registryStub) host(t *testing.T) string {
	t.Helper()

	parsed, err := url.Parse(s.server.URL)
	require.NoError(t, err)
	return parsed.Host
}

func (s *registryStub) asked() []string {
	return s.requests.Load().([]string)
}

func newServer(spec *registryv1alpha1.RegistryNodeSpec) *Server {
	return &Server{
		Log:             slog.New(slog.NewTextHandler(io.Discard, nil)),
		Layout:          LayoutFunc(func() *registryv1alpha1.RegistryNodeSpec { return spec }),
		Self:            self,
		ResponseTimeout: 5 * time.Second,
		IdleTimeout:     5 * time.Second,
	}
}

func pull(t *testing.T, server *Server, namespace, path string) *http.Response {
	t.Helper()

	front := httptest.NewServer(server.Handler())
	t.Cleanup(front.Close)

	request, err := http.NewRequest(http.MethodGet, front.URL+path+"?ns="+url.QueryEscape(namespace), nil)
	require.NoError(t, err)
	request.Header.Set("Accept", "application/vnd.oci.image.manifest.v1+json")

	response, err := http.DefaultClient.Do(request)
	require.NoError(t, err)
	t.Cleanup(func() { _ = response.Body.Close() })
	return response
}

// pullWithHeaders sends a request with the given headers and returns what the target
// actually received.
func pullWithHeaders(
	t *testing.T, server *Server, namespace, path string, headers map[string]string, target *registryStub,
) http.Header {
	t.Helper()

	front := httptest.NewServer(server.Handler())
	t.Cleanup(front.Close)

	request, err := http.NewRequest(http.MethodGet,
		front.URL+path+"?ns="+url.QueryEscape(namespace), nil)
	require.NoError(t, err)
	for key, value := range headers {
		request.Header.Set(key, value)
	}

	response, err := http.DefaultClient.Do(request)
	require.NoError(t, err)
	t.Cleanup(func() { _ = response.Body.Close() })

	return target.headers.Load().(http.Header)
}

func bodyOf(t *testing.T, response *http.Response) string {
	t.Helper()

	content, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	return string(content)
}

func insecureBackend(name registryv1alpha1.BackendName, stub *registryStub, t *testing.T, path string,
	auth *registryv1alpha1.Auth,
) registryv1alpha1.Backend {
	return registryv1alpha1.Backend{
		Name: name,
		Endpoint: registryv1alpha1.Endpoint{
			Scheme: registryv1alpha1.SchemeHTTP,
			Host:   stub.host(t),
			Path:   path,
			Auth:   auth,
		},
	}
}

func TestServeAnswersThePingItself(t *testing.T) {
	// The runtime checks the endpoint before using it. Making that depend on a registry
	// being reachable would take the node down with the registry.
	response := pull(t, newServer(&registryv1alpha1.RegistryNodeSpec{}), constant.Host, "/v2/")

	assert.Equal(t, http.StatusOK, response.StatusCode)
	assert.Equal(t, "registry/2.0", response.Header.Get("Docker-Distribution-Api-Version"))
}

func TestServeUsesTheCacheFirst(t *testing.T) {
	cache := (&registryStub{name: "cache", body: "from-the-cache"}).start(t)
	upstream := (&registryStub{name: "upstream", body: "from-the-upstream"}).start(t)

	spec := &registryv1alpha1.RegistryNodeSpec{
		Cache: true,
		Backends: []registryv1alpha1.Backend{
			insecureBackend(registryv1alpha1.BackendStorage, cache, t, constant.Path, nil),
			insecureBackend(registryv1alpha1.BackendUpstream, upstream, t, "/deckhouse/ee", nil),
		},
	}

	response := pull(t, newServer(spec), constant.Host, "/v2/system/deckhouse/one/manifests/v1")

	assert.Equal(t, http.StatusOK, response.StatusCode)
	assert.Equal(t, "from-the-cache", bodyOf(t, response))
	assert.Equal(t, []string{"/v2/system/deckhouse/one/manifests/v1"}, cache.asked())
	assert.Empty(t, upstream.asked(), "the upstream must not be touched while the cache answers")

	// Response headers travel back, since the runtime verifies the digest against them.
	assert.Equal(t, "sha256:cache", response.Header.Get("Docker-Content-Digest"))
}

// TestServeFallsBackToTheUpstream is what the agent is on the pull path for: a cache
// that is still filling, or briefly broken, must not stop a node from pulling.
func TestServeFallsBackToTheUpstream(t *testing.T) {
	cache := (&registryStub{name: "cache", status: http.StatusInternalServerError}).start(t)
	upstream := (&registryStub{name: "upstream", body: "from-the-upstream"}).start(t)

	spec := &registryv1alpha1.RegistryNodeSpec{
		Cache: true,
		Backends: []registryv1alpha1.Backend{
			insecureBackend(registryv1alpha1.BackendStorage, cache, t, constant.Path, nil),
			insecureBackend(registryv1alpha1.BackendUpstream, upstream, t, "/deckhouse/ee", nil),
		},
	}

	response := pull(t, newServer(spec), constant.Host, "/v2/system/deckhouse/one/manifests/v1")

	assert.Equal(t, http.StatusOK, response.StatusCode)
	assert.Equal(t, "from-the-upstream", bodyOf(t, response))
	// And the prefix was swapped for the upstream, which serves the same image
	// elsewhere.
	assert.Equal(t, []string{"/v2/deckhouse/ee/one/manifests/v1"}, upstream.asked())
}

// TestServeFallsBackWhenTheCacheIsUnreachable covers the harder failure: not an error
// response but nothing answering at all.
func TestServeFallsBackWhenTheCacheIsUnreachable(t *testing.T) {
	upstream := (&registryStub{name: "upstream", body: "from-the-upstream"}).start(t)

	spec := &registryv1alpha1.RegistryNodeSpec{
		Cache: true,
		Backends: []registryv1alpha1.Backend{
			{
				Name: registryv1alpha1.BackendStorage,
				Endpoint: registryv1alpha1.Endpoint{
					Scheme: registryv1alpha1.SchemeHTTP,
					Host:   "storage.invalid",
					Path:   constant.Path,
				},
			},
			insecureBackend(registryv1alpha1.BackendUpstream, upstream, t, "/deckhouse/ee", nil),
		},
	}

	response := pull(t, newServer(spec), constant.Host, "/v2/system/deckhouse/one/manifests/v1")

	assert.Equal(t, http.StatusOK, response.StatusCode)
	assert.Equal(t, "from-the-upstream", bodyOf(t, response))
}

// TestServeDoesNotRetryAMissingImage draws a line the cache depends on: a 404 means
// the image is genuinely absent, and asking every backend for it would turn every
// missing tag into a fan-out. Filling on a miss is the cache's job, not the agent's.
func TestServeDoesNotRetryAMissingImage(t *testing.T) {
	cache := (&registryStub{name: "cache", status: http.StatusNotFound}).start(t)
	upstream := (&registryStub{name: "upstream", body: "from-the-upstream"}).start(t)

	spec := &registryv1alpha1.RegistryNodeSpec{
		Backends: []registryv1alpha1.Backend{
			insecureBackend(registryv1alpha1.BackendStorage, cache, t, constant.Path, nil),
			insecureBackend(registryv1alpha1.BackendUpstream, upstream, t, "/deckhouse/ee", nil),
		},
	}

	response := pull(t, newServer(spec), constant.Host, "/v2/system/deckhouse/one/manifests/v1")

	assert.Equal(t, http.StatusNotFound, response.StatusCode)
	assert.Empty(t, upstream.asked())
}

func TestServeEveryTargetFailing(t *testing.T) {
	cache := (&registryStub{name: "cache", status: http.StatusBadGateway}).start(t)
	upstream := (&registryStub{name: "upstream", status: http.StatusServiceUnavailable}).start(t)

	spec := &registryv1alpha1.RegistryNodeSpec{
		Backends: []registryv1alpha1.Backend{
			insecureBackend(registryv1alpha1.BackendStorage, cache, t, constant.Path, nil),
			insecureBackend(registryv1alpha1.BackendUpstream, upstream, t, "/deckhouse/ee", nil),
		},
	}

	response := pull(t, newServer(spec), constant.Host, "/v2/system/deckhouse/one/manifests/v1")

	// The last target's own failure is passed through rather than replaced, so the
	// runtime's error message says something about the registry.
	assert.Equal(t, http.StatusServiceUnavailable, response.StatusCode)
	assert.NotEmpty(t, upstream.asked())
}

// TestServeAuthenticatesOnTheClientsBehalf is why the agent cannot simply pass a
// challenge along: the runtime asked the AGENT for the image, so a challenge forwarded
// to it would be answered against the agent's address with credentials the runtime does
// not have.
func TestServeAuthenticatesOnTheClientsBehalf(t *testing.T) {
	upstream := (&registryStub{
		name: "upstream", challenge: "bearer",
		username: "license-token", password: "the-license-key",
		body: "authenticated",
	}).start(t)

	spec := &registryv1alpha1.RegistryNodeSpec{
		Backends: []registryv1alpha1.Backend{
			insecureBackend(registryv1alpha1.BackendUpstream, upstream, t, "/deckhouse/ee",
				&registryv1alpha1.Auth{Username: "license-token", Password: "the-license-key"}),
		},
	}

	response := pull(t, newServer(spec), constant.Host, "/v2/system/deckhouse/one/manifests/v1")

	assert.Equal(t, http.StatusOK, response.StatusCode)
	assert.Equal(t, "authenticated", bodyOf(t, response))
}

func TestServeAuthenticatesWithBasicCredentials(t *testing.T) {
	upstream := (&registryStub{
		name: "upstream", challenge: "basic", username: "user", password: "pass", body: "authenticated",
	}).start(t)

	spec := &registryv1alpha1.RegistryNodeSpec{
		Backends: []registryv1alpha1.Backend{
			insecureBackend(registryv1alpha1.BackendUpstream, upstream, t, "/deckhouse/ee",
				&registryv1alpha1.Auth{Username: "user", Password: "pass"}),
		},
	}

	response := pull(t, newServer(spec), constant.Host, "/v2/system/deckhouse/one/manifests/v1")
	assert.Equal(t, http.StatusOK, response.StatusCode)
}

// TestServeCachesTokens matters because a pull is a sequence of requests — manifest,
// config, every layer — and paying for a token exchange on each would multiply the
// latency of every image on the node.
func TestServeCachesTokens(t *testing.T) {
	upstream := (&registryStub{
		name: "upstream", challenge: "bearer", username: "u", password: "p", body: "ok",
	}).start(t)

	spec := &registryv1alpha1.RegistryNodeSpec{
		Backends: []registryv1alpha1.Backend{
			insecureBackend(registryv1alpha1.BackendUpstream, upstream, t, "/deckhouse/ee",
				&registryv1alpha1.Auth{Username: "u", Password: "p"}),
		},
	}
	server := newServer(spec)

	for range 3 {
		response := pull(t, server, constant.Host, "/v2/system/deckhouse/one/manifests/v1")
		require.Equal(t, http.StatusOK, response.StatusCode)
	}

	assert.EqualValues(t, 1, upstream.tokens.Load(), "the token has to be reused across a pull")
}

// TestAttemptCredentialRelay pins down which credentials reach which target.
//
// Exercised at the attempt rather than end to end, because a pass-through target is
// reached over HTTPS by design — the same assumption containerd makes about a registry
// nothing is configured for — and a self-signed stub would fail the handshake before
// any of this mattered.
// Keyed on whether the cluster holds credentials for the target, which is the rule — not on
// which routing decision produced it. Those two came apart the moment a registry the cluster
// does have credentials for started arriving by its own address rather than through the
// in-cluster one: the decision is a pass-through, and the credentials are still ours to send.
func TestAttemptCredentialRelay(t *testing.T) {
	tests := []struct {
		name string
		ours *registryv1alpha1.Auth
		// relayed says whether the client's own Authorization must reach the target.
		relayed bool
	}{
		{
			name: "a target the cluster holds credentials for gets ours",
			ours: &registryv1alpha1.Auth{Username: "license-token", Password: "license-key"},
			// The pod's credentials belong to whoever wrote the imagePullSecret; sending
			// them to the Deckhouse upstream would hand them to a party they were never
			// meant for. (Nothing is sent here either: the stub asks for no
			// authentication, and offering credentials to a registry that did not ask
			// would hand them to whatever is answering on that address.)
			relayed: false,
		},
		{
			name: "a target it holds none for gets the pod's own",
			ours: nil,
			// The only way a private third-party image can be pulled once the agent owns
			// the fallback. The credentials reach the agent at all because the kubelet
			// leaves the server address unset, so containerd's per-host check is skipped.
			relayed: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target := (&registryStub{name: "target", body: "ok"}).start(t)

			original, err := http.NewRequest(http.MethodGet, "https://ignored/v2/one/manifests/v1", nil)
			require.NoError(t, err)
			original.Header.Set("Authorization", "Bearer the-pods-own-token")
			original.Header.Set("Cookie", "session=secret")
			original.Header.Set("Accept", "application/vnd.oci.image.manifest.v1+json")

			server := newServer(nil)
			response, err := server.attempt(context.Background(), original, &Target{
				Name:   "target",
				Scheme: registryv1alpha1.SchemeHTTP,
				Host:   target.host(t),
				Path:   "/v2/one/manifests/v1",
				Auth:   tt.ours,
			}, KindPassThrough)
			require.NoError(t, err)
			t.Cleanup(func() { _ = response.Body.Close() })

			headers := target.headers.Load().(http.Header)
			if tt.relayed {
				assert.Equal(t, "Bearer the-pods-own-token", headers.Get("Authorization"))
			} else {
				assert.Empty(t, headers.Get("Authorization"))
			}

			// Never, in either case: it says nothing to a registry and everything about the
			// client.
			assert.Empty(t, headers.Get("Cookie"))
			// And what the protocol needs always travels, since content negotiation decides
			// which manifest comes back.
			assert.Contains(t, headers.Get("Accept"), "oci.image.manifest")
		})
	}
}

// TestServeRelaysTheChallenge is the other half of a private pull: the client answers
// the target's challenge, and it can only do that if the challenge reaches it.
func TestServeRelaysTheChallenge(t *testing.T) {
	upstream := (&registryStub{
		name: "upstream", challenge: "basic", username: "user", password: "pass",
	}).start(t)

	spec := &registryv1alpha1.RegistryNodeSpec{
		Backends: []registryv1alpha1.Backend{
			// No credentials configured, so the agent has nothing of its own to offer and
			// the target's 401 comes straight back.
			insecureBackend(registryv1alpha1.BackendUpstream, upstream, t, "/deckhouse/ee", nil),
		},
	}

	response := pull(t, newServer(spec), constant.Host, "/v2/system/deckhouse/one/manifests/v1")

	assert.Equal(t, http.StatusUnauthorized, response.StatusCode)
	assert.Contains(t, response.Header.Get("WWW-Authenticate"), "Basic")
}

// TestServeTakesAPublicTokenUpstream is a public upstream with token authentication — the CE
// edition's own registry, or a Harbor, Nexus or Artifactory open to anonymous pulls — configured
// with no credentials. Whoever asks with none, the agent answers the challenge: a process on the
// node was told on `/v2/` that the agent wants no authentication and never answers one, and the
// container runtime answers it over its connection to the agent, which does not trust the
// upstream's own authority.
func TestServeTakesAPublicTokenUpstream(t *testing.T) {
	// upstreamAddress stands for the upstream's own host, known only once it is listening.
	const upstreamAddress = "the upstream's own address"

	tests := []struct {
		name string
		// namespace is the client's `ns`: none for a process on the node, a registry for the runtime.
		namespace string
		path      string
		// scope is what the token must be asked for: the repository on the upstream, after the
		// path was rewritten for it.
		scope string
	}{
		{
			name:  "a process asking for a module source under the image set",
			path:  "/v2/system/deckhouse/modules/tags/list",
			scope: "repository:deckhouse/ce/modules:pull",
		},
		{
			name:  "a process asking for a repository beside the image set",
			path:  "/v2/flant/modules/tags/list",
			scope: "repository:flant/modules:pull",
		},
		{
			name:      "the runtime pulling by the in-cluster address",
			namespace: constant.Host,
			path:      "/v2/system/deckhouse/one/manifests/v1",
			scope:     "repository:deckhouse/ce/one:pull",
		},
		{
			name:      "the runtime pulling by the upstream's own address",
			namespace: upstreamAddress,
			path:      "/v2/deckhouse/ce/one/manifests/v1",
			scope:     "repository:deckhouse/ce/one:pull",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			upstream := (&registryStub{name: "upstream", challenge: "bearer", public: true, body: "content"}).start(t)
			server := newServer(&registryv1alpha1.RegistryNodeSpec{
				Backends: []registryv1alpha1.Backend{
					insecureBackend(registryv1alpha1.BackendUpstream, upstream, t, "/deckhouse/ce", nil),
				},
			})
			namespace := tt.namespace
			if namespace == upstreamAddress {
				namespace = upstream.host(t)
			}

			for range 2 {
				response := pull(t, server, namespace, tt.path)
				require.Equal(t, http.StatusOK, response.StatusCode)
				assert.Equal(t, "content", bodyOf(t, response))
			}

			assert.Equal(t, []string{tt.scope}, upstream.scopes.Load().([]string),
				"one token, for the repository the request went to, kept for the next request")
		})
	}
}

// TestServeTakesAPrivateAuthorityUpstreamForTheRuntime is the pull a node could not make at all: an
// upstream open to anonymous pulls behind a private authority — a corporate Harbor, Nexus or
// Artifactory — with its token service behind the same one, configured with `ca` and no credentials.
// The runtime trusts the agent's authority and the system's, never the upstream's, so a challenge
// relayed to it ended in a certificate error at the token service. The agent holds the authority, and
// answers it.
func TestServeTakesAPrivateAuthorityUpstreamForTheRuntime(t *testing.T) {
	upstream := (&registryStub{name: "upstream", challenge: "bearer", public: true, body: "manifest", tls: true}).start(t)
	authority := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: upstream.server.Certificate().Raw})
	server := newServer(&registryv1alpha1.RegistryNodeSpec{
		Backends: []registryv1alpha1.Backend{{
			Name: registryv1alpha1.BackendUpstream,
			Endpoint: registryv1alpha1.Endpoint{
				Scheme: registryv1alpha1.SchemeHTTPS,
				Host:   upstream.host(t),
				Path:   "/deckhouse/ce",
				CA:     string(authority),
			},
		}},
	})

	response := pull(t, server, constant.Host, "/v2/system/deckhouse/one/manifests/v1")

	require.Equal(t, http.StatusOK, response.StatusCode)
	assert.Equal(t, "manifest", bodyOf(t, response))
	assert.Equal(t, []string{"repository:deckhouse/ce/one:pull"}, upstream.scopes.Load().([]string))
}

// TestServeTakesAPublicTokenUpstreamOnHead is how the Deckhouse controller resolves a digest: a 401 to
// HEAD has no body, only the challenge, and the anonymous answer has to work from that alone.
func TestServeTakesAPublicTokenUpstreamOnHead(t *testing.T) {
	upstream := (&registryStub{name: "upstream", challenge: "bearer", public: true}).start(t)
	server := newServer(&registryv1alpha1.RegistryNodeSpec{
		Backends: []registryv1alpha1.Backend{
			insecureBackend(registryv1alpha1.BackendUpstream, upstream, t, "/deckhouse/ce", nil),
		},
	})
	front := httptest.NewServer(server.Handler())
	t.Cleanup(front.Close)

	request, err := http.NewRequest(http.MethodHead,
		front.URL+"/v2/system/deckhouse/release-channel/manifests/stable", nil)
	require.NoError(t, err)
	response, err := http.DefaultClient.Do(request)
	require.NoError(t, err)
	t.Cleanup(func() { _ = response.Body.Close() })

	assert.Equal(t, http.StatusOK, response.StatusCode)
	assert.Equal(t, "sha256:upstream", response.Header.Get("Docker-Content-Digest"))
	assert.Equal(t, []string{"repository:deckhouse/ce/release-channel:pull"}, upstream.scopes.Load().([]string))
}

// TestServeFallsBackToAPublicTokenUpstreamAnonymously is a layout with the cache: a process is served by
// the store with the agent's credentials, and when the store fails, the public upstream behind it is
// asked anonymously, with a token.
func TestServeFallsBackToAPublicTokenUpstreamAnonymously(t *testing.T) {
	storage := (&registryStub{
		name: "storage", challenge: "basic", username: "user", password: "pass", status: http.StatusServiceUnavailable,
	}).start(t)
	upstream := (&registryStub{name: "upstream", challenge: "bearer", public: true, body: "tags"}).start(t)
	server := newServer(&registryv1alpha1.RegistryNodeSpec{
		Backends: []registryv1alpha1.Backend{
			insecureBackend(registryv1alpha1.BackendStorage, storage, t, constant.Path,
				&registryv1alpha1.Auth{Username: "user", Password: "pass"}),
			insecureBackend(registryv1alpha1.BackendUpstream, upstream, t, "/deckhouse/ce", nil),
		},
	})

	response := pull(t, server, "", "/v2/system/deckhouse/modules/tags/list")

	require.Equal(t, http.StatusOK, response.StatusCode)
	assert.Equal(t, "tags", bodyOf(t, response))
	assert.NotEmpty(t, storage.asked(), "the store is asked first")
	assert.Equal(t, []string{"repository:deckhouse/ce/modules:pull"}, upstream.scopes.Load().([]string))
}

// TestServeLeavesAThirdPartyChallengeToTheRuntime is the other side of
// TestServeTakesAPublicTokenUpstream: a registry the image set does not live on — here one routed by an
// additional route — is the runtime's to answer, with the pod's pull secret where there is one, so the
// agent does not stand in for it.
func TestServeLeavesAThirdPartyChallengeToTheRuntime(t *testing.T) {
	upstream := (&registryStub{name: "upstream", body: "manifest"}).start(t)
	other := (&registryStub{name: "other", challenge: "bearer", public: true, body: "manifest"}).start(t)
	server := newServer(&registryv1alpha1.RegistryNodeSpec{
		Backends: []registryv1alpha1.Backend{
			insecureBackend(registryv1alpha1.BackendUpstream, upstream, t, "/deckhouse/ce", nil),
		},
		AdditionalRoutes: []registryv1alpha1.Route{{
			Match:    "images.example.com",
			Endpoint: registryv1alpha1.Endpoint{Scheme: registryv1alpha1.SchemeHTTP, Host: other.host(t)},
		}},
	})

	response := pull(t, server, "images.example.com", "/v2/library/one/manifests/v1")

	assert.Equal(t, http.StatusUnauthorized, response.StatusCode)
	assert.Contains(t, response.Header.Get("WWW-Authenticate"), "Bearer")
	assert.Zero(t, other.tokens.Load())
}

// TestServeLeavesAChallengeToAProcessWithCredentials keeps the agent's anonymous answer from taking
// anything away from a process on the node: what it brings is passed on, and a challenge the agent
// cannot answer reaches it as before.
func TestServeLeavesAChallengeToAProcessWithCredentials(t *testing.T) {
	tests := []struct {
		name string
		// public has the token service issue a token to anyone.
		public bool
		// authorization is what the client sends, empty for nothing.
		authorization string
		// exchanged says whether the agent asks for an anonymous token.
		exchanged bool
	}{
		{
			// Its own credentials are the only way into a private upstream the cluster was given no
			// account for; an anonymous token in their place would lock it out.
			name:          "a process with credentials gets the challenge and keeps its own",
			public:        true,
			authorization: "Bearer the-pods-own-token",
		},
		{
			// A refusal of an anonymous token is answered as before the agent asked for one: with the
			// upstream's challenge, not a 502, and with no failover state changed.
			name:      "a private upstream refusing an anonymous token relays its challenge",
			exchanged: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			upstream := (&registryStub{
				name: "upstream", challenge: "bearer", public: tt.public, username: "user", password: "pass",
			}).start(t)
			server := newServer(&registryv1alpha1.RegistryNodeSpec{
				Backends: []registryv1alpha1.Backend{
					insecureBackend(registryv1alpha1.BackendUpstream, upstream, t, "/deckhouse/ee", nil),
				},
			})

			front := httptest.NewServer(server.Handler())
			t.Cleanup(front.Close)
			request, err := http.NewRequest(http.MethodGet, front.URL+"/v2/system/deckhouse/one/manifests/v1", nil)
			require.NoError(t, err)
			if tt.authorization != "" {
				request.Header.Set("Authorization", tt.authorization)
			}
			response, err := http.DefaultClient.Do(request)
			require.NoError(t, err)
			t.Cleanup(func() { _ = response.Body.Close() })

			assert.Equal(t, http.StatusUnauthorized, response.StatusCode)
			assert.Contains(t, response.Header.Get("WWW-Authenticate"), "Bearer")
			assert.Equal(t, tt.authorization, upstream.headers.Load().(http.Header).Get("Authorization"))
			if tt.exchanged {
				assert.Positive(t, upstream.tokens.Load())
			} else {
				assert.Zero(t, upstream.tokens.Load())
			}
			assert.Equal(t, []string{"Upstream"}, server.Usable([]string{"Upstream"}),
				"a refusal is an answer, not a failed target")
		})
	}
}

// TestServeRelaysARefusalOfAnAnonymousToken is a token service that issues a token to anyone and a
// repository the token grants nothing on, as Docker Hub does for a private one. The refusal of the
// token reaches the process as the challenge did before the agent answered it: a 401, not a 502, and
// the upstream is not held to have failed.
func TestServeRelaysARefusalOfAnAnonymousToken(t *testing.T) {
	upstream := (&registryStub{
		name: "upstream", challenge: "bearer", public: true,
		answer: func(string) (int, string) { return http.StatusUnauthorized, "" },
	}).start(t)
	server := newServer(&registryv1alpha1.RegistryNodeSpec{
		Backends: []registryv1alpha1.Backend{
			insecureBackend(registryv1alpha1.BackendUpstream, upstream, t, "/deckhouse/ce", nil),
		},
	})

	response := pull(t, server, "", "/v2/system/deckhouse/one/manifests/v1")

	assert.Equal(t, http.StatusUnauthorized, response.StatusCode)
	assert.Equal(t, int32(1), upstream.tokens.Load())
	assert.Equal(t, "Bearer issued-upstream", upstream.headers.Load().(http.Header).Get("Authorization"),
		"the request was asked again with the token")
	assert.Equal(t, []string{"Upstream"}, server.Usable([]string{"Upstream"}))
}

func TestServePassesThroughAnUnconfiguredRegistry(t *testing.T) {
	other := (&registryStub{name: "other", body: "somebody-elses-image"}).start(t)

	spec := &registryv1alpha1.RegistryNodeSpec{
		Backends: []registryv1alpha1.Backend{{
			Name:     registryv1alpha1.BackendStorage,
			Endpoint: registryv1alpha1.Endpoint{Host: constant.Host, Path: constant.Path},
		}},
	}

	// The agent is on the path of every pull on the node, so a registry nobody
	// configured has to keep working. Pass-through assumes HTTPS, so this exercises the
	// routing rather than the transfer.
	decision, err := Resolve(other.host(t), "/v2/library/nginx/manifests/latest", spec, self)
	require.NoError(t, err)
	require.Equal(t, KindPassThrough, decision.Kind)
	assert.Equal(t, "/v2/library/nginx/manifests/latest", decision.Targets[0].Path)
}

func TestServeRefusesWhatItCannotRoute(t *testing.T) {
	server := newServer(&registryv1alpha1.RegistryNodeSpec{})

	// No namespace: something other than the runtime is talking to the agent.
	front := httptest.NewServer(server.Handler())
	t.Cleanup(front.Close)

	response, err := http.Get(front.URL + "/v2/one/manifests/v1")
	require.NoError(t, err)
	t.Cleanup(func() { _ = response.Body.Close() })
	assert.Equal(t, http.StatusBadGateway, response.StatusCode)

	// Naming the agent itself, which would loop.
	looping := pull(t, server, self, "/v2/one/manifests/v1")
	assert.Equal(t, http.StatusBadGateway, looping.StatusCode)
	assert.Contains(t, bodyOf(t, looping), "loop")
}

// TestServeHonoursTheResponseTimeout keeps a hung registry from holding the pull for as
// long as it likes: a fallback that never gets tried is not a fallback.
func TestServeHonoursTheResponseTimeout(t *testing.T) {
	slow := (&registryStub{name: "slow", delay: 2 * time.Second}).start(t)
	fast := (&registryStub{name: "fast", body: "from-the-fast-one"}).start(t)

	spec := &registryv1alpha1.RegistryNodeSpec{
		Backends: []registryv1alpha1.Backend{
			insecureBackend(registryv1alpha1.BackendStorage, slow, t, constant.Path, nil),
			insecureBackend(registryv1alpha1.BackendUpstream, fast, t, "/deckhouse/ee", nil),
		},
	}

	server := newServer(spec)
	server.ResponseTimeout = 200 * time.Millisecond

	started := time.Now()
	response := pull(t, server, constant.Host, "/v2/system/deckhouse/one/manifests/v1")

	assert.Equal(t, http.StatusOK, response.StatusCode)
	assert.Equal(t, "from-the-fast-one", bodyOf(t, response))
	assert.Less(t, time.Since(started), 2*time.Second)
}

// TestServeCarriesATransferSlowerThanTheResponseTimeout is the reason the deadline is
// split by phase at all.
//
// A container disk of a virtual machine is tens of gigabytes, and on a slow link it is
// on the wire for far longer than any registry is given to answer. Under one deadline
// over the whole attempt the two are the same number, and it cannot be both short enough
// to detect a dead registry and long enough to carry the image — so the image is what
// gets cut, every time, at exactly the same point.
func TestServeCarriesATransferSlowerThanTheResponseTimeout(t *testing.T) {
	const chunks = 20

	blobs := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusOK)
		for i := 0; i < chunks; i++ {
			_, _ = writer.Write([]byte("x"))
			writer.(http.Flusher).Flush()
			time.Sleep(20 * time.Millisecond)
		}
	}))
	t.Cleanup(blobs.Close)

	parsed, err := url.Parse(blobs.URL)
	require.NoError(t, err)

	spec := &registryv1alpha1.RegistryNodeSpec{
		Backends: []registryv1alpha1.Backend{{
			Name: registryv1alpha1.BackendStorage,
			Endpoint: registryv1alpha1.Endpoint{
				Scheme: registryv1alpha1.SchemeHTTP, Host: parsed.Host, Path: constant.Path,
			},
		}},
	}

	server := newServer(spec)
	// Shorter than the transfer takes, which is the whole point: it is a deadline on
	// answering, and the answer came long ago.
	server.ResponseTimeout = 100 * time.Millisecond
	server.IdleTimeout = time.Second

	started := time.Now()
	response := pull(t, server, constant.Host, "/v2/system/deckhouse/one/blobs/sha256:abc")
	require.Equal(t, http.StatusOK, response.StatusCode)

	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	assert.Len(t, body, chunks)
	assert.Greater(t, time.Since(started), server.ResponseTimeout,
		"the transfer outlasted the response timeout, which is what it is allowed to do")
}

// TestServeAbandonsAStalledTransfer is the other half: a transfer that stops producing
// anything must not be held open by the same rule that lets a slow one run.
func TestServeAbandonsAStalledTransfer(t *testing.T) {
	release := make(chan struct{})

	blobs := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusOK)
		// Enough to overflow the response buffer on the way out, so the client is
		// actually reading a body when the upstream goes quiet. A handful of bytes would
		// still be sitting in the proxy's buffer, and the stall would arrive as a request
		// that never produced a response at all.
		_, _ = writer.Write(make([]byte, 64<<10))
		writer.(http.Flusher).Flush()
		<-release
	}))
	// Registered in this order so that they run in the other one: Close waits for the
	// handler above to return, and it only returns once the channel is closed.
	t.Cleanup(blobs.Close)
	t.Cleanup(func() { close(release) })

	parsed, err := url.Parse(blobs.URL)
	require.NoError(t, err)

	spec := &registryv1alpha1.RegistryNodeSpec{
		Backends: []registryv1alpha1.Backend{{
			Name: registryv1alpha1.BackendStorage,
			Endpoint: registryv1alpha1.Endpoint{
				Scheme: registryv1alpha1.SchemeHTTP, Host: parsed.Host, Path: constant.Path,
			},
		}},
	}

	server := newServer(spec)
	server.ResponseTimeout = 5 * time.Second
	server.IdleTimeout = 200 * time.Millisecond

	response := pull(t, server, constant.Host, "/v2/system/deckhouse/one/blobs/sha256:abc")
	require.Equal(t, http.StatusOK, response.StatusCode)

	started := time.Now()
	// The status line is long gone, so the stall can only be reported as a body that
	// ends where it should not. That is what the runtime retries on.
	_, err = io.ReadAll(response.Body)
	assert.Error(t, err)
	assert.Less(t, time.Since(started), 5*time.Second)
}

// TestServeStreamsWithoutBuffering matters because a layer can be gigabytes and the
// agent runs on every node.
func TestServeStreamsWithoutBuffering(t *testing.T) {
	const size = 1 << 20

	blobs := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusOK)
		_, _ = io.Copy(writer, io.LimitReader(zeroes{}, size))
	}))
	t.Cleanup(blobs.Close)

	parsed, err := url.Parse(blobs.URL)
	require.NoError(t, err)

	spec := &registryv1alpha1.RegistryNodeSpec{
		Backends: []registryv1alpha1.Backend{{
			Name: registryv1alpha1.BackendStorage,
			Endpoint: registryv1alpha1.Endpoint{
				Scheme: registryv1alpha1.SchemeHTTP, Host: parsed.Host, Path: constant.Path,
			},
		}},
	}

	response := pull(t, newServer(spec), constant.Host, "/v2/system/deckhouse/one/blobs/sha256:abc")
	require.Equal(t, http.StatusOK, response.StatusCode)

	transferred, err := io.Copy(io.Discard, response.Body)
	require.NoError(t, err)
	assert.EqualValues(t, size, transferred)
}

type zeroes struct{}

func (zeroes) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 0
	}
	return len(p), nil
}

func TestParseChallenge(t *testing.T) {
	tests := []struct {
		name       string
		header     string
		wantNil    bool
		wantScheme string
		wantRealm  string
	}{
		{name: "empty", header: "", wantNil: true},
		{
			name:       "bearer",
			header:     `Bearer realm="https://auth.example.com/token",service="registry"`,
			wantScheme: schemeBearer,
			wantRealm:  "https://auth.example.com/token",
		},
		{name: "basic", header: `Basic realm="registry"`, wantScheme: schemeBasic},
		{name: "lowercase", header: `bearer realm="https://auth/token"`, wantScheme: schemeBearer, wantRealm: "https://auth/token"},
		// Nothing to exchange against.
		{name: "bearer without a realm", header: `Bearer service="registry"`, wantNil: true},
		{name: "unsupported", header: "Negotiate", wantNil: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseChallenge(tt.header)
			if tt.wantNil {
				assert.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			assert.Equal(t, tt.wantScheme, got.scheme)
			assert.Equal(t, tt.wantRealm, got.realm)
		})
	}
}

func TestChallengeTokenURL(t *testing.T) {
	got, err := (&challenge{
		scheme: schemeBearer, realm: "https://auth.example.com/token", service: "registry.example.com",
	}).tokenURL("repository:deckhouse/ee/one:pull")
	require.NoError(t, err)

	parsed, err := url.Parse(got)
	require.NoError(t, err)
	assert.Equal(t, "repository:deckhouse/ee/one:pull", parsed.Query().Get("scope"))
	assert.Equal(t, "registry.example.com", parsed.Query().Get("service"))

	_, err = (&challenge{realm: "/relative"}).tokenURL("scope")
	assert.Error(t, err)
}

func TestServerClientRejectsABadCertificateAuthority(t *testing.T) {
	_, err := newServer(nil).client("this is not a certificate", false)
	require.Error(t, err)
	_, err = newServer(nil).client("this is not a certificate", true)
	require.Error(t, err)

	// And a good one is cached, since building it parses a bundle and that would
	// otherwise happen on every layer of every image.
	server := newServer(nil)
	first, err := server.client("", false)
	require.NoError(t, err)
	second, err := server.client("", false)
	require.NoError(t, err)
	assert.Same(t, first, second)

	// The blob client is a client of its own, cached the same way.
	bulk, err := server.client("", true)
	require.NoError(t, err)
	again, err := server.client("", true)
	require.NoError(t, err)
	assert.Same(t, bulk, again)
	assert.NotSame(t, first, bulk)
}

func TestServingReportsTheListener(t *testing.T) {
	server := newServer(nil)
	assert.False(t, server.Serving())
}

func TestLayoutFunc(t *testing.T) {
	spec := &registryv1alpha1.RegistryNodeSpec{Cache: true}
	assert.Same(t, spec, LayoutFunc(func() *registryv1alpha1.RegistryNodeSpec { return spec }).Current())
}

func TestSplitAPIPathOnTheProxiedShape(t *testing.T) {
	// Sanity: the paths the stubs are asked for are the ones routing produced.
	repository, remainder, err := splitAPIPath("/v2/deckhouse/ee/one/blobs/sha256:abc")
	require.NoError(t, err)
	assert.Equal(t, "deckhouse/ee/one", repository)
	assert.True(t, strings.HasPrefix(remainder, "/blobs/"))
}

// TestServeTriesTheNextRegistryWhenOursAreRefused is the other half of the challenge rule,
// and the half that a cluster ran into.
//
// Where the agent supplies credentials, they are the only ones that can work: the client has
// none for the in-cluster address and was never meant to. So a refusal there is a fact about
// that backend, and the next one — which serves the same image set — has to be asked.
//
// What made this worth a test is how the failure looked without it. The cache refused a
// repository, the agent handed the refusal to containerd, and containerd did what a client
// does with a challenge: it went to the token endpoint the challenge named, which is the
// storage's own address, and failed to verify a certificate from an authority it has no
// reason to hold. Every image in the cluster stopped being pullable, the error named TLS and
// an address nothing should have contacted, and the upstream that would have served it was
// never asked.
func TestServeTriesTheNextRegistryWhenOursAreRefused(t *testing.T) {
	// A cache that refuses what the agent offers, and an upstream that accepts it.
	cache := (&registryStub{
		name: "cache", challenge: "bearer", username: "someone-else", password: "another-secret",
	}).start(t)
	upstream := (&registryStub{
		name: "upstream", challenge: "bearer", username: "license-token", password: "license-key",
		body: "from-the-upstream",
	}).start(t)

	credentials := &registryv1alpha1.Auth{Username: "license-token", Password: "license-key"}
	spec := &registryv1alpha1.RegistryNodeSpec{
		Cache: true,
		Backends: []registryv1alpha1.Backend{
			insecureBackend(registryv1alpha1.BackendStorage, cache, t, constant.Path, credentials),
			insecureBackend(registryv1alpha1.BackendUpstream, upstream, t, "/deckhouse/ee", credentials),
		},
	}

	response := pull(t, newServer(spec), constant.Host, "/v2/system/deckhouse/one/manifests/v1")

	assert.Equal(t, http.StatusOK, response.StatusCode)
	assert.Equal(t, "from-the-upstream", bodyOf(t, response))
	assert.Empty(t, response.Header.Get("WWW-Authenticate"),
		"a challenge the client cannot answer must not reach it: acting on it takes the "+
			"client away from the agent, to a host it has no reason to trust")
}

// TestServeReportsWhenEveryRegistryRefusesUs is what the client sees when there is no
// backend left. A challenge would send it somewhere it cannot get to; the status has to say
// that the registries were asked and refused.
func TestServeReportsWhenEveryRegistryRefusesUs(t *testing.T) {
	cache := (&registryStub{
		name: "cache", challenge: "bearer", username: "someone-else", password: "another-secret",
	}).start(t)

	spec := &registryv1alpha1.RegistryNodeSpec{
		Cache: true,
		Backends: []registryv1alpha1.Backend{
			insecureBackend(registryv1alpha1.BackendStorage, cache, t, constant.Path,
				&registryv1alpha1.Auth{Username: "registry-ro", Password: "read-secret"}),
		},
	}

	response := pull(t, newServer(spec), constant.Host, "/v2/system/deckhouse/one/manifests/v1")

	assert.Equal(t, http.StatusBadGateway, response.StatusCode)
	assert.Empty(t, response.Header.Get("WWW-Authenticate"))
}

// TestServeAsksForATokenForTheRepositoryItIsGoingTo is the bug this scope exists to prevent.
//
// A backend serves the same images under its own prefix, so the path is rewritten for it — and
// the token has to be asked for under that prefix too. Asked for the client's repository
// instead, the token comes back issued for a repository the target has never heard of, and the
// target answers `insufficient_scope`: with valid credentials, for an image that is right
// there.
//
// The defect hides for as long as that 401 is handed back to the container runtime, which then
// authenticates with the pod's pull secret and succeeds: the agent's own credentials are never
// what makes a pull work until the first pull that has to rely on them, and that one fails on
// every node at once.
func TestServeAsksForATokenForTheRepositoryItIsGoingTo(t *testing.T) {
	upstream := (&registryStub{
		name: "upstream", challenge: "bearer", username: "license-token", password: "license-key",
		body: "from-the-upstream",
	}).start(t)

	spec := &registryv1alpha1.RegistryNodeSpec{
		Backends: []registryv1alpha1.Backend{
			insecureBackend(registryv1alpha1.BackendUpstream, upstream, t, "/deckhouse/ee",
				&registryv1alpha1.Auth{Username: "license-token", Password: "license-key"}),
		},
	}

	response := pull(t, newServer(spec), constant.Host, "/v2/system/deckhouse/one/manifests/v1")
	require.Equal(t, http.StatusOK, response.StatusCode)
	assert.Equal(t, "from-the-upstream", bodyOf(t, response))

	scopes := upstream.scopes.Load().([]string)
	require.NotEmpty(t, scopes, "no token was asked for at all")
	assert.Equal(t, "repository:deckhouse/ee/one:pull", scopes[0],
		"the token must name the repository the request is going to, not the one the client asked for")
}

// TestServeAsksForTheWholeRepositoryWhenThatIsTheImage covers the platform's own images, whose
// repository IS the prefix: the scope has to be the prefix itself, with nothing under it.
func TestServeAsksForTheWholeRepositoryWhenThatIsTheImage(t *testing.T) {
	upstream := (&registryStub{
		name: "upstream", challenge: "bearer", username: "license-token", password: "license-key",
		body: "from-the-upstream",
	}).start(t)

	spec := &registryv1alpha1.RegistryNodeSpec{
		Backends: []registryv1alpha1.Backend{
			insecureBackend(registryv1alpha1.BackendUpstream, upstream, t, "/deckhouse/ee",
				&registryv1alpha1.Auth{Username: "license-token", Password: "license-key"}),
		},
	}

	response := pull(t, newServer(spec), constant.Host, "/v2/system/deckhouse/manifests/sha256:abc")
	require.Equal(t, http.StatusOK, response.StatusCode)

	scopes := upstream.scopes.Load().([]string)
	require.NotEmpty(t, scopes)
	assert.Equal(t, "repository:deckhouse/ee:pull", scopes[0])
}

// TestServePassesTheQueryOn: the pagination cursor reaches the registry, `ns` does not. Without the
// query every page was the first, and module discovery hung past a hundred modules.
func TestServePassesTheQueryOn(t *testing.T) {
	upstream := (&registryStub{name: "upstream", body: `{"tags":["virtualization-transfer"]}`}).start(t)

	spec := &registryv1alpha1.RegistryNodeSpec{
		Backends: []registryv1alpha1.Backend{
			insecureBackend(registryv1alpha1.BackendUpstream, upstream, t, "/deckhouse/ee", nil),
		},
	}

	front := httptest.NewServer(newServer(spec).Handler())
	t.Cleanup(front.Close)

	response, err := http.Get(front.URL + "/v2/system/deckhouse/modules/tags/list" +
		"?ns=" + url.QueryEscape(constant.Host) + "&last=virtualization&n=100")
	require.NoError(t, err)
	t.Cleanup(func() { _ = response.Body.Close() })

	assert.Equal(t, http.StatusOK, response.StatusCode)
	assert.Equal(t, []string{"/v2/deckhouse/ee/modules/tags/list"}, upstream.asked())
	assert.Equal(t, []string{"last=virtualization&n=100"}, upstream.queries.Load().([]string),
		"the cursor reaches the registry, and `ns`, which is the runtime's, does not")
}

// TestPaginationLeadsBackToThisProxy is the header a client follows, and it used to lead somewhere
// this proxy does not serve.
//
// A registry paginates a tag listing by handing out the next page's URL, built from ITS OWN repository
// name. This proxy rewrites the repository on the way out, so unless it rewrites it back on the way in,
// the client's next request names the upstream repository — which the proxy then prefixes again.
//
// The answer to such a request is `NAME_UNKNOWN` for a repository nobody asked about, with the
// upstream prefix applied twice. Everything that pages through a listing hits it — module release
// lists among them — so the cluster stops converging.
func TestPaginationLeadsBackToThisProxy(t *testing.T) {
	const (
		requested = "/v2/system/deckhouse/modules/ingress-nginx/tags/list"
		sent      = "/v2/sys/deckhouse-oss/modules/ingress-nginx/tags/list"
		cursor    = "?last=1771f355d5aad2c66cccee098168bdfba1f0091777b653b2087af1db&n=100"
	)

	for _, testcase := range []struct {
		name   string
		header string
		want   string
	}{
		{
			name:   "the next page comes back on the path the client used",
			header: "<" + sent + cursor + ">; rel=\"next\"",
			want:   "<" + requested + cursor + ">; rel=\"next\"",
		},
		{
			// The cursor is the upstream's own opaque token. Rewriting the path must not touch it.
			name:   "the cursor is left exactly as the upstream wrote it",
			header: "<" + sent + "?last=sys/deckhouse-oss-shaped-cursor&n=1>; rel=\"next\"",
			want:   "<" + requested + "?last=sys/deckhouse-oss-shaped-cursor&n=1>; rel=\"next\"",
		},
		{
			name:   "a header naming something else is left alone",
			header: "</v2/other/repository/tags/list?n=1>; rel=\"next\"",
			want:   "</v2/other/repository/tags/list?n=1>; rel=\"next\"",
		},
		{
			name:   "an absolute HTTPS link drops the upstream origin so the client stays on the proxy",
			header: "<https://registry.example:5080" + sent + cursor + ">; rel=\"next\"",
			want:   "<" + requested + cursor + ">; rel=\"next\"",
		},
		{
			name:   "an absolute HTTP link drops the upstream origin",
			header: "<http://registry.example:5080" + sent + cursor + ">; rel=\"next\"",
			want:   "<" + requested + cursor + ">; rel=\"next\"",
		},
		{
			name:   "a scheme-relative link drops the upstream host",
			header: "<//registry.example:5080" + sent + cursor + ">; rel=\"next\"",
			want:   "<" + requested + cursor + ">; rel=\"next\"",
		},
		{
			name: "multiple absolute links in one header are all rewritten",
			header: "<https://registry.example:5080" + sent + "?n=100&last=prev>; rel=\"prev\", " +
				"<https://registry.example:5080" + sent + "?n=100&last=next>; rel=\"next\"",
			want: "<" + requested + "?n=100&last=prev>; rel=\"prev\", " +
				"<" + requested + "?n=100&last=next>; rel=\"next\"",
		},
		{
			name:   "an absolute link to another path is left alone",
			header: "<https://registry.example:5080/v2/other/repository/tags/list?n=1>; rel=\"next\"",
			want:   "<https://registry.example:5080/v2/other/repository/tags/list?n=1>; rel=\"next\"",
		},
		{
			name:   "quoted parameter values containing angle brackets and escaped quotes are left alone",
			header: "<https://registry.example:5080" + sent + cursor + ">; rel=\"next\"; title=\"say \\\"<https://registry.example:5080" + sent + ">\\\"\"",
			want:   "<" + requested + cursor + ">; rel=\"next\"; title=\"say \\\"<https://registry.example:5080" + sent + ">\\\"\"",
		},
		{
			name: "a comma and angle bracket in a quoted parameter do not hide the next link",
			header: `</v2/other/repository/tags/list?n=1>; rel="prev"; title="see, <example", ` +
				`<https://registry.example:5080` + sent + cursor + `>; rel="next"`,
			want: `</v2/other/repository/tags/list?n=1>; rel="prev"; title="see, <example", ` +
				`<` + requested + cursor + `>; rel="next"`,
		},
		{
			name: "a comma and URL in a quoted parameter are not another link",
			header: `<https://registry.example:5080` + sent + cursor + `>; rel="next"; ` +
				`title="see, <https://registry.example:5080` + sent + `>"`,
			want: `<` + requested + cursor + `>; rel="next"; ` +
				`title="see, <https://registry.example:5080` + sent + `>"`,
		},
		{
			name: "an escaped quote does not end a quoted parameter",
			header: `<https://registry.example:5080` + sent + cursor + `>; rel="next"; ` +
				`title="see \", <https://registry.example:5080` + sent + `>"`,
			want: `<` + requested + cursor + `>; rel="next"; ` +
				`title="see \", <https://registry.example:5080` + sent + `>"`,
		},
		{
			name:   "percent-encoded path bytes match and opaque encoded cursor survives",
			header: "<https://registry.example:5080/v2/sys/deckhouse-oss/modules/ingress%2Dnginx/tags/list?last=abc%2Bdef%2F1&n=100>; rel=\"next\"",
			want:   "<" + requested + "?last=abc%2Bdef%2F1&n=100>; rel=\"next\"",
		},
		{
			name:   "a malformed target URL is left alone",
			header: "<https://registry.example:5080" + sent + "%zz?n=1>; rel=\"next\"",
			want:   "<https://registry.example:5080" + sent + "%zz?n=1>; rel=\"next\"",
		},
	} {
		t.Run(testcase.name, func(t *testing.T) {
			if got := restorePath(testcase.header, requested, sent, ""); got != testcase.want {
				t.Fatalf("restorePath:\n  got  %s\n  want %s", got, testcase.want)
			}
		})
	}

	t.Run("the requested path is escaped without changing the opaque cursor", func(t *testing.T) {
		const encodedCursor = "?last=abc%2Bdef%2F1&n=100"
		header := `<https://registry.example:5080` + sent + encodedCursor + `>; rel="next"`
		want := `</v2/system/deckhouse/modules/my%20repo/tags/list` + encodedCursor + `>; rel="next"`

		got := restorePath(header, "/v2/system/deckhouse/modules/my repo/tags/list", sent, "")
		assert.Equal(t, want, got)
	})

	t.Run("an absolute link drops the upstream origin even when the path did not change", func(t *testing.T) {
		absoluteSamePath := "<https://registry.example:5080" + sent + cursor + ">; rel=\"next\""
		wantSamePath := "<" + sent + cursor + ">; rel=\"next\""

		if got := restorePath(absoluteSamePath, sent, sent, ""); got != wantSamePath {
			t.Fatalf("restorePath:\n  got  %s\n  want %s", got, wantSamePath)
		}
	})

	t.Run("a non-primary route keeps its namespace", func(t *testing.T) {
		const (
			path      = "/v2/team/app/tags/list"
			namespace = "other.example"
		)

		for _, testcase := range []struct {
			name   string
			header string
			want   string
		}{
			{
				name:   "absolute link with an opaque cursor",
				header: `<https://other.example` + path + `?last=abc%2Bdef&n=100>; rel="next"`,
				want:   `<` + path + `?last=abc%2Bdef&n=100&ns=other.example>; rel="next"`,
			},
			{
				name:   "absolute link without a query",
				header: `<https://other.example` + path + `>; rel="next"`,
				want:   `<` + path + `?ns=other.example>; rel="next"`,
			},
			{
				name:   "relative link with the same path",
				header: `<` + path + `?last=abc>; rel="next"`,
				want:   `<` + path + `?last=abc&ns=other.example>; rel="next"`,
			},
			{
				name:   "an existing namespace is not duplicated",
				header: `<https://other.example` + path + `?last=abc&ns=other.example>; rel="next"`,
				want:   `<` + path + `?last=abc&ns=other.example>; rel="next"`,
			},
			{
				name:   "a link to another path stays untouched",
				header: `</v2/other/tags/list?n=1>; rel="next"`,
				want:   `</v2/other/tags/list?n=1>; rel="next"`,
			},
		} {
			t.Run(testcase.name, func(t *testing.T) {
				assert.Equal(t, testcase.want, restorePath(testcase.header, path, path, namespace))
			})
		}
	})

	// And the degenerate cases: nothing to undo means nothing is touched.
	header := "<" + sent + cursor + ">; rel=\"next\""
	for _, testcase := range []struct{ requested, sent string }{
		{requested: "", sent: sent},
		{requested: requested, sent: ""},
		{requested: sent, sent: sent},
	} {
		if got := restorePath(header, testcase.requested, testcase.sent, ""); got != header {
			t.Fatalf("restorePath(%q, %q) rewrote a header it should not have: %s",
				testcase.requested, testcase.sent, got)
		}
	}
}

// TestServeTellsWhenTheStorageEndpointFails: the agent re-reads its layout on it, since a
// Storage endpoint that stopped is most often one the controller has already moved the node off.
// Only a failure of the endpoint itself counts. A 404 or a refusal of the credentials comes from
// a replica that is up, and the other backends have nothing to do with where the image set is.
func TestServeTellsWhenTheStorageEndpointFails(t *testing.T) {
	credentials := &registryv1alpha1.Auth{Username: "registry-ro", Password: "dh-test-secret-0123456789abcdef"}

	stopped := func(t *testing.T) *registryStub {
		stub := (&registryStub{name: "stopped"}).start(t)
		stub.server.Close()
		return stub
	}
	answering := func(status int) func(t *testing.T) *registryStub {
		return func(t *testing.T) *registryStub {
			return (&registryStub{name: "storage", status: status}).start(t)
		}
	}

	cases := []struct {
		name     string
		storage  func(t *testing.T) *registryStub
		auth     *registryv1alpha1.Auth
		upstream bool
		told     int32
	}{
		{name: "refused connection, air-gapped", storage: stopped, told: 1},
		{name: "refused connection, with an upstream behind", storage: stopped, upstream: true, told: 1},
		{name: "refused connection at the token exchange", storage: stopped, auth: credentials, told: 1},
		{name: "server error, air-gapped", storage: answering(http.StatusServiceUnavailable), told: 1},
		{
			name: "server error, with an upstream behind", storage: answering(http.StatusBadGateway),
			upstream: true, told: 1,
		},
		{name: "missing image", storage: answering(http.StatusNotFound), told: 0},
		{name: "served", storage: answering(http.StatusOK), told: 0},
		{
			name: "credentials refused",
			storage: func(t *testing.T) *registryStub {
				return (&registryStub{
					name: "storage", challenge: "bearer", username: "someone-else", password: "dh-test-secret-012345678",
				}).start(t)
			},
			auth: credentials, told: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			backends := []registryv1alpha1.Backend{
				insecureBackend(registryv1alpha1.BackendStorage, tc.storage(t), t, constant.Path, tc.auth),
			}
			if tc.upstream {
				upstream := (&registryStub{name: "upstream", body: "from-the-upstream"}).start(t)
				backends = append(backends, insecureBackend(registryv1alpha1.BackendUpstream, upstream, t, "/deckhouse/ee", nil))
			}

			server := newServer(&registryv1alpha1.RegistryNodeSpec{Cache: true, Backends: backends})
			var told atomic.Int32
			server.StorageFailed = func() { told.Add(1) }

			response := pull(t, server, constant.Host, "/v2/system/deckhouse/one/manifests/v1")
			_ = bodyOf(t, response)

			assert.Equal(t, tc.told, told.Load())
		})
	}
}

// TestServeDoesNotBlameTheStorageEndpointForOthers: an upstream failing, or a route whose host
// happens to be called after the backend, says nothing about where the image set is.
func TestServeDoesNotBlameTheStorageEndpointForOthers(t *testing.T) {
	failing := (&registryStub{name: "failing", status: http.StatusServiceUnavailable}).start(t)

	spec := &registryv1alpha1.RegistryNodeSpec{
		Backends: []registryv1alpha1.Backend{
			insecureBackend(registryv1alpha1.BackendUpstream, failing, t, "/deckhouse/ee", nil),
		},
		AdditionalRoutes: []registryv1alpha1.Route{{
			Match: string(registryv1alpha1.BackendStorage),
			Endpoint: registryv1alpha1.Endpoint{
				Scheme: registryv1alpha1.SchemeHTTP,
				Host:   failing.host(t),
			},
		}},
	}

	server := newServer(spec)
	var told atomic.Int32
	server.StorageFailed = func() { told.Add(1) }

	_ = bodyOf(t, pull(t, server, constant.Host, "/v2/system/deckhouse/one/manifests/v1"))
	_ = bodyOf(t, pull(t, server, string(registryv1alpha1.BackendStorage), "/v2/library/one/manifests/v1"))

	assert.Zero(t, told.Load())
	assert.Len(t, failing.asked(), 2, "both requests reached the failing registry")
}

// TestUnreachableTellsTheTargetFromTheRest: only a failure on the wire says the target may have
// stopped. A request that could not be built, or one the client gave up on, says nothing about
// it, and must not send the agent to re-read its layout.
func TestUnreachableTellsTheTargetFromTheRest(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	dial := &url.Error{Op: "Get", URL: "https://10.0.0.2:5001/v2/", Err: errors.New("connect: connection refused")}
	_, parse := url.Parse("https://10.0.0.2:5001/%zz")
	require.Error(t, parse)

	cases := []struct {
		name string
		ctx  context.Context
		err  error
		want bool
	}{
		{name: "refused connection", ctx: context.Background(), err: dial, want: true},
		{
			name: "refused connection at the token exchange", ctx: context.Background(),
			err: fmt.Errorf("obtaining a token from https://10.0.0.2:5051/auth: %w", dial), want: true,
		},
		{name: "refused connection after the client gave up", ctx: cancelled, err: dial, want: false},
		{name: "a URL that does not parse", ctx: context.Background(), err: parse, want: false},
		{
			name: "credentials rejected", ctx: context.Background(),
			err: errors.New("https://10.0.0.2:5051/auth rejected the credentials with 401 Unauthorized"), want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, unreachable(tc.ctx, tc.err))
		})
	}
}

// The Flant module source as the cluster names it, and where the store and the upstream keep it.
const (
	flantManifest        = "/v2/flant/modules/console/manifests/v1.2.3"
	flantInStore         = "/v2/system/deckhouse/module-sources/flant/console/manifests/v1.2.3"
	flantInStorePrefix   = "/v2/system/deckhouse/module-sources/flant/"
	flantOnUpstream      = "/v2/flant/modules/console/manifests/v1.2.3"
	imageManifest        = "/v2/system/deckhouse/one/manifests/v1"
	flantStoreTokenScope = "repository:system/deckhouse/module-sources/flant/console:pull"
	imageStoreTokenScope = "repository:system/deckhouse/one:pull"
)

// flantLayout is a node with the cache: the store at the image set's own prefix, the upstream behind
// it at the edition's. Either may be nil, for a layout without it.
func flantLayout(t *testing.T, store, upstream *registryStub, storeAuth *registryv1alpha1.Auth) *registryv1alpha1.RegistryNodeSpec {
	t.Helper()

	spec := &registryv1alpha1.RegistryNodeSpec{Cache: true}
	if store != nil {
		spec.Backends = append(spec.Backends,
			insecureBackend(registryv1alpha1.BackendStorage, store, t, constant.Path, storeAuth))
	}
	if upstream != nil {
		spec.Backends = append(spec.Backends,
			insecureBackend(registryv1alpha1.BackendUpstream, upstream, t, "/deckhouse/fe", nil))
	}
	return spec
}

func withMetrics(server *Server) *Server {
	server.Metrics = metrics.New(prometheus.NewRegistry())
	return server
}

func failovers(server *Server, target, reason string) float64 {
	var metric dto.Metric
	if err := server.Metrics.Failovers.WithLabelValues(target, reason).Write(&metric); err != nil {
		return -1
	}

	return metric.GetCounter().GetValue()
}

// storeWithout is a store that serves the image set and answers status for the Flant source.
func storeWithout(status int) func(path string) (int, string) {
	return func(path string) (int, string) {
		if strings.HasPrefix(path, flantInStorePrefix) {
			return status, "the store's answer"
		}
		return http.StatusOK, "from-the-store"
	}
}

// TestServeReadsTheFlantSourceFromTheStore: the store keeps the Flant source where the syncer fills
// it, and what it holds is served from there, the upstream never asked.
func TestServeReadsTheFlantSourceFromTheStore(t *testing.T) {
	store := (&registryStub{name: "store", body: "from-the-store"}).start(t)
	upstream := (&registryStub{name: "upstream", body: "from-the-upstream"}).start(t)

	response := pull(t, newServer(flantLayout(t, store, upstream, nil)), constant.Host, flantManifest)

	assert.Equal(t, http.StatusOK, response.StatusCode)
	assert.Equal(t, "from-the-store", bodyOf(t, response))
	assert.Equal(t, []string{flantInStore}, store.asked())
	assert.Empty(t, upstream.asked())
}

// TestServeAsksTheUpstreamForWhatTheStoreLacksOfTheFlantSource: the upstream answers for the Flant
// source, the store only for what it holds. A replica not yet on the revision that fills the source on
// a miss answers 404 or 500 for anything the syncer did not copy — release channels among them — and
// neither may be the answer, nor held against the store for the image set.
func TestServeAsksTheUpstreamForWhatTheStoreLacksOfTheFlantSource(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusInternalServerError, http.StatusBadGateway} {
		t.Run(http.StatusText(status)+" from the store", func(t *testing.T) {
			store := (&registryStub{name: "store", answer: storeWithout(status)}).start(t)
			upstream := (&registryStub{name: "upstream", body: "from-the-upstream"}).start(t)

			server := withMetrics(newServer(flantLayout(t, store, upstream, nil)))
			var told atomic.Int32
			server.StorageFailed = func() { told.Add(1) }

			response := pull(t, server, constant.Host, flantManifest)
			assert.Equal(t, http.StatusOK, response.StatusCode)
			assert.Equal(t, "from-the-upstream", bodyOf(t, response))
			assert.Equal(t, []string{flantOnUpstream}, upstream.asked(), "beside the image set on its host")

			assert.Zero(t, told.Load(), "the store is up, and the layout has nothing to say about it")
			assert.Zero(t, failovers(server, string(registryv1alpha1.BackendStorage), metrics.ReasonServerError))
			assert.Equal(t, []string{"Storage", "Upstream"}, server.Usable([]string{"Storage", "Upstream"}))

			// Nor demoted: the image set is still asked of the store first.
			image := pull(t, server, constant.Host, imageManifest)
			assert.Equal(t, "from-the-store", bodyOf(t, image))
			assert.Equal(t, []string{flantInStore, imageManifest}, store.asked())
			assert.Equal(t, []string{flantOnUpstream}, upstream.asked())
		})
	}

	t.Run("missing from both", func(t *testing.T) {
		store := (&registryStub{name: "store", status: http.StatusNotFound}).start(t)
		upstream := (&registryStub{name: "upstream", status: http.StatusNotFound}).start(t)

		response := pull(t, newServer(flantLayout(t, store, upstream, nil)), constant.Host, flantManifest)
		assert.Equal(t, http.StatusNotFound, response.StatusCode)
		assert.Equal(t, "sha256:upstream", response.Header.Get("Docker-Content-Digest"), "the upstream's answer")
	})
}

// TestServeAnswersAnUpstreamOutageForTheFlantSourceAsBefore: with the store's miss passed over, the
// client hears what the upstream did. Kept back and relayed in the end, the miss turned an outage into
// "not found" — which Deckhouse takes for a module version that does not exist — where the client got
// a 502 while the upstream was the only target.
func TestServeAnswersAnUpstreamOutageForTheFlantSourceAsBefore(t *testing.T) {
	t.Run("unreachable", func(t *testing.T) {
		store := (&registryStub{name: "store", status: http.StatusNotFound}).start(t)
		upstream := (&registryStub{name: "upstream"}).start(t)
		upstream.server.Close()

		response := pull(t, newServer(flantLayout(t, store, upstream, nil)), constant.Host, flantManifest)
		assert.Equal(t, http.StatusBadGateway, response.StatusCode)
		assert.Contains(t, bodyOf(t, response), "no registry could be reached")
	})

	t.Run("failing", func(t *testing.T) {
		store := (&registryStub{name: "store", status: http.StatusNotFound}).start(t)
		upstream := (&registryStub{name: "upstream", status: http.StatusServiceUnavailable}).start(t)

		response := pull(t, newServer(flantLayout(t, store, upstream, nil)), constant.Host, flantManifest)
		assert.Equal(t, http.StatusServiceUnavailable, response.StatusCode, "the last target's own failure")
	})
}

// TestServeForgetsATokenTheStoreRefusedForTheFlantSource: the store refuses a Flant request — its token
// key replaced, or a replica that predates its mapping of the source passing on the upstream's refusal.
// The request goes on to the upstream, and the refused token is not offered again: kept, it would be
// refused on every Flant request until it expired, the source served from the upstream meanwhile, or
// not at all while that is down. The store is not marked failing: the refusal says nothing about the
// image set, whose own requests decide that.
func TestServeForgetsATokenTheStoreRefusedForTheFlantSource(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			readOnly := &registryv1alpha1.Auth{Username: "registry-ro", Password: "dh-test-secret-0123456789abcdef"}
			store := (&registryStub{
				name: "store", challenge: "bearer", username: readOnly.Username, password: readOnly.Password,
				answer: storeWithout(status),
			}).start(t)
			upstream := (&registryStub{name: "upstream", body: "from-the-upstream"}).start(t)

			server := withMetrics(newServer(flantLayout(t, store, upstream, readOnly)))

			for range 2 {
				response := pull(t, server, constant.Host, flantManifest)
				assert.Equal(t, http.StatusOK, response.StatusCode)
				assert.Equal(t, "from-the-upstream", bodyOf(t, response))
				assert.Empty(t, response.Header.Get("WWW-Authenticate"))
			}

			assert.Equal(t, []string{"Storage", "Upstream"}, server.Usable([]string{"Storage", "Upstream"}),
				"the store is not marked failing for the image set")
			assert.EqualValues(t, 2, failovers(server, string(registryv1alpha1.BackendStorage), metrics.ReasonUnauthorized))

			image := pull(t, server, constant.Host, imageManifest)
			assert.Equal(t, http.StatusOK, image.StatusCode)
			assert.Equal(t, "from-the-store", bodyOf(t, image), "the image set is still asked of the store first")
			assert.Equal(t, []string{flantInStore, flantInStore, imageManifest}, store.asked())

			assert.Equal(t, []string{flantStoreTokenScope, flantStoreTokenScope, imageStoreTokenScope},
				store.scopes.Load().([]string), "a new token for the Flant source after each refusal")
		})
	}
}

// TestServeHoldsTheTokenServicesRefusalOfTheFlantSourceAgainstTheStore: the store's token service turns
// the agent down for the Flant source. Unlike the store's own refusal, this one is held against it: the
// token service refuses an account, never a scope — a repository the account may not read gets a token
// that grants nothing — and the image set's tokens come from it with the same credentials, so the
// image set is refused next. The store is marked failing, though not demoted, since it answered; the
// request is still served from the upstream.
func TestServeHoldsTheTokenServicesRefusalOfTheFlantSourceAgainstTheStore(t *testing.T) {
	agent := &registryv1alpha1.Auth{Username: "registry-ro", Password: "dh-test-secret-0123456789abcdef"}
	// An account the token service does not know: the only refusal it answers with.
	store := (&registryStub{
		name: "store", challenge: "bearer", username: "someone-else", password: agent.Password,
		body: "from-the-store",
	}).start(t)
	upstream := (&registryStub{name: "upstream", body: "from-the-upstream"}).start(t)

	server := withMetrics(newServer(flantLayout(t, store, upstream, agent)))
	var told atomic.Int32
	server.StorageFailed = func() { told.Add(1) }

	response := pull(t, server, constant.Host, flantManifest)
	assert.Equal(t, http.StatusOK, response.StatusCode)
	assert.Equal(t, "from-the-upstream", bodyOf(t, response))
	assert.Empty(t, response.Header.Get("WWW-Authenticate"))

	assert.Empty(t, store.asked(), "refused at the token service, the store itself never asked")
	assert.Equal(t, []string{flantStoreTokenScope}, store.scopes.Load().([]string))

	assert.Equal(t, []string{"Upstream"}, server.Usable([]string{"Storage", "Upstream"}),
		"the store is marked failing: the image set is refused the same way")
	assert.EqualValues(t, 1, failovers(server, string(registryv1alpha1.BackendStorage), metrics.ReasonUnauthorized))
	assert.Zero(t, failovers(server, string(registryv1alpha1.BackendStorage), metrics.ReasonUnreachable))
	assert.Zero(t, told.Load(), "the store answered")
	assert.False(t, server.demoted.demoted(&Target{Scheme: registryv1alpha1.SchemeHTTP, Host: store.host(t)}),
		"a registry that answers is not routed around")
}

// TestServeRelaysTheStoresMissOfTheFlantSourceWhenAirGapped: with no upstream the store is the only
// place the source can come from, and its answer is the answer. Before the store served it, every
// request was a 502 for a source nothing could route.
func TestServeRelaysTheStoresMissOfTheFlantSourceWhenAirGapped(t *testing.T) {
	filled := (&registryStub{name: "store", body: "from-the-store"}).start(t)
	response := pull(t, newServer(flantLayout(t, filled, nil, nil)), constant.Host, flantManifest)
	assert.Equal(t, http.StatusOK, response.StatusCode)
	assert.Equal(t, "from-the-store", bodyOf(t, response))
	assert.Equal(t, []string{flantInStore}, filled.asked())

	lacking := (&registryStub{name: "store", status: http.StatusNotFound}).start(t)
	server := newServer(flantLayout(t, lacking, nil, nil))
	var told atomic.Int32
	server.StorageFailed = func() { told.Add(1) }

	response = pull(t, server, constant.Host, flantManifest)
	assert.Equal(t, http.StatusNotFound, response.StatusCode, "nothing else is left to ask")

	failing := (&registryStub{name: "store", status: http.StatusServiceUnavailable}).start(t)
	server = newServer(flantLayout(t, failing, nil, nil))
	server.StorageFailed = func() { told.Add(1) }

	response = pull(t, server, constant.Host, flantManifest)
	assert.Equal(t, http.StatusServiceUnavailable, response.StatusCode)
	assert.EqualValues(t, 1, told.Load(), "the only store failing is the store failing")
}

// TestServeAsksADemotedStoreForTheFlantSourceWithoutRelayingItsMiss: demotion moves a store that failed
// a moment ago behind the upstream. Its miss is no more the answer there than in front: the upstream's
// own is, or the upstream's failure.
func TestServeAsksADemotedStoreForTheFlantSourceWithoutRelayingItsMiss(t *testing.T) {
	demoted := func(t *testing.T, server *Server, store *registryStub) {
		t.Helper()
		server.demoted.fail(&Target{Scheme: registryv1alpha1.SchemeHTTP, Host: store.host(t)}, time.Now())
	}

	t.Run("the upstream unreachable", func(t *testing.T) {
		store := (&registryStub{name: "store", status: http.StatusNotFound}).start(t)
		upstream := (&registryStub{name: "upstream"}).start(t)
		upstream.server.Close()

		server := newServer(flantLayout(t, store, upstream, nil))
		demoted(t, server, store)

		response := pull(t, server, constant.Host, flantManifest)
		assert.Equal(t, http.StatusBadGateway, response.StatusCode)
		assert.Equal(t, []string{flantInStore}, store.asked(), "still asked, last")
	})

	t.Run("missing from the upstream, held by the store", func(t *testing.T) {
		store := (&registryStub{name: "store", body: "from-the-store"}).start(t)
		upstream := (&registryStub{name: "upstream", status: http.StatusNotFound}).start(t)

		server := newServer(flantLayout(t, store, upstream, nil))
		demoted(t, server, store)

		response := pull(t, server, constant.Host, flantManifest)
		assert.Equal(t, http.StatusOK, response.StatusCode)
		assert.Equal(t, "from-the-store", bodyOf(t, response))
		assert.Equal(t, []string{flantOnUpstream}, upstream.asked(), "asked first, while the store is demoted")
	})

	t.Run("missing from both", func(t *testing.T) {
		store := (&registryStub{name: "store", status: http.StatusNotFound}).start(t)
		upstream := (&registryStub{name: "upstream", status: http.StatusNotFound}).start(t)

		server := newServer(flantLayout(t, store, upstream, nil))
		demoted(t, server, store)

		response := pull(t, server, constant.Host, flantManifest)
		assert.Equal(t, http.StatusNotFound, response.StatusCode)
		assert.Equal(t, "sha256:upstream", response.Header.Get("Docker-Content-Digest"), "the upstream's answer")
	})
}

// TestFlantPaginationLeadsBackToTheSourcesName: the store pages the catalogue under its own name for
// the source, and the client has to follow the next page under the one it asked by.
func TestFlantPaginationLeadsBackToTheSourcesName(t *testing.T) {
	const cursor = "?last=console&n=1"

	store := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/v2/system/deckhouse/module-sources/flant/tags/list" {
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		writer.Header().Set("Link", "</v2/system/deckhouse/module-sources/flant/tags/list"+cursor+`>; rel="next"`)
		_, _ = writer.Write([]byte(`{"name":"system/deckhouse/module-sources/flant","tags":["console"]}`))
	}))
	t.Cleanup(store.Close)
	address, err := url.Parse(store.URL)
	require.NoError(t, err)

	upstream := (&registryStub{name: "upstream"}).start(t)
	spec := flantLayout(t, nil, upstream, nil)
	spec.Backends = append([]registryv1alpha1.Backend{{
		Name: registryv1alpha1.BackendStorage,
		Endpoint: registryv1alpha1.Endpoint{
			Scheme: registryv1alpha1.SchemeHTTP,
			Host:   address.Host,
			Path:   constant.Path,
		},
	}}, spec.Backends...)

	response := pull(t, newServer(spec), constant.Host, "/v2/flant/modules/tags/list")
	assert.Equal(t, http.StatusOK, response.StatusCode)
	assert.Equal(t, "</v2/flant/modules/tags/list"+cursor+`>; rel="next"`, response.Header.Get("Link"))
	assert.Empty(t, upstream.asked())
}

func TestAbsolutePaginationLinkStaysOnThisProxy(t *testing.T) {
	const (
		prevCursor = "?n=1000&last=000a0001"
		nextCursor = "?n=1000&last=001e829f"
	)

	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/v2/deckhouse/ee/modules/code/tags/list" {
			writer.WriteHeader(http.StatusNotFound)
			return
		}

		writer.Header().Add("Link", "<https://registry.example:5080/v2/deckhouse/ee/modules/code/tags/list"+prevCursor+`>; rel="prev"`)
		writer.Header().Add("Link", "<https://registry.example:5080/v2/deckhouse/ee/modules/code/tags/list"+nextCursor+`>; rel="next"`)
		_, _ = writer.Write([]byte(`{"name":"deckhouse/ee/modules/code","tags":["v1.0.0"]}`))
	}))
	t.Cleanup(upstream.Close)

	address, err := url.Parse(upstream.URL)
	require.NoError(t, err)

	spec := &registryv1alpha1.RegistryNodeSpec{
		Backends: []registryv1alpha1.Backend{{
			Name: registryv1alpha1.BackendUpstream,
			Endpoint: registryv1alpha1.Endpoint{
				Scheme: registryv1alpha1.SchemeHTTP,
				Host:   address.Host,
				Path:   "/deckhouse/ee",
			},
		}},
	}

	response := pull(t, newServer(spec), constant.Host, "/v2/system/deckhouse/modules/code/tags/list")
	assert.Equal(t, http.StatusOK, response.StatusCode)
	assert.Equal(t, []string{
		"</v2/system/deckhouse/modules/code/tags/list" + prevCursor + `>; rel="prev"`,
		"</v2/system/deckhouse/modules/code/tags/list" + nextCursor + `>; rel="next"`,
	}, response.Header.Values("Link"))
}

func TestAdditionalRoutePaginationStaysOnTheSameUpstream(t *testing.T) {
	const (
		namespace = "other.example"
		path      = "/v2/team/app/tags/list"
		cursor    = "n=100&last=p1"
		pageOne   = `{"name":"team/app","tags":["p1"]}`
		pageTwo   = `{"name":"team/app","tags":["p2"]}`
	)

	other := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != path {
			http.NotFound(writer, request)
			return
		}

		query := request.URL.Query()

		var body string
		switch {
		case request.URL.RawQuery == "":
			writer.Header().Set("Link", `<https://`+namespace+path+`?`+cursor+`>; rel="next"`)
			body = pageOne
		case query.Get("n") == "100" && query.Get("last") == "p1" && !query.Has("ns"):
			body = pageTwo
		default:
			http.Error(writer, "unexpected query: "+request.URL.RawQuery, http.StatusBadRequest)
			return
		}

		_, err := io.WriteString(writer, body)
		assert.NoError(t, err)
	}))
	t.Cleanup(other.Close)

	address, err := url.Parse(other.URL)
	require.NoError(t, err)

	primary := (&registryStub{name: "primary", body: "primary backend"}).start(t)
	srv := newServer(&registryv1alpha1.RegistryNodeSpec{
		Backends: []registryv1alpha1.Backend{
			insecureBackend(registryv1alpha1.BackendUpstream, primary, t, "/deckhouse/ee", nil),
		},
		AdditionalRoutes: []registryv1alpha1.Route{{
			Match:    namespace,
			Endpoint: registryv1alpha1.Endpoint{Scheme: registryv1alpha1.SchemeHTTP, Host: address.Host},
		}},
	})

	first := pull(t, srv, namespace, path)
	require.Equal(t, http.StatusOK, first.StatusCode)
	require.Equal(t, pageOne, bodyOf(t, first))

	link := first.Header.Get("Link")
	assert.Equal(t, `<`+path+`?`+cursor+`&ns=other.example>; rel="next"`, link)

	target, rel, ok := strings.Cut(link, ">")
	require.True(t, ok && strings.HasPrefix(target, "<"), "malformed Link: %q", link)
	require.Equal(t, `; rel="next"`, rel)

	next, err := url.Parse(strings.TrimPrefix(target, "<"))
	require.NoError(t, err)
	require.False(t, next.IsAbs())
	require.Empty(t, next.Host)
	require.Equal(t, path, next.Path)

	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet,
		first.Request.URL.ResolveReference(next).String(), nil)
	require.NoError(t, err)

	client := &http.Client{Timeout: 5 * time.Second}
	second, err := client.Do(request)
	require.NoError(t, err)
	t.Cleanup(func() { _ = second.Body.Close() })

	assert.Equal(t, http.StatusOK, second.StatusCode)
	assert.Equal(t, pageTwo, bodyOf(t, second))
	assert.Empty(t, primary.asked(), "pagination should not reach the primary backend")
}
