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

package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgCache "github.com/deckhouse/deckhouse/go_lib/registry-packages-proxy/cache"
	pkgLog "github.com/deckhouse/deckhouse/go_lib/registry-packages-proxy/log"
	"github.com/deckhouse/deckhouse/go_lib/registry-packages-proxy/registry"
)

const (
	cliEventuallyTimeout  = 2 * time.Second
	cliEventuallyInterval = 10 * time.Millisecond
)

func TestParseCLIPath(t *testing.T) {
	t.Parallel()

	cases := []struct {
		url        string
		wantImg    string
		wantAction cliAction
		wantTag    string
		wantErr    bool
	}{
		{url: "/v1/images/deckhouse-cli/tags", wantImg: "deckhouse-cli", wantAction: cliActionListTags},
		{url: "/v1/images/deckhouse-cli/images/v1.0.1", wantImg: "deckhouse-cli", wantAction: cliActionPullImage, wantTag: "v1.0.1"},
		{url: "/v1/images/deckhouse-cli/plugins/tags", wantImg: "deckhouse-cli/plugins", wantAction: cliActionListTags},
		{url: "/v1/images/deckhouse-cli/plugins/foo/tags", wantImg: "deckhouse-cli/plugins/foo", wantAction: cliActionListTags},
		{url: "/v1/images/deckhouse-cli/plugins/foo/images/v2", wantImg: "deckhouse-cli/plugins/foo", wantAction: cliActionPullImage, wantTag: "v2"},
		// A plugin named after the action word must still parse (anchor on the last segment).
		{url: "/v1/images/deckhouse-cli/plugins/images/images/v1.0.0", wantImg: "deckhouse-cli/plugins/images", wantAction: cliActionPullImage, wantTag: "v1.0.0"},
		{url: "/v1/images/deckhouse-cli/manifests/v1.0.1", wantImg: "deckhouse-cli", wantAction: cliActionGetManifest, wantTag: "v1.0.1"},
		{url: "/v1/images/deckhouse-cli/plugins/foo/manifests/v2", wantImg: "deckhouse-cli/plugins/foo", wantAction: cliActionGetManifest, wantTag: "v2"},
		// A digest ref (colon, no slash) is a valid manifest ref.
		{url: "/v1/images/deckhouse-cli/plugins/foo/manifests/sha256:abc", wantImg: "deckhouse-cli/plugins/foo", wantAction: cliActionGetManifest, wantTag: "sha256:abc"},
		{url: "/v1/images/", wantErr: true},
		{url: "/v1/images/just-image", wantErr: true},
		{url: "/v1/images/deckhouse-cli/images", wantErr: true},
		{url: "/v1/images/deckhouse-cli/images/with/slash", wantErr: true},
		{url: "/v1/images/deckhouse-cli/manifests", wantErr: true},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.url, func(t *testing.T) {
			img, action, tag, err := parseCLIPath(tc.url)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantImg, img)
			assert.Equal(t, tc.wantAction, action)
			assert.Equal(t, tc.wantTag, tag)
		})
	}
}

func TestIsAllowedCLIImagePath(t *testing.T) {
	t.Parallel()

	allowed := []string{
		"deckhouse-cli",
		"deckhouse-cli/plugins/foo",
		"deckhouse-cli/plugins/some-plugin",
	}
	for _, p := range allowed {
		assert.Truef(t, isAllowedCLIImagePath(p), "expected %q to be allowed", p)
	}

	denied := []string{
		"",
		"other",
		"deckhouse-cli/extras",
		// Bare "plugins" namespace with no plugin name is rejected here
		// rather than relying on go-containerregistry's name validation
		// downstream.
		"deckhouse-cli/plugins",
		"deckhouse-cli/plugins/",
		"deckhouse-cli/plugins/a/b",
		"/deckhouse-cli",
	}
	for _, p := range denied {
		assert.Falsef(t, isAllowedCLIImagePath(p), "expected %q to be denied", p)
	}
}

// fakeCLIRegistryClient implements registry.Client for handler tests.
type fakeCLIRegistryClient struct {
	mu                  sync.Mutex
	tags                map[string][]string
	tagToManifestDigest map[string]string
	platformDigests     map[string]string
	lastPlatform        string
	packageBody         []byte
	layerDigest         string
	// rawManifests maps "path:ref" -> raw manifest bytes for GetRawManifest.
	rawManifests map[string]string
	// repos records cfg.Repository of every call, in order.
	repos []string

	getPackageCalls int32
	listTagsCalls   int32
	resolveTagCalls int32
	manifestCalls   int32

	listTagsErr   error
	resolveTagErr error
	getPackageErr error
	manifestErr   error

	// availableRepos, when non-nil, lists the cfg.Repository values this fake
	// serves; every other repository answers ErrPackageNotFound. nil keeps
	// the legacy behavior: any repository is served.
	availableRepos map[string]bool
	// repoErrs, when non-nil, maps cfg.Repository to an error every call
	// against that repository returns (takes precedence over availableRepos).
	repoErrs map[string]error
}

