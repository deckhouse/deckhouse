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
	"strings"
	"testing"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	. "github.com/deckhouse/deckhouse/testing/helm"
)

// This test covers the d8peer-prefix.deckhouse.io ValidatingAdmissionPolicy. The
// peering module names its TokenExchangeProviders `d8peer-<peer>` and its RBAC
// objects `d8peer:<peer>:cap:<capability>`, so the policy guards both spellings.

const peeringController = "system:serviceaccount:d8-peering:controller"

func TestPeeringPrefixPolicy(t *testing.T) {
	policy := loadPrefixPolicy(t, "templates/validation.yaml", "d8peer:")

	tests := []struct {
		name    string
		request object
		// oldObject is nil for CREATE, object is nil for DELETE.
		oldObject any
		object    any
		want      policyDecision
		// detail is the matchCondition that skipped the policy, or a substring of
		// the denial message.
		detail string
	}{
		// -- match conditions -------------------------------------------------
		{
			name:      "a d8-system service account may change peering objects",
			request:   applicationRequest("UPDATE", "ClusterRole", "clusterroles", "system:serviceaccount:d8-system:deckhouse", "system:serviceaccounts:d8-system"),
			oldObject: peeringObject("ClusterRole", "d8peer:alpha:cap:read:cluster", ""),
			object:    peeringObject("ClusterRole", "d8peer:alpha:cap:read:cluster", ""),
			want:      skipped,
			detail:    "exclude-groups",
		},
		{
			name:    "dhctl may change peering objects",
			request: applicationRequest("CREATE", "TokenExchangeProvider", "tokenexchangeproviders", "dhctl"),
			object:  peeringObject("TokenExchangeProvider", "d8peer-alpha", ""),
			want:    skipped,
			detail:  "exclude-users",
		},
		{
			name:    "the peering controller may create a token exchange provider",
			request: applicationRequest("CREATE", "TokenExchangeProvider", "tokenexchangeproviders", peeringController),
			object:  peeringObject("TokenExchangeProvider", "d8peer-alpha", ""),
			want:    skipped,
			detail:  "exclude-d8-namespaces",
		},
		{
			name:      "the peering controller may delete a project role binding",
			request:   applicationRequest("DELETE", "RoleBinding", "rolebindings", peeringController),
			oldObject: peeringObject("RoleBinding", "d8peer:alpha:cap:read:project", "project-a"),
			want:      skipped,
			detail:    "exclude-d8-namespaces",
		},

		// -- validations ------------------------------------------------------
		{
			name:    "a regular user may not create a token exchange provider with the prefix",
			request: applicationRequest("CREATE", "TokenExchangeProvider", "tokenexchangeproviders", "victor"),
			object:  peeringObject("TokenExchangeProvider", "d8peer-alpha", ""),
			want:    denied,
			detail:  "peering module prefix",
		},
		{
			name:      "a regular user may not widen a peer cluster role",
			request:   applicationRequest("UPDATE", "ClusterRole", "clusterroles", "victor"),
			oldObject: peeringObject("ClusterRole", "d8peer:alpha:cap:read:cluster", ""),
			object:    peeringObject("ClusterRole", "d8peer:alpha:cap:read:cluster", ""),
			want:      denied,
			detail:    "peering module prefix",
		},
		{
			name:    "a regular user may not pre-create a peer cluster role binding",
			request: applicationRequest("CREATE", "ClusterRoleBinding", "clusterrolebindings", "victor"),
			object:  peeringObject("ClusterRoleBinding", "d8peer:alpha:cap:read:cluster", ""),
			want:    denied,
			detail:  "peering module prefix",
		},
		{
			name:      "a project service account may not delete a peer role in its project",
			request:   applicationRequest("DELETE", "Role", "roles", "system:serviceaccount:project-a:deployer", "system:serviceaccounts:project-a"),
			oldObject: peeringObject("Role", "d8peer:alpha:cap:read:project", "project-a"),
			want:      denied,
			detail:    "peering module prefix",
		},
		{
			name:      "a service account of a d8peer- namespace gets no exemption",
			request:   applicationRequest("DELETE", "TokenExchangeProvider", "tokenexchangeproviders", "system:serviceaccount:d8peer-alpha:agent", "system:serviceaccounts:d8peer-alpha"),
			oldObject: peeringObject("TokenExchangeProvider", "d8peer-alpha", ""),
			want:      denied,
			detail:    "peering module prefix",
		},
		{
			name:      "pods under the prefix get no deletion exemption",
			request:   applicationRequest("DELETE", "Pod", "pods", "victor"),
			oldObject: peeringObject("Pod", "d8peer-alpha", "project-a"),
			want:      denied,
			detail:    "peering module prefix",
		},

		// -- names outside the prefix -----------------------------------------
		{
			name:      "the d8:peering: names of earlier releases are not guarded",
			request:   applicationRequest("DELETE", "ClusterRole", "clusterroles", "victor"),
			oldObject: peeringObject("ClusterRole", "d8:peering:peer:alpha:cap:read:cluster", ""),
			want:      allowed,
		},
		{
			name:      "the d8pr- names of earlier releases are not guarded",
			request:   applicationRequest("DELETE", "TokenExchangeProvider", "tokenexchangeproviders", "victor"),
			oldObject: peeringObject("TokenExchangeProvider", "d8pr-alpha", ""),
			want:      allowed,
		},
		{
			name:    "a name that only starts with the prefix letters is not guarded",
			request: applicationRequest("CREATE", "ConfigMap", "configmaps", "victor"),
			object:  peeringObject("ConfigMap", "d8peering-notes", "project-a"),
			want:    allowed,
		},
	}

	skippedBy := make(map[string]bool)
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, detail := policy.evaluate(t, test.request, test.oldObject, test.object)
			if got != test.want {
				t.Fatalf("decision = %s (%s), want %s", got, detail, test.want)
			}
			if test.detail != "" && !strings.Contains(detail, test.detail) {
				t.Errorf("detail = %q, want it to contain %q", detail, test.detail)
			}
			if got == skipped {
				skippedBy[detail] = true
			}
		})
	}

	for _, condition := range policy.matchConditions {
		if !skippedBy[condition.name] {
			t.Errorf("no test case is exempted by the %s match condition", condition.name)
		}
	}
}

