{%- include getting_started/global/partials/NOTICES_ENVIRONMENT.liquid %}

Prepare the {{ page.platform_name[page.lang] }} environment so that Deckhouse Platform can manage the resources of the virtualization platform. The full procedure is described on the [environment preparation page](/modules/cloud-provider-zvirt/environment.html) of the `cloud-provider-zvirt` module.

Deckhouse Platform requires zVirt version 4.0–4.4.

Perform the following preliminary steps in zVirt:

1. Prepare a zVirt user with permissions to access the API and manage virtual machines. At the installation step, specify the login and password of this user in the [`d8-credentials` Secret](/modules/cloud-provider-zvirt/environment.html#credentials-secret) of the configuration file.
1. [Prepare an operating system image](/modules/cloud-provider-zvirt/environment.html#prepare-an-operating-system-image).
1. [Prepare a virtual machine template](/modules/cloud-provider-zvirt/environment.html#prepare-a-virtual-machine-template).
1. Find out the IDs of the zVirt cluster, the vNIC profile, and the storage domain. You need them for the configuration file at the installation step. Getting the vNIC profile ID is described in the ["How to get the vNIC profile ID?"](/modules/cloud-provider-zvirt/faq.html#how-to-get-the-vnic-profile-id) section.
