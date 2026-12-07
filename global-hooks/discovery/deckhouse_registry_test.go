// Copyright 2021 Flant JSC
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

/*

User-stories:
1. There is Deployment 'deckhouse' in ns 'd8-system'. Hook must parse registry url from `.spec.template.spec.containers[0].image` and store it to `global.modulesImages.registry`.
2. There is Secret 'deckhouse-registry' in ns 'd8-system'. Hook must parse `.data.".dockerconfigjson"` and store it to `global.modulesImages.registry.dockercfg`.

*/

package hooks

import (
	"encoding/base64"
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	"github.com/tidwall/gjson"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	registryv1alpha1 "github.com/deckhouse/deckhouse/go_lib/registry/apis/deckhouse.io/v1alpha1"
	. "github.com/deckhouse/deckhouse/testing/hooks"
)

var _ = Describe("Global hooks :: discovery :: deckhouse_registry ::", func() {
	const (
		initValuesString       = `{"global": {"modulesImages": { "registry": {}}}}`
		initConfigValuesString = `{}`
	)

	const (
		stateDeckhouseRegistrySecret = `
---
apiVersion: v1
kind: Secret
metadata:
  name: deckhouse-registry
  namespace: d8-system
type: kubernetes.io/dockerconfigjson
data:
  .dockerconfigjson: eHl6Cg==
  scheme: aHR0cA==                  # http
  ca: Q0FDQUNB                      # CACACA
  address: cmVnaXN0cnkudGVzdC5jb20= # registry.test.com
  path: L2RlY2tob3VzZQ==            # /deckhouse
`

		stateDeckhouseRegistrySecretWithoutCAandScheme = `
---
apiVersion: v1
kind: Secret
metadata:
  name: deckhouse-registry
  namespace: d8-system
type: kubernetes.io/dockerconfigjson
data:
  .dockerconfigjson: eHl6Cg==
  address: cmVnaXN0cnkudGVzdC5jb20= # registry.test.com
  path: L2RlY2tob3VzZQ==            # /deckhouse
`

		stateDeckhouseRegistrySecretWithoutAddress = `
---
apiVersion: v1
kind: Secret
metadata:
  name: deckhouse-registry
  namespace: d8-system
type: kubernetes.io/dockerconfigjson
data:
  .dockerconfigjson: eHl6Cg==
  path: L2RlY2tob3VzZQ==            # /deckhouse
`

		stateDeckhouseRegistrySecretWithoutDockerconfigjson = `
---
apiVersion: v1
kind: Secret
metadata:
  name: deckhouse-registry
  namespace: d8-system
type: kubernetes.io/dockerconfigjson
data:
  address: cmVnaXN0cnkudGVzdC5jb20= # registry.test.com
  path: L2RlY2tob3VzZQ==            # /deckhouse
`

		stateLegacyInClusterSecret = `
---
apiVersion: v1
kind: Secret
metadata:
  name: deckhouse-registry
  namespace: d8-system
type: kubernetes.io/dockerconfigjson
data:
  .dockerconfigjson: eHl6Cg==
  scheme: aHR0cHM=                                  # https
  address: cmVnaXN0cnkuZDgtc3lzdGVtLnN2Yzo1MDAx     # registry.d8-system.svc:5001
  path: L3N5c3RlbS9kZWNraG91c2U=                    # /system/deckhouse
`

		statePublishedImageAddress = `
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: registry-image-address
  namespace: d8-system
data:
  base: registry.d8-system.svc:5001/system/deckhouse
`
	)

	const stateRegistryConfigResource = `
apiVersion: deckhouse.io/v1alpha1
kind: RegistryConfig
metadata:
  name: registry
spec:
  mode: Managed
  primary:
    upstream:
      scheme: HTTPS
      host: dev-registry.deckhouse.io
      path: /sys/deckhouse-oss
      auth:
        username: license-token
        password: current-key
`

	f := HookExecutionConfigInit(initValuesString, initConfigValuesString)
	// Registered because the resource is a CRD of another module: without this the harness cannot hold
	// such an object at all, and the hook reads it through the same fake cluster.
	f.RegisterCRD("deckhouse.io", "v1alpha1", "RegistryConfig", false)

	Context("Cluster is empty", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(``))
			f.RunHook()
		})

		It("Hook must fail", func() {
			Expect(f).To(Not(ExecuteSuccessfully()))
		})
	})

	Context("Secret is created", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(stateDeckhouseRegistrySecret))
			f.RunHook()
		})

		It("Values must be set", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("global.modulesImages.registry.base").String()).To(Equal("registry.test.com/deckhouse"))
			Expect(f.ValuesGet("global.modulesImages.registry.dockercfg").String()).To(Equal("eHl6Cg=="))
			Expect(f.ValuesGet("global.modulesImages.registry.CA").String()).To(Equal("CACACA"))
			Expect(f.ValuesGet("global.modulesImages.registry.scheme").String()).To(Equal("http"))
			Expect(f.ValuesGet("global.modulesImages.registry.address").String()).To(Equal("registry.test.com"))
			Expect(f.ValuesGet("global.modulesImages.registry.path").String()).To(Equal("/deckhouse"))
		})
	})

	Context("Secret without CA and Scheme is created", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(stateDeckhouseRegistrySecretWithoutCAandScheme))
			f.RunHook()
		})

		It("Values must be set", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("global.modulesImages.registry.base").String()).To(Equal("registry.test.com/deckhouse"))
			Expect(f.ValuesGet("global.modulesImages.registry.dockercfg").String()).To(Equal("eHl6Cg=="))
			Expect(f.ValuesGet("global.modulesImages.registry.CA").String()).To(BeEmpty())
			Expect(f.ValuesGet("global.modulesImages.registry.scheme").String()).To(Equal("https"))
			Expect(f.ValuesGet("global.modulesImages.registry.address").String()).To(Equal("registry.test.com"))
			Expect(f.ValuesGet("global.modulesImages.registry.path").String()).To(Equal("/deckhouse"))
		})
	})

	// Once the cluster pulls through the node agent, the in-cluster registry is the only registry the
	// platform describes: not the secret's, and not the upstream the module fetches from.
	//
	// What reads these values and dials is on a node — the Deckhouse controller, registry-packages-proxy
	// — and on a node the in-cluster address is the agent, which needs no account. The upstream's
	// account used to travel here from the resource, and from here into the secret and every pull secret
	// copied from it, and it sent both of those processes straight to the upstream past the agent.
	Context("The registry module has published an image address", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(stateDeckhouseRegistrySecret + statePublishedImageAddress +
				"\n---\n" + stateRegistryConfigResource))
			f.RunHook()
		})

		It("describes the in-cluster registry, with no account for anything", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("global.modulesImages.registry.base").String()).
				To(Equal("registry.d8-system.svc:5001/system/deckhouse"))

			Expect(f.ValuesGet("global.modulesImages.registry.address").String()).To(Equal("registry.d8-system.svc:5001"))
			Expect(f.ValuesGet("global.modulesImages.registry.path").String()).To(Equal("/system/deckhouse"))
			Expect(f.ValuesGet("global.modulesImages.registry.scheme").String()).To(Equal("https"))
			Expect(f.ValuesGet("global.modulesImages.registry.CA").String()).To(BeEmpty())

			raw, err := base64.StdEncoding.DecodeString(f.ValuesGet("global.modulesImages.registry.dockercfg").String())
			Expect(err).ShouldNot(HaveOccurred())
			Expect(string(raw)).To(MatchJSON(`{"auths":{"registry.d8-system.svc:5001":{}}}`),
				"the host is named for what looks it up, and nothing authenticates to the agent")
		})
	})

	// Once the registry module's Service leads a pod to the store, the key is described with the module's
	// account for pods and the store's authority: a module that fetches from a pod by these values, such
	// as operator-trivy, needs both. Nodes are unaffected; the agent drops the account.
	Context("The registry module has published an image address and the in-cluster access", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(stateDeckhouseRegistrySecret + statePublishedImageAddress +
				inClusterAccessState(`{"auths":{"registry.d8-system.svc:5001":{"auth":"dXNlcm5hbWU6cGFzc3dvcmQ="}}}`)))
			f.RunHook()
		})

		It("describes the key with the store's account and authority", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("global.modulesImages.registry.base").String()).
				To(Equal("registry.d8-system.svc:5001/system/deckhouse"))
			Expect(f.ValuesGet("global.modulesImages.registry.CA").String()).To(Equal("STORE-CA"))

			raw, err := base64.StdEncoding.DecodeString(f.ValuesGet("global.modulesImages.registry.dockercfg").String())
			Expect(err).ShouldNot(HaveOccurred())
			Expect(string(raw)).To(MatchJSON(`{"auths":{"registry.d8-system.svc:5001":{"auth":"dXNlcm5hbWU6cGFzc3dvcmQ="}}}`))
		})
	})

	// An account for another host would leave the platform's secret without the key's host, which the
	// admission webhook and dhctl look the registry up by.
	Context("The published in-cluster access names another host", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(stateDeckhouseRegistrySecret + statePublishedImageAddress +
				inClusterAccessState(`{"auths":{"registry.example.com":{"auth":"dXNlcm5hbWU6cGFzc3dvcmQ="}}}`)))
			f.RunHook()
		})

		It("describes the key without an account", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("global.modulesImages.registry.CA").String()).To(BeEmpty())

			raw, err := base64.StdEncoding.DecodeString(f.ValuesGet("global.modulesImages.registry.dockercfg").String())
			Expect(err).ShouldNot(HaveOccurred())
			Expect(string(raw)).To(MatchJSON(`{"auths":{"registry.d8-system.svc:5001":{}}}`))
		})
	})

	// The access describes the key only: without an image address the cluster is not on the key.
	Context("The in-cluster access is published without an image address", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(stateDeckhouseRegistrySecret +
				inClusterAccessState(`{"auths":{"registry.d8-system.svc:5001":{"auth":"dXNlcm5hbWU6cGFzc3dvcmQ="}}}`)))
			f.RunHook()
		})

		It("keeps the registry the cluster was installed with", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("global.modulesImages.registry.base").String()).To(Equal("registry.test.com/deckhouse"))
			Expect(f.ValuesGet("global.modulesImages.registry.CA").String()).To(Equal("CACACA"))
		})
	})

	// Absent is the normal case, and the one every cluster upgrading into this must land
	// in: the module not managing the pull path, the module still on its previous
	// implementation, and node agents that have not applied their layout yet all leave it
	// unpublished, and nothing about how the cluster pulls changes.
	Context("Nothing has been published", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(stateDeckhouseRegistrySecret))
			f.RunHook()
		})

		It("renders image references from the registry the cluster was installed with", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("global.modulesImages.registry.base").String()).To(Equal("registry.test.com/deckhouse"))
		})
	})

	// The resource wins over the secret, and this is the whole point of reading it.
	//
	// The secret is written at bootstrap and afterwards only out of these very values, so on a cluster
	// whose registry has moved it names where the registry used to be, with that registry's account.
	Context("The registry module has a resolved configuration and the secret is stale", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(stateDeckhouseRegistrySecret + "\n---\n" + stateRegistryConfigResource))
			f.RunHook()
		})

		It("takes the registry from the resource, not from the secret", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("global.modulesImages.registry.address").String()).To(Equal("dev-registry.deckhouse.io"))
			Expect(f.ValuesGet("global.modulesImages.registry.path").String()).To(Equal("/sys/deckhouse-oss"))
			Expect(f.ValuesGet("global.modulesImages.registry.scheme").String()).To(Equal("https"))
			Expect(f.ValuesGet("global.modulesImages.registry.base").String()).To(Equal("dev-registry.deckhouse.io/sys/deckhouse-oss"))

			// And the credentials travel with it, keyed on the host that will be asked for.
			raw, err := base64.StdEncoding.DecodeString(f.ValuesGet("global.modulesImages.registry.dockercfg").String())
			Expect(err).ShouldNot(HaveOccurred())
			Expect(string(raw)).To(ContainSubstring("dev-registry.deckhouse.io"))
		})
	})

	// An upgrade from 1.77 with the registry module in Direct: the secret names the in-cluster address,
	// the module already renders its resolved configuration, and the node agents have not applied
	// their layout yet. The nodes reach only the in-cluster address, so the static control-plane pods
	// must keep naming it; the upstream from the resource is a host they have no account for.
	Context("The secret names the in-cluster address and nothing has been published", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(stateLegacyInClusterSecret + "\n---\n" + stateRegistryConfigResource))
			f.RunHook()
		})

		It("keeps the in-cluster address from the secret, not the upstream from the resource", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("global.modulesImages.registry.base").String()).
				To(Equal("registry.d8-system.svc:5001/system/deckhouse"))
			Expect(f.ValuesGet("global.modulesImages.registry.address").String()).To(Equal("registry.d8-system.svc:5001"))
			Expect(f.ValuesGet("global.modulesImages.registry.path").String()).To(Equal("/system/deckhouse"))
			Expect(f.ValuesGet("global.modulesImages.registry.dockercfg").String()).To(Equal("eHl6Cg=="))
		})
	})

	// And without the secret at all, which is the case that used to deadlock a cluster: this hook runs
	// at Operator-Startup, so refusing to run stopped the main queue before ConvergeModules — the very
	// thing that would have removed the condition, leaving no way out but recreating the secret by
	// hand.
	Context("Only the resolved configuration exists", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(stateRegistryConfigResource))
			f.RunHook()
		})

		It("runs, and the values describe the registry the resource names", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("global.modulesImages.registry.address").String()).To(Equal("dev-registry.deckhouse.io"))
			Expect(f.ValuesGet("global.modulesImages.registry.base").String()).To(Equal("dev-registry.deckhouse.io/sys/deckhouse-oss"))
		})
	})

	// The registry module holds Harbor: dev-registry is configured but did not pass its probe, so every
	// node pulls from Harbor with the robot's credentials, and the node agent authenticates to nothing
	// else. Described by the configuration, the cluster would render every image onto dev-registry,
	// which the agents pass through without credentials.
	Context("the registry module holds an upstream other than the configured one", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(stateDeckhouseRegistrySecret +
				heldRegistryConfigState(`
    upstream:
      scheme: HTTPS
      host: dev-registry.deckhouse.io
      path: /sys/deckhouse-oss
      auth:
        username: license-token
        password: dh-test-secret-0123456789abcdef`, (&registryv1alpha1.Auth{Auth: harborRobot}).AuthDigest()) +
				resolvedAuthState(harborRobot)))
			f.RunHook()
		})

		It("describes the upstream in effect, with its credentials and authority", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("global.modulesImages.registry.address").String()).To(Equal("harbor.example.com"))
			Expect(f.ValuesGet("global.modulesImages.registry.path").String()).To(Equal("/deckhouse/sys/deckhouse-oss"))
			Expect(f.ValuesGet("global.modulesImages.registry.base").String()).To(Equal("harbor.example.com/deckhouse/sys/deckhouse-oss"))
			Expect(f.ValuesGet("global.modulesImages.registry.scheme").String()).To(Equal("https"))
			Expect(f.ValuesGet("global.modulesImages.registry.CA").String()).To(Equal("HARBOR-CA"))

			raw, err := base64.StdEncoding.DecodeString(f.ValuesGet("global.modulesImages.registry.dockercfg").String())
			Expect(err).ShouldNot(HaveOccurred())
			Expect(gjson.GetBytes(raw, `auths.harbor\.example\.com.auth`).String()).To(Equal(harborRobot),
				"keyed by the host the references name, with the credentials the nodes use: %s", raw)
		})
	})

	// Air-gap asked for while the controller still holds the upstream being removed: that upstream is
	// not where the user is sending the cluster, so there is nothing to describe it by.
	Context("the registry module is asked for air-gap and still holds the upstream", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(stateDeckhouseRegistrySecret +
				heldRegistryConfigState("", (&registryv1alpha1.Auth{Auth: harborRobot}).AuthDigest()) +
				resolvedAuthState(harborRobot)))
			f.RunHook()
		})

		It("keeps the registry the secret describes", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("global.modulesImages.registry.base").String()).To(Equal("registry.test.com/deckhouse"))
		})
	})

	// While the registry module leaves the pull path, its drain decides the registry and writes it into
	// `deckhouse-registry`, so that secret describes the cluster: not the configuration, which names an
	// upstream the drain may not have left for yet.
	Context("the registry module is leaving the pull path", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(stateDeckhouseRegistrySecret +
				"\n---\n" + stateRegistryConfigResource + drainMarkerState()))
			f.RunHook()
		})

		It("keeps the registry the secret describes", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("global.modulesImages.registry.base").String()).To(Equal("registry.test.com/deckhouse"))
			Expect(f.ValuesGet("global.modulesImages.registry.CA").String()).To(Equal("CACACA"))
			Expect(f.ValuesGet("global.modulesImages.registry.dockercfg").String()).To(Equal("eHl6Cg=="))
		})
	})

	// The drain waits for the configured upstream to pass the module's check, while the controller holds
	// Harbor. The secret still names the in-cluster address the module keeps serving, and that is what
	// describes the cluster: not Harbor, which the drain does not leave for. The check for the in-cluster
	// address of the previous implementation answers first here, with the same secret.
	Context("the registry module is leaving the pull path and its drain waits for the upstream", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(inClusterRegistrySecretState +
				heldRegistryConfigState(`
    upstream:
      scheme: HTTPS
      host: dev-registry.deckhouse.io
      path: /sys/deckhouse-oss
      auth:
        username: license-token
        password: dh-test-secret-0123456789abcdef`, (&registryv1alpha1.Auth{Auth: harborRobot}).AuthDigest()) +
				resolvedAuthState(harborRobot) + drainMarkerState()))
			f.RunHook()
		})

		It("describes the in-cluster registry the secret names", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("global.modulesImages.registry.base").String()).
				To(Equal("registry.d8-system.svc:5001/system/deckhouse"))
			Expect(f.ValuesGet("global.modulesImages.registry.address").String()).To(Equal("registry.d8-system.svc:5001"))

			raw, err := base64.StdEncoding.DecodeString(f.ValuesGet("global.modulesImages.registry.dockercfg").String())
			Expect(err).ShouldNot(HaveOccurred())
			Expect(string(raw)).To(MatchJSON(`{"auths":{"registry.d8-system.svc:5001":{}}}`))
		})
	})

	// The same wait with the secret naming a registry of its own, so the drain marker rather than the
	// check above answers: outside a drain the held upstream would describe the cluster.
	Context("the registry module is leaving the pull path while the controller holds another upstream", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(stateDeckhouseRegistrySecret +
				heldRegistryConfigState(`
    upstream:
      scheme: HTTPS
      host: dev-registry.deckhouse.io
      path: /sys/deckhouse-oss
      auth:
        username: license-token
        password: dh-test-secret-0123456789abcdef`, (&registryv1alpha1.Auth{Auth: harborRobot}).AuthDigest()) +
				resolvedAuthState(harborRobot) + drainMarkerState()))
			f.RunHook()
		})

		It("keeps the registry the secret describes, not the held one", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("global.modulesImages.registry.base").String()).To(Equal("registry.test.com/deckhouse"))
			Expect(f.ValuesGet("global.modulesImages.registry.dockercfg").String()).To(Equal("eHl6Cg=="))
		})
	})

	// A drain secret as earlier builds wrote it: the configuration with its credentials in the record,
	// and a destination beside it. Only that the secret is there is read; the destination is not taken.
	Context("the registry module is leaving the pull path with a drain record of an earlier build", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(stateDeckhouseRegistrySecret +
				"\n---\n" + stateRegistryConfigResource + resolvedAuthState(harborRobot) +
				earlierDrainRecordState(map[string]string{
					"address":           "harbor.example.com",
					"path":              "/deckhouse/sys/deckhouse-oss",
					"scheme":            "https",
					"ca":                "HARBOR-CA",
					".dockerconfigjson": `{"auths":{"harbor.example.com":{"auth":"` + harborRobot + `"}}}`,
				})))
			f.RunHook()
		})

		It("keeps the registry the secret describes", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("global.modulesImages.registry.base").String()).To(Equal("registry.test.com/deckhouse"))
			Expect(f.ValuesGet("global.modulesImages.registry.CA").String()).To(Equal("CACACA"))
		})
	})

	// The registry module was disabled mid-drain: the release took its configuration away, and its hooks
	// stopped before they removed the marker. The marker is no reason to treat the cluster differently.
	Context("a drain marker outlived the registry module", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(stateDeckhouseRegistrySecret +
				earlierDrainRecordState(map[string]string{
					"address":           "harbor.example.com",
					"path":              "/deckhouse/sys/deckhouse-oss",
					"scheme":            "https",
					".dockerconfigjson": `{"auths":{"harbor.example.com":{"auth":"` + harborRobot + `"}}}`,
				})))
			f.RunHook()
		})

		It("keeps the registry the secret describes", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("global.modulesImages.registry.base").String()).To(Equal("registry.test.com/deckhouse"))
		})
	})

	// An air-gapped cluster leaving the pull path has nowhere to go.
	Context("the registry module is leaving the pull path with nowhere to go", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(stateDeckhouseRegistrySecret + `
---
apiVersion: deckhouse.io/v1alpha1
kind: RegistryConfig
metadata:
  name: registry
spec:
  mode: Managed
  storage:
    cache: true
` + drainMarkerState()))
			f.RunHook()
		})

		It("keeps the registry the secret describes", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("global.modulesImages.registry.base").String()).To(Equal("registry.test.com/deckhouse"))
		})
	})

	// Old destination keys in the drain secret, and the configuration with its credentials in its record,
	// never reach the snapshot: the filter keeps the name alone.
	Context("the drain marker's filter", func() {
		It("keeps the name and nothing else", func() {
			obj := &unstructured.Unstructured{Object: map[string]interface{}{
				"apiVersion": "v1",
				"kind":       "Secret",
				"metadata":   map[string]interface{}{"name": "registry-drain", "namespace": "d8-system"},
				"data": map[string]interface{}{
					"record":            base64.StdEncoding.EncodeToString([]byte(earlierDrainRecord)),
					".dockerconfigjson": base64.StdEncoding.EncodeToString([]byte(`{"auths":{"harbor.example.com":{"auth":"` + harborRobot + `"}}}`)),
				},
			}}

			got, err := applyDrainMarkerFilter(obj)
			Expect(err).ShouldNot(HaveOccurred())
			Expect(got).To(Equal("registry-drain"))
		})
	})

	// The published address still answers first: a drain withdraws it on its first pass, and until the
	// release has removed it, references keep naming the in-cluster registry the module still serves.
	Context("the image address is still published while the drain starts", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(stateDeckhouseRegistrySecret + statePublishedImageAddress +
				drainMarkerState()))
			f.RunHook()
		})

		It("describes the in-cluster registry", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("global.modulesImages.registry.base").String()).
				To(Equal("registry.d8-system.svc:5001/system/deckhouse"))
		})
	})

	// The in-cluster address in the secret is also what the previous implementation writes, and that
	// check comes first: a cluster migrating from it pulls through that implementation's proxy, and the
	// upstream is a host its nodes have no account for. A drain keeps the secret on that address until
	// the configured upstream is accepted and every node pulls from it, so both read the secret, and a
	// destination an earlier build wrote beside its record is taken by neither.
	Context("a drain record while the secret still names the in-cluster address", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(stateLegacyInClusterSecret +
				"\n---\n" + stateRegistryConfigResource +
				earlierDrainRecordState(map[string]string{
					"address":           "10.12.6.90",
					"path":              "/dh-dev-registry/sys/deckhouse-oss",
					"scheme":            "https",
					".dockerconfigjson": `{"auths":{"10.12.6.90":{"auth":"` + harborRobot + `"}}}`,
				})))
			f.RunHook()
		})

		It("keeps the in-cluster address from the secret", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("global.modulesImages.registry.base").String()).
				To(Equal("registry.d8-system.svc:5001/system/deckhouse"))
			Expect(f.ValuesGet("global.modulesImages.registry.dockercfg").String()).To(Equal("eHl6Cg=="))
		})
	})

	Context("Secret without Address is created", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(stateDeckhouseRegistrySecretWithoutAddress))
			f.RunHook()
		})

		It("Should fail", func() {
			Expect(f).NotTo(ExecuteSuccessfully())
			Expect(f.GoHookError).To(MatchError("address field not found in 'deckhouse-registry' secret"))
		})
	})

	Context("Secret without Dockerconfigjson is created", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(stateDeckhouseRegistrySecretWithoutDockerconfigjson))
			f.RunHook()
		})

		It("Should fail", func() {
			Expect(f).NotTo(ExecuteSuccessfully())
			Expect(f.GoHookError).To(MatchError("docker config not found in 'deckhouse-registry' secret"))
		})
	})

})

