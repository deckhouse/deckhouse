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
2. There are applications which must be deployed — cloud-controller-manager, pd-csi-driver.

*/

package template_tests

import (
	"encoding/base64"
	"fmt"
	"regexp"
	"sort"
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

var (
	zonesRE   = regexp.MustCompile(`--zone=([a-z]+)`)
	projectRE = regexp.MustCompile(`--project=([a-z\-]+)`)
)

const providerID = "gcp"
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
      provider: GCP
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
    storageClasses:
    - name: pd-standard-not-replicated
      type: pd-standard
      replicationType: none
    - name: pd-standard-replicated
      type: pd-standard
      replicationType: regional-pd
    - name: pd-balanced-not-replicated
      type: pd-balanced
      replicationType: none
    - name: pd-balanced-replicated
      type: pd-balanced
      replicationType: regional-pd
    - name: pd-ssd-not-replicated
      type: pd-ssd
      replicationType: none
    - name: pd-ssd-replicated
      type: pd-ssd
      replicationType: regional-pd
    providerClusterConfiguration:
      apiVersion: deckhouse.io/v1
      kind: GCPClusterConfiguration
      layout: WithoutNAT
      sshKey: "mysshkey"
      subnetworkCIDR: 10.160.0.0/16
      masterNodeGroup:
        replicas: 1
        zones:
          - test-a
        instanceClass:
          machineType: n1-standard-4
          image: ubuntu
          diskSizeGB: 20
          disableExternalIP: false
      provider:
        region: myregion
        serviceAccountJSON: '{"project_id": "test"}'
    providerDiscoveryData:
      apiVersion: deckhouse.io/v1
      kind: GCPCloudDiscoveryData
      networkName: mynetname
      subnetworkName: mysubnetname
      zones: ["zonea", "zoneb"]
      disableExternalIP: false
      instances:
        image: image
        diskSizeGb: 50
        diskType: disk-type
        networkTags: ["tag1", "tag2"]
        labels:
            test: test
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

const moduleNamespace = "d8-cloud-provider-gcp"

var _ = Describe("Module :: cloud-provider-gcp :: helm template ::", func() {
	f := SetupHelmConfig(``)

	It("renders the snapshot class when its API is available", func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("cloudProviderGcp", moduleValues)
		const snapshotClassAPI = "snapshot.storage.k8s.io/v1/VolumeSnapshotClass"

		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())
		Expect(f.KubernetesGlobalResource("VolumeSnapshotClass", "gke").Exists()).To(BeFalse())

		f.HelmRender(WithAPIVersions(snapshotClassAPI))
		Expect(f.RenderError).ShouldNot(HaveOccurred())
		Expect(f.KubernetesGlobalResource("VolumeSnapshotClass", "gke").Exists()).To(BeTrue())

		f.ValuesSet("global.discovery.apiVersions", []string{snapshotClassAPI})
		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())
		Expect(f.KubernetesGlobalResource("VolumeSnapshotClass", "gke").Exists()).To(BeTrue())
	})

	Context("GCP", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("cloudProviderGcp", moduleValues)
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
			ccmCR := f.KubernetesGlobalResource("ClusterRole", "d8:cloud-provider-gcp:cloud-controller-manager")
			ccmCRB := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:cloud-provider-gcp:cloud-controller-manager")
			ccmSecret := f.KubernetesResource("Secret", moduleNamespace, "cloud-controller-manager")

			pdCSISS := f.KubernetesResource("Deployment", moduleNamespace, "csi-controller")
			pdCSICSIDriver := f.KubernetesGlobalResource("CSIDriver", "pd.csi.storage.gke.io")
			pdCSIDS := f.KubernetesResource("DaemonSet", moduleNamespace, "csi-node")
			pdCSIControllerSA := f.KubernetesResource("ServiceAccount", moduleNamespace, "csi")
			pdCSIProvisionerCR := f.KubernetesGlobalResource("ClusterRole", "d8:cloud-provider-gcp:csi:controller:external-provisioner")
			pdCSIProvisionerCRB := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:cloud-provider-gcp:csi:controller:external-provisioner")
			pdCSIAttacherCR := f.KubernetesGlobalResource("ClusterRole", "d8:cloud-provider-gcp:csi:controller:external-attacher")
			pdCSIAttacherCRB := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:cloud-provider-gcp:csi:controller:external-attacher")
			pdCSIResizerCR := f.KubernetesGlobalResource("ClusterRole", "d8:cloud-provider-gcp:csi:controller:external-resizer")
			pdCSIResizerCRB := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:cloud-provider-gcp:csi:controller:external-resizer")
			pdCSIStandardNotReplicatedSC := f.KubernetesGlobalResource("StorageClass", "pd-standard-not-replicated")
			pdCSIStandardReplicatedSC := f.KubernetesGlobalResource("StorageClass", "pd-standard-replicated")
			pdCSIBalancedNotReplicatedSC := f.KubernetesGlobalResource("StorageClass", "pd-balanced-not-replicated")
			pdCSIBalancedReplicatedSC := f.KubernetesGlobalResource("StorageClass", "pd-balanced-replicated")
			pdCSISSDNotReplicatedSC := f.KubernetesGlobalResource("StorageClass", "pd-ssd-not-replicated")
			pdCSISSDReplicatedSC := f.KubernetesGlobalResource("StorageClass", "pd-ssd-replicated")

			userAuthzUser := f.KubernetesGlobalResource("ClusterRole", "d8:user-authz:cloud-provider-gcp:user")
			userAuthzClusterAdmin := f.KubernetesGlobalResource("ClusterRole", "d8:user-authz:cloud-provider-gcp:cluster-admin")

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
  - gcpinstanceclasses
  verbs:
  - get
  - list
  - watch`))
			Expect(userAuthzClusterAdmin.Field("rules").String()).To(MatchYAML(`
- apiGroups:
  - deckhouse.io
  resources:
  - gcpinstanceclasses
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
          "disableExternalIP": false,
          "diskSizeGb": 50,
          "diskType": "disk-type",
          "image": "image",
          "labels": {
            "test": "test"
          },
          "networkName": "mynetname",
          "networkTags": [
            "tag1",
            "tag2"
          ],
          "region": "myregion",
          "serviceAccountJSON": "{\"project_id\": \"test\"}",
          "sshKey": "mysshkey",
          "subnetworkName": "mysubnetname"
        }`

			providerRegistrationData, err := base64.StdEncoding.DecodeString(providerRegistrationSecret.Field("data.gcp").String())
			Expect(err).ShouldNot(HaveOccurred())
			Expect(string(providerRegistrationData)).To(MatchJSON(expectedProviderRegistrationJSON))

			providerSpecificRegistrationData, err := base64.StdEncoding.DecodeString(providerSpecificRegistrationSecret.Field("data.gcp").String())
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
			Expect(ccmSA.Exists()).To(BeTrue())
			Expect(ccmCR.Exists()).To(BeTrue())
			Expect(ccmCRB.Exists()).To(BeTrue())
			Expect(ccmSecret.Exists()).To(BeTrue())

			Expect(pdCSICSIDriver.Exists()).To(BeTrue())
			Expect(pdCSISS.Exists()).To(BeTrue())
			Expect(pdCSISS.Field("spec.template.spec.containers.0.args").String()).ToNot(ContainSubstring("--enable-capacity"))
			Expect(pdCSISS.Field("spec.template.spec.containers.0.args").String()).ToNot(ContainSubstring("--capacity-ownerref-level=2"))
			Expect(pdCSISS.Field("spec.template.spec.dnsPolicy").String()).To(Equal("ClusterFirstWithHostNet"))
			Expect(pdCSIDS.Exists()).To(BeTrue())
			Expect(pdCSIDS.Field("spec.template.spec.dnsPolicy").String()).To(Equal("ClusterFirstWithHostNet"))
			Expect(pdCSIDS.Field("spec.template.spec.serviceAccountName").String()).To(Equal("csi"))
			Expect(pdCSIControllerSA.Exists()).To(BeTrue())
			Expect(pdCSIProvisionerCR.Exists()).To(BeTrue())
			Expect(pdCSIProvisionerCRB.Exists()).To(BeTrue())
			Expect(pdCSIAttacherCR.Exists()).To(BeTrue())
			Expect(pdCSIAttacherCRB.Exists()).To(BeTrue())
			Expect(pdCSIResizerCR.Exists()).To(BeTrue())
			Expect(pdCSIResizerCRB.Exists()).To(BeTrue())
			Expect(pdCSIStandardNotReplicatedSC.Exists()).To(BeTrue())
			Expect(pdCSIStandardReplicatedSC.Exists()).To(BeTrue())
			Expect(pdCSIBalancedNotReplicatedSC.Exists()).To(BeTrue())
			Expect(pdCSIBalancedReplicatedSC.Exists()).To(BeTrue())
			Expect(pdCSISSDNotReplicatedSC.Exists()).To(BeTrue())
			Expect(pdCSISSDReplicatedSC.Exists()).To(BeTrue())

			Expect(pdCSIStandardNotReplicatedSC.Field("metadata.annotations").String()).To(MatchYAML(`
