---
title: Kubelet
permalink: en/architecture/kubernetes-and-scheduling/kubelet.html
search: kubelet, kubelet agent, kubelet architecture, kubelet interactions
description: Architecture and role of kubelet in Deckhouse Platform.
---

Kubelet is not a control plane component, but it plays a key role in the operation of a Kubernetes cluster.

Kubelet is an agent that runs on every node in a Kubernetes cluster. It ensures that containers in pods are started and run according to their specifications. Kubelet continuously interacts with kube-apiserver to verify and maintain the state of nodes and containers. It is also responsible for starting control plane components.

## Static pod manifests

Kubelet starts control plane components from [static pod](../../glossary.html#static-pod) manifests located in the `/etc/kubernetes/manifests` directory. In Deckhouse Platform, kubelet processes only files with the `.yaml` or `.yml` extension in this directory.

Files with other extensions, such as `kube-apiserver.backup`, `kube-apiserver.yaml.bak`, editor swap files, or other temporary files, are ignored. This prevents accidental processing of backup or non-manifest files as static pod manifests.

## PID limit per pod

Deckhouse Platform sets `podPidsLimit: 32768` in the kubelet configuration on all nodes. All containers in a pod share this limit, and each thread counts toward it. The limit also applies to static control plane pods. Lower per-container limits still apply. When a pod reaches the limit, the Linux kernel rejects attempts to create a process or thread with the error `EAGAIN`.

Kubelet sets the limit when it creates the pod's cgroup. After a cluster upgrade, running pods keep their previous limit until they are recreated. Restarting kubelet alone does not change the limit for running pods.

## Kubelet interactions

{% alert level="info" %}
The following simplifications are made in the diagram:

* The diagram shows containers in different pods interacting directly with each other. In reality, they communicate via the corresponding Kubernetes Services (internal load balancers). Service names are omitted if they are obvious from the diagram context. Otherwise, the Service name is shown above the arrow.
* Pods may run multiple replicas. However, each pod is shown as a single replica in the diagram.
* The diagram shows an `application` pod, which represents any pod in the cluster, both system and user-managed.
{% endalert %}

Kubelet interactions are shown in the following diagram:

![Kubelet interactions](../../images/architecture/kubernetes-and-scheduling/c4-l2-kubelet.svg)

Kubelet monitors the state of containers in all pods running on the node, including both user workloads and Deckhouse Platform components, by performing Startup, Liveness, and Readiness probes according to the pod specification. For more information about probes, see the [Kubernetes documentation](https://kubernetes.io/docs/tasks/configure-pod-container/configure-liveness-readiness-startup-probes).

Kubelet also interacts with the following components:

1. **Containerd**: Receives commands from kubelet to manage the container lifecycle on the node via the [Container Runtime Interface (CRI)](https://kubernetes.io/docs/concepts/containers/cri/).
1. **[Kubernetes-api-proxy](../../glossary.html#kubernetes-api-proxy)**: Proxies requests to kube-apiserver that are sent to the `localhost` address. It is part of the [`control-plane-manager`](/modules/control-plane-manager/) module.
1. **Kube-apiserver-healthcheck**: Checks the health of kube-apiserver.

The following components interact with kubelet:

1. **Kube-apiserver**:

   * Retrieving pod logs (the `kubectl logs` command).
   * Executing commands in running pods (the `kubectl exec` command).
   * Port forwarding (the `kubectl port-forward` command).

1. **Prometheus-main**: Collects kubelet metrics.
