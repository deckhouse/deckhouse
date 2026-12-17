---
title: "Registry Module"
description: "How a Deckhouse Platform cluster pulls container images: through an in-cluster cache, from an upstream registry, or fully air-gapped."
---

The module is used to manage the pull paths for container images of Deckhouse Platform components, and for images from additional registries (vendor or your own).

The current implementation of the module and the v1 implementation, used in Deckhouse Platform up to and including 1.77, are described below.

{% alert level="info" %}
A cluster where the v1 implementation of this module has never run uses the current one right away. A cluster where the v1 implementation has run keeps using it until it is switched to the `Unmanaged` state, after which the migration completes on its own. The process is described in [How does the migration to the registry module work](faq.html#how-does-the-migration-to-the-registry-module-work).
{% endalert %}

## Current implementation

### Modes of operation

The module can run in one of the following modes (selected with the [`mode`](configuration.html#parameters-mode) parameter):

- `Unmanaged` (the default mode). In this mode the module does not manage the pull paths of Deckhouse Platform components. With [`mode: Unmanaged`](configuration.html#parameters-mode) the cluster keeps pulling images from the registry it was installed with (set during cluster bootstrap in the [`deckhouse`](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#initconfiguration-deckhouse) parameter in InitConfiguration). None of the module's components are created in this mode. A cluster switched to `Unmanaged` from `Managed` moves to the `primary.upstream` the module was managing with instead, once the module's check has accepted that upstream (for more information, see the ["Architecture"](#architecture) section).
- `Managed`. In this mode the module manages the pull paths for container images. The cluster administrator hands the pull path to the module by setting the `mode: Managed` parameter.

  In this mode (when the module manages the pull paths) the following independent settings are used:

  - [`primary.upstream`](configuration.html#parameters-primary-upstream) — the registry images are pulled from. If not set, the cluster is considered air-gapped: the only source becomes the in-cluster cache, filled with the `d8 mirror push` command.
  - [`storage.cache`](configuration.html#parameters-storage-cache) — controls the in-cluster cache on the control-plane nodes. If set, a registry is deployed on the control-plane nodes. All nodes pull images from it, with the upstream staying a fallback path while the cache is being filled.

  Turning the cache on or off, changing the registry, changing credentials — each of these is an ordinary reconfiguration, possible at any time and in any order. Exactly one change has a condition attached: when the [upstream](configuration.html#parameters-primary-upstream) is removed to go air-gapped, the module waits until the in-cluster cache holds the whole expected image set and no workload in the `kube-system` and `d8-*` namespaces references the upstream any more — only then do images stop being pulled from the registry set in `primary.upstream`. Workloads in other namespaces are not counted: move the ones whose images reference the upstream address onto the in-cluster address before removing the upstream. While this is in progress, the [`D8RegistryAirGapTransitionHeld`](faq.html#what-do-the-registry-alerts-mean) alert fires. If the switch to the in-cluster cache happened right after the upstream was removed, every node could be left with nowhere to pull images from.

  The cache reclaims its own disk space. Nothing else ever removes data from it — every release adds a slice of the repository — so a sweep removes the slices of releases the cluster has already passed through, keeping the deployed release and the one before it. It runs on a schedule (nightly by default), once the cache holds a new image set — after a Deckhouse Platform update, or after a module is enabled or updated — and when the store refuses writes. A sweep does not interrupt serving, but it pauses filling the replica's store and can fail a `d8 mirror push` started during it, which is why it defaults to a nighttime hour. It can also be run right away with a [RegistryOperation](cr.html#registryoperation) object. For details, see the [`storage.garbageCollection`](configuration.html#parameters-storage-garbagecollection) parameter and the FAQ section [The cache keeps growing. What reclaims it](faq.html#the-cache-keeps-growing-what-reclaims-it).

The [`primary.upstream`](configuration.html#parameters-primary-upstream) and [`storage.cache`](configuration.html#parameters-storage-cache) parameters together cover every supported configuration:

| `primary.upstream` | `storage.cache` | What the cluster does |
|---|---|---|
| set | `false` | Nodes pull images directly from the upstream. Nothing is deployed on the control-plane nodes |
| set | `true` | The cache acts as a pass-through: filled from the upstream on demand and ahead of time |
| not set | `true` | Air-gapped. The cache is the only source, and `d8 mirror push` is the only way in |
| not set | `false` | The configuration is rejected: nodes would have nowhere to pull images from |

#### Installer behavior when no container image registry is configured

The installer creates the `registry` ModuleConfig with `mode: Managed` and `primary.upstream` pointing to the public Deckhouse Open/CE registry `registry.deckhouse.io/deckhouse/ce`, and warns about it in its output when the installation configuration specifies no container image registry in any of the following places:

- [InitConfiguration](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#initconfiguration-deckhouse)
- The `registry` section of the `deckhouse` ModuleConfig
- The `registry` ModuleConfig (the ModuleConfig is absent)

This applies only when the installation configuration contains a ClusterConfiguration and the container runtime is managed by Deckhouse Platform (`defaultCRI` is `Containerd` or `ContainerdV2`). In a Managed Kubernetes cluster (without ClusterConfiguration) and with `defaultCRI: NotManaged`, the installer does not create this ModuleConfig.

Under the same conditions, the installer rejects a configuration in which the `registry` ModuleConfig sets `mode: Unmanaged` (or omits `mode`, which means the same) or `enabled: false` and no registry is specified elsewhere. In this case, the nodes would have nowhere to pull images from. Specify the registry from which nodes pull images directly in one of the following ways:

- Via the [`deckhouse`](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#initconfiguration-deckhouse) parameter in InitConfiguration (`imagesRepo` and `registryDockerCfg`).
- By setting `mode: Managed` with `primary.upstream` in the `registry` ModuleConfig. A private or mirror registry populated with `d8 mirror push` can serve as `primary.upstream`. To install an air-gapped cluster from an image bundle instead, set `enabled: true` and `mode: Managed` with `storage.cache: true` and `storage.source`, without `primary.upstream`, and pass the bundle to the installer with the `--img-bundle-path` flag.

The installer also refuses a `registry` ModuleConfig that specifies `primary` or `storage` without `mode: Managed`, as the module's schema does: in the default `Unmanaged` mode these settings would have no effect.

### Additional registries

`primary.upstream` is deliberately the only registry configurable through the module. It is used for the images of Deckhouse Platform components. Additional registries (a vendor's, needed by some module, or your own) are declared as a separate [RegistryUpstream](cr.html#registryupstream) resource. Example:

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
    auth:
      username: robot
      password: <PASSWORD>
```

This approach — declaring an additional registry as a separate resource — was chosen because a module or a user adding their own registry should not have to edit a ModuleConfig they don't own. Such registries are always transit: pulls are routed through the node agent so that credentials and CA certificates live in one place, but nothing from them is ever cached.

### Mirrors for remote nodes

Nodes far from the control plane, such as GPU workers in another region, pull every image from the in-cluster cache on the control-plane nodes or from the upstream. For large images this is slow, and the nodes wait for it. A [RegistryMirror](cr.html#registrymirror) points a group of nodes at a registry near them that holds a copy of the image set, such as a Harbor proxy-cache project. You run and fill that registry yourself; the cluster only decides which nodes ask it, and for what.

The agent on a selected node asks the mirror for manifests and blobs named by digest only. Tags are resolved by the cache or the upstream as before, so which version runs stays the cluster's decision, and the content the mirror serves is checked against its digest. If the mirror does not hold an image, refuses the request or does not answer, the pull goes to the cache or the upstream, as without a mirror. A node is served by one mirror at most.

A mirror takes effect in the `Managed` mode of the module. See [the example](examples.html#pulling-from-a-mirror-near-the-nodes).

### Architecture

<!--- Source: mermaid code from docs/internal/MANAGED.md --->

#### The node agent

On every node of the cluster, an agent (registry-agent) is deployed as a static pod. The container runtime is pointed at it (`127.0.0.1:5001`, through containerd's `_default` fallback directory) and gets access to registries through it, passing the original registry name along in the request.

This achieves the following:

- **Node configuration is static.** Adding a registry, turning the in-cluster cache on, rotating credentials — none of this changes the configuration on any node, because the container runtime accesses registries through the agent.
- **Registry credentials stay out of the runtime's configuration files.** They are held by the agent and attached to every request.
- **Credentials are not stored in the module's resources.** A RegistryNode, a RegistryStorage, and the recorded effective upstream name a key in one Secret instead of carrying the credential itself. These are cluster-scoped resources, and the permission to read them is granted to every node, so a credential inside any of them would be readable through the API by every kubelet in the cluster. Each component's access is narrowed to that one Secret by name, and the credential it resolved is kept together with its own copy of the routing.
- **Pulling images works when the API server is unavailable.** The agent keeps a copy of its routing on disk and falls back to it, because the images it serves include the ones needed to repair a broken control plane. A node that could not reach the API server uses the routing it was installed with.

An unconfigured registry is proxied untouched, along with whatever credentials the request already carried — so an ordinary `imagePullSecret` for a third-party registry keeps working, with nothing needing to be declared for it.

#### The in-cluster cache

With [`storage.cache`](configuration.html#parameters-storage-cache) enabled, a registry runs on each control-plane node. It stores blobs (the files an image is made of) in the cache directory: `/var/lib/deckhouse/registry` when the master NodeGroup has `systemType: DeckhouseEngine`, `/opt/deckhouse/registry` otherwise. One control-plane node holds the lease and fills from the upstream; the others replicate data from the leading replica (the one holding the lease) ahead of time, so losing the leader does not mean filling from scratch. For details on how the leading replica is chosen, see [Leader election](#leader-election).

Agents reach a replica by the node's address, not by the service name `registry.d8-system.svc:5001`.
`registry.d8-system.svc:5001` is what every image reference in the cluster is built from, and what a request is matched against. But the agent runs in the host's network namespace, where the cluster DNS name does not resolve.

A replica serves on port `4281/TCP` of its control-plane node: the agents of every node connect to it, and so do the other replicas when they replicate. The publication endpoint behind the Ingress or the Gateway API route is port `4283/TCP` of the same nodes, reached from the nodes running the ingress controller or the Gateway proxies of the `alb` module. Both are in the 4200-4299 range and are listed in ["Network interaction of the platform components"](/products/kubernetes-platform/documentation/v1/reference/network_interaction.html). The `5001` in the service name is not the cache's port: on every node, `127.0.0.1:5001` is the agent.

That address (which agents use to reach a replica) takes effect in two steps, and the order matters. Nodes are given it as soon as
the module starts managing the pull path, through the same bashible rollout that installs the
agent. The image references of the platform's own components move only after every node's agent
has applied the configuration it was given: no node resolves this address except through the agent,
so re-rendering the cluster onto it any earlier would point every workload at something that
cannot be pulled yet. Until then, references keep naming the registry the cluster pulled from before.
Whether this step has happened is visible from the presence of the ConfigMap
`registry-image-address` in `d8-system`.

When the module is set to `Unmanaged`, references move off this address to `primary.upstream` as the
`RegistryConfig` object records it: the object keeps the configuration the module was managing with
until the module's components are removed. They move only once the module's check has accepted that
upstream (`UpstreamValid` is `True` in the object's status for its current configuration) and every
node's agent has applied the configuration for it. Afterwards the cluster pulls from that upstream,
which `d8-system/deckhouse-registry` names. The module never sends the cluster to another upstream,
not even to the last one that passed the check, which the nodes stay on while a changed
`primary.upstream` fails it: that may be the very registry the cluster is being moved away from.

Until then, the module keeps serving the in-cluster address, so images are pulled as before, and the
`D8RegistryDrainWaitsForUpstream` alert fires after ten minutes. Its `reason` label, the same as on
the `d8_registry_drain_waiting_upstream` metric, tells what the module is waiting for:

- `not_probed` or `probe_failed`: the check has not accepted `primary.upstream` yet. The module keeps
  checking it every minute, and the cluster moves on by itself once it passes, for example when the
  registry is reachable again or the license is fixed. The result of the check is in the
  `UpstreamValid` condition:

  ```bash
  d8 k get registryconfig registry -o jsonpath='{.status.conditions[?(@.type=="UpstreamValid")]}' | jq
  ```

- `not_converged`: not every node pulls from that upstream yet. A node has no `RegistryNode` for the
  current configuration, its agent has not applied the latest layout, or the layout still names
  another upstream. While the agents run, this clears within minutes. A node that went down, or whose
  agent stopped, before applying the latest layout keeps the wait until it is back or its `Node`
  object is deleted. The
  `Reconciled` column of `d8 k get registrynode` does not show this: an agent that stopped keeps the
  last value it reported. The module logs the first few nodes it waits for:

  ```bash
  d8 k -n d8-system logs deploy/deckhouse -c deckhouse | grep "the drain keeps the in-cluster registry"
  ```

  The `RegistryNode` objects that lag behind can be listed as well; a node with none is not listed:

  ```bash
  CONFIG_UID=$(d8 k get registryconfig registry -o jsonpath='{.metadata.uid}')
  d8 k get registrynode -o json | jq -r --arg uid "$CONFIG_UID" '.items[]
    | select(.spec.configUID != $uid or .status.reconciled != true
             or .status.observedGeneration != .metadata.generation) | .metadata.name'
  ```

- `no_upstream`: the cluster is air-gapped, is being made air-gapped, or was installed with no
  upstream, so there is no registry to go to.
- `address_not_published`: `Unmanaged` was asked for before the in-cluster address was published, and
  `d8-system/deckhouse-registry` still names `registry.d8-system.svc:5001`. Image references still
  resolve through that secret, so the module does not repoint it, and the address is not published
  while the module is leaving: this does not clear by itself. Set the module to `Managed`, wait until
  the ConfigMap `registry-image-address` appears in `d8-system`, then set `Unmanaged` again.

`primary.upstream` cannot be changed while the module is `Unmanaged`. To move the cluster to another
registry, or to give an air-gapped cluster one, set the module to `Managed` again with a working
`primary.upstream`, wait until the check accepts it and the ConfigMap `registry-image-address`
exists, and only then set `Unmanaged` again. The `D8RegistryDrainStuck` alert fires half an hour into
the withdrawal, whatever holds it.

The Deckhouse controller pulls through the same agent — at `127.0.0.1:5001` — its own release
channel and the module sources it owns. A different address, but the same agent: the
controller is a process and has to dial a connection, whereas an image reference is resolved by
the container runtime, which a drop-in redirects to the agent, so it can
name a service the runtime itself never connects to. This is exactly what makes changing the registry a single
change: the configuration is edited in one place, the agents are reconfigured, and both what the nodes pull
and what the controller fetches follow — with no registry address for the
controller written down anywhere, and so none that could be left pointing at the old one.

A pod can use the in-cluster address too, `registry.d8-system.svc:5001`, as the platform describes it in
`global.modulesImages.registry`: the Service `d8-system/registry` leads it to the replica the nodes read
from, and the platform gives that address the store's certificate authority and an account of its own,
`registry-pods`, that can only pull the platform's image set, not the module sources the store keeps beside
it. The account is in the pull secrets of the modules' namespaces and in the platform's module sources,
ModuleSource `deckhouse` and PackageRepository `deckhouse-modules`, which record the same address: the
`viewer` role sees the address, while `spec.registry.dockerCfg` is masked without the `*/sensitive`
subresources. The account is also in `d8-system/registry-incluster-access`. Two modules copy it into
namespaces that are not the platform's:

- `cert-manager` into the secret `acme-solver-deckhouse-regestry` of every namespace with an ACME
  challenge;
- `istio` into `d8-istio-sidecar-registry` of every namespace with sidecar injection or a waypoint.

Whoever can read secrets there can pull the platform's image set. In `Unmanaged` the same copies carry
the upstream's own credentials. A module that fetches its own artifacts from a pod, such as
`operator-trivy`, works with or without the cache, and nothing changes in the sources when the upstream
does. Without the cache the Service leads to `registry-storage-proxy`: pods in the pod network on the master
nodes that fetch from the upstream the nodes use — the last one that passed its check — and keep nothing
beyond a few minutes. The nodes never go there; they pull through the agent. When the account and
certificate authority first appear in `global.modulesImages.registry`, every module converges once, and
Deckhouse restarts.

{% alert level="warning" %}
Use a separate disk for the cache directory and for etcd data. Sharing one
disk degrades etcd while the cache is being filled.
{% endalert %}

##### The expected image set

The cache holds the expected image set: the images of the deployed Deckhouse Platform release and of the previous one (for a rollback), the images of the modules the cluster runs, and the catalog of modules the module sources offer. Updates the cluster lists as pending — of Deckhouse Platform and of modules — are copied too, ahead of time: the replicas receive an update before it is deployed, in an air-gapped cluster as soon as `d8 mirror push` has put it into the store. An update the source does not hold yet does not hold the cache back; it is copied when it is deployed at the latest. The replicas copy only while one of them is short of the set or a pending update has appeared; after that, nothing is copied until the set changes again.

##### Replication

The followers copy from the leader's read port, the one the nodes pull through. A follower writes only into its own store, through its own write port, and no replica uses another replica's write port, so between control-plane nodes replication needs only the read port. The leader's write port still has to be reachable from the nodes that run the ingress controller or the Gateway proxies: the publication endpoint forwards `d8 mirror push` to it (see [Air-gapped clusters](#air-gapped-clusters)). What a follower can get from the leader's read port depends on whether an upstream is set:

- With an upstream, the leader's read port is a pull-through cache for the upstream's images: an image the leader does not hold yet, it fetches from the upstream to answer the follower, and keeps. A follower therefore does not wait for the leader to finish filling. An image that a replication pass still leaves missing (`pending_on_the_leader` in the syncer's `the replication finished` log line) is one the leader has not got yet: for example, a module from another module source, which the leader fills from that source's own registry rather than through the upstream, or an image the upstream could not serve at that moment. A later pass picks it up.
- Without an upstream, the leader serves only what it holds. An image missing on the leader is missing at the source: `d8 mirror push` has not brought it yet.

Only the copy ahead of pending updates is rate-limited: it reads from its source at no more than 16 MiB/s, so that it does not take a control-plane node's CPU away from etcd and the API server. The leader's fill of the expected set and the followers' replication of it are not limited: until a store holds the set, nodes pull through the upstream, and a follower without the set is a replica the cluster cannot fall back on (in an air-gapped cluster, there is nothing else to fall back on). The followers replicate independently of each other, so all of them read from the leader at the same time, each copying several layers at once, on top of the nodes' own pulls. None of this is configurable in the ModuleConfig.

##### Leader election

The leader fills the store and is the source the other replicas copy from, so the lease is not handed out by a plain election:

- When some replica holds the whole expected image set, a leader that cannot complete the set by itself steps aside for that replica. A leader cannot complete the set by itself when there is no upstream, when its last pass failed, when its store refuses writes, or when it has stopped renewing the lease.
- A leader that is still completing the set from the upstream keeps the lease even if a follower finishes first: the follower copies from the leader, and moving the lease would gain nothing.
- While no replica holds the whole set, as in a new cluster, the lease does not move: every move would start the fill over on another replica. If there is no leader at all, the lease goes to the replica that holds the most verified images; ties are broken by node name. A replica whose registry does not answer or whose disk refuses writes is passed over, and so is one whose store is out of room while another replica has room. A failed pass alone does not pass a replica over: what it holds is still counted from its store.

So an incomplete replica can be the leader, either while no replica is full or while it is filling from the upstream. The fields that show this are described in the [FAQ](faq.html#how-do-i-check-the-state-of-the-in-cluster-cache).

The rule that a full replica takes over matters most in an air-gapped cluster. There the leader gets images only from `d8 mirror push`, which always lands on the leader, and the followers copy only what the leader holds. An incomplete leader beside a full follower (for example, a leader whose store was lost) could not complete the set, the followers would replicate its gaps, and the images on the full replica would reach nobody.

A replica whose node has been reported unreachable for a minute (about two minutes after the node stops responding) is not counted in the election, so the replicas that are left do not wait for a leader whose node is gone. A replica whose registry stops answering or whose disk stops accepting writes reports an error and hands the lease over to a replica that holds the full expected image set, if there is one; otherwise it keeps the lease and only reports the error.

After the leader's node fails, a new leader takes over in about a minute in an air-gapped cluster and in two to three minutes in a cluster with an upstream. While no replica holds the full expected image set yet, it can take up to about three and a half minutes, and two minutes more if the replica holding the most images does not take the lease. Nodes pull from the leader only, so until the new leader takes over and the nodes' configuration follows it, they pull from the upstream if one is configured; in an air-gapped cluster, pulls of images that are not already on the node wait for the new leader. The other replicas keep their data, so a new leader that holds the full expected image set fills nothing again.

While no replica holds the full expected image set, the replica that takes the lease may hold fewer images than another one, or none: the replica holding the most images is passed over if its node is unreachable or if it does not take the lease within two minutes. The new leader then fills what it lacks again, from the upstream, or, in an air-gapped cluster, from what is pushed again with `d8 mirror push`. It keeps the lease until some replica holds the full expected image set, even after the replica holding more images comes back.

A leader whose store has lost the expected image set, for example after the cache directory on its node was wiped, gives up the lease while another replica holds the whole set: it checks the deployed release and a sample of the set on its own disk about once a minute, and at startup. It reports `full: false` and `verifiedDigests: 0`, the replica that holds the set becomes the leader, and the former leader copies the set from it like any other replica. If no other replica holds the whole set, the leader keeps the lease, since it is still the one that fills the set, but reports `full: false` and `verifiedDigests: 0` all the same: `safeToDropUpstream` becomes `false`, and the leader fills the set again from the upstream (in an air-gapped cluster, counts its store again).

A replica whose store holds at most half as many manifests as its `verifiedDigests` (by `totalDigests`) stops reporting the set within about a minute and a half of the loss: the leader as described above, and a replica that does not hold the lease by reporting `full: false` and reading its store again. A smaller loss on a replica that does not hold the lease is reported no later than at its next periodic check of its store, every six hours by default. After the leader's syncer restarts, `safeToDropUpstream` stays `false` until the running syncer has read its store, normally at its first pass, within about two minutes, so a report left by the previous process cannot drop the upstream.

##### What protects the ports on control-plane nodes

The cache runs in the host network, so its ports are open on the address of every control-plane node, to anything that can reach that address: other nodes, pods, and hosts outside the cluster if the network lets them through. The module ships no host firewall policy for these ports (for example, Cilium host policies). Restricting who can reach a control-plane node at the network level is left to the cluster's own firewall. Each port protects itself as follows:

| Port | Purpose | Protection |
|---|---|---|
| `4281/TCP` | Reading: the agents of all nodes pull through it, the other replicas replicate from it, and pods reach the leader through the Service `d8-system/registry`. | TLS with the module's own certificate authority. Every request needs a token from the module's token service. The read credentials, which every node uses to get one, are on every node, so whoever has taken them from any node and can reach this port can pull everything the cache holds. Pods use a separate account, `registry-pods`, which is in the `deckhouse-registry` pull secret of every module's namespace and can pull the platform's image set but not the module sources the cache keeps beside it. The port does not accept writes, whatever the credentials: a push or a delete is refused, in an air-gapped cluster as well, where the port serves the store itself rather than a cache in front of an upstream. The store accepts writes only on `4283/TCP`, which requires a client certificate. |
| `4283/TCP` | Writing: `d8 mirror push` through the publication endpoint, and the replica's own filling, replication and garbage collection. | Mutual TLS. The connection is refused during the TLS handshake unless the client presents a certificate issued by the module's certificate authority to the publication endpoint (the ingress controller and the Gateway proxy present the same one) or to the cache's own pod. After that, the write credentials are checked. [`whitelistSourceRanges`](configuration.html#parameters-whitelistsourceranges) is applied by the Ingress and the HTTPRoute only: the port does not filter by source address. A connection made directly to the port, or to the `registry-push` Service inside the cluster, without such a certificate fails at TLS. |
| `4285/TCP` | Metrics and the image index. | The syncer checks the bearer token against the `prometheus-metrics` or `images` subresource of the `registry-storage` StatefulSet in `d8-system`, depending on the request path. It proxies only the registry's `/metrics`. The rest of the registry's debug listener, including pprof, stays on the loopback. |

The ingress controller presents its certificate for any Ingress that names the `d8-system/registry-storage-ingress-client` secret, not only for the module's own. An ingress-nginx controller that lets an Ingress use a secret of another namespace (the `allow-cross-namespace-resources` option, enabled by default in controller versions before 1.12, 1.10 among them) therefore lets anyone who can create an Ingress and a Service in any namespace reach `4283/TCP` through them, outside `whitelistSourceRanges`. The write credentials are still checked on that path. To close it, turn `allow-cross-namespace-resources` off in the controller's configuration: the module's own Ingress is in `d8-system`, beside the secret, and keeps working. The `alb` module gives a route the secret of another namespace only under a ReferenceGrant, so through Gateway API this path is closed by default.

A replica whose pod was created before `4281/TCP` started refusing writes still accepts a push on that port in an air-gapped cluster, until the pod is replaced. The `registry-storage` StatefulSet is updated with `OnDelete`: the module replaces the pods one at a time, each only while something else can serve the nodes in its place: another replica, the upstream, or, for the only replica of an air-gapped cache, its new images already held on its master node (see [How is the cache updated?](faq.html#how-is-the-cache-updated)). While a replacement waits, the module records an `UpdateBlocked` event on the `d8-system/registry-storage` StatefulSet.

Do not delete the pod to hurry this along. The new pod pulls its images from the store it is itself part of: deleted before they are on its node, the only replica of an air-gapped cache stays in `ImagePullBackOff`, and until it is back no node of the cluster can pull any image.

#### Air-gapped clusters

If no upstream is set in [`primary.upstream`](configuration.html#parameters-primary-upstream), the in-cluster cache is the only source of images, and images get into it only with
[`d8 mirror push`](/products/kubernetes-platform/documentation/v1/cli/d8/).

`d8 mirror push` writes through the publication endpoint: the `registry-push` Ingress in the `d8-system` namespace, at the `registry` domain built from [publicDomainTemplate](/products/kubernetes-platform/documentation/v1/reference/api/global.html#parameters-modules-publicdomaintemplate), or the Gateway API route of the same name (see [Publishing through Gateway API](#publishing-through-gateway-api)).
The endpoint exists whenever the cache is enabled, `publicDomainTemplate` is set and the `cert-manager` module is enabled, including while an upstream is set, so that the images can be pushed before the upstream is removed.
A push always lands on the leader; while there is no leader, it is refused.

This is the one path that can replace an image, so a push needs both credentials with write access — the account in the `registry-storage-push` Secret in `d8-system`, meant for `d8 mirror push` — and the client certificate the ingress controller or the Gateway proxy presents to the storage: a leaked password alone is not enough.
The certificate is also what tells the storage that the client address passed by the endpoint can be trusted. To limit who can reach the endpoint, set [`whitelistSourceRanges`](configuration.html#parameters-whitelistsourceranges).
A push sent straight to a control-plane node, around the endpoint, is refused on either port of the cache. For what protects each port, including on a replica whose pod has not been replaced yet after an update, see [What protects the ports on control-plane nodes](#what-protects-the-ports-on-control-plane-nodes).

If `publicDomainTemplate` is not set or the `cert-manager` module is disabled, an air-gapped cluster has no way to write into the store: `4281/TCP` refuses writes, and `4283/TCP` admits only the publication endpoint and the cache itself. To bring images in, either set `publicDomainTemplate` and enable `cert-manager` (the endpoint appears on the next run of the module), or set [`primary.upstream`](configuration.html#parameters-primary-upstream) to a registry the cluster can reach that holds the images, let the cache fill from it, and remove the upstream again.

##### Publishing through Gateway API

If the cluster has the [`alb`](/modules/alb/) module and a Gateway is known for it (the default Gateway discovered automatically, or the one in [`modules.gatewayAPI.gateway`](/products/kubernetes-platform/documentation/v1/reference/api/global.html#parameters-modules-gatewayapi-gateway)), the endpoint is also published through Gateway API: the `registry-push` ListenerSet and HTTPRoute in `d8-system`, under the same `registry` domain. The route leads to the same leader and presents the same client certificate, and [`whitelistSourceRanges`](configuration.html#parameters-whitelistsourceranges) and the [`https`](configuration.html#parameters-https) mode apply to it as well.

With both the Ingress and the route in place, a push reaches the one the `registry` name resolves to. To publish through the Gateway alone, turn off the Ingress resources of the platform with [`modules.ingress.enabled: false`](/products/kubernetes-platform/documentation/v1/reference/api/global.html#parameters-modules-ingress-enabled); to keep the Ingress alone, turn off Gateway API with [`modules.gatewayAPI.enabled: false`](/products/kubernetes-platform/documentation/v1/reference/api/global.html#parameters-modules-gatewayapi-enabled). Both settings apply to every module that publishes its interfaces. Switch DNS to the Gateway before turning the Ingress off.

In the `CertManager` mode with the `letsencrypt` or `letsencrypt-staging` ClusterIssuer, the route's certificate is issued through the Gateway's own ClusterIssuer, `<issuer>-gateway-<Gateway name>`, into the `registry-httproute-tls` secret. In the `CustomCertificate` mode the route uses the same certificate as the Ingress.

##### Installing from a bundle

An air-gapped cluster can also be installed straight from a bundle made with `d8 mirror pull`. To do so, set
`mode: Managed` in the `registry` ModuleConfig, enable [`storage.cache`](configuration.html#parameters-storage-cache)
with its [`storage.size`](configuration.html#parameters-storage-size), describe the bundle in
[`storage.source`](configuration.html#parameters-storage-source), set no
[`primary.upstream`](configuration.html#parameters-primary-upstream), and pass the bundle to the installer with
`--img-bundle-path`:

```yaml
spec:
  enabled: true
  settings:
    mode: Managed
    storage:
      cache: true
      size: 50Gi
      source:
        bundleRef: d8-mirror-bundle
        expectedDigests: 459
```

A temporary registry on the first control-plane node serves the bundle until the in-cluster cache starts on that node,
and the installer then hands the node over to the cache. For the steps, see
[Installing an air-gapped cluster](examples.html#installing-an-air-gapped-cluster).

Installing from a bundle has the following limitations:

- In a cloud cluster, the `cloud-controller-manager` must be able to initialize the first control-plane node, which
  means the cloud API must be reachable from the cluster. Until the node loses the
  `node.cloudprovider.kubernetes.io/uninitialized` taint, the cache cannot be placed on it. The installer waits for
  that, and if it does not happen, it stops with an error naming the node and keeps the temporary registry, so that
  the node is not left with nothing to pull images from.
- A master NodeGroup with `systemType: DeckhouseEngine` does not support installing from a bundle: such a node runs none of
  the steps that set up the temporary registry. The installer refuses this combination before it creates any
  infrastructure. To install such a cluster without internet access, push the bundle with `d8 mirror push` into a
  registry inside your perimeter, and set `mode: Managed` with
  [`primary.upstream`](configuration.html#parameters-primary-upstream) pointing at that registry.

### Requirements for using the module

Before enabling the `registry` module to manage the pull paths for container images, make sure the cluster meets the following requirements:

- Nodes use containerd or containerd v2, set with the
  [`defaultCRI`](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#clusterconfiguration-defaultcri)
  parameter in ClusterConfiguration.
- The cluster is fully managed by Deckhouse Platform. The module does not work in Managed Kubernetes.
- The in-cluster cache uses disks on the control-plane nodes, in static and cloud clusters alike. In a cloud
  cluster that is the control-plane node's root disk unless another one is mounted at the cache directory
  (`/var/lib/deckhouse/registry` when the master NodeGroup has `systemType: DeckhouseEngine`, `/opt/deckhouse/registry`
  otherwise). That disk must hold [`storage.size`](configuration.html#parameters-storage-size) plus the reserve the
  store keeps free for the node, on top of what the node itself uses. Size `storage.size` for three releases of the
  image set together with the modules and the module catalog; see
  [What happens when the cache's store is full?](faq.html#what-happens-when-the-caches-store-is-full).

## The v1 implementation

The v1 implementation of the module, used in Deckhouse Platform up to and including 1.77, is described below. Deckhouse Platform 1.78 no longer contains it; the description is kept
because clusters are still running on it, and moving to the new configuration is work for the administrator that has to be
done before the cluster is upgraded, not after.

{% alert level="danger" %}
Prepare the cluster BEFORE upgrading to Deckhouse Platform 1.78: the upgrade is blocked while the cluster uses the v1
implementation and the module is running in `Proxy` or `Local` mode, or in `Direct` mode without a configured
`registry` ModuleConfig.
{% endalert %}

Installing Deckhouse Platform 1.78 or later, or upgrading to it, does not create any objects of the v1 implementation. A new
installation with `Proxy` or `Local` in the `deckhouse` ModuleConfig is refused by the installer: configure this module
instead. The v1 implementation's modes are switched only by the code of Deckhouse Platform 1.77 and earlier — so all preparation happens before upgrading to Deckhouse Platform 1.78. Preparation has the following specifics:

- If the cluster uses the v1 implementation of the `registry` module running in `Proxy` mode, it must be switched to `Unmanaged` mode.
- If a cluster with the v1 implementation of the `registry` module is air-gapped (the module runs in `Local` mode), switching straight to `Unmanaged` mode does not work. Air-gapped clusters have a separate procedure, described in
[How do I migrate an air-gapped cluster from Local mode](faq.html#how-do-i-migrate-an-air-gapped-cluster-from-local-mode).
- If the cluster uses the v1 implementation of the `registry` module running in `Direct` mode, no mode switch is needed — only this module's configuration, written
before the upgrade. Its objects are kept deliberately — Deckhouse Platform 1.77 marks them to survive
the removal of the v1 implementation — and they keep serving the in-cluster address nodes pull through, until this module's agent has taken that address over. The procedure is described in
[migrating from Direct mode](faq.html#how-do-i-migrate-from-direct-mode).

In the v1 implementation of the module, working with the registry is configured not through the module's own settings, but through the [`deckhouse` ModuleConfig](/modules/deckhouse/configuration.html#parameters-registry), and it works as a state machine with four modes:

- `Direct` — direct access to an external registry through the fixed address
  `registry.d8-system.svc:5001/system/deckhouse`. The fixed address is what keeps Deckhouse
  images from being re-downloaded, and components from restarting, when registry
  parameters change.
- `Proxy` — an internal caching proxy registry on the control-plane nodes, reachable at that same
  fixed address; it reduces the number of requests to the external registry.
- `Local` — a full local copy of the registry inside the cluster, for air-gapped environments.
- `Unmanaged` — no in-cluster registry; the cluster reaches the external one directly. Comes in
  a configurable form, managed through the `deckhouse` ModuleConfig, and a deprecated
  non-configurable form, set at
  [installation](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#initconfiguration-deckhouse-imagesrepo).

Of the four v1 modes listed above, two survive an upgrade to Deckhouse Platform 1.78, for different reasons. `Unmanaged` is the
mode whose objects served nothing to begin with, so removing them takes nothing away, and the
handover happens on its own. `Direct` survives because the address its nodes pull images
through is also served by the `registry` module: Deckhouse Platform 1.77 marks the objects behind that address
so that they outlive the removal of the v1 implementation, and they keep serving it until the
agent takes it over — meaning such a cluster needs this module's configuration rather than a mode
switch. Both paths are described in [how does the migration to the `registry` module work](faq.html#how-does-the-migration-to-the-registry-module-work). The two
implementations never manage a cluster at the same time: whichever one is active decides what gets
created at all, so there is no state where both configure the same node.

`Proxy` and `Local` modes leave nodes in a state that Deckhouse Platform 1.78 and later cannot correctly account for or carry over. So the v1 implementation running in these modes is switched to `Unmanaged` first. That switch is only possible on Deckhouse Platform 1.77 or earlier — that is, before upgrading to Deckhouse Platform 1.78, which no longer contains the v1 implementation.

### Mode switching restrictions

The restrictions on switching modes in the v1 implementation are as follows:

- Changing registry parameters and switching modes is only available after the bootstrap phase
  is fully complete.
- For the first switch, migrate the user's registry configurations first — the procedure is described in the
  [FAQ](faq.html).
- Switching to the non-configurable `Unmanaged` mode is only available from `Unmanaged`.

### Direct mode architecture

In `Direct` mode, requests to the registry are processed without intermediate caching. CRI requests
are redirected based on the containerd configuration. Components that access the registry
directly — `operator-trivy`, `image-availability-exporter`, `deckhouse-controller`, and others
— go through the in-cluster proxy on the control-plane nodes.

<!--- Source: mermaid code from docs/internal/DIRECT.md --->
![direct](images/direct-en.png)

### Proxy mode architecture

{% alert level="warning" %}
It is recommended to use separate disks for storing registry data
(`/opt/deckhouse/registry`) and etcd data. Using a single disk may lead to etcd performance
degradation while the registry is operating.
{% endalert %}

The caching proxy registry runs as static pods on the control-plane nodes and stores cached
data in `/opt/deckhouse/registry`. A load balancer sits in front of it on each node, and the containerd
configuration points at that load balancer. Components that access the registry
directly go through the caching proxy registry.

<!--- Source: mermaid code from docs/internal/PROXY.md --->
![proxy](images/proxy-en.png)

### Local mode architecture

{% alert level="warning" %}
It is recommended to use separate disks for storing registry data
(`/opt/deckhouse/registry`) and etcd data. Using a single disk may lead to etcd performance
degradation while the registry is operating.
{% endalert %}

`Local` mode keeps a full copy of the registry inside the cluster, synchronized between replicas
on the control-plane nodes and populated with the
[`d8`](/products/kubernetes-platform/documentation/v1/cli/d8/) tool using
`d8 mirror push`/`d8 mirror pull`. Otherwise it works the same way as the caching proxy.

<!--- Source: mermaid code from docs/internal/LOCAL.md --->
![local](images/local-en.png)
