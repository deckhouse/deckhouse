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
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	celgo "github.com/google/cel-go/cel"
	celtypes "github.com/google/cel-go/common/types"
	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	admissionv1 "k8s.io/api/admission/v1"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/version"
	"k8s.io/apiserver/pkg/admission"
	admissioncel "k8s.io/apiserver/pkg/admission/plugin/cel"
	celconfig "k8s.io/apiserver/pkg/apis/cel"
	"k8s.io/apiserver/pkg/authentication/user"
	"k8s.io/apiserver/pkg/authorization/authorizer"
	"k8s.io/apiserver/pkg/cel/environment"
	"sigs.k8s.io/yaml"

	. "github.com/deckhouse/deckhouse/testing/helm"
)

const (
	validatingAdmissionPolicyAPIVersion        = "admissionregistration.k8s.io/v1/ValidatingAdmissionPolicy"
	validatingAdmissionPolicyBindingAPIVersion = "admissionregistration.k8s.io/v1/ValidatingAdmissionPolicyBinding"

	allowAccessPolicyName              = "dex-allow-access-to-kubernetes.deckhouse.io"
	dexProviderOfflineAccessPolicyName = "dexprovider-offline-access.deckhouse.io"

	dexClientAnnotation        = "dexclient.deckhouse.io/allow-access-to-kubernetes"
	dexAuthenticatorAnnotation = "dexauthenticator.deckhouse.io/allow-access-to-kubernetes"

	deckhouseServiceAccount = "system:serviceaccount:d8-system:deckhouse"
	// The identity that patches DexClients during cluster bootstrap. Commander charts older
	// than 1.18 do not hold the allow-access-to-kubernetes subresource, so the policy skips
	// this service account by name. Nothing else in d8-commander is skipped with it.
	commanderServiceAccount  = "system:serviceaccount:d8-commander:cluster-manager"
	commanderBackendAccount  = "system:serviceaccount:d8-commander:backend"
	kubeSystemServiceAccount = "system:serviceaccount:kube-system:some-controller"
	tenantServiceAccount     = "system:serviceaccount:attacker-ns:tenant"
	namespaceEditor          = "editor@example.com"

	allowAccessSubresource = "allow-access-to-kubernetes"

	requiredAccessPolicyName = "dexauthenticator-required-access.deckhouse.io"
	// requiredAccessMaxAdded is how many namespaces and projects one request may add to
	// spec.requiredAccess: each costs an authorization check, and the policy's cost budget holds 28.
	requiredAccessMaxAdded = 20
	projectLabel           = "projects.deckhouse.io/project"
)

