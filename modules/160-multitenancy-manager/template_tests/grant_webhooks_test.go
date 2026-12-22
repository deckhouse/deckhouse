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
	"fmt"
	"strings"

	"github.com/google/cel-go/cel"
	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	. "github.com/deckhouse/deckhouse/testing/helm"
)

// Defaulting only runs on CREATE. Validation still covers CREATE and UPDATE.
func grantWebhookJSON(name, path, rules string) string {
	if path == "/defaults" {
		rules = strings.ReplaceAll(rules, `["CREATE", "UPDATE"]`, `["CREATE"]`)
	}
	return fmt.Sprintf(`{
  "name": %q,
  "clientConfig": {
    "caBundle": "dGVzdC1jYQ==",
    "service": {"name": "multitenancy-manager-grant-admission", "namespace": "d8-multitenancy-manager", "port": 9443, "path": %q}
  },
  "namespaceSelector": {"matchLabels": {"heritage": "multitenancy-manager"}},
  "matchConditions": [
    {"name": "exclude-apiserver", "expression": "request.userInfo.username != \"system:apiserver\""},
    {"name": "exclude-deckhouse-controller", "expression": "request.userInfo.username != \"system:serviceaccount:d8-system:deckhouse\""},
    {"name": "exclude-multitenancy-manager", "expression": "request.userInfo.username != \"system:serviceaccount:d8-multitenancy-manager:multitenancy-manager\""},
    {"name": "exclude-user-authz-controller", "expression": "request.userInfo.username != \"system:serviceaccount:d8-user-authz:controller\""},
    {"name": "exclude-system-serviceaccounts", "expression": "!request.userInfo.groups.exists(g, g == \"system:serviceaccounts:d8-system\" || g == \"system:serviceaccounts:kube-system\" || g == \"system:serviceaccounts:d8-user-authz\")"},
    {"name": "exclude-cluster-admins-and-nodes", "expression": "!request.userInfo.groups.exists(g, g == \"system:masters\" || g == \"system:nodes\")"}
  ],
  "sideEffects": "None",
  "admissionReviewVersions": ["v1"],
  "failurePolicy": "Fail",
  "timeoutSeconds": 10,
  "rules": %s
}`, name, path, rules)
}

// volumeClaimTemplatesCondition is the match condition that skips the objects without volume claim
// templates of the resources only the volume claim template references name.
const volumeClaimTemplatesCondition = "skip-objects-without-volume-claim-templates"

// matchesObject evaluates a rendered match condition the way the API server does for a request on the
// resource; an evaluation error fails the test, because under failurePolicy: Fail the API server would
// refuse the request.
func matchesObject(expression, group, resource string, object map[string]interface{}) bool {
	env, err := cel.NewEnv(cel.Variable("object", cel.DynType), cel.Variable("request", cel.DynType))
	Expect(err).ShouldNot(HaveOccurred())
	ast, issues := env.Compile(expression)
	Expect(issues.Err()).ShouldNot(HaveOccurred(), "expression should compile: %s", expression)
	program, err := env.Program(ast)
	Expect(err).ShouldNot(HaveOccurred())
	out, _, err := program.Eval(map[string]interface{}{
		"object":  object,
		"request": map[string]interface{}{"resource": map[string]interface{}{"group": group, "version": "v1", "resource": resource}},
	})
	Expect(err).ShouldNot(HaveOccurred(), "expression should evaluate for %s/%s: %s", group, resource, expression)
	return out.Value() == true
}

func withVolumes(volumes ...interface{}) map[string]interface{} {
	return map[string]interface{}{"containers": []interface{}{map[string]interface{}{"name": "c"}}, "volumes": volumes}
}

var (
	emptyDirVolume  = map[string]interface{}{"name": "scratch", "emptyDir": map[string]interface{}{}}
	ephemeralVolume = map[string]interface{}{"name": "data", "ephemeral": map[string]interface{}{"volumeClaimTemplate": map[string]interface{}{"spec": map[string]interface{}{}}}}
)

