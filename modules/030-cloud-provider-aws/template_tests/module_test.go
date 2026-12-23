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
2. There are applications which must be deployed — cloud-controller-manager, ebs-csi-driver.

*/

package template_tests

import (
	"encoding/base64"
	"fmt"
	"testing"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	"github.com/deckhouse/deckhouse/go_lib/k8sversions"
	. "github.com/deckhouse/deckhouse/testing/helm"
	"github.com/deckhouse/deckhouse/testing/library/object_store"
)

func Test(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "")
}

const providerID = "aws"
const nameLabelKey = "cloud-provider\\.deckhouse\\.io/name"
const registrationLabelKey = "cloud-provider\\.deckhouse\\.io/registration"
const ephemeralNodesTemplatesLabelKey = "cloud-provider\\.deckhouse\\.io/ephemeral-nodes-templates"
const bashibleLabelKey = "cloud-provider\\.deckhouse\\.io/bashible"

var globalValues = `
  clusterIsBootstrapped: true
  enabledModules: ["vertical-pod-autoscaler", "vertical-pod-autoscaler-crd"]
  clusterConfiguration:
    apiVersion: deckhouse.io/v1
    cloud:
      prefix: sandbox
      provider: AWS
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
      master:
        __ConstantChoices__: "3"
    podSubnet: 10.0.1.0/16
    kubernetesVersion: ` + k8sversions.Default().Full + `
`

const moduleValues = `
  internal:
    storageClasses:
      - name: gp2
        type: gp2
      - name: st1
        type: st1
      - name: iops-foo
        type: io1
        iopsPerGB: "5"
      - name: gp3-foo
        type: gp3
        iops: "3000"
        throughput: "125"
    zoneToSubnetIdMap:
      zonea: aaa
      zoneb: bbb
    providerAccessKeyId: myprovacckeyid
    providerSecretAccessKey: myprovsecretaccesskey
    zones: ["zonea", "zoneb"]
    region: myregion
    imdsv2: false
    instances:
      ami: ami-aaabbbccc
      associatePublicIPAddress: true
      iamProfileName: myiamprofile
      additionalSecurityGroups: ["id1", "id2"]
    loadBalancerSecurityGroup: mylbsecgroupid
    keyName: mykeyname
    tags:
      aaa: aaa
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

const moduleNamespace = "d8-cloud-provider-aws"

var _ = Describe("Module :: cloud-provider-aws :: helm template ::", func() {
	f := SetupHelmConfig(``)

	It("renders the snapshot class when its API is available", func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("cloudProviderAws", moduleValues)
		const snapshotClassAPI = "snapshot.storage.k8s.io/v1/VolumeSnapshotClass"

		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())
		Expect(f.KubernetesGlobalResource("VolumeSnapshotClass", "aws").Exists()).To(BeFalse())

		f.HelmRender(WithAPIVersions(snapshotClassAPI))
		Expect(f.RenderError).ShouldNot(HaveOccurred())
		Expect(f.KubernetesGlobalResource("VolumeSnapshotClass", "aws").Exists()).To(BeTrue())

		f.ValuesSet("global.discovery.apiVersions", []string{snapshotClassAPI})
		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())
		Expect(f.KubernetesGlobalResource("VolumeSnapshotClass", "aws").Exists()).To(BeTrue())
	})

	Context("AWS", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("cloudProviderAws", moduleValues)
			fmt.Println(f.ValuesGet(""))
			f.HelmRender()
		})

		It("Everything must render properly", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			namespace := f.KubernetesGlobalResource("Namespace", moduleNamespace)
			registrySecret := f.KubernetesResource("Secret", moduleNamespace, "deckhouse-registry")

			ccmDeployment := f.KubernetesResource("Deployment", moduleNamespace, "cloud-controller-manager")
			ccmServiceAccount := f.KubernetesResource("ServiceAccount", moduleNamespace, "cloud-controller-manager")
			ccmClusterRole := f.KubernetesGlobalResource("ClusterRole", "d8:cloud-provider-aws:cloud-controller-manager")
			ccmClusterRoleBinding := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:cloud-provider-aws:cloud-controller-manager")
			ccmSecret := f.KubernetesResource("Secret", moduleNamespace, "cloud-controller-manager")
			ccmVPA := f.KubernetesResource("VerticalPodAutoscaler", moduleNamespace, "cloud-controller-manager")

			ebsControllerPluginDeployment := f.KubernetesResource("Deployment", moduleNamespace, "csi-controller")
			ebsCSIDriver := f.KubernetesGlobalResource("CSIDriver", "ebs.csi.aws.com")
			ebsNodePluginDaemonSet := f.KubernetesResource("DaemonSet", moduleNamespace, "csi-node")
			ebsControllerSA := f.KubernetesResource("ServiceAccount", moduleNamespace, "csi")
			ebsProvisionerCR := f.KubernetesGlobalResource("ClusterRole", "d8:cloud-provider-aws:csi:controller:external-provisioner")
			ebsProvisionerCRB := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:cloud-provider-aws:csi:controller:external-provisioner")
			ebsAttacherCR := f.KubernetesGlobalResource("ClusterRole", "d8:cloud-provider-aws:csi:controller:external-attacher")
			ebsAttacherCRB := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:cloud-provider-aws:csi:controller:external-attacher")
			ebsResizerCR := f.KubernetesGlobalResource("ClusterRole", "d8:cloud-provider-aws:csi:controller:external-resizer")
			ebsResizerCRB := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:cloud-provider-aws:csi:controller:external-resizer")
			ebsStorageClass := f.KubernetesGlobalResource("StorageClass", "gp2")

			userAuthzUser := f.KubernetesGlobalResource("ClusterRole", "d8:user-authz:cloud-provider-aws:user")
			userAuthzClusterAdmin := f.KubernetesGlobalResource("ClusterRole", "d8:user-authz:cloud-provider-aws:cluster-admin")

			cddDeployment := f.KubernetesResource("Deployment", moduleNamespace, "cloud-data-discoverer")

			cniSecret := f.KubernetesResource("Secret", "kube-system", "d8-cni-configuration")

			Expect(namespace.Exists()).To(BeTrue())
			Expect(registrySecret.Exists()).To(BeTrue())
			Expect(userAuthzUser.Exists()).To(BeTrue())
			Expect(userAuthzClusterAdmin.Exists()).To(BeTrue())
			Expect(userAuthzUser.Field("rules").String()).To(MatchYAML(`
