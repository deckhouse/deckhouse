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

/*

User-stories:
1. There are module settings. They must be exported via Secret d8-node-manager-cloud-provider.
2. There are applications which must be deployed — cloud-controller-manager, yandex-csi.

*/

package template_tests

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"text/template"

	"github.com/Masterminds/sprig/v3"
	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	"sigs.k8s.io/yaml"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/normalize"

	"github.com/deckhouse/deckhouse/go_lib/k8sversions"
	. "github.com/deckhouse/deckhouse/testing/helm"
	"github.com/deckhouse/deckhouse/testing/library/object_store"
	"github.com/deckhouse/deckhouse/testing/webhooks/validationwebhook"
)

func Test(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "")
}

const providerID = "yandex"
const nameLabelKey = "cloud-provider\\.deckhouse\\.io/name"
const registrationLabelKey = "cloud-provider\\.deckhouse\\.io/registration"
const ephemeralNodesTemplatesLabelKey = "cloud-provider\\.deckhouse\\.io/ephemeral-nodes-templates"
const bashibleLabelKey = "cloud-provider\\.deckhouse\\.io/bashible"

// fake *-crd modules are required for backward compatibility with lib_helm library
// TODO: remove fake crd modules
var globalValues = `
  clusterIsBootstrapped: true
  enabledModules: ["vertical-pod-autoscaler", "vertical-pod-autoscaler-crd", "cloud-provider-yandex", "operator-prometheus", "operator-prometheus-crd", "prometheus", "prometheus-crd"]
  clusterConfiguration:
    apiVersion: deckhouse.io/v1
    cloud:
      prefix: sandbox
      provider: Yandex
    clusterDomain: cluster.local
    clusterType: Cloud
    defaultCRI: Containerd
    kind: ClusterConfiguration
    kubernetesVersion: "` + k8sversions.Default().MajorMinor + `"
    podSubnetCIDR: 10.111.0.0/16
    podSubnetNodeCIDRPrefix: "24"
    serviceSubnetCIDR: 10.222.0.0/16
  modules:
    placement: {}
  discovery:
    d8SpecificNodeCountByRole:
      worker: 1
      master: 3
    podSubnet: 10.0.1.0/16
    kubernetesVersion: ` + k8sversions.Default().Full + `
    clusterUUID: 3b5058e1-e93a-4dfa-be32-395ef4b3da45
`

// The ModuleConfig v2 settings schema is extended into the module values schema,
// so provider and nodes are required here even though hooks fill them at runtime.
const moduleValues = `
  provider:
    parameters:
      cloudID: test
      folderID: myfoldid
  nodes:
    parameters:
      layout: WithNATInstance
      nodeNetworkCIDR: 10.100.0.1/24
      sshPublicKey: mysshkey
      labels:
        test: test
  ccm:
    parameters:
      additionalExternalNetworkIDs:
      - enp-external-1
      - enp-external-2
  storage:
    parameters: {}
  internal:
    credentialSecrets:
      d8-credentials:
        authScheme: ServiceAccount
        secret: '{"my": "json"}'
    instanceClassDefaults:
      imageID: test
    validationWebhookCert:
      crt: webhook-crt
      key: webhook-key
      ca: webhook-ca
    capyControllerManagerWebhookCert:
      crt: capy-crt
      key: capy-key
      ca: capy-ca
    storageClasses:
    - name: network-hdd
      type: network-hdd
    - name: network-ssd
      type: network-ssd
    - name: network-ssd-nonreplicated
      type: network-ssd-nonreplicated
    - name: network-ssd-64k
      type: network-ssd
      blockSize: 64Ki
    providerDiscoveryData:
      apiVersion: deckhouse.io/v1
      kind: YandexCloudDiscoveryData
      zones: ["zonea", "zoneb"]
      zoneToSubnetIdMap:
        zonea: aaa
        zoneb: bbb
      defaultLbTargetGroupNetworkId: deftarggroupnetid
      internalNetworkIDs: ["id1", "id2"]
      # false, because nodes.parameters.layout above is WithNATInstance: candi only sets this
      # for the without-nat layout, and templates/_helpers.tpl derives it from the layout.
      shouldAssignPublicIPAddress: false
      routeTableID: testest
      region: myreg
      natInstanceName: ""
`

const tolerationsAnyNodeWithUninitialized = `
- key: node-role.kubernetes.io/master
- key: node-role.kubernetes.io/control-plane
- key: node.deckhouse.io/etcd-arbiter
- key: dedicated.deckhouse.io
  operator: "Exists"
- key: dedicated
  operator: "Exists"
- key: DeletionCandidateOfClusterAutoscaler
- key: ToBeDeletedByClusterAutoscaler
- effect: NoSchedule
  key: node.deckhouse.io/bashible-uninitialized
  operator: Exists
- effect: NoSchedule
  key: node.deckhouse.io/uninitialized
  operator: Exists
- key: ToBeDeletedTaint
  operator: Exists
- effect: NoSchedule
  key: node.deckhouse.io/csi-not-bootstrapped
  operator: Exists
- key: node.kubernetes.io/not-ready
- key: node.kubernetes.io/out-of-disk
- key: node.kubernetes.io/memory-pressure
- key: node.kubernetes.io/disk-pressure
- key: node.kubernetes.io/pid-pressure
- key: node.kubernetes.io/unreachable
- key: node.kubernetes.io/network-unavailable`

const moduleNamespace = "d8-cloud-provider-yandex"

// envValue pulls one environment variable out of the first container of a workload.
func envValue(resource object_store.KubeObject, name string) (string, bool) {
	for _, env := range resource.Field("spec.template.spec.containers.0.env").Array() {
		if env.Get("name").String() == name {
			return env.Get("value").String(), true
		}
	}
	return "", false
}

// envSecretRef pulls one secretKeyRef-backed environment variable out of the first container
// of a workload, returning the referenced Secret name and key.
func envSecretRef(resource object_store.KubeObject, name string) (secretName string, secretKey string, found bool) {
	for _, env := range resource.Field("spec.template.spec.containers.0.env").Array() {
		if env.Get("name").String() == name {
			ref := env.Get("valueFrom.secretKeyRef")
			return ref.Get("name").String(), ref.Get("key").String(), true
		}
	}
	return "", "", false
}

// modulesImagesWithout copies the shared image digests and drops one image of this module,
// so the "image is not built in this edition" branch can be exercised. GetModulesImages
// hands out the package-level library.DefaultImagesDigests map, which must not be mutated:
// every other spec in the suite reads it too.
func modulesImagesWithout(imageName string) map[string]interface{} {
	images := GetModulesImages()

	digests := map[string]interface{}{}
	for module, moduleImages := range images["digests"].(map[string]interface{}) {
		if module != "cloudProviderYandex" {
			digests[module] = moduleImages
			continue
		}

		kept := map[string]interface{}{}
		for name, digest := range moduleImages.(map[string]interface{}) {
			if name == imageName {
				continue
			}
			kept[name] = digest
		}
		digests[module] = kept
	}

	images["digests"] = digests

	return images
}

// registrationYandexValues decodes the provider-specific blob of a registration Secret.
func registrationYandexValues(resource object_store.KubeObject) string {
	decoded, err := base64.StdEncoding.DecodeString(resource.Field("data.yandex").String())
	Expect(err).ShouldNot(HaveOccurred())
	return string(decoded)
}

// registrationField decodes one base64-encoded JSON field of a registration Secret.
func registrationField(resource object_store.KubeObject, field string, out interface{}) {
	decoded, err := base64.StdEncoding.DecodeString(resource.Field("data." + field).String())
	Expect(err).ShouldNot(HaveOccurred())
	Expect(json.Unmarshal(decoded, out)).To(Succeed())
}