// repoGate applies the per-repository behavior configured via repoErrs and
// availableRepos. A nil error means the call may proceed to the path maps.
func (f *fakeCLIRegistryClient) repoGate(cfg *registry.ClientConfig) error {
	if cfg == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err, ok := f.repoErrs[cfg.Repository]; ok {
		return err
	}
	if f.availableRepos != nil && !f.availableRepos[cfg.Repository] {
		return registry.ErrPackageNotFound
	}
	return nil
}

func (f *fakeCLIRegistryClient) recordRepo(cfg *registry.ClientConfig) {
	if cfg == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.repos = append(f.repos, cfg.Repository)
}

func (f *fakeCLIRegistryClient) seenRepos() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.repos...)
}

func (f *fakeCLIRegistryClient) ListTags(_ context.Context, _ pkgLog.Logger, cfg *registry.ClientConfig, path string) ([]string, error) {
	f.recordRepo(cfg)
	atomic.AddInt32(&f.listTagsCalls, 1)
	if f.listTagsErr != nil {
		return nil, f.listTagsErr
	}
	if err := f.repoGate(cfg); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	tags, ok := f.tags[path]
	if !ok {
		return nil, registry.ErrPackageNotFound
	}
	return tags, nil
}

func (f *fakeCLIRegistryClient) ResolveTag(_ context.Context, _ pkgLog.Logger, cfg *registry.ClientConfig, path, tag string, platform *v1.Platform) (string, error) {
	f.recordRepo(cfg)
	atomic.AddInt32(&f.resolveTagCalls, 1)
	if f.resolveTagErr != nil {
		return "", f.resolveTagErr
	}
	if err := f.repoGate(cfg); err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if platform != nil {
		f.lastPlatform = platform.String()
		if d, ok := f.platformDigests[path+":"+tag+":"+platform.String()]; ok {
			return d, nil
		}
	}
	d, ok := f.tagToManifestDigest[path+":"+tag]
	if !ok {
		return "", registry.ErrPackageNotFound
	}
	return d, nil
}

func (f *fakeCLIRegistryClient) GetPackage(_ context.Context, _ pkgLog.Logger, cfg *registry.ClientConfig, _ string, _ string) (int64, string, io.ReadCloser, error) {
	f.recordRepo(cfg)
	atomic.AddInt32(&f.getPackageCalls, 1)
	if f.getPackageErr != nil {
		return 0, "", nil, f.getPackageErr
	}
	if err := f.repoGate(cfg); err != nil {
		return 0, "", nil, err
	}
	return int64(len(f.packageBody)), f.layerDigest, io.NopCloser(bytes.NewReader(f.packageBody)), nil
}

func (f *fakeCLIRegistryClient) GetRawManifest(_ context.Context, _ pkgLog.Logger, cfg *registry.ClientConfig, path, ref string) ([]byte, string, error) {
	f.recordRepo(cfg)
	atomic.AddInt32(&f.manifestCalls, 1)
	if f.manifestErr != nil {
		return nil, "", f.manifestErr
	}
	if err := f.repoGate(cfg); err != nil {
		return nil, "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	raw, ok := f.rawManifests[path+":"+ref]
	if !ok {
		return nil, "", registry.ErrPackageNotFound
	}
	return []byte(raw), "application/vnd.oci.image.manifest.v1+json", nil
}

type fakeCLIGetter struct {
	cfg     *registry.ClientConfig
	err     error
	configs map[string]*registry.ClientConfig

	// packagesCfgs maps PackageRepository name -> resolved packages config.
	// Tests that don't care about the /v1/packages/* path can leave this nil
	// and the default fixture (registry.test/deckhouse + https) is returned.
	packagesCfgs    map[string]*registry.PackagesConfig
	packagesCfgErr  error
	defaultPkgFound bool // when true, missing keys still resolve to default
}

func (g *fakeCLIGetter) Get(repository string) (*registry.ClientConfig, error) {
	if g.err != nil {
		return nil, g.err
	}

	if g.configs != nil {
		cfg, ok := g.configs[repository]
		if !ok {
			return nil, errors.New("repository not found")
		}

		return cfg, nil
	}
	if g.cfg != nil {
		return g.cfg, nil
	}
	return &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}, nil
}

