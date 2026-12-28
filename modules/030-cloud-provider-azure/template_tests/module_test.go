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
2. There are applications which must be deployed — cloud-controller-manager, azure-csi-driver, cni-cilium.

*/

package template_tests

import (
	"encoding/base64"
	"fmt"
	"testing"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	"github.com/tidwall/gjson"

	"github.com/deckhouse/deckhouse/go_lib/k8sversions"
	. "github.com/deckhouse/deckhouse/testing/helm"
	"github.com/deckhouse/deckhouse/testing/library/object_store"
)

func Test(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "")
}

const providerID = "azure"
const nameLabelKey = "cloud-provider\\.deckhouse\\.io/name"
const registrationLabelKey = "cloud-provider\\.deckhouse\\.io/registration"
const ephemeralNodesTemplatesLabelKey = "cloud-provider\\.deckhouse\\.io/ephemeral-nodes-templates"
const bashibleLabelKey = "cloud-provider\\.deckhouse\\.io/bashible"

var globalValues = `
  clusterIsBootstrapped: true
  clusterConfiguration:
    apiVersion: deckhouse.io/v1
    cloud:
      prefix: myprefix
      provider: Azure
    clusterDomain: cluster.local
    clusterType: "Cloud"
    defaultCRI: Containerd
    kind: ClusterConfiguration
    kubernetesVersion: "` + k8sversions.Default().MajorMinor + `"
    podSubnetCIDR: 10.111.0.0/16
    podSubnetNodeCIDRPrefix: "24"
    serviceSubnetCIDR: 10.222.0.0/16
  enabledModules: ["vertical-pod-autoscaler", "vertical-pod-autoscaler-crd"]
  modules:
    placement: {}
  discovery:
    d8SpecificNodeCountByRole:
      worker: 1
      master: 3
    podSubnet: 10.0.1.0/16
    kubernetesVersion: ` + k8sversions.Default().Full + `
`

