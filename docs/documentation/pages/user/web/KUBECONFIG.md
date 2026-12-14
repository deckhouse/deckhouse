---
title: Web interface for generating kubeconfig
description: "Web interface for creating kubeconfig configuration files in Deckhouse Platform. Generating configuration for connecting to the cluster via d8."
permalink: en/user/web/kubeconfig.html
---

The kubeconfig generator web interface creates configuration files that let you use [`d8`](../../cli/d8/) to connect to a Kubernetes cluster managed by Deckhouse Platform.

{% alert level="warning" %}
Deckhouse Platform 1.79 will remove the previous kubeconfig generator entirely. The generator was available at a URL based on the [cluster DNS name template](../../glossary.html#public-domain-template), such as `https://kubeconfig.example.com`.

Kubeconfig files created with the previous generator will stop working after you upgrade to Deckhouse Platform 1.79. Before upgrading, follow the instructions below to generate new files in the Deckhouse Platform web UI.
{% endalert %}

## Accessing the web interface

1. On the home page of the [Deckhouse Platform web UI](ui.html), select "Kubeconfig generator" in the "Tools" panel.

   ![Opening the kubeconfig generator web interface](../../images/kubeconfig/kubeconfig.png)

1. In the window that opens, select an option:
   * "Local host" generates a user kubeconfig for authenticating on a workstation.
   * "Remote host" generates a user kubeconfig for authenticating on a remote workstation without a graphical interface.
   * "Service access" generates a service account kubeconfig for CI/CD or other tasks.

   ![Creating a configuration file](../../images/kubeconfig/kubeconfig-config.png)

1. Follow the instructions in the window to configure kubeconfig for the selected option.
