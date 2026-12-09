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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	registryv1alpha1 "github.com/deckhouse/deckhouse/go_lib/registry/apis/deckhouse.io/v1alpha1"
	constant "github.com/deckhouse/deckhouse/go_lib/registry/const"
)

const self = "127.0.0.1:5001"

func layout() *registryv1alpha1.RegistryNodeSpec {
	return &registryv1alpha1.RegistryNodeSpec{
		Cache: true,
		Backends: []registryv1alpha1.Backend{
			{
				Name: registryv1alpha1.BackendStorage,
				Endpoint: registryv1alpha1.Endpoint{
					Scheme: registryv1alpha1.SchemeHTTPS,
					Host:   constant.Host,
					Path:   constant.Path,
					CA:     "storage-ca",
					Auth:   &registryv1alpha1.Auth{Username: "registry-ro", Password: "read-secret"},
				},
			},
			{
				Name: registryv1alpha1.BackendUpstream,
				Endpoint: registryv1alpha1.Endpoint{
					Scheme: registryv1alpha1.SchemeHTTPS,
					Host:   "registry.deckhouse.io",
					Path:   "/deckhouse/ee",
					Auth:   &registryv1alpha1.Auth{Username: "license-token", Password: "license-key"},
				},
			},
		},
		AdditionalRoutes: []registryv1alpha1.Route{{
			Match: "images.virtualization.example.com",
			Endpoint: registryv1alpha1.Endpoint{
				Scheme: registryv1alpha1.SchemeHTTPS,
				Host:   "vendor.example.com",
				Path:   "/virt",
				CA:     "vendor-ca",
				Auth:   &registryv1alpha1.Auth{Username: "vendor", Password: "vendor-secret"},
			},
		}},
	}
}

// TestResolvePrimarySwapsThePrefixPerBackend is the mechanism that lets the upstream
// address change without every image reference in the cluster changing with it: the
// cluster names images under a fixed prefix, and each backend serves them under its
// own.
func TestResolvePrimarySwapsThePrefixPerBackend(t *testing.T) {
	decision, err := Resolve(
		constant.Host, "/v2/system/deckhouse/registry-controller/manifests/v1.76.6", layout(), self)
	require.NoError(t, err)

	assert.Equal(t, KindPrimary, decision.Kind)
	require.Len(t, decision.Targets, 2)

	// The cache first. Its own prefix is the one the cluster uses, so nothing changes.
	cache := decision.Targets[0]
	assert.Equal(t, string(registryv1alpha1.BackendStorage), cache.Name)
	assert.Equal(t, constant.Host, cache.Host)
	assert.Equal(t, "/v2/system/deckhouse/registry-controller/manifests/v1.76.6", cache.Path)
	assert.Equal(t, "read-secret", cache.Auth.Password)
	assert.Equal(t, "storage-ca", cache.CA)

	// The upstream behind it, where the same image lives under a different prefix.
	upstream := decision.Targets[1]
	assert.Equal(t, string(registryv1alpha1.BackendUpstream), upstream.Name)
	assert.Equal(t, "/v2/deckhouse/ee/registry-controller/manifests/v1.76.6", upstream.Path)
	assert.Equal(t, "license-key", upstream.Auth.Password)
	assert.Equal(t,
		"https://registry.deckhouse.io/v2/deckhouse/ee/registry-controller/manifests/v1.76.6", upstream.URL())
}

// TestResolvePrimaryAirGapHasNoFallback covers the cache being the only source: the
// upstream is gone from the layout, so there is nothing behind it.
func TestResolvePrimaryAirGapHasNoFallback(t *testing.T) {
	spec := layout()
	spec.Backends = spec.Backends[:1]

	decision, err := Resolve(constant.Host, "/v2/system/deckhouse/one/manifests/v1", spec, self)
	require.NoError(t, err)

	require.Len(t, decision.Targets, 1)
	assert.Equal(t, string(registryv1alpha1.BackendStorage), decision.Targets[0].Name)
}

// TestResolvePrimaryWithoutACache covers the cache being switched off: the upstream is
// the only backend, and the prefix is still swapped.
func TestResolvePrimaryWithoutACache(t *testing.T) {
	spec := layout()
	spec.Cache = false
	spec.Backends = spec.Backends[1:]

	decision, err := Resolve(constant.Host, "/v2/system/deckhouse/one/manifests/v1", spec, self)
	require.NoError(t, err)

	require.Len(t, decision.Targets, 1)
	assert.Equal(t, "/v2/deckhouse/ee/one/manifests/v1", decision.Targets[0].Path)
}

