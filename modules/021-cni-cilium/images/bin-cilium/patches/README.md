# Patches

## 000-go-mod.patch

Bumps a set of Go module dependencies in `go.mod`/`go.sum` above the versions
shipped by upstream Cilium v1.17.17 to remediate known CVEs, e.g.:

- `github.com/go-jose/go-jose/v4` -> `v4.1.6` (CVE-2026-116585, CVE-2026-116586, CVE-2026-116587)
- `github.com/envoyproxy/go-control-plane/envoy` -> `v1.37.0`
- `go.mongodb.org/mongo-driver` -> `v1.17.7`
- `github.com/cilium/ebpf` -> `v0.22.0` (CVE-2026-10722)
- `golang.org/x/net` -> `v0.62.0` (CVE-2026-78669, CVE-2026-78663, CVE-2026-97032,
  CVE-2026-78659, CVE-2026-78660, CVE-2026-78661, CVE-2026-97045); pulls `golang.org/x/crypto` `v0.58.0`,
  `golang.org/x/text` `v0.43.0`, `golang.org/x/sys` `v0.49.0` and other `golang.org/x/*`
- `github.com/klauspost/compress` -> `v1.18.7` (CVE-2026-63209)

Regenerate by cloning `cilium v1.17.17`, applying this patch, bumping the
required module(s), then running `go mod tidy && go mod vendor && go mod verify`
(with `GOTOOLCHAIN=go1.25.11`) and diffing `go.mod`/`go.sum`.

## 001-request-ip.patch

Add the oportunity to request specific IP-address using annotation:

    cni.cilium.io/ipAddress: 10.10.10.10

or, with higher priority, a pre-provisioned `IPAddress` custom resource from module sdn via:

    network.deckhouse.io/networks-spec: '[{"type":"Main","ipAddress":"10.10.10.10"}]'

Upstream <https://github.com/cilium/cilium/pull/24098>
Possible feature for refactoring <https://docs.cilium.io/en/v1.14/network/concepts/ipam/multi-pool/>

## 002-stable-mac.patch

Use predefined MAC-addresses for virtualization workloads

Upstream <https://github.com/cilium/cilium/pull/24100>

It needs to be changed to <https://docs.cilium.io/en/latest/network/pod-mac-address/#pod-mac-address>

## 003-mtu.patch

Set correct MTU value for veth interfaces

Upstream issue <https://github.com/cilium/cilium/issues/23711>

## 005-ebpf-dhcp-server.patch

Added DHCP server for pods (ebpf implementation).

The interface MTU (option 26) is taken from the `DHCP_INTERFACE_MTU` define, which
the agent fills with `RouteMTU` — the same value the CNI plugin sets on both ends of
the pod veth pair (see `003-mtu.patch`). Only the `veth` datapath mode is covered:
the `netkit` branch of the CNI plugin still creates devices with `DeviceMTU`.

A packet is handled as a DHCP request only if its IPv4 header has no options and the
DHCP Message Type option (53) with length 1 is found among the first `DHCP_MAX_OPTS`
(16) options; each `PAD` counts as an option. Other packets pass on as normal traffic.
The server answers DISCOVER and REQUEST and drops the other message types.

## 006-add-pod-prioroty-management.patch

Added a `network.deckhouse.io/pod-common-ip-priority` label allows you to share a single IP between  several Pods and to switch the actual owner.

## 007-fix-restoring-cep-for-dead-local-endpoint.patch

Fixed bug when agent uses CiliumEndpoint cache for dead local endpoints.

## 008-hide-error-of-incompatibility-of-egw-with-ces.patch

In the PR <https://github.com/cilium/cilium/pull/27984>, an error has been introduced if `CES` and `EGW` are enabled together, as some of the features are not functioning correctly.

While we were previously satisfied with the older behavior, the agent is now unable to start due to this error.

Please remove this change after `CES` becomes Stable. <https://github.com/cilium/cilium/issues/31904#issuecomment-2647858564>

## 009-wireguard-port.patch

Changing the hardcoded wireguard port from `51871` to `4287` (a port within our range).

