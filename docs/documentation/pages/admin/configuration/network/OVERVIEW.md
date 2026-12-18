---
title: "Network"
permalink: en/admin/configuration/network/
description: "Configure networking in Deckhouse Platform with CNI, ingress, egress, load balancing, and network policies. Complete network configuration and management guide."
---

Unlike basic Kubernetes installations,
Deckhouse Platform handles network configuration through modules and custom resources,
which simplifies and standardizes the setup process.

The platform supports:

- Management of incoming and outgoing traffic.
- Configuration of inter-cluster communication.
- Management of [network policies](../../../glossary.html#network-policy) and routing.
- DNS management within the Kubernetes cluster.

## Configuring and managing incoming traffic

[Incoming traffic](../network/ingress/) is managed using [Ingress controllers](../../../glossary.html#ingress-controller).
These controllers route user requests to the appropriate applications and services based on rules defined in Ingress resources.
In Deckhouse Platform, traffic can be managed at both the network level ([NLB](../../../glossary.html#nlb) – Network Load Balancer)
and the application level ([ALB](../../../glossary.html#alb) – Application Load Balancer).

## Managing outgoing traffic

Deckhouse Platform administrators can configure and manage [outgoing traffic](../network/egress/gateway.html)
to ensure correct processing and routing of all outgoing data.

Configuring outgoing traffic enables connection control and filtering,
which is especially important for secure integrations with external APIs and services.
This can be achieved by defining policies that allow or block specific traffic flows.

Outgoing traffic management is implemented using the [Egress Gateway](../../../glossary.html#egress-gateway) feature
(provided by the [`cni-cilium`](/modules/cni-cilium/) module) as well as Istio tools (via the [`istio`](/modules/istio/) module).

## Internal network configuration

Deckhouse Platform provides a wide range of options for managing the [internal network](../network/internal/configuration.html).
Administrators can configure pod-to-pod and pod-to-node communication, as well as traffic encryption using various technologies and tools.

## Configuring inter-cluster communication

Deckhouse Platform supports two approaches to organizing communication between independent and codependent clusters:

- [Multicluster](../network/alliance/multicluster.html) — combines clusters to share resources,
  balance loads, and improve fault tolerance.
  Ideal for distributed teams and infrastructure spread across regions.
- [Federation](../network/alliance/federation.html) — centralized management of multiple independent clusters
  with unified policies and synchronized configurations.
  Effective for large organizations and complex systems.

For more information on configuring inter-cluster communication, refer to [Inter-cluster communication](../network/alliance/).

## Network policies

[Network policies](./policy/configuration.html) in Deckhouse Platform describe rules that regulate interactions between objects within the cluster and define ingress and egress traffic for those objects. They isolate pods, protect against internal cluster attacks, and control access to external services and filter incoming and outgoing connections.

The section includes the following pages:

- [Kubernetes NetworkPolicy](./policy/kubernetes_networkpolicy.html) — isolation model, selectors, default policies, API limitations.
- [CiliumNetworkPolicy and CiliumClusterwideNetworkPolicy](./policy/cilium_networkpolicy.html) — Cilium extensions, entities, L7 rules, FQDN rules, audit mode.
- [Host firewall on nodes](./policy/host_firewall.html) — protecting nodes with CiliumClusterwideNetworkPolicy and `nodeSelector`.
- [Common policy examples](./policy/examples.html) — recipes for typical tasks.
- [Diagnostics and observability](./policy/troubleshooting.html) — verifying and debugging policies.

## Virtual machine networking

Virtual machines get their addresses from separate subnets listed in the `virtualMachineCIDRs` parameter of the virtualization settings. Which subnets to choose, how they differ from the pod and service networks, and how a machine gets its address is described in [Virtual machine networking](./vm-network.html).
