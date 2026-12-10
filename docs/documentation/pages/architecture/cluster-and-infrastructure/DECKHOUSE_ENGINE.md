---
title: Deckhouse Engine node architecture
permalink: en/architecture/cluster-and-infrastructure/node-management/deckhouse-engine.html
description: Boot, disk layout, components, and configuration of Deckhouse Engine nodes.
search: Deckhouse Engine, systemType, DeckhouseEngine, NodeConfig, nodelet, immutable node, dm-verity, type-1 hypervisor
---

Deckhouse Engine is a type-1 hypervisor for Deckhouse Platform nodes working directly in the device, without an intermediate general-purpose system (generic OS).

The node root file system is read-only
and is continuously verified. There is no package manager, SSH daemon (`sshd`) or shell on the node.

The node is managed by the `nodelet` agent, which brings the node to the state described in the
[NodeConfig](/modules/node-manager/cr.html#nodeconfig) resource and reports the result in its status.

## Differences between Deckhouse Engine nodes and nodes with general-purpose OS

There are two operating system types on the Deckhouse Platform nodes: a general-purpose operating system (`GenericOS`) and Deckhouse Engine. (`DeckhouseEngine`). The node system type determines how you configure, update, and access the node.

| Feature | General-purpose OS (`GenericOS`) | Deckhouse Engine (`DeckhouseEngine`) |
|---|---|---|
| Node configuration | Sequential execution of [bashible](../../../glossary.html#bashible) steps on the node | The `nodelet` agent applying configuration from the NodeConfig |
| Root file system | Mutable, contains distribution packages | Read-only EROFS image with dm-verity verification |
| Kubernetes components | Packages from registry-packages | Signed system extensions (systemd-sysext) |
| Update | Package updates | Replacement of the root file system image with an optional rollback |
| Access to the node | SSH | Cluster API, console, maintenance portal |
| [NodeGroupConfiguration](/modules/node-manager/cr.html#nodegroupconfiguration) support | Yes | No |

## Boot and chain of trust

The boot process verifies the system image. The disk layout determines which data persists across reboots.

The node boots only via UEFI. The Unified Kernel Image (UKI) combines the kernel, the initramfs, and
the kernel command line in one signed file. The Deckhouse root certificate is built into the kernel,
and it is the only key the kernel trusts.

The same key signs:

- the root hash of the root image: the kernel verifies the signature before mounting the root;
- kernel modules: an unsigned module is not loaded;
- system extensions: an unsigned extension is not merged.

The root image is built in the erofs format and mounted via dm-verity. Every block read
is checked against a hash tree, so a change to the root on disk is detected on read, not
at the next check.

## Disk

The [installer](../../../glossary.html#installer) partitions the system disk. The partition sizes depend on whether the node boots from the ISO or a prebuilt qcow2 disk:

| Partition | ISO installation | qcow2 disk | Purpose |
|---|---|---|---|
| `BOOT` | 512 MiB | 120 MiB | UKI and two root image slots (A and B) |
| `CONFIG` | 10 MiB | 16 MiB | Node configuration and installed image metadata |
| `DATA` | Remainder of the disk | 512 MiB before first boot | `/var`: containers, images, kubelet state, and logs |

On the first boot from a qcow2 disk, `DATA` expands to fill the remaining space.

Additional disks, for example a separate etcd disk on a [master node](../../../glossary.html#master-node), are attached with the
`spec.storage.mounts` parameter of the NodeConfig resource.

## Writable directories

The root, including `/etc` and `/usr`, is read-only. Writing is possible in four places:

| Path | What it is | Survives a reboot |
|---|---|---|
| `/var` | the `DATA` partition | yes |
| `/run` | tmpfs | no |
| `/tmp` | tmpfs | no |
| `/mnt` | tmpfs, with partitions from `spec.storage.mounts` mounted on top | partitions: yes |

`/var/run` is a link to `/run`, so anything written to this path does not survive a
reboot.

## Node components

PID 1 is systemd. The set of units on the node is closed: only what is allowed in the root image
is started. containerd, kubelet and the other Kubernetes components are added as system
extensions (systemd-sysext). An extension is merged only if its signature is verified.
The cluster defines which extensions the node needs in NodeConfig.

## How a node receives its configuration

Each node stores its configuration in a NodeConfig document. The source depends on how the node is added:

- for the first master nodes, `dhctl bootstrap` writes it;
- for [static nodes](../../../glossary.html#static-node) after the cluster is installed, the `node` plugin for [Deckhouse CLI](../../../glossary.html#deckhouse-cli) writes it;
- for cloud nodes, the [cloud provider](../../../glossary.html#cloud-provider) writes it via cloud-init.

After that, the cluster maintains the node's NodeConfig: the `node-controller` component of the `node-manager` module
recalculates it when NodeGroup and cluster parameters change. The machine part of the document
(disk, network) is set at installation and preserved.

Changes that interrupt the node (for example, a root image update with
a reboot) are applied by `nodelet` only after the cluster allows them, following the same
[`disruptions`](/modules/node-manager/cr.html#nodegroup-v1-spec-disruptions) rules as for
other nodes.

## Update

The system image is updated as a whole. When the image digest changes in NodeConfig, `nodelet`
downloads the new image, verifies its signature, and reboots the node with the new image.
If the node fails to confirm a successful boot, initramfs boots the previous image.

Deckhouse Engine images are shipped with Deckhouse Platform as images of the [`node-manager`](/modules/node-manager/) module, and
the image version matches the [platform release](../../../release-notes.html). Downgrading the image is supported in the same way
as upgrading.

For installation and node addition, see [Installing and adding nodes](../../../installing/deckhouse-engine.html).
For diagnostics and maintenance, see [Node management](../../../admin/configuration/platform-scaling/node/node-management.html#deckhouse-engine-nodes).
