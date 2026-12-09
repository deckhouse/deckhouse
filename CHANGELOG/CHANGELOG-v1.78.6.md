# Changelog v1.78.6

## Know before update


 - Fencing agent pods restart. Engine pods gain a root init container to prepare runtime paths, with MKNOD only in armed groups. Mutable nodes wait for Bashible to prepare softdog.

## Fixes


 - **[control-plane-manager]** Update google.golang.org/grpc to v1.85.0 in Kubernetes 1.33-1.37 to prevent a kubelet-to-containerd gRPC deadlock under heavy concurrent API load.
    Control plane components (kube-apiserver, kube-controller-manager, kube-scheduler), kube-proxy, and kubelet will be restarted.
 - **[node-manager]** Use softdog for fencing, recover unowned timers, and prepare the watchdog and socket on Deckhouse Engine.
    Fencing agent pods restart. Engine pods gain a root init container to prepare runtime paths, with MKNOD only in armed groups. Mutable nodes wait for Bashible to prepare softdog.
 - **[registry]** Before taking over from the v1 implementation, the module checks that the registry in `primary.upstream` serves the Deckhouse image, and the switch to `mode Managed` waits for that registry to pass the controller's check, so a missing or wrong `path` no longer leaves the nodes unable to pull images.
    A cluster migrating from the v1 implementation whose `primary.upstream` does not serve the running Deckhouse image stays on the v1 implementation until the configuration is fixed; the `D8RegistryMigrationPending` alert gives the reason. When `path` is left out and the v1 configuration names the same host, the module fills it in once. A `registry` ModuleConfig with `mode Managed`, an upstream and no `path` is refused when written.
 - **[registry]** The registry agent now answers the token challenge of an upstream configured without credentials itself, so a cluster in `Managed` mode works with the public CE registry or a mirror open to anonymous pulls, including one behind a private CA.
 - **[registrypackages]** Update google.golang.org/grpc to v1.85.0 in containerd 1.7.36 and 2.2.10 to prevent a CRI gRPC deadlock under heavy concurrent load.
    containerd will be restarted on all nodes.

## Chore


 - **[deckhouse]** The annotation that skips the update windows for an Application is `packages.deckhouse.io/apply-now`; `application.deckhouse.io/apply-now` is no longer read.