storageclass.kubernetes.io/is-default-class: "true"
`))

			Expect(userAuthzUser.Exists()).To(BeTrue())
			Expect(userAuthzClusterAdmin.Exists()).To(BeTrue())

			Expect(cddDeployment.Exists()).To(BeTrue())
			Expect(cddDeployment.Field("spec.template.spec.dnsPolicy").String()).To(Equal("ClusterFirstWithHostNet"))
			Expect(cddDeployment.Field("spec.template.spec.tolerations").String()).To(MatchYAML(tolerationsAnyNodeWithUninitialized))
		})

		It("must not render security labels and SPE without admission-policy-engine", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			namespace := f.KubernetesGlobalResource("Namespace", moduleNamespace)
			Expect(namespace.Exists()).To(BeTrue())
			Expect(namespace.Field("metadata.labels.security\\.deckhouse\\.io/enable-security-policy-check").Exists()).To(BeFalse())

			ccmDeployment := f.KubernetesResource("Deployment", moduleNamespace, "cloud-controller-manager")
			Expect(ccmDeployment.Field("spec.template.metadata.labels.security\\.deckhouse\\.io/security-policy-exception").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("SecurityPolicyException", moduleNamespace, "cloud-controller-manager").Exists()).To(BeFalse())

			csiControllerDeployment := f.KubernetesResource("Deployment", moduleNamespace, "csi-controller")
			Expect(csiControllerDeployment.Field("spec.template.metadata.labels.security\\.deckhouse\\.io/security-policy-exception").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("SecurityPolicyException", moduleNamespace, "csi-controller").Exists()).To(BeFalse())

			csiNodeDaemonSet := f.KubernetesResource("DaemonSet", moduleNamespace, "csi-node")
			Expect(csiNodeDaemonSet.Field("spec.template.metadata.labels.security\\.deckhouse\\.io/security-policy-exception").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("SecurityPolicyException", moduleNamespace, "csi-node").Exists()).To(BeFalse())

			cddDeployment := f.KubernetesResource("Deployment", moduleNamespace, "cloud-data-discoverer")
			Expect(cddDeployment.Field("spec.template.metadata.labels.security\\.deckhouse\\.io/security-policy-exception").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("SecurityPolicyException", moduleNamespace, "cloud-data-discoverer").Exists()).To(BeFalse())
		})

		Context("Unsupported Kubernetes version", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("global", globalValues)
				f.ValuesSet("global.modulesImages", GetModulesImages())
				f.ValuesSetFromYaml("cloudProviderGcp", moduleValues)
				f.ValuesSet("global.discovery.kubernetesVersion", "1.17.8")
				f.HelmRender()
			})

			It("CCM and CSI controller should not be present on unsupported Kubernetes versions", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())
				Expect(f.KubernetesResource("Deployment", moduleNamespace, "cloud-controller-manager").Exists()).To(BeFalse())
				Expect(f.KubernetesResource("Deployment", moduleNamespace, "csi-controller").Exists()).To(BeFalse())
			})
		})
	})

	Context("GCP with default StorageClass specified", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("cloudProviderGcp", moduleValues)
			f.ValuesSetFromYaml("global.discovery.defaultStorageClass", `pd-ssd-replicated`)
			f.HelmRender()
		})

		It("Everything must render properly with proper default StorageClass", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			pdCSIStandardNotReplicatedSC := f.KubernetesGlobalResource("StorageClass", "pd-standard-not-replicated")
			pdCSIStandardReplicatedSC := f.KubernetesGlobalResource("StorageClass", "pd-standard-replicated")
			pdCSIBalancedNotReplicatedSC := f.KubernetesGlobalResource("StorageClass", "pd-balanced-not-replicated")
			pdCSIBalancedReplicatedSC := f.KubernetesGlobalResource("StorageClass", "pd-balanced-replicated")
			pdCSISSDNotReplicatedSC := f.KubernetesGlobalResource("StorageClass", "pd-ssd-not-replicated")
			pdCSISSDReplicatedSC := f.KubernetesGlobalResource("StorageClass", "pd-ssd-replicated")

			Expect(pdCSIStandardNotReplicatedSC.Exists()).To(BeTrue())
			Expect(pdCSIStandardReplicatedSC.Exists()).To(BeTrue())
			Expect(pdCSIBalancedNotReplicatedSC.Exists()).To(BeTrue())
			Expect(pdCSIBalancedReplicatedSC.Exists()).To(BeTrue())
			Expect(pdCSISSDNotReplicatedSC.Exists()).To(BeTrue())
			Expect(pdCSISSDReplicatedSC.Exists()).To(BeTrue())

			Expect(pdCSIStandardNotReplicatedSC.Field(`metadata.annotations.storageclass\.kubernetes\.io/is-default-class`).Exists()).To(BeFalse())
			Expect(pdCSIStandardReplicatedSC.Field(`metadata.annotations.storageclass\.kubernetes\.io/is-default-class`).Exists()).To(BeFalse())
			Expect(pdCSIBalancedNotReplicatedSC.Field(`metadata.annotations.storageclass\.kubernetes\.io/is-default-class`).Exists()).To(BeFalse())
			Expect(pdCSIBalancedReplicatedSC.Field(`metadata.annotations.storageclass\.kubernetes\.io/is-default-class`).Exists()).To(BeFalse())
			Expect(pdCSISSDNotReplicatedSC.Field(`metadata.annotations.storageclass\.kubernetes\.io/is-default-class`).Exists()).To(BeFalse())
			Expect(pdCSISSDReplicatedSC.Field("metadata.annotations").String()).To(MatchYAML(`
