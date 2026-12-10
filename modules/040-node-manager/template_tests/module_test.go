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
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	. "github.com/deckhouse/deckhouse/testing/helm"
	"github.com/deckhouse/deckhouse/testing/library/object_store"
)

func Test(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "")
}

const globalValues = `
enabledModules: ["vertical-pod-autoscaler"]
modules:
  placement: {}
discovery:
  d8SpecificNodeCountByRole:
    master: 3
  clusterUUID: f49dd1c3-a63a-4565-a06c-625e35587eab
  kubernetesVersion: 1.32.8
clusterConfiguration:
  apiVersion: deckhouse.io/v1
  cloud:
    prefix: sandbox
    provider: vSphere
  clusterDomain: cluster.local
  clusterType: Cloud
  defaultCRI: Containerd
  kind: ClusterConfiguration
  kubernetesVersion: "1.32"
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
  allowedBundles:
    - "ubuntu-lts"
    - "centos"
    - "debian"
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
    "50":
    - .*xxx-staging-[0-9a-zA-Z]+$
    "70":
    - .*xxx-staging-spot-m5a-2xlarge-[0-9a-zA-Z]+$
    "90":
    - .*xxx-staging-spot-[0-9a-zA-Z]+$
    - .*xxx-staging-spot-m5a.8xlarge-[0-9a-zA-Z]+$
    - .*xxx-staging-spot-c5.16xlarge-[0-9a-zA-Z]+$
  machineDeployments: {}
  instancePrefix: myprefix
  clusterMasterAddresses: ["10.0.0.1:6443", "10.0.0.2:6443", "10.0.0.3:6443"]
  kubernetesCA: myclusterca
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
    instanceClass:
      ami: myami
      diskSizeGb: 50
      diskType: gp2
      iops: 42
      instanceType: t2.medium
    nodeType: CloudEphemeral
    kubernetesVersion: "1.32"
    cri:
      type: "Containerd"
    cloudInstances:
      classReference:
        kind: AWSInstanceClass
        name: worker
      maxPerZone: 5
      minPerZone: 2
      zones:
      - zonea
      - zoneb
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
  machineDeployments: {}
  instancePrefix: myprefix
  clusterMasterAddresses: ["10.0.0.1:6443", "10.0.0.2:6443", "10.0.0.3:6443"]
  kubernetesCA: myclusterca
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
    instanceClass:
      flavorName: m1.large
      imageName: ubuntu-18-04-cloud-amd64
      machineType: mymachinetype
      preemptible: true #optional
      diskType: superdisk #optional
      diskSizeGb: 42 #optional
    nodeType: CloudEphemeral
    kubernetesVersion: "1.32"
    cri:
      type: "Containerd"
    cloudInstances:
      classReference:
        kind: AzureInstanceClass
        name: worker
      maxPerZone: 5
      minPerZone: 2
      zones:
      - zonea
      - zoneb
  - name: aaa
    instanceClass:
      acceleratedNetworking: false
      machineSize: test
      urn: test
    nodeType: CloudEphemeral
    cloudInstances:
      classReference:
        kind: AzureInstanceClass
        name: aaa
      maxPerZone: 1
      minPerZone: 1
      zones:
      - zonea
  - name: bbb
    instanceClass:
      acceleratedNetworking: true
      machineSize: bbb
      urn: zzz
    nodeType: CloudEphemeral
    cloudInstances:
      classReference:
        kind: AzureInstanceClass
        name: bbb
      maxPerZone: 1
      minPerZone: 1
      zones:
      - zonea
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
  machineDeployments: {}
  instancePrefix: myprefix
  clusterMasterAddresses: ["10.0.0.1:6443", "10.0.0.2:6443", "10.0.0.3:6443"]
  kubernetesCA: myclusterca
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
    instanceClass: # maximum filled
      flavorName: m1.large
      imageName: ubuntu-18-04-cloud-amd64
      machineType: mymachinetype
      preemptible: true #optional
      diskType: superdisk #optional
      diskSizeGb: 42 #optional
    nodeType: CloudEphemeral
    kubernetesVersion: "1.32"
    cri:
      type: "Containerd"
    cloudInstances:
      classReference:
        kind: GCPInstanceClass
        name: worker
      maxPerZone: 5
      minPerZone: 2
      zones:
      - zonea
      - zoneb
  machineControllerManagerEnabled: true
`

const faultyNodeManagerOpenstack = `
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
  machineDeployments: {}
  instancePrefix: myprefix
  clusterMasterAddresses: ["10.0.0.1:6443", "10.0.0.2:6443", "10.0.0.3:6443"]
  clusterMasterEndpoints:
  - address: 10.0.0.1
    kubeApiPort: 6443
    rppServerPort: 4219
    rppBootstrapServerPort: 4282
  - address: 10.0.0.2
    kubeApiPort: 6443
    rppServerPort: 4219
    rppBootstrapServerPort: 4282
  - address: 10.0.0.3
    kubeApiPort: 6443
    rppServerPort: 4219
    rppBootstrapServerPort: 4282
  kubernetesCA: myclusterca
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
      internalSubnet: "10.0.0.1/24"
      internalNetworkNames: [mynetwork, mynetwork2]
      externalNetworkNames: [shared]
  nodeGroups:
  - name: worker
    instanceClass:
      flavorName: m1.large
    nodeType: CloudEphemeral
    kubernetesVersion: "1.32"
    cri:
      type: "Containerd"
    cloudInstances:
      classReference:
        kind: OpenStackInstanceClass
        name: worker
      maxPerZone: 5
      minPerZone: 2
      zones:
      - zonea
      - zoneb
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
  machineDeployments: {}
  instancePrefix: myprefix
  clusterMasterAddresses: ["10.0.0.1:6443", "10.0.0.2:6443", "10.0.0.3:6443"]
  kubernetesCA: myclusterca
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
    instanceClass:
      flavorName: m1.large
      imageName: ubuntu-18-04-cloud-amd64
      mainNetwork: shared
      additionalNetworks:
      - mynetwork
      - mynetwork2
    nodeType: CloudEphemeral
    kubernetesVersion: "1.32"
    cri:
      type: "Containerd"
    cloudInstances:
      classReference:
        kind: OpenStackInstanceClass
        name: worker
      maxPerZone: 5
      minPerZone: 2
      zones:
      - zonea
      - zoneb
  - name: simple
    instanceClass:
      flavorName: m1.xlarge
      additionalSecurityGroups:
      - ic-groupa
      - ic-groupb
      additionalTags:
        aaa: bbb
        ccc: ddd
    nodeType: CloudEphemeral
    kubernetesVersion: "1.32"
    cri:
      type: "Containerd"
    cloudInstances:
      classReference:
        kind: OpenStackInstanceClass
        name: simple
      maxPerZone: 1
      minPerZone: 1
      zones:
      - zonea
  machineControllerManagerEnabled: true
`

var (
	nodeManagerOpenstackRootDisk      = strings.Replace(nodeManagerOpenstack, "      flavorName: m1.large\n", "      flavorName: m1.large\n      rootDiskSize: 50\n", 1)
	nodeManagerOpenstackRootDiskOneAZ = strings.Replace(nodeManagerOpenstackRootDisk, "      zones:\n      - zonea\n      - zoneb\n", "      zones:\n      - zonea\n", 1)
)

const openstackTestClusterUUID = "f49dd1c3-a63a-4565-a06c-625e35587eab"

func openstackPublishedChecksum(f *Config, ng string) string {
	checksums := f.KubernetesResource("ConfigMap", "d8-cloud-instance-manager", "d8-node-manager-capi-instance-class-checksum")
	return checksums.Field("data." + ng).String()
}

func openstackTemplateName(ng, zone, checksum string) string {
	sum := sha256.Sum256([]byte(openstackTestClusterUUID + zone + checksum))
	return ng + "-" + hex.EncodeToString(sum[:])[:8]
}

func openstackMachineTemplate(f *Config, ng, zone string) (string, object_store.KubeObject) {
	name := openstackTemplateName(ng, zone, openstackPublishedChecksum(f, ng))
	return name, f.KubernetesResource("OpenStackMachineTemplate", "d8-cloud-instance-manager", name)
}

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
  machineDeployments: {}
  instancePrefix: myprefix
  clusterMasterAddresses: ["10.0.0.1:6443", "10.0.0.2:6443", "10.0.0.3:6443"]
  kubernetesCA: myclusterca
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
    instanceClass:
      flavorName: m1.large
      imageName: ubuntu-18-04-cloud-amd64
      numCPUs: 3
      memory: 3
      rootDiskSize: 42
      template: dev/test
      mainNetwork: mymainnetwork
      additionalNetworks: [aaa, bbb]
      datastore: lun-111
      runtimeOptions: # optional
        nestedHardwareVirtualization: true
        memoryReservation: 42
    nodeType: CloudEphemeral
    kubernetesVersion: "1.32"
    cri:
      type: "Containerd"
    cloudInstances:
      classReference:
        kind: VsphereInstanceClass
        name: worker
      maxPerZone: 5
      minPerZone: 2
      zones:
      - zonea
      - zoneb
  - name: worker-with-disabled-nested-virt
    instanceClass:
      flavorName: m1.large
      imageName: ubuntu-18-04-cloud-amd64
      numCPUs: 3
      memory: 3
      rootDiskSize: 42
      template: dev/test
      mainNetwork: mymainnetwork
      additionalNetworks: [aaa, bbb]
      datastore: lun-111
      runtimeOptions: # optional
        nestedHardwareVirtualization: false
        memoryReservation: 42
    nodeType: CloudEphemeral
    kubernetesVersion: "1.32"
    cri:
      type: "Containerd"
    cloudInstances:
      classReference:
        kind: VsphereInstanceClass
        name: worker
      maxPerZone: 5
      minPerZone: 2
      zones:
      - zonea
      - zoneb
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
  machineDeployments: {}
  instancePrefix: myprefix
  clusterMasterAddresses: ["10.0.0.1:6443", "10.0.0.2:6443", "10.0.0.3:6443"]
  kubernetesCA: myclusterca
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
    instanceClass:
      flavorName: m1.large
      imageName: ubuntu-18-04-cloud-amd64
      platformID: myplaid
      cores: 42
      coreFraction: 50 #optional
      memory: 42
      gpus: 2
      imageID: myimageid
      preemptible: true #optional
      diskType: ssd #optional
      diskSizeGB: 42 #optional
      assignPublicIPAddress: true #optional
      mainSubnet: mymainsubnet
      additionalSubnets: [aaa, bbb]
      additionalLabels: # optional
        my: label
    nodeType: CloudEphemeral
    kubernetesVersion: "1.32"
    cri:
      type: "Containerd"
    cloudInstances:
      classReference:
        kind: YandexInstanceClass
        name: worker
      maxPerZone: 5
      minPerZone: 2
      zones:
      - zonea
      - zoneb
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
  machineDeployments: {}
  instancePrefix: myprefix
  clusterMasterAddresses: ["10.0.0.1:6443", "10.0.0.2:6443", "10.0.0.3:6443"]
  kubernetesCA: myclusterca
  bootstrapTokens:
    worker: myworker
  nodeGroups:
  - name: worker
    nodeType: Static
    kubernetesVersion: "1.32"
    cri:
      type: "Containerd"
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
  machineDeployments: {}
  instancePrefix: myprefix
  clusterMasterAddresses: ["10.0.0.1:6443", "10.0.0.2:6443", "10.0.0.3:6443"]
  kubernetesCA: myclusterca
  bootstrapTokens:
    worker: myworker
  nodeGroups:
  - name: worker
    nodeType: Static
    staticInstances:
      labelSelector:
        matchLabels:
          node-group: worker
    kubernetesVersion: "1.23"
    cri:
      type: "Containerd"