const moduleValues = `
  internal:
    providerClusterConfiguration:
      apiVersion: deckhouse.io/v1
      kind: AzureClusterConfiguration
      vNetCIDR: 10.0.0.0/16
      subnetCIDR: 10.0.0.0/24
      masterNodeGroup:
        replicas: 1
        instanceClass:
          machineSize: zzz
          urn: zzz
      layout: Standard
      sshPublicKey: zzz
      provider:
        clientId: zzz
        clientSecret: zzz
        subscriptionId: zzz
        tenantId: zzz
        location: zzz
    providerDiscoveryData:
      apiVersion: deckhouse.io/v1
      kind: AzureCloudDiscoveryData
      resourceGroupName: zzz
      vnetName: zzz
      subnetName: zzz
      zones: ["1"]
      instances:
        urn: zzz
        diskType: zzz
        additionalTags:
          tag: zzz
    storageClasses:
    - name: aaa
      type: AAA
    - name: bbb
      type: BBB
    - name: ccc
      type: CCC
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

const moduleNamespace = "d8-cloud-provider-azure"

var _ = Describe("Module :: cloud-provider-azure :: helm template ::", func() {
	f := SetupHelmConfig(``)

	It("renders the snapshot class when its API is available", func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("cloudProviderAzure", moduleValues)
		const snapshotClassAPI = "snapshot.storage.k8s.io/v1/VolumeSnapshotClass"

		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())
		Expect(f.KubernetesGlobalResource("VolumeSnapshotClass", "azure").Exists()).To(BeFalse())

		f.HelmRender(WithAPIVersions(snapshotClassAPI))
		Expect(f.RenderError).ShouldNot(HaveOccurred())
		Expect(f.KubernetesGlobalResource("VolumeSnapshotClass", "azure").Exists()).To(BeTrue())

		f.ValuesSet("global.discovery.apiVersions", []string{snapshotClassAPI})
		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())
		Expect(f.KubernetesGlobalResource("VolumeSnapshotClass", "azure").Exists()).To(BeTrue())
	})

	Context("Azure", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("cloudProviderAzure", moduleValues)
			fmt.Println(f.ValuesGet(""))
			f.HelmRender()
		})

		It("Everything must render properly", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			namespace := f.KubernetesGlobalResource("Namespace", moduleNamespace)
			registrySecret := f.KubernetesResource("Secret", moduleNamespace, "deckhouse-registry")

			ccmVPA := f.KubernetesResource("VerticalPodAutoscaler", moduleNamespace, "cloud-controller-manager")
			ccmDeploy := f.KubernetesResource("Deployment", moduleNamespace, "cloud-controller-manager")
			ccmSA := f.KubernetesResource("ServiceAccount", moduleNamespace, "cloud-controller-manager")
			ccmCR := f.KubernetesGlobalResource("ClusterRole", "d8:cloud-provider-azure:cloud-controller-manager")
			ccmCRB := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:cloud-provider-azure:cloud-controller-manager")
			ccmSecret := f.KubernetesResource("Secret", moduleNamespace, "cloud-controller-manager")

			azureControllerPluginSS := f.KubernetesResource("Deployment", moduleNamespace, "csi-controller")
			azureCSIDriver := f.KubernetesGlobalResource("CSIDriver", "disk.csi.azure.com")
			azureNodePluginDS := f.KubernetesResource("DaemonSet", moduleNamespace, "csi-node")
			azureControllerPluginSA := f.KubernetesResource("ServiceAccount", moduleNamespace, "csi")
			azureProvisionerCR := f.KubernetesGlobalResource("ClusterRole", "d8:cloud-provider-azure:csi:controller:external-provisioner")
			azureProvisionerCRB := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:cloud-provider-azure:csi:controller:external-provisioner")
			azureAttacherCR := f.KubernetesGlobalResource("ClusterRole", "d8:cloud-provider-azure:csi:controller:external-attacher")
			azureAttacherCRB := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:cloud-provider-azure:csi:controller:external-attacher")
			azureResizerCR := f.KubernetesGlobalResource("ClusterRole", "d8:cloud-provider-azure:csi:controller:external-resizer")
			azureResizerCRB := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:cloud-provider-azure:csi:controller:external-resizer")

			azureCSIaaaSC := f.KubernetesGlobalResource("StorageClass", "aaa")
			azureCSIbbbSC := f.KubernetesGlobalResource("StorageClass", "bbb")
			azureCSIcccSC := f.KubernetesGlobalResource("StorageClass", "ccc")

			userAuthzUser := f.KubernetesGlobalResource("ClusterRole", "d8:user-authz:cloud-provider-azure:user")
			userAuthzClusterAdmin := f.KubernetesGlobalResource("ClusterRole", "d8:user-authz:cloud-provider-azure:cluster-admin")

			cddDeployment := f.KubernetesResource("Deployment", moduleNamespace, "cloud-data-discoverer")
			cniSecret := f.KubernetesResource("Secret", "kube-system", "d8-cni-configuration")

			Expect(namespace.Exists()).To(BeTrue())
			Expect(registrySecret.Exists()).To(BeTrue())

			Expect(cniSecret.Exists()).To(BeTrue())
			Expect(cniSecret.Field("data.cni").String()).To(Equal(base64.StdEncoding.EncodeToString([]byte("cilium"))))
			actualCiliumConfig, err := base64.StdEncoding.DecodeString(cniSecret.Field("data.cilium").String())
			Expect(err).ShouldNot(HaveOccurred())
			Expect(string(actualCiliumConfig)).To(MatchJSON(`{
  "mode": "VXLAN",
  "masqueradeMode": "BPF"
}`))

			Expect(userAuthzUser.Exists()).To(BeTrue())
			Expect(userAuthzClusterAdmin.Exists()).To(BeTrue())
			Expect(userAuthzUser.Field("rules").String()).To(MatchYAML(`
- apiGroups:
  - deckhouse.io
  resources:
  - azureinstanceclasses
  verbs:
  - get
  - list
  - watch`))
			Expect(userAuthzClusterAdmin.Field("rules").String()).To(MatchYAML(`
