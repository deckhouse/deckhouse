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

package v2

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"strings"
	"testing"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/deckhouse/go_lib/dependency"
	registry_const "github.com/deckhouse/deckhouse/go_lib/registry/const"
	bashible_model "github.com/deckhouse/deckhouse/go_lib/registry/models/bashible"
	registrypki "github.com/deckhouse/deckhouse/go_lib/registry/pki"
	"github.com/deckhouse/deckhouse/modules/038-registry/hooks/v2/pki"
	. "github.com/deckhouse/deckhouse/testing/hooks"
)

// TestThePersistedPKIIsFoundWhereverItStillIs is about not reissuing a certificate authority.
//
// The state moved out of the secret the storage pod mounts, because that mount handed every
// container in the pod the authority's private key and the token signing key. Moving it creates one
// moment where it matters which secret is read: a cluster that was running the previous render has
// the state only in the old place, and the new secret cannot appear until the hook has put the state
// into the values it is rendered from. Read only the new name and that cluster generates a fresh
// authority — every node agent then trusts a certificate the storage no longer presents, and every
// pull in the cluster fails until the layouts have been rewritten and applied.
func TestThePersistedPKIIsFoundWhereverItStillIs(t *testing.T) {
	cases := []struct {
		name  string
		found []pkiStateSnapshot
		want  string
	}{{
		name: "nothing persisted yet, so the hook generates",
		want: "",
	}, {
		name:  "the state secret alone, which is the ordinary case",
		found: []pkiStateSnapshot{{Secret: PKIStateSecretName, State: []byte("new")}},
		want:  "new",
	}, {
		// A cluster upgraded from the render that kept the state in the mounted secret.
		name:  "only the old location still has it",
		found: []pkiStateSnapshot{{Secret: PKISecretName, State: []byte("old")}},
		want:  "old",
	}, {
		// Both exist for exactly one reconciliation, until the mounted secret is re-rendered
		// without the state. The one the hook now writes wins.
		name: "both, during the change",
		found: []pkiStateSnapshot{
			{Secret: PKISecretName, State: []byte("old")},
			{Secret: PKIStateSecretName, State: []byte("new")},
		},
		want: "new",
	}, {
		name:  "a secret that carries no state at all",
		found: []pkiStateSnapshot{{Secret: PKIStateSecretName}},
		want:  "",
	}}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			assert.Equal(t, testCase.want, string(preferredPKIState(testCase.found)))
		})
	}
}

// TestStorePathFollowsTheMasterGroup: where the store keeps its blobs is a property of the
// node it runs on, not of the configuration.
//
// Both directions are a silent failure, and they are not symmetric. On an Engine cluster
// /opt is read-only, so the wrong answer is a store that cannot start — loudly, in the
// pod. On a bashible cluster the wrong answer is a store pointed at an empty directory
// beside the one holding every image the cluster already has: nothing fails, the cache
// simply refetches the lot, and the blobs it had keep the disk.
func TestStorePathFollowsTheMasterGroup(t *testing.T) {
	cases := []struct {
		name       string
		systemType string
		want       string
	}{{
		// A group predating the field carries no systemType, and that absence is bashible.
		name:       "a group that names no system type",
		systemType: "",
		want:       registry_const.StorePath,
	}, {
		name:       "a bashible master group",
		systemType: "GenericOS",
		want:       registry_const.StorePath,
	}, {
		name:       "a bashible master group in the legacy spelling",
		systemType: "Mutable",
		want:       registry_const.StorePath,
	}, {
		name:       "an Engine master group",
		systemType: "DeckhouseEngine",
		want:       registry_const.StorePathImmutable,
	}, {
		name:       "an Engine master group in the legacy spelling",
		systemType: "Immutable",
		want:       registry_const.StorePathImmutable,
	}}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			assert.Equal(t, testCase.want, storePathFor(testCase.systemType))
		})
	}
}

// The two paths must differ, and the Engine one must not be under /opt: that is the whole
// reason the second constant exists.
func TestTheImmutableStorePathIsNotUnderOpt(t *testing.T) {
	assert.NotEqual(t, registry_const.StorePath, registry_const.StorePathImmutable)
	assert.False(t, strings.HasPrefix(registry_const.StorePathImmutable, "/opt/"),
		"a read-only root filesystem has nowhere to put blobs under /opt")
}

