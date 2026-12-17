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

package registrydata

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"

	libcon "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/client"
	"github.com/deckhouse/deckhouse/dhctl/pkg/util/image"
)

func createRegistryConfigSecret(t *testing.T, kubeCl *client.KubernetesClient, data map[string][]byte) {
	t.Helper()
	_, err := kubeCl.CoreV1().Secrets(d8RppSecretNamespace).Create(t.Context(), &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: registryConfigSecret, Namespace: d8RppSecretNamespace},
		Data:       data,
	}, metav1.CreateOptions{})
	require.NoError(t, err)
}

func TestGetUpstreamRegistryData(t *testing.T) {
	t.Run("absent secret is not found, no error", func(t *testing.T) {
		_, found, err := GetUpstreamRegistryData(t.Context(), client.NewFakeKubernetesClient())
		require.NoError(t, err)
		require.False(t, found)
	})

	t.Run("Direct mode returns the upstream imagesRepo", func(t *testing.T) {
		kubeCl := client.NewFakeKubernetesClient()
		createRegistryConfigSecret(t, kubeCl, map[string][]byte{
			"mode":       []byte("Direct"),
			"imagesRepo": []byte("dev-registry.deckhouse.io/sys/deckhouse-oss"),
			"scheme":     []byte("HTTPS"),
			"username":   []byte("u"),
			"password":   []byte("p"),
		})

		conf, found, err := GetUpstreamRegistryData(t.Context(), kubeCl)
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, "dev-registry.deckhouse.io/sys/deckhouse-oss", conf.GetRegistry())
	})

	t.Run("empty imagesRepo (Local mode) is not found", func(t *testing.T) {
		kubeCl := client.NewFakeKubernetesClient()
		createRegistryConfigSecret(t, kubeCl, map[string][]byte{"mode": []byte("Local")})

		_, found, err := GetUpstreamRegistryData(t.Context(), kubeCl)
		require.NoError(t, err)
		require.False(t, found)
	})
}