- apiGroups:
  - deckhouse.io
  resources:
  - azureinstanceclasses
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
        "additionalTags": {
          "tag": "zzz"
        },
        "clientId": "zzz",
        "clientSecret": "zzz",
        "diskType": "zzz",
        "location": "zzz",
        "resourceGroupName": "zzz",
        "sshPublicKey": "zzz",
        "subnetName": "zzz",
        "subscriptionId": "zzz",
        "tenantId": "zzz",
        "urn": "zzz",
        "vnetName": "zzz"
      }`

			providerRegistrationData, err := base64.StdEncoding.DecodeString(providerRegistrationSecret.Field("data.azure").String())
			Expect(err).ShouldNot(HaveOccurred())
			Expect(string(providerRegistrationData)).To(MatchJSON(expectedProviderRegistrationJSON))

			providerSpecificRegistrationData, err := base64.StdEncoding.DecodeString(providerSpecificRegistrationSecret.Field("data.azure").String())
			Expect(err).ShouldNot(HaveOccurred())
			Expect(string(providerSpecificRegistrationData)).To(MatchJSON(expectedProviderRegistrationJSON))

			providerSpecificMCMSecret := f.KubernetesResource("Secret", "kube-system", fmt.Sprintf("d8-cloud-provider-%s-mcm", providerID))
			Expect(providerSpecificMCMSecret.Exists()).To(BeTrue())
			Expect(providerSpecificMCMSecret.Field(fmt.Sprintf("metadata.labels.%s", ephemeralNodesTemplatesLabelKey)).String()).To(Equal("mcm"))
			Expect(providerSpecificMCMSecret.Field(fmt.Sprintf("metadata.labels.%s", nameLabelKey)).String()).To(Equal(providerID))
			providerSpecificMCMSecretData := providerSpecificMCMSecret.Field("data").Map()
			Expect(providerSpecificMCMSecretData).To(Not(BeEmpty()))
			Expect(len(providerSpecificMCMSecretData) >= 1).To(BeTrue())
			Expect(len(providerSpecificMCMSecretData["config-for-machine-controller-manager.yaml"].String()) > 0).To(BeTrue())

			providerSpecificBashibleStepsSecret := f.KubernetesResource("Secret", "kube-system", fmt.Sprintf("d8-cloud-provider-%s-bashible-steps", providerID))
			Expect(providerSpecificBashibleStepsSecret.Exists()).To(BeTrue())
			Expect(providerSpecificBashibleStepsSecret.Field(fmt.Sprintf("metadata.labels.%s", bashibleLabelKey)).String()).To(Equal("steps"))
			Expect(providerSpecificBashibleStepsSecret.Field(fmt.Sprintf("metadata.labels.%s", nameLabelKey)).String()).To(Equal(providerID))
			providerSpecificBashibleStepsSecretData := providerSpecificBashibleStepsSecret.Field("data").Map()
			Expect(len(providerSpecificBashibleStepsSecretData) >= 1).To(BeTrue())
			Expect(len(providerSpecificBashibleStepsSecretData["000_set_cloud_variables.sh.tpl"].String()) > 0).To(BeTrue())

			providerSpecificBashibleBootstrapSecret := f.KubernetesResource("Secret", "kube-system", fmt.Sprintf("d8-cloud-provider-%s-bashible-bootstrap", providerID))
			Expect(providerSpecificBashibleBootstrapSecret.Exists()).To(BeFalse())

			// user story #2
			Expect(ccmVPA.Exists()).To(BeTrue())
			Expect(ccmDeploy.Exists()).To(BeTrue())
			Expect(ccmDeploy.Field("spec.template.spec.containers.0.args").String()).To(ContainSubstring("--controllers=*,-node-ipam"))
			Expect(ccmSA.Exists()).To(BeTrue())
			Expect(ccmCR.Exists()).To(BeTrue())
			Expect(ccmCRB.Exists()).To(BeTrue())
			Expect(ccmSecret.Exists()).To(BeTrue())

			// Fallback branch of helm_lib_cluster_prefix: global.prefix unset,
			// so the CCM config falls back to ClusterConfiguration.cloud.prefix.
			ccmCloudConfig, err := base64.StdEncoding.DecodeString(ccmSecret.Field("data.cloud-config").String())
			Expect(err).ShouldNot(HaveOccurred())
			Expect(gjson.Get(string(ccmCloudConfig), "securityGroupName").String()).To(Equal("myprefix"))
			Expect(gjson.Get(string(ccmCloudConfig), "routeTableName").String()).To(Equal("myprefix"))

			Expect(azureCSIDriver.Exists()).To(BeTrue())
			Expect(azureNodePluginDS.Exists()).To(BeTrue())
			Expect(azureNodePluginDS.Field("spec.template.spec.dnsPolicy").String()).To(Equal("ClusterFirstWithHostNet"))
			Expect(azureNodePluginDS.Field("spec.template.spec.serviceAccountName").String()).To(Equal("csi"))
			Expect(azureControllerPluginSA.Exists()).To(BeTrue())
			Expect(azureControllerPluginSS.Exists()).To(BeTrue())
			Expect(azureControllerPluginSS.Field("spec.template.spec.containers.0.args").String()).ToNot(ContainSubstring("--enable-capacity"))
			Expect(azureControllerPluginSS.Field("spec.template.spec.containers.0.args").String()).ToNot(ContainSubstring("--capacity-ownerref-level=2"))
			Expect(azureControllerPluginSS.Field("spec.template.spec.dnsPolicy").String()).To(Equal("ClusterFirstWithHostNet"))
			Expect(azureAttacherCR.Exists()).To(BeTrue())
			Expect(azureAttacherCRB.Exists()).To(BeTrue())
			Expect(azureProvisionerCR.Exists()).To(BeTrue())
			Expect(azureProvisionerCRB.Exists()).To(BeTrue())
			Expect(azureResizerCR.Exists()).To(BeTrue())
			Expect(azureResizerCRB.Exists()).To(BeTrue())
			Expect(azureResizerCR.Exists()).To(BeTrue())
			Expect(azureResizerCRB.Exists()).To(BeTrue())

			Expect(azureCSIaaaSC.Exists()).To(BeTrue())
			Expect(azureCSIbbbSC.Exists()).To(BeTrue())
			Expect(azureCSIcccSC.Exists()).To(BeTrue())

			Expect(userAuthzUser.Exists()).To(BeTrue())
			Expect(userAuthzClusterAdmin.Exists()).To(BeTrue())

			Expect(cddDeployment.Exists()).To(BeTrue())
			Expect(cddDeployment.Field("spec.template.spec.dnsPolicy").String()).To(Equal("ClusterFirstWithHostNet"))
			Expect(cddDeployment.Field("spec.template.spec.tolerations").String()).To(MatchYAML(tolerationsAnyNodeWithUninitialized))
		})

		Context("Unsupported Kubernetes version", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("global", globalValues)
				f.ValuesSet("global.modulesImages", GetModulesImages())
				f.ValuesSetFromYaml("cloudProviderAzure", moduleValues)
				f.ValuesSet("global.discovery.kubernetesVersion", "1.17.8")
				f.HelmRender()
			})

			It("CSI controller should not be present on unsupported Kubernetes versions", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())
				Expect(f.KubernetesResource("Deployment", moduleNamespace, "csi-controller").Exists()).To(BeFalse())
			})
		})

		Context("With global.prefix (global ModuleConfig) set", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("global", globalValues)
				f.ValuesSet("global.modulesImages", GetModulesImages())
				f.ValuesSetFromYaml("cloudProviderAzure", moduleValues)
				f.ValuesSet("global.prefix", "mcprefix")
				f.HelmRender()
			})

			It("uses global.prefix over the deprecated ClusterConfiguration.cloud.prefix", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())
				ccmSecret := f.KubernetesResource("Secret", moduleNamespace, "cloud-controller-manager")
				Expect(ccmSecret.Exists()).To(BeTrue())
				cloudConfig, err := base64.StdEncoding.DecodeString(ccmSecret.Field("data.cloud-config").String())
				Expect(err).ShouldNot(HaveOccurred())
				Expect(gjson.Get(string(cloudConfig), "securityGroupName").String()).To(Equal("mcprefix"))
				Expect(gjson.Get(string(cloudConfig), "routeTableName").String()).To(Equal("mcprefix"))
			})
		})
	})

	Context("Cloud data discoverer", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("cloudProviderAzure", moduleValues)
			f.HelmRender()
		})

		It("Should render cloud data discoverer deployment with two containers", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			d := f.KubernetesResource("Deployment", moduleNamespace, "cloud-data-discoverer")
			Expect(d.Exists()).To(BeTrue())

			Expect(d.Field("spec.template.spec.containers.0.name").String()).To(Equal("cloud-data-discoverer"))
			Expect(d.Field("spec.template.spec.containers.1.name").String()).To(Equal("kube-rbac-proxy"))
		})

		It("Should render secret field", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			s := f.KubernetesResource("Secret", moduleNamespace, "cloud-data-discoverer")
			Expect(s.Exists()).To(BeTrue())
		})
	})

	Context("vertical-pod-autoscaler module enabled", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("global.enabledModules", `["vertical-pod-autoscaler", "vertical-pod-autoscaler-crd"]`)
			f.ValuesSetFromYaml("cloudProviderAzure", moduleValues)
			f.HelmRender()
		})

		It("Should render VPA resource", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			d := f.KubernetesResource("VerticalPodAutoscaler", moduleNamespace, "cloud-data-discoverer")
			Expect(d.Exists()).To(BeTrue())
		})
	})

	Context("vertical-pod-autoscaler module disabled", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("global.enabledModules", `[]`)
			f.ValuesSetFromYaml("cloudProviderAzure", moduleValues)
			f.HelmRender()
		})

		It("Should render VPA resource", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			d := f.KubernetesResource("VerticalPodAutoscaler", moduleNamespace, "cloud-data-discoverer")
			Expect(d.Exists()).To(BeFalse())
		})
	})

	Context("Azure with existing CNI secret data", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("cloudProviderAzure", moduleValues)
			f.ValuesSet("cloudProviderAzure.internal.cniSecretData", base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf(`cni: %s