storageclass.kubernetes.io/is-default-class: "true"
`))
		})
	})

	Context("Cloud data discoverer", func() {
		deployment := func(f *Config) object_store.KubeObject {
			return f.KubernetesResource("Deployment", moduleNamespace, "cloud-data-discoverer")
		}

		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("cloudProviderGcp", moduleValues)
			f.ValuesSet("cloudProviderGcp.internal.providerClusterConfiguration.provider.serviceAccountJSON", `{"project_id": "my-proj"}`)
			f.HelmRender()
		})

		It("Should render cloud data discoverer deployment with two containers", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			d := deployment(f)
			Expect(d.Exists()).To(BeTrue())

			Expect(d.Field("spec.template.spec.containers.0.name").String()).To(Equal("cloud-data-discoverer"))
			Expect(d.Field("spec.template.spec.containers.1.name").String()).To(Equal("kube-rbac-proxy"))
		})

		It("Should render all zones in arguments", func() {
			d := deployment(f)
			Expect(d.Exists()).To(BeTrue())

			args := d.Field("spec.template.spec.containers.0.args").Array()
			zones := make([]string, 0, 2)

			for _, a := range args {
				found := zonesRE.FindAllStringSubmatch(a.String(), -1)
				if len(found) > 0 {
					zones = append(zones, found[0][1])
				}
			}

			sort.Strings(zones)

			Expect(zones).To(Equal([]string{"zonea", "zoneb"}))
		})

		It("Should render project in arguments", func() {
			d := deployment(f)
			Expect(d.Exists()).To(BeTrue())

			args := d.Field("spec.template.spec.containers.0.args").Array()

			project := ""
			for _, a := range args {
				found := projectRE.FindAllStringSubmatch(a.String(), -1)
				if len(found) > 0 {
					project = found[0][1]
				}
			}
			Expect(project).To(Equal("my-proj"))
		})

		Context("vertical-pod-autoscaler module enabled", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("global", globalValues)
				f.ValuesSet("global.modulesImages", GetModulesImages())
				f.ValuesSetFromYaml("global.enabledModules", `["vertical-pod-autoscaler", "vertical-pod-autoscaler-crd"]`)
				f.ValuesSetFromYaml("cloudProviderGcp", moduleValues)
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
				f.ValuesSetFromYaml("cloudProviderGcp", moduleValues)
				f.HelmRender()
			})

			It("Should render VPA resource", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				d := f.KubernetesResource("VerticalPodAutoscaler", moduleNamespace, "cloud-data-discoverer")
				Expect(d.Exists()).To(BeFalse())
			})
		})
	})

	Context("GCP with existing CNI secret data", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("cloudProviderGcp", moduleValues)
			f.ValuesSet("cloudProviderGcp.internal.cniSecretData", base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf(`cni: %s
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

	Context("GCP :: admission-policy-engine compatibility", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("cloudProviderGcp", moduleValues)
			f.ValuesSet("global.enabledModules", []string{
				"vertical-pod-autoscaler",
				"vertical-pod-autoscaler-crd",
				"admission-policy-engine",
				"admission-policy-engine-crd",
				"cloud-provider-gcp",
			})
			f.HelmRender(WithAPIVersions("deckhouse.io/v1alpha1/SecurityPolicyException"))
		})

		It("must render core workloads with admission-policy-engine enabled", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			namespace := f.KubernetesGlobalResource("Namespace", moduleNamespace)
			Expect(namespace.Exists()).To(BeTrue())

			ccmDeployment := f.KubernetesResource("Deployment", moduleNamespace, "cloud-controller-manager")
			Expect(ccmDeployment.Exists()).To(BeTrue())
			Expect(ccmDeployment.Field("spec.template.spec.hostNetwork").Bool()).To(BeTrue())
			Expect(ccmDeployment.Field("spec.template.spec.dnsPolicy").String()).To(Equal("Default"))
			Expect(f.KubernetesResource("VerticalPodAutoscaler", moduleNamespace, "cloud-controller-manager").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("PodDisruptionBudget", moduleNamespace, "cloud-controller-manager").Exists()).To(BeTrue())

			csiControllerDeployment := f.KubernetesResource("Deployment", moduleNamespace, "csi-controller")
			Expect(csiControllerDeployment.Exists()).To(BeTrue())
			Expect(csiControllerDeployment.Field("spec.template.spec.dnsPolicy").String()).To(Equal("ClusterFirstWithHostNet"))

			csiNodeDaemonSet := f.KubernetesResource("DaemonSet", moduleNamespace, "csi-node")
			Expect(csiNodeDaemonSet.Exists()).To(BeTrue())
			Expect(csiNodeDaemonSet.Field("spec.template.spec.dnsPolicy").String()).To(Equal("ClusterFirstWithHostNet"))

			cddDeployment := f.KubernetesResource("Deployment", moduleNamespace, "cloud-data-discoverer")
			Expect(cddDeployment.Exists()).To(BeTrue())
			Expect(cddDeployment.Field("spec.template.spec.dnsPolicy").String()).To(Equal("ClusterFirstWithHostNet"))
		})

		It("must render Namespace labels", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			namespace := f.KubernetesGlobalResource("Namespace", moduleNamespace)
			Expect(namespace.Exists()).To(BeTrue())
			Expect(namespace.Field("metadata.labels.security\\.deckhouse\\.io/enable-security-policy-check").String()).To(Equal("true"))
		})

		It("must render SecurityPolicyException for cloud-controller-manager", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			ccmDeployment := f.KubernetesResource("Deployment", moduleNamespace, "cloud-controller-manager")
			Expect(ccmDeployment.Exists()).To(BeTrue())
			Expect(ccmDeployment.Field("spec.template.metadata.labels.security\\.deckhouse\\.io/security-policy-exception").String()).To(Equal("cloud-controller-manager"))

			securityPolicyException := f.KubernetesResource("SecurityPolicyException", moduleNamespace, "cloud-controller-manager")
			Expect(securityPolicyException.Exists()).To(BeTrue())
			Expect(securityPolicyException.Field("spec.network.hostNetwork.allowedValue").Bool()).To(BeTrue())
			Expect(securityPolicyException.Field("spec.volumes.hostPath.allowedValues").Array()).To(
				ConsistOf(
					And(
						WithTransform(func(v gjson.Result) string { return v.Get("path").String() }, Equal("/etc/kubernetes/pki")),
						WithTransform(func(v gjson.Result) bool { return v.Get("readOnly").Bool() }, BeTrue()),
					),
				),
			)
		})

		It("must render SecurityPolicyException for csi-controller", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			csiControllerDeployment := f.KubernetesResource("Deployment", moduleNamespace, "csi-controller")
			Expect(csiControllerDeployment.Exists()).To(BeTrue())
			Expect(csiControllerDeployment.Field("spec.template.metadata.labels.security\\.deckhouse\\.io/security-policy-exception").String()).To(Equal("csi-controller"))

			securityPolicyException := f.KubernetesResource("SecurityPolicyException", moduleNamespace, "csi-controller")
			Expect(securityPolicyException.Exists()).To(BeTrue())
			Expect(securityPolicyException.Field("spec.network.hostNetwork.allowedValue").Bool()).To(BeTrue())
			Expect(securityPolicyException.Field("spec.volumes.hostPath.allowedValues").Exists()).To(BeFalse())
		})

		It("must render SecurityPolicyException for csi-node", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			csiNodeDaemonSet := f.KubernetesResource("DaemonSet", moduleNamespace, "csi-node")
			Expect(csiNodeDaemonSet.Exists()).To(BeTrue())
			Expect(csiNodeDaemonSet.Field("spec.template.metadata.labels.security\\.deckhouse\\.io/security-policy-exception").String()).To(Equal("csi-node"))

			securityPolicyException := f.KubernetesResource("SecurityPolicyException", moduleNamespace, "csi-node")
			Expect(securityPolicyException.Exists()).To(BeTrue())
			Expect(securityPolicyException.Field("spec.network.hostNetwork.allowedValue").Bool()).To(BeTrue())
			Expect(securityPolicyException.Field("spec.securityContext.privileged.allowedValue").Bool()).To(BeTrue())
			Expect(securityPolicyException.Field("spec.volumes.hostPath.allowedValues").Array()).To(
				ConsistOf(
					And(
						WithTransform(func(v gjson.Result) string { return v.Get("path").String() }, Equal("/var/lib/kubelet/plugins_registry/")),
						WithTransform(func(v gjson.Result) bool { return v.Get("readOnly").Bool() }, BeFalse()),
					),
					And(
						WithTransform(func(v gjson.Result) string { return v.Get("path").String() }, Equal("/var/lib/kubelet")),
						WithTransform(func(v gjson.Result) bool { return v.Get("readOnly").Bool() }, BeFalse()),
					),
					And(
						WithTransform(func(v gjson.Result) string { return v.Get("path").String() }, Equal("/var/lib/kubelet/csi-plugins/pd.csi.storage.gke.io/")),
						WithTransform(func(v gjson.Result) bool { return v.Get("readOnly").Bool() }, BeFalse()),
					),
					And(
						WithTransform(func(v gjson.Result) string { return v.Get("path").String() }, Equal("/dev")),
						WithTransform(func(v gjson.Result) bool { return v.Get("readOnly").Bool() }, BeFalse()),
					),
					And(
						WithTransform(func(v gjson.Result) string { return v.Get("path").String() }, Equal("/etc/udev")),
						WithTransform(func(v gjson.Result) bool { return v.Get("readOnly").Bool() }, BeFalse()),
					),
					And(
						WithTransform(func(v gjson.Result) string { return v.Get("path").String() }, Equal("/lib/udev")),
						WithTransform(func(v gjson.Result) bool { return v.Get("readOnly").Bool() }, BeFalse()),
					),
					And(
						WithTransform(func(v gjson.Result) string { return v.Get("path").String() }, Equal("/run/udev")),
						WithTransform(func(v gjson.Result) bool { return v.Get("readOnly").Bool() }, BeFalse()),
					),
					And(
						WithTransform(func(v gjson.Result) string { return v.Get("path").String() }, Equal("/sys")),
						WithTransform(func(v gjson.Result) bool { return v.Get("readOnly").Bool() }, BeFalse()),
					),
				),
			)
		})

		It("must not render SecurityPolicyException for cloud-data-discoverer", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			cddDeployment := f.KubernetesResource("Deployment", moduleNamespace, "cloud-data-discoverer")
			Expect(cddDeployment.Exists()).To(BeTrue())
			Expect(cddDeployment.Field("spec.template.metadata.labels.security\\.deckhouse\\.io/security-policy-exception").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("SecurityPolicyException", moduleNamespace, "cloud-data-discoverer").Exists()).To(BeFalse())
		})
	})

	Context("GCP :: bootstrap compatibility", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("cloudProviderGcp", moduleValues)
			f.ValuesSet("global.clusterIsBootstrapped", false)
			f.HelmRender()
		})

		It("must keep bootstrap-specific DNS and env behavior", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			ccmDeployment := f.KubernetesResource("Deployment", moduleNamespace, "cloud-controller-manager")
			Expect(ccmDeployment.Exists()).To(BeTrue())
			Expect(ccmDeployment.Field("spec.template.spec.dnsPolicy").String()).To(Equal("Default"))
			Expect(ccmDeployment.Field("spec.template.spec.containers.0.env.0.name").String()).To(Equal("KUBERNETES_SERVICE_HOST"))
			Expect(ccmDeployment.Field("spec.template.spec.containers.0.env.0.valueFrom.fieldRef.fieldPath").String()).To(Equal("status.hostIP"))
			Expect(ccmDeployment.Field("spec.template.spec.containers.0.env.1.name").String()).To(Equal("KUBERNETES_SERVICE_PORT"))
			Expect(ccmDeployment.Field("spec.template.spec.containers.0.env.1.value").String()).To(Equal("6443"))

			cddDeployment := f.KubernetesResource("Deployment", moduleNamespace, "cloud-data-discoverer")
			Expect(cddDeployment.Exists()).To(BeTrue())
			Expect(cddDeployment.Field("spec.template.spec.dnsPolicy").String()).To(Equal("Default"))

			csiControllerDeployment := f.KubernetesResource("Deployment", moduleNamespace, "csi-controller")
			Expect(csiControllerDeployment.Exists()).To(BeTrue())
			Expect(csiControllerDeployment.Field("spec.template.spec.dnsPolicy").String()).To(Equal("Default"))

			csiNodeDaemonSet := f.KubernetesResource("DaemonSet", moduleNamespace, "csi-node")
			Expect(csiNodeDaemonSet.Exists()).To(BeTrue())
			Expect(csiNodeDaemonSet.Field("spec.template.spec.dnsPolicy").String()).To(Equal("Default"))
		})
	})
})