func createDeckhouseRegistrySecret(t *testing.T, kubeCl *client.KubernetesClient, imagesRegistry string) {
	t.Helper()
	host, _, _ := strings.Cut(imagesRegistry, "/")
	_, err := kubeCl.CoreV1().Secrets(d8RppSecretNamespace).Create(t.Context(), &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: d8RppSecretName, Namespace: d8RppSecretNamespace},
		Data: map[string][]byte{
			".dockerconfigjson": []byte(`{"auths":{"` + host + `":{"auth":"dXNlcjpwYXNz"}}}`),
			"imagesRegistry":    []byte(imagesRegistry),
			"scheme":            []byte("HTTPS"),
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
}

func TestGetRegistryDataPreferUpstream(t *testing.T) {
	const (
		upstream = "dev-registry.deckhouse.io/sys/deckhouse-oss"
		mirror   = "registry.d8-system.svc:5001/system/deckhouse"
	)

	t.Run("out of cluster prefers the upstream registry with a dockercfg", func(t *testing.T) {
		kubeCl := client.NewFakeKubernetesClient()
		createRegistryConfigSecret(t, kubeCl, map[string][]byte{
			"mode": []byte("Direct"), "imagesRepo": []byte(upstream),
			"scheme": []byte("HTTPS"), "username": []byte("u"), "password": []byte("p"),
		})
		createDeckhouseRegistrySecret(t, kubeCl, mirror)

		conf, b64dc, err := GetRegistryDataPreferUpstream(t.Context(), kubeCl, false)
		require.NoError(t, err)
		require.Equal(t, upstream, conf.GetRegistry())

		// The dockercfg must key on the same host that RegistryConfigFromDockerConfig
		// looks up, otherwise lazy image pulls out of the cluster find no credentials.
		dockerCfg, err := image.DecodeDockerConfig(b64dc)
		require.NoError(t, err)
		registryConf, err := image.RegistryConfigFromDockerConfig(dockerCfg, "HTTPS", upstream)
		require.NoError(t, err)
		require.Equal(t, "u", registryConf.GetUsername())
		require.Equal(t, "p", registryConf.GetPassword())
	})

	t.Run("in cluster uses the mirror", func(t *testing.T) {
		kubeCl := client.NewFakeKubernetesClient()
		createRegistryConfigSecret(t, kubeCl, map[string][]byte{
			"mode": []byte("Direct"), "imagesRepo": []byte(upstream), "scheme": []byte("HTTPS"),
		})
		createDeckhouseRegistrySecret(t, kubeCl, mirror)

		conf, _, err := GetRegistryDataPreferUpstream(t.Context(), kubeCl, true)
		require.NoError(t, err)
		require.Equal(t, mirror, conf.GetRegistry())
	})

	t.Run("out of cluster falls back to the mirror when no upstream is configured", func(t *testing.T) {
		kubeCl := client.NewFakeKubernetesClient()
		createDeckhouseRegistrySecret(t, kubeCl, mirror)

		conf, _, err := GetRegistryDataPreferUpstream(t.Context(), kubeCl, false)
		require.NoError(t, err)
		require.Equal(t, mirror, conf.GetRegistry())
	})

	t.Run("out of cluster surfaces an invalid upstream instead of falling back", func(t *testing.T) {
		kubeCl := client.NewFakeKubernetesClient()
		createRegistryConfigSecret(t, kubeCl, map[string][]byte{
			"mode": []byte("Direct"), "imagesRepo": []byte(upstream), "scheme": []byte("invalid"),
		})
		createDeckhouseRegistrySecret(t, kubeCl, mirror)

		conf, b64dc, err := GetRegistryDataPreferUpstream(t.Context(), kubeCl, false)
		require.ErrorContains(t, err, "scheme must be HTTP or HTTPS")
		require.Nil(t, conf)
		require.Empty(t, b64dc)
	})
}

// createRegistryConfigResource plants the object the controller-based implementation resolves its
// configuration into: cluster-scoped, singleton, and the only source of the upstream that is kept
// current on such a cluster.
func createRegistryConfigResource(t *testing.T, kubeCl *client.KubernetesClient, host, path string, auth map[string]interface{}) {
	t.Helper()

	upstream := map[string]interface{}{"scheme": "HTTPS", "host": host, "path": path}
	if auth != nil {
		upstream["auth"] = auth
	}

	object := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "deckhouse.io/v1alpha1",
		"kind":       "RegistryConfig",
		"metadata":   map[string]interface{}{"name": registryConfigResourceName},
		"spec": map[string]interface{}{
			"mode":    "Managed",
			"primary": map[string]interface{}{"upstream": upstream},
		},
	}}

	gvr := schema.GroupVersionResource{Group: "deckhouse.io", Version: "v1alpha1", Resource: "registryconfigs"}
	_, err := kubeCl.Dynamic().Resource(gvr).Create(t.Context(), object, metav1.CreateOptions{})
	require.NoError(t, err)
}

// TestTheConfigResourceWinsOverTheLegacySecret is about a stale answer being worse than no answer.
//
// `registry-config` is rendered from the PREVIOUS implementation's settings in `mc/deckhouse`, and on a
// migrated cluster nobody writes those any more — so it keeps describing whatever registry the cluster
// was migrated from, with that registry's account, and this package used to prefer it over the
// cluster's own configuration. Absence falls back and works; staleness dials the wrong registry with
// the wrong account.
func TestTheConfigResourceWinsOverTheLegacySecret(t *testing.T) {
	const (
		current = "dev-registry.deckhouse.io/sys/deckhouse-oss"
		stale   = "111.88.253.76.sslip.io/dh-dev-registry/sys/deckhouse-oss"
		mirror  = "registry.d8-system.svc:5001/system/deckhouse"
	)

	kubeCl := client.NewFakeKubernetesClient()
	createRegistryConfigResource(t, kubeCl, "dev-registry.deckhouse.io", "/sys/deckhouse-oss",
		map[string]interface{}{"username": "license-token", "password": "current-key"})
	createRegistryConfigSecret(t, kubeCl, map[string][]byte{
		"mode": []byte("Unmanaged"), "imagesRepo": []byte(stale), "scheme": []byte("HTTPS"),
		"username": []byte("robot$old"), "password": []byte("old-key"),
	})
	createDeckhouseRegistrySecret(t, kubeCl, mirror)

	conf, b64dc, err := GetRegistryDataPreferUpstream(t.Context(), kubeCl, false)
	require.NoError(t, err)
	require.Equal(t, current, conf.GetRegistry(), "the resource the cluster keeps current has to win")

	// And the credentials travel with it, keyed on the host that will be asked for.
	dockerCfg, err := image.DecodeDockerConfig(b64dc)
	require.NoError(t, err)
	registryConf, err := image.RegistryConfigFromDockerConfig(dockerCfg, "HTTPS", current)
	require.NoError(t, err)
	require.Equal(t, "license-token", registryConf.GetUsername())
	require.Equal(t, "current-key", registryConf.GetPassword())
}