func (g *fakeCLIGetter) GetPackagesConfig(packageRepositoryName string) (*registry.PackagesConfig, error) {
	if g.packagesCfgErr != nil {
		return nil, g.packagesCfgErr
	}
	if g.packagesCfgs != nil {
		if cfg, ok := g.packagesCfgs[packageRepositoryName]; ok {
			return cfg, nil
		}
		if !g.defaultPkgFound {
			return nil, errors.New("package repository not found")
		}
	}
	return &registry.PackagesConfig{Repository: "registry.test/deckhouse", Scheme: "https"}, nil
}

// cliMemCache is a simple in-memory cache.Cache used to verify cache hits.
type cliMemCache struct {
	mu      sync.Mutex
	entries map[string][]byte
	hits    int32
	misses  int32
}

func newCLIMemCache() *cliMemCache {
	return &cliMemCache{entries: map[string][]byte{}}
}

func (c *cliMemCache) Get(digest string) (int64, io.ReadCloser, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	body, ok := c.entries[digest]
	if !ok {
		atomic.AddInt32(&c.misses, 1)
		return 0, nil, pkgCache.ErrEntryNotFound
	}
	atomic.AddInt32(&c.hits, 1)
	return int64(len(body)), io.NopCloser(bytes.NewReader(body)), nil
}

func (c *cliMemCache) Set(digest string, _ string, reader io.Reader) error {
	data, err := io.ReadAll(reader)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[digest] = data
	return nil
}

// nopCLILogger satisfies log.Logger without producing output.
type nopCLILogger struct{}

func (nopCLILogger) Errorf(string, ...interface{}) {}
func (nopCLILogger) Infof(string, ...interface{})  {}
func (nopCLILogger) Warnf(string, ...interface{})  {}
func (nopCLILogger) Debugf(string, ...interface{}) {}
func (nopCLILogger) Error(string, ...interface{})  {}

// newTestProxy builds a Proxy wired up only with the bits CLIHandler needs.
// It deliberately avoids creating an http.Server / net.Listener so the tests can register the
// handler on their own mux via Proxy.CLIHandler().
func newTestProxy(t *testing.T, registryClient registry.Client, getter registry.ClientConfigGetter, c pkgCache.Cache) *Proxy {
	t.Helper()
	var opts []ProxyOption
	if c != nil {
		opts = append(opts, WithCache(c))
	}
	p := NewProxy(nil, nil, getter, nopCLILogger{}, registryClient, opts...)
	// Serve() normally initializes p.config; do the equivalent for CLIHandler tests.
	p.config = Config{}
	return p
}

// newCLITestServer mounts the proxy's CLI handler on a fresh test server.
func newCLITestServer(t *testing.T, p *Proxy) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc(cliImagesPathPrefix, p.CLIHandler())
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// getStatus GETs urlPath from srv and returns the status code, draining the
// body so connections are reused.
func getStatus(t *testing.T, srv *httptest.Server, urlPath string) int {
	t.Helper()
	resp, err := http.Get(srv.URL + urlPath)
	require.NoError(t, err)
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	return resp.StatusCode
}

func TestCLIHandler_ListTags_HappyPath(t *testing.T) {
	fake := &fakeCLIRegistryClient{
		tags: map[string][]string{
			"deckhouse-cli": {"v1.0.0", "v1.0.1"},
		},
	}
	p := newTestProxy(t, fake, &fakeCLIGetter{}, nil)

	mux := http.NewServeMux()
	mux.HandleFunc(cliImagesPathPrefix, p.CLIHandler())
	srv := httptest.NewServer(mux)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/v1/images/deckhouse-cli/tags")
	require.NoError(t, err)
	defer resp.Body.Close()

	require.Equal(t, http.StatusOK, resp.StatusCode)
	var out cliTagsResponse
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
	assert.Equal(t, "deckhouse-cli", out.Name)
	assert.Equal(t, []string{"v1.0.0", "v1.0.1"}, out.Tags)
}

func TestCLIHandler_ListTags_NotFound(t *testing.T) {
	fake := &fakeCLIRegistryClient{tags: map[string][]string{}}
	p := newTestProxy(t, fake, &fakeCLIGetter{}, nil)

	mux := http.NewServeMux()
	mux.HandleFunc(cliImagesPathPrefix, p.CLIHandler())
	srv := httptest.NewServer(mux)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/v1/images/deckhouse-cli/tags")
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
}

