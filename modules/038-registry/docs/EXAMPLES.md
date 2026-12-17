---
title: "Module registry: usage examples"
description: "Examples for switching between registry modes in Deckhouse Platform."
---

{% alert level="warning" %}
If, during the switching process, the image of a module did not reload and the module did not reinstall, use the [instructions](/products/kubernetes-platform/documentation/v1/faq.html#what-should-i-do-if-the-module-image-did-not-download-and-the-mo) to resolve the issue.
{% endalert %}

## Enabling the module

To have the module manage how the cluster pulls images, set [`mode: Managed`](configuration.html#parameters-mode) and specify the registry to pull from:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: registry
spec:
  version: 1
  enabled: true
  settings:
    mode: Managed
    primary:
      upstream:
        host: registry.deckhouse.io
        path: /deckhouse/ee
        scheme: HTTPS
        auth:
          license: <LICENSE_KEY>
```

The module publishes a ready-made version of this for your cluster, with the address, path,
scheme, certificate authority and credentials of the registry it is already pulling from:

```bash
d8 k -n d8-system get secret registry-suggested-config -o jsonpath='{.data.registry-mc\.yaml}' | base64 -d
```

Review it, then apply it. It saves a transcription rather than typing: those values are spread
across a secret and a docker configuration blob, and retyping them by hand is where a
truncated path or the wrong authority comes from — on the one setting that decides whether the
cluster can pull at all.

To see the change take effect, use the following commands:

```bash
d8 k get registryconfig registry -o jsonpath='{.status}' | jq
d8 k get registrynodes -o custom-columns=\
NODE:.metadata.name,APPLIED:.status.observedGeneration,OK:.status.reconciled,BACKENDS:.status.activeBackends
```

## Turning the in-cluster cache on

To turn on the in-cluster cache, add the module's [`storage.cache`](configuration.html#parameters-storage-cache) ModuleConfig setting and specify a size for the store:

```yaml
spec:
  settings:
    mode: Managed
    primary:
      upstream:
        host: registry.deckhouse.io
        path: /deckhouse/ee
        auth:
          license: <LICENSE_KEY>
    storage:
      cache: true
      size: 50Gi
```

Nothing on any node is reconfigured. The container runtime already asks the node agent about
every registry, and the agent starts preferring the cache with the upstream as a fallback — so
a cache miss is a slower pull rather than a failed one, from the first moment.

To check how full the in-cluster cache is, use the following command:

```bash
d8 k get registrystorage registry -o jsonpath='{.status}' | jq '{phase,fill,leader,allReplicasFull}'
```

Turning the in-cluster cache off again is the same change in reverse, and just as safe. The blobs on disk are left
alone, so turning it on again refills from what is already there rather than from scratch — see
[how to reclaim that space](faq.html#how-do-i-remove-leftover-cache-data-from-a-node)
if you do not intend to.

## Installing an air-gapped cluster

A cluster can be installed air-gapped from the start: its images arrive from a bundle through the installer, and the
cluster never has an upstream. How such an installation works and what its limitations are is described in
[Installing from a bundle](/modules/registry/#installing-from-a-bundle).

To install an air-gapped cluster from a bundle, follow these steps:

1. Prepare a list of modules that will work in the cluster and will be added to the bundle manually. [The built-in Deckhouse Platform modules](/products/kubernetes-platform/documentation/v1/glossary.html#built-in-module) are always in the bundle (you don't need to add them to the list), while [modules from a source](/products/kubernetes-platform/documentation/v1/architecture/module-development/run/#module-source) are pulled only when you name them. If you name none, `d8 mirror pull` pulls every module of the source: for Ultimate/EE 1.78 that is 77 modules and about 75 GB, 40% of which are modules a typical cluster does not enable (`ai-*`, `code`, `sds-*`, `managed-*`). The whole bundle goes over the installer's SSH connection to the first control-plane node and lands on its disk, so needless modules cost both disk space and installation time.

   Add it to the list:

   - the cloud provider module (if an air-gapped cluster is installed in the cloud);
   - modules from the source that you need;
   - the modules in `requirements.modules` of all of the above: `d8 mirror pull` does not add dependencies.

   A module's bundles and dependencies are recorded in its `module.yaml`
   (`accessibility.editions.<edition>.enabledInBundles`, or `accessibility.editions._default.enabledInBundles` when
   there is no key for the edition; `requirements.modules`). To get this information, use the commands:

   Get a list of modules available for a specific edition:

   ```bash
   crane ls registry.deckhouse.ru/deckhouse/<EDITION>/modules
   ```

   View the `module.yaml` file for a specific module:

   ```bash
   crane export registry.deckhouse.ru/deckhouse/<EDITION>/modules/<MODULE_NAME>/release:<CHANNEL> - \
     | tar -xO module.yaml
   ```

   Example of the `module.yaml` fragment with dependencies on other modules:

   ```yaml
   requirements:
     deckhouse: ">= 1.68"
     kubernetes: ">= 1.29"
     bootstrapped: true
     modules:
       cert-manager: ">= 0.0.0"
   ```

   Push a modules you need later into the cluster with `d8 mirror push`, as described in
   [Module from source update mechanism](/products/kubernetes-platform/documentation/v1/guides/airgapped-update.html#module-from-source-update-mechanism).

1. On a machine with internet access, pull the bundle of the Deckhouse Platform version and edition you are going to install. List all modules from the list prepared in the previous step using the `--include-module` options:

   ```bash
   d8 mirror pull --source registry.deckhouse.ru/deckhouse/<EDITION> --license <LICENSE_KEY> \
     --deckhouse-tag <VERSION> --no-security-db \
     --include-module <MODULE_NAME> --include-module <MODULE_NAME> ./d8-bundle
   ```

   If the `--no-security-db` option is specified, vulnerability scanner databases are not downloaded: they are needed only if the `operator-trivy` module is enabled in the cluster.

1. Count the distinct digests in the bundle; this is the value for
   [`storage.source.expectedDigests`](configuration.html#parameters-storage-source-expecteddigests):

   ```bash
   for t in ./d8-bundle/*.tar; do tar -xOf "$t" --wildcards '*index.json'; done \
     | jq -r '.manifests[]?.digest' | sort -u > bundle-digests
   wc -l < bundle-digests
   ```

   Count across every archive of the bundle. `platform.tar` holds its `index.json` at the root, while the module
   archives hold theirs in subdirectories, so counting `platform.tar` alone gives too low a value.

   Then check that the bundle and the installer come from the same build. The installer asks the bundle for images
   by the digests recorded in it at build time, and all of them must be in the bundle:

   ```bash
   docker run --rm --entrypoint cat registry.deckhouse.ru/deckhouse/<EDITION>/install:<VERSION> \
     /deckhouse/candi/images_digests.json \
     | jq -r '.. | strings | select(startswith("sha256:"))' | sort -u > installer-digests
   comm -23 installer-digests bundle-digests | wc -l
   ```

   The command must print `0`. Otherwise the bundle and the installer differ in version or edition: in a cloud
   cluster the installation stops at its very start with `manifest descriptor ... not found`, and in a static one
   after the first node is set up, with the `deckhouse` pod left in `ImagePullBackOff` and `not found` for
   `registry.d8-system.svc:5001/system/deckhouse@sha256:...`.

1. Move the bundle to a machine inside your perimeter that you will run the installer from. The installer serves the
   bundle from this machine, and the first control-plane node reaches it through a reverse SSH tunnel, so the whole
   bundle goes over the SSH connection to the node. Pick a machine in the same network as the nodes: over a slow or
   unstable link the installation drags on or breaks off. For a cloud cluster, the cloud API must be reachable both
   from this machine and from the cluster.

1. Prepare the installation configuration:

   - Do not name a registry in InitConfiguration (`imagesRepo` and `registryDockerCfg`).
   - Add the `registry` ModuleConfig with the cache, the bundle description and no `primary.upstream`:

     ```yaml
     apiVersion: deckhouse.io/v1alpha1
     kind: ModuleConfig
     metadata:
       name: registry
     spec:
       enabled: true
       version: 1
       settings:
         mode: Managed
         storage:
           cache: true
           size: 40Gi # At least the size of the bundle.
           source:
             bundleRef: d8-mirror-bundle
             expectedDigests: 860 # The number from step 3.
     ```

   - Size the disks of the control-plane nodes. During the installation,
     [`storage.size`](configuration.html#parameters-storage-size) is not applied: the installer uploads the whole
     bundle to `/opt/deckhouse/registry` on the first control-plane node, and the only limit on writes is the reserve,
     20% of the filesystem (60 GiB at most) kept free. The cache keeps working with that data, while the other
     control-plane nodes get a copy of the image set. The root disk of every control-plane node must hold the bundle,
     the system with its container images, and the reserve. For example, a bundle of 18 GB fits a 60 GiB disk with
     `storage.size: 40Gi`.
   - Prepare the way in for updates. New images reach an air-gapped cluster only with `d8 mirror push` through the
     publication endpoint. For the endpoint to exist, set
     [`publicDomainTemplate`](/products/kubernetes-platform/documentation/v1/reference/api/global.html#parameters-modules-publicdomaintemplate),
     keep the `cert-manager` module enabled and add an
     [IngressNginxController](/modules/ingress-nginx/cr.html#ingressnginxcontroller) to the installation
     configuration. See [Air-gapped clusters](/modules/registry/#air-gapped-clusters) for details.

1. Run the installer of the same version and edition as the bundle and pass it the bundle directory with
   `--img-bundle-path`. If the installer runs in a container, mount the bundle directory into it.

   ```bash
   dhctl bootstrap \
     --ssh-user=<SSH_USER> --ssh-agent-private-keys=/tmp/.ssh/<SSH_PRIVATE_KEY_FILE> \
     --config=/config.yml \
     --img-bundle-path=/d8-bundle
   ```

1. After the installation, check that the cache is ready and the cluster has no upstream:

   ```bash
   d8 k get registrystorage registry -o jsonpath='{.status}' | jq '{phase,fill,leader}'
   d8 k get registryconfig registry -o jsonpath='{.status.effectiveUpstream}'
   ```

   `phase` must be `Ready`, and `effectiveUpstream` must be empty. `fill.total` equals `expectedDigests`, the number
   of images in the whole bundle, while `fill.filled` is how many images of the set the cluster needs the leader
   holds. So with `Ready`, `filled` is below `total`.

   Then look for pods that could not pull their image:

   ```bash
   d8 k get pods -A | grep -E 'ErrImagePull|ImagePullBackOff'
   ```

   Such a pod means that the images of its module are not in the bundle. Pull a bundle with that module
   (`d8 mirror pull --include-module <MODULE_NAME>`) and push it into the cluster with `d8 mirror push`, as described
   in [Going air-gapped](#going-air-gapped).

   Right after the installation, some modules may run versions that are not the latest on their release channel,
   with their minor updates waiting for approval: releases in `Pending` with a message about the
   `modules.deckhouse.io/approved` annotation. This has nothing to do with the cluster being air-gapped.

   ```bash
   d8 k get modulereleases | grep Pending
   ```

For `dhctl converge`, changing the number of control-plane nodes and `dhctl destroy` in an air-gapped cluster, the
installer needs no access to a registry: it gets the images it lacks from the cluster's store over the SSH connection
to a control-plane node. Use the installer of the same DP version as the one running in the cluster.

## Going air-gapped

An air-gapped cluster has no upstream (not set in the [`primary.upstream`](configuration.html#parameters-primary-upstream) parameter). For such a cluster, the cache is the only source of images, and
`d8 mirror push` is the way in. Because completeness has to be decidable before the cache can
be trusted alone, [`storage.source`](configuration.html#parameters-storage-source) must describe the expected image set.

To move a cluster to air-gap, follow these steps:

1. Pull the images on a machine that has internet access:

   ```bash
   d8 mirror pull --license <LICENSE_KEY> ./d8-bundle
   ```

1. Push them into the cluster, through the publication endpoint:

   ```bash
   PUSH_SECRET=$(d8 k -n d8-system get secret registry-storage-push -o json)
   d8 mirror push ./d8-bundle registry.example.com/system/deckhouse \
     --registry-login "$(echo "$PUSH_SECRET" | jq -r .data.username | base64 -d)" \
     --registry-password "$(echo "$PUSH_SECRET" | jq -r .data.password | base64 -d)"
   ```

   The publication endpoint exists only while the cache is enabled, `publicDomainTemplate` is set
   and the `cert-manager` module is enabled; see [Air-gapped clusters](/modules/registry/#air-gapped-clusters).

1. Describe the expected set of images in the cache, and remove the upstream:

   ```yaml
   spec:
     settings:
       mode: Managed
       storage:
         cache: true
         size: 50Gi
         source:
           bundleRef: d8-mirror-bundle
           expectedDigests: 459
   ```

The upstream is not removed from the nodes the moment you remove it from the configuration. It
is removed once the cache leader holds the whole expected set and nothing in the platform
namespaces (`kube-system` and `d8-*`) still references the upstream — this is the one transition
that could otherwise leave every node with nowhere to pull from, so it waits, and says so.
When the upstream is removed, the registry restarts, and the RegistryStorage resource may briefly
report `Failed`: this is expected, wait for it to return to `Ready`.

{% alert level="warning" %}
Workloads in other namespaces are not counted. If the images of your own workloads reference the
upstream address, move them onto the in-cluster address before removing the upstream: once it is
removed, they have nowhere to pull from.
{% endalert %}

To check the status of the transition, use the following commands:

Check whether the cache leader holds the whole expected set of images, and how many platform
workloads still name the upstream (`upstreamReferences`):

```bash
d8 k get registrystorage registry -o jsonpath='{.status}' | jq '{safeToDropUpstream,fill,upstreamReferences}'
```

A nonzero `upstreamReferences` means that a rollout of platform workloads onto the in-cluster
address has not finished. The `registry-controller` log names up to five of the referencing
objects each time the count changes. To see the last such line, run:

```bash
d8 k -n d8-system logs -l app=registry-controller -c registry-controller --prefix --tail=-1 | grep 'still names the upstream' | tail -1
```

Get the value of `effectiveUpstream`:

```bash
d8 k get registryconfig registry -o jsonpath='{.status.effectiveUpstream}' | jq
```

While `effectiveUpstream` is still set, the cluster is using it. When it becomes empty, the
cluster is air-gapped.

If the transition does not finish, find what holds it:

- The cache is not complete (`safeToDropUpstream: false` with the leader not `full`): wait for the
  fill, or check the `error` of the leader in `.status.replicas`.
- `upstreamReferences` stays above zero: finish or fix the rollout of the objects named in the
  `registry-controller` log.
- The leader is `full` and `upstreamReferences` is `0`: the upstream is held until the `syncer`
  running on the leader's node has read its store and stamped its report with `syncerStartedAt`,
  normally within two minutes of its start. This does not end while the leader's storage pod is
  not Ready, or while that pod runs a `syncer` from before this field existed (during a module
  update). Deleting the leader's storage pod is safe while the upstream is held: the new `syncer`
  reads its store and stamps its report, normally within two minutes. To see the leader's report
  and the reason the controller gives:

  ```bash
  d8 k get registrystorage registry -o json | jq '.status as $s | $s.replicas[] | select(.node == $s.leader) | {node,full,error,syncerStartedAt}'
  d8 k -n d8-system logs -l app=registry-controller -c registry-controller --prefix --tail=-1 | grep 'the upstream is held' | tail -1
  ```

To stay on the upstream instead, put the same `primary.upstream` back into the ModuleConfig: the
cluster has been using it all along and keeps doing so.

## Adding another registry

A registry that is not the source of Deckhouse Platform component images is declared as its own
resource — [RegistryUpstream](cr.html#registryupstream) — rather than another field in the ModuleConfig. Example:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: RegistryUpstream
metadata:
  name: virtualization-images
spec:
  match: images.virtualization.example.com
  upstream:
    host: vendor.example.com
    path: /virtualization
    scheme: HTTPS
    auth:
      username: robot
      password: <PASSWORD>
```

Pulls naming `images.virtualization.example.com` are then routed to `vendor.example.com/virtualization`
by the agent on every node, with the credentials and certificate authority held by the cluster
rather than by each workload. Nothing on any node is reconfigured for this.

After creating the RegistryUpstream, check that it has been accepted. The object is rejected in the following cases:

- It conflicts with the primary registry or another object claiming the same `match` value. The object is rejected rather than merged.
- It contains an invalid field, such as a `ca` that is not a PEM certificate.
- The host in `upstream.host` does not answer as a container registry, or refuses the credentials in `upstream.auth`. The `Verified` condition shows the result of the check.
- Adding the object exceeds either of the following limits:
  - Settings from no more than 256 RegistryUpstream objects can be applied at a time.
  - The combined size of the accepted objects' `spec` fields in JSON format must not exceed 256 KiB.

To check whether the object has been accepted, run the following command:

```bash
d8 k get registryupstreams -o wide
```

## Pulling from a mirror near the nodes

Nodes far from the control plane can pull the image set from a registry near them. Prepare the
registry first: it has to serve the image set by digest under one prefix. For example:

- a Harbor proxy-cache project of `registry.deckhouse.io`: the prefix is `/<project>/deckhouse/<edition>`;
- a project filled with `d8 mirror push <bundle> harbor.example.com/<project>/<path>`: the prefix is
  `/<project>/<path>`.

Then select the nodes that ask it first:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: RegistryMirror
metadata:
  name: gpu-eu
spec:
  nodeSelector:
    matchLabels:
      node.deckhouse.io/group: gpu-eu
  source:
    host: harbor.eu.example.com
    path: /d8-proxy/deckhouse/ee
    auth:
      username: robot
      password: <PASSWORD>
```

The agent on every node of the `gpu-eu` group now asks `harbor.eu.example.com` for content named by
digest before the cache or the upstream. Tags are still resolved by the cache or the upstream, and
whatever the mirror does not serve is pulled from there.

For a public project, leave out `auth`: the agent asks the mirror anonymously, with an anonymous token
where the registry wants one.

Check that the mirror has been accepted and for how many nodes:

```bash
d8 k get registrymirrors -o wide
```

The object is rejected when a node it selects is served by a mirror created earlier (the reason is
`NodeConflict`; narrow the `nodeSelector` of one of them), or when a field of `spec` is invalid
(`InvalidSpec`).

How much the mirror serves is visible in the `d8_registry_agent_mirror_requests_total` metric of
each node, by result: `hit`, `miss`, `refused`, `unavailable` and `digest_mismatch`. Many misses mean
the mirror does not hold what the nodes pull; `refused` usually means wrong credentials.

## Pulling from a private registry without declaring it

Nothing needs to be declared to pull from a registry the module does not know about. When the
module manages how images are pulled, the node agent is what the container runtime turns to for
any registry, including ones the module has no information about. An unconfigured registry is
proxied untouched, along with whatever credentials the pull request already carried.

So an ordinary `imagePullSecret` behaves exactly as it would on a cluster where this module was
never enabled.

To create a secret with the credentials of the private registry, run:

```bash
d8 k create secret docker-registry my-private-registry \
  --docker-server=private.example.com \
  --docker-username=robot \
  --docker-password=<PASSWORD>
```

To use this secret when pulling images, add it to the pod's `imagePullSecrets`:

```yaml
apiVersion: v1
kind: Pod
metadata:
  name: example
spec:
  imagePullSecrets:
  - name: my-private-registry
  containers:
  - name: app
    image: private.example.com/team/app:v1
```

It is worth creating a `RegistryUpstream` only if you want the cluster to hold the credentials
instead of every workload doing so individually, or if the registry needs a certificate authority
the nodes do not have.

## Turning the module off again

To have the module stop managing how images are pulled, set the [`mode`](configuration.html#parameters-mode) parameter to `Unmanaged`:

```yaml
spec:
  settings:
    mode: Unmanaged
```

The cluster then moves to the `primary.upstream` the module was managing with, and the
`deckhouse-registry` secret names that registry from then on. It moves only once the module's check
has accepted that upstream; until then the in-cluster registry keeps serving (for more information, see the
["Architecture"](/modules/registry/#architecture) section). Once nothing names the in-cluster registry any
more, the module's components are removed and the node configuration it wrote is withdrawn.

Cache data on the control-plane nodes is deliberately left behind: turning the cache on again
fills in only the missing images from the registry, rather than starting from scratch. If you do
not plan to use the cache again, see
[how to reclaim that space](faq.html#how-do-i-remove-leftover-cache-data-from-a-node).

## Examples for the v1 implementation

Everything below applies to a cluster still running the v1 implementation
(Deckhouse Platform up to and including 1.77), configured through the `deckhouse` ModuleConfig.
See [how the migration works](faq.html#how-does-the-migration-to-the-registry-module-work).

### Switching to the `Unmanaged` Mode

To switch an already running cluster to `Unmanaged` mode, follow these steps:

{% alert level="danger" %}
Changing the registry in `Unmanaged` mode will result in a full restart of all Deckhouse Platform components.
{% endalert %}

1. Make sure the `registry` module is enabled and running. To do this, execute the following command:

   ```bash
   d8 k get module registry -o wide
   ```

   Example output:

   ```console
   NAME       WEIGHT ...  PHASE   ENABLED   DISABLED MESSAGE   READY
   registry   38     ...  Ready   True                         True
   ```

1. Ensure the Deckhouse job queue is empty and contains no errors:

   ```shell
   d8 system queue list
   ```

   Example output:

   ```console
   Summary:
   - 'main' queue: empty.
   - 107 other queues (0 active, 107 empty): 0 tasks.
   - no tasks to handle.
   ```

1. Set the `Unmanaged` mode configuration in the [ModuleConfig `deckhouse`](/modules/deckhouse/configuration.html#parameters-registry-unmanaged). If you're using a registry other than `registry.deckhouse.io`, refer to the [`deckhouse`](/modules/deckhouse/) module documentation for correct configuration.

   Configuration example:

   ```yaml
   apiVersion: deckhouse.io/v1alpha1
   kind: ModuleConfig
   metadata:
     name: deckhouse
   spec:
     version: 1
     enabled: true
     settings:
       registry:
         mode: Unmanaged
         unmanaged:
           imagesRepo: registry.deckhouse.io/deckhouse/ee
           scheme: HTTPS
           license: <LICENSE_KEY> # Replace with your license key.
   ```

1. Check the registry switch status in the `registry-state` secret using [this guide](faq.html#how-to-check-the-registry-mode-switch-status).

   Example output:

   ```yaml
   conditions:
   # ...
     - lastTransitionTime: "..."
       message: ""
       reason: ""
       status: "True"
       type: Ready
   hash: ..
   mode: Unmanaged
   target_mode: Unmanaged
   ```

1. If you need to switch back to the old registry management method, refer to the [instruction](faq.html#how-to-migrate-back-from-the-registry-module).

{% alert level="warning" %}
This is a deprecated format for registry management.
{% endalert %}
