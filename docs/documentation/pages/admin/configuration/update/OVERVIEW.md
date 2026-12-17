---
title: Platform update
permalink: en/admin/configuration/update/
description: "Manage updates for Deckhouse Platform. Safe rolling updates, notifications, and configuration management for platform and cluster components."
---

Deckhouse Platform includes a built-in update management mechanism
for both the platform itself and Kubernetes cluster components.
To roll out new versions consistently and safely, Deckhouse Platform uses a five-channel update system
ranging from the newest and unstable (Alpha) to the most thoroughly tested (Rock Solid).
Each new version gradually moves through these channels,
helping identify issues early and ensuring stability in production environments.
For details on each channel, refer to the [Architecture](../../../architecture/updating.html#release-channels) section.

{% alert level="warning" %}
Deckhouse Platform does not support version downgrades.
After a release is installed, rolling the platform back to an earlier minor or [patch version](../../../glossary.html#patch-version) is not possible.

When [switching to a more stable channel](../../../architecture/updating.html#switching-to-a-more-stable-channel),
the platform remains on the current release until a newer version becomes available on that channel.

Rolling back by one [minor version](../../../glossary.html#minor-version) is possible only for the [Kubernetes (control plane) version](../platform-scaling/control-plane/updating-and-versioning.html), not for the Deckhouse Platform version.
{% endalert %}

You can configure the update process.
Both automatic and manual modes are supported, as well as [update windows](../../../glossary.html#update-window) and other parameters.
See [Update configuration](configuration.html#update-modes) for details.

An alerting system is used to track the update status and quickly report any issues.
For more information, refer to [Notification settings](notifications.html).

The following features are supported:

- [Release notifications](notifications.html#configuring-notifications): Deckhouse Platform can send release notifications via webhooks.
- [Retrieving the changelog](../../../architecture/updating.html#retrieving-the-changelog):
  Each [Deckhouse Platform release](../../../glossary.html#dp-release) includes a changelog, available both in the cluster and as part of the release notification.
- [Checking dependencies before update](../../../architecture/updating.html#checking-dependencies-before-update):
  Checks for component dependencies before proceeding with an update to prevent conflicts.

For more details on updating Deckhouse Platform in an air-gapped environment, see the [air-gapped update guide](../../../guides/airgapped-update.html).

In an [air-gapped cluster](../../../glossary.html#air-gapped-cluster) with a single [master node](../../../glossary.html#master-node), [in-cluster cache](../../../glossary.html#in-cluster-cache) pod startup may be delayed when a Deckhouse Platform update changes the cache's own images. For details, see [How is the cache updated?](/modules/registry/latest/faq.html#how-is-the-cache-updated) in the `registry` module FAQ.
