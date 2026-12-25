# KubeletEnsureSecretPulledImages: how it works and what it changes for Deckhouse clusters

This note explains the mechanics of the Kubernetes feature gate `KubeletEnsureSecretPulledImages`
(KEP-2535, "Ensure secret pulled images"), why Deckhouse enables it, and the operational
consequences that both Deckhouse developers and cluster users must be aware of.

## Why the feature exists

The CIS Kubernetes Benchmark check 1.2.12 historically required the `AlwaysPullImages`
admission plugin on kube-apiserver. The problem it addresses is a multi-tenancy leak through
the node image cache: if a Pod in namespace A pulls a private image using its own credentials,
a Pod in namespace B could later run the same image with `imagePullPolicy: IfNotPresent`
without having any credentials, because the kubelet never re-checked authorization for
locally cached images.

`KubeletEnsureSecretPulledImages` closes the same hole on the kubelet side, without the
constant re-pull traffic that `AlwaysPullImages` admission causes. Upstream kube-bench
does not know about the feature gate and requires the admission plugin unconditionally.
Deckhouse patches this check in its operator-trivy CIS bundle: on Kubernetes 1.35 and
newer the check passes without the admission plugin, while on 1.33–1.34 it still
requires `AlwaysPullImages` — enabling the kubelet feature gate does not make the check
pass on those versions.

Deckhouse enables the gate in the kubelet configuration for all supported Kubernetes
versions >= 1.33 (`candi/bashible/common-steps/all/064_configure_kubelet.sh.tpl`). In
Kubernetes 1.35 the feature is beta and enabled by default upstream; in 1.33–1.34 it is
alpha and Deckhouse turns it on explicitly.

## How the kubelet decides

The kubelet keeps **image pull records**: for each image reference it remembers which
credentials (a hash of the Pod's `imagePullSecrets` set, node-wide config, or "anonymous")
successfully pulled the image, and when. Records are kept in memory and checkpointed to
disk on the node. On every container start the kubelet resolves the image as follows:

1. **Image is not on the node** — pull with the Pod's credentials; a pull record is created.

2. **Image is on the node and a pull record matches the Pod's credentials** — the image is
   used locally; the registry is not contacted at all. This is the fast path: local
   verification has priority, so a registry outage does not affect Pods whose credentials
   match the recorded ones.

3. **Image is on the node and there is no pull record for it** — the image is treated as
   *pre-pulled* (loaded by crictl, pulled before the feature was enabled, or records were
   lost). With the default policy (`NeverVerifyPreloadedImages`) it is used without
   verification.

4. **Image is on the node but the existing record was made with different credentials** —
   the kubelet must re-pull the image with the Pod's credentials before allowing the start.
   If the registry is unreachable or anonymous pull is not allowed, the Pod gets stuck in
   `ImagePullBackOff` **even though the image is present on the node**.

Additional nuances:

- **Credential rotation.** Credentials that were already recorded continue to verify
  locally without registry access. New or rotated credentials force a re-pull — the first
  Pod using them needs the registry to be reachable.
- **Interaction with `imagePullPolicy`.** `IfNotPresent` and `Never` now imply a
  credential check against the recorded pull credentials. `Always` is unchanged: the
  runtime pulls (and validates) every time anyway.
- **Pull policy defaulting is untouched.** The usual rules apply (`:latest` or no tag →
  `Always`, otherwise `IfNotPresent`), and they still matter: with `Always`, every start
  requires a reachable registry regardless of this feature.
- **First enablement / record loss.** When the gate is enabled for the first time — or the
  directory holding pull records is removed — every image already on the node is considered
  pre-pulled and gets no verification until it is pulled again through the kubelet.
- **The verification level is configurable** via `imagePullCredentialsVerificationPolicy`
  in the kubelet config (`NeverVerify`, `NeverVerifyPreloadedImages` — the upstream
  default, `NeverVerifyAllowlistedImages`, `AlwaysVerify`) with an optional
  `preloadedImagesVerificationAllowlist`. Deckhouse does not set these fields, so clusters
  run with the upstream default `NeverVerifyPreloadedImages`.

## What this means for a Deckhouse cluster

- **Upgrade path changes behavior.** On clusters upgrading from Kubernetes 1.31/1.32 to
  1.33+, cached private images are treated as pre-pulled (case 3), so existing Pods keep
  starting. From that moment on, every new pull creates a record, and case 4 starts
  applying: a Pod whose credentials do not match the recorded ones will trigger a re-pull.
  A freshly installed 1.34+ cluster has records from the very first boot, so the strict
  behavior is in effect from day one.
- **Deckhouse module images are pulled with the `deckhouse-registry` secret.** Pods that
  use the same secret (directly or via a ServiceAccount) hit the fast path. Pods that use
  the same image *without* that secret — e.g. user workloads referencing a Deckhouse
  module image — fall into case 4: the kubelet attempts a re-pull, anonymous auth fails,
  and the Pod hangs in `ImagePullBackOff` despite the image being cached locally. Any
  Deckhouse component that starts user Pods from module images must ensure the matching
  pull secret is attached to the Pod or its ServiceAccount.
- **Registry availability matters more than before.** Any credential mismatch, any first
  pull with new credentials, and any `imagePullPolicy: Always` start now require the
  registry to be reachable. Air-gapped and registry-HA-sensitive environments are affected
  the most.
- **Example of what can break for users: Jupyter Notebook and similar pre-pulled-image
  setups.** A common scheme: a DaemonSet pre-pulls the Jupyter Notebook image to every node, and
  users create Jupyter Notebook instances in their own namespaces without any registry pull secret,
  relying on the cached image. Once the image gets a pull record with different
  credentials, the kubelet tries to re-pull it (anonymously for these Pods), and the
  Jupyter Notebook Pod may hang in `ImagePullBackOff`. Such setups need a matching pull secret in
  the Pod or its ServiceAccount.