func TestCLIHandler_DisallowedImagePath(t *testing.T) {
	fake := &fakeCLIRegistryClient{
		tags: map[string][]string{
			"other-image": {"v1"},
		},
	}
	p := newTestProxy(t, fake, &fakeCLIGetter{}, nil)

	mux := http.NewServeMux()
	mux.HandleFunc(cliImagesPathPrefix, p.CLIHandler())
	srv := httptest.NewServer(mux)
	defer srv.Close()

	for _, urlPath := range []string{
		"/v1/images/other-image/tags",
		"/v1/images/deckhouse-cli/extras/tags",
		"/v1/images/deckhouse-cli/plugins/images/foo",
		"/v1/images/deckhouse-cli/plugins/manifests/foo",
		"/v1/images/deckhouse-cli/plugins/a/b/tags",
	} {
		resp, err := http.Get(srv.URL + urlPath)
		require.NoError(t, err, urlPath)
		assert.Equal(t, http.StatusNotFound, resp.StatusCode, urlPath)
		_ = resp.Body.Close()
	}

	// Make sure the registry was never consulted for a denied path.
	assert.Equal(t, int32(0), atomic.LoadInt32(&fake.listTagsCalls))
}

func TestCLIHandler_PullImage_HappyPathAndCache(t *testing.T) {
	const payload = "hello, world"
	fake := &fakeCLIRegistryClient{
		tagToManifestDigest: map[string]string{
			"deckhouse-cli:v1.0.1": "sha256:deadbeef",
		},
		packageBody: []byte(payload),
		layerDigest: "abc123",
	}
	cache := newCLIMemCache()
	p := newTestProxy(t, fake, &fakeCLIGetter{}, cache)

	mux := http.NewServeMux()
	mux.HandleFunc(cliImagesPathPrefix, p.CLIHandler())
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// First request: cache miss, registry consulted.
	resp, err := http.Get(srv.URL + "/v1/images/deckhouse-cli/images/v1.0.1")
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, payload, string(body))
	assert.Equal(t, "application/x-gzip", resp.Header.Get("Content-Type"))
	assert.Equal(t, `"sha256:deadbeef"`, resp.Header.Get("ETag"))
	assert.Contains(t, resp.Header.Get("Content-Disposition"), `filename="deckhouse-cli-v1.0.1.tar.gz"`)
	assert.Equal(t, int32(1), atomic.LoadInt32(&fake.resolveTagCalls))
	assert.Equal(t, int32(1), atomic.LoadInt32(&fake.getPackageCalls))

	// Give the async cache writer a moment to finish populating the cache.
	require.Eventually(t, func() bool {
		_, rd, err := cache.Get("sha256:deadbeef")
		if err == nil && rd != nil {
			_ = rd.Close()
			return true
		}
		return false
	}, cliEventuallyTimeout, cliEventuallyInterval)

	// Second request: should be served from cache, registry GetPackage NOT called again.
	resp2, err := http.Get(srv.URL + "/v1/images/deckhouse-cli/images/v1.0.1")
	require.NoError(t, err)
	body2, err := io.ReadAll(resp2.Body)
	require.NoError(t, err)
	require.NoError(t, resp2.Body.Close())
	require.Equal(t, http.StatusOK, resp2.StatusCode)
	assert.Equal(t, payload, string(body2))
	assert.Equal(t, int32(2), atomic.LoadInt32(&fake.resolveTagCalls), "resolve is always called")
	assert.Equal(t, int32(1), atomic.LoadInt32(&fake.getPackageCalls), "GetPackage must not be called again on cache hit")
	assert.GreaterOrEqual(t, atomic.LoadInt32(&cache.hits), int32(1))
}

func TestCLIHandler_PullImage_NotFound(t *testing.T) {
	fake := &fakeCLIRegistryClient{
		tagToManifestDigest: map[string]string{},
	}
	p := newTestProxy(t, fake, &fakeCLIGetter{}, nil)

	mux := http.NewServeMux()
	mux.HandleFunc(cliImagesPathPrefix, p.CLIHandler())
	srv := httptest.NewServer(mux)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/v1/images/deckhouse-cli/images/v99.99.99")
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
}

func TestCLIHandler_PullImage_BadGatewayOnRegistryError(t *testing.T) {
	fake := &fakeCLIRegistryClient{
		resolveTagErr: errors.New("boom"),
	}
	p := newTestProxy(t, fake, &fakeCLIGetter{}, nil)

	mux := http.NewServeMux()
	mux.HandleFunc(cliImagesPathPrefix, p.CLIHandler())
	srv := httptest.NewServer(mux)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/v1/images/deckhouse-cli/images/v1.0.0")
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusBadGateway, resp.StatusCode)
}