func peeringObject(kind, name, namespace string) object {
	metadata := object{"name": name, "labels": object{"peering.deckhouse.io/peer": "alpha"}}
	if namespace != "" {
		metadata["namespace"] = namespace
	}
	return object{"kind": kind, "metadata": metadata}
}

var _ = Describe("Module :: deckhouse :: peering prefix policy ::", func() {
	const policyName = "d8peer-prefix.deckhouse.io"

	f := SetupHelmConfig(`{deckhouse: {internal: {currentReleaseImageName: test }}}`)

	BeforeEach(func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("deckhouse", moduleValuesForMasterNode)
		f.HelmRender(WithAPIVersions(validatingAdmissionPolicyAPI, validatingAdmissionPolicyBindingAPI))
		Expect(f.RenderError).ShouldNot(HaveOccurred())
	})

	It("renders the policy and binds it to deny and audit every object", func() {
		Expect(f.KubernetesGlobalResource("ValidatingAdmissionPolicy", policyName).Exists()).To(BeTrue())

		binding := f.KubernetesGlobalResource("ValidatingAdmissionPolicyBinding", policyName)
		Expect(binding.Exists()).To(BeTrue())
		Expect(binding.Field("spec.policyName").String()).To(Equal(policyName))
		Expect(binding.Field("spec.validationActions").String()).To(MatchJSON(`["Deny","Audit"]`))
		Expect(binding.Field("spec.matchResources").Exists()).To(BeFalse(),
			"a selector on the binding would leave some objects under the prefix unguarded")
	})
})