## 011-bpf-lb-use-random-lb-algo-for-hostport-serives-fixed.patch

For HostPort pseudo-serivces always use random LB algo. When bpf-lb-algorithm-annotation feature activated - use default LB algo if it incorrectly choosed in service map.

## 012-add-least-conn-lb-algorithm.patch

Added an implementation of the Least Connections load balancing algorithm.

## 013-ignore-egress-gateway-inactual-warning.patch

Ignore error when using IPv4 address for egress gateway other than assigned

## 014-kernel-verifier-stat.patch

Added kernel verifer statistics in logs and prometeus metric as max bpf program complexity

## 015-cleanup-conntrack-endpoints.patch

Add new conntrack cleanup logic for vm pods.

## 016-add-import-export-conntrack-http-endpoints.patch

Add import/export conntrack http endpoints. See usage example here modules/021-cni-cilium/docs/internal/DVP_INTEGRATION.md.

## 017-bpf-lb-generate-icmp-reply.patch

An ICMP echo reply feature has been added to reply on LoadBalancer's service IP

## 018-fix-svacer.patch

Fixes for defects reported by the Svacer static analyzer:

- `pkg/policy/api/icmp.go`: DEREF_OF_NULL on an ICMP rule without `type`.
- `pkg/fqdn/name_manager_gc.go`, `pkg/node/manager/manager.go`, `pkg/option/config.go`:
  HANDLE_LEAK, checkpoint/config files opened with `os.Open` were never closed. The last two
  are backports of upstream `14c7d7d469` and `673768ac8b` (v1.19.0); upstream removed the
  first function altogether (`540f9c378c`).
- `pkg/netns/netns_linux.go`: HANDLE_LEAK, the new netns handle leaked when restoring the
  original namespace failed. Not fixed upstream.
- `pkg/node/manager/manager.go`: NO_UNLOCK, the checkpoint trigger returned on shutdown
  while holding `m.mutex.RLock()`. Not fixed upstream.

Svacer findings in third-party code are fixed by the patches in `vendor/` (see `vendor/README.md`).

## 019-ipcache-no-deadlock-on-label-injection.patch

Backport for Cilium 1.17.x fixing an agent-wide deadlock in ipcache label injection:
`doInjectLabels()` holds `ipc.mutex` while `UpdatePolicyMaps()` waits for all endpoints,
yet endpoint regeneration acquires the same mutex (`GetDNSRules` → `LookupByIdentity`),
so under identity churn regeneration stops node-wide, CNI requests pile up, the
`endpoint-create` limiter returns `429 putEndpointIdTooManyRequests` and liveness stays
green. The patch moves the delete-path `UpdatePolicyMaps()` call out of the critical
section, as the add path above it already does, and bounds the previously unbounded wait
with `ctx` and a 3-minute timeout.

**Remove this patch when upgrading to Cilium 1.18 or newer**, where upstream fixed the
same deadlock (`cilium#39970`, commit `47ace2de6`) by removing
`IPCache.UpdatePolicyMaps()` altogether, so the patch is both unnecessary and will fail
to apply.

## 020-policy-nil-safe-selector-policy-detach.patch

Fixes an agent crash (`SIGSEGV` in `selectorPolicy.detach`) that shows up once endpoint
regeneration runs at full speed under heavy identity churn. `policyCache.delete()`
dereferences `cip.getPolicy()` unconditionally, but a cache entry created by
`lookupOrCreate()` has a nil policy until `updateSelectorPolicy()` finishes resolving it,
and that resolution does not hold the cache lock — so an endpoint whose identity changes
mid-regeneration can have its old identity removed while its policy is still being
resolved. The patch adds the nil check, matching `pkg/policy/distillery.go` in 1.18.

**Remove this patch when upgrading to Cilium 1.18 or newer**, where the same nil check is
already present (it was never backported to 1.17.x, up to and including v1.17.18).

## 021-ebpf-api-compat.patch