func TestCLIHandler_PullImage_PlatformSelectsChildDigest(t *testing.T) {
	const payload = "platform-specific binary"
	fake := &fakeCLIRegistryClient{
		platformDigests: map[string]string{
			"deckhouse-cli:v1.0.1:linux/amd64": "sha256:aaaaamd64",
			"deckhouse-cli:v1.0.1:linux/arm64": "sha256:bbbbarm64",
		},
		packageBody: []byte(payload),
		layerDigest: "layer123",
	}
	cache := newCLIMemCache()
	p := newTestProxy(t, fake, &fakeCLIGetter{}, cache)

	mux := http.NewServeMux()
	mux.HandleFunc(cliImagesPathPrefix, p.CLIHandler())
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// arm64: the proxy resolves the arm64 child digest and stamps it as the ETag.
	// The CLI sends os-arch (dash); the proxy maps it to the OCI os/arch platform.
	resp, err := http.Get(srv.URL + "/v1/images/deckhouse-cli/images/v1.0.1?platform=linux-arm64")
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, `"sha256:bbbbarm64"`, resp.Header.Get("ETag"))
	assert.Equal(t, "linux/arm64", fake.lastPlatform)

	// amd64: a different child digest.
	resp, err = http.Get(srv.URL + "/v1/images/deckhouse-cli/images/v1.0.1?platform=linux-amd64")
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, `"sha256:aaaaamd64"`, resp.Header.Get("ETag"))

	// Different platforms resolved to different digests, so the cache holds two
	// distinct entries - one platform can never serve another's bytes.
	require.Eventually(t, func() bool {
		_, r1, e1 := cache.Get("sha256:aaaaamd64")
		_, r2, e2 := cache.Get("sha256:bbbbarm64")
		if e1 == nil && e2 == nil {
			_ = r1.Close()
			_ = r2.Close()
			return true
		}
		return false
	}, cliEventuallyTimeout, cliEventuallyInterval)
}

func TestCLIHandler_PullImage_InvalidPlatform(t *testing.T) {
	fake := &fakeCLIRegistryClient{
		tagToManifestDigest: map[string]string{"deckhouse-cli:v1.0.1": "sha256:deadbeef"},
	}
	p := newTestProxy(t, fake, &fakeCLIGetter{}, nil)

	mux := http.NewServeMux()
	mux.HandleFunc(cliImagesPathPrefix, p.CLIHandler())
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// Not an <os>-<arch> pair: the handler answers 400 and never consults the registry.
	resp, err := http.Get(srv.URL + "/v1/images/deckhouse-cli/images/v1.0.1?platform=linux-amd64-v8-oops")
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	assert.Equal(t, int32(0), atomic.LoadInt32(&fake.resolveTagCalls))
}

func TestCLIHandler_GetManifest_HappyPath(t *testing.T) {
	const manifestJSON = `{"annotations":{"contract":"e30="}}`
	fake := &fakeCLIRegistryClient{
		rawManifests: map[string]string{
			"deckhouse-cli/plugins/foo:v1.0.0": manifestJSON,
		},
	}
	p := newTestProxy(t, fake, &fakeCLIGetter{}, nil)

	mux := http.NewServeMux()
	mux.HandleFunc(cliImagesPathPrefix, p.CLIHandler())
	srv := httptest.NewServer(mux)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/v1/images/deckhouse-cli/plugins/foo/manifests/v1.0.0")
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())

	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "application/vnd.oci.image.manifest.v1+json", resp.Header.Get("Content-Type"))
	// The proxy returns the manifest bytes verbatim - it does not decode the contract.
	assert.Equal(t, manifestJSON, string(body))
	assert.Equal(t, int32(1), atomic.LoadInt32(&fake.manifestCalls))
	// The manifest fetch pulls no image/layer.
	assert.Equal(t, int32(0), atomic.LoadInt32(&fake.getPackageCalls))
}

func TestCLIHandler_GetManifest_NotFound(t *testing.T) {
	fake := &fakeCLIRegistryClient{rawManifests: map[string]string{}}
	p := newTestProxy(t, fake, &fakeCLIGetter{}, nil)

	mux := http.NewServeMux()
	mux.HandleFunc(cliImagesPathPrefix, p.CLIHandler())
	srv := httptest.NewServer(mux)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/v1/images/deckhouse-cli/plugins/foo/manifests/v9.9.9")
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
}

