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

package template_tests

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	. "github.com/onsi/ginkgo"
	. "github.com/onsi/ginkgo/extensions/table"
	. "github.com/onsi/gomega"

	"github.com/deckhouse/deckhouse/go_lib/k8sversions"
	. "github.com/deckhouse/deckhouse/testing/helm"
	"github.com/deckhouse/deckhouse/testing/library/helm"
	"github.com/deckhouse/deckhouse/testing/library/object_store"
)

func Test(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "")
}

var globalValues = `
enabledModules: ["vertical-pod-autoscaler"]
modules:
  placement: {}
discovery:
  d8SpecificNodeCountByRole:
    master: 3
  clusterUUID: f49dd1c3-a63a-4565-a06c-625e35587eab
  kubernetesVersion: ` + k8sversions.Default().Full + `
clusterConfiguration:
  apiVersion: deckhouse.io/v1
  cloud:
    prefix: sandbox
    provider: vSphere
  clusterDomain: cluster.local
  clusterType: Cloud
  defaultCRI: Containerd
  kind: ClusterConfiguration
  kubernetesVersion: "` + k8sversions.Default().MajorMinor + `"
  podSubnetCIDR: 10.111.0.0/16
  podSubnetNodeCIDRPrefix: "24"
  serviceSubnetCIDR: 10.222.0.0/16
  proxy:
    httpProxy: https://example.com
    httpsProxy: https://example.com
    noProxy:
    - example.com
`

// Defaults from openapi/config-values.yaml.
const nodeManagerConfigValues = `
mcmEmergencyBrake: false
`

const nodeManagerValues = `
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
`

const nodeManagerAWS = `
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

  clusterAutoscalerPriorities:
    "1":
    - .*
    "50":
    - ^whatever-worker-abcd1234$
    - ^whatever-worker-efgh5678$
    "90":
    - ^whatever-spot-m5a\.8xlarge-ijkl9012$
  clusterMasterAddresses: ["10.0.0.1:6443", "10.0.0.2:6443", "10.0.0.3:6443"]
  cloudProvider:
    type: aws
    machineClassKind: AWSInstanceClass
    aws:
      providerAccessKeyId: myprovaccesskeyid
      providerSecretAccessKey: myprovsecretaccesskey
      region: myregion
      loadBalancerSecurityGroupID: mylbsecuritygroupid
      keyName: mykeyname
      instances:
        iamProfileName: myiamprofilename
        additionalSecurityGroups: ["mysecgroupid1", "mysecgroupid2"]
        extraTags: ["extratag1", "extratag2"]
      internal:
        zoneToSubnetIdMap:
          zonea: mysubnetida
          zoneb: mysubnetidb
  nodeGroups:
  - name: worker
    nodeType: CloudEphemeral
  machineControllerManagerEnabled: true
`

const nodeManagerAzure = `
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
  clusterMasterAddresses: ["10.0.0.1:6443", "10.0.0.2:6443", "10.0.0.3:6443"]
  cloudProvider:
    type: azure
    machineClassKind: AzureMachineClass
    azure:
      sshPublicKey: ssh-rsa AAAAB...==
      clientId: clientId
      clientSecret: clientSecret
      subscriptionId: subscriptionId
      tenantId: tenantId
      location: location
      resourceGroupName: resourceGroupName
      vnetName: vnetName
      subnetName: subnetName
      urn: urn
      diskType: diskType
      additionalTags: []
  nodeGroups:
  - name: worker
    nodeType: CloudEphemeral
  - name: aaa
    nodeType: CloudEphemeral
  - name: bbb
    nodeType: CloudEphemeral
  machineControllerManagerEnabled: true
`

const nodeManagerGCP = `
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
  clusterMasterAddresses: ["10.0.0.1:6443", "10.0.0.2:6443", "10.0.0.3:6443"]
  cloudProvider:
    type: gcp
    machineClassKind: GCPMachineClass
    gcp:
      region: region
      sshKey: cert-authority,principals="test" ssh-rsa AAAAB...==
      networkName: mynetwork
      subnetworkName: mysubnetwork
      disableExternalIP: true
      image: image
      diskSizeGb: 20
      diskType: type
      networkTags: ["tag1", "tag2"]
      labels:
        test: test
      serviceAccountJSON: '{"client_email":"client_email"}'
  nodeGroups:
  - name: worker
    nodeType: CloudEphemeral
  machineControllerManagerEnabled: true
`

const nodeManagerOpenstack = `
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
  clusterMasterAddresses: ["10.0.0.1:6443", "10.0.0.2:6443", "10.0.0.3:6443"]
  cloudProvider:
    type: openstack
    machineClassKind: OpenStackMachineClass
    openstack:
      podNetworkMode: DirectRoutingWithPortSecurityEnabled
      connection:
        authURL: https://mycloud.qqq/3/
        caCert: mycacert
        domainName: Default
        password: pPaAsS
        region: myreg
        tenantName: mytname
        username: myuname
      instances:
        securityGroups: [groupa, groupb]
        sshKeyPairName: mysshkey
        mainNetwork: shared
        additionalNetworks: [mynetwork]
        imageName: centos
      internalSubnet: "10.0.0.1/24"
      internalNetworkNames: [mynetwork, mynetwork2]
      externalNetworkNames: [shared]
      apiServerFloatingIP: true
      tags:
        yyy: zzz
        aaa: xxx
  nodeGroups:
  - name: worker
    nodeType: CloudEphemeral
  - name: simple
    nodeType: CloudEphemeral
  machineControllerManagerEnabled: true
`

const nodeManagerVsphere = `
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
  clusterMasterAddresses: ["10.0.0.1:6443", "10.0.0.2:6443", "10.0.0.3:6443"]
  cloudProvider:
    type: vsphere
    machineClassKind: VsphereMachineClass
    vsphere:
      instanceClassDefaults: {}
      server: myhost.qqq
      username: myname
      password: pAsSwOrd
      insecure: true #
      regionTagCategory: myregtagcat #
      zoneTagCategory: myzonetagcateg #
      region: myreg
      sshKeys: ['cert-authority,principals="test" ssh-rsa AAAAB...==', key2] #
      vmFolderPath: dev/test
  nodeGroups:
  - name: worker
    nodeType: CloudEphemeral
  - name: worker-with-disabled-nested-virt
    nodeType: CloudEphemeral
  machineControllerManagerEnabled: true
`

const nodeManagerYandex = `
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
  clusterMasterAddresses: ["10.0.0.1:6443", "10.0.0.2:6443", "10.0.0.3:6443"]
  cloudProvider:
    type: yandex
    machineClassKind: YandexMachineClass
    yandex:
      instanceClassDefaults: {}
      serviceAccountJSON: '{"my":"svcacc"}'
      region: myreg
      folderID: myfolder
      sshKey: cert-authority,principals="test" ssh-rsa AAAAB...==
      sshUser: mysshuser
      nameservers: ["4.2.2.2"]
      dns:
        search: ["qwe"]
        nameservers: ["1.2.3.4","3.4.5.6"]
      zoneToSubnetIdMap:
        zonea: subneta
        zoneb: subnetb
  nodeGroups:
  - name: worker
    nodeType: CloudEphemeral
  machineControllerManagerEnabled: true
`

const nodeManagerStatic = `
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
  clusterMasterAddresses: ["10.0.0.1:6443", "10.0.0.2:6443", "10.0.0.3:6443"]
  nodeGroups:
  - name: worker
    nodeType: Static
`

const (
	nodeManagerStaticInstances = `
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
  clusterMasterAddresses: ["10.0.0.1:6443", "10.0.0.2:6443", "10.0.0.3:6443"]
  nodeGroups:
  - name: worker
    nodeType: Static
`
)

const (
	openstackCIMPath    = "/deckhouse/ee/modules/030-cloud-provider-openstack/cloud-instance-manager"
	openstackCIMSymlink = "/deckhouse/modules/040-node-manager/cloud-providers/openstack"
	vsphereCIMPath      = "/deckhouse/ee/se-plus/modules/030-cloud-provider-vsphere/cloud-instance-manager"
	vsphereCIMSymlink   = "/deckhouse/modules/040-node-manager/cloud-providers/vsphere"
)

var nodeManagerAWSSpot = strings.Replace(nodeManagerAWS, "      instanceType: t2.medium\n", "      instanceType: t2.medium\n      spot: true\n", 1)

