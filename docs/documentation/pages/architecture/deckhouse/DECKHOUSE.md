---
title: Deckhouse module
permalink: en/architecture/deckhouse/deckhouse.html
search: deckhouse, deckhouse-controller, modules
description: Architecture of the deckhouse module in Deckhouse Platform.
---

The [`deckhouse`](/modules/deckhouse/) module implements the core of Deckhouse Platform, performing the following operations:

- Platform updates
- Module configuration management
- Module installation and updates
- Module documentation build triggering
- Validation of custom resources managed by Deckhouse Platform modules

The module manages the following custom resources in the `deckhouse.io` API group:

- Module management:
  - [Module](../../reference/api/cr.html#module): Description, status, and publication of module information.
  - [ModuleConfig](../../reference/api/cr.html#moduleconfig): Description of user-defined module settings.
  - [ModulePullOverride](../../reference/api/cr.html#modulepulloverride): Description of module version selection overrides.
  - [ModuleRelease](../../reference/api/cr.html#modulerelease): Description, publication, and tracking of module releases.
  - [ModuleSettingsDefinition](../../reference/api/cr.html#modulesettingsdefinition): Schema, versions, and transformation rules for module settings.
  - [ModuleSource](../../reference/api/cr.html#modulesource): Description of a [module source](../../glossary.html#module-source), repository, or storage.
  - [ModuleUpdatePolicy](../../reference/api/cr.html#moduleupdatepolicy): Rules for module updates and version transition automation.

- Platform management:
  - [DeckhouseRelease](../../reference/api/cr.html#deckhouserelease): An object that defines the [Deckhouse Platform release](../../glossary.html#dp-release) (version) and platform update policy.

- Package management ([Marketplace](../marketplace/)):
  - [Application](../../reference/api/cr.html#application): An installed [instance of an application](../../glossary.html#application-instance) package and its settings.
  - [ApplicationPackage](../../reference/api/cr.html#applicationpackage): Aggregated information about a package: the repositories that provide it, the versions the [release channels](../../glossary.html#release-channel) point to, and the applications that use it.
  - [ApplicationPackageVersion](../../reference/api/cr.html#applicationpackageversion): A discovered package version: its metadata, OpenAPI schemas, and requirements.
  - [PackageRepository](../../reference/api/cr.html#packagerepository): Connection to a container registry with packages and the scan schedule.
  - [PackageRepositoryOperation](../../reference/api/cr.html#packagerepositoryoperation): A scan operation that discovers package versions in a repository.

- Utility management:
  - [CNIMigration](../../reference/api/cr.html#cnimigration): [Container Network Interface (CNI)](https://github.com/containernetworking/cni) migration process, including migration parameters and status.
  - [CNINodeMigration](../../reference/api/cr.html#cninodemigration): Status and management of CNI migration at the individual node level.
  - ObjectKeeper: A resource that links Kubernetes resources using `ownerReference`.

- Management of custom resources controlled by Deckhouse Platform modules:
  - [ConversionWebhook](/modules/deckhouse/latest/cr.html#conversionwebhook): Settings and handlers for resource conversion webhooks.
  - [ValidationWebhook](/modules/deckhouse/latest/cr.html#validationwebhook): Settings and handlers for resource validation webhooks.

## Module architecture

{% alert level="info" %}
The following simplifications are made in the diagram:

* The diagram shows containers in different pods interacting directly with each other. In reality, they communicate via the corresponding Kubernetes Services (internal load balancers). Service names are omitted if they are obvious from the context. Otherwise, the Service name is shown above the arrow.
* Pods may run multiple replicas. However, each pod is shown as a single replica in the diagram.
{% endalert %}

The Level 2 C4 architecture of the [`deckhouse`](/modules/deckhouse/) module and its interaction with other Deckhouse Platform components are shown in the following diagram:

![Deckhouse module architecture](../../images/architecture/deckhouse/c4-l2-deckhouse-deckhouse.svg)

## Module components

The module consists of the following components:

1. **Deckhouse** (Deployment): A controller that implements platform management operations.

   The controller coordinates platform management tasks using the [queueing mechanism](./queues.html).

   The [Deckhouse controller](../../glossary.html#deckhouse-controller) can run in standard mode or in [hook](https://github.com/flant/addon-operator/blob/main/docs/src/HOOKS.md) isolation mode. To enable it, create the `chroot-mode` ConfigMap in the `d8-system` namespace. In isolation mode, shell [hooks](../../glossary.html#module-hook) and module enable scripts run in a chroot environment with a limited set of mounted directories, isolating them from the controller container file system.

   If [High Availability (HA)](../../admin/configuration/high-reliability-and-availability/) mode is enabled, multiple Deckhouse controller instances are started. To ensure correct behavior, Deckhouse controllers perform leader election using the `deckhouse-leader-election` Lease resource. The controller elected as leader performs all platform management operations.

   In addition, you can set the following parameters using the Deckhouse controller:

   | Module configuration parameter | Description |
   | ------------------------------ | ----------- |
   | [`logLevel`](/modules/deckhouse/configuration.html#parameters-loglevel) | Logging level |
   | [`bundle`](/modules/deckhouse/configuration.html#parameters-bundle) | Set of modules enabled by default |
   | [`releaseChannel`](/modules/deckhouse/configuration.html#parameters-releasechannel) | Release channel |
   | [`update.mode`](/modules/deckhouse/configuration.html#parameters-update-mode) | [Update mode](../../glossary.html#update-mode) |
   | [`update.windows.days`](/modules/deckhouse/configuration.html#parameters-update-windows) | [Update windows](../../glossary.html#update-window) |

   For details about module settings, refer to the [module documentation section](/modules/deckhouse/).

   It consists of the following containers:

   * **init-downloaded-modules**: Init container that prepares the directory structure required for module operations.
   * **deckhouse** - Main container. In protected mode, the controller serves HTTPS on port `4222`. The classic addon-operator leader serves its debug API on port `9652`. With protection disabled, the kube-rbac-proxy sidecar exposes the debug API on port `4204`.
  
1. **Webhook-handler** (Deployment): Consists of a single **handler** container and implements a generic webhook for conversion and validation of custom resources managed by Deckhouse Platform.

   The component watches [ConversionWebhook](/modules/deckhouse/latest/cr.html#conversionwebhook) and [ValidationWebhook](/modules/deckhouse/latest/cr.html#validationwebhook) custom resources and, based on them, generates hook Python files for [shell-operator](https://github.com/flant/shell-operator) from templates. When `kube-apiserver` sends resource validation or conversion requests, shell-operator runs the required hook and returns the processing result.

1. **Cni-migration-manager** (Deployment): An optional component running on control plane nodes, consisting of a single **manager** container. The component manages the network plugin (CNI) switching process in the Deckhouse Platform cluster and records the current state in the CNIMigration custom resource. Migration to Flannel, Simple bridge, and Cilium is supported. For details on switching CNI in the cluster, refer to the [corresponding guide](../../guides/cni-migration.html).

   {% alert level="info" %}
   The component is created by the `detect-cni-migration` global hook when the CNIMigration custom resource exists. The CNIMigration resource is created manually by an administrator or by running the `d8 network cni-migration switch --to-cni <target cni>` command.
   {% endalert %}

1. **Cni-migration-agent** (DaemonSet): An optional component running on all cluster nodes, consisting of a single **agent** container. The component watches the CNIMigration custom resource and manages the CNINodeMigration custom resource that reflects migration state for a specific node.

   {% alert level="info" %}
   The component is created by the `detect-cni-migration` global hook when the CNIMigration custom resource exists. The CNIMigration resource is created manually by an administrator or by running the `d8 network cni-migration switch --to-cni <target cni>` command.
   {% endalert %}

## Module interactions

The module interacts with the following components:

1. **Kube-apiserver**:
   - Working with custom resources in the `deckhouse.io` API group.
   - Watching Pod and DaemonSet resources, as well as restarting Pods when the network plugin is changed.
   - Watching resources described in the ObjectKeeper custom resource.
   - Creating and updating Lease resources.
   - Creating, deleting, modifying, and watching resources described in Deckhouse Platform modules.
   - Authorizing requests.

1. [**Documentation**](/modules/documentation/): Updating documentation when a Deckhouse Platform module is added or updated.

1. **Container registry**: Retrieving module component images along with metadata when the [`registry`](/modules/registry/) module is installed in `Unmanaged` mode.

1. **`registry` module**: Retrieving module component images along with metadata when the [`registry`](/modules/registry/) module is installed in one of the following modes: `Direct`, `Proxy`, or `Local`.

The module is interacted with by the following external components:

* **Kube-apiserver**: Validation and conversion of Deckhouse Platform custom resources.
* **Prometheus-main**: Collecting metrics from the `deckhouse` and `webhook-handler` containers.
