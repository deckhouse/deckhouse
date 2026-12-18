---
title: "Monitoring in Deckhouse Platform"
permalink: en/admin/configuration/monitoring/
description: "Configure comprehensive monitoring for Deckhouse Platform with Prometheus and Grafana. Metrics collection, alerting, dashboards, and SLA monitoring for cluster health."
extractedLinksMax: 0
relatedLinks:
  - title: "The list of alerts"
    url: ../../../reference/alerts.html
  - title: "Integration with external monitoring systems"
    url: ./alerts-integrations.html
  - title: "Web interface of the monitoring"
    url: ../../../user/web/grafana.html
  - title: "Web interface of the platform"
    url: ../../../user/web/ui.html
  - url: /modules/prometheus/
---

Deckhouse Platform provides a Kubernetes monitoring solution based on **Prometheus** and **Grafana**.
Deckhouse Platform automatically configures metrics collection in the cluster from nodes, pods, and key cluster components (etcd, kube-apiserver, CoreDNS), which enables preset [dashboards](../../../glossary.html#dashboard) for analyzing CPU, memory, disk, and network usage.

Cluster monitoring is enabled by default in the `Default` and `Managed` [module bundles](../#module-bundles).

All components, including Prometheus and Alertmanager, operate in a fault-tolerant mode and can be used in cloud environments and on bare-metal servers.

The principles of Prometheus operation is covered in [Configuring a system for collecting and storing metrics](./prometheus.html).

Several types of monitoring are implemented in Deckhouse Platform:

- [Hardware resource monitoring](#hardware-resource-monitoring)
- [Kubernetes monitoring](#kubernetes-monitoring)
- [Ingress monitoring](#ingress-monitoring)
- [Control plane monitoring](#control-plane-monitoring)
- [Network interaction monitoring](./configuring/network-and-nodes.html)
- [Extended monitoring](#extended-monitoring-mode)
- [Cluster SLA monitoring](#cluster-sla-monitoring)

Deckhouse Platform includes an [alerting system](#alerts) that supports sending event notifications, including to [external systems](#sending-alerts-to-external-systems).

## Hardware resource monitoring

Tracking of cluster hardware resource capacity is provided with graphs showing utilization of:

- CPU
- Memory
- Disk
- Network

Graphs are available with aggregation by:

- Pods
- Controllers
- Namespaces
- Nodes

## Kubernetes monitoring

The module [`monitoring-kubernetes`](/modules/monitoring-kubernetes/) is designed for basic cluster node monitoring.

It provides secure metrics collection and offers a basic set of rules for monitoring:

- Current container runtime version (docker, containerd) on the node and its compliance with versions allowed for use.
- Overall cluster monitoring subsystem health (Dead man's switch).
- Available file descriptors, sockets, free space, and inodes.
- Operation of `kube-state-metrics`, `node-exporter`, `kube-dns`.
- Cluster node state (NotReady, drain, cordon).
- Time synchronization state on nodes.
- Cases of prolonged CPU steal exceeding.
- Conntrack table state on nodes.
- Pods with incorrect state (as a possible consequence of kubelet issues) and more.

## Ingress monitoring

Statistics collection for [`ingress-nginx`](/modules/ingress-nginx/) in Prometheus is implemented with detailed metrics (response time, codes, geography, etc.), available in different dimensions (namespace, vhost, ingress). Data is visualized in Grafana with interactive dashboards.
Detailed description is available in the section about [Ingress monitoring](../network/ingress/alb/nginx.html#monitoring-and-statistics).

The module is enabled by default in the `Default` and `Managed` [module bundles](../#module-bundles).

### Disabling collection of detailed statistics from Ingress resources

By default, Deckhouse Platform collects detailed statistics from all Ingress resources in the cluster, which generates a high load on the monitoring system.

To disable statistics collection, add the label `ingress.deckhouse.io/discard-metrics: "true"` to the corresponding namespace or Ingress resource.

- Example of disabling statistics (metrics) collection for all Ingress resources in the `review-1` namespace:

  ```shell
  d8 k label ns review-1 ingress.deckhouse.io/discard-metrics=true
  ```

- Example of disabling statistics (metrics) collection for all `test-site` Ingress resources in the `development` namespace:

  ```shell
  d8 k label ingress test-site -n development ingress.deckhouse.io/discard-metrics=true
  ```

## Control plane monitoring

Control plane monitoring is provided by the [`control-plane-manager`](/modules/control-plane-manager/) module. It organizes secure metrics collection and provides a basic set of monitoring rules for the following cluster components:

- kube-apiserver
- kube-controller-manager
- kube-scheduler
- kube-etcd

## Cluster monitoring

Deckhouse Platform securely collects monitoring metrics and configures rules.

Deckhouse Platform monitoring capabilities:

- Monitoring current container runtime version (containerd) on the node and its compliance with versions allowed for use in Deckhouse Platform.
- Monitoring cluster monitoring subsystem health ("Dead man's switch").
- Monitoring available file descriptors, sockets, free space, and inodes.
- Monitoring cluster node state (NotReady, drain, cordon).
- Operation of `kube-state-metrics`, `node-exporter`, `kube-dns`.
- Monitoring time synchronization state on nodes.
- Monitoring cases of prolonged CPU steal exceeding.
- Monitoring Conntrack table state on nodes.
- Monitoring pods with incorrect state (as a possible consequence of kubelet issues).
- Monitoring control plane components (implemented by the `control-plane-manager` module).

## Extended monitoring mode

Deckhouse Platform supports an [extended monitoring](../../../glossary.html#extended-monitoring) mode via the [`extended-monitoring`](/modules/extended-monitoring/) module, allowing you to configure:

- Monitoring secrets in the cluster (Secret objects) and TLS certificate expiration in them.
- Collecting Kubernetes cluster events as metrics.
- Monitoring container image availability in registry used by controllers (Deployments, StatefulSets, DaemonSets, CronJobs).
- Monitoring objects in namespaces that have the `extended-monitoring.deckhouse.io/enabled=""` label.

The module can send alerts based on the following metrics:

- Free space and inodes on node disks
- Node utilization
- Pod and container image availability
- Certificate expiration
- Other cluster events

## Alerts

Monitoring in Deckhouse Platform includes event notifications. The standard delivery includes a set of basic warnings covering cluster state and its components. There is also the ability to add custom alerts.

For the list of all available alerts in the Deckhouse Platform monitoring system, refer to the [corresponding documentation page](../../../reference/alerts.html).

### Sending alerts to external systems

Deckhouse Platform supports sending alerts using Alertmanager:

- Via SMTP protocol
- To PagerDuty
- [To Slack](alerts-integrations.html#example-of-sending-alerts-to-slack-with-filter)
- [To Telegram](alerts-integrations.html#sending-alerts-to-telegram)
- Via Webhook
- Through any other channels supported in Alertmanager

Examples of Deckhouse Platform monitoring integration with external systems are available in [Configuring integrations](alerts-integrations.html).

## Cluster SLA monitoring

Availability assessment in Deckhouse Platform is performed by the [`upmeter`](/modules/upmeter/) module.

Composition of the `upmeter` module:

- **agent**: Runs on [master nodes](../../../glossary.html#master-node) and performs [availability probes](../../../glossary.html#availability-probe), sends results to the server.
- **upmeter**: Collects results and maintains an API server for their retrieval.
- **front**:
  - **status**: Shows availability level for the last 10 minutes (requires authorization, but it can be disabled).
  - **webui**: Shows a [dashboard](../../../glossary.html#dashboard) with statistics on probes and availability groups (requires authorization).
- **smoke-mini**: Maintains continuous *smoke testing* using StatefulSet.

The module sends about 100 metric readings every 5 minutes. This value depends on the number of enabled Deckhouse Platform modules.
