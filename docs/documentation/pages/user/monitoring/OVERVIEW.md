---
title: "Application and Infrastructure Monitoring"
description: "Overview of the monitoring system in Deckhouse Platform. Ready-made Grafana dashboards, Prometheus alerts, application metrics collection. Configuring monitoring for user applications and creating custom dashboards."
permalink: en/user/monitoring/
---

This section is intended for [project](../../glossary.html#project) users of the Deckhouse Platform.

Deckhouse Platform includes a built-in monitoring system
that provides convenient tools for observing the state of the infrastructure and applications.

By default, Deckhouse Platform provides a predefined set of [dashboards](../../glossary.html#dashboard) and alerts that help track key application health metrics.
They are available through the "Monitoring" section of the [Deckhouse web interface](/modules/console/).

In addition, users can:

- Collect metrics from their own applications.
- Create custom dashboards to visualize required metrics.
- Configure custom alerts and override alert thresholds.

For more information about advanced monitoring capabilities, including dashboard and metrics management,
refer to the documentation for the [`observability`](/modules/observability/) module.

## Available by default

After installing Deckhouse Platform, users have access to a basic set of tools for monitoring the cluster out of the box.

### Dashboards

Dashboards display charts with data on CPU usage, memory consumption, disk activity, and network traffic,
broken down by pods, nodes, or namespaces.

In the "Monitoring" → "Dashboards" section of the [Deckhouse web interface](/modules/console/),
users can access the following dashboard groups:

- **Ingress Nginx**: Metrics related to the Ingress NGINX Controller operation,
  including virtual host status, response codes, and request latency.
- **Resource consumption (Main)**: Key cluster and application metrics,
  including resource utilization and status of pods, controllers, and namespaces.
- **Security**: Metrics related to cluster security.

### Alerts

Alerts are automated notifications that report events requiring attention,
such as metric threshold violations or component availability issues.
For most alerts, trigger thresholds can be overridden if necessary.

By default, a Deckhouse Platform cluster includes alerts for the following types of events:

- Certificate expiration, as well as errors during certificate issuing or renewal
  (`cert-manager`, `extended-monitoring`, and `ingress-nginx` modules).
- Container image pull failures, including authentication and authorization issues, invalid image names,
  missing images in a registry, or registry unavailability (`extended-monitoring` module).
- Workload execution errors for resources such as CronJob, Deployment, DaemonSet, and StatefulSet,
  including pod creation failures, unavailable replicas, and scheduling errors (`extended-monitoring` module).
- Metric exporter unavailability, preventing Prometheus from scraping metrics (`extended-monitoring` module).
- Disk space issues, including insufficient storage space or inode exhaustion on PVCs (`extended-monitoring` module).
- Ingress NGINX Controller errors, including a high rate of `5xx` responses from backends
  (`extended-monitoring` module).
- Network performance issues (`monitoring-ping` module).

## Monitoring configuration

The following monitoring configuration options are available to Deckhouse Platform users:

- **Monitoring user applications**: You can configure metrics collection from your application
  by following the [instructions](app.html).
- **Creating custom dashboards**: You can add specialized dashboards using the [GrafanaDashboardDefinition](/modules/prometheus/faq.html#how-do-i-create-custom-grafana-dashboards) resource.
- **Configuring custom alerts**: You can define new [alerting rules](../../glossary.html#alerting-rule) in one of two ways:
  - **Recommended**: Using the [ClusterObservabilityMetricsRulesGroup](/modules/observability/cr.html#clusterobservabilitymetricsrulesgroup) and [ObservabilityMetricsRulesGroup](/modules/observability/cr.html#observabilitymetricsrulesgroup) resources of the `observability` module.
  - **Outdated**: Using the [CustomPrometheusRules](/modules/prometheus/cr.html#customprometheusrules) resource of the `prometheus` module. To see an example, refer to the [module documentation](/modules/prometheus/faq.html#how-do-i-add-alerts-andor-recording-rules).