func TestResolveRoute(t *testing.T) {
	decision, err := Resolve("images.virtualization.example.com",
		"/v2/virtual-machine/manifests/v1.2.3", layout(), self)
	require.NoError(t, err)

	assert.Equal(t, KindRoute, decision.Kind)
	require.Len(t, decision.Targets, 1)

	target := decision.Targets[0]
	assert.Equal(t, "vendor.example.com", target.Host)
	// The image is named after the intercepted host, so the repository has to be
	// prefixed with where it lives in the upstream.
	assert.Equal(t, "/v2/virt/virtual-machine/manifests/v1.2.3", target.Path)
	assert.Equal(t, "vendor-secret", target.Auth.Password)
	assert.Equal(t, "vendor-ca", target.CA)
}

func TestResolveRouteMirrorsAreOrderedFallbacks(t *testing.T) {
	spec := layout()
	spec.AdditionalRoutes[0].Mirrors = []registryv1alpha1.Endpoint{{
		Scheme: registryv1alpha1.SchemeHTTPS, Host: "fallback.example.com", Path: "/virt-mirror",
	}}

	decision, err := Resolve("images.virtualization.example.com", "/v2/one/manifests/v1", spec, self)
	require.NoError(t, err)

	require.Len(t, decision.Targets, 2)
	assert.Equal(t, "vendor.example.com", decision.Targets[0].Host)
	assert.Equal(t, "fallback.example.com", decision.Targets[1].Host)
	assert.Equal(t, "/v2/virt-mirror/one/manifests/v1", decision.Targets[1].Path)
}

// TestResolvePassesThroughWhatNobodyConfigured is the consequence of the agent being
// on the path of every pull on the node. An unconfigured registry has to keep working,
// or workloads that never asked to be involved break.
func TestResolvePassesThroughWhatNobodyConfigured(t *testing.T) {
	decision, err := Resolve("ghcr.io", "/v2/library/nginx/manifests/latest", layout(), self)
	require.NoError(t, err)

	assert.Equal(t, KindPassThrough, decision.Kind)
	require.Len(t, decision.Targets, 1)

	target := decision.Targets[0]
	assert.Equal(t, "ghcr.io", target.Host)
	// Untouched: no prefix, and no credentials, because the agent has none for it and
	// inventing any would send this node's secrets to a registry nobody vetted.
	assert.Equal(t, "/v2/library/nginx/manifests/latest", target.Path)
	assert.Nil(t, target.Auth)
	assert.Empty(t, target.CA)
}

func TestResolveMapsDockerHubPassThrough(t *testing.T) {
	for _, namespace := range []string{"docker.io", "Docker.IO"} {
		t.Run(namespace, func(t *testing.T) {
			decision, err := Resolve(namespace, "/v2/library/nginx/manifests/latest", layout(), self)
			require.NoError(t, err)

			assert.Equal(t, KindPassThrough, decision.Kind)
			require.Len(t, decision.Targets, 1)

			target := decision.Targets[0]
			assert.Equal(t, namespace, target.Name)
			assert.Equal(t, "registry-1.docker.io", target.Host)
			assert.Equal(t, "/v2/library/nginx/manifests/latest", target.Path)
			assert.Nil(t, target.Auth)
			assert.Empty(t, target.CA)
		})
	}

	t.Run("configured route overrides default host", func(t *testing.T) {
		spec := layout()
		spec.AdditionalRoutes = append(spec.AdditionalRoutes, registryv1alpha1.Route{
			Match: "docker.io",
			Endpoint: registryv1alpha1.Endpoint{
				Scheme: registryv1alpha1.SchemeHTTPS,
				Host:   "mirror.example.com",
				Path:   "/dockerhub",
			},
		})

		decision, err := Resolve("docker.io", "/v2/library/nginx/manifests/latest", spec, self)
		require.NoError(t, err)

		assert.Equal(t, KindRoute, decision.Kind)
		require.Len(t, decision.Targets, 1)
		assert.Equal(t, "mirror.example.com", decision.Targets[0].Host)
		assert.Equal(t, "/v2/dockerhub/library/nginx/manifests/latest", decision.Targets[0].Path)
	})
}

// TestResolveRefusesToTalkToItself guards the loop the `_default` fallback makes
// possible: the agent's own endpoint has no directory of its own either.
func TestResolveRefusesToTalkToItself(t *testing.T) {
	_, err := Resolve(self, "/v2/one/manifests/v1", layout(), self)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "loop")

	// Case and whitespace must not get around it.
	_, err = Resolve(" 127.0.0.1:5001 ", "/v2/one/manifests/v1", layout(), self)
	assert.Error(t, err)
}