var _ = Describe("Module :: user-authn :: helm template :: validation", func() {
	hec := SetupHelmConfig("")

	BeforeEach(func() {
		hec.ValuesSet("global.discovery.kubernetesVersion", "1.32.0")
		hec.ValuesSet("global.modules.publicDomainTemplate", "%s.example.com")
		hec.ValuesSet("global.modules.https.mode", "CertManager")
		hec.ValuesSet("global.modules.https.certManager.clusterIssuerName", "letsencrypt")
		hec.ValuesSet("global.modulesImages.registry.base", "registry.example.com")
		hec.ValuesSet("global.enabledModules", []string{"cert-manager", "vertical-pod-autoscaler"})
		hec.ValuesSet("global.discovery.d8SpecificNodeCountByRole.system", 2)
		hec.ValuesSet("global.discovery.kubernetesCA", "plainstring")

		hec.ValuesSet("userAuthn.internal.kubernetesDexClientAppSecret", "plainstring")
		hec.ValuesSet("userAuthn.internal.dexTLS.crt", "plainstring")
		hec.ValuesSet("userAuthn.internal.dexTLS.key", "plainstring")
		hec.ValuesSet("userAuthn.internal.dexTLS.ca", "plainstring")
	})

	Context("Without ValidatingAdmissionPolicy support in the cluster", func() {
		BeforeEach(func() {
			hec.HelmRender()
		})

		It("Should not render the policies", func() {
			Expect(hec.RenderError).ShouldNot(HaveOccurred())
			Expect(hec.KubernetesGlobalResource("ValidatingAdmissionPolicy", allowAccessPolicyName).Exists()).To(BeFalse())
			Expect(hec.KubernetesGlobalResource("ValidatingAdmissionPolicyBinding", allowAccessPolicyName).Exists()).To(BeFalse())
			Expect(hec.KubernetesGlobalResource("ValidatingAdmissionPolicy", "system-users.deckhouse.io").Exists()).To(BeFalse())
		})

		It("Should omit the offline access warning when the admission policy APIs are absent", func() {
			Expect(hec.RenderError).ShouldNot(HaveOccurred())
			policy := hec.KubernetesGlobalResource("ValidatingAdmissionPolicy", dexProviderOfflineAccessPolicyName)
			binding := hec.KubernetesGlobalResource("ValidatingAdmissionPolicyBinding", dexProviderOfflineAccessPolicyName)
			Expect(policy.Exists()).To(BeFalse(), dexProviderOfflineAccessPolicyName)
			Expect(binding.Exists()).To(BeFalse(), dexProviderOfflineAccessPolicyName)
		})
	})

	Context("With ValidatingAdmissionPolicy support in the cluster", func() {
		BeforeEach(func() {
			hec.HelmRender(WithAPIVersions(
				validatingAdmissionPolicyAPIVersion,
				validatingAdmissionPolicyBindingAPIVersion,
			))
		})

		It("Should render the offline access warning when the admission policy APIs are available", func() {
			Expect(hec.RenderError).ShouldNot(HaveOccurred())
			policy := hec.KubernetesGlobalResource("ValidatingAdmissionPolicy", dexProviderOfflineAccessPolicyName)
			binding := hec.KubernetesGlobalResource("ValidatingAdmissionPolicyBinding", dexProviderOfflineAccessPolicyName)
			Expect(policy.Exists()).To(BeTrue())
			Expect(binding.Field("spec.policyName").String()).To(Equal(dexProviderOfflineAccessPolicyName))
			Expect(binding.Field("spec.validationActions.0").String()).To(Equal("Warn"))
		})

		It("Should render the policy gating the allow-access-to-kubernetes annotation", func() {
			Expect(hec.RenderError).ShouldNot(HaveOccurred())

			policy := hec.KubernetesGlobalResource("ValidatingAdmissionPolicy", allowAccessPolicyName)
			Expect(policy.Exists()).To(BeTrue())
			Expect(policy.Field("apiVersion").String()).To(Equal("admissionregistration.k8s.io/v1"))
			Expect(policy.Field("metadata.labels.heritage").String()).To(Equal("deckhouse"))
			Expect(policy.Field("metadata.labels.module").String()).To(Equal("user-authn"))
			Expect(policy.Field("spec.failurePolicy").String()).To(Equal("Fail"))

			rule := policy.Field("spec.matchConstraints.resourceRules.0")
			Expect(rule.Get("apiGroups").String()).To(MatchJSON(`["deckhouse.io"]`))
			Expect(rule.Get("apiVersions").String()).To(MatchJSON(`["*"]`))
			Expect(rule.Get("operations").String()).To(MatchJSON(`["CREATE","UPDATE"]`))
			Expect(rule.Get("resources").String()).To(MatchJSON(`["dexclients","dexauthenticators"]`))

			Expect(policy.Field("spec.validations.0.reason").String()).To(Equal("Forbidden"))
			Expect(policy.Field("spec.validations.0.messageExpression").String()).To(
				ContainSubstring("controls access to the Kubernetes API"),
			)
			Expect(policy.Field("spec.validations.0.messageExpression").String()).To(
				ContainSubstring("allow-access-to-kubernetes subresource"),
			)

			// The core namespaces have to be excluded, otherwise the gate denies the module charts
			// that ship an annotated DexAuthenticator. Commander cluster-manager is skipped by
			// name so charts older than 1.18 keep bootstrapping. Nothing wider: a namespace
			// prefix must not confer the authority on whatever runs under it.
			matchConditions := policy.Field("spec.matchConditions").String()
			Expect(matchConditions).To(ContainSubstring("system:serviceaccounts:d8-system"))
			Expect(matchConditions).To(ContainSubstring("system:serviceaccounts:kube-system"))
			Expect(matchConditions).To(ContainSubstring(commanderServiceAccount))
			Expect(matchConditions).ToNot(ContainSubstring("system:serviceaccounts:d8-commander"))
			Expect(matchConditions).ToNot(ContainSubstring("startsWith"))

			binding := hec.KubernetesGlobalResource("ValidatingAdmissionPolicyBinding", allowAccessPolicyName)
			Expect(binding.Exists()).To(BeTrue())
			Expect(binding.Field("apiVersion").String()).To(Equal("admissionregistration.k8s.io/v1"))
			Expect(binding.Field("spec.policyName").String()).To(Equal(allowAccessPolicyName))
			Expect(binding.Field("spec.validationActions").String()).To(MatchJSON(`["Deny"]`))
		})

		It("Should reserve the peering: prefix of TokenExchangeProviders for the peering module", func() {
			const name = "token-exchange-provider-reserved-prefixes.deckhouse.io"
			Expect(hec.KubernetesGlobalResource("ValidatingAdmissionPolicyBinding", name).Exists()).To(BeTrue())
			policy := compileRenderedPolicy(hec.KubernetesGlobalResource("ValidatingAdmissionPolicy", name).ToYaml())

			peeringIdentity := map[string]interface{}{
				"username": map[string]interface{}{"claim": "sub", "prefix": "peering:peer:moscow:"},
			}
			groupOnly := map[string]interface{}{
				"username": map[string]interface{}{"claim": "sub"},
				"groups":   []interface{}{map[string]interface{}{"claim": "aud", "prefix": "peering:peer:moscow:cap:"}},
			}
			ciIdentity := map[string]interface{}{
				"username": map[string]interface{}{"claim": "sub", "prefix": "gitlab-ci:"},
				"email":    map[string]interface{}{"claim": "user_email"},
			}
			for _, tc := range []struct {
				name     string
				username string
				identity map[string]interface{}
				allowed  bool
			}{
				{name: "peering creates its provider", username: "system:serviceaccount:d8-peering:peering-controller", identity: peeringIdentity, allowed: true},
				{name: "an administrator cannot take the peering: prefix", username: "admin@example.com", identity: peeringIdentity, allowed: false},
				{name: "the prefix of a group is checked too", username: "admin@example.com", identity: groupOnly, allowed: false},
				{name: "an administrator creates a CI provider", username: "admin@example.com", identity: ciIdentity, allowed: true},
			} {
				By(tc.name)
				allowed, err := tokenExchangeProviderAdmitted(policy, tc.username, tc.identity)
				Expect(err).ToNot(HaveOccurred())
				Expect(allowed).To(Equal(tc.allowed))
			}

			peeringSpec := map[string]interface{}{"issuer": "https://issuer.example.com", "identity": peeringIdentity}
			otherKeys := map[string]interface{}{"issuer": "https://evil.example.com", "identity": peeringIdentity}
			for _, tc := range []struct {
				name     string
				username string
				newSpec  map[string]interface{}
				allowed  bool
			}{
				{name: "the controller adds its finalizer", username: "system:serviceaccount:d8-user-authn:controller", newSpec: peeringSpec, allowed: true},
				{name: "an administrator changes only the metadata", username: "admin@example.com", newSpec: peeringSpec, allowed: true},
				{name: "an administrator cannot change the spec under peering:", username: "admin@example.com", newSpec: otherKeys, allowed: false},
				{name: "peering changes its spec", username: "system:serviceaccount:d8-peering:peering-controller", newSpec: otherKeys, allowed: true},
				{name: "an administrator cannot move the provider out of peering:", username: "admin@example.com", newSpec: map[string]interface{}{
					"issuer": "https://evil.example.com", "identity": ciIdentity,
				}, allowed: false},
			} {
				By(tc.name)
				allowed, err := tokenExchangeProviderUpdateAdmitted(policy, tc.username, peeringSpec, tc.newSpec)
				Expect(err).ToNot(HaveOccurred())
				Expect(allowed).To(Equal(tc.allowed))
			}

			ciSpec := map[string]interface{}{"issuer": "https://gitlab.example.com", "identity": ciIdentity}
			for _, tc := range []struct {
				name     string
				username string
				spec     map[string]interface{}
				allowed  bool
			}{
				{name: "an administrator cannot delete a peering provider", username: "admin@example.com", spec: peeringSpec, allowed: false},
				{name: "peering deletes its provider", username: "system:serviceaccount:d8-peering:peering-controller", spec: peeringSpec, allowed: true},
				{name: "an emergency user deletes a peering provider", username: "system:sudouser", spec: peeringSpec, allowed: true},
				{name: "an administrator deletes a CI provider", username: "admin@example.com", spec: ciSpec, allowed: true},
			} {
				By(tc.name)
				allowed, err := tokenExchangeProviderDeleteAdmitted(policy, tc.username, tc.spec)
				Expect(err).ToNot(HaveOccurred())
				Expect(allowed).To(Equal(tc.allowed))
			}
		})

		It("Should let token exchange through a DexProvider be turned off only", func() {
			const name = "dexprovider-token-exchange.deckhouse.io"
			Expect(hec.KubernetesGlobalResource("ValidatingAdmissionPolicyBinding", name).Exists()).To(BeTrue())
			policy := compileRenderedPolicy(hec.KubernetesGlobalResource("ValidatingAdmissionPolicy", name).ToYaml())

			on := map[string]interface{}{"enabled": true}
			off := map[string]interface{}{"enabled": false}
			for _, tc := range []struct {
				name     string
				username string
				old      map[string]interface{}
				new      map[string]interface{}
				create   bool
				allowed  bool
			}{
				{name: "create without the flag", username: "admin@example.com", create: true, allowed: true},
				{name: "create turned off", username: "admin@example.com", new: off, create: true, allowed: true},
				{name: "create turned on", username: "admin@example.com", new: on, create: true, allowed: false},
				{name: "turn off", username: "admin@example.com", old: on, new: off, allowed: true},
				{name: "keep on and change the rest", username: "admin@example.com", old: on, new: on, allowed: true},
				{name: "remove the flag", username: "admin@example.com", old: on, allowed: true},
				{name: "turn on", username: "admin@example.com", old: off, new: on, allowed: false},
				{name: "turn on a provider without the flag", username: "admin@example.com", new: on, allowed: false},
				{name: "the controller migrates", username: "system:serviceaccount:d8-user-authn:controller", new: on, allowed: true},
				{name: "another service account of d8-user-authn", username: "system:serviceaccount:d8-user-authn:dex", new: on, allowed: false},
				{name: "an emergency user", username: "system:sudouser", old: off, new: on, allowed: true},
			} {
				By(tc.name)
				allowed, err := dexProviderAdmitted(policy, tc.username, tc.create, tc.old, tc.new)
				Expect(err).ToNot(HaveOccurred())
				Expect(allowed).To(Equal(tc.allowed))
			}
		})

		It("Should warn about an OIDC DexProvider whose scopes have no offline_access", func() {
			const name = "dexprovider-offline-access.deckhouse.io"
			binding := hec.KubernetesGlobalResource("ValidatingAdmissionPolicyBinding", name)
			Expect(binding.Exists()).To(BeTrue())
			Expect(binding.Field("spec.validationActions").String()).To(MatchJSON(`["Warn"]`))
			policy := compileRenderedPolicy(hec.KubernetesGlobalResource("ValidatingAdmissionPolicy", name).ToYaml())

			oidc := func(scopes ...string) map[string]interface{} {
				config := map[string]interface{}{"issuer": "https://idp.example.com"}
				if scopes != nil {
					config["scopes"] = toInterfaces(scopes)
				}
				return map[string]interface{}{"type": "OIDC", "displayName": "Corp", "oidc": config}
			}
			for _, tc := range []struct {
				name   string
				spec   map[string]interface{}
				warned bool
			}{
				{name: "scopes with offline_access", spec: oidc("openid", "profile", "email", "groups", "offline_access")},
				{name: "scopes without offline_access", spec: oidc("openid", "profile", "email", "groups"), warned: true},
				{name: "empty scopes, which Dex replaces with the default ones", spec: oidc([]string{}...)},
				{name: "no scopes", spec: oidc()},
				{name: "an LDAP provider", spec: map[string]interface{}{"type": "LDAP", "displayName": "Corp", "ldap": map[string]interface{}{"host": "ldap.example.com:636"}}},
				{name: "a GitHub provider", spec: map[string]interface{}{"type": "Github", "displayName": "Corp", "github": map[string]interface{}{"clientID": "id"}}},
			} {
				By(tc.name)
				admitted, err := dexProviderSpecAdmitted(policy, tc.spec)
				Expect(err).ToNot(HaveOccurred())
				Expect(admitted).To(Equal(!tc.warned))
			}
		})

		It("Should check spec.requiredAccess of a DexAuthenticator", func() {
			binding := hec.KubernetesGlobalResource("ValidatingAdmissionPolicyBinding", requiredAccessPolicyName)
			Expect(binding.Exists()).To(BeTrue())
			Expect(binding.Field("spec.validationActions").String()).To(MatchJSON(`["Deny"]`))
			rendered := hec.KubernetesGlobalResource("ValidatingAdmissionPolicy", requiredAccessPolicyName)
			Expect(rendered.Field("spec.matchConstraints.resourceRules.0.resources").String()).To(MatchJSON(`["dexauthenticators"]`))
			policy := compileRenderedPolicy(rendered.ToYaml())

			inProject := map[string]string{projectLabel: "prj"}
			projectScope := map[string]interface{}{"scope": "Project"}
			namespaces := func(names ...string) map[string]interface{} {
				return map[string]interface{}{"scope": "Namespaces", "namespaces": toInterfaces(names)}
			}
			projects := func(names ...string) map[string]interface{} {
				return map[string]interface{}{"scope": "Projects", "projects": toInterfaces(names)}
			}
			many := func(count int) []string {
				names := make([]string, 0, count)
				for i := range count {
					names = append(names, fmt.Sprintf("ns-%d", i))
				}
				return names
			}

			for _, tc := range []struct {
				name  string
				input requiredAccessInput
				// allowed and message are the decision; message is matched as a substring.
				allowed bool
				message string
				// notInMessage must not appear in the message.
				notInMessage string
				// asked lists the namespaces the authorizer has to be asked about, in order.
				asked []string
			}{
				// Scope Project.
				{
					name:    "scope Project in a namespace of a project",
					input:   requiredAccessInput{namespaceLabels: inProject, requiredAccess: projectScope},
					allowed: true,
				},
				{
					name:    "scope Project in a namespace without a project",
					input:   requiredAccessInput{requiredAccess: projectScope},
					message: "namespace " + admissionNamespace + " belongs to no project",
				},
				{
					name:    "scope Project in the virtual project deckhouse",
					input:   requiredAccessInput{namespaceLabels: map[string]string{projectLabel: "deckhouse"}, requiredAccess: projectScope},
					message: "belongs to the virtual project deckhouse",
				},
				{
					name:    "scope Project in the virtual project default",
					input:   requiredAccessInput{namespaceLabels: map[string]string{projectLabel: "default"}, requiredAccess: projectScope},
					message: "belongs to the virtual project default",
				},
				{
					name:    "scope Namespace in a namespace without a project",
					input:   requiredAccessInput{requiredAccess: map[string]interface{}{"scope": "Namespace"}},
					allowed: true,
				},
				{
					name:    "no requiredAccess in a namespace without a project",
					input:   requiredAccessInput{},
					allowed: true,
				},
				{
					name: "an object being deleted keeps scope Project outside a project",
					input: requiredAccessInput{
						operation: admission.Update, deleting: true,
						requiredAccess: projectScope, oldRequiredAccess: projectScope,
					},
					allowed: true,
				},
				{
					name: "an update keeping scope Project outside a project",
					input: requiredAccessInput{
						operation: admission.Update, requiredAccess: projectScope, oldRequiredAccess: projectScope,
					},
					message: "belongs to no project",
				},
				// Scope Namespaces.
				{
					name:    "create naming namespaces the author may create a DexAuthenticator in",
					input:   requiredAccessInput{requiredAccess: namespaces("a", "b"), creatable: []string{"a", "b"}},
					allowed: true,
					asked:   []string{"a", "b"},
				},
				{
					name:         "create naming a namespace the author may not create a DexAuthenticator in",
					input:        requiredAccessInput{requiredAccess: namespaces("a", "x"), creatable: []string{"a"}},
					message:      "spec.requiredAccess.namespaces: adding namespace x needs the right to create a DexAuthenticator in it",
					notInMessage: "namespace a ",
					asked:        []string{"a", "x"},
				},
				{
					name:    "of two refused namespaces the first is named",
					input:   requiredAccessInput{requiredAccess: namespaces("x", "z")},
					message: "adding namespace x needs",
					asked:   []string{"x", "z"},
				},
				{
					name: "update keeping a namespace the author may not create in and adding one they may",
					input: requiredAccessInput{
						operation: admission.Update, creatable: []string{"y"},
						oldRequiredAccess: namespaces("x"), requiredAccess: namespaces("x", "y"),
					},
					allowed: true,
					asked:   []string{"y"},
				},
				{
					name: "update keeping a namespace and adding one the author may not create in",
					input: requiredAccessInput{
						operation: admission.Update, creatable: []string{"y"},
						oldRequiredAccess: namespaces("x"), requiredAccess: namespaces("x", "z"),
					},
					message:      "adding namespace z needs",
					notInMessage: "namespace x",
					asked:        []string{"z"},
				},
				{
					name: "update removing a namespace",
					input: requiredAccessInput{
						operation: admission.Update, oldRequiredAccess: namespaces("x", "y"), requiredAccess: namespaces("x"),
					},
					allowed: true,
				},
				// Scope Projects: the authority is asked about the main namespace of the project.
				{
					name:    "create naming projects the author may create a DexAuthenticator in",
					input:   requiredAccessInput{requiredAccess: projects("p1", "p2"), creatable: []string{"p1", "p2"}},
					allowed: true,
					asked:   []string{"p1", "p2"},
				},
				{
					name:         "create naming a project the author may not create a DexAuthenticator in",
					input:        requiredAccessInput{requiredAccess: projects("p1", "q"), creatable: []string{"p1"}},
					message:      "spec.requiredAccess.projects: adding project q needs the right to create a DexAuthenticator in its main namespace q",
					notInMessage: "p1",
					asked:        []string{"p1", "q"},
				},
				{
					name: "update keeping a project the author may not create in and adding one they may",
					input: requiredAccessInput{
						operation: admission.Update, creatable: []string{"p1"},
						oldRequiredAccess: projects("q"), requiredAccess: projects("q", "p1"),
					},
					allowed: true,
					asked:   []string{"p1"},
				},
				{
					name: "update keeping a project and adding one the author may not create in",
					input: requiredAccessInput{
						operation: admission.Update, creatable: []string{"p1"},
						oldRequiredAccess: projects("q"), requiredAccess: projects("q", "r"),
					},
					message: "adding project r needs",
					asked:   []string{"r"},
				},
				{
					name: "a name moved from namespaces to projects is checked again",
					input: requiredAccessInput{
						operation: admission.Update, oldRequiredAccess: namespaces("x"), requiredAccess: projects("x"),
					},
					message: "adding project x needs",
					asked:   []string{"x"},
				},
				// The cost budget: every added name costs an authorization check.
				{
					name:    "create naming as many namespaces as one request may add",
					input:   requiredAccessInput{requiredAccess: namespaces(many(requiredAccessMaxAdded)...), creatable: many(requiredAccessMaxAdded)},
					allowed: true,
					asked:   many(requiredAccessMaxAdded),
				},
				{
					name:    "create naming one namespace more than one request may add",
					input:   requiredAccessInput{requiredAccess: namespaces(many(requiredAccessMaxAdded + 1)...), creatable: many(64)},
					message: fmt.Sprintf("a request may add at most %d namespaces and projects, this one adds %d", requiredAccessMaxAdded, requiredAccessMaxAdded+1),
				},
				{
					name:    "create naming as many namespaces as the CRD allows",
					input:   requiredAccessInput{requiredAccess: namespaces(many(64)...), creatable: many(64)},
					message: "this one adds 64; add the rest in further updates",
				},
				{
					name: "update growing a full list by as many namespaces as one request may add",
					input: requiredAccessInput{
						operation: admission.Update, creatable: many(64),
						oldRequiredAccess: namespaces(many(64 - requiredAccessMaxAdded)...), requiredAccess: namespaces(many(64)...),
					},
					allowed: true,
					asked:   many(64)[64-requiredAccessMaxAdded:],
				},
				// The exclusions of the allow-access-to-kubernetes gate.
				{
					name:    "the Deckhouse service account is not checked",
					input:   requiredAccessInput{username: deckhouseServiceAccount, requiredAccess: namespaces("x")},
					allowed: true,
				},
				{
					name:    "a tenant service account is checked",
					input:   requiredAccessInput{username: tenantServiceAccount, requiredAccess: namespaces("x")},
					message: "adding namespace x needs",
					asked:   []string{"x"},
				},
			} {
				By(tc.name)
				decision, err := policy.decideRequiredAccess(tc.input)
				Expect(err).ToNot(HaveOccurred(), tc.name)
				Expect(decision.allowed).To(Equal(tc.allowed), tc.name)
				if tc.allowed {
					Expect(decision.message).To(BeEmpty(), tc.name)
				} else {
					Expect(decision.message).To(ContainSubstring(tc.message), tc.name)
				}
				if tc.notInMessage != "" {
					Expect(decision.message).ToNot(ContainSubstring(tc.notInMessage), tc.name)
				}
				if tc.asked == nil {
					Expect(decision.asked).To(BeEmpty(), tc.name)
				} else {
					Expect(decision.asked).To(Equal(tc.asked), tc.name)
				}
			}
		})

		It("Should keep rendering the pre-existing user validation policy", func() {
			Expect(hec.KubernetesGlobalResource("ValidatingAdmissionPolicy", "system-users.deckhouse.io").Exists()).To(BeTrue())
			Expect(hec.KubernetesGlobalResource("ValidatingAdmissionPolicyBinding", "system-users.deckhouse.io").Exists()).To(BeTrue())
		})

		It("Should evaluate the rendered CEL expressions as intended", func() {
			policy := compileRenderedPolicy(
				hec.KubernetesGlobalResource("ValidatingAdmissionPolicy", allowAccessPolicyName).ToYaml(),
			)

			cases := []struct {
				name             string
				resource         string
				kind             string
				operation        admission.Operation
				username         string
				groups           []string
				canGrant         bool
				grantedResource  string
				grantedNamespace string
				annotations      map[string]string
				oldAnnotations   map[string]string
				allowed          bool
			}{
				{
					name:        "unauthorised subject grants access on create",
					annotations: map[string]string{dexClientAnnotation: "true"},
					allowed:     false,
				},
				{
					name:        "unauthorised subject creates a client without the annotation",
					annotations: nil,
					allowed:     true,
				},
				{
					name:        "annotation explicitly disabled on create",
					annotations: map[string]string{dexClientAnnotation: "false"},
					allowed:     false,
				},
				{
					name:        "annotation value is not a boolean",
					annotations: map[string]string{dexClientAnnotation: "yes"},
					allowed:     false,
				},
				{
					name:        "annotation value is empty",
					annotations: map[string]string{dexClientAnnotation: ""},
					allowed:     false,
				},
				{
					name:        "truthy value in another casing",
					annotations: map[string]string{dexClientAnnotation: "True"},
					allowed:     false,
				},
				{
					name:        "truthy value as a single character",
					annotations: map[string]string{dexClientAnnotation: "t"},
					allowed:     false,
				},
				{
					name:        "truthy value as a digit",
					annotations: map[string]string{dexClientAnnotation: "1"},
					allowed:     false,
				},
				{
					// Commander releases older than 1.18 write this annotation and do not hold
					// the subresource. The policy skips that one service account so those
					// charts keep working after Deckhouse 1.76.
					name:        "commander cluster-manager without the permission grants access",
					username:    commanderServiceAccount,
					annotations: map[string]string{dexClientAnnotation: "true"},
					allowed:     true,
				},
				{
					// The skip is the cluster-manager service account, not everyone in
					// d8-commander. The rest of that namespace still has to prove the grant.
					name:        "other commander service account without the permission grants access",
					username:    commanderBackendAccount,
					annotations: map[string]string{dexClientAnnotation: "true"},
					allowed:     false,
				},
				{
					name:        "cluster provisioner holding the permission grants access",
					username:    "system:serviceaccount:provisioner-ns:controller",
					canGrant:    true,
					annotations: map[string]string{dexClientAnnotation: "true"},
					allowed:     true,
				},
				{
					// Only the core namespaces are exempt, and a service account of one of them is
					// recognised through the groups kube-apiserver attaches, not through its name.
					name:        "service account of kube-system grants access",
					username:    kubeSystemServiceAccount,
					annotations: map[string]string{dexClientAnnotation: "true"},
					allowed:     true,
				},
				{
					// The identity that applies the module charts shipping an annotated
					// DexAuthenticator, kiali and the cilium-hubble UI.
					name:        "deckhouse service account of d8-system grants access",
					username:    deckhouseServiceAccount,
					annotations: map[string]string{dexClientAnnotation: "true"},
					allowed:     true,
				},
				{
					// A module from a ModuleSource lands in d8-<module>, and the namespace prefix
					// alone must not confer the authority.
					name:        "service account of a module namespace grants access",
					username:    "system:serviceaccount:d8-some-module:controller",
					annotations: map[string]string{dexClientAnnotation: "true"},
					allowed:     false,
				},
				{
					name:        "tenant service account grants access",
					username:    tenantServiceAccount,
					annotations: map[string]string{dexClientAnnotation: "true"},
					allowed:     false,
				},
				{
					name:        "subject holding the allow-access subresource grants access",
					canGrant:    true,
					annotations: map[string]string{dexClientAnnotation: "true"},
					allowed:     true,
				},
				{
					// The other half of the dynamic resource resolution: the grant has to admit the
					// kind it was issued for, not just deny the kind it was not.
					name:        "subject holding the allow-access subresource grants access on a dex authenticator",
					resource:    "dexauthenticators",
					kind:        "DexAuthenticator",
					canGrant:    true,
					annotations: map[string]string{dexAuthenticatorAnnotation: "true"},
					allowed:     true,
				},
				{
					name:            "subresource granted on the other kind does not carry over",
					canGrant:        true,
					grantedResource: "dexauthenticators",
					annotations:     map[string]string{dexClientAnnotation: "true"},
					allowed:         false,
				},
				{
					name:            "subresource granted on dex clients does not admit a dex authenticator",
					resource:        "dexauthenticators",
					kind:            "DexAuthenticator",
					canGrant:        true,
					grantedResource: "dexclients",
					annotations:     map[string]string{dexAuthenticatorAnnotation: "true"},
					allowed:         false,
				},
				{
					name:             "subresource granted in another namespace does not carry over",
					canGrant:         true,
					grantedNamespace: "other-ns",
					annotations:      map[string]string{dexClientAnnotation: "true"},
					allowed:          false,
				},
				{
					name:           "existing grant is carried over unchanged",
					operation:      admission.Update,
					annotations:    map[string]string{dexClientAnnotation: "true"},
					oldAnnotations: map[string]string{dexClientAnnotation: "true"},
					allowed:        true,
				},
				{
					name:           "existing grant is rewritten with an equivalent value",
					operation:      admission.Update,
					annotations:    map[string]string{dexClientAnnotation: "1"},
					oldAnnotations: map[string]string{dexClientAnnotation: "true"},
					allowed:        true,
				},
				{
					name:           "annotation is added by an update",
					operation:      admission.Update,
					annotations:    map[string]string{dexClientAnnotation: "true"},
					oldAnnotations: nil,
					allowed:        false,
				},
				{
					name:           "annotation is flipped from false to true",
					operation:      admission.Update,
					annotations:    map[string]string{dexClientAnnotation: "true"},
					oldAnnotations: map[string]string{dexClientAnnotation: "false"},
					allowed:        false,
				},
				{
					name:           "annotation is flipped from a value no hook reads as true to true",
					operation:      admission.Update,
					annotations:    map[string]string{dexClientAnnotation: "true"},
					oldAnnotations: map[string]string{dexClientAnnotation: "yes"},
					allowed:        false,
				},
				{
					name:           "annotation is flipped from true to false",
					operation:      admission.Update,
					annotations:    map[string]string{dexClientAnnotation: "false"},
					oldAnnotations: map[string]string{dexClientAnnotation: "true"},
					allowed:        true,
				},
				{
					name:           "object that already carries a disabled annotation stays editable",
					operation:      admission.Update,
					annotations:    map[string]string{dexClientAnnotation: "false"},
					oldAnnotations: map[string]string{dexClientAnnotation: "false"},
					allowed:        true,
				},
				{
					name:           "disabled annotation is added to an object that had none",
					operation:      admission.Update,
					annotations:    map[string]string{dexClientAnnotation: "false"},
					oldAnnotations: nil,
					allowed:        false,
				},
				{
					name:           "annotation is dropped by an update",
					operation:      admission.Update,
					annotations:    nil,
					oldAnnotations: map[string]string{dexClientAnnotation: "true"},
					allowed:        true,
				},
				{
					name:        "dex authenticator grants access on create",
					resource:    "dexauthenticators",
					kind:        "DexAuthenticator",
					annotations: map[string]string{dexAuthenticatorAnnotation: "true"},
					allowed:     false,
				},
				{
					name:           "dex authenticator keeps an existing grant",
					resource:       "dexauthenticators",
					kind:           "DexAuthenticator",
					operation:      admission.Update,
					annotations:    map[string]string{dexAuthenticatorAnnotation: "true"},
					oldAnnotations: map[string]string{dexAuthenticatorAnnotation: "true"},
					allowed:        true,
				},
				{
					name:        "dex client carrying the dex authenticator annotation is not gated",
					annotations: map[string]string{dexAuthenticatorAnnotation: "true"},
					allowed:     true,
				},
				{
					name:        "dex authenticator carrying the dex client annotation is not gated",
					resource:    "dexauthenticators",
					kind:        "DexAuthenticator",
					annotations: map[string]string{dexClientAnnotation: "true"},
					allowed:     true,
				},
			}

			for _, tc := range cases {
				By(tc.name)

				resource, kind := tc.resource, tc.kind
				if resource == "" {
					resource, kind = "dexclients", "DexClient"
				}
				operation := tc.operation
				if operation == "" {
					operation = admission.Create
				}
				username := tc.username
				if username == "" {
					username = namespaceEditor
				}

				allowed, err := policy.validate(dexAdmissionInput{
					resource:         resource,
					kind:             kind,
					operation:        operation,
					username:         username,
					groups:           tc.groups,
					canGrant:         tc.canGrant,
					grantedResource:  tc.grantedResource,
					grantedNamespace: tc.grantedNamespace,
					annotations:      tc.annotations,
					oldAnnotations:   tc.oldAnnotations,
				})

				Expect(err).ToNot(HaveOccurred(), tc.name)
				Expect(allowed).To(Equal(tc.allowed), tc.name)
			}
		})

		It("Should deny every annotation value that any hook generation reads as a grant", func() {
			policy := compileRenderedPolicy(
				hec.KubernetesGlobalResource("ValidatingAdmissionPolicy", allowAccessPolicyName).ToYaml(),
			)

			for _, value := range annotationValueCorpus {
				granting := make([]string, 0, len(hookGenerations))
				for _, generation := range hookGenerations {
					if generation.grants(value) {
						granting = append(granting, generation.name)
					}
				}

				if len(granting) == 0 {
					continue
				}

				By(fmt.Sprintf("value %q is honoured as a grant by the %v hook", value, granting))

				annotations := map[string]string{dexClientAnnotation: value}

				denied, err := policy.validate(dexAdmissionInput{
					resource:    "dexclients",
					kind:        "DexClient",
					operation:   admission.Create,
					username:    namespaceEditor,
					annotations: annotations,
				})
				Expect(err).ToNot(HaveOccurred())
				Expect(denied).To(BeFalse(),
					"a subject without the allow-access-to-kubernetes subresource must not set %q", value)

				// The gate must stop the unauthorised subject only, otherwise the loop above would
				// pass just as well against a policy that denies everything.
				granted, err := policy.validate(dexAdmissionInput{
					resource:    "dexclients",
					kind:        "DexClient",
					operation:   admission.Create,
					username:    namespaceEditor,
					canGrant:    true,
					annotations: annotations,
				})
				Expect(err).ToNot(HaveOccurred())
				Expect(granted).To(BeTrue(),
					"a subject holding the allow-access-to-kubernetes subresource must be able to set %q", value)
			}
		})
	})
})