var _ = Describe("Module :: cloud-provider-yandex :: helm template ::", func() {
	f := SetupHelmConfig(``)

	BeforeEach(func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("cloudProviderYandex", moduleValues)
	})

	Context("Yandex exporter", func() {
		assertExporterDeploymentSecret := func(h *Config, exists bool) {
			deployment := h.KubernetesResource("Deployment", moduleNamespace, "cloud-metrics-exporter")
			Expect(deployment.Exists()).To(Equal(exists))

			secret := h.KubernetesResource("Secret", moduleNamespace, "cloud-metrics-exporter-app-creds")
			Expect(secret.Exists()).To(Equal(exists))
			if exists {
				Expect(secret.Field("data.api-key").String()).To(Equal("YXBpLWtleQ=="))
				Expect(secret.Field("data.folder-id").String()).To(Equal("bXlmb2xkaWQ="))
			}

			pdb := h.KubernetesResource("PodDisruptionBudget", moduleNamespace, "cloud-metrics-exporter")
			Expect(pdb.Exists()).To(Equal(exists))
		}

		assertDeployNatInstanceMonitoring := func(h *Config, exists bool) {
			prometheusRuleExists := h.KubernetesResource("PrometheusRule", moduleNamespace, "cloud-provider-yandex-nat-instance").Exists()
			grafanaDashboardExists := h.KubernetesResource("GrafanaDashboardDefinition", "", "d8-cloud-provider-yandex-kubernetes-cluster-nat-instance").Exists()
			monitor := h.KubernetesResource("PodMonitor", "d8-monitoring", "yandex-nat-instance-metrics")

			Expect(monitor.Exists()).To(Equal(exists))
			Expect(prometheusRuleExists).To(BeTrue())
			Expect(grafanaDashboardExists).To(Equal(exists))
		}

		Context("monitoring api-key does not set", func() {
			BeforeEach(func() {
				f.ValuesSet("cloudProviderYandex.internal.providerDiscoveryData.monitoringAPIKey", "")
			})

			Context("without NAT-instance", func() {
				BeforeEach(func() {
					f.HelmRender()
				})

				It("Should not create deployment with exporter and secret with creds for exporter", func() {
					Expect(f.RenderError).ShouldNot(HaveOccurred())

					assertExporterDeploymentSecret(f, false)
				})

				It("Should not deploy monitor, prometheus rules and grafana dashboard for nat instance", func() {
					Expect(f.RenderError).ShouldNot(HaveOccurred())

					assertDeployNatInstanceMonitoring(f, false)
				})
			})

			Context("with NAT-instance", func() {
				BeforeEach(func() {
					f.ValuesSet("cloudProviderYandex.internal.providerDiscoveryData.natInstanceName", "cluster-nat-instance")
					f.HelmRender()
				})

				It("Should not create deployment with exporter and secret with creds for exporter", func() {
					Expect(f.RenderError).ShouldNot(HaveOccurred())

					assertExporterDeploymentSecret(f, false)
				})

				It("Should not deploy monitor, prometheus rules and grafana dashboard for nat instance", func() {
					Expect(f.RenderError).ShouldNot(HaveOccurred())

					assertDeployNatInstanceMonitoring(f, false)
				})
			})
		})

		Context("monitoring api-key sets", func() {
			BeforeEach(func() {
				f.ValuesSet("cloudProviderYandex.internal.providerDiscoveryData.monitoringAPIKey", "api-key")
			})

			Context("without NAT-instance", func() {
				BeforeEach(func() {
					f.HelmRender()
				})

				It("Should create deployment with exporter and secret with creds for exporter", func() {
					Expect(f.RenderError).ShouldNot(HaveOccurred())

					assertExporterDeploymentSecret(f, true)
				})

				It("Should not deploy monitor, prometheus rules and grafana dashboard for nat instance", func() {
					Expect(f.RenderError).ShouldNot(HaveOccurred())

					assertDeployNatInstanceMonitoring(f, false)
				})
			})

			Context("with NAT-instance", func() {
				BeforeEach(func() {
					f.ValuesSet("cloudProviderYandex.internal.providerDiscoveryData.natInstanceName", "cluster-nat-instance")
					f.HelmRender()
				})

				It("Should create deployment with exporter and secret with creds for exporter", func() {
					Expect(f.RenderError).ShouldNot(HaveOccurred())

					assertExporterDeploymentSecret(f, true)
				})

				It("Should deploy monitor, prometheus rules and grafana dashboard for nat instance", func() {
					Expect(f.RenderError).ShouldNot(HaveOccurred())

					assertDeployNatInstanceMonitoring(f, true)
				})

				It("Should keep the exporter VPA while vertical-pod-autoscaler is enabled", func() {
					Expect(f.RenderError).ShouldNot(HaveOccurred())

					Expect(f.KubernetesResource("VerticalPodAutoscaler", moduleNamespace, "cloud-metrics-exporter").Exists()).To(BeTrue())
				})
			})

			Context("with NAT-instance and vertical-pod-autoscaler disabled", func() {
				BeforeEach(func() {
					f.ValuesSet("cloudProviderYandex.internal.providerDiscoveryData.natInstanceName", "cluster-nat-instance")
					f.ValuesSetFromYaml("global.enabledModules", `["cloud-provider-yandex", "operator-prometheus", "operator-prometheus-crd"]`)
					f.HelmRender()
				})

				It("Should drop the VPA and inline the resource requests instead", func() {
					Expect(f.RenderError).ShouldNot(HaveOccurred())

					Expect(f.KubernetesResource("VerticalPodAutoscaler", moduleNamespace, "cloud-metrics-exporter").Exists()).To(BeFalse())

					deployment := f.KubernetesResource("Deployment", moduleNamespace, "cloud-metrics-exporter")
					Expect(deployment.Field("spec.template.spec.containers.0.resources.requests.cpu").String()).To(Equal("10m"))
					Expect(deployment.Field("spec.template.spec.containers.0.resources.requests.memory").String()).To(Equal("25Mi"))
				})
			})

			Context("with NAT-instance and operator-prometheus disabled", func() {
				BeforeEach(func() {
					f.ValuesSet("cloudProviderYandex.internal.providerDiscoveryData.natInstanceName", "cluster-nat-instance")
					f.ValuesSetFromYaml("global.enabledModules", `["vertical-pod-autoscaler", "vertical-pod-autoscaler-crd", "cloud-provider-yandex"]`)
					f.HelmRender()
				})

				It("Should not create the PodMonitor", func() {
					Expect(f.RenderError).ShouldNot(HaveOccurred())

					Expect(f.KubernetesResource("PodMonitor", "d8-monitoring", "yandex-nat-instance-metrics").Exists()).To(BeFalse())
				})
			})
		})
	})

	Context("Yandex", func() {
		BeforeEach(func() {
			f.HelmRender()
		})

		It("Everything must render properly", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			namespace := f.KubernetesGlobalResource("Namespace", moduleNamespace)
			registrySecret := f.KubernetesResource("Secret", moduleNamespace, "deckhouse-registry")

			csiDriver := f.KubernetesGlobalResource("CSIDriver", "yandex.csi.flant.com")
			csiControllerSS := f.KubernetesResource("Deployment", moduleNamespace, "csi-controller")
			csiNodeDS := f.KubernetesResource("DaemonSet", moduleNamespace, "csi-node")
			csiControllerSA := f.KubernetesResource("ServiceAccount", moduleNamespace, "csi")
			csiProvisionerCR := f.KubernetesGlobalResource("ClusterRole", "d8:cloud-provider-yandex:csi:controller:external-provisioner")
			csiProvisionerCRB := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:cloud-provider-yandex:csi:controller:external-provisioner")
			csiExternalAttacherCR := f.KubernetesGlobalResource("ClusterRole", "d8:cloud-provider-yandex:csi:controller:external-attacher")
			csiExternalAttacherCRB := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:cloud-provider-yandex:csi:controller:external-attacher")
			csiExternalResizerCR := f.KubernetesGlobalResource("ClusterRole", "d8:cloud-provider-yandex:csi:controller:external-resizer")
			csiExternalResizerCRB := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:cloud-provider-yandex:csi:controller:external-resizer")
			csiCredentials := f.KubernetesResource("Secret", moduleNamespace, "csi-credentials")
			csiHDDSC := f.KubernetesGlobalResource("StorageClass", "network-hdd")
			csiSSDSC := f.KubernetesGlobalResource("StorageClass", "network-ssd")
			csiSSDSCNonReplicated := f.KubernetesGlobalResource("StorageClass", "network-ssd-nonreplicated")
			csiSSDSCCustomBlockSize := f.KubernetesGlobalResource("StorageClass", "network-ssd-64k")

			ccmSA := f.KubernetesResource("ServiceAccount", moduleNamespace, "cloud-controller-manager")
			ccmCR := f.KubernetesGlobalResource("ClusterRole", "d8:cloud-provider-yandex:cloud-controller-manager")
			ccmCRB := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:cloud-provider-yandex:cloud-controller-manager")
			ccmVPA := f.KubernetesResource("VerticalPodAutoscaler", moduleNamespace, "cloud-controller-manager")
			ccmDeploy := f.KubernetesResource("Deployment", moduleNamespace, "cloud-controller-manager")
			ccmSecret := f.KubernetesResource("Secret", moduleNamespace, "cloud-controller-manager")

			userAuthzUser := f.KubernetesGlobalResource("ClusterRole", "d8:user-authz:cloud-provider-yandex:user")
			userAuthzClusterAdmin := f.KubernetesGlobalResource("ClusterRole", "d8:user-authz:cloud-provider-yandex:cluster-admin")

			cddDeployment := f.KubernetesResource("Deployment", moduleNamespace, "cloud-data-discoverer")

			Expect(namespace.Exists()).To(BeTrue())
			Expect(registrySecret.Exists()).To(BeTrue())
			Expect(userAuthzUser.Exists()).To(BeTrue())
			Expect(userAuthzClusterAdmin.Exists()).To(BeTrue())
			Expect(userAuthzUser.Field("rules").String()).To(MatchYAML(`
- apiGroups:
  - deckhouse.io
  resources:
  - yandexinstanceclasses
  verbs:
  - get
  - list
  - watch`))
			Expect(userAuthzClusterAdmin.Field("rules").String()).To(MatchYAML(`
- apiGroups:
  - deckhouse.io
  resources:
  - yandexinstanceclasses
  verbs:
  - create
  - delete
  - deletecollection
  - patch
  - update`))

			// user story #1
			providerRegistrationSecret := f.KubernetesResource("Secret", "kube-system", "d8-node-manager-cloud-provider")
			Expect(providerRegistrationSecret.Exists()).To(BeTrue())
			Expect(providerRegistrationSecret.Field(fmt.Sprintf("metadata.labels.%s", registrationLabelKey)).String()).To(Equal(""))
			Expect(providerRegistrationSecret.Field(fmt.Sprintf("metadata.labels.%s", nameLabelKey)).String()).To(Equal(providerID))

			providerSpecificRegistrationSecret := f.KubernetesResource("Secret", "kube-system", fmt.Sprintf("d8-node-manager-cloud-provider-%s", providerID))
			Expect(providerSpecificRegistrationSecret.Exists()).To(BeTrue())
			Expect(providerSpecificRegistrationSecret.Field(fmt.Sprintf("metadata.labels.%s", registrationLabelKey)).String()).To(Equal(""))
			Expect(providerSpecificRegistrationSecret.Field(fmt.Sprintf("metadata.labels.%s", nameLabelKey)).String()).To(Equal(providerID))

			expectedProviderRegistrationJSON := `{
          "folderID": "myfoldid",
          "region": "myreg",
          "serviceAccountJSON": "{\"my\": \"json\"}",
          "sshKey": "mysshkey",
          "zoneToSubnetIdMap": {
            "zonea": "aaa",
            "zoneb": "bbb"
          },
          "shouldAssignPublicIPAddress": false,
          "labels": {"test": "test"},
		  "nodeNetworkCIDR": "10.100.0.1/24",
		  "instanceClassDefaults": {
			  "imageID": "test"
		  }
        }`

			Expect(registrationYandexValues(providerRegistrationSecret)).To(MatchJSON(expectedProviderRegistrationJSON))
			Expect(registrationYandexValues(providerSpecificRegistrationSecret)).To(MatchJSON(expectedProviderRegistrationJSON))

			providerSpecificMCMSecret := f.KubernetesResource("Secret", "kube-system", fmt.Sprintf("d8-cloud-provider-%s-mcm", providerID))
			Expect(providerSpecificMCMSecret.Exists()).To(BeTrue())
			Expect(providerSpecificMCMSecret.Field(fmt.Sprintf("metadata.labels.%s", ephemeralNodesTemplatesLabelKey)).String()).To(Equal("mcm"))
			Expect(providerSpecificMCMSecret.Field(fmt.Sprintf("metadata.labels.%s", nameLabelKey)).String()).To(Equal(providerID))
			providerSpecificMCMSecretData := providerSpecificMCMSecret.Field("data").Map()
			Expect(providerSpecificMCMSecretData).To(Not(BeEmpty()))
			Expect(len(providerSpecificMCMSecretData) >= 1).To(BeTrue())
			Expect(len(providerSpecificMCMSecretData["config-for-machine-controller-manager.yaml"].String()) > 0).To(BeTrue())

			providerSpecificCAPISecret := f.KubernetesResource("Secret", "kube-system", fmt.Sprintf("d8-cloud-provider-%s-capi", providerID))
			Expect(providerSpecificCAPISecret.Exists()).To(BeTrue())
			Expect(providerSpecificCAPISecret.Field(fmt.Sprintf("metadata.labels.%s", ephemeralNodesTemplatesLabelKey)).String()).To(Equal("capi"))

			providerSpecificBashibleStepsSecret := f.KubernetesResource("Secret", "kube-system", fmt.Sprintf("d8-cloud-provider-%s-bashible-steps", providerID))
			Expect(providerSpecificBashibleStepsSecret.Exists()).To(BeTrue())
			Expect(providerSpecificBashibleStepsSecret.Field(fmt.Sprintf("metadata.labels.%s", bashibleLabelKey)).String()).To(Equal("steps"))
			Expect(providerSpecificBashibleStepsSecret.Field(fmt.Sprintf("metadata.labels.%s", nameLabelKey)).String()).To(Equal(providerID))
			providerSpecificBashibleStepsSecretData := providerSpecificBashibleStepsSecret.Field("data").Map()
			Expect(len(providerSpecificBashibleStepsSecretData) >= 1).To(BeTrue())
			Expect(len(providerSpecificBashibleStepsSecretData["000_set_cloud_variables.sh.tpl"].String()) > 0).To(BeTrue())

			providerSpecificBashibleBootstrapSecret := f.KubernetesResource("Secret", "kube-system", fmt.Sprintf("d8-cloud-provider-%s-bashible-bootstrap", providerID))
			Expect(providerSpecificBashibleBootstrapSecret.Exists()).To(BeTrue())
			Expect(providerSpecificBashibleBootstrapSecret.Field(fmt.Sprintf("metadata.labels.%s", bashibleLabelKey)).String()).To(Equal("bootstrap"))
			Expect(providerSpecificBashibleBootstrapSecret.Field(fmt.Sprintf("metadata.labels.%s", nameLabelKey)).String()).To(Equal(providerID))
			providerSpecificBashibleBootstrapSecretData := providerSpecificBashibleBootstrapSecret.Field("data").Map()
			Expect(len(providerSpecificBashibleBootstrapSecretData) >= 1).To(BeTrue())
			Expect(len(providerSpecificBashibleBootstrapSecretData["bootstrap-networks.sh.tpl"].String()) > 0).To(BeTrue())

			// user story #2
			Expect(csiDriver.Exists()).To(BeTrue())
			Expect(csiControllerSS.Exists()).To(BeTrue())
			Expect(csiControllerSS.Field("spec.template.spec.containers.0.args").String()).ToNot(ContainSubstring("--enable-capacity"))
			Expect(csiControllerSS.Field("spec.template.spec.containers.0.args").String()).ToNot(ContainSubstring("--capacity-ownerref-level=2"))
			Expect(csiControllerSS.Field("spec.template.spec.dnsPolicy").String()).To(Equal("ClusterFirstWithHostNet"))
			Expect(csiNodeDS.Exists()).To(BeTrue())
			Expect(csiNodeDS.Field("spec.template.spec.dnsPolicy").String()).To(Equal("ClusterFirstWithHostNet"))
			Expect(csiNodeDS.Field("spec.template.spec.serviceAccountName").String()).To(Equal("csi"))
			Expect(csiControllerSA.Exists()).To(BeTrue())
			Expect(csiProvisionerCR.Exists()).To(BeTrue())
			Expect(csiProvisionerCRB.Exists()).To(BeTrue())
			Expect(csiExternalAttacherCR.Exists()).To(BeTrue())
			Expect(csiExternalAttacherCRB.Exists()).To(BeTrue())
			Expect(csiExternalResizerCR.Exists()).To(BeTrue())
			Expect(csiExternalResizerCRB.Exists()).To(BeTrue())
			Expect(csiCredentials.Exists()).To(BeTrue())
			Expect(csiHDDSC.Exists()).To(BeTrue())
			Expect(csiSSDSC.Exists()).To(BeTrue())
			Expect(csiSSDSCNonReplicated.Exists()).To(BeTrue())
			Expect(csiSSDSCCustomBlockSize.Exists()).To(BeTrue())

			Expect(csiSSDSC.Field("parameters").String()).To(MatchYAML(`
typeID: network-ssd
`))
			Expect(csiSSDSCCustomBlockSize.Field("parameters").String()).To(MatchYAML(`
typeID: network-ssd
blockSize: "64Ki"
`))

			// The credentials of every workload come from the credential Secret, not from
			// the retired providerClusterConfiguration.
			Expect(csiCredentials.Field("data.serviceAccountJSON").String()).To(Equal(base64.StdEncoding.EncodeToString([]byte(`{"my": "json"}`))))
			Expect(ccmSecret.Field("data.service-acount-json").String()).To(Equal(base64.StdEncoding.EncodeToString([]byte(`{"my": "json"}`))))
			Expect(f.KubernetesResource("Secret", moduleNamespace, "yandex-credentials-capy").Field("data.key").String()).
				To(Equal(base64.StdEncoding.EncodeToString([]byte(`{"my": "json"}`))))

			Expect(csiHDDSC.Field("metadata.annotations").String()).To(MatchYAML(`
storageclass.kubernetes.io/is-default-class: "true"
`))

			Expect(ccmSA.Exists()).To(BeTrue())
			Expect(ccmCR.Exists()).To(BeTrue())
			Expect(ccmCRB.Exists()).To(BeTrue())
			Expect(ccmVPA.Exists()).To(BeTrue())
			Expect(ccmDeploy.Exists()).To(BeTrue())
			Expect(ccmSecret.Exists()).To(BeTrue())

			// The folder ID and the external network IDs come from ModuleConfig v2 settings,
			// not from the v1 root paths.
			folderID, found := envValue(ccmDeploy, "YANDEX_CLOUD_FOLDER_ID")
			Expect(found).To(BeTrue())
			Expect(folderID).To(Equal("myfoldid"))

			externalNetworkIDs, found := envValue(ccmDeploy, "YANDEX_CLOUD_EXTERNAL_NETWORK_IDS")
			Expect(found).To(BeTrue())
			Expect(externalNetworkIDs).To(Equal("enp-external-1,enp-external-2"))

			Expect(cddDeployment.Exists()).To(BeTrue())
			Expect(cddDeployment.Field("spec.template.spec.dnsPolicy").String()).To(Equal("ClusterFirstWithHostNet"))
			Expect(cddDeployment.Field("spec.template.spec.tolerations").String()).To(MatchYAML(tolerationsAnyNodeWithUninitialized))

			cddFolderID, found := envValue(cddDeployment, "YC_FOLDER_ID")
			Expect(found).To(BeTrue())
			Expect(cddFolderID).To(Equal("myfoldid"))
		})
	})

	Context("ConversionWebhook", func() {
		_, thisFile, _, _ := runtime.Caller(0)
		moduleDir := filepath.Join(filepath.Dir(thisFile), "..")

		BeforeEach(func() {
			f.HelmRender()
		})

		It("Should render the yandexinstanceclasses conversion from webhooks/conversion", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			webhook := f.KubernetesGlobalResource("ConversionWebhook", "yandexinstanceclasses.deckhouse.io")
			Expect(webhook.Exists()).To(BeTrue())
			conversions := webhook.Field("conversions").Array()
			Expect(conversions).To(HaveLen(2))
			for i, step := range [][2]string{{"v1alpha1", "v1"}, {"v1", "v1alpha1"}} {
				Expect(conversions[i].Get("from").String()).To(Equal(step[0]))
				Expect(conversions[i].Get("to").String()).To(Equal(step[1]))
			}
			// The first step carries the methods of both; webhook-operator pastes all handlers into one class.
			Expect(validationwebhook.HandlerMatchesFiles(moduleDir, conversions[0].Get("handler.python").String(),
				"webhooks/conversion/yandex_instance_class.py")).To(Succeed())
			Expect(conversions[1].Get("handler.python").String()).To(BeEmpty())
		})
	})

	Context("Registration Secret", func() {
		Context("with an empty sshPublicKey", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("cloudProviderYandex.nodes.parameters", "\nlayout: WithNATInstance\nnodeNetworkCIDR: 10.100.0.1/24\nsshPublicKey: \"\"\nlabels:\n  test: test\n")
				f.HelmRender()
			})

			It("omits both the top-level key and the provider-specific one", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				secret := f.KubernetesResource("Secret", "kube-system", "d8-node-manager-cloud-provider")
				Expect(secret.Field("data.sshPublicKey").Exists()).To(BeFalse())
				Expect(registrationYandexValues(secret)).ShouldNot(ContainSubstring("sshKey"))
			})
		})

		Context("without a credential Secret", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("cloudProviderYandex.internal.credentialSecrets", `{}`)
				f.HelmRender()
			})

			It("omits serviceAccountJSON and renders empty credentials for the workloads", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				secret := f.KubernetesResource("Secret", "kube-system", "d8-node-manager-cloud-provider")
				Expect(registrationYandexValues(secret)).ShouldNot(ContainSubstring("serviceAccountJSON"))

				Expect(f.KubernetesResource("Secret", moduleNamespace, "cloud-controller-manager").Field("data.service-acount-json").String()).To(Equal(""))
				Expect(f.KubernetesResource("Secret", moduleNamespace, "csi-credentials").Field("data.serviceAccountJSON").String()).To(Equal(""))
			})
		})

		Context("without node labels", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("cloudProviderYandex.nodes.parameters", `
layout: WithNATInstance
nodeNetworkCIDR: 10.100.0.1/24
sshPublicKey: mysshkey
labels: {}
`)
				f.HelmRender()
			})

			It("falls back to an empty label map", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				secret := f.KubernetesResource("Secret", "kube-system", "d8-node-manager-cloud-provider")
				Expect(registrationYandexValues(secret)).To(ContainSubstring(`"labels":{}`))
			})
		})

		Context("without an instance class default image", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("cloudProviderYandex.internal.instanceClassDefaults", `{}`)
				f.HelmRender()
			})

			It("still emits the key so node-manager can dereference it", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				secret := f.KubernetesResource("Secret", "kube-system", "d8-node-manager-cloud-provider")
				Expect(registrationYandexValues(secret)).To(ContainSubstring(`"instanceClassDefaults":{"imageID":""}`))
			})
		})
	})

	Context("CNI Secret", func() {
		Context("without cniSecretData", func() {
			BeforeEach(func() {
				f.HelmRender()
			})

			It("defaults to cilium in VXLAN mode", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				secret := f.KubernetesResource("Secret", "kube-system", "d8-cni-configuration")
				Expect(secret.Exists()).To(BeTrue())

				cni, err := base64.StdEncoding.DecodeString(secret.Field("data.cni").String())
				Expect(err).ShouldNot(HaveOccurred())
				Expect(string(cni)).To(Equal("cilium"))

				cilium, err := base64.StdEncoding.DecodeString(secret.Field("data.cilium").String())
				Expect(err).ShouldNot(HaveOccurred())
				Expect(string(cilium)).To(MatchJSON(`{"mode": "VXLAN", "masqueradeMode": "BPF"}`))
			})
		})

		Context("with cniSecretData", func() {
			BeforeEach(func() {
				// "cni: simple-bridge"
				f.ValuesSet("cloudProviderYandex.internal.cniSecretData", base64.StdEncoding.EncodeToString([]byte("cni: c2ltcGxlLWJyaWRnZQ==")))
				f.HelmRender()
			})

			It("uses the stored data verbatim", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				secret := f.KubernetesResource("Secret", "kube-system", "d8-cni-configuration")
				cni, err := base64.StdEncoding.DecodeString(secret.Field("data.cni").String())
				Expect(err).ShouldNot(HaveOccurred())
				Expect(string(cni)).To(Equal("simple-bridge"))
				Expect(secret.Field("data.cilium").Exists()).To(BeFalse())
			})
		})
	})

	Context("Disabled sections", func() {
		Context("nodes.disabled", func() {
			BeforeEach(func() {
				f.ValuesSet("cloudProviderYandex.nodes.disabled", true)
				f.HelmRender()
			})

			It("drops the CCM and the CAPI controller but keeps storage", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				Expect(f.KubernetesResource("Deployment", moduleNamespace, "cloud-controller-manager").Exists()).To(BeFalse())
				Expect(f.KubernetesResource("ServiceAccount", moduleNamespace, "cloud-controller-manager").Exists()).To(BeFalse())
				Expect(f.KubernetesResource("Deployment", moduleNamespace, "capy-controller-manager").Exists()).To(BeFalse())
				Expect(f.KubernetesResource("Secret", moduleNamespace, "yandex-credentials-capy").Exists()).To(BeFalse())

				// cloud-data-discoverer reads this Secret, so it survives a disabled CCM.
				Expect(f.KubernetesResource("Secret", moduleNamespace, "cloud-controller-manager").Exists()).To(BeTrue())

				Expect(f.KubernetesResource("Deployment", moduleNamespace, "csi-controller").Exists()).To(BeTrue())
				Expect(f.KubernetesGlobalResource("StorageClass", "network-hdd").Exists()).To(BeTrue())
			})
		})

		Context("ccm.disabled", func() {
			BeforeEach(func() {
				f.ValuesSet("cloudProviderYandex.ccm.disabled", true)
				f.HelmRender()
			})

			It("drops the CCM Deployment but keeps the CAPI controller and storage", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				Expect(f.KubernetesResource("Deployment", moduleNamespace, "cloud-controller-manager").Exists()).To(BeFalse())
				Expect(f.KubernetesResource("ServiceAccount", moduleNamespace, "cloud-controller-manager").Exists()).To(BeTrue())
				Expect(f.KubernetesResource("Deployment", moduleNamespace, "capy-controller-manager").Exists()).To(BeTrue())
				Expect(f.KubernetesResource("Deployment", moduleNamespace, "csi-controller").Exists()).To(BeTrue())
			})
		})

		Context("storage.disabled", func() {
			BeforeEach(func() {
				f.ValuesSet("cloudProviderYandex.storage.disabled", true)
				f.HelmRender()
			})

			It("drops the CSI stack but keeps the CCM", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				Expect(f.KubernetesGlobalResource("CSIDriver", "yandex.csi.flant.com").Exists()).To(BeFalse())
				Expect(f.KubernetesResource("Deployment", moduleNamespace, "csi-controller").Exists()).To(BeFalse())
				Expect(f.KubernetesResource("DaemonSet", moduleNamespace, "csi-node").Exists()).To(BeFalse())
				Expect(f.KubernetesResource("Secret", moduleNamespace, "csi-credentials").Exists()).To(BeFalse())
				Expect(f.KubernetesResource("ServiceAccount", moduleNamespace, "csi").Exists()).To(BeFalse())
				Expect(f.KubernetesGlobalResource("StorageClass", "network-hdd").Exists()).To(BeFalse())

				Expect(f.KubernetesResource("Deployment", moduleNamespace, "cloud-controller-manager").Exists()).To(BeTrue())
			})
		})

		Context("nodes.disabled and storage.disabled together", func() {
			BeforeEach(func() {
				f.ValuesSet("cloudProviderYandex.nodes.disabled", true)
				f.ValuesSet("cloudProviderYandex.storage.disabled", true)
				f.HelmRender()
			})

			It("still renders the namespace, the registration Secrets and the webhook", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				Expect(f.KubernetesGlobalResource("Namespace", moduleNamespace).Exists()).To(BeTrue())
				Expect(f.KubernetesResource("Secret", "kube-system", "d8-node-manager-cloud-provider").Exists()).To(BeTrue())
				Expect(f.KubernetesResource("Deployment", moduleNamespace, "validation-webhook").Exists()).To(BeTrue())
			})
		})
	})

	Context("Storage classes", func() {
		Context("with an empty storage class list", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("cloudProviderYandex.internal.storageClasses", `[]`)
				f.HelmRender()
			})

			It("renders no StorageClass at all", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				Expect(f.KubernetesGlobalResource("StorageClass", "network-hdd").Exists()).To(BeFalse())
				Expect(f.KubernetesGlobalResource("StorageClass", "network-ssd").Exists()).To(BeFalse())
			})
		})
	})

	Context("Validation webhook", func() {
		Context("in a bootstrapped cluster", func() {
			BeforeEach(func() {
				f.HelmRender()
			})

			It("renders the whole serving stack off the generated certificate", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				deployment := f.KubernetesResource("Deployment", moduleNamespace, "validation-webhook")
				Expect(deployment.Exists()).To(BeTrue())
				Expect(deployment.Field("spec.template.spec.hostNetwork").Exists()).To(BeFalse())
				Expect(deployment.Field(`spec.template.metadata.labels.security\.deckhouse\.io/security-policy-exception`).Exists()).To(BeFalse())

				_, found := envValue(deployment, "KUBERNETES_SERVICE_HOST")
				Expect(found).To(BeFalse())

				Expect(f.KubernetesResource("Service", moduleNamespace, "validation-webhook").Exists()).To(BeTrue())
				Expect(f.KubernetesResource("ServiceAccount", moduleNamespace, "validation-webhook").Exists()).To(BeTrue())
				Expect(f.KubernetesResource("PodDisruptionBudget", moduleNamespace, "validation-webhook").Exists()).To(BeTrue())
				Expect(f.KubernetesResource("VerticalPodAutoscaler", moduleNamespace, "validation-webhook").Exists()).To(BeTrue())
				validationWebhookRole := f.KubernetesGlobalResource("ClusterRole", "d8:cloud-provider-yandex:validation-webhook")
				Expect(validationWebhookRole.Exists()).To(BeTrue())
				Expect(validationWebhookRole.Field(`rules.#(resources.#(=="moduleconfigs")).resources`).String()).To(MatchJSON(`["moduleconfigs"]`))
				Expect(f.KubernetesGlobalResource("ClusterRoleBinding", "d8:cloud-provider-yandex:validation-webhook").Exists()).To(BeTrue())

				tlsSecret := f.KubernetesResource("Secret", moduleNamespace, "validation-webhook-tls")
				Expect(tlsSecret.Exists()).To(BeTrue())
				Expect(tlsSecret.Field("data.tls\\.crt").String()).To(Equal(base64.StdEncoding.EncodeToString([]byte("webhook-crt"))))
				Expect(tlsSecret.Field("data.tls\\.key").String()).To(Equal(base64.StdEncoding.EncodeToString([]byte("webhook-key"))))
				Expect(tlsSecret.Field("data.ca\\.crt").String()).To(Equal(base64.StdEncoding.EncodeToString([]byte("webhook-ca"))))

				webhookConfiguration := f.KubernetesGlobalResource("ValidatingWebhookConfiguration", "d8-cloud-provider-yandex-validation-webhook")
				Expect(webhookConfiguration.Exists()).To(BeTrue())

				webhookNames := []string{}
				for _, webhook := range webhookConfiguration.Field("webhooks").Array() {
					webhookNames = append(webhookNames, webhook.Get("name").String())
					Expect(webhook.Get("clientConfig.caBundle").String()).To(Equal(base64.StdEncoding.EncodeToString([]byte("webhook-ca"))))
				}
				// YandexInstanceClass is gated by a single webhook, on the storage version.
				// matchPolicy: Equivalent makes the apiserver convert a v1alpha1 write to v1 and
				// deliver it there, so a second webhook on v1alpha1 would only double every
				// admission call - and it would hand the rules the v1alpha1 view, which has no
				// spec.etcdDiskSizeGB.
				Expect(webhookNames).To(ConsistOf(
					"moduleconfigs.cloud-provider-yandex.deckhouse.io",
					"secrets.cloud-provider-yandex.deckhouse.io",
					"nodegroups.cloud-provider-yandex.deckhouse.io",
					"yandexinstanceclasses.cloud-provider-yandex.deckhouse.io-v1",
				))

				for _, webhook := range webhookConfiguration.Field("webhooks").Array() {
					Expect(webhook.Get("matchPolicy").String()).To(Equal("Equivalent"),
						"%s must accept writes to every served version", webhook.Get("name").String())
				}

				// Only YandexInstanceClass validates deletion (ValidateInstanceClassDeletion keeps a
				// class with consumers alive). Every other webhook returns an empty result on Delete,
				// so gating DELETE there would buy nothing and cost the break-glass path: with
				// failurePolicy Fail, a webhook outage would block deleting the module's ModuleConfig
				// or a NodeGroup on a critical: true module.
				for _, webhook := range webhookConfiguration.Field("webhooks").Array() {
					name := webhook.Get("name").String()
					operations := []string{}
					for _, operation := range webhook.Get("rules.0.operations").Array() {
						operations = append(operations, operation.String())
					}

					if name == "yandexinstanceclasses.cloud-provider-yandex.deckhouse.io-v1" {
						Expect(operations).To(ConsistOf("CREATE", "UPDATE", "DELETE"),
							"%s validates deletion and must intercept DELETE", name)
						continue
					}

					Expect(operations).To(ConsistOf("CREATE", "UPDATE"),
						"%s does not validate deletion and must not intercept DELETE", name)
				}
			})
		})

		Context("in a cluster that is not bootstrapped yet", func() {
			BeforeEach(func() {
				f.ValuesSet("global.clusterIsBootstrapped", false)
				f.ValuesSetFromYaml("global.enabledModules", `["vertical-pod-autoscaler", "vertical-pod-autoscaler-crd", "cloud-provider-yandex", "admission-policy-engine-crd"]`)
				f.HelmRender()
			})

			It("runs on the host network and carries the security policy exception", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				deployment := f.KubernetesResource("Deployment", moduleNamespace, "validation-webhook")
				Expect(deployment.Field("spec.template.spec.hostNetwork").Bool()).To(BeTrue())
				Expect(deployment.Field(`spec.template.metadata.labels.security\.deckhouse\.io/security-policy-exception`).String()).To(Equal("validation-webhook"))

				_, hostFound := envValue(deployment, "KUBERNETES_SERVICE_HOST")
				Expect(hostFound).To(BeTrue())

				port, found := envValue(deployment, "KUBERNETES_SERVICE_PORT")
				Expect(found).To(BeTrue())
				Expect(port).To(Equal("6443"))

				exception := f.KubernetesResource("SecurityPolicyException", moduleNamespace, "validation-webhook")
				Expect(exception.Exists()).To(BeTrue())
				Expect(exception.Field("metadata.labels.heritage").String()).To(Equal("deckhouse"))
				Expect(exception.Field("metadata.labels.module").String()).To(Equal("cloud-provider-yandex"))
				Expect(exception.Field("metadata.labels.app").String()).To(Equal("validation-webhook"))
				Expect(exception.Field("spec.network.hostNetwork.allowedValue").Bool()).To(BeTrue())
			})
		})

		Context("with Module v2", func() {
			BeforeEach(func() {
				f.ValuesSet("global.moduleV2Enabled", true)
				f.HelmRender()
			})

			It("reviews the Module instead of the ModuleConfig", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				deployment := f.KubernetesResource("Deployment", moduleNamespace, "validation-webhook")
				moduleV2, found := envValue(deployment, "DECKHOUSE_ENABLE_MODULE_V2")
				Expect(found).To(BeTrue())
				Expect(moduleV2).To(Equal("true"))

				webhookConfiguration := f.KubernetesGlobalResource("ValidatingWebhookConfiguration", "d8-cloud-provider-yandex-validation-webhook")
				webhookNames := []string{}
				for _, webhook := range webhookConfiguration.Field("webhooks").Array() {
					webhookNames = append(webhookNames, webhook.Get("name").String())
				}
				Expect(webhookNames).To(ConsistOf(
					"modules.cloud-provider-yandex.deckhouse.io",
					"secrets.cloud-provider-yandex.deckhouse.io",
					"nodegroups.cloud-provider-yandex.deckhouse.io",
					"yandexinstanceclasses.cloud-provider-yandex.deckhouse.io-v1",
				))

				webhook := webhookConfiguration.Field(`webhooks.#(name=="modules.cloud-provider-yandex.deckhouse.io")`)
				Expect(webhook.Get("clientConfig.service.path").String()).To(Equal("/validate-deckhouse-io-v1beta1-module"))
				Expect(webhook.Get("rules.0.apiVersions").String()).To(MatchJSON(`["v1beta1"]`))
				Expect(webhook.Get("rules.0.resources").String()).To(MatchJSON(`["modules"]`))
				Expect(webhook.Get(`matchConditions.#(name=="exclude-deckhouse").expression`).String()).
					To(Equal(`request.userInfo.username != "system:serviceaccount:d8-system:deckhouse"`))

				validationWebhookRole := f.KubernetesGlobalResource("ClusterRole", "d8:cloud-provider-yandex:validation-webhook")
				Expect(validationWebhookRole.Field(`rules.#(resources.#(=="modules")).resources`).String()).To(MatchJSON(`["modules"]`))
				Expect(validationWebhookRole.Field(`rules.#(resources.#(=="moduleconfigs"))`).Exists()).To(BeFalse())
			})

			Context("in a cluster that is not bootstrapped yet", func() {
				BeforeEach(func() {
					f.ValuesSet("global.clusterIsBootstrapped", false)
					f.HelmRender()
				})

				It("keeps both the Module v2 switch and the API server address", func() {
					Expect(f.RenderError).ShouldNot(HaveOccurred())

					deployment := f.KubernetesResource("Deployment", moduleNamespace, "validation-webhook")
					_, moduleV2Found := envValue(deployment, "DECKHOUSE_ENABLE_MODULE_V2")
					Expect(moduleV2Found).To(BeTrue())
					_, hostFound := envValue(deployment, "KUBERNETES_SERVICE_HOST")
					Expect(hostFound).To(BeTrue())
				})
			})
		})

		Context("without admission-policy-engine-crd", func() {
			BeforeEach(func() {
				f.ValuesSet("global.clusterIsBootstrapped", false)
				f.HelmRender()
			})

			It("skips the security policy exception", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				Expect(f.KubernetesResource("SecurityPolicyException", moduleNamespace, "validation-webhook").Exists()).To(BeFalse())
			})
		})

		Context("without vertical-pod-autoscaler-crd", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("global.enabledModules", `["cloud-provider-yandex"]`)
				f.HelmRender()
			})

			It("drops the VPA and inlines the resource requests instead", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				Expect(f.KubernetesResource("VerticalPodAutoscaler", moduleNamespace, "validation-webhook").Exists()).To(BeFalse())

				deployment := f.KubernetesResource("Deployment", moduleNamespace, "validation-webhook")
				Expect(deployment.Field("spec.template.spec.containers.0.resources.requests.cpu").String()).To(Equal("25m"))
				Expect(deployment.Field("spec.template.spec.containers.0.resources.requests.memory").String()).To(Equal("64Mi"))
			})
		})
	})

	Context("Namespace", func() {
		Context("with admission-policy-engine-crd enabled", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("global.enabledModules", `["vertical-pod-autoscaler", "vertical-pod-autoscaler-crd", "cloud-provider-yandex", "admission-policy-engine-crd"]`)
				f.HelmRender()
			})

			It("asks for the security policy check", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				namespace := f.KubernetesGlobalResource("Namespace", moduleNamespace)
				Expect(namespace.Field(`metadata.labels.security\.deckhouse\.io/enable-security-policy-check`).String()).To(Equal("true"))
			})
		})

		Context("with admission-policy-engine-crd disabled", func() {
			BeforeEach(func() {
				f.HelmRender()
			})

			It("omits the security policy check label", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				namespace := f.KubernetesGlobalResource("Namespace", moduleNamespace)
				Expect(namespace.Field(`metadata.labels.security\.deckhouse\.io/enable-security-policy-check`).Exists()).To(BeFalse())
			})
		})
	})

	Context("CAPI controller", func() {
		Context("in a bootstrapped cluster", func() {
			BeforeEach(func() {
				f.HelmRender()
			})

			It("relies on the in-cluster apiserver endpoint", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				deployment := f.KubernetesResource("Deployment", moduleNamespace, "capy-controller-manager")
				Expect(deployment.Exists()).To(BeTrue())

				_, found := envValue(deployment, "KUBERNETES_SERVICE_HOST")
				Expect(found).To(BeFalse())
			})
		})

		Context("in a cluster that is not bootstrapped yet", func() {
			BeforeEach(func() {
				f.ValuesSet("global.clusterIsBootstrapped", false)
				f.HelmRender()
			})

			It("points the controller at the host apiserver", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				deployment := f.KubernetesResource("Deployment", moduleNamespace, "capy-controller-manager")
				port, found := envValue(deployment, "KUBERNETES_SERVICE_PORT")
				Expect(found).To(BeTrue())
				Expect(port).To(Equal("6443"))
			})
		})
	})

	Context("Credential Secret lookup", func() {
		Context("when the Secret carries no secret field", func() {
			BeforeEach(func() {
				// authScheme alone is a valid Secret shape: an identity-only scheme stores
				// no secret, and the workloads must still render.
				f.ValuesSetFromYaml("cloudProviderYandex.internal.credentialSecrets", `
d8-credentials:
  authScheme: ServiceAccount
  secret: ""
  identity: my-identity
`)
				f.HelmRender()
			})

			It("renders an empty credential instead of failing", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				Expect(f.KubernetesResource("Secret", moduleNamespace, "cloud-controller-manager").Field("data.service-acount-json").String()).To(Equal(""))
				Expect(f.KubernetesResource("Secret", moduleNamespace, "csi-credentials").Field("data.serviceAccountJSON").String()).To(Equal(""))
				Expect(f.KubernetesResource("Secret", moduleNamespace, "yandex-credentials-capy").Field("data.key").String()).To(Equal(""))
			})
		})

		Context("when a differently named Secret is present", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("cloudProviderYandex.internal.credentialSecrets", `
d8-credentials-exporter:
  authScheme: APIToken
  secret: exporter-key
`)
				f.HelmRender()
			})

			It("does not pick it up for the provider credentials", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				Expect(f.KubernetesResource("Secret", moduleNamespace, "cloud-controller-manager").Field("data.service-acount-json").String()).To(Equal(""))
			})
		})
	})

	Context("CSI controller image availability", func() {
		Context("when the CSI plugin image is missing from the release", func() {
			BeforeEach(func() {
				f.ValuesSet("global.modulesImages", modulesImagesWithout("yandexCsiPlugin"))
				f.HelmRender()
			})

			It("renders neither the controller nor the node DaemonSet", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				Expect(f.KubernetesResource("Deployment", moduleNamespace, "csi-controller").Exists()).To(BeFalse())
				Expect(f.KubernetesResource("DaemonSet", moduleNamespace, "csi-node").Exists()).To(BeFalse())

				// The CSIDriver and the StorageClasses do not depend on the image.
				Expect(f.KubernetesGlobalResource("CSIDriver", "yandex.csi.flant.com").Exists()).To(BeTrue())
				Expect(f.KubernetesGlobalResource("StorageClass", "network-hdd").Exists()).To(BeTrue())
			})
		})
	})

	Context("Exporter RBAC", func() {
		Context("with a monitoring api-key", func() {
			BeforeEach(func() {
				f.ValuesSet("cloudProviderYandex.internal.providerDiscoveryData.monitoringAPIKey", "api-key")
				f.HelmRender()
			})

			It("renders the exporter ServiceAccount and its rbac-proxy bindings", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				Expect(f.KubernetesResource("ServiceAccount", moduleNamespace, "cloud-metrics-exporter").Exists()).To(BeTrue())
			})
		})

		Context("without a monitoring api-key", func() {
			BeforeEach(func() {
				f.ValuesSet("cloudProviderYandex.internal.providerDiscoveryData.monitoringAPIKey", "")
				f.HelmRender()
			})

			It("renders no exporter RBAC at all", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				Expect(f.KubernetesResource("ServiceAccount", moduleNamespace, "cloud-metrics-exporter").Exists()).To(BeFalse())
			})
		})
	})

	Context("CAPI controller webhook certificate", func() {
		Context("with a generated certificate", func() {
			BeforeEach(func() {
				f.HelmRender()
			})

			It("renders the TLS Secret from the values", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				secret := f.KubernetesResource("Secret", moduleNamespace, "capy-controller-manager-webhook-tls")
				Expect(secret.Exists()).To(BeTrue())
				Expect(secret.Field("data.tls\\.crt").String()).To(Equal(base64.StdEncoding.EncodeToString([]byte("capy-crt"))))
			})
		})

		Context("before the certificate hook has run", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("cloudProviderYandex.internal", `
credentialSecrets:
  d8-credentials:
    authScheme: ServiceAccount
    secret: '{"my": "json"}'
instanceClassDefaults:
  imageID: test
validationWebhookCert:
  crt: webhook-crt
  key: webhook-key
  ca: webhook-ca
storageClasses: []
providerDiscoveryData:
  apiVersion: deckhouse.io/v1
  kind: YandexCloudDiscoveryData
  zones: ["zonea"]
  zoneToSubnetIdMap:
    zonea: aaa
  defaultLbTargetGroupNetworkId: deftarggroupnetid
  internalNetworkIDs: ["id1"]
  shouldAssignPublicIPAddress: true
  routeTableID: testest
  region: myreg
  natInstanceName: ""
`)
				f.HelmRender()
			})

			It("skips the TLS Secret instead of failing the render", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				Expect(f.KubernetesResource("Secret", moduleNamespace, "capy-controller-manager-webhook-tls").Exists()).To(BeFalse())
			})
		})
	})

	Context("CAPI controller security policy", func() {
		Context("with admission-policy-engine-crd enabled", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("global.enabledModules", `["vertical-pod-autoscaler", "vertical-pod-autoscaler-crd", "cloud-provider-yandex", "admission-policy-engine-crd"]`)
				f.HelmRender()
			})

			It("labels the pod for the security policy exception", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				deployment := f.KubernetesResource("Deployment", moduleNamespace, "capy-controller-manager")
				Expect(deployment.Field(`spec.template.metadata.labels.security\.deckhouse\.io/security-policy-exception`).String()).To(Equal("capy-controller-manager"))
			})
		})

		Context("with admission-policy-engine-crd disabled", func() {
			BeforeEach(func() {
				f.HelmRender()
			})

			It("omits the label", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				deployment := f.KubernetesResource("Deployment", moduleNamespace, "capy-controller-manager")
				Expect(deployment.Field(`spec.template.metadata.labels.security\.deckhouse\.io/security-policy-exception`).Exists()).To(BeFalse())
			})
		})
	})

	Context("Yandex with discovered default StorageClass (without `global.defaultClusterStorageClass`)", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global.discovery.defaultStorageClass", `network-ssd`)
			f.HelmRender()
		})

		It("Everything must render properly with proper default StorageClass", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			csiHDDSC := f.KubernetesGlobalResource("StorageClass", "network-hdd")
			csiSSDSC := f.KubernetesGlobalResource("StorageClass", "network-ssd")
			csiSSDSCNonReplicated := f.KubernetesGlobalResource("StorageClass", "network-ssd-nonreplicated")

			Expect(csiHDDSC.Exists()).To(BeTrue())
			Expect(csiSSDSC.Exists()).To(BeTrue())
			Expect(csiSSDSCNonReplicated.Exists()).To(BeTrue())

			Expect(csiHDDSC.Field(`metadata.annotations.storageclass\.kubernetes\.io/is-default-class`).Exists()).To(BeFalse())
			Expect(csiSSDSC.Field("metadata.annotations").String()).To(MatchYAML(`
storageclass.kubernetes.io/is-default-class: "true"
`))
		})
	})

	Context("Yandex with discovered default StorageClass AND `global.defaultClusterStorageClass` specified", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global.discovery.defaultStorageClass", `network-ssd`)
			f.ValuesSetFromYaml("global.defaultClusterStorageClass", `network-ssd`)
			f.HelmRender()
		})

		It("Everything must render properly with proper default StorageClass", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			csiHDDSC := f.KubernetesGlobalResource("StorageClass", "network-hdd")
			csiSSDSC := f.KubernetesGlobalResource("StorageClass", "network-ssd")
			csiSSDSCNonReplicated := f.KubernetesGlobalResource("StorageClass", "network-ssd-nonreplicated")

			Expect(csiHDDSC.Exists()).To(BeTrue())
			Expect(csiSSDSC.Exists()).To(BeTrue())
			Expect(csiSSDSCNonReplicated.Exists()).To(BeTrue())

			Expect(csiHDDSC.Field(`metadata.annotations.storageclass\.kubernetes\.io/is-default-class`).Exists()).To(BeFalse())
			Expect(csiSSDSC.Field("metadata.annotations").String()).To(MatchYAML(`
storageclass.kubernetes.io/is-default-class: "true"
`))
		})
	})

	Context("Yandex bootstraped cluster (no default StorageClass yet)", func() {
		BeforeEach(func() {
			f.HelmRender()
		})

		It("Everything must render properly with proper (first in list) default StorageClass", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			csiHDDSC := f.KubernetesGlobalResource("StorageClass", "network-hdd")
			csiSSDSC := f.KubernetesGlobalResource("StorageClass", "network-ssd")
			csiSSDSCNonReplicated := f.KubernetesGlobalResource("StorageClass", "network-ssd-nonreplicated")

			Expect(csiHDDSC.Exists()).To(BeTrue())
			Expect(csiSSDSC.Exists()).To(BeTrue())
			Expect(csiSSDSCNonReplicated.Exists()).To(BeTrue())

			Expect(csiHDDSC.Field("metadata.annotations").String()).To(MatchYAML(`
storageclass.kubernetes.io/is-default-class: "true"
`))
			Expect(csiSSDSC.Field(`metadata.annotations.storageclass\.kubernetes\.io/is-default-class`).Exists()).To(BeFalse())
			Expect(csiSSDSCNonReplicated.Field(`metadata.annotations.storageclass\.kubernetes\.io/is-default-class`).Exists()).To(BeFalse())
		})
	})

	// The discoverer answers DisksMeta and nothing else - it no longer derives network facts, so
	// it is not handed the ModuleConfig settings any more.
	Context("cloud-data-discoverer", func() {
		BeforeEach(func() {
			f.ValuesSet("cloudProviderYandex.nodes.parameters.existingNetworkID", "enp-network")
			f.HelmRender()
		})

		It("carries only the credentials and the cluster identity", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			deployment := f.KubernetesResource("Deployment", moduleNamespace, "cloud-data-discoverer")
			Expect(deployment.Exists()).To(BeTrue())

			folderID, found := envValue(deployment, "YC_FOLDER_ID")
			Expect(found).To(BeTrue())
			Expect(folderID).To(Equal("myfoldid"))

			_, _, found = envSecretRef(deployment, "YC_SA_KEY_JSON")
			Expect(found).To(BeTrue())

			_, _, found = envSecretRef(deployment, "MODULE_CONFIG")
			Expect(found).To(BeFalse())
		})

		It("does not render a settings Secret for the discoverer", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			Expect(f.KubernetesResource("Secret", moduleNamespace, "cloud-data-discoverer").Exists()).To(BeFalse())
		})
	})

	// The helpers in templates/_helpers.tpl repeat rules that candi/ implements in HCL. These
	// specs pin the two sides together: a stated ModuleConfig value wins, discovery data is the
	// fallback for whatever the infrastructure run created itself, and `zones` narrows down to
	// the zones the subnets actually cover.
	Context("Network facts shared by the CCM and the registration Secret", func() {
		ccmEnv := func(name string) string {
			deployment := f.KubernetesResource("Deployment", moduleNamespace, "cloud-controller-manager")
			value, found := envValue(deployment, name)
			Expect(found).To(BeTrue(), "env %s must be rendered", name)
			return value
		}

		registrationSecret := func() object_store.KubeObject {
			secret := f.KubernetesResource("Secret", "kube-system", "d8-node-manager-cloud-provider")
			Expect(secret.Exists()).To(BeTrue())
			return secret
		}

		Context("with nothing stated in ModuleConfig", func() {
			BeforeEach(func() {
				f.HelmRender()
			})

			It("falls back to discovery data everywhere", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				Expect(ccmEnv("YANDEX_CLOUD_DEFAULT_LB_TARGET_GROUP_NETWORK_ID")).To(Equal("deftarggroupnetid"))
				Expect(ccmEnv("YANDEX_CLOUD_INTERNAL_NETWORK_IDS")).To(Equal("id1,id2"))
				Expect(ccmEnv("YANDEX_CLOUD_ROUTE_TABLE_ID")).To(Equal("testest"))

				var zones []string
				registrationField(registrationSecret(), "zones", &zones)
				Expect(zones).To(Equal([]string{"zonea", "zoneb"}))

				var yandexValues map[string]interface{}
				registrationField(registrationSecret(), "yandex", &yandexValues)
				Expect(yandexValues["zoneToSubnetIdMap"]).To(Equal(map[string]interface{}{
					"zonea": "aaa",
					"zoneb": "bbb",
				}))
			})
		})

		Context("with existing network facts stated in ModuleConfig", func() {
			BeforeEach(func() {
				f.ValuesSet("cloudProviderYandex.nodes.parameters.existingNetworkID", "enp-network")
				f.ValuesSet("cloudProviderYandex.nodes.parameters.existingRouteTableID", "enp-route-table")
				f.ValuesSetFromYaml("cloudProviderYandex.nodes.parameters.existingZoneToSubnetIDMap", `
ru-central1-b: subnet-b
ru-central1-a: subnet-a
`)
				f.HelmRender()
			})

			It("prefers the stated values over discovery data", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				Expect(ccmEnv("YANDEX_CLOUD_DEFAULT_LB_TARGET_GROUP_NETWORK_ID")).To(Equal("enp-network"))
				Expect(ccmEnv("YANDEX_CLOUD_INTERNAL_NETWORK_IDS")).To(Equal("enp-network"))
				Expect(ccmEnv("YANDEX_CLOUD_ROUTE_TABLE_ID")).To(Equal("enp-route-table"))

				var yandexValues map[string]interface{}
				registrationField(registrationSecret(), "yandex", &yandexValues)
				Expect(yandexValues["zoneToSubnetIdMap"]).To(Equal(map[string]interface{}{
					"ru-central1-a": "subnet-a",
					"ru-central1-b": "subnet-b",
				}))
			})

			It("derives zones from the stated subnets, sorted", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				var zones []string
				registrationField(registrationSecret(), "zones", &zones)
				Expect(zones).To(Equal([]string{"ru-central1-a", "ru-central1-b"}))
			})
		})

		Context("with additional internal networks in ccm.parameters", func() {
			It("appends them to the discovery-data networks, deduplicating", func() {
				f.ValuesSetFromYaml("cloudProviderYandex.ccm.parameters.additionalInternalNetworkIDs", `["id2", "id3"]`)
				f.HelmRender()
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				Expect(ccmEnv("YANDEX_CLOUD_INTERNAL_NETWORK_IDS")).To(Equal("id1,id2,id3"))
			})

			It("appends them to a stated existingNetworkID, deduplicating", func() {
				f.ValuesSet("cloudProviderYandex.nodes.parameters.existingNetworkID", "enp-network")
				f.ValuesSetFromYaml("cloudProviderYandex.ccm.parameters.additionalInternalNetworkIDs", `["enp-network", "enp-extra"]`)
				f.HelmRender()
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				Expect(ccmEnv("YANDEX_CLOUD_INTERNAL_NETWORK_IDS")).To(Equal("enp-network,enp-extra"))
			})
		})

		Context("with a globally restricted set of zones", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("cloudProviderYandex.internal.providerDiscoveryData.zoneToSubnetIdMap", `
ru-central1-a: subnet-a
ru-central1-b: subnet-b
ru-central1-d: subnet-d
`)
				f.ValuesSetFromYaml("cloudProviderYandex.nodes.parameters.zones", `["ru-central1-d", "ru-central1-a"]`)
				f.HelmRender()
			})

			It("intersects the restriction with the zones the subnets cover, sorted", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				var zones []string
				registrationField(registrationSecret(), "zones", &zones)
				Expect(zones).To(Equal([]string{"ru-central1-a", "ru-central1-d"}))
			})
		})

		Context("with a zone restriction naming a zone that has no subnet", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("cloudProviderYandex.internal.providerDiscoveryData.zoneToSubnetIdMap", `
ru-central1-a: subnet-a
`)
				f.ValuesSetFromYaml("cloudProviderYandex.nodes.parameters.zones", `["ru-central1-a", "ru-central1-e"]`)
				f.HelmRender()
			})

			It("keeps only the covered zones", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				var zones []string
				registrationField(registrationSecret(), "zones", &zones)
				Expect(zones).To(Equal([]string{"ru-central1-a"}))
			})
		})

		Context("with the WithoutNAT layout", func() {
			BeforeEach(func() {
				f.ValuesSet("cloudProviderYandex.nodes.parameters.layout", "WithoutNAT")
				f.HelmRender()
			})

			It("assigns public IP addresses regardless of the recorded discovery data", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				var yandexValues map[string]interface{}
				registrationField(registrationSecret(), "yandex", &yandexValues)
				Expect(yandexValues["shouldAssignPublicIPAddress"]).To(BeTrue())
			})
		})

		// A cluster whose infrastructure DKP does not create has no discovery data at all:
		// hooks/yandex_cluster_configuration.go writes the struct with nothing but the type
		// markers and the region, because every other field of YandexCloudDiscoveryData is
		// `omitempty`. That payload has to render off nodes.parameters.existing* alone —
		// before the schema was relaxed it could not even reach the templates, since
		// routeTableID/defaultLbTargetGroupNetworkId carried minLength: 1 and the nil slices
		// and map serialized to null.
		Context("with no discovery data at all, as in a cluster DKP did not build", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("cloudProviderYandex.internal.providerDiscoveryData", `
apiVersion: deckhouse.io/v1
kind: YandexCloudDiscoveryData
region: ru-central1
`)
				f.ValuesSet("cloudProviderYandex.nodes.parameters.existingNetworkID", "enp-network")
				f.ValuesSet("cloudProviderYandex.nodes.parameters.existingRouteTableID", "enp-route-table")
				f.ValuesSetFromYaml("cloudProviderYandex.nodes.parameters.existingZoneToSubnetIDMap", `
ru-central1-a: subnet-a
`)
				f.HelmRender()
			})

			It("renders the CCM off the stated network facts", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				Expect(ccmEnv("YANDEX_CLOUD_DEFAULT_LB_TARGET_GROUP_NETWORK_ID")).To(Equal("enp-network"))
				Expect(ccmEnv("YANDEX_CLOUD_INTERNAL_NETWORK_IDS")).To(Equal("enp-network"))
				Expect(ccmEnv("YANDEX_CLOUD_ROUTE_TABLE_ID")).To(Equal("enp-route-table"))
			})

			It("derives the registration Secret from the stated subnets", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				var zones []string
				registrationField(registrationSecret(), "zones", &zones)
				Expect(zones).To(Equal([]string{"ru-central1-a"}))

				var yandexValues map[string]interface{}
				registrationField(registrationSecret(), "yandex", &yandexValues)
				Expect(yandexValues["zoneToSubnetIdMap"]).To(Equal(map[string]interface{}{
					"ru-central1-a": "subnet-a",
				}))
				// The layout decides this one, and Standard means no public addresses; the
				// absent discovery-data key must not make the helper fail.
				Expect(yandexValues["shouldAssignPublicIPAddress"]).To(BeFalse())
			})

			It("deploys no cloud-metrics-exporter", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				Expect(f.KubernetesResource("Deployment", moduleNamespace, "cloud-metrics-exporter").Exists()).To(BeFalse())
			})
		})

		Context("with no route table in either source", func() {
			BeforeEach(func() {
				// The absent case: the key is missing from the payload entirely, which is what
				// `omitempty` produces for a cluster with no infrastructure run.
				f.ValuesSetFromYaml("cloudProviderYandex.internal.providerDiscoveryData", `
apiVersion: deckhouse.io/v1
kind: YandexCloudDiscoveryData
region: myreg
zones: ["zonea"]
zoneToSubnetIdMap:
  zonea: aaa
defaultLbTargetGroupNetworkId: deftarggroupnetid
internalNetworkIDs: ["id1"]
shouldAssignPublicIPAddress: false
`)
				f.HelmRender()
			})

			It("fails the render instead of starting the CCM without a route table", func() {
				Expect(f.RenderError).Should(HaveOccurred())
			})
		})

		Context("with a blank route table in either source", func() {
			BeforeEach(func() {
				// routeTableID no longer carries minLength: 1, so a writer may now blank it
				// instead of omitting it. The CCM must still refuse to start: `required` in
				// cloud-controller-manager/deployment.yaml treats "" the same as absent.
				f.ValuesSetFromYaml("cloudProviderYandex.internal.providerDiscoveryData", `
apiVersion: deckhouse.io/v1
kind: YandexCloudDiscoveryData
region: myreg
routeTableID: ""
zones: ["zonea"]
zoneToSubnetIdMap:
  zonea: aaa
defaultLbTargetGroupNetworkId: deftarggroupnetid
internalNetworkIDs: ["id1"]
shouldAssignPublicIPAddress: false
`)
				f.HelmRender()
			})

			It("fails the render instead of starting the CCM without a route table", func() {
				Expect(f.RenderError).Should(HaveOccurred())
			})
		})
	})

	Context("InfraProvider dual-publish", func() {
		const releaseRevisionAnnotation = `infra-provider\.deckhouse\.io/release-revision`

		Context("when the core supports InfraProvider", func() {
			BeforeEach(func() {
				f.ValuesSet("global.discovery.apiVersions", []string{"deckhouse.io/v1alpha1/InfraProvider"})
				f.HelmRender()
			})

			It("publishes one release and preserves the legacy Secrets", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				provider := f.KubernetesGlobalResource("InfraProvider", "yandex")
				Expect(provider.Exists()).To(BeTrue())
				Expect(provider.Field(`metadata.annotations.helm\.sh/resource-policy`).String()).To(Equal("keep"))
				revision := provider.Field("metadata.annotations." + releaseRevisionAnnotation).String()
				Expect(revision).NotTo(BeEmpty())
				Expect(provider.Field("spec.cluster.terraform.namespace").String()).To(Equal("yandex-cloud"))
				Expect(provider.Field("spec.cluster.terraform.versions.0.version").String()).To(Equal("0.174.0"))

				for _, name := range []string{
					"d8-cloud-provider-yandex-parameters",
					"d8-cloud-provider-yandex-capi",
					"d8-cloud-provider-yandex-mcm",
				} {
					secret := f.KubernetesResource("Secret", moduleNamespace, name)
					Expect(secret.Exists()).To(BeTrue(), name)
					Expect(secret.Field("metadata.annotations."+releaseRevisionAnnotation).String()).To(Equal(revision), name)
				}

				legacyRegistration := f.KubernetesResource("Secret", "kube-system", "d8-node-manager-cloud-provider")
				Expect(legacyRegistration.Exists()).To(BeTrue())
				Expect(legacyRegistration.Field(`metadata.annotations.infra-provider\.deckhouse\.io/dual-publish`).String()).To(Equal("true"))
				Expect(f.KubernetesResource("Secret", "kube-system", "d8-cloud-provider-yandex-capi").Exists()).To(BeTrue())
				Expect(f.KubernetesResource("Secret", "kube-system", "d8-cloud-provider-yandex-mcm").Exists()).To(BeTrue())
			})

			It("publishes parameters and byte-identical MCM checksums", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				parameters := f.KubernetesResource("Secret", moduleNamespace, "d8-cloud-provider-yandex-parameters")
				for _, key := range []string{`parameters\.yaml`, `zones\.yaml`, "region", "configSource", "sshPublicKey", `mcmParams\.yaml`} {
					Expect(parameters.Field("data."+key).Exists()).To(BeTrue(), key)
				}

				Expect(parameters.Field("data.capiClusterName").String()).To(Equal(base64.StdEncoding.EncodeToString([]byte("yandex"))))

				configSource, err := base64.StdEncoding.DecodeString(parameters.Field("data.configSource").String())
				Expect(err).ShouldNot(HaveOccurred())
				Expect(string(configSource)).To(Equal("clusterConfiguration"))

				mcmParams, err := base64.StdEncoding.DecodeString(parameters.Field(`data.mcmParams\.yaml`).String())
				Expect(err).ShouldNot(HaveOccurred())
				Expect(string(mcmParams)).To(MatchYAML("machineSafetyOrphanVMsPeriod: 30s"))

				legacyMCM := f.KubernetesResource("Secret", "kube-system", "d8-cloud-provider-yandex-mcm")
				providerMCM := f.KubernetesResource("Secret", moduleNamespace, "d8-cloud-provider-yandex-mcm")
				Expect(providerMCM.Field(`data.machine-class\.checksum`).String()).To(Equal(legacyMCM.Field(`data.machine-class\.checksum`).String()))

				machineClass, err := base64.StdEncoding.DecodeString(providerMCM.Field(`data.machine-class\.yaml`).String())
				Expect(err).ShouldNot(HaveOccurred())
				Expect(string(machineClass)).To(ContainSubstring(".provider"))
				Expect(string(machineClass)).NotTo(ContainSubstring(".Values.nodeManager.internal.cloudProvider.yandex"))

				config, err := base64.StdEncoding.DecodeString(providerMCM.Field(`data.config-for-machine-controller-manager\.yaml`).String())
				Expect(err).ShouldNot(HaveOccurred())
				Expect(string(config)).To(ContainSubstring(".provider"))
				Expect(string(config)).NotTo(ContainSubstring(".Values.nodeManager.internal.cloudProvider.yandex"))
			})

			It("grants local Secret reads and the aggregated provider permissions", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				role := f.KubernetesResource("Role", moduleNamespace, "d8:cloud-provider-yandex:node-controller")
				Expect(role.Exists()).To(BeTrue())
				Expect(role.Field("rules").String()).To(MatchYAML(`
- apiGroups: [""]
  resources: ["secrets"]
  resourceNames:
  - d8-cloud-provider-yandex-parameters
  - d8-cloud-provider-yandex-capi
  - d8-cloud-provider-yandex-mcm
  - d8-cloud-provider-yandex-bashible
  verbs: ["get"]
`))

				binding := f.KubernetesResource("RoleBinding", moduleNamespace, "d8:cloud-provider-yandex:node-controller")
				Expect(binding.Field("subjects").String()).To(MatchYAML(`
- kind: ServiceAccount
  name: node-controller
  namespace: d8-cloud-instance-manager
`))

				instanceClassRole := f.KubernetesGlobalResource("ClusterRole", "d8:cloud-provider-yandex:infra-provider-instance-class")
				Expect(instanceClassRole.Exists()).To(BeTrue())

				for _, label := range []string{
					`terraform-manager\.deckhouse\.io/aggregate-to-terraform-auto-converger`,
					`terraform-manager\.deckhouse\.io/aggregate-to-terraform-state-exporter`,
					`node-manager\.deckhouse\.io/aggregate-to-node-controller`,
					`node-manager\.deckhouse\.io/aggregate-to-cluster-autoscaler`,
				} {
					Expect(instanceClassRole.Field("metadata.labels."+label).String()).To(Equal("true"), label)
				}

				Expect(instanceClassRole.Field("rules").String()).To(MatchYAML(`
- apiGroups: ["deckhouse.io"]
  resources: ["yandexinstanceclasses"]
  verbs: ["get", "list", "watch"]
`))

				capiRole := f.KubernetesGlobalResource("ClusterRole", "d8:cloud-provider-yandex:infra-provider-capi-controller-manager")
				Expect(capiRole.Field(`metadata.labels.node-manager\.deckhouse\.io/aggregate-to-capi-controller-manager`).String()).To(Equal("true"))

				autoscalerRole := f.KubernetesGlobalResource("ClusterRole", "d8:cloud-provider-yandex:infra-provider-cluster-autoscaler")
				Expect(autoscalerRole.Field(`metadata.labels.node-manager\.deckhouse\.io/aggregate-to-cluster-autoscaler-namespaced`).String()).To(Equal("true"))
				Expect(autoscalerRole.Field("rules").String()).To(ContainSubstring("yandexmachineclasses"))
				Expect(autoscalerRole.Field("rules").String()).To(ContainSubstring("yandexmachinetemplates"))
			})
		})

		Context("with migrated ModuleConfig values", func() {
			BeforeEach(func() {
				f.ValuesSet("global.discovery.apiVersions", []string{"deckhouse.io/v1alpha1/InfraProvider"})
				f.ValuesSet("cloudProviderYandex.internal.configSource", "moduleConfig")
				f.HelmRender()
			})

			It("publishes the migrated source", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())
				parameters := f.KubernetesResource("Secret", moduleNamespace, "d8-cloud-provider-yandex-parameters")
				configSource, err := base64.StdEncoding.DecodeString(parameters.Field("data.configSource").String())
				Expect(err).ShouldNot(HaveOccurred())
				Expect(string(configSource)).To(Equal("moduleConfig"))
			})
		})

		Context("when the core does not support InfraProvider", func() {
			BeforeEach(func() {
				f.ValuesSet("global.discovery.apiVersions", []string{})
				f.HelmRender()
			})

			It("keeps only the legacy publication", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())
				Expect(f.KubernetesGlobalResource("InfraProvider", "yandex").Exists()).To(BeFalse())

				for _, name := range []string{
					"d8-cloud-provider-yandex-parameters",
					"d8-cloud-provider-yandex-capi",
					"d8-cloud-provider-yandex-mcm",
				} {
					Expect(f.KubernetesResource("Secret", moduleNamespace, name).Exists()).To(BeFalse(), name)
				}

				Expect(f.KubernetesResource("Secret", "kube-system", "d8-node-manager-cloud-provider").Exists()).To(BeTrue())
				Expect(f.KubernetesResource("Secret", "kube-system", "d8-cloud-provider-yandex-capi").Exists()).To(BeTrue())
				Expect(f.KubernetesResource("Secret", "kube-system", "d8-cloud-provider-yandex-mcm").Exists()).To(BeTrue())
			})
		})
	})
})

