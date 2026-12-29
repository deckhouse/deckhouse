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

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	. "github.com/deckhouse/deckhouse/testing/helm"
)

var _ = Describe("Module :: deckhouse :: controller metrics ::", func() {
	f := SetupHelmConfig(`{deckhouse: {internal: {currentReleaseImageName: test}}}`)
	const caCertPath = "global.internal.modules.kubeRBACProxyCA.cert"

	BeforeEach(func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSet(caCertPath, "dh-test-secret-012345678")
		f.ValuesSetFromYaml("deckhouse", moduleValuesForMasterNode)
		f.ValuesSet("deckhouse.enableProtectedControllerAPI", true)
		f.HelmRender(WithAPIVersions("monitoring.coreos.com/v1/PodMonitor"))
		Expect(f.RenderError).NotTo(HaveOccurred())
	})

	It("scrapes both controller endpoints with verified TLS and a bearer token", func() {
		monitor := f.KubernetesResource("PodMonitor", "d8-monitoring", "deckhouse")
		Expect(monitor.Exists()).To(BeTrue())
		Expect(monitor.Field("spec.jobLabel").String()).To(Equal("app"))
		Expect(monitor.Field("spec.selector.matchLabels.app").String()).To(Equal("deckhouse"))
		Expect(monitor.Field("spec.namespaceSelector.matchNames").String()).To(MatchJSON(`["d8-system"]`))

		endpoints := monitor.Field("spec.podMetricsEndpoints").Array()
		Expect(endpoints).To(HaveLen(2))
		for i, path := range []string{"/metrics", "/metrics/hooks"} {
			endpoint := endpoints[i]
			Expect(endpoint.Get("port").String()).To(Equal("self"))
			Expect(endpoint.Get("scheme").String()).To(Equal("https"))
			Expect(endpoint.Get("path").String()).To(Equal(path))
			Expect(endpoint.Get("bearerTokenSecret").String()).To(MatchJSON(`{
				"name": "prometheus-token",
				"key": "token"
			}`))
			Expect(endpoint.Get("tlsConfig").String()).To(MatchJSON(`{
				"ca": {"configMap": {"name": "kube-rbac-proxy-ca.crt", "key": "ca.crt"}},
				"serverName": "deckhouse-kube-rbac-proxy.d8-system.svc"
			}`))
			Expect(endpoint.Get("tlsConfig.insecureSkipVerify").Exists()).To(BeFalse())
		}

		controller := f.KubernetesResource("Deployment", "d8-system", "deckhouse").
			Field("spec.template.spec.containers.#(name==deckhouse)")
		Expect(controller.Get("ports.#(name==self).containerPort").Int()).To(Equal(int64(4222)))
	})

	It("scrapes both metrics paths and omits the addon-operator debug port in Module v2", func() {
		f.ValuesSet("global.moduleV2Enabled", true)
		for _, protected := range []bool{false, true} {
			f.ValuesSet("deckhouse.enableProtectedControllerAPI", protected)
			f.HelmRender(WithAPIVersions("monitoring.coreos.com/v1/PodMonitor"))
			Expect(f.RenderError).NotTo(HaveOccurred())

			endpoints := f.KubernetesResource("PodMonitor", "d8-monitoring", "deckhouse").
				Field("spec.podMetricsEndpoints").Array()
			Expect(endpoints).To(HaveLen(2))
			for i, path := range []string{"/metrics", "/metrics/hooks"} {
				endpoint := endpoints[i]
				Expect(endpoint.Get("path").String()).To(Equal(path))
				Expect(endpoint.Get("port").String()).To(Equal("self"))
				Expect(endpoint.Get("scheme").String() == "https").To(Equal(protected))
				Expect(endpoint.Get("tlsConfig").Exists()).To(Equal(protected))
				Expect(endpoint.Get("bearerTokenSecret").Exists()).To(Equal(protected))
			}
			Expect(endpoints[0].Get("honorLabels").Bool()).To(BeFalse())
			Expect(endpoints[0].Get("relabelings.#(targetLabel==scrape_source).replacement").String()).To(Equal("self"))
			Expect(endpoints[1].Get("honorLabels").Bool()).To(BeTrue())
			Expect(endpoints[1].Get("relabelings.#(targetLabel==scrape_source).replacement").String()).To(Equal("hooks"))
			Expect(endpoints[1].Get("metricRelabelings").Exists()).To(BeFalse())

			controller := f.KubernetesResource("Deployment", "d8-system", "deckhouse").
				Field("spec.template.spec.containers.#(name==deckhouse)")
			Expect(controller.Get("ports.#(name==debug-https)").Exists()).To(BeFalse())
		}
	})

	It("preserves metric labels, hook labels and bucket filtering", func() {
		endpoints := f.KubernetesResource("PodMonitor", "d8-monitoring", "deckhouse").
			Field("spec.podMetricsEndpoints").Array()
		Expect(endpoints[0].Get("relabelings").String()).To(MatchJSON(`[
			{"sourceLabels": ["__meta_kubernetes_pod_container_port_number"], "regex": "4222", "action": "keep"},
			{"regex": "endpoint|container", "action": "labeldrop"},
			{"targetLabel": "tier", "replacement": "cluster"},
			{"targetLabel": "scrape_source", "replacement": "self"}
		]`))
		filters := endpoints[0].Get("metricRelabelings").Array()
		Expect(filters).To(HaveLen(1))
		Expect(filters[0].Get("sourceLabels").String()).To(MatchJSON(`["__name__"]`))
		Expect(filters[0].Get("action").String()).To(Equal("drop"))
		Expect(strings.Split(filters[0].Get("regex").String(), "|")).To(ConsistOf(
			"deckhouse_module_hook_run_seconds_bucket",
			"deckhouse_kube_jq_filter_duration_seconds_bucket",
			"deckhouse_kube_event_duration_seconds_bucket",
			"deckhouse_helm_operation_seconds_bucket",
			"deckhouse_module_hook_run_sys_cpu_seconds_bucket",
			"deckhouse_module_hook_run_user_cpu_seconds_bucket",
			"deckhouse_tasks_queue_action_duration_seconds_bucket",
			"deckhouse_module_helm_seconds_bucket",
			"deckhouse_module_run_seconds_bucket",
		))
		Expect(endpoints[0].Get("honorLabels").Bool()).To(BeFalse())
		Expect(endpoints[1].Get("honorLabels").Bool()).To(BeTrue())
		Expect(endpoints[1].Get("relabelings").String()).To(MatchJSON(`[
			{"regex": "endpoint|container", "action": "labeldrop"},
			{"targetLabel": "tier", "replacement": "cluster"},
			{"targetLabel": "scrape_source", "replacement": "hooks"}
		]`))
		Expect(endpoints[1].Get("metricRelabelings").Exists()).To(BeFalse())
	})

	It("grants monitoring identities only the controller metrics subresource", func() {
		role := f.KubernetesResource("Role", "d8-system", "access-to-deckhouse-metrics")
		Expect(role.Exists()).To(BeTrue())
		Expect(role.Field("rules").String()).To(MatchJSON(`[{
			"apiGroups": ["apps"],
			"resources": ["deployments/prometheus-metrics"],
			"resourceNames": ["deckhouse"],
			"verbs": ["get"]
		}]`))
		binding := f.KubernetesResource("RoleBinding", "d8-system", "access-to-deckhouse-metrics")
		Expect(binding.Exists()).To(BeTrue())
		Expect(binding.Field("roleRef").String()).To(MatchJSON(`{
			"apiGroup": "rbac.authorization.k8s.io",
			"kind": "Role",
			"name": "access-to-deckhouse-metrics"
		}`))
		Expect(binding.Field("subjects").String()).To(MatchJSON(`[
			{"kind": "ServiceAccount", "name": "prometheus", "namespace": "d8-monitoring"}
		]`))
		for _, kind := range []string{"Role", "RoleBinding"} {
			labels := f.KubernetesResource(kind, "d8-system", "access-to-deckhouse-metrics").Field("metadata.labels")
			Expect(labels.Get("module").String()).To(Equal("deckhouse"))
			Expect(labels.Get("heritage").String()).To(Equal("deckhouse"))
			Expect(labels.Get("app").String()).To(Equal("deckhouse"))
		}
	})

	It("publishes only the public CA in the PodMonitor namespace", func() {
		ca := f.KubernetesResource("ConfigMap", "d8-monitoring", "kube-rbac-proxy-ca.crt")
		Expect(ca.Exists()).To(BeTrue())
		Expect(ca.Field("data").Map()).To(HaveLen(1))
		Expect(strings.TrimSpace(ca.Field("data").Map()["ca.crt"].String())).To(Equal(f.ValuesGet(caCertPath).String()))
	})
})
