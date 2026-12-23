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
	"testing"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	"github.com/deckhouse/deckhouse/go_lib/k8sversions"
	. "github.com/deckhouse/deckhouse/testing/helm"
)

func Test(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "")
}

var globalValues = `
deckhouseVersion: test
enabledModules: ["vertical-pod-autoscaler", "prometheus", "operator-prometheus", "cert-manager"]
clusterConfiguration:
  apiVersion: deckhouse.io/v1
  kind: ClusterConfiguration
  clusterDomain: cluster.local
  clusterType: Static
  kubernetesVersion: "` + k8sversions.Default().MajorMinor + `"
  podSubnetCIDR: 10.111.0.0/16
  podSubnetNodeCIDRPrefix: "24"
  serviceSubnetCIDR: 10.222.0.0/16
discovery:
  clusterMasterCount: 3
  prometheusScrapeInterval: 30
  d8SpecificNodeCountByRole:
    system: 1
modules:
  https:
    mode: CertManager
    certManager:
      clusterIssuerName: letsencrypt
  publicDomainTemplate: "%s.example.com"
  placement: {}
`

var _ = Describe("Module :: ciliumHubble :: helm template ::", func() {
	f := SetupHelmConfig(`{ciliumHubble: {internal: {deployDexAuthenticator: true, ui: {ca: CACA, key: ZXC, cert: CERT}, relay: {serverCerts: {ca: CACA, key: ZXC, cert: CERT}, clientCerts: {ca: CACA, key: ZXC, cert: CERT}}}, auth: {}}}`)

	Context("Cluster with ciliumHubble", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.HelmRender()
		})

		It("Everything must render properly", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
		})
	})

	Context("Ingress and Gateway API global disable", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSetFromYaml("ciliumHubble", `{internal: {deployDexAuthenticator: true, auth: {password: test}, ui: {ca: CACA, key: ZXC, cert: CERT}, relay: {serverCerts: {ca: CACA, key: ZXC, cert: CERT}, clientCerts: {ca: CACA, key: ZXC, cert: CERT}}}, auth: {}}`)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSet("global.clusterIsBootstrapped", true)
			f.ValuesSet("global.modules.gatewayAPI.gateway.name", "shared-gateway")
			f.ValuesSet("global.modules.gatewayAPI.gateway.namespace", "d8-alb")
		})

		It("disables Ingress and its certificate globally", func() {
			f.ValuesSet("global.modules.ingress.enabled", false)
			f.HelmRender()

			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(f.KubernetesResource("Ingress", "d8-cni-cilium", "hubble-ui").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Certificate", "d8-cni-cilium", "hubble").Exists()).To(BeFalse())
		})

		It("disables HTTPRoute and its certificate globally", func() {
			f.ValuesSet("global.modules.gatewayAPI.enabled", false)
			f.HelmRender()

			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(f.KubernetesResource("HTTPRoute", "d8-cni-cilium", "hubble-ui").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Certificate", "d8-cni-cilium", "hubble-httproute").Exists()).To(BeFalse())
		})
	})

	Context("CustomCertificate mode with Gateway API enabled", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modules.https.mode", "CustomCertificate")
			f.ValuesSetFromYaml("ciliumHubble", `{internal: {deployDexAuthenticator: true, auth: {password: test}, ui: {ca: CACA, key: ZXC, cert: CERT}, relay: {serverCerts: {ca: CACA, key: ZXC, cert: CERT}, clientCerts: {ca: CACA, key: ZXC, cert: CERT}}, customCertificateData: {tls.crt: CRTCRTCRT, tls.key: KEYKEYKEY}}, auth: {}}`)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSet("global.clusterIsBootstrapped", true)
			f.ValuesSet("global.modules.gatewayAPI.gateway.name", "shared-gateway")
			f.ValuesSet("global.modules.gatewayAPI.gateway.namespace", "d8-alb")
			f.HelmRender()
		})

		// CustomCertificate has no per-mechanism validation, so Gateway API reuses the Ingress secret.
		It("reuses the ingress secret instead of creating a redundant copy", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(f.KubernetesResource("Secret", "d8-cni-cilium", "ingress-tls-customcertificate").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("Secret", "d8-cni-cilium", "httproute-tls-customcertificate").Exists()).To(BeFalse())
		})
	})

	Context("ingress-nginx module v1.3.0 or newer", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.clusterIsBootstrapped", true)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("ciliumHubble", `{internal: {deployDexAuthenticator: true, auth: {password: test}, ui: {ca: CACA, key: ZXC, cert: CERT}, relay: {serverCerts: {ca: CACA, key: ZXC, cert: CERT}, clientCerts: {ca: CACA, key: ZXC, cert: CERT}}}, auth: {}}`)
			f.ApplyOpenAPIDefaults()
			f.ValuesSet("global.discovery.ingressNginxAnnotationsVersion", "1.3.0")
			f.HelmRender()
		})

		It("uses the annotations that replace configuration snippets", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			ingress := f.KubernetesResource("Ingress", "d8-cni-cilium", "hubble-ui")
			Expect(ingress.Exists()).To(BeTrue())
			Expect(ingress.Field("metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/proxy-ssl-use-controller-certificate").String()).To(Equal("true"))
			Expect(ingress.Field("metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/ingress-nginx-hsts").String()).To(Equal("true"))
			Expect(ingress.Field("metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/configuration-snippet").Exists()).To(BeFalse())
		})
	})

	Context("ingress-nginx module version not discovered", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.clusterIsBootstrapped", true)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("ciliumHubble", `{internal: {deployDexAuthenticator: true, auth: {password: test}, ui: {ca: CACA, key: ZXC, cert: CERT}, relay: {serverCerts: {ca: CACA, key: ZXC, cert: CERT}, clientCerts: {ca: CACA, key: ZXC, cert: CERT}}}, auth: {}}`)
			f.ApplyOpenAPIDefaults()
			f.HelmRender()
		})

		It("keeps the configuration snippets", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			ingress := f.KubernetesResource("Ingress", "d8-cni-cilium", "hubble-ui")
			Expect(ingress.Exists()).To(BeTrue())
			snippet := ingress.Field("metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/configuration-snippet").String()
			Expect(snippet).To(ContainSubstring("proxy_ssl_certificate /etc/nginx/ssl/client.crt;"))
			Expect(snippet).To(ContainSubstring("Strict-Transport-Security"))
			Expect(ingress.Field("metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/ingress-nginx-hsts").Exists()).To(BeFalse())
			Expect(ingress.Field("metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/proxy-ssl-use-controller-certificate").Exists()).To(BeFalse())
		})
	})
})