flannel: %s
`,
				base64.StdEncoding.EncodeToString([]byte("flannel")),
				base64.StdEncoding.EncodeToString([]byte(`{"podNetworkMode":"host-gw"}`)),
			))))
			f.HelmRender()
		})

		It("Should render CNI secret from internal value", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			cniSecret := f.KubernetesResource("Secret", "kube-system", "d8-cni-configuration")
			Expect(cniSecret.Exists()).To(BeTrue())
			Expect(cniSecret.Field("data.cni").String()).To(Equal(base64.StdEncoding.EncodeToString([]byte("flannel"))))
			Expect(cniSecret.Field("data.flannel").String()).To(Equal(base64.StdEncoding.EncodeToString([]byte(`{"podNetworkMode":"host-gw"}`))))
			Expect(cniSecret.Field("data.cilium").Exists()).To(BeFalse())
		})
	})
})

var _ = Describe("Module :: cloud-provider-azure :: InfraProvider dual-publish ::", func() {
	f := SetupHelmConfig(``)

	BeforeEach(func() {
		useCurrentGlobalHelmSchemas(f)
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("cloudProviderAzure", moduleValues)
	})

	Context("when the core supports InfraProvider", func() {
		BeforeEach(func() {
			f.ValuesSet("global.discovery.apiVersions", []string{"deckhouse.io/v1alpha1/InfraProvider"})
			f.HelmRender()
		})

		It("publishes the provider, parameters, MCM templates, and aggregated RBAC", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			provider := f.KubernetesGlobalResource("InfraProvider", "azure")
			Expect(provider.Exists()).To(BeTrue())
			Expect(provider.Field(`metadata.annotations.helm\.sh/resource-policy`).String()).To(Equal("keep"))
			revision := provider.Field(`metadata.annotations.infra-provider\.deckhouse\.io/release-revision`).String()
			Expect(revision).NotTo(BeEmpty())

			parameters := f.KubernetesResource("Secret", moduleNamespace, "d8-cloud-provider-azure-parameters")
			providerMCM := f.KubernetesResource("Secret", moduleNamespace, "d8-cloud-provider-azure-mcm")
			for _, secret := range []object_store.KubeObject{parameters, providerMCM} {
				Expect(secret.Exists()).To(BeTrue())
				Expect(secret.Field(`metadata.annotations.infra-provider\.deckhouse\.io/release-revision`).String()).To(Equal(revision))
			}
			for _, key := range []string{`parameters\.yaml`, `zones\.yaml`, "region", "configSource", "sshPublicKey"} {
				Expect(parameters.Field("data."+key).Exists()).To(BeTrue(), key)
			}

			legacyRegistration := f.KubernetesResource("Secret", "kube-system", "d8-node-manager-cloud-provider")
			Expect(legacyRegistration.Field(`metadata.annotations.infra-provider\.deckhouse\.io/dual-publish`).String()).To(Equal("true"))
			legacyParameters, err := base64.StdEncoding.DecodeString(legacyRegistration.Field("data.azure").String())
			Expect(err).ShouldNot(HaveOccurred())
			publishedParameters, err := base64.StdEncoding.DecodeString(parameters.Field(`data.parameters\.yaml`).String())
			Expect(err).ShouldNot(HaveOccurred())
			Expect(string(publishedParameters)).To(MatchYAML(string(legacyParameters)))
			configSource, err := base64.StdEncoding.DecodeString(parameters.Field("data.configSource").String())
			Expect(err).ShouldNot(HaveOccurred())
			Expect(string(configSource)).To(Equal("clusterConfiguration"))

			legacyMCM := f.KubernetesResource("Secret", "kube-system", "d8-cloud-provider-azure-mcm")
			Expect(legacyMCM.Exists()).To(BeTrue())
			Expect(providerMCM.Field(`data.machine-class\.checksum`).String()).To(Equal(legacyMCM.Field(`data.machine-class\.checksum`).String()))
			machineClass, err := base64.StdEncoding.DecodeString(providerMCM.Field(`data.machine-class\.yaml`).String())
			Expect(err).ShouldNot(HaveOccurred())
			Expect(string(machineClass)).To(ContainSubstring(".provider"))
			Expect(string(machineClass)).NotTo(ContainSubstring(".Values.nodeManager.internal.cloudProvider.azure"))

			Expect(f.KubernetesResource("Role", moduleNamespace, "d8:cloud-provider-azure:node-controller").Exists()).To(BeTrue())
			instanceClassRole := f.KubernetesGlobalResource("ClusterRole", "d8:cloud-provider-azure:infra-provider-instance-class")
			Expect(instanceClassRole.Field(`metadata.labels.terraform-manager\.deckhouse\.io/aggregate-to-terraform-auto-converger`).String()).To(Equal("true"))
			Expect(f.KubernetesGlobalResource("ClusterRole", "d8:cloud-provider-azure:infra-provider-node-controller").Exists()).To(BeTrue())
			Expect(f.KubernetesGlobalResource("ClusterRole", "d8:cloud-provider-azure:infra-provider-cluster-autoscaler").Exists()).To(BeTrue())
		})
	})

	Context("when the core does not support InfraProvider", func() {
		BeforeEach(func() {
			f.ValuesSet("global.discovery.apiVersions", []string{})
			f.HelmRender()
		})

		It("keeps only the legacy publication", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(f.KubernetesGlobalResource("InfraProvider", "azure").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Secret", moduleNamespace, "d8-cloud-provider-azure-parameters").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Secret", moduleNamespace, "d8-cloud-provider-azure-mcm").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Secret", "kube-system", "d8-cloud-provider-azure-mcm").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("Secret", "kube-system", "d8-node-manager-cloud-provider").Exists()).To(BeTrue())
		})
	})
})
