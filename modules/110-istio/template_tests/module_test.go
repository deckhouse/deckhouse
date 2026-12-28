/*
Copyright 2023 Flant JSC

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
	"fmt"
	"os"
	"path/filepath"
	"testing"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	"github.com/tidwall/gjson"
	"sigs.k8s.io/yaml"

	. "github.com/deckhouse/deckhouse/testing/helm"
)

func Test(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "")
}

const globalValues = `
clusterConfiguration:
  apiVersion: deckhouse.io/v1
  kind: ClusterConfiguration
  clusterType: Cloud
  kubernetesVersion: "Automatic"
  podSubnetCIDR: "10.111.0.0/16"
  podSubnetNodeCIDRPrefix: "24"
  serviceSubnetCIDR: "10.222.0.0/16"
  cloud:
    provider: OpenStack
highAvailability: true
enabledModules: ["operator-prometheus","cert-manager","vertical-pod-autoscaler","cni-cilium"]
modules:
  publicDomainTemplate: "%s.example.com"
  placement:
    customTolerationKeys:
      - "test-1"
      - "test-2/master"
  https:
    certManager:
      clusterIssuerName: letsencrypt
    mode: CertManager
discovery:
  d8SpecificNodeCountByRole:
    system: 3
  clusterDomain: my.domain
  clusterUUID: aa-bb-cc
`

const istioValues = `
    registry: {}
    internal:
      globalVersion: "1.25"
      versionMap:
        "1.29":
          revision: "v1x29"
          fullVersion: "1.29.6"
          imageSuffix: "V1x29x6"
          supportsAmbient: true
          supportsAmbientMulticluster: true
          supportsOperator: false
        "1.27":
          revision: "v1x27"
          fullVersion: "1.27.9"
          imageSuffix: "V1x27x9"
          supportsAmbient: true
          supportsAmbientMulticluster: false
          supportsOperator: false
        "1.25":
          revision: "v1x25"
          fullVersion: "1.25.2"
          imageSuffix: "V1x25x2"
          supportsAmbient: true
          supportsAmbientMulticluster: false
          supportsOperator: true
      networkName: network-my-domain-199688871
      kialiSigningKey: "kiali"
      kialiRBACProxyTLS:
        ca: kialica
        crt: kialicrt
        key: kialikey
      remoteAuthnKeypair:
        priv: aaa
        pub: bbb
      ca:
        cert: mycert
        key: mykey
        root: myroot
        chain: mychain
      auth:
        password: qqq
    sidecar:
      includeOutboundIPRanges: ["10.0.0.0/24"]
      excludeOutboundIPRanges: ["1.2.3.4/32"]
      excludeInboundPorts: ["1", "2"]
      excludeOutboundPorts: ["3", "4"]
    dataPlane:
      trafficRedirectionSetupMode: CNIPlugin
`

const jwksResolverAdditionalRootCA = `-----BEGIN CERTIFICATE-----
MIIDXTCCAkWgAwIBAgIJAN...
-----END CERTIFICATE-----`

func symlinkEEIntoCE(eeDir, ceDir string) ([]string, error) {
	entries, err := os.ReadDir(eeDir)
	if err != nil {
		return nil, err
	}

	var created []string
	for _, entry := range entries {
		eePath := filepath.Join(eeDir, entry.Name())
		cePath := filepath.Join(ceDir, entry.Name())

		if _, err := os.Lstat(cePath); err == nil {
			if !entry.IsDir() {
				return nil, fmt.Errorf("cannot merge %s into CE: %s already exists and is not a directory", eePath, cePath)
			}
			nested, err := symlinkEEIntoCE(eePath, cePath)
			if err != nil {
				return nil, err
			}
			created = append(created, nested...)
			continue
		}

		if err := os.Symlink(eePath, cePath); err != nil {
			return nil, err
		}
		created = append(created, cePath)
	}

	return created, nil
}

const (
	istioEEI18nDir            = "/deckhouse/ee/modules/110-istio/i18n"
	istioCEI18nDir            = "/deckhouse/modules/110-istio/i18n"
	istioEETemplatesPath      = "/deckhouse/ee/modules/110-istio/templates"
	istioCETemplatesPath      = "/deckhouse/modules/110-istio/templates"
	istioEEPrometheusRulesDir = "/deckhouse/ee/modules/110-istio/monitoring/prometheus-rules"
	istioCEPrometheusRulesDir = "/deckhouse/modules/110-istio/monitoring/prometheus-rules"
)

var istioEECESymlinks []string

var _ = Describe("Module :: istio :: helm template :: main", func() {
	BeforeSuite(func() {
		created, err := symlinkEEIntoCE(istioEETemplatesPath, istioCETemplatesPath)
		Expect(err).ShouldNot(HaveOccurred())
		istioEECESymlinks = append(istioEECESymlinks, created...)

		createdRules, err := symlinkEEIntoCE(istioEEPrometheusRulesDir, istioCEPrometheusRulesDir)
		Expect(err).ShouldNot(HaveOccurred())
		istioEECESymlinks = append(istioEECESymlinks, createdRules...)

		createdI18n, err := symlinkEEIntoCE(istioEEI18nDir, istioCEI18nDir)
		Expect(err).ShouldNot(HaveOccurred())
		istioEECESymlinks = append(istioEECESymlinks, createdI18n...)
	})

	AfterSuite(func() {
		for _, path := range istioEECESymlinks {
			Expect(os.Remove(path)).To(Succeed())
		}
	})

	f := SetupHelmConfig(``)

	Context("no federations or multiclusters", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.HelmRender()
		})

		It("", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			mwh := f.KubernetesGlobalResource("MutatingWebhookConfiguration", "d8-istio-sidecar-injector-global")
			Expect(mwh.Exists()).To(BeTrue())
			Expect(len(mwh.Field("webhooks").Array())).To(Equal(4))

			Expect(f.KubernetesResource("DestinationRule", "d8-istio", "kube-apiserver").Exists()).To(BeFalse())

			Expect(f.KubernetesResource("Deployment", "d8-istio", "metadata-exporter").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("VerticalPodAutoscaler", "d8-istio", "metadata-exporter").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Ingress", "d8-istio", "metadata-exporter").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Service", "d8-istio", "metadata-exporter").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("ServiceAccount", "d8-istio", "metadata-exporter").Exists()).To(BeFalse())
			Expect(f.KubernetesGlobalResource("ClusterRole", "d8:istio:alliance:metadata-exporter").Exists()).To(BeFalse())
			Expect(f.KubernetesGlobalResource("ClusterRoleBinding", "d8:istio:alliance:metadata-exporter").Exists()).To(BeFalse())

			Expect(f.KubernetesResource("DaemonSet", "d8-istio", "ingressgateway").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("VerticalPodAutoscaler", "d8-istio", "ingressgateway").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Gateway", "d8-istio", "ingressgateway").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Service", "d8-istio", "ingressgateway").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("ServiceAccount", "d8-istio", "alliance-ingressgateway").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Role", "d8-istio", "alliance:ingressgateway").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("RoleBinding", "d8-istio", "alliance:ingressgateway").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("PodMonitor", "d8-monitoring", "istio-ingressgateway").Exists()).To(BeFalse())

			Expect(f.KubernetesResource("Secret", "d8-istio", "d8-remote-clusters-public-metadata").Exists()).To(BeFalse())
		})
	})

	Context("kiali kube-rbac-proxy serving certificate", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.HelmRender()
		})

		It("puts the certificate into a secret and hands it to the sidecar", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			secret := f.KubernetesResource("Secret", "d8-istio", "kiali-kube-rbac-proxy-tls")
			Expect(secret.Exists()).To(BeTrue())
			Expect(secret.Field("type").String()).To(Equal("kubernetes.io/tls"))
			Expect(secret.Field(`data.tls\.crt`).String()).To(Equal(base64.StdEncoding.EncodeToString([]byte("kialicrt"))))
			Expect(secret.Field(`data.tls\.key`).String()).To(Equal(base64.StdEncoding.EncodeToString([]byte("kialikey"))))
			Expect(secret.Field(`data.ca\.crt`).String()).To(Equal(base64.StdEncoding.EncodeToString([]byte("kialica"))))

			deployment := f.KubernetesResource("Deployment", "d8-istio", "kiali")
			Expect(deployment.Exists()).To(BeTrue())

			args := deployment.Field(`spec.template.spec.containers.#(name=="kube-rbac-proxy").args`).Array()
			var argStrings []string
			for _, arg := range args {
				argStrings = append(argStrings, arg.String())
			}
			Expect(argStrings).To(ContainElement("--tls-cert-file=/etc/kube-rbac-proxy-tls/tls.crt"))
			Expect(argStrings).To(ContainElement("--tls-private-key-file=/etc/kube-rbac-proxy-tls/tls.key"))

			Expect(deployment.Field(`spec.template.spec.volumes.#(name=="kube-rbac-proxy-tls").secret.secretName`).String()).
				To(Equal("kiali-kube-rbac-proxy-tls"))
		})
	})

	Context("Telemetry API default CRs toggling", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
		})

		It("always creates access log Telemetry and omits metrics when Telemetry API mode is disabled", func() {
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			al := f.KubernetesResource("Telemetry", "d8-istio", "d8-main")
			Expect(al.Exists()).To(BeTrue())
			Expect(al.Field("spec.accessLogging.0.providers.0.name").String()).To(Equal("d8-main"))
			Expect(al.Field("spec.metrics").Exists()).To(BeFalse())
			Expect(al.Field("spec.tracing").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Telemetry", "d8-ingress-nginx", "ingress-nginx-disable-span-reporting").Exists()).To(BeFalse())
		})

		It("extends d8-main Telemetry with metrics when Telemetry API mode is enabled", func() {
			f.ValuesSet("istio.telemetryAPI.enabled", true)
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			mesh := f.KubernetesResource("Telemetry", "d8-istio", "d8-main")
			Expect(mesh.Exists()).To(BeTrue())
			Expect(mesh.Field("spec.accessLogging.0.providers.0.name").String()).To(Equal("d8-main"))
			Expect(mesh.Field("spec.metrics.0.providers.0.name").String()).To(Equal("prometheus"))
			Expect(mesh.Field("spec.tracing").Exists()).To(BeFalse())
		})

		It("neither registers nor references deckhouse-tracing when tracing is disabled but a collector is configured", func() {
			f.ValuesSet("istio.telemetryAPI.enabled", true)
			f.ValuesSet("istio.tracing.enabled", false)
			f.ValuesSet("istio.tracing.collector.zipkin.address", "jaeger-collector.tracing.svc.cluster.local:9411")
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.25"]`)
			f.ValuesSetFromYaml("istio.internal.operatorVersionsToInstall", `["1.25"]`)
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			mesh := f.KubernetesResource("Telemetry", "d8-istio", "d8-main")
			Expect(mesh.Field("spec.metrics.0.providers.0.name").String()).To(Equal("prometheus"))
			Expect(mesh.Field("spec.tracing").Exists()).To(BeFalse())

			providers := f.KubernetesResource("Istio", "d8-istio", "v1x25").Field("spec.values.meshConfig.extensionProviders")
			Expect(providers.Get("#.name").String()).To(Equal(`["d8-main"]`))
		})

		It("uses legacy tracing and does not reference deckhouse-tracing on an operator-free control plane without Telemetry API mode", func() {
			f.ValuesSetFromYaml("istio.internal.versionMap", `
"1.27":
  revision: "v1x27"
  fullVersion: "1.27.9"
  imageSuffix: "V1x27x9"
  supportsAmbient: true
  supportsOperator: false
`)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.27"]`)
			f.ValuesSet("istio.internal.globalVersion", "1.27")
			f.ValuesSet("istio.tracing.enabled", true)
			f.ValuesSet("istio.tracing.collector.zipkin.address", "jaeger-collector.tracing.svc.cluster.local:9411")
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			mesh := f.KubernetesResource("Telemetry", "d8-istio", "d8-main")
			Expect(mesh.Field("spec.metrics.0.providers.0.name").String()).To(Equal("prometheus"))
			Expect(mesh.Field("spec.tracing").Exists()).To(BeFalse())

			meshConfig := f.KubernetesResource("ConfigMap", "d8-istio", "istio-v1x27").Field("data.mesh").String()
			Expect(meshConfig).To(ContainSubstring(`address: "jaeger-collector.tracing.svc.cluster.local:9411"`))
			Expect(meshConfig).NotTo(ContainSubstring("deckhouse-tracing"))
		})

		It("adds tracing to d8-main Telemetry and Zipkin extension provider when tracing uses collector.zipkin", func() {
			f.ValuesSet("istio.telemetryAPI.enabled", true)
			f.ValuesSet("istio.tracing.enabled", true)
			f.ValuesSet("istio.tracing.collector.zipkin.address", "jaeger-collector.tracing.svc.cluster.local:9411")
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.25","1.27"]`)
			f.ValuesSetFromYaml("istio.internal.operatorVersionsToInstall", `["1.25","1.27"]`)
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			mesh := f.KubernetesResource("Telemetry", "d8-istio", "d8-main")
			Expect(mesh.Exists()).To(BeTrue())
			Expect(mesh.Field("spec.tracing.0.providers.0.name").String()).To(Equal("deckhouse-tracing"))
			Expect(mesh.Field("spec.tracing.0.randomSamplingPercentage").Num).To(Equal(float64(1)))

			istioV25 := f.KubernetesResource("Istio", "d8-istio", "v1x25")
			Expect(istioV25.Field("spec.values.meshConfig.extensionProviders").Exists()).To(BeTrue())
			foundZipkinEP := false
			for _, ep := range istioV25.Field("spec.values.meshConfig.extensionProviders").Array() {
				if ep.Get("name").String() == "deckhouse-tracing" {
					Expect(ep.Get("zipkin.service").String()).To(Equal("jaeger-collector.tracing.svc.cluster.local"))
					Expect(ep.Get("zipkin.port").Int()).To(Equal(int64(9411)))
					Expect(ep.Get("zipkin.address").Exists()).To(BeFalse())
					foundZipkinEP = true
				}
			}
			Expect(foundZipkinEP).To(BeTrue())
			Expect(istioV25.Field("spec.values.meshConfig.defaultConfig.tracing").Exists()).To(BeFalse())
		})

		It("adds OpenTelemetry tracing to d8-main and deckhouse-tracing extension provider when collector.opentelemetry is set", func() {
			f.ValuesSet("istio.telemetryAPI.enabled", true)
			f.ValuesSet("istio.tracing.enabled", true)
			f.ValuesSet("istio.tracing.collector.opentelemetry.service", "opentelemetry-collector.observability.svc.cluster.local")
			f.ValuesSet("istio.tracing.collector.opentelemetry.port", 4317)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.25"]`)
			f.ValuesSetFromYaml("istio.internal.operatorVersionsToInstall", `["1.25"]`)
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			mesh := f.KubernetesResource("Telemetry", "d8-istio", "d8-main")
			Expect(mesh.Field("spec.tracing.0.providers.0.name").String()).To(Equal("deckhouse-tracing"))

			istioV25 := f.KubernetesResource("Istio", "d8-istio", "v1x25")
			foundOtelEP := false
			for _, ep := range istioV25.Field("spec.values.meshConfig.extensionProviders").Array() {
				if ep.Get("name").String() == "deckhouse-tracing" {
					Expect(ep.Get("opentelemetry.service").String()).To(Equal("opentelemetry-collector.observability.svc.cluster.local"))
					Expect(ep.Get("opentelemetry.port").Int()).To(Equal(int64(4317)))
					foundOtelEP = true
				}
			}
			Expect(foundOtelEP).To(BeTrue())
		})

		It("creates ingress-nginx span-disable Telemetry when ingress-nginx module is enabled", func() {
			f.ValuesSet("global.enabledModules", []string{"operator-prometheus", "cert-manager", "vertical-pod-autoscaler", "cni-cilium", "ingress-nginx"})
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			ingressNg := f.KubernetesResource("Telemetry", "d8-ingress-nginx", "ingress-nginx-disable-span-reporting")
			Expect(ingressNg.Exists()).To(BeTrue())
			Expect(ingressNg.Field("spec.tracing.0.disableSpanReporting").Bool()).To(BeTrue())
		})
	})

	Context("Telemetry API mesh defaults for control plane revisions", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.25","1.27"]`)
			f.ValuesSetFromYaml("istio.internal.operatorVersionsToInstall", `["1.25","1.27"]`)
			f.ValuesSet("istio.telemetryAPI.enabled", true)
			f.HelmRender()
		})

		It("adds default Prometheus provider and disables telemetry v2 filters", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			istioV25 := f.KubernetesResource("Istio", "d8-istio", "v1x25")
			Expect(istioV25.Field("spec.values.meshConfig.defaultProviders.metrics.0").String()).To(Equal("prometheus"))
			Expect(istioV25.Field("spec.values.telemetry.enabled").String()).To(Equal("true"))
			Expect(istioV25.Field("spec.values.telemetry.v2.enabled").String()).To(Equal("false"))

		})
	})

	Context("Local cluster identity", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionMap", `
"1.27":
  revision: "v1x27"
  fullVersion: "1.27.9"
  imageSuffix: "V1x27x9"
  supportsAmbient: true
  supportsOperator: false
`)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.27"]`)
			f.ValuesSet("istio.internal.globalVersion", "1.27")
			f.HelmRender()
		})

		It("derives one cluster ID and uses it everywhere the cluster names itself", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			const clusterID = "my-domain-199688871"

			istiod := f.KubernetesResource("Deployment", "d8-istio", "istiod-v1x27")
			Expect(istiod.Exists()).To(BeTrue())
			env := istiod.Field("spec.template.spec.containers.0.env").Array()
			var clusterIDEnv string
			for _, e := range env {
				if e.Get("name").String() == "CLUSTER_ID" {
					clusterIDEnv = e.Get("value").String()
				}
			}
			Expect(clusterIDEnv).To(Equal(clusterID))

			injectValues := f.KubernetesResource("ConfigMap", "d8-istio", "istio-sidecar-injector-v1x27").Field("data.values").String()
			Expect(injectValues).To(ContainSubstring(`"clusterName": "` + clusterID + `"`))
			Expect(injectValues).To(ContainSubstring(`"network": "network-` + clusterID + `"`))
		})
	})

	Context("meshNetworks registry keying for an operator-free control plane", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionMap", `
"1.27":
  revision: "v1x27"
  fullVersion: "1.27.9"
  imageSuffix: "V1x27x9"
  supportsAmbient: true
  supportsOperator: false
`)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.27"]`)
			f.ValuesSet("istio.internal.globalVersion", "1.27")
			f.ValuesSet("istio.multicluster.enabled", true)
			f.ValuesSet("istio.internal.multiclustersNeedIngressGateway", true)
		})

		It("renders both the cluster ID and the CR name while the transitional entry stands", func() {
			f.ValuesSetFromYaml("istio.internal.multiclusters", `
- name: neighbour-renamed
  apiHost: remote.api.example.com
  apiJWT: aAaA.bBbB.CcCc
  enableIngressGateway: true
  insecureSkipVerify: false
  ingressGateways:
  - address: 1.1.1.1
    port: 123
  networkName: network-neigh-cluster-id
  clusterID: neigh-cluster-id
  metadataExporterCA: ""
  rootCA: ---ROOT CA---
  spiffeEndpoint: https://some-proper-host/spiffe-bundle-endpoint
`)
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			meshNetworks := f.KubernetesResource("ConfigMap", "d8-istio", "istio-v1x27").Field("data.meshNetworks").String()
			Expect(meshNetworks).To(MatchYAML(`
networks:
  network-neigh-cluster-id:
    endpoints:
    - fromRegistry: neigh-cluster-id
    - fromRegistry: neighbour-renamed
    gateways:
    - address: 1.1.1.1
      port: 123
`))
		})

		It("renders a single endpoint when the CR name already equals the cluster ID", func() {
			f.ValuesSetFromYaml("istio.internal.multiclusters", `
- name: neigh-cluster-id
  apiHost: remote.api.example.com
  apiJWT: aAaA.bBbB.CcCc
  enableIngressGateway: true
  insecureSkipVerify: false
  ingressGateways:
  - address: 1.1.1.1
    port: 123
  networkName: network-neigh-cluster-id
  clusterID: neigh-cluster-id
  metadataExporterCA: ""
  rootCA: ---ROOT CA---
  spiffeEndpoint: https://some-proper-host/spiffe-bundle-endpoint
`)
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			meshNetworks := f.KubernetesResource("ConfigMap", "d8-istio", "istio-v1x27").Field("data.meshNetworks").String()
			Expect(meshNetworks).To(MatchYAML(`
networks:
  network-neigh-cluster-id:
    endpoints:
    - fromRegistry: neigh-cluster-id
    gateways:
    - address: 1.1.1.1
      port: 123
`))
		})
	})

	Context("Telemetry mesh defaults for operator-free control plane 1.27", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionMap", `
"1.27":
  revision: "v1x27"
  fullVersion: "1.27.9"
  imageSuffix: "V1x27x9"
  supportsAmbient: true
  supportsOperator: false
`)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.27"]`)
			f.ValuesSet("istio.internal.globalVersion", "1.27")
		})

		It("enables mesh metrics via defaultProviders and Telemetry d8-main by default", func() {
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			meshConfig := f.KubernetesResource("ConfigMap", "d8-istio", "istio-v1x27").Field("data.mesh").String()
			Expect(meshConfig).To(ContainSubstring("defaultProviders"))
			Expect(meshConfig).To(ContainSubstring("prometheus"))

			telemetry := f.KubernetesResource("Telemetry", "d8-istio", "d8-main")
			Expect(telemetry.Field("spec.metrics.0.providers.0.name").String()).To(Equal("prometheus"))
		})

		It("keeps Telemetry API mode configuration when enabled", func() {
			f.ValuesSet("istio.telemetryAPI.enabled", true)
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			meshConfig := f.KubernetesResource("ConfigMap", "d8-istio", "istio-v1x27").Field("data.mesh").String()
			Expect(meshConfig).To(ContainSubstring("defaultProviders"))
			Expect(meshConfig).To(ContainSubstring("prometheus"))

			telemetry := f.KubernetesResource("Telemetry", "d8-istio", "d8-main")
			Expect(telemetry.Field("spec.metrics.0.providers.0.name").String()).To(Equal("prometheus"))
		})

		It("renders istio config analyzer for control plane 1.27", func() {
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			deployment := f.KubernetesResource("Deployment", "d8-istio", "istio-config-analyzer-v1x27")
			Expect(deployment.Exists()).To(BeTrue())
			Expect(deployment.Field("spec.template.spec.containers.0.name").String()).To(Equal("istio-config-analyzer"))
			Expect(deployment.Field("spec.template.spec.containers.0.args").String()).To(ContainSubstring("--revision=v1x27"))

			podMonitor := f.KubernetesResource("PodMonitor", "d8-monitoring", "istio-config-analyzer-v1x27")
			Expect(podMonitor.Exists()).To(BeTrue())
		})

		It("does not render istio config analyzer when configAnalysis is disabled", func() {
			f.ValuesSet("istio.configAnalysis.enabled", false)
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			deployment := f.KubernetesResource("Deployment", "d8-istio", "istio-config-analyzer-v1x27")
			Expect(deployment.Exists()).To(BeFalse())

			podMonitor := f.KubernetesResource("PodMonitor", "d8-monitoring", "istio-config-analyzer-v1x27")
			Expect(podMonitor.Exists()).To(BeFalse())
		})
	})

	Context("Telemetry mesh defaults for operator-free control plane 1.29", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionMap", `
"1.29":
  revision: "v1x29"
  fullVersion: "1.29.6"
  imageSuffix: "V1x29x6"
  supportsAmbient: true
  supportsAmbientMulticluster: true
  supportsOperator: false
`)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.29"]`)
			f.ValuesSet("istio.internal.globalVersion", "1.29")
		})

		It("enables mesh metrics via defaultProviders and Telemetry d8-main by default", func() {
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			meshConfig := f.KubernetesResource("ConfigMap", "d8-istio", "istio-v1x29").Field("data.mesh").String()
			Expect(meshConfig).To(ContainSubstring("defaultProviders"))
			Expect(meshConfig).To(ContainSubstring("prometheus"))

			telemetry := f.KubernetesResource("Telemetry", "d8-istio", "d8-main")
			Expect(telemetry.Field("spec.metrics.0.providers.0.name").String()).To(Equal("prometheus"))
		})

		It("keeps Telemetry API mode configuration when enabled", func() {
			f.ValuesSet("istio.telemetryAPI.enabled", true)
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			meshConfig := f.KubernetesResource("ConfigMap", "d8-istio", "istio-v1x29").Field("data.mesh").String()
			Expect(meshConfig).To(ContainSubstring("defaultProviders"))
			Expect(meshConfig).To(ContainSubstring("prometheus"))

			telemetry := f.KubernetesResource("Telemetry", "d8-istio", "d8-main")
			Expect(telemetry.Field("spec.metrics.0.providers.0.name").String()).To(Equal("prometheus"))
		})
	})

	Context("Istio config analyzer for control plane 1.25", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionMap", `
"1.25":
  revision: "v1x25"
  fullVersion: "1.25.2"
  imageSuffix: "V1x25x2"
  supportsAmbient: true
  supportsOperator: true
`)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.25"]`)
			f.ValuesSetFromYaml("istio.internal.operatorVersionsToInstall", `["1.25"]`)
			f.ValuesSet("istio.internal.globalVersion", "1.25")
		})

		It("renders istio config analyzer for control plane 1.25", func() {
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			deployment := f.KubernetesResource("Deployment", "d8-istio", "istio-config-analyzer-v1x25")
			Expect(deployment.Exists()).To(BeTrue())
			Expect(deployment.Field("spec.template.spec.containers.0.name").String()).To(Equal("istio-config-analyzer"))
			Expect(deployment.Field("spec.template.spec.containers.0.args").String()).To(ContainSubstring("--revision=v1x25"))
			Expect(deployment.Field("spec.template.spec.containers.0.image").String()).To(ContainSubstring("configAnalyzerV1x25x2"))

			podMonitor := f.KubernetesResource("PodMonitor", "d8-monitoring", "istio-config-analyzer-v1x25")
			Expect(podMonitor.Exists()).To(BeTrue())

			clusterRole := f.KubernetesGlobalResource("ClusterRole", "d8:istio:config-analyzer:v1x25")
			Expect(clusterRole.Exists()).To(BeTrue())
		})
	})

	Context("Retired 1.21 revision is absent from regular and operator resources after cleanup", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionMap.1\\.21", `{"revision":"v1x21","fullVersion":"1.21.6","imageSuffix":"V1x21x6","supportsAmbient":false,"supportsOperator":true}`)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.25"]`)
			f.ValuesSetFromYaml("istio.internal.operatorVersionsToInstall", `["1.25"]`)
			f.HelmRender()
		})

		It("renders only the retained operator-backed revision", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(f.KubernetesResource("IstioOperator", "d8-istio", "v1x21").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Istio", "d8-istio", "v1x21").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Deployment", "d8-istio", "istiod-v1x21").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Deployment", "d8-istio", "operator-v1x21").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Istio", "d8-istio", "v1x25").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("Deployment", "d8-istio", "operator-v1x25").Exists()).To(BeTrue())
		})
	})

	Context("There are revisions to install, no federations or multiclusters", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.25","1.27"]`)
			f.ValuesSetFromYaml("istio.internal.operatorVersionsToInstall", `["1.25","1.27"]`)
			f.ValuesSetFromYaml("istio.internal.applicationNamespaces", `[foo,bar]`)
			f.ValuesSetFromYaml("istio.internal.waypointNamespaces", `[bar,baz]`)
			f.HelmRender()
		})

		It("", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			mwh := f.KubernetesGlobalResource("MutatingWebhookConfiguration", "d8-istio-sidecar-injector-global")
			Expect(mwh.Exists()).To(BeTrue())
			Expect(len(mwh.Field("webhooks").Array())).To(Equal(4))

			// 1.25 uses sailoperator.io Istio CR, not IstioOperator
			istioV25 := f.KubernetesResource("Istio", "d8-istio", "v1x25")

			deploymentOperatorV25 := f.KubernetesResource("Deployment", "d8-istio", "operator-v1x25")

			secretD8RegistryFoo := f.KubernetesResource("Secret", "foo", "d8-istio-sidecar-registry")
			secretD8RegistryBar := f.KubernetesResource("Secret", "bar", "d8-istio-sidecar-registry")
			secretD8RegistryBaz := f.KubernetesResource("Secret", "baz", "d8-istio-sidecar-registry")

			secretCacerts := f.KubernetesResource("Secret", "d8-istio", "cacerts")

			serviceGlobal := f.KubernetesResource("Service", "d8-istio", "istiod")

			Expect(istioV25.Exists()).To(BeTrue())

			Expect(deploymentOperatorV25.Exists()).To(BeTrue())

			Expect(secretCacerts.Exists()).To(BeTrue())

			Expect(secretD8RegistryFoo.Exists()).To(BeTrue())
			Expect(secretD8RegistryBar.Exists()).To(BeTrue())
			Expect(secretD8RegistryBaz.Exists()).To(BeTrue())

			Expect(mwh.Exists()).To(BeTrue())
			Expect(serviceGlobal.Exists()).To(BeTrue())

			// sailoperator.io Istio CR: name is the revision; meshConfig and proxy image under spec.values
			Expect(istioV25.Field("metadata.name").String()).To(Equal(`v1x25`))
			Expect(istioV25.Field("spec.values.meshConfig.rootNamespace").String()).To(Equal(`d8-istio`))
			Expect(istioV25.Field("spec.values.global.proxy.image").String()).To(Equal(`registry.example.com@imageHash-istio-proxyv2V1x25x2`))
			Expect(istioV25.Field("spec.values.pilot.affinity").String()).To(MatchYAML(`
podAntiAffinity:
  requiredDuringSchedulingIgnoredDuringExecution:
  - labelSelector:
      matchLabels:
        app: istiod
        istio.io/rev: v1x25
    topologyKey: kubernetes.io/hostname
`))

			Expect(deploymentOperatorV25.Field("spec.template.spec.containers.0.image").String()).To(Equal(`registry.example.com@imageHash-istio-operatorV1x25x2`))

			// The only operator left is the sail operator, so it always gets its
			// /etc/sail-operator config volume and scrapes over TLS on 8443.
			Expect(deploymentOperatorV25.Field("spec.template.spec.containers.0.ports").String()).To(MatchJSON(`
				[{"containerPort":8443,"name":"https-metrics","protocol":"TCP"}]`))
			Expect(deploymentOperatorV25.Field("spec.template.spec.containers.0.volumeMounts").String()).To(MatchJSON(`
				[{"mountPath":"/etc/sail-operator","name":"operator-config","readOnly":true}]`))
			Expect(deploymentOperatorV25.Field("spec.template.spec.volumes.0.name").String()).To(Equal(`operator-config`))

			podMonitorOperatorV25 := f.KubernetesResource("PodMonitor", "d8-monitoring", "istio-operator-v1x25")
			Expect(podMonitorOperatorV25.Exists()).To(BeTrue())
			Expect(podMonitorOperatorV25.Field("spec.podMetricsEndpoints.0.port").String()).To(Equal(`https-metrics`))
			Expect(podMonitorOperatorV25.Field("spec.podMetricsEndpoints.0.scheme").String()).To(Equal(`https`))

			Expect(mwh.Field("webhooks.0.clientConfig.service.name").String()).To(Equal(`istiod-v1x25`))
			// caBundle must be the root cert (b64("myroot")), not the signing cert: istiod advertises
			// root-cert.pem as its webhook trust anchor, so the module must render the same to stay
			// consistent for plugged intermediate CAs (where cert != root).
			Expect(mwh.Field("webhooks.0.clientConfig.caBundle").String()).To(Equal(`bXlyb290`)) // b64("myroot")

			// Validating webhooks are never patched by istiod (their config names do not match
			// VALIDATION_WEBHOOK_CONFIG_NAME), so the rendered caBundle is the sole source of truth
			// and must also be the root cert, not the signing cert.
			vwhRev := f.KubernetesGlobalResource("ValidatingWebhookConfiguration", "d8-istio-validator-v1x25")
			Expect(vwhRev.Exists()).To(BeTrue())
			Expect(vwhRev.Field("webhooks.0.clientConfig.caBundle").String()).To(Equal(`bXlyb290`)) // b64("myroot")
			Expect(serviceGlobal.Field("spec.selector").String()).To(MatchJSON(`{"app":"istiod","istio.io/rev":"v1x25"}`))

			Expect(secretCacerts.Field("data").String()).To(MatchJSON(`
				{
					"ca-cert.pem":"bXljZXJ0",
					"ca-key.pem":"bXlrZXk=",
					"cert-chain.pem":"bXljaGFpbg==",
					"root-cert.pem":"bXlyb290"
				}
`))
			// No istio.internal.ca.source set in these values, so the provenance annotation must be absent.
			Expect(secretCacerts.Field(`metadata.annotations.istio\.deckhouse\.io/ca-source`).Exists()).To(BeFalse())

			Expect(f.KubernetesResource("Deployment", "d8-istio", "metadata-exporter").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("VerticalPodAutoscaler", "d8-istio", "metadata-exporter").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Ingress", "d8-istio", "metadata-exporter").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Service", "d8-istio", "metadata-exporter").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("ServiceAccount", "d8-istio", "alliance-metadata-exporter").Exists()).To(BeFalse())
			Expect(f.KubernetesGlobalResource("ClusterRole", "d8:istio:alliance:metadata-exporter").Exists()).To(BeFalse())
			Expect(f.KubernetesGlobalResource("ClusterRoleBinding", "d8:istio:alliance:metadata-exporter").Exists()).To(BeFalse())

			Expect(f.KubernetesResource("DaemonSet", "d8-istio", "ingressgateway").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("VerticalPodAutoscaler", "d8-istio", "ingressgateway").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Gateway", "d8-istio", "ingressgateway").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Service", "d8-istio", "ingressgateway").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("ServiceAccount", "d8-istio", "alliance-ingressgateway").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Role", "d8-istio", "alliance:ingressgateway").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("RoleBinding", "d8-istio", "alliance:ingressgateway").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("PodMonitor", "d8-monitoring", "istio-ingressgateway").Exists()).To(BeFalse())

			Expect(f.KubernetesResource("Secret", "d8-istio", "d8-remote-clusters-public-metadata").Exists()).To(BeFalse())
		})
	})

	Context("CA provenance source is set (ca.secretRef)", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.25","1.27"]`)
			f.ValuesSetFromYaml("istio.internal.operatorVersionsToInstall", `["1.25","1.27"]`)
			f.ValuesSet("istio.internal.ca.source", "secretRef:my-pki/my-istio-ca")
			f.HelmRender()
		})

		It("stamps the provenance annotation on the cacerts Secret", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			secretCacerts := f.KubernetesResource("Secret", "d8-istio", "cacerts")
			Expect(secretCacerts.Exists()).To(BeTrue())
			// The annotation lets the generate_ca hook recognize this Secret as its own secretRef
			// material after a restart wipes the volatile istio.internal.ca.* values.
			Expect(secretCacerts.Field(`metadata.annotations.istio\.deckhouse\.io/ca-source`).String()).
				To(Equal("secretRef:my-pki/my-istio-ca"))
		})
	})

	Context("istiod CA-bundle checksum ignores the provenance source but tracks material", func() {
		// The checksum drives istiod pod rollouts. It must hash only the mounted CA material
		// (cert/key/chain/root), NOT istio.internal.ca.source — otherwise a provenance-only change
		// (e.g. on upgrade, or repointing secretRef to a Secret with identical material) would roll
		// istiod needlessly.
		caChecksum := func(source string) string {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.25","1.27"]`)
			f.ValuesSetFromYaml("istio.internal.operatorVersionsToInstall", `["1.25","1.27"]`)
			if source != "" {
				f.ValuesSet("istio.internal.ca.source", source)
			}
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			return f.KubernetesResource("Istio", "d8-istio", "v1x25").
				Field("spec.values.pilot.podAnnotations.istio-mtls-ca-bundle-checksum").String()
		}

		It("is stable when only istio.internal.ca.source changes", func() {
			noSource := caChecksum("")
			Expect(noSource).NotTo(BeEmpty())
			Expect(caChecksum("selfSigned")).To(Equal(noSource))
			Expect(caChecksum("secretRef:my-pki/my-istio-ca")).To(Equal(noSource))
		})

		It("changes when the mounted CA material changes", func() {
			baseline := caChecksum("selfSigned")
			f.ValuesSet("istio.internal.ca.cert", "a-different-cert")
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			changed := f.KubernetesResource("Istio", "d8-istio", "v1x25").
				Field("spec.values.pilot.podAnnotations.istio-mtls-ca-bundle-checksum").String()
			Expect(changed).NotTo(Equal(baseline))
		})
	})

	Context("There are user extension providers", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.25","1.27"]`)
			f.ValuesSetFromYaml("istio.internal.operatorVersionsToInstall", `["1.25","1.27"]`)
			f.ValuesSetFromYaml("istio.dataPlane.extensionProviders", `
- name: authservice-grpc
  envoyExtAuthzGrpc:
    service: authservice.d8-istio.svc.cluster.local
    port: 10003
`)
			f.HelmRender()
		})

		It("", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			istioV25 := f.KubernetesResource("Istio", "d8-istio", "v1x25")

			Expect(istioV25.Field("spec.values.meshConfig.extensionProviders.0.name").String()).To(Equal(`d8-main`))
			Expect(istioV25.Field("spec.values.meshConfig.extensionProviders.1.name").String()).To(Equal(`authservice-grpc`))
			Expect(istioV25.Field("spec.values.meshConfig.extensionProviders.1.envoyExtAuthzGrpc.service").String()).To(Equal(`authservice.d8-istio.svc.cluster.local`))
			Expect(istioV25.Field("spec.values.meshConfig.extensionProviders.1.envoyExtAuthzGrpc.port").Int()).To(Equal(int64(10003)))

		})
	})

	Context("There are user authorization and tracing extension providers next to the module tracing provider", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.25","1.27"]`)
			f.ValuesSetFromYaml("istio.internal.operatorVersionsToInstall", `["1.25","1.27"]`)
			f.ValuesSet("istio.telemetryAPI.enabled", true)
			f.ValuesSet("istio.tracing.enabled", true)
			f.ValuesSet("istio.tracing.collector.zipkin.address", "jaeger-collector.tracing.svc.cluster.local:9411")
			f.ValuesSetFromYaml("istio.dataPlane.extensionProviders", `
- name: oauth2-proxy
  envoyExtAuthzHttp:
    service: oauth2-proxy.oauth2-proxy.svc.cluster.local
    port: 4180
    includeRequestHeadersInCheck: ["authorization", "cookie"]
    headersToUpstreamOnAllow: ["authorization"]
- name: otel-http
  opentelemetry:
    service: opentelemetry-collector.observability.svc.cluster.local
    port: 4318
    http:
      path: /v1/traces
- name: zipkin
  zipkin:
    service: zipkin.tracing.svc.cluster.local
    port: 9411
`)
			f.HelmRender()
		})

		It("renders the user providers after the module providers", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			providers := f.KubernetesResource("Istio", "d8-istio", "v1x25").Field("spec.values.meshConfig.extensionProviders")

			Expect(providers.Get("#.name").String()).To(Equal(`["d8-main","deckhouse-tracing","oauth2-proxy","otel-http","zipkin"]`))
			Expect(providers.Get("1.zipkin.service").String()).To(Equal("jaeger-collector.tracing.svc.cluster.local"))
			Expect(providers.Get("1.zipkin.port").Int()).To(Equal(int64(9411)))
			Expect(providers.Get("2.envoyExtAuthzHttp.port").Int()).To(Equal(int64(4180)))
			Expect(providers.Get("2.envoyExtAuthzHttp.headersToUpstreamOnAllow").String()).To(Equal(`["authorization"]`))
			Expect(providers.Get("3.opentelemetry.http.path").String()).To(Equal("/v1/traces"))
			Expect(providers.Get("4.zipkin.service").String()).To(Equal("zipkin.tracing.svc.cluster.local"))

			mesh := f.KubernetesResource("Telemetry", "d8-istio", "d8-main")
			Expect(mesh.Field("spec.tracing.0.providers.#.name").String()).To(Equal(`["deckhouse-tracing"]`))
		})

		It("renders the same providers into the mesh config of an operator-free control plane", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			meshJSON, err := yaml.YAMLToJSON([]byte(f.KubernetesResource("ConfigMap", "d8-istio", "istio-v1x27").Field("data.mesh").String()))
			Expect(err).ShouldNot(HaveOccurred())
			providers := gjson.GetBytes(meshJSON, "extensionProviders")

			Expect(providers.Get("#.name").String()).To(Equal(`["d8-main","deckhouse-tracing","oauth2-proxy","otel-http","zipkin"]`))
			Expect(providers.Get("1.zipkin.service").String()).To(Equal("jaeger-collector.tracing.svc.cluster.local"))
			Expect(providers.Get("1.zipkin.port").Int()).To(Equal(int64(9411)))
			Expect(providers.Get("2.envoyExtAuthzHttp.port").Int()).To(Equal(int64(4180)))
			Expect(providers.Get("2.envoyExtAuthzHttp.headersToUpstreamOnAllow").String()).To(Equal(`["authorization"]`))
			Expect(providers.Get("3.opentelemetry.http.path").String()).To(Equal("/v1/traces"))
			Expect(providers.Get("4.zipkin.service").String()).To(Equal("zipkin.tracing.svc.cluster.local"))
		})
	})

	Context("JWKS resolver extra root CA is configured", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.25","1.27","1.29"]`)
			f.ValuesSet("istio.jwksResolverAdditionalRootCA", jwksResolverAdditionalRootCA)
			f.HelmRender()
		})

		It("passes the certificate to pilot configuration for supported Istio versions", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			istioV25 := f.KubernetesResource("Istio", "d8-istio", "v1x25")

			jwksExtraRootCAV25 := f.KubernetesResource("ConfigMap", "d8-istio", "pilot-jwks-extra-cacerts-v1x25")
			jwksExtraRootCAV27 := f.KubernetesResource("ConfigMap", "d8-istio", "pilot-jwks-extra-cacerts-v1x27")
			jwksExtraRootCAV29 := f.KubernetesResource("ConfigMap", "d8-istio", "pilot-jwks-extra-cacerts-v1x29")

			Expect(istioV25.Exists()).To(BeTrue())

			Expect(jwksExtraRootCAV25.Exists()).To(BeTrue())
			Expect(jwksExtraRootCAV27.Exists()).To(BeTrue())
			Expect(jwksExtraRootCAV29.Exists()).To(BeTrue())

			deplV27 := f.KubernetesResource("Deployment", "d8-istio", "istiod-v1x27")
			deplV29 := f.KubernetesResource("Deployment", "d8-istio", "istiod-v1x29")

			Expect(istioV25.Field("spec.values.pilot.jwksResolverExtraRootCA").String()).To(Equal(jwksResolverAdditionalRootCA))

			Expect(jwksExtraRootCAV25.Field("data.extra\\.pem").String()).To(Equal(jwksResolverAdditionalRootCA))
			Expect(jwksExtraRootCAV27.Field("data.extra\\.pem").String()).To(Equal(jwksResolverAdditionalRootCA))
			Expect(jwksExtraRootCAV29.Field("data.extra\\.pem").String()).To(Equal(jwksResolverAdditionalRootCA))
			Expect(deplV27.Exists()).To(BeTrue())
			Expect(deplV27.Field("spec.template.spec.containers.0.volumeMounts").String()).To(ContainSubstring(`"mountPath":"/cacerts"`))
			Expect(deplV27.Field("spec.template.spec.volumes").String()).To(ContainSubstring("pilot-jwks-extra-cacerts-v1x27"))
			Expect(deplV29.Exists()).To(BeTrue())
			Expect(deplV29.Field("spec.template.spec.containers.0.volumeMounts").String()).To(ContainSubstring(`"mountPath":"/cacerts"`))
			Expect(deplV29.Field("spec.template.spec.volumes").String()).To(ContainSubstring("pilot-jwks-extra-cacerts-v1x29"))
		})
	})

	Context("There is one federation", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSetFromYaml("global.enabledModules", `["operator-prometheus","operator-prometheus-crd","cert-manager","vertical-pod-autoscaler","cni-cilium"]`)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.25"]`)
			f.ValuesSetFromYaml("istio.internal.operatorVersionsToInstall", `["1.25"]`)
			f.ValuesSet("istio.federation.enabled", true)
			f.ValuesSetFromYaml("istio.internal.federations", `
- name: neighbour-0
  ingressGateways:
  - address: 1.1.1.1
    port: 123
  publicServices:
  - hostname: xxx.yyy
    ports:
    - name: aaa
      port: 456
  rootCA: ---ROOT CA---
  spiffeEndpoint: https://some-proper-host/spiffe-bundle-endpoint
  trustDomain: n.n0
`)
			f.ValuesSetFromYaml("istio.internal.federationServiceEntries", `
- name: xxx-yyy-6bff7489f5
  hostname: xxx.yyy
  ports:
  - name: aaa
    port: 456
  endpoints:
  - address: 1.1.1.1
    port: 123
`)
			f.ValuesSetFromYaml("istio.internal.remotePublicMetadata", `
neighbour-0:
  clusterUUID: r-e-m-o-t-e
  rootCA: ---ROOT CA---
`)
			f.ValuesSetFromYaml("istio.alliance.ingressGateway.gatewayPodAnnotations", `
test.deckhouse.io/annotation: test-value
`)
			f.ValuesSet("istio.alliance.ingressGateway.loadBalancerClass", "my-lb-class")
			f.HelmRender()
		})

		It("ServiceEntry and DestinationRule must be created, metadata-exporter and ingressgateway must be deployed", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			se := f.KubernetesResource("ServiceEntry", "d8-istio", "xxx-yyy-6bff7489f5")
			dr := f.KubernetesResource("DestinationRule", "d8-istio", "xxx-yyy-6bff7489f5")

			Expect(se.Exists()).To(BeTrue())
			Expect(dr.Exists()).To(BeTrue())

			Expect(se.Field("spec.hosts.0").String()).To(Equal("xxx.yyy"))
			Expect(se.Field("spec.ports").String()).To(MatchYAML(`
            - name: aaa
              number: 456
              protocol:
            `))
			Expect(se.Field("spec.endpoints").String()).To(MatchYAML(`
            - address: 1.1.1.1
              ports:
                aaa: 123
            `))

			Expect(f.KubernetesResource("Deployment", "d8-istio", "metadata-exporter").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("VerticalPodAutoscaler", "d8-istio", "metadata-exporter").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("Ingress", "d8-istio", "metadata-exporter").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("Service", "d8-istio", "metadata-exporter").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("ServiceAccount", "d8-istio", "alliance-metadata-exporter").Exists()).To(BeTrue())
			Expect(f.KubernetesGlobalResource("ClusterRole", "d8:istio:alliance:metadata-exporter").Exists()).To(BeTrue())
			Expect(f.KubernetesGlobalResource("ClusterRoleBinding", "d8:istio:alliance:metadata-exporter").Exists()).To(BeTrue())
			Expect(exporterEnv(f, "INGRESS_GATEWAY_ENABLED")).To(Equal("true"))
			Expect(exporterEnv(f, "AMBIENT_GATEWAY_ENABLED")).To(BeEmpty())
			Expect(exporterEnv(f, "ALLIANCE_HEALTHCHECK_ENABLED")).To(Equal("true"))

			ingressgatewayDaemonSet := f.KubernetesResource("DaemonSet", "d8-istio", "ingressgateway")
			Expect(ingressgatewayDaemonSet.Exists()).To(BeTrue())
			Expect(ingressgatewayDaemonSet.Field("spec.template.metadata.annotations.test\\.deckhouse\\.io/annotation").String()).To(Equal("test-value"))
			Expect(f.KubernetesResource("VerticalPodAutoscaler", "d8-istio", "ingressgateway").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("Gateway", "d8-istio", "ingressgateway").Exists()).To(BeTrue())
			ingressgatewayService := f.KubernetesResource("Service", "d8-istio", "ingressgateway")
			Expect(ingressgatewayService.Exists()).To(BeTrue())
			Expect(ingressgatewayService.Field("spec.type").String()).To(Equal("LoadBalancer"))
			Expect(ingressgatewayService.Field("spec.loadBalancerClass").String()).To(Equal("my-lb-class"))
			Expect(f.KubernetesResource("ServiceAccount", "d8-istio", "alliance-ingressgateway").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("Role", "d8-istio", "alliance:ingressgateway").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("RoleBinding", "d8-istio", "alliance:ingressgateway").Exists()).To(BeTrue())

			secretRemoteMetadata := f.KubernetesResource("Secret", "d8-istio", "d8-remote-clusters-public-metadata")
			Expect(secretRemoteMetadata.Exists()).To(BeTrue())
			Expect(secretRemoteMetadata.Field("data.remote-public-metadata\\.json").String()).To(Equal(
				"eyJuZWlnaGJvdXItMCI6eyJjbHVzdGVyVVVJRCI6InItZS1tLW8tdC1lIiwicm9vdENBIjoiLS0tUk9PVCBDQS0tLSJ9fQ==",
			))

			istio := f.KubernetesResource("Istio", "d8-istio", "v1x25")
			Expect(istio.Exists()).To(BeTrue())
			Expect(istio.Field("spec.values.meshConfig.caCertificates").String()).To(MatchYAML(`
- pem: "---ROOT CA---"
  trustDomains:
  - n.n0
`))
			Expect(istio.Field("spec.values.global.meshNetworks").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("PodMonitor", "d8-monitoring", "istio-ingressgateway").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("PrometheusRule", "d8-istio", "istio-alliance-dataplane-health").Exists()).To(BeTrue())
		})

		It("alliance-healthcheck must be deployed after the global sidecar injector", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			healthcheck := f.KubernetesResource("Deployment", "d8-istio", "alliance-healthcheck")
			Expect(healthcheck.Exists()).To(BeTrue())
			Expect(healthcheck.Field("metadata.annotations.werf\\.io/deploy-dependency-sidecar-injector").String()).To(Equal(
				"state=present,kind=MutatingWebhookConfiguration,group=admissionregistration.k8s.io,version=v1,name=d8-istio-sidecar-injector-global",
			))
			Expect(f.KubernetesGlobalResource("MutatingWebhookConfiguration", "d8-istio-sidecar-injector-global").Exists()).To(BeTrue())
		})
	})

	Context("Federation enabled with alliance.healthcheck.enabled set to false", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues+`
  apiVersions:
    - deckhouse.io/v1alpha1/SecurityPolicyException
`)
			f.ValuesSetFromYaml("global.enabledModules", `["operator-prometheus","operator-prometheus-crd","cert-manager","vertical-pod-autoscaler","cni-cilium"]`)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.25"]`)
			f.ValuesSetFromYaml("istio.internal.operatorVersionsToInstall", `["1.25"]`)
			f.ValuesSet("istio.federation.enabled", true)
			f.ValuesSet("istio.alliance.healthcheck.enabled", false)
			f.HelmRender()
		})

		It("Does not render alliance-healthcheck resources and disables capability env in metadata-exporter", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			Expect(f.KubernetesResource("Deployment", "d8-istio", "alliance-healthcheck").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("VerticalPodAutoscaler", "d8-istio", "alliance-healthcheck").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Service", "d8-istio", "alliance-healthcheck-aa-bb-cc").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("ServiceAccount", "d8-istio", "alliance-healthcheck").Exists()).To(BeFalse())
			Expect(f.KubernetesGlobalResource("ClusterRole", "d8:istio:alliance:healthcheck").Exists()).To(BeFalse())
			Expect(f.KubernetesGlobalResource("ClusterRoleBinding", "d8:istio:alliance:healthcheck").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("PodMonitor", "d8-monitoring", "alliance-healthcheck").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("PodDisruptionBudget", "d8-istio", "alliance-healthcheck").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("SecurityPolicyException", "d8-istio", "alliance-healthcheck-istio-init").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("PrometheusRule", "d8-istio", "istio-alliance-dataplane-health").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("PrometheusRule", "d8-istio", "istio-alliance").Exists()).To(BeTrue())

			Expect(f.KubernetesResource("Deployment", "d8-istio", "metadata-exporter").Exists()).To(BeTrue())
			Expect(exporterEnv(f, "ALLIANCE_HEALTHCHECK_ENABLED")).To(BeEmpty())
		})
	})

	Context("Two federations expose the same public service hostname", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.25"]`)
			f.ValuesSetFromYaml("istio.internal.operatorVersionsToInstall", `["1.25"]`)
			f.ValuesSet("istio.federation.enabled", true)
			f.ValuesSetFromYaml("istio.internal.federations", `
- name: cluster-a
  trustDomain: cluster.local
  spiffeEndpoint: https://cluster-a.example.com/spiffe-bundle-endpoint
  ingressGateways:
  - address: 1.1.1.1
    port: 15443
  publicServices:
  - hostname: my-svc.my-ns.svc.cluster.local
    ports:
    - name: http
      port: 8080
      protocol: HTTP
- name: cluster-b
  trustDomain: cluster.local
  spiffeEndpoint: https://cluster-b.example.com/spiffe-bundle-endpoint
  ingressGateways:
  - address: 2.2.2.2
    port: 15443
  publicServices:
  - hostname: my-svc.my-ns.svc.cluster.local
    ports:
    - name: http
      port: 8080
      protocol: HTTP
`)
			f.ValuesSetFromYaml("istio.internal.federationServiceEntries", `
- name: my-svc-my-ns-svc-cluster-local-9c8cbb5bc
  hostname: my-svc.my-ns.svc.cluster.local
  ports:
  - name: http
    port: 8080
    protocol: HTTP
  endpoints:
  - address: 1.1.1.1
    port: 15443
  - address: 2.2.2.2
    port: 15443
`)
			f.ValuesSetFromYaml("istio.internal.remotePublicMetadata", `
cluster-a:
  clusterUUID: uuid-a
  rootCA: ---ROOT CA A---
cluster-b:
  clusterUUID: uuid-b
  rootCA: ---ROOT CA B---
`)
			f.HelmRender()
		})

		It("should create a single merged ServiceEntry and DestinationRule with endpoints from both federations", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			se := f.KubernetesResource("ServiceEntry", "d8-istio", "my-svc-my-ns-svc-cluster-local-9c8cbb5bc")
			dr := f.KubernetesResource("DestinationRule", "d8-istio", "my-svc-my-ns-svc-cluster-local-9c8cbb5bc")

			Expect(se.Exists()).To(BeTrue())
			Expect(dr.Exists()).To(BeTrue())

			Expect(se.Field("spec.hosts.0").String()).To(Equal("my-svc.my-ns.svc.cluster.local"))
			Expect(se.Field("spec.ports").String()).To(MatchYAML(`
            - name: http
              number: 8080
              protocol: HTTP
            `))
			Expect(se.Field("spec.endpoints").String()).To(MatchYAML(`
            - address: 1.1.1.1
              ports:
                http: 15443
            - address: 2.2.2.2
              ports:
                http: 15443
            `))

			Expect(dr.Field("spec.host").String()).To(Equal("my-svc.my-ns.svc.cluster.local"))
			Expect(dr.Field("spec.trafficPolicy.tls.mode").String()).To(Equal("ISTIO_MUTUAL"))

			// Ensure no duplicate ServiceEntry with federation name prefix exists
			seA := f.KubernetesResource("ServiceEntry", "d8-istio", "cluster-a-my-svc-my-ns-svc-cluster-local")
			seB := f.KubernetesResource("ServiceEntry", "d8-istio", "cluster-b-my-svc-my-ns-svc-cluster-local")
			Expect(seA.Exists()).To(BeFalse())
			Expect(seB.Exists()).To(BeFalse())
		})
	})

	Context("Two federations with different hostnames", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.25"]`)
			f.ValuesSetFromYaml("istio.internal.operatorVersionsToInstall", `["1.25"]`)
			f.ValuesSet("istio.federation.enabled", true)
			f.ValuesSetFromYaml("istio.internal.federations", `
- name: cluster-a
  trustDomain: a.local
  spiffeEndpoint: https://cluster-a.example.com/spiffe-bundle-endpoint
  ingressGateways:
  - address: 1.1.1.1
    port: 15443
  publicServices:
  - hostname: svc-a.ns-a.svc.a.local
    ports:
    - name: http
      port: 8080
      protocol: HTTP
- name: cluster-b
  trustDomain: b.local
  spiffeEndpoint: https://cluster-b.example.com/spiffe-bundle-endpoint
  ingressGateways:
  - address: 2.2.2.2
    port: 15443
  publicServices:
  - hostname: svc-b.ns-b.svc.b.local
    ports:
    - name: grpc
      port: 9090
      protocol: HTTP2
`)
			f.ValuesSetFromYaml("istio.internal.federationServiceEntries", `
- name: svc-a-ns-a-svc-a-local-766f584864
  hostname: svc-a.ns-a.svc.a.local
  ports:
  - name: http
    port: 8080
    protocol: HTTP
  endpoints:
  - address: 1.1.1.1
    port: 15443
- name: svc-b-ns-b-svc-b-local-6d9f68f9b
  hostname: svc-b.ns-b.svc.b.local
  ports:
  - name: grpc
    port: 9090
    protocol: HTTP2
  endpoints:
  - address: 2.2.2.2
    port: 15443
`)
			f.ValuesSetFromYaml("istio.internal.remotePublicMetadata", `
cluster-a:
  clusterUUID: uuid-a
  rootCA: ---ROOT CA A---
cluster-b:
  clusterUUID: uuid-b
  rootCA: ---ROOT CA B---
`)
			f.HelmRender()
		})

		It("should create separate ServiceEntry and DestinationRule for each hostname", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			seA := f.KubernetesResource("ServiceEntry", "d8-istio", "svc-a-ns-a-svc-a-local-766f584864")
			drA := f.KubernetesResource("DestinationRule", "d8-istio", "svc-a-ns-a-svc-a-local-766f584864")
			seB := f.KubernetesResource("ServiceEntry", "d8-istio", "svc-b-ns-b-svc-b-local-6d9f68f9b")
			drB := f.KubernetesResource("DestinationRule", "d8-istio", "svc-b-ns-b-svc-b-local-6d9f68f9b")

			Expect(seA.Exists()).To(BeTrue())
			Expect(drA.Exists()).To(BeTrue())
			Expect(seB.Exists()).To(BeTrue())
			Expect(drB.Exists()).To(BeTrue())

			// Verify ServiceEntry A has only cluster-a endpoints
			Expect(seA.Field("spec.hosts.0").String()).To(Equal("svc-a.ns-a.svc.a.local"))
			Expect(seA.Field("spec.ports").String()).To(MatchYAML(`
            - name: http
              number: 8080
              protocol: HTTP
            `))
			Expect(seA.Field("spec.endpoints").String()).To(MatchYAML(`
            - address: 1.1.1.1
              ports:
                http: 15443
            `))

			// Verify ServiceEntry B has only cluster-b endpoints
			Expect(seB.Field("spec.hosts.0").String()).To(Equal("svc-b.ns-b.svc.b.local"))
			Expect(seB.Field("spec.ports").String()).To(MatchYAML(`
            - name: grpc
              number: 9090
              protocol: HTTP2
            `))
			Expect(seB.Field("spec.endpoints").String()).To(MatchYAML(`
            - address: 2.2.2.2
              ports:
                grpc: 15443
            `))

			// Verify no cross-contamination of endpoints
			Expect(len(seA.Field("spec.endpoints").Array())).To(Equal(1))
			Expect(len(seB.Field("spec.endpoints").Array())).To(Equal(1))
		})
	})

	Context("Cloud provider OpenStack", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.25"]`)
			f.ValuesSetFromYaml("istio.internal.operatorVersionsToInstall", `["1.25"]`)
			f.HelmRender()
		})
		It("CLOUD_PLATFORM proxy metadata should be 'none'", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			istio := f.KubernetesResource("Istio", "d8-istio", "v1x25")
			Expect(istio.Exists()).To(BeTrue())
			Expect(istio.Field("spec.values.meshConfig.defaultConfig.proxyMetadata.CLOUD_PLATFORM").String()).To(Equal("none"))
		})
	})

	Context("Cloud provider AWS", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSet("global.clusterConfiguration.cloud.provider", "AWS")
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.25"]`)
			f.ValuesSetFromYaml("istio.internal.operatorVersionsToInstall", `["1.25"]`)
			f.HelmRender()
		})
		It("CLOUD_PLATFORM proxy metadata should be 'aws'", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			istio := f.KubernetesResource("Istio", "d8-istio", "v1x25")
			Expect(istio.Exists()).To(BeTrue())
			Expect(istio.Field("spec.values.meshConfig.defaultConfig.proxyMetadata.CLOUD_PLATFORM").String()).To(Equal("aws"))
		})
	})

	Context("There are some multiclusters, multiclustersNeedIngressGateway = true", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.25"]`)
			f.ValuesSetFromYaml("istio.internal.operatorVersionsToInstall", `["1.25"]`)
			f.ValuesSet("istio.multicluster.enabled", true)
			f.ValuesSet("istio.internal.multiclustersNeedIngressGateway", true)
			f.ValuesSetFromYaml("istio.internal.multiclusters", `
- name: neighbour-0
  apiHost: remote.api.example.com
  apiJWT: aAaA.bBbB.CcCc
  enableIngressGateway: true
  insecureSkipVerify: false
  ingressGateways:
  - address: 1.1.1.1
    port: 123
  metadataExporterCA: |
    -----BEGIN CERTIFICATE-----
    MIIFDTCCAvWgAwIBAgIURb+L4dH5qv53ZSD/tBRSdq37Go4wDQYJKoZIhvcNAQEL
    BQAwFjEUMBIGA1UEAwwLY3VzdG9tLXJvb3QwHhcNMjQxMTI1MTUyNzMwWhcNMzQx
    MTIzMTUyNzMwWjAWMRQwEgYDVQQDDAtjdXN0b20tcm9vdDCCAiIwDQYJKoZIhvcN
    AQEBBQADggIPADCCAgoCggIBAJ4BNx4E5e9EHzVIrz373AOanQsOMGBw/SxzfiPe
    9PlNtvG9YXMtYljsonbZI420b8E8yWCE+EzRj0Xut8ypn1uB7+PvVUgb2TChHnWv
    6CvEhiyCBquOGKa2nKvMlov5SGscj/CUyj+xDxvoTvPWo1UxWvjjhC7zTG5BGiBx
    ltBJb2oKsgg3zDG74X4htBNW/QMuxYps9mTNuwI6970eqEZ81x43+66hGWSnyd3Y
    3fz8S/EqKz3EvPFUN44oMiVRNVJq6q3r01tQjmGQ+hztpQZM4TZSZUAzqKfRqXuz
    GtxhYzQDPt2/aPWLU2yKDig9bneu4lMChDDnowk1XHkOOZK4Q5eQ2AcM0tOl37F2
    r34VmEGDbZ89o314EPfU8k9vNcGiSICxknW0LDdQXxF/k8FXmrTIgcEQsFTkVrPK
    H6UpSUvJZfU4LV6Li3/Xza+QUNGTlmq8RrE1tzEdFJfXbdHybhofIqjDctA0tlt7
    FpPjFe9CTB2SdqtmJO7ZssIJ1JITxTl9L7Z2BPyjFpX3zwRRA0mJH27jrW6Mx3Mm
    uHvOgrqp9D85IZI9QWsYuta/kKufSHhHYberWZPt3GrLAdQm1xCpTgu9cIQmUi0y
    oT4GPK54wmEXyUc0HidxJAGzIBlujUGrOn05mpw6VQpOfejTz5xqbvZAFhUG0Qqv
    gCeHAgMBAAGjUzBRMB0GA1UdDgQWBBS8/sU+MI1T80lnnRY7nVrZKJ1+WTAfBgNV
    HSMEGDAWgBS8/sU+MI1T80lnnRY7nVrZKJ1+WTAPBgNVHRMBAf8EBTADAQH/MA0G
    CSqGSIb3DQEBCwUAA4ICAQA8Ve8J1C9HMZw66INmYanyCSgYl5IeC7Qx7ot2ax4Y
    oxrBH1hV5pEDo8PQUMONQiEUu0HL+QO6yZEX1Dqbb2lIvGkZvZDOuZnQLuyWvSEt
    NuAbJrQMyFVpxftKt9aVL0I/NKDYkJvCWbI/PaeXd49HyU759HS7nurXu4uGSjGa
    YBdr0HYAseT2kEY5fPg9j09oWLYFEgjByWVGcLIwZZ1z14D68omfMa/kksBOtWnP
    SJIDmFZH+B85yY+w6yKb9/RfC7D7LYCETg+gIImuEyIqzLk5D4zGEvV/I99YwJSI
    mkzKIJ/4gkAVNqGTUZ6MBu7lCOcBLeQkcrViJEDL6ZMkmEyeT0zrvn+McSl5qw/x
    UNAW5/jQhyM/V4tAcGqJjBxI9cQbT4+FbDwwd9jQ5u4YQplEP5JLKPUG1hKCKdk6
    hNBAEwcIPz3iH+hEKZAvVnblfZKxpIMHeLtxmf8K/2JvJVTJnHmYxvK34A+XhErd
    8AyIVpdSYwV1NsSTgMHPdPePZA+H3mRQOtTt1ad8lEg2Lakxtun7kQO61K5yTXcN
    /QP7w+GMvdsqQm8EoqDXPz8Cfno+it942Reb2zmDGrGfh+/inoM/8ACvhNAz4Qyc
    ejEkdtt+SM9ao/txR3M/3t/IiAyY9lGT+N3VePEo6UNyfSRdSCT3c4Y/NUs4yXHS
    tQ==
    -----END CERTIFICATE-----
  networkName: network-neigh-0-cluster-id
  clusterID: neigh-0-cluster-id
  rootCA: ---ROOT CA---
  spiffeEndpoint: https://some-proper-host/spiffe-bundle-endpoint
`)
			f.ValuesSetFromYaml("istio.internal.remotePublicMetadata", `
neighbour-0:
  clusterUUID: r-e-m-o-t-e
  rootCA: ---ROOT CA---
`)
			f.HelmRender()
		})

		It("ServiceEntry and DestinationRule must be created, metadata-exporter and ingressgateway must be deployed", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			mwh := f.KubernetesGlobalResource("MutatingWebhookConfiguration", "d8-istio-sidecar-injector-global")
			Expect(mwh.Exists()).To(BeTrue())
			Expect(len(mwh.Field("webhooks").Array())).To(Equal(4))

			kubeconfigSecret := f.KubernetesResource("Secret", "d8-istio", "istio-remote-secret-neighbour-0")
			Expect(kubeconfigSecret.Exists()).To(BeTrue())
			Expect(kubeconfigSecret.Field(`metadata.annotations.networking\.istio\.io/cluster`).String()).To(Equal("neigh-0-cluster-id"))
			Expect(kubeconfigSecret.Field("data.neigh-0-cluster-id").Exists()).To(BeTrue())
			Expect(kubeconfigSecret.Field("data.neighbour-0").Exists()).To(BeFalse())
			renderedKubeconfig, _ := base64.StdEncoding.DecodeString(kubeconfigSecret.Field("data.neigh-0-cluster-id").String())
			Expect(renderedKubeconfig).To(MatchYAML(`
apiVersion: v1
kind: Config
clusters:
- cluster:
    server: https://remote.api.example.com
    insecure-skip-tls-verify: false
    certificate-authority-data: LS0tLS1CRUdJTiBDRVJUSUZJQ0FURS0tLS0tCk1JSUZEVENDQXZXZ0F3SUJBZ0lVUmIrTDRkSDVxdjUzWlNEL3RCUlNkcTM3R280d0RRWUpLb1pJaHZjTkFRRUwKQlFBd0ZqRVVNQklHQTFVRUF3d0xZM1Z6ZEc5dExYSnZiM1F3SGhjTk1qUXhNVEkxTVRVeU56TXdXaGNOTXpReApNVEl6TVRVeU56TXdXakFXTVJRd0VnWURWUVFEREF0amRYTjBiMjB0Y205dmREQ0NBaUl3RFFZSktvWklodmNOCkFRRUJCUUFEZ2dJUEFEQ0NBZ29DZ2dJQkFKNEJOeDRFNWU5RUh6VklyejM3M0FPYW5Rc09NR0J3L1N4emZpUGUKOVBsTnR2RzlZWE10WWxqc29uYlpJNDIwYjhFOHlXQ0UrRXpSajBYdXQ4eXBuMXVCNytQdlZVZ2IyVENoSG5Xdgo2Q3ZFaGl5Q0JxdU9HS2Eybkt2TWxvdjVTR3Njai9DVXlqK3hEeHZvVHZQV28xVXhXdmpqaEM3elRHNUJHaUJ4Cmx0QkpiMm9Lc2dnM3pERzc0WDRodEJOVy9RTXV4WXBzOW1UTnV3STY5NzBlcUVaODF4NDMrNjZoR1dTbnlkM1kKM2Z6OFMvRXFLejNFdlBGVU40NG9NaVZSTlZKcTZxM3IwMXRRam1HUStoenRwUVpNNFRaU1pVQXpxS2ZScVh1egpHdHhoWXpRRFB0Mi9hUFdMVTJ5S0RpZzlibmV1NGxNQ2hERG5vd2sxWEhrT09aSzRRNWVRMkFjTTB0T2wzN0YyCnIzNFZtRUdEYlo4OW8zMTRFUGZVOGs5dk5jR2lTSUN4a25XMExEZFFYeEYvazhGWG1yVElnY0VRc0ZUa1ZyUEsKSDZVcFNVdkpaZlU0TFY2TGkzL1h6YStRVU5HVGxtcThSckUxdHpFZEZKZlhiZEh5YmhvZklxakRjdEEwdGx0NwpGcFBqRmU5Q1RCMlNkcXRtSk83WnNzSUoxSklUeFRsOUw3WjJCUHlqRnBYM3p3UlJBMG1KSDI3anJXNk14M01tCnVIdk9ncnFwOUQ4NUlaSTlRV3NZdXRhL2tLdWZTSGhIWWJlcldaUHQzR3JMQWRRbTF4Q3BUZ3U5Y0lRbVVpMHkKb1Q0R1BLNTR3bUVYeVVjMEhpZHhKQUd6SUJsdWpVR3JPbjA1bXB3NlZRcE9mZWpUejV4cWJ2WkFGaFVHMFFxdgpnQ2VIQWdNQkFBR2pVekJSTUIwR0ExVWREZ1FXQkJTOC9zVStNSTFUODBsbm5SWTduVnJaS0oxK1dUQWZCZ05WCkhTTUVHREFXZ0JTOC9zVStNSTFUODBsbm5SWTduVnJaS0oxK1dUQVBCZ05WSFJNQkFmOEVCVEFEQVFIL01BMEcKQ1NxR1NJYjNEUUVCQ3dVQUE0SUNBUUE4VmU4SjFDOUhNWnc2NklObVlhbnlDU2dZbDVJZUM3UXg3b3QyYXg0WQpveHJCSDFoVjVwRURvOFBRVU1PTlFpRVV1MEhMK1FPNnlaRVgxRHFiYjJsSXZHa1p2WkRPdVpuUUx1eVd2U0V0Ck51QWJKclFNeUZWcHhmdEt0OWFWTDBJL05LRFlrSnZDV2JJL1BhZVhkNDlIeVU3NTlIUzdudXJYdTR1R1NqR2EKWUJkcjBIWUFzZVQya0VZNWZQZzlqMDlvV0xZRkVnakJ5V1ZHY0xJd1paMXoxNEQ2OG9tZk1hL2trc0JPdFduUApTSklEbUZaSCtCODV5WSt3NnlLYjkvUmZDN0Q3TFlDRVRnK2dJSW11RXlJcXpMazVENHpHRXZWL0k5OVl3SlNJCm1rektJSi80Z2tBVk5xR1RVWjZNQnU3bENPY0JMZVFrY3JWaUpFREw2Wk1rbUV5ZVQwenJ2bitNY1NsNXF3L3gKVU5BVzUvalFoeU0vVjR0QWNHcUpqQnhJOWNRYlQ0K0ZiRHd3ZDlqUTV1NFlRcGxFUDVKTEtQVUcxaEtDS2RrNgpoTkJBRXdjSVB6M2lIK2hFS1pBdlZuYmxmWkt4cElNSGVMdHhtZjhLLzJKdkpWVEpuSG1ZeHZLMzRBK1hoRXJkCjhBeUlWcGRTWXdWMU5zU1RnTUhQZFBlUFpBK0gzbVJRT3RUdDFhZDhsRWcyTGFreHR1bjdrUU82MUs1eVRYY04KL1FQN3crR012ZHNxUW04RW9xRFhQejhDZm5vK2l0OTQyUmViMnptREdyR2ZoKy9pbm9NLzhBQ3ZoTkF6NFF5YwplakVrZHR0K1NNOWFvL3R4UjNNLzN0L0lpQXlZOWxHVCtOM1ZlUEVvNlVOeWZTUmRTQ1QzYzRZL05VczR5WEhTCnRRPT0KLS0tLS1FTkQgQ0VSVElGSUNBVEUtLS0tLQo=
  name: neigh-0-cluster-id
contexts:
- context:
    cluster: neigh-0-cluster-id
    user: neigh-0-cluster-id
  name: neigh-0-cluster-id
current-context: neigh-0-cluster-id
preferences: {}
users:
- name: neigh-0-cluster-id
  user:
    token: aAaA.bBbB.CcCc
`))

			Expect(f.KubernetesResource("Deployment", "d8-istio", "api-proxy").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("VerticalPodAutoscaler", "d8-istio", "api-proxy").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("Ingress", "d8-istio", "api-proxy").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("Service", "d8-istio", "api-proxy").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("ServiceAccount", "d8-istio", "multicluster-api-proxy").Exists()).To(BeTrue())
			Expect(f.KubernetesGlobalResource("ClusterRole", "d8:istio:multicluster:api-proxy").Exists()).To(BeTrue())
			Expect(f.KubernetesGlobalResource("ClusterRoleBinding", "d8:istio:multicluster:api-proxy").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("Role", "d8-istio", "multicluster:api-proxy").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("RoleBinding", "d8-istio", "multicluster:api-proxy").Exists()).To(BeTrue())

			Expect(f.KubernetesResource("Deployment", "d8-istio", "metadata-exporter").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("VerticalPodAutoscaler", "d8-istio", "metadata-exporter").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("Ingress", "d8-istio", "metadata-exporter").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("Service", "d8-istio", "metadata-exporter").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("ServiceAccount", "d8-istio", "alliance-metadata-exporter").Exists()).To(BeTrue())
			Expect(f.KubernetesGlobalResource("ClusterRole", "d8:istio:alliance:metadata-exporter").Exists()).To(BeTrue())
			Expect(f.KubernetesGlobalResource("ClusterRoleBinding", "d8:istio:alliance:metadata-exporter").Exists()).To(BeTrue())
			Expect(exporterEnv(f, "INGRESS_GATEWAY_ENABLED")).To(Equal("true"))
			Expect(exporterEnv(f, "AMBIENT_GATEWAY_ENABLED")).To(BeEmpty())

			Expect(f.KubernetesResource("DaemonSet", "d8-istio", "ingressgateway").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("VerticalPodAutoscaler", "d8-istio", "ingressgateway").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("Gateway", "d8-istio", "ingressgateway").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("Service", "d8-istio", "ingressgateway").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("ServiceAccount", "d8-istio", "alliance-ingressgateway").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("Role", "d8-istio", "alliance:ingressgateway").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("RoleBinding", "d8-istio", "alliance:ingressgateway").Exists()).To(BeTrue())

			secretRemoteMetadata := f.KubernetesResource("Secret", "d8-istio", "d8-remote-clusters-public-metadata")
			Expect(secretRemoteMetadata.Exists()).To(BeTrue())
			Expect(secretRemoteMetadata.Field("data.remote-public-metadata\\.json").String()).To(Equal(
				"eyJuZWlnaGJvdXItMCI6eyJjbHVzdGVyVVVJRCI6InItZS1tLW8tdC1lIiwicm9vdENBIjoiLS0tUk9PVCBDQS0tLSJ9fQ==",
			))

			istio := f.KubernetesResource("Istio", "d8-istio", "v1x25")
			Expect(istio.Exists()).To(BeTrue())
			Expect(istio.Field("spec.values.meshConfig.caCertificates").String()).To(MatchYAML(`
- pem: "---ROOT CA---"
  trustDomains:
  - my.domain
`))
			Expect(istio.Field("spec.values.global.meshNetworks").String()).To(MatchYAML(`
network-neigh-0-cluster-id:
  endpoints:
  - fromRegistry: neigh-0-cluster-id
  - fromRegistry: neighbour-0
  gateways:
  - address: 1.1.1.1
    port: 123
`))
			Expect(f.KubernetesResource("PodMonitor", "d8-monitoring", "istio-ingressgateway").Exists()).To(BeTrue())

			// The ambient east-west gateway is a separate workload: multicluster alone is
			// not enough, ambient must be on and multicluster.mode must be Ambient.
			Expect(f.KubernetesResource("DaemonSet", "d8-istio", "ambientgateway").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Service", "d8-istio", "ambientgateway").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("ServiceAccount", "d8-istio", "alliance-ambientgateway").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("VerticalPodAutoscaler", "d8-istio", "ambientgateway").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("PodMonitor", "d8-monitoring", "istio-ambientgateway").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Gateway", "d8-istio", "ambientgateway-remote-neigh-0-cluster-id").Exists()).To(BeFalse())
		})
		It("uses the annotations that replace configuration snippets when the ingress-nginx module is v1.3.0 or newer", func() {
			f.ValuesSet("global.discovery.ingressNginxAnnotationsVersion", "1.3.0")
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			apiProxy := f.KubernetesResource("Ingress", "d8-istio", "api-proxy")
			Expect(apiProxy.Field("metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/proxy-ssl-use-controller-certificate").String()).To(Equal("true"))
			Expect(apiProxy.Field("metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/configuration-snippet").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Ingress", "d8-istio", "metadata-exporter").Field("metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/configuration-snippet").Exists()).To(BeFalse())
		})

		It("keeps the configuration snippets while the ingress-nginx module version is not discovered", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			apiProxy := f.KubernetesResource("Ingress", "d8-istio", "api-proxy")
			Expect(apiProxy.Field("metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/configuration-snippet").String()).To(ContainSubstring("proxy_ssl_certificate /etc/nginx/ssl/client.crt;"))
			Expect(apiProxy.Field("metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/proxy-ssl-use-controller-certificate").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Ingress", "d8-istio", "metadata-exporter").Field("metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/configuration-snippet").Exists()).To(BeTrue())
		})
	})

	Context("istiod with default resourcesManagement configuration", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.25"]`)
			f.HelmRender()
		})

		It("renders default pilot resources and VPA policy", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			istio := f.KubernetesResource("Istio", "d8-istio", "v1x25")
			Expect(istio.Exists()).To(BeTrue())
			Expect(istio.Field("spec.values.pilot.resources").String()).To(MatchYAML(`
requests:
  cpu: 50m
  memory: 256Mi
  ephemeral-storage: 50Mi
limits: {}
`))
			vpa := f.KubernetesResource("VerticalPodAutoscaler", "d8-istio", "istiod-v1x25")
			Expect(vpa.Field("spec").String()).To(MatchYAML(`
targetRef:
  apiVersion: apps/v1
  kind: Deployment
  name: istiod-v1x25
updatePolicy:
  updateMode: InPlaceOrRecreate
resourcePolicy:
  containerPolicies:
  - containerName: discovery
    maxAllowed:
      cpu: "2"
      memory: "2Gi"
    minAllowed:
      cpu: "50m"
      memory: "256Mi"
    controlledValues: RequestsAndLimits
`))
		})
	})

	Context("istiod with controlPlane custom static resourcesManagement configuration", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.25"]`)
			f.ValuesSetFromYaml("istio.controlPlane.resourcesManagement", `
mode: Static
static:
  requests:
    cpu: 11m
    memory: 22Mi
  limits:
    cpu: "33"
    memory: 44Gi
`)
			f.HelmRender()
		})

		It("renders static pilot resources and disables VPA updates", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			istio := f.KubernetesResource("Istio", "d8-istio", "v1x25")
			Expect(istio.Exists()).To(BeTrue())
			Expect(istio.Field("spec.values.pilot.resources").String()).To(MatchYAML(`
requests:
  cpu: 11m
  memory: 22Mi
  ephemeral-storage: 50Mi
limits:
  cpu: "33"
  memory: 44Gi
`))
			vpa := f.KubernetesResource("VerticalPodAutoscaler", "d8-istio", "istiod-v1x25")
			Expect(vpa.Field("spec").String()).To(MatchYAML(`
targetRef:
  apiVersion: apps/v1
  kind: Deployment
  name: istiod-v1x25
updatePolicy:
  updateMode: "Off"
`))
		})
	})

	Context("istiod with sidecar not use custom static resourcesManagement configuration", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.25"]`)
			f.HelmRender()
		})

		It("omits sidecar resources", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			istio := f.KubernetesResource("Istio", "d8-istio", "v1x25")
			Expect(istio.Exists()).To(BeTrue())
			Expect(istio.Field("spec.values.global.proxy.resources").Exists()).To(BeFalse())
		})
	})

	Context("istiod with sidecar custom static resourcesManagement configuration", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.25"]`)
			f.ValuesSetFromYaml("istio.sidecar.resourcesManagement", `
mode: Static
static:
  requests:
    cpu: 200m
    memory: 256Mi
  limits:
    memory: 2Gi
`)
			f.HelmRender()
		})

		It("renders custom static sidecar resources", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			istio := f.KubernetesResource("Istio", "d8-istio", "v1x25")
			Expect(istio.Exists()).To(BeTrue())
			Expect(istio.Field("spec.values.global.proxy.resources").String()).To(MatchYAML(`
requests:
  cpu: 200m
  memory: 256Mi
limits:
  memory: 2Gi
`))
		})
	})

	Context("istiod with custom vpa resourcesManagement configuration case #1", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.25"]`)
			f.ValuesSetFromYaml("istio.controlPlane.resourcesManagement", `
mode: VPA
vpa:
  mode: Initial
  cpu:
    min: 101m
    max: 1
    limitRatio: 2.5
  memory:
    min: 512Mi
    max: 5Gi
    limitRatio: 2.5
`)
			f.HelmRender()
		})

		It("renders initial VPA policy and corresponding pilot resources", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			istio := f.KubernetesResource("Istio", "d8-istio", "v1x25")
			Expect(istio.Exists()).To(BeTrue())
			Expect(istio.Field("spec.values.pilot.resources").String()).To(MatchYAML(`
limits:
  cpu: 253m
  memory: "1342177280"
requests:
  ephemeral-storage: 50Mi
  cpu: 101m
  memory: 512Mi
`))
			vpa := f.KubernetesResource("VerticalPodAutoscaler", "d8-istio", "istiod-v1x25")
			Expect(vpa.Field("spec").String()).To(MatchYAML(`
targetRef:
  apiVersion: apps/v1
  kind: Deployment
  name: istiod-v1x25
resourcePolicy:
  containerPolicies:
  - containerName: discovery
    controlledValues: RequestsAndLimits
    maxAllowed:
      cpu: "1"
      memory: 5Gi
    minAllowed:
      cpu: 101m
      memory: 512Mi
updatePolicy:
  updateMode: Initial
`))
		})
	})

	Context("istiod with custom vpa resourcesManagement configuration case #2", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.25"]`)
			f.ValuesSetFromYaml("istio.controlPlane.resourcesManagement", `
mode: VPA
vpa:
  mode: Initial
  cpu:
    min: 3
    max: 5
    limitRatio: 2.5
  memory:
    min: "333"
    max: 7Gi
    limitRatio: 2.5
`)
			f.HelmRender()
		})

		It("renders VPA policy and pilot resources for whole-number quantities", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			istio := f.KubernetesResource("Istio", "d8-istio", "v1x25")
			Expect(istio.Exists()).To(BeTrue())
			Expect(istio.Field("spec.values.pilot.resources").String()).To(MatchYAML(`
limits:
  cpu: 7500m
  memory: "833"
requests:
  ephemeral-storage: 50Mi
  cpu: "3"
  memory: "333"
`))
			vpa := f.KubernetesResource("VerticalPodAutoscaler", "d8-istio", "istiod-v1x25")
			Expect(vpa.Field("spec").String()).To(MatchYAML(`
targetRef:
  apiVersion: apps/v1
  kind: Deployment
  name: istiod-v1x25
resourcePolicy:
  containerPolicies:
  - containerName: discovery
    controlledValues: RequestsAndLimits
    maxAllowed:
      cpu: "5"
      memory: 7Gi
    minAllowed:
      cpu: "3"
      memory: "333"
updatePolicy:
  updateMode: Initial
`))
		})
	})

	Context("istiod with custom controlPlane.extraEnvs", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.25","1.27"]`)
			f.ValuesSetFromYaml("istio.controlPlane.extraEnvs", `
GODEBUG: "gctrace=1"
MY_VAR: "myvalue"
`)
			f.HelmRender()
		})

		It("adds custom env vars to operator-backed and operator-free istiod", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			By("adding custom and reserved variables to the 1.25 Sail Operator resource")
			istioV25 := f.KubernetesResource("Istio", "d8-istio", "v1x25")
			Expect(istioV25.Exists()).To(BeTrue())
			Expect(istioV25.Field("spec.values.pilot.env.GODEBUG").String()).To(Equal("gctrace=1"))
			Expect(istioV25.Field("spec.values.pilot.env.MY_VAR").String()).To(Equal("myvalue"))
			Expect(istioV25.Field("spec.values.pilot.env.ISTIO_MULTIROOT_MESH").String()).To(Equal("true"))
			Expect(istioV25.Field("spec.values.pilot.env.ENABLE_ENHANCED_RESOURCE_SCOPING").String()).To(Equal("true"))

			By("adding custom variables to the directly rendered 1.27 deployment")
			deploymentV27 := f.KubernetesResource("Deployment", "d8-istio", "istiod-v1x27")
			Expect(deploymentV27.Exists()).To(BeTrue())
			envValues := make(map[string]string)
			for _, env := range deploymentV27.Field("spec.template.spec.containers.0.env").Array() {
				if env.Get("value").Exists() {
					envValues[env.Get("name").String()] = env.Get("value").String()
				}
			}
			Expect(envValues).To(HaveKeyWithValue("GODEBUG", "gctrace=1"))
			Expect(envValues).To(HaveKeyWithValue("MY_VAR", "myvalue"))
		})
	})

	Context("1.25 sidecar injector templates", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.25"]`)
			f.ValuesSetFromYaml("istio.internal.operatorVersionsToInstall", `["1.25"]`)
			f.HelmRender()
		})

		It("renders a d8-hold template that skips native sidecars", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			istioV25 := f.KubernetesResource("Istio", "d8-istio", "v1x25")
			Expect(istioV25.Exists()).To(BeTrue())
			d8HoldTemplate := istioV25.Field("spec.values.sidecarInjectorWebhook.templates.d8-hold-istio-proxy-termination-until-application-stops").String()
			Expect(d8HoldTemplate).To(ContainSubstring("sidecar.istio.io/nativeSidecar"))
			Expect(d8HoldTemplate).To(ContainSubstring(`env "ENABLE_NATIVE_SIDECARS"`))
			Expect(d8HoldTemplate).To(ContainSubstring("drain_listeners?inboundonly&graceful&skip_exit"))
		})
	})

	Context("ingress gateway controller with inlet NodePort is enabled", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.ingressControllers", `
- name: nodeport-test
  spec:
    ingressGatewayClass: np
    inlet: NodePort
    nodePort:
      httpPort: 30080
      httpsPort: 30443
    resourcesRequests:
      mode: VPA
`)
			f.HelmRender()
		})

		It("", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(f.KubernetesResource("serviceaccount", "d8-ingress-istio", "ingress-gateway-controller").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("role", "d8-ingress-istio", "istio:ingress-gateway-controller").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("rolebinding", "d8-ingress-istio", "istio:ingress-gateway-controller").Exists()).To(BeTrue())

			ingressVpa := f.KubernetesResource("verticalpodautoscaler", "d8-ingress-istio", "ingress-gateway-controller-nodeport-test")
			ingressDs := f.KubernetesResource("daemonset", "d8-ingress-istio", "ingress-gateway-controller-nodeport-test")
			ingressSvc := f.KubernetesResource("service", "d8-ingress-istio", "ingress-gateway-controller-nodeport-test")
			Expect(ingressVpa.Exists()).To(BeTrue())
			Expect(ingressDs.Exists()).To(BeTrue())
			Expect(ingressSvc.Exists()).To(BeTrue())

			Expect(ingressVpa.Field("spec.updatePolicy.updateMode").String()).To(Equal("Initial"))
			Expect(ingressVpa.Field("spec.resourcePolicy").String()).To(MatchJSON(`{"containerPolicies":[{"containerName":"istio-proxy","controlledValues":"RequestsAndLimits","maxAllowed":{"cpu":"1000m","memory":"2048Mi"},"minAllowed":{"cpu":"100m","memory":"128Mi"}}]}`))

			Expect(ingressDs.Field("metadata.labels").String()).To(MatchJSON(`{"app":"ingress-gateway-controller","heritage":"deckhouse","instance":"nodeport-test","istio":"ingressgateway","istio.deckhouse.io/ingress-gateway-class":"np","istio.io/dataplane-mode":"none","module":"istio"}`))

			Expect(ingressSvc.Field("spec.type").String()).To(Equal("NodePort"))
		})
	})
	Context("ingress gateway controller with inlet LoadBalancer is enabled", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.ingressControllers", `
- name: loadbalancer-test
  spec:
    ingressGatewayClass: lb
    inlet: LoadBalancer
    loadBalancer:
      annotations:
        aaa: bbb
    resourcesRequests:
      mode: Static
`)
			f.HelmRender()
		})

		It("", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(f.KubernetesResource("serviceaccount", "d8-ingress-istio", "ingress-gateway-controller").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("role", "d8-ingress-istio", "istio:ingress-gateway-controller").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("rolebinding", "d8-ingress-istio", "istio:ingress-gateway-controller").Exists()).To(BeTrue())

			ingressVpa := f.KubernetesResource("verticalpodautoscaler", "d8-ingress-istio", "ingress-gateway-controller-loadbalancer-test")
			ingressDs := f.KubernetesResource("daemonset", "d8-ingress-istio", "ingress-gateway-controller-loadbalancer-test")
			ingressSvc := f.KubernetesResource("service", "d8-ingress-istio", "ingress-gateway-controller-loadbalancer-test")
			// Static mode does not render a VPA.
			Expect(ingressVpa.Exists()).To(BeFalse())
			Expect(ingressDs.Field("spec.template.spec.containers.0.resources.requests").String()).To(MatchJSON(`{"cpu":"100m","memory":"128Mi","ephemeral-storage":"60Mi"}`))
			Expect(ingressDs.Exists()).To(BeTrue())
			Expect(ingressSvc.Exists()).To(BeTrue())

			Expect(ingressDs.Field("metadata.labels").String()).To(MatchJSON(`{"app":"ingress-gateway-controller","heritage":"deckhouse","instance":"loadbalancer-test","istio":"ingressgateway","istio.deckhouse.io/ingress-gateway-class":"lb","istio.io/dataplane-mode":"none","module":"istio"}`))

			Expect(ingressSvc.Field("metadata.annotations").String()).To(MatchJSON(`{ "aaa": "bbb" }`))
			Expect(ingressSvc.Field("spec.type").String()).To(Equal("LoadBalancer"))
			Expect(ingressSvc.Field("spec.loadBalancerClass").Exists()).To(BeFalse())
		})
	})
	Context("ingress gateway controller with inlet LoadBalancer and loadBalancerClass is enabled", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.ingressControllers", `
- name: loadbalancerclass-test
  spec:
    ingressGatewayClass: lbc
    inlet: LoadBalancer
    loadBalancer:
      loadBalancerClass: my-lb-class
    resourcesRequests:
      mode: Static
`)
			f.HelmRender()
		})

		It("should render the service with spec.loadBalancerClass", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			ingressSvc := f.KubernetesResource("service", "d8-ingress-istio", "ingress-gateway-controller-loadbalancerclass-test")
			Expect(ingressSvc.Exists()).To(BeTrue())

			Expect(ingressSvc.Field("spec.type").String()).To(Equal("LoadBalancer"))
			Expect(ingressSvc.Field("spec.loadBalancerClass").String()).To(Equal("my-lb-class"))
		})
	})
	Context("ingress gateway controller with inlet HostPort is enabled", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.ingressControllers", `
- name: hostport-test
  spec:
    ingressGatewayClass: hp
    inlet: HostPort
    hostPort:
      httpPort: 80
      httpsPort: 443
`)
			f.HelmRender()
		})

		It("", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(f.KubernetesResource("serviceaccount", "d8-ingress-istio", "ingress-gateway-controller").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("role", "d8-ingress-istio", "istio:ingress-gateway-controller").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("rolebinding", "d8-ingress-istio", "istio:ingress-gateway-controller").Exists()).To(BeTrue())

			ingressVpa := f.KubernetesResource("verticalpodautoscaler", "d8-ingress-istio", "ingress-gateway-controller-hostport-test")
			ingressDs := f.KubernetesResource("daemonset", "d8-ingress-istio", "ingress-gateway-controller-hostport-test")
			ingressSvc := f.KubernetesResource("service", "d8-ingress-istio", "ingress-gateway-controller-hostport-test")
			// Omitted resourcesRequests uses the built-in VPA defaults.
			Expect(ingressVpa.Exists()).To(BeTrue())
			Expect(ingressVpa.Field("spec.updatePolicy.updateMode").String()).To(Equal("Initial"))
			Expect(ingressDs.Field("spec.template.spec.containers.0.resources.requests").String()).To(MatchJSON(`{"cpu":"100m","memory":"128Mi","ephemeral-storage":"60Mi"}`))
			Expect(ingressDs.Exists()).To(BeTrue())
			Expect(ingressSvc.Exists()).To(BeTrue())

			Expect(ingressDs.Field("metadata.labels").String()).To(MatchJSON(`{"app":"ingress-gateway-controller","heritage":"deckhouse","instance":"hostport-test","istio":"ingressgateway","istio.deckhouse.io/ingress-gateway-class":"hp","istio.io/dataplane-mode":"none","module":"istio"}`))
			Expect(ingressDs.Field("spec.template.metadata.labels").String()).To(MatchJSON(`{"app":"ingress-gateway-controller","heritage":"deckhouse","instance":"hostport-test","istio":"ingressgateway","istio.deckhouse.io/ingress-gateway-class":"hp","istio.io/dataplane-mode":"none","module":"istio","security.deckhouse.io/security-policy-exception":"ingress-gateway-controller","sidecar.istio.io/inject":"false"}`))
			istioProxyContainer := ingressDs.Field("spec.template.spec.containers").Array()
			Expect(len(istioProxyContainer)).To(Equal(1))
			Expect((istioProxyContainer[0].Get("ports"))).To(MatchJSON(`[
{"containerPort":8080,"hostPort":80,"name":"http","protocol":"TCP"},
{"containerPort":8443,"hostPort":443,"name":"https","protocol":"TCP"},
{"containerPort":15020,"name":"metrics","protocol":"TCP"},
{"containerPort":15090,"name":"http-envoy-prom","protocol":"TCP"},
{"containerPort":15021,"name":"status-port","protocol":"TCP"},
{"containerPort":15012,"name":"tls-istiod","protocol":"TCP"}
]`))

			Expect(ingressSvc.Field("spec.type").String()).To(Equal("ClusterIP"))
		})
	})

	Context("ingress gateway controller with networkTopology.numTrustedProxies", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.ingressControllers", `
- name: xff-test
  spec:
    ingressGatewayClass: xff
    inlet: LoadBalancer
    networkTopology:
      numTrustedProxies: 2
`)
			f.HelmRender()
		})

		It("renders the proxy.istio.io/config annotation with numTrustedProxies", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			ingressDs := f.KubernetesResource("daemonset", "d8-ingress-istio", "ingress-gateway-controller-xff-test")
			Expect(ingressDs.Exists()).To(BeTrue())
			Expect(ingressDs.Field("spec.template.metadata.annotations").Get(`proxy\.istio\.io/config`).String()).
				To(MatchJSON(`{"gatewayTopology":{"numTrustedProxies":2}}`))
		})
	})

	Context("ingress gateway controller with networkTopology.numTrustedProxies set to 0", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.ingressControllers", `
- name: xff-zero-test
  spec:
    ingressGatewayClass: xff0
    inlet: LoadBalancer
    networkTopology:
      numTrustedProxies: 0
`)
			f.HelmRender()
		})

		It("renders numTrustedProxies even when it is zero", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			ingressDs := f.KubernetesResource("daemonset", "d8-ingress-istio", "ingress-gateway-controller-xff-zero-test")
			Expect(ingressDs.Exists()).To(BeTrue())
			Expect(ingressDs.Field("spec.template.metadata.annotations").Get(`proxy\.istio\.io/config`).String()).
				To(MatchJSON(`{"gatewayTopology":{"numTrustedProxies":0}}`))
		})
	})

	Context("ingress gateway controller with networkTopology.proxyProtocol", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.ingressControllers", `
- name: pp-test
  spec:
    ingressGatewayClass: pp
    inlet: LoadBalancer
    networkTopology:
      proxyProtocol: true
`)
			f.HelmRender()
		})

		It("renders the proxy.istio.io/config annotation with an empty proxyProtocol object", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			ingressDs := f.KubernetesResource("daemonset", "d8-ingress-istio", "ingress-gateway-controller-pp-test")
			Expect(ingressDs.Exists()).To(BeTrue())
			Expect(ingressDs.Field("spec.template.metadata.annotations").Get(`proxy\.istio\.io/config`).String()).
				To(MatchJSON(`{"gatewayTopology":{"proxyProtocol":{}}}`))
		})
	})

	Context("ingress gateway controller with both network topology settings", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.ingressControllers", `
- name: combined-topology-test
  spec:
    ingressGatewayClass: combined
    inlet: LoadBalancer
    networkTopology:
      numTrustedProxies: 1
      proxyProtocol: true
`)
			f.HelmRender()
		})

		It("renders both gateway topology settings", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			ingressDs := f.KubernetesResource("daemonset", "d8-ingress-istio", "ingress-gateway-controller-combined-topology-test")
			Expect(ingressDs.Exists()).To(BeTrue())
			Expect(ingressDs.Field("spec.template.metadata.annotations").Get(`proxy\.istio\.io/config`).String()).
				To(MatchJSON(`{"gatewayTopology":{"numTrustedProxies":1,"proxyProtocol":{}}}`))
		})
	})

	Context("ingress gateway controller without networkTopology", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.ingressControllers", `
- name: no-topology-test
  spec:
    ingressGatewayClass: nt
    inlet: LoadBalancer
`)
			f.HelmRender()
		})

		It("does not render the proxy.istio.io/config annotation", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			ingressDs := f.KubernetesResource("daemonset", "d8-ingress-istio", "ingress-gateway-controller-no-topology-test")
			Expect(ingressDs.Exists()).To(BeTrue())
			Expect(ingressDs.Field("spec.template.metadata.annotations").Get(`proxy\.istio\.io/config`).Exists()).To(BeFalse())
		})

		It("uses the upstream gateway probes and metrics metadata", func() {
			ingressDs := f.KubernetesResource("daemonset", "d8-ingress-istio", "ingress-gateway-controller-no-topology-test")
			istioProxy := ingressDs.Field("spec.template.spec.containers.0")
			Expect(istioProxy.Get("ports").String()).
				To(ContainSubstring(`"containerPort":15020,"name":"metrics","protocol":"TCP"`))
			Expect(istioProxy.Get("env.#(name==ISTIO_META_POD_PORTS).value").String()).To(Equal("[]"))
			Expect(istioProxy.Get("startupProbe").String()).To(MatchJSON(`{
				"failureThreshold":30,
				"httpGet":{"path":"/healthz/ready","port":15021,"scheme":"HTTP"},
				"initialDelaySeconds":1,
				"periodSeconds":1,
				"successThreshold":1,
				"timeoutSeconds":1
			}`))
			Expect(istioProxy.Get("readinessProbe").String()).To(MatchJSON(`{
				"failureThreshold":4,
				"httpGet":{"path":"/healthz/ready","port":15021,"scheme":"HTTP"},
				"initialDelaySeconds":0,
				"periodSeconds":15,
				"successThreshold":1,
				"timeoutSeconds":1
			}`))

			podMonitor := f.KubernetesResource("podmonitor", "d8-monitoring", "istio-ingress-gateway-controller")
			Expect(podMonitor.Exists()).To(BeTrue())
			Expect(podMonitor.Field("spec.podMetricsEndpoints.0.relabelings.1.replacement").String()).To(Equal("${1}:15020"))
		})
	})

	Context("applicationNamespacesToMonitor are set", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.applicationNamespacesToMonitor", `
- "myns"
- "review-123"
`)
			f.HelmRender()
		})

		It("", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			podMonitor := f.KubernetesResource("podmonitor", "d8-monitoring", "istio-sidecars")

			Expect(podMonitor.Exists()).To(BeTrue())
			Expect(podMonitor.Field("spec.namespaceSelector.matchNames")).To(MatchJSON(`["myns","review-123"]`))
		})
	})

	Context("an operator-free revision whose chart files are missing", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionMap", `
"1.31":
  revision: "v1x31"
  fullVersion: "1.31.0"
  imageSuffix: "V1x29x6"
  supportsAmbient: true
  supportsAmbientMulticluster: true
  supportsOperator: false
`)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.31"]`)
			f.ValuesSetFromYaml("istio.internal.operatorVersionsToInstall", `[]`)
			f.ValuesSet("istio.internal.globalVersion", "1.31")
			f.HelmRender()
		})

		It("fails the render instead of publishing an empty injection ConfigMap", func() {
			Expect(f.RenderError).Should(HaveOccurred())
			Expect(f.RenderError.Error()).To(ContainSubstring("files/v1x31/templates/sidecar-injection-values.yaml"))
		})
	})

	Context("custom control plane for operator-free version 1.27", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionMap", `
"1.27":
  revision: "v1x27"
  fullVersion: "1.27.9"
  imageSuffix: "V1x27x9"
  supportsAmbient: true
  supportsOperator: false
`)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.27"]`)
			f.ValuesSet("istio.internal.globalVersion", "1.27")
			f.HelmRender()
		})

		It("renders custom istiod resources and skips operator CRs", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			Expect(f.KubernetesResource("Deployment", "d8-istio", "istiod-v1x27").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("Service", "d8-istio", "istiod-v1x27").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("ConfigMap", "d8-istio", "istio-v1x27").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("ConfigMap", "d8-istio", "istio-sidecar-injector-v1x27").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("PodDisruptionBudget", "d8-istio", "istiod-v1x27").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("IstioOperator", "d8-istio", "v1x27").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Istio", "d8-istio", "v1x27").Exists()).To(BeFalse())

			svc := f.KubernetesResource("Service", "d8-istio", "istiod-v1x27")
			Expect(svc.Field("spec.ports").String()).To(ContainSubstring("grpc-xds"))
			Expect(svc.Field("spec.ports").String()).To(ContainSubstring("https-webhook"))

			ds := f.KubernetesResource("Deployment", "d8-istio", "istiod-v1x27")
			Expect(ds.Field("spec.template.spec.tolerations").String()).To(ContainSubstring("cni.istio.io/not-ready"))
			Expect(ds.Field("spec.template.spec.tolerations").String()).To(ContainSubstring("node-role.kubernetes.io/master"))
			Expect(ds.Field("spec.template.metadata.labels.app\\.kubernetes\\.io/name").String()).To(Equal("istiod"))
			Expect(ds.Field("spec.template.metadata.labels.app\\.kubernetes\\.io/instance").String()).To(Equal("v1x27-istiod"))
			Expect(ds.Field("spec.template.metadata.labels.app\\.kubernetes\\.io/version").String()).To(Equal("1.27.9"))
			Expect(ds.Field("spec.template.metadata.labels.app\\.kubernetes\\.io/part-of").String()).To(Equal("istio"))
			Expect(ds.Field("spec.template.metadata.labels.app\\.kubernetes\\.io/managed-by").String()).To(Equal("Helm"))

			Expect(ds.Field("spec.template.spec.containers.0.env.#(name==ENABLE_NATIVE_SIDECARS).value").String()).To(Equal("true"))

			injectorValues := f.KubernetesResource("ConfigMap", "d8-istio", "istio-sidecar-injector-v1x27").Field("data.values").String()
			Expect(gjson.Get(injectorValues, "global.proxy.resources").String()).To(MatchJSON(`{"requests":{"cpu":"100m","memory":"128Mi"},"limits":{"cpu":"2000m","memory":"1024Mi"}}`))
			Expect(gjson.Get(injectorValues, "sidecarInjectorWebhook.rewriteAppHTTPProbe").Bool()).To(BeTrue())
			Expect(gjson.Get(injectorValues, "sidecarInjectorWebhook.enableNamespacesByDefault").Exists()).To(BeTrue())
			Expect(gjson.Get(injectorValues, "sidecarInjectorWebhook.enableNamespacesByDefault").Bool()).To(BeFalse())
			Expect(gjson.Get(injectorValues, "global.istioNamespace").String()).To(Equal("d8-istio"))
			Expect(gjson.Get(injectorValues, "global.hub").String()).To(BeEmpty())
			Expect(gjson.Get(injectorValues, "global.tag").String()).To(BeEmpty())

			injectorConfig, err := yaml.YAMLToJSON([]byte(f.KubernetesResource("ConfigMap", "d8-istio", "istio-sidecar-injector-v1x27").Field("data.config").String()))
			Expect(err).ShouldNot(HaveOccurred())
			d8HoldTemplate := gjson.GetBytes(injectorConfig, "templates.d8-hold-istio-proxy-termination-until-application-stops").String()
			Expect(d8HoldTemplate).To(Equal("spec: {}"))

			cniConfig := f.KubernetesResource("ConfigMap", "d8-istio", "cni-config")
			Expect(cniConfig.Field("data.AMBIENT_ENABLEMENT_SELECTOR").String()).To(ContainSubstring("istio.io/dataplane-mode: ambient"))
			Expect(cniConfig.Field("data.ISTIO_OWNED_CNI_CONFIG").String()).To(Equal("false"))
			Expect(cniConfig.Field("data.NATIVE_NFTABLES").String()).To(Equal("false"))
			Expect(cniConfig.Field("data.ENABLE_AMBIENT_DETECTION_RETRY").Exists()).To(BeFalse())
		})
	})

	Context("custom control plane for operator-free version 1.29", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionMap", `
"1.29":
  revision: "v1x29"
  fullVersion: "1.29.6"
  imageSuffix: "V1x29x6"
  supportsAmbient: true
  supportsAmbientMulticluster: true
  supportsOperator: false
`)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.29"]`)
			f.ValuesSet("istio.internal.globalVersion", "1.29")
			f.HelmRender()
		})

		It("renders custom istiod resources and skips operator CRs", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			Expect(f.KubernetesResource("Deployment", "d8-istio", "istiod-v1x29").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("Service", "d8-istio", "istiod-v1x29").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("ConfigMap", "d8-istio", "istio-v1x29").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("ConfigMap", "d8-istio", "istio-sidecar-injector-v1x29").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("PodDisruptionBudget", "d8-istio", "istiod-v1x29").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("IstioOperator", "d8-istio", "v1x29").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Istio", "d8-istio", "v1x29").Exists()).To(BeFalse())

			svc := f.KubernetesResource("Service", "d8-istio", "istiod-v1x29")
			Expect(svc.Field("spec.ports").String()).To(ContainSubstring("grpc-xds"))
			Expect(svc.Field("spec.ports").String()).To(ContainSubstring("https-webhook"))

			ds := f.KubernetesResource("Deployment", "d8-istio", "istiod-v1x29")
			Expect(ds.Field("spec.template.spec.tolerations").String()).To(ContainSubstring("cni.istio.io/not-ready"))
			Expect(ds.Field("spec.template.spec.tolerations").String()).To(ContainSubstring("node-role.kubernetes.io/master"))
			Expect(ds.Field("spec.template.metadata.labels.app\\.kubernetes\\.io/name").String()).To(Equal("istiod"))
			Expect(ds.Field("spec.template.metadata.labels.app\\.kubernetes\\.io/instance").String()).To(Equal("v1x29-istiod"))
			Expect(ds.Field("spec.template.metadata.labels.app\\.kubernetes\\.io/version").String()).To(Equal("1.29.6"))
			Expect(ds.Field("spec.template.metadata.labels.app\\.kubernetes\\.io/part-of").String()).To(Equal("istio"))
			Expect(ds.Field("spec.template.metadata.labels.app\\.kubernetes\\.io/managed-by").String()).To(Equal("Helm"))

			Expect(ds.Field("spec.template.spec.containers.0.env.#(name==ENABLE_NATIVE_SIDECARS).value").String()).To(Equal("true"))

			injectorValues := f.KubernetesResource("ConfigMap", "d8-istio", "istio-sidecar-injector-v1x29").Field("data.values").String()
			Expect(gjson.Get(injectorValues, "global.proxy.resources").String()).To(MatchJSON(`{"requests":{"cpu":"100m","memory":"128Mi"},"limits":{"cpu":"2000m","memory":"1024Mi"}}`))
			Expect(gjson.Get(injectorValues, "sidecarInjectorWebhook.rewriteAppHTTPProbe").Bool()).To(BeTrue())
			Expect(gjson.Get(injectorValues, "sidecarInjectorWebhook.enableNamespacesByDefault").Exists()).To(BeTrue())
			Expect(gjson.Get(injectorValues, "sidecarInjectorWebhook.enableNamespacesByDefault").Bool()).To(BeFalse())
			Expect(gjson.Get(injectorValues, "global.istioNamespace").String()).To(Equal("d8-istio"))
			Expect(gjson.Get(injectorValues, "global.hub").String()).To(BeEmpty())
			Expect(gjson.Get(injectorValues, "global.tag").String()).To(BeEmpty())

			injectorConfig, err := yaml.YAMLToJSON([]byte(f.KubernetesResource("ConfigMap", "d8-istio", "istio-sidecar-injector-v1x29").Field("data.config").String()))
			Expect(err).ShouldNot(HaveOccurred())
			d8HoldTemplate := gjson.GetBytes(injectorConfig, "templates.d8-hold-istio-proxy-termination-until-application-stops").String()
			Expect(d8HoldTemplate).To(Equal("spec: {}"))

			cniConfig := f.KubernetesResource("ConfigMap", "d8-istio", "cni-config")
			Expect(cniConfig.Field("data.AMBIENT_ENABLEMENT_SELECTOR").String()).To(ContainSubstring("istio.io/dataplane-mode: ambient"))
			Expect(cniConfig.Field("data.ISTIO_OWNED_CNI_CONFIG").String()).To(Equal("false"))
			Expect(cniConfig.Field("data.NATIVE_NFTABLES").String()).To(Equal("false"))
			// Upstream CNI default not implemented yet for 1.29 — stubbed off explicitly.
			Expect(cniConfig.Field("data.ENABLE_AMBIENT_DETECTION_RETRY").String()).To(Equal("false"))
		})

		It("renders istio config analyzer for control plane 1.29", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			deployment := f.KubernetesResource("Deployment", "d8-istio", "istio-config-analyzer-v1x29")
			Expect(deployment.Exists()).To(BeTrue())
			Expect(deployment.Field("spec.template.spec.containers.0.name").String()).To(Equal("istio-config-analyzer"))
			Expect(deployment.Field("spec.template.spec.containers.0.args").String()).To(ContainSubstring("--revision=v1x29"))
			Expect(deployment.Field("spec.template.spec.containers.0.image").String()).To(ContainSubstring("configAnalyzerV1x29x6"))

			podMonitor := f.KubernetesResource("PodMonitor", "d8-monitoring", "istio-config-analyzer-v1x29")
			Expect(podMonitor.Exists()).To(BeTrue())

			clusterRole := f.KubernetesGlobalResource("ClusterRole", "d8:istio:config-analyzer:v1x29")
			Expect(clusterRole.Exists()).To(BeTrue())
			Expect(clusterRole.Field("rules").String()).To(ContainSubstring("backendtlspolicies"))
		})

		It("renders istiod ClusterRole with 1.29 gateway API BackendTLSPolicy permissions", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			istiodClusterRole := f.KubernetesGlobalResource("ClusterRole", "d8:istio:control-plane:iop:istiod-v1x29")
			Expect(istiodClusterRole.Exists()).To(BeTrue())
			Expect(istiodClusterRole.Field("rules").String()).To(ContainSubstring("backendtlspolicies"))
			Expect(istiodClusterRole.Field("rules").String()).To(ContainSubstring("backendtlspolicies/status"))
		})

		It("renders istiod ClusterRole with ambient status writer permissions", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			istiodClusterRole := f.KubernetesGlobalResource("ClusterRole", "d8:istio:control-plane:iop:istiod-v1x29")
			Expect(istiodClusterRole.Exists()).To(BeTrue())
			Expect(istiodClusterRole.Field("rules").String()).To(ContainSubstring("services/status"))
			Expect(istiodClusterRole.Field("rules").String()).To(ContainSubstring("serviceentries/status"))
			Expect(istiodClusterRole.Field("rules").String()).To(ContainSubstring("authorizationpolicies/status"))
		})
	})

	Context("joint install of operator-backed 1.25 and operator-free 1.29", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionMap", `
"1.25":
  revision: "v1x25"
  fullVersion: "1.25.2"
  imageSuffix: "V1x25x2"
  supportsAmbient: true
  supportsOperator: true
"1.29":
  revision: "v1x29"
  fullVersion: "1.29.6"
  imageSuffix: "V1x29x6"
  supportsAmbient: true
  supportsAmbientMulticluster: true
  supportsOperator: false
`)
			// Canary upgrade path: keep 1.25 as global, install 1.29 as additional revision.
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.25","1.29"]`)
			f.ValuesSetFromYaml("istio.internal.operatorVersionsToInstall", `["1.25"]`)
			f.ValuesSet("istio.internal.globalVersion", "1.25")
			f.HelmRender()
		})

		It("renders Sail operator control plane for 1.25 and helm istiod for 1.29", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			istioV25 := f.KubernetesResource("Istio", "d8-istio", "v1x25")
			Expect(istioV25.Exists()).To(BeTrue())
			Expect(f.KubernetesResource("Deployment", "d8-istio", "operator-v1x25").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("Deployment", "d8-istio", "istiod-v1x25").Exists()).To(BeFalse())

			Expect(f.KubernetesResource("Deployment", "d8-istio", "istiod-v1x29").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("Service", "d8-istio", "istiod-v1x29").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("ConfigMap", "d8-istio", "istio-v1x29").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("IstioOperator", "d8-istio", "v1x29").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Istio", "d8-istio", "v1x29").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Deployment", "d8-istio", "operator-v1x29").Exists()).To(BeFalse())

			istiodClusterRoleV29 := f.KubernetesGlobalResource("ClusterRole", "d8:istio:control-plane:iop:istiod-v1x29")
			Expect(istiodClusterRoleV29.Exists()).To(BeTrue())
			Expect(istiodClusterRoleV29.Field("rules").String()).To(ContainSubstring("poddisruptionbudgets"))

			istiodClusterRoleV25 := f.KubernetesGlobalResource("ClusterRole", "d8:istio:control-plane:iop:istiod-v1x25")
			Expect(istiodClusterRoleV25.Exists()).To(BeTrue())
			Expect(istiodClusterRoleV25.Field("rules").String()).NotTo(ContainSubstring("poddisruptionbudgets"))
		})
	})

	Context("operator-free sidecar with custom static resourcesManagement configuration", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionMap", `
"1.27":
  revision: "v1x27"
  fullVersion: "1.27.9"
  imageSuffix: "V1x27x9"
  supportsAmbient: true
  supportsOperator: false
"1.29":
  revision: "v1x29"
  fullVersion: "1.29.6"
  imageSuffix: "V1x29x6"
  supportsAmbient: true
  supportsOperator: false
`)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.27", "1.29"]`)
			f.ValuesSet("istio.internal.globalVersion", "1.27")
			f.ValuesSetFromYaml("istio.sidecar.resourcesManagement", `
mode: Static
static:
  requests:
    cpu: 200m
    memory: 256Mi
  limits:
    memory: 2Gi
`)
			f.HelmRender()
		})

		It("renders sidecar injector values with static proxy resources", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			for _, rev := range []string{"v1x27", "v1x29"} {
				injectorValues := f.KubernetesResource("ConfigMap", "d8-istio", "istio-sidecar-injector-"+rev).Field("data.values").String()
				Expect(gjson.Get(injectorValues, "global.proxy.resources").String()).To(MatchJSON(`{"requests":{"cpu":"200m","memory":"256Mi"},"limits":{"memory":"2Gi"}}`))
			}
		})
	})

	Context("operator-free istiod with custom controlPlane.extraEnvs", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionMap", `
"1.27":
  revision: "v1x27"
  fullVersion: "1.27.9"
  imageSuffix: "V1x27x9"
  supportsAmbient: true
  supportsOperator: false
`)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.27"]`)
			f.ValuesSet("istio.internal.globalVersion", "1.27")
			f.ValuesSetFromYaml("istio.controlPlane.extraEnvs", `
GODEBUG: "gctrace=1"
MY_VAR: "myvalue"
`)
			f.HelmRender()
		})

		It("adds custom env vars to istiod deployment after all module env vars", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			ds := f.KubernetesResource("Deployment", "d8-istio", "istiod-v1x27")
			Expect(ds.Field("spec.template.spec.containers.0.env.#(name==GODEBUG).value").String()).To(Equal("gctrace=1"))
			Expect(ds.Field("spec.template.spec.containers.0.env.#(name==MY_VAR).value").String()).To(Equal("myvalue"))
			Expect(ds.Field("spec.template.spec.containers.0.env.#(name==ISTIO_MULTIROOT_MESH).value").String()).To(Equal("true"))
			Expect(ds.Field("spec.template.spec.containers.0.env.#(name==ENABLE_ENHANCED_RESOURCE_SCOPING).value").String()).To(Equal("true"))
			Expect(ds.Field("spec.template.spec.containers.0.env.#(name==GOMAXPROCS)").Exists()).To(BeTrue())
		})
	})

	Context("operator-free istiod with ENABLE_NATIVE_SIDECARS overridden in controlPlane.extraEnvs", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.versionMap", `
"1.27":
  revision: "v1x27"
  fullVersion: "1.27.9"
  imageSuffix: "V1x27x9"
  supportsAmbient: true
  supportsOperator: false
`)
			f.ValuesSetFromYaml("istio.internal.versionsToInstall", `["1.27"]`)
			f.ValuesSet("istio.internal.globalVersion", "1.27")
			f.ValuesSetFromYaml("istio.controlPlane.extraEnvs", `
ENABLE_NATIVE_SIDECARS: "false"
`)
			f.HelmRender()
		})

		It("renders the user value instead of the module default, without a duplicate entry", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			ds := f.KubernetesResource("Deployment", "d8-istio", "istiod-v1x27")
			Expect(ds.Field("spec.template.spec.containers.0.env.#(name==ENABLE_NATIVE_SIDECARS)#.value").Array()).To(HaveLen(1))
			Expect(ds.Field("spec.template.spec.containers.0.env.#(name==ENABLE_NATIVE_SIDECARS).value").String()).To(Equal("false"))
		})
	})

	Context("validating admission policy", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
		})

		Context("istiofederations-federation-enabled.deckhouse.io", func() {
			When("federation is disabled", func() {
				It("deny IstioFederation creation", func() {
					f.HelmRender()
					Expect(f.RenderError).ShouldNot(HaveOccurred())

					policy := f.KubernetesGlobalResource("ValidatingAdmissionPolicy", "istiofederations-federation-enabled.deckhouse.io")
					Expect(policy.Exists()).To(BeTrue())
					Expect(policy.Field("spec.validations.0.expression").String()).To(Equal("false"))

					binding := f.KubernetesGlobalResource("ValidatingAdmissionPolicyBinding", "istiofederations-federation-enabled.deckhouse.io")
					Expect(binding.Exists()).To(BeTrue())
					Expect(binding.Field("spec.policyName").String()).To(Equal("istiofederations-federation-enabled.deckhouse.io"))
					Expect(binding.Field("spec.validationActions.0").String()).To(Equal("Deny"))
				})
			})

			When("federation is enabled", func() {
				It("allow IstioFederation creation", func() {
					f.ValuesSet("istio.federation.enabled", true)
					f.HelmRender()
					Expect(f.RenderError).ShouldNot(HaveOccurred())
					Expect(f.KubernetesGlobalResource("ValidatingAdmissionPolicy", "istiofederations-federation-enabled.deckhouse.io").
						Field("spec.validations.0.expression").String()).To(Equal("true"))
				})
			})
		})

		Context("istiomulticlusters-multicluster-enabled.deckhouse.io", func() {
			When("multicluster is disabled", func() {
				It("deny IstioMultiCluster creation", func() {
					f.HelmRender()
					Expect(f.RenderError).ShouldNot(HaveOccurred())

					policy := f.KubernetesGlobalResource("ValidatingAdmissionPolicy", "istiomulticlusters-multicluster-enabled.deckhouse.io")
					Expect(policy.Exists()).To(BeTrue())
					Expect(policy.Field("spec.validations.0.expression").String()).To(Equal("false"))

					binding := f.KubernetesGlobalResource("ValidatingAdmissionPolicyBinding", "istiomulticlusters-multicluster-enabled.deckhouse.io")
					Expect(binding.Exists()).To(BeTrue())
					Expect(binding.Field("spec.policyName").String()).To(Equal("istiomulticlusters-multicluster-enabled.deckhouse.io"))
					Expect(binding.Field("spec.validationActions.0").String()).To(Equal("Deny"))
				})
			})

			When("multicluster is enabled", func() {
				It("allow IstioMultiCluster creation", func() {
					f.ValuesSet("istio.multicluster.enabled", true)
					f.HelmRender()
					Expect(f.RenderError).ShouldNot(HaveOccurred())
					Expect(f.KubernetesGlobalResource("ValidatingAdmissionPolicy", "istiomulticlusters-multicluster-enabled.deckhouse.io").
						Field("spec.validations.0.expression").String()).To(Equal("true"))
				})
			})
		})

		Context("waypointinstances-ambient-enabled.deckhouse.io", func() {
			When("ambient mesh is disabled", func() {
				It("deny WaypointInstance creation", func() {
					f.HelmRender()
					Expect(f.RenderError).ShouldNot(HaveOccurred())

					policy := f.KubernetesGlobalResource("ValidatingAdmissionPolicy", "waypointinstances-ambient-enabled.deckhouse.io")
					Expect(policy.Exists()).To(BeTrue())
					Expect(policy.Field("spec.validations.0.expression").String()).To(Equal("false"))

					binding := f.KubernetesGlobalResource("ValidatingAdmissionPolicyBinding", "waypointinstances-ambient-enabled.deckhouse.io")
					Expect(binding.Exists()).To(BeTrue())
					Expect(binding.Field("spec.policyName").String()).To(Equal("waypointinstances-ambient-enabled.deckhouse.io"))
					Expect(binding.Field("spec.validationActions.0").String()).To(Equal("Deny"))
				})
			})

			When("ambient mesh is enabled", func() {
				It("allow WaypointInstance creation", func() {
					f.ValuesSet("istio.ambient.enabled", true)
					f.HelmRender()
					Expect(f.RenderError).ShouldNot(HaveOccurred())
					Expect(f.KubernetesGlobalResource("ValidatingAdmissionPolicy", "waypointinstances-ambient-enabled.deckhouse.io").
						Field("spec.validations.0.expression").String()).To(Equal("true"))
				})
			})
		})

		Context("public-service-valid.deckhouse.io", func() {
			It("gates the ExternalName/ports/port-name CEL validations on label presence via objectSelector", func() {
				f.HelmRender()
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				policy := f.KubernetesGlobalResource("ValidatingAdmissionPolicy", "public-service-valid.deckhouse.io")
				Expect(policy.Exists()).To(BeTrue())
				Expect(policy.Field("spec.matchConstraints.resourceRules.0.resources.0").String()).To(Equal("services"))
				Expect(policy.Field("spec.matchConstraints.objectSelector.matchExpressions.0.key").String()).To(
					Equal("federation.istio.deckhouse.io/public-service"))
				Expect(policy.Field("spec.matchConstraints.objectSelector.matchExpressions.0.operator").String()).To(Equal("Exists"))
				Expect(policy.Field("spec.validations.0.expression").String()).To(Equal(
					`object.spec.type != 'ExternalName'`))
				Expect(policy.Field("spec.validations.1.expression").String()).To(Equal(
					`has(object.spec.ports)`))
				Expect(policy.Field("spec.validations.2.expression").String()).To(Equal(
					`variables.portsWithoutName.size() == 0`))
				Expect(policy.Field("spec.validations.0.message").String()).To(Equal(
					"A service labeled 'federation.istio.deckhouse.io/public-service' must not be of ExternalName type."))
				Expect(policy.Field("spec.validations.1.message").String()).To(Equal(
					"A service labeled 'federation.istio.deckhouse.io/public-service' must define the '.spec.ports' field."))

				binding := f.KubernetesGlobalResource("ValidatingAdmissionPolicyBinding", "public-service-valid.deckhouse.io")
				Expect(binding.Exists()).To(BeTrue())
				Expect(binding.Field("spec.policyName").String()).To(Equal("public-service-valid.deckhouse.io"))
			})
		})

		Context("serviceentry-ports-should-exist.deckhouse.io", func() {
			It("warns on a ServiceEntry with no ports", func() {
				f.HelmRender()
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				policy := f.KubernetesGlobalResource("ValidatingAdmissionPolicy", "serviceentry-ports-should-exist.deckhouse.io")
				Expect(policy.Exists()).To(BeTrue())
				Expect(policy.Field("spec.failurePolicy").String()).To(Equal("Ignore"))
				Expect(policy.Field("spec.validations.0.expression").String()).To(Equal("has(object.spec.ports)"))
				Expect(policy.Field("spec.matchConstraints.resourceRules.0.apiGroups.0").String()).To(Equal("networking.istio.io"))
				Expect(policy.Field("spec.matchConstraints.resourceRules.0.resources.0").String()).To(Equal("serviceentries"))

				binding := f.KubernetesGlobalResource("ValidatingAdmissionPolicyBinding", "serviceentry-ports-should-exist.deckhouse.io")
				Expect(binding.Exists()).To(BeTrue())
				Expect(binding.Field("spec.policyName").String()).To(Equal("serviceentry-ports-should-exist.deckhouse.io"))
				Expect(binding.Field("spec.validationActions.0").String()).To(Equal("Warn"))
			})
		})
	})

	Context("CustomCertificate mode with Gateway API enabled", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSet("global.modules.https.mode", "CustomCertificate")
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.customCertificateData", `
tls.crt: CRTCRTCRT
tls.key: KEYKEYKEY
`)
			f.ValuesSet("global.discovery.gatewayAPIDefaultGateway.name", "shared-gateway")
			f.ValuesSet("global.discovery.gatewayAPIDefaultGateway.namespace", "d8-alb")
			f.HelmRender()
		})

		// CustomCertificate has no per-mechanism validation, so Gateway API reuses the Ingress secret.
		It("reuses the ingress secret instead of creating a redundant copy", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(f.KubernetesResource("Secret", "d8-istio", "istio-ingress-tls-customcertificate").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("Secret", "d8-istio", "istio-httproute-tls-customcertificate").Exists()).To(BeFalse())
		})
	})

	Context("CustomCertificate mode with Gateway API and multicluster enabled", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSet("global.modules.https.mode", "CustomCertificate")
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSetFromYaml("istio.internal.customCertificateData", `
tls.crt: test-value
tls.key: dh-test-secret-0123456789abcdef
`)
			f.ValuesSet("istio.multicluster.enabled", true)
			f.ValuesSet("global.discovery.gatewayAPIDefaultGateway.name", "shared-gateway")
			f.ValuesSet("global.discovery.gatewayAPIDefaultGateway.namespace", "d8-alb")
			f.HelmRender(WithAPIVersions("gateway.networking.k8s.io/v1/HTTPRoute", "gateway.networking.k8s.io/v1/ListenerSet"))
		})

		It("preserves both custom certificates with and without Gateway API", func() {
			for _, gatewayEnabled := range []bool{false, true} {
				By(fmt.Sprintf("rendering with Gateway API enabled=%t", gatewayEnabled))
				f.ValuesSet("global.modules.gatewayAPI.enabled", gatewayEnabled)
				f.HelmRender(WithAPIVersions("gateway.networking.k8s.io/v1/HTTPRoute", "gateway.networking.k8s.io/v1/ListenerSet"))
				Expect(f.RenderError).ShouldNot(HaveOccurred())
				for _, name := range []string{"istio-ingress-tls-customcertificate", "api-proxy-ingress-tls-customcertificate"} {
					secret := f.KubernetesResource("Secret", "d8-istio", name)
					Expect(secret.Exists()).To(BeTrue(), name)
					Expect(secret.Field(`data.tls\.crt`).String()).To(Equal(base64.StdEncoding.EncodeToString([]byte("test-value"))))
					Expect(secret.Field(`data.tls\.key`).String()).To(Equal(base64.StdEncoding.EncodeToString([]byte("dh-test-secret-0123456789abcdef"))))
				}
			}
		})

		// The multicluster api-proxy path follows the same dedup rule as the main kiali path.
		It("reuses the ingress secret for api-proxy instead of creating a redundant copy", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(f.KubernetesResource("Secret", "d8-istio", "api-proxy-ingress-tls-customcertificate").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("Secret", "d8-istio", "api-proxy-httproute-tls-customcertificate").Exists()).To(BeFalse())
		})

		// istio-metadata shares the main listener's cert, not api-proxy's — regression guard.
		It("points the istio-metadata listener at the reused ingress secret", func() {
			listenerSet := f.KubernetesResource("ListenerSet", "d8-istio", "istio")
			Expect(listenerSet.Exists()).To(BeTrue())
			metadataListener := listenerSet.Field(`spec.listeners.#(name=="istio-metadata")`)
			Expect(metadataListener.Exists()).To(BeTrue())
			Expect(metadataListener.Get("tls.certificateRefs.0.name").String()).To(Equal("istio-ingress-tls-customcertificate"))
		})
	})

	Context("publicDomainTemplate is not set", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesDelete("global.modules.publicDomainTemplate")
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSet("istio.internal.deployDexAuthenticator", true)
		})

		It("renders without errors with Ingress and CertManager enabled and omits public-domain resources", func() {
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			kialiCM := f.KubernetesResource("ConfigMap", "d8-istio", "kiali")
			Expect(kialiCM.Exists()).To(BeTrue())

			var kialiConfig map[string]interface{}
			Expect(yaml.Unmarshal([]byte(kialiCM.Field(`data.config\.yaml`).String()), &kialiConfig)).To(Succeed())
			externalServices := kialiConfig["external_services"].(map[string]interface{})
			grafana := externalServices["grafana"].(map[string]interface{})
			Expect(grafana).To(Equal(map[string]interface{}{"enabled": false}))

			Expect(f.KubernetesResource("Certificate", "d8-istio", "istio").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Ingress", "d8-istio", "kiali").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("DexAuthenticator", "d8-istio", "istio").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Role", "d8-istio", "access-to-kiali-http").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Secret", "d8-istio", "kiali-basic-auth").Exists()).To(BeFalse())
		})

		It("renders without errors on a Minimal cluster without cert-manager or monitoring modules", func() {
			f.ValuesSetFromYaml("global.enabledModules", `["cni-cilium"]`)
			f.ValuesSet("istio.internal.deployDexAuthenticator", false)
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			kialiCM := f.KubernetesResource("ConfigMap", "d8-istio", "kiali")
			Expect(kialiCM.Exists()).To(BeTrue())

			var kialiConfig map[string]interface{}
			Expect(yaml.Unmarshal([]byte(kialiCM.Field(`data.config\.yaml`).String()), &kialiConfig)).To(Succeed())
			externalServices := kialiConfig["external_services"].(map[string]interface{})
			grafana := externalServices["grafana"].(map[string]interface{})
			Expect(grafana).To(Equal(map[string]interface{}{"enabled": false}))

			Expect(f.KubernetesResource("Secret", "d8-istio", "kiali-basic-auth").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Secret", "d8-istio", "istio-ingress-tls-customcertificate").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Certificate", "d8-istio", "istio").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Ingress", "d8-istio", "kiali").Exists()).To(BeFalse())
		})

		It("renders without errors on a Minimal cluster with externalAuthentication configured", func() {
			f.ValuesSetFromYaml("global.enabledModules", `["cni-cilium"]`)
			f.ValuesSet("istio.internal.deployDexAuthenticator", false)
			f.ValuesSetFromYaml("istio.auth.externalAuthentication", `
authURL: "https://auth.example.com/auth"
authSignInURL: "https://auth.example.com/sign_in"
`)
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			Expect(f.KubernetesResource("Secret", "d8-istio", "kiali-basic-auth").Exists()).To(BeFalse())
		})

		It("renders without errors when global.modules.ingress.enabled is false", func() {
			f.ValuesSetFromYaml("global.enabledModules", `["cni-cilium"]`)
			f.ValuesSet("global.modules.ingress.enabled", false)
			f.ValuesSet("istio.internal.deployDexAuthenticator", false)
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			Expect(f.KubernetesResource("ConfigMap", "d8-istio", "kiali").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("Ingress", "d8-istio", "kiali").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Secret", "d8-istio", "kiali-basic-auth").Exists()).To(BeFalse())
		})

		It("renders without errors with Gateway API and CertManager enabled and omits public-domain resources", func() {
			f.ValuesSet("global.modules.gatewayAPI.enabled", true)
			f.ValuesSet("global.discovery.gatewayAPIDefaultGateway.name", "shared-gateway")
			f.ValuesSet("global.discovery.gatewayAPIDefaultGateway.namespace", "d8-alb")
			f.HelmRender(WithAPIVersions("gateway.networking.k8s.io/v1/HTTPRoute", "gateway.networking.k8s.io/v1/ListenerSet"))
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			Expect(f.KubernetesResource("Certificate", "d8-istio", "istio").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Certificate", "d8-istio", "istio-httproute").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("ListenerSet", "d8-istio", "istio").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("HTTPRoute", "d8-istio", "kiali").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("DexAuthenticator", "d8-istio", "istio").Exists()).To(BeFalse())
		})
	})

	Context("kiali.enabled is false", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYamlWithOpenAPIDefaults("istio", istioValues)
			f.ValuesSet("istio.kiali.enabled", false)
			f.ValuesSet("istio.internal.deployDexAuthenticator", true)
		})

		It("omits all Kiali resources and public certificates when federation and multicluster are disabled", func() {
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			Expect(f.KubernetesResource("Deployment", "d8-istio", "kiali").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("VerticalPodAutoscaler", "d8-istio", "kiali").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("ConfigMap", "d8-istio", "kiali").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Service", "d8-istio", "kiali").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("PodDisruptionBudget", "d8-istio", "kiali").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Secret", "d8-istio", "kiali-basic-auth").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Secret", "d8-istio", "kiali-kube-rbac-proxy-tls").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Secret", "d8-istio", "kiali-signing-key").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("ServiceAccount", "d8-istio", "kiali").Exists()).To(BeFalse())
			Expect(f.KubernetesGlobalResource("ClusterRole", "d8:istio:kiali").Exists()).To(BeFalse())
			Expect(f.KubernetesGlobalResource("ClusterRoleBinding", "d8:istio:kiali").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Role", "d8-istio", "access-to-kiali-http").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("RoleBinding", "d8-istio", "access-to-kiali-http").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Ingress", "d8-istio", "kiali").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("DexAuthenticator", "d8-istio", "istio").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Certificate", "d8-istio", "istio").Exists()).To(BeFalse())
		})

		It("omits ListenerSet and HTTPRoute when Gateway API is enabled without federation or multicluster", func() {
			f.ValuesSet("global.modules.gatewayAPI.enabled", true)
			f.ValuesSet("global.discovery.gatewayAPIDefaultGateway.name", "shared-gateway")
			f.ValuesSet("global.discovery.gatewayAPIDefaultGateway.namespace", "d8-alb")
			f.HelmRender(WithAPIVersions("gateway.networking.k8s.io/v1/HTTPRoute", "gateway.networking.k8s.io/v1/ListenerSet"))
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			Expect(f.KubernetesResource("ListenerSet", "d8-istio", "istio").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("HTTPRoute", "d8-istio", "kiali-redirect").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("HTTPRoute", "d8-istio", "kiali").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Certificate", "d8-istio", "istio-httproute").Exists()).To(BeFalse())
		})

		It("keeps ListenerSet, redirect HTTPRoute and Certificates without kiali deploy dependency when federation is enabled", func() {
			f.ValuesSet("istio.federation.enabled", true)
			f.ValuesSet("global.modules.gatewayAPI.enabled", true)
			f.ValuesSet("global.discovery.gatewayAPIDefaultGateway.name", "shared-gateway")
			f.ValuesSet("global.discovery.gatewayAPIDefaultGateway.namespace", "d8-alb")
			f.HelmRender(WithAPIVersions("gateway.networking.k8s.io/v1/HTTPRoute", "gateway.networking.k8s.io/v1/ListenerSet"))
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			listenerSet := f.KubernetesResource("ListenerSet", "d8-istio", "istio")
			Expect(listenerSet.Exists()).To(BeTrue())
			Expect(listenerSet.Field("spec.listeners.#.name").String()).To(Equal(`["istio","istio-redirect"]`))
			Expect(f.KubernetesResource("HTTPRoute", "d8-istio", "kiali-redirect").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("HTTPRoute", "d8-istio", "kiali").Exists()).To(BeFalse())

			cert := f.KubernetesResource("Certificate", "d8-istio", "istio")
			Expect(cert.Exists()).To(BeTrue())
			Expect(cert.Field(`metadata.annotations.werf\.io/deploy-dependency-kiali`).Exists()).To(BeFalse())

			httpRouteCert := f.KubernetesResource("Certificate", "d8-istio", "istio-httproute")
			Expect(httpRouteCert.Exists()).To(BeTrue())
			Expect(httpRouteCert.Field(`metadata.annotations.werf\.io/deploy-dependency-kiali`).Exists()).To(BeFalse())
		})

		It("omits custom certificate secret when federation and multicluster are disabled and keeps it when federation is enabled", func() {
			f.ValuesSet("global.modules.https.mode", "CustomCertificate")
			f.ValuesSetFromYaml("istio.internal.customCertificateData", `
tls.crt: CRTCRTCRT
tls.key: KEYKEYKEY
`)
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(f.KubernetesResource("Secret", "d8-istio", "istio-ingress-tls-customcertificate").Exists()).To(BeFalse())

			f.ValuesSet("istio.federation.enabled", true)
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(f.KubernetesResource("Secret", "d8-istio", "istio-ingress-tls-customcertificate").Exists()).To(BeTrue())
		})
	})
})
