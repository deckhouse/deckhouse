---
title: Alerting rule
description: A monitoring rule that defines the conditions under which the Deckhouse Platform monitoring system creates an [alert](glossary.html#alert).
lang: en
---

An alerting rule contains the alert name and a PromQL expression (`expr`) that the monitoring system evaluates periodically. When the expression holds for the duration set in `for`, the alert enters the `firing` state. Alerting rules are combined into [rule groups](glossary.html#monitoring-rule-group) and are created in the [Deckhouse web UI](glossary.html#web-ui) or with custom resources of the [`observability`](/modules/observability/) module.

For details, see [Alerts](user/monitoring/alerts.html).
