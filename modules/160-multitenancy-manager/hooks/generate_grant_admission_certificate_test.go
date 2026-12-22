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

package hooks

import (
	"crypto/x509"
	"encoding/base64"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	"github.com/deckhouse/deckhouse/go_lib/certificate"
	"github.com/deckhouse/deckhouse/pkg/log"
	"github.com/deckhouse/deckhouse/testing/helm"
	. "github.com/deckhouse/deckhouse/testing/hooks"
	"github.com/deckhouse/deckhouse/testing/library/object_store"
)

var _ = Describe("MTM grant admission serving certificate", func() {
	const certPath = "multitenancyManager.internal.grantAdmissionCert"
	f := HookExecutionConfigInit(`
global:
  discovery:
    clusterDomain: cluster.local
multitenancyManager:
  internal:
    grantAdmissionCert: {}
`, "")
	chart := helm.SetupHelmConfig(`
multitenancyManager:
  internal:
    grantRoleUID: role-uid
    grantNamespaceUID: ns-uid
    admissionWebhookCert: {ca: "", crt: "", key: ""}
    quotaLedgerCert: {ca: "", crt: "", key: ""}
`)

	It("repairs a mixed Secret and trusts both serving generations until the old pods drain", func() {
		chart.ValuesSet("global.modulesImages", helm.GetModulesImages())
		chart.ValuesSetFromYaml("global.discovery.d8SpecificNodeCountByRole", `{}`)
		chart.ApplyOpenAPIDefaults()
		render := func() object_store.KubeObject {
			chart.HelmRender()
			Expect(chart.RenderError).NotTo(HaveOccurred())
			secret := chart.KubernetesResource("Secret", "d8-multitenancy-manager", "grant-admission-certs")
			Expect(secret.Exists()).To(BeTrue())
			return secret
		}

		f.BindingContexts.Set(f.GenerateBeforeHelmContext())
		f.RunHook()
		Expect(f).To(ExecuteSuccessfully())
		previousCA := f.ValuesGet(certPath + ".ca").String()
		previous, err := certificate.ParseCertificate(f.ValuesGet(certPath + ".crt").String())
		Expect(err).NotTo(HaveOccurred())

		// Only ca.crt comes from a different issuance for the same Service.
		unrelated, err := certificate.GenerateCA(log.NewNop(), grantAdmissionService)
		Expect(err).NotTo(HaveOccurred())
		chart.ValuesSet(certPath, f.ValuesGet(certPath).Value())
		chart.ValuesSet(certPath+".ca", unrelated.Cert)
		f.BindingContexts.Set(f.KubeStateSet(render().ToYaml()))
		f.RunHook()
		Expect(f).To(ExecuteSuccessfully())

		chart.ValuesSet(certPath, f.ValuesGet(certPath).Value())
		chart.ValuesSet(grantCABundle, previousCA)
		secret := render()
		ca, pair, err := certificate.ParseCertificatesFromBase64(
			secret.Field(`data.ca\.crt`).String(),
			secret.Field(`data.tls\.crt`).String(),
			secret.Field(`data.tls\.key`).String(),
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(ca).NotTo(BeNil())
		Expect(pair).NotTo(BeNil())
		current, err := x509.ParseCertificate(pair.Certificate[0])
		Expect(err).NotTo(HaveOccurred())
		Expect(current.CheckSignatureFrom(ca)).To(Succeed())
		Expect(current.Equal(previous)).To(BeFalse())

		checkTrust := func(draining bool) {
			for kind, name := range map[string]string{
				"ValidatingWebhookConfiguration": "cluster-objects-grants-validator",
				"MutatingWebhookConfiguration":   "cluster-objects-grants-defaulting",
			} {
				client := chart.KubernetesGlobalResource(kind, name).Field("webhooks.0.clientConfig")
				bundle, err := base64.StdEncoding.DecodeString(client.Get("caBundle").String())
				Expect(err).NotTo(HaveOccurred())
				Expect(string(bundle)).NotTo(ContainSubstring(unrelated.Cert))
				roots := x509.NewCertPool()
				Expect(roots.AppendCertsFromPEM(bundle)).To(BeTrue())
				opts := x509.VerifyOptions{
					Roots:   roots,
					DNSName: client.Get("service.name").String() + "." + client.Get("service.namespace").String() + ".svc",
				}
				_, err = current.Verify(opts)
				Expect(err).NotTo(HaveOccurred(), name)
				_, err = previous.Verify(opts)
				if draining {
					Expect(err).NotTo(HaveOccurred(), name)
				} else {
					Expect(err).To(BeAssignableToTypeOf(x509.UnknownAuthorityError{}), name)
				}
			}
		}
		checkTrust(true)

		f.KubeStateSet(secret.ToYaml())
		f.BindingContexts.Set(f.GenerateBeforeHelmContext())
		f.RunHook()
		Expect(f).To(ExecuteSuccessfully())
		Expect(f.ValuesGet(certPath + ".crt").String()).To(Equal(chart.ValuesGet(certPath + ".crt").String()))

		chart.ValuesSet(certPath, f.ValuesGet(certPath).Value())
		chart.ValuesDelete(grantCABundle)
		render()
		checkTrust(false)
	})
})