// A cluster generated before the ingress client key was written in PKCS#8 has, in its
// stored state, the shared encoder's PKCS#1 under the PKCS#8 label. ingress-nginx loads
// that key with OpenSSL, which refuses it, and nginx then refuses its whole
// configuration. The next run of the hook has to heal it from what is stored, without
// regenerating the authority every node trusts.
var _ = Describe("Modules :: registry :: hooks :: v2 :: storage PKI ::", func() {
	f := HookExecutionConfigInit(`{"registry":{"internal":{"v2":{"enabled":false}}}}`, `{}`)
	f.RegisterCRD("deckhouse.io", "v1", "NodeGroup", false)
	f.RegisterCRD("deckhouse.io", "v1alpha1", "RegistryConfig", false)

	var stored pki.State

	BeforeEach(func() {
		generated, err := pki.Generate(pki.Hosts{Service: ServiceName})
		Expect(err).ShouldNot(HaveOccurred())

		key, err := registrypki.DecodePrivateKey([]byte(generated.IngressClient.Key))
		Expect(err).ShouldNot(HaveOccurred())
		legacy, err := registrypki.EncodePrivateKey(key)
		Expect(err).ShouldNot(HaveOccurred())
		generated.IngressClient.Key = string(legacy)
		Expect(strictPKCS8(generated.IngressClient.Key)).ShouldNot(Succeed(),
			"the stored key this test starts from must be the one OpenSSL refuses")

		stored = generated
	})

	expectHealed := func() {
		Expect(f).To(ExecuteSuccessfully())

		values := f.ValuesGet("registry.internal.v2.pki")
		Expect(values.Get("ca.key").String()).To(Equal(stored.CA.Key), "the authority is not regenerated")
		Expect(values.Get("ingressClient.cert").String()).To(Equal(stored.IngressClient.Cert))
		Expect(strictPKCS8(values.Get("ingressClient.key").String())).To(Succeed())

		before, err := registrypki.DecodePrivateKey([]byte(stored.IngressClient.Key))
		Expect(err).ShouldNot(HaveOccurred())
		after, err := registrypki.DecodePrivateKey([]byte(values.Get("ingressClient.key").String()))
		Expect(err).ShouldNot(HaveOccurred())
		Expect(after.Public()).To(Equal(before.Public()), "re-encoded, not reissued")
	}

	Context("restored from the state secret, as after an upgrade", func() {
		BeforeEach(func() {
			raw, err := yaml.Marshal(stored)
			Expect(err).ShouldNot(HaveOccurred())

			f.BindingContexts.Set(f.KubeStateSet(fmt.Sprintf(`
---
apiVersion: v1
kind: Secret
metadata:
  name: %s
  namespace: d8-system
data:
  state.yaml: %s
`, PKIStateSecretName, base64.StdEncoding.EncodeToString(raw))))
			f.RunHook()
		})

		It("re-encodes the ingress client key and keeps everything else", expectHealed)
	})

	Context("already in the values", func() {
		BeforeEach(func() {
			raw, err := yaml.Marshal(stored)
			Expect(err).ShouldNot(HaveOccurred())
			f.ValuesSetFromYaml("registry.internal.v2.pki", raw)
			f.BindingContexts.Set(f.KubeStateSet(""))
			f.RunHook()
		})

		It("re-encodes the ingress client key and keeps everything else", expectHealed)
	})
})