// harborRobot is base64("username:password"): the credentials of the held upstream in the encoded form
// the registry controller keeps them in.
const harborRobot = "dXNlcm5hbWU6cGFzc3dvcmQ="

// heldRegistryConfigState is the registry module's RegistryConfig with `primary` as configured, and the
// controller holding Harbor after a failed probe of it.
func heldRegistryConfigState(primary, digest string) string {
	if primary != "" {
		primary = "\n  primary:" + primary
	}
	return fmt.Sprintf(`
---
apiVersion: deckhouse.io/v1alpha1
kind: RegistryConfig
metadata:
  name: registry
  generation: 2
spec:
  mode: Managed%s
  storage:
    cache: true
status:
  effectiveUpstream:
    scheme: HTTPS
    host: harbor.example.com
    path: /deckhouse/sys/deckhouse-oss
    ca: HARBOR-CA
  effectiveUpstreamAuthDigest: %q
  conditions:
  - type: UpstreamValid
    status: "False"
    reason: ProbeFailed
    message: the configured upstream refused the credentials
    observedGeneration: 2
    lastTransitionTime: "2026-11-30T10:00:00Z"
`, primary, digest)
}

// resolvedAuthState is the registry controller's auth Secret, with the cache's credentials beside the
// upstream's, encoded here so that only values from the list of test values are written down.
func resolvedAuthState(upstream string) string {
	return fmt.Sprintf(`
---
apiVersion: v1
kind: Secret
metadata:
  name: registry-resolved-auth
  namespace: d8-system
data:
  upstream: %s
  storage: dGVzdC12YWx1ZQ==
`, base64.StdEncoding.EncodeToString([]byte(upstream)))
}

