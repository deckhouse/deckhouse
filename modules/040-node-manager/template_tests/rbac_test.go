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
	"encoding/json"
	"slices"

	. "github.com/onsi/ginkgo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/releaseutil"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	helmlib "github.com/deckhouse/deckhouse/testing/helm"
	"github.com/deckhouse/deckhouse/testing/library/object_store"
)

const (
	instanceClassDeleteWebhookName       = "instanceclass.validation.node-controller.deckhouse.io"
	autoscalerLegacyAggregatedRoleName   = "d8:node-manager:cluster-autoscaler:aggregated-role"
	autoscalerNamespacedAggregatedRole   = "d8:node-manager:cluster-autoscaler:aggregated-namespaced-role"
	autoscalerLegacyAggregationLabel     = "node-manager.deckhouse.io/aggregate-to-cluster-autoscaler"
	autoscalerNamespacedAggregationLabel = "node-manager.deckhouse.io/aggregate-to-cluster-autoscaler-namespaced"
)

var _ = Describe("TestRBAC_NodeControllerAndAutoscalerSplit", func() {
	f := setupInfraProviderTemplateTest()
	rendered := map[string]string{}

	BeforeEach(func() {
		f.ValuesSet("nodeManager.internal.capiControllerManagerEnabled", true)
		f.ValuesSet("nodeManager.internal.deployAutoscaler", true)
		f.ValuesSet("nodeManager.internal.deployAutoscalerMCM", false)
		f.HelmRender(helmlib.WithRenderOutput(rendered))
	})

	It("grants InfraProvider and core Secret access and scopes autoscaler engine rules", func() {
		t := GinkgoT()
		require.NoError(t, f.RenderError)

		nodeControllerRole := f.KubernetesGlobalResource("ClusterRole", "d8:node-manager:node-controller")
		require.True(t, nodeControllerRole.Exists())
		assert.ElementsMatch(t, []string{"get", "list", "watch"}, policyRuleVerbs(t, nodeControllerRole, "deckhouse.io", "infraproviders"))
		assert.ElementsMatch(t, []string{"patch"}, policyRuleVerbs(t, nodeControllerRole, "deckhouse.io", "infraproviders/status"))

		for _, namespace := range []string{"kube-system", nodeManagerNamespace} {
			role := f.KubernetesResource("Role", namespace, "d8:node-manager:node-controller:secrets-read")
			require.True(t, role.Exists(), "Role in %s", namespace)
			assert.ElementsMatch(t, []string{"get", "list", "watch"}, policyRuleVerbs(t, role, "", "secrets"))

			binding := f.KubernetesResource("RoleBinding", namespace, "d8:node-manager:node-controller:secrets-read")
			require.True(t, binding.Exists(), "RoleBinding in %s", namespace)
			assert.Equal(t, "d8:node-manager:node-controller:secrets-read", binding.Field("roleRef.name").String())
			assert.Equal(t, "node-controller", binding.Field("subjects.0.name").String())
			assert.Equal(t, nodeManagerNamespace, binding.Field("subjects.0.namespace").String())
		}

		systemSecretsRole := f.KubernetesResource("Role", "d8-system", "d8:node-manager:node-controller:secrets-read")
		require.True(t, systemSecretsRole.Exists())

		systemSecretsBinding := f.KubernetesResource("RoleBinding", "d8-system", "d8:node-manager:node-controller:secrets-read")
		require.True(t, systemSecretsBinding.Exists())
		assert.Equal(t, "node-controller", systemSecretsBinding.Field("subjects.0.name").String())
		assert.Equal(t, nodeManagerNamespace, systemSecretsBinding.Field("subjects.0.namespace").String())
		assert.Contains(t, policyRules(t, systemSecretsRole), rbacv1.PolicyRule{
			APIGroups: []string{""}, Resources: []string{"secrets"},
			ResourceNames: []string{"registry-bashible-config"}, Verbs: []string{"get", "list", "watch"},
		})
		assert.Contains(t, policyRules(t, systemSecretsRole), rbacv1.PolicyRule{
			APIGroups: []string{""}, Resources: []string{"secrets"},
			ResourceNames: []string{"deckhouse-registry"}, Verbs: []string{"get"},
		})

		capiRole := f.KubernetesGlobalResource("ClusterRole", "d8:node-manager:capi-controller-manager:aggregated-manager-role")
		require.True(t, capiRole.Exists())
		assert.Contains(t, aggregationLabelKeys(t, capiRole), "node-manager.deckhouse.io/aggregate-to-capi-controller-manager")

		legacyRole := f.KubernetesGlobalResource("ClusterRole", autoscalerLegacyAggregatedRoleName)
		require.True(t, legacyRole.Exists())
		assert.Contains(t, aggregationLabelKeys(t, legacyRole), autoscalerLegacyAggregationLabel)

		legacyBinding := f.KubernetesGlobalResource("ClusterRoleBinding", autoscalerLegacyAggregatedRoleName)
		require.True(t, legacyBinding.Exists())
		assert.Equal(t, autoscalerLegacyAggregatedRoleName, legacyBinding.Field("roleRef.name").String())

		namespacedRole := f.KubernetesGlobalResource("ClusterRole", autoscalerNamespacedAggregatedRole)
		require.True(t, namespacedRole.Exists())
		assert.Equal(t, []string{autoscalerNamespacedAggregationLabel}, aggregationLabelKeys(t, namespacedRole))

		namespacedBinding := f.KubernetesResource("RoleBinding", nodeManagerNamespace, autoscalerNamespacedAggregatedRole)
		require.True(t, namespacedBinding.Exists())
		assert.Equal(t, "ClusterRole", namespacedBinding.Field("roleRef.kind").String())
		assert.Equal(t, autoscalerNamespacedAggregatedRole, namespacedBinding.Field("roleRef.name").String())
		assert.Equal(t, "cluster-autoscaler", namespacedBinding.Field("subjects.0.name").String())
		assert.Equal(t, nodeManagerNamespace, namespacedBinding.Field("subjects.0.namespace").String())

		bindings := renderedBindingsForRole(t, rendered, autoscalerNamespacedAggregatedRole)
		require.Len(t, bindings, 1)
		assert.Equal(t, "RoleBinding", bindings[0].Kind)
		assert.Equal(t, nodeManagerNamespace, bindings[0].Metadata.Namespace)
	})
})

