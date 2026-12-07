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

package primary

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	registryv1alpha1 "github.com/deckhouse/deckhouse/go_lib/registry/apis/deckhouse.io/v1alpha1"
)

// The shape of e2e 950874: dev-registry configured with a licence, Harbor held after a failed probe.
const (
	harborCA = "HARBOR-CA"
	// base64("username:password"), the encoded form the auth Secret stores.
	harborRobot = "dXNlcm5hbWU6cGFzc3dvcmQ="
)

func devRegistry() *registryv1alpha1.Upstream {
	return &registryv1alpha1.Upstream{Endpoint: registryv1alpha1.Endpoint{
		Scheme: registryv1alpha1.SchemeHTTPS,
		Host:   "dev-registry.deckhouse.io",
		Path:   "/sys/deckhouse-oss",
		Auth:   &registryv1alpha1.Auth{Username: "license-token", Password: "dh-test-secret-0123456789abcdef"},
	}}
}

// harbor is the held upstream as the status records it: addresses only.
func harbor() *registryv1alpha1.Upstream {
	return &registryv1alpha1.Upstream{Endpoint: registryv1alpha1.Endpoint{
		Scheme: registryv1alpha1.SchemeHTTPS,
		Host:   "harbor.example.com",
		Path:   "/deckhouse/sys/deckhouse-oss",
		CA:     harborCA,
	}}
}

// config is a RegistryConfig with what the controller recorded about it.
func config(configured, recorded *registryv1alpha1.Upstream, digest string) *registryv1alpha1.RegistryConfig {
	return &registryv1alpha1.RegistryConfig{
		ObjectMeta: metav1.ObjectMeta{Name: registryv1alpha1.SingletonName, Generation: 3},
		Spec: registryv1alpha1.RegistryConfigSpec{
			Mode:    registryv1alpha1.ModeManaged,
			Primary: registryv1alpha1.PrimarySource{Upstream: configured},
		},
		Status: registryv1alpha1.RegistryConfigStatus{
			EffectiveUpstream:           recorded,
			EffectiveUpstreamAuthDigest: digest,
		},
	}
}

func digestOf(encoded string) string {
	return (&registryv1alpha1.Auth{Auth: encoded}).AuthDigest()
}

// TestResolveDescribesTheHeldUpstream is the defect: the controller holds Harbor, so every node pulls
// from Harbor with the robot's credentials, while the configuration still names dev-registry. Described
// by dev-registry, the cluster names a host the agents pass through without credentials.
func TestResolveDescribesTheHeldUpstream(t *testing.T) {
	got := Resolve(config(devRegistry(), harbor(), digestOf(harborRobot)), &Credentials{Endpoint: harborRobot})

	require.NotNil(t, got.Upstream)
	assert.True(t, got.Held)
	assert.Equal(t, "harbor.example.com", got.Upstream.Host)
	assert.Equal(t, "/deckhouse/sys/deckhouse-oss", got.Upstream.Path)
	assert.Equal(t, registryv1alpha1.SchemeHTTPS, got.Upstream.Scheme)
	assert.Equal(t, harborCA, got.Upstream.CA)
	assert.Equal(t, &registryv1alpha1.Auth{Auth: harborRobot}, got.Upstream.Endpoint.Auth,
		"the credentials the nodes use, in the form the Secret keeps them")
	assert.Contains(t, got.Reason, "harbor.example.com/deckhouse/sys/deckhouse-oss")
	assert.Contains(t, got.Reason, "dev-registry.deckhouse.io/sys/deckhouse-oss")
}

// TestResolveChangesNothingWithoutAHold: the configured upstream, exactly as given, whenever it is the
// one in effect.
func TestResolveChangesNothingWithoutAHold(t *testing.T) {
	configured := devRegistry()
	recorded := devRegistry()
	recorded.Endpoint.Auth = nil
	stored := configured.Endpoint.Auth.Encoded()

	got := Resolve(config(configured, recorded, digestOf(stored)), &Credentials{Endpoint: stored})

	assert.False(t, got.Held)
	assert.Equal(t, configured, got.Upstream, "the username and password, not the encoded form")
	assert.Contains(t, got.Reason, "the configured upstream is in effect")
}

