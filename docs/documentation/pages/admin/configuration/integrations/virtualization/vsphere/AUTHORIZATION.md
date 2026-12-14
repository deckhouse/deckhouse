---
title: Connection and authorization in VMware vSphere
permalink: en/admin/integrations/virtualization/vsphere/authorization.html
lang: en
---

## Environment requirements

The following prerequisites must be met for Deckhouse Platform to work correctly with VMware vSphere:

- Access to vCenter;
- A user account with the required set of privileges;
- Tags and tag categories created in vSphere;
- Networks with access to vCenter and the container image registry;
- Shared Datastore resources available on all ESXi hosts in use;
- vSphere version `7.x` or `8.x` with support for [`Online volume expansion`](https://github.com/kubernetes-sigs/vsphere-csi-driver/blob/v2.3.0/docs/book/features/volume_expansion.md#vsphere-csi-driver---volume-expansion);
- vCenter accessible from inside the cluster from the [master nodes](../../../../glossary.html#master-node);
- A configured Datacenter that includes the following objects:
  1. VirtualMachine template:
     - The [virtual machine image](../../../../glossary.html#vm-image) must use `Virtual machines with hardware version 15 or later`. This version is required for online resize support.
     - The image must include the `open-vm-tools` and `cloud-init` packages. For `cloud-init` versions earlier than 21.3, also install [`cloud-init-vmware-guestinfo`](https://github.com/vmware-archive/cloud-init-vmware-guestinfo#installation).
  1. Network:
     - The network must be available on all ESXi hosts where virtual machines are planned to be created.
  1. Datastore (one or more):
     - The Datastore must be connected to all ESXi hosts where virtual machines are planned to be created.
     - A tag from the category specified in the [`zoneTagCategory`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-zonetagcategory) parameter must be assigned to the Datastore (default: `k8s-zone`). This tag defines the zone.
     - All Cluster objects within the same zone must have access to all Datastore objects in that zone.
  1. Cluster:
     - All ESXi hosts in use must be added to the Cluster.
     - A tag from the category specified in the [`zoneTagCategory`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-zonetagcategory) parameter must be assigned to the Cluster (default: `k8s-zone`). This tag defines the zone.
     - Distributed Resource Scheduler (DRS) must be enabled in the Cluster. To check and enable DRS, refer to [Enabling DRS in vSphere Client](#enabling-drs-in-vsphere-client).
  1. Folder for the virtual machines being created:
     - You do not need to create the folder in advance. The installer creates it at the path from the [`vmFolderPath`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-vmfolderpath) parameter. The parent folders of this path must exist, the installer does not create them.
     - If the folder already exists, set [`vmFolderExists: true`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-vmfolderexists), otherwise the installation fails with the `The name '<FOLDER>' already exists` error.
     - More than one Deckhouse Platform cluster cannot be placed in the same folder.
  1. Role:
     - The role must include the required [set of privileges](/modules/cloud-provider-vsphere/environment.html#list-of-required-privileges).
  1. User:
     - The user must be assigned the role specified in the previous item.
- A tag from the category specified in the [`regionTagCategory`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-regiontagcategory) parameter must be assigned to the created Datacenter (default: `k8s-region`). This tag defines the region.

## Virtual machine template

Deckhouse Platform creates node virtual machines by cloning a prepared template.

### Virtual machine image requirements

To create a virtual machine template (`Template`), it is recommended to use a ready-made cloud image/OVA file provided by the OS vendor:

- [Ubuntu](https://cloud-images.ubuntu.com/)
- [Debian](https://cloud.debian.org/images/cloud/)
- [CentOS](https://cloud.centos.org/)
- [Rocky Linux](https://rockylinux.org/alternative-images/) ("Generic Cloud / OpenStack" section)

{% alert %}
If no ready-made cloud image is available, request an image or OVA file from the OS vendor.
{% endalert %}

{% alert level="warning" %}
The provider supports working with only one disk in the virtual machine template. Make sure the template contains only one disk.
{% endalert %}

### Preparing the virtual machine image

Deckhouse Platform uses `cloud-init` to configure the virtual machine after startup.

{% alert level="warning" %}
Disable VMware Guest OS Customization (and any vApp/OS customization mechanisms, if applicable in your setup) for the template and the cluster virtual machines. DP performs the initial node configuration via `cloud-init` (VMware GuestInfo datasource). Enabled customization can conflict with `cloud-init` and lead to incorrect node initialization.
{% endalert %}

To prepare `cloud-init` and the virtual machine image, follow these steps:

1. Install the required packages:

   For Ubuntu or Debian, install the packages from the distribution repository:

   ```shell
   sudo apt-get update
   sudo apt-get install -y open-vm-tools cloud-init
   ```

   For `cloud-init` versions earlier than 21.3, also install the [VMware GuestInfo datasource](https://github.com/vmware-archive/cloud-init-vmware-guestinfo#installation).
   In version 21.3 and later, it is included in `cloud-init`.

1. Make sure that `datasource_list` in `/etc/cloud/cloud.cfg` or `/etc/cloud/cloud.cfg.d/` does not exclude the VMware datasource. In `cloud-init` version 21.3 and later, it is named `VMware`. Earlier versions with the separately installed datasource use `VMwareGuestInfo`.

1. Make sure the `system_info.default_user` parameter is specified in `/etc/cloud/cloud.cfg`. It is required to add an SSH key when the virtual machine starts.

1. Before creating the virtual machine template, reset the `cloud-init` identifiers and state using the following commands:

   ```shell
   sudo truncate -s 0 /etc/machine-id
   sudo ln -sf /etc/machine-id /var/lib/dbus/machine-id
   ```

1. Clear `cloud-init` event logs:

   ```shell
   sudo cloud-init clean --logs --seed
   ```

On a test virtual machine created from the prepared image, check that initial configuration has completed:

```shell
cloud-init status --wait
```

If configuration completes successfully, the command prints `status: done`.

{% alert %}
The separate `kubernetes-data` disk that the platform creates for every master node has the `eagerZeroedThick` type. The VM Storage Policy configured in vSphere may change the type of [virtual machine disks](../../../../glossary.html#vm-disk).
Virtual disk types are described in the ["About Virtual Disk Provisioning Policies"](https://techdocs.broadcom.com/us/en/vmware-cis/vsphere/vsphere/8-0/vsphere-single-host-management-vmware-host-client-8-0/virtual-machine-management-with-the-vsphere-host-client-vSphereSingleHostManagementVMwareHostClient/configuring-virtual-machines-in-the-vsphere-host-client-vSphereSingleHostManagementVMwareHostClient/virtual-disk-configuration-vSphereSingleHostManagementVMwareHostClient/about-virtual-disk-provisioning-policies-vSphereSingleHostManagementVMwareHostClient.html) section of the VMware documentation.
{% endalert %}

{% alert %}
The platform sets the network configuration of master nodes, and of CloudPermanent nodes with static addresses, for the interface named `ens192`. The additional interfaces of master nodes are configured under the names `ens224`, `ens256`, and so on. Make sure the network interfaces in the OS image get these names.
{% endalert %}

### Preparing the template in vSphere Client

Once the image is ready, do the following in vSphere Client:

1. Import the operating system image. Select a Datacenter or a Cluster, open "ACTIONS" → "Deploy OVF Template..." and specify the OVA file provided by the OS vendor.

   ![Preparing the template, step 1](../../../../images/cloud-provider-vsphere/vm-template-setup/deploy-ovf-template.png)

1. Check the parameters of the resulting virtual machine. On the "Summary" tab, the "Compatibility" row of the "VM Hardware" panel shows the hardware version, and the device list shows the attached disks. Hardware version 15 or later and a single disk are required.

   ![Preparing the template, step 2](../../../../images/cloud-provider-vsphere/vm-template-setup/vm-hardware-compatibility.png)

1. If the hardware version is lower than 15, upgrade it. Power off the virtual machine and open "ACTIONS" → "Compatibility" → "Upgrade VM Compatibility...". The item is unavailable for a running machine. To schedule the upgrade for the next power off, use "Schedule VM Compatibility Upgrade...".

   ![Preparing the template, step 3](../../../../images/cloud-provider-vsphere/vm-template-setup/upgrade-vm-compatibility.png)

1. Convert the virtual machine to a template. Open "ACTIONS" → "Template" → "Convert to Template". The `template` parameter accepts both a template and a powered off virtual machine.

   ![Preparing the template, step 4](../../../../images/cloud-provider-vsphere/vm-template-setup/convert-to-template.png)

### Replacing the OS image

Deckhouse Platform creates nodes by cloning a virtual machine template. The template contains the OS image and the prepared environment, so switching to another OS requires a new template.

To replace the node OS image, complete the following steps:

1. Prepare a new template by following the [Preparing the template in vSphere Client](#preparing-the-template-in-vsphere-client) procedure. Give it a name that differs from the previous template name, for example `ubuntu-24-04-new`.

1. Specify the path to the new template relative to the Datacenter in the configuration of the required node group:

   | Node type | Resource | Parameter |
   | --- | --- | --- |
   | `CloudEphemeral` | VsphereInstanceClass referenced by the NodeGroup | [`spec.template`](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass-v1-spec-template) |
   | Master nodes | VsphereClusterConfiguration | [`masterNodeGroup.instanceClass.template`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-masternodegroup-instanceclass-template) |
   | `CloudPermanent` | VsphereClusterConfiguration | [`nodeGroups[].instanceClass.template`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nodegroups-instanceclass-template) |

1. Apply the changes and verify that replacement has completed by following [How do I replace the OS image in a cloud cluster?](../../../../faq.html#how-do-i-replace-the-os-image-in-a-cloud-cluster). After `template` changes in VsphereInstanceClass, the platform automatically recreates `CloudEphemeral` nodes. To recreate master nodes and `CloudPermanent` nodes, run `dhctl converge` after completing the preliminary steps from that procedure.

## Connecting to vCenter

The platform uses a vCenter account to create nodes and manage vSphere resources. Configure the connection in the [VsphereClusterConfiguration](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration) resource:

1. Prepare a vCenter account and [assign it a role](#creating-and-assigning-a-role-in-vsphere-client) with the required privileges.

1. Open the connection settings. For a new cloud cluster, add the `provider` section to VsphereClusterConfiguration in the installation configuration file. For an existing cloud cluster, open VsphereClusterConfiguration with the following command:

   ```shell
   d8 system edit provider-cluster-configuration
   ```

1. Set the vCenter address and credentials in [`provider.server`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-provider-server), [`provider.username`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-provider-username), and [`provider.password`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-provider-password) in VsphereClusterConfiguration:

   ```yaml
   provider:
     server: "<VCENTER_FQDN>"
     username: "<USERNAME>@<DOMAIN>"
     password: "<PASSWORD>"
   ```

   Replace `<VCENTER_FQDN>` with the vCenter domain name, and replace `<USERNAME>`, `<DOMAIN>`, and `<PASSWORD>` with the vCenter account username, domain, and password.

   {% alert level="warning" %}
   Always specify the username together with the domain, for example `username@vsphere.local`.
   {% endalert %}

1. Configure certificate verification before saving the changes. If the vCenter certificate is signed by a custom or enterprise certificate authority, add its certificate chain by following the [vCenter TLS certificate verification](#vcenter-tls-certificate-verification) procedure. Save the configuration. When preparing a new cloud cluster, use this file during installation. In an existing cluster, the module processes the saved connection settings.

1. Check module readiness after changing the settings in an existing cluster:

   ```shell
   d8 k get module cloud-provider-vsphere -o wide
   ```

   Wait for the module to enter the `Ready` state.

## vCenter TLS certificate verification

Deckhouse Platform connects to vCenter over TLS and verifies its certificate. If the vCenter certificate is issued by a custom or enterprise certificate authority, pass the certificate chain of that authority in the [`provider.caBundle`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-provider-cabundle) parameter. Certificate verification stays enabled in this case.

Specify the chain in PEM format. Both the installer, when creating master nodes and CloudPermanent nodes, and the platform components in the cluster use this parameter.

VsphereClusterConfiguration fragment:

```yaml
apiVersion: deckhouse.io/v1
kind: VsphereClusterConfiguration
layout: Standard
provider:
  server: '<SERVER>'
  username: '<USERNAME>@<DOMAIN>'
  password: '<PASSWORD>'
  caBundle: |
    -----BEGIN CERTIFICATE-----
    <CA_CERTIFICATE_CHAIN_IN_PEM_FORMAT>
    -----END CERTIFICATE-----
```

The [`provider.insecure: true`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-provider-insecure) parameter disables vCenter certificate verification. Do not set `caBundle` and `insecure: true` at the same time, Deckhouse Platform rejects such a configuration.

For the NSX-T connection, set the certificate chain in the [`nsxt.caBundle`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nsxt-cabundle) parameter of the VsphereClusterConfiguration resource. The [`nsxt.insecureFlag: true`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nsxt-insecureflag) parameter disables NSX-T certificate verification. Do not set `nsxt.caBundle` and `nsxt.insecureFlag: true` at the same time, Deckhouse Platform rejects such a configuration.

{% alert level="warning" %}
The [`csi-vsphere`](/modules/csi-vsphere/) module does not support the `caBundle` parameter and connects to vCenter either with certificate verification against the system certificate authorities or with the [`insecure`](/modules/csi-vsphere/configuration.html#parameters-insecure) parameter.
{% endalert %}

## vSphere configuration

To create nodes, the platform requires region and zone tags, Datastores available in these zones, DRS enabled, and an account with the required privileges. Configure the environment using vSphere Client or the `govc` CLI by following the corresponding instructions below.

### Creating tags and tag categories in vSphere Client

VMware vSphere does not have built-in concepts of a "region" or a "zone". The platform treats a Datacenter object as a region and a Cluster object as a zone and finds them by the assigned tags.

1. Open vSphere Client and go to "Menu" → "Tags & Custom Attributes" → "Tags".

   ![Creating tags and tag categories, step 1](../../../../images/cloud-provider-vsphere/tags-categories-setup/menu-tags-and-custom-attributes.png)

1. Open the "Categories" tab and click "NEW". Create a category for regions, for example `k8s-region`. Set "Tags Per Object" to "One tag" and specify the applicable object types, including Datacenter.

   ![Creating tags and tag categories, step 2](../../../../images/cloud-provider-vsphere/tags-categories-setup/create-category-region.png)

1. Create a second category for zones, for example `k8s-zone`, with the Host, Cluster, and Datastore object types. If a Datastore is used in several zones, set "Tags Per Object" to "Many tags" so that it can have the tags of all these zones.

   ![Creating tags and tag categories, step 3](../../../../images/cloud-provider-vsphere/tags-categories-setup/create-category-zone.png)

1. Go to the "Tags" tab and create at least one tag in the region category and one tag in the zone category (for example, `test-region`, `test-zone-1`).

   ![Creating tags and tag categories, step 4](../../../../images/cloud-provider-vsphere/tags-categories-setup/tags-list.png)

1. In the "Inventory" tab, select the target Datacenter, open the "Summary" panel, then choose "Actions" → "Tags & Custom Attributes" → "Assign Tag" and assign the region tag.
   In the same way, assign a zone tag to each Cluster where nodes will be created.

   ![Creating tags and tag categories, step 5.1](../../../../images/cloud-provider-vsphere/tags-categories-setup/datacenter-actions-assign-tag.png)
   ![Creating tags and tag categories, step 5.2](../../../../images/cloud-provider-vsphere/tags-categories-setup/assign-tag-to-datacenter.png)

### Enabling DRS in vSphere Client

Running the platform in a Cluster without DRS (Distributed Resource Scheduler) is not supported. When creating master nodes, CloudPermanent nodes, and CloudEphemeral nodes managed by Cluster API (CAPI), the platform does not specify an ESXi host, and vSphere chooses the host within the Cluster.

To check and enable DRS, follow these steps for each Cluster that has a zone tag assigned:

1. Open "Menu" → "Inventory" → "Hosts and Clusters" and select the Cluster object.

1. Go to the "Configure" tab and select "vSphere DRS" in the "Services" section. The right part of the window shows whether DRS is enabled.

1. If DRS is disabled, click "EDIT...", turn on the "vSphere DRS" toggle, and click "OK".

### Configuring Datastore in vSphere Client

{% alert level="warning" %}
For dynamic provisioning of PersistentVolume, the Datastore must be available on every ESXi host in the zone (shared datastore).
{% endalert %}

In the "Inventory" tab, select the Datastore, open the "Summary" panel, then choose "Actions" → "Tags & Custom Attributes" → "Assign Tag". Assign the Datastore the region tag of the Datacenter it belongs to and the zone tag of the Cluster whose hosts are connected to this Datastore. If the Datastore is connected to hosts of several Clusters, assign it the tags of all these zones.

![Creating tags and tag categories, step 6](../../../../images/cloud-provider-vsphere/tags-categories-setup/assign-tags-to-datastore.png)

To make sure the Datastore is connected to every ESXi host in the zone, open "Menu" → "Inventory" → "Storage", select the Datastore, and go to the "Hosts" tab. The list shows the hosts that have access to the Datastore.

![Checking Datastore availability](../../../../images/cloud-provider-vsphere/datastore-setup/datastore-hosts.png)

### Creating a virtual machine folder in vSphere Client

The installer creates the virtual machine folder at the path from the [`vmFolderPath`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-vmfolderpath) parameter. If the folder already exists, set [`vmFolderExists: true`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-vmfolderexists). The installer creates only the last folder of the path, so create the parent folders in advance, for example `dev` for the `dev/test` path.

To create the folder in advance, open "Menu" → "Inventory" → "Hosts and Clusters", select a Datacenter object in the list, then open "ACTIONS" → "New Folder" → "New VM and Template Folder..." and enter the name.

![Creating a virtual machine folder](../../../../images/cloud-provider-vsphere/vm-folder-setup/new-vm-and-template-folder.png)

### Creating a resource pool in vSphere Client

In every zone, the installer creates a resource pool named after the [`cloud.prefix`](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#clusterconfiguration-cloud-prefix) parameter of the ClusterConfiguration resource. If the [`baseResourcePool`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-baseresourcepool) parameter is set, the pool is created inside the pool it points to. The parent pool must exist, the installer does not create it. The same applies to the pool from the [`resourcePool`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nodegroups-instanceclass-resourcepool) parameter of a node group.

To create a pool, open "Menu" → "Inventory" → "Hosts and Clusters", select a Cluster object in the list, then open "ACTIONS" → "New Resource Pool..." and enter the name.

![Creating a resource pool](../../../../images/cloud-provider-vsphere/resource-pool-setup/new-resource-pool.png)

With [`useNestedResourcePool: false`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-usenestedresourcepool), the installer does not create a nested pool. Virtual machines are placed in the pool from the `resourcePool` parameter. If that parameter is not set, the machines are placed in the root pool of the Cluster.

### Creating and assigning a role in vSphere Client

Create a role for the Deckhouse Platform account and assign it to the vCenter root object.

1. Open "Menu" → "Administration". A separate vCenter management page opens, where the "Roles" item is in the left pane under "Access Control".

   ![Creating and assigning a role, step 1](../../../../images/cloud-provider-vsphere/role-setup/access-control-roles.png)

1. Click "NEW", enter a role name (for example, `deckhouse`), and add the privileges from the [list](/modules/cloud-provider-vsphere/environment.htmllist-of-required-privileges).

   ![Creating and assigning a role, step 2](../../../../images/cloud-provider-vsphere/role-setup/new-role-privileges.png)

1. Assign the role to the Deckhouse Platform account. Go to "Menu" → "Administration" → "Access Control" → "Global Permissions", click "ADD", select the user and the `deckhouse` role, and enable "Propagate to children".

   ![Creating and assigning a role, step 3](../../../../images/cloud-provider-vsphere/role-setup/add-global-permission.png)

### Installing govc

To continue configuring vSphere, install the [govc](https://github.com/vmware/govmomi/tree/master/govc#installation) CLI utility.

After installation, set the environment variables required to connect to `vCenter`.

{% alert level="warning" %}
Make sure to specify the username together with the domain, for example `username@domain.local`.
{% endalert %}

```shell
export GOVC_URL="https://<VCENTER_FQDN>"
export GOVC_USERNAME="<USERNAME>@<DOMAIN>"
export GOVC_PASSWORD="<PASSWORD>"
export GOVC_INSECURE=1
```

### Creating tags and tag categories with govc

VMware vSphere does not have built-in concepts of a "region" or a "zone". The platform treats a Datacenter object as a region and a Cluster object as a zone and finds them by the assigned tags.

Create tag categories with the following commands:

```shell
govc tags.category.create -d "Kubernetes Region" k8s-region
govc tags.category.create -m -d "Kubernetes Zone" k8s-zone
```

Create tags in each category. If you intend to use multiple "zones" (Cluster), create a tag for each one of them:

```shell
govc tags.create -d "Kubernetes Region" -c k8s-region test-region
govc tags.create -d "Kubernetes Zone Test 1" -c k8s-zone test-zone-1
govc tags.create -d "Kubernetes Zone Test 2" -c k8s-zone test-zone-2
```

Attach the "region" tag to Datacenter:

```shell
govc tags.attach -c k8s-region test-region "/<DATACENTER_NAME>"
```

Attach "zone" tags to the Cluster objects:

```shell
govc tags.attach -c k8s-zone test-zone-1 "/<DATACENTER_NAME>/host/<CLUSTER_NAME_1>"
govc tags.attach -c k8s-zone test-zone-2 "/<DATACENTER_NAME>/host/<CLUSTER_NAME_2>"
```

### Enabling DRS with govc

Enable DRS in each Cluster that has a zone tag assigned:

```shell
govc cluster.change -drs-enabled=true "/<DATACENTER_NAME>/host/<CLUSTER_NAME>"
```

### Datastore configuration with govc

{% alert level="warning" %}
For dynamic PersistentVolume provisioning, a Datastore must be available on each ESXi host in the zone (shared datastore).
{% endalert %}

Assign the "region" and "zone" tags to the Datastore objects to automatically create a StorageClass in the Kubernetes cluster:

```shell
govc tags.attach -c k8s-region test-region "/<DATACENTER_NAME>/datastore/<DATASTORE_NAME_1>"
govc tags.attach -c k8s-zone test-zone-1 "/<DATACENTER_NAME>/datastore/<DATASTORE_NAME_1>"

govc tags.attach -c k8s-region test-region "/<DATACENTER_NAME>/datastore/<DATASTORE_NAME_2>"
govc tags.attach -c k8s-zone test-zone-2 "/<DATACENTER_NAME>/datastore/<DATASTORE_NAME_2>"
```

### Creating and assigning a role with govc

{% alert %}
We've intentionally skipped User creation since there are many ways to authenticate a user in the vSphere.

The role described below includes the privileges from [the list of required privileges](#list-of-required-privileges) section. If you need a role with more specific privileges, contact Deckhouse Platform support.
{% endalert %}

Create a role with the required privileges:

{% offtopic title="govc command to create the role" %}

```shell
govc role.create deckhouse \
    Cns.Searchable \
    Datastore.AllocateSpace Datastore.Browse Datastore.FileManagement \
    Folder.Create Folder.Delete Folder.Move Folder.Rename \
    Global.GlobalTag Global.SystemTag \
    InventoryService.Tagging.AttachTag InventoryService.Tagging.CreateCategory \
    InventoryService.Tagging.CreateTag InventoryService.Tagging.DeleteCategory \
    InventoryService.Tagging.DeleteTag InventoryService.Tagging.EditCategory \
    InventoryService.Tagging.EditTag InventoryService.Tagging.ModifyUsedByForCategory \
    InventoryService.Tagging.ModifyUsedByForTag InventoryService.Tagging.ObjectAttachable \
    Network.Assign \
    Resource.AssignVMToPool Resource.CreatePool Resource.DeletePool Resource.EditPool Resource.RenamePool \
    StorageProfile.View \
    System.Anonymous System.Read System.View \
    VApp.ApplicationConfig VApp.AssignResourcePool VApp.AssignVM VApp.Create VApp.Delete \
    VApp.ExtractOvfEnvironment VApp.Import VApp.InstanceConfig VApp.PowerOff VApp.PowerOn VApp.ResourceConfig \
    VirtualMachine.Config.AddExistingDisk VirtualMachine.Config.AddNewDisk VirtualMachine.Config.AddRemoveDevice \
    VirtualMachine.Config.AdvancedConfig VirtualMachine.Config.Annotation VirtualMachine.Config.CPUCount \
    VirtualMachine.Config.ChangeTracking VirtualMachine.Config.DiskExtend VirtualMachine.Config.DiskLease \
    VirtualMachine.Config.EditDevice VirtualMachine.Config.ManagedBy VirtualMachine.Config.Memory \
    VirtualMachine.Config.QueryUnownedFiles VirtualMachine.Config.RawDevice VirtualMachine.Config.ReloadFromPath \
    VirtualMachine.Config.RemoveDisk VirtualMachine.Config.Rename VirtualMachine.Config.ResetGuestInfo \
    VirtualMachine.Config.Resource VirtualMachine.Config.Settings VirtualMachine.Config.SwapPlacement \
    VirtualMachine.Config.UpgradeVirtualHardware \
    VirtualMachine.GuestOperations.Query \
    VirtualMachine.Interact.AnswerQuestion VirtualMachine.Interact.DeviceConnection \
    VirtualMachine.Interact.GuestControl VirtualMachine.Interact.PowerOff VirtualMachine.Interact.PowerOn \
    VirtualMachine.Interact.Reset VirtualMachine.Interact.SetCDMedia VirtualMachine.Interact.ToolsInstall \
    VirtualMachine.Inventory.Create VirtualMachine.Inventory.CreateFromExisting VirtualMachine.Inventory.Delete \
    VirtualMachine.Inventory.Move \
    VirtualMachine.Provisioning.Clone VirtualMachine.Provisioning.Customize VirtualMachine.Provisioning.DeployTemplate \
    VirtualMachine.Provisioning.GetVmFiles VirtualMachine.Provisioning.PutVmFiles VirtualMachine.Provisioning.ReadCustSpecs \
    VirtualMachine.State.CreateSnapshot VirtualMachine.State.RemoveSnapshot VirtualMachine.State.RenameSnapshot
```

{% endofftopic %}

{% alert level="warning" %}
Make sure to specify the username together with the domain, for example `username@domain.local`.
{% endalert %}

Assign the `deckhouse` role to the platform account on the vCenter root object (`/`):

```shell
govc permissions.set -principal <USERNAME>@vsphere.local -role deckhouse /
```

Replace `<USERNAME>` with the platform account username. If the account belongs to another domain, replace `vsphere.local` with that domain name.

{% alert level="info" %}
The detailed list of required privileges, their UI and API names, and their purpose is provided in the [List of required privileges](#list-of-required-privileges) section.
{% endalert %}

### Choosing the object for role assignment

Assign the role on the vCenter root object rather than on the folder with the cluster virtual machines. The platform components access objects outside that folder:

- The CSI driver determines volume topology by the ESXi hosts a Datastore is connected to, and reads Cluster and Host objects for that.
- The CSI driver and the resource discovery component query volumes from the CNS (Container Native Storage) service, which needs the `Cns.Searchable` privilege.
- The installer creates a resource pool in the Cluster object and a folder in the Datacenter object, which needs the `Resource.CreatePool` and `Folder.Create` privileges.

The `Cns.Searchable`, `Resource.CreatePool`, and `Folder.Create` privileges are part of the [list of required privileges](#list-of-required-privileges).

If you assign the role only on the folder with the virtual machines, the account gets no privileges on the Datacenter, Cluster, and Host objects. In that case, the CSI driver cannot determine volume topology, and the installer cannot create the resource pool and the virtual machine folder.

## List of required privileges

The role for the platform account includes the privileges listed below.

To create the role and assign it to a user, refer to [Creating and assigning a role in vSphere Client](#creating-and-assigning-a-role-in-vsphere-client) and [Creating and assigning a role with govc](#creating-and-assigning-a-role-with-govc).

A detailed list of privileges required for Deckhouse Platform to work in vSphere:

<table>
  <thead>
    <tr>
      <th>Privilege category in UI</th>
      <th>Privileges in UI</th>
      <th>Privileges in API</th>
      <th>Purpose in Deckhouse Platform</th>
    </tr>
  </thead>
  <tbody>
    <tr>
      <td>—</td>
      <td>— (assigned by default when creating a role)</td>
      <td>
        <code>System.Anonymous</code><br/>
        <code>System.Read</code><br/>
        <code>System.View</code>
      </td>
      <td>Basic access to vSphere Inventory objects required for all Deckhouse Platform vSphere integration components</td>
    </tr>
    <tr>
      <td>Cns</td>
      <td>Searchable</td>
      <td><code>Cns.Searchable</code></td>
      <td>Search and mapping of Container Native Storage objects when the CSI driver works with Kubernetes volumes</td>
    </tr>
    <tr>
      <td>Datastore</td>
      <td>
        Allocate space,<br/>
        Browse datastore,<br/>
        Low level file operations
      </td>
      <td>
        <code>Datastore.AllocateSpace</code><br/>
        <code>Datastore.Browse</code><br/>
        <code>Datastore.FileManagement</code>
      </td>
      <td>Disk provisioning when creating virtual machines and ordering PersistentVolume in the cluster</td>
    </tr>
    <tr>
      <td>Folder</td>
      <td>
        Create folder,<br/>
        Delete folder,<br/>
        Move folder,<br/>
        Rename folder
      </td>
      <td>
        <code>Folder.Create</code><br/>
        <code>Folder.Delete</code><br/>
        <code>Folder.Move</code><br/>
        <code>Folder.Rename</code>
      </td>
      <td>Grouping a Deckhouse Platform cluster in a single <code>Folder</code> in vSphere Inventory</td>
    </tr>
    <tr>
      <td>Global</td>
      <td>
        Global tag,<br/>
        System tag
      </td>
      <td>
        <code>Global.GlobalTag</code><br/>
        <code>Global.SystemTag</code>
      </td>
      <td>Access to global and system tags used by Deckhouse Platform when working with vSphere objects</td>
    </tr>
    <tr>
      <td>vSphere Tagging</td>
      <td>
        Assign or Unassign vSphere Tag,<br/>
        Assign or Unassign vSphere Tag on Object,<br/>
        Create vSphere Tag,<br/>
        Create vSphere Tag Category,<br/>
        Delete vSphere Tag,<br/>
        Delete vSphere Tag Category,<br/>
        Edit vSphere Tag,<br/>
        Edit vSphere Tag Category,<br/>
        Modify UsedBy Field for Category,<br/>
        Modify UsedBy Field for Tag
      </td>
      <td>
        <code>InventoryService.Tagging.AttachTag</code><br/>
        <code>InventoryService.Tagging.ObjectAttachable</code><br/>
        <code>InventoryService.Tagging.CreateTag</code><br/>
        <code>InventoryService.Tagging.CreateCategory</code><br/>
        <code>InventoryService.Tagging.DeleteTag</code><br/>
        <code>InventoryService.Tagging.DeleteCategory</code><br/>
        <code>InventoryService.Tagging.EditTag</code><br/>
        <code>InventoryService.Tagging.EditCategory</code><br/>
        <code>InventoryService.Tagging.ModifyUsedByForCategory</code><br/>
        <code>InventoryService.Tagging.ModifyUsedByForTag</code>
      </td>
      <td>Deckhouse Platform uses tags to identify the <code>Datacenter</code>, <code>Cluster</code>, and <code>Datastore</code> objects available to it, as well as to identify the virtual machines under its control</td>
    </tr>
    <tr>
      <td>Network</td>
      <td>Assign network</td>
      <td><code>Network.Assign</code></td>
      <td>Connecting networks and port groups to Deckhouse Platform cluster virtual machines</td>
    </tr>
    <tr>
      <td>Resource</td>
      <td>
        Assign virtual machine to resource pool,<br/>
        Create resource pool,<br/>
        Modify resource pool,<br/>
        Remove resource pool,<br/>
        Rename resource pool
      </td>
      <td>
        <code>Resource.AssignVMToPool</code><br/>
        <code>Resource.CreatePool</code><br/>
        <code>Resource.DeletePool</code><br/>
        <code>Resource.EditPool</code><br/>
        <code>Resource.RenamePool</code>
      </td>
      <td>Placement of Deckhouse Platform cluster virtual machines into the target resource pool and management of this pool</td>
    </tr>
    <tr>
      <td>VM Storage Policies (Profile-driven Storage Privileges in vSphere 7)</td>
      <td>View VM storage policies (Profile-driven storage view in vSphere 7)</td>
      <td><code>StorageProfile.View</code></td>
      <td>Viewing storage policies used when creating virtual machines and dynamically provisioning volumes in the cluster</td>
    </tr>
    <tr>
      <td>vApp</td>
      <td>
        Add virtual machine,<br/>
        Assign resource pool,<br/>
        Create,<br/>
        Delete,<br/>
        Import,<br/>
        Power Off,<br/>
        Power On,<br/>
        View OVF Environment,<br/>
        vApp application configuration,<br/>
        vApp instance configuration,<br/>
        vApp resource configuration
      </td>
      <td>
        <code>VApp.ApplicationConfig</code><br/>
        <code>VApp.AssignResourcePool</code><br/>
        <code>VApp.AssignVM</code><br/>
        <code>VApp.Create</code><br/>
        <code>VApp.Delete</code><br/>
        <code>VApp.ExtractOvfEnvironment</code><br/>
        <code>VApp.Import</code><br/>
        <code>VApp.InstanceConfig</code><br/>
        <code>VApp.PowerOff</code><br/>
        <code>VApp.PowerOn</code><br/>
        <code>VApp.ResourceConfig</code>
      </td>
      <td>Managing operations related to deployment and configuration of vApp and OVF templates used when creating virtual machines</td>
    </tr>
    <tr>
      <td>Virtual Machine > Change Configuration</td>
      <td>
        Add existing disk,<br/>
        Add new disk,<br/>
        Add or remove device,<br/>
        Advanced configuration,<br/>
        Set annotation,<br/>
        Change CPU count,<br/>
        Toggle disk change tracking,<br/>
        Extend virtual disk,<br/>
        Acquire disk lease,<br/>
        Modify device settings,<br/>
        Configure managedBy,<br/>
        Change Memory,<br/>
        Query unowned files,<br/>
        Configure Raw device,<br/>
        Reload from path,<br/>
        Remove disk,<br/>
        Rename,<br/>
        Reset guest information,<br/>
        Change resource,<br/>
        Change Settings,<br/>
        Change Swapfile placement,<br/>
        Upgrade virtual machine compatibility
      </td>
      <td>
        <code>VirtualMachine.Config.AddExistingDisk</code><br/>
        <code>VirtualMachine.Config.AddNewDisk</code><br/>
        <code>VirtualMachine.Config.AddRemoveDevice</code><br/>
        <code>VirtualMachine.Config.AdvancedConfig</code><br/>
        <code>VirtualMachine.Config.Annotation</code><br/>
        <code>VirtualMachine.Config.CPUCount</code><br/>
        <code>VirtualMachine.Config.ChangeTracking</code><br/>
        <code>VirtualMachine.Config.DiskExtend</code><br/>
        <code>VirtualMachine.Config.DiskLease</code><br/>
        <code>VirtualMachine.Config.EditDevice</code><br/>
        <code>VirtualMachine.Config.ManagedBy</code><br/>
        <code>VirtualMachine.Config.Memory</code><br/>
        <code>VirtualMachine.Config.QueryUnownedFiles</code><br/>
        <code>VirtualMachine.Config.RawDevice</code><br/>
        <code>VirtualMachine.Config.ReloadFromPath</code><br/>
        <code>VirtualMachine.Config.RemoveDisk</code><br/>
        <code>VirtualMachine.Config.Rename</code><br/>
        <code>VirtualMachine.Config.ResetGuestInfo</code><br/>
        <code>VirtualMachine.Config.Resource</code><br/>
        <code>VirtualMachine.Config.Settings</code><br/>
        <code>VirtualMachine.Config.SwapPlacement</code><br/>
        <code>VirtualMachine.Config.UpgradeVirtualHardware</code>
      </td>
      <td>Managing the lifecycle of Deckhouse Platform cluster virtual machines</td>
    </tr>
    <tr>
      <td>Virtual Machine > Edit Inventory</td>
      <td>
        Create new,<br/>
        Create from existing,<br/>
        Remove,<br/>
        Move
      </td>
      <td>
        <code>VirtualMachine.Inventory.Create</code><br/>
        <code>VirtualMachine.Inventory.CreateFromExisting</code><br/>
        <code>VirtualMachine.Inventory.Delete</code><br/>
        <code>VirtualMachine.Inventory.Move</code>
      </td>
      <td>Creating, deleting, and moving Deckhouse Platform cluster virtual machines in vSphere Inventory</td>
    </tr>
    <tr>
      <td>Virtual Machine > Guest Operations</td>
      <td>Guest Operation Queries</td>
      <td><code>VirtualMachine.GuestOperations.Query</code></td>
      <td>Retrieving information from the guest operating system of virtual machines</td>
    </tr>
    <tr>
      <td>Virtual Machine > Interaction</td>
      <td>
        Answer question,<br/>
        Device connection,<br/>
        Guest operating system management by VIX API,<br/>
        Power Off,<br/>
        Power On,<br/>
        Reset,<br/>
        Configure CD media,<br/>
        Install VMware Tools
      </td>
      <td>
        <code>VirtualMachine.Interact.AnswerQuestion</code><br/>
        <code>VirtualMachine.Interact.DeviceConnection</code><br/>
        <code>VirtualMachine.Interact.GuestControl</code><br/>
        <code>VirtualMachine.Interact.PowerOff</code><br/>
        <code>VirtualMachine.Interact.PowerOn</code><br/>
        <code>VirtualMachine.Interact.Reset</code><br/>
        <code>VirtualMachine.Interact.SetCDMedia</code><br/>
        <code>VirtualMachine.Interact.ToolsInstall</code>
      </td>
      <td>Managing virtual machine power state, device connections, and interaction with the guest operating system</td>
    </tr>
    <tr>
      <td>Virtual Machine > Provisioning</td>
      <td>
        Clone virtual machine,<br/>
        Customize guest,<br/>
        Deploy template,<br/>
        Allow virtual machine download,<br/>
        Allow virtual machine files upload,<br/>
        Read customization specifications
      </td>
      <td>
        <code>VirtualMachine.Provisioning.Clone</code><br/>
        <code>VirtualMachine.Provisioning.Customize</code><br/>
        <code>VirtualMachine.Provisioning.DeployTemplate</code><br/>
        <code>VirtualMachine.Provisioning.GetVmFiles</code><br/>
        <code>VirtualMachine.Provisioning.PutVmFiles</code><br/>
        <code>VirtualMachine.Provisioning.ReadCustSpecs</code>
      </td>
      <td>Cloning virtual machine templates, customizing them, and deploying them when creating Deckhouse Platform cluster nodes</td>
    </tr>
    <tr>
      <td>Virtual Machine > Snapshot Management</td>
      <td>
        Create snapshot,<br/>
        Remove Snapshot,<br/>
        Rename Snapshot
      </td>
      <td>
        <code>VirtualMachine.State.CreateSnapshot</code><br/>
        <code>VirtualMachine.State.RemoveSnapshot</code><br/>
        <code>VirtualMachine.State.RenameSnapshot</code>
      </td>
      <td>Managing snapshots of virtual machines and volumes in scenarios where this functionality is used by platform components</td>
    </tr>
  </tbody>
</table>

## Checking privileges

When provisioning a volume, the CSI driver checks whether the account has the `Datastore.FileManagement` and `System.Read` privileges on the Datastore. The driver does not use a Datastore without these privileges. The platform still creates a StorageClass for it, but provisioning a PersistentVolume through this StorageClass fails.

{% alert level="warning" %}
If the cluster is running but PersistentVolume provisioning fails despite the account having the required privileges, check the [`provider.username`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-provider-username) parameter. Specify the username together with the domain, for example `username@vsphere.local`. The CSI driver requires the fully qualified account name to check its Datastore privileges.
{% endalert %}

If provisioning a PersistentVolume through the StorageClass of a tagged Datastore fails, check which role is assigned to the account on this Datastore:

```shell
govc permissions.ls "/<DATACENTER_NAME>/datastore/<DATASTORE_NAME>"
```

Then check that this role contains the `Datastore.FileManagement` privilege:

```shell
govc role.ls "<ROLE_NAME>"
```

Replace `<ROLE_NAME>` with the role name from the output of the previous command, for example `deckhouse`.

Roles assigned to the account on an object can also be viewed in vSphere Client. Select the object, open the "Permissions" tab, and find the account in the list. The "Defined In" column shows the object the permission is defined on. The "Global Permission" value means the permission is assigned globally.

![Viewing permissions on an object](../../../../images/cloud-provider-vsphere/permissions-check/datastore-permissions.png)
