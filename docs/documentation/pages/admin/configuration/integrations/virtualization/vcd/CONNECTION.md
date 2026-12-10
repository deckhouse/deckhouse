---
title: Connection and authorization in VMware Cloud Director
permalink: en/admin/integrations/virtualization/vcd/connection-and-authorization.html
---

## Resource preparation

{% alert level="warning" %}
The provider supports working with only one disk in the virtual machine template. Make sure the template contains only one disk.
{% endalert %}

To manage resources in VCD using the "Deckhouse Platform", the following resources must be configured in the system:

* Organization
* VirtualDataCenter
* vApp (for the "Standard" placement scheme)
* StoragePolicy
* SizingPolicy
* Network (for the "Standard" placement scheme)
* EdgeRouter
* Catalog

The Organization, VirtualDataCenter, StoragePolicy, SizingPolicy, EdgeRouter, and Catalog resources must be provided by your VMware Cloud Director service provider.

The Network (internal network) can be configured by your VMware Cloud Director service provider or by yourself. When using the "StandardWithNetwork" placement scheme, the network is created automatically. Below is a method for manually setting up an internal network.

### User permissions

For access to the VMware Cloud Director API, one of the following options is sufficient:

* The `Organization Administrator` role with the `Preserve All ExtraConfig Elements During OVF Import and Export` right. This option does not require configuring a separate role, but grants the user full administrative access to the organization.
* A custom role with the set of rights listed [below](#user-rights). This set is sufficient to create a cluster, provision nodes (including [CloudEphemeral](../../../../glossary.html#cloud-ephemeral-node) with static addressing and DHCP), and work with CSI disks and StorageClass without granting additional administrative rights.

In VMware Cloud Director, user permissions come from the role and from a **Rights Bundle** — a set of rights published to the organization. Add the `Preserve All ExtraConfig Elements During OVF Import and Export` right both to the role and to the organization's Rights Bundle.

{% alert level="warning" %}
Without the `Preserve All ExtraConfig Elements During OVF Import and Export` right in both the role and the organization's Rights Bundle, `userdata` is not passed to the virtual machines of ephemeral nodes.
{% endalert %}

To create a custom role, enable the rights as shown below. Right names match the VCD UI.

{: #user-rights .anchored}

1. In the "ACCESS CONTROL" and "ADMINISTRATION" sections, enable the following rights:

   * Organization → View: `View Organization Administrative Details`, `View vApp ACL`
   * User → Manage: `Manage user's own API token`
   * General → View: `View Certificates Library`, `Administrator View`, `View Quota Policy Capabilities`
   * General → Manage: `Administrator Control`

   ![User permissions, Access Control and Administration](../../../../images/cloud-provider-vcd/role-setup/access-control.png)

1. In the "COMPUTE" → "Organization VDC" section, enable all View rights and the following Manage rights:

   * `Edit Disk IOPS`
   * `Edit Tenant Kubernetes Policy`
   * `Change Owner`
   * `Create a Disk`
   * `Delete a Disk`
   * `Edit Disk Properties`
   * `Move a Disk`
   * `Create a Shared Disk`

   In the "Provider VDC" → View section, enable `Limited Provider VDC Storage Policy View` and `Limited Provider VDC View`:

   ![User permissions, Organization VDC](../../../../images/cloud-provider-vcd/role-setup/compute-organization-vdc.png)

1. In the "COMPUTE" → "vApp" section, enable the rights as shown in the screenshot. Make sure that `Preserve All ExtraConfig Elements During OVF Import and Export` is enabled. In the verified role, View includes `View Encryption Status of VMs and VM's disks` and `View VM metrics`; `View vApp Shadow VMs` and the other Preserve ExtraConfig options are not enabled:

   ![User permissions, vApp](../../../../images/cloud-provider-vcd/role-setup/compute-vapp.png)

1. In the "LIBRARIES" section, enable the following rights:

   * Catalog → View: `View Private and Shared Catalogs within Current Organization`, `View Shared Catalogs from Other Organizations` (to use images from shared catalogs)
   * Catalog → Manage: `Add a vApp from My Cloud`
   * Catalog Item → View: `View vApp Templates / Media`
   * Catalog Item → Manage: `Copy / Move a vApp Template / Media`, `Edit vApp Template / Media Properties`, `Add to My Cloud`

   In the "VMware Cloud Director Extension" → View section, enable `View Tenant Portal Plugin Information`:

   ![User permissions, Libraries](../../../../images/cloud-provider-vcd/role-setup/libraries.png)

1. In the "NETWORKING" section, enable the following rights:

   * Edge Gateway → View: `View Gateway`
   * Edge Gateway Services → View: all items
   * Edge Gateway Services → Manage: `Load Balancer Configure`, `NAT Configure`
   * IP Spaces → View: `View IP Spaces`
   * IP Spaces → Manage: `Allocate IP Spaces`, `Manage IP Spaces`
   * Organization VDC Network → View: `View Properties`
   * Organization VDC Network → Manage: `Edit Properties` (required to create networks in the organization)

   ![User permissions, Networking](../../../../images/cloud-provider-vcd/role-setup/networking.png)

1. In the "Provider Gateway Services" section, enable all View rights. In the "KubeClusterExtension" section, enable all View and Manage rights:

   ![User permissions, Provider Gateway and KubeClusterExtension](../../../../images/cloud-provider-vcd/role-setup/provider-gateway-kubecluster.png)

### Adding a network

{% alert level="info" %}
This instruction applies only to the "Standard" placement scheme.
{% endalert %}

1. Go to the "Networking" tab and click "NEW":

   ![Add network, step 1](../../../../images/cloud-provider-vcd/network-setup/Screenshot.png)

2. Select the desired "Data Center":

   ![Add network, step 2](../../../../images/cloud-provider-vcd/network-setup/Screenshot2.png)

3. In the "Network type" step, select "Routed":

   ![Add network, step 3](../../../../images/cloud-provider-vcd/network-setup/Screenshot3.png)

4. Connect the "EdgeRouter" to the network:

   ![Add network, step 4](../../../../images/cloud-provider-vcd/network-setup/Screenshot4.png)

5. Specify the network name and CIDR:

   ![Add network, step 5](../../../../images/cloud-provider-vcd/network-setup/Screenshot5.png)

6. Do not add "Static IP Pools" since DHCP will be used:

   ![Add network, step 6](../../../../images/cloud-provider-vcd/network-setup/Screenshot6.png)

7. Specify DNS server addresses:

   ![Add network, step 7](../../../../images/cloud-provider-vcd/network-setup/Screenshot7.png)

### DHCP setup

{% alert level="info" %}
This instruction applies only to the "Standard" placement scheme.
{% endalert %}

To dynamically provision nodes, enable the DHCP server for the internal network.

{% alert level="info" %}
We recommend reserving the beginning of the address range for system workloads (control plane, [frontend nodes](../../../../glossary.html#frontend-node), [system nodes](../../../../glossary.html#system-node)), and using the rest for the DHCP pool.  
For example, for a "/24" network, reserving 20 addresses for system workloads is sufficient.
{% endalert %}

1. Go to the "Networking" tab and open the created network:

   ![DHCP, step 1](../../../../images/cloud-provider-vcd/dhcp-setup/Screenshot.png)

2. In the opened window, select "IP Management" → "DHCP" → "Activate":

   ![DHCP, step 2](../../../../images/cloud-provider-vcd/dhcp-setup/Screenshot2.png)

3. In the "General settings" tab, configure parameters as shown in the example:

   ![DHCP, step 3](../../../../images/cloud-provider-vcd/dhcp-setup/Screenshot3.png)

4. Add a pool:

   ![DHCP, step 4](../../../../images/cloud-provider-vcd/dhcp-setup/Screenshot4.png)

5. Specify DNS server addresses:

   ![DHCP, step 5](../../../../images/cloud-provider-vcd/dhcp-setup/Screenshot5.png)

### Adding a vApp

{% alert level="info" %}
This instruction applies only to the "Standard" placement scheme.
{% endalert %}

1. Go to "Data Centers" → "vApps" → "NEW" → "New vApp":

   ![Add vApp, step 1](../../../../images/cloud-provider-vcd/application-setup/Screenshot.png)

2. Specify a name and enable the vApp:

   ![Add vApp, step 2](../../../../images/cloud-provider-vcd/application-setup/Screenshot2.png)

### Adding a network to a vApp

{% alert level="info" %}
This instruction applies only to the "Standard" placement scheme.
{% endalert %}

After creating the vApp, attach the created internal network to it.

1. Go to "Data Centers" → "vApps" and open the desired vApp:

   ![Add network to vApp, step 1](../../../../images/cloud-provider-vcd/network-in-vapp-setup/Screenshot.png)

2. Go to the "Networks" tab and click "NEW":

   ![Add network to vApp, step 2](../../../../images/cloud-provider-vcd/network-in-vapp-setup/Screenshot2.png)

3. In the pop-up window, select "Direct" type and choose the network:

   ![Add network to vApp, step 3](../../../../images/cloud-provider-vcd/network-in-vapp-setup/Screenshot3.png)

### Incoming traffic

Incoming traffic must be directed to the edge router (ports "80", "443") using DNAT rules to the allocated address in the internal network.  
This address is managed by MetalLB in L2 mode on dedicated frontend nodes.

### Configuring DNAT/SNAT rules on the Edge Gateway

1. Go to "Networking" → "Edge Gateways", open the edge gateway:

   ![DNAT setup, step 1](../../../../images/cloud-provider-vcd/edge-gateway-setup/Screenshot.png)

2. Go to "Services" → "NAT":

   ![DNAT setup, step 2](../../../../images/cloud-provider-vcd/edge-gateway-setup/Screenshot2.png)

3. Add the following rules:

   ![DNAT setup, step 3](../../../../images/cloud-provider-vcd/edge-gateway-setup/Screenshot3.png)

   The first two rules are for incoming traffic, and the third is for SSH access to the control plane node (required for installation).

4. To allow virtual machines to access the internet, configure SNAT rules as in the example:

   ![SNAT setup, step 1](../../../../images/cloud-provider-vcd/edge-gateway-setup/Screenshot4.png)

   This rule allows VMs from the "192.168.199.0/24" subnet to access the internet.

### Let's Encrypt certificate issuance

{% alert level="info" %}
This instruction is applicable only for the `Standard` deployment [layout](../../../../glossary.html#layout).
{% endalert %}

When using [`cert-manager`](/modules/cert-manager/) with the HTTP-01 ACME challenge type, you may need to configure Hairpin NAT (NAT loopback) on the Edge Gateway.

This is required when the Ingress domain name resolves to the external IP address of the Edge Gateway, while requests to that address are made from **inside** the cluster (from the node network). In this case, the traffic must be correctly routed back to the internal network to the Ingress address (for example, the [MetalLB](/modules/metallb/) address).

This is important for issuing Let's Encrypt certificates because [cert-manager](/modules/cert-manager/) performs a preliminary self-check of the challenge URL before sending a request to the ACME provider. If the URL is not reachable from inside the cluster, certificate issuance will not start, even if the address is accessible from outside.

Example (cluster network `192.168.199.0/24`):

- internal node network: `192.168.199.0/24`
- external Edge Gateway IP address: `194.117.83.19`
- internal Ingress address (for example, MetalLB): `192.168.199.251`.

In this case, you must configure Hairpin NAT for traffic from the `192.168.199.0/24` network that is sent to the external IP `194.117.83.19`, with translation to the internal Ingress address `192.168.199.251`. Apply Hairpin NAT rules (DNAT and SNAT if needed) to the **local interface** of the Edge Gateway, not to the Uplink.

> Hairpin NAT configuration may be required for Edge Gateway based on NSX-V.
>
> For NSX-T, the loopback scenario is often supported by default, but the actual behavior depends on the VMware Cloud Director configuration.

### Firewall setup

{% alert level="info" %}
This instruction applies only to the "Standard" placement scheme.
{% endalert %}

After configuring DNAT, configure the firewall. Start by setting up IP sets.

1. Go to "Security" → "IP Sets":

   ![Firewall setup, step 1](../../../../images/cloud-provider-vcd/edge-firewall/Screenshot.png)

2. Create the following IP set (assuming the MetalLB address will be ".10" and the control plane node ".2"):

   ![Firewall setup, step 2-1](../../../../images/cloud-provider-vcd/edge-firewall/Screenshot2.png)
   ![Firewall setup, step 2-2](../../../../images/cloud-provider-vcd/edge-firewall/Screenshot3.png)
   ![Firewall setup, step 2-3](../../../../images/cloud-provider-vcd/edge-firewall/Screenshot4.png)

3. Add the following firewall rules:

   ![Firewall setup, step 3](../../../../images/cloud-provider-vcd/edge-firewall/Screenshot5.png)

## Virtual machine template

{% alert level="warning" %}
The provider has been tested only with virtual machine templates based on "Ubuntu 22.04".
{% endalert %}

{% alert level="warning" %}
Disable vApp/Guest OS Customization (Guest Customization, vApp Customization, and similar mechanisms) for the cluster template and virtual machines in VMware Cloud Director. DP performs the initial node provisioning via `cloud-init` (OVF/VMware GuestInfo datasource). If customization is enabled, it may conflict with `cloud-init` and result in incorrect node initialization.
{% endalert %}

{% include notice_envinronment.liquid %}

In the example, an "OVA" file provided by Ubuntu is used, with two modifications.  
These modifications are required for proper provisioning of [CloudPermanent nodes](../../../../glossary.html#cloud-permanent-node) and to allow attaching disks created by CSI.

### Preparing the template from an OVA file

1. Download [the OVA file](https://cloud-images.ubuntu.com/jammy/):

   ![Template setup, step 1](../../../../images/cloud-provider-vcd/template/Screenshot.png)

2. Go to "Libraries" → "Catalogs" → "Organization Catalog":

   ![Template setup, step 2](../../../../images/cloud-provider-vcd/template/Screenshot2.png)

3. Upload the downloaded template to the catalog:

   ![Template setup, step 3](../../../../images/cloud-provider-vcd/template/Screenshot3.png)
   ![Template setup, step 4](../../../../images/cloud-provider-vcd/template/Screenshot4.png)
   ![Template setup, step 5](../../../../images/cloud-provider-vcd/template/Screenshot5.png)

4. Create a VM from the template:

   ![Template setup, step 6](../../../../images/cloud-provider-vcd/template/Screenshot6.png)
   ![Template setup, step 7](../../../../images/cloud-provider-vcd/template/Screenshot7.png)

{% alert level="warning" %}
Set a default password and public key. These will be needed to log into the VM console.
{% endalert %}

![Template setup, step 8](../../../../images/cloud-provider-vcd/template/Screenshot8.png)

To connect to the VM:

1. Start the VM.
2. Wait until it gets an IP address.
3. Forward port "22" to the VM:

   ![Template setup, step 9](../../../../images/cloud-provider-vcd/template/Screenshot9.png)

Log into the VM via SSH and run:

```shell
rm /etc/netplan/99-netcfg-vmware.yaml
echo -e '\n[deployPkg]\nwait-cloudinit-timeout=1800\n' >> /etc/vmware-tools/tools.conf
echo 'disable_vmware_customization: true' > /etc/cloud/cloud.cfg.d/91_vmware_cust.cfg
dpkg-reconfigure cloud-init
```

In the dialog window, leave only the checkbox for `OVF: Reads data from OVF transports`. Disable all other options:

![Template setup, OVF](../../../../images/cloud-provider-vcd/template/OVF.png)

Make sure that the `datasource_list` parameter is specified in the `cloud-init` configuration. You can verify this using the following command:

```shell
cat /etc/cloud/cloud.cfg.d/90_dpkg.cfg
```

If the output is empty, execute the following command:

```shell
echo "datasource_list: [ OVF, VMware, None ]" > /etc/cloud/cloud.cfg.d/90_dpkg.cfg
```

Run the remaining commands:

```shell
truncate -s 0 /etc/machine-id
rm /var/lib/dbus/machine-id
ln -s /etc/machine-id /var/lib/dbus/machine-id
cloud-init clean --logs --seed
passwd -d ubuntu
passwd -d root
rm /home/ubuntu/.ssh/authorized_keys
history -c

shutdown -P now
```

### Configuring the template in VCD

1. Power off the virtual machine and delete all filled "Guest Properties" fields:

   ![Template setup, Guest Properties 1](../../../../images/cloud-provider-vcd/template/GuestProperties1.png)

   ![Template setup, Guest Properties 5](../../../../images/cloud-provider-vcd/template/GuestProperties5.png)

1. Create a virtual machine template:

   ![Template setup, step 10](../../../../images/cloud-provider-vcd/template/Screenshot10.png)

   ![Template setup, step 11](../../../../images/cloud-provider-vcd/template/Screenshot11.png)

1. In the created template, go to the "Metadata" tab and add six fields:

   * `guestinfo.metadata`
   * `guestinfo.metadata.encoding`
   * `guestinfo.userdata`
   * `guestinfo.userdata.encoding`
   * `disk.enableUUID`
   * `guestinfo.hostname`

   ![Template setup, Guest Properties 2](../../../../images/cloud-provider-vcd/template/GuestProperties2.png)

   For **each** field in the add/edit form, set the following:

   * "Type": `Text` (text value)
   * "User access": `Read/Write`
   * "Value": A single space

   > The VCD UI may not save metadata with an empty value. A single space is used as a placeholder and does not affect functionality. The actual values will be populated automatically when virtual machines are created.

   ![Template setup, Guest Properties 3](../../../../images/cloud-provider-vcd/template/GuestProperties3.png)

1. In the vCenter management panel, enable the `disk.EnableUUID` parameter for the template:

   ![Template setup, vCenter 1](../../../../images/cloud-provider-vcd/template/vCenter1.png)

   ![Template setup, vCenter 2](../../../../images/cloud-provider-vcd/template/vCenter2.png)

   ![Template setup, vCenter 3](../../../../images/cloud-provider-vcd/template/vCenter3.png)

   ![Template setup, vCenter 4](../../../../images/cloud-provider-vcd/template/vCenter4.png)

   ![Template setup, vCenter 5](../../../../images/cloud-provider-vcd/template/vCenter5.png)

### Replacing the OS image

Deckhouse Platform creates the nodes from a virtual machine template that is specified in the [`template`](/modules/cloud-provider-vcd/cr.html#vcdinstanceclass-v1-spec-template) parameter of the VCDInstanceClass resource for `CloudEphemeral` nodes and in the `instanceClass` section of the VCDClusterConfiguration resource for `CloudPermanent` nodes and [master nodes](../../../../glossary.html#master-node). To move the cluster nodes to a new OS image, prepare a new template based on it and follow the steps from ["How do I replace the OS image in a cloud cluster?"](../../../../faq.html#how-do-i-replace-the-os-image-in-a-cloud-cluster).

## Storage usage

* VCD supports CSI. Disks are created as VCD Independent Disks.
* The guest property `disk.EnableUUID` must be enabled for the VM templates in use.
* Deckhouse Platform supports disk resizing starting from version v1.59.1.

## Using the LoadBalancer

- DP components support `Service` resources of type `LoadBalancer` when deployed on VMware Cloud Director (VCD).
- VMware NSX [Advanced Load Balancer](../../../../glossary.html#advanced-load-balancer) (ALB or Avi Networks) is used as the load balancer.
- Support is available **only** when using the `NSX-T` network virtualization platform.
- The load balancer functionality must be enabled on the Edge Gateway by your VCD provider. You can verify this under Edge Gateway → Load Balancer → General Settings — the `State` parameter must be `Active`.
- If the load balancer was enabled after the DP cluster was successfully created, the components will automatically pick up the changes within an hour (no additional actions are required).
- For each open port, a Pool + Virtual Service pair is created.
- If a firewall is in place, you must create an allow rule for the load balancer’s external IP address and the corresponding ports.