// hookGeneration models how a released version of the hooks decides that the annotation grants
// access to the Kubernetes API. The policy's soundness depends on it denying at least everything
// the hooks honour, so both sides are derived here instead of being restated in a comment: if a
// hook is ever widened, this list is the single place that has to change, and the assertions
// following from it start failing until the policy is widened too.
type hookGeneration struct {
	name   string
	grants func(value string) bool
}

var hookGenerations = []hookGeneration{
	{
		// modules/150-user-authn/hooks/get_dex_authenticator_crds.go and user-authn-controller
		// (internal/controller/access.go) parse the value with strconv.ParseBool and fail closed on anything else.
		name: "value honouring",
		grants: func(value string) bool {
			granted, err := strconv.ParseBool(value)

			return err == nil && granted
		},
	},
	{
		// Earlier revisions of the same hooks looked the key up and ignored its value entirely.
		name:   "presence honouring",
		grants: func(string) bool { return true },
	},
}

// annotationValueCorpus covers everything strconv.ParseBool accepts, in both polarities, plus
// spellings around it that a user could plausibly write.
var annotationValueCorpus = []string{
	"1", "t", "T", "TRUE", "true", "True",
	"0", "f", "F", "FALSE", "false", "False",
	"", " ", "yes", "no", "on", "off", "enabled", "2", "TrUe", "true ",
}