// TestResolveMatchesHostsCaseInsensitively matters because a name differing only in
// case is the same registry, and missing its route would silently send a pull
// somewhere else.
func TestResolveMatchesHostsCaseInsensitively(t *testing.T) {
	decision, err := Resolve("Images.Virtualization.Example.COM", "/v2/one/manifests/v1", layout(), self)
	require.NoError(t, err)
	assert.Equal(t, KindRoute, decision.Kind)

	decision, err = Resolve("Registry.D8-System.SVC:5001",
		"/v2/system/deckhouse/one/manifests/v1", layout(), self)
	require.NoError(t, err)
	assert.Equal(t, KindPrimary, decision.Kind)
}

func TestResolveEveryOperation(t *testing.T) {
	tests := []struct {
		name        string
		requestPath string
		want        string
	}{
		{
			name:        "a manifest by tag",
			requestPath: "/v2/system/deckhouse/one/manifests/v1",
			want:        "/v2/deckhouse/ee/one/manifests/v1",
		},
		{
			name:        "a manifest by digest",
			requestPath: "/v2/system/deckhouse/one/manifests/sha256:abc",
			want:        "/v2/deckhouse/ee/one/manifests/sha256:abc",
		},
		{
			name:        "a blob",
			requestPath: "/v2/system/deckhouse/one/blobs/sha256:abc",
			want:        "/v2/deckhouse/ee/one/blobs/sha256:abc",
		},
		{
			name:        "a tag list",
			requestPath: "/v2/system/deckhouse/one/tags/list",
			want:        "/v2/deckhouse/ee/one/tags/list",
		},
		{
			name:        "referrers",
			requestPath: "/v2/system/deckhouse/one/referrers/sha256:abc",
			want:        "/v2/deckhouse/ee/one/referrers/sha256:abc",
		},
		{
			name: "a nested repository",
			// The repository itself contains slashes, which is why the split looks for the
			// operation rather than counting segments.
			requestPath: "/v2/system/deckhouse/group/sub/one/manifests/v1",
			want:        "/v2/deckhouse/ee/group/sub/one/manifests/v1",
		},
		{
			name: "a repository whose name contains the word blobs",
			// "blobs" appearing inside the repository must not be mistaken for the
			// operation, which is why the LAST occurrence wins.
			requestPath: "/v2/system/deckhouse/blobs/tool/manifests/v1",
			want:        "/v2/deckhouse/ee/blobs/tool/manifests/v1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			decision, err := Resolve(constant.Host, tt.requestPath, layout(), self)
			require.NoError(t, err)
			require.Len(t, decision.Targets, 2)
			assert.Equal(t, tt.want, decision.Targets[1].Path)
		})
	}
}

func TestResolveRejectsWhatItCannotRoute(t *testing.T) {
	tests := []struct {
		name        string
		namespace   string
		requestPath string
		spec        *registryv1alpha1.RegistryNodeSpec
	}{
		{
			name:        "no layout",
			namespace:   constant.Host,
			requestPath: "/v2/one/manifests/v1",
			spec:        nil,
		},
		{
			name:        "not a registry path",
			namespace:   constant.Host,
			requestPath: "/healthz",
			spec:        layout(),
		},
		{
			name:        "no repository operation",
			namespace:   constant.Host,
			requestPath: "/v2/system/deckhouse/one",
			spec:        layout(),
		},
		{
			name:        "the primary image set with no backend",
			namespace:   constant.Host,
			requestPath: "/v2/system/deckhouse/one/manifests/v1",
			spec:        &registryv1alpha1.RegistryNodeSpec{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Resolve(tt.namespace, tt.requestPath, tt.spec, self)
			assert.Error(t, err)
		})
	}
}

func TestTargetURL(t *testing.T) {
	assert.Equal(t, "https://registry.example.com/v2/one/manifests/v1",
		(&Target{Host: "registry.example.com", Path: "/v2/one/manifests/v1"}).URL(),
		"an unset scheme must not silently downgrade to plain HTTP")

	assert.Equal(t, "http://registry.local:5000/v2/one/manifests/v1",
		(&Target{
			Scheme: registryv1alpha1.SchemeHTTP, Host: "registry.local:5000", Path: "/v2/one/manifests/v1",
		}).URL())
}

func TestJoinRepository(t *testing.T) {
	assert.Equal(t, "virt/one", joinRepository("/virt/", "one"))
	assert.Equal(t, "one", joinRepository("", "one"))
	assert.Equal(t, "virt", joinRepository("virt", ""))
	assert.Equal(t, "", joinRepository("", ""))
	assert.Equal(t, "deckhouse/ee/group/one", joinRepository("deckhouse/ee", "group/one"))
}