// drainMarkerState is the registry module's drain secret: a record of counters only.
func drainMarkerState() string {
	return drainSecretState(`{"startedAt":"2026-12-02T10:00:00Z","zeroScans":1}`, nil)
}

// earlierDrainRecord is a drain record as earlier builds wrote it, the configuration with its
// credentials in it.
const earlierDrainRecord = `{"config":{"mode":"Managed","primary":{"upstream":{"host":"dev-registry.deckhouse.io",` +
	`"auth":{"username":"license-token","password":"dh-test-secret-0123456789abcdef"}}}},` +
	`"pinned":true,"startedAt":"2026-12-02T10:00:00Z","zeroScans":1}`

// earlierDrainRecordState is the drain secret of an earlier build, with the destination it wrote beside
// the record in the shape of `deckhouse-registry`.
func earlierDrainRecordState(destination map[string]string) string {
	return drainSecretState(earlierDrainRecord, destination)
}

func drainSecretState(record string, beside map[string]string) string {
	var data strings.Builder
	data.WriteString("  record: " + base64.StdEncoding.EncodeToString([]byte(record)) + "\n")
	for key, value := range beside {
		fmt.Fprintf(&data, "  %s: %s\n", key, base64.StdEncoding.EncodeToString([]byte(value)))
	}
	return `
---
apiVersion: v1
kind: Secret
metadata:
  name: registry-drain
  namespace: d8-system
data:
` + data.String()
}