`
	nodeManagerStaticInstancesStaticMachineTemplate = `
apiVersion: infrastructure.cluster.x-k8s.io/v1alpha1
kind: StaticMachineTemplate
metadata:
  namespace: d8-cloud-instance-manager
  name: worker
  labels:
    heritage: deckhouse
    module: node-manager
    node-group: worker
spec:
  template:
    metadata:
      labels:
        heritage: deckhouse
        module: node-manager
        node-group: worker
    spec:
      labelSelector:
        matchLabels:
          node-group: worker
`

	nodeManagerYandexCAPI = `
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
  machineDeployments: {}
  instancePrefix: myprefix
  clusterMasterAddresses: ["10.0.0.1:6443", "10.0.0.2:6443", "10.0.0.3:6443"]
  kubernetesCA: myclusterca
  cloudProvider:
    type: yandex
    machineClassKind: YandexMachineClass
    capiClusterKind: YandexCluster
    capiClusterAPIVersion: infrastructure.cluster.x-k8s.io/v1alpha1
    capiClusterName: yandex
    capiMachineTemplateKind: YandexMachineTemplate
    capiMachineTemplateAPIVersion: infrastructure.cluster.x-k8s.io/v1alpha1
    yandex:
      sshKey: ssh-rsa AAAA
      nodeNetworkCIDR: 10.0.0.0/24
      shouldAssignPublicIPAddress: false
      zoneToSubnetIdMap:
        zonea: subnet-a
      labels:
        team: infra
      instanceClassDefaults:
        imageID: fd8defaultimage
  nodeGroups:
  - name: nopreempt
    instanceClass:
      platformID: standard-v3
      cores: 2
      memory: 4096
      diskType: network-ssd
      imageID: fd8imageid
    nodeType: CloudEphemeral
    kubernetesVersion: "1.32"
    cri:
      type: "Containerd"
    cloudInstances:
      classReference:
        kind: YandexInstanceClass
        name: nopreempt
      maxPerZone: 1
      minPerZone: 1
      zones:
      - zonea
  - name: preemptfalse
    instanceClass:
      platformID: standard-v3
      cores: 2
      memory: 4096
      diskType: network-ssd
      imageID: fd8imageid
      preemptible: false
    nodeType: CloudEphemeral
    kubernetesVersion: "1.32"
    cri:
      type: "Containerd"
    cloudInstances:
      classReference:
        kind: YandexInstanceClass
        name: preemptfalse
      maxPerZone: 1
      minPerZone: 1
      zones:
      - zonea
  - name: preempttrue
    instanceClass:
      platformID: standard-v3
      cores: 2
      memory: 4096
      diskType: network-ssd
      imageID: fd8imageid
      preemptible: true
    nodeType: CloudEphemeral
    kubernetesVersion: "1.32"
    cri:
      type: "Containerd"
    cloudInstances:
      classReference:
        kind: YandexInstanceClass
        name: preempttrue
      maxPerZone: 1
      minPerZone: 1
      zones:
      - zonea
  machineControllerManagerEnabled: true
`
)

const (
	openstackCIMPath    = "/deckhouse/ee/modules/030-cloud-provider-openstack/cloud-instance-manager"
	openstackCIMSymlink = "/deckhouse/modules/040-node-manager/cloud-providers/openstack"
	vsphereCIMPath      = "/deckhouse/ee/se-plus/modules/030-cloud-provider-vsphere/cloud-instance-manager"
	vsphereCIMSymlink   = "/deckhouse/modules/040-node-manager/cloud-providers/vsphere"
	vcdCAPIPath         = "/deckhouse/ee/modules/030-cloud-provider-vcd/capi"
	vcdCAPISymlink      = "/deckhouse/modules/040-node-manager/capi/vcd"
	yandexCAPIPath      = "/deckhouse/modules/030-cloud-provider-yandex/capi"
	yandexCAPISymlink   = "/deckhouse/modules/040-node-manager/capi/yandex"
)

var nodeManagerAWSSpot = strings.Replace(nodeManagerAWS, "      instanceType: t2.medium\n", "      instanceType: t2.medium\n      spot: true\n", 1)

var _ = Describe("Module :: node-manager :: helm template ::", func() {
	f := SetupHelmConfig(``)
	yandexCAPISymlinkCreated := false

	BeforeSuite(func() {
		err := os.Symlink(openstackCIMPath, openstackCIMSymlink)
		Expect(err).ShouldNot(HaveOccurred())
		err = os.Symlink(vsphereCIMPath, vsphereCIMSymlink)
		Expect(err).ShouldNot(HaveOccurred())
		err = os.Symlink(vcdCAPIPath, vcdCAPISymlink)
		Expect(err).ShouldNot(HaveOccurred())
		// capi/yandex is linked by CI prebuild, not committed; only remove what this suite created.
		if _, statErr := os.Lstat(yandexCAPISymlink); os.IsNotExist(statErr) {
			Expect(os.Symlink(yandexCAPIPath, yandexCAPISymlink)).To(Succeed())
			yandexCAPISymlinkCreated = true
		}
	})

	AfterSuite(func() {
		err := os.Remove(openstackCIMSymlink)
		Expect(err).ShouldNot(HaveOccurred())
		err = os.Remove(vsphereCIMSymlink)
		Expect(err).ShouldNot(HaveOccurred())
		err = os.Remove(vcdCAPISymlink)
		Expect(err).ShouldNot(HaveOccurred())
		if yandexCAPISymlinkCreated {
			Expect(os.Remove(yandexCAPISymlink)).To(Succeed())
		}
	})

	BeforeEach(func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
	})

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

			Context("cluster auto-scaler enabled", func() {
				BeforeEach(func() {
					// autoscaler enabled if have none empty cloud node group
					f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerAWS)
					setBashibleAPIServerTLSValues(f)
					f.HelmRender()
				})

				It("PrometheusRule Exists", func() {
					Expect(f.RenderError).ShouldNot(HaveOccurred())

					rule := f.KubernetesResource("PrometheusRule", "d8-cloud-instance-manager", "node-manager-cluster-autoscaler")
					Expect(rule.Exists()).Should(BeTrue())
					cm := f.KubernetesResource("ConfigMap", "d8-cloud-instance-manager", "cluster-autoscaler-priority-expander")
					Expect(cm.Field("data.priorities").String()).To(MatchYAML(`
50:
  - .*xxx-staging-[0-9a-zA-Z]+$
70:
  - .*xxx-staging-spot-m5a-2xlarge-[0-9a-zA-Z]+$
90:
  - .*xxx-staging-spot-[0-9a-zA-Z]+$
  - .*xxx-staging-spot-m5a.8xlarge-[0-9a-zA-Z]+$
  - .*xxx-staging-spot-c5.16xlarge-[0-9a-zA-Z]+$