Two fixes Cilium v1.17.17 needs to work with `github.com/cilium/ebpf` v0.22.0,
which `000-go-mod.patch` bumps from v0.17.1 to fix CVE-2026-10722 (fixed only in
ebpf >= v0.22.0).

1. Compile fix (`pkg/bpf/collection.go`): ebpf v0.21.0 removed
   `(*ebpf.VariableSpec).MapName()` in favour of the exported
   `VariableSpec.SectionName` (same value). `applyConstants()` called it to assert
   config variables live in `.rodata.config`; both calls are replaced.

2. Runtime fix (`pkg/datapath/linux/probes/probes.go`), backported from upstream
   `36f2b4a12`: with `net.core.bpf_jit_harden=2` the kernel blinds constants even
   for privileged loaders and then hides xlated instructions from
   `BPF_OBJ_GET_INFO_BY_FD`, unless the caller may read kernel pointers
   (`kallsyms_show_value()`: `kptr_restrict=0` *and* `perf_event_paranoid<=1`, or
   `CAP_SYSLOG` — the agent has neither). ebpf v0.20.0 turned that previously
   silent empty response into `ebpf.ErrRestrictedKernel`, so `HaveDeadCodeElim()`
   started failing and `CheckRequirements()` aborted agent startup with
   `requirements failed: Require support for dead code elimination (Linux 5.1 or
   newer)`. The probe now tolerates the error, as it effectively did before the
   bump. Deckhouse sets `bpf_jit_harden=2` in the CSE edition
   (`candi/bashible/common-steps/all/041_configure_sysctl_tuner.sh.tpl`) and some
   hardened distros set it themselves, hence only part of the clusters broke
   (seen with `kptr_restrict` both 2 and 0). Upstream's two other call sites
   (`HaveBPFJIT`, `verifyUnusedMaps`) do not exist in v1.17.17, and nothing else
   there reads xlated/JIT/BTF info from `ProgramInfo`.

