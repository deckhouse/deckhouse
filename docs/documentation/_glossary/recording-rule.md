---
title: Recording rule
description: A monitoring rule that computes a value from existing metrics or logs and saves the result as a new metric.
lang: en
---

A recording rule contains the name of the new metric in the `record` field and the expression that computes it. The expression is written in PromQL for metrics or in LogQL for logs. Recording rules let several [alerting rules](glossary.html#alerting-rule) and [dashboards](glossary.html#dashboard) reuse one complex computation and reduce the load when charts are displayed. They are combined into [rule groups](glossary.html#monitoring-rule-group) together with alerting rules.

For details, see [Alerts](user/monitoring/alerts.html).
