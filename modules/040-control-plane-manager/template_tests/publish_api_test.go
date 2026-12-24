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

package template_tests

import (
	"encoding/base64"
	"fmt"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/ginkgo/extensions/table"
	. "github.com/onsi/gomega"

	. "github.com/deckhouse/deckhouse/testing/helm"
)

const globalValues = `
  clusterConfiguration:
    apiVersion: deckhouse.io/v1
    cloud:
      prefix: sandbox
      provider: vSphere
    clusterDomain: cluster.local
    clusterType: Cloud
    defaultCRI: Containerd
    kind: ClusterConfiguration
    kubernetesVersion: "Automatic"
    podSubnetCIDR: 10.111.0.0/16
    podSubnetNodeCIDRPrefix: "24"
    serviceSubnetCIDR: 10.222.0.0/16
  modulesImages:
    digests:
      common:
        kubeRbacProxy: sha256:abcdefgh
      controlPlaneManager:
        controlPlaneManager: sha256:abcdefgh
        etcd: sha256:abcdefgh
        etcdBackup: sha256:abcdefgh
        kubeApiserver131: sha256:abcdefgh
        kubeApiserver132: sha256:abcdefgh
        kubeApiserver133: sha256:abcdefgh
        kubeApiserver134: sha256:abcdefgh
        kubeApiserver135: sha256:abcdefgh
        kubeControllerManager131: sha256:abcdefgh
        kubeControllerManager132: sha256:abcdefgh
        kubeControllerManager133: sha256:abcdefgh
        kubeControllerManager134: sha256:abcdefgh
        kubeControllerManager135: sha256:abcdefgh
        kubeScheduler131: sha256:abcdefgh
        kubeScheduler132: sha256:abcdefgh
        kubeScheduler133: sha256:abcdefgh
        kubeScheduler134: sha256:abcdefgh
        kubeScheduler135: sha256:abcdefgh
        updateObserver: sha256:abcdefgh
  modules:
    placement: {}
  discovery:
    d8SpecificNodeCountByRole:
      worker: 1
      master:
        __ConstantChoices__: "3"
    podSubnet: 10.0.1.0/16
    kubernetesVersion: 1.33.13
`
const publishAPIValues = (`
publishAPI:
  ingress:
    enabled: true
    addKubeconfigGeneratorEntry: true
    https:
      mode: SelfSigned
  loadBalancer:
    port: 443
`)