func inPodTemplate(pod map[string]interface{}) map[string]interface{} {
	return map[string]interface{}{"spec": map[string]interface{}{"template": map[string]interface{}{"spec": pod}}}
}

var _ = Describe("Module :: multitenancy-manager :: helm template :: grant webhooks ::", func() {
	const (
		defaultingName = "cluster-objects-grants-defaulting"
		validatorName  = "cluster-objects-grants-validator"
	)

	f := SetupHelmConfig(``)

	BeforeEach(func() {
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("global.discovery.d8SpecificNodeCountByRole", `{}`)
		f.ValuesSetFromYaml("multitenancyManager.internal.admissionWebhookCert", `{"ca": "old-ca", "crt": "test", "key": "test"}`)
		f.ValuesSetFromYaml("multitenancyManager.internal.grantAdmissionCert", `{"ca": "test-ca", "crt": "test", "key": "test"}`)
		f.ValuesSetFromYaml("multitenancyManager.internal.quotaLedgerCert", `{"ca": "test-ca", "crt": "test", "key": "test"}`)
		f.ValuesSet("multitenancyManager.internal.grantRoleUID", "role-uid")
		f.ValuesSet("multitenancyManager.internal.grantNamespaceUID", "ns-uid")
		f.ApplyOpenAPIDefaults()
	})

	Context("with grantable resources", func() {
		const rules = `[
  {"apiGroups": [""], "apiVersions": ["*"], "resources": ["persistentvolumeclaims"], "operations": ["CREATE", "UPDATE"], "scope": "Namespaced"},
  {"apiGroups": ["rbac.authorization.k8s.io"], "apiVersions": ["*"], "resources": ["rolebindings"], "operations": ["CREATE", "UPDATE"], "scope": "Namespaced"}
]`

		BeforeEach(func() {
			f.ValuesSetFromYaml("multitenancyManager.internal.grantWebhookRules", `[
  {"apiGroup": "", "resource": "persistentvolumeclaims"},
  {"apiGroup": "rbac.authorization.k8s.io", "resource": "rolebindings"}
]`)
			f.HelmRender()
		})

		It("renders the defaulting webhook on the grant admission Service", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			wh := f.KubernetesGlobalResource("MutatingWebhookConfiguration", defaultingName)
			Expect(wh.Exists()).To(BeTrue())
			Expect(wh.Field("webhooks").Array()).To(HaveLen(1))
			Expect(wh.Field("webhooks.0").String()).To(MatchJSON(grantWebhookJSON(
				defaultingName+".multitenancy.deckhouse.io", "/defaults", rules,
			)))
		})

		It("renders the validating webhook on the grant admission Service", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			wh := f.KubernetesGlobalResource("ValidatingWebhookConfiguration", validatorName)
			Expect(wh.Exists()).To(BeTrue())
			Expect(wh.Field("webhooks").Array()).To(HaveLen(1))
			Expect(wh.Field("webhooks.0").String()).To(MatchJSON(grantWebhookJSON(
				validatorName+".multitenancy.deckhouse.io", "/is-granted", rules,
			)))
		})

		It("routes only to grant replicas with a separate serving certificate", func() {
			const name = "multitenancy-manager-grant-admission"
			const ns = "d8-multitenancy-manager"
			Expect(f.RenderError).NotTo(HaveOccurred())
			deployment := f.KubernetesResource("Deployment", ns, name)
			Expect(deployment.Field("spec.replicas").Int()).To(Equal(int64(2)))
			Expect(deployment.Field("spec.template.metadata.labels.app").String()).To(Equal(name))
			Expect(deployment.Field("spec.template.spec.containers.0.args.0").String()).To(Equal("grant-admission"))
			Expect(deployment.Field("spec.template.spec.volumes.0.projected.sources.0.secret.optional").Bool()).To(BeTrue())
			Expect(deployment.Field("spec.template.spec.volumes.1.secret.optional").Exists()).To(BeFalse())
			Expect(deployment.Field("spec.template.spec.volumes.1.secret.secretName").String()).To(Equal("grant-admission-certs"))
			Expect(f.KubernetesResource("Secret", ns, "grant-admission-certs").Field("data.ca\\.crt").String()).To(Equal("dGVzdC1jYQ=="))
			Expect(f.KubernetesResource("Service", ns, name).Field("spec.selector.app").String()).To(Equal(name))
			Expect(f.KubernetesResource("Service", ns, "multitenancy-manager").Field("spec.selector.app").String()).To(Equal("multitenancy-manager"))
		})

		It("makes both part of the module release, applied once the backend is ready", func() {
			for _, wh := range []struct{ kind, name string }{
				{kind: "MutatingWebhookConfiguration", name: defaultingName},
				{kind: "ValidatingWebhookConfiguration", name: validatorName},
			} {
				obj := f.KubernetesGlobalResource(wh.kind, wh.name)
				Expect(obj.Field("metadata.labels.heritage").String()).To(Equal("deckhouse"), wh.name)
				Expect(obj.Field("metadata.labels.module").String()).To(Equal("multitenancy-manager"), wh.name)
				Expect(obj.Field(`metadata.annotations.werf\.io/deploy-dependency-deployment`).String()).To(
					Equal("state=ready,kind=Deployment,name=multitenancy-manager-grant-admission,namespace=d8-multitenancy-manager"), wh.name)
				Expect(obj.Field(`metadata.annotations.werf\.io/deploy-dependency-read-role`).String()).To(ContainSubstring("kind=ClusterRole,"))
				Expect(obj.Field(`metadata.annotations.werf\.io/deploy-dependency-service`).String()).To(
					Equal("state=present,kind=Service,name=multitenancy-manager-grant-admission,namespace=d8-multitenancy-manager"), wh.name)
			}
		})
	})

	Context("with resources only the volume claim template references name", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("multitenancyManager.internal.grantWebhookRules", `[
  {"apiGroup": "", "resource": "persistentvolumeclaims"},
  {"apiGroup": "", "resource": "pods", "volumeClaimTemplatesOnly": true},
  {"apiGroup": "apps", "resource": "deployments", "volumeClaimTemplatesOnly": true},
  {"apiGroup": "apps", "resource": "statefulsets", "volumeClaimTemplatesOnly": true},
  {"apiGroup": "batch", "resource": "cronjobs", "volumeClaimTemplatesOnly": true}
]`)
			f.HelmRender()
		})

		condition := func(kind, name string) string {
			conditions := f.KubernetesGlobalResource(kind, name).Field("webhooks.0.matchConditions").Array()
			Expect(conditions).To(HaveLen(7), name)
			Expect(conditions[6].Get("name").String()).To(Equal(volumeClaimTemplatesCondition), name)
			return conditions[6].Get("expression").String()
		}

		It("still intercepts every resource and adds the condition to both webhooks", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			for _, wh := range []struct{ kind, name string }{
				{kind: "MutatingWebhookConfiguration", name: defaultingName},
				{kind: "ValidatingWebhookConfiguration", name: validatorName},
			} {
				Expect(f.KubernetesGlobalResource(wh.kind, wh.name).Field("webhooks.0.rules.#.resources.0").String()).To(
					MatchJSON(`["persistentvolumeclaims", "pods", "deployments", "statefulsets", "cronjobs"]`), wh.name)
				Expect(condition(wh.kind, wh.name)).To(Equal(condition("MutatingWebhookConfiguration", defaultingName)), wh.name)
			}
		})

		It("sends an object of such a resource only when it has a volume claim template", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			expression := condition("ValidatingWebhookConfiguration", validatorName)
			cases := []struct {
				title, group, resource string
				object                 map[string]interface{}
				matches                bool
			}{
				{"a pod without volumes", "", "pods", map[string]interface{}{"spec": map[string]interface{}{"containers": []interface{}{}}}, false},
				{"a pod with an emptyDir", "", "pods", map[string]interface{}{"spec": withVolumes(emptyDirVolume)}, false},
				{"a pod with an ephemeral volume", "", "pods", map[string]interface{}{"spec": withVolumes(emptyDirVolume, ephemeralVolume)}, true},
				{"a Deployment without volumes", "apps", "deployments", inPodTemplate(map[string]interface{}{"containers": []interface{}{}}), false},
				{"a Deployment with an emptyDir", "apps", "deployments", inPodTemplate(withVolumes(emptyDirVolume)), false},
				{"a Deployment with an ephemeral volume", "apps", "deployments", inPodTemplate(withVolumes(ephemeralVolume)), true},
				{"a StatefulSet without volume claim templates", "apps", "statefulsets", inPodTemplate(withVolumes(emptyDirVolume)), false},
				{"a StatefulSet with a volume claim template", "apps", "statefulsets", func() map[string]interface{} {
					sts := inPodTemplate(withVolumes(emptyDirVolume))
					sts["spec"].(map[string]interface{})["volumeClaimTemplates"] = []interface{}{map[string]interface{}{"metadata": map[string]interface{}{"name": "data"}}}
					return sts
				}(), true},
				{"a StatefulSet with an ephemeral volume", "apps", "statefulsets", inPodTemplate(withVolumes(ephemeralVolume)), true},
				{"a CronJob without volumes", "batch", "cronjobs", map[string]interface{}{"spec": map[string]interface{}{"jobTemplate": inPodTemplate(map[string]interface{}{"containers": []interface{}{}})}}, false},
				{"a CronJob with an ephemeral volume", "batch", "cronjobs", map[string]interface{}{"spec": map[string]interface{}{"jobTemplate": inPodTemplate(withVolumes(ephemeralVolume))}}, true},
				{"a PersistentVolumeClaim", "", "persistentvolumeclaims", map[string]interface{}{"spec": map[string]interface{}{}}, true},
				{"a Job, which the condition does not list", "batch", "jobs", inPodTemplate(map[string]interface{}{"containers": []interface{}{}}), true},
			}
			for _, c := range cases {
				Expect(matchesObject(expression, c.group, c.resource, c.object)).To(Equal(c.matches), c.title)
			}
		})
	})

	It("skips only known non-LoadBalancer types of guarded core Services", func() {
		f.ValuesSetFromYaml("multitenancyManager.internal.grantWebhookRules", `[{"apiGroup":"","resource":"services","loadBalancerOnly":true}]`)
		f.HelmRender()
		Expect(f.RenderError).NotTo(HaveOccurred())
		for kind, name := range map[string]string{"MutatingWebhookConfiguration": defaultingName, "ValidatingWebhookConfiguration": validatorName} {
			expr := f.KubernetesGlobalResource(kind, name).Field("webhooks.0.matchConditions.6.expression").String()
			Expect(matchesObject(expr, "", "services", map[string]any{"spec": map[string]any{}})).To(BeFalse())
			for typ, matches := range map[string]bool{"ClusterIP": false, "NodePort": false, "ExternalName": false, "LoadBalancer": true, "Unknown": true} {
				obj := map[string]any{"spec": map[string]any{"type": typ}}
				Expect(matchesObject(expr, "", "services", obj)).To(Equal(matches), typ)
				Expect(matchesObject(expr, "other.io", "services", obj)).To(BeTrue())
			}
		}
	})

	Context("without grantable resources", func() {
		BeforeEach(func() {
			f.HelmRender()
		})

		It("renders both webhooks with an empty rule list", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			for _, wh := range []struct{ kind, name string }{
				{kind: "MutatingWebhookConfiguration", name: defaultingName},
				{kind: "ValidatingWebhookConfiguration", name: validatorName},
			} {
				rules := f.KubernetesGlobalResource(wh.kind, wh.name).Field("webhooks.0.rules")
				Expect(rules.IsArray()).To(BeTrue(), wh.name)
				Expect(rules.Array()).To(BeEmpty(), wh.name)
			}
		})
	})

	It("protects the grant replicas and scrapes only their authenticated metrics endpoint", func() {
		const name = "multitenancy-manager-grant-admission"
		const ns = "d8-multitenancy-manager"
		f.ValuesSetFromYaml("global.enabledModules", `["operator-prometheus","control-plane-manager"]`)
		f.ValuesSetFromYaml("multitenancyManager.internal.grantAdmissionResources", `[{"apiGroup":"example.org","resource":"people"}]`)
		f.HelmRender()
		Expect(f.RenderError).NotTo(HaveOccurred())
		pdb := f.KubernetesResource("PodDisruptionBudget", ns, name)
		Expect(pdb.Field("spec.selector.matchLabels.app").String()).To(Equal(name))
		Expect(pdb.Field("spec.minAvailable").Int()).To(Equal(int64(1)))
		dep := f.KubernetesResource("Deployment", ns, name)
		Expect(dep.Field("spec.template.spec.serviceAccountName").String()).To(Equal(name))
		Expect(dep.Field("spec.template.spec.containers.1.name").String()).To(Equal("kube-rbac-proxy"))
		config := dep.Field("spec.template.spec.containers.1.env.1.value").String()
		Expect(config).To(ContainSubstring("name: " + name))
		Expect(config).NotTo(ContainSubstring("quota-ledger"))
		monitor := f.KubernetesResource("PodMonitor", "d8-monitoring", name)
		Expect(monitor.Field("spec.selector.matchLabels.app").String()).To(Equal(name))
		Expect(monitor.Field("spec.podMetricsEndpoints").Array()).To(HaveLen(1))
		Expect(monitor.Field("spec.podMetricsEndpoints.0.port").String()).To(Equal("https-metrics"))
		Expect(f.KubernetesResource("PodMonitor", "d8-monitoring", "multitenancy-manager").Field("spec.podMetricsEndpoints").Array()).To(HaveLen(2))
		Expect(f.KubernetesResource("Role", ns, "access-to-multitenancy-manager-metrics").Field("rules.0.resourceNames").String()).To(ContainSubstring(name))
		const role = "d8:multitenancy-manager:grant-admission"
		for suffix, target := range map[string]string{"": role, "-proxy": "d8:rbac-proxy"} {
			binding := f.KubernetesGlobalResource("ClusterRoleBinding", role+suffix)
			Expect(binding.Field("subjects.0.name").String()).To(Equal(name))
			Expect(binding.Field("roleRef.name").String()).To(Equal(target))
		}
		rules := f.KubernetesGlobalResource("ClusterRole", role).Field("rules").Array()
		Expect(rules).To(HaveLen(9))
		Expect(rules[4].String()).To(MatchJSON(`{"apiGroups":["example.org"],"resources":["people"],"verbs":["get","list","watch"]}`))
	})

	for _, tc := range []struct {
		title        string
		ha           bool
		minAvailable string
	}{{"in HA mode", true, "1"}, {"on a single unmanaged master", false, "0"}} {
		It("keeps the existing disruption policy "+tc.title, func() {
			f.ValuesSetFromYaml("global.enabledModules", `[]`)
			f.ValuesSet("multitenancyManager.highAvailability", tc.ha)
			f.HelmRender()
			Expect(f.RenderError).NotTo(HaveOccurred())
			for _, name := range []string{"multitenancy-manager", "multitenancy-manager-grant-admission"} {
				Expect(f.KubernetesResource("PodDisruptionBudget", "d8-multitenancy-manager", name).Field("spec.minAvailable").String()).To(Equal(tc.minAvailable))
			}
		})
	}

	It("uses the CA of the serving Secret for each admission webhook", func() {
		const ns = "d8-multitenancy-manager"
		f.ValuesSet("multitenancyManager.internal.quotaLedgerCert.ca", "ledger-test")
		f.ValuesSet("global.enabledModules", []string{"control-plane-manager"})
		f.HelmRender()
		Expect(f.RenderError).NotTo(HaveOccurred())
		for _, tc := range []struct{ kind, name, service, secret string }{
			{"ValidatingWebhookConfiguration", "d8-multitenancy-manager-webhook", "multitenancy-manager", "admission-webhook-certs"},
			{"MutatingWebhookConfiguration", "d8-multitenancy-manager-webhook", "multitenancy-manager", "admission-webhook-certs"},
			{"ValidatingWebhookConfiguration", "cluster-objects-grants-protect", "multitenancy-manager", "admission-webhook-certs"},
			{"ValidatingWebhookConfiguration", validatorName, "multitenancy-manager-grant-admission", "grant-admission-certs"},
			{"MutatingWebhookConfiguration", defaultingName, "multitenancy-manager-grant-admission", "grant-admission-certs"},
			{"ValidatingWebhookConfiguration", quotaLedgerWebhook, quotaLedgerService, "quota-ledger-certs"},
		} {
			ca := f.KubernetesResource("Secret", ns, tc.secret).Field(`data.ca\.crt`).String()
			Expect(ca).NotTo(BeEmpty(), tc.secret)
			webhooks := f.KubernetesGlobalResource(tc.kind, tc.name).Field("webhooks").Array()
			Expect(webhooks).NotTo(BeEmpty(), tc.name)
			for _, wh := range webhooks {
				Expect(wh.Get("clientConfig.service.name").String()).To(Equal(tc.service), tc.name)
				Expect(wh.Get("clientConfig.caBundle").String()).To(Equal(ca), wh.Get("name").String())
			}
		}
	})

	It("keeps the serving CA trusted when the rotation bundle is stale", func() {
		const previous = "previous-ca\nolder-ca\n"
		f.ValuesSet("multitenancyManager.internal.grantAdmissionCABundle", previous)
		f.HelmRender()
		Expect(f.RenderError).NotTo(HaveOccurred())
		for kind, name := range map[string]string{"MutatingWebhookConfiguration": defaultingName, "ValidatingWebhookConfiguration": validatorName} {
			obj := f.KubernetesGlobalResource(kind, name)
			bundle, err := base64.StdEncoding.DecodeString(obj.Field("webhooks.0.clientConfig.caBundle").String())
			Expect(err).NotTo(HaveOccurred())
			Expect(string(bundle)).To(Equal("test-ca\n" + previous))
		}
	})

	It("publishes both trust roots before changing serving certificates", func() {
		const bundle = "test-ca\nprevious-ca\n"
		f.ValuesSet("multitenancyManager.internal.grantAdmissionCABundle", bundle)
		f.ValuesSetFromYaml("global.enabledModules", `["vertical-pod-autoscaler"]`)
		f.HelmRender()
		Expect(f.RenderError).NotTo(HaveOccurred())
		for kind, name := range map[string]string{"MutatingWebhookConfiguration": defaultingName, "ValidatingWebhookConfiguration": validatorName} {
			obj := f.KubernetesGlobalResource(kind, name)
			Expect(obj.Field("webhooks.0.clientConfig.caBundle").String()).To(Equal(base64.StdEncoding.EncodeToString([]byte(bundle))))
			Expect(obj.Field(`metadata.annotations.werf\.io/deploy-dependency-deployment`).Exists()).To(BeFalse())
		}
		const ns = "d8-multitenancy-manager"
		const app = "multitenancy-manager-grant-admission"
		secret := f.KubernetesResource("Secret", ns, "grant-admission-certs")
		Expect(secret.Field("metadata.annotations").String()).To(ContainSubstring(validatorName))
		Expect(secret.Field("metadata.annotations").String()).To(ContainSubstring(defaultingName))
		dep := f.KubernetesResource("Deployment", ns, app)
		Expect(dep.Field("spec.template.spec.containers.0.lifecycle.preStop.sleep.seconds").Int()).To(Equal(int64(10)))
		Expect(f.KubernetesResource("VerticalPodAutoscaler", ns, app).Field("spec.targetRef.name").String()).To(Equal(app))
	})

	It("boots through the controller before the grant role has a UID", func() {
		f.ValuesSet("multitenancyManager.internal.grantRoleUID", "")
		f.HelmRender()
		Expect(f.RenderError).NotTo(HaveOccurred())
		role := f.KubernetesGlobalResource("ClusterRole", "d8:multitenancy-manager:grant-admission")
		Expect(role.Exists()).To(BeTrue())
		Expect(role.Field("metadata.annotations").String()).NotTo(ContainSubstring("keep"))
		Expect(f.KubernetesResource("Deployment", "d8-multitenancy-manager", "multitenancy-manager-grant-admission").Exists()).To(BeFalse())
		for kind, name := range map[string]string{"MutatingWebhookConfiguration": defaultingName, "ValidatingWebhookConfiguration": validatorName} {
			wh := f.KubernetesGlobalResource(kind, name)
			Expect(wh.Field("webhooks.0.clientConfig.service.name").String()).To(Equal("multitenancy-manager"))
			Expect(wh.Field("webhooks.0.failurePolicy").String()).To(Equal("Fail"))
		}
	})

	It("retains the serving chain during old chart pruning and collects it with the role", func() {
		f.HelmRender()
		Expect(f.RenderError).NotTo(HaveOccurred())
		const role = "d8:multitenancy-manager:grant-admission"
		const app = "multitenancy-manager-grant-admission"
		const ns = "d8-multitenancy-manager"
		const keep = `metadata.annotations.helm\.sh/resource-policy`
		r := f.KubernetesGlobalResource("ClusterRole", role)
		Expect(r.Field(keep).String()).To(Equal("keep"))
		Expect(r.Field("metadata.ownerReferences.0.uid").String()).To(Equal("ns-uid"))
		for kind, name := range map[string]string{"Service": app, "Deployment": app, "Secret": "grant-admission-certs", "ServiceAccount": app} {
			obj := f.KubernetesResource(kind, ns, name)
			Expect(obj.Field(keep).String()).To(Equal("keep"), kind)
			Expect(obj.Field("metadata.ownerReferences.0.uid").String()).To(Equal("role-uid"), kind)
		}
		binding := f.KubernetesGlobalResource("ClusterRoleBinding", role)
		Expect(binding.Field(keep).String()).To(Equal("keep"))
		Expect(binding.Field("metadata.ownerReferences.0.uid").String()).To(Equal("role-uid"))
		Expect(f.KubernetesGlobalResource("ClusterRoleBinding", role+"-proxy").Field(keep).Exists()).To(BeFalse())
	})

	It("preserves enforcement until the grant certificate is ready", func() {
		f.ValuesSetFromYaml("multitenancyManager.internal.grantAdmissionCert", `{}`)
		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())
		for _, wh := range []struct{ kind, name string }{{"ValidatingWebhookConfiguration", validatorName}, {"MutatingWebhookConfiguration", defaultingName}} {
			obj := f.KubernetesGlobalResource(wh.kind, wh.name)
			Expect(obj.Field("webhooks.0.clientConfig.service.name").String()).To(Equal("multitenancy-manager"))
			Expect(obj.Field("webhooks.0.clientConfig.caBundle").String()).To(Equal("b2xkLWNh"))
			Expect(obj.Field("webhooks.0.failurePolicy").String()).To(Equal("Fail"))
		}
	})

	Context("before the webhook certificate is issued", func() {
		BeforeEach(func() {
			f.ValuesSet("multitenancyManager.internal.admissionWebhookCert.ca", "")
			f.ValuesSet("multitenancyManager.internal.grantAdmissionCert.ca", "")
			f.HelmRender()
		})

		It("renders neither webhook", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(f.KubernetesGlobalResource("MutatingWebhookConfiguration", defaultingName).Exists()).To(BeFalse())
			Expect(f.KubernetesGlobalResource("ValidatingWebhookConfiguration", validatorName).Exists()).To(BeFalse())
		})
	})
})