- apiGroups:
  - deckhouse.io
  resources:
  - awsinstanceclasses
  verbs:
  - get
  - list
  - watch`))
			Expect(userAuthzClusterAdmin.Field("rules").String()).To(MatchYAML(`
- apiGroups:
  - deckhouse.io
  resources:
  - awsinstanceclasses
  verbs:
  - create
  - delete
  - deletecollection
  - patch
  - update`))

			Expect(cniSecret.Exists()).To(BeTrue())
			Expect(cniSecret.Field("data.cni").String()).To(Equal(base64.StdEncoding.EncodeToString([]byte("cilium"))))
			actualCiliumConfig, err := base64.StdEncoding.DecodeString(cniSecret.Field("data.cilium").String())
			Expect(err).ShouldNot(HaveOccurred())
			Expect(string(actualCiliumConfig)).To(MatchJSON(`{
  "mode": "VXLAN",
  "masqueradeMode": "BPF"
}`))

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
  "instances":{
    "ami": "ami-aaabbbccc",
    "associatePublicIPAddress": true,
    "iamProfileName":"myiamprofile",
    "additionalSecurityGroups":["id1","id2"]},
    "internal":{
      "zoneToSubnetIdMap":{"zonea":"aaa","zoneb":"bbb"}
     },
    "keyName":"mykeyname",
    "loadBalancerSecurityGroup":"mylbsecgroupid",
    "providerAccessKeyId":"myprovacckeyid",
    "providerSecretAccessKey":"myprovsecretaccesskey",
    "region":"myregion",
    "imdsv2":false,
    "tags":{
      "aaa": "aaa"
    }
}`
			actualProviderRegistrationJSON, err := base64.StdEncoding.DecodeString(providerRegistrationSecret.Field("data.aws").String())
			Expect(err).ShouldNot(HaveOccurred())
			Expect(string(actualProviderRegistrationJSON)).To(MatchJSON(expectedProviderRegistrationJSON))

			actualProviderSpecificRegistrationJSON, err := base64.StdEncoding.DecodeString(providerSpecificRegistrationSecret.Field("data.aws").String())
			Expect(err).ShouldNot(HaveOccurred())
			Expect(string(actualProviderSpecificRegistrationJSON)).To(MatchJSON(expectedProviderRegistrationJSON))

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
			Expect(providerSpecificBashibleBootstrapSecret.Exists()).To(BeTrue())
			Expect(providerSpecificBashibleBootstrapSecret.Field(fmt.Sprintf("metadata.labels.%s", bashibleLabelKey)).String()).To(Equal("bootstrap"))
			Expect(providerSpecificBashibleBootstrapSecret.Field(fmt.Sprintf("metadata.labels.%s", nameLabelKey)).String()).To(Equal(providerID))
			providerSpecificBashibleBootstrapSecretData := providerSpecificBashibleBootstrapSecret.Field("data").Map()
			Expect(len(providerSpecificBashibleBootstrapSecretData) >= 1).To(BeTrue())
			Expect(len(providerSpecificBashibleBootstrapSecretData["bootstrap-networks.sh.tpl"].String()) > 0).To(BeTrue())

			// user story #2
			Expect(ccmDeployment.Exists()).To(BeTrue())
			Expect(ccmVPA.Exists()).To(BeTrue())
			Expect(ccmServiceAccount.Exists()).To(BeTrue())
			Expect(ccmClusterRole.Exists()).To(BeTrue())
			Expect(ccmClusterRoleBinding.Exists()).To(BeTrue())
			Expect(ccmSecret.Exists()).To(BeTrue())
			Expect(ebsControllerPluginDeployment.Exists()).To(BeTrue())
			Expect(ebsControllerPluginDeployment.Field("spec.template.spec.containers.0.args").String()).ToNot(ContainSubstring("--enable-capacity"))
			Expect(ebsControllerPluginDeployment.Field("spec.template.spec.containers.0.args").String()).ToNot(ContainSubstring("--capacity-ownerref-level=2"))
			Expect(ebsControllerPluginDeployment.Field("spec.template.spec.dnsPolicy").String()).To(Equal("ClusterFirstWithHostNet"))
			Expect(ebsCSIDriver.Exists()).To(BeTrue())
			Expect(ebsNodePluginDaemonSet.Exists()).To(BeTrue())
			Expect(ebsNodePluginDaemonSet.Field("spec.template.spec.dnsPolicy").String()).To(Equal("ClusterFirstWithHostNet"))
			Expect(ebsNodePluginDaemonSet.Field("spec.template.spec.serviceAccountName").String()).To(Equal("csi"))
			Expect(ebsControllerSA.Exists()).To(BeTrue())
			Expect(ebsProvisionerCR.Exists()).To(BeTrue())
			Expect(ebsProvisionerCRB.Exists()).To(BeTrue())
			Expect(ebsAttacherCR.Exists()).To(BeTrue())
			Expect(ebsAttacherCRB.Exists()).To(BeTrue())
			Expect(ebsResizerCR.Exists()).To(BeTrue())
			Expect(ebsResizerCRB.Exists()).To(BeTrue())
			Expect(ebsStorageClass.Exists()).To(BeTrue())
			Expect(ebsStorageClass.Field("metadata.annotations").String()).To(MatchYAML(`
storageclass.kubernetes.io/is-default-class: "true"
`))
			Expect(cddDeployment.Exists()).To(BeTrue())
			Expect(cddDeployment.Field("spec.template.spec.dnsPolicy").String()).To(Equal("ClusterFirstWithHostNet"))
			Expect(cddDeployment.Field("spec.template.spec.tolerations").String()).To(MatchYAML(tolerationsAnyNodeWithUninitialized))
		})
	})

	Context("AWS with default StorageClass specified", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("cloudProviderAws", moduleValues)
			f.ValuesSetFromYaml("global.discovery.defaultStorageClass", `iops-foo`)
			f.HelmRender()
		})

		It("Everything must render properly with proper default StorageClass", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			gp2StorageClass := f.KubernetesGlobalResource("StorageClass", "gp2")
			st1StorageClass := f.KubernetesGlobalResource("StorageClass", "st1")
			iopsStorageClass := f.KubernetesGlobalResource("StorageClass", "iops-foo")

			Expect(gp2StorageClass.Exists()).To(BeTrue())
			Expect(st1StorageClass.Exists()).To(BeTrue())
			Expect(iopsStorageClass.Exists()).To(BeTrue())

			Expect(gp2StorageClass.Field(`metadata.annotations.storageclass\.kubernetes\.io/is-default-class`).Exists()).To(BeFalse())
			Expect(st1StorageClass.Field(`metadata.annotations.storageclass\.kubernetes\.io/is-default-class`).Exists()).To(BeFalse())
			Expect(iopsStorageClass.Field("metadata.annotations").String()).To(MatchYAML(`
storageclass.kubernetes.io/is-default-class: "true"
`))
			Expect(iopsStorageClass.Field("parameters.iopsPerGB").String()).Should(Equal(`5`))
		})

		Context("Unsupported Kubernetes version", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("global", globalValues)
				f.ValuesSet("global.modulesImages", GetModulesImages())
				f.ValuesSetFromYaml("cloudProviderAws", moduleValues)
				f.ValuesSet("global.discovery.kubernetesVersion", "1.17.8")
				f.HelmRender()
			})

			It("CCM should not be present on unsupported Kubernetes versions", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())
				Expect(f.KubernetesResource("Deployment", moduleNamespace, "cloud-controller-manager").Exists()).To(BeFalse())
				Expect(f.KubernetesResource("Deployment", moduleNamespace, "csi-controller").Exists()).To(BeFalse())
			})
		})
	})

	Context("Cloud data discoverer", func() {
		deployment := func(f *Config) object_store.KubeObject {
			return f.KubernetesResource("Deployment", moduleNamespace, "cloud-data-discoverer")
		}

		assertEnv := func(f *Config, envName, val string) {
			d := deployment(f)
			Expect(d.Exists()).To(BeTrue())

			envs := d.Field("spec.template.spec.containers.0.env").Array()

			found := false
			for _, e := range envs {
				if e.Map()["name"].String() == envName {
					found = true

					Expect(e.Map()["value"].String()).To(Equal(val))

					break
				}
			}

			Expect(found).To(BeTrue())
		}

		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("cloudProviderAws", moduleValues)
			f.HelmRender()
		})

		It("Should render cloud data discoverer deployment with two containers", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			d := deployment(f)
			Expect(d.Exists()).To(BeTrue())

			Expect(d.Field("spec.template.spec.containers.0.name").String()).To(Equal("cloud-data-discoverer"))
			Expect(d.Field("spec.template.spec.containers.1.name").String()).To(Equal("kube-rbac-proxy"))
		})

		It("Should render AWS_REGION env for first container", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			assertEnv(f, "AWS_REGION", "myregion")
		})

		Context("vertical-pod-autoscaler module enabled", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("global", globalValues)
				f.ValuesSet("global.modulesImages", GetModulesImages())
				f.ValuesSetFromYaml("global.enabledModules", `["vertical-pod-autoscaler", "vertical-pod-autoscaler-crd"]`)
				f.ValuesSetFromYaml("cloudProviderAws", moduleValues)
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
				f.ValuesSetFromYaml("cloudProviderAws", moduleValues)
				f.HelmRender()
			})

			It("Should render VPA resource", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				d := f.KubernetesResource("VerticalPodAutoscaler", moduleNamespace, "cloud-data-discoverer")
				Expect(d.Exists()).To(BeFalse())
			})
		})
	})

	Context("SecurityPolicyException resources", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("global.enabledModules", `["vertical-pod-autoscaler", "vertical-pod-autoscaler-crd", "admission-policy-engine-crd"]`)
			f.ValuesSetFromYaml("cloudProviderAws", moduleValues)
			f.HelmRender(WithAPIVersions("deckhouse.io/v1alpha1/SecurityPolicyException"))
		})

		It("Should render SecurityPolicyException for CCM", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			spe := f.KubernetesResource("SecurityPolicyException", moduleNamespace, "cloud-controller-manager")
			Expect(spe.Exists()).To(BeTrue())
			Expect(spe.Field("metadata.labels.heritage").String()).To(Equal("deckhouse"))
			Expect(spe.Field("metadata.labels.module").String()).To(Equal("cloud-provider-aws"))
		})

		It("Should render SecurityPolicyException for node-termination-handler with module labels", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			spe := f.KubernetesResource("SecurityPolicyException", moduleNamespace, "node-termination-handler")
			Expect(spe.Exists()).To(BeTrue())
			Expect(spe.Field("metadata.labels.heritage").String()).To(Equal("deckhouse"))
			Expect(spe.Field("metadata.labels.module").String()).To(Equal("cloud-provider-aws"))
			Expect(spe.Field("metadata.labels.app").String()).To(Equal("node-termination-handler"))
		})

		It("Should render SecurityPolicyException for CSI controller", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			spe := f.KubernetesResource("SecurityPolicyException", moduleNamespace, "csi-controller")
			Expect(spe.Exists()).To(BeTrue())
		})

		It("Should render SecurityPolicyException for CSI node", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			spe := f.KubernetesResource("SecurityPolicyException", moduleNamespace, "csi-node")
			Expect(spe.Exists()).To(BeTrue())
		})

		It("Should NOT render SecurityPolicyException when admission-policy-engine-crd is absent", func() {
			f.ValuesSetFromYaml("global.enabledModules", `["vertical-pod-autoscaler", "vertical-pod-autoscaler-crd"]`)
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			ccmSpe := f.KubernetesResource("SecurityPolicyException", moduleNamespace, "cloud-controller-manager")
			Expect(ccmSpe.Exists()).To(BeFalse())

			csiControllerSpe := f.KubernetesResource("SecurityPolicyException", moduleNamespace, "csi-controller")
			Expect(csiControllerSpe.Exists()).To(BeFalse())

			csiNodeSpe := f.KubernetesResource("SecurityPolicyException", moduleNamespace, "csi-node")
			Expect(csiNodeSpe.Exists()).To(BeFalse())

			nthSpe := f.KubernetesResource("SecurityPolicyException", moduleNamespace, "node-termination-handler")
			Expect(nthSpe.Exists()).To(BeFalse())
		})
	})

	Context("Node termination handler", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("cloudProviderAws", moduleValues)
			f.HelmRender()
		})

		It("Should render node-termination-handler DaemonSet", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			ds := f.KubernetesResource("DaemonSet", moduleNamespace, "node-termination-handler")
			Expect(ds.Exists()).To(BeTrue())
		})

		It("Should render node-termination-handler RBAC resources", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			sa := f.KubernetesResource("ServiceAccount", moduleNamespace, "node-termination-handler")
			Expect(sa.Exists()).To(BeTrue())

			cr := f.KubernetesGlobalResource("ClusterRole", "d8:cloud-provider-aws:node-termination-handler")
			Expect(cr.Exists()).To(BeTrue())

			crb := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:cloud-provider-aws:node-termination-handler")
			Expect(crb.Exists()).To(BeTrue())
		})

		Context("VPA enabled", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("global", globalValues)
				f.ValuesSet("global.modulesImages", GetModulesImages())
				f.ValuesSetFromYaml("global.enabledModules", `["vertical-pod-autoscaler-crd"]`)
				f.ValuesSetFromYaml("cloudProviderAws", moduleValues)
				f.HelmRender()
			})

			It("Should render VPA for node-termination-handler", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				vpa := f.KubernetesResource("VerticalPodAutoscaler", moduleNamespace, "node-termination-handler")
				Expect(vpa.Exists()).To(BeTrue())
			})
		})

		Context("VPA disabled", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("global", globalValues)
				f.ValuesSet("global.modulesImages", GetModulesImages())
				f.ValuesSetFromYaml("global.enabledModules", `[]`)
				f.ValuesSetFromYaml("cloudProviderAws", moduleValues)
				f.HelmRender()
			})

			It("Should not render VPA for node-termination-handler", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				vpa := f.KubernetesResource("VerticalPodAutoscaler", moduleNamespace, "node-termination-handler")
				Expect(vpa.Exists()).To(BeFalse())
			})
		})
	})

	Context("IMDSv2 convergence alert", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("global.enabledModules", `["operator-prometheus-crd"]`)
			f.ValuesSetFromYaml("cloudProviderAws", moduleValues)
			f.HelmRender()
		})

		It("Should not render when IMDSv2 is not requested", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			rule := f.KubernetesResource("PrometheusRule", moduleNamespace, "cloud-provider-aws-imdsv2")
			Expect(rule.Exists()).To(BeFalse())
		})

		It("Should alert on the instances still allowing IMDSv1 when IMDSv2 is requested", func() {
			f.ValuesSet("cloudProviderAws.internal.imdsv2", true)
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			rule := f.KubernetesResource("PrometheusRule", moduleNamespace, "cloud-provider-aws-imdsv2")
			Expect(rule.Exists()).To(BeTrue())
			Expect(rule.Field("spec.groups").String()).To(ContainSubstring("D8CloudProviderAWSIMDSv2NotConverged"))
			Expect(rule.Field("spec.groups").String()).To(ContainSubstring("cloud_data_discovery_aws_instances_imdsv1_allowed"))
		})
	})

	Context("Cloud data discoverer", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("cloudProviderAws", moduleValues)
			f.HelmRender()
		})

		It("Should know the node instance profile to observe the IMDS state of the instances", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			deployment := f.KubernetesResource("Deployment", moduleNamespace, "cloud-data-discoverer")
			Expect(deployment.Exists()).To(BeTrue())
			Expect(deployment.Field("spec.template.spec.containers.0.env").String()).To(ContainSubstring("AWS_NODE_IAM_INSTANCE_PROFILE"))
			Expect(deployment.Field("spec.template.spec.containers.0.env").String()).To(ContainSubstring("myiamprofile"))
		})
	})

	Context("AWS with existing CNI secret data", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("cloudProviderAws", moduleValues)
			f.ValuesSet("cloudProviderAws.internal.cniSecretData", base64.StdEncoding.EncodeToString(fmt.Appendf(nil, `cni: %s
flannel: %s
`,
				base64.StdEncoding.EncodeToString([]byte("flannel")),
				base64.StdEncoding.EncodeToString([]byte(`{"podNetworkMode":"host-gw"}`)),
			)))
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
