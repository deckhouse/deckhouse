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
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"math/big"
	"strings"
	"time"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	. "github.com/deckhouse/deckhouse/testing/hooks"
)

func generateTestCA(cn string) string {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	Expect(err).NotTo(HaveOccurred())

	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	Expect(err).NotTo(HaveOccurred())

	return strings.TrimSpace(string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})))
}

var _ = Describe("MTM grant admission CA rotation", func() {
	f := HookExecutionConfigInit(`{"multitenancyManager":{"internal":{"grantAdmissionCert":{}}}}`, "")
	old := generateTestCA("old")
	current := generateTestCA("current")
	run := func(service, hash string) {
		f.ValuesSet("multitenancyManager.internal.grantAdmissionCert.ca", current)
		f.BindingContexts.Set(f.KubeStateSet(fmt.Sprintf(`
---
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingWebhookConfiguration
metadata:
  name: cluster-objects-grants-validator
webhooks:
- name: validator.example.org
  clientConfig:
    caBundle: %s
    service:
      name: %s
      namespace: d8-multitenancy-manager
---
apiVersion: v1
kind: Pod
metadata:
  name: draining
  namespace: d8-multitenancy-manager
  deletionTimestamp: "2026-01-01T00:00:00Z"
  labels:
    app: multitenancy-manager-grant-admission
  annotations:
    checksum/ca: "%s"
status:
  phase: Running
`, base64.StdEncoding.EncodeToString([]byte(old)), service, hash)))
		f.RunHook()
		Expect(f).To(ExecuteSuccessfully())
	}
	It("publishes live owner UIDs and forgets a removed role", func() {
		f.BindingContexts.Set(f.KubeStateSet(`
apiVersion: v1
kind: Namespace
metadata:
  name: d8-multitenancy-manager
  uid: namespace-uid
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: d8:multitenancy-manager:grant-admission
  uid: role-uid
`))
		f.RunHook()
		Expect(f).To(ExecuteSuccessfully())
		Expect(f.ValuesGet("multitenancyManager.internal.grantRoleUID").String()).To(Equal("role-uid"))
		Expect(f.ValuesGet("multitenancyManager.internal.grantNamespaceUID").String()).To(Equal("namespace-uid"))
		f.BindingContexts.Set(f.KubeStateSet(""))
		f.RunHook()
		Expect(f).To(ExecuteSuccessfully())
		Expect(f.ValuesGet("multitenancyManager.internal.grantRoleUID").String()).To(BeEmpty())
	})
	It("keeps the previous CA for draining pods and drops it after replacement", func() {
		run(grantApp, "previous")
		Expect(f.ValuesGet(grantCABundle).String()).To(Equal(current + "\n" + old + "\n"))
		run(grantApp, fmt.Sprintf("%x", sha256.Sum256([]byte(current))))
		Expect(f.ValuesGet(grantCABundle).Exists()).To(BeFalse())
	})
	It("does not import the controller CA on first migration", func() {
		run("multitenancy-manager", "previous")
		Expect(f.ValuesGet(grantCABundle).Exists()).To(BeFalse())
	})
})