Upstream chain: ebpf adds `ErrRestrictedKernel`
(<https://github.com/cilium/ebpf/pull/1858>, v0.20.0) -> ebpf queries xlated
instructions separately so the rest of the info survives
(<https://github.com/cilium/ebpf/commit/5ac1d5a9f065adef5726b3969da8ef3a1626c603>,
v0.21.0) -> Cilium reverts its own bump over these probe failures on GKE COS
(<https://github.com/cilium/cilium/pull/42327>) -> Cilium forward-fixes the probes
and re-lands the bump (<https://github.com/cilium/cilium/pull/42361>,
<https://github.com/cilium/cilium/commit/36f2b4a127f07985a79b984cd603de3cbd9c1d0f>).

**Remove this patch when upgrading to a Cilium version that already targets
ebpf >= v0.21.0**, where `applyConstants()` no longer uses the removed method
and the probes already tolerate `ErrRestrictedKernel`.

## 022-dsr-strip-ipv4-option.patch

Adds the `bpf-lb-dsr-strip-ipv4-option` agent flag (off by default). With DSR dispatched
via the IPv4 option, the backend node removes the option in `nodeport_dsr_ingress_ipv4()`
after the service address is stored in CT/SNAT, so the pod receives a SYN without IP options.

Otherwise every SYN through DSR makes the pod kernel keep the SYN's IP options in the request
socket (`tcp_v4_save_options()`), which is the object of the CVE-2026-98432 use-after-free,
and the `ipv4-options-guard` filter in the pod netns would drop service traffic. The flag is
set by `templates/configmap.yaml` with `bpfLBMode` `DSR` or `Hybrid` (not in VXLAN mode) unless
`ipv4OptionsGuard.mode` is `Disabled`.

Only the TC datapath is covered. The module never sets `bpf-lb-acceleration`, so `bpf_xdp` is
not built. If XDP acceleration is ever enabled, rework the patch first: the XDP
`ctx_adjust_hroom()` cannot shrink the packet (`build_bug_on(len_diff <= 0)`), and with XDP the
TC program skips the nodeport path, so the option would silently reach the pod.

Not upstream; keep until the fixed kernel is the minimum supported one.

## 023-clustermesh-peer-nodes-without-tunnel.patch

With the host firewall on, upstream gives every remote node address a tunnel
IP in the ipcache (`nodeAddressHasTunnelIP`), and ClusterMesh makes the peer's
nodes remote nodes too. A peer node that reaches one of our services through a
load balancer outside both clusters -- one that DNATs to a NodePort and keeps
the client address (a hypervisor's MetalLB, a cloud NLB with client IP
preservation) -- then breaks: the NodePort reply path (`bpf/lib/nodeport.h`,
after the reverse DNAT) finds the client in the ipcache with a tunnel endpoint
and sends the SYN-ACK through VXLAN straight to the peer node, from
nodeIP:nodePort instead of the VIP, and the peer resets it. Pods are hit the
same way, since their traffic to the VIP is masqueraded to the node address.

The patch gives the InternalIP and ExternalIP of nodes from another cluster no
tunnel IP. They stay remote-node in the ipcache, so:

- replies to them leave by the native route, back through the load balancer;
- pod-to-peer-node traffic is masqueraded to the node address
  (`__snat_v4_needs_masquerade`, overlay branch) -- this is what kvstoremesh,
  a pod, uses to reach the peer's etcd on its host port.

The cost: the tunnel exists upstream so that a remote node's host firewall sees
the identity of the pod (cilium/cilium d20d90564c). The peer's host firewall
now sees our pods reaching its nodes as our remote-node identity, so its host
policies cannot tell our pods apart on the node addresses.

Keep when porting:

- not `SkipTunnel`: that flag also skips the masquerade, and pod traffic to the
  peer's nodes would leave with a pod address;
- the nodes of this cluster and every CiliumInternalIP keep the tunnel IP; node
  encryption and `join-cluster` keep the upstream behavior;
- upsert and removal (`NodeUpdated`, `removeNodeFromIPCache`) must compute the
  tunnel IP the same way, or the ipcache entry is not removed.

Upstream has no fix (2026-11): the same reply tunneled past an external load
balancer is reported for one cluster in cilium/cilium#39773 (open). The one
attempt to set `SkipTunnel` in OSS (cilium/cilium#36978, plumbing 9715b5ce22)
was reverted (3864540c18, 07f37d3a5b; on v1.17 by #38101 after #38099, pod to
remote node traffic left unmasqueraded).

## 024-deckhouse-global-service-annotations.patch

Replaces the upstream ClusterMesh service annotations with two Deckhouse ones.

`network.deckhouse.io/global-service-mode` replaces `service.cilium.io/global`
(`io.cilium/global-service`) and `service.cilium.io/shared`
(`io.cilium/shared-service`):

| Value | Upstream equivalent | Meaning |
|---|---|---|
| `Local`, missing or unknown | `global: "false"` | The service is local |
| `ImportOnly` | `global: "true"`, `shared: "false"` | Takes the peers' backends, does not offer its own |
| `ImportAndExport` | `global: "true"`, `shared: "true"` | Takes the peers' backends and offers its own |

`network.deckhouse.io/global-service-traffic-distribution` replaces
`service.cilium.io/affinity` (`io.cilium/service-affinity`) and is read only
when the mode is `ImportOnly` or `ImportAndExport`:

| Value | Upstream equivalent |
|---|---|
| `Any`, missing or unknown | `none` |
| `PreferLocalCluster` | `local` |
| `PreferRemoteCluster` | `remote` |

The values are compared case-insensitively. An unknown mode keeps the service
local, so a typo does not send traffic to the peers.

`pkg/k8s/service_cache.go`: when a peer's service goes away, upstream sends the
update only to a local service that is shared. An `ImportOnly` service takes the
peer's backends but is not shared, so it kept forwarding to them. The event is
now gated on taking the peers' backends (`IncludeExternal`) instead.

Read in `pkg/k8s/service.go` (agent and clustermesh-apiserver) and in
`pkg/clustermesh/endpointslicesync` (operator); the MCS-API service controller
sets `global-service-mode: ImportAndExport` on the services it derives. The module
enables EndpointSlice synchronization together with ClusterMesh, so a global headless
service that imports the peers' backends resolves to their pods; MCS-API stays off and
is patched only so that it keeps working if enabled. The upstream tests that fed the old annotations are rewritten, and
the unit tests check that the upstream names are ignored.

## 025-identify-cilium-managed-ifaces.patch

Cilium 1.17.17 updates the MTU of every veth and netkit interface in pod
network namespaces. On agent restart, this can reduce an SDN VLAN interface
from 1500 to 1450 while the VM TAP stays at 1500, causing large inbound packets
to be dropped.

Backport Cilium's interface ownership checks from v1.18.11. Mark newly created
Cilium pod interfaces and the cilium-health interface with a `cilium_cni:<ifname>`
alternative name. The MTU updater uses this marker to select which interfaces
and default routes to update. The patch preserves the `RouteMTU` behavior from
`003-mtu.patch`.

Existing pod interfaces receive the marker when their pod sandbox is recreated.
Until then, the updater skips them.


## 026-ip-handover.patch

Prepare a receiving Pod with `network.deckhouse.io/ip-handover-state: Standby`.
Unlike the numeric priority in patch 006, this state does not require another
local Pod to win. The IPv4 address remains assigned to the interface but is
absent from the endpoint map and the CiliumEndpoint projection used by both
CES and ClusterMesh. The endpoint programs block packets from and to this IPv4.

`CiliumEndpoint.status.standbyRequestID` acknowledges local preparation after
the policy and datapath updates. It is not proof that peers applied a withdrawal.

On Pod transitions rebuild the datapath. Publish `activeRequestID` only after
checking the local endpoint map. Each ClusterMesh apiserver writes its own
`network.deckhouse.io/mesh-ack-<pod UID>` annotation after flushing the IP key
to its local store. SDN checks these annotations and the local CES projection
before reporting the transition. A failed flush must not be acknowledged.

## 027-mesh-main-ipv4.patch

The agent marks an explicit Main address in `CiliumEndpoint.status.mainIPv4`.
The ClusterMesh apiserver tags only the matching published IPv4 in the existing
`IPIdentityPair.Metadata` field. The importing agent retains one candidate per
peer behind the shared IP key. Withdrawing one peer cannot delete another's
publication. Removing a local CES owner reveals the pending remote owner.

For effective remote Main addresses the agent reconciles link-scope `/32`
routes via `cilium_host` every five seconds (main table, protocol 99, metric
42761). This also serves host clients in a third cluster without SDN. Policy
routing by SDN takes precedence. Ordinary Pod IPs do not request these routes.

## 028-release-main-ipv4.patch

After initial endpoint sync, each ClusterMesh apiserver checks the shared
`d8-cni-cilium/ip-handover` ConfigMap for withdrawals of deleted Pods.
It acknowledges only a synchronous delete with no current local owner.
The first Main advertisement is checked against the live CEP under the
same lock so a delayed update cannot resurrect the deleted endpoint.
Expired requests and their replies are removed; SDN stores the durable result
on the original IPAddress.

## 029-sync-identity-before-policy.patch

Since [Cilium 1.16](https://github.com/cilium/cilium/commit/2e2c6c5acc),
endpoint policy resolution assumes that the selector cache already knows the
endpoint's identity. A global identity can be reused before the watcher or
another endpoint has finished publishing it. The agent can then cache an
incomplete set of rules for every local endpoint sharing that identity.

Notify the owner synchronously whenever the caller requests it, including on
reuse. `CanSkipUpdate` checks the identity and labels under the selector cache
lock, so an already published identity does not require another selector scan.

**Remove this patch when upgrading to Cilium 1.20.** Upstream
[separated subject and peer selectors](https://github.com/cilium/cilium/pull/42580)
and registers local subjects before computing policy. Verify creation and
restore with shared identities; the [restore fix](https://github.com/cilium/cilium/pull/49091)
is included in 1.20.5 and later.

## vendor/

Patches for vendored dependencies, applied after `go mod vendor`. See `vendor/README.md`.