// compiledPolicy evaluates the match conditions and the validation expressions of a
// ValidatingAdmissionPolicy through the same CEL machinery kube-apiserver uses, so the expressions
// the module ships are under test.
type compiledPolicy struct {
	matchConditions admissioncel.ConditionEvaluator
	validations     admissioncel.ConditionEvaluator
	// messages holds the message expressions, compiled without the authorizer the way
	// kube-apiserver compiles them, at the indexes of their validations; staticMessages holds the
	// message fields kube-apiserver falls back to.
	messages       admissioncel.ConditionEvaluator
	staticMessages []string
}

func compileRenderedPolicy(renderedPolicy string) compiledPolicy {
	// Strict decoding also asserts that the rendered manifest carries no field the API does not know.
	var policy admissionregistrationv1.ValidatingAdmissionPolicy
	Expect(yaml.UnmarshalStrict([]byte(renderedPolicy), &policy)).To(Succeed())

	// kube-apiserver declares the authorizer for validations but not for message expressions.
	validationVars := admissioncel.OptionalVariableDeclarations{HasAuthorizer: true}
	messageVars := admissioncel.OptionalVariableDeclarations{}

	// The environment is pinned to the lowest Kubernetes version this branch supports, not to the
	// compatibility version of the vendored apiserver, which is higher. With failurePolicy: Fail an
	// expression needing a newer CEL feature would not merely fail to evaluate, it would deny every
	// DexClient and DexAuthenticator write on the oldest supported cluster.
	//
	// The mode has to be NewExpressions for the pin to mean anything: StoredExpressions deliberately
	// keeps every library available so that policies already persisted in etcd keep evaluating, and
	// it is NewExpressions that kube-apiserver validates a freshly submitted policy against.
	compiler, err := admissioncel.NewCompositedCompiler(
		environment.MustBaseEnvSet(minimalSupportedKubernetesVersion()),
	)
	Expect(err).ToNot(HaveOccurred())

	// Variables come first: expressions referring to them are type-checked against the types
	// collected here.
	for _, variable := range policy.Spec.Variables {
		result := compiler.CompileAndStoreVariable(
			namedExpression{name: variable.Name, expression: variable.Expression},
			validationVars, environment.NewExpressions,
		)
		Expect(result.Error).To(BeNil(), "variable %q should compile", variable.Name)
	}

	// Match conditions are compiled by a compiler that holds no variables, because kube-apiserver
	// rejects a match condition referring to them: they are evaluated before the rest of the policy.
	// The authorizer, in contrast, is declared there as well. Sharing the compiler above would let a
	// match condition using variables pass here and be refused by a real API server.
	matchCompiler, err := admissioncel.NewCompositedCompiler(
		environment.MustBaseEnvSet(minimalSupportedKubernetesVersion()),
	)
	Expect(err).ToNot(HaveOccurred())

	matchConditions := make([]admissioncel.ExpressionAccessor, 0, len(policy.Spec.MatchConditions))
	for _, condition := range policy.Spec.MatchConditions {
		expression := boolExpression{expression: condition.Expression}
		Expect(matchCompiler.CompileCELExpression(expression, validationVars, environment.NewExpressions).Error).To(BeNil(),
			"match condition %q should compile", condition.Name)

		matchConditions = append(matchConditions, expression)
	}

	validations := make([]admissioncel.ExpressionAccessor, 0, len(policy.Spec.Validations))
	messages := make([]admissioncel.ExpressionAccessor, 0, len(policy.Spec.Validations))
	staticMessages := make([]string, 0, len(policy.Spec.Validations))
	for _, validation := range policy.Spec.Validations {
		condition := boolExpression{expression: validation.Expression}
		Expect(compiler.CompileCELExpression(condition, validationVars, environment.NewExpressions).Error).To(BeNil(),
			"validation %q should compile", validation.Expression)

		message := stringExpression{expression: validation.MessageExpression}
		Expect(compiler.CompileCELExpression(message, messageVars, environment.NewExpressions).Error).To(BeNil(),
			"message expression %q should compile", validation.MessageExpression)

		validations = append(validations, condition)
		messages = append(messages, message)
		staticMessages = append(staticMessages, validation.Message)
	}

	return compiledPolicy{
		matchConditions: matchCompiler.CompileCondition(matchConditions, validationVars, environment.NewExpressions),
		validations:     compiler.CompileCondition(validations, validationVars, environment.NewExpressions),
		messages:        compiler.CompileCondition(messages, messageVars, environment.NewExpressions),
		staticMessages:  staticMessages,
	}
}

