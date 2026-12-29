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
	"fmt"
	"strings"
	"testing"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	. "github.com/deckhouse/deckhouse/testing/helm"
)

// This test covers the system-ns.deckhouse.io ValidatingAdmissionPolicy:
//   - CREATE of `d8-*` and `kube-*` namespaces is restricted to Deckhouse, dhctl,
//     system:sudouser, and (for `kube-*` only) system:apiserver so that the API
//     server's system_namespaces_controller can recreate missing Kubernetes system
//     namespaces such as `kube-node-lease`.
//   - DELETE of core Kubernetes system namespaces (`default`, `kube-system`,
//     `kube-public`, `kube-node-lease`) is denied unconditionally, closing the gap
//     where NamespaceLifecycle does not include `kube-node-lease` in immortalNamespaces.

func TestSystemNamespacesPolicy(t *testing.T) {
	policy := loadPolicy(t, "templates/validation.yaml", "system-namespaces")

	namespaceReq := func(operation, username string, groups ...string) object {
		groupList := make([]any, 0, len(groups)+1)
		groupList = append(groupList, "system:authenticated")
		for _, g := range groups {
			groupList = append(groupList, g)
		}
		return object{
			"operation": operation,
			"kind":      object{"group": "", "version": "v1", "kind": "Namespace"},
			"resource":  object{"group": "", "version": "v1", "resource": "namespaces"},
			"userInfo":  object{"username": username, "groups": groupList},
		}
	}

	namespaceObj := func(name string) object {
		return object{
			"apiVersion": "v1",
			"kind":       "Namespace",
			"metadata":   object{"name": name},
		}
	}

	tests := []struct {
		name      string
		request   object
		oldObject any
		object    any
		want      policyDecision
		detail    string
	}{
		// -- CREATE: allowed writers ------------------------------------------
		{
			name:    "kube-apiserver may recreate kube-node-lease",
			request: namespaceReq("CREATE", "system:apiserver", "system:masters"),
			object:  namespaceObj("kube-node-lease"),
			want:    allowed,
		},
		{
			name:    "kube-apiserver may recreate kube-public",
			request: namespaceReq("CREATE", "system:apiserver", "system:masters"),
			object:  namespaceObj("kube-public"),
			want:    allowed,
		},
		{
			name:    "kube-apiserver may create any kube-* system namespace",
			request: namespaceReq("CREATE", "system:apiserver", "system:masters"),
			object:  namespaceObj("kube-system"),
			want:    allowed,
		},
		{
			name:    "deckhouse may create d8-* namespaces",
			request: namespaceReq("CREATE", "system:serviceaccount:d8-system:deckhouse", "system:serviceaccounts:d8-system"),
			object:  namespaceObj("d8-monitoring"),
			want:    allowed,
		},
		{
			name:    "deckhouse may create kube-* namespaces",
			request: namespaceReq("CREATE", "system:serviceaccount:d8-system:deckhouse", "system:serviceaccounts:d8-system"),
			object:  namespaceObj("kube-node-lease"),
			want:    allowed,
		},
		{
			name:    "dhctl may create d8-* namespaces",
			request: namespaceReq("CREATE", "dhctl"),
			object:  namespaceObj("d8-system"),
			want:    allowed,
		},
		{
			name:    "dhctl may create kube-* namespaces",
			request: namespaceReq("CREATE", "dhctl"),
			object:  namespaceObj("kube-node-lease"),
			want:    allowed,
		},
		{
			name:    "system:sudouser may create d8-* namespaces",
			request: namespaceReq("CREATE", "system:sudouser"),
			object:  namespaceObj("d8-custom"),
			want:    allowed,
		},
		{
			name:    "system:sudouser may create kube-* namespaces",
			request: namespaceReq("CREATE", "system:sudouser"),
			object:  namespaceObj("kube-node-lease"),
			want:    allowed,
		},

		// -- CREATE: denied ---------------------------------------------------
		{
			name:    "kube-apiserver may not create d8-* namespaces",
			request: namespaceReq("CREATE", "system:apiserver", "system:masters"),
			object:  namespaceObj("d8-system"),
			want:    denied,
			detail:  "Creation of system namespaces is forbidden",
		},
		{
			name:    "a cluster-admin user may not create kube-node-lease",
			request: namespaceReq("CREATE", "kubernetes-admin", "system:masters"),
			object:  namespaceObj("kube-node-lease"),
			want:    denied,
			detail:  "Creation of system namespaces is forbidden",
		},
		{
			name:    "a regular user may not create d8-* namespaces",
			request: namespaceReq("CREATE", "victor"),
			object:  namespaceObj("d8-custom"),
			want:    denied,
			detail:  "Creation of system namespaces is forbidden",
		},
		{
			name:    "a regular user may not create kube-* namespaces",
			request: namespaceReq("CREATE", "victor"),
			object:  namespaceObj("kube-custom"),
			want:    denied,
			detail:  "Creation of system namespaces is forbidden",
		},
		{
			name:    "another d8-system service account may not create system namespaces",
			request: namespaceReq("CREATE", "system:serviceaccount:d8-system:deckhouse-2", "system:serviceaccounts:d8-system"),
			object:  namespaceObj("d8-custom"),
			want:    denied,
			detail:  "Creation of system namespaces is forbidden",
		},

		// -- CREATE: non-system namespaces skipped ----------------------------
		{
			name:    "creating a regular namespace is skipped",
			request: namespaceReq("CREATE", "victor"),
			object:  namespaceObj("my-app"),
			want:    skipped,
			detail:  "system-namespaces",
		},
		{
			name:    "creating default is skipped",
			request: namespaceReq("CREATE", "system:apiserver", "system:masters"),
			object:  namespaceObj("default"),
			want:    skipped,
			detail:  "system-namespaces",
		},
		{
			name:    "creating a namespace without metadata.name does not error",
			request: namespaceReq("CREATE", "victor"),
			object:  object{"apiVersion": "v1", "kind": "Namespace", "metadata": object{"generateName": "app-"}},
			want:    skipped,
			detail:  "system-namespaces",
		},

		// -- DELETE: non-protected namespaces skipped -------------------------
		{
			name:      "deleting a regular namespace is skipped",
			request:   namespaceReq("DELETE", "victor"),
			oldObject: namespaceObj("my-app"),
			want:      skipped,
			detail:    "system-namespaces",
		},
		{
			name:      "deleting a module d8-* namespace is not blocked by system-ns",
			request:   namespaceReq("DELETE", "system:serviceaccount:d8-system:deckhouse", "system:serviceaccounts:d8-system"),
			oldObject: namespaceObj("d8-monitoring"),
			want:      skipped,
			detail:    "system-namespaces",
		},
		{
			name:      "deleting a non-core kube-* namespace is not blocked by system-ns",
			request:   namespaceReq("DELETE", "victor"),
			oldObject: namespaceObj("kube-flannel"),
			want:      skipped,
			detail:    "system-namespaces",
		},
	}

	// Core Kubernetes system namespaces may not be deleted by anyone.
	for _, ns := range []string{"default", "kube-system", "kube-public", "kube-node-lease"} {
		for _, actor := range []struct {
			label    string
			username string
			groups   []string
		}{
			{"a regular user", "victor", nil},
			{"a cluster-admin", "kubernetes-admin", []string{"system:masters"}},
			{"system:sudouser", "system:sudouser", nil},
			{"kube-apiserver", "system:apiserver", []string{"system:masters"}},
			{"dhctl", "dhctl", nil},
			{"deckhouse", "system:serviceaccount:d8-system:deckhouse", []string{"system:serviceaccounts:d8-system"}},
		} {
			tests = append(tests, struct {
				name      string
				request   object
				oldObject any
				object    any
				want      policyDecision
				detail    string
			}{
				name:      fmt.Sprintf("%s may not delete %s", actor.label, ns),
				request:   namespaceReq("DELETE", actor.username, actor.groups...),
				oldObject: namespaceObj(ns),
				want:      denied,
				detail:    fmt.Sprintf("Deletion of system namespace `%s` is forbidden", ns),
			})
		}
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

var _ = Describe("Module :: deckhouse :: system namespaces admission policy ::", func() {
	const policyName = "system-ns.deckhouse.io"

	f := SetupHelmConfig(`{deckhouse: {internal: {currentReleaseImageName: test }}}`)

	BeforeEach(func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("deckhouse", moduleValuesForMasterNode)
	})

	It("renders no policy when ValidatingAdmissionPolicy is unavailable", func() {
		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())

		Expect(f.KubernetesGlobalResource("ValidatingAdmissionPolicy", policyName).Exists()).To(BeFalse())
		Expect(f.KubernetesGlobalResource("ValidatingAdmissionPolicyBinding", policyName).Exists()).To(BeFalse())
	})

	Context("when ValidatingAdmissionPolicy is available", func() {
		BeforeEach(func() {
			f.HelmRender(WithAPIVersions(validatingAdmissionPolicyAPI, validatingAdmissionPolicyBindingAPI))
			Expect(f.RenderError).ShouldNot(HaveOccurred())
		})

		It("renders the policy and binds it to deny and audit unconditionally", func() {
			policy := f.KubernetesGlobalResource("ValidatingAdmissionPolicy", policyName)
			Expect(policy.Exists()).To(BeTrue())
			Expect(policy.Field("spec.failurePolicy").String()).To(Equal("Fail"))
			Expect(policy.Field("spec.matchConstraints.resourceRules").String()).To(MatchJSON(`[
				{"apiGroups":[""],"apiVersions":["*"],"operations":["CREATE","DELETE"],"resources":["namespaces"]}
			]`))

			binding := f.KubernetesGlobalResource("ValidatingAdmissionPolicyBinding", policyName)
			Expect(binding.Exists()).To(BeTrue())
			Expect(binding.Field("spec.policyName").String()).To(Equal(policyName))
			Expect(binding.Field("spec.validationActions").String()).To(MatchJSON(`["Deny","Audit"]`))
			Expect(binding.Field("spec.matchResources").Exists()).To(BeFalse(),
				"a selector on the binding would leave some namespaces unguarded")
		})

		It("compiles and evaluates in the base Kubernetes CEL environment", func() {
			policy := f.KubernetesGlobalResource("ValidatingAdmissionPolicy", policyName)

			verdictOf := func(operation, username string, oldObj, newObj map[string]any) verdict {
				req := map[string]any{
					"operation": operation,
					"userInfo":  map[string]any{"username": username, "groups": []any{"system:authenticated"}},
				}
				decision, _ := admissionPolicyVerdict(policy, req, oldObj, newObj)
				return decision
			}

			ns := func(name string) map[string]any {
				return map[string]any{"metadata": map[string]any{"name": name}}
			}

			Expect(verdictOf("CREATE", "system:apiserver", nil, ns("kube-node-lease"))).To(Equal(verdictAllowed))
			Expect(verdictOf("CREATE", "system:apiserver", nil, ns("d8-system"))).To(Equal(verdictDenied))
			Expect(verdictOf("CREATE", "system:sudouser", nil, ns("kube-node-lease"))).To(Equal(verdictAllowed))
			Expect(verdictOf("CREATE", "admin", nil, ns("kube-node-lease"))).To(Equal(verdictDenied))
			Expect(verdictOf("CREATE", "admin", nil, ns("my-app"))).To(Equal(verdictSkipped))

			Expect(verdictOf("DELETE", "admin", ns("kube-node-lease"), nil)).To(Equal(verdictDenied))
			Expect(verdictOf("DELETE", "system:sudouser", ns("kube-node-lease"), nil)).To(Equal(verdictDenied))
			Expect(verdictOf("DELETE", "system:serviceaccount:d8-system:deckhouse", ns("kube-node-lease"), nil)).To(Equal(verdictDenied))
			Expect(verdictOf("DELETE", "system:serviceaccount:d8-system:deckhouse", ns("d8-monitoring"), nil)).To(Equal(verdictSkipped))
			Expect(verdictOf("DELETE", "admin", ns("my-app"), nil)).To(Equal(verdictSkipped))
		})
	})
})
