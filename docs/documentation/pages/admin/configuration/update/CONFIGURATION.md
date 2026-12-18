---
title: Configuring updates
permalink: en/admin/configuration/update/configuration.html
description: "Configure update settings for Deckhouse Platform including release channels, update modes, and update policies. Automatic and manual update configuration guide."
---

Deckhouse Platform supports a flexible update mechanism,
allowing you to select [release channels](../../../architecture/updating.html#release-channels) and configure the [update mode](../../../glossary.html#update-mode).
[Release channels](../../../glossary.html#release-channel) help you balance stability with the speed of receiving new features.

The update mode configuration lets you choose between automatic or manual updates
and define [update windows](../../../glossary.html#update-window) during which new versions can be installed.
Together, these features help you avoid updates at inconvenient times and control migration to new releases.

{% alert level="info" %}
Up-to-date information about Deckhouse Platform versions available on different release channels is available at [releases.deckhouse.io](https://releases.deckhouse.io).
{% endalert %}

## Checking the current release channel

To check which release channel is used in your cluster, run the following command:

```shell
d8 k get mc deckhouse -o yaml | grep releaseChannel
```

Example output:

```console
    releaseChannel: Stable
```

## Switching release channels

To switch the release channel, specify the new channel in the [`settings.releaseChannel`](/modules/deckhouse/configuration.html#parameters-releasechannel) parameter of the [`deckhouse`](/modules/deckhouse/) module.

Example configuration using the `Stable` channel:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: deckhouse
spec:
  version: 1
  settings:
    releaseChannel: Stable
```

## Update modes

Deckhouse Platform supports two update modes that [determine](/modules/deckhouse/configuration.html#parameters-update-mode) how new versions are applied:

- **Automatic mode** — the cluster updates as soon as a new version appears on the [selected release channel](../../../architecture/updating.html#release-channels). Two configuration options are available:
  - `AutoPatch` — only [patch version](../../../glossary.html#patch-version) updates within the current [minor version](../../../glossary.html#minor-version) are applied;
  - `Auto` — both patch and minor versions are applied automatically.
- **Manual mode (`Manual`)** — both patch and minor versions are applied only after manual approval.

For automatic mode, [update windows](#update-windows) settings are available — allowed updates are applied taking [`update.windows`](/modules/deckhouse/configuration.html#parameters-update-windows) into account, if windows are configured. If no windows are set, the update is applied as soon as the version appears on the release channel.

{% alert level="info" %}
The [`update`](/modules/deckhouse/configuration.html#parameters-update) settings of the `deckhouse` module (mode and windows) apply by default to both built-in and external modules.

If a module has no dedicated update policy ([ModuleUpdatePolicy](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#moduleupdatepolicy)) and its ModuleConfig does not specify the `updatePolicy` parameter, the module inherits [`releaseChannel`](/modules/deckhouse/configuration.html#parameters-releasechannel) and [`update`](/modules/deckhouse/configuration.html#parameters-update) from the `deckhouse` ModuleConfig.
{% endalert %}

### Patch versions only within the current minor (AutoPatch)

To keep Deckhouse Platform updates within the current minor version (apply patch versions only), use the `AutoPatch` mode.

For example, if version `v1.70.1` is installed, Deckhouse Platform can automatically update to `v1.70.2`,
but will not move to `v1.71.*` without [manual approval](#manual-update-approval).

This is the default value. To set the `AutoPatch` mode explicitly, run the following command:

```shell
d8 k patch mc deckhouse --type=merge -p='{"spec":{"settings":{"update":{"mode":"AutoPatch"}}}}'
```

To approve a minor version update,
run the following command, replacing `<DECKHOUSE-VERSION>` with the target Deckhouse Platform version:

```shell
d8 k patch DeckhouseRelease <DECKHOUSE-VERSION> --type=merge -p='{"approved": true}'
```

### Automatic updates for all versions (Auto)

In the `Auto` mode, Deckhouse Platform automatically applies both patch and minor versions,
taking [update windows](#update-windows) into account if they are configured.

To enable the `Auto` mode, the following command:

```shell
d8 k patch mc deckhouse --type=merge -p='{"spec":{"settings":{"update":{"mode":"Auto"}}}}'
```

### Manual mode (Manual)

In the `Manual` mode, Deckhouse Platform receives information about new versions in the cluster,
but applying both patch and minor versions requires [manual approval](#manual-update-approval).

To enable the `Manual` mode, the following command:

```shell
d8 k patch mc deckhouse --type=merge -p='{"spec":{"settings":{"update":{"mode":"Manual"}}}}'
```

### Checking the current update mode

To determine the current [update mode](../../../glossary.html#update-mode) used in the cluster,
inspect the configuration of the [`deckhouse`](/modules/deckhouse/) module with the following command:

```shell
d8 k get mc deckhouse -o yaml
```

Example output:

```console
spec:
  settings:
    releaseChannel: Stable
    update:
      mode: AutoPatch
      windows:
      - days:
        - Mon
        from: "19:00"
        to: "20:00"
```

### How automatic updates are applied

Automatic update mode is enabled when the [`releaseChannel`](/modules/deckhouse/configuration.html#parameters-releasechannel) parameter is specified in the [`deckhouse`](/modules/deckhouse/) module configuration.
When this condition is met:

1. Deckhouse Platform checks the [release channel](../../../glossary.html#release-channel) every minute for new releases.
1. When a new release appears, Deckhouse Platform downloads it into the cluster and creates a [DeckhouseRelease](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#deckhouserelease) custom resource.
1. Once the DeckhouseRelease resource appears in the cluster,
   Deckhouse Platform applies the corresponding update according to the configured update settings
   (by default — automatically, at any time).

To view the list and status of all releases in the cluster, run the following command:

```shell
d8 k get deckhousereleases
```

{% alert level="warning" %}
Starting from Deckhouse Platform 1.70, patch version updates (for example, an update to version `1.70.2` when version `1.70.1` is installed) are applied taking [update windows](../../../glossary.html#update-window) into account. Prior to Deckhouse Platform 1.70, patch version updates are applied without regard to the update mode and windows.
{% endalert %}

#### Release pinning

*Release pinning* refers to fully or partially disabling automatic updates.

There are three ways to restrict automatic updates in Deckhouse:

- Enable manual update approval mode.

  In this mode, Deckhouse Platform will receive updates into the cluster,
  but applying patch and minor versions will require [manual approval](#manual-update-approval).
  
  To enable manual update approval mode,
  set the [`settings.update.mode`](/modules/deckhouse/configuration.html#parameters-update-mode) parameter to `Manual` in the [`deckhouse`](/modules/deckhouse/) module configuration using the following command:

  ```shell
  d8 k patch mc deckhouse --type=merge -p='{"spec":{"settings":{"update":{"mode":"Manual"}}}}'
  ```

  To approve an update, run the following command, replacing `<DECKHOUSE-VERSION>` with the target Deckhouse Platform version:

  ```shell
  d8 k patch DeckhouseRelease <DECKHOUSE-VERSION> --type=merge -p='{"approved": true}'
  ```

- Enable automatic updates for patch versions only.

  In this mode, Deckhouse Platform will receive updates into the cluster,
  but applying minor versions will require [manual approval](#manual-update-approval).
  Patch versions within the current minor version will be applied automatically,
  taking update windows into account if they are configured.

  For example, if you have Deckhouse Platform version `v1.70.1` installed,
  after enabling this mode, Deckhouse can automatically update to `v1.70.2`,
  but it will not update to `v1.71.*` without manual approval.

  To enable automatic updates for patch versions only,
  set the [`settings.update.mode`](/modules/deckhouse/configuration.html#parameters-update-mode) parameter to `AutoPatch` in the [`deckhouse`](/modules/deckhouse/) module configuration using the following command:

  ```shell
  d8 k patch mc deckhouse --type=merge -p='{"spec":{"settings":{"update":{"mode":"AutoPatch"}}}}'
  ```

  To approve a minor version update,
  run the following command, replacing `<DECKHOUSE-VERSION>` with the target Deckhouse Platform version:

  ```shell
  d8 k patch DeckhouseRelease <DECKHOUSE-VERSION> --type=merge -p='{"approved": true}'
  ```

- Manually set the target Deckhouse Platform version tag for the `deckhouse` Deployment
  and remove the [`releaseChannel`](/modules/deckhouse/configuration.html#parameters-releasechannel) parameter from the [`deckhouse`](/modules/deckhouse/) module configuration.

In this case, Deckhouse Platform will remain at the specified version,
and no information about newer available versions (DeckhouseRelease objects) will appear in the cluster.

> **Important**. This mode blocks the installation of patch releases,
> which may include critical security or bug fixes.
> If you need to receive patches within the current minor version, use the [`AutoPatch`](#patch-versions-only-within-the-current-minor-autopatch) mode
> instead of hard pinning.

Example of pinning version `v1.66.3` for Deckhouse Platform EE
and removing the `releaseChannel` parameter from the [`deckhouse`](/modules/deckhouse/) module configuration:

```shell
d8 k -ti -n d8-system exec svc/deckhouse-leader -c deckhouse -- kubectl set image deployment/deckhouse deckhouse=registry.deckhouse.io/deckhouse/ee:v1.66.3
```

```shell
d8 k patch mc deckhouse --type=json -p='[{"op": "remove", "path": "/spec/settings/releaseChannel"}]'
```

### Manual update approval

Manual approval of Deckhouse Platform updates is required in the following cases:

- The Deckhouse Platform update confirmation mode is enabled.

  This means the [`settings.update.mode`](/modules/deckhouse/configuration.html#parameters-update-mode) parameter of the [`deckhouse`](/modules/deckhouse/) module is set to either
  `Manual` (confirmation required for both patch and minor updates) or
  `AutoPatch` (confirmation required only for minor updates).

  To approve an update, run the following command, replacing `<DECKHOUSE-VERSION>` with the target version:

  ```shell
  d8 k patch DeckhouseRelease <DECKHOUSE-VERSION> --type=merge -p='{"approved": true}'
  ```

- Automatic update approval is disabled for a NodeGroup,
  for updates that might cause temporary downtime of [system components](../../../glossary.html#system-component).

  This means the [`spec.disruptions.approvalMode`](/modules/node-manager/cr.html#nodegroup-v1-spec-disruptions-approvalmode) parameter of the corresponding NodeGroup resource is set to `Manual`.

  To apply the update, set the `update.node.deckhouse.io/disruption-approved=` annotation on each node in the group:

  Example:

  ```shell
  d8 k annotate node ${NODE_1} update.node.deckhouse.io/disruption-approved=
  ```

## Update windows

Deckhouse Platform allows you to define *[update windows](../../../glossary.html#update-window)*, which are specific time intervals during which automatic updates are allowed.
Using update windows ensures that updates won’t be installed at inconvenient times
or during periods of high cluster load.

### Applying updates when update windows are configured

- If update windows are configured, Deckhouse Platform installs new versions only during the specified windows.
- If no update windows are configured,
  the update is applied as soon as a new version appears on the configured [release channel](../../../glossary.html#release-channel).

### Configuring update windows

You can manage Deckhouse Platform update windows in the following ways:

- **To control general updates**, use the [`update.windows`](/modules/deckhouse/configuration.html#parameters-update-windows) parameter in the [`deckhouse`](/modules/deckhouse/) module configuration;
- **To control updates that may lead to short-term downtime of system components**,
  use the [`disruptions.automatic.windows`](/modules/node-manager/cr.html#nodegroup-v1-spec-disruptions-automatic-windows) and [`disruptions.rollingUpdate.windows`](/modules/node-manager/cr.html#nodegroup-v1-spec-disruptions-rollingupdate-windows) parameters in the NodeGroup resource.

#### Configuration examples

- Two daily update windows: from 08:00 to 10:00 and from 20:00 to 22:00 (UTC):

  ```yaml
  apiVersion: deckhouse.io/v1alpha1
  kind: ModuleConfig
  metadata:
    name: deckhouse
  spec:
    version: 1
    settings:
      releaseChannel: EarlyAccess
      update:
        windows: 
          - from: "8:00"
            to: "10:00"
          - from: "20:00"
            to: "22:00"
  ```

- Update windows on Tuesdays and Saturdays from 18:00 to 19:30 (UTC):

  ```yaml
  apiVersion: deckhouse.io/v1alpha1
  kind: ModuleConfig
  metadata:
    name: deckhouse
  spec:
    version: 1
    settings:
      releaseChannel: Stable
      update:
        windows: 
          - from: "18:00"
            to: "19:30"
            days:
              - Tue
              - Sat
  ```

## Updating virtualization

If virtualization is enabled in the cluster, its components fall into two categories that are updated differently:

- the components that manage virtualization resources (the control layer);
- the components that run virtual machines (the "firmware").

Updating the control layer doesn't affect the virtual machines that are already running, but it drops open VNC and serial console connections while the component restarts.

Updating the "firmware" may require migrating virtual machines to the new version. Deckhouse Platform migrates a machine once, and if the migration fails, the machine owner has to move or restart it manually. To pick a suitable time for such an update, use [update windows](#update-windows) and the [manual mode](#manual-mode-manual).