func TestSplitAPIPath(t *testing.T) {
	repository, remainder, err := splitAPIPath("/v2/group/one/manifests/v1")
	require.NoError(t, err)
	assert.Equal(t, "group/one", repository)
	assert.Equal(t, "/manifests/v1", remainder)

	_, _, err = splitAPIPath("/v2/")
	assert.Error(t, err, "the ping endpoint names no repository and is answered by the agent itself")
}

// TestResolveServesAProcessOnTheNode is what lets a change of registry reach the Deckhouse
// controller.
//
// The controller fetches the release channel and its module sources over HTTP, from a process
// rather than through the container runtime. Nothing redirects that process, so it dials the
// agent itself — and having dialled it deliberately, it has no original registry to name and
// no `ns` parameter to set. Refusing that request, which is what this did until the controller
// started making it, left the controller reading a registry address copied into a secret at
// install time, and no mechanism ever updated the copy.
//
// Routed to the primary image set, identically to the runtime naming the in-cluster address:
// the same backends in the same order, so the cache is used when there is one and the upstream
// stands behind it.
func TestResolveServesAProcessOnTheNode(t *testing.T) {
	viaRuntime, err := Resolve(constant.Host, "/v2/system/deckhouse/one/manifests/v1", layout(), self)
	require.NoError(t, err)

	viaProcess, err := Resolve("", "/v2/system/deckhouse/one/manifests/v1", layout(), self)
	require.NoError(t, err)

	assert.Equal(t, KindPrimary, viaProcess.Kind)
	assert.Equal(t, viaRuntime, viaProcess,
		"a process fetching through the agent must reach the same registries, in the same "+
			"order, as a pull of the same image does")
}

// TestResolveStillRefusesToTalkToItself is the guard the case above must not cost.
//
// A client that does name a registry, and names the agent, is either misconfigured or looping;
// answering it would make the agent forward to itself. That is a different thing from naming no
// registry at all, and only the latter now means "the primary image set".
func TestResolveStillRefusesToTalkToItself(t *testing.T) {
	_, err := Resolve(self, "/v2/system/deckhouse/one/manifests/v1", layout(), self)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "loop")
}

// TestResolveMapsThePlatformsOwnImages is the shape every image of every embedded module
// has, and the one that was never routed correctly.
//
// Those references are `<base>@<digest>`, where the base ends at the fixed prefix — so the
// repository is exactly `system/deckhouse`, with nothing under it. Nothing in this file
// exercised that until the platform's image references actually moved onto the in-cluster
// address, and by then the requests were going out as `system/deckhouse/system/deckhouse`:
// the prefix was not recognised as the whole repository, so it was never swapped, and each
// backend's own prefix was put in front of it instead.
//
// Every backend, because getting this wrong on any one of them takes the cluster down with
// it — the cache and the upstream serve the same image set under different prefixes, and
// which one answers is not something a pull can depend on.
func TestResolveMapsThePlatformsOwnImages(t *testing.T) {
	decision, err := Resolve(
		constant.Host, "/v2/system/deckhouse/manifests/sha256:abc", layout(), self)
	require.NoError(t, err)
	require.Equal(t, KindPrimary, decision.Kind)
	require.Len(t, decision.Targets, 2)

	assert.Equal(t, "/v2/system/deckhouse/manifests/sha256:abc", decision.Targets[0].Path,
		"the cache serves the platform images at its own prefix, with nothing under it")
	assert.Equal(t, "/v2/deckhouse/ee/manifests/sha256:abc", decision.Targets[1].Path,
		"and the upstream serves the same image at its own prefix — which is where it lived "+
			"before any of this, as `<upstream>/deckhouse/ee@<digest>`")
}

// TestTrimPrefixPathTellsThePrefixFromAName is the distinction the swap turns on.
func TestTrimPrefixPathTellsThePrefixFromAName(t *testing.T) {
	tests := []struct {
		repository string
		want       string
	}{
		// The prefix itself: the platform's own images.
		{repository: "system/deckhouse", want: ""},
		// A repository under it: anything with a name of its own.
		{repository: "system/deckhouse/one", want: "one"},
		{repository: "system/deckhouse/group/sub/one", want: "group/sub/one"},
		// Merely starting with the same letters is not the same thing, and trimming here
		// would leave a repository beginning with a dash.
		{repository: "system/deckhouse-extra", want: "system/deckhouse-extra"},
		// Not under the prefix at all.
		{repository: "other/repo", want: "other/repo"},
	}

	for _, tt := range tests {
		t.Run(tt.repository, func(t *testing.T) {
			assert.Equal(t, tt.want, trimPrefixPath(tt.repository, "system/deckhouse"))
		})
	}
}

