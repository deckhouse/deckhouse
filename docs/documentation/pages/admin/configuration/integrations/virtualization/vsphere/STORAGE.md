---
title: Storage and load balancing in VMware vSphere
permalink: en/admin/integrations/virtualization/vsphere/load-balancing-and-storage.html
lang: en
---

## Networking

The primary network interface of every node connects to the network specified in the [`mainNetwork`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-masternodegroup-instanceclass-mainnetwork) parameter. Through this network, nodes reach vCenter and the container image registry, and, if no additional networks are connected, each other.

Prepare a network that meets the following requirements:

- It is available on every ESXi host where virtual machines are created.
- It provides DHCP unless node addresses are set statically.
- vCenter and the container image registry are reachable from it.

### Assigning static IP addresses to nodes

By default, nodes get their addresses over DHCP. Static addresses can be assigned to master nodes and CloudPermanent nodes. CloudEphemeral nodes, which are ordered through the [VsphereInstanceClass](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass) resource, get their addresses only over DHCP.

To assign static addresses to the nodes of a group, list them in the [`mainNetworkIPAddresses`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-masternodegroup-instanceclass-mainnetworkipaddresses) parameter of the group instance class. Addresses are assigned to nodes in list order. In a non-empty list, provide at least one address for each node in the group. If there are fewer addresses, infrastructure planning fails. If the list is empty or omitted, nodes obtain IP addresses through DHCP.

An example of static addressing for three master nodes:

```yaml
masterNodeGroup:
  replicas: 3
  instanceClass:
    numCPUs: 4
    memory: 8192
    template: dev/golden_image
    datastore: lun_1
    mainNetwork: k8s-msk-178
    mainNetworkIPAddresses:
    - address: 10.1.14.20/24
      gateway: 10.1.14.254
      nameservers:
        addresses:
        - 8.8.8.8
        - 8.8.4.4
    - address: 10.1.14.21/24
      gateway: 10.1.14.254
      nameservers:
        addresses:
        - 8.8.8.8
        - 8.8.4.4
    - address: 10.1.14.22/24
      gateway: 10.1.14.254
      nameservers:
        addresses:
        - 8.8.8.8
        - 8.8.4.4
```

