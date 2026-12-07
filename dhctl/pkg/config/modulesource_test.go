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

package config

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	crv1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"
	"sigs.k8s.io/yaml"

	registry_const "github.com/deckhouse/deckhouse/go_lib/registry/const"
	"github.com/deckhouse/deckhouse/pkg/deckhouse-registry/module"
	"github.com/deckhouse/deckhouse/pkg/deckhouse-registry/service"
	"github.com/deckhouse/deckhouse/pkg/log"
	"github.com/deckhouse/deckhouse/pkg/registry"
	"github.com/deckhouse/deckhouse/pkg/registry/fake"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app/options"
	"github.com/deckhouse/deckhouse/dhctl/pkg/config/digests"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/client"
	"github.com/deckhouse/deckhouse/dhctl/pkg/util/image"
)

// dockerCfg for registry.example.io with auth "user:pass".
const testModuleSourceDockerCfg = "eyJhdXRocyI6IHsicmVnaXN0cnkuZXhhbXBsZS5pbyI6IHsiYXV0aCI6ICJkWE5sY2pwd1lYTnoifX19"

func TestParseModuleDocs(t *testing.T) {
	docs := []string{
		`
apiVersion: deckhouse.io/v1alpha1
kind: ModuleSource
metadata:
  name: deckhouse
spec:
  registry:
    repo: registry.example.io/modules
    dockerCfg: ` + testModuleSourceDockerCfg + `
    scheme: HTTP
    ca: |
      -----BEGIN CERTIFICATE-----
`,
		`
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: cloud-provider-dvp
spec:
  enabled: true
  version: 1
  source: deckhouse
  settings:
    layout: Standard
`,
		// Neither of these must be picked up: the deckhouse ModuleConfig is registry
		// configuration, not a provider, and the ClusterConfiguration is not a module at all.
		`
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: deckhouse
spec:
  version: 1
  settings:
    releaseChannel: EarlyAccess
`,
		`
apiVersion: deckhouse.io/v1alpha2
kind: ModulePullOverride
metadata:
  name: cloud-provider-dvp
spec:
  imageTag: mr1
`,
		`
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
`,
		"   ",
	}

	md, err := ParseModuleDocs(docs)
	require.NoError(t, err)

	require.Len(t, md.Sources, 1)
	require.Equal(t, "deckhouse", md.Sources[0].GetName())
	require.Equal(t, "registry.example.io/modules", md.Sources[0].Spec.Registry.Repo)
	require.Equal(t, "HTTP", md.Sources[0].Spec.Registry.Scheme)
	require.Contains(t, md.Sources[0].Spec.Registry.CA, "BEGIN CERTIFICATE")

	require.Len(t, md.ProviderConfigs, 1)
	require.Equal(t, "deckhouse", md.providerSource("cloud-provider-dvp"))
	require.Equal(t, "Standard", md.ProviderConfigs["cloud-provider-dvp"].Spec.Settings["layout"])

	require.Equal(t, "EarlyAccess", md.ReleaseChannel)
	require.Equal(t, "mr1", md.ImageTags["cloud-provider-dvp"])
	// The channel is kebab-cased the way release images are tagged.
	require.Equal(t, "early-access", md.releaseChannelTag())
}

func TestParseModuleDocsNothingFound(t *testing.T) {
	md, err := ParseModuleDocs([]string{"", "\n"})
	require.NoError(t, err)
	require.Empty(t, md.Sources)
	require.Empty(t, md.ProviderConfigs)
	// No deckhouse ModuleConfig at all: the controller's built-in policy is Stable.
	require.Equal(t, "stable", md.releaseChannelTag())
}

func TestResolveModuleProviderBundleNotAModule(t *testing.T) {
	// No ModuleConfig for the provider - the in-tree path, which must not be reported as
	// external and must not touch a registry.
	ref, err := resolveModuleProviderBundle(context.Background(), "yandex", configModuleDocs([]string{ensureClusterConfigDoc("Yandex")}), testModuleOptions(t, "yandex"))
	require.NoError(t, err)
	require.Empty(t, ref.Digest)
}

// A bare cloud-provider ModuleConfig - no spec.source, no ModulePullOverride - is enough for a
// module this image does not ship, and it is also the only shape an operator can write: the
// admission webhook rejects a spec.source that is not among the module's availableSources, which
// a module shipped with deckhouse does not have. images_digests.json keeps a section for the
// module until the build stops producing it, and that leftover must not win over the operator's
// ModuleConfig. The <Provider>ClusterConfiguration alongside it is the legacy infrastructure
// document, not a vote on where the module comes from.
// A missing release image says nothing about whether the channel, the module or the registry is the
// wrong one, and a named source is no exception: the error keeps the registry's answer and lists
// every way out.
func TestResolveModuleProviderBundleMissingReleaseExplainsItself(t *testing.T) {
	stubModuleCatalog(t, newModuleStand("registry.example.io/modules"))

	bareModuleConfig := `
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: cloud-provider-openstack
spec:
  enabled: true
  version: 1
`

	requireReleaseHint := func(t *testing.T, err error) {
		t.Helper()

		require.ErrorIs(t, err, registry.ErrImageNotFound)
		require.ErrorContains(t, err, "/cloud-provider-openstack/release:stable: ")
		require.ErrorContains(t, err, "\nThe registry holds no release image of module \"cloud-provider-openstack\"")
	}

	t.Run("no source named", func(t *testing.T) {
		_, err := resolveModuleProviderBundle(context.Background(), "openstack",
			configModuleDocs([]string{ensureRegistryMCDoc, bareModuleConfig}), testModuleOptions(t))
		requireReleaseHint(t, err)
	})

	t.Run("default source named", func(t *testing.T) {
		_, err := resolveModuleProviderBundle(context.Background(), "openstack",
			configModuleDocs([]string{ensureRegistryMCDoc, bareModuleConfig + "  source: deckhouse\n"}), testModuleOptions(t))
		requireReleaseHint(t, err)
	})

	t.Run("source named", func(t *testing.T) {
		_, err := resolveModuleProviderBundle(context.Background(), "openstack", configModuleDocs([]string{
			ensureRegistryMCDoc,
			testModuleSourceDoc(t, "registry.example.io/modules"),
			bareModuleConfig + "  source: dev\n",
		}), testModuleOptions(t))
		requireReleaseHint(t, err)
	})
}

func TestResolveModuleProviderBundleBareModuleConfigModuleNotInImage(t *testing.T) {
	const moduleRepo = "r.example.com/test/modules/cloud-provider-dvp"

	stubEmbeddedDigests(t, `{"cloudProviderDvp": {"terraformManager": "sha256:embedded"}}`)

	reg := newModuleStand(moduleRepo).
		addImage(t, moduleRepo+"/release", "stable", map[string]string{"version.json": `{"version": "1.0.0"}`}).
		addImage(t, moduleRepo, "v1.0.0", map[string]string{"images_digests.json": `{"terraformManager": "` + testBundleDigest + `"}`})
	stubModuleCatalog(t, reg)

	ref, err := resolveModuleProviderBundle(context.Background(), "dvp", configModuleDocs([]string{
		ensureRegistryMCDoc,
		ensureClusterConfigDoc("DVP"), `
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: cloud-provider-dvp
spec:
  enabled: true
  version: 1
  settings:
    layout: Standard
`}), testModuleOptions(t))
	require.NoError(t, err)
	require.Equal(t, moduleRepo+"@"+testBundleDigest, ref.Image)
	require.NotEqual(t, "sha256:embedded", ref.Digest, "the leftover digests section must not win over the ModuleConfig")
}

// The OpenStack regression: the published getting-started configuration for OpenStack ships a
// ClusterConfiguration, a BARE cloud-provider-openstack ModuleConfig and an
// OpenStackClusterConfiguration in one file (docs/site/_includes/getting_started/
// openstack_selectel/partials/config.yml.standard.other.inc, and the VK and _ru_ copies of it).
// Every edition that carries the provider ships modules/030-cloud-provider-openstack, so that
// bare ModuleConfig must not send dhctl to a registry - doing so aborts LoadConfigFromFile on a
// fetch error before any preflight check runs, with no fallback.
func TestResolveModuleProviderBundleBareModuleConfigModuleInImageStaysInternal(t *testing.T) {
	reg := newModuleStand("r.example.com/test/modules").failing(fmt.Errorf("the registry must not be touched at all"))
	stubModuleCatalog(t, reg)

	ref, err := resolveModuleProviderBundle(context.Background(), "openstack", configModuleDocs([]string{
		ensureRegistryMCDoc,
		ensureClusterConfigDoc("OpenStack"), `
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: cloud-provider-openstack
spec:
  enabled: true
  version: 1
`}), testModuleOptions(t, "openstack"))
	require.NoError(t, err)
	require.Empty(t, ref.Digest)
	require.Empty(t, reg.tags)
}

// A modules directory that cannot be read at all - dhctl running somewhere the install tree was
// never unpacked - answers "shipped", so a bare ModuleConfig resolves from the embedded digests
// instead of turning the provider external on a filesystem that carries no evidence either way.
// The two explicit opt-ins are read off the documents and do not consult the directory at all.
func TestProviderIsExternalUnreadableModulesDir(t *testing.T) {
	missing := &options.GlobalOptions{ModulesDir: filepath.Join(t.TempDir(), "no-such-modules-dir")}

	for _, tc := range []struct {
		name     string
		doc      string
		external bool
	}{
		{"bare ModuleConfig", `
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: cloud-provider-dvp
spec:
  enabled: true
  version: 1
`, false},
		{"spec.source", testProviderMCWithSourceDoc, true},
		{"ModulePullOverride", `
apiVersion: deckhouse.io/v1alpha2
kind: ModulePullOverride
metadata:
  name: cloud-provider-dvp
spec:
  imageTag: mr1
`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			md, err := ParseModuleDocs([]string{tc.doc})
			require.NoError(t, err)
			require.Equal(t, tc.external, md.providerIsExternal("dvp", missing))
		})
	}
}