func TestMCMProviderTemplateParity(t *testing.T) {
	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve test filename")
	}

	mcmDir := filepath.Join(filepath.Dir(filename), "..", "cloud-instance-manager")
	providerParameters := map[string]any{
		"region":                      "myreg",
		"folderID":                    "my-folder",
		"serviceAccountJSON":          `{"id":"test"}`,
		"sshKey":                      "ssh-rsa AAAA",
		"nodeNetworkCIDR":             "10.100.0.0/21",
		"shouldAssignPublicIPAddress": false,
		"zoneToSubnetIdMap":           map[string]any{"zonea": "subnet-a"},
		"labels":                      map[string]any{"environment": "production"},
		"instanceClassDefaults":       map[string]any{"imageID": "fallback-image"},
	}
	nodeGroup := map[string]any{
		"name": "worker",
		"instanceClass": map[string]any{
			"platformID":        "standard-v3",
			"cores":             2,
			"coreFraction":      50,
			"memory":            4096,
			"gpus":              1,
			"diskType":          "network-ssd",
			"diskSizeGB":        100.0,
			"imageID":           "worker-image",
			"additionalSubnets": []any{"subnet-b"},
			"preemptible":       true,
			"additionalLabels":  map[string]any{"role": "worker"},
			"networkType":       "SoftwareAccelerated",
		},
		"manualRolloutID": "rollout-7",
	}
	legacyContext := map[string]any{
		"nodeGroup": nodeGroup,
		"zoneName":  "zonea",
		"Values": map[string]any{
			"global": map[string]any{"discovery": map[string]any{"clusterUUID": "cluster-uuid"}},
			"nodeManager": map[string]any{"internal": map[string]any{"cloudProvider": map[string]any{
				"yandex": providerParameters,
			}}},
		},
	}
	providerContext := map[string]any{
		"nodeGroup": nodeGroup,
		"zoneName":  "zonea",
		"provider":  providerParameters,
		"Values": map[string]any{
			"global": map[string]any{"discovery": map[string]any{"clusterUUID": "cluster-uuid"}},
		},
	}

	for _, name := range []string{
		"machine-class.yaml",
		"machine-class.checksum",
		"config-for-machine-controller-manager.yaml",
	} {
		t.Run(name, func(t *testing.T) {
			legacyTemplate, err := os.ReadFile(filepath.Join(mcmDir, name))
			if err != nil {
				t.Fatalf("read legacy template: %v", err)
			}

			providerTemplate, err := os.ReadFile(filepath.Join(mcmDir, "provider", name))
			if err != nil {
				t.Fatalf("read provider template: %v", err)
			}

			legacyOutput := renderMCMTemplate(t, name, legacyTemplate, legacyContext)
			providerOutput := renderMCMTemplate(t, name, providerTemplate, providerContext)

			if !bytes.Equal(providerOutput, legacyOutput) {
				t.Fatalf("provider output differs\nlegacy:\n%s\nprovider:\n%s", legacyOutput, providerOutput)
			}

			g := NewWithT(t)

			switch name {
			case "machine-class.yaml":
				var object struct {
					Kind string `json:"kind"`
				}
				g.Expect(yaml.Unmarshal(providerOutput, &object)).To(Succeed())
				g.Expect(object.Kind).To(Equal("YandexMachineClass"))
			case "machine-class.checksum":
				g.Expect(strings.TrimSpace(string(providerOutput))).To(MatchRegexp("^[0-9a-f]{64}$"))
			case "config-for-machine-controller-manager.yaml":
				g.Expect(string(providerOutput)).To(ContainSubstring("folderID: bXktZm9sZGVy"))
			}
		})
	}
}

