---
title: Logging
permalink: en/admin/configuration/logging/
description: "Configure logging in Deckhouse Platform with built-in log collection, delivery, and storage. Centralized logging solution for cluster monitoring and troubleshooting."
---

Deckhouse Platform provides built-in tools for log collection,
delivery, and short-term storage.

Deckhouse Platform logging capabilities:

- Collect logs from cluster pods and nodes.
- Process logs, including metadata enrichment and message filtering.
- Deliver to various storage and analysis systems, including Loki, Elasticsearch, Splunk, and others.
- [Short-term log storage](../../../glossary.html#short-term-log-storage) in the cluster with search and visualization capabilities through Grafana.

The following sections describe how to configure log collection and delivery,
as well as organize their short-term storage within the cluster.