// TestResolveAuthenticatesAKnownRegistryAskedForByItsOwnAddress covers a pull the agent must
// authenticate because nothing else can.
//
// The control plane's static pod manifests name the upstream directly, on purpose, and the agent
// owns the runtime's entire registry configuration — so the per-registry credentials the runtime
// used to hold are gone and a static pod has no imagePullSecrets either. Treated as unconfigured,
// such a pull goes out anonymously and is refused, which is a master that cannot pull etcd.
//
// Nothing is disclosed by supplying them: they go to the registry they belong to, already in the
// layout. The primary set is covered by
// TestResolveSendsThePrimarySetThroughTheCacheEvenByItsUpstreamAddress below, so what remains here
// is the narrower half — a registry the cluster holds credentials for that is NOT the primary set.
func TestResolveAuthenticatesAKnownRegistryAskedForByItsOwnAddress(t *testing.T) {
	spec := layout()
	// The same host as an additional route's upstream, asked for by that host directly rather
	// than through the intercepted name. Credentials are ours to supply; the repository is not
	// under the primary prefix, so there is nothing to cache and nothing to rewrite.
	decision, err := Resolve(
		"vendor.example.com", "/v2/virt/tool/manifests/sha256:abc", spec, self)
	require.NoError(t, err)

	require.Equal(t, KindKnown, decision.Kind)
	require.Len(t, decision.Targets, 1)

	target := decision.Targets[0]
	assert.Equal(t, "vendor.example.com", target.Host)
	assert.Equal(t, "/v2/virt/tool/manifests/sha256:abc", target.Path,
		"the client named this registry's own repository, so there is no prefix to swap")
	require.NotNil(t, target.Auth, "without credentials the registry refuses the pull")
	assert.Equal(t, "vendor", target.Auth.Username)
}

// TestResolveSendsThePrimarySetThroughTheCacheEvenByItsUpstreamAddress is the ADR requirement
// that an image pulled past the cache must still end up in it — met by not pulling past it.
//
// The store is a pass-through cache while an upstream is configured: what it does not hold it
// fetches and keeps, so a request routed through it settles by construction. Sent straight to the
// upstream instead, as this used to be, the image reaches the node and the cache never sees it;
// in an air-gapped cluster that is a delayed failure, because the upstream is dropped once the
// cache is judged complete and these images were never part of what it holds.
//
// The control plane's own guarantee survives, and that is why the order matters rather than the
// destination: etcd and kube-apiserver name the upstream so as not to depend on the in-cluster
// registry, and the upstream is still here, one place behind the cache. A master joining before
// the cache can serve it spends one failed attempt and then pulls exactly as before.
func TestResolveSendsThePrimarySetThroughTheCacheEvenByItsUpstreamAddress(t *testing.T) {
	// As the control plane names it: the upstream's own host and its own repository.
	decision, err := Resolve(
		"registry.deckhouse.io", "/v2/deckhouse/ee/etcd/manifests/sha256:abc", layout(), self)
	require.NoError(t, err)

	require.Equal(t, KindPrimary, decision.Kind)
	require.Len(t, decision.Targets, 2, "the cache, and the upstream behind it")

	cache := decision.Targets[0]
	assert.Equal(t, string(registryv1alpha1.BackendStorage), cache.Name)
	assert.Equal(t, constant.Host, cache.Host)
	assert.Equal(t, "/v2/system/deckhouse/etcd/manifests/sha256:abc", cache.Path,
		"the repository is named relative to the image set, so the cache is asked for it under its own prefix")
	require.NotNil(t, cache.Auth)

	upstream := decision.Targets[1]
	assert.Equal(t, "registry.deckhouse.io", upstream.Host)
	assert.Equal(t, "/v2/deckhouse/ee/etcd/manifests/sha256:abc", upstream.Path,
		"behind the cache the request is what it always was")
	require.NotNil(t, upstream.Auth, "without credentials the registry refuses the pull")
	assert.Equal(t, "license-token", upstream.Auth.Username)
}