// TestTheEncodedCredentialsWinOverThePair: a hand edit can leave both forms on the resource, and the
// nodes then pull with `auth`. dhctl has to reach the registry with the same account.
func TestTheEncodedCredentialsWinOverThePair(t *testing.T) {
	const upstream = "dev-registry.deckhouse.io/sys/deckhouse-oss"

	kubeCl := client.NewFakeKubernetesClient()
	createRegistryConfigResource(t, kubeCl, "dev-registry.deckhouse.io", "/sys/deckhouse-oss",
		map[string]interface{}{
			"username": "license-token",
			"password": "dh-test-secret-0123456789abcdef",
			// base64 of "username:password"
			"auth": "dXNlcm5hbWU6cGFzc3dvcmQ=",
		})
	createDeckhouseRegistrySecret(t, kubeCl, "registry.d8-system.svc:5001/system/deckhouse")

	conf, b64dc, err := GetRegistryDataPreferUpstream(t.Context(), kubeCl, false)
	require.NoError(t, err)
	require.Equal(t, upstream, conf.GetRegistry())

	dockerCfg, err := image.DecodeDockerConfig(b64dc)
	require.NoError(t, err)
	registryConf, err := image.RegistryConfigFromDockerConfig(dockerCfg, "HTTPS", upstream)
	require.NoError(t, err)
	require.Equal(t, "username", registryConf.GetUsername())
	require.Equal(t, "password", registryConf.GetPassword())
}

// TestAnAirGappedResourceFallsThrough: a resource with no upstream is not a gap in the configuration,
// it is the definition of an air-gapped cluster — and the caller must then reach the store through the
// SSH connection rather than be handed an empty registry.
func TestAnAirGappedResourceFallsThrough(t *testing.T) {
	const mirror = "registry.d8-system.svc:5001/system/deckhouse"

	kubeCl := client.NewFakeKubernetesClient()
	gvr := schema.GroupVersionResource{Group: "deckhouse.io", Version: "v1alpha1", Resource: "registryconfigs"}
	_, err := kubeCl.Dynamic().Resource(gvr).Create(t.Context(), &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "deckhouse.io/v1alpha1",
		"kind":       "RegistryConfig",
		"metadata":   map[string]interface{}{"name": registryConfigResourceName},
		"spec":       map[string]interface{}{"mode": "Managed", "storage": map[string]interface{}{"cache": true}},
	}}, metav1.CreateOptions{})
	require.NoError(t, err)
	createDeckhouseRegistrySecret(t, kubeCl, mirror)

	conf, _, err := GetRegistryDataPreferUpstream(t.Context(), kubeCl, false)
	require.NoError(t, err)
	require.Equal(t, mirror, conf.GetRegistry(), "with no upstream the store is the only thing left")
}

// TestAManagedClusterIsReadFromTheResourceEverywhere: on a cluster whose pull path the registry module
// manages, `deckhouse-registry` names the in-cluster registry with no account, because on a node that
// address is the agent. Neither the auto-converger in the pod network nor a caller out of the cluster
// is on a node, and there is no `registry-config` secret on such a cluster to ask instead — so the
// resource is the answer for both, and for every path that asks only for the upstream.
func TestAManagedClusterIsReadFromTheResourceEverywhere(t *testing.T) {
	const (
		upstream = "dev-registry.deckhouse.io/sys/deckhouse-oss"
		mirror   = "registry.d8-system.svc:5001/system/deckhouse"
	)

	kubeCl := client.NewFakeKubernetesClient()
	createRegistryConfigResource(t, kubeCl, "dev-registry.deckhouse.io", "/sys/deckhouse-oss",
		map[string]interface{}{"username": "license-token", "password": "current-key"})
	createDeckhouseRegistrySecret(t, kubeCl, mirror)

	for _, inCluster := range []bool{true, false} {
		conf, _, err := GetRegistryDataPreferUpstream(t.Context(), kubeCl, inCluster)
		require.NoError(t, err)
		require.Equal(t, upstream, conf.GetRegistry(), "inCluster=%v", inCluster)
		require.Equal(t, "license-token", conf.GetUsername(), "inCluster=%v", inCluster)
	}

	// The provider bundle and a ModuleSource templated from the in-cluster address ask for the upstream
	// alone, and used to find nothing here.
	conf, found, err := GetUpstreamRegistryData(t.Context(), kubeCl)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, upstream, conf.GetRegistry())
}