// minimalSupportedKubernetesVersion reads the lowest Kubernetes version listed in
// candi/version_map.yml, which is the oldest cluster a Deckhouse release from this branch runs on.
func minimalSupportedKubernetesVersion() *version.Version {
	raw, err := os.ReadFile(filepath.Join(repositoryRoot(), "candi", "version_map.yml"))
	Expect(err).ToNot(HaveOccurred())

	var versionMap struct {
		K8s map[string]json.RawMessage `json:"k8s"`
	}
	Expect(yaml.Unmarshal(raw, &versionMap)).To(Succeed())
	Expect(versionMap.K8s).ToNot(BeEmpty())

	var minimal *version.Version
	for supported := range versionMap.K8s {
		parsed, err := version.ParseGeneric(supported)
		Expect(err).ToNot(HaveOccurred(), "kubernetes version %q should parse", supported)

		if minimal == nil || parsed.LessThan(minimal) {
			minimal = parsed
		}
	}

	return minimal
}

// repositoryRoot walks up from the package directory to the checkout root.
func repositoryRoot() string {
	directory, err := os.Getwd()
	Expect(err).ToNot(HaveOccurred())

	for {
		if _, err := os.Stat(filepath.Join(directory, "go.mod")); err == nil {
			return directory
		}

		parent := filepath.Dir(directory)
		Expect(parent).ToNot(Equal(directory), "the repository root should be reachable from %s", directory)
		directory = parent
	}
}