var _ = Describe("Module :: control-plane-manager :: helm template :: publish api", func() {
	hec := SetupHelmConfig(`controlPlaneManager: {}`)

	BeforeEach(func() {
		hec.ValuesSetFromYaml("global", globalValues)
		hec.ValuesSet("global.discovery.kubernetesVersion", "1.33.13")
		hec.ValuesSet("global.modules.publicDomainTemplate", "%s.example.com")
		hec.ValuesSet("global.modules.ingressClass", "nginx")
		hec.ValuesSet("global.modules.https.mode", "CertManager")
		hec.ValuesSet("global.modules.https.certManager.clusterIssuerName", "letsencrypt")
		hec.ValuesSet("global.modulesImages.registry.base", "registry.example.com")
		hec.ValuesSet("global.enabledModules", []string{"cert-manager"})
		hec.ValuesSet("global.discovery.d8SpecificNodeCountByRole.system", 2)
		hec.ValuesSet("global.discovery.kubernetesCA", "plainstring")
		hec.ValuesSet("global.discovery.clusterDomain", "cluster.local")
		hec.ValuesSet("controlPlaneManager.internal.effectiveKubernetesVersion", "1.33")
		hec.ValuesSet("controlPlaneManager.internal.maxUsedKubernetesVersion", "1.33")
		hec.ValuesSet("controlPlaneManager.internal.authn.enableBasicAuth", true)
		hec.ValuesSet("controlPlaneManager.internal.authn.publishedAPIKubeconfigGeneratorMasterCA", "publishedapica")
		hec.ValuesSet("controlPlaneManager.internal.selfSignedCA.cert", "test")
		hec.ValuesSet("controlPlaneManager.internal.selfSignedCA.key", "testCA")
		hec.ValuesSetFromYaml("controlPlaneManager.apiserver", publishAPIValues)
		hec.ValuesSetFromYaml("controlPlaneManager.internal.resourcesRequests.components", `
kubeApiserver:
  milliCPU: 460
  memoryBytes: "241591910"
etcd:
  milliCPU: 358
  memoryBytes: "187904819"
kubeControllerManager:
  milliCPU: 102
  memoryBytes: "53687091"
kubeScheduler:
  milliCPU: 102
  memoryBytes: "53687091"
`)
	})

	Context("By default", func() {
		BeforeEach(func() {
			hec.HelmRender()
		})
		It("Should deploy publish api and config export secret", func() {
			certificate := hec.KubernetesResource("Certificate", "kube-system", "kubernetes-tls-selfsigned")
			Expect(certificate.Field("spec.issuerRef.kind").String()).To(Equal("Issuer"))
			Expect(certificate.Field("spec.issuerRef.name").String()).To(Equal("kubernetes-api"))
			Expect(hec.KubernetesResource("Secret", "kube-system", "kubernetes-tls-customcertificate").Exists()).To(BeFalse())
			Expect(hec.KubernetesResource("Service", "kube-system", "d8-control-plane-apiserver").Exists()).To(BeFalse())

			Expect(hec.KubernetesResource("Secret", "kube-system", "d8-publish-api-config").Exists()).To(BeTrue())
			secret := hec.KubernetesResource("Secret", "kube-system", "d8-publish-api-config")
			Expect(secret.Field("data.publishedAPIKubeconfigGeneratorMasterCA").String()).To(Equal("cHVibGlzaGVkYXBpY2E="))
			Expect(secret.Field("data.addKubeconfigGeneratorEntry").String()).To(Equal("dHJ1ZQ=="))
			Expect(secret.Field("data.httpsMode").String()).To(Equal("U2VsZlNpZ25lZA=="))

		})
	})

	It("preserves published resources when externalURL is set", func() {
		hec.ValuesSet("global.modules.publicDomainTemplate", "kube-%s.example.org")
		hec.ValuesSet("global.discovery.gatewayAPIDefaultGateway.name", "shared-gateway")
		hec.ValuesSet("global.discovery.gatewayAPIDefaultGateway.namespace", "d8-alb")
		gatewayKinds := WithAPIVersions("gateway.networking.k8s.io/v1/HTTPRoute", "gateway.networking.k8s.io/v1/ListenerSet")
		routingTemplates := []string{"kubernetes-api/kubernetes-api.yaml", "httproute.yaml", "listenerset.yaml", "kubernetes-api/certificate.yaml", "kubernetes-api/basic-auth-proxy.yaml"}
		before := map[string]string{}
		hec.HelmRender(gatewayKinds, WithFilteredRenderOutput(before, routingTemplates))
		Expect(hec.RenderError).NotTo(HaveOccurred())
		Expect(before).NotTo(BeEmpty())
		secret := hec.KubernetesResource("Secret", "kube-system", "d8-publish-api-config")
		Expect(secret.Field("data.host").String()).To(Equal(base64.StdEncoding.EncodeToString([]byte("kube-api.example.org"))))
		Expect(secret.Field("data.externalURL").String()).To(Equal(base64.StdEncoding.EncodeToString([]byte("https://kube-api.example.org"))))

		hec.ValuesSet("controlPlaneManager.apiserver.publishAPI.ingress.externalURL", "http://lb.example.org:8080")
		after := map[string]string{}
		hec.HelmRender(gatewayKinds, WithFilteredRenderOutput(after, routingTemplates))
		Expect(hec.RenderError).NotTo(HaveOccurred())
		Expect(after).To(Equal(before))
		secret = hec.KubernetesResource("Secret", "kube-system", "d8-publish-api-config")
		Expect(secret.Field("data.host").String()).To(Equal(base64.StdEncoding.EncodeToString([]byte("kube-api.example.org"))))
		Expect(secret.Field("data.externalURL").String()).To(Equal(base64.StdEncoding.EncodeToString([]byte("http://lb.example.org:8080"))))
	})

	It("omits the config export Secret when both Ingress and Gateway API are disabled", func() {
		hec.ValuesSet("global.modules.ingress.enabled", false)
		hec.ValuesSet("global.modules.gatewayAPI.enabled", false)
		hec.HelmRender()
		Expect(hec.RenderError).NotTo(HaveOccurred())
		Expect(hec.KubernetesResource("Secret", "kube-system", "d8-publish-api-config").Exists()).To(BeFalse())
	})

	Context("With SelfSigned mode, ingress disabled and Gateway API enabled", func() {
		BeforeEach(func() {
			hec.ValuesSet("global.modules.ingress.enabled", false)
			hec.ValuesSet("global.discovery.gatewayAPIDefaultGateway.name", "shared-gateway")
			hec.ValuesSet("global.discovery.gatewayAPIDefaultGateway.namespace", "d8-alb")
			hec.HelmRender()
		})

		// SelfSigned uses a local Issuer, not an ACME ClusterIssuer, so there is no per-mechanism
		// validation to keep Ingress and Gateway API apart — the certificate must still be deployed
		// when Gateway API is the only enabled mechanism, not just when Ingress is enabled.
		It("Should deploy the shared self-signed certificate for Gateway API alone", func() {
			Expect(hec.RenderError).ShouldNot(HaveOccurred())
			certificate := hec.KubernetesResource("Certificate", "kube-system", "kubernetes-tls-selfsigned")
			Expect(certificate.Exists()).To(BeTrue())
			Expect(certificate.Field("spec.issuerRef.kind").String()).To(Equal("Issuer"))
			Expect(certificate.Field("spec.issuerRef.name").String()).To(Equal("kubernetes-api"))
		})
	})

	Context("With global mode CustomCertificate", func() {
		BeforeEach(func() {
			hec.ValuesSet("controlPlaneManager.apiserver.publishAPI.ingress.https.mode", "Global")
			hec.ValuesSet("global.modules.https.mode", "CustomCertificate")
			hec.ValuesSetFromYaml("controlPlaneManager.internal.customCertificateData", `
tls.crt: CRTCRTCRT
tls.key: KEYKEYKEY
`)

			hec.HelmRender()
		})

		It("Should deploy secret certificate", func() {
			Expect(hec.KubernetesResource("Certificate", "kube-system", "kubernetes-tls-selfsigned").Exists()).To(BeFalse())
			Expect(hec.KubernetesResource("Certificate", "kube-system", "kubernetes-tls").Exists()).To(BeFalse())
			Expect(hec.KubernetesResource("Secret", "kube-system", "kubernetes-tls-customcertificate").Exists()).To(BeTrue())
			Expect(hec.KubernetesResource("Secret", "kube-system", "d8-publish-api-config").Field("data.httpsMode").String()).To(Equal("R2xvYmFs"))
		})
	})

	Context("With global mode CustomCertificate and Gateway API enabled", func() {
		BeforeEach(func() {
			hec.ValuesSet("controlPlaneManager.apiserver.publishAPI.ingress.https.mode", "Global")
			hec.ValuesSet("global.modules.https.mode", "CustomCertificate")
			hec.ValuesSetFromYaml("controlPlaneManager.internal.customCertificateData", `
tls.crt: CRTCRTCRT
tls.key: KEYKEYKEY
`)
			hec.ValuesSet("global.discovery.gatewayAPIDefaultGateway.name", "shared-gateway")
			hec.ValuesSet("global.discovery.gatewayAPIDefaultGateway.namespace", "d8-alb")

			hec.HelmRender()
		})

		// CustomCertificate has no per-mechanism validation, so Gateway API reuses the Ingress secret.
		It("Should deploy a single shared secret certificate for both Ingress and Gateway API", func() {
			Expect(hec.KubernetesResource("Secret", "kube-system", "kubernetes-tls-customcertificate").Exists()).To(BeTrue())
			Expect(hec.KubernetesResource("Secret", "kube-system", "kubernetes-httproute-tls-customcertificate").Exists()).To(BeFalse())
		})
	})

	Context("With publish API global mode", func() {
		BeforeEach(func() {
			hec.ValuesSet("controlPlaneManager.apiserver.publishAPI.ingress.https.mode", "Global")
			hec.ValuesSet("controlPlaneManager.apiserver.publishAPI.ingress.ingressClass", "my-ingress-class")
			hec.ValuesSet("controlPlaneManager.apiserver.publishAPI.ingress.https.global.kubeconfigGeneratorMasterCA", "simplecastring")
			hec.HelmRender()
		})
		It("Should use cluster issuer", func() {
			certificate := hec.KubernetesResource("Certificate", "kube-system", "kubernetes-tls")
			Expect(certificate.Field("spec.issuerRef.kind").String()).To(Equal("ClusterIssuer"))
			Expect(hec.KubernetesResource("Secret", "kube-system", "kubernetes-tls-customcertificate").Exists()).To(BeFalse())
		})
	})

	Context("With publish API global mode and route53 issuer", func() {
		BeforeEach(func() {
			hec.ValuesSet("controlPlaneManager.apiserver.publishAPI.ingress.https.mode", "Global")
			hec.ValuesSet("controlPlaneManager.apiserver.publishAPI.ingress.https.global.kubeconfigGeneratorMasterCA", "simplecastring")
			hec.ValuesSet("global.modules.https.certManager.clusterIssuerName", "route53")
			hec.HelmRender()
		})
		It("Should use cluster issuer and dns challenge", func() {
			certificate := hec.KubernetesResource("Certificate", "kube-system", "kubernetes-tls")
			Expect(certificate.Field("spec.issuerRef.kind").String()).To(Equal("ClusterIssuer"))
			Expect(certificate.Field("spec.issuerRef.name").String()).To(Equal("route53"))
			Expect(hec.KubernetesResource("Secret", "kube-system", "kubernetes-tls-customcertificate").Exists()).To(BeFalse())
		})
	})

	Context("With provider with enableBasicAuth option and ingress-nginx module v1.3.0 or newer", func() {
		BeforeEach(func() {
			hec.ValuesSet("global.discovery.ingressNginxAnnotationsVersion", "1.3.0")
			hec.ValuesSet("controlPlaneManager.internal.authn.enableBasicAuth", true)
			hec.ValuesSetFromYaml("controlPlaneManager.apiserver.publishAPI.ingress.whitelistSourceRanges", `
- 1.1.1.1
- 192.168.0.0/24
`)
			hec.HelmRender()
		})
		It("Should deploy basic auth access infrastructure", func() {
			Expect(hec.RenderError).ToNot(HaveOccurred())
			apiIngress := hec.KubernetesResource("Ingress", "kube-system", "kubernetes-api")
			Expect(apiIngress.Field(
				"metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/configuration-snippet").Exists()).To(BeFalse())
			Expect(apiIngress.Field(
				"metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/ingress-nginx-hsts").String()).To(Equal("true"))
			Expect(apiIngress.Field("spec.rules.0.http.paths.0.path").String()).To(Equal("/"))
			Expect(hec.KubernetesResource("Ingress", "kube-system", "kubernetes-api").Field(
				"metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/whitelist-source-range").String()).To(
				Equal("1.1.1.1,192.168.0.0/24"))

			healthIngress := hec.KubernetesResource("Ingress", "kube-system", "kubernetes-api-health-endpoints")
			Expect(healthIngress.Exists()).To(BeTrue())
			Expect(healthIngress.Field("metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/denylist-source-range").String()).To(Equal("0.0.0.0/0,::/0"))
			Expect(healthIngress.Field("spec.rules.0.http.paths.0.path").String()).To(Equal("/healthz"))
			Expect(healthIngress.Field("spec.rules.0.http.paths.0.pathType").String()).To(Equal("Prefix"))
			Expect(healthIngress.Field("spec.rules.0.http.paths.1.path").String()).To(Equal("/livez"))
			Expect(healthIngress.Field("spec.rules.0.http.paths.1.pathType").String()).To(Equal("Prefix"))
			Expect(healthIngress.Field("spec.rules.0.http.paths.2.path").String()).To(Equal("/readyz"))
			Expect(healthIngress.Field("spec.rules.0.http.paths.2.pathType").String()).To(Equal("Prefix"))

			Expect(hec.KubernetesResource("Secret", "kube-system", "d8-publish-api-config").Field("data.whitelistSourceRanges").String()).To(Equal("WzEuMS4xLjEgMTkyLjE2OC4wLjAvMjRd"))
			basicAuthIngress := hec.KubernetesResource("Ingress", "kube-system", "basic-auth-proxy")
			Expect(basicAuthIngress.Field(
				"metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/whitelist-source-range").Exists()).To(BeFalse())
			Expect(basicAuthIngress.Field(
				"metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/configuration-snippet").Exists()).To(BeFalse())
			Expect(basicAuthIngress.Field(
				"metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/backend-protocol").String()).To(Equal("HTTP"))
			Expect(basicAuthIngress.Field(
				"metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/canary").String()).To(Equal("true"))
			Expect(basicAuthIngress.Field(
				"metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/canary-by-header").String()).To(Equal("Authorization"))
			Expect(basicAuthIngress.Field(
				"metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/canary-by-header-pattern").String()).To(Equal("^(.*)Basic(.*)$"))
			Expect(basicAuthIngress.Field(
				"metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/rewrite-target").Exists()).To(BeFalse())
			Expect(basicAuthIngress.Field("spec.rules.0.http.paths.0.path").String()).To(Equal("/"))
			Expect(hec.KubernetesResource("Service", "kube-system", "basic-auth-proxy").Field("spec.type").String()).To(Equal("ExternalName"))
			Expect(hec.KubernetesResource("Service", "kube-system", "basic-auth-proxy").Field("spec.externalName").String()).To(Equal("basic-auth-proxy.d8-user-authn.svc.cluster.local"))

		})
	})

	Context("With provider with enableBasicAuth option and ingress-nginx module version not discovered", func() {
		BeforeEach(func() {
			hec.ValuesSet("controlPlaneManager.internal.authn.enableBasicAuth", true)
			hec.ValuesSetFromYaml("controlPlaneManager.apiserver.publishAPI.ingress.whitelistSourceRanges", `
- 1.1.1.1
- 192.168.0.0/24
`)
			hec.HelmRender()
		})
		It("Should deploy basic auth access infrastructure with configuration snippets", func() {
			Expect(hec.RenderError).ToNot(HaveOccurred())
			apiIngress := hec.KubernetesResource("Ingress", "kube-system", "kubernetes-api")
			Expect(apiIngress.Field(
				"metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/configuration-snippet").String()).To(
				Equal("if ($http_authorization ~ \"^(.*)Basic(.*)$\") {\n  rewrite ^(.*)$ /basic-auth$1;\n}\nlocation ~ ^/(healthz|livez|readyz) {\n  deny all;\n  return 403;\n}\n"))
			Expect(apiIngress.Field(
				"metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/ingress-nginx-hsts").Exists()).To(BeFalse())
			Expect(apiIngress.Field("spec.rules.0.http.paths.0.path").Exists()).To(BeFalse())
			Expect(apiIngress.Field(
				"metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/whitelist-source-range").String()).To(
				Equal("1.1.1.1,192.168.0.0/24"))
			Expect(hec.KubernetesResource("Ingress", "kube-system", "kubernetes-api-health-endpoints").Exists()).To(BeFalse())

			Expect(hec.KubernetesResource("Secret", "kube-system", "d8-publish-api-config").Field("data.whitelistSourceRanges").String()).To(Equal("WzEuMS4xLjEgMTkyLjE2OC4wLjAvMjRd"))
			basicAuthIngress := hec.KubernetesResource("Ingress", "kube-system", "basic-auth-proxy")
			Expect(basicAuthIngress.Field(
				"metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/whitelist-source-range").String()).To(
				Equal("1.1.1.1,192.168.0.0/24"))
			Expect(basicAuthIngress.Field(
				"metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/rewrite-target").String()).To(Equal("/$2"))
			Expect(basicAuthIngress.Field(
				"metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/canary").Exists()).To(BeFalse())
			Expect(basicAuthIngress.Field("spec.rules.0.http.paths.0.path").String()).To(Equal("/basic-auth(\\/?)(.*)"))
			Expect(hec.KubernetesResource("Service", "kube-system", "basic-auth-proxy").Field("spec.type").String()).To(Equal("ExternalName"))
			Expect(hec.KubernetesResource("Service", "kube-system", "basic-auth-proxy").Field("spec.externalName").String()).To(Equal("basic-auth-proxy.d8-user-authn.svc.cluster.local"))
		})
	})

	Context("With cert-manager enabled but global HTTPS disabled and ingress-nginx module v1.3.0 or newer", func() {
		BeforeEach(func() {
			hec.ValuesSet("global.discovery.ingressNginxAnnotationsVersion", "1.3.0")
			hec.ValuesSet("global.modules.https.mode", "Disabled")
			hec.ValuesSet("controlPlaneManager.internal.authn.enableBasicAuth", false)
			hec.HelmRender()
		})

		It("Should not set HSTS without TLS", func() {
			Expect(hec.RenderError).ToNot(HaveOccurred())
			apiIngress := hec.KubernetesResource("Ingress", "kube-system", "kubernetes-api")
			Expect(apiIngress.Field(
				"metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/ingress-nginx-hsts").Exists()).To(BeFalse())
			Expect(apiIngress.Field("spec.tls").Exists()).To(BeFalse())
		})
	})

	Context("Without basic auth and ingress-nginx module v1.3.0 or newer", func() {
		BeforeEach(func() {
			hec.ValuesSet("global.discovery.ingressNginxAnnotationsVersion", "1.3.0")
			hec.ValuesSet("controlPlaneManager.internal.authn.enableBasicAuth", false)
			hec.HelmRender()
		})

		It("Should expose health endpoints only through the denylist ingress", func() {
			Expect(hec.RenderError).ToNot(HaveOccurred())
			Expect(hec.KubernetesResource("Ingress", "kube-system", "kubernetes-api").Field(
				"metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/configuration-snippet").Exists()).To(BeFalse())
			Expect(hec.KubernetesResource("Ingress", "kube-system", "kubernetes-api-health-endpoints").Exists()).To(BeTrue())
		})
	})

	DescribeTable("Without basic auth and ingress-nginx module version unknown or older than v1.3.0",
		func(setVersion func()) {
			setVersion()
			hec.ValuesSet("controlPlaneManager.internal.authn.enableBasicAuth", false)
			hec.HelmRender()

			Expect(hec.RenderError).ToNot(HaveOccurred())
			Expect(hec.KubernetesResource("Ingress", "kube-system", "kubernetes-api").Field(
				"metadata.annotations.nginx\\.ingress\\.kubernetes\\.io/configuration-snippet").String()).To(
				Equal("location ~ ^/(healthz|livez|readyz) {\n  deny all;\n  return 403;\n}\n"))
			Expect(hec.KubernetesResource("Ingress", "kube-system", "kubernetes-api-health-endpoints").Exists()).To(BeFalse())
		},
		Entry("version is not discovered", func() {}),
		Entry("version is empty", func() { hec.ValuesSet("global.discovery.ingressNginxAnnotationsVersion", "") }),
		Entry("version is not a semver", func() { hec.ValuesSet("global.discovery.ingressNginxAnnotationsVersion", "broken") }),
		Entry("version is v1.2.0", func() { hec.ValuesSet("global.discovery.ingressNginxAnnotationsVersion", "1.2.0") }),
	)

	Context("Default service loadBalancer", func() {
		BeforeEach(func() {
			hec.ValuesSet("controlPlaneManager.apiserver.publishAPI.ingress.enabled", false)
			hec.ValuesSet("controlPlaneManager.apiserver.publishAPI.loadBalancer.enabled", true)
			hec.HelmRender()
		})
		It("Should render service loadBalancer", func() {
			Expect(hec.RenderError).ToNot(HaveOccurred())
			Expect(hec.KubernetesResource("Service", "kube-system", "d8-control-plane-apiserver").Exists()).To(BeTrue())
			Expect(hec.KubernetesResource("Service", "kube-system", "kubernetes").Exists()).To(BeFalse())

			service := hec.KubernetesResource("Service", "kube-system", "d8-control-plane-apiserver")
			port := int(service.Field("spec.ports").Array()[0].Map()["port"].Int())
			Expect(port).To(Equal(443))
		})
	})

	Context("Service loadBalancer with custom port, sourceRanges, annotation", func() {
		BeforeEach(func() {
			hec.ValuesSet("controlPlaneManager.apiserver.publishAPI.loadBalancer.enabled", true)
			hec.ValuesSet("controlPlaneManager.apiserver.publishAPI.loadBalancer.port", 4343)
			hec.ValuesSetFromYaml("controlPlaneManager.apiserver.publishAPI.loadBalancer.sourceRanges", `
- 1.1.1.1/32
- 192.168.0.0/24
`)
			hec.ValuesSetFromYaml("controlPlaneManager.apiserver.publishAPI.loadBalancer.annotations", `
service.beta.kubernetes.io/aws-load-balancer-type: nlb
foo: bar
`)
			hec.HelmRender()
		})
		It("Should render custom settings for service loadBalancer", func() {
			Expect(hec.RenderError).ToNot(HaveOccurred())
			Expect(hec.KubernetesResource("Service", "kube-system", "d8-control-plane-apiserver").Exists()).To(BeTrue())
			Expect(hec.KubernetesResource("Service", "kube-system", "kubernetes").Exists()).To(BeTrue())

			service := hec.KubernetesResource("Service", "kube-system", "d8-control-plane-apiserver")

			port := int(service.Field("spec.ports").Array()[0].Map()["port"].Int())
			Expect(port).To(Equal(4343))

			sourceRanges := []string{}
			for _, r := range service.Field("spec.loadBalancerSourceRanges").Array() {
				sourceRanges = append(sourceRanges, r.String())
			}
			Expect(sourceRanges).To(ContainElements("1.1.1.1/32", "192.168.0.0/24"))

			Expect(service.Field("metadata.annotations.service\\.beta\\.kubernetes\\.io/aws-load-balancer-type").String()).To(Equal("nlb"))
			Expect(service.Field("metadata.annotations.foo").String()).To(Equal("bar"))
		})
	})
	Context("With cert-manager not (yet) enabled and SelfSigned (default)", func() {
		BeforeEach(func() {
			hec.ValuesSet("global.enabledModules", []string{""})
			hec.HelmRender()
		})
		It("Should deploy publish api and config export secret", func() {
			Expect(hec.RenderError).ToNot(HaveOccurred())
			ingress := hec.KubernetesResource("Ingress", "kube-system", "kubernetes-api")
			Expect(ingress.Field("spec.tls").Exists()).To(BeFalse())
			Expect(hec.KubernetesResource("Certificate", "kube-system", "kubernetes-tls-selfsigned").Exists()).To(BeFalse())
			Expect(hec.KubernetesResource("Certificate", "kube-system", "kubernetes-tls").Exists()).To(BeFalse())
			Expect(hec.KubernetesResource("Secret", "kube-system", "kubernetes-tls-customcertificate").Exists()).To(BeFalse())
		})
	})
	Context("With cert-manager not (yet) enabled and Global", func() {
		BeforeEach(func() {
			hec.ValuesSet("controlPlaneManager.apiserver.publishAPI.ingress.https.mode", "Global")
			hec.ValuesSet("global.enabledModules", []string{""})
			hec.HelmRender()
		})
		It("Should deploy publish api and config export secret", func() {
			Expect(hec.RenderError).ToNot(HaveOccurred())
			ingress := hec.KubernetesResource("Ingress", "kube-system", "kubernetes-api")
			Expect(ingress.Field("spec.tls").Exists()).To(BeFalse())
			Expect(hec.KubernetesResource("Certificate", "kube-system", "kubernetes-tls-selfsigned").Exists()).To(BeFalse())
			Expect(hec.KubernetesResource("Certificate", "kube-system", "kubernetes-tls").Exists()).To(BeFalse())
			Expect(hec.KubernetesResource("Secret", "kube-system", "kubernetes-tls-customcertificate").Exists()).To(BeFalse())
		})
	})
	Context("With cert-manager disabled and CustomCertificate", func() {
		BeforeEach(func() {
			hec.ValuesSet("global.enabledModules", []string{""})
			hec.ValuesSet("controlPlaneManager.apiserver.publishAPI.ingress.https.mode", "Global")
			hec.ValuesSet("global.modules.https.mode", "CustomCertificate")
			hec.ValuesSetFromYaml("controlPlaneManager.internal.customCertificateData", `
tls.crt: CRTCRTCRT
tls.key: KEYKEYKEY
`)
			hec.HelmRender()
		})
		It("Should deploy publish api and config export secret", func() {
			fmt.Println(hec.KubernetesResource("Ingress", "kube-system", "kubernetes-api"))

			Expect(hec.RenderError).ToNot(HaveOccurred())
			ingress := hec.KubernetesResource("Ingress", "kube-system", "kubernetes-api")
			Expect(ingress.Field("spec.tls").Exists()).To(BeTrue())
			Expect(ingress.Field("spec.tls").Array()[0].Map()["secretName"].String()).To(Equal("kubernetes-tls-customcertificate"))
			Expect(hec.KubernetesResource("Certificate", "kube-system", "kubernetes-tls-selfsigned").Exists()).To(BeFalse())
			Expect(hec.KubernetesResource("Certificate", "kube-system", "kubernetes-tls").Exists()).To(BeFalse())
			Expect(hec.KubernetesResource("Secret", "kube-system", "kubernetes-tls-customcertificate").Exists()).To(BeTrue())
		})
	})
	Context("With global https Disabled", func() {
		BeforeEach(func() {
			hec.ValuesSet("global.enabledModules", []string{""})
			hec.ValuesSet("controlPlaneManager.apiserver.publishAPI.ingress.https.mode", "Global")
			hec.ValuesSet("global.modules.https.mode", "Disabled")
			hec.HelmRender()
		})
		It("Should deploy publish api and config export secret", func() {
			fmt.Println(hec.KubernetesResource("Ingress", "kube-system", "kubernetes-api"))

			Expect(hec.RenderError).ToNot(HaveOccurred())
			secret := hec.KubernetesResource("Secret", "kube-system", "d8-publish-api-config")
			Expect(secret.Field("data.externalURL").String()).To(Equal(base64.StdEncoding.EncodeToString([]byte("http://api.example.com"))))
			ingress := hec.KubernetesResource("Ingress", "kube-system", "kubernetes-api")
			Expect(ingress.Field("spec.tls").Exists()).To(BeFalse())
			Expect(hec.KubernetesResource("Certificate", "kube-system", "kubernetes-tls-selfsigned").Exists()).To(BeFalse())
			Expect(hec.KubernetesResource("Certificate", "kube-system", "kubernetes-tls").Exists()).To(BeFalse())
			Expect(hec.KubernetesResource("Secret", "kube-system", "kubernetes-tls-customcertificate").Exists()).To(BeFalse())
		})
	})
	Context("With global https OnlyInURI", func() {
		BeforeEach(func() {
			hec.ValuesSet("global.enabledModules", []string{""})
			hec.ValuesSet("controlPlaneManager.apiserver.publishAPI.ingress.https.mode", "Global")
			hec.ValuesSet("global.modules.https.mode", "OnlyInURI")
			hec.HelmRender()
		})
		It("Should deploy publish api and config export secret", func() {
			fmt.Println(hec.KubernetesResource("Ingress", "kube-system", "kubernetes-api"))

			Expect(hec.RenderError).ToNot(HaveOccurred())
			secret := hec.KubernetesResource("Secret", "kube-system", "d8-publish-api-config")
			Expect(secret.Field("data.externalURL").String()).To(Equal(base64.StdEncoding.EncodeToString([]byte("https://api.example.com"))))
			ingress := hec.KubernetesResource("Ingress", "kube-system", "kubernetes-api")
			Expect(ingress.Field("spec.tls").Exists()).To(BeFalse())
			Expect(hec.KubernetesResource("Certificate", "kube-system", "kubernetes-tls-selfsigned").Exists()).To(BeFalse())
			Expect(hec.KubernetesResource("Certificate", "kube-system", "kubernetes-tls").Exists()).To(BeFalse())
			Expect(hec.KubernetesResource("Secret", "kube-system", "kubernetes-tls-customcertificate").Exists()).To(BeFalse())
		})
	})
})