`))

				})
			})

			Context("cluster auto-scaler split mode with MCM only", func() {
				BeforeEach(func() {
					f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerAWS)
					f.ValuesSetFromYaml("nodeManager.internal.deployAutoscalerMCM", "true")
					f.ValuesSetFromYaml("nodeManager.internal.autoscalerMCMNodes", `["--nodes=0:2:d8-cloud-instance-manager.myprefix-worker-02320933"]`)
					f.ValuesSetFromYaml("nodeManager.internal.deployAutoscaler", "false")
					f.ValuesSetFromYaml("nodeManager.internal.autoscalerNodes", `[]`)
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

			Context("cluster auto-scaler split mode with MCM and CAPI", func() {
				BeforeEach(func() {
					f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerAWS)
					f.ValuesSetFromYaml("nodeManager.internal.deployAutoscaler", "true")
					f.ValuesSetFromYaml("nodeManager.internal.autoscalerNodes", `["--nodes=0:2:d8-cloud-instance-manager.myprefix-worker-02320933"]`)
					f.ValuesSetFromYaml("nodeManager.internal.deployAutoscalerMCM", "true")
					f.ValuesSetFromYaml("nodeManager.internal.autoscalerMCMNodes", `["--nodes=0:2:d8-cloud-instance-manager.myprefix-worker-6bdb5b0d"]`)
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

	Context("MCM autoscaler without node group arguments", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerAWS)
			setBashibleAPIServerTLSValues(f)
		})

		expectNoMCM := func() {
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(f.KubernetesResource("Deployment", nodeManagerNamespace, "cluster-autoscaler-mcm").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Deployment", nodeManagerNamespace, "cluster-autoscaler").Exists()).To(BeFalse())
		}

		It("skips legacy MCM while cloud provider discovery is pending for a CAPI group", func() {
			f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerValues)
			setBashibleAPIServerTLSValues(f)
			f.ValuesSetFromYaml("nodeManager.internal.nodeGroups", `[{"name":"worker","nodeType":"CloudEphemeral","engine":"CAPI","cloudInstances":{"minPerZone":1,"maxPerZone":3,"zones":["zonea"]}}]`)
			expectNoMCM()
		})

		It("skips legacy MCM when the scalable group has no zones", func() {
			f.ValuesSet("nodeManager.internal.nodeGroups.0.cloudInstances.zones", []string{})
			expectNoMCM()
		})

		It("skips split MCM when the hook enabled it with an empty list", func() {
			f.ValuesSet("nodeManager.internal.deployAutoscalerMCM", true)
			f.ValuesSet("nodeManager.internal.autoscalerMCMNodes", []string{})
			expectNoMCM()
		})

		It("keeps CAPI running when the MCM node list is missing", func() {
			f.ValuesSet("nodeManager.internal.deployAutoscalerMCM", true)
			f.ValuesSet("nodeManager.internal.deployAutoscaler", true)
			f.ValuesSet("nodeManager.internal.autoscalerNodes", []string{"--nodes=1:3:d8-cloud-instance-manager.capi-worker"})
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(f.KubernetesResource("Deployment", nodeManagerNamespace, "cluster-autoscaler-mcm").Exists()).To(BeFalse())
			capi := f.KubernetesResource("Deployment", nodeManagerNamespace, "cluster-autoscaler")
			Expect(capi.Field("spec.template.spec.containers.0.args").AsStringSlice()).To(ContainElement("--cloud-provider=clusterapi"))
		})
	})

	Context("AWS", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerAWS)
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

			machineClassA := f.KubernetesResource("AWSMachineClass", "d8-cloud-instance-manager", "worker-02320933")
			machineClassSecretA := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "worker-02320933")
			machineDeploymentA := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-02320933")
			machineClassB := f.KubernetesResource("AWSMachineClass", "d8-cloud-instance-manager", "worker-6bdb5b0d")
			machineClassSecretB := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "worker-6bdb5b0d")
			machineDeploymentB := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-6bdb5b0d")

			Expect(verifyClusterAutoscalerDeploymentArgs(clusterAutoscalerDeploy, machineDeploymentA, machineDeploymentB)).To(Succeed())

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

			Expect(mcmDeploy.Exists()).To(BeTrue())
			Expect(mcmServiceAccount.Exists()).To(BeTrue())
			Expect(mcmRole.Exists()).To(BeTrue())
			Expect(mcmRoleBinding.Exists()).To(BeTrue())
			Expect(mcmClusterRole.Exists()).To(BeTrue())
			Expect(mcmClusterRoleBinding.Exists()).To(BeTrue())

			Expect(clusterAutoscalerDeploy.Exists()).To(BeTrue())
			Expect(clusterAutoscalerServiceAccount.Exists()).To(BeTrue())
			Expect(clusterAutoscalerRole.Exists()).To(BeTrue())
			Expect(clusterAutoscalerRoleBinding.Exists()).To(BeTrue())
			Expect(clusterAutoscalerClusterRole.Exists()).To(BeTrue())
			Expect(clusterAutoscalerClusterRoleBinding.Exists()).To(BeTrue())

			Expect(machineClassA.Exists()).To(BeTrue())
			Expect(machineClassSecretA.Exists()).To(BeTrue())
			Expect(machineDeploymentA.Exists()).To(BeTrue())

			Expect(machineClassB.Exists()).To(BeTrue())
			Expect(machineClassSecretB.Exists()).To(BeTrue())
			Expect(machineDeploymentB.Exists()).To(BeTrue())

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

		It("sets creation timeout for spot node groups", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			machineDeploymentA := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-02320933")
			machineDeploymentB := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-6bdb5b0d")

			Expect(machineDeploymentA.Exists()).To(BeTrue())
			Expect(machineDeploymentA.Field("spec.template.spec.creationTimeout").String()).To(Equal("5m"))

			Expect(machineDeploymentB.Exists()).To(BeTrue())
			Expect(machineDeploymentB.Field("spec.template.spec.creationTimeout").String()).To(Equal("5m"))
		})
	})

	Context("GCP", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerGCP)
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

			machineClassA := f.KubernetesResource("GCPMachineClass", "d8-cloud-instance-manager", "worker-02320933")
			machineClassSecretA := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "worker-02320933")
			machineDeploymentA := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-02320933")
			machineClassB := f.KubernetesResource("GCPMachineClass", "d8-cloud-instance-manager", "worker-6bdb5b0d")
			machineClassSecretB := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "worker-6bdb5b0d")
			machineDeploymentB := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-6bdb5b0d")

			Expect(verifyClusterAutoscalerDeploymentArgs(clusterAutoscalerDeploy, machineDeploymentA, machineDeploymentB)).To(Succeed())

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

			Expect(mcmDeploy.Exists()).To(BeTrue())
			Expect(mcmServiceAccount.Exists()).To(BeTrue())
			Expect(mcmRole.Exists()).To(BeTrue())
			Expect(mcmRoleBinding.Exists()).To(BeTrue())
			Expect(mcmClusterRole.Exists()).To(BeTrue())
			Expect(mcmClusterRoleBinding.Exists()).To(BeTrue())

			Expect(clusterAutoscalerDeploy.Exists()).To(BeTrue())
			Expect(clusterAutoscalerServiceAccount.Exists()).To(BeTrue())
			Expect(clusterAutoscalerRole.Exists()).To(BeTrue())
			Expect(clusterAutoscalerRoleBinding.Exists()).To(BeTrue())
			Expect(clusterAutoscalerClusterRole.Exists()).To(BeTrue())
			Expect(clusterAutoscalerClusterRoleBinding.Exists()).To(BeTrue())

			Expect(machineClassA.Exists()).To(BeTrue())
			Expect(machineClassSecretA.Exists()).To(BeTrue())
			Expect(machineDeploymentA.Exists()).To(BeTrue())

			Expect(machineClassB.Exists()).To(BeTrue())
			Expect(machineClassSecretB.Exists()).To(BeTrue())
			Expect(machineDeploymentB.Exists()).To(BeTrue())

			Expect(bashibleSecrets["bashible-bashbooster"].Exists()).To(BeTrue())

			Expect(roles["bashible"].Exists()).To(BeTrue())
			Expect(roles["bashible-mcm-bootstrapped-nodes"].Exists()).To(BeTrue())

			Expect(roleBindings["bashible"].Exists()).To(BeTrue())
			Expect(roleBindings["bashible-mcm-bootstrapped-nodes"].Exists()).To(BeTrue())

			assertBashibleAPIServerTLS(f)
		})
	})

	Context("OpenStack CAPI optional networks", func() {
		networks := []struct {
			name    string
			present bool
			value   interface{}
			want    string
		}{
			{name: "omitted"},
			{name: "null", present: true},
			{name: "empty", present: true, value: []string{}},
			{name: "configured", present: true, value: []string{"123", "other-network"}, want: "123"},
		}
		floatingIPs := []struct {
			name    string
			present bool
			value   bool
		}{
			{name: "default", value: true},
			{name: "enabled", present: true, value: true},
			{name: "disabled", present: true},
		}
		for _, internal := range networks {
			for _, external := range networks {
				for _, floatingIP := range floatingIPs {
					internal, external, floatingIP := internal, external, floatingIP
					It(fmt.Sprintf("renders internal=%s external=%s floatingIP=%s", internal.name, external.name, floatingIP.name), func() {
						f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerOpenstack)
						f.ValuesSet("nodeManager.internal.nodeGroups", []interface{}{})
						f.ValuesSet("nodeManager.internal.capiControllerManagerEnabled", true)
						f.ValuesSet("nodeManager.internal.cloudProvider.capiClusterKind", "OpenStackCluster")
						f.ValuesSet("nodeManager.internal.cloudProvider.capiClusterAPIVersion", "infrastructure.cluster.x-k8s.io/v1beta1")
						f.ValuesSet("nodeManager.internal.cloudProvider.capiClusterName", "openstack")
						provider := map[string]interface{}{
							"podNetworkMode": "VXLAN",
							"connection": map[string]interface{}{
								"authURL": "https://openstack.example.com/v3", "domainName": "Default",
								"tenantName": "test", "username": "test", "password": "dh-test-secret-0123456789abcdef", "region": "test",
							},
						}
						if internal.present {
							provider["internalNetworkNames"] = internal.value
						}
						if external.present {
							provider["externalNetworkNames"] = external.value
						}
						if floatingIP.present {
							provider["apiServerFloatingIP"] = floatingIP.value
						}
						f.ValuesSet("nodeManager.internal.cloudProvider.openstack", provider)
						setBashibleAPIServerTLSValues(f)
						f.HelmRender()
						Expect(f.RenderError).ShouldNot(HaveOccurred())

						cluster := f.KubernetesResource("OpenStackCluster", "d8-cloud-instance-manager", "openstack")
						Expect(cluster.Exists()).To(BeTrue())
						for field, want := range map[string]string{"network": internal.want, "externalNetwork": external.want} {
							if want == "" {
								Expect(cluster.Field("spec." + field).Exists()).To(BeFalse())
							} else {
								Expect(cluster.Field("spec." + field).String()).To(MatchYAML(fmt.Sprintf("filter:\n  name: %q", want)))
							}
						}
						if external.want == "" && !floatingIP.value {
							Expect(cluster.Field("spec.disableExternalNetwork").Bool()).To(BeTrue())
						} else {
							Expect(cluster.Field("spec.disableExternalNetwork").Exists()).To(BeFalse())
						}
						if floatingIP.value {
							Expect(cluster.Field("spec.disableAPIServerFloatingIP").Exists()).To(BeFalse())
						} else {
							Expect(cluster.Field("spec.disableAPIServerFloatingIP").Bool()).To(BeTrue())
							Expect(cluster.Field("spec.controlPlaneEndpoint.host").String()).To(Equal("10.0.0.1"))
							Expect(cluster.Field("spec.controlPlaneEndpoint.port").Int()).To(Equal(int64(6443)))
						}
					})
				}
			}
		}
	})

	Context("Openstack", func() {
		Describe("Openstack faulty config", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+faultyNodeManagerOpenstack)
				setBashibleAPIServerTLSValues(f)
				f.HelmRender()
			})

			It("Test should fail", func() {
				Expect(f.RenderError).Should(HaveOccurred())
				Expect(f.RenderError.Error()).ShouldNot(BeEmpty())
			})
		})

		BeforeEach(func() {
			f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerOpenstack)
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
			simpleMachineClassA := f.KubernetesResource("OpenstackMachineClass", "d8-cloud-instance-manager", "simple-02320933")
			simpleMachineClassSecretA := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "simple-02320933")
			simpleMachineDeploymentA := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-simple-02320933")

			Expect(verifyClusterAutoscalerDeploymentArgs(clusterAutoscalerDeploy, machineDeploymentA, machineDeploymentB, simpleMachineDeploymentA)).To(Succeed())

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

			Expect(mcmDeploy.Exists()).To(BeTrue())
			Expect(mcmServiceAccount.Exists()).To(BeTrue())
			Expect(mcmRole.Exists()).To(BeTrue())
			Expect(mcmRoleBinding.Exists()).To(BeTrue())
			Expect(mcmClusterRole.Exists()).To(BeTrue())
			Expect(mcmClusterRoleBinding.Exists()).To(BeTrue())

			Expect(clusterAutoscalerDeploy.Exists()).To(BeTrue())
			Expect(clusterAutoscalerServiceAccount.Exists()).To(BeTrue())
			Expect(clusterAutoscalerRole.Exists()).To(BeTrue())
			Expect(clusterAutoscalerRoleBinding.Exists()).To(BeTrue())
			Expect(clusterAutoscalerClusterRole.Exists()).To(BeTrue())
			Expect(clusterAutoscalerClusterRoleBinding.Exists()).To(BeTrue())

			Expect(machineClassA.Exists()).To(BeTrue())
			Expect(machineClassA.Field("spec.networks").String()).To(MatchYAML(`
[{name: shared}, {name: mynetwork, podNetwork: true}, {name: mynetwork2, podNetwork: true}]
`))
			Expect(machineClassA.Field("spec.securityGroups").String()).To(MatchYAML(`
[groupa, groupb]
`))
			Expect(machineClassA.Field("spec.tags").String()).To(MatchYAML(`
kubernetes.io-cluster-deckhouse-f49dd1c3-a63a-4565-a06c-625e35587eab: "1"
kubernetes.io-role-deckhouse-worker-zonea: "1"
yyy: zzz
aaa: xxx
`))
			Expect(machineClassA.Field("spec.flavorName").String()).To(MatchYAML(`m1.large`))
			Expect(machineClassA.Field("spec.imageName").String()).To(MatchYAML(`ubuntu-18-04-cloud-amd64`))

			Expect(machineClassSecretA.Exists()).To(BeTrue())
			Expect(machineDeploymentA.Exists()).To(BeTrue())

			Expect(machineClassB.Exists()).To(BeTrue())
			Expect(machineClassSecretB.Exists()).To(BeTrue())
			Expect(machineDeploymentB.Exists()).To(BeTrue())

			Expect(simpleMachineClassA.Exists()).To(BeTrue())
			Expect(simpleMachineClassA.Field("spec.networks").String()).To(MatchYAML(`
[{name: shared}, {name: mynetwork, podNetwork: true}]
`))
			Expect(simpleMachineClassA.Field("spec.securityGroups").String()).To(MatchYAML(`
[groupa, groupb, ic-groupa, ic-groupb]
`))
			Expect(simpleMachineClassA.Field("spec.tags").String()).To(MatchYAML(`