func renderMCMTemplate(t *testing.T, name string, source []byte, context map[string]any) []byte {
	t.Helper()

	functions := sprig.TxtFuncMap()
	delete(functions, "env")
	delete(functions, "expandenv")
	functions["toYaml"] = func(value any) string {
		data, err := yaml.Marshal(value)
		if err != nil {
			return ""
		}

		return strings.TrimSuffix(string(data), "\n")
	}
	functions["include"] = func(name string, _ any) (string, error) {
		if name != "helm_lib_module_labels" {
			return "", fmt.Errorf("unsupported include %q", name)
		}

		data, err := yaml.Marshal(map[string]any{"labels": map[string]string{
			"heritage": "deckhouse",
			"module":   "node-manager",
		}})
		if err != nil {
			return "", err
		}

		return strings.TrimSuffix(string(data), "\n"), nil
	}

	tmpl, err := template.New(name).Funcs(functions).Parse(string(source))
	if err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}

	var output bytes.Buffer
	if err := tmpl.Execute(&output, context); err != nil {
		t.Fatalf("render %s: %v", name, err)
	}

	return output.Bytes()
}

func TestProviderYAML(t *testing.T) {
	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve test filename")
	}

	raw, err := os.ReadFile(filepath.Join(filepath.Dir(filename), "..", "candi", "provider.yaml"))
	if err != nil {
		t.Fatalf("read provider.yaml: %v", err)
	}

	provider, err := normalize.ParseAndNormalize(raw)
	if err != nil {
		t.Fatalf("ParseAndNormalize() error = %v", err)
	}

	g := NewWithT(t)
	g.Expect(provider.Name).To(Equal("yandex"))
	g.Expect(provider.Spec.Cluster.Terraform.Namespace).To(Equal("yandex-cloud"))
	g.Expect(provider.Spec.Cluster.Terraform.Type).To(Equal("yandex"))
	g.Expect(provider.Spec.Cluster.Terraform.Versions).To(HaveLen(1))
	g.Expect(provider.Spec.Cluster.Terraform.Versions[0].Version).To(Equal("0.174.0"))
	g.Expect(provider.Spec.Cluster.VMResources).To(HaveLen(1))
	g.Expect(provider.Spec.Cluster.VMResources[0].Type).To(Equal("yandex_compute_instance"))
	g.Expect(provider.Spec.Machines.ParametersRef.Namespace).To(Equal(moduleNamespace))
	g.Expect(provider.Spec.Machines.ParametersRef.Name).To(Equal("d8-cloud-provider-yandex-parameters"))
}
