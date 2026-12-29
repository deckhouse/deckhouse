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
	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	"github.com/tidwall/gjson"

	. "github.com/deckhouse/deckhouse/testing/helm"
)

// The protected controller API is off by default.
// The controller then listens on the Pod IP, and its clients reach it without the proxy.
var _ = Describe("Module :: deckhouse :: direct controller access ::", func() {
	f := SetupHelmConfig(`{deckhouse: {internal: {currentReleaseImageName: test}}}`)

	BeforeEach(func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("deckhouse", moduleValuesForMasterNode)
	})

	render := func(bootstrapped bool) {
		f.ValuesSet("global.clusterIsBootstrapped", bootstrapped)
		f.HelmRender(WithAPIVersions("monitoring.coreos.com/v1/PodMonitor"))
		Expect(f.RenderError).NotTo(HaveOccurred())
	}

	controllerContainer := func() gjson.Result {
		controller := f.KubernetesResource("Deployment", "d8-system", "deckhouse").
			Field("spec.template.spec.containers.#(name==deckhouse)")
		Expect(controller.Exists()).To(BeTrue())
		return controller.Result
	}

	It("listens on the Pod IP and answers the readiness probe itself", func() {
		for _, bootstrapped := range []bool{false, true} {
			render(bootstrapped)
			controller := controllerContainer()

			bind := controller.Get("env.#(name==ADDON_OPERATOR_LISTEN_ADDRESS)")
			Expect(bind.Get("value").String()).To(BeEmpty())
			Expect(bind.Get("valueFrom.fieldRef.fieldPath").String()).To(Equal("status.podIP"))
			Expect(controller.Get("env.#(name==DECKHOUSE_ENABLE_PROTECTED_CONTROLLER_API).value").String()).NotTo(Equal("true"))
			Expect(controller.Get("env.#(name==DECKHOUSE_RBAC_PROXY_TLS_CA_FILE)").Exists()).To(BeFalse())
			Expect(controller.Get("readinessProbe.httpGet").String()).To(MatchJSON(`{
				"host": "",
				"path": "/readyz",
				"port": 4222,
				"scheme": "HTTP"
			}`))
		}
	})

	It("renders the same controller container when the option is switched off explicitly", func() {
		render(true)
		byDefault := controllerContainer()

		f.ValuesSet("deckhouse.enableProtectedControllerAPI", false)
		render(true)
		switchedOff := controllerContainer()

		Expect(switchedOff.Get("env.#(name==DECKHOUSE_ENABLE_PROTECTED_CONTROLLER_API).value").String()).To(Equal("false"))
		Expect(switchedOff.Get("env.#(name==ADDON_OPERATOR_LISTEN_ADDRESS)").String()).
			To(MatchJSON(byDefault.Get("env.#(name==ADDON_OPERATOR_LISTEN_ADDRESS)").String()))
		Expect(switchedOff.Get("readinessProbe").String()).To(MatchJSON(byDefault.Get("readinessProbe").String()))
	})

	It("returns to the Pod IP after Helm adopts the bootstrap Deployment", func() {
		render(false)
		controller := adoptBootstrapDeployment(f.KubernetesResource("Deployment", "d8-system", "deckhouse"))

		// A non-empty value next to valueFrom makes the Deployment invalid.
		bind := controller.Get("env.#(name==ADDON_OPERATOR_LISTEN_ADDRESS)")
		Expect(bind.Get("value").String()).To(BeEmpty())
		Expect(bind.Get("valueFrom.fieldRef.fieldPath").String()).To(Equal("status.podIP"))

		probe := controller.Get("readinessProbe.httpGet")
		Expect(probe.Get("host").String()).To(BeEmpty())
		Expect(probe.Get("path").String()).To(Equal("/readyz"))
		Expect(probe.Get("port").Int()).To(Equal(int64(4222)))
		Expect(probe.Get("scheme").String()).To(Equal("HTTP"))
	})

	It("runs the legacy debug proxy with its own readiness and liveness probes", func() {
		for _, bootstrapped := range []bool{false, true} {
			render(bootstrapped)
			pod := f.KubernetesResource("Deployment", "d8-system", "deckhouse").Field("spec.template.spec")
			Expect(pod.Get("containers").Array()).To(HaveLen(2))
			proxy := pod.Get("containers.#(name==kube-rbac-proxy)")
			Expect(proxy.Get("ports.#(name==https).containerPort").Int()).To(Equal(int64(4204)))
			for _, probe := range []string{"readinessProbe", "livenessProbe"} {
				Expect(proxy.Get(probe + ".httpGet").String()).To(MatchJSON(`{"path":"/livez","scheme":"HTTPS","port":4204}`))
			}
			controller := pod.Get("containers.#(name==deckhouse)")
			Expect(controller.Get("env.#(name==DEBUG_HTTP_SERVER_ADDR).value").String()).To(Equal("127.0.0.1:9652"))
			Expect(controller.Get("volumeMounts.#(name==rbac-proxy-tls)").Exists()).To(BeFalse())
		}
	})

	It("scrapes both controller endpoints on the controller port without credentials", func() {
		render(true)
		endpoints := f.KubernetesResource("PodMonitor", "d8-monitoring", "deckhouse").
			Field("spec.podMetricsEndpoints").Array()
		Expect(endpoints).To(HaveLen(2))
		for i, path := range []string{"/metrics", "/metrics/hooks"} {
			endpoint := endpoints[i]
			Expect(endpoint.Get("port").String()).To(Equal("self"))
			Expect(endpoint.Get("path").String()).To(Equal(path))
			for _, field := range []string{"scheme", "bearerTokenSecret", "tlsConfig"} {
				Expect(endpoint.Get(field).Exists()).To(BeFalse(), field)
			}
		}

		Expect(endpoints[0].Get("relabelings").String()).To(MatchJSON(`[
			{"sourceLabels": ["__meta_kubernetes_pod_container_port_number"], "regex": "4222", "action": "keep"},
			{"regex": "endpoint|container", "action": "labeldrop"},
			{"targetLabel": "tier", "replacement": "cluster"},
			{"targetLabel": "scrape_source", "replacement": "self"}
		]`))
		Expect(endpoints[0].Get("metricRelabelings").Array()).To(HaveLen(1))
		Expect(endpoints[0].Get("honorLabels").Bool()).To(BeFalse())
		Expect(endpoints[1].Get("honorLabels").Bool()).To(BeTrue())
		Expect(endpoints[1].Get("relabelings").String()).To(MatchJSON(`[
			{"regex": "endpoint|container", "action": "labeldrop"},
			{"targetLabel": "tier", "replacement": "cluster"},
			{"targetLabel": "scrape_source", "replacement": "hooks"}
		]`))
	})
})