type dexAdmissionInput struct {
	resource  string
	kind      string
	operation admission.Operation
	username  string
	groups    []string
	// canGrant hands the subject the allow-access-to-kubernetes subresource on the resource it
	// writes, in the namespace it writes to.
	canGrant bool
	// grantedResource and grantedNamespace narrow that permission, so that a grant issued for one
	// kind or one namespace can be shown not to carry over to another.
	grantedResource  string
	grantedNamespace string
	annotations      map[string]string
	oldAnnotations   map[string]string
}

const (
	admissionNamespace = "attacker-ns"
	admissionName      = "app"
)

// validate reports whether the policy admits the request. Match conditions are evaluated first, the
// way kube-apiserver does it: a request they do not select never reaches the validations at all, so
// the policy leaves it alone.
func (p compiledPolicy) validate(input dexAdmissionInput) (bool, error) {
	gvk := schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1", Kind: input.kind}
	gvr := schema.GroupVersionResource{Group: "deckhouse.io", Version: "v1", Resource: input.resource}

	// The old object has to stay a nil interface on create: a typed nil pointer is treated as
	// present by the admission machinery.
	var oldObject runtime.Object
	if input.operation == admission.Update {
		oldObject = dexObject(gvk, admissionNamespace, admissionName, input.oldAnnotations)
	}

	groups := input.groups
	if groups == nil {
		groups = defaultGroups(input.username)
	}

	attributes := admission.NewAttributesRecord(
		dexObject(gvk, admissionNamespace, admissionName, input.annotations), oldObject,
		gvk, admissionNamespace, admissionName, gvr, "", input.operation, nil, false,
		&user.DefaultInfo{Name: input.username, Groups: groups},
	)
	versionedAttributes, err := admission.NewVersionedAttributes(attributes, gvk, nil)
	if err != nil {
		return false, err
	}

	request := admissioncel.CreateAdmissionRequest(
		attributes, metav1.GroupVersionResource(gvr), metav1.GroupVersionKind(gvk),
	)
	bindings := admissioncel.OptionalVariableBindings{Authorizer: allowAccessAuthorizer(input)}

	selected, err := p.evaluate(p.matchConditions, versionedAttributes, request, bindings)
	if err != nil || !selected {
		return true, err
	}

	return p.evaluate(p.validations, versionedAttributes, request, bindings)
}

// requiredAccessInput is a write of a DexAuthenticator in admissionNamespace.
type requiredAccessInput struct {
	// operation is admission.Create when empty.
	operation admission.Operation
	// username is namespaceEditor when empty.
	username string
	// namespaceLabels are the labels of admissionNamespace.
	namespaceLabels map[string]string
	// requiredAccess and oldRequiredAccess are spec.requiredAccess of the object and of the old
	// object; nil leaves it out.
	requiredAccess    map[string]interface{}
	oldRequiredAccess map[string]interface{}
	// deleting sets metadata.deletionTimestamp on both objects.
	deleting bool
	// creatable lists the namespaces the requester may create a DexAuthenticator in.
	creatable []string
}

type requiredAccessDecision struct {
	allowed bool
	// message is the message kube-apiserver returns for the first validation that fails.
	message string
	// asked lists the namespaces the authorizer was asked about, in order.
	asked []string
}