// TestResolveClaimsForTheCacheOnlyWhatBelongsToTheImageSet is the boundary of the rule above.
//
// Matching on the host alone would drag other content into the cache: an upstream serves the
// platform under one prefix and may serve anything else beside it. The cache is sized for
// Deckhouse and, in air-gap, is the only source it has — so what is claimed for it has to be
// exactly the image set, and everything else keeps its own address and its own path.
func TestResolveClaimsForTheCacheOnlyWhatBelongsToTheImageSet(t *testing.T) {
	t.Run("a repository beside the image set on the same registry", func(t *testing.T) {
		decision, err := Resolve(
			"registry.deckhouse.io", "/v2/somebody/else/manifests/v1", layout(), self)
		require.NoError(t, err)
		assert.Equal(t, KindKnown, decision.Kind)
		require.Len(t, decision.Targets, 1)
		assert.Equal(t, "/v2/somebody/else/manifests/v1", decision.Targets[0].Path)
	})

	t.Run("a name that merely starts like the prefix", func(t *testing.T) {
		decision, err := Resolve(
			"registry.deckhouse.io", "/v2/deckhouse/eee/manifests/v1", layout(), self)
		require.NoError(t, err)
		assert.Equal(t, KindKnown, decision.Kind,
			"'deckhouse/eee' is not under 'deckhouse/ee'")
	})

	t.Run("a backend serving at the root claims nothing", func(t *testing.T) {
		spec := layout()
		spec.Backends[1].Path = ""

		decision, err := Resolve(
			"registry.deckhouse.io", "/v2/deckhouse/ee/etcd/manifests/v1", spec, self)
		require.NoError(t, err)
		assert.Equal(t, KindKnown, decision.Kind,
			"with no prefix there is nothing to tell the image set from the rest of the registry")
	})

	t.Run("the primary set is claimed through a mirror's address too", func(t *testing.T) {
		spec := layout()
		spec.Backends[1].Mirrors = []registryv1alpha1.Endpoint{{
			Scheme: registryv1alpha1.SchemeHTTPS,
			Host:   "mirror.example.com",
			Path:   "/mirrored/ee",
			Auth:   &registryv1alpha1.Auth{Username: "license-token", Password: "license-key"},
		}}

		decision, err := Resolve(
			"mirror.example.com", "/v2/mirrored/ee/etcd/manifests/v1", spec, self)
		require.NoError(t, err)
		assert.Equal(t, KindPrimary, decision.Kind,
			"a mirror carries the same image set, so a pull named after it belongs in the cache as well")
	})
}

// TestResolveStillPassesThroughARegistryNobodyConfigured is the boundary of that: credentials
// are supplied only for registries the cluster was given them for.
//
// Inventing any for a third-party registry would send this node's secrets somewhere the cluster
// never vetted, so those pulls stay anonymous from the agent's side and carry the client's own
// credentials instead.
func TestResolveStillPassesThroughARegistryNobodyConfigured(t *testing.T) {
	decision, err := Resolve(
		"quay.io", "/v2/somebody/else/manifests/v1", layout(), self)
	require.NoError(t, err)

	require.Equal(t, KindPassThrough, decision.Kind)
	require.Len(t, decision.Targets, 1)
	assert.Nil(t, decision.Targets[0].Auth)
	assert.Equal(t, "/v2/somebody/else/manifests/v1", decision.Targets[0].Path)
}

// TestResolvePrefersAnAdditionalRouteOverItsOwnAddress: a registry declared as a route is
// matched by the route, which may rewrite the repository, rather than by the weaker rule that
// only adds credentials.
func TestResolvePrefersAnAdditionalRouteOverItsOwnAddress(t *testing.T) {
	spec := layout()
	route := spec.AdditionalRoutes[0]

	decision, err := Resolve(route.Match, "/v2/one/manifests/v1", spec, self)
	require.NoError(t, err)
	assert.Equal(t, KindRoute, decision.Kind)
}