func TestRegistryConfigReadErrorsAfterRetries(t *testing.T) {
	proxyError := func(message string) error {
		return apierrors.NewGenericServerResponse(http.StatusInternalServerError, http.MethodGet,
			schema.GroupResource{}, "", message, 0, true)
	}
	for _, tt := range []struct {
		name      string
		err       error
		transient bool
	}{
		{"EOF", io.EOF, true},
		{"unexpected EOF", io.ErrUnexpectedEOF, true},
		{"reset", syscall.ECONNRESET, true},
		{"proxied EOF", proxyError("EOF"), true},
		{"proxied reset", proxyError("read tcp 127.0.0.1:59120->127.0.0.1:6445: read: connection reset by peer"), true},
		{"other proxy error", proxyError("invalid upstream response"), false},
		{"unauthorized", apierrors.NewUnauthorized("invalid credentials"), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				kubeCl := client.NewFakeKubernetesClient()
				kubeCl.Dynamic().(*dynamicfake.FakeDynamicClient).PrependReactor("get", "registryconfigs",
					func(k8stesting.Action) (bool, runtime.Object, error) { return true, nil, tt.err })

				_, err := ResolveRegistryData(t.Context(), kubeCl, false)
				require.ErrorIs(t, err, tt.err)
				if tt.transient {
					require.ErrorIs(t, err, ErrRegistryDataTransient)
				} else {
					require.NotErrorIs(t, err, ErrRegistryDataTransient)
				}
			})
		})
	}
}

func TestMaskedRegistryConfigCredentialsExplainTheMissingPermission(t *testing.T) {
	for name, auth := range map[string]map[string]interface{}{
		"password": {"username": "license-token", "password": "<omitted>"},
		"auth":     {"auth": "<omitted>"},
	} {
		t.Run(name, func(t *testing.T) {
			kubeCl := client.NewFakeKubernetesClient()
			createRegistryConfigResource(t, kubeCl, "dev-registry.deckhouse.io", "/sys/deckhouse-oss", auth)

			_, _, _, err := registryDataFromConfigResource(t.Context(), kubeCl)
			require.ErrorContains(t, err, "credentials are masked")
			require.ErrorContains(t, err, "registryconfigs/sensitive")
		})
	}
}