var _ = Describe("Module :: cloud-provider-gcp :: InfraProvider dual-publish ::", func() {
	f := SetupHelmConfig(``)

	BeforeEach(func() {
		useCurrentGlobalHelmSchemas(f)
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("cloudProviderGcp", moduleValues)
	})

	Context("when the core supports InfraProvider", func() {
		BeforeEach(func() {
			f.ValuesSet("global.discovery.apiVersions", []string{"deckhouse.io/v1alpha1/InfraProvider"})
			f.HelmRender()
		})

		It("publishes the provider, parameters, MCM templates, and aggregated RBAC", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			provider := f.KubernetesGlobalResource("InfraProvider", "gcp")
			Expect(provider.Exists()).To(BeTrue())
			Expect(provider.Field(`metadata.annotations.helm\.sh/resource-policy`).String()).To(Equal("keep"))
			revision := provider.Field(`metadata.annotations.infra-provider\.deckhouse\.io/release-revision`).String()
			Expect(revision).NotTo(BeEmpty())

			parameters := f.KubernetesResource("Secret", moduleNamespace, "d8-cloud-provider-gcp-parameters")
			providerMCM := f.KubernetesResource("Secret", moduleNamespace, "d8-cloud-provider-gcp-mcm")
			for _, secret := range []object_store.KubeObject{parameters, providerMCM} {
				Expect(secret.Exists()).To(BeTrue())
				Expect(secret.Field(`metadata.annotations.infra-provider\.deckhouse\.io/release-revision`).String()).To(Equal(revision))
			}
			for _, key := range []string{`parameters\.yaml`, `zones\.yaml`, "region", "configSource", "sshPublicKey"} {
				Expect(parameters.Field("data."+key).Exists()).To(BeTrue(), key)
			}

			legacyRegistration := f.KubernetesResource("Secret", "kube-system", "d8-node-manager-cloud-provider")
			Expect(legacyRegistration.Field(`metadata.annotations.infra-provider\.deckhouse\.io/dual-publish`).String()).To(Equal("true"))
			legacyParameters, err := base64.StdEncoding.DecodeString(legacyRegistration.Field("data.gcp").String())
			Expect(err).ShouldNot(HaveOccurred())
			publishedParameters, err := base64.StdEncoding.DecodeString(parameters.Field(`data.parameters\.yaml`).String())
			Expect(err).ShouldNot(HaveOccurred())
			Expect(string(publishedParameters)).To(MatchYAML(string(legacyParameters)))
			configSource, err := base64.StdEncoding.DecodeString(parameters.Field("data.configSource").String())
			Expect(err).ShouldNot(HaveOccurred())
			Expect(string(configSource)).To(Equal("clusterConfiguration"))

			legacyMCM := f.KubernetesResource("Secret", "kube-system", "d8-cloud-provider-gcp-mcm")
			Expect(legacyMCM.Exists()).To(BeTrue())
			Expect(providerMCM.Field(`data.machine-class\.checksum`).String()).To(Equal(legacyMCM.Field(`data.machine-class\.checksum`).String()))
			machineClass, err := base64.StdEncoding.DecodeString(providerMCM.Field(`data.machine-class\.yaml`).String())
			Expect(err).ShouldNot(HaveOccurred())
			Expect(string(machineClass)).To(ContainSubstring(".provider"))
			Expect(string(machineClass)).NotTo(ContainSubstring(".Values.nodeManager.internal.cloudProvider.gcp"))

			Expect(f.KubernetesResource("Role", moduleNamespace, "d8:cloud-provider-gcp:node-controller").Exists()).To(BeTrue())
			instanceClassRole := f.KubernetesGlobalResource("ClusterRole", "d8:cloud-provider-gcp:infra-provider-instance-class")
			Expect(instanceClassRole.Field(`metadata.labels.terraform-manager\.deckhouse\.io/aggregate-to-terraform-auto-converger`).String()).To(Equal("true"))
			Expect(f.KubernetesGlobalResource("ClusterRole", "d8:cloud-provider-gcp:infra-provider-node-controller").Exists()).To(BeTrue())
			Expect(f.KubernetesGlobalResource("ClusterRole", "d8:cloud-provider-gcp:infra-provider-cluster-autoscaler").Exists()).To(BeTrue())
		})
	})

	Context("when the core does not support InfraProvider", func() {
		BeforeEach(func() {
			f.ValuesSet("global.discovery.apiVersions", []string{})
			f.HelmRender()
		})

		It("keeps only the legacy publication", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(f.KubernetesGlobalResource("InfraProvider", "gcp").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Secret", moduleNamespace, "d8-cloud-provider-gcp-parameters").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Secret", moduleNamespace, "d8-cloud-provider-gcp-mcm").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Secret", "kube-system", "d8-cloud-provider-gcp-mcm").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("Secret", "kube-system", "d8-node-manager-cloud-provider").Exists()).To(BeTrue())
		})
	})
})
