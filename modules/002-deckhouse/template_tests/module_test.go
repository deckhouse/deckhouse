/*
Copyright 2021 Flant JSC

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

package template_tests

import (
	"encoding/base64"
	"testing"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	"github.com/deckhouse/deckhouse/go_lib/k8sversions"
	constant "github.com/deckhouse/deckhouse/go_lib/registry/const"
	. "github.com/deckhouse/deckhouse/testing/helm"
	testlib "github.com/deckhouse/deckhouse/testing/library"
)

func Test(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "")
}

var (
	globalValues = `
deckhouseVersion: test
enabledModules: ["vertical-pod-autoscaler", "prometheus", "operator-prometheus"]
clusterConfiguration:
  apiVersion: deckhouse.io/v1
  kind: ClusterConfiguration
  clusterDomain: cluster.local
  clusterType: Static
  kubernetesVersion: "Automatic"
  podSubnetCIDR: 10.111.0.0/16
  podSubnetNodeCIDRPrefix: "24"
  serviceSubnetCIDR: 10.222.0.0/16
discovery:
  clusterMasterCount: 3
  prometheusScrapeInterval: 30
  kubernetesVersion: "` + k8sversions.Default().Full + `"
  d8SpecificNodeCountByRole:
    system: 1
modules:
  placement: {}
`

	globalValues2 = `
deckhouseVersion: test
enabledModules: ["vertical-pod-autoscaler", "prometheus", "operator-prometheus", "control-plane-manager"]
clusterConfiguration:
  apiVersion: deckhouse.io/v1
  kind: ClusterConfiguration
  clusterDomain: cluster.local
  clusterType: Static
  kubernetesVersion: "Automatic"
  podSubnetCIDR: 10.111.0.0/16
  podSubnetNodeCIDRPrefix: "24"
  serviceSubnetCIDR: 10.222.0.0/16
discovery:
  clusterMasterCount: 3
  prometheusScrapeInterval: 30
  kubernetesVersion: "` + k8sversions.Default().Full + `"
  d8SpecificNodeCountByRole:
    system: 1
modules:
  placement: {}
`
)

const (
	clusterIsBootstrapped = `
clusterIsBootstrapped: true
`

	moduleValuesForMasterNode = `
bundle: Default
logLevel: Info
internal:
  namespaces:
    - test
  webhookHandlerCert:
    crt: a
    key: b
    ca: c
  admissionWebhookCert:
    crt: a
    key: b
    ca: c
  rbacProxyTLS:
    crt: dh-test-secret-0123456789abcdef
    key: dh-test-secret-0123456789abcdef0
    ca: dh-test-secret-012345678
  currentReleaseImageName: test
registry:
  mode: Unmanaged
`

	moduleValuesForDeckhouseNode = `
bundle: Default
logLevel: Info
nodeSelector:
  node-role.kubernetes.io/deckhouse: ""
tolerations:
- key: testkey
  operator: Exists
internal:
  namespaces:
    - test
  webhookHandlerCert:
    crt: a
    key: b
    ca: c
  admissionWebhookCert:
    crt: a
    key: b
    ca: c
  rbacProxyTLS:
    crt: dh-test-secret-0123456789abcdef
    key: dh-test-secret-0123456789abcdef0
    ca: dh-test-secret-012345678
  currentReleaseImageName: test
registry:
  mode: Unmanaged
`
)

var _ = Describe("Module :: deckhouse :: helm template ::", func() {
	f := SetupHelmConfig(`{deckhouse: {internal: {currentReleaseImageName: test }}}`)

	Context("Cluster with deckhouse on master node", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("deckhouse", moduleValuesForMasterNode)
			f.HelmRender()
		})

		nsName := "d8-system"
		chartName := "deckhouse"

		It("Everything must render properly", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			sa := f.KubernetesResource("ServiceAccount", nsName, chartName)
			dp := f.KubernetesResource("Deployment", nsName, chartName)
			Expect(sa.Exists()).To(BeTrue())
			Expect(dp.Exists()).To(BeTrue())
			Expect(dp.Field("spec.template.spec.nodeSelector").String()).To(MatchYAML(`node-role.kubernetes.io/control-plane: ""`))
			Expect(dp.Field("spec.template.spec.tolerations").String()).To(MatchYAML(`
  - operator: Exists
`))
		})

		It("passes the pod IP independently of the listen address", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			dp := f.KubernetesResource("Deployment", nsName, chartName)
			podIP := dp.Field("spec.template.spec.containers.#(name==deckhouse).env.#(name==DECKHOUSE_POD_IP)")
			Expect(podIP.Get("valueFrom.fieldRef.fieldPath").String()).To(Equal("status.podIP"))
			Expect(podIP.Get("value").Exists()).To(BeFalse())
		})

		// The packages proxy reads how to reach the in-cluster store from the client secret, which
		// holds the authority and the read account and nothing else. registry-storage-access is the
		// storage pod's own and also carries the account the replicas write and delete with; a proxy
		// allowed to read it could replace every platform image.
		It("lets the packages proxy read the storage's client secret, not the storage pod's own", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			role := f.KubernetesResource("Role", nsName, "registry-packages-proxy")
			Expect(role.Exists()).To(BeTrue())

			var names []string
			for _, rule := range role.Field("rules").Array() {
				if rule.Get(`resources.#(=="secrets")`).String() != "secrets" {
					continue
				}
				for _, name := range rule.Get("resourceNames").Array() {
					names = append(names, name.String())
				}
			}
			Expect(names).To(ContainElement("deckhouse-registry"), "the rule the test reads is the secrets one")
			Expect(names).To(ContainElement("registry-storage-client"))
			Expect(names).NotTo(ContainElement("registry-storage-access"))
		})

		It("Should configure Pod Security for d8-monitoring namespace", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			namespace := f.KubernetesGlobalResource("Namespace", "d8-monitoring")
			Expect(namespace.Exists()).To(BeTrue())
			Expect(namespace.Field(`metadata.labels.pod-security\.kubernetes\.io/enforce`).String()).To(Equal("privileged"))
			Expect(namespace.Field(`metadata.labels.pod-security\.kubernetes\.io/enforce-version`).String()).To(Equal("latest"))
		})
	})

	// The Module webhook follows the Module stack: Module v2 keeps the user-facing spec in v1beta1 only.
	Context("The Module admission webhook", func() {
		modulesWebhook := func() string {
			vwc := f.KubernetesGlobalResource("ValidatingWebhookConfiguration", "deckhouse-webhook")
			Expect(vwc.Exists()).To(BeTrue())

			return vwc.Field(`webhooks.#(name=="modules.deckhouse-webhook.deckhouse.io")`).String()
		}

		moduleConfigsWebhook := func() testlib.KubeResult {
			vwc := f.KubernetesGlobalResource("ValidatingWebhookConfiguration", "deckhouse-webhook")
			Expect(vwc.Exists()).To(BeTrue())

			return vwc.Field(`webhooks.#(name=="module-configs.deckhouse-webhook.deckhouse.io")`)
		}

		render := func(enableModuleV2 bool) {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSet("global.clusterIsBootstrapped", true)
			f.ValuesSetFromYaml("deckhouse", moduleValuesForMasterNode)
			f.ValuesSet("global.moduleV2Enabled", enableModuleV2)
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())
		}

		It("validates v1alpha1 Modules without Module v2", func() {
			render(false)

			Expect(modulesWebhook()).To(MatchJSON(modulesWebhookJSON("v1alpha1")))
		})

		It("validates v1beta1 Modules with Module v2", func() {
			render(true)

			Expect(modulesWebhook()).To(MatchJSON(modulesWebhookJSON("v1beta1")))
		})

		It("validates ModuleConfigs without Module v2", func() {
			render(false)

			Expect(moduleConfigsWebhook().Exists()).To(BeTrue())
			Expect(moduleConfigsWebhook().Get("matchConditions").Exists()).To(BeFalse())
		})

		It("keeps users off migrated ModuleConfigs with Module v2, Deckhouse excluded before any call", func() {
			render(true)

			webhook := moduleConfigsWebhook()
			Expect(webhook.Exists()).To(BeTrue())
			Expect(webhook.Get("failurePolicy").String()).To(Equal("Fail"))
			Expect(webhook.Get("matchConditions").String()).To(MatchJSON(`[{"name": "exclude-deckhouse", "expression": "request.userInfo.username != \"system:serviceaccount:d8-system:deckhouse\""}]`))
		})
	})

	// The Module v2 runtime has no task queues, so the main dashboard is swapped for its own.
	Context("The main Grafana dashboard", func() {
		definition := func(name string) string {
			dashboard := f.KubernetesGlobalResource("GrafanaDashboardDefinition", name)
			Expect(dashboard.Exists()).To(BeTrue())

			return dashboard.Field("spec.definition").String()
		}

		render := func(enableModuleV2 bool) {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSet("global.clusterIsBootstrapped", true)
			f.ValuesSetFromYaml("deckhouse", moduleValuesForMasterNode)
			f.ValuesSet("global.moduleV2Enabled", enableModuleV2)
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())
		}

		It("shows the task queues without Module v2", func() {
			render(false)

			main := definition("d8-deckhouse-main-deckhouse")
			Expect(main).To(ContainSubstring("deckhouse_tasks_queue_length"))
			Expect(main).ToNot(ContainSubstring("deckhouse_hooklane_state"))
		})

		It("shows the hook lanes with Module v2", func() {
			render(true)

			main := definition("d8-deckhouse-main-deckhouse")
			Expect(main).To(ContainSubstring("deckhouse_hooklane_state"))
			Expect(main).ToNot(ContainSubstring("deckhouse_tasks_queue_length"))
		})

		It("keeps the other dashboards of the module with Module v2", func() {
			render(true)

			Expect(f.KubernetesGlobalResource("GrafanaDashboardDefinition", "d8-deckhouse-kubernetes-cluster-webhook-handler").Exists()).To(BeTrue())
		})
	})

	// The previous implementation's registry contour is gone: nothing writes `deckhouse.registry.*`
	// on a cluster the registry module runs, which from this release is every cluster, so a
	// `registry-config` rendered from it would name the registry the cluster was installed or
	// migrated FROM. dhctl still reads the secret from older clusters and falls back without it.
	It("does not render the legacy registry contour", func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("deckhouse", moduleValuesForMasterNode)
		f.HelmRender()

		Expect(f.RenderError).ShouldNot(HaveOccurred())
		Expect(f.KubernetesResource("Secret", "d8-system", "registry-config").Exists()).To(BeFalse())
	})

	// What the Deckhouse controller fetches over HTTP must name something its own client can
	// dial, which is not the address image references point at.
	//
	// `base` is where image references point, and those are resolved by the container runtime,
	// which the registry module hands a drop-in redirecting any registry to its node agent —
	// so `base` may name a service nothing ever dials. A process has no such redirection.
	// Reading `base` here worked only for as long as the two were always the same value, and
	// taking them apart is what lets the pull path move without the release check and the
	// module source moving with it.
	//
	// The fixture gives them different values on purpose, so this is observable at all.
	Context("What the controller fetches itself", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues+clusterIsBootstrapped)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("deckhouse", moduleValuesForMasterNode)
			f.HelmRender()
		})

		It("names what that client can dial, not the address images render from", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			dialable := "registry.deckhouse.io/deckhouse/fe"
			renderedFrom := "registry.example.com"

			secret := f.KubernetesResource("Secret", "d8-system", "deckhouse-registry")
			Expect(secret.Exists()).To(BeTrue())

			// What an out-of-cluster caller reads is composed from `address` and `path`, never
			// from `base` — the fixture gives them different values so that a template reading
			// the wrong one shows up here.
			outside, err := base64.StdEncoding.DecodeString(secret.Field("data.imagesRegistry").String())
			Expect(err).ShouldNot(HaveOccurred())
			Expect(string(outside)).To(Equal(dialable))
			Expect(string(outside)).ToNot(ContainSubstring(renderedFrom))

			// And what the controller in the cluster reads follows `base`, because that is
			// the address the registry module can move.
			inside, err := base64.StdEncoding.DecodeString(secret.Field("data.fetchRegistry").String())
			Expect(err).ShouldNot(HaveOccurred())
			Expect(string(inside)).To(Equal(renderedFrom))

			// The module source follows `base`, because the images of every module under it
			// are rendered from this repository as well as fetched from it.
			source := f.KubernetesGlobalResource("ModuleSource", "deckhouse")
			Expect(source.Exists()).To(BeTrue())
			Expect(source.Field("spec.registry.repo").String()).To(Equal(renderedFrom + "/modules"))
		})
	})

	// The pull path having been taken over by the registry module.
	//
	// This is the case the whole separation exists for: a registry change made through that
	// module reconfigures the node agents and writes no registry address anywhere, so a
	// controller that read an address out of this secret would keep fetching from the registry
	// the cluster was installed with — forever, and silently, because the old registry usually
	// still answers.
	Context("When the registry module manages the pull path", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues+clusterIsBootstrapped)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			// As the global hook sets it once the module has published its address.
			f.ValuesSet("global.modulesImages.registry.base", constant.HostWithPath)
			f.ValuesSetFromYaml("deckhouse", moduleValuesForMasterNode)
			f.HelmRender()
		})

		It("fetches through the node agent, while images render from the in-cluster address", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			secret := f.KubernetesResource("Secret", "d8-system", "deckhouse-registry")
			fetchRegistry, err := base64.StdEncoding.DecodeString(secret.Field("data.fetchRegistry").String())
			Expect(err).ShouldNot(HaveOccurred())
			Expect(string(fetchRegistry)).To(Equal(constant.HostWithPath))

			// The in-cluster address, not the loopback one the controller will dial. Nothing
			// that is recorded may name the loopback: it is node-local, and the translation
			// belongs to the one party that has to connect. See `utils.Dial`.
			Expect(string(fetchRegistry)).ToNot(ContainSubstring(constant.ProxyHost))

			// The authority is rendered even when there is none, so the one the installer wrote is
			// replaced rather than kept: the store has its own, and Helm leaves a key alone that it
			// never set.
			Expect(secret.Field("data").Map()).To(HaveKey("ca"))
			Expect(secret.Field("data").Map()).To(HaveKey("path"), "a path the installer wrote has to be Helm's to clear as well")

			// And the field that names the registry as seen from OUTSIDE the cluster keeps
			// doing that, whatever the module does to the pull path.
			//
			// dhctl reads it from wherever it is run and refuses to touch a cluster unless
			// the docker config carries credentials for the host it names. Pointed at the
			// loopback address it made the cluster unmanageable: `dhctl destroy` stopped at
			// "docker config doesn't contain 127.0.0.1:5001/system/deckhouse registry
			// credentials" before doing anything at all, and there is no address inside the
			// cluster that an out-of-cluster caller could use instead.
			imagesRegistry, err := base64.StdEncoding.DecodeString(secret.Field("data.imagesRegistry").String())
			Expect(err).ShouldNot(HaveOccurred())
			Expect(string(imagesRegistry)).To(Equal("registry.deckhouse.io/deckhouse/fe"))
			Expect(string(imagesRegistry)).ToNot(ContainSubstring(constant.ProxyHost))

			// The module source names the in-cluster address as well, and that matters more
			// here than anywhere else: this repository is not only fetched, it is what the
			// images of every module under it are rendered from. Naming the loopback address
			// put it into pod specs, where those pods ran only on content their nodes already
			// held — the agent answers 502 to a request naming itself as its own registry.
			source := f.KubernetesGlobalResource("ModuleSource", "deckhouse")
			Expect(source.Field("spec.registry.repo").String()).
				To(Equal(constant.HostWithPath + "/modules"))
			Expect(source.Field("spec.registry.repo").String()).ToNot(ContainSubstring(constant.ProxyHost))

			// And the images themselves keep naming the in-cluster address, which is the one
			// thing that must not become the loopback one: it is written into every pod spec
			// in the cluster, and a pod is not tied to the node whose agent answered for it.
			deployment := f.KubernetesResource("Deployment", "d8-system", "deckhouse")
			Expect(deployment.Field("spec.template.spec.containers.0.image").String()).
				ToNot(ContainSubstring(constant.ProxyHost))
		})

		It("renders an empty path for a registry serving from its root, clearing the one it replaces", func() {
			f.ValuesSet("global.modulesImages.registry.path", "")
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			secret := f.KubernetesResource("Secret", "d8-system", "deckhouse-registry")
			Expect(secret.Field("data").Map()).To(HaveKey("path"))
			Expect(secret.Field("data.path").String()).To(BeEmpty())
		})

		// Without this the move is rendered and never applied. The annotation exists because
		// changes to fields other than `.dockerconfigjson` are otherwise not noticed, and the
		// address the controller fetches from is exactly such a field.
		It("changes the checksum, so the move is actually applied", func() {
			checksum := func() string {
				return f.KubernetesResource("Secret", "d8-system", "deckhouse-registry").
					Field("metadata.annotations.checksum").String()
			}

			moved := checksum()
			Expect(moved).ToNot(BeEmpty())

			// The same cluster before the module took the pull path over: only the address
			// images render from differs between the two renders.
			f.ValuesSet("global.modulesImages.registry.base", "registry.deckhouse.io/deckhouse/fe")
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			Expect(moved).ToNot(Equal(checksum()))
		})

		It("mounts the authority the agent is verified with from the node", func() {
			deployment := f.KubernetesResource("Deployment", "d8-system", "deckhouse")

			var mounted string
			for _, mount := range deployment.Field("spec.template.spec.containers.0.volumeMounts").Array() {
				if mount.Get("name").String() == "registry-agent-pki" {
					mounted = mount.Get("mountPath").String()
					Expect(mount.Get("readOnly").Bool()).To(BeTrue())
				}
			}
			// The same path inside the pod as on the node, so that one constant describes
			// both sides. The controller opens it by that constant.
			Expect(mounted).To(Equal(constant.AgentPKIPath),
				"the controller reads the agent authority by an absolute path, so the mount "+
					"has to put it exactly there")

			var source string
			for _, volume := range deployment.Field("spec.template.spec.volumes").Array() {
				if volume.Get("name").String() == "registry-agent-pki" {
					source = volume.Get("hostPath.path").String()
					// Not `File` and not `Directory`: on a cluster where the module manages
					// nothing this path does not exist, and a host path that names a missing
					// file is created as a directory — which would then be in the way of the
					// material the node generates later.
					Expect(volume.Get("hostPath.type").String()).To(Equal("DirectoryOrCreate"))
				}
			}
			Expect(source).To(Equal(constant.AgentPKIPath))
		})
	})

	Context("Cluster with deckhouse on system node", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("deckhouse", moduleValuesForDeckhouseNode)
			f.HelmRender()
		})

		nsName := "d8-system"
		chartName := "deckhouse"

		It("Everything must render properly", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			sa := f.KubernetesResource("ServiceAccount", nsName, chartName)
			dp := f.KubernetesResource("Deployment", nsName, chartName)
			Expect(sa.Exists()).To(BeTrue())
			Expect(dp.Exists()).To(BeTrue())
			Expect(dp.Field("spec.template.spec.nodeSelector").String()).To(MatchYAML(`node-role.kubernetes.io/deckhouse: ""`))
			Expect(dp.Field("spec.template.spec.tolerations").String()).To(MatchYAML(`
- key: testkey
  operator: Exists
- key: node.deckhouse.io/bashible-uninitialized
  operator: Exists
  effect: NoSchedule
- key: node.deckhouse.io/uninitialized
  operator: Exists
  effect: NoSchedule
`))
		})
	})

	Context("Control-plane is managed by third-party team: use service by default", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("deckhouse", moduleValuesForDeckhouseNode)
			f.HelmRender()
		})

		nsName := "d8-system"
		chartName := "deckhouse"

		It("Everything must render properly", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			dp := f.KubernetesResource("Deployment", nsName, chartName)
			Expect(dp.Exists()).To(BeTrue())
			serviceHostValue := dp.Field("spec.template.spec.containers.0.env." +
				"#(name==\"KUBERNETES_SERVICE_HOST\").value",
			)
			Expect(serviceHostValue.Exists()).To(BeFalse())
			servicePort := dp.Field("spec.template.spec.containers.0.env." +
				"#(name==\"KUBERNETES_SERVICE_PORT\").value",
			)
			Expect(servicePort.Exists()).To(BeFalse())
		})
	})

	Context("Managed by Deckhouse: use API-proxy", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues2+clusterIsBootstrapped)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("deckhouse", moduleValuesForDeckhouseNode)
			f.HelmRender()
		})

		nsName := "d8-system"
		chartName := "deckhouse"

		It("Everything must render properly", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			dp := f.KubernetesResource("Deployment", nsName, chartName)
			Expect(dp.Exists()).To(BeTrue())
			serviceHostValue := dp.Field("spec.template.spec.containers.0.env." +
				"#(name==\"KUBERNETES_SERVICE_HOST\").value",
			).String()
			Expect(serviceHostValue).To(Equal("127.0.0.1"))
			servicePort := dp.Field("spec.template.spec.containers.0.env." +
				"#(name==\"KUBERNETES_SERVICE_PORT\").value",
			).String()
			Expect(servicePort).To(Equal("6445"))
		})
	})

	Context("Bootstrap phase: use direct connection", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues2)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("deckhouse", moduleValuesForDeckhouseNode)
			f.HelmRender()
		})

		nsName := "d8-system"
		chartName := "deckhouse"

		It("Everything must render properly", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			dp := f.KubernetesResource("Deployment", nsName, chartName)
			Expect(dp.Exists()).To(BeTrue())
			serviceHostValue := dp.Field("spec.template.spec.containers.0.env." +
				"#(name==\"KUBERNETES_SERVICE_HOST\")." +
				"valueFrom.fieldRef.fieldPath",
			).String()
			Expect(serviceHostValue).To(Equal("status.hostIP"))
			servicePort := dp.Field("spec.template.spec.containers.0.env." +
				"#(name==\"KUBERNETES_SERVICE_PORT\").value",
			).String()
			Expect(servicePort).To(Equal("6443"))
		})
	})

	Context("SecurityPolicyException for the deckhouse pod", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSetFromYaml("global.discovery.apiVersions", `["deckhouse.io/v1alpha1/SecurityPolicyException"]`)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("deckhouse", moduleValuesForMasterNode)
			f.HelmRender()
		})

		nsName := "d8-system"
		chartName := "deckhouse"

		It("Pod label must point to an existing exception", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			dp := f.KubernetesResource("Deployment", nsName, chartName)
			speName := dp.Field(`spec.template.metadata.labels.security\.deckhouse\.io/security-policy-exception`).String()
			Expect(speName).NotTo(BeEmpty())
			Expect(f.KubernetesResource("SecurityPolicyException", nsName, speName).Exists()).To(BeTrue())
		})

		It("Every container must drop capabilities, otherwise the exception cannot cover it", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			dp := f.KubernetesResource("Deployment", nsName, chartName)
			for _, path := range []string{"spec.template.spec.containers", "spec.template.spec.initContainers"} {
				for _, container := range dp.Field(path).Array() {
					Expect(container.Get("securityContext.capabilities.drop").Array()).
						NotTo(BeEmpty(), "container %s", container.Get("name").String())
				}
			}
		})

		// The exception matches a hostPath only when its `readOnly` equals the one on the mount
		// (`input_hostpath_allowed_exact` in lib.check_path), so an entry copied from a
		// neighbouring one with the wrong value reads as no entry at all — and the policy only
		// warns here, so nothing fails to tell us.
		It("Every hostPath volume must be listed in the exception, with the same readOnly", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			dp := f.KubernetesResource("Deployment", nsName, chartName)

			mountReadOnly := map[string]bool{}
			for _, path := range []string{"spec.template.spec.containers", "spec.template.spec.initContainers"} {
				for _, container := range dp.Field(path).Array() {
					for _, mount := range container.Get("volumeMounts").Array() {
						name := mount.Get("name").String()
						// A volume mounted writable anywhere is writable as far as the policy is
						// concerned, so the writable mount is the one that has to be excepted.
						if ro := mount.Get("readOnly").Bool(); !ro || !mountReadOnly[name] {
							mountReadOnly[name] = ro
						}
					}
				}
			}

			spe := f.KubernetesResource("SecurityPolicyException", nsName, chartName)
			allowed := map[string]bool{}
			for _, entry := range spe.Field("spec.volumes.hostPath.allowedValues").Array() {
				allowed[entry.Get("path").String()] = entry.Get("readOnly").Bool()
				Expect(entry.Get("metadata.description").String()).NotTo(BeEmpty(), entry.Get("path").String())
				Expect(entry.Get("metadata.descriptionRu").String()).NotTo(BeEmpty(), entry.Get("path").String())
			}

			for _, volume := range dp.Field("spec.template.spec.volumes").Array() {
				hostPath := volume.Get("hostPath.path")
				if !hostPath.Exists() {
					continue
				}
				name := volume.Get("name").String()
				Expect(allowed).To(HaveKeyWithValue(hostPath.String(), mountReadOnly[name]),
					"hostPath %s (volume %s) is mounted with readOnly=%v and the exception must say the same",
					hostPath.String(), name, mountReadOnly[name])
			}
		})

		It("Every container port must be listed in the exception, the pod runs in the host network", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			dp := f.KubernetesResource("Deployment", nsName, chartName)
			Expect(dp.Field("spec.template.spec.hostNetwork").Bool()).To(BeTrue())

			spe := f.KubernetesResource("SecurityPolicyException", nsName, chartName)
			allowedPorts := make(map[int64]bool)
			for _, port := range spe.Field("spec.network.hostPorts").Array() {
				allowedPorts[port.Get("port").Int()] = true
				Expect(port.Get("metadata.description").String()).NotTo(BeEmpty(), port.Get("port").String())
				Expect(port.Get("metadata.descriptionRu").String()).NotTo(BeEmpty(), port.Get("port").String())
			}
			for _, container := range dp.Field("spec.template.spec.containers").Array() {
				for _, port := range container.Get("ports").Array() {
					Expect(allowedPorts).To(HaveKey(port.Get("containerPort").Int()))
				}
			}
		})
	})

	// Both PodMonitors are guarded on two conditions at once: operator-prometheus being enabled,
	// and the PodMonitor kind actually existing in the cluster. The module is external now, so it
	// can appear in enabledModules before its CRDs are applied; rendering a PodMonitor then fails
	// the whole deckhouse release with "no matches for kind PodMonitor", and Helm installs a
	// release all-or-nothing, so one unguarded manifest is enough to wedge the module.
	Context("PodMonitors", func() {
		const podMonitorAPI = "monitoring.coreos.com/v1/PodMonitor"

		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("deckhouse", moduleValuesForMasterNode)
		})

		It("are rendered when operator-prometheus is enabled and the CRD is present", func() {
			f.HelmRender(WithAPIVersions(podMonitorAPI))

			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(f.KubernetesResource("PodMonitor", "d8-monitoring", "deckhouse").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("PodMonitor", "d8-monitoring", "webhook-handler").Exists()).To(BeTrue())
		})

		It("are skipped when the CRD is absent, even with operator-prometheus enabled", func() {
			f.HelmRender()

			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(f.KubernetesResource("PodMonitor", "d8-monitoring", "deckhouse").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("PodMonitor", "d8-monitoring", "webhook-handler").Exists()).To(BeFalse())
		})

		// This is the case that separates `and` from `or` in the guard: with `or` the two tests
		// above would still pass and this one would fail.
		It("are skipped when operator-prometheus is disabled, even with the CRD present", func() {
			f.ValuesSetFromYaml("global.enabledModules", `["vertical-pod-autoscaler", "prometheus"]`)
			f.HelmRender(WithAPIVersions(podMonitorAPI))

			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(f.KubernetesResource("PodMonitor", "d8-monitoring", "deckhouse").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("PodMonitor", "d8-monitoring", "webhook-handler").Exists()).To(BeFalse())
		})
	})

	Context("Security policy labels on the d8-monitoring namespace", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("deckhouse", moduleValuesForMasterNode)
			f.HelmRender()
		})

		It("Must be evaluated against the restricted standard in warn mode", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			ns := f.KubernetesGlobalResource("Namespace", "d8-monitoring")
			Expect(ns.Exists()).To(BeTrue())
			Expect(ns.Field(`metadata.labels.security\.deckhouse\.io/pod-policy`).String()).To(Equal("restricted"))
			Expect(ns.Field(`metadata.labels.security\.deckhouse\.io/pod-policy-action`).String()).To(Equal("warn"))
			Expect(ns.Field(`metadata.labels.security\.deckhouse\.io/enable-security-policy-check`).String()).To(Equal("true"))
		})

		It("Must keep the labels it already had", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			ns := f.KubernetesGlobalResource("Namespace", "d8-monitoring")
			Expect(ns.Field(`metadata.labels.prometheus\.deckhouse\.io/monitor-watcher-enabled`).String()).To(Equal("true"))
			Expect(ns.Field(`metadata.labels.prometheus\.deckhouse\.io/rules-watcher-enabled`).String()).To(Equal("true"))
			Expect(ns.Field(`metadata.labels.prometheus\.deckhouse\.io/scrape-configs-watcher-enabled`).String()).To(Equal("true"))
			Expect(ns.Field(`metadata.labels.extended-monitoring\.deckhouse\.io/enabled`).Exists()).To(BeTrue())
			Expect(ns.Field("metadata.labels.heritage").String()).To(Equal("deckhouse"))
		})
	})
})

// modulesWebhookJSON is the rendered Module webhook for the given API version: every user edit is
// checked, so it fails closed, and Deckhouse is excluded before any call.
func modulesWebhookJSON(version string) string {
	return `{
  "name": "modules.deckhouse-webhook.deckhouse.io",
  "rules": [{"apiGroups": ["deckhouse.io"], "apiVersions": ["` + version + `"], "resources": ["modules"], "operations": ["CREATE", "UPDATE", "DELETE"], "scope": "Cluster"}],
  "admissionReviewVersions": ["v1"],
  "matchPolicy": "Equivalent",
  "matchConditions": [{"name": "exclude-deckhouse", "expression": "request.userInfo.username != \"system:serviceaccount:d8-system:deckhouse\""}],
  "failurePolicy": "Fail",
  "sideEffects": "None",
  "clientConfig": {"caBundle": "Yw==", "service": {"name": "deckhouse", "namespace": "d8-system", "port": 4223, "path": "/validate/` + version + `/modules"}}
}`
}