var _ = Describe("Module :: node-manager :: helm template ::", func() {
	f := SetupHelmConfig(``)

	BeforeSuite(func() {
		err := os.Symlink(openstackCIMPath, openstackCIMSymlink)
		Expect(err).ShouldNot(HaveOccurred())
		err = os.Symlink(vsphereCIMPath, vsphereCIMSymlink)
		Expect(err).ShouldNot(HaveOccurred())
	})

	AfterSuite(func() {
		err := os.Remove(openstackCIMSymlink)
		Expect(err).ShouldNot(HaveOccurred())
		err = os.Remove(vsphereCIMSymlink)
		Expect(err).ShouldNot(HaveOccurred())
	})

	BeforeEach(func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
	})

	DescribeTable("global prefix webhook sets CLOUD_CLUSTER",
		func(clusterType string, wantCloud bool) {
			if clusterType == "" {
				f.ValuesDelete("global.clusterConfiguration.clusterType")
			} else {
				f.ValuesSet("global.clusterConfiguration.clusterType", clusterType)
			}
			f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerValues)
			setBashibleAPIServerTLSValues(f)

			// Render directly because the ClusterConfiguration schema requires clusterType.
			files, err := helm.Renderer{}.RenderChartFromDir("..", f.ValuesGet("@this").Raw)
			Expect(err).ShouldNot(HaveOccurred())
			webhook := files["node-manager/templates/global-prefix-validation-webhook.yaml"]
			Expect(webhook).To(ContainSubstring("CLOUD_CLUSTER = False"))
			Expect(strings.Contains(webhook, "CLOUD_CLUSTER = True")).To(Equal(wantCloud))
		},
		Entry("Cloud", "Cloud", true),
		Entry("Static", "Static", false),
		Entry("missing clusterType", "", false),
	)

	Context("Prometheus rules", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerValues)
			setBashibleAPIServerTLSValues(f)
			// fake *-crd modules are required for backward compatibility with lib_helm library
			// TODO: remove fake crd modules
			f.ValuesSetFromYaml("global.enabledModules", `["vertical-pod-autoscaler", "operator-prometheus", "vertical-pod-autoscaler-crd", "operator-prometheus-crd"]`)
		})

		Context("For cluster auto-scaler", func() {
			Context("cluster auto-scaler disabled", func() {
				BeforeEach(func() {
					f.HelmRender()
				})

				It("PrometheusRule does not Exists", func() {
					Expect(f.RenderError).ShouldNot(HaveOccurred())

					rule := f.KubernetesResource("PrometheusRule", "d8-cloud-instance-manager", "node-manager-cluster-autoscaler")
					Expect(rule.Exists()).Should(BeFalse())
				})
			})

			Context("cloud NodeGroups without the values of the cluster_autoscaler hook", func() {
				BeforeEach(func() {
					// A scalable CloudEphemeral group in nodeGroups no longer deploys anything by itself.
					f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerAWS)
					setBashibleAPIServerTLSValues(f)
					f.HelmRender()
				})

				It("renders no cluster-autoscaler", func() {
					Expect(f.RenderError).ShouldNot(HaveOccurred())

					Expect(f.KubernetesResource("PrometheusRule", "d8-cloud-instance-manager", "node-manager-cluster-autoscaler").Exists()).To(BeFalse())
					Expect(f.KubernetesResource("ConfigMap", "d8-cloud-instance-manager", "cluster-autoscaler-priority-expander").Exists()).To(BeFalse())
					Expect(f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "cluster-autoscaler").Exists()).To(BeFalse())
					Expect(f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "cluster-autoscaler-mcm").Exists()).To(BeFalse())
				})
			})

			Context("cluster auto-scaler enabled", func() {
				BeforeEach(func() {
					f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerAWS)
					setMCMAutoscalerValues(f, "whatever-worker-abcd1234", "whatever-worker-efgh5678")
					setBashibleAPIServerTLSValues(f)
					f.HelmRender()
				})

				It("PrometheusRule Exists", func() {
					Expect(f.RenderError).ShouldNot(HaveOccurred())

					rule := f.KubernetesResource("PrometheusRule", "d8-cloud-instance-manager", "node-manager-cluster-autoscaler")
					Expect(rule.Exists()).Should(BeTrue())
					cm := f.KubernetesResource("ConfigMap", "d8-cloud-instance-manager", "cluster-autoscaler-priority-expander")
					Expect(cm.Field("data.priorities").String()).To(MatchYAML(`
1:
  - .*
50:
  - ^whatever-worker-abcd1234$
  - ^whatever-worker-efgh5678$
90:
  - ^whatever-spot-m5a\.8xlarge-ijkl9012$
`))

				})
			})

			Context("cluster auto-scaler with MCM only", func() {
				BeforeEach(func() {
					f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerAWS)
					setMCMAutoscalerValues(f, "whatever-worker-abcd1234")
					setBashibleAPIServerTLSValues(f)
					f.HelmRender()
				})

				It("renders MCM autoscaler target alerts against the MCM job", func() {
					Expect(f.RenderError).ShouldNot(HaveOccurred())

					rule := f.KubernetesResource("PrometheusRule", "d8-cloud-instance-manager", "node-manager-cluster-autoscaler")
					Expect(rule.Exists()).Should(BeTrue())
					Expect(rule.Field("spec.groups.0.rules.2.expr").String()).To(Equal(`max by (job) (up{job=~"cluster-autoscaler-mcm", namespace="d8-cloud-instance-manager"} == 0)`))
					Expect(rule.Field("spec.groups.0.rules.3.expr").String()).To(Equal(`absent(up{job="cluster-autoscaler-mcm", namespace="d8-cloud-instance-manager"} == 1)`))
				})
			})

			Context("cluster auto-scaler with MCM and CAPI", func() {
				BeforeEach(func() {
					f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerAWS)
					f.ValuesSet("nodeManager.internal.deployAutoscaler", true)
					setMCMAutoscalerValues(f, "whatever-worker-efgh5678")
					setBashibleAPIServerTLSValues(f)
					f.HelmRender()
				})

				It("renders target alerts for both autoscaler jobs", func() {
					Expect(f.RenderError).ShouldNot(HaveOccurred())

					rule := f.KubernetesResource("PrometheusRule", "d8-cloud-instance-manager", "node-manager-cluster-autoscaler")
					Expect(rule.Exists()).Should(BeTrue())
					Expect(rule.Field("spec.groups.0.rules.2.expr").String()).To(Equal(`max by (job) (up{job=~"cluster-autoscaler|cluster-autoscaler-mcm", namespace="d8-cloud-instance-manager"} == 0)`))
					Expect(rule.Field("spec.groups.0.rules.3.expr").String()).To(Equal(`absent(up{job="cluster-autoscaler", namespace="d8-cloud-instance-manager"} == 1) or absent(up{job="cluster-autoscaler-mcm", namespace="d8-cloud-instance-manager"} == 1)`))
				})
			})
		})

		Context("For machine controller manager", func() {
			Context("machine controller manager disabled", func() {
				BeforeEach(func() {
					f.HelmRender()
				})

				It("PrometheusRule does not Exists", func() {
					Expect(f.RenderError).ShouldNot(HaveOccurred())

					rule := f.KubernetesResource("PrometheusRule", "d8-cloud-instance-manager", "node-manager-machine-controller-manager")
					Expect(rule.Exists()).Should(BeFalse())
				})
			})

			Context("machine controller manager enabled", func() {
				BeforeEach(func() {
					f.ValuesSetFromYaml("nodeManager.mcmEmergencyBrake", "false")
					f.ValuesSetFromYaml("nodeManager.internal.machineControllerManagerEnabled", "true")

					f.HelmRender()
				})

				It("PrometheusRule Exists", func() {
					Expect(f.RenderError).ShouldNot(HaveOccurred())

					rule := f.KubernetesResource("PrometheusRule", "d8-cloud-instance-manager", "node-manager-machine-controller-manager")
					Expect(rule.Exists()).Should(BeTrue())
				})
			})
		})
	})

	Context("cluster-autoscaler provider selection", func() {
		const nodeArgument = "--nodes=1:3:d8-cloud-instance-manager.worker"

		BeforeEach(func() {
			f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerAWS)
			setBashibleAPIServerTLSValues(f)
		})

		expectNoAutoscaler := func() {
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(f.KubernetesResource("Deployment", nodeManagerNamespace, "cluster-autoscaler-mcm").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Deployment", nodeManagerNamespace, "cluster-autoscaler").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("ConfigMap", nodeManagerNamespace, "cluster-autoscaler-priority-expander").Exists()).To(BeFalse())
		}

		It("skips both providers when the hook has not enabled either", func() {
			expectNoAutoscaler()
		})

		It("skips MCM when groups are listed but the hook has not enabled it", func() {
			f.ValuesSet("nodeManager.internal.autoscalerMCMNodes", []string{nodeArgument})
			expectNoAutoscaler()
		})

		It("skips MCM when the hook enabled it with an empty list", func() {
			f.ValuesSet("nodeManager.internal.deployAutoscalerMCM", true)
			f.ValuesSet("nodeManager.internal.autoscalerMCMNodes", []string{})
			expectNoAutoscaler()
		})

		It("renders MCM with the supplied node group argument", func() {
			f.ValuesSet("nodeManager.internal.deployAutoscalerMCM", true)
			f.ValuesSet("nodeManager.internal.autoscalerMCMNodes", []string{nodeArgument})
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			mcm := f.KubernetesResource("Deployment", nodeManagerNamespace, "cluster-autoscaler-mcm")
			Expect(mcm.Field("spec.template.spec.containers.0.args").AsStringSlice()).To(ContainElements("--cloud-provider=mcm", nodeArgument))
			Expect(f.KubernetesResource("Deployment", nodeManagerNamespace, "cluster-autoscaler").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("ConfigMap", nodeManagerNamespace, "cluster-autoscaler-priority-expander").Exists()).To(BeTrue())
		})

		It("keeps CAPI autodiscovery running when the MCM node list is missing", func() {
			f.ValuesSet("nodeManager.internal.deployAutoscalerMCM", true)
			f.ValuesSet("nodeManager.internal.deployAutoscaler", true)
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(f.KubernetesResource("Deployment", nodeManagerNamespace, "cluster-autoscaler-mcm").Exists()).To(BeFalse())
			capi := f.KubernetesResource("Deployment", nodeManagerNamespace, "cluster-autoscaler")
			Expect(capi.Field("spec.template.spec.containers.0.args").AsStringSlice()).To(ContainElements("--cloud-provider=clusterapi", "--node-group-auto-discovery=clusterapi:namespace=d8-cloud-instance-manager"))
			Expect(f.KubernetesResource("ConfigMap", nodeManagerNamespace, "cluster-autoscaler-priority-expander").Exists()).To(BeTrue())

			role := f.KubernetesResource("Role", nodeManagerNamespace, "cluster-autoscaler")
			clusterRole := f.KubernetesGlobalResource("ClusterRole", "d8:node-manager:cluster-autoscaler")
			Expect(roleVerbs(role, "infrastructure.cluster.x-k8s.io", "staticmachinetemplates")).To(ConsistOf("get", "list", "watch"))
			Expect(roleVerbs(clusterRole, "infrastructure.cluster.x-k8s.io", "staticmachinetemplates")).To(ConsistOf("get", "list", "watch"))

			for _, binding := range []object_store.KubeObject{
				f.KubernetesResource("RoleBinding", nodeManagerNamespace, "cluster-autoscaler"),
				f.KubernetesGlobalResource("ClusterRoleBinding", "d8:node-manager:cluster-autoscaler"),
			} {
				Expect(binding.Exists()).To(BeTrue())
				Expect(binding.Field("subjects.0.kind").String()).To(Equal("ServiceAccount"))
				Expect(binding.Field("subjects.0.name").String()).To(Equal("cluster-autoscaler"))
				Expect(binding.Field("subjects.0.namespace").String()).To(Equal(nodeManagerNamespace))
			}
			Expect(f.KubernetesResource("RoleBinding", nodeManagerNamespace, "cluster-autoscaler").Field("roleRef.name").String()).To(Equal("cluster-autoscaler"))
			Expect(f.KubernetesGlobalResource("ClusterRoleBinding", "d8:node-manager:cluster-autoscaler").Field("roleRef.name").String()).To(Equal("d8:node-manager:cluster-autoscaler"))
		})
	})

	Context("AWS", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerAWS)
			setMCMAutoscalerValues(f, "whatever-worker-abcd1234", "whatever-worker-efgh5678")
			setBashibleAPIServerTLSValues(f)
			f.HelmRender()
		})

		It("Everything must render properly", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			registrySecret := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "deckhouse-registry")

			userAuthzClusterRoleUser := f.KubernetesGlobalResource("ClusterRole", "d8:user-authz:node-manager:user")
			userAuthzClusterRoleClusterEditor := f.KubernetesGlobalResource("ClusterRole", "d8:user-authz:node-manager:cluster-editor")
			userAuthzClusterRoleClusterAdmin := f.KubernetesGlobalResource("ClusterRole", "d8:user-authz:node-manager:cluster-admin")

			mcmDeploy := f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "machine-controller-manager")
			mcmServiceAccount := f.KubernetesResource("ServiceAccount", "d8-cloud-instance-manager", "machine-controller-manager")
			mcmRole := f.KubernetesResource("Role", "d8-cloud-instance-manager", "machine-controller-manager")
			mcmRoleBinding := f.KubernetesResource("RoleBinding", "d8-cloud-instance-manager", "machine-controller-manager")
			mcmClusterRole := f.KubernetesGlobalResource("ClusterRole", "d8:node-manager:machine-controller-manager")
			mcmClusterRoleBinding := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:node-manager:machine-controller-manager")

			capiClusterAutoscalerDeploy := f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "cluster-autoscaler")
			clusterAutoscalerDeploy := f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "cluster-autoscaler-mcm")
			clusterAutoscalerServiceAccount := f.KubernetesResource("ServiceAccount", "d8-cloud-instance-manager", "cluster-autoscaler")
			clusterAutoscalerRole := f.KubernetesResource("Role", "d8-cloud-instance-manager", "cluster-autoscaler-mcm")
			clusterAutoscalerRoleBinding := f.KubernetesResource("RoleBinding", "d8-cloud-instance-manager", "cluster-autoscaler-mcm")
			clusterAutoscalerClusterRole := f.KubernetesGlobalResource("ClusterRole", "d8:node-manager:cluster-autoscaler-mcm")
			clusterAutoscalerClusterRoleBinding := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:node-manager:cluster-autoscaler-mcm")

			machineClassA := f.KubernetesResource("AWSMachineClass", "d8-cloud-instance-manager", "worker-02320933")
			machineClassSecretA := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "worker-02320933")
			machineDeploymentA := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-02320933")
			machineClassB := f.KubernetesResource("AWSMachineClass", "d8-cloud-instance-manager", "worker-6bdb5b0d")
			machineClassSecretB := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "worker-6bdb5b0d")
			machineDeploymentB := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-6bdb5b0d")

			Expect(verifyClusterAutoscalerDeploymentArgs(clusterAutoscalerDeploy, "whatever-worker-abcd1234", "whatever-worker-efgh5678")).To(Succeed())

			bashibleSecrets := map[string]object_store.KubeObject{}
			bashibleSecrets["bashible-bashbooster"] = f.KubernetesResource("Secret", "d8-cloud-instance-manager", "bashible-bashbooster")

			roles := map[string]object_store.KubeObject{}
			roles["bashible"] = f.KubernetesResource("Role", "d8-cloud-instance-manager", "bashible")
			roles["bashible-mcm-bootstrapped-nodes"] = f.KubernetesResource("Role", "d8-cloud-instance-manager", "bashible-mcm-bootstrapped-nodes")

			roleBindings := map[string]object_store.KubeObject{}
			roleBindings["bashible"] = f.KubernetesResource("RoleBinding", "d8-cloud-instance-manager", "bashible")
			roleBindings["bashible-mcm-bootstrapped-nodes"] = f.KubernetesResource("RoleBinding", "d8-cloud-instance-manager", "bashible-mcm-bootstrapped-nodes")

			Expect(registrySecret.Exists()).To(BeTrue())

			Expect(userAuthzClusterRoleUser.Exists()).To(BeTrue())
			Expect(userAuthzClusterRoleClusterEditor.Exists()).To(BeTrue())
			Expect(userAuthzClusterRoleClusterAdmin.Exists()).To(BeTrue())
			Expect(userAuthzClusterRoleClusterAdmin.Field("rules.#.apiGroups").String()).To(Equal(`[["deckhouse.io"],["deckhouse.io"],["deckhouse.io"],["deckhouse.io"],["nfd.k8s-sigs.io"],["node-manager.deckhouse.io"]]`))

			Expect(mcmDeploy.Exists()).To(BeTrue())
			Expect(mcmServiceAccount.Exists()).To(BeTrue())
			Expect(mcmRole.Exists()).To(BeTrue())
			Expect(mcmRoleBinding.Exists()).To(BeTrue())
			Expect(mcmClusterRole.Exists()).To(BeTrue())
			Expect(mcmClusterRoleBinding.Exists()).To(BeTrue())

			Expect(capiClusterAutoscalerDeploy.Exists()).To(BeFalse())
			Expect(clusterAutoscalerDeploy.Exists()).To(BeTrue())
			Expect(clusterAutoscalerServiceAccount.Exists()).To(BeTrue())
			Expect(clusterAutoscalerRole.Exists()).To(BeTrue())
			Expect(clusterAutoscalerRoleBinding.Exists()).To(BeTrue())
			Expect(clusterAutoscalerClusterRole.Exists()).To(BeTrue())
			Expect(clusterAutoscalerClusterRoleBinding.Exists()).To(BeTrue())

			// MachineClass CR, MachineDeployment and the MachineClass Secret are all written
			// by node-controller (capi.reconcileCloudMCMs); helm renders none of them.
			Expect(machineClassA.Exists()).To(BeFalse())
			Expect(machineClassSecretA.Exists()).To(BeFalse())
			Expect(machineDeploymentA.Exists()).To(BeFalse())

			Expect(machineClassB.Exists()).To(BeFalse())
			Expect(machineClassSecretB.Exists()).To(BeFalse())
			Expect(machineDeploymentB.Exists()).To(BeFalse())

			// The zone-hashed half of the policy has no render left to bind to anywhere: only
			// node-controller produces those names now, from a Go module that cannot import
			// IsBootstrapSecretName, and a copy of the regexp there would prove nothing.
			//
			// What helm does still render here must stay outside both shapes.
			assertKeepPolicyCovers(nil, renderedNames(
				registrySecret,
				f.KubernetesResource("Secret", "d8-cloud-instance-manager", "bashible-bashbooster"),
			))

			Expect(bashibleSecrets["bashible-bashbooster"].Exists()).To(BeTrue())

			Expect(roles["bashible"].Exists()).To(BeTrue())
			Expect(roles["bashible-mcm-bootstrapped-nodes"].Exists()).To(BeTrue())

			Expect(roleBindings["bashible"].Exists()).To(BeTrue())
			Expect(roleBindings["bashible-mcm-bootstrapped-nodes"].Exists()).To(BeTrue())

			assertBashibleAPIServerTLS(f)
		})
	})

	Context("AWS spot", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerAWSSpot)
			setBashibleAPIServerTLSValues(f)
			f.HelmRender()
		})

		// The spot creationTimeout=5m is now set by node-controller
		// (capi.buildMCMMachineDeployment); see the AWSSpot case in
		// mcm_machinedeployment_test.go. Helm no longer renders the MachineDeployment.
		It("does not render MachineDeployments in helm", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			machineDeploymentA := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-02320933")
			machineDeploymentB := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-6bdb5b0d")

			Expect(machineDeploymentA.Exists()).To(BeFalse())
			Expect(machineDeploymentB.Exists()).To(BeFalse())
		})
	})

	Context("GCP", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerGCP)
			setMCMAutoscalerValues(f, "whatever-worker-abcd1234", "whatever-worker-efgh5678")
			setBashibleAPIServerTLSValues(f)
			f.HelmRender()
		})

		It("Everything must render properly", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			registrySecret := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "deckhouse-registry")

			userAuthzClusterRoleUser := f.KubernetesGlobalResource("ClusterRole", "d8:user-authz:node-manager:user")
			userAuthzClusterRoleClusterEditor := f.KubernetesGlobalResource("ClusterRole", "d8:user-authz:node-manager:cluster-editor")
			userAuthzClusterRoleClusterAdmin := f.KubernetesGlobalResource("ClusterRole", "d8:user-authz:node-manager:cluster-admin")

			mcmDeploy := f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "machine-controller-manager")
			mcmServiceAccount := f.KubernetesResource("ServiceAccount", "d8-cloud-instance-manager", "machine-controller-manager")
			mcmRole := f.KubernetesResource("Role", "d8-cloud-instance-manager", "machine-controller-manager")
			mcmRoleBinding := f.KubernetesResource("RoleBinding", "d8-cloud-instance-manager", "machine-controller-manager")
			mcmClusterRole := f.KubernetesGlobalResource("ClusterRole", "d8:node-manager:machine-controller-manager")
			mcmClusterRoleBinding := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:node-manager:machine-controller-manager")

			capiClusterAutoscalerDeploy := f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "cluster-autoscaler")
			clusterAutoscalerDeploy := f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "cluster-autoscaler-mcm")
			clusterAutoscalerServiceAccount := f.KubernetesResource("ServiceAccount", "d8-cloud-instance-manager", "cluster-autoscaler")
			clusterAutoscalerRole := f.KubernetesResource("Role", "d8-cloud-instance-manager", "cluster-autoscaler-mcm")
			clusterAutoscalerRoleBinding := f.KubernetesResource("RoleBinding", "d8-cloud-instance-manager", "cluster-autoscaler-mcm")
			clusterAutoscalerClusterRole := f.KubernetesGlobalResource("ClusterRole", "d8:node-manager:cluster-autoscaler-mcm")
			clusterAutoscalerClusterRoleBinding := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:node-manager:cluster-autoscaler-mcm")

			machineClassA := f.KubernetesResource("GCPMachineClass", "d8-cloud-instance-manager", "worker-02320933")
			machineClassSecretA := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "worker-02320933")
			machineDeploymentA := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-02320933")
			machineClassB := f.KubernetesResource("GCPMachineClass", "d8-cloud-instance-manager", "worker-6bdb5b0d")
			machineClassSecretB := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "worker-6bdb5b0d")
			machineDeploymentB := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-6bdb5b0d")

			Expect(verifyClusterAutoscalerDeploymentArgs(clusterAutoscalerDeploy, "whatever-worker-abcd1234", "whatever-worker-efgh5678")).To(Succeed())

			bashibleSecrets := map[string]object_store.KubeObject{}
			bashibleSecrets["bashible-bashbooster"] = f.KubernetesResource("Secret", "d8-cloud-instance-manager", "bashible-bashbooster")

			roles := map[string]object_store.KubeObject{}
			roles["bashible"] = f.KubernetesResource("Role", "d8-cloud-instance-manager", "bashible")
			roles["bashible-mcm-bootstrapped-nodes"] = f.KubernetesResource("Role", "d8-cloud-instance-manager", "bashible-mcm-bootstrapped-nodes")

			roleBindings := map[string]object_store.KubeObject{}
			roleBindings["bashible"] = f.KubernetesResource("RoleBinding", "d8-cloud-instance-manager", "bashible")
			roleBindings["bashible-mcm-bootstrapped-nodes"] = f.KubernetesResource("RoleBinding", "d8-cloud-instance-manager", "bashible-mcm-bootstrapped-nodes")

			Expect(registrySecret.Exists()).To(BeTrue())

			Expect(userAuthzClusterRoleUser.Exists()).To(BeTrue())
			Expect(userAuthzClusterRoleClusterEditor.Exists()).To(BeTrue())
			Expect(userAuthzClusterRoleClusterAdmin.Exists()).To(BeTrue())
			Expect(userAuthzClusterRoleClusterAdmin.Field("rules.#.apiGroups").String()).To(Equal(`[["deckhouse.io"],["deckhouse.io"],["deckhouse.io"],["deckhouse.io"],["nfd.k8s-sigs.io"],["node-manager.deckhouse.io"]]`))

			Expect(mcmDeploy.Exists()).To(BeTrue())
			Expect(mcmServiceAccount.Exists()).To(BeTrue())
			Expect(mcmRole.Exists()).To(BeTrue())
			Expect(mcmRoleBinding.Exists()).To(BeTrue())
			Expect(mcmClusterRole.Exists()).To(BeTrue())
			Expect(mcmClusterRoleBinding.Exists()).To(BeTrue())

			Expect(capiClusterAutoscalerDeploy.Exists()).To(BeFalse())
			Expect(clusterAutoscalerDeploy.Exists()).To(BeTrue())
			Expect(clusterAutoscalerServiceAccount.Exists()).To(BeTrue())
			Expect(clusterAutoscalerRole.Exists()).To(BeTrue())
			Expect(clusterAutoscalerRoleBinding.Exists()).To(BeTrue())
			Expect(clusterAutoscalerClusterRole.Exists()).To(BeTrue())
			Expect(clusterAutoscalerClusterRoleBinding.Exists()).To(BeTrue())

			// MachineClass CR, MachineDeployment and the MachineClass Secret are all written
			// by node-controller (capi.reconcileCloudMCMs); helm renders none of them.
			Expect(machineClassA.Exists()).To(BeFalse())
			Expect(machineClassSecretA.Exists()).To(BeFalse())
			Expect(machineDeploymentA.Exists()).To(BeFalse())

			Expect(machineClassB.Exists()).To(BeFalse())
			Expect(machineClassSecretB.Exists()).To(BeFalse())
			Expect(machineDeploymentB.Exists()).To(BeFalse())

			Expect(bashibleSecrets["bashible-bashbooster"].Exists()).To(BeTrue())

			Expect(roles["bashible"].Exists()).To(BeTrue())
			Expect(roles["bashible-mcm-bootstrapped-nodes"].Exists()).To(BeTrue())

			Expect(roleBindings["bashible"].Exists()).To(BeTrue())
			Expect(roleBindings["bashible-mcm-bootstrapped-nodes"].Exists()).To(BeTrue())

			assertBashibleAPIServerTLS(f)
		})
	})

	Context("Openstack", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerOpenstack)
			setMCMAutoscalerValues(f, "whatever-worker-abcd1234", "whatever-worker-efgh5678", "whatever-simple-ijkl9012")
			setBashibleAPIServerTLSValues(f)
			f.HelmRender()
		})

		It("Everything must render properly", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			registrySecret := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "deckhouse-registry")

			userAuthzClusterRoleUser := f.KubernetesGlobalResource("ClusterRole", "d8:user-authz:node-manager:user")
			userAuthzClusterRoleClusterEditor := f.KubernetesGlobalResource("ClusterRole", "d8:user-authz:node-manager:cluster-editor")
			userAuthzClusterRoleClusterAdmin := f.KubernetesGlobalResource("ClusterRole", "d8:user-authz:node-manager:cluster-admin")

			mcmDeploy := f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "machine-controller-manager")
			mcmServiceAccount := f.KubernetesResource("ServiceAccount", "d8-cloud-instance-manager", "machine-controller-manager")
			mcmRole := f.KubernetesResource("Role", "d8-cloud-instance-manager", "machine-controller-manager")
			mcmRoleBinding := f.KubernetesResource("RoleBinding", "d8-cloud-instance-manager", "machine-controller-manager")
			mcmClusterRole := f.KubernetesGlobalResource("ClusterRole", "d8:node-manager:machine-controller-manager")
			mcmClusterRoleBinding := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:node-manager:machine-controller-manager")

			capiClusterAutoscalerDeploy := f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "cluster-autoscaler")
			clusterAutoscalerDeploy := f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "cluster-autoscaler-mcm")
			clusterAutoscalerServiceAccount := f.KubernetesResource("ServiceAccount", "d8-cloud-instance-manager", "cluster-autoscaler")
			clusterAutoscalerRole := f.KubernetesResource("Role", "d8-cloud-instance-manager", "cluster-autoscaler-mcm")
			clusterAutoscalerRoleBinding := f.KubernetesResource("RoleBinding", "d8-cloud-instance-manager", "cluster-autoscaler-mcm")
			clusterAutoscalerClusterRole := f.KubernetesGlobalResource("ClusterRole", "d8:node-manager:cluster-autoscaler-mcm")
			clusterAutoscalerClusterRoleBinding := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:node-manager:cluster-autoscaler-mcm")

			machineClassA := f.KubernetesResource("OpenstackMachineClass", "d8-cloud-instance-manager", "worker-02320933")
			machineClassSecretA := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "worker-02320933")
			machineDeploymentA := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-02320933")
			machineClassB := f.KubernetesResource("OpenstackMachineClass", "d8-cloud-instance-manager", "worker-6bdb5b0d")
			machineClassSecretB := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "worker-6bdb5b0d")
			machineDeploymentB := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-6bdb5b0d")
			simpleMachineClassA := f.KubernetesResource("OpenstackMachineClass", "d8-cloud-instance-manager", "simple-02320933")
			simpleMachineClassSecretA := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "simple-02320933")
			simpleMachineDeploymentA := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-simple-02320933")

			Expect(verifyClusterAutoscalerDeploymentArgs(clusterAutoscalerDeploy, "whatever-worker-abcd1234", "whatever-worker-efgh5678", "whatever-simple-ijkl9012")).To(Succeed())

			bashibleSecrets := map[string]object_store.KubeObject{}
			bashibleSecrets["bashible-bashbooster"] = f.KubernetesResource("Secret", "d8-cloud-instance-manager", "bashible-bashbooster")

			roles := map[string]object_store.KubeObject{}
			roles["bashible"] = f.KubernetesResource("Role", "d8-cloud-instance-manager", "bashible")
			roles["bashible-mcm-bootstrapped-nodes"] = f.KubernetesResource("Role", "d8-cloud-instance-manager", "bashible-mcm-bootstrapped-nodes")

			roleBindings := map[string]object_store.KubeObject{}
			roleBindings["bashible"] = f.KubernetesResource("RoleBinding", "d8-cloud-instance-manager", "bashible")
			roleBindings["bashible-mcm-bootstrapped-nodes"] = f.KubernetesResource("RoleBinding", "d8-cloud-instance-manager", "bashible-mcm-bootstrapped-nodes")

			Expect(registrySecret.Exists()).To(BeTrue())

			Expect(userAuthzClusterRoleUser.Exists()).To(BeTrue())
			Expect(userAuthzClusterRoleClusterEditor.Exists()).To(BeTrue())
			Expect(userAuthzClusterRoleClusterAdmin.Exists()).To(BeTrue())
			Expect(userAuthzClusterRoleClusterAdmin.Field("rules.#.apiGroups").String()).To(Equal(`[["deckhouse.io"],["deckhouse.io"],["deckhouse.io"],["deckhouse.io"],["nfd.k8s-sigs.io"],["node-manager.deckhouse.io"]]`))

			Expect(mcmDeploy.Exists()).To(BeTrue())
			Expect(mcmServiceAccount.Exists()).To(BeTrue())
			Expect(mcmRole.Exists()).To(BeTrue())
			Expect(mcmRoleBinding.Exists()).To(BeTrue())
			Expect(mcmClusterRole.Exists()).To(BeTrue())
			Expect(mcmClusterRoleBinding.Exists()).To(BeTrue())

			Expect(capiClusterAutoscalerDeploy.Exists()).To(BeFalse())
			Expect(clusterAutoscalerDeploy.Exists()).To(BeTrue())
			Expect(clusterAutoscalerServiceAccount.Exists()).To(BeTrue())
			Expect(clusterAutoscalerRole.Exists()).To(BeTrue())
			Expect(clusterAutoscalerRoleBinding.Exists()).To(BeTrue())
			Expect(clusterAutoscalerClusterRole.Exists()).To(BeTrue())
			Expect(clusterAutoscalerClusterRoleBinding.Exists()).To(BeTrue())

			// MachineClass CR, MachineDeployment and the MachineClass Secret are all written
			// by node-controller (capi.reconcileCloudMCMs); helm renders none of them.
			// OpenstackMachineClass field content (networks/securityGroups/tags/flavorName/imageName)
			// is covered by render_openstack_test.go.
			Expect(machineClassA.Exists()).To(BeFalse())
			Expect(machineClassSecretA.Exists()).To(BeFalse())
			Expect(machineDeploymentA.Exists()).To(BeFalse())

			Expect(machineClassB.Exists()).To(BeFalse())
			Expect(machineClassSecretB.Exists()).To(BeFalse())
			Expect(machineDeploymentB.Exists()).To(BeFalse())

			Expect(simpleMachineClassA.Exists()).To(BeFalse())
			Expect(simpleMachineClassSecretA.Exists()).To(BeFalse())
			Expect(simpleMachineDeploymentA.Exists()).To(BeFalse())

			Expect(bashibleSecrets["bashible-bashbooster"].Exists()).To(BeTrue())

			Expect(roles["bashible"].Exists()).To(BeTrue())
			Expect(roles["bashible-mcm-bootstrapped-nodes"].Exists()).To(BeTrue())

			Expect(roleBindings["bashible"].Exists()).To(BeTrue())
			Expect(roleBindings["bashible-mcm-bootstrapped-nodes"].Exists()).To(BeTrue())

			assertBashibleAPIServerTLS(f)
		})

		Context("only the CAPI autoscaler enabled", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerOpenstack)
				f.ValuesSet("nodeManager.internal.capiControllerManagerEnabled", true)
				f.ValuesSet("nodeManager.internal.cloudProvider.capiClusterKind", "OpenStackCluster")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiClusterAPIVersion", "infrastructure.cluster.x-k8s.io/v1beta1")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiClusterName", "openstack")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiMachineTemplateKind", "OpenStackMachineTemplate")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiMachineTemplateAPIVersion", "infrastructure.cluster.x-k8s.io/v1beta1")
				f.ValuesSet("nodeManager.internal.deployAutoscaler", true)
				f.ValuesSet("global.discovery.podSubnet", "10.111.0.0/16")
				setBashibleAPIServerTLSValues(f)
				f.HelmRender()
			})

			It("must render only clusterapi autoscaler", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				clusterAutoscalerDeploy := f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "cluster-autoscaler")
				clusterAutoscalerMCMDeploy := f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "cluster-autoscaler-mcm")
				machineDeployment := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-02320933")

				Expect(clusterAutoscalerDeploy.Exists()).To(BeTrue())
				Expect(clusterAutoscalerMCMDeploy.Exists()).To(BeFalse())
				Expect(clusterAutoscalerDeploy.Field("spec.template.spec.containers.0.args").String()).To(ContainSubstring("--cloud-provider=clusterapi"))
				Expect(machineDeployment.Exists()).To(BeFalse())

				// The clusterapi provider gets no --nodes: it discovers the MachineDeployments itself.
				args := clusterAutoscalerDeploy.Field("spec.template.spec.containers.0.args").AsStringSlice()
				Expect(args).To(ContainElement(capiAutoDiscoveryArg))
				Expect(args).NotTo(ContainElement(HavePrefix("--nodes")))
			})

			It("must not render the infrastructure MachineTemplate in helm (owned by node-controller)", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				// The OpenStackMachineTemplate is rendered by node-controller from the
				// cloud-provider CAPI template secret, not by helm.
				openStackTemplate := f.KubernetesResource("OpenStackMachineTemplate", "d8-cloud-instance-manager", "worker-d03da7ca")
				Expect(openStackTemplate.Exists()).To(BeFalse())
			})

			It("must not render the provider infrastructure cluster in helm", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				openStackCluster := f.KubernetesResource("OpenStackCluster", "d8-cloud-instance-manager", "openstack")
				Expect(openStackCluster.Exists()).To(BeFalse())
			})
		})

		Context("MCM and CAPI autoscalers enabled", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerOpenstack)
				f.ValuesSet("nodeManager.internal.capiControllerManagerEnabled", true)
				f.ValuesSet("nodeManager.internal.cloudProvider.capiClusterKind", "OpenStackCluster")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiClusterAPIVersion", "infrastructure.cluster.x-k8s.io/v1beta1")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiClusterName", "openstack")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiMachineTemplateKind", "OpenStackMachineTemplate")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiMachineTemplateAPIVersion", "infrastructure.cluster.x-k8s.io/v1beta1")
				f.ValuesSet("global.discovery.podSubnet", "10.111.0.0/16")
				f.ValuesSet("nodeManager.internal.deployAutoscaler", true)
				f.ValuesSet("nodeManager.internal.deployAutoscalerMCM", true)
				f.ValuesSet("nodeManager.internal.autoscalerMCMNodes", []string{
					"--nodes=1:1:d8-cloud-instance-manager.whatever-simple-ijkl9012",
				})
				setBashibleAPIServerTLSValues(f)
				f.HelmRender()
			})

			It("must discover CAPI node groups and keep --nodes for MCM", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				clusterAutoscalerDeploy := f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "cluster-autoscaler")
				clusterAutoscalerMCMDeploy := f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "cluster-autoscaler-mcm")
				Expect(clusterAutoscalerDeploy.Exists()).To(BeTrue())
				Expect(clusterAutoscalerMCMDeploy.Exists()).To(BeTrue())

				capiArgs := clusterAutoscalerDeploy.Field("spec.template.spec.containers.0.args").AsStringSlice()
				Expect(capiArgs).To(ContainElements("--cloud-provider=clusterapi", capiAutoDiscoveryArg))
				Expect(capiArgs).NotTo(ContainElement(HavePrefix("--nodes")))

				// The mcm provider builds its node groups from --nodes only, so autoscalerMCMNodes is rendered as is.
				mcmArgs := clusterAutoscalerMCMDeploy.Field("spec.template.spec.containers.0.args").AsStringSlice()
				Expect(mcmArgs).To(ContainElement("--cloud-provider=mcm"))
				Expect(mcmArgs).NotTo(ContainElement(HavePrefix("--node-group-auto-discovery")))
				Expect(verifyClusterAutoscalerDeploymentArgs(clusterAutoscalerMCMDeploy, "whatever-simple-ijkl9012")).To(Succeed())
			})
		})

		Context("only the CAPI autoscaler enabled and VXLAN pod network", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerOpenstack)
				f.ValuesSet("nodeManager.internal.capiControllerManagerEnabled", true)
				f.ValuesSet("nodeManager.internal.cloudProvider.capiClusterKind", "OpenStackCluster")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiClusterAPIVersion", "infrastructure.cluster.x-k8s.io/v1beta1")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiClusterName", "openstack")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiMachineTemplateKind", "OpenStackMachineTemplate")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiMachineTemplateAPIVersion", "infrastructure.cluster.x-k8s.io/v1beta1")
				f.ValuesSet("nodeManager.internal.cloudProvider.openstack.podNetworkMode", "VXLAN")
				f.ValuesSet("global.discovery.podSubnet", "10.111.0.0/16")
				f.ValuesSet("nodeManager.internal.deployAutoscaler", true)
				setBashibleAPIServerTLSValues(f)
				f.HelmRender()
			})

			It("must not render allowed address pairs for VXLAN", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				// The OpenStackMachineTemplate is rendered by node-controller, not helm.
				openStackTemplate := f.KubernetesResource("OpenStackMachineTemplate", "d8-cloud-instance-manager", "worker-d03da7ca")
				Expect(openStackTemplate.Exists()).To(BeFalse())
			})
		})

		Context("OpenStack layout without API floating IP", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerOpenstack)
				f.ValuesSet("nodeManager.internal.capiControllerManagerEnabled", true)
				f.ValuesSet("nodeManager.internal.cloudProvider.capiClusterKind", "OpenStackCluster")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiClusterAPIVersion", "infrastructure.cluster.x-k8s.io/v1beta1")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiClusterName", "openstack")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiMachineTemplateKind", "OpenStackMachineTemplate")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiMachineTemplateAPIVersion", "infrastructure.cluster.x-k8s.io/v1beta1")
				f.ValuesSet("nodeManager.internal.cloudProvider.openstack.layout", "Standard")
				f.ValuesSet("nodeManager.internal.cloudProvider.openstack.apiServerFloatingIP", false)
				f.ValuesSet("nodeManager.internal.deployAutoscaler", true)
				setBashibleAPIServerTLSValues(f)
				f.HelmRender()
			})

			It("must not render the provider infrastructure cluster in helm", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				openStackCluster := f.KubernetesResource("OpenStackCluster", "d8-cloud-instance-manager", "openstack")
				Expect(openStackCluster.Exists()).To(BeFalse())
			})
		})
	})

	Context("Vsphere", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerVsphere)
			setMCMAutoscalerValues(f, "whatever-worker-abcd1234", "whatever-worker-efgh5678", "whatever-nested-virt-ijkl9012", "whatever-nested-virt-mnop3456")
			setBashibleAPIServerTLSValues(f)
			f.HelmRender()
		})

		It("Everything must render properly", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			registrySecret := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "deckhouse-registry")

			userAuthzClusterRoleUser := f.KubernetesGlobalResource("ClusterRole", "d8:user-authz:node-manager:user")
			userAuthzClusterRoleClusterEditor := f.KubernetesGlobalResource("ClusterRole", "d8:user-authz:node-manager:cluster-editor")
			userAuthzClusterRoleClusterAdmin := f.KubernetesGlobalResource("ClusterRole", "d8:user-authz:node-manager:cluster-admin")

			mcmDeploy := f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "machine-controller-manager")
			mcmServiceAccount := f.KubernetesResource("ServiceAccount", "d8-cloud-instance-manager", "machine-controller-manager")
			mcmRole := f.KubernetesResource("Role", "d8-cloud-instance-manager", "machine-controller-manager")
			mcmRoleBinding := f.KubernetesResource("RoleBinding", "d8-cloud-instance-manager", "machine-controller-manager")
			mcmClusterRole := f.KubernetesGlobalResource("ClusterRole", "d8:node-manager:machine-controller-manager")
			mcmClusterRoleBinding := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:node-manager:machine-controller-manager")

			capiClusterAutoscalerDeploy := f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "cluster-autoscaler")
			clusterAutoscalerDeploy := f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "cluster-autoscaler-mcm")
			clusterAutoscalerServiceAccount := f.KubernetesResource("ServiceAccount", "d8-cloud-instance-manager", "cluster-autoscaler")
			clusterAutoscalerRole := f.KubernetesResource("Role", "d8-cloud-instance-manager", "cluster-autoscaler-mcm")
			clusterAutoscalerRoleBinding := f.KubernetesResource("RoleBinding", "d8-cloud-instance-manager", "cluster-autoscaler-mcm")
			clusterAutoscalerClusterRole := f.KubernetesGlobalResource("ClusterRole", "d8:node-manager:cluster-autoscaler-mcm")
			clusterAutoscalerClusterRoleBinding := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:node-manager:cluster-autoscaler-mcm")

			machineClassA := f.KubernetesResource("VsphereMachineClass", "d8-cloud-instance-manager", "worker-02320933")
			machineClassSecretA := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "worker-02320933")
			machineDeploymentA := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-02320933")
			machineClassB := f.KubernetesResource("VsphereMachineClass", "d8-cloud-instance-manager", "worker-6bdb5b0d")
			machineClassSecretB := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "worker-6bdb5b0d")
			machineDeploymentB := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-6bdb5b0d")

			machineClassAWitoutNestedVirt := f.KubernetesResource("VsphereMachineClass", "d8-cloud-instance-manager", "worker-with-disabled-nested-virt-02320933")
			machineClassSecretAWitoutNestedVirt := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "worker-with-disabled-nested-virt-02320933")
			machineDeploymentAWitoutNestedVirt := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-with-disabled-nested-virt-02320933")
			machineClassBWitoutNestedVirt := f.KubernetesResource("VsphereMachineClass", "d8-cloud-instance-manager", "worker-with-disabled-nested-virt-6bdb5b0d")
			machineClassSecretBWitoutNestedVirt := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "worker-with-disabled-nested-virt-6bdb5b0d")
			machineDeploymentBWitoutNestedVirt := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-with-disabled-nested-virt-6bdb5b0d")

			Expect(verifyClusterAutoscalerDeploymentArgs(clusterAutoscalerDeploy, "whatever-worker-abcd1234", "whatever-worker-efgh5678", "whatever-nested-virt-ijkl9012", "whatever-nested-virt-mnop3456")).To(Succeed())

			bashibleSecrets := map[string]object_store.KubeObject{}
			bashibleSecrets["bashible-bashbooster"] = f.KubernetesResource("Secret", "d8-cloud-instance-manager", "bashible-bashbooster")

			roles := map[string]object_store.KubeObject{}
			roles["bashible"] = f.KubernetesResource("Role", "d8-cloud-instance-manager", "bashible")
			roles["bashible-mcm-bootstrapped-nodes"] = f.KubernetesResource("Role", "d8-cloud-instance-manager", "bashible-mcm-bootstrapped-nodes")

			roleBindings := map[string]object_store.KubeObject{}
			roleBindings["bashible"] = f.KubernetesResource("RoleBinding", "d8-cloud-instance-manager", "bashible")
			roleBindings["bashible-mcm-bootstrapped-nodes"] = f.KubernetesResource("RoleBinding", "d8-cloud-instance-manager", "bashible-mcm-bootstrapped-nodes")

			Expect(registrySecret.Exists()).To(BeTrue())

			Expect(userAuthzClusterRoleUser.Exists()).To(BeTrue())
			Expect(userAuthzClusterRoleClusterEditor.Exists()).To(BeTrue())
			Expect(userAuthzClusterRoleClusterAdmin.Exists()).To(BeTrue())
			Expect(userAuthzClusterRoleClusterAdmin.Field("rules.#.apiGroups").String()).To(Equal(`[["deckhouse.io"],["deckhouse.io"],["deckhouse.io"],["deckhouse.io"],["nfd.k8s-sigs.io"],["node-manager.deckhouse.io"]]`))

			Expect(mcmDeploy.Exists()).To(BeTrue())
			Expect(mcmServiceAccount.Exists()).To(BeTrue())
			Expect(mcmRole.Exists()).To(BeTrue())
			Expect(mcmRoleBinding.Exists()).To(BeTrue())
			Expect(mcmClusterRole.Exists()).To(BeTrue())
			Expect(mcmClusterRoleBinding.Exists()).To(BeTrue())

			Expect(capiClusterAutoscalerDeploy.Exists()).To(BeFalse())
			Expect(clusterAutoscalerDeploy.Exists()).To(BeTrue())
			Expect(clusterAutoscalerServiceAccount.Exists()).To(BeTrue())
			Expect(clusterAutoscalerRole.Exists()).To(BeTrue())
			Expect(clusterAutoscalerRoleBinding.Exists()).To(BeTrue())
			Expect(clusterAutoscalerClusterRole.Exists()).To(BeTrue())
			Expect(clusterAutoscalerClusterRoleBinding.Exists()).To(BeTrue())

			// MachineClass CR, MachineDeployment and the MachineClass Secret are all written
			// by node-controller (capi.reconcileCloudMCMs); helm renders none of them.
			Expect(machineClassA.Exists()).To(BeFalse())
			Expect(machineClassSecretA.Exists()).To(BeFalse())
			Expect(machineDeploymentA.Exists()).To(BeFalse())

			Expect(machineClassB.Exists()).To(BeFalse())
			Expect(machineClassSecretB.Exists()).To(BeFalse())
			Expect(machineDeploymentB.Exists()).To(BeFalse())

			// VsphereMachineClass CR, MachineDeployment and Secret are all controller-owned.
			// spec.runtimeOptions.nestedHardwareVirtualization content is covered by render_vsphere_test.go.
			Expect(machineClassAWitoutNestedVirt.Exists()).To(BeFalse())
			Expect(machineClassSecretAWitoutNestedVirt.Exists()).To(BeFalse())
			Expect(machineDeploymentAWitoutNestedVirt.Exists()).To(BeFalse())

			Expect(machineClassBWitoutNestedVirt.Exists()).To(BeFalse())
			Expect(machineClassSecretBWitoutNestedVirt.Exists()).To(BeFalse())
			Expect(machineDeploymentBWitoutNestedVirt.Exists()).To(BeFalse())

			Expect(bashibleSecrets["bashible-bashbooster"].Exists()).To(BeTrue())

			Expect(roles["bashible"].Exists()).To(BeTrue())
			Expect(roles["bashible-mcm-bootstrapped-nodes"].Exists()).To(BeTrue())

			Expect(roleBindings["bashible"].Exists()).To(BeTrue())
			Expect(roleBindings["bashible-mcm-bootstrapped-nodes"].Exists()).To(BeTrue())

			assertBashibleAPIServerTLS(f)
		})
	})

	Context("Yandex", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerYandex)
			setMCMAutoscalerValues(f, "whatever-worker-abcd1234", "whatever-worker-efgh5678")
			setBashibleAPIServerTLSValues(f)
			f.HelmRender()
		})

		It("Everything must render properly", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			registrySecret := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "deckhouse-registry")

			userAuthzClusterRoleUser := f.KubernetesGlobalResource("ClusterRole", "d8:user-authz:node-manager:user")
			userAuthzClusterRoleClusterEditor := f.KubernetesGlobalResource("ClusterRole", "d8:user-authz:node-manager:cluster-editor")
			userAuthzClusterRoleClusterAdmin := f.KubernetesGlobalResource("ClusterRole", "d8:user-authz:node-manager:cluster-admin")

			mcmDeploy := f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "machine-controller-manager")
			mcmServiceAccount := f.KubernetesResource("ServiceAccount", "d8-cloud-instance-manager", "machine-controller-manager")
			mcmRole := f.KubernetesResource("Role", "d8-cloud-instance-manager", "machine-controller-manager")
			mcmRoleBinding := f.KubernetesResource("RoleBinding", "d8-cloud-instance-manager", "machine-controller-manager")
			mcmClusterRole := f.KubernetesGlobalResource("ClusterRole", "d8:node-manager:machine-controller-manager")
			mcmClusterRoleBinding := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:node-manager:machine-controller-manager")

			capiClusterAutoscalerDeploy := f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "cluster-autoscaler")
			clusterAutoscalerDeploy := f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "cluster-autoscaler-mcm")
			clusterAutoscalerServiceAccount := f.KubernetesResource("ServiceAccount", "d8-cloud-instance-manager", "cluster-autoscaler")
			clusterAutoscalerRole := f.KubernetesResource("Role", "d8-cloud-instance-manager", "cluster-autoscaler-mcm")
			clusterAutoscalerRoleBinding := f.KubernetesResource("RoleBinding", "d8-cloud-instance-manager", "cluster-autoscaler-mcm")
			clusterAutoscalerClusterRole := f.KubernetesGlobalResource("ClusterRole", "d8:node-manager:cluster-autoscaler-mcm")
			clusterAutoscalerClusterRoleBinding := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:node-manager:cluster-autoscaler-mcm")

			machineClassA := f.KubernetesResource("YandexMachineClass", "d8-cloud-instance-manager", "worker-02320933")
			machineClassSecretA := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "worker-02320933")
			machineDeploymentA := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-02320933")
			machineClassB := f.KubernetesResource("YandexMachineClass", "d8-cloud-instance-manager", "worker-6bdb5b0d")
			machineClassSecretB := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "worker-6bdb5b0d")
			machineDeploymentB := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-6bdb5b0d")

			Expect(verifyClusterAutoscalerDeploymentArgs(clusterAutoscalerDeploy, "whatever-worker-abcd1234", "whatever-worker-efgh5678")).To(Succeed())

			bashibleSecrets := map[string]object_store.KubeObject{}
			bashibleSecrets["bashible-bashbooster"] = f.KubernetesResource("Secret", "d8-cloud-instance-manager", "bashible-bashbooster")

			roles := map[string]object_store.KubeObject{}
			roles["bashible"] = f.KubernetesResource("Role", "d8-cloud-instance-manager", "bashible")
			roles["bashible-mcm-bootstrapped-nodes"] = f.KubernetesResource("Role", "d8-cloud-instance-manager", "bashible-mcm-bootstrapped-nodes")

			roleBindings := map[string]object_store.KubeObject{}
			roleBindings["bashible"] = f.KubernetesResource("RoleBinding", "d8-cloud-instance-manager", "bashible")
			roleBindings["bashible-mcm-bootstrapped-nodes"] = f.KubernetesResource("RoleBinding", "d8-cloud-instance-manager", "bashible-mcm-bootstrapped-nodes")

			Expect(registrySecret.Exists()).To(BeTrue())

			Expect(userAuthzClusterRoleUser.Exists()).To(BeTrue())
			Expect(userAuthzClusterRoleClusterEditor.Exists()).To(BeTrue())
			Expect(userAuthzClusterRoleClusterAdmin.Exists()).To(BeTrue())
			Expect(userAuthzClusterRoleClusterAdmin.Field("rules.#.apiGroups").String()).To(Equal(`[["deckhouse.io"],["deckhouse.io"],["deckhouse.io"],["deckhouse.io"],["nfd.k8s-sigs.io"],["node-manager.deckhouse.io"]]`))

			Expect(mcmDeploy.Exists()).To(BeTrue())
			Expect(mcmServiceAccount.Exists()).To(BeTrue())
			Expect(mcmRole.Exists()).To(BeTrue())
			Expect(mcmRoleBinding.Exists()).To(BeTrue())
			Expect(mcmClusterRole.Exists()).To(BeTrue())
			Expect(mcmClusterRoleBinding.Exists()).To(BeTrue())

			Expect(capiClusterAutoscalerDeploy.Exists()).To(BeFalse())
			Expect(clusterAutoscalerDeploy.Exists()).To(BeTrue())
			Expect(clusterAutoscalerServiceAccount.Exists()).To(BeTrue())
			Expect(clusterAutoscalerRole.Exists()).To(BeTrue())
			Expect(clusterAutoscalerRoleBinding.Exists()).To(BeTrue())
			Expect(clusterAutoscalerClusterRole.Exists()).To(BeTrue())
			Expect(clusterAutoscalerClusterRoleBinding.Exists()).To(BeTrue())

			// MachineClass CR, MachineDeployment and the MachineClass Secret are all written
			// by node-controller (capi.reconcileCloudMCMs); helm renders none of them.
			Expect(machineClassA.Exists()).To(BeFalse())
			Expect(machineClassSecretA.Exists()).To(BeFalse())
			Expect(machineDeploymentA.Exists()).To(BeFalse())

			Expect(machineClassB.Exists()).To(BeFalse())
			Expect(machineClassSecretB.Exists()).To(BeFalse())
			Expect(machineDeploymentB.Exists()).To(BeFalse())

			Expect(bashibleSecrets["bashible-bashbooster"].Exists()).To(BeTrue())

			Expect(roles["bashible"].Exists()).To(BeTrue())
			Expect(roles["bashible-mcm-bootstrapped-nodes"].Exists()).To(BeTrue())

			Expect(roleBindings["bashible"].Exists()).To(BeTrue())
			Expect(roleBindings["bashible-mcm-bootstrapped-nodes"].Exists()).To(BeTrue())

			assertBashibleAPIServerTLS(f)
		})
	})

	// The node-agent ClusterRole grants its verbs cluster-wide, because both
	// resources are cluster-scoped and RBAC cannot narrow them to "this node's
	// own object". These policies are what narrows them, so a render that
	// silently drops one gives every kubelet write access to every other node's
	// objects.
	//
	// What is guarded here is that they are rendered, bound and scoped to
	// kubelets. What the expressions decide is beyond a template test — inverting
	// one leaves every assertion below green — and is checked by applying the
	// rendered policies to a real apiserver.
	Context("Node-controller admission policies", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerStatic)
			setBashibleAPIServerTLSValues(f)
			f.HelmRender()
		})

		It("constrains a kubelet to its own NodeConfig and NodeOperation", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			for _, name := range []string{
				"nodeconfigs-own-node-only.deckhouse.io",
				"nodeoperations-own-node-only.deckhouse.io",
			} {
				policy := f.KubernetesGlobalResource("ValidatingAdmissionPolicy", name)
				Expect(policy.Exists()).To(BeTrue(), "ValidatingAdmissionPolicy %s must be rendered", name)
				Expect(policy.Field("spec.matchConditions.0.expression").String()).
					To(ContainSubstring("system:nodes"), "%s must apply to kubelets only", name)
				Expect(policy.Field("spec.validations").Array()).ToNot(BeEmpty(), "%s must validate something", name)

				binding := f.KubernetesGlobalResource("ValidatingAdmissionPolicyBinding", name)
				Expect(binding.Exists()).To(BeTrue(), "ValidatingAdmissionPolicyBinding %s must be rendered", name)
				Expect(binding.Field("spec.policyName").String()).To(Equal(name))
				Expect(binding.Field("spec.validationActions").String()).To(ContainSubstring("Deny"))
			}
		})

		// Nothing deletes NodeGroup master legitimately, so no user, dhctl included, is exempt.
		It("refuses deleting NodeGroup master to everyone", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			name := "master-node-group-deletion.deckhouse.io"
			policy := f.KubernetesGlobalResource("ValidatingAdmissionPolicy", name)
			Expect(policy.Exists()).To(BeTrue(), "ValidatingAdmissionPolicy %s must be rendered", name)
			Expect(policy.Field("spec.matchConstraints.resourceRules.0.apiGroups").String()).To(MatchJSON(`["deckhouse.io"]`))
			Expect(policy.Field("spec.matchConstraints.resourceRules.0.resources").String()).To(MatchJSON(`["nodegroups"]`))
			Expect(policy.Field("spec.matchConstraints.resourceRules.0.operations").String()).To(MatchJSON(`["DELETE"]`))
			Expect(policy.Field("spec.validations.0.expression").String()).To(ContainSubstring(`"master"`))
			Expect(policy.Field("spec").String()).NotTo(ContainSubstring("userInfo"), "%s must exempt no user", name)

			binding := f.KubernetesGlobalResource("ValidatingAdmissionPolicyBinding", name+"-binding")
			Expect(binding.Exists()).To(BeTrue(), "ValidatingAdmissionPolicyBinding %s-binding must be rendered", name)
			Expect(binding.Field("spec.policyName").String()).To(Equal(name))
			Expect(binding.Field("spec.validationActions").String()).To(ContainSubstring("Deny"))
		})

		// The CRD schemas hold these rules now, and node-controller serves no such paths:
		// a webhook left registered would fail every write to the resource.
		It("registers no webhook for NodeConfig or NodeExtensionRequest", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			config := f.KubernetesGlobalResource("ValidatingWebhookConfiguration", "node-controller-validating-webhook-configuration")
			Expect(config.Exists()).To(BeTrue())

			for _, name := range []string{
				"nodeconfig.validation.node-controller.deckhouse.io",
				"nodeextensionrequest.validation.node-controller.deckhouse.io",
			} {
				Expect(config.Field(`webhooks.#(name=="`+name+`")`).Exists()).To(BeFalse(), "webhook %s must be gone", name)
			}
		})
	})

	Context("Node-controller metrics", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerStatic)
			setBashibleAPIServerTLSValues(f)
		})

		It("uses status.hostIP on the host network before bootstrap", func() {
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			deploy := f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "node-controller")
			Expect(deploy.Field("spec.template.spec.hostNetwork").Bool()).To(BeTrue())
			Expect(deploy.Field(`spec.template.spec.containers.#(name=="node-controller").env.#(name=="METRICS_BIND_ADDRESS").valueFrom.fieldRef.fieldPath`).String()).To(Equal("status.hostIP"))
		})

		It("uses status.podIP and no proxy container after bootstrap", func() {
			f.ValuesSet("global.clusterIsBootstrapped", true)
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			deploy := f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "node-controller")
			Expect(deploy.Field("spec.template.spec.hostNetwork").Exists()).To(BeFalse())
			Expect(deploy.Field(`spec.template.spec.containers.#(name=="kube-rbac-proxy")`).Exists()).To(BeFalse())

			controller := deploy.Field(`spec.template.spec.containers.#(name=="node-controller")`)
			Expect(controller.Get(`env.#(name=="METRICS_BIND_ADDRESS").valueFrom.fieldRef.fieldPath`).String()).To(Equal("status.podIP"))
			Expect(controller.Get("args").String()).To(ContainSubstring("--metrics-bind-address=$(METRICS_BIND_ADDRESS):4291"))
			Expect(controller.Get(`ports.#(name=="https-metrics").containerPort`).Int()).To(BeEquivalentTo(4291))
		})
	})

	Context("Static", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerStatic)
			setBashibleAPIServerTLSValues(f)
			f.HelmRender()
		})

		It("Everything must render properly", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			registrySecret := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "deckhouse-registry")

			userAuthzClusterRoleUser := f.KubernetesGlobalResource("ClusterRole", "d8:user-authz:node-manager:user")
			userAuthzClusterRoleClusterEditor := f.KubernetesGlobalResource("ClusterRole", "d8:user-authz:node-manager:cluster-editor")
			userAuthzClusterRoleClusterAdmin := f.KubernetesGlobalResource("ClusterRole", "d8:user-authz:node-manager:cluster-admin")

			mcmDeploy := f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "machine-controller-manager")
			mcmServiceAccount := f.KubernetesResource("ServiceAccount", "d8-cloud-instance-manager", "machine-controller-manager")
			mcmRole := f.KubernetesResource("Role", "d8-cloud-instance-manager", "machine-controller-manager")
			mcmRoleBinding := f.KubernetesResource("RoleBinding", "d8-cloud-instance-manager", "machine-controller-manager")
			mcmClusterRole := f.KubernetesGlobalResource("ClusterRole", "d8:node-manager:machine-controller-manager")
			mcmClusterRoleBinding := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:node-manager:machine-controller-manager")

			clusterAutoscalerDeploy := f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "cluster-autoscaler")
			clusterAutoscalerServiceAccount := f.KubernetesResource("ServiceAccount", "d8-cloud-instance-manager", "cluster-autoscaler")
			clusterAutoscalerRole := f.KubernetesResource("Role", "d8-cloud-instance-manager", "cluster-autoscaler")
			clusterAutoscalerRoleBinding := f.KubernetesResource("RoleBinding", "d8-cloud-instance-manager", "cluster-autoscaler")
			clusterAutoscalerClusterRole := f.KubernetesGlobalResource("ClusterRole", "d8:node-manager:cluster-autoscaler")
			clusterAutoscalerClusterRoleBinding := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:node-manager:cluster-autoscaler")

			machineClassA := f.KubernetesResource("OpenstackMachineClass", "d8-cloud-instance-manager", "worker-02320933")
			machineClassSecretA := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "worker-02320933")
			machineDeploymentA := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-02320933")
			machineClassB := f.KubernetesResource("OpenstackMachineClass", "d8-cloud-instance-manager", "worker-6bdb5b0d")
			machineClassSecretB := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "worker-6bdb5b0d")
			machineDeploymentB := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-6bdb5b0d")

			bashibleSecrets := map[string]object_store.KubeObject{}
			bashibleSecrets["bashible-bashbooster"] = f.KubernetesResource("Secret", "d8-cloud-instance-manager", "bashible-bashbooster")

			bootstrapSecrets := map[string]object_store.KubeObject{}
			bootstrapSecrets["manual-bootstrap-for-worker"] = f.KubernetesResource("Secret", "d8-cloud-instance-manager", "manual-bootstrap-for-worker")

			manualBootstrapRole := f.KubernetesResource("Role", "d8-cloud-instance-manager", "access-to-manual-bootstrap-secrets")

			roles := map[string]object_store.KubeObject{}
			roles["bashible"] = f.KubernetesResource("Role", "d8-cloud-instance-manager", "bashible")
			roles["bashible-mcm-bootstrapped-nodes"] = f.KubernetesResource("Role", "d8-cloud-instance-manager", "bashible-mcm-bootstrapped-nodes")

			roleBindings := map[string]object_store.KubeObject{}
			roleBindings["bashible"] = f.KubernetesResource("RoleBinding", "d8-cloud-instance-manager", "bashible")
			roleBindings["bashible-mcm-bootstrapped-nodes"] = f.KubernetesResource("RoleBinding", "d8-cloud-instance-manager", "bashible-mcm-bootstrapped-nodes")

			Expect(registrySecret.Exists()).To(BeTrue())

			Expect(userAuthzClusterRoleUser.Exists()).To(BeTrue())
			Expect(userAuthzClusterRoleClusterEditor.Exists()).To(BeTrue())
			Expect(userAuthzClusterRoleClusterAdmin.Exists()).To(BeTrue())
			Expect(userAuthzClusterRoleClusterAdmin.Field("rules.#.apiGroups").String()).To(Equal(`[["deckhouse.io"],["deckhouse.io"],["deckhouse.io"],["deckhouse.io"],["nfd.k8s-sigs.io"],["node-manager.deckhouse.io"]]`))

			Expect(mcmDeploy.Exists()).To(BeFalse())
			Expect(mcmServiceAccount.Exists()).To(BeFalse())
			Expect(mcmRole.Exists()).To(BeFalse())
			Expect(mcmRoleBinding.Exists()).To(BeFalse())
			Expect(mcmClusterRole.Exists()).To(BeFalse())
			Expect(mcmClusterRoleBinding.Exists()).To(BeFalse())

			Expect(clusterAutoscalerDeploy.Exists()).To(BeFalse())
			Expect(clusterAutoscalerServiceAccount.Exists()).To(BeFalse())
			Expect(clusterAutoscalerRole.Exists()).To(BeFalse())
			Expect(clusterAutoscalerRoleBinding.Exists()).To(BeFalse())
			Expect(clusterAutoscalerClusterRole.Exists()).To(BeFalse())
			Expect(clusterAutoscalerClusterRoleBinding.Exists()).To(BeFalse())

			Expect(machineClassA.Exists()).To(BeFalse())
			Expect(machineClassSecretA.Exists()).To(BeFalse())
			Expect(machineDeploymentA.Exists()).To(BeFalse())

			Expect(machineClassB.Exists()).To(BeFalse())
			Expect(machineClassSecretB.Exists()).To(BeFalse())
			Expect(machineDeploymentB.Exists()).To(BeFalse())

			Expect(bashibleSecrets["bashible-bashbooster"].Exists()).To(BeTrue())

			Expect(bootstrapSecrets["manual-bootstrap-for-worker"].Exists()).To(BeFalse())

			// helm no longer renders the manual bootstrap Secret, but it still names it in the
			// Role a node reads it through — the last render the keep policy's shapes can be
			// bound to, and the names the hook must cover on an upgrade.
			manualBootstrapNames := manualBootstrapRole.Field("rules.0.resourceNames").AsStringSlice()
			Expect(manualBootstrapNames).NotTo(BeEmpty())
			assertKeepPolicyCovers(manualBootstrapNames, renderedNames(registrySecret))

			Expect(roles["bashible"].Exists()).To(BeTrue())
			Expect(roles["bashible-mcm-bootstrapped-nodes"].Exists()).To(BeTrue())

			Expect(roleBindings["bashible"].Exists()).To(BeTrue())
			Expect(roleBindings["bashible-mcm-bootstrapped-nodes"].Exists()).To(BeTrue())

			assertBashibleAPIServerTLS(f)
		})

		It("ships the bootstrap templates node-controller renders from", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			cm := f.KubernetesResource("ConfigMap", "d8-cloud-instance-manager", "bashible-bootstrap-templates")
			Expect(cm.Exists()).To(BeTrue())

			// Keys are basenames: node-controller resolves the full paths the
			// templates read each other by down to the last segment.
			Expect(cm.Field(`data.lib\.sh\.tpl`).String()).To(ContainSubstring("bb-d8-node-name"))
			Expect(cm.Field(`data.01-bootstrap-prerequisites\.sh\.tpl`).String()).To(ContainSubstring("bb-minget-install"))
			Expect(cm.Field(`data.bb_node_ip\.sh\.tpl`).String()).To(ContainSubstring("discover_internal_network_cidrs"))

			// node-controller renders these bytes verbatim, so a chomped trailing
			// newline is a real divergence from the file on disk.
			for key, path := range map[string]string{
				`lib\.sh\.tpl`:                        "../candi/bashible/lib.sh.tpl",
				`01-bootstrap-prerequisites\.sh\.tpl`: "../candi/bashible/bootstrap/01-bootstrap-prerequisites.sh.tpl",
				`bb_node_ip\.sh\.tpl`:                 "../candi/bashible/bb_node_ip.sh.tpl",
			} {
				onDisk, err := os.ReadFile(path)
				Expect(err).ShouldNot(HaveOccurred())
				Expect(cm.Field("data."+key).String()).To(Equal(string(onDisk)), path)
			}
		})
	})

	Context("Static instances", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerStaticInstances)
			setBashibleAPIServerTLSValues(f)
			f.HelmRender()
		})

		It("Everything must render properly", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			registrySecret := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "deckhouse-registry")

			userAuthzClusterRoleUser := f.KubernetesGlobalResource("ClusterRole", "d8:user-authz:node-manager:user")
			userAuthzClusterRoleClusterEditor := f.KubernetesGlobalResource("ClusterRole", "d8:user-authz:node-manager:cluster-editor")
			userAuthzClusterRoleClusterAdmin := f.KubernetesGlobalResource("ClusterRole", "d8:user-authz:node-manager:cluster-admin")

			mcmDeploy := f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "machine-controller-manager")
			mcmServiceAccount := f.KubernetesResource("ServiceAccount", "d8-cloud-instance-manager", "machine-controller-manager")
			mcmRole := f.KubernetesResource("Role", "d8-cloud-instance-manager", "machine-controller-manager")
			mcmRoleBinding := f.KubernetesResource("RoleBinding", "d8-cloud-instance-manager", "machine-controller-manager")
			mcmClusterRole := f.KubernetesGlobalResource("ClusterRole", "d8:node-manager:machine-controller-manager")
			mcmClusterRoleBinding := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:node-manager:machine-controller-manager")

			clusterAutoscalerDeploy := f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "cluster-autoscaler")
			clusterAutoscalerServiceAccount := f.KubernetesResource("ServiceAccount", "d8-cloud-instance-manager", "cluster-autoscaler")
			clusterAutoscalerRole := f.KubernetesResource("Role", "d8-cloud-instance-manager", "cluster-autoscaler")
			clusterAutoscalerRoleBinding := f.KubernetesResource("RoleBinding", "d8-cloud-instance-manager", "cluster-autoscaler")
			clusterAutoscalerClusterRole := f.KubernetesGlobalResource("ClusterRole", "d8:node-manager:cluster-autoscaler")
			clusterAutoscalerClusterRoleBinding := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:node-manager:cluster-autoscaler")

			machineClassA := f.KubernetesResource("OpenstackMachineClass", "d8-cloud-instance-manager", "worker-02320933")
			machineClassSecretA := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "worker-02320933")
			machineDeploymentA := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-02320933")
			machineClassB := f.KubernetesResource("OpenstackMachineClass", "d8-cloud-instance-manager", "worker-6bdb5b0d")
			machineClassSecretB := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "worker-6bdb5b0d")
			machineDeploymentB := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-6bdb5b0d")

			bashibleSecrets := map[string]object_store.KubeObject{}
			bashibleSecrets["bashible-bashbooster"] = f.KubernetesResource("Secret", "d8-cloud-instance-manager", "bashible-bashbooster")

			bootstrapSecrets := map[string]object_store.KubeObject{}
			bootstrapSecrets["manual-bootstrap-for-worker"] = f.KubernetesResource("Secret", "d8-cloud-instance-manager", "manual-bootstrap-for-worker")

			roles := map[string]object_store.KubeObject{}
			roles["bashible"] = f.KubernetesResource("Role", "d8-cloud-instance-manager", "bashible")
			roles["bashible-mcm-bootstrapped-nodes"] = f.KubernetesResource("Role", "d8-cloud-instance-manager", "bashible-mcm-bootstrapped-nodes")

			roleBindings := map[string]object_store.KubeObject{}
			roleBindings["bashible"] = f.KubernetesResource("RoleBinding", "d8-cloud-instance-manager", "bashible")
			roleBindings["bashible-mcm-bootstrapped-nodes"] = f.KubernetesResource("RoleBinding", "d8-cloud-instance-manager", "bashible-mcm-bootstrapped-nodes")

			// StaticMachineTemplate and MachineDeployment are created by node-controller
			// (capi.reconcileStaticMDRendered), not helm.
			staticMachineTemplate := f.KubernetesResource("StaticMachineTemplate", "d8-cloud-instance-manager", "worker")
			staticMachineDeployment := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "worker")

			Expect(registrySecret.Exists()).To(BeTrue())

			Expect(userAuthzClusterRoleUser.Exists()).To(BeTrue())
			Expect(userAuthzClusterRoleClusterEditor.Exists()).To(BeTrue())
			Expect(userAuthzClusterRoleClusterAdmin.Exists()).To(BeTrue())
			Expect(userAuthzClusterRoleClusterAdmin.Field("rules.#.apiGroups").String()).To(Equal(`[["deckhouse.io"],["deckhouse.io"],["deckhouse.io"],["deckhouse.io"],["nfd.k8s-sigs.io"],["node-manager.deckhouse.io"]]`))

			Expect(mcmDeploy.Exists()).To(BeFalse())
			Expect(mcmServiceAccount.Exists()).To(BeFalse())
			Expect(mcmRole.Exists()).To(BeFalse())
			Expect(mcmRoleBinding.Exists()).To(BeFalse())
			Expect(mcmClusterRole.Exists()).To(BeFalse())
			Expect(mcmClusterRoleBinding.Exists()).To(BeFalse())

			Expect(clusterAutoscalerDeploy.Exists()).To(BeFalse())
			Expect(clusterAutoscalerServiceAccount.Exists()).To(BeFalse())
			Expect(clusterAutoscalerRole.Exists()).To(BeFalse())
			Expect(clusterAutoscalerRoleBinding.Exists()).To(BeFalse())
			Expect(clusterAutoscalerClusterRole.Exists()).To(BeFalse())
			Expect(clusterAutoscalerClusterRoleBinding.Exists()).To(BeFalse())

			Expect(machineClassA.Exists()).To(BeFalse())
			Expect(machineClassSecretA.Exists()).To(BeFalse())
			Expect(machineDeploymentA.Exists()).To(BeFalse())

			Expect(machineClassB.Exists()).To(BeFalse())
			Expect(machineClassSecretB.Exists()).To(BeFalse())
			Expect(machineDeploymentB.Exists()).To(BeFalse())

			Expect(bashibleSecrets["bashible-bashbooster"].Exists()).To(BeTrue())

			Expect(bootstrapSecrets["manual-bootstrap-for-worker"].Exists()).To(BeFalse())

			Expect(roles["bashible"].Exists()).To(BeTrue())
			Expect(roles["bashible-mcm-bootstrapped-nodes"].Exists()).To(BeTrue())

			Expect(roleBindings["bashible"].Exists()).To(BeTrue())
			Expect(roleBindings["bashible-mcm-bootstrapped-nodes"].Exists()).To(BeTrue())

			Expect(staticMachineTemplate.Exists()).To(BeFalse())
			Expect(staticMachineDeployment.Exists()).To(BeFalse())

			assertBashibleAPIServerTLS(f)
		})
	})

	Context("Static instances :: CAPS RBAC", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerStaticInstances)
			f.ValuesSet("nodeManager.internal.capsControllerManagerEnabled", true)
			setBashibleAPIServerTLSValues(f)
			f.HelmRender()
		})

		// spec.privateSSHKey and spec.sudoPasswordEncoded of SSHCredentials are marked
		// x-kubernetes-sensitive-data, so the apiserver returns "<omitted>" to anyone
		// without the sshcredentials/sensitive subresource. CAPS needs the unmasked
		// values to log in over SSH — losing this rule breaks node bootstrap.
		It("grants the CAPS controller access to sshcredentials/sensitive", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			capsClusterRole := f.KubernetesGlobalResource("ClusterRole", "d8:node-manager:caps-controller-manager")
			Expect(capsClusterRole.Exists()).To(BeTrue())

			var sensitiveRule map[string]interface{}
			for _, rule := range capsClusterRole.Field("rules").Array() {
				r := rule.Value().(map[string]interface{})
				resources, ok := r["resources"].([]interface{})
				if !ok {
					continue
				}
				for _, resource := range resources {
					if resource == "sshcredentials/sensitive" {
						sensitiveRule = r
					}
				}
			}

			Expect(sensitiveRule).ToNot(BeNil(), "no rule for sshcredentials/sensitive in d8:node-manager:caps-controller-manager")
			Expect(sensitiveRule["apiGroups"]).To(ConsistOf("deckhouse.io"))
			Expect(sensitiveRule["verbs"]).To(ConsistOf("get", "list", "watch"))
		})
	})

	// The "Setting tags/labels to MachineClass" helm suite was removed: the
	// MachineClass CR is now rendered by node-controller (capi.reconcileCloudMCMs),
	// so provider+nodegroup tag/label merge, azure acceleratedNetworking, and the
	// per-provider render output are covered by render_*_test.go. The MachineClass
	// checksum (checksum/machine-class annotation — the only fleet-roll trigger) is
	// covered byte-for-byte by TestRenderChecksum_MCMProviderParity in the
	// node-controller machineclass package.

	Context("CAPI", func() {
		assertClusterResources := func(f *Config, clusterName string) {
			// Cluster, MachineHealthCheck, DeckhouseControlPlane and the provider
			// InfrastructureCluster are reconciled by node-controller. Helm must not
			// own any of them after the handover.
			cluster := f.KubernetesResource("Cluster", "d8-cloud-instance-manager", clusterName)
			Expect(cluster.Exists()).To(BeFalse())

			healthCheck := f.KubernetesResource("MachineHealthCheck", "d8-cloud-instance-manager", fmt.Sprintf("%s-machine-health-check", clusterName))
			Expect(healthCheck.Exists()).To(BeFalse())

			controlPlane := f.KubernetesResource("DeckhouseControlPlane", "d8-cloud-instance-manager", fmt.Sprintf("%s-control-plane", clusterName))
			Expect(controlPlane.Exists()).To(BeFalse())

			nodeControllerRole := f.KubernetesGlobalResource("ClusterRole", "d8:node-manager:node-controller")
			Expect(nodeControllerRole.Exists()).To(BeTrue())
			var controlPlaneRule map[string]interface{}
			for _, rule := range nodeControllerRole.Field("rules").Array() {
				r := rule.Value().(map[string]interface{})
				resources, ok := r["resources"].([]interface{})
				if !ok {
					continue
				}
				for _, resource := range resources {
					if resource == "deckhousecontrolplanes" {
						controlPlaneRule = r
					}
				}
			}
			Expect(controlPlaneRule).ToNot(BeNil())
			Expect(controlPlaneRule["verbs"]).To(ConsistOf("get", "list", "watch", "create", "update", "patch"))

			capiDeploy := f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "capi-controller-manager")
			Expect(capiDeploy.Exists()).To(BeTrue())
			Expect(capiDeploy.Field("spec.template.spec.containers.0.resources.requests.cpu").String()).To(Equal("10m"))
			Expect(capiDeploy.Field("spec.template.spec.containers.0.resources.requests.memory").String()).To(Equal("50Mi"))
			Expect(capiDeploy.Field("spec.template.spec.containers.0.args").AsStringSlice()).To(ContainElement("-v=1"))

			capiVPA := f.KubernetesResource("VerticalPodAutoscaler", "d8-cloud-instance-manager", "capi-controller-manager")
			Expect(capiVPA.Exists()).To(BeTrue())
			Expect(capiVPA.Field("spec.resourcePolicy.containerPolicies.0.containerName").String()).To(Equal("capi-controller-manager"))
			Expect(capiVPA.Field("spec.resourcePolicy.containerPolicies.0.minAllowed.cpu").String()).To(Equal("10m"))
			Expect(capiVPA.Field("spec.resourcePolicy.containerPolicies.0.minAllowed.memory").String()).To(Equal("50Mi"))
			Expect(capiVPA.Field("spec.resourcePolicy.containerPolicies.0.maxAllowed.cpu").String()).To(Equal("20m"))
			Expect(capiVPA.Field("spec.resourcePolicy.containerPolicies.0.maxAllowed.memory").String()).To(Equal("256Mi"))
			Expect(capiDeploy.Field(rbacProxyListenAddressFieldPath).String()).To(Equal("status.hostIP"))
		}

		Context("Scale from zero annotations", func() {
			const nodeManager = `
internal:
  capiControllerManagerEnabled: true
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
  clusterMasterAddresses: ["10.0.0.1:6443", "10.0.0.2:6443", "10.0.0.3:6443"]
  cloudProvider:
    type: vcd
    machineClassKind: ""
    capiClusterKind: "VCDCluster"
    capiClusterAPIVersion: "infrastructure.cluster.x-k8s.io/v1beta2"
    capiClusterName: "app"
    capiMachineTemplateKind: "VCDMachineTemplate"
    capiMachineTemplateAPIVersion: "infrastructure.cluster.x-k8s.io/v1beta2"
    vcd:
      sshPublicKey: cert-authority,principals="test" ssh-rsa AAAAB...==
      organization: org
      virtualDataCenter: dc
      virtualApplicationName: app
      server: https://localhost:5000
      username: user
      password: pass
      insecure: true
  nodeGroups:
  - name: without-labels-and-taints
    nodeType: CloudEphemeral
  - name: with-labels-only
    nodeType: CloudEphemeral
  - name: with-taints-only
    nodeType: CloudEphemeral
  - name: with-labels-and-taints
    nodeType: CloudEphemeral
  machineControllerManagerEnabled: false
`
			BeforeEach(func() {
				f.ValuesSetFromYaml("global", globalValues)
				f.ValuesSet("global.modulesImages", GetModulesImages())
				f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManager)
				setBashibleAPIServerTLSValues(f)
				f.HelmRender()
			})

			It("Everything must render properly", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				// MachineDeployments are created by the capi-machine-deployment controller, not helm.
				for _, name := range []string{
					"myprefix-without-labels-and-taints-02320933",
					"myprefix-with-labels-only-02320933",
					"myprefix-with-taints-only-02320933",
					"myprefix-with-labels-and-taints-02320933",
				} {
					md := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", name)
					Expect(md.Exists()).To(BeFalse())
				}
			})
		})

		Context("VCD", func() {
			const nodeManagerVCD = `
internal:
  capiControllerManagerEnabled: true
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
  clusterMasterAddresses: ["10.0.0.1:6443", "10.0.0.2:6443", "10.0.0.3:6443"]
  cloudProvider:
    type: vcd
    machineClassKind: ""
    capiClusterKind: "VCDCluster"
    capiClusterAPIVersion: "infrastructure.cluster.x-k8s.io/v1beta2"
    capiClusterName: "app"
    capiMachineTemplateKind: "VCDMachineTemplate"
    capiMachineTemplateAPIVersion: "infrastructure.cluster.x-k8s.io/v1beta2"
    vcd:
      sshPublicKey: cert-authority,principals="test" ssh-rsa AAAAB...==
      organization: org
      virtualDataCenter: dc
      virtualApplicationName: app
      server: https://localhost:5000
      username: user
      password: pass
      insecure: true
  nodeGroups:
  - name: worker
    nodeType: CloudEphemeral
  - name: worker-big
    nodeType: CloudEphemeral
  machineControllerManagerEnabled: false
`
			BeforeEach(func() {
				f.ValuesSetFromYaml("global", globalValues)
				f.ValuesSet("global.modulesImages", GetModulesImages())
				f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerVCD)
				setBashibleAPIServerTLSValues(f)
				f.HelmRender()
			})

			It("Everything must render properly", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				assertVCDResourcesNotRendered := func(f *Config) {
					secret := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "capi-user-credentials")
					Expect(secret.Exists()).To(BeFalse())

					vcdCluster := f.KubernetesResource("VCDCluster", "d8-cloud-instance-manager", "app")
					Expect(vcdCluster.Exists()).To(BeFalse())
				}

				type mdParams struct {
					name         string
					templateName string
				}

				// The MachineDeployment and the infrastructure VCDMachineTemplate are created
				// by node-controller (capi.reconcileCloudMDsRendered) from the cloud-provider
				// CAPI template secret, and the per-zone bootstrap Secret by its bootstrap-secrets
				// controller. Helm renders none of the three.
				assertMachineDeploymentAndItsDeps := func(f *Config, d mdParams) {
					md := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", d.name)
					Expect(md.Exists()).To(BeFalse())

					secret := f.KubernetesResource("Secret", "d8-cloud-instance-manager", strings.TrimPrefix(d.name, "myprefix-"))
					Expect(secret.Exists()).To(BeFalse())

					vcdTemplate := f.KubernetesResource("VCDMachineTemplate", "d8-cloud-instance-manager", d.templateName)
					Expect(vcdTemplate.Exists()).To(BeFalse())
				}
				//
				registrySecret := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "deckhouse-registry")
				Expect(registrySecret.Exists()).To(BeTrue())

				assertClusterResources(f, "app")

				assertVCDResourcesNotRendered(f)

				// zonea
				assertMachineDeploymentAndItsDeps(f, mdParams{
					name:         "myprefix-worker-02320933",
					templateName: "worker-6656f66e",
				})

				// zoneb
				assertMachineDeploymentAndItsDeps(f, mdParams{
					name:         "myprefix-worker-6bdb5b0d",
					templateName: "worker-d30762c9",
				})

				vcdTemplateWithCatalog := f.KubernetesResource("VCDMachineTemplate", "d8-cloud-instance-manager", "worker-big-c10b569f")
				Expect(vcdTemplateWithCatalog.Exists()).To(BeFalse())
			})
		})

		Context("DVP", func() {
			const nodeManagerDVP = `
internal:
  capiControllerManagerEnabled: true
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
  clusterMasterAddresses: ["10.0.0.1:6443", "10.0.0.2:6443", "10.0.0.3:6443"]
  cloudProvider:
    type: dvp
    machineClassKind: ""
    capiClusterKind: "DeckhouseCluster"
    capiClusterAPIVersion: "infrastructure.cluster.x-k8s.io/v1alpha1"
    capiClusterName: "dvp"
    capiMachineTemplateKind: "DeckhouseMachineTemplate"
    capiMachineTemplateAPIVersion: "infrastructure.cluster.x-k8s.io/v1alpha1"
    dvp:
      additionalVMLabels:
        network-access: bastion
  nodeGroups:
    - name: worker
      nodeType: CloudEphemeral
`
			BeforeEach(func() {
				f.ValuesSetFromYaml("global", globalValues)
				f.ValuesSet("global.modulesImages", GetModulesImages())
				f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerDVP)
				f.ValuesSet("nodeManager.internal.deployAutoscaler", true)
				setBashibleAPIServerTLSValues(f)
				f.HelmRender()
			})
			It("Everything must render properly", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				type mdParams struct {
					name         string
					templateName string
				}

				// The MachineDeployment and the infrastructure DeckhouseMachineTemplate are
				// created by node-controller (capi.reconcileCloudMDsRendered) from the
				// cloud-provider CAPI template secret, and the per-zone bootstrap Secret by its
				// bootstrap-secrets controller. Helm renders none of the three.
				assertMachineDeploymentAndItsDeps := func(f *Config, d mdParams) {
					md := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", d.name)
					Expect(md.Exists()).To(BeFalse())

					secret := f.KubernetesResource("Secret", "d8-cloud-instance-manager", strings.TrimPrefix(d.name, "myprefix-"))
					Expect(secret.Exists()).To(BeFalse())

					dvpTemplate := f.KubernetesResource("DeckhouseMachineTemplate", "d8-cloud-instance-manager", d.templateName)
					Expect(dvpTemplate.Exists()).To(BeFalse())
				}

				registrySecret := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "deckhouse-registry")
				Expect(registrySecret.Exists()).To(BeTrue())

				assertClusterResources(f, "dvp")

				assertMachineDeploymentAndItsDeps(f, mdParams{
					name:         "myprefix-worker-8ced91ee",
					templateName: "worker-a6381073",
				})

				// DVP runs on CAPI: the clusterapi provider discovers the MachineDeployments itself.
				clusterAutoscalerDeploy := f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "cluster-autoscaler")
				Expect(clusterAutoscalerDeploy.Exists()).To(BeTrue())
				args := clusterAutoscalerDeploy.Field("spec.template.spec.containers.0.args").AsStringSlice()
				Expect(args).To(ContainElements("--cloud-provider=clusterapi", capiAutoDiscoveryArg))
				Expect(args).NotTo(ContainElement(HavePrefix("--nodes")))
				Expect(f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "cluster-autoscaler-mcm").Exists()).To(BeFalse())
			})
		})

		Context("Baremetal", func() {
			const nodeManagerBaremetal = `
internal:
  capiControllerManagerEnabled: true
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
  deployAutoscaler: true
  clusterMasterAddresses: ["10.0.0.1:6443", "10.0.0.2:6443", "10.0.0.3:6443"]
  cloudProvider:
    type: baremetal
    machineClassKind: ""
    capiClusterKind: "Metal3Cluster"
    capiClusterAPIVersion: "infrastructure.cluster.x-k8s.io/v1beta1"
    capiClusterName: "baremetal"
    capiMachineTemplateKind: "Metal3MachineTemplate"
    capiMachineTemplateAPIVersion: "infrastructure.cluster.x-k8s.io/v1beta1"
    baremetal: {}
  nodeGroups:
    - name: worker
      engine: CAPI
      nodeType: CloudEphemeral
  machineControllerManagerEnabled: false
`
			BeforeEach(func() {
				f.ValuesSetFromYaml("global", globalValues)
				f.ValuesSet("global.modulesImages", GetModulesImages())
				f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerBaremetal)
				setBashibleAPIServerTLSValues(f)
				f.HelmRender()
			})

			It("must configure Metal3 CAPI resources", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				assertClusterResources(f, "baremetal")

				metal3Cluster := f.KubernetesResource("Metal3Cluster", "d8-cloud-instance-manager", "baremetal")
				Expect(metal3Cluster.Exists()).To(BeFalse())

				template := f.KubernetesResource("Metal3MachineTemplate", "d8-cloud-instance-manager", "worker-50710a9d")
				Expect(template.Exists()).To(BeFalse())

				dataTemplate := f.KubernetesResource("Metal3DataTemplate", "d8-cloud-instance-manager", "baremetal-metadata-v1")
				Expect(dataTemplate.Exists()).To(BeFalse())

				nodeControllerRole := f.KubernetesGlobalResource("ClusterRole", "d8:node-manager:node-controller")
				Expect(nodeControllerRole.Field("rules").String()).To(ContainSubstring("metal3machinetemplates"))
				Expect(nodeControllerRole.Field("rules").String()).To(ContainSubstring("baremetalinstanceclasses"))

				capiControllerRole := f.KubernetesGlobalResource("ClusterRole", "d8:node-manager:capi-controller-manager:manager-role")
				Expect(capiControllerRole.Field("rules").String()).To(ContainSubstring("metal3clusters"))
				Expect(capiControllerRole.Field("rules").String()).NotTo(ContainSubstring("metal3dataclaims"))
				Expect(capiControllerRole.Field("rules").String()).NotTo(ContainSubstring("metal3datas"))
				Expect(capiControllerRole.Field("rules").String()).NotTo(ContainSubstring("metal3datatemplates"))
				Expect(capiControllerRole.Field("rules").String()).To(ContainSubstring("metal3machines"))
				Expect(capiControllerRole.Field("rules").String()).To(ContainSubstring("metal3machinetemplates"))

				clusterAutoscalerRole := f.KubernetesGlobalResource("ClusterRole", "d8:node-manager:cluster-autoscaler")
				Expect(clusterAutoscalerRole.Field("rules").String()).To(ContainSubstring("metal3machinetemplates"))
			})
		})
	})
})