A static address is assigned to the `ens192` interface. The requirement for the interface name in the OS image is given in [Preparing the virtual machine image](authorization.html#preparing-the-virtual-machine-image).

### Connecting nodes to additional networks

To separate part of the traffic from the primary network, for example BGP traffic, connect additional networks to the node virtual machines. Each additional network is connected to a separate network interface.

To connect nodes to additional networks, follow these steps:

1. List the paths to the additional networks in the `additionalNetworks` parameter of the node group instance class:

   - For master nodes, in the [`masterNodeGroup.instanceClass.additionalNetworks`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-masternodegroup-instanceclass-additionalnetworks) parameter.
   - For CloudPermanent nodes, in the [`nodeGroups.instanceClass.additionalNetworks`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nodegroups-instanceclass-additionalnetworks) parameter.
   - For CloudEphemeral nodes, in the [`additionalNetworks`](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass-v1-spec-additionalnetworks) parameter of the VsphereInstanceClass resource.

1. Specify the networks that hold the internal and external addresses of a node. To do this, list the network names in the [`internalNetworkNames`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-internalnetworknames) and [`externalNetworkNames`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-externalnetworknames) parameters. Based on these names, the platform writes the `InternalIP` and `ExternalIP` addresses to the Node object. These parameters take the name of the network, not its path.

1. If additional networks are connected to master nodes, set the subnet in the [`internalNetworkCIDR`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-internalnetworkcidr) parameter. Every master node gets the same static address from this subnet on all its additional interfaces, starting with the tenth address. The `internalNetworkCIDR` parameter is also required to create and update CloudPermanent nodes defined in the [`nodeGroups`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nodegroups) section.

1. If additional networks are connected to other nodes, enable DHCP in these networks. The platform assigns static addresses in additional networks only to master nodes. The platform enables DHCP on additional interfaces in an OS with netplan, for example Ubuntu, and on CloudEphemeral nodes managed by Cluster API (CAPI) in any OS. In other cases, configure the additional interfaces in the virtual machine template.

An example of a configuration where master nodes are connected to two networks:

```yaml
externalNetworkNames:
- net3-k8s
internalNetworkNames:
- K8S_3
internalNetworkCIDR: 172.16.2.0/24
masterNodeGroup:
  replicas: 3
  instanceClass:
    numCPUs: 4
    memory: 8192
    template: dev/golden_image
    datastore: lun_1
    mainNetwork: net3-k8s
    additionalNetworks:
    - K8S_3
```

After the cluster is installed, check that the `INTERNAL-IP` and `EXTERNAL-IP` columns show addresses from the networks specified in the [`internalNetworkNames`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-internalnetworknames) and [`externalNetworkNames`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-externalnetworknames) parameters:

```shell
d8 k get nodes -o wide
```

## Storage

The platform places the root disks of virtual machines on Datastores and provisions PersistentVolume volumes through CSI on CNS (Container Native Storage) disks.

A single Datastore can serve both purposes. When planning the free space, take both the node disks and the volumes into account.

Prepare a Datastore that meets the following requirements:

- It is connected to every ESXi host of the zone.
- It is tagged with a zone tag.
- It is available to the platform account. The CSI driver checks the privileges on every Datastore and excludes those where the privileges are insufficient.

For every Datastore tagged with a zone tag, the platform automatically creates a StorageClass. For a DatastoreCluster, StorageClasses are created only in the [legacy CSI driver mode](#enabling-the-legacy-csi-driver-mode).

To keep the platform from creating a StorageClass for particular Datastores, list their base StorageClass names in the [`exclude`](/modules/cloud-provider-vsphere/configuration.html#parameters-storageclass-exclude) parameter. It takes a list of names or regular expressions, each of which must match the base StorageClass name in full. A partial match is not taken into account. For example, the `slow-lun103` Datastore produces the `slow-lun103-c672a349` base StorageClass, so the `slow-lun103` value does not exclude it. The rules for StorageClass names are given in [Provisioning volumes with an SPBM storage policy](#provisioning-volumes-with-an-spbm-storage-policy).

Example configuration using ModuleConfig:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: cloud-provider-vsphere
spec:
  version: 2
  enabled: true
  settings:
    storageClass:
      exclude:
        - ".*-lun101-.*"
        - slow-lun103-c672a349
```

An exclusion removes both the base StorageClass and all StorageClasses with storage policies for that Datastore. The parameter does not exclude an individual StorageClass with a policy by its own name.

To set the default StorageClass, use the [`global.defaultClusterStorageClass`](/products/kubernetes-platform/documentation/v1/reference/api/global.html#parameters-defaultclusterstorageclass) global parameter.

### Configuring node root disks

To place the root disks of a node group on a specific Datastore, specify its path relative to the Datacenter in the [`datastore`](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass-v1-spec-datastore) parameter of the instance class. Set the disk size in the [`rootDiskSize`](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass-v1-spec-rootdisksize) parameter. If the size is not set, the disk of master nodes and CloudPermanent nodes is 50 GiB, and the disk of CloudEphemeral nodes is 20 GiB. If the size is smaller than the template disk size, creating the virtual machine fails.

An example of a node group with a separate Datastore and a larger root disk:

```yaml
nodeGroups:
- name: worker
  replicas: 2
  zones:
  - test-zone-1
  instanceClass:
    numCPUs: 4
    memory: 8192
    template: dev/golden_image
    mainNetwork: k8s-msk-178
    datastore: lun_1
    rootDiskSize: 50
```

### Datastore configuration

The platform creates a StorageClass only for the Datastores that have a tag of one of the zones listed in the [`zones`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-zones) parameter. A PersistentVolume cannot be provisioned on a Datastore without such a tag. Assign the Datastore the zone tag of the Cluster whose hosts are connected to this Datastore.

{% alert %}
You can also assign tags to a Datastore in vSphere Client as described in [Configuring Datastore in vSphere Client](authorization.html#configuring-datastore-in-vsphere-client). The steps below use `govc`.
{% endalert %}

{% alert level="warning" %}
For dynamic PersistentVolume provisioning, a Datastore must be available on each ESXi host in the zone (shared datastore).
{% endalert %}

Assign the tags. In the example below, two Datastores are tagged for different zones of the same region:

```shell
govc tags.attach -c k8s-region test-region /<DATACENTER_NAME>/datastore/<DATASTORE_NAME_1>
govc tags.attach -c k8s-zone test-zone-1 /<DATACENTER_NAME>/datastore/<DATASTORE_NAME_1>

govc tags.attach -c k8s-region test-region /<DATACENTER_NAME>/datastore/<DATASTORE_NAME_2>
govc tags.attach -c k8s-zone test-zone-2 /<DATACENTER_NAME>/datastore/<DATASTORE_NAME_2>
```

### Provisioning volumes with an SPBM storage policy

If SPBM (Storage Policy Based Management) storage policies are configured in vSphere, the platform discovers them and additionally creates a StorageClass for each combination of a Datastore and a policy. For vSphere to apply a policy to a volume, provision the PersistentVolume through the StorageClass whose name contains that policy.

The platform builds the name of the base StorageClass from the Datastore name. If the Datastore is in a folder, the folder names are prepended with hyphens. If the name contains characters other than Latin letters and digits, the platform converts it to a form valid in Kubernetes and appends a hash. Then the name is converted to lowercase. For example, the `lun_1` Datastore produces the `lun-1-e0cb9e0e` StorageClass, and the `vsanDatastore` Datastore produces the `vsandatastore` StorageClass.

The name of a StorageClass with a policy consists of the base StorageClass name and the policy name. The policy name is converted to lowercase, its spaces are replaced with hyphens, and the remaining characters except Latin letters, digits, hyphens, and dots are removed. For example, the `lun_1` Datastore and the `Gold Policy` policy produce the `lun-1-e0cb9e0e-gold-policy` StorageClass.

The following command lists the StorageClasses created by the platform:

```shell
d8 k get storageclass
```

For the platform to discover the policies, the vSphere account needs the `StorageProfile.View` privilege. It is part of the [list of required privileges](authorization.html#list-of-required-privileges), and creating a role is covered in the [Creating and assigning a role in vSphere Client](authorization.html#creating-and-assigning-a-role-in-vsphere-client) section.

The [`cloud-provider-vsphere`](/modules/cloud-provider-vsphere/) module applies policies to volumes. The exception is the legacy CSI driver mode, in which StorageClasses with policy names are created, but the policy is not applied to volumes. StorageClasses are created for all vCenter storage policies, including the ones incompatible with the Datastore, and you cannot choose the policies in the module settings.

### Assigning a storage policy to node virtual machines

To assign an SPBM (Storage Policy Based Management) storage policy to master and CloudPermanent virtual machines, set the policy ID in the [`storagePolicyID`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-storagepolicyid) parameter of VsphereClusterConfiguration. The parameter applies to the virtual machine home directory on the Datastore. The platform does not assign this policy to the virtual machine disks. CloudEphemeral nodes do not use this parameter.

1. In vSphere Client, open "Menu" → "Policies and Profiles" → "VM Storage Policies" and select the required policy.

1. Copy the policy ID from the browser address bar. Find the `lvSelectedItemId` parameter and copy the value between `PbmRequirementStorageProfile:` and the first `%` character.

   ![List of storage policies](../../../../images/cloud-provider-vsphere/storage-policy-setup/vm-storage-policies.png)

   You can also list policy IDs with `govc`:

   ```shell
   govc storage.policy.ls "<POLICY_NAME>"
   ```

   Replace `<POLICY_NAME>` with the policy name from the "VM Storage Policies" list, for example `vSAN Default Storage Policy`.

1. Open the vSphere cluster configuration:

   ```shell
   d8 system edit provider-cluster-configuration
   ```

1. Set `storagePolicyID` at the top level of the VsphereClusterConfiguration resource:

   ```yaml
   storagePolicyID: <POLICY_ID>
   ```

   Replace `<POLICY_ID>` with the ID you copied in the previous steps.

1. Save the configuration and run `dhctl converge` in the Deckhouse Platform installer container.

### Enabling the legacy CSI driver mode

By default, the CSI driver provisions volumes on CNS disks and supports expanding a volume without detaching it from the node (online resize). In the legacy mode, the previous driver version with FCD disks runs. In this mode, expanding without detaching the volume is unavailable, but the platform creates StorageClasses for DatastoreCluster objects.

To enable the legacy mode, add the [`compatibilityFlag`](/modules/cloud-provider-vsphere/configuration.html#parameters-storageclass-compatibilityflag) parameter with the `Legacy` value to the `cloud-provider-vsphere` module settings:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: cloud-provider-vsphere
spec:
  version: 2
  enabled: true
  settings:
    storageClass:
      compatibilityFlag: Legacy
```

When the mode changes, the platform deletes the StorageClasses created for the other driver version and creates StorageClasses for the selected version. PersistentVolume volumes are kept, but each volume is served only by the driver version that created it. To run both driver versions in the cluster at the same time, for example while moving volumes, use the `Migration` value. In this mode, StorageClasses are created only for the default driver version. All parameter values are given in the [`compatibilityFlag`](/modules/cloud-provider-vsphere/configuration.html#parameters-storageclass-compatibilityflag) description.

### Expanding a PersistentVolumeClaim

The platform supports resizing a PersistentVolume without detaching it from the node (online resize), starting with vSphere 7.0U2.

To expand a volume, change the requested size in the PersistentVolumeClaim:

```shell
d8 k -n <NAMESPACE> patch pvc <PVC_NAME> -p '{"spec":{"resources":{"requests":{"storage":"2Gi"}}}}'
```

No additional actions are required. Deckhouse Platform expands the volume in vSphere, and then `kubelet` expands the file system on the node the volume is attached to. You do not need to restart the workload.

During expansion, the `Resizing` and `FileSystemResizePending` conditions may appear in the PersistentVolumeClaim status. After `kubelet` expands the file system, both conditions are removed and the `status.capacity` parameter contains the new size. The command below prints the current volume size and the list of conditions:

```shell
d8 k -n <NAMESPACE> get pvc <PVC_NAME> \
  -o jsonpath='{.status.capacity.storage}{"\n"}{range .status.conditions[*]}{.type}={.status} {end}'
```

Example output after expansion has finished and no conditions are left in the status:

```console
2Gi
```

In the legacy CSI driver mode, a volume is expanded only while it is detached from the node. If the volume is attached, `VolumeResizeFailed` warnings appear in the PersistentVolumeClaim events, for example with the `only supports offline expansion and volume is currently in-use` text. The following command prints the PersistentVolumeClaim events:

```shell
d8 k -n <NAMESPACE> get events --field-selector involvedObject.kind=PersistentVolumeClaim,involvedObject.name=<PVC_NAME>
```

To expand a volume in the legacy mode, follow these steps:

1. Stop the workload that uses the PersistentVolumeClaim, for example by scaling its replicas down to zero. Once the volume is detached from the node, the platform expands it in vSphere.

1. Wait for the `FileSystemResizePending` condition to appear in the PersistentVolumeClaim status. It means that the volume has already been expanded in vSphere, but the file system has not.

1. Start the workload again. Once the volume is attached to a node, `kubelet` expands the file system and removes the `Resizing` and `FileSystemResizePending` conditions from the status.

### Viewing volumes in vSphere Client

Volumes provisioned through CSI are shown in vSphere Client. Open "Menu" → "Inventory" → "Hosts and Clusters", select a Cluster object, go to the "Monitor" tab, and choose "Container Volumes" under "Cloud Native Storage". For every volume, the list shows the name, labels, Datastore, storage policy compliance ("Compliance Status"), availability ("Health Status"), and size.

![List of CNS volumes](../../../../images/cloud-provider-vsphere/cns-volumes/container-volumes.png)

The volume name in vSphere matches the PersistentVolume name in the cluster.

The icon to the left of the volume name opens the details panel. The "Kubernetes objects" tab shows the namespace, the PersistentVolumeClaim name and labels, and the workload that uses the volume.

![CNS volume details](../../../../images/cloud-provider-vsphere/cns-volumes/container-volume-details.png)

## Load balancing

To expose applications, use one of the following load balancing methods:

- Connect an external load balancer to forward incoming requests to the cluster frontend nodes.
- Configure MetalLB to allocate IP addresses to services of the `LoadBalancer` type from a specified range and advertise them over L2 or BGP.
- Configure NSX-T integration so that the platform creates load balancers for services of the `LoadBalancer` type in NSX-T. Prepare an IP address pool and a Tier-1 gateway for this method.

### Connecting an external load balancer

To connect an existing external load balancer to the cluster, complete the following steps:

1. List the frontend nodes and their addresses:

   ```shell
   d8 k get nodes -l node.deckhouse.io/group=<FRONTEND_NODE_GROUP> -o wide
   ```

   Replace `<FRONTEND_NODE_GROUP>` with the name of the group that contains the frontend nodes.

1. Make sure that the load balancer can reach the listed frontend node addresses through a vSphere network. The network must also allow return traffic from the nodes to the load balancer.

1. Add the frontend node addresses to the load balancer backend pool. Configure the listener, health checks, and frontend address according to the load balancer product documentation.

1. Configure the cluster entry point in the [`ingress-nginx`](/modules/ingress-nginx/) module. The Ingress controller receives traffic forwarded by the external load balancer. Its configuration is described in the [ALB with Ingress NGINX Controller](../../../configuration/network/ingress/alb/nginx.html) section.

1. Send a request through the load balancer and check that the corresponding Ingress resource receives traffic.

### Load balancing with MetalLB

If there is no external load balancer, use MetalLB. It assigns addresses to services of the `LoadBalancer` type and works in the L2 and BGP modes. The network requirements, the editions the modes are available in, and the configuration are covered in the [Load balancing with MetalLB](../../../configuration/network/ingress/nlb/metallb.html) section.

For the BGP mode, prepare the following:

- A dedicated network with DHCP through which the frontend nodes exchange traffic with the BGP routers.
- A second network interface on the frontend nodes, connected to this dedicated network as described in [Connecting nodes to additional networks](#connecting-nodes-to-additional-networks).
- IP addresses of the BGP routers, the autonomous system number (ASN) of the routers and the ASN of the cluster, and the range of addresses that the cluster announces.

### Load balancing with NSX-T

Deckhouse Platform configures NSX-T load balancers for services of the `LoadBalancer` type and allocates their addresses from an NSX-T pool. To configure this, prepare the NSX-T address, credentials for its API, the name of an existing IP address pool, and the path to an existing Tier-1 gateway.

In this example, the service exposes a web application on port `80` and forwards requests to the application's port `8080`. The application must be running in the cluster and have an `app` label that the service uses to select its workload.

1. Open [VsphereClusterConfiguration](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration) for editing:

   ```shell
   d8 system edit provider-cluster-configuration
   ```

1. Add the [`nsxt`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nsxt) section at the top level of VsphereClusterConfiguration:

   ```yaml
   nsxt:
     host: <NSXT_HOST>
     user: <NSXT_USERNAME>
     password: <NSXT_PASSWORD>
     defaultIpPoolName: <IP_POOL_NAME>
     tier1GatewayPath: <TIER1_GATEWAY_PATH>
     caBundle: |
       -----BEGIN CERTIFICATE-----
       <CA_CERTIFICATE_CHAIN_IN_PEM_FORMAT>
       -----END CERTIFICATE-----
   ```

   Replace the placeholders with values from your infrastructure:

   - Replace `<NSXT_HOST>` with the NSX-T server address in the [`host`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nsxt-host) parameter.
   - Replace `<NSXT_USERNAME>` and `<NSXT_PASSWORD>` with the NSX-T credentials in the [`user`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nsxt-user) and [`password`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nsxt-password) parameters.
   - Replace `<IP_POOL_NAME>` with the IP address pool name in the [`defaultIpPoolName`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nsxt-defaultippoolname) parameter.
   - Replace `<TIER1_GATEWAY_PATH>` with the Tier-1 gateway path in the [`tier1GatewayPath`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nsxt-tier1gatewaypath) parameter, for example `/infra/tier-1s/k8s-tier1`.
   - Replace `<CA_CERTIFICATE_CHAIN_IN_PEM_FORMAT>` with the CA certificate chain in PEM format in the [`caBundle`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nsxt-cabundle) parameter.

   If the NSX-T certificate is signed by a public certificate authority and passes system verification, omit `caBundle`.
   To disable certificate verification, set [`insecureFlag`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nsxt-insecureflag) to `true` instead of specifying `caBundle`.
   The platform rejects a non-empty `caBundle` set together with `insecureFlag: true`.

1. Save the changes and wait for the module to reach the `Ready` state:

   ```shell
   d8 k get module cloud-provider-vsphere
   ```

Example Service manifest:

```yaml
apiVersion: v1
kind: Service
metadata:
  name: web-loadbalancer
  namespace: <APPLICATION_NAMESPACE>
spec:
  type: LoadBalancer
  selector:
    app: <APPLICATION_LABEL>
  ports:
    - name: http
      port: 80
      targetPort: 8080
      protocol: TCP
```

Replace `<APPLICATION_NAMESPACE>` with the application namespace and `<APPLICATION_LABEL>` with the value of its workload's `app` label. Make sure that the application accepts HTTP requests on port `8080`, or change `targetPort` to its port.

1. Save the manifest to `loadbalancer-service.yaml`, create the service, and check the allocated address:

   ```shell
   d8 k apply -f loadbalancer-service.yaml
   d8 k -n <APPLICATION_NAMESPACE> get service web-loadbalancer
   ```

   Wait for an IP address to appear in the `EXTERNAL-IP` column. For the service in this example, the platform uses the pool from the [`defaultIpPoolName`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nsxt-defaultippoolname) parameter because the manifest has no `loadbalancer.vmware.io/class` annotation.

1. Check access to the application from a network that can reach the allocated address:

   ```shell
   curl http://<LOAD_BALANCER_IP>/
   ```

   Replace `<LOAD_BALANCER_IP>` with the address from the `EXTERNAL-IP` column. The application should return an HTTP response.

## CSI

The storage subsystem uses CNS disks by default, with support for online resizing.  
Legacy mode with FCD disks is also supported. The subsystem behavior is configured via the [`compatibilityFlag`](/modules/cloud-provider-vsphere/configuration.html#parameters-storageclass-compatibilityflag) parameter.

## Important information on PVC size expansion

Due to [specifics](https://github.com/kubernetes-csi/external-resizer/issues/44) of the CSI volume-resizer and vSphere API, after increasing a PVC size, you must perform the following steps:

1. On the node hosting the Pod, run `d8 k cordon <node_name>`.
1. Delete the Pod.
1. Ensure the resize operation completed successfully — the PVC **must not** have the `Resizing` condition.  
   > The `FileSystemResizePending` condition is not an issue.
1. On the node hosting the Pod, run `d8 k uncordon <node_name>`

## Datastore configuration

{% alert %}
You can also tag **Datastore** objects through the **VMware vSphere Client** — follow [Datastore configuration](authorization.html#configuring-datastore-in-vsphere-client) in the connection and authorization guide. The steps below use **`govc` only**.
{% endalert %}

{% alert level="warning" %}
For dynamic `PersistentVolume` provisioning, a `Datastore` must be available on **each** ESXi host (shared datastore).
{% endalert %}

For PersistentVolume to function correctly, the datastore must be accessible from all ESXi hosts.

Assign tags:

```shell
govc tags.attach -c k8s-region test-region /<DatacenterName>/datastore/<DatastoreName1>
govc tags.attach -c k8s-zone test-zone-1 /<DatacenterName>/datastore/<DatastoreName1>

govc tags.attach -c k8s-region test-region /<DatacenterName>/datastore/<DatastoreName2>
govc tags.attach -c k8s-zone test-zone-2 /<DatacenterName>/datastore/<DatastoreName2>
```
