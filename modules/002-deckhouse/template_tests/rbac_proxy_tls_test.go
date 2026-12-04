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
	"strings"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	. "github.com/deckhouse/deckhouse/testing/helm"
)

var _ = Describe("Module :: deckhouse :: rbac-proxy TLS ::", func() {
	f := SetupHelmConfig(`{deckhouse: {internal: {currentReleaseImageName: test}}}`)

	const caCertPath = "global.internal.modules.kubeRBACProxyCA.cert"
	const tlsChecksumPath = `spec.template.metadata.annotations.checksum/rbac-proxy-tls`
	const caChecksumPath = `spec.template.metadata.annotations.checksum/rbac-proxy-ca`

	BeforeEach(func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSet(caCertPath, "dh-test-secret-012345678")
		f.ValuesSetFromYaml("deckhouse", moduleValuesForMasterNode)
		f.HelmRender()
		Expect(f.RenderError).NotTo(HaveOccurred())
	})

	It("renders the serving keypair and publishes the public CA separately", func() {
		secret := f.KubernetesResource("Secret", "d8-system", "deckhouse-rbac-proxy-tls")
		Expect(secret.Exists()).To(BeTrue())
		Expect(secret.Field("type").String()).To(Equal("kubernetes.io/tls"))
		for _, pair := range []struct{ key, value string }{
			{key: "tls.crt", value: "crt"},
			{key: "tls.key", value: "key"},
			{key: "ca.crt", value: "ca"},
		} {
			data := secret.Field("data").Map()[pair.key].String()
			decoded, err := base64.StdEncoding.DecodeString(data)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(decoded)).To(Equal(f.ValuesGet("deckhouse.internal.rbacProxyTLS." + pair.value).String()))
		}
		Expect(secret.Field("data").Map()).To(HaveLen(3))

		ca := f.KubernetesResource("ConfigMap", "d8-system", "kube-rbac-proxy-ca.crt")
		Expect(ca.Exists()).To(BeTrue())
		Expect(strings.TrimSpace(ca.Field("data").Map()["ca.crt"].String())).To(Equal(f.ValuesGet(caCertPath).String()))
		Expect(ca.Field("data").Map()).To(HaveLen(1))
	})

	It("gives the controller the serving key pair and the public CA", func() {
		deployment := f.KubernetesResource("Deployment", "d8-system", "deckhouse")
		pod := deployment.Field("spec.template.spec")
		controller := pod.Get("containers.#(name==deckhouse)")

		Expect(controller.Get("env.#(name==DECKHOUSE_RBAC_PROXY_TLS_CERT_FILE).value").String()).
			To(Equal("/etc/deckhouse/rbac-proxy-tls/tls.crt"))
		Expect(controller.Get("env.#(name==DECKHOUSE_RBAC_PROXY_TLS_KEY_FILE).value").String()).
			To(Equal("/etc/deckhouse/rbac-proxy-tls/tls.key"))

		servingMount := controller.Get("volumeMounts.#(name==rbac-proxy-tls)")
		Expect(servingMount.Get("mountPath").String()).To(Equal("/etc/deckhouse/rbac-proxy-tls"))
		Expect(servingMount.Get("readOnly").Bool()).To(BeTrue())
		servingVolume := pod.Get("volumes.#(name==rbac-proxy-tls).secret")
		Expect(servingVolume.Get("secretName").String()).To(Equal("deckhouse-rbac-proxy-tls"))
		Expect(servingVolume.Get("items").String()).To(MatchJSON(`[
            {"key":"tls.crt","path":"tls.crt"},
            {"key":"tls.key","path":"tls.key"}
        ]`))

		caMount := controller.Get("volumeMounts.#(name==rbac-proxy-ca)")
		Expect(caMount.Get("mountPath").String()).To(Equal("/etc/deckhouse/kube-rbac-proxy"))
		Expect(caMount.Get("readOnly").Bool()).To(BeTrue())
		caVolume := pod.Get("volumes.#(name==rbac-proxy-ca).configMap")
		Expect(caVolume.Get("name").String()).To(Equal("kube-rbac-proxy-ca.crt"))
		Expect(caVolume.Get("items").String()).To(MatchJSON(`[{"key":"ca.crt","path":"ca.crt"}]`))

		for _, volume := range pod.Get("volumes").Array() {
			Expect(volume.Get("secret.secretName").String()).NotTo(Equal("kube-rbac-proxy-ca-key-pair"))
		}
	})

	for _, field := range []string{"crt", "key"} {
		It("changes the pod template when the serving "+field+" changes", func() {
			before := f.KubernetesResource("Deployment", "d8-system", "deckhouse").Field(tlsChecksumPath).String()
			Expect(before).NotTo(BeEmpty())

			f.ValuesSet("deckhouse.internal.rbacProxyTLS."+field, "dh-test-secret-012345678")
			f.HelmRender()
			Expect(f.RenderError).NotTo(HaveOccurred())
			after := f.KubernetesResource("Deployment", "d8-system", "deckhouse").Field(tlsChecksumPath).String()
			Expect(after).NotTo(Equal(before))
		})
	}

	It("changes the pod template when the public CA changes", func() {
		before := f.KubernetesResource("Deployment", "d8-system", "deckhouse").Field(caChecksumPath).String()
		Expect(before).NotTo(BeEmpty())

		f.ValuesSet(caCertPath, "dh-test-secret-0123456789abcdef")
		f.HelmRender()
		Expect(f.RenderError).NotTo(HaveOccurred())
		after := f.KubernetesResource("Deployment", "d8-system", "deckhouse").Field(caChecksumPath).String()
		Expect(after).NotTo(Equal(before))
		ca := f.KubernetesResource("ConfigMap", "d8-system", "kube-rbac-proxy-ca.crt")
		Expect(strings.TrimSpace(ca.Field("data").Map()["ca.crt"].String())).To(Equal("dh-test-secret-0123456789abcdef"))
	})
})
