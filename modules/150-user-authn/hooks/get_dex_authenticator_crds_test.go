/*
Copyright 2021 Flant JSC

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
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/ginkgo/extensions/table"
	. "github.com/onsi/gomega"
	"k8s.io/utils/ptr"

	. "github.com/deckhouse/deckhouse/testing/hooks"
)

type inputDexAuthenticatorAllowAccess struct {
	annotation *string
	allowed    bool
	warns      bool
}

type inputDexAuthenticatorClientSecret struct {
	// existing is the client-secret stored in the authenticator credentials Secret.
	existing string
	// omitExisting drops the client-secret key altogether, as a Secret written by an older
	// template revision that never carried it would look.
	omitExisting bool
	// inCluster is data.secret of d8-user-authn/kubernetes-dex-client-app-secret; empty means
	// the Secret is absent from the cluster.
	inCluster string
	// inValues is userAuthn.internal.kubernetesDexClientAppSecret; empty means the sibling hook
	// has not populated it yet.
	inValues string
	rotated  bool
}

type inputDexAuthenticatorSignOutURL struct {
	// route is the YAML of the routing fields of the application.
	route string
	// httpRoutes makes the cluster serve HTTPRoute, so that the templates render HTTPRoute objects.
	httpRoutes bool
	signOutURL string
	// kept: the value stays in the values the templates render.
	kept bool
	// warns: the hook logs that a route does not take the value.
	warns bool
}

const testSharedKubernetesClientSecret = "sharedKubernetesSecret"

// activeNamespaces declares every namespace the fixtures below place objects into, so that the
// specs run the filtering branch of renderableNamespaces the way a cluster does: there the
// namespace snapshot is never empty. A fixture without Namespace objects takes the guard branch.
const activeNamespaces = `
---
apiVersion: v1
kind: Namespace
metadata:
  name: test
status:
  phase: Active
---
apiVersion: v1
kind: Namespace
metadata:
  name: d8-monitoring
status:
  phase: Active
---
apiVersion: v1
kind: Namespace
metadata:
  name: d8-dashboard
status:
  phase: Active
---
apiVersion: v1
kind: Namespace
metadata:
  name: ` + kubernetesDexClientAppSecretNamespace + `
status:
  phase: Active`

var _ = Describe("User Authn hooks :: get dex authenticator crds ::", func() {
	f := HookExecutionConfigInit(`{"userAuthn":{"internal": {}}}`, "")
	f.RegisterCRD("deckhouse.io", "v2alpha1", "DexAuthenticator", true)

	Context("Fresh cluster", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(""))
			f.RunHook()
		})
		It("Should run", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.BindingContexts.Array()).ShouldNot(BeEmpty())
		})
	})

	Context("With dex credentials secret after deploying DexAuthenticator object", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(activeNamespaces + `
---
apiVersion: v1
kind: Secret
metadata:
  name: dex-authenticator-test
  namespace: test
  labels:
    app: dex-authenticator
    name: credentials
data:
  client-secret: dGVzdA==
  cookie-secret: ZGgtdGVzdC1zZWNyZXQtMDEyMzQ1Njc4
---
apiVersion: deckhouse.io/v2alpha1
kind: DexAuthenticator
metadata:
  name: test
  namespace: test
  annotations:
    dexauthenticator.deckhouse.io/allow-access-to-kubernetes: "true"
spec:
  applications:
  - domain: test
    ingressClassName: "nginx"
  sendAuthorizationHeader: false
  nodeSelector:
    testnode: ""
  tolerations:
  - key: foo
    operator: Equal
    value: bar
`))
			f.RunHook()
		})
		It("Should store desired CRDs into values", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.BindingContexts.Array()).ShouldNot(BeEmpty())

			Expect(f.ValuesGet("userAuthn.internal.dexAuthenticatorCRDs").String()).To(MatchJSON(`
[{
  "uuid": "test@test",
  "name": "test",
  "namespace": "test",
  "spec": {
    "applications": [
      {
        "domain": "test",
        "ingressClassName": "nginx"
      }
    ],
    "sendAuthorizationHeader": false,
    "nodeSelector": {
      "testnode": ""
    },
    "tolerations": [
      {
        "key": "foo",
        "operator": "Equal",
        "value": "bar"
      }
    ]
  },
  "allowAccessToKubernetes": true,
  "encodedName": "mrsxqllbov2gqzlooruwgylun5zc25dfon2ea5dfon2mx4u44scceizf",
  "credentials": {
    "cookieSecret": "dh-test-secret-012345678",
    "appDexSecret": "test"
  }
}]`))
		})
	})

	Context("After deploying DexAuthenticator and secret in Allowed Namespace", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(activeNamespaces + `
---
apiVersion: v1
kind: Secret
metadata:
  name: dex-authenticator-test
  namespace: d8-dashboard
  labels:
    app: dex-authenticator
    name: credentials
data:
  client-secret: dGVzdA==
  cookie-secret: ZGgtdGVzdC1zZWNyZXQtMDEyMzQ1Njc4
---
apiVersion: deckhouse.io/v2alpha1
kind: DexAuthenticator
metadata:
  name: test
  namespace: d8-dashboard
  annotations:
    dexauthenticator.deckhouse.io/allow-access-to-kubernetes: "true"
spec:
  applications:
  - domain: test
    ingressClassName: "nginx"
  sendAuthorizationHeader: false
`))
			f.RunHook()
		})
		It("Should store Raw CRDs into values", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.BindingContexts.Array()).ShouldNot(BeEmpty())

			Expect(f.ValuesGet("userAuthn.internal.dexAuthenticatorCRDs").String()).To(MatchJSON(`
[{
  "uuid": "test@d8-dashboard",
  "name": "test",
  "namespace": "d8-dashboard",
  "spec": {
    "applications": [
      {
        "domain": "test",
        "ingressClassName": "nginx"
      }
    ],
    "sendAuthorizationHeader": false
  },
  "allowAccessToKubernetes": true,
  "encodedName": "mrsxqllbov2gqzlooruwgylun5zc25dfon2eazbyfvsgc43imjxwc4tezpzjzzeeeirsk",
  "credentials": {
    "cookieSecret": "dh-test-secret-012345678",
    "appDexSecret": "test"
  }
}]`))
		})
	})

	Context("After deploying DexAuthenticator and secret in Allowed Namespace", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(activeNamespaces + `
---
apiVersion: v1
kind: Secret
metadata:
  name: dex-authenticator-test
  namespace: d8-monitoring
  labels:
    app: dex-authenticator
    name: credentials
data:
  client-secret: dGVzdA==
  cookie-secret: ZGgtdGVzdC1zZWNyZXQtMDEyMzQ1Njc4
---
apiVersion: deckhouse.io/v2alpha1
kind: DexAuthenticator
metadata:
  name: test
  namespace: d8-monitoring
  annotations:
    dexauthenticator.deckhouse.io/allow-access-to-kubernetes: "true"
spec:
  applications:
  - domain: test
    ingressClassName: "nginx"
  sendAuthorizationHeader: false
---
apiVersion: v1
kind: Secret
metadata:
  name: dex-authenticator-test-2
  namespace: d8-monitoring
  labels:
    app: dex-authenticator
    name: credentials
data:
  client-secret: dGVzdA==
  cookie-secret: ZGgtdGVzdC1zZWNyZXQtMDEyMzQ1Njc4
`))
			f.RunHook()
		})
		It("Should store Raw CRDs into values", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.BindingContexts.Array()).ShouldNot(BeEmpty())

			Expect(f.ValuesGet("userAuthn.internal.dexAuthenticatorCRDs").String()).To(MatchJSON(`
[{
  "uuid": "test@d8-monitoring",
  "name": "test",
  "namespace": "d8-monitoring",
  "spec": {
    "applications": [
      {
        "domain": "test",
        "ingressClassName": "nginx"
      }
    ],
    "sendAuthorizationHeader": false
  },
  "allowAccessToKubernetes": true,
  "encodedName": "mrsxqllbov2gqzlooruwgylun5zc25dfon2eazbyfvww63tjorxxe2lom7f7fhheqqrcgji",
  "credentials": {
    "cookieSecret": "dh-test-secret-012345678",
    "appDexSecret": "test"
  }
}]`))
		})
	})

	Context("With DexAuthenticator with multiple applications", func() {
		const longName = "this-is-a-very-very-long-name-that-will-be-truncated-for-sure"
		const shortName = "short-name"

		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(activeNamespaces + `
---
apiVersion: deckhouse.io/v2alpha1
kind: DexAuthenticator
metadata:
  name: ` + longName + `
  namespace: test
spec:
  applications:
  - domain: long.name.one.com
    signOutURL: /logout
  - domain: long.name.two.com
---
apiVersion: deckhouse.io/v2alpha1
kind: DexAuthenticator
metadata:
  name: ` + shortName + `
  namespace: test
spec:
  applications:
  - domain: short.name.one.com
`))
			f.RunHook()
		})
		It("Should fill names map with base, ingress and sign-out ingress names", func() {
			Expect(f).To(ExecuteSuccessfully())
			namesMap := f.ValuesGet("userAuthn.internal.dexAuthenticatorNames")
			Expect(namesMap.Exists()).To(BeTrue())

			// Long name checks
			longID := longName + "@test"
			Expect(len(namesMap.Get(longID).Get("name").String())).Should(BeNumerically("<=", 63))
			Expect(namesMap.Get(longID).Get("truncated").Bool()).Should(BeTrue())
			Expect(namesMap.Get(longID).Get("hash").String()).ShouldNot(BeEmpty())

			Expect(len(namesMap.Get(longID).Get("ingressNames").Get("0").Get("name").String())).Should(BeNumerically("<=", 63))
			Expect(namesMap.Get(longID).Get("ingressNames").Get("0").Get("truncated").Bool()).Should(BeTrue())

			Expect(len(namesMap.Get(longID).Get("signOutIngressNames").Get("0").Get("name").String())).Should(BeNumerically("<=", 63))
			Expect(namesMap.Get(longID).Get("signOutIngressNames").Get("0").Get("truncated").Bool()).Should(BeTrue())

			Expect(len(namesMap.Get(longID).Get("ingressNames").Get("1").Get("name").String())).Should(BeNumerically("<=", 63))
			Expect(namesMap.Get(longID).Get("ingressNames").Get("1").Get("truncated").Bool()).Should(BeTrue())

			// Short name checks
			shortID := shortName + "@test"
			Expect(namesMap.Get(shortID).Get("name").String()).Should(Equal(shortName + "-dex-authenticator"))
			Expect(namesMap.Get(shortID).Get("truncated").Bool()).Should(BeFalse())

			Expect(namesMap.Get(shortID).Get("ingressNames").Get("0").Get("name").String()).Should(Equal(shortName + "-dex-authenticator"))
			Expect(namesMap.Get(shortID).Get("ingressNames").Get("0").Get("truncated").Bool()).Should(BeFalse())
		})
	})

	DescribeTable("The dexauthenticator.deckhouse.io/allow-access-to-kubernetes annotation",
		func(in inputDexAuthenticatorAllowAccess) {
			var annotations string
			if in.annotation != nil {
				annotations = fmt.Sprintf("\n  annotations:\n    %s: %q", dexAuthenticatorAllowAccessToKubernetesAnnotation, *in.annotation)
			}

			f.BindingContexts.Set(f.KubeStateSet(activeNamespaces + `
---
apiVersion: deckhouse.io/v2alpha1
kind: DexAuthenticator
metadata:
  name: test
  namespace: test` + annotations + `
spec:
  applications:
  - domain: test
    ingressClassName: "nginx"
  sendAuthorizationHeader: false
`))
			f.RunHook()

			Expect(f).To(ExecuteSuccessfully())

			authenticator := f.ValuesGet("userAuthn.internal.dexAuthenticatorCRDs.0")
			Expect(authenticator.Get("allowAccessToKubernetes").Bool()).To(Equal(in.allowed))
			Expect(authenticator.Get("allowAccessToKubernetesAnnotation").Exists()).To(BeFalse())

			logs := string(f.LoggerOutput.Contents())
			if in.warns {
				Expect(logs).To(ContainSubstring("Ignoring invalid allow-access-to-kubernetes annotation"))
				Expect(logs).To(ContainSubstring(dexAuthenticatorAllowAccessToKubernetesAnnotation))
			} else {
				Expect(logs).NotTo(ContainSubstring("Ignoring invalid allow-access-to-kubernetes annotation"))
			}
		},
		Entry(`grants access to the Kubernetes API when the value is "true"`,
			inputDexAuthenticatorAllowAccess{annotation: ptr.To("true"), allowed: true},
		),
		Entry(`grants access to the Kubernetes API when the value is "1"`,
			inputDexAuthenticatorAllowAccess{annotation: ptr.To("1"), allowed: true},
		),
		Entry(`grants access to the Kubernetes API when the value is "True"`,
			inputDexAuthenticatorAllowAccess{annotation: ptr.To("True"), allowed: true},
		),
		Entry(`denies access to the Kubernetes API when the value is "false"`,
			inputDexAuthenticatorAllowAccess{annotation: ptr.To("false")},
		),
		Entry(`denies access to the Kubernetes API when the value is "0"`,
			inputDexAuthenticatorAllowAccess{annotation: ptr.To("0")},
		),
		Entry("denies access to the Kubernetes API and warns when the value is empty",
			inputDexAuthenticatorAllowAccess{annotation: ptr.To(""), warns: true},
		),
		Entry(`denies access to the Kubernetes API and warns when the value is "yes"`,
			inputDexAuthenticatorAllowAccess{annotation: ptr.To("yes"), warns: true},
		),
		Entry(`denies access to the Kubernetes API and warns when the value is "enabled"`,
			inputDexAuthenticatorAllowAccess{annotation: ptr.To("enabled"), warns: true},
		),
		Entry("denies access to the Kubernetes API without warning when the annotation is absent",
			inputDexAuthenticatorAllowAccess{},
		),
	)

	// An object stored before the CRD checked signOutURL must not fail the release of the module:
	// the API server refuses a route with a path it does not take.
	DescribeTable("The signOutURL of an application",
		func(in inputDexAuthenticatorSignOutURL) {
			versions := `[]`
			if in.httpRoutes {
				versions = `[{"name": "v1", "served": true, "storage": true}]`
			}
			f.ValuesSetFromYaml("global.discovery.gatewayAPICRDs",
				[]byte(`[{"name": "httproutes.gateway.networking.k8s.io", "versions": `+versions+`}]`))
			f.BindingContexts.Set(f.KubeStateSet(activeNamespaces + `
---
apiVersion: deckhouse.io/v2alpha1
kind: DexAuthenticator
metadata:
  name: test
  namespace: test
spec:
  applications:
  - domain: app.example.com
` + in.route + `
    signOutURL: ` + fmt.Sprintf("%q", in.signOutURL) + `
`))
			f.RunHook()

			Expect(f).To(ExecuteSuccessfully())
			app := f.ValuesGet("userAuthn.internal.dexAuthenticatorCRDs.0.spec.applications.0")
			signOutIngress := f.ValuesGet("userAuthn.internal.dexAuthenticatorNames.test@test.signOutIngressNames.0")
			logs := string(f.LoggerOutput.Contents())
			if in.kept {
				Expect(app.Get("signOutURL").String()).To(Equal(in.signOutURL))
				Expect(signOutIngress.Exists()).To(BeTrue())
			} else {
				Expect(app.Get("signOutURL").Exists()).To(BeFalse())
				Expect(app.Get("domain").String()).To(Equal("app.example.com"))
				Expect(signOutIngress.Exists()).To(BeFalse())
			}
			if in.warns {
				Expect(logs).To(ContainSubstring("Ignoring signOutURL of a DexAuthenticator application"))
				Expect(logs).To(ContainSubstring("app.example.com"))
			} else {
				Expect(logs).NotTo(ContainSubstring("Ignoring signOutURL"))
			}
		},
		Entry("keeps a path of an Ingress",
			inputDexAuthenticatorSignOutURL{route: "    ingressClassName: nginx", signOutURL: "/logout", kept: true},
		),
		Entry("drops a URL of an Ingress",
			inputDexAuthenticatorSignOutURL{route: "    ingressClassName: nginx", signOutURL: "https://app.example.com/logout", warns: true},
		),
		Entry("drops a path without the leading slash of an Ingress",
			inputDexAuthenticatorSignOutURL{route: "    ingressClassName: nginx", signOutURL: "logout", warns: true},
		),
		Entry("keeps a path with a query of an Ingress, which the API server takes",
			inputDexAuthenticatorSignOutURL{route: "    ingressClassName: nginx", signOutURL: "/logout?next=x", kept: true},
		),
		Entry("keeps a path of an HTTPRoute",
			inputDexAuthenticatorSignOutURL{
				route: "    gatewayAPI:\n      httpRouteListenerSetName: public", httpRoutes: true, signOutURL: "/logout", kept: true,
			},
		),
		// The template leaves out the sign-out rule of the HTTPRoute: it sees the condition of the
		// HTTPRoute as it is at the render, which the hook does not.
		Entry("keeps a path with a query of an HTTPRoute for the template, and warns",
			inputDexAuthenticatorSignOutURL{
				route: "    gatewayAPI:\n      httpRouteListenerSetName: public", httpRoutes: true, signOutURL: "/logout?next=x", kept: true, warns: true,
			},
		),
		Entry("keeps a path with a query of an application with both routes for its Ingress, and warns",
			inputDexAuthenticatorSignOutURL{
				route:      "    ingressClassName: nginx\n    gatewayAPI:\n      httpRouteListenerSetName: public",
				httpRoutes: true,
				signOutURL: "/logout?next=x",
				kept:       true,
				warns:      true,
			},
		),
		Entry("does not warn about the rules of an HTTPRoute without HTTPRoute objects",
			inputDexAuthenticatorSignOutURL{
				route:      "    ingressClassName: nginx\n    gatewayAPI:\n      httpRouteListenerSetName: public",
				signOutURL: "/log out",
				kept:       true,
			},
		),
		Entry("drops a URL of an application with both routes",
			inputDexAuthenticatorSignOutURL{
				route:      "    ingressClassName: nginx\n    gatewayAPI:\n      httpRouteListenerSetName: public",
				httpRoutes: true,
				signOutURL: "https://app.example.com/logout",
				warns:      true,
			},
		),
	)

	DescribeTable("The client secret of an existing DexAuthenticator",
		func(in inputDexAuthenticatorClientSecret) {
			const cookieSecret = "dh-test-secret-012345678"

			clientSecretData := ""
			if !in.omitExisting {
				clientSecretData = "\n  client-secret: " + base64.StdEncoding.EncodeToString([]byte(in.existing))
			}

			sharedSecret := ""
			if in.inCluster != "" {
				sharedSecret = `
---
apiVersion: v1
kind: Secret
metadata:
  name: ` + kubernetesDexClientAppSecretName + `
  namespace: ` + kubernetesDexClientAppSecretNamespace + `
data:
  secret: ` + base64.StdEncoding.EncodeToString([]byte(in.inCluster)) + "\n"
			}

			if in.inValues == "" {
				f.ValuesDelete(kubernetesDexClientAppSecretPath)
			} else {
				f.ValuesSet(kubernetesDexClientAppSecretPath, in.inValues)
			}

			f.BindingContexts.Set(f.KubeStateSet(activeNamespaces + `
---
apiVersion: v1
kind: Secret
metadata:
  name: dex-authenticator-test
  namespace: test
  labels:
    app: dex-authenticator
    name: credentials
data:` + clientSecretData + `
  cookie-secret: ` + base64.StdEncoding.EncodeToString([]byte(cookieSecret)) + `
---
apiVersion: deckhouse.io/v2alpha1
kind: DexAuthenticator
metadata:
  name: test
  namespace: test
  annotations:
    dexauthenticator.deckhouse.io/allow-access-to-kubernetes: "true"
spec:
  applications:
  - domain: test
    ingressClassName: "nginx"
` + sharedSecret))
			f.RunHook()

			Expect(f).To(ExecuteSuccessfully())

			appDexSecret := f.ValuesGet("userAuthn.internal.dexAuthenticatorCRDs.0.credentials.appDexSecret").String()
			logs := string(f.LoggerOutput.Contents())
			if in.rotated {
				Expect(appDexSecret).NotTo(Equal(testSharedKubernetesClientSecret))
				Expect(appDexSecret).To(HaveLen(20))
				Expect(logs).To(ContainSubstring("Rotating DexAuthenticator client secret that reused the shared kubernetes client secret"))
			} else {
				Expect(appDexSecret).To(Equal(in.existing))
				Expect(logs).NotTo(ContainSubstring("Rotating DexAuthenticator client secret that reused the shared kubernetes client secret"))
			}
		},
		Entry("is regenerated when it equals the shared kubernetes client secret",
			inputDexAuthenticatorClientSecret{
				existing:  testSharedKubernetesClientSecret,
				inCluster: testSharedKubernetesClientSecret,
				inValues:  testSharedKubernetesClientSecret,
				rotated:   true,
			},
		),
		Entry("is preserved when it is unrelated to the shared kubernetes client secret",
			inputDexAuthenticatorClientSecret{
				existing:  "perAuthenticatorSecret",
				inCluster: testSharedKubernetesClientSecret,
				inValues:  testSharedKubernetesClientSecret,
			},
		),
		// The values path is written by kubernetesDexClientAppSecret, which runs in the "main"
		// queue while this hook runs in "/modules/user-authn", so it may still be empty here.
		// The migration must not depend on it.
		Entry("is regenerated from the cluster Secret when the values path is not populated yet",
			inputDexAuthenticatorClientSecret{
				existing:  testSharedKubernetesClientSecret,
				inCluster: testSharedKubernetesClientSecret,
				rotated:   true,
			},
		),
		Entry("is preserved when the shared kubernetes client secret does not exist in the cluster",
			inputDexAuthenticatorClientSecret{existing: "perAuthenticatorSecret"},
		),
		// Both sides of the comparison are empty here, so without the non-empty guard every
		// authenticator whose credentials Secret has no client-secret would be rotated.
		Entry("is left empty when neither the credentials Secret nor the shared secret carries one",
			inputDexAuthenticatorClientSecret{omitExisting: true},
		),
	)

	// An authenticator whose namespace cannot take objects must not reach the values. The API
	// server refuses every create in a namespace that is gone or terminating, so one such entry
	// fails the whole module release, and the failing ModuleRun then blocks the main queue.
	DescribeTable("A DexAuthenticator whose namespace cannot take objects",
		func(namespaces string, expectedIDs []string) {
			f.BindingContexts.Set(f.KubeStateSet(namespaces + `
---
apiVersion: deckhouse.io/v2alpha1
kind: DexAuthenticator
metadata:
  name: alive
  namespace: live-ns
spec:
  applications:
  - domain: alive
    ingressClassName: "nginx"
---
apiVersion: deckhouse.io/v2alpha1
kind: DexAuthenticator
metadata:
  name: doomed
  namespace: dead-ns
spec:
  applications:
  - domain: doomed
    ingressClassName: "nginx"
`))
			f.RunHook()

			Expect(f).To(ExecuteSuccessfully())

			ids := make([]string, 0, 2)
			for _, authenticator := range f.ValuesGet("userAuthn.internal.dexAuthenticatorCRDs").Array() {
				ids = append(ids, authenticator.Get("uuid").String())
			}

			Expect(ids).To(ConsistOf(expectedIDs))

			names := f.ValuesGet("userAuthn.internal.dexAuthenticatorNames")
			for _, id := range expectedIDs {
				Expect(names.Get(id).Exists()).To(BeTrue(), "computed names must be kept for "+id)
			}
			if len(expectedIDs) == 1 {
				Expect(names.Get("doomed@dead-ns").Exists()).To(BeFalse(),
					"computed names must not be kept for an authenticator that is not rendered")
			}

			skipped := make([]string, 0, 1)
			for _, m := range f.MetricsCollector.CollectedMetrics() {
				if m.Name == "d8_user_authn_dex_authenticator_skipped" && m.Value != nil {
					skipped = append(skipped, m.Labels["name"]+"@"+m.Labels["namespace"])
				}
			}
			if len(expectedIDs) == 1 {
				Expect(skipped).To(ConsistOf("doomed@dead-ns"), "the skipped authenticator must be exported as a metric")
			} else {
				Expect(skipped).To(BeEmpty(), "nothing is skipped, so nothing is exported")
			}
		},
		Entry("is dropped while its namespace is terminating",
			`
---
apiVersion: v1
kind: Namespace
metadata:
  name: live-ns
status:
  phase: Active
---
apiVersion: v1
kind: Namespace
metadata:
  name: dead-ns
status:
  phase: Terminating
`,
			[]string{"alive@live-ns"},
		),
		// The two snapshots are fed by independent informers, so the Namespace DELETE can reach the
		// hook before the DexAuthenticator DELETE does: for that run the namespace is absent while
		// the authenticator is still there. A namespace never disappears with objects left in it.
		Entry("is dropped while the namespace snapshot is ahead of the authenticator snapshot",
			`
---
apiVersion: v1
kind: Namespace
metadata:
  name: live-ns
status:
  phase: Active
`,
			[]string{"alive@live-ns"},
		),
		// The guard against filtering on an empty snapshot. A cluster never reaches this state
		// (the binding is listed before the first run and cannot lose its last namespace); the
		// guard keeps a broken assumption from dropping every authenticator in the cluster.
		Entry("is kept when no namespace is known at all",
			"",
			[]string{"alive@live-ns", "doomed@dead-ns"},
		),
	)
})

var _ = Describe("safeDNS1123Name", func() {
	It("keeps names <=63 as-is", func() {
		name := strings.Repeat("a", 63)
		safe, truncated, hash5 := SafeDNS1123Name(name)
		Expect(safe).To(Equal(name))
		Expect(truncated).To(BeFalse())
		Expect(hash5).To(Equal(""))
	})

	It("truncates names >63 to 57 and appends -hash5", func() {
		original := strings.Repeat("a", 64)
		h := sha256.Sum256([]byte(original))
		expected := strings.Repeat("a", 57) + "-" + hex.EncodeToString(h[:])[:5]
		safe, truncated, hash5 := SafeDNS1123Name(original)
		Expect(truncated).To(BeTrue())
		Expect(len(safe)).To(BeNumerically("<=", 63))
		Expect(safe).To(Equal(expected))
		Expect(hash5).To(Equal(expected[len(expected)-5:]))
	})

	It("normalizes invalid characters and case only when truncating is needed", func() {
		in := "A_B.C-"
		// len("A_B.C-") is 6 <= 63, so function returns input as-is
		safe, truncated, hash5 := SafeDNS1123Name(in)
		Expect(safe).To(Equal(in))
		Expect(truncated).To(BeFalse())
		Expect(hash5).To(Equal(""))
	})

	It("is deterministic for same input", func() {
		in := strings.Repeat("x", 70)
		s1, t1, h1 := SafeDNS1123Name(in)
		s2, t2, h2 := SafeDNS1123Name(in)
		Expect(s1).To(Equal(s2))
		Expect(t1).To(Equal(t2))
		Expect(h1).To(Equal(h2))
	})
})

// A DexAuthenticator whose credentials Secret name, dex-authenticator-<name>, is longer than 63
// characters gets a truncated Secret name. The hook must still find that Secret, or it generates new
// credentials on every run and logs out every user of the authenticator.
var _ = Describe("User Authn hooks :: get dex authenticator crds :: long names ::", func() {
	f := HookExecutionConfigInit(`{"userAuthn":{"internal": {}}}`, "")
	f.RegisterCRD("deckhouse.io", "v2alpha1", "DexAuthenticator", true)

	const name = "a-dex-authenticator-with-a-name-long-enough-to-truncate"
	secretName, truncated, _ := SafeDNS1123Name("dex-authenticator-" + name)

	authenticator := `
---
apiVersion: deckhouse.io/v2alpha1
kind: DexAuthenticator
metadata:
  name: ` + name + `
  namespace: test
spec:
  applications:
  - domain: test
    ingressClassName: "nginx"
`
	credentials := func(secret string) string {
		return fmt.Sprintf(`
---
apiVersion: v1
kind: Secret
metadata:
  name: %s
  namespace: test
  labels:
    app: dex-authenticator
    name: credentials
data:
  client-secret: dGVzdA==
  cookie-secret: ZGgtdGVzdC1zZWNyZXQtMDEyMzQ1Njc4
`, secret)
	}

	It("Has a name that the template truncates", func() {
		Expect(truncated).To(BeTrue())
	})

	DescribeTable("Keeps the credentials stored in the Secret",
		func(secret string) {
			f.BindingContexts.Set(f.KubeStateSet(activeNamespaces + credentials(secret) + authenticator))
			f.RunHook()
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("userAuthn.internal.dexAuthenticatorCRDs.0.credentials.appDexSecret").String()).To(Equal("test"))
			Expect(f.ValuesGet("userAuthn.internal.dexAuthenticatorCRDs.0.credentials.cookieSecret").String()).To(Equal("dh-test-secret-012345678"))
		},
		Entry("under the truncated name the template writes", secretName),
		Entry("under the full name of a Secret written before names were truncated", "dex-authenticator-"+name),
	)
})

var _ = Describe("User Authn hooks :: get dex authenticator crds :: telemetry ::", func() {
	f := HookExecutionConfigInit(`{"userAuthn":{"internal": {}}}`, "")
	f.RegisterCRD("deckhouse.io", "v2alpha1", "DexAuthenticator", true)

	BeforeEach(func() {
		f.BindingContexts.Set(f.KubeStateSet(`
---
apiVersion: v1
kind: Namespace
metadata:
  name: d8-console
status:
  phase: Active
---
apiVersion: v1
kind: Namespace
metadata:
  name: d8-system
status:
  phase: Active
---
apiVersion: v1
kind: Namespace
metadata:
  name: tenant
status:
  phase: Active
---
apiVersion: v1
kind: Namespace
metadata:
  name: dead-ns
status:
  phase: Terminating
---
apiVersion: deckhouse.io/v2alpha1
kind: DexAuthenticator
metadata:
  name: console
  namespace: d8-console
  labels:
    heritage: deckhouse
  annotations:
    dexauthenticator.deckhouse.io/allow-access-to-kubernetes: "true"
spec:
  highAvailability: true
  applications:
  - domain: console.example.com
    ingressClassName: nginx
    signOutURL: /auth/logout
---
apiVersion: deckhouse.io/v2alpha1
kind: DexAuthenticator
metadata:
  name: documentation
  namespace: d8-system
  labels:
    heritage: deckhouse
spec:
  applications:
  - domain: documentation.example.com
    ingressClassName: nginx
---
apiVersion: deckhouse.io/v2alpha1
kind: DexAuthenticator
metadata:
  name: app
  namespace: tenant
spec:
  highAvailability: false
  applications:
  - domain: app.example.com
    ingressClassName: nginx
  - domain: admin.example.com
    ingressClassName: nginx
    signOutURL: /logout
---
apiVersion: deckhouse.io/v2alpha1
kind: DexAuthenticator
metadata:
  name: doomed
  namespace: dead-ns
spec:
  applications:
  - domain: doomed.example.com
    ingressClassName: nginx
`))
		f.RunHook()
	})

	It("counts the rendered authenticators by kind", func() {
		Expect(f).To(ExecuteSuccessfully())

		authenticators := map[string]float64{}
		applications := map[string]float64{}
		expired := false
		for _, m := range f.MetricsCollector.CollectedMetrics() {
			if m.Group != "d8_telemetry_user_authn_dex_authenticators" {
				continue
			}
			if m.Value == nil {
				expired = true
				continue
			}
			switch m.Name {
			case "d8_telemetry_user_authn_dex_authenticators":
				key := fmt.Sprintf("%s/%s/%s/%s", m.Labels["origin"], m.Labels["high_availability"], m.Labels["sign_out"], m.Labels["kubernetes_access"])
				authenticators[key] = *m.Value
			case "d8_telemetry_user_authn_dex_authenticator_applications":
				applications[m.Labels["origin"]] = *m.Value
			}
		}

		Expect(expired).To(BeTrue(), "the counts of the previous run must be expired")
		Expect(authenticators).To(Equal(map[string]float64{
			"module/true/true/true":    1,
			"module/unset/false/false": 1,
			"user/false/true/false":    1,
		}), "the authenticator of a terminating namespace is not rendered and not counted")
		Expect(applications).To(Equal(map[string]float64{"module": 2, "user": 2}))
	})
})
