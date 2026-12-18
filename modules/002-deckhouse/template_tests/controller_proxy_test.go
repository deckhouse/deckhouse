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

	"github.com/tidwall/gjson"
	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/util/strategicpatch"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	. "github.com/deckhouse/deckhouse/testing/helm"
)

// bootstrapDeployment holds the fields of the dhctl bootstrap Deployment that the module template overrides.
// dhctl starts the controller on loopback: the TLS serving certificate is provisioned after bootstrap.
const bootstrapDeployment = `{
	"apiVersion": "apps/v1",
	"kind": "Deployment",
	"metadata": {"name": "deckhouse", "namespace": "d8-system"},
	"spec": {"template": {"spec": {"containers": [{
		"name": "deckhouse",
		"env": [{"name": "ADDON_OPERATOR_LISTEN_ADDRESS", "value": "127.0.0.1"}],
		"readinessProbe": {"httpGet": {
			"host": "127.0.0.1", "path": "/readyz", "port": 4222, "scheme": "HTTP"
		}}
	}]}}}
}`

// adoptBootstrapDeployment returns the controller container after Helm adopts the bootstrap Deployment.
// Helm adoption uses the desired manifest as both original and modified.
// The live bootstrap Deployment supplies the current state.
func adoptBootstrapDeployment(desired any) gjson.Result {
	targetJSON, err := json.Marshal(desired)
	Expect(err).NotTo(HaveOccurred())
	metadata, err := strategicpatch.NewPatchMetaFromStruct(appsv1.Deployment{})
	Expect(err).NotTo(HaveOccurred())

	patch, err := strategicpatch.CreateThreeWayMergePatch(targetJSON, targetJSON, []byte(bootstrapDeployment), metadata, true)
	Expect(err).NotTo(HaveOccurred())
	mergedJSON, err := strategicpatch.StrategicMergePatch([]byte(bootstrapDeployment), patch, appsv1.Deployment{})
	Expect(err).NotTo(HaveOccurred())

	controller := gjson.GetBytes(mergedJSON, "spec.template.spec.containers.#(name==deckhouse)")
	Expect(controller.Exists()).To(BeTrue())
	return controller
}

var _ = Describe("Module :: deckhouse :: protected controller API ::", func() {
	f := SetupHelmConfig(`{deckhouse: {internal: {currentReleaseImageName: test}}}`)

	BeforeEach(func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("deckhouse", moduleValuesForMasterNode)
		f.ValuesSet("deckhouse.enableProtectedControllerAPI", true)
	})

	render := func(bootstrapped bool) {
		f.ValuesSet("global.clusterIsBootstrapped", bootstrapped)
		f.HelmRender()
		Expect(f.RenderError).NotTo(HaveOccurred())
	}

	It("serves the controller and debug API directly on the Pod IP", func() {
		for _, bootstrapped := range []bool{false, true} {
			render(bootstrapped)
			pod := f.KubernetesResource("Deployment", "d8-system", "deckhouse").Field("spec.template.spec")
			Expect(pod.Get("hostNetwork").Bool()).To(BeTrue())
			Expect(pod.Get("containers").Array()).To(HaveLen(1))

			controller := pod.Get("containers.#(name==deckhouse)")
			Expect(controller.Exists()).To(BeTrue())
			bind := controller.Get("env.#(name==ADDON_OPERATOR_LISTEN_ADDRESS)")
			Expect(bind.Get("value").String()).To(BeEmpty())
			Expect(bind.Get("valueFrom.fieldRef.fieldPath").String()).To(Equal("status.podIP"))
			Expect(controller.Get("env.#(name==ADDON_OPERATOR_LISTEN_PORT).value").String()).To(Equal("4222"))
			podIP := controller.Get("env.#(name==DECKHOUSE_POD_IP)")
			Expect(podIP.Get("valueFrom.fieldRef.fieldPath").String()).To(Equal("status.podIP"))
			Expect(podIP.Get("value").Exists()).To(BeFalse())
			Expect(controller.Get("env.#(name==DECKHOUSE_ENABLE_PROTECTED_CONTROLLER_API).value").String()).To(Equal("true"))
			Expect(controller.Get("readinessProbe.httpGet").String()).To(MatchJSON(`{
				"host": "",
				"path": "/readyz",
				"port": 4222,
				"scheme": "HTTPS"
			}`))

			Expect(controller.Get("ports.#(name==debug-https).containerPort").Int()).To(Equal(int64(9652)))
			Expect(controller.Get("env.#(name==DEBUG_HTTP_SERVER_ADDR).value").String()).To(Equal("[$(DECKHOUSE_POD_IP)]:9652"))
			Expect(controller.Get("ports.#(containerPort==4204)").Exists()).To(BeFalse())
		}
	})

	// A policy for a container that the Pod does not have fails the module lint.
	It("lets the VPA manage only the controller container", func() {
		f.ValuesSet("global.clusterIsBootstrapped", true)
		f.HelmRender(WithAPIVersions("autoscaling.k8s.io/v1/VerticalPodAutoscaler"))
		Expect(f.RenderError).NotTo(HaveOccurred())

		policies := f.KubernetesResource("VerticalPodAutoscaler", "d8-system", "deckhouse").
			Field("spec.resourcePolicy.containerPolicies").Array()
		Expect(policies).To(HaveLen(1))
		Expect(policies[0].Get("containerName").String()).To(Equal("deckhouse"))
	})

	It("uses the Pod IP after Helm adopts the bootstrap Deployment", func() {
		render(false)
		controller := adoptBootstrapDeployment(f.KubernetesResource("Deployment", "d8-system", "deckhouse"))

		bind := controller.Get("env.#(name==ADDON_OPERATOR_LISTEN_ADDRESS)")
		Expect(bind.Get("value").String()).To(BeEmpty())
		Expect(bind.Get("valueFrom.fieldRef.fieldPath").String()).To(Equal("status.podIP"))

		probe := controller.Get("readinessProbe.httpGet")
		Expect(probe.Exists()).To(BeTrue())
		Expect(probe.Get("host").String()).To(BeEmpty())
		Expect(probe.Get("path").String()).To(Equal("/readyz"))
		Expect(probe.Get("port").Int()).To(Equal(int64(4222)))
		Expect(probe.Get("scheme").String()).To(Equal("HTTPS"))
	})

	It("exposes the leader API and grants debug access with a role", func() {
		render(true)
		service := f.KubernetesResource("Service", "d8-system", "deckhouse-leader")
		Expect(service.Field("spec.selector").String()).To(MatchJSON(`{
			"app": "deckhouse", "leader": "true"
		}`))
		Expect(service.Field("spec.publishNotReadyAddresses").Bool()).To(BeTrue())
		Expect(service.Field("spec.ports.#(name==controller-api)").String()).To(MatchJSON(`{
			"name": "controller-api", "port": 4222, "targetPort": "self", "protocol": "TCP", "appProtocol": "https"
		}`))

		role := f.KubernetesResource("Role", "d8-system", "access-to-deckhouse-debug")
		Expect(role.Exists()).To(BeTrue())
		Expect(role.Field("rules").String()).To(MatchJSON(`[{
			"apiGroups": ["apps"],
			"resources": ["deployments/http"],
			"resourceNames": ["debugSrv"],
			"verbs": ["get"]
		}]`))
	})
})