// TestCLIHandler_ResolvesArtifactsAtRegistryRoot: with the official registry
// layout (CLI artifacts above the edition segment) the first request probes
// the cluster repository, finds nothing there and falls through to the
// registry root; every later request goes straight to the remembered root.
func TestCLIHandler_ResolvesArtifactsAtRegistryRoot(t *testing.T) {
	fake := &fakeCLIRegistryClient{
		availableRepos: map[string]bool{"registry.deckhouse.io/deckhouse": true},
		tags: map[string][]string{
			"deckhouse-cli":             {"v1.0.0"},
			"deckhouse-cli/plugins":     {"foo"},
			"deckhouse-cli/plugins/foo": {"v0.1.0"},
		},
		tagToManifestDigest: map[string]string{
			"deckhouse-cli/plugins/foo:v0.1.0": "sha256:feedface",
		},
		rawManifests: map[string]string{
			"deckhouse-cli/plugins/foo:v0.1.0": `{"schemaVersion":2}`,
		},
		packageBody: []byte("plugin-binary"),
		layerDigest: "abc123",
	}
	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{
		Repository: "registry.deckhouse.io/deckhouse/ee",
		Scheme:     "https",
		Auth:       "bGljZW5zZS10b2tlbjpzZWNyZXQ=",
	}}
	p := newTestProxy(t, fake, getter, nil)

	mux := http.NewServeMux()
	mux.HandleFunc(cliImagesPathPrefix, p.CLIHandler())
	srv := httptest.NewServer(mux)
	defer srv.Close()

	for _, urlPath := range []string{
		"/v1/images/deckhouse-cli/tags",
		"/v1/images/deckhouse-cli/plugins/tags",
		"/v1/images/deckhouse-cli/plugins/foo/tags",
		"/v1/images/deckhouse-cli/plugins/foo/manifests/v0.1.0",
		"/v1/images/deckhouse-cli/plugins/foo/images/v0.1.0",
	} {
		resp, err := http.Get(srv.URL + urlPath)
		require.NoError(t, err, urlPath)
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusOK, resp.StatusCode, urlPath)
	}

	repos := fake.seenRepos()
	// The first request probes the cluster repo and falls through to the
	// root; the remaining ones (tags, manifest, resolve + pull) hit the
	// remembered root directly: seven registry calls in total.
	require.Len(t, repos, 7)
	assert.Equal(t, "registry.deckhouse.io/deckhouse/ee", repos[0], "the cluster repository probes first")
	for _, repo := range repos[1:] {
		assert.Equal(t, "registry.deckhouse.io/deckhouse", repo, "CLI artifacts are served from the registry root")
	}
	// The rest of the registry config travels unchanged.
	cfg, err := getter.Get(registry.DefaultRepository)
	require.NoError(t, err)
	assert.Equal(t, "registry.deckhouse.io/deckhouse/ee", cfg.Repository, "the getter-owned config must not be mutated")
}

// TestCLIHandler_KeepsRepositoryWithoutEdition: a cluster repository with no
// edition segment (dev registries, air-gapped mirrors) is used as is.
func TestCLIHandler_KeepsRepositoryWithoutEdition(t *testing.T) {
	fake := &fakeCLIRegistryClient{
		tags: map[string][]string{"deckhouse-cli/plugins/foo": {"v0.1.0"}},
	}
	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{
		Repository: "dev-registry.deckhouse.io/sys/deckhouse-oss",
		Scheme:     "https",
	}}
	p := newTestProxy(t, fake, getter, nil)

	mux := http.NewServeMux()
	mux.HandleFunc(cliImagesPathPrefix, p.CLIHandler())
	srv := httptest.NewServer(mux)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/v1/images/deckhouse-cli/plugins/foo/tags")
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	assert.Equal(t, []string{"dev-registry.deckhouse.io/sys/deckhouse-oss"}, fake.seenRepos())
}

// TestCLIHandler_MirroredLayoutServedFromClusterRepo: a registry filled by
// `d8 mirror push registry.local/dest/ee` keeps the CLI artifacts under the
// cluster repository itself; every route serves from there and the trimmed
// root is never consulted.
func TestCLIHandler_MirroredLayoutServedFromClusterRepo(t *testing.T) {
	fake := &fakeCLIRegistryClient{
		availableRepos: map[string]bool{"registry.local/dest/ee": true},
		tags: map[string][]string{
			"deckhouse-cli/plugins/foo": {"v0.1.0"},
		},
		tagToManifestDigest: map[string]string{
			"deckhouse-cli/plugins/foo:v0.1.0": "sha256:feedface",
		},
		rawManifests: map[string]string{
			"deckhouse-cli/plugins/foo:v0.1.0": `{"schemaVersion":2}`,
		},
		packageBody: []byte("plugin-binary"),
		layerDigest: "abc123",
	}
	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{
		Repository: "registry.local/dest/ee",
		Scheme:     "https",
	}}
	p := newTestProxy(t, fake, getter, nil)
	srv := newCLITestServer(t, p)

	for _, urlPath := range []string{
		"/v1/images/deckhouse-cli/plugins/foo/tags",
		"/v1/images/deckhouse-cli/plugins/foo/manifests/v0.1.0",
		"/v1/images/deckhouse-cli/plugins/foo/images/v0.1.0",
	} {
		assert.Equal(t, http.StatusOK, getStatus(t, srv, urlPath), urlPath)
	}

	// tags, manifest, resolve + pull: four calls, all at the cluster repo.
	repos := fake.seenRepos()
	require.Len(t, repos, 4)
	for _, repo := range repos {
		assert.Equal(t, "registry.local/dest/ee", repo, "mirrored artifacts are served as pushed")
	}
}

