---
title: "Installation"
permalink: en/installing/
description: |
  Installing Deckhouse Platform, preparing the installation infrastructure, and running the installer.
search: requirements, system requirements, platform setup, infrastructure preparation, installer configuration, deckhouse setup, platform configuration, infrastructure preparation, installer configuration, installer setup, dhctl, dhctl bootstrap
extractedLinksMax: 2
relatedLinks:
  - title: "Getting started"
    url: /products/kubernetes-platform/gs/
  - title: "Supported Kubernetes and OS versions"
    url: ../reference/supported_versions.html
  - title: "Integration with IaaS providers"
    url: ../admin/integrations/integrations-overview.html
  - title: "Installing Deckhouse Platform in a private environment"
    url: ../guides/private-environment.html
  - title: "Going to Production"
    url: ../guides/production.html 
---

{% alert %}
Step-by-step installation instructions are available in the {% if site.mode == 'module' %}[Getting started]({{ site.urls[page.lang] }}/products/kubernetes-platform/gs/){% else %}[Getting started](/products/kubernetes-platform/gs/){% endif %} section.
{% endalert %}

This page provides an overview of installing Deckhouse Platform.

## Installation methods

You can install Deckhouse Platform using a CLI [installer](../glossary.html#installer), which is available as a container image and based on the [dhctl](<https://github.com{{ site.github_repo_path }}/tree/main/dhctl/>) utility.

## Installation options

You can install Deckhouse Platform in the following ways::

- **In a supported cloud.** The installer automatically creates and configures all required resources (including virtual machines, network objects, etc.), deploys a Kubernetes cluster, and installs Deckhouse Platform. A full list of supported [cloud providers](../glossary.html#cloud-provider) is available in the [Integration with IaaS](../admin/integrations/public/overview.html) section.

- **On bare-metal servers (including [hybrid clusters](../glossary.html#hybrid-cluster)) or in unsupported clouds.** The installer configures the servers or virtual machines specified in the configuration, deploys a Kubernetes cluster, and installs Deckhouse Platform. Step-by-step instructions for bare metal are available in [Getting started → Deckhouse Platform for bare metal]({% if site.mode == 'module' %}{{ site.urls[page.lang] }}{% endif %}/products/kubernetes-platform/gs/bm/step2.html).

- **In an existing Kubernetes cluster.** The installer deploys Deckhouse Platform and integrates it with the current infrastructure. Step-by-step instructions for an existing cluster are available in [Getting started → Deckhouse Platform in existing cluster]({% if site.mode == 'module' %}{{ site.urls[page.lang] }}{% endif %}/products/kubernetes-platform/gs/existing/step2.html).

If your nodes will run Deckhouse Engine, follow the [bare-metal installation guide](deckhouse-engine.html).

## Installation requirements

Before starting the installation, review the Deckhouse Platform [deployment scenarios](../glossary.html#deployment-scenario) and installation requirements in the ["System Requirements"](../requirements/) section.

## Preparing the Configuration

Before installation, you need to prepare the [installation configuration file](#installation-configuration-file) and, if needed, a [post-bootstrap script](#post-bootstrap-script).

### Installation configuration file

The [installation configuration file](../glossary.html#installation-config) is a set of YAML documents that contains Deckhouse Platform settings and manifests for cluster objects and resources to be created after installation. The configuration file is used by the CLI installer and is passed via the `--config` parameter (see below).

Required and optional objects/resources that may be needed in the installation configuration file:

1. [InitConfiguration](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#initconfiguration) (**required**): Initial [configuration parameters](../admin/configuration/) necessary to start Deckhouse Platform.

   {% alert level="info" %}
   Starting with Deckhouse Platform 1.75, use the ModuleConfig `deckhouse` to configure access to the Deckhouse Platform container registry. Configuring access with InitConfiguration (via `imagesRepo`, `registryDockerCfg`, `registryScheme`, and `registryCA` parameters) is considered a legacy method.
   {% endalert %}

1. [ClusterConfiguration](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#clusterconfiguration): General cluster parameters, such as network settings, CRI parameters, etc. **Required**, except when Deckhouse Platform is installed into an already existing Kubernetes cluster. The Kubernetes version (of the cluster's control plane components) is set in the `control-plane-manager` ModuleConfig.

1. [StaticClusterConfiguration](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#staticclusterconfiguration): Parameters for a cluster deployed on bare-metal servers (including hybrid clusters) or in unsupported clouds. **Required**, except when Deckhouse Platform is installed into an already existing Kubernetes cluster.

   To add worker [node groups](../glossary.html#node-group) (the [NodeGroup](/modules/node-manager/cr.html#nodegroup) object), you may also need [StaticInstance](/modules/node-manager/cr.html#staticinstance) and [SSHCredentials](/modules/node-manager/cr.html#sshcredentials).

1. `<PROVIDER>ClusterConfiguration`: Parameters for integration with a [cloud provider](../glossary.html#cloud-provider). **Required** when integrating Deckhouse Platform with a [supported cloud infrastructure](../admin/integrations/public/overview.html).

   {% alert level="info" %}
   The DVPClusterConfiguration, YandexClusterConfiguration, and ZvirtClusterConfiguration resources are deprecated. The parameters for integration with built-in virtualization, Yandex Cloud, and zVirt are set in the ModuleConfig of the [`cloud-provider-dvp`](/modules/cloud-provider-dvp/configuration.html), [`cloud-provider-yandex`](/modules/cloud-provider-yandex/configuration.html), and [`cloud-provider-zvirt`](/modules/cloud-provider-zvirt/configuration.html) modules and in the related resources. These resources are described in [Layouts and configuration in built-in virtualization](../admin/integrations/virtualization/dvp/layout.html), [Layouts and configuration in Yandex Cloud](../admin/integrations/public/yandex/layout.html), and [Layouts and configuration in zVirt](../admin/integrations/virtualization/zvirt/layout.html).
   {% endalert %}

   Examples of resources configuring integration with a cloud provider:

   * [AWSClusterConfiguration](/modules/cloud-provider-aws/cluster_configuration.html#awsclusterconfiguration): Amazon Web Services
   * [AzureClusterConfiguration](/modules/cloud-provider-azure/cluster_configuration.html#azureclusterconfiguration): Microsoft Azure
   * [ModuleConfig `cloud-provider-dvp`](/modules/cloud-provider-dvp/configuration.html): Deckhouse Virtualization Platform (together with the `d8-credentials` Secret and [DVPInstanceClass](/modules/cloud-provider-dvp/cr.html#dvpinstanceclass) / [NodeGroup](/modules/node-manager/cr.html#nodegroup) resources)
   * [GCPClusterConfiguration](/modules/cloud-provider-gcp/cluster_configuration.html#gcpclusterconfiguration): Google Cloud Platform
   * [HuaweiCloudClusterConfiguration](/modules/cloud-provider-huaweicloud/cluster_configuration.html#huaweicloudclusterconfiguration): Huawei Cloud
   * [OpenStackClusterConfiguration](/modules/cloud-provider-openstack/cluster_configuration.html#openstackclusterconfiguration): OpenStack, OVHcloud, Selectel, VK Cloud
   * [VsphereClusterConfiguration](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration): VMware vSphere
   * [VCDClusterConfiguration](/modules/cloud-provider-vcd/cluster_configuration.html#vcdclusterconfiguration): VMware Cloud Director
   * [ModuleConfig `cloud-provider-yandex`](/modules/cloud-provider-yandex/configuration.html): Yandex Cloud (together with the `d8-credentials` Secret and [YandexInstanceClass](/modules/cloud-provider-yandex/cr.html#yandexinstanceclass) / [NodeGroup](/modules/node-manager/cr.html#nodegroup) resources)
   * [ModuleConfig `cloud-provider-zvirt`](/modules/cloud-provider-zvirt/configuration.html): zVirt (together with the `d8-credentials` Secret and [ZvirtInstanceClass](/modules/cloud-provider-zvirt/cr.html#zvirtinstanceclass) / [NodeGroup](/modules/node-manager/cr.html#nodegroup) resources)

   To add cloud nodes, you also need `<PROVIDER>InstanceClass` objects (for example [YandexInstanceClass](/modules/cloud-provider-yandex/cr.html#yandexinstanceclass) for Yandex Cloud) that describe VM configuration in the node group (the [NodeGroup](/modules/node-manager/cr.html#nodegroup) object).

1. Deckhouse Platform module configurations.

   Each module is configured (and can be enabled or disabled) with its own [ModuleConfig](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#moduleconfig) (for example, ModuleConfig `user-authn` for the [`user-authn`](/modules/user-authn/) module). Parameters that are allowed in the ModuleConfig object are described in the respective module documentation under "Configuration" (for example, [configuration of the `user-authn` module](/modules/user-authn/configuration.html)).

   A list of all Deckhouse Platform modules is available in the [Modules](/modules/) section.

   Some modules may be enabled and preconfigured automatically depending on the selected installation option and cluster configuration (for example, modules that provide control plane and networking functionality).

   Modules often configured during installation:

   * [`global`](/products/kubernetes-platform/documentation/v1/reference/api/global.html): Global Deckhouse Platform settings for parameters used by default by all modules and components ([DNS name template](../glossary.html#public-domain-template), StorageClass, module component placement settings, etc.).
   * [`deckhouse`](/modules/deckhouse/configuration.html): Container registry access settings, the desired [release channel](../glossary.html#release-channel), and other parameters.
   * [`user-authn`](/modules/user-authn/configuration.html): Unified authentication.
   * [`cni-cilium`](/modules/cni-cilium/configuration.html): Cluster networking (for example, used when installing Deckhouse Platform on bare metal or in an air-gapped environment);
   * [`virtualization`](/modules/virtualization/configuration.html): Running virtual machines in the cluster, [enabled during the installation](#installing-virtualization) or later.

   If the cluster is created with nodes dedicated to specific workload types (for example, system or [monitoring nodes](../glossary.html#monitoring-node)), it is recommended to explicitly set the `nodeSelector` parameter in module configurations that use persistent storage volumes (for example, in the [`nodeSelector`](/modules/prometheus/configuration.html#parameters-nodeselector) parameter of the `prometheus` ModuleConfig for the `prometheus` module).

1. [IngressNginxController](/modules/ingress-nginx/cr.html#ingressnginxcontroller): Parameters of the HTTP/HTTPS load balancer ([Ingress controller](../glossary.html#ingress-controller)).

1. [NodeGroup](/modules/node-manager/cr.html#nodegroup): Node group parameters. Required to add [worker nodes](../glossary.html#worker-node).

1. Objects for authentication and authorization such as [ClusterAuthorizationRule](/modules/user-authz/cr.html#clusterauthorizationrule), [AuthorizationRule](/modules/user-authz/cr.html#authorizationrule), [User](/modules/user-authn/cr.html#user), [Group](/modules/user-authn/cr.html#group), and [DexProvider](/modules/user-authn/cr.html#dexprovider).

   See [authentication](/products/kubernetes-platform/documentation/v1/admin/configuration/access/authentication/) and [authorization](/products/kubernetes-platform/documentation/v1/admin/configuration/access/authorization/) documentation for details.

{% offtopic title="An example of the installation config..." %}

The examples apply to Deckhouse Platform 1.78 and later.

{% tabs variant %}
{% tab "Registry access using ModuleConfig" %}
In this example, access to the Deckhouse Platform container registry is configured using ModuleConfig `deckhouse`.

```yaml
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
cloud:
  provider: Azure
  prefix: cloud-demo
---
# control-plane-manager module settings.
# https://deckhouse.io/modules/control-plane-manager/configuration.html
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: control-plane-manager
spec:
  version: 3
  enabled: true
  settings:
    kubernetesVersion: "Default"
    network:
      podSubnetCIDR: 10.111.0.0/16
      serviceSubnetCIDR: 10.222.0.0/16
      clusterDomain: cluster.local
    apiserver:
      publishAPI:
        ingress:
          enabled: true
          https:
            mode: Global
            global:
              kubeconfigGeneratorMasterCA: ""
---
apiVersion: deckhouse.io/v1
kind: AzureClusterConfiguration
layout: Standard
sshPublicKey: <SSH_PUBLIC_KEY>
vNetCIDR: 10.241.0.0/16
subnetCIDR: 10.241.0.0/24
masterNodeGroup:
  replicas: 3
  instanceClass:
    machineSize: Standard_D4ds_v4
    urn: Canonical:UbuntuServer:18.04-LTS:18.04.202010140
    enableExternalIP: true
provider:
  subscriptionId: <SUBSCRIPTION_ID>
  clientId: <CLIENT_ID>
  clientSecret: <CLIENT_SECRET>
  tenantId: <TENANT_ID>
  location: westeurope
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: deckhouse
spec:
  enabled: true
  settings:
    releaseChannel: Stable
    bundle: Default
    logLevel: Info
    registry:
      mode: Unmanaged
      unmanaged:
        imagesRepo: test-registry.io/some/path
        scheme: HTTPS
        username: <username>
        password: <password>
        ca: <CA>
  version: 1
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: global
spec:
  settings:
    modules:
      publicDomainTemplate: "%s.k8s.example.com"
  version: 2
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: user-authn
spec:
  version: 2
  enabled: true
  settings:
    controlPlaneConfigurator:
      dexCAMode: DoNotNeed
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: node-manager
spec:
  version: 1
  enabled: true
  settings: {}
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: prometheus
spec:
  version: 2
  enabled: true
  # Specify if you plan to use dedicated nodes for monitoring.
  # settings:
  #   nodeSelector:
  #     node.deckhouse.io/group: monitoring
---
apiVersion: deckhouse.io/v1
kind: IngressNginxController
metadata:
  name: main
spec:
  ingressClass: "nginx"
  inlet: "LoadBalancer"
  nodeSelector:
    node.deckhouse.io/group: worker
---
apiVersion: deckhouse.io/v1
kind: AzureInstanceClass
metadata:
  name: worker
spec:
  machineSize: Standard_F4
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: worker
spec:
  cloudInstances:
    classReference:
      kind: AzureInstanceClass
      name: worker
    maxPerZone: 3
    minPerZone: 1
    zones: ["1"]
  nodeType: CloudEphemeral
---
apiVersion: deckhouse.io/v1
kind: ClusterAuthorizationRule
metadata:
  name: admin
spec:
  subjects:
  - kind: User
    name: admin@deckhouse.io
  accessLevel: SuperAdmin
  portForwarding: true
---
apiVersion: deckhouse.io/v1
kind: User
metadata:
  name: admin
spec:
  email: admin@deckhouse.io
  password: '$2a$10$isZrV6uzS6F7eGfaNB1EteLTWky7qxJZfbogRs1egWEPuT1XaOGg2'
```

{% endtab %}
{% tab "Legacy configuration" %}
In this example, access to the Deckhouse Platform container registry is configured using InitConfiguration.

```yaml
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
cloud:
  provider: Azure
  prefix: cloud-demo
---
# control-plane-manager module settings.
# https://deckhouse.io/modules/control-plane-manager/configuration.html
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: control-plane-manager
spec:
  version: 3
  enabled: true
  settings:
    kubernetesVersion: "Default"
    network:
      podSubnetCIDR: 10.111.0.0/16
      serviceSubnetCIDR: 10.222.0.0/16
      clusterDomain: cluster.local
    apiserver:
      publishAPI:
        ingress:
          enabled: true
          https:
            mode: Global
            global:
              kubeconfigGeneratorMasterCA: ""
---
apiVersion: deckhouse.io/v1
kind: InitConfiguration
deckhouse:
  imagesRepo: registry.deckhouse.io/deckhouse/ee
  registryDockerCfg: eyJhdXRocyI6IHsgInJlZ2zzzmRlY2tob3Vxxcxxxc5ydSI6IsssfX0K
---
apiVersion: deckhouse.io/v1
kind: AzureClusterConfiguration
layout: Standard
sshPublicKey: <SSH_PUBLIC_KEY>
vNetCIDR: 10.241.0.0/16
subnetCIDR: 10.241.0.0/24
masterNodeGroup:
  replicas: 3
  instanceClass:
    machineSize: Standard_D4ds_v4
    urn: Canonical:UbuntuServer:18.04-LTS:18.04.202010140
    enableExternalIP: true
provider:
  subscriptionId: <SUBSCRIPTION_ID>
  clientId: <CLIENT_ID>
  clientSecret: <CLIENT_SECRET>
  tenantId: <TENANT_ID>
  location: westeurope
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: deckhouse
spec:
  enabled: true
  settings:
    releaseChannel: Stable
    bundle: Default
    logLevel: Info
  version: 1
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: global
spec:
  settings:
    modules:
      publicDomainTemplate: "%s.k8s.example.com"
  version: 2
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: user-authn
spec:
  version: 2
  enabled: true
  settings:
    controlPlaneConfigurator:
      dexCAMode: DoNotNeed
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: node-manager
spec:
  version: 1
  enabled: true
  settings: {}
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: prometheus
spec:
  version: 2
  enabled: true
  # Specify if you plan to use dedicated nodes for monitoring.
  # settings:
  #   nodeSelector:
  #     node.deckhouse.io/group: monitoring
---
apiVersion: deckhouse.io/v1
kind: IngressNginxController
metadata:
  name: main
spec:
  ingressClass: "nginx"
  inlet: "LoadBalancer"
  nodeSelector:
    node.deckhouse.io/group: worker
---
apiVersion: deckhouse.io/v1
kind: AzureInstanceClass
metadata:
  name: worker
spec:
  machineSize: Standard_F4
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: worker
spec:
  cloudInstances:
    classReference:
      kind: AzureInstanceClass
      name: worker
    maxPerZone: 3
    minPerZone: 1
    zones: ["1"]
  nodeType: CloudEphemeral
---
apiVersion: deckhouse.io/v1
kind: ClusterAuthorizationRule
metadata:
  name: admin
spec:
  subjects:
  - kind: User
    name: admin@deckhouse.io
  accessLevel: SuperAdmin
  portForwarding: true
---
apiVersion: deckhouse.io/v1
kind: User
metadata:
  name: admin
spec:
  email: admin@deckhouse.io
  password: '$2a$10$isZrV6uzS6F7eGfaNB1EteLTWky7qxJZfbogRs1egWEPuT1XaOGg2'
```

{% endtab %}
{% endtabs %}

{% endofftopic %}

### Post-bootstrap script

The [installer](../glossary.html#installer) allows you to run a custom script on one of the [master nodes](../glossary.html#master-node) after installation ([post-bootstrap script](../glossary.html#post-bootstrap-script)). This script can be used for:

* Additional cluster configuration
* Collecting diagnostic information
* Integrating with external systems or other tasks

The path to the post-bootstrap script can be specified using the `--post-bootstrap-script-path` parameter when running the CLI installer.

{% offtopic title="Example: a script that retrieves the IP address of the load balancer..." %}
This sample script retrieves the IP address of the load balancer after Deckhouse Platform is installed:

```shell
#!/usr/bin/env bash

set -e
set -o pipefail


INGRESS_NAME="nginx"


echo_err() { echo "$@" 1>&2; }

# Declare the variable.
lb_ip=""

# Get the load balancer IP address.
for i in {0..100}
do
  if lb_ip="$(d8 k -n d8-ingress-nginx get svc "${INGRESS_NAME}-load-balancer" -o jsonpath='{.status.loadBalancer.ingress[0].ip}')"; then
    if [ -n "$lb_ip" ]; then
      break
    fi
  fi

  lb_ip=""

  sleep 5
done

if [ -n "$lb_ip" ]; then
  echo_err "The load balancer external IP: $lb_ip"
else
  echo_err "Could not get the external IP of the load balancer"
  exit 1
fi

outContent="{\"frontend_ips\":[\"$lb_ip\"]}"

if [ -z "$OUTPUT" ]; then
  echo_err "The OUTPUT env is empty. The result was not saved to the output file."
else
  echo "$outContent" > "$OUTPUT"
fi
```

{% endofftopic %}

## Installing

{% alert level="info" %}
When installing a commercial [edition](../glossary.html#edition) of Deckhouse Platform from the official container registry `registry.deckhouse.io`, you must first log in with your [license key](../glossary.html#license-key):

```shell
docker login -u license-token registry.deckhouse.io
```

{% endalert %}

The command to run the [installer](../glossary.html#installer) container from the public Deckhouse container registry:

```shell
docker run --pull=always -it [<MOUNT_OPTIONS>] registry.deckhouse.io/deckhouse/<DECKHOUSE_REVISION>/install:<RELEASE_CHANNEL> bash
```

Where:

1. `<DECKHOUSE_REVISION>`: [Deckhouse Platform edition](../reference/revision-comparison.html). For example, `ee` for Enterprise Edition, `ce` for Community Edition, etc.
1. `<MOUNT_OPTIONS>`: Parameters for mounting files into the installer container, such as:
   - SSH access keys
   - Configuration file
   - Resource file, etc.
1. `<RELEASE_CHANNEL>`: [Release channel](/modules/deckhouse/configuration.html#parameters-releasechannel) in kebab-case format:
   - `alpha`: Alpha channel
   - `beta`: Beta channel
   - `early-access`: Early Access channel
   - `stable`: Stable channel
   - `rock-solid`: Rock Solid channel

Here is an example of a command to run the Deckhouse Platform Community Edition/Open installer container from the Stable [release channel](../glossary.html#release-channel):

```shell
docker run -it --pull=always \
  -v "$PWD/config.yaml:/config.yaml" \
  -v "$PWD/dhctl-tmp:/tmp/dhctl" \
  -v "$HOME/.ssh/:/tmp/.ssh/" registry.deckhouse.io/deckhouse/ce/install:stable bash
```

Deckhouse Platform installation is performed within the installer container using the `dhctl` command:

* To start the installation of Deckhouse Platform with the deployment of a new cluster (for all cases except installing into an existing cluster), use the command `dhctl bootstrap`.
* To install Deckhouse Platform into an already existing cluster, use the command `dhctl bootstrap-phase install-deckhouse`.

{% alert level="info" %}
To learn more about the available parameters, run `dhctl bootstrap -h`.
{% endalert %}

Example of running a Deckhouse Platform installation with [cloud cluster](../glossary.html#cloud-cluster) deployment:

```shell
dhctl bootstrap \
  --ssh-user=<SSH_USER> --ssh-agent-private-keys=/tmp/.ssh/<SSH_PRIVATE_KEY_FILE> \
  --config=/config.yml
```

Where:

- `/config.yml`: [Installation configuration file](../glossary.html#installation-config).
- `<SSH_USER>`: Username for SSH connection to the server.
- `--ssh-agent-private-keys`: Private SSH key file for SSH connection.
- `<SSH_PRIVATE_KEY_FILE>`: Name of private key. For example, for a key with RSA encryption it can be `id_rsa`, and for a key with ED25519 encryption it can be `id_ed25519`.

If the server accepts only keys signed by an SSH certificate authority, put the certificate next to the private key as `<SSH_PRIVATE_KEY_FILE>-cert.pub`, for example `id_ed25519-cert.pub`. dhctl uses it automatically.

### Pre-installation checks

{% alert level="info" %}
Starting with version 1.74, Deckhouse Platform modules are installed as images in the EROFS format that are mounted read-only, which protects them from being modified after installation. This mechanism is enabled automatically if the `erofs` filesystem is registered in the kernel on the node running the Deckhouse Platform controller (a [master node](../glossary.html#master-node) by default). Deckhouse Platform loads this kernel module only on nodes with containerd v2, so if master nodes use containerd v1, the operating system has to load `erofs` on its own. Otherwise, Deckhouse Platform will install modules the regular way, without protecting their integrity and without a dedicated alert. For details, refer to ["Integrity protection of Deckhouse Platform modules"](../architecture/security/integrity-control.html#integrity-protection-of-deckhouse-platform-modules).
{% endalert %}

{% offtopic title="Diagram of checks performed by the installer before installation..." %}
![Diagram of checks performed by the installer before Deckhouse Platform installation](../images/installing/preflight-checks.png)
{% endofftopic %}

List of checks performed by the installer before starting Deckhouse Platform installation:

1. General checks:
   - The values of the parameters [`publicDomainTemplate`](/products/kubernetes-platform/documentation/v1/reference/api/global.html#parameters-modules-publicdomaintemplate) and [`clusterDomain`](/modules/control-plane-manager/configuration.html#parameters-network-clusterdomain) (or the deprecated [`ClusterConfiguration.clusterDomain`](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#clusterconfiguration-clusterdomain)) do not match.
   - The authentication data for the container registry specified in the installation configuration is correct.
   - The host name meets the following requirements:
     - The length does not exceed 63 characters.
     - It consists only of lowercase letters.
     - It does not contain special characters (hyphens `-` and periods `.` are allowed, but they cannot be at the beginning or end of the name).
   - The server (VM) has a supported container runtime (`containerd`) installed.
   - The host name is unique within the cluster.
   - The server's system time is correct.
   - The address spaces for Pods (`podSubnetCIDR`) and services (`serviceSubnetCIDR`) do not intersect.

1. Checks for static and [hybrid cluster](../glossary.html#hybrid-cluster) installation:
   - Only one `--ssh-host` parameter is specified. For [static cluster](../glossary.html#static-cluster) configuration, only one IP address can be provided for configuring the first master node.
   - SSH connection is possible using the specified authentication data.
   - SSH tunneling to the master node server (or VM) is possible.
   - The server (VM) selected for the master node installation has the minimum resources listed in the [Resource requirements](../requirements/#resource-requirements) section. The same section lists the node resources for each deployment option.
   - Python (Python 3 or Python 2) must be available on the server (VM) intended for the master node. The standard Python modules used by the installer must also be available:
     - For HTTP request handling: `urllib.request` (Python 3) or `urllib2` (Python 2)
     - For HTTP error handling: `urllib.error` (Python 3) or `urllib2` (Python 2)
     - For working with configuration files: `configparser` (Python 3) or `ConfigParser` (Python 2)
     - For HTTP server: `http.server` (Python 3) or `SimpleHTTPServer` (Python 2)
     - For TCP server: `http.server` (Python 3) or `SocketServer` (Python 2)
   - The container registry is accessible through a proxy (if proxy settings are specified in the installation configuration).
   - On the server (VM) intended for the master node and on the host from which the installer is launched, port `22/TCP` (network access from a personal computer) must be accessible, as it is required for the installation process. For details, see the [Network interaction of the platform components](../reference/network_interaction.html) section.
   - DNS must resolve `localhost` to IP address `127.0.0.1`.
   - The user has `sudo` privileges on the server (VM).
   - Required ports for the installation must be open:
     - Port `22/TCP` between the host running the installer and the server.
     - No port conflicts with those used by the installation process.
   - The server (VM) has the correct time.
   - The server (VM) has no conflicts with the local `deckhouse` system user and group: the user and group are either absent, or the user has UID and primary GID `64535`, the group has GID `64535`, the user has no `sudo` privileges, and UID/GID `64535` are not assigned to other accounts. For details, see [The local `deckhouse` system user](#the-local-deckhouse-system-user).
   - The address spaces for Pods (`podSubnetCIDR`), services (`serviceSubnetCIDR`), and internal network (`internalNetworkCIDRs`) do not intersect.

1. Checks for cloud cluster installation:
   - The configuration of the virtual machine for the master node has the minimum resources listed in the [Resource requirements](../requirements/#resource-requirements) section.
   - The [cloud provider](../glossary.html#cloud-provider) API is accessible from the cluster nodes.
   - The configuration for [Yandex Cloud with NAT Instance](/modules/cloud-provider-yandex/layouts.html#withnatinstance) is verified.

{% offtopic title="List of preflight skip flags..." %}

To skip a specific check, use the `--preflight-skip-check` flag and pass the [preflight check](../glossary.html#preflight-checks) name as its argument. The flag can be specified multiple times.

`dhctl preflight list` prints every check, what it applies to and what it asserts.

- `--preflight-skip-all-checks`: Skip all preflight checks.

Configuration checks (the `PreInfraPreflights` phase):

- `--preflight-skip-check=registry-credentials`: Skip the check for registry access credentials.
- `--preflight-skip-check=registry-reachable`: Skip the check that the registry answers from the installer host.
- `--preflight-skip-check=deckhouse-image-available`: Skip the check that the Deckhouse image of this version is in the registry.
- `--preflight-skip-check=registry-required-images`: Skip the check that the registry holds the images the release is made of, and not just the tag that names it.
- `--preflight-skip-check=dhctl-edition`: Skip the check that the installer edition matches the Deckhouse image edition.
- `--preflight-skip-check=dhctl-version`: Skip the check that the installer version matches the Deckhouse image version.
- `--preflight-skip-check=bastion-availability`: Skip the [bastion host](../glossary.html#bastion-host) availability check.
- `--preflight-skip-check=cloud-disk-name-length`: Skip the check that the cluster prefix does not make generated disk names too long.
- `--preflight-skip-check=cloud-master-system-requirements`: Skip the check that the master node [instance class](../glossary.html#instance-class) meets the minimum requirements.
- `--preflight-skip-check=instance-class-provider`: Skip the check that InstanceClass resources match the cloud provider.
- `--preflight-skip-check=cloud-node-network-cidr-intersection`: Skip the check that the cluster subnets do not overlap the cloud network the nodes are created on.
- `--preflight-skip-check=cloud-ssh-key-matches-public-key`: Skip the check that a private key dhctl holds matches the `sshPublicKey` the cloud will install.
- `--preflight-skip-check=dynamix-storage-policy`: Skip the check that Basis Dynamix is version 4.6 or newer and that every storage policy named in DynamixClusterConfiguration is `ENABLED` and available to the account.
- `--preflight-skip-check=static-instances-ip-duplication`: Skip the check for duplicate StaticInstance addresses.
- `--preflight-skip-check=immutable-installer-images`: Skip the check that the installer image carries the requested Kubernetes control plane.
- `--preflight-skip-check=immutable-kubeconfig-kept`: Skip the check that the admin kubeconfig is written outside the directory dhctl cleans up.
- `--preflight-skip-check=immutable-kubeconfig-out`: Skip the check that the admin kubeconfig has a destination.
- `--preflight-skip-check=immutable-machines-availability`: Skip the check that the machines named with `--master-host` answer.
- `--preflight-skip-check=immutable-post-bootstrap-script`: Skip the check that no [post-bootstrap script](../glossary.html#post-bootstrap-script) is requested.
- `--preflight-skip-check=immutable-signature-mode`: Skip the check that the control-plane signature mode is off.
- `--preflight-skip-check=immutable-supported-provider`: Skip the check that the platform is supported for an immutable master.

Node checks (the `PostInfraPreflights` phase):

- `--preflight-skip-check=static-single-ssh-host`: Skip the check for the number of specified SSH hosts.
- `--preflight-skip-check=ssh-connectivity`: Skip the check that the node answers on its SSH port.
- `--preflight-skip-check=ssh-credential`: Skip the check that the SSH user can log in to the node.
- `--preflight-skip-check=static-ssh-tunnel`: Skip the SSH forwarding check.
- `--preflight-skip-check=static-instances-ssh-access`: Skip the check for SSH access to StaticInstances.
- `--preflight-skip-check=sudo-installed`: Skip the check that `sudo` is installed on the node.
- `--preflight-skip-check=sudo-allowed`: Skip the check for `sudo` privileges.
- `--preflight-skip-check=deckhouse-user`: Skip checks of the `deckhouse` user and group, including their UID/GID, conflicts with UID/GID `64535`, and whether the `deckhouse` user has `sudo` privileges.
- `--preflight-skip-check=node-system-requirements`: Skip the check for meeting system requirements.
- `--preflight-skip-check=python-modules`: Skip the check for Python installation.
- `--preflight-skip-check=ports-availability`: Skip the check for the availability of required ports.
- `--preflight-skip-check=resolve-localhost`: Skip the `localhost` resolution check.
- `--preflight-skip-check=time-drift`: Skip the time drift check.
- `--preflight-skip-check=node-hostname`: Skip the check that the node hostname is one Kubernetes accepts as a node name.
- `--preflight-skip-check=node-os-supported`: Skip the check that the node runs an operating system Deckhouse can configure.
- `--preflight-skip-check=node-xfs-ftype`: Skip the check for an XFS filesystem formatted without `d_type`.
- `--preflight-skip-check=node-resolve-hostname`: Skip the check that the node resolves its own hostname.
- `--preflight-skip-check=node-leftovers`: Skip the check that the node carries no container runtime or Kubernetes of its own.
- `--preflight-skip-check=node-cri-requirements`: Skip the check that the node meets what `ContainerdV2` needs (kernel, systemd, cgroup v2, `erofs`).
- `--preflight-skip-check=node-kernel-modules`: Skip the check that the kernel modules Deckhouse loads can be loaded on the node.
- `--preflight-skip-check=node-selinux-tools`: Skip the check that a node with SELinux enforcing has the tools to install the Deckhouse policy.
- `--preflight-skip-check=node-disk-space`: Skip the check that the node has the disk Deckhouse needs.
- `--preflight-skip-check=static-free-disk-space`: Skip the check that the node has enough free disk for the bootstrap.
- `--preflight-skip-check=node-internal-network`: Skip the check that the node has an address inside `internalNetworkCIDRs`.
- `--preflight-skip-check=host-network-cidr-intersection`: Skip the check for intersection between the cluster CIDRs and the host networks.
- `--preflight-skip-check=node-cilium-routing`: Skip the warning about catch-all IPv4 routing rules that may take precedence over Cilium's local table lookup.
- `--preflight-skip-check=registry-access-through-proxy`: Skip the check for accessing the registry through a proxy server.
- `--preflight-skip-check=cloud-api-accessibility`: Skip the Cloud API accessibility check.
- `--preflight-skip-check=cloud-api-from-installer`: Skip the check that the installer itself reaches the cloud provider API.
- `--preflight-skip-check=network-single-source`: Skip the check that the cluster network parameters are declared in only one of `ClusterConfiguration` or the `control-plane-manager` ModuleConfig.
- `--preflight-skip-check=cloud-kube-data-device`: Skip the check that the disk the provider attached for Kubernetes data is on the master.
- `--preflight-skip-check=registry-access-from-master`: Skip the check that the master node itself can reach the registry.
- `--preflight-skip-check=immutable-api-reachable`: Skip the check that the API port of an immutable first master answers.

The cluster subnets and `publicDomainTemplate` are not preflight checks: they read only the
configuration, so they are validated when it is loaded — by `dhctl config`, by converge and by
bootstrap alike. No flag can skip them.

The names `cidr-intersection`, `static-cidr-intersection` and `public-domain-template` are
accepted for compatibility but do not affect check execution.

When a check name is specified with `--preflight-skip-check`, both checks corresponding to that
name are skipped: `registry-credentials` skips `registry-reachable`, `dhctl-edition` skips
`deckhouse-image-available`, `sudo-allowed` skips `sudo-installed`, and `ssh-credential` skips
`ssh-connectivity`.

Checks that concern the machine itself are named `node-*`, while checks that concern access to it
are named `ssh-*`. Both run on a cloud master as well as on a [static node](../glossary.html#static-node). Checks with the
`static-` prefix apply only to a static cluster. Renamed check names are accepted by
`--preflight-skip-check`.

The node checks — `sudo-installed`, `sudo-allowed`, `python-modules`, `resolve-localhost`,
`time-drift`, `node-hostname`, `node-disk-space`, `node-leftovers`,
`node-cri-requirements`, `node-internal-network`, `node-cilium-routing`, `node-system-requirements` and
`host-network-cidr-intersection` — also run on a cloud master as well as on a static node. Their
names are the same on both paths.

Two more flags control check execution:

- `--preflight-fail-fast`: Stop at the first failed check instead of running the remaining checks in the phase.
- `--preflight-no-cache`: Run all checks again without using results saved from the previous run.

Example of using a preflight skip flag:

  ```shell
      dhctl bootstrap \
      --ssh-user=<SSH_USER> --ssh-agent-private-keys=/tmp/.ssh/<SSH_PRIVATE_KEY_FILE> \
      --config=/config.yml \
      --preflight-skip-all-checks
  ```

{% alert level="info" %}
Replace `<SSH_PRIVATE_KEY_FILE>` here with the name of your private key. For example, for a key with RSA encryption it can be `id_rsa`, and for a key with ED25519 encryption it can be `id_ed25519`.
{% endalert %}

{% endofftopic %}

### The local `deckhouse` system user

Deckhouse Platform components use UID/GID `64535` to run unprivileged processes and access their files on the node. The local `deckhouse` user and group reserve these identifiers for Deckhouse Platform and let the OS display the `deckhouse` name instead of numeric UID/GID values in tools such as `ps`, `top`, and `ls`. Processes owned by `deckhouse` in `ps` or `top` output are expected: they belong to Deckhouse Platform components, not to user sessions.

If the account does not exist, [bashible](../glossary.html#bashible) creates it with the `/sbin/nologin` shell, without a password or `sudo` privileges. `/etc/passwd` lists the system default home directory for the user (usually `/home/deckhouse`). Bashible creates this directory separately as the base directory for the home directories of users defined by `NodeUser` resources; the `deckhouse` system account itself is not intended for login or storing user files. The account must not be provided through AD or LDAP.

The `deckhouse` name and UID/GID `64535` are reserved for Deckhouse Platform and are not configurable. Do not delete or rename the user or group, change their UID/GID, or grant the user `sudo` privileges. The preflight check accepts an absent user and group, or an existing pair where the user has UID and primary GID `64535`, the group has GID `64535`, and the user has no `sudo` privileges. Installation fails if the name is used with different IDs or UID/GID `64535` are assigned to other accounts.

The `--preflight-skip-check=deckhouse-user` flag disables the check but does not resolve the conflict. If the `deckhouse` user or group exists with different IDs, bashible does not modify it and logs a warning. If UID/GID `64535` are assigned to another account, bashible cannot create the `deckhouse` user or group. Nor does bashible revoke `sudo` privileges from an existing user.

If the conflict was left by a previous Deckhouse Platform installation on a static node, perform [manual cleanup of the static node](../admin/configuration/platform-scaling/node/bare-metal-node.html#manual-cleanup-of-a-static-node). This is a destructive operation: the cleanup script removes the services, configuration, and local Kubernetes, containerd, and etcd data created by Deckhouse Platform, as well as Deckhouse Platform accounts, and then reboots the server. Run the cleanup only on a node prepared for redeployment. In all other cases, resolve the conflict manually or recreate the node.

### Aborting the installation

If the installation was interrupted or issues occurred during the installation process in a supported cloud, there might be leftover resources created during the installation. To remove them, run the following command within the installer container:

```shell
dhctl bootstrap-phase abort
```

{% alert level="warning" %}
The configuration file provided through the `--config` parameter when running the installer must be the same that was used during the initial installation.
{% endalert %}

## Installing virtualization

Virtualization is enabled by the `virtualization` ModuleConfig resource and deploys its components to the `d8-virtualization` namespace. You can either include the resource in the [installation configuration file](../glossary.html#installation-config) or apply it in a ready cluster.

{% alert level="warning" %}
Enabling virtualization restarts kubelet, containerd, and the network module agents on every node that is expected to run virtual machines. This is required to set up connectivity between containerd and the [DVCR](../glossary.html#dvcr) image storage.
{% endalert %}

A minimal configuration defines the image storage size and the subnets that virtual machines get addresses from:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: virtualization
spec:
  enabled: true
  version: 1
  settings:
    dvcr:
      storage:
        type: PersistentVolumeClaim
        persistentVolumeClaim:
          size: 50G
    virtualMachineCIDRs:
      - 10.66.10.0/24
```

The other parameters are covered in the [module settings reference](/modules/virtualization/configuration.html).

To check if virtualization is ready, run the following command:

```shell
d8 k get modules virtualization
```

Example output:

```console
NAME             WEIGHT   SOURCE      PHASE   ENABLED   READY
virtualization   900      deckhouse   Ready   True      True
```

The module phase should be `Ready`.

### Placement of virtualization components across nodes

How components are distributed across nodes depends on the cluster configuration. A cluster may have only [master nodes](../glossary.html#master-node) running both control plane components and workloads; master and [worker nodes](../glossary.html#worker-node); master, system, and worker nodes; or other combinations. Worker nodes here are the nodes without restrictions (taints) that would prevent regular workloads from running.

Deckhouse Platform distributes the components by priority, and if the cluster has a suitable node type, the component lands on it. What each component is responsible for is described in [Virtualization subsystem](../architecture/virtualization/).

| Component name                | [Node group](../glossary.html#node-group)        | Comment                                                                                              |
|-------------------------------|-------------------|------------------------------------------------------------------------------------------------------|
| `virt-operator-*`             | system/master     |                                                                                                      |
| `virt-api-*`                  | master            |                                                                                                      |
| `virt-controller-*`           | system/worker     |                                                                                                      |
| `virt-handler-*`              | Nodes with KVM    |                                                                                                      |
| `virtualization-api-*`        | master            |                                                                                                      |
| `virtualization-controller-*` | master            |                                                                                                      |
| `dvcr-*`                      | system            | Storage has to be available on the node. With no [system nodes](../glossary.html#system-node), the component lands on a worker node. |
| `virtualization-audit-*`      | master            | Available in commercial Deckhouse Platform [editions](../glossary.html#edition).                                                                 |
| `virtualization-dra-*`        | Dedicated nodes   | Available in commercial Deckhouse Platform editions.                                                                 |
| `vm-route-forge-*`            | All cluster nodes |                                                                                                      |

The `virt-handler-*` component runs only on the nodes where Deckhouse Platform detected KVM support and set the `virtualization.deckhouse.io/kvm-enabled` label, and the `virtualization-dra-*` component runs only on nodes labeled with `virtualization.deckhouse.io/usbip`.

The components that create and upload [virtual machine images](../glossary.html#vm-image) and disks run only while that work is in progress:

| Component name                                   | Node group    | Comment                                                                            |
|--------------------------------------------------|---------------|------------------------------------------------------------------------------------|
| `d8v-vi-importer-*`, `d8v-cvi-importer-*`        | system/worker | Uploads an image from an external source or another resource to the image storage. |
| `d8v-vi-uploader-*`, `d8v-cvi-uploader-*`        | system/worker | Accepts the file that you upload from the CLI or the web interface.                |
| `d8v-vd-pvc-importer-*`, `d8v-vi-pvc-importer-*` | system/worker | Moves an image from the image storage to a disk volume.                            |
| `d8v-pvc-pvc-source-importer-*`                  | system/worker | Serves the data of the source volume over the network when a disk is cloned.       |
| `d8v-pvc-pvc-target-importer-*`                  | system/worker | Receives the data on the target volume when a disk is cloned.                      |
| `d8v-vi-bounder-*`                               | system/worker | Keeps the volume on the required node while an image is created on it.             |

### Cluster with taints on all nodes

Sometimes taints are configured on every cluster node, which is how an administrator explicitly controls where workloads land. In such a configuration, keep the following in mind:

1. When creating a [VirtualDisk](/modules/virtualization/cr.html#virtualdisk), pay attention to the `volumeBindingMode` of the StorageClass. With `Immediate`, the PersistentVolume is created right after the disk is created, before the virtual machine is scheduled. Make sure the storage can create volumes on the nodes allowed for virtual machines by the [placement parameters](../user/virtualization/vm-placement.html), including `nodeSelector`, `tolerations`, and the settings in the `spec` of the virtual machine or the [VirtualMachineClass](/modules/virtualization/cr.html#virtualmachineclass). Otherwise, the disk may end up on a node where the virtual machine can't start. With `WaitForFirstConsumer`, the volume is created on the node the virtual machine is scheduled to, and the problem doesn't occur.

1. [VirtualImage](/modules/virtualization/cr.html#virtualimage) and [ClusterVirtualImage](/modules/virtualization/cr.html#clustervirtualimage) rely on the temporary components from the table above. They have a toleration for the `dedicated.deckhouse.io=system` taint.

1. The cluster has to have a `system` NodeGroup, or the administrator adds the `dedicated.deckhouse.io=system` taint to selected nodes without creating a NodeGroup. Without such nodes, these components won't be scheduled, and images won't reach the `Ready` phase.

## Air-gapped environment, working via proxy and using external registries

<div id="installing-deckhouse-kubernetes-platform-from-an-external-registry"></div>

{% alert level="info" %}
For more details on installing and updating Deckhouse Platform in an air-gapped environment, see the [“Installing Deckhouse Platform in an air-gapped environment”](../guides/private-environment.html) and [“Updating Deckhouse Platform in an air-gapped environment”](../guides/airgapped-update.html) guides.
{% endalert %}

### Installing from an external (third-party) registry

Deckhouse Platform can be installed from an external container registry or via a proxy registry inside an air-gapped environment.

{% alert level="warning" %}
Deckhouse Platform supports Basic and Bearer token authentication schemes for container registries (Basic is tried first; if it fails, Bearer is used).

If a reverse proxy is placed in front of the registry, it must correctly forward the Registry API v2 header `Docker-Distribution-API-Version: registry/2.0`. Otherwise the Basic check may fail, and the subsequent Bearer attempt may fail with the error `couldn't find bearer realm parameter`.

The following container registries were verified and are guaranteed to work:
{%- for registry in site.data.supported_versions.registries %}
[{{- registry[1].shortname }}]({{- registry[1].url }})
{%- unless forloop.last %}, {% endunless %}
{%- endfor %}.

When working with external registries, do not use an administrator account to access them from Deckhouse Platform. Create a dedicated read-only account limited to the required repository in the registry. Refer to an [example of creating](#nexus-configuration-notes) such an account.
{% endalert %}

There are several options for configuring access to external container registries during cluster installation:

- Starting from Deckhouse Platform version 1.75 — using the `deckhouse` ModuleConfig.
- Prior to Deckhouse Platform version 1.75 — using InitConfiguration (considered a legacy method, refer to the example below).

To configure access using the `deckhouse` ModuleConfig, specify the external registry access parameters in the [`settings.registry`](/modules/deckhouse/configuration.html#parameters-registry) section.

<div id="configuration-using-moduleconfig-deckhouse"></div>

Specify the parameters for accessing a third-party registry in the [`settings.registry`](/modules/deckhouse/configuration.html#parameters-registry) section of the ModuleConfig `deckhouse`.

Example:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: deckhouse
spec:
  version: 1
  enabled: true
  settings:
    registry:
      mode: Direct
      direct:
        imagesRepo: test-registry.io/some/path
        scheme: HTTPS
        username: <username>
        password: <password>
        ca: <CA>
```

{% offtopic title="Configuration of an external registry using InitConfiguration **(legacy method)**" %}

Set the following parameters in `InitConfiguration`:

* `imagesRepo: <PROXY_REGISTRY>/<DECKHOUSE_REPO_PATH>/ee`: Path to the Deckhouse Platform EE image in an external registry. Example: `imagesRepo: registry.deckhouse.io/deckhouse/ee`.
* `registryDockerCfg: <BASE64>`: Base64-encoded access credentials to the external registry.

If anonymous access is allowed to Deckhouse Platform images in the external registry, the `registryDockerCfg` should look as follows:

```json
{"auths": { "<PROXY_REGISTRY>": {}}}
```

The provided value must be Base64-encoded.

If authentication is required to access Deckhouse Platform images in the external registry, the `registryDockerCfg` should look as follows:

```json
{"auths": { "<PROXY_REGISTRY>": {"username":"<PROXY_USERNAME>","password":"<PROXY_PASSWORD>","auth":"<AUTH_BASE64>"}}}
```

Where:

* `<PROXY_USERNAME>`: Username for authenticating to `<PROXY_REGISTRY>`
* `<PROXY_PASSWORD>`: Password for authenticating to `<PROXY_REGISTRY>`
* `<PROXY_REGISTRY>`: Address of the external registry in the `<HOSTNAME>[:PORT]` format
* `<AUTH_BASE64>`: A Base64-encoded string of `<PROXY_USERNAME>:<PROXY_PASSWORD>`

The final value for `registryDockerCfg` must also be Base64-encoded.

You can use the following script to generate the `registryDockerCfg`:

```shell
declare MYUSER='<PROXY_USERNAME>'
declare MYPASSWORD='<PROXY_PASSWORD>'
declare MYREGISTRY='<PROXY_REGISTRY>'

MYAUTH=$(echo -n "$MYUSER:$MYPASSWORD" | base64 -w0)
MYRESULTSTRING=$(echo -n "{\"auths\":{\"$MYREGISTRY\":{\"username\":\"$MYUSER\",\"password\":\"$MYPASSWORD\",\"auth\":\"$MYAUTH\"}}}" | base64 -w0)

echo "$MYRESULTSTRING"
```

To support non-standard configurations of external registries, InitConfiguration provides two additional parameters:

* `registryCA`: Root certificate to validate the registry's certificate (used if the registry uses self-signed certificates).
* `registryScheme`: Protocol used to access the registry (`HTTP` or `HTTPS`). The default is `HTTPS`.
{% endofftopic %}

### Nexus configuration notes

{% alert level="warning" %}
When interacting with a `docker`-type repository in Nexus (for example, using `docker pull` or `docker push` commands), you must specify the address in the following format: `<NEXUS_URL>:<REPOSITORY_PORT>/<PATH>`.

Using the `URL` value from the Nexus repository settings is **not allowed**.
{% endalert %}

When using the [Nexus](https://github.com/sonatype/nexus-public) repository manager, the following requirements must be met:

* A proxy Docker repository must be created ("Administration" → "Repository" → "Repositories"):
  * The `Maximum metadata age` parameter is set to `0`.
* Access control must be configured:
  * Create a role named **Nexus** ("Administration" → "Security" → "Roles") with the following privileges:
    * `nx-repository-view-docker-<repository>-browse`
    * `nx-repository-view-docker-<repository>-read`
  * Create a user ("Administration" → "Security" → "Users") and assign them the **Nexus** role.

To configure Nexus, follow these steps: 

1. Create a proxy Docker repository ("Administration" → "Repository" → "Repositories") that points to the [public Deckhouse container registry](https://registry.deckhouse.io/).
   ![Create Proxy Docker Repository](../images/registry/nexus/nexus-repository.png)

1. Fill out the repository creation form with the following values:
   * `Name`: the desired repository name, e.g., `d8-proxy`.
   * `Repository Connectors / HTTP` or `HTTPS`: a dedicated port for the new repository, e.g., `8123` or another.
   * `Remote storage`: must be set to `https://registry.deckhouse.io/`.
   * `Auto blocking enabled` and `Not found cache enabled`: can be disabled for debugging; otherwise, enable them.
   * `Maximum Metadata Age`: must be set to `0`.
   * If using a commercial [edition](../glossary.html#edition) of Deckhouse Platform, enable the `Authentication` checkbox and fill in the following:
     * `Authentication Type`: `Username`.
     * `Username`: `license-token`.
     * `Password`: Your Deckhouse Platform [license key](../glossary.html#license-key).

   ![Example repository settings 1](../images/registry/nexus/nexus-repo-example-1.png)  
   ![Example repository settings 2](../images/registry/nexus/nexus-repo-example-2.png)  
   ![Example repository settings 3](../images/registry/nexus/nexus-repo-example-3.png)

1. Configure Nexus access control to allow Deckhouse Platform to access the created repository:
   * Create a **Nexus** role ("Administration" → "Security" → "Roles") with the following privileges: `nx-repository-view-docker-<repository>-browse` and `nx-repository-view-docker-<repository>-read`.

     ![Create Nexus Role](../images/registry/nexus/nexus-role.png)

   * Create a user ("Administration" → "Security" → "Users") and assign them the role created above.

     ![Create Nexus User](../images/registry/nexus/nexus-user.png)

   * Enable **Docker Bearer Token Realm** ("Administration" → "Security" → "Realms"):
     * The **Docker Bearer Token Realm** must be in the **Active** list (on the right), not in **Available** (on the left).
     * If it is not in **Active**:
       1. Find it in the **Available** list.
       1. Move it to **Active** using the arrow button.
       1. Click **Save**.
       1. **Restart Nexus** (it is required for the changes to take effect).

     ![Docker Bearer Token Realm Configuration](../images/registry/nexus/nexus-realms.png)

As a result, Deckhouse Platform images will be available at a URL as follows: `https://<NEXUS_HOST>:<REPOSITORY_PORT>/deckhouse/ee:<d8s-version>`.

### Harbor configuration notes

Use the [Harbor Proxy Cache](https://github.com/goharbor/harbor) feature.

1. Configure the registry access:
   * In the side menu, navigate to "Administration" → "Registries"
     and click "New Endpoint" to add a new endpoint for the registry.
   * In the "Provider" dropdown list, select "Docker Registry".
   * In the "Name" field, enter an endpoint name of your choice.
   * In the "Endpoint URL" field, enter `https://registry.deckhouse.io`.
   * In the "Access ID" field, enter `license-token`.
   * In the "Access Secret" field, enter your Deckhouse Platform license key.
   * Set any remaining parameters as necessary.
   * Click "OK" to confirm creation of a new endpoint for the registry.

   ![Configuring registry access](../images/registry/harbor/harbor1.png)

1. Create a new project:
   * In the side menu, navigate to "Projects" and click "New Project" to add a project.
   * In the "Project Name" field, enter a project name of your choice (for example, `d8s`).
     This name will be a part of the URL.
   * In the "Access Level" field, select "Public".
   * Enable "Proxy Cache" and in the dropdown list, select the registry created earlier.
   * Set any remaining parameters as necessary.
   * Click "OK" to confirm creation of a new project.

   ![Creating a new project](../images/registry/harbor/harbor2.png)

Once Harbor is configured, Deckhouse Platform images will be available at a URL as follows: `https://your-harbor.com/d8s/deckhouse/ee:{d8s-version}`.

### Manual loading of Deckhouse Platform images and vulnerability DB into a private registry

{% alert level="info" %}
You can check the current status of versions in the [release channels](../glossary.html#release-channel) at [releases.deckhouse.io](https://releases.deckhouse.io).
{% endalert %}

- [Download and install the Deckhouse CLI utility](../cli/d8/).

- Download Deckhouse Platform images to a dedicated directory using the `d8 mirror pull` command.

  By default, `d8 mirror pull` downloads only the current versions of Deckhouse Platform, vulnerability scanner databases (if included in the Deckhouse Platform edition), and officially delivered modules.
  For example, for Deckhouse Platform 1.59, only version 1.59.12 will be downloaded, as it is sufficient for upgrading the platform from 1.58 to 1.59.

  Run the following command (specify the edition code and license key) to download the current version images:

  ```shell
  d8 mirror pull \
    --source='registry.deckhouse.io/deckhouse/<EDITION>' \
    --license='<LICENSE_KEY>' /home/user/d8-bundle
  ```

  Where:

  - `--source`: Address of the Deckhouse container registry.
  - `<EDITION>`: Deckhouse Platform edition code (for example, `ee`, `se`, `se-plus`). By default, the `--source` parameter refers to the Enterprise Edition (`ee`) and can be omitted.
  - `--license`: Parameter for specifying the Deckhouse Platform license key for authentication in the official container registry.
  - `<LICENSE_KEY>`: Deckhouse Platform license key.
  - `/home/user/d8-bundle`: Directory where the image packages will be placed. It will be created if it does not exist.

  {% alert level="info" %}
  If the image download is interrupted, rerunning the command will resume the download, provided no more than one day has passed since the interruption.
  {% endalert %}

  Example command to download all Deckhouse Platform EE versions starting from version 1.59 (specify your license key):

  ```shell
  d8 mirror pull \
  --license='<LICENSE_KEY>' \
  --since-version=1.59 /home/user/d8-bundle
  ```

  Example command to download the current Deckhouse Platform SE versions (specify your license key):

  ```shell
  d8 mirror pull \
  --license='<LICENSE_KEY>' \
  --source='registry.deckhouse.io/deckhouse/se' \
  /home/user/d8-bundle
  ```

  Example command to download Deckhouse Platform images from an external registry:

  ```shell
  d8 mirror pull \
  --source='corp.company.com:5000/sys/deckhouse' \
  --source-login='<USER>' --source-password='<PASSWORD>' /home/user/d8-bundle
  ```

  Example command to download the vulnerability scanner database package:

  ```shell
  d8 mirror pull \
  --license='<LICENSE_KEY>' \
  --no-platform --no-modules /home/user/d8-bundle
  ```

  Example command to download all available additional module packages:

  ```shell
  d8 mirror pull \
  --license='<LICENSE_KEY>' \
  --no-platform --no-security-db /home/user/d8-bundle
  ```

  Example command to download module packages `stronghold` and `secrets-store-integration`:

  ```shell
  d8 mirror pull \
  --license='<LICENSE_KEY>' \
  --no-platform --no-security-db \
  --include-module stronghold \
  --include-module secrets-store-integration \
  /home/user/d8-bundle
  ```

  Example command to download `stronghold` module with semver `^` constraint (allows updates that don't change the leftmost non-zero digit) from version 1.2.0:

  ```shell
  d8 mirror pull \
  --license='<LICENSE_KEY>' \
  --no-platform --no-security-db \
  --include-module stronghold@1.2.0 \
  /home/user/d8-bundle
  ```

  Example command to download `secrets-store-integration` module with semver `~` constraint (allows updates that don't change the last specified digit's place) from version 1.1.0:

  ```shell
  d8 mirror pull \
  --license='<LICENSE_KEY>' \
  --no-platform --no-security-db \
  --include-module secrets-store-integration@~1.1.0 \
  /home/user/d8-bundle
  ```

  Quote the `--include-module` flag value when it contains `>=` or `<=`. Unquoted, the shell treats it as an input/output redirection.

  Example command to download the `console` module with semver `>=` constraint (any version from the specified one and above) from version 1.43.2:

  ```shell
  d8 mirror pull \
  --license='<LICENSE_KEY>' \
  --no-platform --no-security-db \
  --include-module "console@>=1.43.2" \
  /home/user/d8-bundle
  ```

  Example command to download exact version of `stronghold` module 1.2.5 and publish to all release channels:

  ```shell
  d8 mirror pull \
  --license='<LICENSE_KEY>' \
  --no-platform --no-security-db \
  --include-module stronghold@=v1.2.5 \
  /home/user/d8-bundle
  ```

{% offtopic title="Other command parameters available for use:" %}

- `--no-pull-resume`: Force the download to start from the beginning.
- `--force`: Overwrite existing packages if they conflict with the current pull operation.
- `--ignore-suspend`: Ignore [suspended release](../glossary.html#suspended-release) channels and continue mirroring. Use with caution.
- `--no-platform`: Skip downloading the Deckhouse Platform image package (`platform.tar`).
- `--no-modules`: Skip downloading module packages (`module-*.tar`).
- `--no-security-db`: Skip downloading the vulnerability scanner database package (`security.tar`).
- `--no-packages`: Skip downloading Deckhouse packages.
- `--no-installer`: Skip downloading Deckhouse [installer](../glossary.html#installer) images.
- `--only-extra-images`: Pull only extra module images without pulling main module images.
- `--skip-vex-images`: Skip downloading VEX images.
- `--include-platform` = `CONSTRAINT`: Download [Deckhouse Platform releases](../glossary.html#dp-release) by a semver constraint. Cannot be used together with `--since-version` and `--deckhouse-tag`. Always quote the constraint value: `>` and `<` are shell redirections. Examples: `--include-platform ">=1.64 <=1.68"`, `--include-platform "~1.65.0"`, `--include-platform "^1.65.0"`, `--include-platform "1.65.0"`, `--include-platform "=v1.65.3"`, or `--include-platform "=v1.65.3+stable"`.
- `--include-module` / `-i` = `name[@Major.Minor]`: Download only a specific set of modules using a whitelist (and, if needed, their minimum versions). Use multiple times to add more modules to the whitelist. These flags are ignored if used with `--no-modules`.

  The following syntax options are supported for specifying module versions. When using `>=` or `<=`, quote the whole flag value:
  - `module-name@1.3.0`: Pulls versions with semver ^ constraint (^1.3.0), including v1.3.0, v1.3.3, v1.4.1.
  - `module-name@~1.3.0`: Pulls versions with semver ~ constraint (>=1.3.0 <1.4.0), including only v1.3.0, v1.3.3.
  - `"module-name@>=1.3.0"`: Pulls versions with semver `>=` constraint, including the explicitly specified version and newer versions matching the constraint.
  - `"module-name@>=1.3.0 <=1.4.0"`: Pulls versions in the range, honoring both the lower and upper boundaries.
  - `module-name@=v1.3.0`: Pulls exact tag match v1.3.0, publishing to all release channels.
  - `module-name@=v1.3.0+stable`: Pulls exact tag match v1.3.0, publishing to the stable release channel.
  - `module-name@=bobV1`: Pulls exact tag match `bobV1`, publishing to all release channels.
- `--exclude-module` / `-e` = `name`: Skip downloading a specific set of modules using a blacklist. Use multiple times to add more modules to the blacklist. Ignored if `--no-modules` or `--include-module` is used;
- `--include-package` = `name[@version]`: Download only a specific set of packages using a whitelist. Versions and semver constraints use the same syntax as `--include-module`, including quoting rules.
- `--exclude-package` = `name[@version]`: Skip downloading a specific set of packages using a blacklist. Ignored if `--include-package` is used.
- `--modules-path-suffix`: Change the suffix of the path to the module repository in the main Deckhouse Platform registry. The default suffix is `/modules` (for example, the full path to the module repo will be `registry.deckhouse.io/deckhouse/EDITION/modules`).
- `--since-version=X.Y`: Download all Deckhouse Platform versions starting from the specified [minor version](../glossary.html#minor-version). This option is ignored if the specified version is higher than the version on the Rock Solid release channel. Cannot be used with `--deckhouse-tag`.
- `--deckhouse-tag`: Download only the specific Deckhouse Platform version (regardless of release channels). Cannot be used with `--since-version`.
- `--installer-tag=TAG`: Download a specific Deckhouse installer tag. Defaults to `latest` if omitted.
- `--proxy-registry`: Pull from a proxy/cache registry that does not support the registry catalog API. Requires `--include-platform` unless the platform is skipped with `--no-platform`, and at least one `--include-module` unless modules are skipped with `--no-modules`. Cannot be used together with `--deckhouse-tag` or `--since-version`.
- `--dry-run`: Print what would be pulled without downloading images.
- `--verbose-summary`: Print a detailed summary for every module and package with resolved versions.
- `--gost-digest`: Calculate the checksum of the final Deckhouse Platform [image bundle](../glossary.html#mirror-image-bundle) using the GOST R 34.11-2012 (Streebog) algorithm. The checksum will be displayed and written to a `.tar.gostsum` file in the folder containing the image tarball.
- `--source-login` and `--source-password`: Authentication data to access the external registry.
- `--tls-skip-verify`: Disable TLS certificate validation.
- `--insecure`: Interact with registries over HTTP.
- `--images-bundle-chunk-size=N`: The maximum file size (in GB) to split the image archive into. As a result, instead of one image archive, a set of CHUNK files will be created (for example, `d8.tar.NNNN.chunk`). To upload images from such a set, use the file name without the `.NNNN.chunk` suffix (for example, `d8.tar` for files `d8.tar.NNNN.chunk`).
- `--tmp-dir`: Path to a directory for temporary files used during image download and upload. All processing is done in this directory. It must have enough free disk space to hold the entire image bundle. Defaults to the `.tmp` subdirectory in the image bundle directory.

Additional configuration parameters for the `d8 mirror` command family are available as environment variables:

- `HTTP_PROXY` / `HTTPS_PROXY`: Proxy server URL for HTTP(S) requests not listed in the `$NO_PROXY` variable.
- `NO_PROXY`: Comma-separated list of hosts to exclude from proxying. Each entry can be an IP (`1.2.3.4`), CIDR (`1.2.3.4/8`), domain, or wildcard (`*`). IPs and domains may include a port (`1.2.3.4:80`). A domain matches itself and all subdomains. A domain starting with a `.` matches only subdomains. For example, `foo.com` matches `foo.com` and `bar.foo.com`; `.y.com` matches `x.y.com` but not `y.com`. The `*` disables proxying.
- `SSL_CERT_FILE`: Path to an SSL certificate. If set, system certificates are not used.
- `SSL_CERT_DIR`: Colon-separated list of directories to search for SSL certificate files. If set, system certificates are not used. [More info...](https://www.openssl.org/docs/man1.0.2/man1/c_rehash.html)
- `MIRROR_BYPASS_ACCESS_CHECKS`: Set this variable to `1` to disable credential validation for the registry.
{% endofftopic %}

- On the host with access to the container registry where Deckhouse Platform images should be uploaded, copy the downloaded Deckhouse Platform image bundle and install the [Deckhouse CLI](../cli/d8/).

- Upload Deckhouse Platform images to the registry using the `d8 mirror push` command.

  The `d8 mirror push` command uploads images from all packages located in the specified directory.
  If you only want to push specific packages, you can either run the command separately for each TAR image bundle by specifying the direct path to it,
  or temporarily remove the `.tar` extension from unwanted files or move them out of the directory.

  Example command to upload image packages from the `/mnt/MEDIA/d8-images` directory (provide authentication data if required):

  ```shell
  d8 mirror push /mnt/MEDIA/d8-images 'corp.company.com:5000/sys/deckhouse' \
    --registry-login='<USER>' --registry-password='<PASSWORD>'
  ```

  Before uploading the images, make sure that the target path in the container registry exists (in the example, `/sys/deckhouse`) and that the account used has write permissions.

  If you're using Harbor, you won't be able to upload images to the root of a project. Use a dedicated repository within the project to store Deckhouse Platform images.

- After uploading the images to the registry, you can proceed with installing Deckhouse Platform. Use the [getting-started guide](/products/kubernetes-platform/gs/bm-private/step2.html).

  When running the installer, use the address of your own image registry (where the images were uploaded earlier) instead of the official public Deckhouse Platform container registry. For the example above, the installer image address will be `corp.company.com:5000/sys/deckhouse/install:stable` instead of `registry.deckhouse.io/deckhouse/ee/install:stable`.

  In the [`registry`](/modules/deckhouse/configuration.html#parameters-registry) section of ModuleConfig `deckhouse`, use your registry address and authorization data (starting with Deckhouse Platform 1.75). The legacy method is to use [InitConfiguration](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#initconfiguration) (parameters [`imagesRepo`](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#initconfiguration-deckhouse-imagesrepo), [`registryDockerCfg`](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#initconfiguration-deckhouse-registrydockercfg)).

### Creating a cluster and running Deckhouse Platform without using release channels

{% alert level="warning" %}
This method should only be used if your private (isolated) registry does not contain images with release channel metadata.
{% endalert %}

If you need to install Deckhouse Platform with automatic updates disabled:

1. Use the installer image tag corresponding to the desired version. For example, to install release `v1.44.3`, use the image `your.private.registry.com/deckhouse/install:v1.44.3`.
1. Specify the appropriate version number in the [`deckhouse.devBranch`](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#initconfiguration-deckhouse-devbranch) parameter of [InitConfiguration](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#initconfiguration).  

   {% alert level="warning" %}
   **Do not specify** the [`deckhouse.releaseChannel`](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#moduleupdatepolicy-v1alpha2-spec-releasechannel) parameter in [InitConfiguration](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#initconfiguration).
   {% endalert %}

If you want to disable automatic updates in an already running Deckhouse Platform installation (including patch updates), remove the [`releaseChannel`](/modules/deckhouse/configuration.html#parameters-releasechannel) parameter from the `deckhouse` module configuration.

### Using a proxy server

{% offtopic title="Example steps for configuring a proxy server using Squid..." %}

1. Prepare a server (or virtual machine). The server must be reachable from the required cluster nodes and must have internet access.
1. Install Squid (the following examples are for Ubuntu):

   ```shell
   apt-get install squid
   ```

1. Create the Squid configuration file:

   ```shell
   cat <<EOF > /etc/squid/squid.conf
   auth_param basic program /usr/lib/squid3/basic_ncsa_auth /etc/squid/passwords
   auth_param basic realm proxy
   acl authenticated proxy_auth REQUIRED
   http_access allow authenticated
   # Specify the required port. Port 3128 is used by default.
   http_port 3128
   ```

1. Create a username and password for proxy server authentication:

   Example for user `test` with password `test` (make sure to change it):

   ```shell
   echo "test:$(openssl passwd -crypt test)" >> /etc/squid/passwords
   ```

1. Start Squid and enable it to start on server boot:

   ```shell
   systemctl restart squid
   systemctl enable squid
   ```

{% endofftopic %}

To configure Deckhouse Platform to work with a proxy server, use the [`proxy`](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#clusterconfiguration-proxy) parameter of the [ClusterConfiguration](../glossary.html#cluster-configuration) resource.

Example:

```yaml
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
cloud:
  provider: OpenStack
  prefix: main
cri: "Containerd"
proxy:
  httpProxy: "http://user:password@proxy.company.my:3128"
  httpsProxy: "https://user:password@proxy.company.my:8443"
---
# control-plane-manager module settings.
# https://deckhouse.io/modules/control-plane-manager/configuration.html
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: control-plane-manager
spec:
  version: 3
  enabled: true
  settings:
    kubernetesVersion: "Default"
    network:
      podSubnetCIDR: 10.111.0.0/16
      serviceSubnetCIDR: 10.222.0.0/16
      clusterDomain: "cluster.local"
```

{% raw %}

### Automatic proxy variable loading for users in CLI

Starting from version 1.67, the `/etc/profile.d/d8-system-proxy.sh` file is no longer configured in Deckhouse Platform to set proxy variables for users.  
To automatically load proxy variables for users in CLI, use the [NodeGroupConfiguration](/modules/node-manager/cr.html#nodegroupconfiguration) resource:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: NodeGroupConfiguration
metadata:
  name: profile-proxy.sh
spec:
  bundles:
    - '*'
  nodeGroups:
    - '*'
  weight: 99
  content: |
    {{- if .proxy }}
      {{- if .proxy.httpProxy }}
    export HTTP_PROXY={{ .proxy.httpProxy | quote }}
    export http_proxy=${HTTP_PROXY}
      {{- end }}
      {{- if .proxy.httpsProxy }}
    export HTTPS_PROXY={{ .proxy.httpsProxy | quote }}
    export https_proxy=${HTTPS_PROXY}
      {{- end }}
      {{- if .proxy.noProxy }}
    export NO_PROXY={{ .proxy.noProxy | join "," | quote }}
    export no_proxy=${NO_PROXY}
      {{- end }}
    bb-sync-file /etc/profile.d/profile-proxy.sh - << EOF
    export HTTP_PROXY=${HTTP_PROXY}
    export http_proxy=${HTTP_PROXY}
    export HTTPS_PROXY=${HTTPS_PROXY}
    export https_proxy=${HTTPS_PROXY}
    export NO_PROXY=${NO_PROXY}
    export no_proxy=${NO_PROXY}
    EOF
    {{- else }}
    rm -rf /etc/profile.d/profile-proxy.sh
    {{- end }}
```

{% endraw %}
