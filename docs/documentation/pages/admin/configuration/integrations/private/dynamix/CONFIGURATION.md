---
title: Integration configuration in Basis Dynamix
permalink: en/admin/integrations/private/dynamix/configuration.html
lang: en
---

## Required parameters

- [`layout`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-layout): [Layout](../../../../glossary.html#layout)
- [`sshPublicKey`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-sshpublickey): Public key for accessing the nodes
- [`location`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-location): Name of the Basis Dynamix location where the cluster resource group is created
- [`account`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-account): Account name in the cloud
- [`storagePolicy`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storagepolicy): Name of the storage policy used by default for [virtual machine disks](../../../../glossary.html#vm-disk)
- [`provider.controllerUrl`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-provider-controllerurl), [`oAuth2Url`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-provider-oauth2url), [`appId`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-provider-appid), [`appSecret`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-provider-appsecret): API access parameters
- [`imageName`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-masternodegroup-instanceclass-imagename): OS image name
- [`externalNetwork`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-masternodegroup-instanceclass-externalnetwork): External network name
- [`nodeNetworkCIDR`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-nodenetworkcidr): Address space of the internal network (only for the `StandardWithInternalNetwork` layout)

To select a storage endpoint (SEP) and pool, set the [`storageEndpoint`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storageendpoint) and [`storagePool`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storagepool) parameters.
The [`storagePool`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storagepool) parameter requires [`storageEndpoint`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storageendpoint) in the same configuration object.
Selection and inheritance rules are described in the [Storage](load-balancing-and-storage.html#storage) section.

{% alert level="warning" %}
Changing [`storagePolicy`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storagepolicy), [`storageEndpoint`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storageendpoint), or [`storagePool`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storagepool) triggers recreation of nodes of the `CloudEphemeral` type. For details, see [Changing disk placement](load-balancing-and-storage.html#changing-disk-placement).
{% endalert %}

To apply the parameter changes, run [`dhctl converge`](../../../configuration/#modifying-cluster-configuration).

## DNS servers

If the external network doesn't provide DNS server addresses to the nodes, set them in the [`nameservers`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-nameservers) parameter.