// setMCMAutoscalerValues sets what hooks/scheduling/cluster_autoscaler.go writes for a scalable MCM
// NodeGroup whose status lists the given MachineDeployments.
func setMCMAutoscalerValues(f *Config, mdNames ...string) {
	nodes := make([]string, 0, len(mdNames))
	for _, name := range mdNames {
		nodes = append(nodes, "--nodes=2:5:d8-cloud-instance-manager."+name)
	}
	f.ValuesSet("nodeManager.internal.deployAutoscalerMCM", true)
	f.ValuesSet("nodeManager.internal.autoscalerMCMNodes", nodes)
}

// capiAutoDiscoveryArg is how the clusterapi cluster-autoscaler finds its node groups instead of --nodes.
const capiAutoDiscoveryArg = "--node-group-auto-discovery=clusterapi:namespace=d8-cloud-instance-manager"

// verifyClusterAutoscalerDeploymentArgs checks the --nodes args of an mcm cluster-autoscaler
// against the expected MachineDeployment names. The MachineDeployments themselves are
// rendered by node-controller (capi.reconcileCloudMCMs), not helm, so the expected
// names are passed as literals rather than read from rendered MD objects.
func verifyClusterAutoscalerDeploymentArgs(deployment object_store.KubeObject, mdNames ...string) error {
	args := deployment.Field("spec.template.spec.containers.0.args").AsStringSlice()

	nodesArgs := make([]string, 0)
	for _, arg := range args {
		if !strings.HasPrefix(arg, "--nodes") {
			continue
		}

		nodesArgs = append(nodesArgs, strings.Split(arg, ".")[1])
	}

	expected := make([]string, len(mdNames))
	copy(expected, mdNames)

	sort.Strings(nodesArgs)
	sort.Strings(expected)
	equal := cmp.Equal(nodesArgs, expected)
	if !equal {
		return fmt.Errorf("cluster-autoscaler args %+v are not equal to a list of MachineDeployment names %+v", nodesArgs, expected)
	}

	return nil
}