var _ = Describe("TestRBAC_AutoscalerNamespacedAggregationModes", func() {
	f := setupInfraProviderTemplateTest()
	tests := []struct {
		name string
		capi bool
		mcm  bool
	}{
		{name: "CAPI only", capi: true},
		{name: "MCM only", mcm: true},
		{name: "CAPI and MCM", capi: true, mcm: true},
	}

	for _, testCase := range tests {
		It(testCase.name, func() {
			t := GinkgoT()

			f.ValuesSet("nodeManager.internal.deployAutoscaler", testCase.capi)
			f.ValuesSet("nodeManager.internal.deployAutoscalerMCM", testCase.mcm)
			if testCase.mcm {
				f.ValuesSet("nodeManager.internal.autoscalerMCMNodes", []string{"--nodes=1:3:d8-cloud-instance-manager.worker-zonea"})
			} else {
				f.ValuesDelete("nodeManager.internal.autoscalerMCMNodes")
			}

			rendered := map[string]string{}
			f.HelmRender(helmlib.WithRenderOutput(rendered))
			require.NoError(t, f.RenderError)

			bindings := renderedBindingsForRole(t, rendered, autoscalerNamespacedAggregatedRole)
			require.Len(t, bindings, 1)
			assert.Equal(t, "RoleBinding", bindings[0].Kind)
			assert.Equal(t, nodeManagerNamespace, bindings[0].Metadata.Namespace)
			assert.Equal(t, "cluster-autoscaler", bindings[0].Subjects[0].Name)
			assert.Equal(t, nodeManagerNamespace, bindings[0].Subjects[0].Namespace)
		})
	}
})