kubernetes.io-cluster-deckhouse-f49dd1c3-a63a-4565-a06c-625e35587eab: "1"
kubernetes.io-role-deckhouse-simple-zonea: "1"
yyy: zzz
aaa: bbb
ccc: ddd
`))
			Expect(simpleMachineClassA.Field("spec.flavorName").String()).To(MatchYAML(`m1.xlarge`))
			Expect(simpleMachineClassA.Field("spec.imageName").String()).To(MatchYAML(`centos`))
			Expect(simpleMachineClassSecretA.Exists()).To(BeTrue())
			Expect(simpleMachineDeploymentA.Exists()).To(BeTrue())

			Expect(bashibleSecrets["bashible-bashbooster"].Exists()).To(BeTrue())

			Expect(roles["bashible"].Exists()).To(BeTrue())
			Expect(roles["bashible-mcm-bootstrapped-nodes"].Exists()).To(BeTrue())

			Expect(roleBindings["bashible"].Exists()).To(BeTrue())
			Expect(roleBindings["bashible-mcm-bootstrapped-nodes"].Exists()).To(BeTrue())

			assertBashibleAPIServerTLS(f)
		})

		Context("Yandex CAPI machine templates", func() {
			// Goldens captured on release-1.77 a0106118ef before the preemptible template change.
			const (
				noPreemptChecksum    = "84ae5d12bcbfc2173a477d226aba3398ee30b7b4906f915402087e4e351dbd47"
				preemptFalseChecksum = "f4a19a8ce6350ad71d5827c17a123b945c2feb8577ee63439533f4fc4bc0f14d"
				preemptTrueChecksum  = "b9652e54c382bc0572af5f88c69037b4128109b2e56d1243a2fd9204f28d8b05"
			)

			baseSpec := `
zoneID: zonea
platformID: standard-v3
resources:
  cores: 2
  coreFraction: 100
  memory: 4096Mi
  gpus: 0
bootDisk:
  typeID: network-ssd
  size: 50Gi
  imageID: fd8imageid
networkInterfaces:
- subnetID: subnet-a
  hasPublicIP: false
labels:
  team: infra
metadata:
  ssh-keys: 'user:ssh-rsa AAAA'
  node-network-cidr: 10.0.0.0/24
`

			BeforeEach(func() {
				f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerYandexCAPI)
				f.ValuesSet("nodeManager.internal.bootstrapTokens", map[string]string{"nopreempt": "t1", "preemptfalse": "t2", "preempttrue": "t3"})
				f.ValuesSet("nodeManager.internal.capiControllerManagerEnabled", true)
				setBashibleAPIServerTLSValues(f)
				f.HelmRender()
			})

			// The name node-controller derives is sha256(clusterUUID+zone+checksum)[:8]; it must not move.
			templateName := func(ng, checksum string) string {
				sum := sha256.Sum256([]byte("f49dd1c3-a63a-4565-a06c-625e35587eab" + "zonea" + checksum))
				return ng + "-" + hex.EncodeToString(sum[:])[:8]
			}

			cases := []struct {
				ng, golden, preemptible string
			}{
				{"nopreempt", noPreemptChecksum, ""},
				{"preemptfalse", preemptFalseChecksum, ""},
				{"preempttrue", preemptTrueChecksum, "preemptible: true\n"},
			}

			for _, c := range cases {
				It("keeps checksum and template name unchanged for "+c.ng, func() {
					Expect(f.RenderError).ShouldNot(HaveOccurred())

					checksums := f.KubernetesResource("ConfigMap", "d8-cloud-instance-manager", "d8-node-manager-capi-instance-class-checksum")
					Expect(checksums.Exists()).To(BeTrue())
					Expect(checksums.Field("data." + c.ng).String()).To(Equal(c.golden))

					tpl := f.KubernetesResource("YandexMachineTemplate", "d8-cloud-instance-manager", templateName(c.ng, c.golden))
					Expect(tpl.Exists()).To(BeTrue())
					Expect(tpl.Field("metadata.annotations.checksum/instance-class").String()).To(Equal(c.golden))
				})

				It("renders spec.template.spec.preemptible only when true for "+c.ng, func() {
					Expect(f.RenderError).ShouldNot(HaveOccurred())

					tpl := f.KubernetesResource("YandexMachineTemplate", "d8-cloud-instance-manager", templateName(c.ng, c.golden))
					Expect(tpl.Exists()).To(BeTrue())
					Expect(tpl.Field("spec.template.spec").String()).To(MatchYAML(baseSpec + c.preemptible))
				})
			}
		})

		// A CAPI machine boots from whatever bootstrap Secret exists first. Rendered before
		// order_bootstrap_token has minted the NodeGroup's token, it carries `<no value>` as the
		// token, and the node never joins (e2e-dhctl job 9026316).
		Context("Yandex CAPI NodeGroup without a bootstrap token yet", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerYandexCAPI)
				f.ValuesSet("nodeManager.internal.bootstrapTokens", map[string]string{"nopreempt": "t1", "preemptfalse": "t2"})
				f.ValuesSet("nodeManager.internal.capiControllerManagerEnabled", true)
				setBashibleAPIServerTLSValues(f)
				f.HelmRender()
			})

			It("refuses to render instead of writing a bootstrap Secret without the token", func() {
				Expect(f.RenderError).Should(HaveOccurred())
				Expect(f.RenderError.Error()).To(ContainSubstring("bootstrap token for NodeGroup preempttrue hasn't been generated"))
			})
		})

		Context("split mode with only CAPI autoscaler enabled", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerOpenstack)
				f.ValuesSet("nodeManager.internal.bootstrapTokens", map[string]string{"worker": "mytoken", "simple": "mytoken"})
				f.ValuesSet("nodeManager.internal.capiControllerManagerEnabled", true)
				f.ValuesSet("nodeManager.internal.cloudProvider.capiClusterKind", "OpenStackCluster")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiClusterAPIVersion", "infrastructure.cluster.x-k8s.io/v1beta1")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiClusterName", "openstack")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiMachineTemplateKind", "OpenStackMachineTemplate")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiMachineTemplateAPIVersion", "infrastructure.cluster.x-k8s.io/v1beta1")
				f.ValuesSet("nodeManager.internal.deployAutoscaler", true)
				f.ValuesSet("global.discovery.podSubnet", "10.111.0.0/16")
				f.ValuesSet("nodeManager.internal.autoscalerNodes", []string{
					"--nodes=2:5:d8-cloud-instance-manager.myprefix-worker-02320933",
					"--nodes=2:5:d8-cloud-instance-manager.myprefix-worker-6bdb5b0d",
				})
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
			})

			It("publishes the instance-class checksum node-controller names the template by", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				checksums := f.KubernetesResource("ConfigMap", "d8-cloud-instance-manager", "d8-node-manager-capi-instance-class-checksum")
				Expect(checksums.Exists()).To(BeTrue())
				checksum := checksums.Field("data.worker").String()
				Expect(checksum).ToNot(BeEmpty())

				// node-controller names the template sha256(clusterUUID+zone+checksum)[:8] from this
				// value (capi/machinedeployment.go); a byte of difference from what node-group.yaml
				// hashed would point the MachineDeployment at a template that does not exist.
				sum := sha256.Sum256([]byte("f49dd1c3-a63a-4565-a06c-625e35587eab" + "zonea" + checksum))
				templateName := "worker-" + hex.EncodeToString(sum[:])[:8]
				Expect(templateName).To(Equal("worker-d03da7ca"))
				Expect(f.KubernetesResource("OpenStackMachineTemplate", "d8-cloud-instance-manager", templateName).Exists()).To(BeTrue())
			})

			It("must render allowed address pairs for internal OpenStack networks", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				openStackTemplate := f.KubernetesResource("OpenStackMachineTemplate", "d8-cloud-instance-manager", "worker-d03da7ca")
				Expect(openStackTemplate.Exists()).To(BeTrue())

				Expect(openStackTemplate.Field("spec.template.spec.ports").String()).To(MatchYAML(`
- network:
    filter:
      name: shared
  securityGroups:
  - filter:
      name: groupa
  - filter:
      name: groupb
- network:
    filter:
      name: mynetwork
  securityGroups:
  - filter:
      name: groupa
  - filter:
      name: groupb
  allowedAddressPairs:
  - ipAddress: 10.111.0.0/16
- network:
    filter:
      name: mynetwork2
  securityGroups:
  - filter:
      name: groupa
  - filter:
      name: groupb
  allowedAddressPairs:
  - ipAddress: 10.111.0.0/16
