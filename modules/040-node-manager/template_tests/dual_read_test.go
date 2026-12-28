// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package template_tests

import (
	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	. "github.com/deckhouse/deckhouse/testing/helm"
)

var _ = Describe("Module :: node-manager :: InfraProvider MCM dual read", func() {
	f := SetupHelmConfig(``)

	BeforeEach(func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+`
internal:
  capiControllerManagerWebhookCert:
    ca: string
    key: string
    crt: string
  capsControllerManagerWebhookCert:
    ca: string
    key: string
    crt: string
  nodeControllerWebhookCert:
    ca: string
    key: string
    crt: string
  machineControllerManagerEnabled: true
  mcmEnabled: true
  machineSafetyOrphanVMsPeriod: 17m
  cloudProvider:
    type: yandex
    instanceClassKind: YandexInstanceClass
    instanceClassAPIVersion: deckhouse.io/v1
    mcmMachineClassKind: YandexMachineClass
`)
		setBashibleAPIServerTLSValues(f)
		f.HelmRender()
	})

	It("renders MCM without any legacy provider credentials in values", func() {
		Expect(f.RenderError).NotTo(HaveOccurred())
		deployment := f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "machine-controller-manager")
		Expect(deployment.Exists()).To(BeTrue())
		argResults := deployment.Field("spec.template.spec.containers.0.args").Array()

		args := make([]string, 0, len(argResults))
		for _, arg := range argResults {
			args = append(args, arg.String())
		}

		Expect(args).To(ContainElement(`--cloud-provider="yandex"`))
		Expect(args).To(ContainElement("--machine-safety-orphan-vms-period=17m"))
	})
})