var _ = Describe("TestWebhook_RegistersForStandaloneBareMetal", func() {
	f := setupInfraProviderTemplateTest()
	tests := []struct {
		name        string
		apiVersion  string
		kind        string
		expGroup    string
		expVersion  string
		expResource string
		resource    string
	}{
		{
			name:        "standalone BareMetal",
			apiVersion:  "deckhouse.io/v1",
			kind:        "BareMetalInstanceClass",
			expGroup:    "deckhouse.io",
			expVersion:  "v1",
			expResource: "baremetalinstanceclasses",
		},
		{
			name:        "dynamic GVK with discovered nonconventional plural",
			apiVersion:  "infrastructure.example.io/v1alpha2",
			kind:        "AcmeInstanceClass",
			expGroup:    "infrastructure.example.io",
			expVersion:  "v1alpha2",
			expResource: "acmeclasses",
			resource:    "acmeclasses",
		},
	}

	for _, testCase := range tests {
		It(testCase.name, func() {
			t := GinkgoT()

			f.ValuesDelete("global.clusterConfiguration.cloud")
			f.ValuesSet("global.clusterConfiguration.clusterType", "Static")
			f.ValuesSet("nodeManager.internal.cloudProvider.type", "baremetal")
			f.ValuesSet("nodeManager.internal.cloudProvider.instanceClassAPIVersion", testCase.apiVersion)
			f.ValuesSet("nodeManager.internal.cloudProvider.instanceClassKind", testCase.kind)

			if testCase.resource != "" {
				f.ValuesSet("nodeManager.internal.cloudProvider.instanceClassResource", testCase.resource)
			}
			f.HelmRender()
			require.NoError(t, f.RenderError)

			configuration := f.KubernetesGlobalResource("ValidatingWebhookConfiguration", "node-controller-validating-webhook-configuration")
			require.True(t, configuration.Exists())
			webhook := configuration.Field("webhooks").Get(`#(name=="` + instanceClassDeleteWebhookName + `")`)
			require.True(t, webhook.Exists())
			assert.Equal(t, "/validate-instanceclass-delete", webhook.Get("clientConfig.service.path").String())
			assert.JSONEq(t, `[{
				"apiGroups": ["`+testCase.expGroup+`"],
				"apiVersions": ["`+testCase.expVersion+`"],
				"operations": ["DELETE"],
				"resources": ["`+testCase.expResource+`"],
				"scope": "Cluster"
			}]`, webhook.Get("rules").String())
		})
	}

	It("uses an explicit plural in Cloud configuration without Kind", func() {
		t := GinkgoT()

		f.ValuesSet("nodeManager.internal.cloudProvider.instanceClassAPIVersion", "infrastructure.example.io/v1alpha2")
		f.ValuesSet("nodeManager.internal.cloudProvider.instanceClassResource", "acmeclasses")
		f.ValuesDelete("nodeManager.internal.cloudProvider.instanceClassKind")
		f.HelmRender()
		require.NoError(t, f.RenderError)

		configuration := f.KubernetesGlobalResource("ValidatingWebhookConfiguration", "node-controller-validating-webhook-configuration")
		require.True(t, configuration.Exists())
		webhook := configuration.Field("webhooks").Get(`#(name=="` + instanceClassDeleteWebhookName + `")`)
		require.True(t, webhook.Exists())
		assert.JSONEq(t, `[{
			"apiGroups": ["infrastructure.example.io"],
			"apiVersions": ["v1alpha2"],
			"operations": ["DELETE"],
			"resources": ["acmeclasses"],
			"scope": "Cluster"
		}]`, webhook.Get("rules").String())
	})
})

func setupInfraProviderTemplateTest() *helmlib.Config {
	f := helmlib.SetupHelmConfig(``)

	BeforeEach(func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", helmlib.GetModulesImages())
		f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerValues)
		setBashibleAPIServerTLSValues(f)
	})

	return f
}

type templateTestT interface {
	require.TestingT
	Helper()
}

func policyRuleVerbs(t templateTestT, role object_store.KubeObject, apiGroup, resource string) []string {
	t.Helper()
	rules := policyRules(t, role)

	var verbs []string

	for _, rule := range rules {
		if slices.Contains(rule.APIGroups, apiGroup) && slices.Contains(rule.Resources, resource) {
			verbs = append(verbs, rule.Verbs...)
		}
	}

	return verbs
}

func policyRules(t templateTestT, role object_store.KubeObject) []rbacv1.PolicyRule {
	t.Helper()

	var rules []rbacv1.PolicyRule
	require.NoError(t, json.Unmarshal([]byte(role.Field("rules").String()), &rules))

	return rules
}

func aggregationLabelKeys(t templateTestT, role object_store.KubeObject) []string {
	t.Helper()

	var rule rbacv1.AggregationRule
	require.NoError(t, json.Unmarshal([]byte(role.Field("aggregationRule").String()), &rule))

	var labels []string

	for _, selector := range rule.ClusterRoleSelectors {
		for key := range selector.MatchLabels {
			labels = append(labels, key)
		}
	}

	return labels
}

type renderedRBACBinding struct {
	Kind     string            `json:"kind"`
	Metadata metav1.ObjectMeta `json:"metadata"`
	RoleRef  rbacv1.RoleRef    `json:"roleRef"`
	Subjects []rbacv1.Subject  `json:"subjects"`
}

func renderedBindingsForRole(t templateTestT, rendered map[string]string, roleName string) []renderedRBACBinding {
	t.Helper()

	var bindings []renderedRBACBinding

	for _, manifests := range rendered {
		for _, document := range releaseutil.SplitManifests(manifests) {
			var binding renderedRBACBinding
			require.NoError(t, yaml.Unmarshal([]byte(document), &binding))

			if binding.RoleRef.Name != roleName {
				continue
			}

			if binding.Kind != "RoleBinding" && binding.Kind != "ClusterRoleBinding" {
				continue
			}

			bindings = append(bindings, binding)
		}
	}

	return bindings
}
