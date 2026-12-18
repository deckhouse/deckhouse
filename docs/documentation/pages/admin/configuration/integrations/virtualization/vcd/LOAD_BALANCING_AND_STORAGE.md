---
title: Storage and load balancing in VMware Cloud Director
permalink: en/admin/integrations/virtualization/vcd/load-balancing-and-storage.html
lang: en
---

## Storage usage

* VCD supports CSI. Disks are created as VCD Independent Disks.
* The guest property `disk.EnableUUID` must be enabled for the VM templates in use.
* Deckhouse Platform supports disk resizing starting from version v1.59.1.

You can set the name of StorageClass that will be used in the cluster by default (the [`default`](/modules/cloud-provider-vcd/configuration.html#parameters-storageclass-default) parameter), and filter out the unnecessary StorageClasses (the [`exclude`](/modules/cloud-provider-vcd/configuration.html#parameters-storageclass-exclude) parameter).

## Using the LoadBalancer

Deckhouse Platform creates load balancers for Service resources of type `LoadBalancer` in VMware Cloud Director (VCD). It uses VMware NSX Advanced Load Balancer (Avi Networks).

Load balancing is supported only with NSX-T and must be enabled on the Edge Gateway.

Deckhouse Platform checks the load balancing state on the Edge Gateway once an hour and automatically detects when it is enabled after cluster creation.

For each Service port, the platform creates a Pool + Virtual Service pair. If a firewall is in place, allow traffic to the load balancer's external IP address on the corresponding ports.

### Using UDP ports

UDP ports are supported with the new set of VCD components and VCD API version `37.2` or higher. To use UDP, set the [`spec.ports[].protocol`](https://kubernetes.io/docs/reference/kubernetes-api/core/service-v1/#ServicePort) parameter to `UDP` in the Service.

### Preserving client IP addresses

With the new set of VCD components and VCD API version `37.2` or higher, the platform supports transparent load balancing (IP Transparency), which preserves client IP addresses when forwarding traffic to nodes.

To configure client IP preservation:

1. Enable transparent mode on the Edge Gateway.
1. Ensure that the account used to access VCD can view, create, update, and delete NSX-T firewall groups on the Edge Gateway.
1. Add the `vcd.cpi.flant.com/preserve-client-ip` annotation with the value `"true"` to the Service.
1. Set the [`spec.externalTrafficPolicy`](../../../configuration/network/other/bpflb.html) parameter to `Local` in the Service to preserve client IP addresses when forwarding traffic from nodes to the application.

{% alert level="warning" %}
When the [`externalTrafficPolicy`](../../../configuration/network/other/bpflb.html) parameter is set to `Local`, nodes without the target workload drop traffic. The platform does not create health checks for UDP, so run the target workload on all worker nodes included in load balancing.
{% endalert %}

To disable transparent mode for the Service, remove the annotation or set its value to `"false"`.

### Assigning an external IP address

To assign a predefined external IP address to a VCD load balancer, add the `vcd.cpi.flant.com/load-balancer-ip` annotation to the Service. If both this annotation and [`spec.loadBalancerIP`](https://kubernetes.io/docs/reference/kubernetes-api/core/service-v1/#ServiceSpec) are set, a non-empty annotation value takes precedence. The [`spec.loadBalancerIP`](https://kubernetes.io/docs/reference/kubernetes-api/core/service-v1/#ServiceSpec) field is supported for compatibility.

Example Service for forwarding traffic from `192.0.2.10:443` to port `8443` of the workload with the `app: example` label:

```yaml
apiVersion: v1
kind: Service
metadata:
  name: example
  annotations:
    vcd.cpi.flant.com/load-balancer-ip: "192.0.2.10"
spec:
  type: LoadBalancer
  selector:
    app: example
  ports:
    - name: https
      port: 443
      targetPort: 8443
```