`))
			})

			It("must keep API floating IP enabled for Standard-like layouts", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				openStackCluster := f.KubernetesResource("OpenStackCluster", "d8-cloud-instance-manager", "openstack")
				Expect(openStackCluster.Exists()).To(BeTrue())
				Expect(openStackCluster.Field("spec.disableAPIServerFloatingIP").Exists()).To(BeFalse())
				Expect(openStackCluster.Field("spec.controlPlaneEndpoint").Exists()).To(BeFalse())
			})
		})

		Context("OpenStack rootVolume availability zone gating", func() {
			const (
				rootDiskChecksum   = "5b47d0a1c8ca060d60f449af6a1e2386015dd8d6073e28b74b0450a380ed169b"
				rootDiskNameZoneA  = "worker-418aa7f4"
				rootDiskNameZoneB  = "worker-be3726fc"
				noRootDiskChecksum = "d4829faf5ac0babecf268f0c74a512d3d00f48533af62f337e41bd7ccd12ce23"
				noRootDiskNameA    = "worker-d03da7ca"
				noRootDiskNameB    = "worker-3031c553"
				simpleChecksum     = "06fc1339c280004581ec19e19e6eef8f3ee919931dbc450b60db608cd074feca"
				simpleName         = "simple-b64d51cc"
			)

			var (
				nodeManagerValues string
				volumeAZs         []string
			)

			BeforeEach(func() {
				volumeAZs = nil
			})

			JustBeforeEach(func() {
				f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerValues)
				f.ValuesSet("nodeManager.internal.bootstrapTokens", map[string]string{"worker": "mytoken", "simple": "mytoken"})
				f.ValuesSet("nodeManager.internal.capiControllerManagerEnabled", true)
				f.ValuesSet("nodeManager.internal.cloudProvider.capiClusterKind", "OpenStackCluster")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiClusterAPIVersion", "infrastructure.cluster.x-k8s.io/v1beta1")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiClusterName", "openstack")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiMachineTemplateKind", "OpenStackMachineTemplate")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiMachineTemplateAPIVersion", "infrastructure.cluster.x-k8s.io/v1beta1")
				if volumeAZs != nil {
					f.ValuesSet("nodeManager.internal.cloudProvider.openstack.volumeAvailabilityZones", volumeAZs)
				}
				f.ValuesSet("nodeManager.internal.deployAutoscaler", true)
				f.ValuesSet("global.discovery.podSubnet", "10.111.0.0/16")
				f.ValuesSet("nodeManager.internal.autoscalerNodes", []string{
					"--nodes=2:5:d8-cloud-instance-manager.myprefix-worker-02320933",
					"--nodes=2:5:d8-cloud-instance-manager.myprefix-worker-6bdb5b0d",
				})
				setBashibleAPIServerTLSValues(f)
				f.HelmRender()
			})

			expectBaselineRootVolume := func(ng, zone, wantName string) {
				name, tpl := openstackMachineTemplate(f, ng, zone)
				Expect(name).To(Equal(wantName))
				Expect(tpl.Exists()).To(BeTrue())
				Expect(tpl.Field("spec.template.spec.rootVolume").String()).To(MatchJSON(`{"availabilityZone":{"from":"Machine"},"sizeGiB":50}`))
			}

			Context("zone absent in Cinder list", func() {
				BeforeEach(func() {
					nodeManagerValues = nodeManagerOpenstackRootDiskOneAZ
					volumeAZs = []string{"zoneb"}
				})

				It("omits rootVolume.availabilityZone and renames the template", func() {
					Expect(f.RenderError).ShouldNot(HaveOccurred())

					checksum := openstackPublishedChecksum(f, "worker")
					Expect(checksum).NotTo(BeEmpty())
					Expect(checksum).NotTo(Equal(rootDiskChecksum))

					name, tpl := openstackMachineTemplate(f, "worker", "zonea")
					Expect(name).NotTo(Equal(rootDiskNameZoneA))
					Expect(tpl.Exists()).To(BeTrue())
					Expect(tpl.Field("spec.template.spec.rootVolume.sizeGiB").Int()).To(BeEquivalentTo(50))
					Expect(tpl.Field("spec.template.spec.rootVolume.availabilityZone").Exists()).To(BeFalse())
					Expect(f.KubernetesResource("OpenStackMachineTemplate", "d8-cloud-instance-manager", rootDiskNameZoneA).Exists()).To(BeFalse())
				})
			})

			Context("zone present in Cinder list", func() {
				BeforeEach(func() {
					nodeManagerValues = nodeManagerOpenstackRootDisk
					volumeAZs = []string{"zonea", "zoneb"}
				})

				It("keeps AZ pinning, checksum and template names unchanged", func() {
					Expect(f.RenderError).ShouldNot(HaveOccurred())
					Expect(openstackPublishedChecksum(f, "worker")).To(Equal(rootDiskChecksum))
					expectBaselineRootVolume("worker", "zonea", rootDiskNameZoneA)
					expectBaselineRootVolume("worker", "zoneb", rootDiskNameZoneB)
				})
			})

			Context("empty Cinder list", func() {
				BeforeEach(func() {
					nodeManagerValues = nodeManagerOpenstackRootDisk
					volumeAZs = []string{}
				})

				It("keeps AZ pinning, checksum and template names unchanged", func() {
					Expect(f.RenderError).ShouldNot(HaveOccurred())
					Expect(openstackPublishedChecksum(f, "worker")).To(Equal(rootDiskChecksum))
					expectBaselineRootVolume("worker", "zonea", rootDiskNameZoneA)
					expectBaselineRootVolume("worker", "zoneb", rootDiskNameZoneB)
				})
			})

			Context("Cinder list absent", func() {
				BeforeEach(func() {
					nodeManagerValues = nodeManagerOpenstackRootDisk
				})

				It("keeps AZ pinning, checksum and template names unchanged", func() {
					Expect(f.RenderError).ShouldNot(HaveOccurred())
					Expect(openstackPublishedChecksum(f, "worker")).To(Equal(rootDiskChecksum))
					expectBaselineRootVolume("worker", "zonea", rootDiskNameZoneA)
					expectBaselineRootVolume("worker", "zoneb", rootDiskNameZoneB)
				})
			})

			Context("mixed zones", func() {
				BeforeEach(func() {
					nodeManagerValues = nodeManagerOpenstackRootDisk
					volumeAZs = []string{"zonea"}
				})

				It("sets the marker per NodeGroup and omits AZ only for the absent zone", func() {
					Expect(f.RenderError).ShouldNot(HaveOccurred())

					checksum := openstackPublishedChecksum(f, "worker")
					Expect(checksum).NotTo(BeEmpty())
					Expect(checksum).NotTo(Equal(rootDiskChecksum))

					nameA, tplA := openstackMachineTemplate(f, "worker", "zonea")
					nameB, tplB := openstackMachineTemplate(f, "worker", "zoneb")
					Expect(nameA).NotTo(Equal(rootDiskNameZoneA))
					Expect(nameB).NotTo(Equal(rootDiskNameZoneB))
					Expect(tplA.Exists()).To(BeTrue())
					Expect(tplB.Exists()).To(BeTrue())
					Expect(tplA.Field("spec.template.spec.rootVolume").String()).To(MatchJSON(`{"availabilityZone":{"from":"Machine"},"sizeGiB":50}`))
					Expect(tplB.Field("spec.template.spec.rootVolume").String()).To(MatchJSON(`{"sizeGiB":50}`))
				})
			})

			Context("Cinder list changes between renders with the same omitted zone set", func() {
				checksumsFor := func(azs []string) (string, string) {
					f.ValuesSet("nodeManager.internal.cloudProvider.openstack.volumeAvailabilityZones", azs)
					f.HelmRender()
					Expect(f.RenderError).ShouldNot(HaveOccurred())
					name, _ := openstackMachineTemplate(f, "worker", "zonea")
					return openstackPublishedChecksum(f, "worker"), name
				}

				BeforeEach(func() {
					nodeManagerValues = nodeManagerOpenstackRootDisk
					volumeAZs = []string{"zonec"}
				})

				It("changes checksum and template name when a zone stops being omitted", func() {
					Expect(f.RenderError).ShouldNot(HaveOccurred())
					before := openstackPublishedChecksum(f, "worker")
					nameBefore, _ := openstackMachineTemplate(f, "worker", "zonea")
					Expect(before).NotTo(BeEmpty())

					after, nameAfter := checksumsFor([]string{"zonea", "zonec"})
					Expect(after).NotTo(Equal(before))
					Expect(nameAfter).NotTo(Equal(nameBefore))
				})

				It("keeps checksum when the omitted zone set is unchanged", func() {
					Expect(f.RenderError).ShouldNot(HaveOccurred())
					before := openstackPublishedChecksum(f, "worker")
					Expect(before).NotTo(BeEmpty())

					after, _ := checksumsFor([]string{"zoned"})
					Expect(after).To(Equal(before))
				})
			})

			Context("no rootDiskSize", func() {
				BeforeEach(func() {
					nodeManagerValues = nodeManagerOpenstack
					volumeAZs = []string{"zoneb"}
				})

				It("does not change checksums or template names and renders no rootVolume", func() {
					Expect(f.RenderError).ShouldNot(HaveOccurred())

					Expect(openstackPublishedChecksum(f, "worker")).To(Equal(noRootDiskChecksum))
					Expect(openstackPublishedChecksum(f, "simple")).To(Equal(simpleChecksum))

					for zone, want := range map[string]string{"zonea": noRootDiskNameA, "zoneb": noRootDiskNameB} {
						name, tpl := openstackMachineTemplate(f, "worker", zone)
						Expect(name).To(Equal(want))
						Expect(tpl.Exists()).To(BeTrue())
						Expect(tpl.Field("spec.template.spec.rootVolume").Exists()).To(BeFalse())
					}

					name, tpl := openstackMachineTemplate(f, "simple", "zonea")
					Expect(name).To(Equal(simpleName))
					Expect(tpl.Exists()).To(BeTrue())
					Expect(tpl.Field("spec.template.spec.rootVolume").Exists()).To(BeFalse())
				})
			})
		})

		Context("split mode with only CAPI autoscaler enabled and VXLAN pod network", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerOpenstack)
				f.ValuesSet("nodeManager.internal.bootstrapTokens", map[string]string{"worker": "mytoken", "simple": "mytoken"})
				f.ValuesSet("nodeManager.internal.capiControllerManagerEnabled", true)
				f.ValuesSet("nodeManager.internal.cloudProvider.capiClusterKind", "OpenStackCluster")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiClusterAPIVersion", "infrastructure.cluster.x-k8s.io/v1beta1")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiClusterName", "openstack")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiMachineTemplateKind", "OpenStackMachineTemplate")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiMachineTemplateAPIVersion", "infrastructure.cluster.x-k8s.io/v1beta1")
				f.ValuesSet("nodeManager.internal.cloudProvider.openstack.podNetworkMode", "VXLAN")
				f.ValuesSet("global.discovery.podSubnet", "10.111.0.0/16")
				f.ValuesSet("nodeManager.internal.deployAutoscaler", true)
				f.ValuesSet("nodeManager.internal.autoscalerNodes", []string{
					"--nodes=2:5:d8-cloud-instance-manager.myprefix-worker-02320933",
					"--nodes=2:5:d8-cloud-instance-manager.myprefix-worker-6bdb5b0d",
				})
				setBashibleAPIServerTLSValues(f)
				f.HelmRender()
			})

			It("must not render allowed address pairs for VXLAN", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				openStackTemplate := f.KubernetesResource("OpenStackMachineTemplate", "d8-cloud-instance-manager", "worker-d03da7ca")
				Expect(openStackTemplate.Exists()).To(BeTrue())

				Expect(openStackTemplate.Field("spec.template.spec.ports").String()).To(MatchYAML(`
- network:
    filter:
      name: shared
  securityGroups:
  - filter:
      name: groupa
  - filter:
      name: groupb
- network:
    filter:
      name: mynetwork
  securityGroups:
  - filter:
      name: groupa
  - filter:
      name: groupb
- network:
    filter:
      name: mynetwork2
  securityGroups:
  - filter:
      name: groupa
  - filter:
      name: groupb