// A stored ingress client pair whose key is not the certificate's cannot be re-encoded.
// The hook used to fail on it on every run, and nothing would ever change the stored
// state; it reissues the pair from the same authority instead.
var _ = Describe("Modules :: registry :: hooks :: v2 :: storage PKI :: mismatched ingress client ::", func() {
	f := HookExecutionConfigInit(`{"registry":{"internal":{"v2":{"enabled":false}}}}`, `{}`)
	f.RegisterCRD("deckhouse.io", "v1", "NodeGroup", false)
	f.RegisterCRD("deckhouse.io", "v1alpha1", "RegistryConfig", false)

	var stored pki.State

	BeforeEach(func() {
		generated, err := pki.Generate(pki.Hosts{Service: ServiceName})
		Expect(err).ShouldNot(HaveOccurred())
		generated.IngressClient.Key = generated.Distribution.Key
		stored = generated

		raw, err := yaml.Marshal(stored)
		Expect(err).ShouldNot(HaveOccurred())
		f.ValuesSetFromYaml("registry.internal.v2.pki", raw)
		f.BindingContexts.Set(f.KubeStateSet(""))
		f.RunHook()
	})

	It("reissues the ingress client pair under the same authority", func() {
		Expect(f).To(ExecuteSuccessfully())

		values := f.ValuesGet("registry.internal.v2.pki")
		Expect(values.Get("ca.key").String()).To(Equal(stored.CA.Key), "the authority is not regenerated")
		Expect(values.Get("distribution.cert").String()).To(Equal(stored.Distribution.Cert))

		cert := values.Get("ingressClient.cert").String()
		key := values.Get("ingressClient.key").String()
		Expect(cert).NotTo(Equal(stored.IngressClient.Cert))
		Expect(strictPKCS8(key)).To(Succeed())
		_, err := registrypki.DecodeCertKey([]byte(cert), []byte(key))
		Expect(err).ShouldNot(HaveOccurred(), "the key is the certificate's")

		issued, err := registrypki.DecodeCertificate([]byte(cert))
		Expect(err).ShouldNot(HaveOccurred())
		authority, err := registrypki.DecodeCertificate([]byte(stored.CA.Cert))
		Expect(err).ShouldNot(HaveOccurred())
		Expect(issued.CheckSignatureFrom(authority)).To(Succeed())
	})
})

// Leaving Managed: the node configuration goes only after the RegistryConfig has.
//
// Removing the secret is what makes bashible stop the node agents, and what those agents last
// reported stays in their RegistryNodes, tied to the uid of the RegistryConfig they were compiled
// from. A return to Managed is told from the period before it by the new uid the release gives the
// RegistryConfig. Withdrawn while the RegistryConfig is still there — with a release that then fails
// to remove it — the agents are gone and the uid survives, and on return their reports read as this
// period's: the in-cluster address goes out to nodes with no agent on them.
var _ = Describe("Modules :: registry :: hooks :: v2 :: leaving Managed ::", func() {
	f := HookExecutionConfigInit(
		`{"registry":{"mode":"Unmanaged","internal":{"v2":{"enabled":true}}}}`, `{}`)
	f.RegisterCRD("deckhouse.io", "v1", "NodeGroup", false)
	f.RegisterCRD("deckhouse.io", "v1alpha1", "RegistryConfig", false)

	const nodeConfiguration = `
---
apiVersion: v1
kind: Secret
metadata:
  name: registry-bashible-config
  namespace: d8-system
data:
  config: dGVzdC12YWx1ZQ==
`

	withdrawn := func() bool {
		return !f.KubernetesResource("Secret", "d8-system", BashibleConfigSecretName).Exists()
	}

	Context("while the release still has the RegistryConfig", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(nodeConfiguration + `
---
apiVersion: deckhouse.io/v1alpha1
kind: RegistryConfig
metadata:
  name: registry
  uid: registry-config-current
spec:
  mode: Managed
`))
			f.RunHook()
		})

		It("keeps the node configuration", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(withdrawn()).To(BeFalse())
		})
	})

	Context("once the release has removed the RegistryConfig", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(nodeConfiguration))
			f.RunHook()
		})

		It("withdraws the node configuration", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(withdrawn()).To(BeTrue())
		})
	})
})

// strictPKCS8 is what OpenSSL requires of a key labelled "PRIVATE KEY", checked with the
// strict parser rather than the lenient ones the module's Go readers use.
func strictPKCS8(key string) error {
	block, rest := pem.Decode([]byte(key))
	if block == nil || len(rest) != 0 || block.Type != "PRIVATE KEY" {
		return fmt.Errorf("not a single PRIVATE KEY block")
	}
	_, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	return err
}

