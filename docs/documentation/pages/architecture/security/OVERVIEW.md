---
title: Security subsystem
permalink: en/architecture/security/
search: security, security subsystem
description: Architecture of the Security subsystem in Deckhouse Platform.
extractedLinksOnlyMax: 0
extractedLinksMax: 0
---

This subsection describes the architecture of the Security subsystem of Deckhouse Platform.

The Security subsystem includes the following modules:

* [`admission-policy-engine`](/modules/admission-policy-engine/): Lets you use security policies in the cluster according to Kubernetes [Pod Security Standards](https://kubernetes.io/docs/concepts/security/pod-security-standards/). The module uses [Gatekeeper](https://open-policy-agent.github.io/gatekeeper/website/docs/) to enforce these policies.
* [`runtime-audit-engine`](/modules/runtime-audit-engine/): Implements [runtime audit](../../glossary.html#runtime-audit) (threat detection based on Linux kernel events and [Kubernetes API audit](../../glossary.html#kubernetes-api-audit) events using [Falco](https://falco.org/)). The architecture is described in ["Runtime audit"](runtime-audit.html).
* [`security-events-manager`](/modules/security-events-manager/): Performs declarative collection, processing, normalization, and delivery of [security events](../../glossary.html#security-event) from logs of applications and Kubernetes infrastructure components. The architecture is described in ["Security events"](security-events.html).
* [`operator-trivy`](/modules/operator-trivy/): Performs periodic [vulnerability scanning](../../glossary.html#vulnerability-scanning) of the Deckhouse Platform cluster.
* [`cert-manager`](/modules/cert-manager/): Manages TLS certificates in the cluster.
* [`secrets-store-integration`](/modules/secrets-store-integration/): Delivers secrets to Kubernetes applications by integrating secrets, keys, and certificates stored in external secret stores.
* [`secret-copier`](/modules/secret-copier/): Automatically copies secrets to cluster namespaces.