`))
			})
		})

		Context("split mode with OpenStack layout without API floating IP", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerOpenstack)
				f.ValuesSet("nodeManager.internal.bootstrapTokens", map[string]string{"worker": "mytoken", "simple": "mytoken"})
				f.ValuesSet("nodeManager.internal.capiControllerManagerEnabled", true)
				f.ValuesSet("nodeManager.internal.cloudProvider.capiClusterKind", "OpenStackCluster")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiClusterAPIVersion", "infrastructure.cluster.x-k8s.io/v1beta1")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiClusterName", "openstack")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiMachineTemplateKind", "OpenStackMachineTemplate")
				f.ValuesSet("nodeManager.internal.cloudProvider.capiMachineTemplateAPIVersion", "infrastructure.cluster.x-k8s.io/v1beta1")
				f.ValuesSet("nodeManager.internal.cloudProvider.openstack.layout", "Standard")
				f.ValuesSet("nodeManager.internal.cloudProvider.openstack.apiServerFloatingIP", false)
				f.ValuesSet("nodeManager.internal.deployAutoscaler", true)
				f.ValuesSet("nodeManager.internal.autoscalerNodes", []string{
					"--nodes=2:5:d8-cloud-instance-manager.myprefix-worker-02320933",
				})
				setBashibleAPIServerTLSValues(f)
				f.HelmRender()
			})

			It("must use the existing control plane endpoint instead of API floating IP", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				openStackCluster := f.KubernetesResource("OpenStackCluster", "d8-cloud-instance-manager", "openstack")
				Expect(openStackCluster.Exists()).To(BeTrue())
				Expect(openStackCluster.Field("spec.disableAPIServerFloatingIP").Bool()).To(BeTrue())
				Expect(openStackCluster.Field("spec.controlPlaneEndpoint.host").String()).To(Equal("10.0.0.1"))
				Expect(openStackCluster.Field("spec.controlPlaneEndpoint.port").Int()).To(Equal(int64(6443)))
			})
		})
	})

	Context("Vsphere", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerVsphere)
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

			Expect(verifyClusterAutoscalerDeploymentArgs(clusterAutoscalerDeploy, machineDeploymentA, machineDeploymentB, machineDeploymentAWitoutNestedVirt, machineDeploymentBWitoutNestedVirt)).To(Succeed())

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

			Expect(mcmDeploy.Exists()).To(BeTrue())
			Expect(mcmServiceAccount.Exists()).To(BeTrue())
			Expect(mcmRole.Exists()).To(BeTrue())
			Expect(mcmRoleBinding.Exists()).To(BeTrue())
			Expect(mcmClusterRole.Exists()).To(BeTrue())
			Expect(mcmClusterRoleBinding.Exists()).To(BeTrue())

			Expect(clusterAutoscalerDeploy.Exists()).To(BeTrue())
			Expect(clusterAutoscalerServiceAccount.Exists()).To(BeTrue())
			Expect(clusterAutoscalerRole.Exists()).To(BeTrue())
			Expect(clusterAutoscalerRoleBinding.Exists()).To(BeTrue())
			Expect(clusterAutoscalerClusterRole.Exists()).To(BeTrue())
			Expect(clusterAutoscalerClusterRoleBinding.Exists()).To(BeTrue())

			Expect(machineClassA.Exists()).To(BeTrue())
			Expect(machineClassSecretA.Exists()).To(BeTrue())
			Expect(machineDeploymentA.Exists()).To(BeTrue())

			Expect(machineClassB.Exists()).To(BeTrue())
			Expect(machineClassSecretB.Exists()).To(BeTrue())
			Expect(machineDeploymentB.Exists()).To(BeTrue())

			Expect(machineClassAWitoutNestedVirt.Exists()).To(BeTrue())
			Expect(machineClassSecretAWitoutNestedVirt.Exists()).To(BeTrue())
			Expect(machineDeploymentAWitoutNestedVirt.Exists()).To(BeTrue())

			Expect(machineClassBWitoutNestedVirt.Exists()).To(BeTrue())
			Expect(machineClassSecretBWitoutNestedVirt.Exists()).To(BeTrue())
			Expect(machineDeploymentBWitoutNestedVirt.Exists()).To(BeTrue())

			nestedVirtA := machineClassAWitoutNestedVirt.Field("spec.runtimeOptions.nestedHardwareVirtualization")
			Expect(nestedVirtA.Exists()).To(BeTrue())
			Expect(nestedVirtA.Bool()).To(BeFalse())

			nestedVirtB := machineClassBWitoutNestedVirt.Field("spec.runtimeOptions.nestedHardwareVirtualization")
			Expect(nestedVirtB.Exists()).To(BeTrue())
			Expect(nestedVirtB.Bool()).To(BeFalse())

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

			machineClassA := f.KubernetesResource("YandexMachineClass", "d8-cloud-instance-manager", "worker-02320933")
			machineClassSecretA := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "worker-02320933")
			machineDeploymentA := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-02320933")
			machineClassB := f.KubernetesResource("YandexMachineClass", "d8-cloud-instance-manager", "worker-6bdb5b0d")
			machineClassSecretB := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "worker-6bdb5b0d")
			machineDeploymentB := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-6bdb5b0d")

			Expect(verifyClusterAutoscalerDeploymentArgs(clusterAutoscalerDeploy, machineDeploymentA, machineDeploymentB)).To(Succeed())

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

			Expect(mcmDeploy.Exists()).To(BeTrue())
			Expect(mcmServiceAccount.Exists()).To(BeTrue())
			Expect(mcmRole.Exists()).To(BeTrue())
			Expect(mcmRoleBinding.Exists()).To(BeTrue())
			Expect(mcmClusterRole.Exists()).To(BeTrue())
			Expect(mcmClusterRoleBinding.Exists()).To(BeTrue())

			Expect(clusterAutoscalerDeploy.Exists()).To(BeTrue())
			Expect(clusterAutoscalerServiceAccount.Exists()).To(BeTrue())
			Expect(clusterAutoscalerRole.Exists()).To(BeTrue())
			Expect(clusterAutoscalerRoleBinding.Exists()).To(BeTrue())
			Expect(clusterAutoscalerClusterRole.Exists()).To(BeTrue())
			Expect(clusterAutoscalerClusterRoleBinding.Exists()).To(BeTrue())

			Expect(machineClassA.Exists()).To(BeTrue())
			Expect(machineClassSecretA.Exists()).To(BeTrue())
			Expect(machineDeploymentA.Exists()).To(BeTrue())

			Expect(machineClassB.Exists()).To(BeTrue())
			Expect(machineClassSecretB.Exists()).To(BeTrue())
			Expect(machineDeploymentB.Exists()).To(BeTrue())

			Expect(bashibleSecrets["bashible-bashbooster"].Exists()).To(BeTrue())

			Expect(roles["bashible"].Exists()).To(BeTrue())
			Expect(roles["bashible-mcm-bootstrapped-nodes"].Exists()).To(BeTrue())

			Expect(roleBindings["bashible"].Exists()).To(BeTrue())
			Expect(roleBindings["bashible-mcm-bootstrapped-nodes"].Exists()).To(BeTrue())

			assertBashibleAPIServerTLS(f)
		})
	})

	// A hostNetwork pod gets status.podIP from the node addresses, and kubelet resolves it to ""
	// while the node has none yet. kube-rbac-proxy then binds 0.0.0.0 and takes the port the
	// controller binds on 127.0.0.1. status.hostIP fails instead, so the container waits.
	Context("Node-controller kube-rbac-proxy listen address", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerStatic)
			setBashibleAPIServerTLSValues(f)
		})

		It("uses status.hostIP on the host network before bootstrap", func() {
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			deploy := f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "node-controller")
			Expect(deploy.Field("spec.template.spec.hostNetwork").Bool()).To(BeTrue())
			Expect(deploy.Field(rbacProxyListenAddressFieldPath).String()).To(Equal("status.hostIP"))
		})

		It("uses status.podIP on the pod network after bootstrap", func() {
			f.ValuesSet("global.clusterIsBootstrapped", true)
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			deploy := f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "node-controller")
			Expect(deploy.Field("spec.template.spec.hostNetwork").Exists()).To(BeFalse())
			Expect(deploy.Field(rbacProxyListenAddressFieldPath).String()).To(Equal("status.podIP"))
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

			Expect(bootstrapSecrets["manual-bootstrap-for-worker"].Exists()).To(BeTrue())

			Expect(roles["bashible"].Exists()).To(BeTrue())
			Expect(roles["bashible-mcm-bootstrapped-nodes"].Exists()).To(BeTrue())

			Expect(roleBindings["bashible"].Exists()).To(BeTrue())
			Expect(roleBindings["bashible-mcm-bootstrapped-nodes"].Exists()).To(BeTrue())

			assertBashibleAPIServerTLS(f)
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

			staticMachineTemplate := f.KubernetesResource("StaticMachineTemplate", "d8-cloud-instance-manager", "worker")
			// MachineDeployment is created by the capi-machine-deployment controller, not helm.
			staticMachineDeployment := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "worker")

			Expect(registrySecret.Exists()).To(BeTrue())

			Expect(userAuthzClusterRoleUser.Exists()).To(BeTrue())
			Expect(userAuthzClusterRoleClusterEditor.Exists()).To(BeTrue())
			Expect(userAuthzClusterRoleClusterAdmin.Exists()).To(BeTrue())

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

			Expect(bootstrapSecrets["manual-bootstrap-for-worker"].Exists()).To(BeTrue())

			Expect(roles["bashible"].Exists()).To(BeTrue())
			Expect(roles["bashible-mcm-bootstrapped-nodes"].Exists()).To(BeTrue())

			Expect(roleBindings["bashible"].Exists()).To(BeTrue())
			Expect(roleBindings["bashible-mcm-bootstrapped-nodes"].Exists()).To(BeTrue())

			Expect(staticMachineTemplate.ToYaml()).To(MatchYAML(nodeManagerStaticInstancesStaticMachineTemplate))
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

	Context("Setting tags/labels to MachineClass", func() {
		providerValues := `{ "o":"provider", "z":"provider" }`
		nodeGroupValues := `{ "a":"nodegroup", "o":"nodegroup" }`
		// Basically asserting that provider entries are overwritten with nodegroup ones
		assertValues := func(machineClass object_store.KubeObject, mapPath string) {
			mapJSON := machineClass.Field(mapPath).String()
			a := machineClass.Field(mapPath + ".a").String()
			o := machineClass.Field(mapPath + ".o").String()
			z := machineClass.Field(mapPath + ".z").String()
			Expect(a).To(Equal("nodegroup"), `"a" must be "nodegroup" in `+mapPath+" "+mapJSON)
			Expect(o).To(Equal("nodegroup"), `"o" must be "nodegroup" in `+mapPath+" "+mapJSON)
			Expect(z).To(Equal("provider"), `"z" must be "provider" in `+mapPath+" "+mapJSON)
		}

		Context("AWS", func() {
			f := SetupHelmConfig(``)

			BeforeEach(func() {
				f.ValuesSetFromYaml("global", globalValues)
				f.ValuesSet("global.modulesImages", GetModulesImages())
				f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerAWS)
				f.ValuesSetFromYaml("nodeManager.internal.cloudProvider.aws.tags", providerValues)
				f.ValuesSetFromYaml("nodeManager.internal.nodeGroups.0.instanceClass.additionalTags", nodeGroupValues)
				setBashibleAPIServerTLSValues(f)
				f.HelmRender()
			})

			It("spec.tags must contain tags from cloud provider and nodegroup", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				mcls := f.KubernetesResource("AWSMachineClass", "d8-cloud-instance-manager", "worker-02320933")

				Expect(mcls.Exists()).To(BeTrue())
				assertValues(mcls, "spec.tags")
			})

			// Important! If checksum changes, the MachineDeployments will re-deploy!
			// All nodes in MD will reboot! If you're not sure, don't change it.
			It("preserves checksum", func() {
				machineDeployment := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-02320933")
				checksum := machineDeployment.Field("spec.template.metadata.annotations.checksum/machine-class").String()
				Expect(checksum).To(Equal("32ed026c31873a9b40c14182924c1d5d6766f025581f4562652f8ccb784898f2"))
			})
		})

		Context("Openstack", func() {
			f := SetupHelmConfig(``)

			BeforeEach(func() {
				f.ValuesSetFromYaml("global", globalValues)
				f.ValuesSet("global.modulesImages", GetModulesImages())
				f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerOpenstack)
				f.ValuesSetFromYaml("nodeManager.internal.cloudProvider.openstack.tags", providerValues)
				f.ValuesSetFromYaml("nodeManager.internal.nodeGroups.0.instanceClass.additionalTags", nodeGroupValues)
				setBashibleAPIServerTLSValues(f)
				f.HelmRender()
			})

			It("spec.tags must contain tags from cloud provider and nodegroup", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				mcls := f.KubernetesResource("OpenstackMachineClass", "d8-cloud-instance-manager", "worker-02320933")

				Expect(mcls.Exists()).To(BeTrue())
				assertValues(mcls, "spec.tags")
			})

			// Important! If checksum changes, the MachineDeployments will re-deploy!
			// All nodes in MD will reboot! If you're not sure, don't change it.
			It("preserves checksum", func() {
				machineDeployment := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-02320933")
				checksum := machineDeployment.Field("spec.template.metadata.annotations.checksum/machine-class").String()
				Expect(checksum).To(Equal("453963d10ea1bfa125d4186fe8a3cf9ec01cc769c694b0c0a74ed781364cb71e"))
			})
		})

		Context("Azure", func() {
			f := SetupHelmConfig(``)

			BeforeEach(func() {
				f.ValuesSetFromYaml("global", globalValues)
				f.ValuesSet("global.modulesImages", GetModulesImages())
				f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerAzure)
				f.ValuesSetFromYaml("nodeManager.internal.cloudProvider.azure.additionalTags", providerValues)
				f.ValuesSetFromYaml("nodeManager.internal.nodeGroups.0.instanceClass.additionalTags", nodeGroupValues)
				setBashibleAPIServerTLSValues(f)
				f.HelmRender()
			})

			It("spec.tags must contain tags from cloud provider and nodegroup", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				mcls := f.KubernetesResource("AzureMachineClass", "d8-cloud-instance-manager", "worker-02320933")

				Expect(mcls.Exists()).To(BeTrue())
				assertValues(mcls, "spec.tags")
			})

			It("spec.properties.networkProfile.acceleratedNetworking is not set (default true)", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				t := f.KubernetesResource("AzureMachineClass", "d8-cloud-instance-manager", "worker-02320933")
				Expect(t.Exists()).To(BeTrue())
				Expect(t.Field("spec.properties.networkProfile.acceleratedNetworking").Bool()).To(Equal(true))
			})

			It("spec.properties.networkProfile.acceleratedNetworking is set to true", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				t := f.KubernetesResource("AzureMachineClass", "d8-cloud-instance-manager", "bbb-02320933")
				Expect(t.Exists()).To(BeTrue())
				Expect(t.Field("spec.properties.networkProfile.acceleratedNetworking").Bool()).To(Equal(true))
			})

			It("spec.properties.networkProfile.acceleratedNetworking is set to false", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				t := f.KubernetesResource("AzureMachineClass", "d8-cloud-instance-manager", "aaa-02320933")
				Expect(t.Exists()).To(BeTrue())
				Expect(t.Field("spec.properties.networkProfile.acceleratedNetworking").Bool()).To(Equal(false))
			})

			// Important! If checksum changes, the MachineDeployments will re-deploy!
			// All nodes in MD will reboot! If you're not sure, don't change it.
			It("preserves checksum", func() {
				machineDeployment := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-02320933")
				checksum := machineDeployment.Field("spec.template.metadata.annotations.checksum/machine-class").String()
				Expect(checksum).To(Equal("891a23e39148fe1457b88ad65898164c65df2e4cd34b013e4289127091089d95"))
			})
		})

		Context("GCP", func() {
			f := SetupHelmConfig(``)

			BeforeEach(func() {
				f.ValuesSetFromYaml("global", globalValues)
				f.ValuesSet("global.modulesImages", GetModulesImages())
				f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerGCP)
				f.ValuesSetFromYaml("nodeManager.internal.cloudProvider.gcp.labels", providerValues)
				f.ValuesSetFromYaml("nodeManager.internal.nodeGroups.0.instanceClass.additionalLabels", nodeGroupValues)
				setBashibleAPIServerTLSValues(f)
				f.HelmRender()
			})

			It("spec.labels must contain labels from cloud provider and nodegroup", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				mcls := f.KubernetesResource("GCPMachineClass", "d8-cloud-instance-manager", "worker-02320933")

				Expect(mcls.Exists()).To(BeTrue())
				assertValues(mcls, "spec.labels")
			})

			// Important! If checksum changes, the MachineDeployments will re-deploy!
			// All nodes in MD will reboot! If you're not sure, don't change it.
			It("preserves checksum", func() {
				machineDeployment := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-02320933")
				checksum := machineDeployment.Field("spec.template.metadata.annotations.checksum/machine-class").String()
				Expect(checksum).To(Equal("c87109f7fbd4b885f754a0f3d913bbc4340e5a585449ed29e36930b6b6503ac6"))
			})
		})

		Context("Yandex", func() {
			f := SetupHelmConfig(``)

			BeforeEach(func() {
				f.ValuesSetFromYaml("global", globalValues)
				f.ValuesSet("global.modulesImages", GetModulesImages())
				f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerYandex)
				f.ValuesSetFromYaml("nodeManager.internal.cloudProvider.yandex.labels", providerValues)
				f.ValuesSetFromYaml("nodeManager.internal.nodeGroups.0.instanceClass.additionalLabels", nodeGroupValues)
				setBashibleAPIServerTLSValues(f)
				f.HelmRender()
			})

			It("spec.labels must contain labels from cloud provider and nodegroup", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				mcls := f.KubernetesResource("YandexMachineClass", "d8-cloud-instance-manager", "worker-02320933")

				Expect(mcls.Exists()).To(BeTrue())
				assertValues(mcls, "spec.labels")
			})

			// Important! If checksum changes, the MachineDeployments will re-deploy!
			// All nodes in MD will reboot! If you're not sure, don't change it.
			It("preserves checksum", func() {
				machineDeployment := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", "myprefix-worker-02320933")
				checksum := machineDeployment.Field("spec.template.metadata.annotations.checksum/machine-class").String()
				Expect(checksum).To(Equal("55b0c5ac9c7e72252f509bc825f5046e198eab25ebd80efa3258cfb38e881359"))
			})
		})
	})

	// nodeCapacity is resolved for every node group now, not only for the ones that scale from zero.
	// The MCM MachineDeployment keeps these annotations gated on minPerZone: widening the MCM
	// provider's node template is a separate change from the clusterapi capacity fix.
	Context("MCM scale-from-zero annotations", func() {
		const mdName = "myprefix-worker-02320933"

		assertAnnotations := func(present bool) {
			md := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", mdName)
			Expect(md.Exists()).To(BeTrue())

			annotations := md.Field("metadata.annotations").Map()
			for key := range annotations {
				Expect(key).ToNot(ContainSubstring("disk"), "MCM annotations carry no disk")
			}
			if present {
				Expect(annotations["cluster-autoscaler.kubernetes.io/scale-from-zero"].String()).To(Equal("true"))
				Expect(annotations["cluster-autoscaler.kubernetes.io/node-cpu"].String()).To(Equal("2"))
				Expect(annotations["cluster-autoscaler.kubernetes.io/node-memory"].String()).To(Equal("2Gi"))
			} else {
				Expect(annotations).ToNot(HaveKey("cluster-autoscaler.kubernetes.io/scale-from-zero"))
				Expect(annotations).ToNot(HaveKey("cluster-autoscaler.kubernetes.io/node-cpu"))
				Expect(annotations).ToNot(HaveKey("cluster-autoscaler.kubernetes.io/node-memory"))
			}
		}

		BeforeEach(func() {
			f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerAWS)
			// bootDisk is for the CAPI ephemeral-disk annotation only; the MCM template's disk comes
			// from the autoscaler patch.
			f.ValuesSetFromYaml("nodeManager.internal.nodeGroups.0.nodeCapacity", `{cpu: "2", memory: "2Gi", bootDisk: "30Gi"}`)
			setBashibleAPIServerTLSValues(f)
		})

		Context("minPerZone is zero", func() {
			BeforeEach(func() {
				f.ValuesSet("nodeManager.internal.nodeGroups.0.cloudInstances.minPerZone", 0)
				f.HelmRender()
			})

			It("annotates the MachineDeployment", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())
				assertAnnotations(true)
			})
		})

		Context("minPerZone is above zero", func() {
			BeforeEach(func() {
				f.ValuesSet("nodeManager.internal.nodeGroups.0.cloudInstances.minPerZone", 2)
				f.HelmRender()
			})

			It("does not annotate the MachineDeployment", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())
				assertAnnotations(false)
			})
		})
	})

	// node-controller reads the CAPI capacity annotations from this ConfigMap; bootDisk feeds
	// capacity.cluster-autoscaler.kubernetes.io/ephemeral-disk and is published only when known.
	Context("CAPI node capacity ConfigMap", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerAWS)
			setBashibleAPIServerTLSValues(f)
		})

		Context("with a boot disk", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("nodeManager.internal.nodeGroups.0.nodeCapacity", `{cpu: "2", memory: "2Gi", rootDisk: "0", bootDisk: "30Gi"}`)
				f.HelmRender()
			})

			It("publishes it next to cpu and memory", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())
				cm := f.KubernetesResource("ConfigMap", "d8-cloud-instance-manager", "d8-node-manager-capi-node-capacity")
				Expect(cm.Exists()).To(BeTrue())
				Expect(cm.Field("data.worker").String()).To(MatchYAML(`{cpu: "2", memory: "2Gi", bootDisk: "30Gi"}`))
			})
		})

		Context("without a boot disk", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("nodeManager.internal.nodeGroups.0.nodeCapacity", `{cpu: "2", memory: "2Gi", rootDisk: "0"}`)
				f.HelmRender()
			})

			It("publishes cpu and memory only", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())
				cm := f.KubernetesResource("ConfigMap", "d8-cloud-instance-manager", "d8-node-manager-capi-node-capacity")
				Expect(cm.Field("data.worker").String()).To(MatchYAML(`{cpu: "2", memory: "2Gi"}`))
			})
		})
	})

	Context("CAPI", func() {
		assertClusterResources := func(f *Config, clusterName string) {
			// Cluster and MachineHealthCheck (cluster.x-k8s.io/v1beta1) are no
			// longer rendered by helm — they are owned by the
			// create_capi_cluster_resources hook on a dedicated queue (see
			// hooks/create_capi_cluster_resources.go). Helm rendering used to
			// race the capi conversion webhook. Hook-level tests cover their
			// content; template tests only assert what helm still owns.
			cluster := f.KubernetesResource("Cluster", "d8-cloud-instance-manager", clusterName)
			Expect(cluster.Exists()).To(BeFalse())

			healthCheck := f.KubernetesResource("MachineHealthCheck", "d8-cloud-instance-manager", fmt.Sprintf("%s-machine-health-check", clusterName))
			Expect(healthCheck.Exists()).To(BeFalse())

			controlPlane := f.KubernetesResource("DeckhouseControlPlane", "d8-cloud-instance-manager", fmt.Sprintf("%s-control-plane", clusterName))
			Expect(controlPlane.Exists()).To(BeTrue())

			capiDeploy := f.KubernetesResource("Deployment", "d8-cloud-instance-manager", "capi-controller-manager")
			Expect(capiDeploy.Exists()).To(BeTrue())
			Expect(capiDeploy.Field("spec.template.spec.containers.0.resources.requests.cpu").String()).To(Equal("10m"))
			Expect(capiDeploy.Field("spec.template.spec.containers.0.resources.requests.memory").String()).To(Equal("50Mi"))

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
  bootstrapTokens:
    worker: mytoken
    without-labels-and-taints: mytoken
    with-labels-only: mytoken
    with-taints-only: mytoken
    with-labels-and-taints: mytoken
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
  machineDeployments: {}
  instancePrefix: myprefix
  clusterMasterAddresses: ["10.0.0.1:6443", "10.0.0.2:6443", "10.0.0.3:6443"]
  kubernetesCA: myclusterca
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
    serializedLabels: ""
    serializedTaints: ""
    nodeCapacity:
      cpu: "2"
      memory: "2Gi"
    instanceClass:
      rootDiskSizeGb: 20
      sizingPolicy: s-c572-MSK1-S1-vDC1
      storageProfile: vHDD
      template: Ubuntu
      placementPolicy: policy
    nodeType: CloudEphemeral
    kubernetesVersion: "1.24"
    cri:
      type: "Containerd"
    cloudInstances:
      classReference:
        kind: VcdInstanceClass
        name: worker
      maxPerZone: 5
      minPerZone: 4
      zones:
      - zonea
      - zoneb
  - name: with-labels-only
    serializedLabels: "app=warp-drive-ai,environment=production"
    serializedTaints: ""
    nodeCapacity:
      cpu: "2"
      memory: "2Gi"
    instanceClass:
      rootDiskSizeGb: 20
      sizingPolicy: s-c572-MSK1-S1-vDC1
      storageProfile: vHDD
      template: catalog/Ubuntu
      placementPolicy: policy
    nodeType: CloudEphemeral
    kubernetesVersion: "1.24"
    cri:
      type: "Containerd"
    cloudInstances:
      classReference:
        kind: VcdInstanceClass
        name: worker
      maxPerZone: 5
      minPerZone: 4
      zones:
      - zonea
  - name: with-taints-only
    serializedLabels: ""
    serializedTaints: "b=v:NoExecute,a,d:NoExecute,c=v1:"
    nodeCapacity:
      cpu: "2"
      memory: "2Gi"
    instanceClass:
      rootDiskSizeGb: 20
      sizingPolicy: s-c572-MSK1-S1-vDC1
      storageProfile: vHDD
      template: catalog/Ubuntu
      placementPolicy: policy
    nodeType: CloudEphemeral
    kubernetesVersion: "1.24"
    cri:
      type: "Containerd"
    cloudInstances:
      classReference:
        kind: VcdInstanceClass
        name: worker
      maxPerZone: 5
      minPerZone: 4
      zones:
      - zonea
  - name: with-labels-and-taints
    serializedLabels: "app=warp-drive-ai,environment=production"
    serializedTaints: "b=v:NoExecute,a,d:NoExecute,c=v1:"
    nodeCapacity:
      cpu: "2"
      memory: "2Gi"
    instanceClass:
      rootDiskSizeGb: 20
      sizingPolicy: s-c572-MSK1-S1-vDC1
      storageProfile: vHDD
      template: catalog/Ubuntu
      placementPolicy: policy
    nodeType: CloudEphemeral
    kubernetesVersion: "1.24"
    cri:
      type: "Containerd"
    cloudInstances:
      classReference:
        kind: VcdInstanceClass
        name: worker
      maxPerZone: 5
      minPerZone: 4
      zones:
      - zonea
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
  bootstrapTokens:
    worker: mytoken
    worker-big: mytoken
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
  machineDeployments: {}
  instancePrefix: myprefix
  clusterMasterAddresses: ["10.0.0.1:6443", "10.0.0.2:6443", "10.0.0.3:6443"]
  kubernetesCA: myclusterca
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
    nodeCapacity:
      cpu: "2"
      memory: "2Gi"
    instanceClass:
      rootDiskSizeGb: 20
      sizingPolicy: s-c572-MSK1-S1-vDC1
      storageProfile: vHDD
      template: Ubuntu
      placementPolicy: policy
    nodeType: CloudEphemeral
    kubernetesVersion: "1.24"
    cri:
      type: "Containerd"
    cloudInstances:
      classReference:
        kind: VcdInstanceClass
        name: worker
      maxPerZone: 5
      minPerZone: 4
      zones:
      - zonea
      - zoneb
  - name: worker-big
    nodeCapacity:
      cpu: "2"
      memory: "2Gi"
    instanceClass:
      rootDiskSizeGb: 20
      sizingPolicy: s-c572-MSK1-S1-vDC1
      storageProfile: vHDD
      template: catalog/Ubuntu
      placementPolicy: policy
    nodeType: CloudEphemeral
    kubernetesVersion: "1.24"
    cri:
      type: "Containerd"
    cloudInstances:
      classReference:
        kind: VcdInstanceClass
        name: worker
      maxPerZone: 5
      minPerZone: 4
      zones:
      - zonea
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

				assertVCDCluster := func(f *Config) {
					secret := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "capi-user-credentials")
					Expect(secret.Exists()).To(BeTrue())
					Expect(secret.Field("data.username").String()).To(Equal("dXNlcg==")) // user
					Expect(secret.Field("data.password").String()).To(Equal("cGFzcw==")) // pass

					vcdCluster := f.KubernetesResource("VCDCluster", "d8-cloud-instance-manager", "app")
					Expect(vcdCluster.Exists()).To(BeTrue())
					Expect(vcdCluster.Field("spec.site").String()).To(Equal("https://localhost:5000"))
					Expect(vcdCluster.Field("spec.org").String()).To(Equal("org"))
					Expect(vcdCluster.Field("spec.ovdc").String()).To(Equal("dc"))
				}

				type mdParams struct {
					name         string
					templateName string
				}

				// MachineDeployment is created by the capi-machine-deployment controller, not helm.
				assertMachineDeploymentAndItsDeps := func(f *Config, d mdParams) {
					md := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", d.name)
					Expect(md.Exists()).To(BeFalse())

					secret := f.KubernetesResource("Secret", "d8-cloud-instance-manager", d.templateName)
					Expect(secret.Exists()).To(BeTrue())

					vcdTemplate := f.KubernetesResource("VCDMachineTemplate", "d8-cloud-instance-manager", d.templateName)
					Expect(vcdTemplate.Exists()).To(BeTrue())

					Expect(vcdTemplate.Field("spec.template.spec.diskSize").String()).To(Equal("21474836480"))
					Expect(vcdTemplate.Field("spec.template.spec.sizingPolicy").String()).To(Equal("s-c572-MSK1-S1-vDC1"))
					Expect(vcdTemplate.Field("spec.template.spec.placementPolicy").String()).To(Equal("policy"))
					Expect(vcdTemplate.Field("spec.template.spec.storageProfile").String()).To(Equal("vHDD"))
					Expect(vcdTemplate.Field("spec.template.spec.template").String()).To(Equal("Ubuntu"))

					Expect(vcdTemplate.Field("metadata.annotations.checksum/instance-class").String()).To(Equal("9a87428aa818245d4b86ee9438255d53e6ae2d8a76d43cfb1b7560a6f0eab02e"), "Prevent checksum changing")
				}
				//
				registrySecret := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "deckhouse-registry")
				Expect(registrySecret.Exists()).To(BeTrue())

				assertClusterResources(f, "app")

				assertVCDCluster(f)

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
				Expect(vcdTemplateWithCatalog.Exists()).To(BeTrue())
				Expect(vcdTemplateWithCatalog.Field("spec.template.spec.template").String()).To(Equal("Ubuntu"))
				Expect(vcdTemplateWithCatalog.Field("spec.template.spec.catalog").String()).To(Equal("catalog"))
			})
		})

		Context("DVP", func() {
			const nodeManagerDVP = `