// inClusterRegistrySecretState is `deckhouse-registry` as the deckhouse module renders it while the
// cluster is described as the in-cluster registry.
var inClusterRegistrySecretState = fmt.Sprintf(`
---
apiVersion: v1
kind: Secret
metadata:
  name: deckhouse-registry
  namespace: d8-system
type: kubernetes.io/dockerconfigjson
data:
  .dockerconfigjson: %s
  address: %s
  path: %s
  scheme: %s
`,
	base64.StdEncoding.EncodeToString([]byte(`{"auths":{"registry.d8-system.svc:5001":{}}}`)),
	base64.StdEncoding.EncodeToString([]byte("registry.d8-system.svc:5001")),
	base64.StdEncoding.EncodeToString([]byte("/system/deckhouse")),
	base64.StdEncoding.EncodeToString([]byte("https")))

// inClusterAccessState is the registry module's in-cluster access Secret for a docker config, encoded
// here so that only its account, from the list of test values, is written down.
func inClusterAccessState(dockerConfig string) string {
	return fmt.Sprintf(`
---
apiVersion: v1
kind: Secret
metadata:
  name: registry-incluster-access
  namespace: d8-system
data:
  dockercfg: %s
  ca: %s
`, base64.StdEncoding.EncodeToString([]byte(dockerConfig)), base64.StdEncoding.EncodeToString([]byte("STORE-CA")))
}