var _ = Describe("Modules :: registry :: hooks :: registry proxy exception ::", func() {
	f := HookExecutionConfigInit(`{"registry":{"internal":{"v2":{"enabled":false}}}}`, `{}`)
	f.RegisterCRD("deckhouse.io", "v1", "NodeGroup", false)
	f.RegisterCRD("deckhouse.io", "v1alpha1", "RegistryConfig", false)
	f.RegisterCRD("deckhouse.io", "v1alpha1", "SecurityPolicyException", true)

	const existingException = `
---
apiVersion: deckhouse.io/v1alpha1
kind: SecurityPolicyException
metadata:
  name: registry-proxy
  namespace: kube-system
`
	const engineNode = `
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: engine
spec:
  systemType: DeckhouseEngine
---
apiVersion: v1
kind: Node
metadata:
  name: engine-0
  labels:
    node.deckhouse.io/group: engine
`
	const mirrorPod = `
---
apiVersion: v1
kind: Pod
metadata:
  name: registry-proxy-node-1
  namespace: kube-system
  labels:
    component: registry-proxy
    tier: control-plane
  ownerReferences:
    - apiVersion: v1
      kind: Node
      name: node-1
      uid: node-1-uid
      controller: true
  annotations:
    kubernetes.io/config.mirror: config-hash
spec:
  nodeName: node-1
`
	node := func(name, version string) string {
		return fmt.Sprintf(`
---
apiVersion: v1
kind: Node
metadata:
  name: %s
  labels:
    node.deckhouse.io/group: workers
  annotations:
    registry.deckhouse.io/version: %q
`, name, version)
	}
	secret := func(config, annotations string) string {
		return fmt.Sprintf(`
---
apiVersion: v1
kind: Secret
metadata:
  name: registry-bashible-config
  namespace: d8-system
  %s
data:
  config: %s
`, annotations, base64.StdEncoding.EncodeToString([]byte(config)))
	}
	reconcile := func(state string, want bool) {
		f.BindingContexts.Set(f.KubeStateSet(state))
		f.RunHook()
		Expect(f).To(ExecuteSuccessfully())
		Expect(f.ValuesGet("registry.internal.registryProxyException").Bool()).To(Equal(want))
	}

	It("retains the exception until both node versions and mirror pods have converged", func() {
		withEndpoints := secret("mode: Unmanaged\nversion: legacy\nproxyEndpoints: ['192.0.2.1:5001']\n", "")
		withoutEndpoints := secret("mode: Managed\nversion: agent\nproxyEndpoints: []\n", "")
		reconcile(withEndpoints+node("node-1", "legacy"), true)

		// The Helm resource exists by the time the Secret is replaced. A stale
		// node must hold it even when there is no mirror Pod to list.
		reconcile(withoutEndpoints+existingException+node("node-0", "agent")+node("node-1", "legacy"), true)
		reconcile(withoutEndpoints+existingException+node("node-0", "agent")+node("node-1", "agent")+mirrorPod, true)
		reconcile(withoutEndpoints+existingException+node("node-0", "agent")+node("node-1", "agent")+engineNode, false)
	})

	It("creates the first exception for a mirror pod when the Secret has already been cleared", func() {
		reconcile(secret("version: agent\nproxyEndpoints: []\n", "")+node("node-1", "agent")+mirrorPod, true)
	})

	It("creates the first exception for a mirror pod when the Secret is already gone", func() {
		reconcile(node("node-1", "unknown")+mirrorPod, true)
		reconcile(node("node-1", "unknown"), false)
	})

	It("keeps the exception for a mirror pod on an unmanaged node only while the pod exists", func() {
		const unmanagedNode = `
---
apiVersion: v1
kind: Node
metadata:
  name: node-1
  annotations:
    registry.deckhouse.io/version: legacy
`
		reconcile(unmanagedNode+mirrorPod, true)
		reconcile(unmanagedNode+existingException, false)
	})

	It("keeps bootstrap demand across a Secret replacement before Helm creates the exception", func() {
		reconcile(secret("version: bundle\nproxyEndpoints: ['192.0.2.1:5001']\n", "")+node("node-1", "bundle"), true)
		reconcile(secret("version: agent\n", "")+node("node-1", "bundle"), true)
		reconcile(secret("version: agent\n", "")+node("node-1", "agent"), false)
	})

	It("ignores ordinary pods and mirror pods belonging to a different node", func() {
		reconcile(strings.Replace(mirrorPod, "kubernetes.io/config.mirror:", "example.com/annotation:", 1), false)
		reconcile(strings.Replace(mirrorPod, "nodeName: node-1", "nodeName: other", 1), false)
		reconcile(strings.Replace(mirrorPod, "kind: Node", "kind: ReplicaSet", 1), false)
	})

	It("keeps an existing exception across fallback or an unreadable Secret", func() {
		reconcile(existingException+secret("proxyEndpoints: [", "")+node("node-1", "legacy"), true)
		reconcile(existingException+node("node-1", "legacy"), true)
		reconcile(existingException+node("node-1", "unknown"), false)
	})

	It("uses the installer's Local configuration even with the installer mark", func() {
		config := []byte("mode: Local\nversion: bundle\nproxyEndpoints: ['192.0.2.1:5001']\n")
		mark := fmt.Sprintf("annotations: {%s: %q}",
			bashible_model.InstallerMarkAnnotation, bashible_model.InstallerMark(config))
		reconcile(secret(string(config), mark), true)
	})

	It("leaves a cluster without proxy endpoints or an existing exception alone", func() {
		reconcile(secret("mode: Managed\nversion: agent\n", "")+node("node-1", ""), false)
	})
})