// TestResolveServesTheFlantSourceThroughTheStore: FE records the Flant module source as
// `registry.d8-system.svc:5001/flant/modules`, beside the image set, where the upstream keeps it
// (`registry.deckhouse.io/flant/modules` next to `registry.deckhouse.io/deckhouse/ee`). The store keeps
// it under the image set, at `module-sources/flant`, where the registry syncer fills it. Sent to the
// upstream alone, as it was, it was never read from the store: an upstream outage or the move to
// air-gap left Flant modules unpullable, the latter with a 502 for every request.
func TestResolveServesTheFlantSourceThroughTheStore(t *testing.T) {
	for _, namespace := range []string{constant.Host, ""} {
		decision, err := Resolve(namespace, "/v2/flant/modules/console/release/manifests/stable", layout(), self)
		require.NoError(t, err, "ns=%q", namespace)

		assert.Equal(t, KindPrimary, decision.Kind, "ns=%q", namespace)
		require.Len(t, decision.Targets, 2, "ns=%q", namespace)

		store := decision.Targets[0]
		assert.Equal(t, string(registryv1alpha1.BackendStorage), store.Name)
		assert.Equal(t, "/v2/system/deckhouse/module-sources/flant/console/release/manifests/stable", store.Path,
			"where the syncer keeps it, under the image set")
		assert.True(t, store.Tentative, "its miss passes on to the upstream that answers for this source")
		assert.Equal(t, "registry-ro", store.Auth.Username, "with the store's read account")
		assert.Equal(t, "storage-ca", store.CA)

		upstream := decision.Targets[1]
		assert.Equal(t, string(registryv1alpha1.BackendUpstream), upstream.Name)
		assert.Equal(t,
			"https://registry.deckhouse.io/v2/flant/modules/console/release/manifests/stable", upstream.URL(),
			"beside the image set on the upstream's host, not under its prefix")
		assert.Equal(t, "license-key", upstream.Auth.Password,
			"with the account the cluster always used for that host")
		assert.False(t, upstream.Tentative, "the upstream's answer is the answer")
	}

	// The catalogue: the modules the source offers are the tags of its root.
	catalogue, err := Resolve(constant.Host, "/v2/flant/modules/tags/list", layout(), self)
	require.NoError(t, err)
	require.Len(t, catalogue.Targets, 2)
	assert.Equal(t, "/v2/system/deckhouse/module-sources/flant/tags/list", catalogue.Targets[0].Path)
	assert.Equal(t, "/v2/flant/modules/tags/list", catalogue.Targets[1].Path)

	// Names that merely start like either prefix are other repositories, left to the upstream.
	for _, path := range []string{
		"/v2/flant/modules-x/one/manifests/v1",
		"/v2/flant/modulesx/manifests/v1",
		"/v2/system/deckhouse-extra/one/manifests/v1",
	} {
		decision, err := Resolve(constant.Host, path, layout(), self)
		require.NoError(t, err, path)
		assert.Equal(t, KindUpstreamSibling, decision.Kind, path)
		require.Len(t, decision.Targets, 1, path)
		assert.Equal(t, path, decision.Targets[0].Path, path)
	}

	t.Run("air-gapped, the store alone", func(t *testing.T) {
		spec := layout()
		spec.Backends = spec.Backends[:1]

		decision, err := Resolve(constant.Host, "/v2/flant/modules/console/manifests/v1", spec, self)
		require.NoError(t, err, "the store holds what the syncer filled, and nothing else is left to ask")
		require.Len(t, decision.Targets, 1)
		assert.Equal(t, string(registryv1alpha1.BackendStorage), decision.Targets[0].Name)
		assert.Equal(t, "/v2/system/deckhouse/module-sources/flant/console/manifests/v1", decision.Targets[0].Path)
	})

	t.Run("without the cache, the upstream alone", func(t *testing.T) {
		spec := layout()
		spec.Cache = false
		spec.Backends = spec.Backends[1:]

		decision, err := Resolve(constant.Host, "/v2/flant/modules/console/manifests/v1", spec, self)
		require.NoError(t, err)
		require.Len(t, decision.Targets, 1)
		assert.Equal(t, "/v2/flant/modules/console/manifests/v1", decision.Targets[0].Path)
		assert.False(t, decision.Targets[0].Tentative)
	})

	// An upstream declared as its own resource keeps nothing under this name: asked, its miss would be
	// final. Only the store and the upstream serve the source, whatever else the layout lists.
	t.Run("no other backend", func(t *testing.T) {
		spec := layout()
		spec.Backends = append(spec.Backends, registryv1alpha1.Backend{
			Name:     "vendor",
			Endpoint: registryv1alpha1.Endpoint{Host: "vendor.example.com", Path: "/virt"},
		})

		decision, err := Resolve(constant.Host, "/v2/flant/modules/console/manifests/v1", spec, self)
		require.NoError(t, err)
		require.Len(t, decision.Targets, 2)
		assert.NotEqual(t, "vendor.example.com", decision.Targets[1].Host)

		spec.Backends = spec.Backends[2:]
		_, err = Resolve(constant.Host, "/v2/flant/modules/console/manifests/v1", spec, self)
		require.ErrorContains(t, err, "neither")
	})

	// The nearby copy of the image set holds the image set: a proxy cache of the upstream's image set
	// or a `d8 mirror push` of it has nothing under its prefix for this source.
	t.Run("a remote node does not ask its mirror", func(t *testing.T) {
		spec := layout()
		spec.PrimaryMirror = &registryv1alpha1.PrimaryMirror{
			Name: "gpu-eu",
			Upstream: registryv1alpha1.Upstream{
				Endpoint: registryv1alpha1.Endpoint{Host: "harbor.eu.example.com", Path: "/d8-proxy/deckhouse/ee"},
			},
		}
		const digest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

		decision, err := Resolve(constant.Host, "/v2/flant/modules/console/blobs/"+digest, spec, self)
		require.NoError(t, err)
		require.Len(t, decision.Targets, 2)
		for _, target := range decision.Targets {
			assert.Empty(t, target.Mirror)
			assert.NotEqual(t, TargetMirror, target.Name)
		}

		image, err := Resolve(constant.Host, "/v2/system/deckhouse/blobs/"+digest, spec, self)
		require.NoError(t, err)
		assert.Equal(t, TargetMirror, image.Targets[0].Name, "the image set still asks the mirror first")
	})

	// The image set is not tentative anywhere: the store's miss is final there, since the store fills
	// what it lacks from the upstream itself.
	image, err := Resolve(constant.Host, "/v2/system/deckhouse/module-sources/flant/console/manifests/v1", layout(), self)
	require.NoError(t, err)
	for _, target := range image.Targets {
		assert.False(t, target.Tentative, target.Name)
	}
}