// A bare ModuleConfig opts a module this image does not ship into the module chain only while it
// enables the module. An explicit pin is an opt-in only while the ModuleConfig is not disabled.
func TestProviderIsExternalDisabledModuleConfig(t *testing.T) {
	notShipped := testModuleOptions(t)

	for _, tc := range []struct {
		name     string
		enabled  string
		external bool
	}{
		{"enabled", "  enabled: true\n", true},
		{"enabled omitted", "", true},
		{"disabled", "  enabled: false\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			md, err := ParseModuleDocs([]string{`
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: cloud-provider-dvp
spec:
  version: 1
` + tc.enabled})
			require.NoError(t, err)
			require.Equal(t, tc.external, md.providerIsExternal("dvp", notShipped))
		})
	}

	md, err := ParseModuleDocs([]string{strings.Replace(testProviderMCWithSourceDoc, "enabled: true", "enabled: false", 1)})
	require.NoError(t, err)
	require.False(t, md.providerIsExternal("dvp", notShipped), "spec.enabled: false outranks spec.source")

	md, err = ParseModuleDocs([]string{strings.Replace(testProviderMCWithSourceDoc, "enabled: true", "enabled: false", 1), `
apiVersion: deckhouse.io/v1alpha2
kind: ModulePullOverride
metadata:
  name: cloud-provider-dvp
spec:
  imageTag: mr1
`})
	require.NoError(t, err)
	require.False(t, md.providerIsExternal("dvp", notShipped), "spec.enabled: false outranks ModulePullOverride")
}

// A document that does not decode is left for parseDocument, which names the kind and prints
// the numbered lines. The module documents around it still have to be read.
func TestParseModuleDocsSkipsMalformedDocument(t *testing.T) {
	const malformed = "kind: ModuleConfig\n\tname: broken\n"

	// Pinned so the case cannot quietly turn into a document that decodes fine.
	require.Error(t, yaml.Unmarshal([]byte(malformed), new(unstructured.Unstructured)))

	md, err := ParseModuleDocs([]string{malformed, testProviderMCWithSourceDoc})
	require.NoError(t, err)
	require.Equal(t, "dev", md.providerSource("cloud-provider-dvp"))
}

// Both explicit opt-ins outrank the modules directory. A provider whose module this image does
// ship can still be pointed at one specific module build - a dev tag, a ModuleSource of its own
// - and that is the only way to test such a build at bootstrap.
func TestResolveModuleProviderBundleExplicitOptInBeatsShippedModule(t *testing.T) {
	const moduleRepo = "r.example.com/test/modules/cloud-provider-openstack"

	for _, tc := range []struct {
		name string
		doc  string
		tag  string
	}{
		{"spec.source", `
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: cloud-provider-openstack
spec:
  enabled: true
  version: 1
  source: deckhouse
`, "v1.0.0"},
		{"ModulePullOverride", `
apiVersion: deckhouse.io/v1alpha2
kind: ModulePullOverride
metadata:
  name: cloud-provider-openstack
spec:
  imageTag: mr1
`, "mr1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := newModuleStand(moduleRepo).
				addImage(t, moduleRepo+"/release", "stable", map[string]string{"version.json": `{"version": "1.0.0"}`}).
				addImage(t, moduleRepo, tc.tag, map[string]string{"images_digests.json": `{"terraformManager": "` + testBundleDigest + `"}`})
			stubModuleCatalog(t, reg)

			ref, err := resolveModuleProviderBundle(context.Background(), "openstack",
				configModuleDocs([]string{ensureRegistryMCDoc, tc.doc}), testModuleOptions(t, "openstack"))
			require.NoError(t, err)
			require.Equal(t, tc.tag, reg.tags[moduleRepo])
			require.Equal(t, moduleRepo+"@"+testBundleDigest, ref.Image)
		})
	}
}

func TestResolveModuleProviderBundleUnknownSource(t *testing.T) {
	// A ModuleConfig naming a ModuleSource that is not in the configuration is a hard error:
	// falling back to the main registry would pull a different module than was asked for. The
	// one exception, "deckhouse", is covered by TestResolveModuleProviderBundleDefaultSource.
	// Stocked so that a fallback would succeed and the test would pass by accident.
	stubEmbeddedDigests(t, `{"cloudProviderDvp": {"terraformManager": "sha256:embedded"}}`)

	_, err := resolveProviderBundleRef(context.Background(), "dvp", configModuleDocs([]string{`
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: cloud-provider-dvp
spec:
  enabled: true
  version: 1
  source: missing
`}), testModuleOptions(t))
	require.ErrorContains(t, err, "missing")
}

func TestModuleSourceRegistryConfig(t *testing.T) {
	t.Run("credentials from dockerCfg", func(t *testing.T) {
		source := &ModuleSource{Spec: ModuleSourceSpec{Registry: ModuleSourceRegistry{
			Repo:      "registry.example.io/modules",
			DockerCfg: testModuleSourceDockerCfg,
			CA:        "ca-pem",
		}}}

		conf, err := source.RegistryConfig()
		require.NoError(t, err)
		require.Equal(t, "registry.example.io/modules", conf.GetRegistry())
		// Not set in the source, so the CRD default applies.
		require.Equal(t, "HTTPS", conf.GetScheme())
		require.Equal(t, "user", conf.GetUsername())
		require.Equal(t, "pass", conf.GetPassword())
		require.Equal(t, "ca-pem", conf.GetCA())
	})

	t.Run("anonymous access", func(t *testing.T) {
		source := &ModuleSource{Spec: ModuleSourceSpec{Registry: ModuleSourceRegistry{
			Repo:   "registry.example.io/modules",
			Scheme: "HTTP",
		}}}

		conf, err := source.RegistryConfig()
		require.NoError(t, err)
		require.Equal(t, "HTTP", conf.GetScheme())
		require.Empty(t, conf.GetUsername())
	})

	t.Run("masked credentials explain the missing permission", func(t *testing.T) {
		source := &ModuleSource{Spec: ModuleSourceSpec{Registry: ModuleSourceRegistry{
			Repo:      "registry.example.io/modules",
			DockerCfg: "<omitted>",
		}}}

		_, err := source.RegistryConfig()
		require.ErrorContains(t, err, "credentials are masked")
		require.ErrorContains(t, err, "modulesources/sensitive")
	})

	t.Run("no repo", func(t *testing.T) {
		_, err := (&ModuleSource{}).RegistryConfig()
		require.Error(t, err)
	})
}

// dhctl creates ModuleConfigs in the cluster out of this struct, so an unset source must not be
// serialised at all - otherwise the synthesised deckhouse/global configs carry source: "".
func TestModuleConfigSpecSourceOmitted(t *testing.T) {
	data, err := yaml.Marshal(ModuleConfig{Spec: ModuleConfigSpec{Version: 1}})
	require.NoError(t, err)
	require.NotContains(t, string(data), "source")
}

func TestModuleDocsDefaultModuleRepo(t *testing.T) {
	// No spec.source: the module rides along in the deckhouse registry under /modules, with the
	// credentials the deckhouse ModuleConfig already carries.
	docs := []string{ensureRegistryMCDoc, `
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: cloud-provider-dvp
spec:
  version: 1
`}

	md, err := ParseModuleDocs(docs)
	require.NoError(t, err)

	repo, conf, err := md.moduleRepo("cloud-provider-dvp", md.providerSource("cloud-provider-dvp"))
	require.NoError(t, err)
	require.Equal(t, "r.example.com/test/modules", repo)
	require.Equal(t, "test-user", conf.GetUsername())
}

// LoadConfigFromFile hands resolveModuleProviderBundle a context with no deadline, so the only
// thing bounding a registry request is the client's own timeout. A registry that accepts the
// connection and then answers nothing is the case that matters: without a deadline dhctl hangs at
// config load instead of failing.
func TestModuleCatalogRequestHasItsOwnDeadline(t *testing.T) {
	stalled := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
		<-stalled
	}))
	t.Cleanup(func() {
		close(stalled)
		srv.Close()
	})

	orig := registryRequestTimeout
	registryRequestTimeout = 150 * time.Millisecond
	t.Cleanup(func() { registryRequestTimeout = orig })

	repo := strings.TrimPrefix(srv.URL, "http://") + "/modules"

	conf, err := image.NewRegistryConfig("HTTP", repo, "", "", "")
	require.NoError(t, err)

	catalog := moduleCatalog(conf, repo)

	done := make(chan error, 1)
	go func() {
		_, err := catalog.Module("cloud-provider-dvp").Releases().Fetch(context.Background(), "stable")
		done <- err
	}()

	select {
	case err := <-done:
		require.Error(t, err, "a stalled registry must not answer successfully")
	case <-time.After(5 * time.Second):
		t.Fatal("the registry request outlived the client timeout: it has no deadline of its own")
	}
}

// A token-auth registry denies anything outside the identity's scope whether or not the target
// exists, so pointing at another channel or registry on a denial sends the operator down a dead end.
func TestReleaseHintClassifiesRegistryFailure(t *testing.T) {
	for _, tc := range []struct {
		name     string
		err      error
		wantHint bool
	}{
		{name: "repository missing", err: fmt.Errorf("wrapped: %w", registry.ErrRepositoryNotFound), wantHint: true},
		{name: "tag missing", err: fmt.Errorf("wrapped: %w", registry.ErrImageNotFound), wantHint: true},
		{name: "access denied", err: fmt.Errorf("wrapped: %w", registry.ErrAccessDenied), wantHint: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hint := releaseHint(tc.err, "cloud-provider-openstack", "stable")
			if !tc.wantHint {
				require.Empty(t, hint)

				return
			}

			require.Contains(t, hint, `release channel "stable"`)
			require.Contains(t, hint, `spec.settings.releaseChannel in ModuleConfig "deckhouse"`)
			require.Contains(t, hint, `spec.source of ModuleConfig "cloud-provider-openstack"`)
			require.Contains(t, hint, `ModulePullOverride "cloud-provider-openstack" with spec.imageTag`)
		})
	}
}

// recordingClient records the tag and the reads of each repository and can fail every request.
// pkg/registry/fake stores images but records no requests, and half of these tests assert on the
// request itself - that the release image was NOT fetched when an override pins the tag.
//
// The path is tracked here rather than read back from the client: fake.Client.GetRegistry()
// returns only the host, while the registry.Client contract promises host plus segments.
type recordingClient struct {
	registry.Client

	path  string
	stand *moduleStand
}

func (c *recordingClient) WithSegment(segments ...string) registry.Client {
	return &recordingClient{
		Client: c.Client.WithSegment(segments...),
		path:   path.Join(append([]string{c.path}, segments...)...),
		stand:  c.stand,
	}
}

// GetDigest is how the chain asks which image a tag names, so the tag is recorded here.
func (c *recordingClient) GetDigest(ctx context.Context, tag string) (*crv1.Hash, error) {
	c.stand.tags[c.path] = tag
	if c.stand.err != nil {
		return nil, c.stand.err
	}

	hash, err := c.Client.GetDigest(ctx, tag)
	if c.stand.afterDigest != nil {
		c.stand.afterDigest()
	}

	return hash, err
}

func (c *recordingClient) GetImage(ctx context.Context, tag string, opts ...registry.ImageGetOption) (registry.Image, error) {
	// A read by digest follows a recorded tag request and must not overwrite it.
	if !strings.HasPrefix(tag, "sha256:") {
		c.stand.tags[c.path] = tag
	}
	c.stand.reads[c.path]++
	if c.stand.err != nil {
		return nil, c.stand.err
	}

	return c.Client.GetImage(ctx, tag, opts...)
}

// moduleStand is the registry the module chain talks to. It keeps the shape the hand-rolled fake
// had - images, recorded tags, recorded configs, an optional injected failure - so the assertions
// in this file read exactly as they did.
type moduleStand struct {
	reg   *fake.Registry
	tags  map[string]string
	reads map[string]int
	confs map[string]*image.RegistryConfig
	err   error
	// afterDigest runs after a digest request was answered, before the answer is used.
	afterDigest func()
}

// newModuleStand takes any full repository path and serves the registry its host names.
func newModuleStand(repo string) *moduleStand {
	host, _ := splitHostPath(repo)

	return &moduleStand{
		reg:   fake.NewRegistry(host),
		tags:  map[string]string{},
		reads: map[string]int{},
		confs: map[string]*image.RegistryConfig{},
	}
}

// addImage publishes an image at repo:tag. repo carries the host, which the registry already is.
func (s *moduleStand) addImage(t *testing.T, repo, tag string, files map[string]string) *moduleStand {
	t.Helper()
	_, inside := splitHostPath(repo)
	s.reg.MustAddImage(inside, tag, testImage(t, files))

	return s
}

// failing makes every image request answer err, for the cases a stocked registry cannot express.
func (s *moduleStand) failing(err error) *moduleStand {
	s.err = err

	return s
}

// stubModuleCatalog routes the module chain at the stand instead of a real registry.
func stubModuleCatalog(t *testing.T, stand *moduleStand) {
	t.Helper()

	orig := moduleCatalog
	moduleCatalog = func(conf *image.RegistryConfig, repo string) *module.Catalog {
		stand.confs[repo] = conf

		_, rest := splitHostPath(repo)

		cli := registry.Client(fake.NewClient(stand.reg))
		if rest != "" {
			cli = cli.WithSegment(strings.Split(rest, "/")...)
		}

		rec := registry.Client(&recordingClient{Client: cli, path: repo, stand: stand})

		return module.NewCatalog(service.NewBasicService(module.CatalogServiceName, rec, log.Default()))
	}

	t.Cleanup(func() { moduleCatalog = orig })
}

// testImage builds an image whose root holds the given files, the way a release image and a
// module image both carry their metadata.
func testImage(t *testing.T, files map[string]string) crv1.Image {
	t.Helper()

	b := fake.NewImageBuilder()
	for name, content := range files {
		b.WithFile(name, content)
	}

	return b.MustBuild()
}

// stubEmbeddedDigests makes the compiled-in images_digests.json say what the test needs, so a
// fallback to it is visible instead of being an error that looks like any other.
func stubEmbeddedDigests(t *testing.T, content string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "images_digests.json")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	t.Setenv(digests.ImagesDigestsFileEnv, path)
}

// testModuleOptions builds the options whose modules directory holds the chart of exactly the
// named providers, numeric prefix and all - the directory the build fills per edition, and the
// only thing that tells the bootstrap path which modules this image still ships.
func testModuleOptions(t *testing.T, shipped ...string) *options.GlobalOptions {
	t.Helper()

	dir := t.TempDir()
	for _, provider := range shipped {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "030-"+CloudProviderModuleName(provider)), 0o755))
	}

	return &options.GlobalOptions{ModulesDir: dir, DownloadDir: t.TempDir()}
}

const testBundleDigest = "sha256:0000000000000000000000000000000000000000000000000000000000000bbb"

// testDockerCfg encodes credentials for the registry host of repo, the way a ModuleSource
// carries them. The host has to match: the decoder looks the repository up by name.
func testDockerCfg(t *testing.T, repo string) string {
	t.Helper()
	host, _, _ := strings.Cut(repo, "/")
	return base64.StdEncoding.EncodeToString([]byte(
		`{"auths": {"` + host + `": {"auth": "` + base64.StdEncoding.EncodeToString([]byte("user:pass")) + `"}}}`))
}

func testModuleSourceDoc(t *testing.T, repo string) string {
	t.Helper()
	return `
apiVersion: deckhouse.io/v1alpha1
kind: ModuleSource
metadata:
  name: dev
spec:
  registry:
    repo: ` + repo + `
    dockerCfg: ` + testDockerCfg(t, repo) + `
    ca: test-ca-pem
`
}

const testProviderMCWithSourceDoc = `
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: cloud-provider-dvp
spec:
  enabled: true
  version: 1
  source: dev
`

// The whole chain, against the reference layout of the real external build: a release image
// carrying a NON-semver version.json, a module image carrying a flat images_digests.json, and
// the bundle addressed by the terraformManager digest inside the module's own repository.
func TestResolveModuleProviderBundleChain(t *testing.T) {
	const repo = "dev-registry.deckhouse.io/sys/deckhouse-oss/modules"
	const moduleRepo = repo + "/cloud-provider-dvp"

	// A fallback here would silently produce this installer's own bundle, so the embedded
	// digests are stocked with a different one to make that visible.
	stubEmbeddedDigests(t, `{"cloudProviderDvp": {"terraformManager": "sha256:embedded"}}`)

	reg := newModuleStand(moduleRepo).
		addImage(t, moduleRepo+"/release", "stable", map[string]string{
			"version.json": `{"version": "mr1"}`,
			"module.yaml":  "name: cloud-provider-dvp\n",
		}).
		addImage(t, moduleRepo, "vmr1", map[string]string{
			"images_digests.json": `{"validator": "sha256:aaa", "terraformManager": "` + testBundleDigest + `"}`,
		})
	stubModuleCatalog(t, reg)

	docs := []string{
		ensureRegistryMCDoc,
		testModuleSourceDoc(t, repo),
		testProviderMCWithSourceDoc,
	}

	ref, err := resolveProviderBundleRef(context.Background(), "dvp", configModuleDocs(docs), testModuleOptions(t))
	require.NoError(t, err)

	// A dev build's version is not a semver, and "v"+version is what the controller tags the
	// module image with, so the module image must be asked for by "vmr1".
	require.Equal(t, "stable", reg.tags[moduleRepo+"/release"])
	require.Equal(t, "vmr1", reg.tags[moduleRepo])

	require.Equal(t, moduleRepo+"@"+testBundleDigest, ref.Image)
	require.Equal(t, testBundleDigest, ref.Digest)

	// The ModuleSource repo overrides <imagesRepo>/modules, and its credentials and CA are
	// what both requests and the bundle download authenticate with.
	require.Equal(t, repo, ref.Registry.GetRegistry())
	require.Equal(t, "user", ref.Registry.GetUsername())
	require.Equal(t, "pass", ref.Registry.GetPassword())
	require.Equal(t, "test-ca-pem", ref.Registry.GetCA())
	require.Equal(t, ref.Registry, reg.confs[repo], "one catalog client serves both the release and the module repository")
}

// Which tag the release image is asked for: an override pins the module and beats any
// channel, a channel is kebab-cased the way the release images are tagged, and with neither
// the module follows the controller's built-in Stable policy.
func TestResolveModuleProviderBundleReleaseTag(t *testing.T) {
	const moduleRepo = "r.example.com/test/modules/cloud-provider-dvp"

	// The registry settings and the release channel live in the one deckhouse ModuleConfig,
	// so the channel cases carry their own copy of it rather than a second document.
	deckhouseMC := func(channel string) string {
		return strings.Replace(ensureRegistryMCDoc, "  settings:\n", "  settings:\n    releaseChannel: "+channel+"\n", 1)
	}
	// source: deckhouse is what marks the module external without shipping a ModuleSource -
	// helm creates that source in-cluster, so it can never be in config.yml.
	providerMC := `
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: cloud-provider-dvp
spec:
  version: 1
  source: deckhouse
`

	for _, tc := range []struct {
		name string
		docs []string
		tag  string
	}{
		{"no channel, no override", []string{ensureRegistryMCDoc, providerMC}, "stable"},
		{"channel", []string{deckhouseMC("EarlyAccess"), providerMC}, "early-access"},
		{"rock solid", []string{deckhouseMC("RockSolid"), providerMC}, "rock-solid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := newModuleStand(moduleRepo).
				addImage(t, moduleRepo+"/release", tc.tag, map[string]string{"version.json": `{"version": "1.2.3"}`}).
				addImage(t, moduleRepo, "v1.2.3", map[string]string{"images_digests.json": `{"terraformManager": "` + testBundleDigest + `"}`})
			stubModuleCatalog(t, reg)

			ref, err := resolveModuleProviderBundle(context.Background(), "dvp", configModuleDocs(tc.docs), testModuleOptions(t))
			require.NoError(t, err)
			require.Equal(t, tc.tag, reg.tags[moduleRepo+"/release"])
			// A semver version is tagged the same way, just with the "v" the build adds.
			require.Equal(t, "v1.2.3", reg.tags[moduleRepo])
			require.Equal(t, moduleRepo+"@"+testBundleDigest, ref.Image)
		})
	}
}

// No ModuleConfig for the provider means an in-tree provider, and that path must keep working
// exactly as it did: the digest comes from this installer image, with no repository and no
// registry of its own attached to it.
func TestResolveProviderBundleRefFallsBackToEmbeddedDigests(t *testing.T) {
	stubEmbeddedDigests(t, `{"cloudProviderYandex": {"terraformManager": "sha256:embedded"}}`)

	reg := newModuleStand("r.example.com/test/modules").failing(fmt.Errorf("the registry must not be touched at all"))
	stubModuleCatalog(t, reg)

	ref, err := resolveProviderBundleRef(context.Background(), "yandex", configModuleDocs([]string{ensureRegistryMCDoc, ensureClusterConfigDoc("Yandex")}), testModuleOptions(t, "yandex"))
	require.NoError(t, err)
	require.Equal(t, "sha256:embedded", ref.Digest)
	require.Empty(t, ref.Image)
	require.Nil(t, ref.Registry)
	require.Empty(t, reg.tags)
}

// No ModuleConfig at all is how DVP bootstraps today, out of this installer's own
// images_digests.json. Nothing in the documents asked for a module, so nothing may reach for a
// registry.
func TestResolveModuleProviderBundleNoModuleConfig(t *testing.T) {
	reg := newModuleStand("r.example.com/test/modules").failing(fmt.Errorf("the registry must not be touched at all"))
	stubModuleCatalog(t, reg)

	ref, err := resolveModuleProviderBundle(context.Background(), "dvp",
		configModuleDocs([]string{ensureRegistryMCDoc, ensureClusterConfigDoc("DVP")}), testModuleOptions(t))
	require.NoError(t, err)
	require.Empty(t, ref.Digest)
	require.Empty(t, reg.tags)
}

// Once the operator has asked for an external provider, a registry failure is the answer.
// Falling back to the embedded digests would validate the configuration against whatever
// provider schema this installer image happens to carry, which is worse than refusing.
func TestResolveProviderBundleRefRegistryFailureIsNotAFallback(t *testing.T) {
	// Stocked so that a fallback would succeed and the test would pass by accident.
	stubEmbeddedDigests(t, `{"cloudProviderDvp": {"terraformManager": "sha256:embedded"}}`)

	stubModuleCatalog(t, newModuleStand("registry.example.io/modules").
		failing(fmt.Errorf("wrapped: %w", registry.ErrAccessDenied)))

	_, err := resolveProviderBundleRef(context.Background(), "dvp", configModuleDocs([]string{ensureRegistryMCDoc, testProviderMCWithSourceDoc, testModuleSourceDoc(t, "registry.example.io/modules")}), testModuleOptions(t))
	require.ErrorIs(t, err, registry.ErrAccessDenied)
}

// A module image that lists no terraformManager digest has no bundle to unpack, and saying so
// beats pulling <repo>/<module>@"" and letting the registry phrase the error.
func TestResolveModuleProviderBundleNoBundleDigest(t *testing.T) {
	const moduleRepo = "r.example.com/test/modules/cloud-provider-dvp"

	stubModuleCatalog(t, newModuleStand(moduleRepo).
		addImage(t, moduleRepo+"/release", "stable", map[string]string{"version.json": `{"version": "1.0.0"}`}).
		addImage(t, moduleRepo, "v1.0.0", map[string]string{"images_digests.json": `{"validator": "sha256:aaa"}`}))

	_, err := resolveModuleProviderBundle(context.Background(), "dvp", configModuleDocs([]string{ensureRegistryMCDoc, `
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: cloud-provider-dvp
spec:
  version: 1
  source: deckhouse
`}), testModuleOptions(t))
	require.ErrorContains(t, err, "terraformManager")
}

// A ModulePullOverride pins the module to a tag its dev build actually published, and the
// controller pulls <repo>/<module>:<imageTag> straight, with no release image in between. The
// verified DVP dev artifact is tagged "mr1", so asking for ".../release:mr1" or for ":vmr1"
// would both miss - which is the whole case this path exists for.
func TestResolveModuleProviderBundlePullOverrideSkipsReleaseImage(t *testing.T) {
	const moduleRepo = "r.example.com/test/modules/cloud-provider-dvp"

	reg := newModuleStand(moduleRepo).
		addImage(t, moduleRepo, "mr1", map[string]string{
			"images_digests.json": `{"terraformManager": "` + testBundleDigest + `"}`,
		})
	stubModuleCatalog(t, reg)

	ref, err := resolveModuleProviderBundle(context.Background(), "dvp", configModuleDocs([]string{ensureRegistryMCDoc, `
apiVersion: deckhouse.io/v1alpha2
kind: ModulePullOverride
metadata:
  name: cloud-provider-dvp
spec:
  imageTag: mr1
`}), testModuleOptions(t))
	require.NoError(t, err)
	require.Equal(t, "mr1", reg.tags[moduleRepo])
	require.NotContains(t, reg.tags, moduleRepo+"/release", "the release image must not be requested")
	require.Equal(t, moduleRepo+"@"+testBundleDigest, ref.Image, "an override is enough on its own to mark the module external")
}

const testDVPPullOverrideDoc = `
apiVersion: deckhouse.io/v1alpha2
kind: ModulePullOverride
metadata:
  name: cloud-provider-dvp
spec:
  imageTag: mr1
`

// Reading a module image costs its whole layer. An image digest already seen answers from disk,
// and a tag that was pushed over is a new digest, so it is read again on the very same call.
func TestResolveModuleProviderBundleReadsTheModuleImageOncePerDigest(t *testing.T) {
	const moduleRepo = "r.example.com/test/modules/cloud-provider-dvp"
	const pushedOver = "sha256:0000000000000000000000000000000000000000000000000000000000000ccc"

	reg := newModuleStand(moduleRepo).
		addImage(t, moduleRepo, "mr1", map[string]string{
			"images_digests.json": `{"terraformManager": "` + testBundleDigest + `"}`,
		})
	stubModuleCatalog(t, reg)

	globalOptions := testModuleOptions(t)
	lookup := configModuleDocs([]string{ensureRegistryMCDoc, testDVPPullOverrideDoc})

	for range 2 {
		ref, err := resolveModuleProviderBundle(t.Context(), "dvp", lookup, globalOptions)
		require.NoError(t, err)
		require.Equal(t, testBundleDigest, ref.Digest)
	}
	require.Equal(t, 1, reg.reads[moduleRepo], "an image digest already seen must not be read again")

	reg.addImage(t, moduleRepo, "mr1", map[string]string{
		"images_digests.json": `{"terraformManager": "` + pushedOver + `"}`,
	})

	ref, err := resolveModuleProviderBundle(t.Context(), "dvp", lookup, globalOptions)
	require.NoError(t, err)
	require.Equal(t, pushedOver, ref.Digest)
	require.Equal(t, 2, reg.reads[moduleRepo])
}

// The tag is pushed over between the digest request and the read. What is recorded under the
// first digest must be the bundle of the first image, or a later run would trust a wrong answer.
func TestResolveModuleProviderBundleReadsTheImageItAskedAbout(t *testing.T) {
	const moduleRepo = "r.example.com/test/modules/cloud-provider-dvp"
	const pushedOver = "sha256:0000000000000000000000000000000000000000000000000000000000000ddd"

	reg := newModuleStand(moduleRepo).
		addImage(t, moduleRepo, "mr1", map[string]string{
			"images_digests.json": `{"terraformManager": "` + testBundleDigest + `"}`,
		})
	stubModuleCatalog(t, reg)

	pushed := false
	reg.afterDigest = func() {
		if pushed {
			return
		}
		pushed = true
		reg.addImage(t, moduleRepo, "mr1", map[string]string{
			"images_digests.json": `{"terraformManager": "` + pushedOver + `"}`,
		})
	}

	ref, err := resolveModuleProviderBundle(t.Context(), "dvp",
		configModuleDocs([]string{ensureRegistryMCDoc, testDVPPullOverrideDoc}), testModuleOptions(t))
	require.NoError(t, err)
	require.Equal(t, testBundleDigest, ref.Digest)
}

// A record that is empty or not a digest is no record: handed on as one it would fail far from
// here, on every run. The image is read again and the record rewritten.
func TestResolveModuleProviderBundleRewritesAnUnusableRecord(t *testing.T) {
	const moduleRepo = "r.example.com/test/modules/cloud-provider-dvp"

	for name, record := range map[string][]byte{
		"empty":        nil,
		"not a digest": []byte("not-a-digest"),
	} {
		t.Run(name, func(t *testing.T) {
			reg := newModuleStand(moduleRepo).
				addImage(t, moduleRepo, "mr1", map[string]string{
					"images_digests.json": `{"terraformManager": "` + testBundleDigest + `"}`,
				})
			stubModuleCatalog(t, reg)

			globalOptions := testModuleOptions(t)
			lookup := configModuleDocs([]string{ensureRegistryMCDoc, testDVPPullOverrideDoc})

			_, err := resolveModuleProviderBundle(t.Context(), "dvp", lookup, globalOptions)
			require.NoError(t, err)

			records, err := filepath.Glob(filepath.Join(globalOptions.DownloadDir, "cloud-provider-dvp@*", providerBundleDigestFile))
			require.NoError(t, err)
			require.Len(t, records, 1)
			require.NoError(t, os.WriteFile(records[0], record, 0o644))

			ref, err := resolveModuleProviderBundle(t.Context(), "dvp", lookup, globalOptions)
			require.NoError(t, err)
			require.Equal(t, testBundleDigest, ref.Digest)
			require.Equal(t, 2, reg.reads[moduleRepo])

			rewritten, err := os.ReadFile(records[0])
			require.NoError(t, err)
			require.Equal(t, testBundleDigest, string(rewritten))
		})
	}
}

// Nothing serialises the readers and writers of one record, so a reader may open it in the middle
// of a rewrite. It must find the whole record then, not an empty or a partial one.
func TestRecordBundleDigestIsNeverSeenHalfWritten(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, recordBundleDigest(dir, testBundleDigest))

	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 2000 {
			if err := recordBundleDigest(dir, testBundleDigest); err != nil {
				t.Errorf("rewrite the record: %v", err)
				return
			}
		}
	}()

	misses := 0
	for {
		select {
		case <-done:
			require.Zero(t, misses, "a reader found no whole record while it was being rewritten")
			return
		default:
		}
		if digest, recorded := recordedBundleDigest(t.Context(), dir); !recorded || digest != testBundleDigest {
			misses++
		}
	}
}

// The record only saves a read. A download dir this user cannot write, left by root or mounted
// read-only, must not fail a resolve whose answer the registry already gave.
func TestResolveModuleProviderBundleWithAReadOnlyDownloadDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only directory")
	}

	const moduleRepo = "r.example.com/test/modules/cloud-provider-dvp"

	reg := newModuleStand(moduleRepo).
		addImage(t, moduleRepo, "mr1", map[string]string{
			"images_digests.json": `{"terraformManager": "` + testBundleDigest + `"}`,
		})
	stubModuleCatalog(t, reg)

	globalOptions := testModuleOptions(t)
	require.NoError(t, os.Chmod(globalOptions.DownloadDir, 0o555))
	t.Cleanup(func() {
		if err := os.Chmod(globalOptions.DownloadDir, 0o755); err != nil {
			t.Errorf("make download dir writable again: %v", err)
		}
	})

	ref, err := resolveModuleProviderBundle(t.Context(), "dvp",
		configModuleDocs([]string{ensureRegistryMCDoc, testDVPPullOverrideDoc}), globalOptions)
	require.NoError(t, err)
	require.Equal(t, testBundleDigest, ref.Digest)
	require.Equal(t, 1, reg.reads[moduleRepo])
}

// "deckhouse" is the ModuleSource helm creates inside the cluster; it cannot be in config.yml,
// so naming it must resolve to <imagesRepo>/modules - what that source points at - instead of
// failing on a document the operator had no way to write.
func TestResolveModuleProviderBundleDefaultSource(t *testing.T) {
	const moduleRepo = "r.example.com/test/modules/cloud-provider-dvp"

	reg := newModuleStand(moduleRepo).
		addImage(t, moduleRepo+"/release", "stable", map[string]string{"version.json": `{"version": "1.0.0"}`}).
		addImage(t, moduleRepo, "v1.0.0", map[string]string{"images_digests.json": `{"terraformManager": "` + testBundleDigest + `"}`})
	stubModuleCatalog(t, reg)

	ref, err := resolveModuleProviderBundle(context.Background(), "dvp", configModuleDocs([]string{ensureRegistryMCDoc, `
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: cloud-provider-dvp
spec:
  version: 1
  source: deckhouse
`}), testModuleOptions(t))
	require.NoError(t, err)
	require.Equal(t, moduleRepo+"@"+testBundleDigest, ref.Image)
	require.Equal(t, "test-user", ref.Registry.GetUsername())
}

// The source lives on one ModuleConfig and the settings on another, which is a shape dhctl
// explicitly supports. Last-wins would drop the source and send the chain to the wrong registry.
func TestParseModuleDocsKeepsSourceAcrossModuleConfigs(t *testing.T) {
	md, err := ParseModuleDocs([]string{`
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: cloud-provider-dvp
spec:
  enabled: true
  source: dev
`, `
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: cloud-provider-dvp
spec:
  version: 1
  settings:
    zone: z1
`})
	require.NoError(t, err)
	require.Equal(t, "dev", md.providerSource("cloud-provider-dvp"))
	require.True(t, moduleConfigEnabled(md.ProviderConfigs["cloud-provider-dvp"]))
	require.NotEmpty(t, md.ProviderConfigs["cloud-provider-dvp"].Spec.Settings, "the settings overlay must still win")
}

// An external provider's module is not in the installer image, so parseDocument files its
// ModuleConfig under ResourcesYAML rather than ModuleConfigs. Everything downstream - the
// provider settings, the layout, the provider namespace, the discovery data - reads it through
// findProviderModuleConfig, so it has to be recovered from there.
func TestRecoverExternalProviderModuleConfig(t *testing.T) {
	m := &MetaConfig{ProviderName: "dvp", ResourcesYAML: `
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: cloud-provider-dvp
spec:
  version: 1
  enabled: true
  source: deckhouse
  settings:
    nodes:
      parameters:
        layout: Standard
`}

	require.False(t, m.HasProviderModuleConfig())
	require.NoError(t, m.recoverExternalProviderModuleConfig())
	require.True(t, m.HasProviderModuleConfig())

	require.NoError(t, m.applyCloudProviderModuleSettings())
	require.Equal(t, "standard", m.Layout)
	require.NotEmpty(t, m.CloudProviderVars.Settings)

	// A validated ModuleConfig in ModuleConfigs (the in-tree path) still wins.
	inTree := &MetaConfig{
		ProviderName:  "dvp",
		ModuleConfigs: []*ModuleConfig{{ObjectMeta: metav1.ObjectMeta{Name: "cloud-provider-dvp"}}},
		ResourcesYAML: m.ResourcesYAML,
	}
	require.NoError(t, inTree.recoverExternalProviderModuleConfig())
	require.Nil(t, inTree.externalProviderModuleConfig)
}

// --- the in-cluster half of the chain -------------------------------------------------------
//
// Converge, destroy and commander have no configuration documents to read the module out of, so
// the Module object the controller maintains is the source of truth: whether the provider came
// from a ModuleSource at all, and which image of it the cluster actually runs.

const testClusterModuleRepo = "registry.example.io/modules"

type testClusterObject struct {
	gvr schema.GroupVersionResource
	obj map[string]any
}

func testModuleObject(source, version string) testClusterObject {
	return testClusterObject{ModuleGVR, map[string]any{
		"apiVersion": "deckhouse.io/v1alpha1",
		"kind":       "Module",
		"metadata":   map[string]any{"name": "cloud-provider-dvp"},
		"properties": map[string]any{"source": source, "version": version},
	}}
}

func testModuleSourceObject(t *testing.T, repo string) testClusterObject {
	t.Helper()
	return testClusterObject{ModuleSourceGVR, map[string]any{
		"apiVersion": "deckhouse.io/v1alpha1",
		"kind":       "ModuleSource",
		"metadata":   map[string]any{"name": "dev"},
		"spec": map[string]any{"registry": map[string]any{
			"repo":      repo,
			"dockerCfg": testDockerCfg(t, repo),
			"ca":        "test-ca-pem",
		}},
	}}
}

func testPullOverrideObject(tag string) testClusterObject {
	return testPullOverrideObjectWithStatus(tag, modulePullOverrideReady)
}

func testPullOverrideObjectWithStatus(tag, message string) testClusterObject {
	return testClusterObject{ModulePullOverrideGVR, map[string]any{
		"apiVersion": "deckhouse.io/v1alpha2",
		"kind":       "ModulePullOverride",
		"metadata":   map[string]any{"name": "cloud-provider-dvp"},
		"spec":       map[string]any{"imageTag": tag},
		"status":     map[string]any{"message": message},
	}}
}

// testClusterModuleLookup is the lookup the in-cluster callers build, against a fake cluster
// holding exactly the given objects.
func testClusterModuleLookup(t *testing.T, objs ...testClusterObject) providerModuleLookup {
	t.Helper()

	kubeCl := client.NewFakeKubernetesClientWithListGVR(map[schema.GroupVersionResource]string{
		ModuleGVR:             "ModuleList",
		ModuleSourceGVR:       "ModuleSourceList",
		ModulePullOverrideGVR: "ModulePullOverrideList",
	})
	for _, o := range objs {
		_, err := kubeCl.Dynamic().Resource(o.gvr).Create(t.Context(), &unstructured.Unstructured{Object: o.obj}, metav1.CreateOptions{})
		require.NoError(t, err)
	}

	return clusterModuleDocs(func(context.Context) (*client.KubernetesClient, error) { return kubeCl, nil }, "dvp", false)
}

// An embedded module reports a blank properties.source ("Source the module was downloaded from
// (otherwise will be blank)"), and a provider that was never downloaded has no Module object at
// all. Both are the in-tree case: the embedded digests answer and no registry is touched.
func TestResolveModuleProviderBundleFromClusterNotAModule(t *testing.T) {
	for _, tc := range []struct {
		name string
		objs []testClusterObject
	}{
		// The CRD says the source of an embedded module "will be blank"; the controller
		// writes the sentinel instead, and rewrites it on every start. Both are in-tree.
		{"embedded module", []testClusterObject{testModuleObject("Embedded", "1.2.3")}},
		{"blank source", []testClusterObject{testModuleObject("", "1.2.3")}},
		{"no Module object", nil},
		// The Module keeps properties.source after its ModuleSource is deleted, and the
		// cluster must stay convergeable over a state the controller itself tolerates.
		{"source object gone", []testClusterObject{testModuleObject("dev", "1.2.3")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := newModuleStand("r.example.com/test/modules").failing(fmt.Errorf("the registry must not be touched at all"))
			stubModuleCatalog(t, reg)

			ref, err := resolveModuleProviderBundle(t.Context(), "dvp", testClusterModuleLookup(t, tc.objs...), testModuleOptions(t))
			require.NoError(t, err)
			require.Empty(t, ref.Digest)
			require.Empty(t, reg.tags)
		})
	}
}

// The whole in-cluster chain. properties.version pins the module image, so the release image is
// never asked for - the channel may have moved since the module was installed, and converge has
// to unpack the bundle this cluster is running.
func TestResolveModuleProviderBundleFromClusterVersion(t *testing.T) {
	const moduleRepo = testClusterModuleRepo + "/cloud-provider-dvp"

	// A fallback to the embedded digests would produce this installer's own bundle, so they are
	// stocked with a different one to make that visible.
	stubEmbeddedDigests(t, `{"cloudProviderDvp": {"terraformManager": "sha256:embedded"}}`)

	reg := newModuleStand(moduleRepo).
		addImage(t, moduleRepo, "v1.2.3", map[string]string{
			"images_digests.json": `{"terraformManager": "` + testBundleDigest + `"}`,
		})
	stubModuleCatalog(t, reg)

	ref, err := resolveModuleProviderBundle(t.Context(), "dvp", testClusterModuleLookup(t,
		testModuleObject("dev", "1.2.3"),
		testModuleSourceObject(t, testClusterModuleRepo),
	), testModuleOptions(t))
	require.NoError(t, err)

	require.Equal(t, "v1.2.3", reg.tags[moduleRepo])
	require.NotContains(t, reg.tags, moduleRepo+"/release", "the installed version pins the image, so the release image must not be requested")
	require.Equal(t, moduleRepo+"@"+testBundleDigest, ref.Image)
	require.Equal(t, testBundleDigest, ref.Digest)

	// The ModuleSource's own registry - credentials and CA included - is what the metadata
	// requests and the bundle download authenticate with, not the cluster's deckhouse registry.
	require.Equal(t, testClusterModuleRepo, ref.Registry.GetRegistry())
	require.Equal(t, "user", ref.Registry.GetUsername())
	require.Equal(t, "pass", ref.Registry.GetPassword())
	require.Equal(t, "test-ca-pem", ref.Registry.GetCA())
	require.Equal(t, ref.Registry, reg.confs[testClusterModuleRepo], "one catalog client serves both the release and the module repository")
}

// A ModulePullOverride in the cluster keeps the controller pulling its tag, so it outranks the
// version the Module object reports - exactly as it outranks the channel at bootstrap.
func TestResolveModuleProviderBundleFromClusterPullOverride(t *testing.T) {
	const moduleRepo = testClusterModuleRepo + "/cloud-provider-dvp"

	reg := newModuleStand(moduleRepo).
		addImage(t, moduleRepo, "mr1", map[string]string{
			"images_digests.json": `{"terraformManager": "` + testBundleDigest + `"}`,
		})
	stubModuleCatalog(t, reg)

	ref, err := resolveModuleProviderBundle(t.Context(), "dvp", testClusterModuleLookup(t,
		testModuleObject("dev", "1.2.3"),
		testModuleSourceObject(t, testClusterModuleRepo),
		testPullOverrideObject("mr1"),
	), testModuleOptions(t))
	require.NoError(t, err)
	require.Equal(t, "mr1", reg.tags[moduleRepo])
	require.Equal(t, moduleRepo+"@"+testBundleDigest, ref.Image)
}

// Every cloud-provider-* ModuleConfig used to land in one slot, so a source written for one
// provider was grafted onto the next one's bare ModuleConfig - and the provider that declared
// it was dropped. Leftovers from the cloud-provider ModuleConfig migration make two of them in
// one configuration a normal shape.
func TestParseModuleDocsSourceDoesNotCrossModules(t *testing.T) {
	md, err := ParseModuleDocs([]string{`
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: cloud-provider-dvp
spec:
  enabled: true
  source: ext-src
`, `
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: cloud-provider-openstack
spec:
  enabled: true
`})
	require.NoError(t, err)

	require.Equal(t, "ext-src", md.providerSource("cloud-provider-dvp"))
	require.Empty(t, md.providerSource("cloud-provider-openstack"), "a bare ModuleConfig must not inherit another provider's source")
}

// The in-cluster dhctl (terraform-state-exporter, terraform-auto-converger) runs under a
// ClusterRole that enumerates what it may read, and an existing cluster keeps the old role
// until its module is upgraded. A denied read says the same thing a missing object does: ask
// the mounted digests instead, which is what that pod did before the module chain existed.
func TestResolveModuleProviderBundleFromClusterDenied(t *testing.T) {
	reg := newModuleStand("r.example.com/test/modules").failing(fmt.Errorf("the registry must not be touched at all"))
	stubModuleCatalog(t, reg)

	kubeCl := client.NewFakeKubernetesClientWithListGVR(map[schema.GroupVersionResource]string{
		ModuleGVR: "ModuleList",
	})
	kubeCl.Dynamic().(*dynamicfake.FakeDynamicClient).PrependReactor("get", "modules",
		func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: "deckhouse.io", Resource: "modules"}, "cloud-provider-dvp", fmt.Errorf("no"))
		})

	ref, err := resolveModuleProviderBundle(t.Context(), "dvp",
		clusterModuleDocs(func(context.Context) (*client.KubernetesClient, error) { return kubeCl, nil }, "dvp", true), testModuleOptions(t))
	require.NoError(t, err)
	require.Empty(t, ref.Digest)
	require.Empty(t, reg.tags)
}

// properties.version is a release version for a module installed from a release, and the
// override's raw imageTag for one restored from a ModulePullOverride - which deleting the
// override never resets. Only the former is tagged "v"+version.
func TestModuleVersionTag(t *testing.T) {
	require.Equal(t, "v1.2.3", moduleVersionTag("1.2.3"))
	require.Equal(t, "v1.2.3", moduleVersionTag("v1.2.3"))
	require.Equal(t, "mr1", moduleVersionTag("mr1"))
	require.Empty(t, moduleVersionTag(""))
}

// The controller follows an override only while it is Ready, so an override whose tag does not
// resolve leaves the cluster on the version it had - and that is the bundle converge validates
// against.
func TestResolveModuleProviderBundleFromClusterUnreadyPullOverride(t *testing.T) {
	const moduleRepo = testClusterModuleRepo + "/cloud-provider-dvp"

	reg := newModuleStand(moduleRepo).
		addImage(t, moduleRepo, "v1.2.3", map[string]string{
			"images_digests.json": `{"terraformManager": "` + testBundleDigest + `"}`,
		})
	stubModuleCatalog(t, reg)

	ref, err := resolveModuleProviderBundle(t.Context(), "dvp", testClusterModuleLookup(t,
		testModuleObject("dev", "1.2.3"),
		testModuleSourceObject(t, testClusterModuleRepo),
		testPullOverrideObjectWithStatus("typo", "Failed to pull module"),
	), testModuleOptions(t))
	require.NoError(t, err)
	require.NotEmpty(t, ref.Digest)
	require.Equal(t, "v1.2.3", reg.tags[moduleRepo], "an override the cluster is not running must not pin the bundle")
}

// Defaulting to Stable here would unpack whatever that channel points at today and validate the
// configuration against schemas from a release this cluster is not on.
func TestResolveModuleProviderBundleFromClusterNoVersion(t *testing.T) {
	reg := newModuleStand("r.example.com/test/modules").failing(fmt.Errorf("the registry must not be touched at all"))
	stubModuleCatalog(t, reg)

	_, err := resolveModuleProviderBundle(t.Context(), "dvp", testClusterModuleLookup(t,
		testModuleObject("dev", ""),
		testModuleSourceObject(t, testClusterModuleRepo),
	), testModuleOptions(t))
	require.ErrorContains(t, err, "neither properties.version nor properties.releaseChannel")
}

// On a cluster running the in-cluster registry the built-in ModuleSource points at
// registry.d8-system.svc, which only resolves inside the cluster. An out-of-cluster caller has
// to pull the same path from the upstream registry instead.
func TestModuleDocsFromClusterSubstitutesUpstreamRegistry(t *testing.T) {
	kubeCl := client.NewFakeKubernetesClientWithListGVR(map[schema.GroupVersionResource]string{
		ModuleGVR:       "ModuleList",
		ModuleSourceGVR: "ModuleSourceList",
	})
	for _, o := range []testClusterObject{
		testModuleObject("dev", "1.2.3"),
		testModuleSourceObject(t, registry_const.HostWithPath+"/modules"),
	} {
		_, err := kubeCl.Dynamic().Resource(o.gvr).Create(t.Context(), &unstructured.Unstructured{Object: o.obj}, metav1.CreateOptions{})
		require.NoError(t, err)
	}
	_, err := kubeCl.CoreV1().Secrets("d8-system").Create(t.Context(), &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "registry-config", Namespace: "d8-system"},
		Data: map[string][]byte{
			"imagesRepo": []byte("upstream.example.io/deckhouse/ee"),
			"scheme":     []byte("HTTPS"),
			"username":   []byte("user"),
			"password":   []byte("pass"),
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	md, err := moduleDocsFromCluster(t.Context(), kubeCl, "dvp", false)
	require.NoError(t, err)
	require.Len(t, md.Sources, 1)
	require.Equal(t, "upstream.example.io/deckhouse/ee/modules", md.Sources[0].Spec.Registry.Repo)

	conf, err := md.Sources[0].RegistryConfig()
	require.NoError(t, err)
	require.Equal(t, "upstream.example.io/deckhouse/ee/modules", conf.GetRegistry())
	require.Equal(t, "user", conf.GetUsername())

	// In the cluster the mirror is the fast local path and stays untouched.
	md, err = moduleDocsFromCluster(t.Context(), kubeCl, "dvp", true)
	require.NoError(t, err)
	require.Equal(t, registry_const.HostWithPath+"/modules", md.Sources[0].Spec.Registry.Repo)
}

// TestAnAirGappedSourceIsReadFromTheStoreThroughTheNode: outside the cluster, on a cluster that names
// no upstream, the in-cluster address of the built-in source does not resolve, and the store reached
// through the SSH connection is the only place left that holds the module.
func TestAnAirGappedSourceIsReadFromTheStoreThroughTheNode(t *testing.T) {
	newClusterWith := func(t *testing.T, repo string) *client.KubernetesClient {
		t.Helper()

		kubeCl := client.NewFakeKubernetesClientWithListGVR(map[schema.GroupVersionResource]string{
			ModuleGVR:       "ModuleList",
			ModuleSourceGVR: "ModuleSourceList",
		})
		for _, o := range []testClusterObject{
			testModuleObject("dev", "1.2.3"),
			testModuleSourceObject(t, repo),
		} {
			_, err := kubeCl.Dynamic().Resource(o.gvr).Create(t.Context(), &unstructured.Unstructured{Object: o.obj}, metav1.CreateOptions{})
			require.NoError(t, err)
		}
		return kubeCl
	}
	newCluster := func(t *testing.T) *client.KubernetesClient {
		t.Helper()
		return newClusterWith(t, registry_const.HostWithPath+"/modules")
	}
	stubStore := func(t *testing.T, ok bool, err error) *[]string {
		asked := &[]string{}
		previous := storeThroughNode
		t.Cleanup(func() { storeThroughNode = previous })
		storeThroughNode = func(_ context.Context, _ *client.KubernetesClient, repository string) (*image.RegistryConfig, bool, error) {
			*asked = append(*asked, repository)
			if !ok || err != nil {
				return nil, false, err
			}
			rest := strings.TrimPrefix(repository, registry_const.Host)
			conf, err := image.NewRegistryConfig("HTTPS", "127.0.0.1:40000"+rest, "registry-ro", "dh-test-secret-0123456789abcdef",
				"-----BEGIN CERTIFICATE-----\nfake-registry-storage-ca\n-----END CERTIFICATE-----\n")
			return conf, err == nil, err
		}
		return asked
	}

	t.Run("through the tunnel, with the store's account", func(t *testing.T) {
		asked := stubStore(t, true, nil)

		md, err := moduleDocsFromCluster(t.Context(), newCluster(t), "dvp", false)
		require.NoError(t, err)
		require.Equal(t, []string{registry_const.HostWithPath + "/modules"}, *asked)
		require.Equal(t, "127.0.0.1:40000/system/deckhouse/modules", md.Sources[0].Spec.Registry.Repo)

		conf, err := md.Sources[0].RegistryConfig()
		require.NoError(t, err)
		require.Equal(t, "127.0.0.1:40000/system/deckhouse/modules", conf.GetRegistry())
		require.Equal(t, "registry-ro", conf.GetUsername())
		require.Contains(t, conf.GetCA(), "fake-registry-storage-ca")
	})

	// The Flant module source on FE is named beside the image set, and the store keeps it under the
	// image set: the tunnel keeps the path it is given, so the store is asked where it keeps it.
	t.Run("the Flant source, where the store keeps it", func(t *testing.T) {
		asked := stubStore(t, true, nil)

		md, err := moduleDocsFromCluster(t.Context(), newClusterWith(t, registry_const.Host+"/flant/modules"), "dvp", false)
		require.NoError(t, err)
		require.Equal(t, []string{"registry.d8-system.svc:5001/system/deckhouse/module-sources/flant"}, *asked,
			"not flant/modules, which the store does not keep and the read-only account may not pull")
		require.Equal(t, "127.0.0.1:40000/system/deckhouse/module-sources/flant", md.Sources[0].Spec.Registry.Repo)

		// With no tunnel to open, the source keeps the name the cluster records, not the store's.
		stubStore(t, false, nil)
		md, err = moduleDocsFromCluster(t.Context(), newClusterWith(t, registry_const.Host+"/flant/modules"), "dvp", false)
		require.NoError(t, err)
		require.Equal(t, registry_const.Host+"/flant/modules", md.Sources[0].Spec.Registry.Repo)
	})

	t.Run("no tunnel to open: the source stays as the cluster names it", func(t *testing.T) {
		stubStore(t, false, nil)

		md, err := moduleDocsFromCluster(t.Context(), newCluster(t), "dvp", false)
		require.NoError(t, err)
		require.Equal(t, registry_const.HostWithPath+"/modules", md.Sources[0].Spec.Registry.Repo)
	})

	t.Run("a tunnel that fails to open is reported", func(t *testing.T) {
		stubStore(t, false, fmt.Errorf("ssh: connection lost"))

		_, err := moduleDocsFromCluster(t.Context(), newCluster(t), "dvp", false)
		require.ErrorContains(t, err, "ssh: connection lost")
	})

	t.Run("in the cluster the tunnel is not asked for", func(t *testing.T) {
		asked := stubStore(t, true, nil)

		_, err := moduleDocsFromCluster(t.Context(), newCluster(t), "dvp", true)
		require.NoError(t, err)
		require.Empty(t, *asked)
	})
}

// TestTheUpstreamServesWhatTheClusterNamesInCluster: the image set moves under the upstream's prefix,
// and what sits beside it — the Flant module source — stays beside it, at the upstream's host.
func TestTheUpstreamServesWhatTheClusterNamesInCluster(t *testing.T) {
	const upstream = "registry.deckhouse.io/deckhouse/ee"

	require.Equal(t, "registry.deckhouse.io/deckhouse/ee/modules",
		upstreamRepository(upstream, "registry.d8-system.svc:5001/system/deckhouse/modules"))
	require.Equal(t, "registry.deckhouse.io/deckhouse/ee",
		upstreamRepository(upstream, "registry.d8-system.svc:5001/system/deckhouse"))
	require.Equal(t, "registry.deckhouse.io/flant/modules",
		upstreamRepository(upstream, "registry.d8-system.svc:5001/flant/modules"),
		"not deckhouse/ee/flant/modules, which does not exist")
	require.Equal(t, "registry.deckhouse.io/system/deckhouse-extra",
		upstreamRepository(upstream, "registry.d8-system.svc:5001/system/deckhouse-extra"))
}

// TestAProviderFromASourceIsReadInTheClusterTheWayTheModuleSays: the built-in source names the
// in-cluster store with no authority and no account, which the infrastructure converger in the pod
// network cannot read the store with. So in the cluster the source is read through the upstream the
// registry module names, or — air-gapped — from the store with the store's own authority and account.
func TestAProviderFromASourceIsReadInTheClusterTheWayTheModuleSays(t *testing.T) {
	newClusterWith := func(t *testing.T, repo string) *client.KubernetesClient {
		t.Helper()

		kubeCl := client.NewFakeKubernetesClientWithListGVR(map[schema.GroupVersionResource]string{
			ModuleGVR:       "ModuleList",
			ModuleSourceGVR: "ModuleSourceList",
		})
		for _, o := range []testClusterObject{
			testModuleObject("dev", "1.2.3"),
			testModuleSourceObject(t, repo),
		} {
			_, err := kubeCl.Dynamic().Resource(o.gvr).Create(t.Context(), &unstructured.Unstructured{Object: o.obj}, metav1.CreateOptions{})
			require.NoError(t, err)
		}
		return kubeCl
	}
	newCluster := func(t *testing.T) *client.KubernetesClient {
		t.Helper()
		return newClusterWith(t, registry_const.HostWithPath+"/modules")
	}
	registryConfig := func(t *testing.T, kubeCl *client.KubernetesClient, primary map[string]interface{}) {
		gvr := schema.GroupVersionResource{Group: "deckhouse.io", Version: "v1alpha1", Resource: "registryconfigs"}
		spec := map[string]interface{}{"mode": "Managed", "storage": map[string]interface{}{"cache": true}}
		if primary != nil {
			spec["primary"] = primary
		}
		_, err := kubeCl.Dynamic().Resource(gvr).Create(t.Context(), &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "deckhouse.io/v1alpha1", "kind": "RegistryConfig",
			"metadata": map[string]interface{}{"name": "registry"}, "spec": spec,
		}}, metav1.CreateOptions{})
		require.NoError(t, err)
	}

	t.Run("through the upstream when there is one", func(t *testing.T) {
		kubeCl := newCluster(t)
		registryConfig(t, kubeCl, map[string]interface{}{"upstream": map[string]interface{}{
			"host": "upstream.example.io", "path": "/deckhouse/ee", "scheme": "HTTPS",
			"auth": map[string]interface{}{"username": "user", "password": "fake-password"},
		}})

		md, err := moduleDocsFromCluster(t.Context(), kubeCl, "dvp", true)
		require.NoError(t, err)
		conf, err := md.Sources[0].RegistryConfig()
		require.NoError(t, err)
		require.Equal(t, "upstream.example.io/deckhouse/ee/modules", conf.GetRegistry())
		require.Equal(t, "user", conf.GetUsername())
	})

	storeAccess := func(t *testing.T, kubeCl *client.KubernetesClient) {
		t.Helper()
		_, err := kubeCl.CoreV1().Secrets("d8-system").Create(t.Context(), &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "registry-storage-access", Namespace: "d8-system"},
			Data: map[string][]byte{
				"username": []byte("registry-ro"), "password": []byte("dh-test-secret-0123456789abcdef"),
				"ca.crt": []byte("-----BEGIN CERTIFICATE-----\nfake-registry-storage-ca\n-----END CERTIFICATE-----\n"),
			},
		}, metav1.CreateOptions{})
		require.NoError(t, err)
	}

	t.Run("from the store with its own authority when air-gapped", func(t *testing.T) {
		kubeCl := newCluster(t)
		registryConfig(t, kubeCl, nil)
		storeAccess(t, kubeCl)

		md, err := moduleDocsFromCluster(t.Context(), kubeCl, "dvp", true)
		require.NoError(t, err)
		// At the port the store serves on: the recorded `:5001` is the node agent, on a loopback the
		// pod network does not share.
		require.Equal(t, "registry.d8-system.svc:4281/system/deckhouse/modules", md.Sources[0].Spec.Registry.Repo,
			"the store is the only place left to read it from")
		conf, err := md.Sources[0].RegistryConfig()
		require.NoError(t, err)
		require.Equal(t, "registry.d8-system.svc:4281/system/deckhouse/modules", conf.GetRegistry())
		require.Equal(t, "registry-ro", conf.GetUsername())
		require.Contains(t, conf.GetCA(), "fake-registry-storage-ca")
	})

	// The Flant module source on FE: named beside the image set, kept by the store under it, where the
	// read-only account may pull it. At the recorded name the store holds nothing, and the account may
	// not pull it.
	t.Run("the Flant source from the store, where the store keeps it, when air-gapped", func(t *testing.T) {
		kubeCl := newClusterWith(t, registry_const.Host+"/flant/modules")
		registryConfig(t, kubeCl, nil)
		storeAccess(t, kubeCl)

		md, err := moduleDocsFromCluster(t.Context(), kubeCl, "dvp", true)
		require.NoError(t, err)
		require.Equal(t, "registry.d8-system.svc:4281/system/deckhouse/module-sources/flant", md.Sources[0].Spec.Registry.Repo)
		conf, err := md.Sources[0].RegistryConfig()
		require.NoError(t, err)
		require.Equal(t, "registry.d8-system.svc:4281/system/deckhouse/module-sources/flant", conf.GetRegistry())
		require.Equal(t, "registry-ro", conf.GetUsername())
	})

	// With an upstream the recorded name is already the upstream's: the source at its host's root.
	t.Run("the Flant source through the upstream, at its host's root", func(t *testing.T) {
		kubeCl := newClusterWith(t, registry_const.Host+"/flant/modules")
		registryConfig(t, kubeCl, map[string]interface{}{"upstream": map[string]interface{}{
			"host": "upstream.example.io", "path": "/deckhouse/ee", "scheme": "HTTPS",
			"auth": map[string]interface{}{"username": "user", "password": "dh-test-secret-0123456789abcdef"},
		}})

		md, err := moduleDocsFromCluster(t.Context(), kubeCl, "dvp", true)
		require.NoError(t, err)
		conf, err := md.Sources[0].RegistryConfig()
		require.NoError(t, err)
		require.Equal(t, "upstream.example.io/flant/modules", conf.GetRegistry())
	})
}

const (
	testDefaultCatalog = "r.example.com/test/modules"
	testEECatalog      = "r.example.com/ee/modules"
	testDevCatalog     = "r.example.com/dev/modules"
)

const testBareProviderMCDoc = `
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: cloud-provider-dvp
spec:
  enabled: true
  version: 1
`

func testNamedModuleSourceDoc(t *testing.T, name, repo, dockerCfg string) string {
	t.Helper()

	if dockerCfg == "" {
		dockerCfg = testDockerCfg(t, repo)
	}

	return `
apiVersion: deckhouse.io/v1alpha1
kind: ModuleSource
metadata:
  name: ` + name + `
spec:
  registry:
    repo: ` + repo + `
    dockerCfg: ` + dockerCfg + `
`
}

// publishTestModule makes the catalog list the module and serves the chain a bare ModuleConfig
// walks: the stable release image and the module image it names.
func publishTestModule(t *testing.T, stand *moduleStand, catalog string) {
	t.Helper()

	moduleRepo := catalog + "/cloud-provider-dvp"

	stand.
		addImage(t, catalog, "cloud-provider-dvp", map[string]string{"module.yaml": "name: cloud-provider-dvp\n"}).
		addImage(t, moduleRepo+"/release", "stable", map[string]string{"version.json": `{"version": "1.0.0"}`}).
		addImage(t, moduleRepo, "v1.0.0", map[string]string{"images_digests.json": `{"terraformManager": "` + testBundleDigest + `"}`})
}

// A ModuleConfig without spec.source is resolved the way the controller does it once the cluster is
// up: the one ModuleSource that publishes the module is the source, wherever it sits relative to the
// default repository. The default repository is where a bare ModuleConfig used to be sent whatever
// the ModuleSources said.
func TestResolveModuleProviderBundleDiscoversTheSourcePublishingTheModule(t *testing.T) {
	stubEmbeddedDigests(t, `{"cloudProviderDvp": {"terraformManager": "sha256:embedded"}}`)

	stand := newModuleStand(testDefaultCatalog)
	publishTestModule(t, stand, testEECatalog)
	// The other two repositories publish something, only not this module.
	stand.addImage(t, testDefaultCatalog, "cloud-provider-other", map[string]string{"module.yaml": "name: other\n"})
	stand.addImage(t, testDevCatalog, "cloud-provider-another", map[string]string{"module.yaml": "name: another\n"})
	stubModuleCatalog(t, stand)

	ref, err := resolveModuleProviderBundle(context.Background(), "dvp", configModuleDocs([]string{
		ensureRegistryMCDoc,
		testNamedModuleSourceDoc(t, "dev", testDevCatalog, ""),
		testNamedModuleSourceDoc(t, "ee", testEECatalog, ""),
		testBareProviderMCDoc,
	}), testModuleOptions(t))
	require.NoError(t, err)

	require.Equal(t, testEECatalog+"/cloud-provider-dvp@"+testBundleDigest, ref.Image)
	require.Equal(t, testBundleDigest, ref.Digest)
	require.Equal(t, "user", ref.Registry.GetUsername(), "the credentials are the ModuleSource's, not the deckhouse registry's")
	require.NotContains(t, stand.tags, testDefaultCatalog+"/cloud-provider-dvp/release", "the default repository must not be read")
}

// The default repository stands for the deckhouse ModuleSource of the cluster, so a module it
// publishes is found there while the configuration's own ModuleSources do not carry it.
func TestResolveModuleProviderBundleDiscoversTheDefaultRepository(t *testing.T) {
	stubEmbeddedDigests(t, `{"cloudProviderDvp": {"terraformManager": "sha256:embedded"}}`)

	stand := newModuleStand(testDefaultCatalog)
	publishTestModule(t, stand, testDefaultCatalog)
	stand.addImage(t, testDevCatalog, "cloud-provider-another", map[string]string{"module.yaml": "name: another\n"})
	stubModuleCatalog(t, stand)

	ref, err := resolveModuleProviderBundle(context.Background(), "dvp", configModuleDocs([]string{
		ensureRegistryMCDoc,
		testNamedModuleSourceDoc(t, "dev", testDevCatalog, ""),
		testBareProviderMCDoc,
	}), testModuleOptions(t))
	require.NoError(t, err)

	require.Equal(t, testDefaultCatalog+"/cloud-provider-dvp@"+testBundleDigest, ref.Image)
	require.Equal(t, "test-user", ref.Registry.GetUsername())
}

// Several sources publishing the module is a Conflict for the controller, which keeps the module
// from starting until the ModuleConfig names one. Picking one here would install a bundle the
// cluster may then refuse to run.
func TestResolveModuleProviderBundleSeveralSourcesIsAConflict(t *testing.T) {
	stand := newModuleStand(testDefaultCatalog)
	publishTestModule(t, stand, testEECatalog)
	publishTestModule(t, stand, testDefaultCatalog)
	stubModuleCatalog(t, stand)

	_, err := resolveModuleProviderBundle(context.Background(), "dvp", configModuleDocs([]string{
		ensureRegistryMCDoc,
		testNamedModuleSourceDoc(t, "ee", testEECatalog, ""),
		testBareProviderMCDoc,
	}), testModuleOptions(t))
	require.ErrorContains(t, err, "several ModuleSources (ee, deckhouse)")
	require.ErrorContains(t, err, "spec.source")
}

func TestResolveModuleProviderBundleNoSourcePublishesTheModule(t *testing.T) {
	stand := newModuleStand(testDefaultCatalog)
	stand.addImage(t, testEECatalog, "cloud-provider-other", map[string]string{"module.yaml": "name: other\n"})
	stand.addImage(t, testDefaultCatalog, "cloud-provider-other", map[string]string{"module.yaml": "name: other\n"})
	stubModuleCatalog(t, stand)

	_, err := resolveModuleProviderBundle(context.Background(), "dvp", configModuleDocs([]string{
		ensureRegistryMCDoc,
		testNamedModuleSourceDoc(t, "ee", testEECatalog, ""),
		testBareProviderMCDoc,
	}), testModuleOptions(t))
	require.ErrorContains(t, err, "published by none of the ModuleSources")
}

// A source that cannot be asked is not a reason to stop while another one answers, but it is the
// reason when nothing answers: the silent one may be the one that publishes the module.
func TestResolveModuleProviderBundleUnreadableSource(t *testing.T) {
	const brokenCfg = "not-base64!"

	docs := func(t *testing.T) []string {
		return []string{
			ensureRegistryMCDoc,
			testNamedModuleSourceDoc(t, "broken", testDevCatalog, brokenCfg),
			testNamedModuleSourceDoc(t, "ee", testEECatalog, ""),
			testBareProviderMCDoc,
		}
	}

	t.Run("another source answers", func(t *testing.T) {
		stubEmbeddedDigests(t, `{"cloudProviderDvp": {"terraformManager": "sha256:embedded"}}`)

		stand := newModuleStand(testDefaultCatalog)
		publishTestModule(t, stand, testEECatalog)
		stubModuleCatalog(t, stand)

		ref, err := resolveModuleProviderBundle(context.Background(), "dvp", configModuleDocs(docs(t)), testModuleOptions(t))
		require.NoError(t, err)
		require.Equal(t, testEECatalog+"/cloud-provider-dvp@"+testBundleDigest, ref.Image)
	})

	t.Run("nothing answers", func(t *testing.T) {
		stand := newModuleStand(testDefaultCatalog)
		stand.addImage(t, testEECatalog, "cloud-provider-other", map[string]string{"module.yaml": "name: other\n"})
		stubModuleCatalog(t, stand)

		_, err := resolveModuleProviderBundle(context.Background(), "dvp", configModuleDocs(docs(t)), testModuleOptions(t))
		require.ErrorContains(t, err, `ModuleSource "broken"`)
	})
}

// A named source needs no asking: spec.source is the operator's decision and outranks discovery,
// even when another source publishes the same module.
func TestResolveModuleProviderBundleNamedSourceSkipsDiscovery(t *testing.T) {
	stubEmbeddedDigests(t, `{"cloudProviderDvp": {"terraformManager": "sha256:embedded"}}`)

	stand := newModuleStand(testDefaultCatalog)
	publishTestModule(t, stand, testEECatalog)
	publishTestModule(t, stand, testDevCatalog)
	stubModuleCatalog(t, stand)

	ref, err := resolveModuleProviderBundle(context.Background(), "dvp", configModuleDocs([]string{
		ensureRegistryMCDoc,
		testNamedModuleSourceDoc(t, "dev", testDevCatalog, ""),
		testNamedModuleSourceDoc(t, "ee", testEECatalog, ""),
		testBareProviderMCDoc + "  source: ee\n",
	}), testModuleOptions(t))
	require.NoError(t, err)
	require.Equal(t, testEECatalog+"/cloud-provider-dvp@"+testBundleDigest, ref.Image)
}

// listTestModule makes the catalog list the module without serving any image of it.
func listTestModule(t *testing.T, stand *moduleStand, catalog string) {
	t.Helper()
	stand.addImage(t, catalog, "cloud-provider-dvp", map[string]string{"module.yaml": "name: cloud-provider-dvp\n"})
}

// The development registry lists the module and keeps nothing but mr-tagged builds of it, the
// published registry carries the release channels. Both answer the catalog, and the controller
// still settles on the second: only there can it download the module's metadata from the channel.
func TestResolveModuleProviderBundleSkipsASourceWithoutTheReleaseChannel(t *testing.T) {
	stubEmbeddedDigests(t, `{"cloudProviderDvp": {"terraformManager": "sha256:embedded"}}`)

	stand := newModuleStand(testDefaultCatalog)
	listTestModule(t, stand, testDefaultCatalog)
	stand.addImage(t, testDefaultCatalog+"/cloud-provider-dvp", "vmr78", map[string]string{"images_digests.json": `{"terraformManager": "sha256:dev"}`})
	publishTestModule(t, stand, testEECatalog)
	stubModuleCatalog(t, stand)

	ref, err := resolveModuleProviderBundle(context.Background(), "dvp", configModuleDocs([]string{
		ensureRegistryMCDoc,
		testNamedModuleSourceDoc(t, "ee", testEECatalog, ""),
		testBareProviderMCDoc,
	}), testModuleOptions(t))
	require.NoError(t, err)
	require.Equal(t, testEECatalog+"/cloud-provider-dvp@"+testBundleDigest, ref.Image)
}

// A ModulePullOverride pins a module image tag instead of a channel, so the source that serves
// that tag is the one asked, not the one that carries the channel.
func TestResolveModuleProviderBundlePullOverrideSelectsTheSourceServingTheTag(t *testing.T) {
	stubEmbeddedDigests(t, `{"cloudProviderDvp": {"terraformManager": "sha256:embedded"}}`)

	stand := newModuleStand(testDefaultCatalog)
	listTestModule(t, stand, testDefaultCatalog)
	stand.addImage(t, testDefaultCatalog+"/cloud-provider-dvp", "mr78", map[string]string{"images_digests.json": `{"terraformManager": "` + testBundleDigest + `"}`})
	publishTestModule(t, stand, testEECatalog)
	stubModuleCatalog(t, stand)

	ref, err := resolveModuleProviderBundle(context.Background(), "dvp", configModuleDocs([]string{
		ensureRegistryMCDoc,
		testNamedModuleSourceDoc(t, "ee", testEECatalog, ""),
		testBareProviderMCDoc,
		`
apiVersion: deckhouse.io/v1alpha2
kind: ModulePullOverride
metadata:
  name: cloud-provider-dvp
spec:
  imageTag: mr78
`,
	}), testModuleOptions(t))
	require.NoError(t, err)
	require.Equal(t, testDefaultCatalog+"/cloud-provider-dvp@"+testBundleDigest, ref.Image)
	require.Equal(t, "mr78", stand.tags[testDefaultCatalog+"/cloud-provider-dvp"])
}

// Listed everywhere and served nowhere is the same answer as not listed: there is nothing to read.
func TestResolveModuleProviderBundleListedButServedNowhere(t *testing.T) {
	stand := newModuleStand(testDefaultCatalog)
	listTestModule(t, stand, testDefaultCatalog)
	listTestModule(t, stand, testEECatalog)
	stubModuleCatalog(t, stand)

	_, err := resolveModuleProviderBundle(context.Background(), "dvp", configModuleDocs([]string{
		ensureRegistryMCDoc,
		testNamedModuleSourceDoc(t, "ee", testEECatalog, ""),
		testBareProviderMCDoc,
	}), testModuleOptions(t))
	require.ErrorContains(t, err, "published by none of the ModuleSources")
}