func TestResolveWithNothingInEffect(t *testing.T) {
	t.Run("a cluster the module has laid nothing out for is on the configured upstream", func(t *testing.T) {
		got := Resolve(config(devRegistry(), nil, ""), &Credentials{})

		assert.False(t, got.Held)
		assert.Equal(t, devRegistry(), got.Upstream)
	})

	t.Run("a status recording an upstream without a host records none", func(t *testing.T) {
		got := Resolve(config(devRegistry(), &registryv1alpha1.Upstream{}, digestOf(harborRobot)), nil)

		assert.False(t, got.Held)
		assert.Equal(t, devRegistry(), got.Upstream)
	})

	t.Run("an air-gapped cluster has nowhere to go", func(t *testing.T) {
		got := Resolve(config(nil, nil, ""), &Credentials{})

		assert.Nil(t, got.Upstream)
		assert.Contains(t, got.Reason, "air-gap")
	})
}

// TestResolveDoesNotReverseAnAirGapRequest: the user removed the upstream, and the controller keeps it
// while the cache fills. That is the upstream the user is getting rid of, usually because it is going
// away, so the cluster is not described by it.
func TestResolveDoesNotReverseAnAirGapRequest(t *testing.T) {
	got := Resolve(config(nil, harbor(), digestOf(harborRobot)), &Credentials{Endpoint: harborRobot})

	assert.Nil(t, got.Upstream)
	assert.False(t, got.Held)
}

// TestResolveDoesNotPairTheHeldHostWithNewerCredentials: the controller writes its auth Secret before
// the RegistryNodes and the status. Between the two, the Secret already holds the configured
// upstream's credentials while the status still names the held one. Harbor with the licence is a
// registry nothing authenticates to, so the configured upstream is answered, for the next run to
// settle.
func TestResolveDoesNotPairTheHeldHostWithNewerCredentials(t *testing.T) {
	licence := devRegistry().Endpoint.Auth.Encoded()

	got := Resolve(config(devRegistry(), harbor(), digestOf(harborRobot)), &Credentials{Endpoint: licence})

	assert.False(t, got.Held)
	assert.Equal(t, devRegistry(), got.Upstream)
	assert.Contains(t, got.Reason, "laying out the configured upstream")
}

// TestResolveAfterTheSecretWasRebuilt: d8-system/registry-resolved-auth deleted by hand while Harbor is
// held. The status keeps only a digest of Harbor's credentials, and the controller, which reads them
// back from the Secret it lost, rebuilds it without them. Harbor cannot be described, so the configured
// upstream is.
func TestResolveAfterTheSecretWasRebuilt(t *testing.T) {
	for name, held := range map[string]*Credentials{
		"rebuilt without the upstream's key": {},
		"rewritten with other credentials":   {Endpoint: "ZGgtdGVzdC1zZWNyZXQtMDEyMzQ1Njc4"},
	} {
		t.Run(name, func(t *testing.T) {
			got := Resolve(config(devRegistry(), harbor(), digestOf(harborRobot)), held)

			assert.False(t, got.Held)
			assert.Equal(t, devRegistry(), got.Upstream)
			assert.Contains(t, got.Reason, "registry-resolved-auth")
		})
	}
}

func TestResolveAnAnonymousUpstream(t *testing.T) {
	got := Resolve(config(devRegistry(), harbor(), ""), &Credentials{})

	require.NotNil(t, got.Upstream)
	assert.True(t, got.Held, "no key in the Secret is what an anonymous upstream records")
	assert.Nil(t, got.Upstream.Endpoint.Auth, "no credentials, and not an empty set of them")
}

// TestResolveGivesTheMirrorsTheirOwnCredentials: a mirror whose credentials are lost describes a
// mirror nothing can authenticate to.
func TestResolveGivesTheMirrorsTheirOwnCredentials(t *testing.T) {
	held := harbor()
	held.Mirrors = []registryv1alpha1.Endpoint{
		{Scheme: registryv1alpha1.SchemeHTTPS, Host: "192.0.2.11", Path: "/deckhouse/sys/deckhouse-oss"},
		{Scheme: registryv1alpha1.SchemeHTTPS, Host: "192.0.2.12", Path: "/deckhouse/sys/deckhouse-oss"},
		{Scheme: registryv1alpha1.SchemeHTTP, Host: "192.0.2.13", Path: "/deckhouse/sys/deckhouse-oss"},
	}

	got := Resolve(config(devRegistry(), held, digestOf(harborRobot)), &Credentials{
		Endpoint: harborRobot,
		Mirrors:  map[int]string{0: harborRobot, 1: "dGVzdC12YWx1ZQ=="},
	})

	require.NotNil(t, got.Upstream)
	require.Len(t, got.Upstream.Mirrors, 3)
	assert.Equal(t, &registryv1alpha1.Auth{Auth: harborRobot}, got.Upstream.Mirrors[0].Auth)
	assert.Equal(t, &registryv1alpha1.Auth{Auth: "dGVzdC12YWx1ZQ=="}, got.Upstream.Mirrors[1].Auth)
	assert.Nil(t, got.Upstream.Mirrors[2].Auth, "an anonymous mirror stays anonymous")
	assert.Equal(t, "192.0.2.13", got.Upstream.Mirrors[2].Host)
}

