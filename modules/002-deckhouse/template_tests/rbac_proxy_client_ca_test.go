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
	"crypto/sha256"
	"fmt"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	. "github.com/deckhouse/deckhouse/testing/helm"
)

var _ = Describe("Module :: deckhouse :: rbac-proxy client CA ::", func() {
	f := SetupHelmConfig(`{deckhouse: {internal: {currentReleaseImageName: test}}}`)
	const valuePath = "deckhouse.internal.rbacProxyClientCA"
	const clientCA = "dh-test-secret-0123456789abcdef"
	const clientCAFileEnv = "DECKHOUSE_RBAC_PROXY_CLIENT_CA_FILE"
	const checksumPath = "spec.template.metadata.annotations.checksum/rbac-proxy-client-ca"

	BeforeEach(func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSet("global.internal.modules.kubeRBACProxyCA.cert", "dh-test-secret-012345678")
		f.ValuesSetFromYaml("deckhouse", moduleValuesForMasterNode)
		f.ValuesSet("deckhouse.enableProtectedControllerAPI", true)
	})

	render := func(bootstrapped bool, bundle string) {
		f.ValuesSet("global.clusterIsBootstrapped", bootstrapped)
		f.ValuesSet(valuePath, bundle)
		f.HelmRender(WithAPIVersions("monitoring.coreos.com/v1/PodMonitor"))
		Expect(f.RenderError).NotTo(HaveOccurred())
	}

	It("omits certificate authentication when no client CA is available", func() {
		for _, bootstrapped := range []bool{false, true} {
			render(bootstrapped, "")
			Expect(f.KubernetesResource("ConfigMap", "d8-system", "deckhouse-rbac-proxy-client-ca").Exists()).To(BeFalse())
			pod := f.KubernetesResource("Deployment", "d8-system", "deckhouse").Field("spec.template.spec")
			Expect(pod.Get("volumes.#(name==rbac-proxy-client-ca)").Exists()).To(BeFalse())
			for _, container := range pod.Get("containers").Array() {
				Expect(container.Get("volumeMounts.#(name==rbac-proxy-client-ca)").Exists()).To(BeFalse())
				Expect(container.Get("env.#(name==" + clientCAFileEnv + ")").Exists()).To(BeFalse())
			}
		}
	})

	It("gives the controller the complete public client CA bundle", func() {
		for _, bootstrapped := range []bool{false, true} {
			bundle := clientCA + "\n" + "dh-test-secret-0123456789abcdef0" + "\n"
			render(bootstrapped, bundle)
			configMap := f.KubernetesResource("ConfigMap", "d8-system", "deckhouse-rbac-proxy-client-ca")
			Expect(configMap.Exists()).To(BeTrue())
			Expect(configMap.Field("data").Map()).To(HaveLen(1))
			Expect(configMap.Field("data").Map()["ca.crt"].String()).To(Equal(bundle))

			pod := f.KubernetesResource("Deployment", "d8-system", "deckhouse").Field("spec.template.spec")
			Expect(pod.Get("volumes.#(name==rbac-proxy-client-ca).configMap").String()).To(MatchJSON(`{
				"name": "deckhouse-rbac-proxy-client-ca",
				"items": [{"key": "ca.crt", "path": "ca.crt"}]
			}`))
			controller := pod.Get("containers.#(name==deckhouse)")
			Expect(controller.Get("volumeMounts.#(name==rbac-proxy-client-ca)").String()).To(MatchJSON(`{
				"name": "rbac-proxy-client-ca",
				"mountPath": "/etc/deckhouse/rbac-proxy-client-ca",
				"readOnly": true
			}`))
			// A subPath mount is never refreshed, so a rotated CA would not reach the controller.
			Expect(controller.Get("volumeMounts.#(name==rbac-proxy-client-ca).subPath").Exists()).To(BeFalse())
			Expect(controller.Get("env.#(name==" + clientCAFileEnv + ").value").String()).
				To(Equal("/etc/deckhouse/rbac-proxy-client-ca/ca.crt"))
		}
	})

	It("preserves serving TLS and bearer-token monitoring when client authentication is enabled", func() {
		for _, bootstrapped := range []bool{false, true} {
			render(bootstrapped, "")
			beforeController := f.KubernetesResource("Deployment", "d8-system", "deckhouse").
				Field("spec.template.spec.containers.#(name==deckhouse)")
			beforeTLS := f.KubernetesResource("Secret", "d8-system", "deckhouse-rbac-proxy-tls").Field("data").String()
			beforeMonitor := f.KubernetesResource("PodMonitor", "d8-monitoring", "deckhouse").Field("spec").String()
			Expect(beforeMonitor).NotTo(BeEmpty())

			render(bootstrapped, clientCA)
			afterController := f.KubernetesResource("Deployment", "d8-system", "deckhouse").
				Field("spec.template.spec.containers.#(name==deckhouse)")
			Expect(afterController.Get("volumeMounts.#(name==rbac-proxy-tls)").String()).
				To(Equal(beforeController.Get("volumeMounts.#(name==rbac-proxy-tls)").String()))
			var beforeEnv, unchangedEnv []string
			for _, variable := range beforeController.Get("env").Array() {
				beforeEnv = append(beforeEnv, variable.String())
			}
			for _, variable := range afterController.Get("env").Array() {
				if variable.Get("name").String() != clientCAFileEnv {
					unchangedEnv = append(unchangedEnv, variable.String())
				}
			}
			Expect(unchangedEnv).To(Equal(beforeEnv))
			Expect(f.KubernetesResource("Secret", "d8-system", "deckhouse-rbac-proxy-tls").Field("data").String()).To(Equal(beforeTLS))
			Expect(f.KubernetesResource("PodMonitor", "d8-monitoring", "deckhouse").Field("spec").String()).To(Equal(beforeMonitor))
		}
	})

	It("changes the pod checksum when client trust is replaced or removed", func() {
		for _, bootstrapped := range []bool{false, true} {
			var previous string
			for _, bundle := range []string{clientCA, "dh-test-secret-0123456789abcdef0", ""} {
				render(bootstrapped, bundle)
				checksum := f.KubernetesResource("Deployment", "d8-system", "deckhouse").Field(checksumPath).String()
				Expect(checksum).To(Equal(fmt.Sprintf("%x", sha256.Sum256([]byte(bundle)))))
				Expect(checksum).NotTo(Equal(previous))
				previous = checksum
			}
			Expect(f.KubernetesResource("ConfigMap", "d8-system", "deckhouse-rbac-proxy-client-ca").Exists()).To(BeFalse())
		}
	})
})