// decideRequiredAccess evaluates the policy the way kube-apiserver does
// (k8s.io/apiserver/pkg/admission/plugin/policy/validating/validator.go): match conditions, then
// the validations with the authorizer and the namespace object, then the message expressions in
// a fresh activation without the authorizer and with the budget the validations left. The first
// failing validation decides the message, as the dispatcher reports only the first denial.
func (p compiledPolicy) decideRequiredAccess(input requiredAccessInput) (requiredAccessDecision, error) {
	gvk := schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1", Kind: "DexAuthenticator"}
	gvr := schema.GroupVersionResource{Group: "deckhouse.io", Version: "v1", Resource: "dexauthenticators"}

	operation := input.operation
	if operation == "" {
		operation = admission.Create
	}
	username := input.username
	if username == "" {
		username = namespaceEditor
	}

	object := requiredAccessObject(gvk, input.requiredAccess, input.deleting)
	// The old object has to stay a nil interface on create: a typed nil pointer is treated as present.
	var oldObject runtime.Object
	if operation == admission.Update {
		oldObject = requiredAccessObject(gvk, input.oldRequiredAccess, input.deleting)
	}

	attributes := admission.NewAttributesRecord(
		object, oldObject, gvk, admissionNamespace, admissionName, gvr, "", operation, nil, false,
		&user.DefaultInfo{Name: username, Groups: defaultGroups(username)},
	)
	versionedAttributes, err := admission.NewVersionedAttributes(attributes, gvk, nil)
	if err != nil {
		return requiredAccessDecision{}, err
	}
	request := admissioncel.CreateAdmissionRequest(attributes, metav1.GroupVersionResource(gvr), metav1.GroupVersionKind(gvk))
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: admissionNamespace, Labels: input.namespaceLabels}}

	authz := &creatableNamespacesAuthorizer{creatable: input.creatable}
	bindings := admissioncel.OptionalVariableBindings{Authorizer: authz}

	matched, _, err := p.matchConditions.ForInput(
		context.Background(), versionedAttributes, request, bindings, namespace, celconfig.RuntimeCELCostBudgetMatchConditions,
	)
	if err != nil {
		return requiredAccessDecision{}, err
	}
	for _, result := range matched {
		if result.Error != nil {
			return requiredAccessDecision{}, result.Error
		}
		if result.EvalResult != celtypes.True {
			return requiredAccessDecision{allowed: true, asked: authz.asked}, nil
		}
	}

	results, remainingBudget, err := p.validations.ForInput(
		context.Background(), versionedAttributes, request, bindings, namespace, celconfig.RuntimeCELCostBudget,
	)
	if err != nil {
		return requiredAccessDecision{}, err
	}
	failed := -1
	for i, result := range results {
		if result.Error != nil {
			return requiredAccessDecision{}, result.Error
		}
		if result.EvalResult != celtypes.True && failed < 0 {
			failed = i
		}
	}
	decision := requiredAccessDecision{allowed: failed < 0, asked: authz.asked}

	// A message expression that runs out of budget turns every validation into an error, whether
	// it failed or not, so the messages are evaluated on every request.
	messages, _, err := p.messages.ForInput(
		context.Background(), versionedAttributes, request, admissioncel.OptionalVariableBindings{}, namespace, remainingBudget,
	)
	if err != nil {
		return requiredAccessDecision{}, err
	}
	if decision.allowed {
		return decision, nil
	}

	if result := messages[failed]; result.Error == nil && result.EvalResult != nil {
		if message, ok := result.EvalResult.Value().(string); ok {
			decision.message = strings.TrimSpace(message)
		}
	}
	if strings.ContainsAny(decision.message, "\n") {
		decision.message = ""
	}
	if decision.message == "" {
		decision.message = strings.TrimSpace(p.staticMessages[failed])
	}

	return decision, nil
}

func requiredAccessObject(gvk schema.GroupVersionKind, requiredAccess map[string]interface{}, deleting bool) *unstructured.Unstructured {
	object := &unstructured.Unstructured{}
	object.SetGroupVersionKind(gvk)
	object.SetNamespace(admissionNamespace)
	object.SetName(admissionName)
	if deleting {
		deletedAt := metav1.Now()
		object.SetDeletionTimestamp(&deletedAt)
	}
	spec := map[string]interface{}{"applicationDomain": "app.example.com"}
	if requiredAccess != nil {
		spec["requiredAccess"] = requiredAccess
	}
	object.Object["spec"] = spec

	return object
}

// creatableNamespacesAuthorizer mimics RBAC for a subject that may create DexAuthenticators in the
// listed namespaces and holds nothing else, and records every namespace it is asked about.
type creatableNamespacesAuthorizer struct {
	creatable []string
	asked     []string
}

func (a *creatableNamespacesAuthorizer) Authorize(_ context.Context, attributes authorizer.Attributes) (authorizer.Decision, string, error) {
	a.asked = append(a.asked, attributes.GetNamespace())

	allowed := attributes.GetAPIGroup() == "deckhouse.io" &&
		attributes.GetResource() == "dexauthenticators" &&
		attributes.GetSubresource() == "" &&
		attributes.GetVerb() == "create" &&
		slices.Contains(a.creatable, attributes.GetNamespace())
	if allowed {
		return authorizer.DecisionAllow, "", nil
	}

	return authorizer.DecisionNoOpinion, "", nil
}

func toInterfaces(values []string) []interface{} {
	result := make([]interface{}, 0, len(values))
	for _, value := range values {
		result = append(result, value)
	}

	return result
}

// dexProviderAdmitted reports whether the policy admits the creation (create) or an update of an OIDC
// DexProvider by the user, with oldTokenExchange and newTokenExchange as spec.tokenExchange; nil leaves it out.
func dexProviderAdmitted(p compiledPolicy, username string, create bool, oldTokenExchange, newTokenExchange map[string]interface{}) (bool, error) {
	gvk := schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1", Kind: "DexProvider"}
	gvr := schema.GroupVersionResource{Group: "deckhouse.io", Version: "v1", Resource: "dexproviders"}
	provider := func(tokenExchange map[string]interface{}) *unstructured.Unstructured {
		object := &unstructured.Unstructured{}
		object.SetGroupVersionKind(gvk)
		object.SetName("corp")
		spec := map[string]interface{}{"type": "OIDC", "displayName": "Corp", "oidc": map[string]interface{}{"issuer": "https://idp.example.com"}}
		if tokenExchange != nil {
			spec["tokenExchange"] = tokenExchange
		}
		object.Object["spec"] = spec
		return object
	}

	// The old object has to stay a nil interface on create: a typed nil pointer is treated as present.
	operation, oldObject := admission.Create, runtime.Object(nil)
	if !create {
		operation, oldObject = admission.Update, provider(oldTokenExchange)
	}
	attributes := admission.NewAttributesRecord(provider(newTokenExchange), oldObject, gvk, "", "corp", gvr, "", operation, nil, false,
		&user.DefaultInfo{Name: username, Groups: defaultGroups(username)})
	versionedAttributes, err := admission.NewVersionedAttributes(attributes, gvk, nil)
	if err != nil {
		return false, err
	}
	request := admissioncel.CreateAdmissionRequest(attributes, metav1.GroupVersionResource(gvr), metav1.GroupVersionKind(gvk))

	selected, err := p.evaluate(p.matchConditions, versionedAttributes, request, admissioncel.OptionalVariableBindings{})
	if err != nil || !selected {
		return true, err
	}
	return p.evaluate(p.validations, versionedAttributes, request, admissioncel.OptionalVariableBindings{})
}

// dexProviderSpecAdmitted reports whether the policy admits the creation of a DexProvider with spec
// by an administrator.
func dexProviderSpecAdmitted(p compiledPolicy, spec map[string]interface{}) (bool, error) {
	gvk := schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1", Kind: "DexProvider"}
	gvr := schema.GroupVersionResource{Group: "deckhouse.io", Version: "v1", Resource: "dexproviders"}
	object := &unstructured.Unstructured{}
	object.SetGroupVersionKind(gvk)
	object.SetName("corp")
	object.Object["spec"] = spec

	attributes := admission.NewAttributesRecord(object, nil, gvk, "", "corp", gvr, "", admission.Create, nil, false,
		&user.DefaultInfo{Name: "admin@example.com", Groups: defaultGroups("admin@example.com")})
	versionedAttributes, err := admission.NewVersionedAttributes(attributes, gvk, nil)
	if err != nil {
		return false, err
	}
	request := admissioncel.CreateAdmissionRequest(attributes, metav1.GroupVersionResource(gvr), metav1.GroupVersionKind(gvk))

	selected, err := p.evaluate(p.matchConditions, versionedAttributes, request, admissioncel.OptionalVariableBindings{})
	if err != nil || !selected {
		return true, err
	}
	return p.evaluate(p.validations, versionedAttributes, request, admissioncel.OptionalVariableBindings{})
}