// TestCLIHandler_BothLayoutsPreferTheClusterRepo: when both roots hold CLI
// artifacts (e.g. sibling mirrors of two editions under one prefix), the
// cluster's own repository wins.
func TestCLIHandler_BothLayoutsPreferTheClusterRepo(t *testing.T) {
	fake := &fakeCLIRegistryClient{
		availableRepos: map[string]bool{
			"registry.local/dest/ee": true,
			"registry.local/dest":    true,
		},
		tags: map[string][]string{"deckhouse-cli/plugins/foo": {"v0.1.0"}},
	}
	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.local/dest/ee"}}
	p := newTestProxy(t, fake, getter, nil)
	srv := newCLITestServer(t, p)

	require.Equal(t, http.StatusOK, getStatus(t, srv, "/v1/images/deckhouse-cli/plugins/foo/tags"))
	assert.Equal(t, []string{"registry.local/dest/ee"}, fake.seenRepos())
}

// TestCLIHandler_NotFoundInAllRoots: when no candidate root holds the image,
// the client gets 404 and both candidates were probed; the next request
// probes again (failures are not remembered).
func TestCLIHandler_NotFoundInAllRoots(t *testing.T) {
	fake := &fakeCLIRegistryClient{availableRepos: map[string]bool{}}
	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.deckhouse.io/deckhouse/ee"}}
	p := newTestProxy(t, fake, getter, nil)
	srv := newCLITestServer(t, p)

	require.Equal(t, http.StatusNotFound, getStatus(t, srv, "/v1/images/deckhouse-cli/plugins/foo/tags"))
	require.Equal(t, http.StatusNotFound, getStatus(t, srv, "/v1/images/deckhouse-cli/plugins/foo/images/v0.1.0"))

	assert.Equal(t, []string{
		"registry.deckhouse.io/deckhouse/ee", "registry.deckhouse.io/deckhouse",
		"registry.deckhouse.io/deckhouse/ee", "registry.deckhouse.io/deckhouse",
	}, fake.seenRepos())
}

// TestCLIHandler_ErrorOnClusterRepoFallsToRoot: a cluster repo hidden behind
// 401/403 (registries that mask existence) does not block the artifacts
// served by the trimmed root, and the root is remembered.
func TestCLIHandler_ErrorOnClusterRepoFallsToRoot(t *testing.T) {
	fake := &fakeCLIRegistryClient{
		repoErrs:       map[string]error{"registry.deckhouse.io/deckhouse/ee": &transport.Error{StatusCode: http.StatusForbidden}},
		availableRepos: map[string]bool{"registry.deckhouse.io/deckhouse": true},
		tags:           map[string][]string{"deckhouse-cli/plugins/foo": {"v0.1.0"}},
	}
	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.deckhouse.io/deckhouse/ee"}}
	p := newTestProxy(t, fake, getter, nil)
	srv := newCLITestServer(t, p)

	require.Equal(t, http.StatusOK, getStatus(t, srv, "/v1/images/deckhouse-cli/plugins/foo/tags"))
	require.Equal(t, http.StatusOK, getStatus(t, srv, "/v1/images/deckhouse-cli/plugins/foo/tags"))

	// The second request skips the failing cluster repo entirely.
	assert.Equal(t, []string{
		"registry.deckhouse.io/deckhouse/ee", "registry.deckhouse.io/deckhouse",
		"registry.deckhouse.io/deckhouse",
	}, fake.seenRepos())
}