// TestResolveLeavesTheMirrorsCredentialsToTheConfiguration: the controller probes only the endpoint,
// so a change to a mirror's credentials alone is never held, and the configured ones are what it lays
// out. Comparing them here would report a hold the controller never makes, with the mirror's old
// credentials from the Secret.
func TestResolveLeavesTheMirrorsCredentialsToTheConfiguration(t *testing.T) {
	recorded := harbor()
	recorded.Mirrors = []registryv1alpha1.Endpoint{
		{Scheme: registryv1alpha1.SchemeHTTPS, Host: "192.0.2.11", Path: "/deckhouse/sys/deckhouse-oss"},
	}
	configured := recorded.DeepCopy()
	configured.Endpoint.Auth = &registryv1alpha1.Auth{Auth: harborRobot}
	configured.Mirrors[0].Auth = &registryv1alpha1.Auth{Username: "robot", Password: "dh-test-secret-0123456789abcdef"}

	got := Resolve(config(configured, recorded, digestOf(harborRobot)), &Credentials{
		Endpoint: harborRobot,
		Mirrors:  map[int]string{0: harborRobot},
	})

	assert.False(t, got.Held, got.Reason)
	assert.Equal(t, configured, got.Upstream, "the mirror with the credentials it is configured with")
}

// TestResolveWithoutTheCredentials: a held upstream cannot be described without the Secret, and an
// anonymous description of an upstream that needs credentials is worse than the configured one.
func TestResolveWithoutTheCredentials(t *testing.T) {
	got := Resolve(config(devRegistry(), harbor(), digestOf(harborRobot)), nil)

	assert.False(t, got.Held)
	assert.Equal(t, devRegistry(), got.Upstream)
	assert.Contains(t, got.Reason, "cannot be read")

	// A rotated licence under the same address, the old one held after the new one failed its probe:
	// what the nodes authenticate with is in the Secret alone.
	t.Run("the configured credentials rotated", func(t *testing.T) {
		recorded := devRegistry()
		recorded.Endpoint.Auth = nil
		rotated := devRegistry()
		rotated.Endpoint.Auth.Password = "dh-test-secret-0123456789abcdef0"

		got := Resolve(config(rotated, recorded, digestOf(devRegistry().Endpoint.Auth.Encoded())), nil)

		assert.False(t, got.Held)
		assert.Equal(t, rotated, got.Upstream)
		assert.Contains(t, got.Reason, "cannot be read")
	})
}

// TestNodeUpstream: the addresses a node is laid out with, without the reference its credentials come
// through, so that they compare with a configuration whatever form its credentials are in.
func TestNodeUpstream(t *testing.T) {
	reference := &registryv1alpha1.Auth{SecretRef: &registryv1alpha1.AuthSecretRef{
		Name: "registry-resolved-auth", Key: "upstream",
	}}
	storage := registryv1alpha1.Backend{
		Name: registryv1alpha1.BackendStorage, Endpoint: registryv1alpha1.Endpoint{Host: "10.0.0.1:4281"},
	}

	t.Run("an upstream backend", func(t *testing.T) {
		upstream := registryv1alpha1.Backend{Name: registryv1alpha1.BackendUpstream, Endpoint: harbor().Endpoint}
		upstream.Endpoint.Auth = reference
		mirror := registryv1alpha1.Endpoint{Scheme: registryv1alpha1.SchemeHTTPS, Host: "192.0.2.11", Auth: reference}
		upstream.Mirrors = []registryv1alpha1.Endpoint{mirror}
		spec := registryv1alpha1.RegistryNodeSpec{Backends: []registryv1alpha1.Backend{storage, upstream}}

		got := NodeUpstream(&spec)

		want := harbor()
		want.Mirrors = []registryv1alpha1.Endpoint{{Scheme: registryv1alpha1.SchemeHTTPS, Host: "192.0.2.11"}}
		assert.Equal(t, want, got)
		assert.Equal(t, reference, spec.Backends[1].Endpoint.Auth, "the layout itself is left as it is")
		assert.Equal(t, reference, spec.Backends[1].Mirrors[0].Auth)
	})

	t.Run("the store alone, as when air-gapped", func(t *testing.T) {
		spec := registryv1alpha1.RegistryNodeSpec{Backends: []registryv1alpha1.Backend{storage}}

		assert.Nil(t, NodeUpstream(&spec))
	})
}
