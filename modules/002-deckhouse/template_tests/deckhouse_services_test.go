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

	. "github.com/deckhouse/deckhouse/testing/helm"
)

// service.yaml and deckhouse-leader-service.yaml put the leader among the Deckhouse pods behind the
// Services deckhouse and deckhouse-leader. The controller labels its pod leader: "true" once it holds
// the lease, and the admission webhooks of deckhouse-webhook call the deckhouse Service.

var _ = Describe("Module :: deckhouse :: Services of the leader ::", func() {
	f := SetupHelmConfig(`{deckhouse: {internal: {currentReleaseImageName: test }}}`)

	BeforeEach(func() {
		f.ValuesSetFromYaml("global", globalValues+clusterIsBootstrapped)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("deckhouse", moduleValuesForMasterNode)
		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())
	})

	services := []string{"deckhouse", "deckhouse-leader"}

	It("send to the leader only, ready or not", func() {
		for _, name := range services {
			service := f.KubernetesResource("Service", "d8-system", name)
			Expect(service.Exists()).To(BeTrue(), "the %s Service should be rendered", name)
			Expect(service.Field("spec.selector").String()).To(MatchJSON(`{"app":"deckhouse","leader":"true"}`),
				"the followers serve no webhooks")
			Expect(service.Field("spec.publishNotReadyAddresses").Bool()).To(BeTrue(),
				"the leader serves before its pod is ready")
		}
		Expect(f.KubernetesResource("Deployment", "d8-system", "deckhouse").Field("spec.template.metadata.labels.app").String()).
			To(Equal("deckhouse"))
	})

	// expectPorts checks the port names of each Service and the container port behind every one.
	expectPorts := func(portNames map[string][]string) {
		deployment := f.KubernetesResource("Deployment", "d8-system", "deckhouse")
		expectedPorts := map[string]struct {
			port          int64
			targetPort    string
			container     string
			containerPort int64
		}{
			"self":           {8080, "self", "deckhouse", 4222},
			"webhook":        {4223, "webhook", "deckhouse", 4223},
			"controller-api": {4204, "https", "deckhouse", 4204},
		}

		for _, name := range services {
			service := f.KubernetesResource("Service", "d8-system", name)
			Expect(service.Field("spec.ports").Array()).To(HaveLen(len(portNames[name])), name)

			for _, portName := range portNames[name] {
				expected := expectedPorts[portName]
				port := service.Field(`spec.ports.#(name=="` + portName + `")`)
				Expect(port.Get("port").Int()).To(Equal(expected.port), "%s Service port %s", name, portName)
				Expect(port.Get("targetPort").String()).To(Equal(expected.targetPort), "%s Service port %s", name, portName)

				container := deployment.Field(`spec.template.spec.containers.#(name=="` + expected.container + `")`)
				Expect(container.Get(`ports.#(name=="`+expected.targetPort+`").containerPort`).Int()).To(Equal(expected.containerPort),
					"the %s port of the %s Service should send to the %s container", portName, name, expected.container)
			}
		}
	}

	It("send each service port to the intended container port", func() {
		expectPorts(map[string][]string{
			"deckhouse":        {"self", "webhook"},
			"deckhouse-leader": {"self", "webhook"},
		})
	})

	// Clients of the controller take the controller-api port as the sign of the protected mode.
	It("publish the controller API port on the leader Service only when the controller API is protected", func() {
		f.ValuesSet("deckhouse.enableProtectedControllerAPI", true)
		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())

		expectPorts(map[string][]string{
			"deckhouse":        {"self", "webhook"},
			"deckhouse-leader": {"self", "webhook", "controller-api"},
		})
	})

	It("serve every webhook of deckhouse-webhook on a port of the deckhouse Service", func() {
		ports := map[int64]bool{}
		for _, port := range f.KubernetesResource("Service", "d8-system", "deckhouse").Field("spec.ports").Array() {
			ports[port.Get("port").Int()] = true
		}

		webhooks := f.KubernetesGlobalResource("ValidatingWebhookConfiguration", "deckhouse-webhook").Field("webhooks").Array()
		Expect(webhooks).ToNot(BeEmpty())
		for _, webhook := range webhooks {
			service := webhook.Get("clientConfig.service")
			Expect(service.Get("name").String()).To(Equal("deckhouse"))
			Expect(service.Get("namespace").String()).To(Equal("d8-system"))
			Expect(ports).To(HaveKey(service.Get("port").Int()), webhook.Get("name").String())
		}
	})

	It("keeps the deckhouse Service when Helm removes it from the release", func() {
		Expect(f.KubernetesResource("Service", "d8-system", "deckhouse").Field(`metadata.annotations.helm\.sh/resource-policy`).String()).
			To(Equal("keep"))
	})
})