// TestCLIHandler_NetworkErrorDoesNotPinRoot: a network failure on the cluster
// repo serves the request from the trimmed root but is not remembered - the
// next request probes the cluster repo again.
func TestCLIHandler_NetworkErrorDoesNotPinRoot(t *testing.T) {
	fake := &fakeCLIRegistryClient{
		repoErrs:       map[string]error{"registry.deckhouse.io/deckhouse/ee": errors.New("connection reset")},
		availableRepos: map[string]bool{"registry.deckhouse.io/deckhouse": true},
		tags:           map[string][]string{"deckhouse-cli/plugins/foo": {"v0.1.0"}},
	}
	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.deckhouse.io/deckhouse/ee"}}
	p := newTestProxy(t, fake, getter, nil)
	srv := newCLITestServer(t, p)

	require.Equal(t, http.StatusOK, getStatus(t, srv, "/v1/images/deckhouse-cli/plugins/foo/tags"))
	require.Equal(t, http.StatusOK, getStatus(t, srv, "/v1/images/deckhouse-cli/plugins/foo/tags"))

	assert.Equal(t, []string{
		"registry.deckhouse.io/deckhouse/ee", "registry.deckhouse.io/deckhouse",
		"registry.deckhouse.io/deckhouse/ee", "registry.deckhouse.io/deckhouse",
	}, fake.seenRepos())
}

// TestCLIHandler_BadGatewayWhenAllRootsFailHard: with no root serving the
// image and at least one failing with a non-404 error, the client gets 502,
// not a misleading 404.
func TestCLIHandler_BadGatewayWhenAllRootsFailHard(t *testing.T) {
	fake := &fakeCLIRegistryClient{
		repoErrs:       map[string]error{"registry.deckhouse.io/deckhouse/ee": errors.New("boom")},
		availableRepos: map[string]bool{},
	}
	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.deckhouse.io/deckhouse/ee"}}
	p := newTestProxy(t, fake, getter, nil)
	srv := newCLITestServer(t, p)

	assert.Equal(t, http.StatusBadGateway, getStatus(t, srv, "/v1/images/deckhouse-cli/plugins/foo/tags"))
}

// TestCLIHandler_RegistrySwitchReprobes: rewriting the deckhouse-registry
// secret (registry switch) changes the cluster repository; the remembered
// root no longer matches and the new repository is probed from scratch.
func TestCLIHandler_RegistrySwitchReprobes(t *testing.T) {
	fake := &fakeCLIRegistryClient{
		availableRepos: map[string]bool{
			"registry.deckhouse.io/deckhouse": true,
			"registry.new/dh/ee":              true,
		},
		tags: map[string][]string{"deckhouse-cli/plugins/foo": {"v0.1.0"}},
	}
	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.deckhouse.io/deckhouse/ee"}}
	p := newTestProxy(t, fake, getter, nil)
	srv := newCLITestServer(t, p)

	require.Equal(t, http.StatusOK, getStatus(t, srv, "/v1/images/deckhouse-cli/plugins/foo/tags"))

	getter.cfg = &registry.ClientConfig{Repository: "registry.new/dh/ee"}
	require.Equal(t, http.StatusOK, getStatus(t, srv, "/v1/images/deckhouse-cli/plugins/foo/tags"))

	assert.Equal(t, []string{
		"registry.deckhouse.io/deckhouse/ee", "registry.deckhouse.io/deckhouse",
		"registry.new/dh/ee",
	}, fake.seenRepos())
}

// TestCLIHandler_ArtifactsMoveReprobes: when the artifacts move between the
// roots (a re-mirror with a different layout), a 404 on the remembered root
// falls through within the same request and the memo follows the move.
func TestCLIHandler_ArtifactsMoveReprobes(t *testing.T) {
	fake := &fakeCLIRegistryClient{
		availableRepos: map[string]bool{"registry.local/dest": true},
		tags:           map[string][]string{"deckhouse-cli/plugins/foo": {"v0.1.0"}},
	}
	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.local/dest/ee"}}
	p := newTestProxy(t, fake, getter, nil)
	srv := newCLITestServer(t, p)

	require.Equal(t, http.StatusOK, getStatus(t, srv, "/v1/images/deckhouse-cli/plugins/foo/tags"))

	// The user re-mirrors: the artifacts now live under the cluster repo.
	fake.mu.Lock()
	fake.availableRepos = map[string]bool{"registry.local/dest/ee": true}
	fake.mu.Unlock()

	require.Equal(t, http.StatusOK, getStatus(t, srv, "/v1/images/deckhouse-cli/plugins/foo/tags"))
	require.Equal(t, http.StatusOK, getStatus(t, srv, "/v1/images/deckhouse-cli/plugins/foo/tags"))

	assert.Equal(t, []string{
		"registry.local/dest/ee", "registry.local/dest",
		"registry.local/dest", "registry.local/dest/ee",
		"registry.local/dest/ee",
	}, fake.seenRepos())
}
