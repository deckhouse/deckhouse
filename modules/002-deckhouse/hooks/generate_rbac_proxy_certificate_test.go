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
	"fmt"
	"time"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/ginkgo/extensions/table"
	. "github.com/onsi/gomega"

	"github.com/deckhouse/deckhouse/go_lib/certificate"
	"github.com/deckhouse/deckhouse/pkg/log"
	. "github.com/deckhouse/deckhouse/testing/hooks"
)

var _ = Describe("Deckhouse hooks :: generate_rbac_proxy_certificate ::", func() {
	f := HookExecutionConfigInit(`{"global":{"internal":{"modules":{"kubeRBACProxyCA":{}}}},"deckhouse":{"internal":{"rbacProxyTLS":{}}}}`, "")

	ca, caErr := certificate.GenerateCA(log.NewNop(), "kube-rbac-proxy")
	otherCA, otherCAErr := certificate.GenerateCA(log.NewNop(), "other-kube-rbac-proxy")

	issue := func(signer certificate.Authority, options ...interface{}) certificate.Certificate {
		defaults := []interface{}{
			certificate.WithSANs(deckhouseRBACProxyDNSName),
			certificate.WithSigningDefaultExpiry(deckhouseRBACProxyCertExpiry),
			certificate.WithSigningDefaultUsage([]string{"signing", "key encipherment", "server auth"}),
		}
		signingOptions := append(defaults, options...)
		cert, err := certificate.GenerateSelfSignedCert(
			log.NewNop(),
			deckhouseRBACProxyDNSName,
			signer,
			signingOptions...,
		)
		Expect(err).NotTo(HaveOccurred())
		return cert
	}

	verifyIssuedCertificate := func() {
		Expect(f).To(ExecuteSuccessfully())
		Expect(f.ValuesGet(deckhouseRBACProxyTLSPath + ".ca").String()).To(Equal(ca.Cert))
		root, keyPair, err := certificate.ParseCertificatesFromPEM(
			ca.Cert,
			f.ValuesGet(deckhouseRBACProxyTLSPath+".crt").String(),
			f.ValuesGet(deckhouseRBACProxyTLSPath+".key").String(),
		)
		Expect(err).NotTo(HaveOccurred())
		leaf, err := x509.ParseCertificate(keyPair.Certificate[0])
		Expect(err).NotTo(HaveOccurred())

		roots := x509.NewCertPool()
		roots.AddCert(root)
		_, err = leaf.Verify(x509.VerifyOptions{
			Roots:     roots,
			DNSName:   deckhouseRBACProxyDNSName,
			KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(leaf.Subject.CommonName).To(Equal(deckhouseRBACProxyDNSName))
		Expect(leaf.DNSNames).To(Equal([]string{deckhouseRBACProxyDNSName}))
		Expect(leaf.ExtKeyUsage).To(Equal([]x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}))
		Expect(time.Until(leaf.NotAfter)).To(BeNumerically(">", deckhouseRBACProxyCertExpiry-time.Hour))
	}

	BeforeEach(func() {
		Expect(caErr).NotTo(HaveOccurred())
		Expect(otherCAErr).NotTo(HaveOccurred())
		f.ValuesSet(deckhouseRBACProxyCAPath+".cert", ca.Cert)
		f.ValuesSet(deckhouseRBACProxyCAPath+".key", ca.Key)
	})

	It("issues a serving certificate from the cluster-wide CA before Helm", func() {
		f.KubeStateSet("")
		f.BindingContexts.Set(f.GenerateBeforeHelmContext())
		f.RunHook()

		verifyIssuedCertificate()
	})

	It("reuses a valid keypair and restores the current CA on a Secret event", func() {
		saved := issue(ca)
		saved.CA = otherCA.Cert
		f.BindingContexts.Set(f.KubeStateSet(deckhouseRBACProxySecretManifest(saved)))
		f.RunHook()

		verifyIssuedCertificate()
		Expect(f.ValuesGet(deckhouseRBACProxyTLSPath + ".crt").String()).To(Equal(saved.Cert))
		Expect(f.ValuesGet(deckhouseRBACProxyTLSPath + ".key").String()).To(Equal(saved.Key))
	})

	DescribeTable("reissues an unusable saved keypair", func(existing func() certificate.Certificate) {
		saved := existing()
		f.KubeStateSet(deckhouseRBACProxySecretManifest(saved))
		f.BindingContexts.Set(f.GenerateBeforeHelmContext())
		f.RunHook()

		verifyIssuedCertificate()
		Expect(f.ValuesGet(deckhouseRBACProxyTLSPath + ".crt").String()).NotTo(Equal(saved.Cert))
		Expect(f.ValuesGet(deckhouseRBACProxyTLSPath + ".key").String()).NotTo(Equal(saved.Key))
	},
		Entry("signed by another CA even when ca.crt names the current CA", func() certificate.Certificate {
			saved := issue(otherCA)
			saved.CA = ca.Cert
			return saved
		}),
		Entry("with a mismatched private key", func() certificate.Certificate {
			saved := issue(ca)
			saved.Key = otherCA.Key
			return saved
		}),
		Entry("with a different DNS SAN despite the expected common name", func() certificate.Certificate {
			saved, err := certificate.GenerateSelfSignedCert(log.NewNop(), deckhouseRBACProxyDNSName, ca,
				certificate.WithSANs("another-service.d8-system.svc"))
			Expect(err).NotTo(HaveOccurred())
			return saved
		}),
		Entry("with only client authentication usage", func() certificate.Certificate {
			return issue(ca, certificate.WithSigningDefaultUsage([]string{"signing", "client auth"}))
		}),
		Entry("with less than 30 days remaining", func() certificate.Certificate {
			return issue(ca, certificate.WithSigningDefaultExpiry(29*24*time.Hour))
		}),
		Entry("with a missing private key", func() certificate.Certificate {
			saved := issue(ca)
			saved.Key = ""
			return saved
		}),
	)

	It("renews an expiring certificate on the daily schedule", func() {
		saved := issue(ca, certificate.WithSigningDefaultExpiry(29*24*time.Hour))
		f.KubeStateSet(deckhouseRBACProxySecretManifest(saved))
		f.BindingContexts.Set(f.GenerateScheduleContext("0 0 * * *"))
		f.RunHook()

		verifyIssuedCertificate()
		Expect(f.ValuesGet(deckhouseRBACProxyTLSPath + ".crt").String()).NotTo(Equal(saved.Cert))
	})

	DescribeTable("rejects a missing or invalid signer even with a reusable serving certificate", func(signer func() certificate.Authority) {
		saved := issue(ca)
		invalid := signer()
		f.ValuesSet(deckhouseRBACProxyCAPath+".cert", invalid.Cert)
		f.ValuesSet(deckhouseRBACProxyCAPath+".key", invalid.Key)
		f.KubeStateSet(deckhouseRBACProxySecretManifest(saved))
		f.BindingContexts.Set(f.GenerateBeforeHelmContext())
		f.RunHook()

		Expect(f).NotTo(ExecuteSuccessfully())
		Expect(f.ValuesGet(deckhouseRBACProxyTLSPath + ".crt").Exists()).To(BeFalse())
	},
		Entry("missing CA certificate", func() certificate.Authority {
			return certificate.Authority{Key: ca.Key}
		}),
		Entry("missing CA private key", func() certificate.Authority {
			return certificate.Authority{Cert: ca.Cert}
		}),
		Entry("mismatched CA private key", func() certificate.Authority {
			return certificate.Authority{Cert: ca.Cert, Key: otherCA.Key}
		}),
		Entry("a serving certificate instead of a CA", func() certificate.Authority {
			leaf := issue(ca)
			return certificate.Authority{Cert: leaf.Cert, Key: leaf.Key}
		}),
	)
})

func deckhouseRBACProxySecretManifest(cert certificate.Certificate) string {
	return fmt.Sprintf(`
apiVersion: v1
kind: Secret
metadata:
  name: deckhouse-rbac-proxy-tls
  namespace: d8-system
type: kubernetes.io/tls
data:
  ca.crt: %s
  tls.crt: %s
  tls.key: %s
`,
		base64.StdEncoding.EncodeToString([]byte(cert.CA)),
		base64.StdEncoding.EncodeToString([]byte(cert.Cert)),
		base64.StdEncoding.EncodeToString([]byte(cert.Key)),
	)
}