// TestResolveGivesTheCachesCredentialsOnlyToTheImageSet is the boundary of the Known rule for
// the in-cluster cache, as a node actually sees it: its replicas named by the addresses of the
// control-plane nodes, the leader first and the others as mirrors, all with the read account.
//
// A repository under the image set's prefix is a primary pull and goes through the cache as
// usual. Anything else on the same address is not the agent's to serve with that account: it is
// sent out as an unconfigured registry would be, without credentials, and answered by the store
// itself. That needs the store's authority, which the node does not trust on its own.
func TestResolveGivesTheCachesCredentialsOnlyToTheImageSet(t *testing.T) {
	readOnly := &registryv1alpha1.Auth{Username: "registry-ro", Password: "dh-test-secret-0123456789abcdef"}
	spec := layout()
	spec.Backends[0].Endpoint = registryv1alpha1.Endpoint{
		Scheme: registryv1alpha1.SchemeHTTPS,
		Host:   "10.0.0.5:5001",
		Path:   constant.Path,
		CA:     "storage-ca",
		Auth:   readOnly,
	}
	spec.Backends[0].Mirrors = []registryv1alpha1.Endpoint{{
		Scheme: registryv1alpha1.SchemeHTTPS,
		Host:   "10.0.0.6:5001",
		Path:   constant.Path,
		CA:     "storage-ca",
		Auth:   readOnly,
	}}

	for _, replica := range []string{"10.0.0.5:5001", "10.0.0.6:5001"} {
		t.Run(replica+" outside the image set", func(t *testing.T) {
			decision, err := Resolve(replica, "/v2/other/app/manifests/v1", spec, self)
			require.NoError(t, err)

			assert.Equal(t, KindPassThrough, decision.Kind)
			require.Len(t, decision.Targets, 1)
			assert.Nil(t, decision.Targets[0].Auth,
				"the read account is for the image set, not for whatever else the store holds")
			assert.Equal(t, "storage-ca", decision.Targets[0].CA,
				"without it the handshake fails before the store can answer")
			assert.Equal(t, "/v2/other/app/manifests/v1", decision.Targets[0].Path)
		})

		t.Run(replica+" inside the image set", func(t *testing.T) {
			decision, err := Resolve(replica, "/v2/system/deckhouse/one/manifests/v1", spec, self)
			require.NoError(t, err)

			assert.Equal(t, KindPrimary, decision.Kind)
			require.NotEmpty(t, decision.Targets)
			assert.Equal(t, "10.0.0.5:5001", decision.Targets[0].Host, "the leader, as for any primary pull")
			assert.Same(t, readOnly, decision.Targets[0].Auth)
		})
	}

	// The upstream and the additional routes keep the rule: their own repositories are still
	// served with the credentials the cluster holds for them.
	decision, err := Resolve("registry.deckhouse.io", "/v2/somebody/else/manifests/v1", spec, self)
	require.NoError(t, err)
	assert.Equal(t, KindKnown, decision.Kind)

	decision, err = Resolve("vendor.example.com", "/v2/virt/tool/manifests/sha256:abc", spec, self)
	require.NoError(t, err)
	assert.Equal(t, KindKnown, decision.Kind)
}