// TestAnAirGappedClusterIsReadFromTheStoreInTheCluster: no upstream, so the infrastructure converger in
// the pod network reads the cluster's own store — and has to with the store's authority and its
// read-only account. `deckhouse-registry` carries the installer's authority and no account, and was
// what failed every converge with `x509: certificate signed by unknown authority`.
//
// And at the port the replicas serve on, under the Service's name. The Service is headless, so the name
// resolves to the masters' node addresses and the port is the client's own: `:5001` there is the node
// agent, on each node's loopback, and this process is in the pod network.
func TestAnAirGappedClusterIsReadFromTheStoreInTheCluster(t *testing.T) {
	const (
		mirror = "registry.d8-system.svc:5001/system/deckhouse"
		store  = "registry.d8-system.svc:4281/system/deckhouse"
	)

	kubeCl := client.NewFakeKubernetesClient()
	gvr := schema.GroupVersionResource{Group: "deckhouse.io", Version: "v1alpha1", Resource: "registryconfigs"}
	_, err := kubeCl.Dynamic().Resource(gvr).Create(t.Context(), &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "deckhouse.io/v1alpha1",
		"kind":       "RegistryConfig",
		"metadata":   map[string]interface{}{"name": registryConfigResourceName},
		"spec":       map[string]interface{}{"mode": "Managed", "storage": map[string]interface{}{"cache": true}},
	}}, metav1.CreateOptions{})
	require.NoError(t, err)
	createDeckhouseRegistrySecret(t, kubeCl, mirror)

	t.Run("without the store's access secret, as before", func(t *testing.T) {
		conf, _, err := GetRegistryDataPreferUpstream(t.Context(), kubeCl, true)
		require.NoError(t, err)
		require.Equal(t, mirror, conf.GetRegistry())
		require.NotEqual(t, "registry-ro", conf.GetUsername(), "read from deckhouse-registry, as before")
	})

	_, err = kubeCl.CoreV1().Secrets(d8RppSecretNamespace).Create(t.Context(), &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: storeAccessSecret, Namespace: d8RppSecretNamespace},
		Data: map[string][]byte{
			"username": []byte("registry-ro"), "password": []byte("dh-test-secret-0123456789abcdef"), "ca.crt": []byte(testCA),
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	t.Run("with it, the store's own authority and account, at the store's port", func(t *testing.T) {
		conf, b64dc, err := GetRegistryDataPreferUpstream(t.Context(), kubeCl, true)
		require.NoError(t, err)
		require.Equal(t, store, conf.GetRegistry(), "the Service's name at the port the replicas serve on")
		require.Equal(t, "HTTPS", conf.GetScheme())
		require.Equal(t, "registry-ro", conf.GetUsername())
		require.Equal(t, testCA, conf.GetCA())

		raw, err := base64.StdEncoding.DecodeString(b64dc)
		require.NoError(t, err)
		var keys struct {
			Auths map[string]json.RawMessage `json:"auths"`
		}
		require.NoError(t, json.Unmarshal(raw, &keys))
		require.Len(t, keys.Auths, 1)
		require.Contains(t, keys.Auths, "registry.d8-system.svc:4281",
			"the account is keyed by the host the repository names, or a lazy pull finds none")

		dockerCfg, err := image.DecodeDockerConfig(b64dc)
		require.NoError(t, err)
		fromCfg, err := image.RegistryConfigFromDockerConfig(dockerCfg, "HTTPS", conf.GetRegistry())
		require.NoError(t, err)
		require.Equal(t, "registry-ro", fromCfg.GetUsername(), "lazy pulls find the account under the store's host")
	})

	t.Run("out of the cluster it stays on the path through the node", func(t *testing.T) {
		conf, _, err := GetRegistryDataPreferUpstream(t.Context(), kubeCl, false)
		require.NoError(t, err)
		require.NotEqual(t, "registry-ro", conf.GetUsername(),
			"the store's account is for the pod network, not for a caller over SSH")
	})
}

// tunnelSSHClient is an SSH connection whose forwards open without dialing anything: what is checked
// is what the resolved registry says about itself, not the bytes through the forward. The embedded nil
// interface makes any other method panic at the line that reaches for it.
type tunnelSSHClient struct {
	libcon.SSHClient

	tunnels []string
}

func (c *tunnelSSHClient) Tunnel(address string) libcon.Tunnel {
	c.tunnels = append(c.tunnels, address)
	return upTunnel{}
}

type upTunnel struct{ libcon.Tunnel }

func (upTunnel) Up(context.Context) error { return nil }

