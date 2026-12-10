---
title: "Alerts"
description: "Creating alerting and recording rules, configuring notifications and viewing alerts in Deckhouse Platform via web UI or custom resources of the observability module."
permalink: en/user/monitoring/alerts.html
---

Deckhouse Platform provides tools for monitoring the state of the cluster, its components, and user applications.
The alerting system uses built-in rules to detect issues
and allows you to create custom rules and configure notification delivery.

With the Deckhouse Platform alerting system, you can:

- Create [alerting rules](../../glossary.html#alerting-rule) based on metrics.
- Organize rules into groups and manage their evaluation settings.
- Configure [notification channels](../../glossary.html#alert-notification-channel) and policies.
- Temporarily silence notifications, for example, during scheduled maintenance or testing.
- View active and resolved alerts.

You can manage alerts through the [Deckhouse web UI](/modules/console/)
or using custom resources of the [`observability`](/modules/observability/) module.

## Key concepts

The following concepts are used when working with alerts in Deckhouse Platform:

- **Alert**: A message from the monitoring system about an event or issue that meets specified conditions.
  For example, an alert may occur when CPU usage is high or an application is unavailable.

- **Alerting rule**: A rule that defines the conditions for triggering an alert.
  It contains a PromQL expression (`expr`) that the monitoring system evaluates periodically.
  If the condition holds for the specified duration (`for`), the alert enters the `firing` state.

- **[Recording rule](../../glossary.html#recording-rule)**: A rule that computes a value from existing metrics and saves the result as a new metric.
  It helps simplify complex queries and reuse computed values.

- **[Rule group](../../glossary.html#monitoring-rule-group)**: A set of alerting and recording rules.
  It allows you to group rules for the same component or application and set a shared evaluation interval.

- **Notification channel**: A way to deliver alert information to recipients, for example, by email or via Telegram.

- **[Notification policy](../../glossary.html#alert-notification-policy)**: A rule that determines which alerts should be sent to recipients and through which channels.

## Scopes

In Deckhouse Platform, monitoring rules, alerts, and notification settings are organized by scope:

- **System scope** is intended for monitoring the cluster and platform components.
  Deckhouse Platform administrators can manage system rules and notification delivery settings.

- **[Project](../../glossary.html#project) scope** is intended for monitoring applications and resources within a specific project.
  Project users can manage rules and notifications within the permissions granted to them.

- Administrators can also create **shared (propagated) rules and notification channels**
  that automatically become available in all projects.
  This allows administrators to configure common monitoring rules or manage a centralized notification channel.

## Creating an alerting rule

An alerting rule defines the conditions under which the monitoring system should generate an alert.
For example, you can create a rule that fires if the number of available application replicas
falls below the expected number and stays that way for five minutes.

{% tabs add_alert_rule %}

{% tab "Web UI" %}

To create an alerting rule through the [Deckhouse web UI](../../glossary.html#web-ui):

1. Depending on the required scope (system or project), navigate to:
   - "System" → "System Management" → "Observability" → "Monitoring" → "Alert settings" → "Metrics Rules".
   - "Projects" → "Project name" → "Observability" → "Alert settings" → "Metrics Rules".
1. Click "Create" and enter a name for the group of alerting and recording rules.
1. Click "Add trigger" and configure the required settings.
1. Click "Add" to confirm creation of the alerting rule.

![Adding an alerting rule in the Deckhouse web UI](../../images/user/monitoring/adding-alert-rule.png)

{% endtab %}

{% tab "YAML" %}

To create an [alerting rule](../../glossary.html#alerting-rule) using a custom resource of the `observability` module,
edit the configuration of the appropriate object for the required scope:

- [ClusterObservabilityMetricsRulesGroup](/modules/observability/cr.html#clusterobservabilitymetricsrulesgroup): System alerting and recording rules.
- [ObservabilityMetricsRulesGroup](/modules/observability/cr.html#observabilitymetricsrulesgroup): Project alerting and recording rules.
- [ClusterObservabilityPropagatedMetricsRulesGroup](/modules/observability/cr.html#clusterobservabilitypropagatedmetricsrulesgroup): Shared rules available in all projects.

Rules are defined in the `spec.rules` array.
An alerting rule contains an `alert` field with the alert name and an `expr` field with a PromQL expression.
Use the `for`, `labels`, and `annotations` fields to configure additional parameters.
You can set the rule evaluation interval at the group level using the `spec.interval` field.
For a detailed description of all fields, refer to the documentation for the corresponding custom resource.

The following example defines an alert that fires if Prometheus cannot scrape metrics
from the `checkout` target in the `shop` namespace for five minutes:

```yaml
apiVersion: observability.deckhouse.io/v1alpha1
kind: ObservabilityMetricsRulesGroup
metadata:
  name: checkout-alerts
  namespace: shop
spec:
  interval: 1m
  rules:
    - alert: CheckoutMetricsTargetDown
      expr: 'up{job="checkout"} == 0'
      for: 5m
```

{% endtab %}

{% endtabs %}

## Creating a recording rule

[Recording rules](../../glossary.html#recording-rule) allow you to create new metrics from the results of PromQL queries.
With recording rules, you can reuse the same complex computation in multiple alerting rules or [dashboards](../../glossary.html#dashboard)
and reduce the load when displaying charts.

{% tabs add_record_rule %}

{% tab "Web UI" %}

To create a recording rule through the Deckhouse web UI:

1. Depending on the required scope (system or [project](../../glossary.html#project)), navigate to:
   - "System" → "System Management" → "Observability" → "Monitoring" → "Alert settings" → "Metrics Rules".
   - "Projects" → "Project name" → "Observability" → "Alert settings" → "Metrics Rules".
1. Click "Create" and enter a name for the group of alerting and recording rules.
1. Click "Add metric" and configure the required settings.
1. Click "Add" to confirm creation of the metric.

![Adding a recording rule in the Deckhouse web UI](../../images/user/monitoring/adding-record-rule.png)

{% endtab %}

{% tab "YAML" %}

To create recording rules using custom resources, use the same resources as for alerting rules:

- [ClusterObservabilityMetricsRulesGroup](/modules/observability/cr.html#clusterobservabilitymetricsrulesgroup): System alerting and recording rules.
- [ObservabilityMetricsRulesGroup](/modules/observability/cr.html#observabilitymetricsrulesgroup): Project alerting and recording rules.
- [ClusterObservabilityPropagatedMetricsRulesGroup](/modules/observability/cr.html#clusterobservabilitypropagatedmetricsrulesgroup): Shared rules available in all projects.

To define a recording rule, use the `record` field with the new metric name instead of the `alert` field.
For a detailed description of all fields,
refer to the documentation for the corresponding custom resource of the `observability` module.

The following example defines a recording rule that saves the `checkout:metrics_scrape_failed` metric with a value of `1`
if scraping metrics from the target fails, or `0` if scraping succeeds:

```yaml
apiVersion: observability.deckhouse.io/v1alpha1
kind: ObservabilityMetricsRulesGroup
metadata:
  name: checkout-metrics
  namespace: shop
spec:
  interval: 1m
  rules:
    - record: checkout:metrics_scrape_failed
      expr: 'up{job="checkout"} == bool 0'
```

{% endtab %}

{% endtabs %}

### Log-based metrics

Deckhouse Platform also supports recording rules based on logs using LogQL expressions.
Metrics are computed by the `logs-ruler` service, which runs LogQL queries against the cluster's log storage backend.
The resulting time series are exposed as standard Prometheus metrics.

For more information about log-based recording rules, refer to the [`observability`](/modules/observability/record_rules.html#recording-rules-from-logs-logql) module documentation.

{% tabs add_record_logql_rule %}

{% tab "Web UI" %}

To create a log-based recording rule through the [Deckhouse web UI](../../glossary.html#web-ui):

1. Depending on the required scope (system or project), navigate to:
   - "System" → "System management" → "Observability" → "Monitoring" → "Alert settings" → "Log-based Metrics".
   - "Projects" → "Project name" → "Observability" → "Alert settings" → "Log-based Metrics".
1. Click "Create" and enter a name for the group of alerting and recording rules.
1. Click "Add metric" and configure the required settings.
1. Click "Add" to confirm creation of the metric.

![Adding a log-based recording rule in the Deckhouse web UI](../../images/user/monitoring/adding-log-based-record-rule.png)

{% endtab %}

{% tab "YAML" %}

To create a log-based recording rule using a custom resource of the `observability` module,
edit the configuration of [ClusterObservabilityLogsRulesGroup](/modules/observability/cr.html#clusterobservabilitylogsrulesgroup) for system recording rules or [ObservabilityLogsRulesGroup](/modules/observability/cr.html#observabilitylogsrulesgroup) for project recording rules.

In the following example, application logs in the `my-project` namespace are available in streams labeled `app="my-app"`.
The `observability` module adds the `namespace` label to the LogQL selector based on the resource's namespace.
The following rule runs once a minute to calculate the average number of log lines containing `error` per second
over the last five minutes:

```yaml
apiVersion: observability.deckhouse.io/v1alpha1
kind: ObservabilityLogsRulesGroup
metadata:
  name: app-errors
  namespace: my-project
spec:
  interval: 1m
  rules:
    - record: app_log_errors_per_second
      expr: 'sum(rate({app="my-app"} |= "error" [5m]))'
```

You can use the `app_log_errors_per_second` metric in PromQL expressions,
for example, in ObservabilityMetricsRulesGroup [alerting rules](../../glossary.html#alerting-rule).

{% endtab %}

{% endtabs %}

## Configuring notification channels

After creating alerting rules, you can configure alert notification delivery.

Deckhouse Platform supports the following channels:

- `Email`: Send notifications by email.
- `Telegram`: Send notifications to Telegram.
- `Slack`: Send notifications to Slack.
- `Webhook`: Forward notifications to an external system over HTTP.
- `ExpressMessenger`: Send notifications to eXpress.
- `Zabbix`: Forward alerts to Zabbix.

[Notification channels](../../glossary.html#alert-notification-channel) can be scoped to the system or a [project](../../glossary.html#project), or shared across all projects.

{% tabs add_notification_channel %}

{% tab "Web UI" %}

To configure a notification channel through the [Deckhouse web UI](../../glossary.html#web-ui):

1. Depending on the required scope (system or project), navigate to:
   - "System" → "System management" → "Observability" → "Monitoring" → "Alert settings" → "Notification Channels".
   - "Projects" → "Project name" → "Observability" → "Alert settings" → "Notification Channels".
1. Click "Create" and configure the required settings.
1. Click "Create" to confirm creation of the channel.

![Creating a notification channel in the Deckhouse web UI](../../images/user/monitoring/adding-notification-channel.png)

{% endtab %}

{% tab "YAML" %}

To configure a notification channel using a custom resource of the `observability` module,
edit the configuration of the appropriate resource for the required scope:

- [ClusterObservabilityNotificationChannel](/modules/observability/cr.html#clusterobservabilitynotificationchannel): A system notification channel.
- [ObservabilityNotificationChannel](/modules/observability/cr.html#observabilitynotificationchannel): A project notification channel.
- [ClusterObservabilityPropagatedNotificationChannel](/modules/observability/cr.html#clusterobservabilitypropagatednotificationchannel): A shared channel for all projects.

The following example configures delivery of project alert notifications to the specified webhook URL:

```yaml
apiVersion: observability.deckhouse.io/v1alpha1
kind: ObservabilityNotificationChannel
metadata:
  name: checkout-webhook
  namespace: shop
spec:
  type: Webhook
  webhook:
    url: https://alerts.example.com/webhook
```

{% endtab %}

{% endtabs %}

Creating a channel alone does not determine which alerts are sent through it.
You also need to configure a [notification policy](../../glossary.html#alert-notification-policy).

## Configuring notification policies

A notification policy determines which alerts should be sent to the selected channel.
For example, you can send critical alerts to the on-call team's Telegram channel and less critical alerts by email.

When configuring a policy, you specify conditions for selecting alerts by their labels.
System policies can use only system channels.
Project policies can use project channels and shared channels provided by an administrator.

{% tabs add_notification_policy %}

{% tab "Web UI" %}

To configure a notification policy through the Deckhouse web UI:

1. Depending on the required scope (system or project), navigate to:
   - "System" → "System management" → "Observability" → "Monitoring" → "Alert settings" → "Notification Policies".
   - "Projects" → "Project name" → "Observability" → "Alert settings" → "Notification Policies".
1. Click "Create" and configure the required settings.
1. Click "Create" to confirm creation of the policy.

![Creating a notification policy in the Deckhouse web UI](../../images/user/monitoring/adding-notification-policy.png)

{% endtab %}

{% tab "YAML" %}

To configure a notification policy using a custom resource of the `observability` module,
edit the configuration of [ClusterObservabilityNotificationPolicy](/modules/observability/cr.html#clusterobservabilitynotificationpolicy) for a system notification delivery policy or [ObservabilityNotificationPolicy](/modules/observability/cr.html#observabilitynotificationpolicy) for a [project](../../glossary.html#project) notification delivery policy.

In the following example, the policy selects an alert by its `alertname` label
and routes notifications to the channel created earlier.
While the alert is active, its notification is repeated once an hour.

```yaml
apiVersion: observability.deckhouse.io/v1alpha1
kind: ObservabilityNotificationPolicy
metadata:
  name: checkout-notifications
  namespace: shop
spec:
  alert:
    selector:
      matchLabels:
        alertname: CheckoutMetricsTargetDown
  notification:
    channel:
      kind: ObservabilityNotificationChannel
      name: checkout-webhook
      parameters: {}
    repeatInterval: 1h
```

{% endtab %}

{% endtabs %}

## Temporarily silencing notifications

During maintenance or testing, you may need to temporarily silence notifications about expected events.
To do this, use a [notification silence](../../glossary.html#alert-silence).
It allows you to specify conditions for selecting alerts and a period during which their notifications will not be delivered.

Silencing notifications does not resolve the cause of an alert or stop evaluation of its conditions.
The alert remains in the monitoring system, but its notifications are temporarily suppressed.

{% tabs add_notification_silence %}

{% tab "Web UI" %}

To configure a notification silence through the [Deckhouse web UI](../../glossary.html#web-ui):

1. Depending on the required scope (system or project), navigate to:
   - "System" → "System management" → "Observability" → "Monitoring" → "Alert settings" → "Notification Silences".
   - "Projects" → "Project name" → "Observability" → "Alert settings" → "Notification Silences".
1. Click "Create" and configure the required settings.
1. Click "Create" to confirm creation of the silence.

![Creating a notification silence in the Deckhouse web UI](../../images/user/monitoring/adding-notification-silence.png)

{% endtab %}

{% tab "YAML" %}

To configure a notification silence using a custom resource of the `observability` module,
edit the configuration of [ClusterObservabilityNotificationSilence](/modules/observability/cr.html#clusterobservabilitynotificationsilence)to silence system notifications or [ObservabilityNotificationSilence](/modules/observability/cr.html#observabilitynotificationsilence) to silence project notifications.

The following example silences notifications for the `CheckoutMetricsTargetDown` alert in the `shop` namespace for one hour:

```yaml
apiVersion: observability.deckhouse.io/v1alpha1
kind: ObservabilityNotificationSilence
metadata:
  name: checkout-maintenance
  namespace: shop
spec:
  startsAt: "2026-12-01T02:00:00Z"
  endsAt: "2026-12-01T03:00:00Z"
  selector:
    matchLabels:
      alertname: CheckoutMetricsTargetDown
```

{% endtab %}

{% endtabs %}

## Viewing active alerts

To check that alerts work after configuring monitoring rules and notifications,
view the list of active and resolved alerts:

- In the Deckhouse web UI, navigate to the section for the alert scope:
  - "System" → "System management" → "Observability" → "Monitoring" → "Active alerts".
  - "[Projects](../../glossary.html#project)" → "Project name" → "Observability" → "Active alerts".

- In the command line, run a respective command:

  - To view alerts in a namespace:

    ```shell
    d8 k get observabilityalerts -n <NAMESPACE>
    ```

    In `<NAMESPACE>`, specify the namespace to view alerts in.

  - To view system alerts:

    ```shell
    d8 k get clusterobservabilityalerts
    ```