internal:
  capiControllerManagerEnabled: true
  bootstrapTokens:
    worker: mytoken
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
  machineDeployments: {}
  instancePrefix: myprefix
  clusterMasterAddresses: ["10.0.0.1:6443", "10.0.0.2:6443", "10.0.0.3:6443"]
  kubernetesCA: myclusterca
  cloudProvider:
    type: dvp
    machineClassKind: ""
    capiClusterKind: "DeckhouseCluster"
    capiClusterAPIVersion: "infrastructure.cluster.x-k8s.io/v1alpha1"
    capiClusterName: "dvp"
    capiMachineTemplateKind: "DeckhouseMachineTemplate"
    capiMachineTemplateAPIVersion: "infrastructure.cluster.x-k8s.io/v1alpha1"
    dvp: {}
  nodeGroups:
    - cloudInstances:
        classReference:
          kind: DVPInstanceClass
          name: worker
        maxPerZone: 5
        minPerZone: 4
        zones:
          - default
      cri:
        type: Containerd
      instanceClass:
        rootDisk:
          image:
            kind: ClusterVirtualImage
            name: ubuntu-2204
          size: 50Gi
          storageClass: ceph-pool-r2-csi-rbd-immediate
        virtualMachine:
          bootloader: EFI
          cpu:
            coreFraction: 100%
            cores: 4
          memory:
            size: 8Gi
      kubelet:
        containerLogMaxFiles: 4
        containerLogMaxSize: 50Mi
        resourceReservation:
          mode: Auto
        topologyManager: {}
      kubernetesVersion: "1.32"
      manualRolloutID: ""
      name: worker
      nodeType: CloudEphemeral
      updateEpoch: "1746532947"