// TestResolveRegistryDataReportsTheStoreTunnel: a caller that pulls from what was resolved has to know
// whether that was the cluster's own store through the SSH connection, because on an air-gapped cluster
// that store is the only registry there is, and its address, the local end of the forward, names no
// registry an operator would recognise.
func TestResolveRegistryDataReportsTheStoreTunnel(t *testing.T) {
	const (
		mirror = "registry.d8-system.svc:5001/system/deckhouse"
		// Unique to this test: forwards are kept per store address for the life of the process.
		storeAddress = "10.128.0.77"
	)

	// An air-gapped cluster as the controller-based implementation describes it: a RegistryConfig with
	// no upstream, deckhouse-registry naming the in-cluster address, and the store's access secret.
	// withUpstream gives the RegistryConfig an upstream instead.
	cluster := func(t *testing.T, withUpstream bool) *client.KubernetesClient {
		t.Helper()
		kubeCl := client.NewFakeKubernetesClient()

		if withUpstream {
			createRegistryConfigResource(t, kubeCl, "dev-registry.deckhouse.io", "/sys/deckhouse-oss", nil)
		} else {
			gvr := schema.GroupVersionResource{Group: "deckhouse.io", Version: "v1alpha1", Resource: "registryconfigs"}
			_, err := kubeCl.Dynamic().Resource(gvr).Create(t.Context(), &unstructured.Unstructured{Object: map[string]interface{}{
				"apiVersion": "deckhouse.io/v1alpha1",
				"kind":       "RegistryConfig",
				"metadata":   map[string]interface{}{"name": registryConfigResourceName},
				"spec":       map[string]interface{}{"mode": "Managed", "storage": map[string]interface{}{"cache": true}},
			}}, metav1.CreateOptions{})
			require.NoError(t, err)
		}

		createDeckhouseRegistrySecret(t, kubeCl, mirror)
		_, err := kubeCl.CoreV1().Secrets(storeSecretNamespace).Create(t.Context(), &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: storeSecretName, Namespace: storeSecretNamespace},
			Data: map[string][]byte{
				"addresses": []byte(storeAddress), "ca.crt": []byte(testCA),
				"username": []byte("registry-ro"), "password": []byte("dh-test-secret-0123456789abcdef"),
			},
		}, metav1.CreateOptions{})
		require.NoError(t, err)

		return kubeCl
	}

	t.Run("air-gapped over SSH: the store through the tunnel", func(t *testing.T) {
		kubeCl := cluster(t, false)
		sshCl := &tunnelSSHClient{}
		kubeCl.SSHClient = sshCl

		data, err := ResolveRegistryData(t.Context(), kubeCl, false)
		require.NoError(t, err)
		require.True(t, data.ThroughStoreTunnel)
		require.True(t, strings.HasPrefix(data.Config.GetRegistry(), "127.0.0.1:"), data.Config.GetRegistry())
		require.True(t, strings.HasSuffix(data.Config.GetRegistry(), "/system/deckhouse"), data.Config.GetRegistry())
		require.Len(t, sshCl.tunnels, 1)
		require.True(t, strings.HasPrefix(sshCl.tunnels[0], storeAddress+":"), sshCl.tunnels[0])

		conf, _, err := GetRegistryDataPreferUpstream(t.Context(), kubeCl, false)
		require.NoError(t, err)
		require.Equal(t, data.Config.GetRegistry(), conf.GetRegistry(), "the same answer, without the flag")
	})

	t.Run("an upstream is not the store", func(t *testing.T) {
		kubeCl := cluster(t, true)
		kubeCl.SSHClient = &tunnelSSHClient{}

		data, err := ResolveRegistryData(t.Context(), kubeCl, false)
		require.NoError(t, err)
		require.False(t, data.ThroughStoreTunnel)
		require.Equal(t, "dev-registry.deckhouse.io/sys/deckhouse-oss", data.Config.GetRegistry())
	})

	t.Run("no SSH connection: the mirror as it stands", func(t *testing.T) {
		data, err := ResolveRegistryData(t.Context(), cluster(t, false), false)
		require.NoError(t, err)
		require.False(t, data.ThroughStoreTunnel)
		require.Equal(t, mirror, data.Config.GetRegistry())
	})

	// Directly means under the Service's name at the store's own port, not at the agent's that the mirror
	// records: see TestAnAirGappedClusterIsReadFromTheStoreInTheCluster.
	t.Run("in the cluster the store is read directly, not through a tunnel", func(t *testing.T) {
		data, err := ResolveRegistryData(t.Context(), cluster(t, false), true)
		require.NoError(t, err)
		require.False(t, data.ThroughStoreTunnel)
		require.Equal(t, "registry.d8-system.svc:4281/system/deckhouse", data.Config.GetRegistry())
		require.Equal(t, "registry-ro", data.Config.GetUsername())
	})
}

// testCA stands for the store's authority; nothing here parses it.
const testCA = "-----BEGIN CERTIFICATE-----\nfake-registry-storage-ca\n-----END CERTIFICATE-----\n"

// TestJoinHostPath: the path comes from the resource as an operator typed it, and every spelling the
// module accepts has to name the same repository the module pulls from.
func TestJoinHostPath(t *testing.T) {
	const host = "registry.deckhouse.io"

	tests := []struct {
		name, path, want string
	}{
		{name: "no path", path: "", want: host},
		{name: "root only", path: "/", want: host},
		{name: "the usual spelling", path: "/deckhouse/ee", want: host + "/deckhouse/ee"},
		{name: "no leading slash, a trailing one", path: "deckhouse/ee/", want: host + "/deckhouse/ee"},
		{name: "doubled slashes around", path: "//x//", want: host + "/x"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, joinHostPath(host, tt.path))
		})
	}
}
