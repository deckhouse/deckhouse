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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"strings"
	"time"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/ginkgo/extensions/table"
	. "github.com/onsi/gomega"

	. "github.com/deckhouse/deckhouse/testing/hooks"
)

var _ = Describe("Deckhouse hooks :: discover_rbac_proxy_client_ca ::", func() {
	f := HookExecutionConfigInit(`{"deckhouse":{"internal":{"rbacProxyClientCA":""}}}`, "")
	const valuePath = "deckhouse.internal.rbacProxyClientCA"

	var ca, otherCA, leaf rbacProxyClientTestCertificate
	BeforeEach(func() {
		ca = issueRBACProxyClientTestCertificate(x509.Certificate{IsCA: true, KeyUsage: x509.KeyUsageCertSign}, nil)
		otherCA = issueRBACProxyClientTestCertificate(x509.Certificate{IsCA: true, KeyUsage: x509.KeyUsageCertSign}, nil)
		leaf = issueRBACProxyClientTestCertificate(x509.Certificate{KeyUsage: x509.KeyUsageDigitalSignature}, &ca)
	})

	configMap := func(data map[string]string) string {
		encoded, err := json.Marshal(data)
		Expect(err).NotTo(HaveOccurred())
		return fmt.Sprintf(`{
			"apiVersion":"v1", "kind":"ConfigMap",
			"metadata":{"name":"extension-apiserver-authentication","namespace":"kube-system"},
			"data":%s
		}`, encoded)
	}

	runBeforeHelm := func(state string) {
		f.KubeStateSet(state)
		f.BindingContexts.Set(f.GenerateBeforeHelmContext())
		f.RunHook()
		Expect(f).To(ExecuteSuccessfully())
	}

	It("starts with token-only access when the client CA is not published", func() {
		runBeforeHelm("")
		Expect(f.ValuesGet(valuePath).String()).To(BeEmpty())
	})

	It("discovers the client CA before Helm without trusting the request-header CA", func() {
		runBeforeHelm(configMap(map[string]string{
			"client-ca-file":               " \n" + ca.pem + "\t\n",
			"requestheader-client-ca-file": otherCA.pem,
		}))
		Expect(f.ValuesGet(valuePath).String()).To(Equal(ca.pem))
	})

	It("replaces the bundle on a ConfigMap event and removes trust when the ConfigMap is deleted", func() {
		runBeforeHelm(configMap(map[string]string{"client-ca-file": ca.pem}))
		Expect(f.ValuesGet(valuePath).String()).To(Equal(ca.pem))

		bundle := ca.pem + otherCA.pem
		f.BindingContexts.Set(f.KubeStateSet(configMap(map[string]string{"client-ca-file": bundle})))
		f.RunHook()
		Expect(f).To(ExecuteSuccessfully())
		Expect(f.ValuesGet(valuePath).String()).To(Equal(bundle))

		f.BindingContexts.Set(f.KubeStateSet(""))
		f.RunHook()
		Expect(f).To(ExecuteSuccessfully())
		Expect(f.ValuesGet(valuePath).String()).To(BeEmpty())
	})

	It("clears previously discovered trust when a ConfigMap update becomes invalid", func() {
		runBeforeHelm(configMap(map[string]string{"client-ca-file": ca.pem}))
		Expect(f.ValuesGet(valuePath).String()).To(Equal(ca.pem))

		f.BindingContexts.Set(f.KubeStateSet(configMap(map[string]string{"client-ca-file": ca.pem + leaf.pem})))
		f.RunHook()
		Expect(f).To(ExecuteSuccessfully())
		Expect(f.ValuesGet(valuePath).String()).To(BeEmpty())
	})

	It("preserves rotation CAs with no key usage restriction and validity windows outside the present", func() {
		now := time.Now()
		expired := issueRBACProxyClientTestCertificate(x509.Certificate{
			IsCA: true, KeyUsage: x509.KeyUsageCertSign,
			NotBefore: now.Add(-48 * time.Hour), NotAfter: now.Add(-24 * time.Hour),
		}, nil)
		future := issueRBACProxyClientTestCertificate(x509.Certificate{
			IsCA: true, KeyUsage: x509.KeyUsageCertSign,
			NotBefore: now.Add(24 * time.Hour), NotAfter: now.Add(48 * time.Hour),
		}, nil)
		unrestricted := issueRBACProxyClientTestCertificate(x509.Certificate{IsCA: true}, nil)
		bundle := expired.pem + future.pem + unrestricted.pem
		runBeforeHelm(configMap(map[string]string{"client-ca-file": bundle}))
		Expect(f.ValuesGet(valuePath).String()).To(Equal(bundle))
	})

	It("accepts an intermediate CA without requiring it to be self-signed", func() {
		intermediate := issueRBACProxyClientTestCertificate(x509.Certificate{
			Subject: pkix.Name{CommonName: "intermediate-client-ca"},
			IsCA:    true, KeyUsage: x509.KeyUsageCertSign,
		}, &ca)
		runBeforeHelm(configMap(map[string]string{"client-ca-file": intermediate.pem}))
		Expect(f.ValuesGet(valuePath).String()).To(Equal(intermediate.pem))
	})

	DescribeTable("clears stale trust and keeps token access when no complete CA bundle is available", func(data func() map[string]string) {
		f.ValuesSet(valuePath, ca.pem)
		runBeforeHelm(configMap(data()))
		Expect(f.ValuesGet(valuePath).String()).To(BeEmpty())
	},
		Entry("only the request-header CA exists", func() map[string]string {
			return map[string]string{"requestheader-client-ca-file": otherCA.pem}
		}),
		Entry("the client CA is empty", func() map[string]string {
			return map[string]string{"client-ca-file": ""}
		}),
		Entry("the client CA contains only whitespace", func() map[string]string {
			return map[string]string{"client-ca-file": " \n\t"}
		}),
		Entry("the certificate block has invalid DER", func() map[string]string {
			invalid := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("dh-test-secret-0123456789abcdef")})
			return map[string]string{"client-ca-file": string(invalid)}
		}),
		Entry("a malformed first PEM block precedes a valid CA", func() map[string]string {
			return map[string]string{"client-ca-file": "-----BEGIN CERTIFICATE-----\ninvalid!\n-----END CERTIFICATE-----\n" + ca.pem}
		}),
		Entry("text precedes a valid CA", func() map[string]string {
			return map[string]string{"client-ca-file": "unexpected text\n" + ca.pem}
		}),
		Entry("text follows a valid CA", func() map[string]string {
			return map[string]string{"client-ca-file": ca.pem + "unexpected text"}
		}),
		Entry("text separates valid CAs", func() map[string]string {
			return map[string]string{"client-ca-file": ca.pem + "unexpected text\n" + otherCA.pem}
		}),
		Entry("a certificate PEM block has headers", func() map[string]string {
			block, _ := pem.Decode([]byte(ca.pem))
			block.Headers = map[string]string{"Comment": "client CA"}
			return map[string]string{"client-ca-file": string(pem.EncodeToMemory(block))}
		}),
		Entry("a private key block follows a valid CA", func() map[string]string {
			key := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("dh-test-secret-0123456789abcdef")})
			return map[string]string{"client-ca-file": ca.pem + string(key)}
		}),
		Entry("only a leaf certificate is published", func() map[string]string {
			return map[string]string{"client-ca-file": leaf.pem}
		}),
		Entry("a leaf certificate is mixed into the CA bundle", func() map[string]string {
			return map[string]string{"client-ca-file": ca.pem + leaf.pem}
		}),
		Entry("a CA explicitly lacks certificate-signing usage", func() map[string]string {
			invalidCA := issueRBACProxyClientTestCertificate(x509.Certificate{
				IsCA: true, KeyUsage: x509.KeyUsageDigitalSignature,
			}, nil)
			return map[string]string{"client-ca-file": invalidCA.pem}
		}),
	)
})

