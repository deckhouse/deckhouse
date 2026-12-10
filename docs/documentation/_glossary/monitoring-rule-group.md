---
title: Monitoring rule group
description: A set of [alerting rules](glossary.html#alerting-rule) and [recording rules](glossary.html#recording-rule) with a shared evaluation interval.
lang: en
---

A rule group combines the rules of one component or application. The evaluation interval of all its rules is set in the `spec.interval` field. A group is created at the system level for the cluster and platform components, at the [project](glossary.html#project) level for project applications, or as a propagated group that is available in all projects. Metric-based and log-based rules are defined in separate custom resources of the [`observability`](/modules/observability/) module.

For details, see [Alerts](user/monitoring/alerts.html).