func TestRegistryProxyDemandBeforeDiscovery(t *testing.T) {
	// No SPE client is needed to record bootstrap demand. Helm can render it
	// when discovery reports the kind, even if the proxy inputs do not change.
	for _, tc := range []struct {
		name      string
		snapshots map[string]any
		desired   *bashible_model.Config
	}{
		{name: "planned endpoints before the Secret is written", desired: &bashible_model.Config{ProxyEndpoints: []string{"192.0.2.1:5001"}}},
		{name: "installer Secret before a mirror pod exists", snapshots: map[string]any{bashibleConfigSnapName: proxyConfig{Endpoints: true}}},
		{name: "remaining mirror pod after Secret removal", snapshots: map[string]any{proxyMirrorPodsSnapName: "registry-proxy-node-1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input, _ := newHookInput(t, tc.snapshots, nil)
			needed, err := registryProxyExceptionNeeded(context.Background(), input, nil, tc.desired)
			require.NoError(t, err)
			require.True(t, needed)
		})
	}
}

func TestRegistryProxyExceptionLookupDuringRecovery(t *testing.T) {
	resource := schema.GroupResource{Group: "deckhouse.io", Resource: "securitypolicyexceptions"}
	for _, tc := range []struct {
		name      string
		apiError  error
		wantError bool
	}{
		{"kind not served", apierrors.NewNotFound(resource, proxyName), false},
		{"kind not discovered", &apimeta.NoResourceMatchError{PartialResource: resource.WithVersion("v1alpha1")}, false},
		{"temporary API outage", apierrors.NewServiceUnavailable("temporarily unavailable"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dc := dependency.NewMockedContainer()
			client, err := dc.GetK8sClient()
			require.NoError(t, err)
			dc.K8sClient = client
			fake := client.Dynamic().(*dynamicfake.FakeDynamicClient)
			fake.PrependReactor("get", resource.Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
				require.Equal(t, "kube-system", action.GetNamespace())
				require.Equal(t, proxyName, action.(k8stesting.GetAction).GetName())
				return true, nil, tc.apiError
			})
			input, _ := newHookInput(t, map[string]any{proxyNodesSnapName: proxyNode{Group: "workers", Version: "legacy"}}, nil)
			needed, err := registryProxyExceptionNeeded(context.Background(), input, dc, nil)
			require.Len(t, fake.Actions(), 1)
			if tc.wantError {
				require.ErrorIs(t, err, tc.apiError)
			} else {
				require.NoError(t, err)
			}
			require.False(t, needed)
		})
	}
}
