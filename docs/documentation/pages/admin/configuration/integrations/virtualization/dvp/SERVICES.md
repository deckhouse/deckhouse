---
title: Integration with built-in virtualization
permalink: en/admin/integrations/virtualization/dvp/services.html
---

Deckhouse Platform integrates with the built-in virtualization infrastructure and uses [DVPInstanceClass](/modules/cloud-provider-dvp/cr.html#dvpinstanceclass) resources to define the characteristics of virtual machines created as part of the cluster.

Key features:

- Management of built-in virtualization resources via the `cloud-controller-manager module`
- Provisioning of disks using the CSI storage component
- Integration with the [`node-manager`](/modules/node-manager/) module to support DVPInstanceClass when defining a [NodeGroup](/modules/node-manager/cr.html#nodegroup)

{% alert level="info" %}
The virtualization integration is enabled automatically for all [cloud clusters](../../../../glossary.html#cloud-cluster) deployed in built-in virtualization.
No additional configuration is required.
{% endalert %}

## Load balancers

To create a load balancer, create a Service of type `LoadBalancer` in the child cluster. The [`cloud-provider-dvp`](/modules/cloud-provider-dvp/) module passes its parameters to the parent cluster. The [`cloud-controller-manager`](/products/kubernetes-platform/documentation/v1/architecture/cluster-and-infrastructure/cloud-providers/cloud-provider-dvp.html#module-interactions) controller creates a `LoadBalancer` Service in the parent cluster or a [ServiceWithHealthchecks](/modules/service-with-healthchecks/cr.html) resource that creates such a Service. The Service in the parent cluster directs traffic to the child cluster nodes.

The load balancer resources are created in the parent cluster namespace set by the [`provider.parameters.namespace`](/modules/cloud-provider-dvp/configuration.html#parameters-provider-parameters-namespace) parameter of the `cloud-provider-dvp` module.

If the [`service-with-healthchecks`](/modules/service-with-healthchecks/) module is enabled in the parent cluster and the [ServiceWithHealthchecks](/modules/service-with-healthchecks/cr.html) API is available, the provider creates a ServiceWithHealthchecks resource. The module controller creates a `LoadBalancer` Service with the same name. For TCP ports, it configures checks for the corresponding NodePort ports in the child cluster.

If the ServiceWithHealthchecks API is unavailable, the provider creates a `LoadBalancer` Service directly.

### Enabling availability checks

Perform the following steps in the parent cluster context.

1. Enable the [`service-with-healthchecks` module](/modules/service-with-healthchecks/configuration.html#enable).

1. Verify that the ServiceWithHealthchecks API is available:

   ```shell
   d8 k api-resources --api-group=network.deckhouse.io -o name | grep '^servicewithhealthchecks\.'
   ```

   Example output:

   <!-- markdownlint-disable MD031 -->
   ```console
   servicewithhealthchecks.network.deckhouse.io
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

   The [network policy](../../../../glossary.html#network-policy) and permission requirements for ServiceWithHealthchecks are described in the [resource reference](/modules/service-with-healthchecks/cr.html#servicewithhealthchecks-v1alpha1-spec).

### Creating a load balancer

Configure the [`metallb`](/modules/metallb/) module in the parent cluster and prepare a Service manifest for the child cluster. Select the tab that matches the `metallb` operating mode.

{% tabs dvp-load-balancer-mode %}
{% tab "L2 LoadBalancer" %}

In the parent cluster, configure [L2 LoadBalancer mode](/modules/metallb/examples.html#example-of-metallb-usage-in-l2-loadbalancer-mode) and create a [MetalLoadBalancerClass](/modules/metallb/cr.html#metalloadbalancerclass) named `ingress`. Set this name in the `spec.loadBalancerClass` parameter of the child cluster Service manifest, as shown in the example below.

{% endtab %}
{% tab "BGP LoadBalancer" %}

In the parent cluster, configure [BGP LoadBalancer mode](/modules/metallb/examples.html#example-of-metallb-usage-in-bgp-loadbalancer-mode). To have the MetalLB controller in BGP LoadBalancer mode handle the Service, do not set the `spec.loadBalancerClass` parameter in the child cluster Service manifest.

{% endtab %}
{% tab "L2 and BGP simultaneously" %}

In the parent cluster, configure [both modes](/modules/metallb/examples.html#example-of-using-l2-loadbalancer-and-bgp-loadbalancer-modes-simultaneously). Set the [`spec.isDefault`](/modules/metallb/cr.html#metalloadbalancerclass-v1alpha1-spec-isdefault) parameter to `false` in all [MetalLoadBalancerClass](/modules/metallb/cr.html#metalloadbalancerclass) resources.

To have the MetalLB controller in L2 LoadBalancer mode handle the Service, set the [`spec.loadBalancerClass`](/modules/metallb/examples.html#example-of-metallb-usage-in-l2-loadbalancer-mode) parameter of the child cluster Service to the MetalLoadBalancerClass name (a manifest example is provided below).

To have the MetalLB controller in BGP LoadBalancer mode handle the Service, do not set the `spec.loadBalancerClass` parameter in the child cluster Service manifest. Set the [`network.deckhouse.io/load-balancer-pool`](/modules/metallb/examples.html#assigning-an-ip-address-pool-to-a-service-in-bgp-loadbalancer-mode) annotation to the name of a [MetalLoadBalancerPool](/modules/metallb/cr.html#metalloadbalancerpool) in the parent cluster.

{% endtab %}
{% endtabs %}

Prepare a Service manifest for the child cluster according to the selected mode:

```yaml
apiVersion: v1
kind: Service
metadata:
  name: <SERVICE_NAME>
  namespace: <SERVICE_NAMESPACE>
spec:
  type: LoadBalancer
  loadBalancerClass: ingress
  selector:
    app: web
  ports:
    - name: http
      port: 80
      targetPort: 8080
```

Replace `<SERVICE_NAME>` with the Service name, `<SERVICE_NAMESPACE>` with its namespace, and `<SERVICE_MANIFEST>` with the path to the manifest.

{% alert level="info" %}
The [`spec.loadBalancerClass`](https://kubernetes.io/docs/concepts/services-networking/service/#load-balancer-class) parameter cannot be changed after the Service is created. Set the class in the manifest before applying it.
{% endalert %}

Switch to the child cluster context and apply the manifest:

```shell
d8 k -n <SERVICE_NAMESPACE> apply -f <SERVICE_MANIFEST>
```

Example output:

<!-- markdownlint-disable MD031 -->
```console
service/<SERVICE_NAME> created
```
{: .nowrap-default }
<!-- markdownlint-enable MD031 -->

Check the Service state in the child cluster context:

```shell
d8 k -n <SERVICE_NAMESPACE> get svc <SERVICE_NAME>
```

Example output before an external IP address is assigned:

<!-- markdownlint-disable MD031 -->
```console
NAME             TYPE           CLUSTER-IP     EXTERNAL-IP   PORT(S)               AGE
<SERVICE_NAME>   LoadBalancer   <CLUSTER_IP>   <pending>     80:3<NODE_PORT>/TCP   10s
```
{: .nowrap-default }
<!-- markdownlint-enable MD031 -->

The `<CLUSTER_IP>` and `<NODE_PORT>` values in the output are assigned by the cluster.

### Enabling checks for an existing load balancer

Enabling the [`service-with-healthchecks`](/modules/service-with-healthchecks/) module does not replace an existing load balancer Service with a [ServiceWithHealthchecks](/modules/service-with-healthchecks/cr.html) resource. To enable checks for this Service, follow these steps. In the commands below, replace `<PARENT_NAMESPACE>` with the namespace set by [`provider.parameters.namespace`](/modules/cloud-provider-dvp/configuration.html#parameters-provider-parameters-namespace), and `<LOAD_BALANCER_NAME>` with the name of the load balancer Service in the parent cluster.

1. Enable [availability checks](#enabling-availability-checks) in the parent cluster.

   After enabling the module, wait a few minutes before recreating the Service. During this time, the provider may use the cached result of the API availability check.

1. Switch to the child cluster context and prepare the up-to-date source manifest for the Service.

   In the commands below, replace `<SERVICE_NAMESPACE>` with the Service namespace in the child cluster, `<SERVICE_NAME>` with its name, and `<SERVICE_MANIFEST>` with the path to the source manifest for this Service.

1. Delete the Service by name and recreate it from the source manifest in the child cluster context:

   {% alert level="warning" %}
   Recreating the Service in the child cluster also recreates the load balancer Service in the parent cluster. Access through the load balancer is interrupted, and the external IP address may change. Schedule this operation for a period when an interruption is acceptable.
   {% endalert %}

   ```shell
   d8 k -n <SERVICE_NAMESPACE> delete service <SERVICE_NAME>
   d8 k -n <SERVICE_NAMESPACE> apply -f <SERVICE_MANIFEST>
   ```

   Example output:

   <!-- markdownlint-disable MD031 -->
   ```console
   service "<SERVICE_NAME>" deleted
   service/<SERVICE_NAME> created
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

1. Switch to the parent cluster context and check for ServiceWithHealthchecks:

   ```shell
   d8 k -n <PARENT_NAMESPACE> get servicewithhealthchecks
   ```

   Example output:

   <!-- markdownlint-disable MD031 -->
   ```console
   NAME                  TYPE         READY     CLUSTERIP     EXTERNALIP   PORTS   AGE
   <LOAD_BALANCER_NAME>  LoadBalancer <READY>    <CLUSTER_IP>  <pending>     80      20s
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

   ServiceWithHealthchecks and the Service it creates have the same name. The provider generates the resource name from the child Service UID.

### Checking external IP address assignment

If no external IP address is assigned, switch to the parent cluster context and check the load balancer Service.

1. If the [ServiceWithHealthchecks](/modules/service-with-healthchecks/cr.html) API is available, check that the resource exists:

   ```shell
   d8 k -n <PARENT_NAMESPACE> get servicewithhealthchecks <LOAD_BALANCER_NAME>
   ```

   Example output:

   <!-- markdownlint-disable MD031 -->
   ```console
   NAME                  TYPE         READY     CLUSTERIP     EXTERNALIP   PORTS   AGE
   <LOAD_BALANCER_NAME>  LoadBalancer <READY>    <CLUSTER_IP>  <pending>     80      20s
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

   If the resource is absent, the load balancer was created as a regular Service or the API was unavailable when it was created.

1. Display the load balancer Service:

   ```shell
   d8 k -n <PARENT_NAMESPACE> get svc <LOAD_BALANCER_NAME>
   ```

   Example output:

   <!-- markdownlint-disable MD031 -->
   ```console
   NAME                  TYPE           CLUSTER-IP      EXTERNAL-IP   PORT(S)             AGE
   <LOAD_BALANCER_NAME>  LoadBalancer   <CLUSTER_IP>    <pending>     80:3<NODE_PORT>/TCP  2m
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

1. Check the `spec.loadBalancerClass` parameter of the Service:

   ```shell
   d8 k -n <PARENT_NAMESPACE> get svc <LOAD_BALANCER_NAME> -o jsonpath='{.spec.loadBalancerClass}{"\n"}'
   ```

   Example output:

   <!-- markdownlint-disable MD031 -->
   ```console
   ingress
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

   If you use [L2 LoadBalancer mode](/modules/metallb/examples.html#example-of-metallb-usage-in-l2-loadbalancer-mode) and the command returns no value, check whether the class is set in the child-cluster Service or a [default MetalLoadBalancerClass](/modules/metallb/cr.html#metalloadbalancerclass-v1alpha1-spec-isdefault) is selected in the parent cluster. In [BGP LoadBalancer mode](/modules/metallb/examples.html#example-of-metallb-usage-in-bgp-loadbalancer-mode), an empty value is expected. The `spec.loadBalancerClass` parameter cannot be changed after the Service is created. Recreate the Service in the child cluster to specify another class.

1. Display the Service events:

   ```shell
   d8 k -n <PARENT_NAMESPACE> get events --field-selector involvedObject.name=<LOAD_BALANCER_NAME>
   ```

   Example output:

   <!-- markdownlint-disable MD031 -->
   ```console
   LAST SEEN   TYPE      REASON      OBJECT                          MESSAGE
   <TIME>      <TYPE>    <REASON>    service/<LOAD_BALANCER_NAME>    <EVENT_MESSAGE>
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

### Checking ServiceWithHealthchecks status

If an external IP address is assigned but the load balancer does not forward requests to the workload, check the results in the [ServiceWithHealthchecks](/modules/service-with-healthchecks/cr.html) resource in the parent cluster. Run the commands in this section in the parent cluster context.

1. Display the check state for each endpoint:

   ```shell
   d8 k -n <PARENT_NAMESPACE> get servicewithhealthchecks <LOAD_BALANCER_NAME> -o jsonpath='{range .status.endpointStatuses[*]}{.podName}{"\t"}{.ready}{"\t"}{.probesSuccessful}{"\t"}{.failedProbes}{"\n"}{end}'
   ```

   Example output:

   <!-- markdownlint-disable MD031 -->
   ```console
   <POD_NAME>   true   false   [<FAILED_PROBE>]
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

   The results show the state of each endpoint:

   - `probesSuccessful` shows whether all checks succeeded.
   - `failedProbes` contains checks that failed.
   - `ready` shows whether the endpoint is ready according to the standard readiness check and the ServiceWithHealthchecks checks.

   Field descriptions are available in the [ServiceWithHealthchecks resource reference](/modules/service-with-healthchecks/cr.html#servicewithhealthchecks-v1alpha1-status-endpointstatuses).

1. Display the total number of endpoints and the number of ready endpoints:

   ```shell
   d8 k -n <PARENT_NAMESPACE> get servicewithhealthchecks <LOAD_BALANCER_NAME> -o jsonpath='{.status.healthcheckCondition.endpoints}{"\t"}{.status.healthcheckCondition.readyEndpoints}{"\n"}'
   ```

   Example output:

   <!-- markdownlint-disable MD031 -->
   ```console
   3   2
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

   The first value is the total number of endpoints. The second value is the number of ready endpoints. If the values differ, check the NodePort ports and the [load balancer network policy](#load-balancer-network-policy).

### Load balancer network policy

If the [`provider.parameters.networkPolicy`](/modules/cloud-provider-dvp/configuration.html#parameters-provider-parameters-networkpolicy) parameter is set to `Isolated`, the parent cluster restricts ingress traffic to the child cluster virtual machines. `cloud-controller-manager` creates a [NetworkPolicy](../../../configuration/network/policy/kubernetes_networkpolicy.html) for every load balancer in the parent-cluster namespace.

1. Switch to the child cluster context and check the network policy parameter of the `cloud-provider-dvp` module:

   ```shell
   d8 k get moduleconfig cloud-provider-dvp -o jsonpath='{.spec.settings.provider.parameters.networkPolicy}{"\n"}'
   ```

   Example output:

   <!-- markdownlint-disable MD031 -->
   ```console
   Isolated
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

1. Get the UID of the original Service in the child cluster:

   ```shell
   d8 k -n <SERVICE_NAMESPACE> get svc <SERVICE_NAME> -o jsonpath='{.metadata.uid}{"\n"}'
   ```

   Example output:

   <!-- markdownlint-disable MD031 -->
   ```console
   <SERVICE_UID>
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

1. Switch to the parent cluster context and display the load balancer NetworkPolicy:

   ```shell
   d8 k -n <PARENT_NAMESPACE> get networkpolicy lb-<SERVICE_UID>
   ```

   Example output:

   <!-- markdownlint-disable MD031 -->
   ```console
   NAME                 POD-SELECTOR   AGE
   lb-<SERVICE_UID>     <SELECTOR>     5m
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

   The provider updates the NetworkPolicy when the load balancer changes and deletes it together with the load balancer resources.