`
			BeforeEach(func() {
				f.ValuesSetFromYaml("global", globalValues)
				f.ValuesSet("global.modulesImages", GetModulesImages())
				f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerDVP)
				setBashibleAPIServerTLSValues(f)
				f.HelmRender()
			})
			It("Everything must render properly", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())

				type mdParams struct {
					name         string
					templateName string
				}

				// MachineDeployment is created by the capi-machine-deployment controller, not helm.
				assertMachineDeploymentAndItsDeps := func(f *Config, d mdParams) {
					md := f.KubernetesResource("MachineDeployment", "d8-cloud-instance-manager", d.name)
					Expect(md.Exists()).To(BeFalse())

					secret := f.KubernetesResource("Secret", "d8-cloud-instance-manager", d.templateName)
					Expect(secret.Exists()).To(BeTrue())

					dvpTemplate := f.KubernetesResource("DeckhouseMachineTemplate", "d8-cloud-instance-manager", d.templateName)
					Expect(dvpTemplate.Exists()).To(BeTrue())

					Expect(dvpTemplate.Field("spec.template.spec.bootDiskImageRef.kind").String()).To(Equal("ClusterVirtualImage"))
					Expect(dvpTemplate.Field("spec.template.spec.bootDiskImageRef.name").String()).To(Equal("ubuntu-2204"))
					Expect(dvpTemplate.Field("spec.template.spec.bootloader").String()).To(Equal("EFI"))
					Expect(dvpTemplate.Field("spec.template.spec.cpu.cores").String()).To(Equal("4"))
					Expect(dvpTemplate.Field("spec.template.spec.cpu.cpuFraction").String()).To(Equal("100%"))
					Expect(dvpTemplate.Field("spec.template.spec.memory").String()).To(Equal("8Gi"))
					Expect(dvpTemplate.Field("spec.template.spec.rootDiskSize").String()).To(Equal("50Gi"))
					Expect(dvpTemplate.Field("spec.template.spec.rootDiskStorageClass").String()).To(Equal("ceph-pool-r2-csi-rbd-immediate"))
					Expect(dvpTemplate.Field("spec.template.spec.vmClassName").String()).To(Equal("generic"))

					Expect(dvpTemplate.Field("metadata.annotations.checksum/instance-class").String()).To(Equal("2f66b46c3006bc0a32f70593543ee50385f2f4d405b541e17208dfbf27dd4fd9"), "Prevent checksum changing")
				}

				registrySecret := f.KubernetesResource("Secret", "d8-cloud-instance-manager", "deckhouse-registry")
				Expect(registrySecret.Exists()).To(BeTrue())

				assertClusterResources(f, "dvp")

				assertMachineDeploymentAndItsDeps(f, mdParams{
					name:         "myprefix-worker-8ced91ee",
					templateName: "worker-a6381073",
				})
			})
		})
	})
})

func verifyClusterAutoscalerDeploymentArgs(deployment object_store.KubeObject, mds ...object_store.KubeObject) error {
	args := deployment.Field("spec.template.spec.containers.0.args").AsStringSlice()

	nodesArgs := make([]string, 0)
	for _, arg := range args {
		if !strings.HasPrefix(arg, "--nodes") {
			continue
		}

		nodesArgs = append(nodesArgs, strings.Split(arg, ".")[1])
	}

	mdsNames := make([]string, 0, len(mds))
	for _, md := range mds {
		mdsNames = append(mdsNames, md.Field("metadata.name").String())
	}

	sort.Strings(nodesArgs)
	sort.Strings(mdsNames)
	equal := cmp.Equal(nodesArgs, mdsNames)
	if !equal {
		return fmt.Errorf("cluster-autoscaler args %+v are not equal to a list of MachineDeployment names %+v", nodesArgs, mdsNames)
	}

	return nil
}