// tokenExchangeProviderAdmitted reports whether the policy admits the creation of a
// TokenExchangeProvider with the identity mapping by the user.
func tokenExchangeProviderAdmitted(p compiledPolicy, username string, identity map[string]interface{}) (bool, error) {
	gvk := schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha1", Kind: "TokenExchangeProvider"}
	gvr := schema.GroupVersionResource{Group: "deckhouse.io", Version: "v1alpha1", Resource: "tokenexchangeproviders"}
	object := &unstructured.Unstructured{}
	object.SetGroupVersionKind(gvk)
	object.SetName("provider")
	object.Object["spec"] = map[string]interface{}{"issuer": "https://issuer.example.com", "identity": identity}

	attributes := admission.NewAttributesRecord(object, nil, gvk, "", "provider", gvr, "", admission.Create, nil, false,
		&user.DefaultInfo{Name: username, Groups: defaultGroups(username)})
	versionedAttributes, err := admission.NewVersionedAttributes(attributes, gvk, nil)
	if err != nil {
		return false, err
	}
	request := admissioncel.CreateAdmissionRequest(attributes, metav1.GroupVersionResource(gvr), metav1.GroupVersionKind(gvk))
	return p.evaluate(p.validations, versionedAttributes, request, admissioncel.OptionalVariableBindings{})
}

// tokenExchangeProviderUpdateAdmitted reports whether the policy admits an update of a
// TokenExchangeProvider from oldSpec to newSpec by the user; the update also adds a finalizer.
func tokenExchangeProviderUpdateAdmitted(p compiledPolicy, username string, oldSpec, newSpec map[string]interface{}) (bool, error) {
	gvk := schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha1", Kind: "TokenExchangeProvider"}
	gvr := schema.GroupVersionResource{Group: "deckhouse.io", Version: "v1alpha1", Resource: "tokenexchangeproviders"}
	oldObject := &unstructured.Unstructured{}
	oldObject.SetGroupVersionKind(gvk)
	oldObject.SetName("provider")
	oldObject.Object["spec"] = oldSpec
	object := oldObject.DeepCopy()
	object.Object["spec"] = newSpec
	object.SetFinalizers([]string{"user-authn.deckhouse.io/token-exchange-provider"})

	attributes := admission.NewAttributesRecord(object, oldObject, gvk, "", "provider", gvr, "", admission.Update, nil, false,
		&user.DefaultInfo{Name: username, Groups: defaultGroups(username)})
	versionedAttributes, err := admission.NewVersionedAttributes(attributes, gvk, nil)
	if err != nil {
		return false, err
	}
	request := admissioncel.CreateAdmissionRequest(attributes, metav1.GroupVersionResource(gvr), metav1.GroupVersionKind(gvk))
	return p.evaluate(p.validations, versionedAttributes, request, admissioncel.OptionalVariableBindings{})
}

// tokenExchangeProviderDeleteAdmitted reports whether the policy admits the deletion of a
// TokenExchangeProvider with the spec by the user, match conditions first.
func tokenExchangeProviderDeleteAdmitted(p compiledPolicy, username string, spec map[string]interface{}) (bool, error) {
	gvk := schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha1", Kind: "TokenExchangeProvider"}
	gvr := schema.GroupVersionResource{Group: "deckhouse.io", Version: "v1alpha1", Resource: "tokenexchangeproviders"}
	oldObject := &unstructured.Unstructured{}
	oldObject.SetGroupVersionKind(gvk)
	oldObject.SetName("provider")
	oldObject.Object["spec"] = spec

	attributes := admission.NewAttributesRecord(nil, oldObject, gvk, "", "provider", gvr, "", admission.Delete, nil, false,
		&user.DefaultInfo{Name: username, Groups: defaultGroups(username)})
	versionedAttributes, err := admission.NewVersionedAttributes(attributes, gvk, nil)
	if err != nil {
		return false, err
	}
	request := admissioncel.CreateAdmissionRequest(attributes, metav1.GroupVersionResource(gvr), metav1.GroupVersionKind(gvk))
	selected, err := p.evaluate(p.matchConditions, versionedAttributes, request, admissioncel.OptionalVariableBindings{})
	if err != nil || !selected {
		return true, err
	}
	return p.evaluate(p.validations, versionedAttributes, request, admissioncel.OptionalVariableBindings{})
}

// defaultGroups returns the groups kube-apiserver attaches to the subject. Service accounts get
// them for free, and the policy's exclusions are written against them, so a test that left them out
// would exercise a subject the cluster never produces.
func defaultGroups(username string) []string {
	groups := []string{"system:authenticated"}

	namespaced := strings.TrimPrefix(username, "system:serviceaccount:")
	if namespaced == username {
		return groups
	}

	namespace, _, found := strings.Cut(namespaced, ":")
	if !found {
		return groups
	}

	return append(groups, "system:serviceaccounts", "system:serviceaccounts:"+namespace)
}

// evaluate reports whether every expression of the evaluator holds for the request.
func (p compiledPolicy) evaluate(
	evaluator admissioncel.ConditionEvaluator,
	attributes *admission.VersionedAttributes,
	request *admissionv1.AdmissionRequest,
	bindings admissioncel.OptionalVariableBindings,
) (bool, error) {
	results, _, err := evaluator.ForInput(
		context.Background(), attributes, request, bindings, nil, celconfig.RuntimeCELCostBudget,
	)
	if err != nil {
		return false, err
	}

	for _, result := range results {
		if result.Error != nil {
			return false, result.Error
		}
		if result.EvalResult != celtypes.True {
			return false, nil
		}
	}

	return true, nil
}

func dexObject(gvk schema.GroupVersionKind, namespace, name string, annotations map[string]string) *unstructured.Unstructured {
	object := &unstructured.Unstructured{}
	object.SetGroupVersionKind(gvk)
	object.SetNamespace(namespace)
	object.SetName(name)
	object.SetAnnotations(annotations)
	object.Object["spec"] = map[string]interface{}{
		"redirectURIs": []interface{}{"https://app.example.com/callback"},
	}

	return object
}

// allowAccessAuthorizer mimics RBAC for a subject that holds the allow-access-to-kubernetes
// subresource on one resource in one namespace, and holds nothing else. Both are narrowed on
// purpose: a grant on DexClients must not carry over to DexAuthenticators, and a grant in one
// namespace must not carry over to another.
func allowAccessAuthorizer(input dexAdmissionInput) authorizer.Authorizer {
	grantedResource := input.grantedResource
	if grantedResource == "" {
		grantedResource = input.resource
	}
	grantedNamespace := input.grantedNamespace
	if grantedNamespace == "" {
		grantedNamespace = admissionNamespace
	}

	return authorizerFunc(func(attributes authorizer.Attributes) bool {
		return input.canGrant &&
			attributes.GetAPIGroup() == "deckhouse.io" &&
			attributes.GetResource() == grantedResource &&
			attributes.GetSubresource() == allowAccessSubresource &&
			attributes.GetNamespace() == grantedNamespace &&
			attributes.GetVerb() == "create"
	})
}

type authorizerFunc func(authorizer.Attributes) bool

func (f authorizerFunc) Authorize(_ context.Context, attributes authorizer.Attributes) (authorizer.Decision, string, error) {
	if f(attributes) {
		return authorizer.DecisionAllow, "", nil
	}

	return authorizer.DecisionNoOpinion, "", nil
}

type namedExpression struct {
	name       string
	expression string
}

func (e namedExpression) GetName() string       { return e.name }
func (e namedExpression) GetExpression() string { return e.expression }
func (e namedExpression) ReturnTypes() []*celgo.Type {
	return []*celgo.Type{celgo.AnyType, celgo.DynType}
}

type boolExpression struct {
	expression string
}

func (e boolExpression) GetExpression() string      { return e.expression }
func (e boolExpression) ReturnTypes() []*celgo.Type { return []*celgo.Type{celgo.BoolType} }

type stringExpression struct {
	expression string
}

func (e stringExpression) GetExpression() string      { return e.expression }
func (e stringExpression) ReturnTypes() []*celgo.Type { return []*celgo.Type{celgo.StringType} }