type rbacProxyClientTestCertificate struct {
	pem         string
	certificate *x509.Certificate
	key         *ecdsa.PrivateKey
}

func issueRBACProxyClientTestCertificate(template x509.Certificate, issuer *rbacProxyClientTestCertificate) rbacProxyClientTestCertificate {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	Expect(err).NotTo(HaveOccurred())
	template.SerialNumber, err = rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	Expect(err).NotTo(HaveOccurred())
	template.BasicConstraintsValid = true
	if template.Subject.CommonName == "" {
		template.Subject.CommonName = "client-ca-test"
	}
	if template.NotBefore.IsZero() {
		template.NotBefore = time.Now().Add(-time.Hour)
	}
	if template.NotAfter.IsZero() {
		template.NotAfter = time.Now().Add(24 * time.Hour)
	}
	parent, signer := &template, key
	if issuer != nil {
		parent, signer = issuer.certificate, issuer.key
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, parent, &key.PublicKey, signer)
	Expect(err).NotTo(HaveOccurred())
	parsed, err := x509.ParseCertificate(der)
	Expect(err).NotTo(HaveOccurred())
	return rbacProxyClientTestCertificate{
		pem:         strings.TrimSpace(string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))) + "\n",
		certificate: parsed,
		key:         key,
	}
}
