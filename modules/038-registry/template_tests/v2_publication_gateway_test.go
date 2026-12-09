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
	"encoding/json"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/ginkgo/extensions/table"
	. "github.com/onsi/gomega"

	. "github.com/deckhouse/deckhouse/testing/helm"
	"github.com/deckhouse/deckhouse/testing/library/object_store"
)

// albAnnotation reads one alb.network.deckhouse.io annotation of an HTTPRoute.
func albAnnotation(route object_store.KubeObject, name string) string {
	return route.Field("metadata.annotations.alb\\.network\\.deckhouse\\.io/" + name).String()
}

// The publication endpoint through Gateway API, the alternative to the Ingress for a cluster whose traffic
// enters through a Gateway. What a push needs from the Ingress — the client certificate of the write
// listener, the leader-only Service, a long idle timeout, the source ranges — it needs from the route too,
// in the alb module's terms; and it must not appear where the cluster has no Gateway to attach it to.
var _ = Describe("Module :: registry :: helm template :: v2 publication endpoint through Gateway API", func() {
	f := SetupHelmConfig(``)

	gatewayKinds := WithAPIVersions(
		"gateway.networking.k8s.io/v1/HTTPRoute",
		"gateway.networking.k8s.io/v1/ListenerSet",
	)
	withGateway := func() {
		f.ValuesSet("global.discovery.gatewayAPIDefaultGateway.name", "shared-gateway")
		f.ValuesSet("global.discovery.gatewayAPIDefaultGateway.namespace", "d8-alb")
	}
	render := func(registryValues string, set func(), options ...Option) {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("registry", registryValues)
		set()
		f.HelmRender(options...)
		Expect(f.RenderError).ShouldNot(HaveOccurred())
	}
	published := func() bool {
		return f.KubernetesResource("HTTPRoute", "d8-system", "registry-push").Exists() ||
			f.KubernetesResource("ListenerSet", "d8-system", "registry-push").Exists()
	}

	Context("a cluster with a Gateway", func() {
		BeforeEach(func() { render(v2WithCustomCertificate, withGateway, gatewayKinds) })

		It("attaches a listener for the registry domain to the Gateway", func() {
			listeners := f.KubernetesResource("ListenerSet", "d8-system", "registry-push")
			Expect(listeners.Exists()).To(BeTrue())
			Expect(listeners.Field("spec.parentRef.name").String()).To(Equal("shared-gateway"))
			Expect(listeners.Field("spec.parentRef.namespace").String()).To(Equal("d8-alb"))

			https := listeners.Field(`spec.listeners.#(name=="registry-push")`)
			Expect(https.Get("hostname").String()).To(Equal("registry.example.com"))
			Expect(https.Get("port").Int()).To(BeEquivalentTo(443))
			Expect(https.Get("protocol").String()).To(Equal("HTTPS"))
			// The operator's certificate is the copy the Ingress names: one copy for both.
			Expect(https.Get("tls.certificateRefs.0.name").String()).
				To(Equal("registry-ingress-tls-customcertificate"))
			Expect(f.KubernetesResource("Secret", "d8-system", "registry-ingress-tls-customcertificate").Exists()).
				To(BeTrue())

			redirect := f.KubernetesResource("HTTPRoute", "d8-system", "registry-push-redirect")
			Expect(redirect.Exists()).To(BeTrue())
			Expect(redirect.Field("spec.parentRefs.0.sectionName").String()).To(Equal("registry-push-redirect"))
			Expect(redirect.Field("spec.rules.0.filters.0.requestRedirect.scheme").String()).To(Equal("https"))
		})

		It("sends a push to the leader's write listener, as the Ingress does", func() {
			route := f.KubernetesResource("HTTPRoute", "d8-system", "registry-push")
			Expect(route.Exists()).To(BeTrue())
			Expect(route.Field("spec.hostnames").Array()).To(HaveLen(1))
			Expect(route.Field("spec.hostnames.0").String()).To(Equal("registry.example.com"))
			Expect(route.Field("spec.parentRefs.0.kind").String()).To(Equal("ListenerSet"))
			Expect(route.Field("spec.parentRefs.0.sectionName").String()).To(Equal("registry-push"))

			// The Service the controller points at the leader alone, not one over every replica.
			backend := route.Field("spec.rules.0.backendRefs.0")
			Expect(backend.Get("name").String()).To(Equal("registry-push"))
			service := f.KubernetesResource("Service", "d8-system", "registry-push")
			Expect(service.Exists()).To(BeTrue())
			Expect(backend.Get("port").Int()).To(Equal(service.Field("spec.ports.0.port").Int()))
			Expect(service.Field("spec.ports.0.targetPort").Int()).To(BeEquivalentTo(4283))

			// Published beside the Ingress, not instead of it, unless the Ingress is turned off.
			Expect(f.KubernetesResource("Ingress", "d8-system", "registry-push").Exists()).To(BeTrue())
		})

		// The write listener refuses a handshake without the certificate the module issued to its front,
		// so without it every push through the Gateway fails at TLS.
		It("presents the client certificate the write listener requires", func() {
			route := f.KubernetesResource("HTTPRoute", "d8-system", "registry-push")

			var settings struct {
				Mode               string `json:"mode"`
				InsecureSkipVerify bool   `json:"insecureSkipVerify"`
				Secret             string `json:"secret"`
			}
			Expect(json.Unmarshal([]byte(albAnnotation(route, "backend-tls-settings")), &settings)).To(Succeed())
			Expect(settings.Mode).To(Equal("MUTUAL"))
			Expect(settings.Secret).To(Equal("d8-system/registry-storage-ingress-client"),
				"the certificate of the Ingress, in the route's own namespace, which needs no ReferenceGrant")
			Expect(settings.InsecureSkipVerify).To(BeTrue(), "the Ingress does not verify the storage either")

			// The alb module ignores a secret with no ca.crt and presents no certificate at all.
			client := f.KubernetesResource("Secret", "d8-system", "registry-storage-ingress-client")
			Expect(client.Exists()).To(BeTrue())
			Expect(client.Field("data").Map()).To(HaveKey("ca.crt"))
			Expect(client.Field("data").Map()).To(HaveKey("tls.crt"))
			Expect(client.Field("data").Map()).To(HaveKey("tls.key"))
		})

		// A layer of `d8 mirror push` is one request of up to several gigabytes.
		It("streams a push and ends only a stalled one", func() {
			route := f.KubernetesResource("HTTPRoute", "d8-system", "registry-push")
			Expect(albAnnotation(route, "idle-timeout")).To(Equal("600"))
			// Envoy streams a body and sets no limit on it by default; this annotation turns buffering on.
			Expect(route.Field(`metadata.annotations.alb\.network\.deckhouse\.io/buffer-max-request-bytes`).Exists()).
				To(BeFalse())
			Expect(route.Field(`metadata.annotations.alb\.network\.deckhouse\.io/request-body-buffer-limit`).Exists()).
				To(BeFalse())
		})

		It("sends HSTS under a trusted certificate", func() {
			route := f.KubernetesResource("HTTPRoute", "d8-system", "registry-push")
			header := route.Field(`spec.rules.0.filters.#(type=="ResponseHeaderModifier").responseHeaderModifier.add.0`)
			Expect(header.Get("name").String()).To(Equal("Strict-Transport-Security"))
		})

		It("leaves the source ranges open when none are set", func() {
			route := f.KubernetesResource("HTTPRoute", "d8-system", "registry-push")
			Expect(route.Field(`metadata.annotations.alb\.network\.deckhouse\.io/whitelist-source-range`).Exists()).
				To(BeFalse())
		})
	})

	It("applies whitelistSourceRanges on the route", func() {
		render(v2AirGap, withGateway, gatewayKinds)
		route := f.KubernetesResource("HTTPRoute", "d8-system", "registry-push")
		Expect(route.Exists()).To(BeTrue())
		Expect(albAnnotation(route, "whitelist-source-range")).To(Equal("10.0.0.0/10,192.168.0.0/16"))
	})

	// A cluster whose traffic enters through the Gateway alone turns the Ingress off, and the push still
	// has a way in.
	It("publishes through the Gateway alone when Ingress is turned off", func() {
		render(v2WithCustomCertificate, func() {
			withGateway()
			f.ValuesSet("global.modules.ingress.enabled", false)
		}, gatewayKinds)

		Expect(f.KubernetesResource("Ingress", "d8-system", "registry-push").Exists()).To(BeFalse())
		Expect(f.KubernetesResource("HTTPRoute", "d8-system", "registry-push").Exists()).To(BeTrue())
		Expect(f.KubernetesResource("Service", "d8-system", "registry-push").Exists()).To(BeTrue(),
			"the route leads to it")
		Expect(f.KubernetesResource("Secret", "d8-system", "registry-ingress-tls-customcertificate").Exists()).
			To(BeTrue(), "the listener names it")
	})

	It("turns the Ingress off with no Gateway to replace it", func() {
		render(v2Enabled, func() { f.ValuesSet("global.modules.ingress.enabled", false) })

		Expect(f.KubernetesResource("Ingress", "d8-system", "registry-push").Exists()).To(BeFalse())
		Expect(published()).To(BeFalse())
	})

	// letsencrypt answers its challenge through the ingress controller; the Gateway has issuers of its own.
	It("requests the listener's certificate from the Gateway's issuer under CertManager", func() {
		render(v2Enabled, func() {
			withGateway()
			f.ValuesSet("global.modules.https.mode", "CertManager")
			f.ValuesSet("global.modules.https.certManager.clusterIssuerName", "letsencrypt")
		}, gatewayKinds)

		certificate := f.KubernetesResource("Certificate", "d8-system", "registry-push-httproute")
		Expect(certificate.Exists()).To(BeTrue())
		Expect(certificate.Field("spec.issuerRef.name").String()).To(Equal("letsencrypt-gateway-shared-gateway"))
		Expect(certificate.Field("spec.secretName").String()).To(Equal("registry-httproute-tls"))
		Expect(certificate.Field("spec.dnsNames.0").String()).To(Equal("registry.example.com"))

		listeners := f.KubernetesResource("ListenerSet", "d8-system", "registry-push")
		Expect(listeners.Field(`spec.listeners.#(name=="registry-push").tls.certificateRefs.0.name`).String()).
			To(Equal("registry-httproute-tls"))

		// The Ingress keeps its own.
		ingressCertificate := f.KubernetesResource("Certificate", "d8-system", "registry-push")
		Expect(ingressCertificate.Field("spec.issuerRef.name").String()).To(Equal("letsencrypt"))
		Expect(ingressCertificate.Field("spec.secretName").String()).To(Equal("registry-ingress-tls"))
	})

	It("listens on plain HTTP when https is disabled", func() {
		render(v2Enabled, func() {
			withGateway()
			f.ValuesSet("global.modules.https.mode", "Disabled")
		}, gatewayKinds)

		listeners := f.KubernetesResource("ListenerSet", "d8-system", "registry-push")
		Expect(listeners.Field("spec.listeners").Array()).To(HaveLen(1))
		Expect(listeners.Field("spec.listeners.0.port").Int()).To(BeEquivalentTo(80))
		Expect(listeners.Field("spec.listeners.0.protocol").String()).To(Equal("HTTP"))
		Expect(f.KubernetesResource("HTTPRoute", "d8-system", "registry-push-redirect").Exists()).To(BeFalse())

		route := f.KubernetesResource("HTTPRoute", "d8-system", "registry-push")
		Expect(route.Exists()).To(BeTrue())
		Expect(route.Field("spec.rules.0.filters").Exists()).To(BeFalse())
		Expect(f.KubernetesResource("Certificate", "d8-system", "registry-push-httproute").Exists()).To(BeFalse())
	})

	DescribeTable("is not published",
		func(registryValues string, set func(), options ...Option) {
			render(registryValues, set, options...)
			Expect(published()).To(BeFalse())
		},
		Entry("without a Gateway", v2Enabled, func() {}, gatewayKinds),
		Entry("with Gateway API turned off", v2Enabled, func() {
			withGateway()
			f.ValuesSet("global.modules.gatewayAPI.enabled", false)
		}, gatewayKinds),
		Entry("when the cluster does not serve the Gateway API kinds", v2Enabled, withGateway),
		Entry("without the cache", v2EnabledUnmanaged, withGateway, gatewayKinds),
	)
})
