---
title: Hybrid cluster with vSphere
permalink: en/admin/integrations/hybrid/vsphere-hybrid.html
lang: en
search: hybrid with vSphere
description: Preparation for hybrid integration with VMware vSphere in Deckhouse Platform.
---

The following describes the process of adding nodes from vSphere to an existing static Deckhouse Platform cluster.

Integration with vSphere uses the [`cloud-provider-vsphere`](/modules/cloud-provider-vsphere/) module. It provides interaction between Deckhouse Platform and vCenter, retrieval of information about virtual machines, work with placement parameters, and integration with vSphere infrastructure capabilities.

This section describes two ways to add nodes:

- **Automatic node creation in vSphere**. Deckhouse Platform creates virtual machines through the vSphere API. Virtual machine parameters are defined by the [VsphereInstanceClass](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass) resource, and the required number of nodes and placement zones are defined by the [NodeGroup](/modules/node-manager/cr.html#nodegroup) resource with the [`CloudEphemeral`](../../../architecture/cluster-and-infrastructure/node-management/cloud-ephemeral-nodes.html) type.
- **Connecting manually created nodes through a [bootstrap script](../../../glossary.html#bootstrap-script)**. A virtual machine is created by the user in advance and connected to the cluster using the Deckhouse Platform bootstrap script. This scenario uses the [NodeGroup](/modules/node-manager/cr.html#nodegroup) resource with the [`CloudStatic`](../../../architecture/cluster-and-infrastructure/node-management/cloud-static-nodes.html) type.

## Prerequisites for vSphere

Before you begin, make sure that the following conditions are met:

- The cluster was created with the [`clusterType: Static`](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#clusterconfiguration-clustertype) parameter.
- [Network connectivity](./overview.html#general-network-requirements) is configured between the network of [static nodes](../../../glossary.html#static-node) and the network of virtual machines in vSphere.
- vSphere nodes added to the cluster have access to the Kubernetes API, DNS, and the required addresses according to the [Network interaction](../../../reference/network_interaction.html) and [Network policy configuration](../../configuration/network/policy/configuration.html) sections.
- The requirements from the [Connection and authorization in VMware vSphere](../virtualization/vsphere/authorization.html) section are met:
  - Access to vCenter is configured.
  - The vSphere account with the required privileges is prepared.
  - A virtual machine template is prepared.
  - DRS is enabled in the Cluster where the nodes are created.
  - Networks, Datastore, region tags, and zone tags are configured.
- When using Cilium with workload traffic tunneling, the [`tunnelMode`](/modules/cni-cilium/configuration.html#parameters-tunnelmode) mode is selected according to the network connectivity between sites.

## Adding automatically created nodes

To connect an already running [static cluster](../../../glossary.html#static-cluster) to vCenter, use the [ModuleConfig](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#moduleconfig) resource of the [`cloud-provider-vsphere`](/modules/cloud-provider-vsphere/) module.

In the `spec.settings` parameter, specify access parameters for vCenter, network settings, region and zone tags, and SSH keys that will be added to the created virtual machines.

An example configuration and description of the available parameters are provided in the [Usage](/modules/cloud-provider-vsphere/usage.html) section and in the section describing the [module settings](/modules/cloud-provider-vsphere/configuration.html).

1. Create a file with ModuleConfig for the [`cloud-provider-vsphere`](/modules/cloud-provider-vsphere/) module. For example, `vsphere-mc.yaml`:

   ```yaml
   apiVersion: deckhouse.io/v1alpha1
   kind: ModuleConfig
   metadata:
     name: cloud-provider-vsphere
   spec:
     version: 2
     enabled: true
     settings:
       host: "<VCENTER_FQDN>"
       username: "<USERNAME>@<DOMAIN>"
       password: "<PASSWORD>"
       insecure: true
       vmFolderPath: "<FOLDER_PATH_UNDER_DATACENTER>"
       regionTagCategory: "<TAG_CATEGORY_FOR_REGION>"
       zoneTagCategory: "<TAG_CATEGORY_FOR_ZONE>"
       region: "<REGION_TAG_NAME_ON_DATACENTER>"
       zones:
         - "<ZONE_TAG_NAME_ON_CLUSTER>"
       internalNetworkNames:
         - "<PORT_GROUP_NAME_FOR_INTERNAL_IP>"
       sshKeys:
         - "<SSH_PUBLIC_KEY_ONE_LINE>"
   ```

   Parameter values:

   - `host` specifies the vCenter address.
   - `username`, `password` specify vSphere user credentials.
   - `insecure` disables verification of the vCenter TLS certificate.
   - `vmFolderPath` specifies the folder where virtual machines will be created.
   - `regionTagCategory`, `zoneTagCategory` specify region and zone tag categories.
   - `region` specifies the region tag.
   - `zones` specifies the list of zones where nodes can be created.
   - `internalNetworkNames` specifies the names of vSphere networks whose addresses the platform writes to the Node object as `InternalIP`. The network the created virtual machines connect to is set in the `mainNetwork` parameter of the VsphereInstanceClass resource.
   - `sshKeys` specifies the public SSH key that will be added to the created virtual machines. If the list contains several keys, only the first one is used.

   To keep vCenter TLS certificate verification enabled, set the [`caBundle`](/modules/cloud-provider-vsphere/configuration.html#parameters-cabundle) parameter with the certificate authority chain instead of the [`insecure`](/modules/cloud-provider-vsphere/configuration.html#parameters-insecure) parameter. For details, refer to the [vCenter TLS certificate verification](../virtualization/vsphere/authorization.html#vcenter-tls-certificate-verification) section.

1. Apply the module configuration:

   ```shell
   d8 k apply -f vsphere-mc.yaml
   ```

1. Wait for the `cloud-provider-vsphere` module to become ready:

   ```shell
   d8 k get module cloud-provider-vsphere -o wide
   ```

1. Create a file with the [VsphereInstanceClass](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass) and [NodeGroup](/modules/node-manager/cr.html#nodegroup) resources with the `nodeType: CloudEphemeral` value. For example, `vsphere-instance.yaml`:

   ```yaml
   apiVersion: deckhouse.io/v1
   kind: VsphereInstanceClass
   metadata:
     name: ephemeral
   spec:
     numCPUs: 2
     memory: 4096
     rootDiskSize: 40
     template: "<PATH_TO_TEMPLATE_FROM_DATACENTER>"
     mainNetwork: "<PORT_GROUP_NAME>"
     datastore: "<DATASTORE_PATH>"
   ---
   apiVersion: deckhouse.io/v1
   kind: NodeGroup
   metadata:
     name: ephemeral
   spec:
     nodeType: CloudEphemeral
     cloudInstances:
       classReference:
         kind: VsphereInstanceClass
         name: ephemeral
       maxPerZone: 1
       minPerZone: 1
       zones:
         - "<ZONE_TAG_NAME_ON_CLUSTER>"
     disruptions:
       approvalMode: Automatic
   ```

   Where:

   - [VsphereInstanceClass](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass) describes the parameters of the virtual machine that will be created in vSphere.
   - [NodeGroup](/modules/node-manager/cr.html#nodegroup) describes the [node group](../../../glossary.html#node-group) that Deckhouse Platform must maintain in the cluster.
   - `nodeType: CloudEphemeral` means that nodes will be created automatically through the [cloud provider](../../../glossary.html#cloud-provider).
   - `cloudInstances.classReference` points to VsphereInstanceClass.
   - `cloudInstances.zones` must contain zones from the `zones` list in ModuleConfig.

1. Apply the manifest:

   ```shell
   d8 k apply -f vsphere-instance.yaml
   ```

   After the manifest is applied, Deckhouse Platform will start creating a virtual machine in vSphere. After the virtual machine boots, `kubelet` will connect to the Kubernetes API, and the new node will appear in the cluster.

1. Check the node status:

   ```shell
   d8 k get nodes
   ```

   Example expected output:

   <!-- markdownlint-disable MD031 -->
   ```console
   NAME                             STATUS   ROLES                  AGE   VERSION
   static-master-0                  Ready    control-plane,master   1h    v1.33.10
   ephemeral-1ca02a5b-7588b-k89dc   Ready    ephemeral              10m   v1.33.10
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

1. If a virtual machine is not created, check the MachineDeployment, Machine objects and the logs of the `capv-controller-manager` controller that creates virtual machines in vSphere:

   ```shell
   d8 k -n d8-cloud-instance-manager get machinedeployments.cluster.x-k8s.io,machines.cluster.x-k8s.io -o wide
   d8 k -n d8-cloud-provider-vsphere logs deploy/capv-controller-manager --tail=200
   ```

   A new node group is created under Cluster API (CAPI). If the `status.engine` field of the group is `MCM`, check the `machinesets.machine.sapcloud.io` and `machines.machine.sapcloud.io` objects and the `deploy/machine-controller-manager` logs in the `d8-cloud-instance-manager` namespace instead.

   Also check the cluster events:

   ```shell
   d8 k get events -A --sort-by=.lastTimestamp | tail -n 100
   ```

## Adding manually created nodes through a bootstrap script

Before you begin, make sure that the following conditions are met:

- The [`cloud-provider-vsphere`](/modules/cloud-provider-vsphere/) module is enabled:

  ```shell
  d8 k get module cloud-provider-vsphere -o wide
  ```

- The `cloud-provider-vsphere` module components are in the `Running` state:

  ```shell
  d8 k -n d8-cloud-provider-vsphere get pods -o wide
  ```

- StorageClasses for vSphere have been created in the cluster:

  ```shell
  d8 k get sc
  ```

- A virtual machine that will be connected to the cluster has been created in vSphere.
- The virtual machine name in vSphere matches the hostname inside the operating system.
- The following parameters are set in the virtual machine advanced parameters in vSphere:

  ```text
  disk.EnableUUID = TRUE
  guestinfo.metadata = <BASE64_ENCODED_METADATA>
  guestinfo.metadata.encoding = base64
  ```

  The `guestinfo.metadata` parameter must contain the metadata configuration encoded in Base64. Example `metadata.json` file:

  ```json
  {
     "instance-id": "cloud-static-worker-0",
     "local-hostname": "cloud-static-worker-0",
     "public-keys-data": "<SSH_PUBLIC_KEY>",
     "network": {
       "version": 2,
       "ethernets": {
         "id0": {
           "match": {
             "driver": "vmxnet3"
           },
           "set-name": "ens192",
           "dhcp4": true
         }
       }
     }
   }
  ```

  Where:

  - `instance-id` specifies the virtual machine identifier.
  - `local-hostname` specifies the node hostname inside the operating system.
  - `public-keys-data` specifies the public SSH key for accessing the virtual machine.
  - `network` specifies network settings that will be applied inside the virtual machine.

  To get the value for the `guestinfo.metadata` parameter, run:

  ```shell
  METADATA_B64="$(base64 -w0 metadata.json)"
  echo "$METADATA_B64"
  ```

- The virtual machine is connected to the network specified in the [`internalNetworkNames`](/modules/cloud-provider-vsphere/configuration.html#parameters-internalnetworknames) parameter of the `cloud-provider-vsphere` module configuration.
- One of the package managers (`apt`/`apt-get`, `yum`, or `rpm`) for a supported OS is installed on the virtual machine.

1. Create a NodeGroup resource with the [CloudStatic node](../../../glossary.html#cloud-static-node) type:

   ```shell
   d8 k apply -f - <<EOF
   apiVersion: deckhouse.io/v1
   kind: NodeGroup
   metadata:
     name: cloud-static
   spec:
     nodeType: CloudStatic
   EOF
   ```

1. Make sure that the NodeGroup has been created and synchronized:

   ```shell
   d8 k get nodegroup cloud-static
   ```

   Example expected output:

   <!-- markdownlint-disable MD031 -->
   ```console
   NAME           TYPE          READY   NODES   UPTODATE   INSTANCES   DESIRED   MIN   MAX   STANDBY   STATUS   FENCING   AGE   SYNCED
   cloud-static   CloudStatic   0       0       0                                                                         1m    True
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

1. Get the [bootstrap script](../../../glossary.html#bootstrap-script) for the created NodeGroup:

   ```shell
   NODE_GROUP=cloud-static

   d8 k -n d8-cloud-instance-manager get secret manual-bootstrap-for-${NODE_GROUP} \
     -o jsonpath='{.data.bootstrap\.sh}' > bootstrap.b64
   ```

1. Copy the bootstrap script to the virtual machine being connected:

   ```shell
   scp bootstrap.b64 <USER>@<NODE_IP>:/tmp/bootstrap.b64
   ```

1. Connect to the virtual machine over SSH:

   ```shell
   ssh <USER>@<NODE_IP>
   ```

1. On the virtual machine, set permissions and run the bootstrap script:

   ```shell
   base64 -d /tmp/bootstrap.b64 > /tmp/bootstrap.sh
   chmod +x /tmp/bootstrap.sh

   sudo bash /tmp/bootstrap.sh
   ```

   After the bootstrap script is started, it will install the required components, configure the container runtime and `kubelet`, and connect the node to the cluster.

1. On the [master node](../../../glossary.html#master-node), check that the new node has appeared:

   ```shell
   d8 k get nodes
   ```

   Example expected output:

   <!-- markdownlint-disable MD031 -->
   ```console
   NAME                    STATUS   ROLES                  AGE   VERSION
   static-master-0         Ready    control-plane,master   1h    v1.33.10
   cloud-static-worker-0   Ready    cloud-static           5m    v1.33.10
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->
