---
title: "The istio module: examples"
description: "Practical examples of using the istio module: routing, balancing, authorization, ingress, telemetry, debugging with istioctl, control plane upgrades, and automated data plane sidecar upgrades."
---

## Circuit Breaker

The `outlierDetection` settings in the [DestinationRule](istio-cr.html#destinationrule) custom resource help to determine whether some endpoints do not behave as expected.
Refer to the [Envoy documentation](https://www.envoyproxy.io/docs/envoy/latest/intro/arch_overview/upstream/outlier) for more details on the Outlier Detection algorithm.

Example:

```yaml
apiVersion: networking.istio.io/v1beta1
kind: DestinationRule
metadata:
  name: reviews-cb-policy
spec:
  host: reviews.prod.svc.cluster.local
  trafficPolicy:
    connectionPool:
      tcp:
        maxConnections: 100 # The maximum number of connections to the host (cumulative for all endpoints)
      http:
        maxRequestsPerConnection: 10 # The connection will be re-established after every 10 requests
    outlierDetection:
      consecutive5xxErrors: 7 # Seven consecutive errors are allowed (including 5XX, TCP and HTTP timeouts)
      interval: 5m            # over 5 minutes.
      baseEjectionTime: 15m   # Upon reaching the error limit, the endpoint will be excluded from balancing for 15 minutes.
```

Additionally, the [VirtualService](istio-cr.html#virtualservice) resource is used to configure the HTTP timeouts. These timeouts are also taken into account when calculating error statistics for endpoints.

Example:

```yaml
apiVersion: networking.istio.io/v1beta1
kind: VirtualService
metadata:
  name: my-productpage-rule
  namespace: myns
spec:
  hosts:
  - productpage
  http:
  - timeout: 5s
    route:
    - destination:
        host: productpage
```

## gRPC balancing

{% alert level="warning" %}
Assign a name with the `grpc` prefix or value to the port in the corresponding service to make gRPC service balancing start automatically.
{% endalert %}

## Locality Failover

{% alert level="info" %}Read the [Istio Locality Failover documentation](https://istio.io/latest/docs/tasks/traffic-management/locality-load-balancing/failover/) if needed.{% endalert %}

Istio allows you to configure a priority-based locality (geographic location) failover between endpoints. Istio uses node labels with the appropriate hierarchy to define the zone:

* `topology.istio.io/subzone`
* `topology.kubernetes.io/zone`
* `topology.kubernetes.io/region`

This comes in handy for inter-cluster failover when used together with a [multicluster](#setting-up-multicluster-for-two-clusters-using-the-istiomulticluster-cr).

{% alert level="warning" %}
The Locality Failover can be enabled using the DestinationRule CR. Note that you also have to configure the outlierDetection.
{% endalert %}

Example:

```yaml
apiVersion: networking.istio.io/v1beta1
kind: DestinationRule
metadata:
  name: helloworld
spec:
  host: helloworld
  trafficPolicy:
    loadBalancer:
      localityLbSetting:
        enabled: true # Locality Failover is enabled
    outlierDetection: # outlierDetection must be enabled
      consecutive5xxErrors: 1
      interval: 1s
      baseEjectionTime: 1m
```

## Retry

You can use the [VirtualService](istio-cr.html#virtualservice) resource to configure Retry for requests.

{% alert level="warning" %}
All requests (including POST ones) are retried three times by default.
{% endalert %}

Example:

```yaml
apiVersion: networking.istio.io/v1beta1
kind: VirtualService
metadata:
  name: ratings-route
spec:
  hosts:
  - ratings.prod.svc.cluster.local
  http:
  - route:
    - destination:
        host: ratings.prod.svc.cluster.local
    retries:
      attempts: 3
      perTryTimeout: 2s
      retryOn: gateway-error,connect-failure,refused-stream
```

## Canary

Istio is only responsible for flexible request routing that relies on special request headers (such as cookies) or simply randomness. The CI/CD system is responsible for customizing this routing and switching between canary versions.

The idea is that two Deployments with different versions of the application are deployed in the same namespace. The Pods of different versions have different labels (`version: v1` and `version: v2`).

You have to configure two custom resources:
* A [DestinationRule](istio-cr.html#destinationrule) – defines how to identify different versions of your application (subsets);
* A [VirtualService](istio-cr.html#virtualservice) – defines how to balance traffic between different versions of your application.

Example:

```yaml
apiVersion: networking.istio.io/v1beta1
kind: DestinationRule
metadata:
  name: productpage-canary
spec:
  host: productpage
  # subsets are only available when accessing the host via the VirtualService from a Pod managed by Istio.
  # These subsets must be defined in the routes.
  subsets:
  - name: v1
    labels:
      version: v1
  - name: v2
    labels:
      version: v2
```

### Cookie-based routing

```yaml
apiVersion: networking.istio.io/v1beta1
kind: VirtualService
metadata:
  name: productpage-canary
spec:
  hosts:
  - productpage
  http:
  - match:
    - headers:
       cookie:
         regex: "^(.*;?)?(canary=yes)(;.*)?"
    route:
    - destination:
        host: productpage
        subset: v2 # The reference to the subset from the DestinationRule.
  - route:
    - destination:
        host: productpage
        subset: v1
```

### Probability-based routing

```yaml
apiVersion: networking.istio.io/v1beta1
kind: VirtualService
metadata:
  name: productpage-canary
spec:
  hosts:
  - productpage
  http:
  - route:
    - destination:
        host: productpage
        subset: v1 # The reference to the subset from the DestinationRule.
      weight: 90 # Percentage of traffic that the Pods with the version: v1 label will be getting.
  - route:
    - destination:
        host: productpage
        subset: v2
      weight: 10
```

## Ingress to publish applications

### Istio Ingress Gateway

The [IngressIstioController](cr.html#ingressistiocontroller) custom resource spins up a dedicated Istio Ingress Gateway proxy. Each controller instance gets its own gateway class, and you select the instance from an Istio `Gateway` resource by referencing the matching `istio.deckhouse.io/ingress-gateway-class` label. The module manages the gateway workload and its `Service`, while the `Gateway` and routing resources (`VirtualService`) remain yours to manage.

Start by creating an `IngressIstioController`. In the example below, HTTP and HTTPS are exposed on the selected frontend nodes using host ports:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: IngressIstioController
metadata:
  name: main
spec:
  # The value selected by Gateway resources via the istio.deckhouse.io/ingress-gateway-class label.
  ingressGatewayClass: istio-hp
  # IngressIstioController works with LoadBalancer, NodePort, and HostPort inlets.
  inlet: HostPort
  hostPort:
    httpPort: 80
    httpsPort: 443
  nodeSelector:
    node-role.deckhouse.io/frontend: ""
  tolerations:
    - effect: NoExecute
      key: dedicated.deckhouse.io
      operator: Equal
      value: frontend
  resourcesRequests:
    mode: VPA
```

Note that the TLS secret for an ingress gateway must be created in the `d8-ingress-istio` namespace, not in your application's namespace — this is an easy detail to miss.

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: app-tls-secret
  namespace: d8-ingress-istio # note the namespace isn't app-ns
type: kubernetes.io/tls
data:
  tls.crt: |
    <tls.crt data>
  tls.key: |
    <tls.key data>
```

```yaml
apiVersion: networking.istio.io/v1beta1
kind: Gateway
metadata:
  name: gateway-app
  namespace: app-ns
spec:
  selector:
    # label selector for using the Istio Ingress Gateway main-hp
    istio.deckhouse.io/ingress-gateway-class: istio-hp
  servers:
    - port:
        # standard template for using the HTTP protocol
        number: 80
        name: http
        protocol: HTTP
      hosts:
        - app.example.com
    - port:
        # standard template for using the HTTPS protocol
        number: 443
        name: https
        protocol: HTTPS
      tls:
        mode: SIMPLE
        # a secret with a certificate and a key, which must be created in the d8-ingress-istio namespace
        # supported secret formats can be found at https://istio.io/latest/docs/tasks/traffic-management/ingress/secure-ingress/#key-formats
        credentialName: app-tls-secret
      hosts:
        - app.example.com
```

```yaml
apiVersion: networking.istio.io/v1beta1
kind: VirtualService
metadata:
  name: vs-app
  namespace: app-ns
spec:
  gateways:
    - gateway-app
  hosts:
    - app.example.com
  http:
    - route:
        - destination:
            host: app-svc
```

For the full list of controller settings — load-balancer annotations, network topology, scheduling, and resource management — see the [IngressIstioController custom resource reference](cr.html#ingressistiocontroller).

#### Preserving client attributes behind external proxies

When the gateway is deployed behind other proxies or load balancers (for example, a cloud load balancer or a reverse proxy), configure [`spec.networkTopology`](cr.html#ingressistiocontroller-v1alpha1-spec-networktopology) so that the gateway can correctly extract the client's original attributes, such as the source IP address. See [Configuring Gateway Network Topology](https://istio.io/latest/docs/ops/configuration/traffic-management/network-topologies/) in the Istio documentation for details.

Use [`numTrustedProxies`](cr.html#ingressistiocontroller-v1alpha1-spec-networktopology-numtrustedproxies) when the upstream proxies pass the client IP address in the `X-Forwarded-For` header. Set it to the number of trusted proxies deployed in front of the gateway so that Istio extracts the correct client address and populates the `X-Envoy-External-Address` header for upstream services. For example, if a cloud load balancer and a reverse proxy sit in front of the gateway, set the value to `2`:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: IngressIstioController
metadata:
  name: main
spec:
  ingressGatewayClass: istio-hp
  inlet: LoadBalancer
  networkTopology:
    numTrustedProxies: 2
  nodeSelector:
    node-role.deckhouse.io/frontend: ""
  resourcesRequests:
    mode: VPA
```

Use [`proxyProtocol`](cr.html#ingressistiocontroller-v1alpha1-spec-networktopology-proxyprotocol) when an upstream L4/TCP load balancer forwards the client attributes via the [PROXY protocol](https://www.haproxy.org/download/1.8/doc/proxy-protocol.txt) instead of HTTP headers. When this parameter is enabled, the gateway starts parsing the PROXY protocol header on incoming TCP connections:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: IngressIstioController
metadata:
  name: main
spec:
  ingressGatewayClass: istio-hp
  inlet: LoadBalancer
  networkTopology:
    proxyProtocol: true
  nodeSelector:
    node-role.deckhouse.io/frontend: ""
  resourcesRequests:
    mode: VPA
```

{% alert level="info" %}
`numTrustedProxies` and `proxyProtocol` can be used together. When both are configured and an incoming request contains an `X-Forwarded-For` header, Istio uses the trusted `X-Forwarded-For` chain in preference to the PROXY protocol attributes.
{% endalert %}

#### Managing gateway resource requests

Use [`spec.resourcesRequests`](cr.html#ingressistiocontroller-v1alpha1-spec-resourcesrequests) to control CPU and memory requests for the ingress gateway pods. Two modes are available:

- `Static` — requests are specified directly and stay fixed:

  ```yaml
  apiVersion: deckhouse.io/v1alpha1
  kind: IngressIstioController
  metadata:
    name: main
  spec:
    ingressGatewayClass: istio-hp
    inlet: HostPort
    hostPort:
      httpPort: 80
      httpsPort: 443
    resourcesRequests:
      mode: Static
      static:
        cpu: 100m
        memory: 128Mi
  ```

- `VPA` — a [Vertical Pod Autoscaler](https://github.com/kubernetes/design-proposals-archive/blob/main/autoscaling/vertical-pod-autoscaler.md) adjusts requests within the configured `min`/`max` bounds. Starting from Deckhouse Platform version 1.75, the recommended VPA mode is `InPlaceOrRecreate`, which updates pod resources in place when the cluster supports it and falls back to recreating the pod otherwise (the legacy `Auto` mode always recreates the pod):

  ```yaml
  apiVersion: deckhouse.io/v1alpha1
  kind: IngressIstioController
  metadata:
    name: main
  spec:
    ingressGatewayClass: istio-hp
    inlet: HostPort
    hostPort:
      httpPort: 80
      httpsPort: 443
    resourcesRequests:
      mode: VPA
      vpa:
        mode: InPlaceOrRecreate
        cpu:
          min: 100m
          max: 1000m
        memory:
          min: 128Mi
          max: 2048Mi
  ```

### Ingress NGINX

To use Ingress, you need to:

* Configure the Ingress controller by adding Istio sidecar to it. In our case, you need to enable the `enableIstioSidecar` parameter in the [ingress-nginx](/modules/ingress-nginx/) module's [IngressNginxController](/modules/ingress-nginx/cr.html#ingressnginxcontroller) custom resource.
* Set up an Ingress that refers to the Service. The following annotations are mandatory for Ingress:
  * `nginx.ingress.kubernetes.io/service-upstream: "true"` — using this annotation, the Ingress controller sends requests to a single ClusterIP (from Service CIDR) while envoy load balances them. Ingress controller's sidecar is only catching traffic directed to Service CIDR.
  * `nginx.ingress.kubernetes.io/upstream-vhost: myservice.myns.svc` — using this annotation, the sidecar container can identify the application service that serves requests.

Examples:

```yaml
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: productpage
  namespace: bookinfo
  annotations:
    # Nginx proxies traffic to the ClusterIP instead of pods' own IPs.
    nginx.ingress.kubernetes.io/service-upstream: "true"
    # In Istio, all routing is carried out based on the `Host:` headers.
    # Instead of letting Istio know about the `productpage.example.com` external domain,
    # we use the internal domain of which Istio is aware.
    nginx.ingress.kubernetes.io/upstream-vhost: productpage.bookinfo.svc
spec:
  rules:
    - host: productpage.example.com
      http:
        paths:
        - path: /
          pathType: Prefix
          backend:
            service:
              name: productpage
              port:
                number: 9080
```

```yaml
apiVersion: v1
kind: Service
metadata:
  name: productpage
  namespace: bookinfo
spec:
  ports:
  - name: http
    port: 9080
  selector:
    app: productpage
  type: ClusterIP
```

## Authorization configuration examples

### Decision-making algorithm

The following algorithm for deciding the fate of a request becomes active after `AuthorizationPolicy` is created for the application:
* The request is denied if it falls under the DENY policy;
* The request is allowed if there are no ALLOW policies for the application;
* The request is allowed if it falls under the ALLOW policy.
* All other requests are denied.

In other words, if you explicitly deny something, then only this restrictive rule will work. If you explicitly allow something, only explicitly authorized requests will be allowed (however, restrictions will stay in force and have precedence).

{% alert level="warning" %}
The policies based on high-level parameters like namespace or principal require enabling Istio for all involved applications. Also, there must be organized Mutual TLS between applications.
{% endalert %}

Examples:
* Let's deny POST requests for the myapp application. Since a policy is defined, only POST requests to the application are denied (as per the algorithm above).

  ```yaml
  apiVersion: security.istio.io/v1beta1
  kind: AuthorizationPolicy
  metadata:
    name: deny-post-requests
    namespace: foo
  spec:
    selector:
      matchLabels:
        app: myapp
    action: DENY
    rules:
    - to:
      - operation:
          methods: ["POST"]
  ```

* Below, the ALLOW policy is defined for the application. It only allows requests from the `bar` namespace (other requests are denied).

  ```yaml
  apiVersion: security.istio.io/v1beta1
  kind: AuthorizationPolicy
  metadata:
    name: deny-all
    namespace: foo
  spec:
    selector:
      matchLabels:
        app: myapp
    action: ALLOW # The default value, can be skipped.
    rules:
    - from:
      - source:
          namespaces: ["bar"]
  ```

* Below, the ALLOW policy is defined for the application. Note that it does not have any rules, so not a single request matches it (still, the policy exists). Thus, our decision-making algorithm suggests that if something is allowed, then everything else is denied. In this case, "everything else" includes all the requests.

  ```yaml
  apiVersion: security.istio.io/v1beta1
  kind: AuthorizationPolicy
  metadata:
    name: deny-all
    namespace: foo
  spec:
    selector:
      matchLabels:
        app: myapp
    action: ALLOW # The default value, can be skipped.
    rules: []
  ```

* Below, the (default) ALLOW policy is defined for the application. Note that it has an empty rule. Any request matches this rule, so it is naturally approved.

  ```yaml
  apiVersion: security.istio.io/v1beta1
  kind: AuthorizationPolicy
  metadata:
    name: allow-all
    namespace: foo
  spec:
    selector:
      matchLabels:
        app: myapp
    rules:
    - {}
  ```

### Deny all actions for the foo namespace

There are two ways you can do that:

* Explicitly. Here, the DENY policy is created. It has a single `{}` rule that covers all the requests:

  ```yaml
  apiVersion: security.istio.io/v1beta1
  kind: AuthorizationPolicy
  metadata:
    name: deny-all
    namespace: foo
  spec:
    action: DENY
    rules:
    - {}
  ```

* Implicitly. Here, the (default) ALLOW policy is created that does not have any rules. Thus, no requests will match it, and the policy will deny all of them.

  ```yaml
  apiVersion: security.istio.io/v1beta1
  kind: AuthorizationPolicy
  metadata:
    name: deny-all
    namespace: foo
  spec: {}
  ```

### Deny requests from the foo NS only

```yaml
apiVersion: security.istio.io/v1beta1
kind: AuthorizationPolicy
metadata:
 name: deny-from-ns-foo
 namespace: myns
spec:
 action: DENY
 rules:
 - from:
   - source:
       namespaces: ["foo"]
```

### Allow requests for the foo NS only

```yaml
apiVersion: security.istio.io/v1beta1
kind: AuthorizationPolicy
metadata:
 name: allow-intra-namespace-only
 namespace: foo
spec:
 action: ALLOW
 rules:
 - from:
   - source:
       namespaces: ["foo"]
```

### Allow requests from anywhere in the cluster

```yaml
apiVersion: security.istio.io/v1beta1
kind: AuthorizationPolicy
metadata:
 name: allow-all-from-my-cluster
 namespace: myns
spec:
 action: ALLOW
 rules:
 - from:
   - source:
       principals: ["mycluster.local/*"]
```

### Allow any requests for foo or bar clusters

```yaml
apiVersion: security.istio.io/v1beta1
kind: AuthorizationPolicy
metadata:
 name: allow-all-from-foo-or-bar-clusters-to-ns-baz
 namespace: baz
spec:
 action: ALLOW
 rules:
 - from:
   - source:
       principals: ["foo.local/*", "bar.local/*"]
```

### Allow any requests only from entities in the baz namespace of the foo or bar clusters

```yaml
apiVersion: security.istio.io/v1beta1
kind: AuthorizationPolicy
metadata:
 name: allow-all-from-foo-or-bar-clusters-to-ns-baz
 namespace: baz
spec:
 action: ALLOW
 rules:
 - from:
   - source: # Logical conjunction is used for the rules below.
       namespaces: ["baz"]
       principals: ["foo.local/*", "bar.local/*"]
```

### Allow from any cluster (via mTLS)

{% alert level="warning" %}
The denying rules (if they exist) have priority over any other rules. For details, refer to [Decision-making algorithm](#decision-making-algorithm).
{% endalert %}

Example:

```yaml
apiVersion: security.istio.io/v1beta1
kind: AuthorizationPolicy
metadata:
 name: allow-all-from-any-cluster-with-mtls
 namespace: myns
spec:
 action: ALLOW
 rules:
 - from:
   - source:
       principals: ["*"] # To force the mTLS usage.
```

### Allow all requests from anywhere (including no mTLS - plain text traffic)

```yaml
apiVersion: security.istio.io/v1beta1
kind: AuthorizationPolicy
metadata:
 name: allow-all-from-any
 namespace: myns
spec:
 action: ALLOW
 rules: [{}]
```

## Setting up federation for two clusters using the IstioFederation CR

{% alert level="warning" %}Available in Enterprise Edition and Deckhouse Platform Ultimate only.{% endalert %}

{% alert level="warning" %}Federation covers sidecar-mode workloads only. For details, refer to [Ambient mesh limitations](./#ambient-mesh-limitations).{% endalert %}

{% alert level="warning" %}The [`spec.trustDomain`](cr.html#istiofederation-v1alpha1-spec-trustdomain) parameter is deprecated.{% endalert %}

Cluster A:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: IstioFederation
metadata:
  name: cluster-b
spec:
  metadataEndpoint: https://istio.k8s-b.example.com/metadata/
  trustDomain: cluster-b.local
```

Cluster B:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: IstioFederation
metadata:
  name: cluster-a
spec:
  metadataEndpoint: https://istio.k8s-a.example.com/metadata/
  trustDomain: cluster-a.local
```

If a remote cluster runs Deckhouse Platform earlier than 1.78, set its trust domain in [`spec.trustDomain`](cr.html#istiofederation-v1alpha1-spec-trustdomain) of the IstioFederation resource in the local cluster. Once you upgrade the remote cluster to version 1.78, remove that field: Deckhouse Platform will identify that domain automatically based on the private metadata of the remote cluster.

## Setting up multicluster for two clusters using the IstioMulticluster CR

{% alert level="warning" %}Available in Enterprise Edition and Deckhouse Platform Ultimate only.{% endalert %}

{% alert level="warning" %}Multicluster covers sidecar-mode workloads only. For details, refer to [Ambient mesh limitations](./#ambient-mesh-limitations).{% endalert %}

Cluster A:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: IstioMulticluster
metadata:
  name: cluster-b
spec:
  metadataEndpoint: https://istio.k8s-b.example.com/metadata/
```

Cluster B:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: IstioMulticluster
metadata:
  name: cluster-a
spec:
  metadataEndpoint: https://istio.k8s-a.example.com/metadata/
```

## Ambient mesh

{% alert level="warning" %}Available in Enterprise Edition and Deckhouse Platform Ultimate only.{% endalert %}

{% alert level="warning" %}Ambient mesh support is experimental and not recommended for production use.{% endalert %}

{% alert level="warning" %}Ambient-mode workloads cannot take part in federation or multicluster. For details, refer to [Ambient mesh limitations](./#ambient-mesh-limitations).{% endalert %}

The ambient mesh components mentioned in this section are described on the [module overview page](./#ambient-mesh).

### Enabling ambient mesh

Ambient mode requires the [`CNIPlugin`](#cniplugin-application-traffic-redirection-mode-restrictions) traffic redirection mode and Istio 1.25 or newer.

The following is a module configuration example with the ambient mode enabled:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: istio
spec:
  enabled: true
  version: 2
  settings:
    dataPlane:
      trafficRedirectionSetupMode: CNIPlugin
    ambient:
      enabled: true
```

Once enabled, the module runs the `ztunnel` DaemonSet and the waypoint controller. To enroll workloads into the ambient mesh, follow the steps below.

### Enrolling workloads into the ambient (L4) mesh

Add the `istio.io/dataplane-mode=ambient` label to a namespace to capture the traffic of its pods with `ztunnel`. This provides L4 features (mutual TLS, identity, L4 authorization) without a sidecar:

```shell
d8 k label namespace myns istio.io/dataplane-mode=ambient
```

### Adding a waypoint for L7 features

To get L7 features (HTTP routing, L7 authorization, richer telemetry), create a [WaypointInstance](cr.html#waypointinstance) resource in the namespace:

The following is a WaypointInstance resource example, which creates a waypoint for all workloads and services in a namespace:

```yaml
apiVersion: network.deckhouse.io/v1alpha1
kind: WaypointInstance
metadata:
  name: main
  namespace: myns
spec:
  waypointFor: All
  replicasManagement:
    mode: Static
    static:
      replicas: 2
  resourcesManagement:
    mode: VPA
    vpa:
      mode: InPlaceOrRecreate
      cpu:
        min: 100m
        max: 1000m
      memory:
        min: 128Mi
        max: 2048Mi
```

The controller provisions the waypoint infrastructure (Deployment, Service, Gateway, VPA, and a PDB — when the effective replica count is `>= 2`). The controller **does not** attach workloads to the waypoint. You can do that with the `istio.io/use-waypoint` label.

To attach all workloads and services in the namespace to the waypoint, run the following command:

```shell
d8 k label namespace myns istio.io/use-waypoint=main
```

To attach a single service or workload, run the following command:

```shell
d8 k -n myns label service myservice istio.io/use-waypoint=main
```

### Disabling ambient mesh

{% alert level="warning" %}
Before disabling ambient mode, delete all WaypointInstance resources. With ambient mode disabled, the waypoint controller is not running and cannot reconcile or clean up waypoint resources. This leaves orphaned waypoints, which are reported by Deckhouse Platform in the [`D8IstioActiveWaypointsWithAmbientDisabled`](/products/kubernetes-platform/documentation/v1/reference/alerts.html#istio-d8istioactivewaypointswithambientdisabled) alert.
{% endalert %}

To disable the ambient mode, follow these steps:

1. Check if any WaypointInstance resources remain and delete them as necessary using the following commands:

   ```shell
   d8 k get waypointinstance -A
   d8 k -n myns delete waypointinstance main
   ```

2. Disable the ambient mode by setting [`ambient.enabled`](configuration.html#parameters-ambient-enabled) to `false` in the module configuration.

## Control the data-plane behavior

### Jobs with an Istio sidecar

The module doesn't inject the sidecar into Job Pods unless the Pod template asks for it explicitly:

```yaml
spec:
  template:
    metadata:
      annotations:
        sidecar.istio.io/inject: "true"
```

This example assumes the namespace is labeled for Istio injection. In a namespace without an injection label, use the Pod template label `sidecar.istio.io/inject: "true"` instead of the annotation. For a CronJob, put these settings under `spec.jobTemplate.spec.template.metadata`.

A regular sidecar, which Istio 1.25 injects by default, keeps running after the application container exits and prevents the Job from completing. If the Pod uses a regular sidecar, for example with Istio 1.25, also add the `sidecar.istio.io/nativeSidecar: "true"` annotation to the Pod template.

### Prevent istio-proxy from terminating before the main application's connections are closed

With [native sidecars](./#native-sidecars), which Istio 1.27 and newer inject by default, `istio-proxy` stops only after the application containers have exited: it receives SIGTERM after them, and the application keeps network access while shutting down.

With a regular sidecar, which Istio 1.25 injects by default, all containers in a Pod, including `istio-proxy`, receive SIGTERM simultaneously. Applications that need network access while shutting down lose it when `istio-proxy` stops first. For these Pods, add a preStop hook to `istio-proxy`. The hook waits until the application has no network sockets left in the Pod's network namespace:

```yaml
annotations:
  inject.istio.io/templates: "sidecar,d8-hold-istio-proxy-termination-until-application-stops"
```

The `d8-hold-istio-proxy-termination-until-application-stops` injection template works only with Istio 1.25. With Istio 1.27 and newer, it does nothing, even for Pods with a regular sidecar. Use a native sidecar for these Pods instead.

<span id="telemetry-api-mesh-observability"></span>

## Telemetry API for mesh metrics and access logs

[Istio Telemetry API](https://istio.io/latest/docs/tasks/observability/telemetry/) (`telemetry.istio.io`) is the recommended way to configure the collection of data on the operation of services (metrics, access logs, tracing providers) in the mesh together with `meshConfig`.

The module can run in two modes, controlled by [`telemetryAPI.enabled`](configuration.html#parameters-telemetryapi-enabled):

| Mode | Behaviour |
|------|-----------|
| `false` (default) | Classic path: full `telemetry.v2` in the Istio Operator / `Istio` resource (including Sail’s `telemetry.v2.prometheus`). The module always deploys `Telemetry` `d8-main` in `d8-istio` for stdout access logs only; there is no `spec.metrics` / `spec.tracing` on that object and no `defaultProviders.metrics` |
| `true` | Telemetry API path: `meshConfig.defaultProviders.metrics` selects the built-in Prometheus provider; `telemetry.v2` integrations are toggled off; the same `Telemetry` `d8-main` gains `spec.metrics` (and optional `spec.tracing` via `deckhouse-tracing` when [`tracing.collector`](configuration.html#parameters-tracing-collector) is configured). Access log format comes from [`dataPlane.accessLog`](configuration.html#parameters-dataplane-accesslog) |

### Enabling Telemetry API mode

Apply a `ModuleConfig` for the Istio module (or the same structure in the cluster config):

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: istio
spec:
  version: 1
  enabled: true
  settings:
    telemetryAPI:
      enabled: true
```

Wait until the `Istio` resource in `d8-istio` reconciles and workloads have picked up the new config (restart application pods if dashboards stay empty after traffic was sent).

### Verifying metrics and logs

Generate traffic between meshed pods, then on a pod with `istio-proxy`:

```shell
# Prometheus text from the sidecar admin API (istio-proxy has pilot-agent, not curl).
istio_proxy_pod="$(
  d8 k -n my-namespace get pods -l app=my-app -o jsonpath='{.items[0].metadata.name}'
)"
d8 k exec -n my-namespace "${istio_proxy_pod}" -c istio-proxy -- \
  /usr/local/bin/pilot-agent request GET stats/prometheus | head
```

Example of successful output:

```text
# TYPE istio_requests_total counter
istio_requests_total{...} 12
istio_request_duration_milliseconds_bucket{...} 12
istio_request_bytes_bucket{...} 12
istio_response_bytes_bucket{...} 12
```

If you see series such as `istio_requests_total`, metrics are wired correctly.

### Prometheus scraping and Grafana

The module creates a [`PodMonitor`](/modules/prometheus/) for sidecar metrics when the [`operator-prometheus`](/modules/operator-prometheus/) module is enabled. Monitored namespaces are derived automatically from mesh membership (istio-injected workloads); you can exclude a namespace from scraping with label `istio.deckhouse.io/discard-metrics: "true"` on the Namespace.

If workload dashboards stay empty while control plane dashboards work, confirm that:

- workloads run with the Istio sidecar and label `service.istio.io/canonical-name` is present on pods;
- the namespace is not marked with `istio.deckhouse.io/discard-metrics: "true"`.

### Extra `Telemetry` policies (optional)

Prefer additional `Telemetry` objects that use a workload selector (or `targetRef`) to pin policies to matching pods. Two or more selector‑less `Telemetry` resources in the same namespace are invalid—Istio reports [IST0160](https://istio.io/latest/docs/reference/config/analysis/ist0160/) because the effective policy becomes ambiguous rather than cleanly “merged”. The module already ships `d8-main` in `d8-istio` as the single mesh‑wide defaults object; avoid placing another selector‑less `Telemetry` there unless you are intentionally replacing chart output.

Beyond that, scoped policies—for example metrics per namespace—look like:

```yaml
apiVersion: telemetry.istio.io/v1alpha1
kind: Telemetry
metadata:
  name: team-a-prometheus-defaults
  namespace: team-a
spec:
  metrics:
  - providers:
    - name: prometheus
```

For tag removal, disabling specific metrics or modes, follow [Customizing Istio metrics with Telemetry API](https://istio.io/latest/docs/tasks/observability/metrics/telemetry-api/).

### Tracing with Telemetry API

[`tracing.collector`](configuration.html#parameters-tracing-collector) is the single ModuleConfig entry for mesh-wide trace export (Zipkin or OpenTelemetry).

- `telemetryAPI.enabled: false` plus [`tracing.enabled`](configuration.html#parameters-tracing-enabled) `true`: Legacy only: `meshConfig.defaultConfig.tracing.zipkin` from [`tracing.collector.zipkin.address`](configuration.html#parameters-tracing-collector-zipkin-address) (`host:port`, Jaeger Zipkin port `9411`). OTLP (OpenTelemetry Protocol) export requires Telemetry API mode.
- `telemetryAPI.enabled: true` plus `tracing.enabled: true`: The module registers `deckhouse-tracing` when [`tracing.collector.opentelemetry`](configuration.html#parameters-tracing-collector-opentelemetry) has `service` and `port`, or when [`tracing.collector.zipkin.address`](configuration.html#parameters-tracing-collector-zipkin-address) is set (OpenTelemetry wins if both are configured). Legacy `defaultConfig.tracing` is omitted; mesh-wide `Telemetry` `d8-main` gets `spec.tracing` ([`tracing.sampling`](configuration.html#parameters-tracing-sampling) → `randomSamplingPercentage`, default `1.0`).

To send traces from some workloads to another OpenTelemetry or Zipkin backend, register it in [`dataPlane.extensionProviders`](configuration.html#parameters-dataplane-extensionproviders) and reference it from a Telemetry with `selector` in the application namespace. Do not create a second Telemetry without a selector in `d8-istio` ([IST0160](https://istio.io/latest/docs/reference/config/analysis/ist0160/)). A proxy sends spans to a single tracing provider, so these workloads send traces to that backend instead of `deckhouse-tracing`. Other exporters, such as SkyWalking, cannot be registered. See [Distributed tracing with Telemetry API](https://istio.io/latest/docs/tasks/observability/distributed-tracing/telemetry-api/).

#### Example — Telemetry API bundle + bundled Zipkin/Jaeger collector

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: istio
spec:
  version: 1
  enabled: true
  settings:
    telemetryAPI:
      enabled: true
    tracing:
      enabled: true
      sampling: 25
      collector:
        zipkin:
          address: "jaeger-collector.observability.svc.cluster.local:9411"
```

Roll out the `Istio` manifests in `d8-istio`; confirm workloads pick up telemetry before blaming dashboards.

#### Kiali

To see traces inside Kiali UI, configure [`tracing.kiali`](configuration.html#parameters-tracing-kiali) (Jaeger URL + cluster‑internal gRPC endpoint) whenever Kiali is enabled.

#### Example — mesh-wide OTLP via ModuleConfig

Deploy a Collector reachable from the mesh, then enable Telemetry API mode and point [`tracing.collector.opentelemetry`](configuration.html#parameters-tracing-collector-opentelemetry) at it. The module adds extension provider `deckhouse-tracing` and `spec.tracing` on `d8-main`—do not patch the generated `Istio` `meshConfig` for mesh-wide OTLP.

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: istio
spec:
  version: 1
  enabled: true
  settings:
    telemetryAPI:
      enabled: true
    tracing:
      enabled: true
      sampling: 10
      collector:
        opentelemetry:
          service: opentelemetry-collector.observability.svc.cluster.local
          port: 4317
```

For HTTP OTLP, add `collector.opentelemetry.http.path` (and optional `timeout`) per [`tracing.collector.opentelemetry.http`](configuration.html#parameters-tracing-collector-opentelemetry).

For per-workload overrides, create a Telemetry with `selector` in the application namespace and reference `deckhouse-tracing` or a provider registered in [`dataPlane.extensionProviders`](configuration.html#parameters-dataplane-extensionproviders).

#### Example — tracing only for selected workloads

Use `selector` (or `targetRef`) so Telemetry targets only matching pods—the pattern below is IST0160-safe. Within a single namespace, `Telemetry` without selectors can still exist at most once; do not pile multiple selector-less manifests there.

Register the provider in [`dataPlane.extensionProviders`](configuration.html#parameters-dataplane-extensionproviders):

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: istio
spec:
  version: 1
  enabled: true
  settings:
    dataPlane:
      extensionProviders:
      - name: jaeger-zipkin
        zipkin:
          service: jaeger-collector.observability.svc.cluster.local
          port: 9411
```

Reference it from a Telemetry with `selector`:

```yaml
apiVersion: telemetry.istio.io/v1alpha1
kind: Telemetry
metadata:
  name: checkout-tracing
  namespace: shop
spec:
  selector:
    matchLabels:
      app: checkout
  tracing:
  - providers:
    - name: jaeger-zipkin
    randomSamplingPercentage: 100.0
```

#### Example — disable span export for ingress-only namespaces

In Deckhouse Platform, when the `ingress-nginx` module is enabled, the Istio chart creates `Telemetry` `ingress-nginx-disable-span-reporting` in `d8-ingress-nginx` with `tracing.disableSpanReporting` so Ingress controller pods with `istio-proxy` stop exporting spans. For other namespaces:

```yaml
apiVersion: telemetry.istio.io/v1alpha1
kind: Telemetry
metadata:
  name: no-tracing-example
  namespace: my-namespace
spec:
  tracing:
  - disableSpanReporting: true
```

### Rolling back to the legacy telemetry stack

```yaml
spec:
  settings:
    telemetryAPI:
      enabled: false
```

The module-managed `Telemetry` objects for this mode disappear on the next sync; Istio restores the full `telemetry.v2` configuration.

## Debugging Istio with istioctl from the debug container

The Deckhouse Platform debug container includes versioned `istioctl` binaries for the supported Istio versions. Use them to check sidecar synchronization with the control plane, inspect the live Envoy configuration in an application Pod, temporarily raise proxy log verbosity, and analyze mesh configuration.

### Starting the debug container

Start the debug container using one of the following methods:

{% tabs debug_container_run %}
{% tab "Using d8 network istio" %}

**This is the recommended method.**

The `d8 network istio` command automatically provisions the minimal RBAC resources (ServiceAccount `istioctl-debug`, plus Role and RoleBinding in the target namespace and the `d8-istio` control-plane namespace), starts an interactive debug Pod using the image from ConfigMap `d8-system/debug-container`, and deletes the Pod when the session ends. The RBAC objects are left in place so subsequent runs can reuse them.

Usage examples:

Inspect Pods in the current kubeconfig namespace:

```shell
d8 network istio
```

Run the debug Pod in one namespace with access to an application namespace:

```shell
d8 network istio -n <debug-namespace> --target-namespace <target-namespace>
```

Override the debug container image if needed:

```shell
d8 network istio --image registry.example/debug:latest
```

The command grants read-only access and `pods/portforward` permissions only, with no Istio configuration mutation rights:

- In `--target-namespace`: `pods` (`get`, `list`) and `pods/portforward` (`create`) for `istioctl proxy-config` commands.
- In `--istio-namespace` (defaults to `d8-istio`): additionally `serviceaccounts` (`get`) and `serviceaccounts/token` (`create`), which `istioctl` needs to authenticate RPC calls to `istiod` (for example, `istioctl proxy-status` and `istioctl remote-clusters`).

{% endtab %}
{% tab "Manually via d8 k" %}

If `d8 network istio` is not available or you prefer managing RBAC manifests explicitly, create a dedicated ServiceAccount and grant it permissions for the target namespaces. For example, the following manifest grants the minimum permissions required to run `istioctl proxy-config` for Pods in a single application namespace:

```yaml
apiVersion: v1
kind: ServiceAccount
metadata:
  name: istioctl-debug
  namespace: <debug-namespace>
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: istioctl-debug
  namespace: <target-namespace>
rules:
  - apiGroups: [""]
    resources:
      - pods
    verbs:
      - get
      - list
  - apiGroups: [""]
    resources:
      - pods/portforward
    verbs:
      - create
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: istioctl-debug
  namespace: <target-namespace>
subjects:
  - kind: ServiceAccount
    name: istioctl-debug
    namespace: <debug-namespace>
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: istioctl-debug
```

Replace `<debug-namespace>` with the namespace where the temporary debug Pod will be created, and `<target-namespace>` with the namespace of the application Pod you want to inspect. Create the Role and RoleBinding resources for every target namespace where `istioctl` must access Pods. To also run commands that query `istiod` (`istioctl proxy-status`, `istioctl remote-clusters`), grant equivalent access in the `d8-istio` namespace and add `serviceaccounts` (`get`) and `serviceaccounts/token` (`create`) to its Role.

This RBAC manifest (as well as the RBAC created by `d8 network istio`) is intended for commands that address a Pod directly, such as `<pod-name>.<target-namespace>`. If you use typed resource names such as `deployment/<name>`, grant additional read access to those resource types so `istioctl` can resolve them to Pods.

{% alert level="warning" %}
Creating Pods in system namespaces such as `d8-system` and using system ServiceAccounts such as `deckhouse` usually requires the `cluster-admin` level of privileges. Use a dedicated ServiceAccount with the minimum required permissions instead.
{% endalert %}

Start a temporary debug Pod with the built-in debug image:

```shell
IMG="$(d8 k -n d8-system get cm debug-container -o jsonpath='{.data.image}')"

d8 k -n <debug-namespace> run istioctl-debug \
  --rm -it \
  --restart=Never \
  --image="$IMG" \
  --overrides='{"spec":{"serviceAccountName":"istioctl-debug","automountServiceAccountToken":true}}' \
  -- bash
```

{% endtab %}
{% endtabs %}

#### Selecting the istioctl version

Inside the debug container, select the minor Istio version matching the target control-plane revision:

```shell
export ISTIOCTL_VERSION=1.29
```

Available values are `1.25`, `1.27`, and `1.29` (revision-style names such as `v1x29` are also accepted). The `istioctl` wrapper automatically generates a temporary kubeconfig from the Pod's ServiceAccount token and invokes the matching binary. If kubeconfig is already configured, you can also run a versioned binary directly: `istioctl-1.25`, `istioctl-1.27`, or `istioctl-1.29`.

{% alert level="info" %}
Each `istioctl` binary in Deckhouse Platform is built with `d8-istio` as the default system namespace and pinned to its control-plane revision (`v1x25`, `v1x27`, or `v1x29`). You do not need to pass `-i d8-istio` or `--revision`. To inspect another revision in the cluster, switch `ISTIOCTL_VERSION`.
{% endalert %}

### What you can inspect with istioctl

The table below lists the checks you can perform with `istioctl`:

| Goal | Command | What it reveals | Covered by `d8 network istio` RBAC |
|---|---|---|---|
| Sidecar sync status | `istioctl ps` (`proxy-status`) | Which Pods are connected to `istiod`, whether xDS config is synchronized, and which proxy version is running | Yes |
| Pod Envoy configuration | `istioctl pc <subcommand>` (`proxy-config`) | Live listeners, routes, clusters, endpoints, and mTLS certificates of a specific sidecar | Yes |
| Envoy debug logging | `istioctl pc log` | Temporarily increase log verbosity for specific Envoy loggers (`rbac`, `router`, `http`) without restarting the Pod | Yes |
| Multicluster health | `istioctl remote-clusters` | Whether remote clusters are synchronized with `istiod` | Yes |
| Static manifest and mesh analysis | `istioctl analyze` | Errors and warnings in Istio and Kubernetes resources | No (requires extra read permissions) |

The `istioctl pc` commands require a target Pod with an injected `istio-proxy` sidecar. If the target Pod has no sidecar, Envoy admin port `15000` will not be available.

### Checking sidecar synchronization with the control plane (proxy-status)

If you applied a VirtualService, DestinationRule, or AuthorizationPolicy and traffic behavior did not change, start by checking xDS synchronization between `istiod` and sidecars:

```shell
istioctl ps
```

Example output:

<!-- markdownlint-disable MD031 -->
```console
NAME                                CLUSTER        CDS        LDS        EDS        RDS        ECDS         ISTIOD                           VERSION
checkout-7d9c8b4f6-x9k2m.shop       Kubernetes     SYNCED     SYNCED     SYNCED     SYNCED     NOT SENT     istiod-v1x29-5c9d8b7f6-q2w3e     1.29.6
payment-6b8f5c7d9-m4n7p.shop        Kubernetes     SYNCED     STALE      SYNCED     SYNCED     NOT SENT     istiod-v1x29-5c9d8b7f6-q2w3e     1.29.6
legacy-api-5f7c9d8b6-t4r5y.shop     Kubernetes     SYNCED     SYNCED     SYNCED     SYNCED     NOT SENT     istiod-v1x29-5c9d8b7f6-q2w3e     1.27.9
```
{: .nowrap-default }
<!-- markdownlint-enable MD031 -->

How to read the results:

- The `CDS` (Clusters), `LDS` (Listeners), `EDS` (Endpoints), `RDS` (Routes), and `ECDS` (Extension Configs) columns show delivery status for each xDS config type:
  - `SYNCED` — the sidecar acknowledged the latest configuration pushed by `istiod`.
  - `NOT SENT` — `istiod` has not sent this config type to the Pod (for example, `NOT SENT` in `ECDS` is normal when no `WasmPlugin` or custom extension configs apply).
  - `STALE` — `istiod` pushed an update, but Envoy did not acknowledge (or rejected) it. In the example above, `payment-6b8f5c7d9-m4n7p.shop` has `STALE` in `LDS`, meaning listener-level changes have not taken effect on that Pod.
- To see the exact diff between what `istiod` generated and what Envoy currently holds, pass the Pod name:

  ```shell
  istioctl ps payment-6b8f5c7d9-m4n7p.shop
  ```

  If the diff shows rejected configuration, inspect the `istio-proxy` container logs on that Pod and the `istiod` logs — they typically report the exact Envoy validation error (for example, a conflicting `EnvoyFilter` or invalid TLS setting).
- The `ISTIOD` and `VERSION` columns are useful during Istio upgrades: in the example above, `legacy-api-5f7c9d8b6-t4r5y.shop` is connected to `istiod-v1x29` while its sidecar is still running `1.27.9`, indicating the Pod needs a rollout.

### Inspecting Envoy routing, endpoints, and mTLS (proxy-config)

Inside Envoy, an outbound request flows through `listener -> route -> cluster -> endpoint` (plus `secret` for mTLS). `istioctl pc` lets you inspect each stage on a specific Pod.

Consider a typical troubleshooting case: the `checkout` service in the `shop` namespace calls `payment.shop.svc.cluster.local:8080`, and some requests fail with `503` or hit the wrong subset.

#### 1. Checking routes and clusters (routes, clusters)

Inspect which route and upstream cluster Envoy selected for port `8080`:

```shell
istioctl pc routes checkout-7d9c8b4f6-x9k2m.shop --name 8080
```

Example output:

<!-- markdownlint-disable MD031 -->
```console
NAME     VHOST NAME                               DOMAINS                                 MATCH     VIRTUAL SERVICE
8080     payment.shop.svc.cluster.local:8080      payment, payment.shop + 1 more...       /*        payment-routing.shop
```
{: .nowrap-default }
<!-- markdownlint-enable MD031 -->

Then check the corresponding Envoy clusters:

```shell
istioctl pc clusters checkout-7d9c8b4f6-x9k2m.shop --fqdn payment.shop.svc.cluster.local
```

Example output:

<!-- markdownlint-disable MD031 -->
```console
SERVICE FQDN                       PORT     SUBSET     DIRECTION     TYPE     DESTINATION RULE
payment.shop.svc.cluster.local     8080     -          outbound      EDS      payment-cb.shop
payment.shop.svc.cluster.local     8080     v1         outbound      EDS      payment-cb.shop
payment.shop.svc.cluster.local     8080     v2         outbound      EDS      payment-cb.shop
```
{: .nowrap-default }
<!-- markdownlint-enable MD031 -->

How to read the results:

- In `routes`, the `VIRTUAL SERVICE` column confirms that `payment-routing.shop` is actually present in `checkout`'s route table. If the column is empty or the route is missing, check `hosts` in the VirtualService, `exportTo`, and any `Sidecar.egress` restrictions.
- In `clusters`, `DESTINATION RULE` confirms that `payment-cb.shop` is applied and subsets `v1` and `v2` exist. If the target `SUBSET` is missing, requests routed to it fail with `503` (`NR` — `no_route` or `UH` — `no_healthy_upstream`).
- If querying without `--fqdn` does not show the target service and traffic falls into `BlackHoleCluster` or `PassthroughCluster`, the destination is unknown to the mesh (missing Service or ServiceEntry, or hidden by a Sidecar resource).

#### 2. Checking backend health (endpoints)

List the concrete Pod IPs and their health state as seen by Envoy:

```shell
istioctl pc endpoints checkout-7d9c8b4f6-x9k2m.shop \
  --cluster "outbound|8080|v1|payment.shop.svc.cluster.local"
```

Example output:

<!-- markdownlint-disable MD031 -->
```console
ENDPOINT             STATUS      OUTLIER CHECK     CLUSTER
10.111.12.41:8080    HEALTHY     OK                outbound|8080|v1|payment.shop.svc.cluster.local
10.111.12.42:8080    HEALTHY     FAILED            outbound|8080|v1|payment.shop.svc.cluster.local
```
{: .nowrap-default }
<!-- markdownlint-enable MD031 -->

How to read the results:

- `STATUS: HEALTHY` and `OUTLIER CHECK: OK` for `10.111.12.41:8080` — Envoy routes traffic to this endpoint normally.
- `OUTLIER CHECK: FAILED` for `10.111.12.42:8080` — even though Kubernetes still reports the Pod as `Ready`, Envoy's circuit breaker (`outlierDetection` in DestinationRule) temporarily ejected this endpoint after consecutive 5xx errors or timeouts. If all endpoints become `FAILED`, callers receive `503 UH` (`no healthy upstream`).
- If the output is empty for a subset cluster (`v1`), verify that labels in `DestinationRule.spec.subsets` match the Pod labels and that Kubernetes EndpointSlice contains ready addresses.

#### 3. Checking mTLS certificates (secret)

When diagnosing TLS handshake failures (`503 UF`, `reset reason: connection failure`), inspect the certificates loaded in the sidecar:

```shell
istioctl pc secret checkout-7d9c8b4f6-x9k2m.shop
```

Example output:

<!-- markdownlint-disable MD031 -->
```console
RESOURCE NAME     TYPE           STATUS     VALID CERT     SERIAL NUMBER        NOT AFTER                NOT BEFORE
default           Cert Chain     ACTIVE     true           1000000000000001     2026-12-09T10:15:00Z     2026-12-08T10:13:00Z
ROOTCA            CA             ACTIVE     true           1000000000000000     2036-12-05T10:00:00Z     2026-12-08T10:00:00Z
```
{: .nowrap-default }
<!-- markdownlint-enable MD031 -->

How to read the results:

- Verify that both `default` (the workload certificate) and `ROOTCA` (the mesh root certificate) show `STATUS: ACTIVE`, `VALID CERT: true`, and a valid expiration timestamp in `NOT AFTER`.
- If `default` is missing or expired, the sidecar failed to obtain or rotate its certificate from `istiod` — check connectivity to `istiod` and `istio-proxy` logs.
- In federation, multicluster, or custom CA setups, compare `ROOTCA` `SERIAL NUMBER` and `NOT AFTER` between client and server Pods to make sure both trust the same certificate chain.

#### 4. JSON inspection and temporary debug logging (log)

When table output is not detailed enough (for example, to inspect exact timeouts, retry policies, TLS settings, or RBAC filter rules), request JSON output or a full config dump:

Detailed configuration of a specific cluster (timeouts, outlierDetection, TLS):

```shell
istioctl pc cluster checkout-7d9c8b4f6-x9k2m.shop \
  --fqdn payment.shop.svc.cluster.local -o json
```

Full Envoy configuration dump (listeners, routes, clusters, endpoints, bootstrap):

```shell
istioctl pc all checkout-7d9c8b4f6-x9k2m.shop
```

To troubleshoot authorization denials (`403 RBAC: access denied`) or unexpected routing decisions without restarting the Pod, temporarily raise the log level of specific Envoy loggers:

Enable debug logging for RBAC and routing on the target Pod:

```shell
istioctl pc log payment-6b8f5c7d9-m4n7p.shop --level rbac:debug,router:debug
```

Restore the default log level after debugging:

```shell
istioctl pc log payment-6b8f5c7d9-m4n7p.shop --level warning
```

With `rbac:debug` enabled, the `istio-proxy` container logs (use `d8 k -n shop logs payment-6b8f5c7d9-m4n7p -c istio-proxy`) show the exact denial reason, including which AuthorizationPolicy matched and which client attributes (principal, headers, path) were evaluated.

### Multicluster checks (remote-clusters) and configuration analysis (analyze)

In a multicluster setup, `istioctl remote-clusters` (covered by the RBAC that `d8 network istio` creates) shows whether remote clusters are connected to `istiod` and their access secrets are synchronized:

```shell
istioctl remote-clusters
```

If a remote cluster is not in the `synced` state, check its remote access Secret and network connectivity from `istiod` to the remote cluster's API server.

To statically validate Istio manifests and detect configuration issues (such as a VirtualService referencing a nonexistent subset, conflicting Gateway resources, or misconfigured injection labels), use `istioctl analyze`:

```shell
istioctl analyze -n <target-namespace>
```

Example output:

```text
Warning [IST0101] (VirtualService shop/payment-routing) Referenced host+subset in destinationrule not found: "payment.shop.svc.cluster.local+v3"
```

This warning pinpoints a routing misconfiguration immediately: VirtualService `shop/payment-routing` routes to `subset: v3`, which is not defined in the DestinationRule for `payment.shop.svc.cluster.local`.

{% alert level="warning" %}
Neither `d8 network istio` nor the minimal RBAC manifest above is enough to run `istioctl analyze` or `istioctl analyze -A`. These commands require additional read-only access to namespaces and to the Kubernetes and Istio resources covered by the analyzers. Grant such access separately according to your security policy.

In Ultimate/EE, periodic automated configuration analysis with Prometheus metrics and Grafana dashboards is also available via the [`configAnalysis.enabled`](configuration.html#parameters-configanalysis-enabled) parameter.
{% endalert %}

## CNIPlugin application traffic redirection mode restrictions

The restriction described below applies only to regular sidecars, which Istio 1.25 injects by default. A [native sidecar](./#native-sidecars) starts before the application init containers, so their traffic goes through the mesh like the rest of the Pod's traffic.

Unlike the `InitContainer` mode, the redirection setting is done at the moment of Pod creating, not at the moment of triggering the `istio-init` init container. This means that application init containers will not be able to interact with other services because all traffic will be redirected to the `istio-proxy` sidecar container, which is not yet running. Workarounds:

* Run the application init container from the user with uid `1337`. Requests from this user are not intercepted under Istio control.
* Exclude a service IP address or port from Istio control using the `traffic.sidecar.istio.io/excludeOutboundIPRanges` or `traffic.sidecar.istio.io/excludeOutboundPorts` annotations.

{% alert level="warning" %}
Each of the workarounds removes traffic from Istio's control and disables encryption between application services.

UID `1337` is reserved by Istio for the `istio-proxy` sidecar container. Do not run application containers with this UID — their traffic bypasses Istio entirely (no routing rules, mTLS, or telemetry). Use UID `1337` only in init containers when network requests are required before the sidecar is ready.
{% endalert %}

## Upgrading Istio

### Upgrading Istio control-plane

* Deckhouse Platform allows you to install different control-plane versions simultaneously:
  * A single global version to handle namespaces or Pods with indifferent version (namespace label `istio-injection: enabled`). It is configured by the [globalVersion](configuration.html#parameters-globalversion) parameter.
  * Additional versions handle namespaces or Pods with explicitly configured versions (`istio.io/rev: v1x25` label for namespace or Pod). They are configured by the [`additionalVersions`](configuration.html#parameters-additionalversions) parameter. The `istio.io/rev` label on a Pod is taken into account only if its namespace has neither the `istio-injection` nor the `istio.io/rev` label.
* Istio declares backward compatibility between data-plane and control-plane in the range of two minor versions:
![Istio data-plane and control-plane compatibility](images/istio-extended-support.png)
* Upgrade algorithm (for example, from `1.25` to `1.27`):
  * Configure the target version in the [additionalVersions](configuration.html#parameters-additionalversions) parameter (`additionalVersions: ["1.27"]`).
* Wait for the corresponding pod `istiod-v1x27-xxx-yyy` to appear in the `d8-istio` namespace.
* For every application namespace with Istio enabled:
  * Change the `istio-injection: enabled` label to `istio.io/rev: v1x27`.
  * Recreate the Pods in the namespace one at a time while monitoring application health.
* Reconfigure `globalVersion` to `1.27` and remove the `additionalVersions` configuration.
* Make sure, the old `istiod` pod has gone.
* Change application namespace labels to `istio-injection: enabled`.

To find all Pods with the old Istio revision (version 1.25 in this example), execute the command:

```shell
d8 k get pods -A -o json | jq --arg revision "v1x25" \
  '.items[] | select(.metadata.annotations."sidecar.istio.io/status" // "{}" | fromjson |
   .revision == $revision) | .metadata.namespace + "/" + .metadata.name'
```

<span id="auto-upgrading-istio-data-plane"></span>

### Auto upgrading istio data-plane

{% alert level="warning" %}Available in Enterprise Edition and Deckhouse Platform Ultimate only.{% endalert %}

To automate istio-sidecar upgrading, set a label `istio.deckhouse.io/auto-upgrade="true"` on the application `Namespace` or on the individual resources — `Deployment`, `DaemonSet` or `StatefulSet`.

Automatic upgrading is triggered when the current data-plane version of a Pod with an istio-sidecar differs from the desired version. Adding a version to the [`additionalVersions`](configuration.html#parameters-additionalversions) parameter does not restart application Pods by itself. A mismatch usually appears in the following cases:

* The [`globalVersion`](configuration.html#parameters-globalversion) parameter changed for a namespace that uses the global Istio version (`istio-injection=enabled` or `istio.io/rev=default`).
* The `istio.io/rev` label changed on a Namespace, or on a Pod in a namespace without the `istio-injection` and `istio.io/rev` labels.
* The patch version of the installed control plane was updated.

Before restarting a workload, the module checks that the corresponding control plane is installed and ready. Then the module adds or updates the `istio.deckhouse.io/full-version` annotation in `spec.template.metadata.annotations`, and Kubernetes performs a regular rollout. Within the same namespace, the module does not start upgrading the next workload until the previously upgraded workload is ready.

The `istio.deckhouse.io/auto-upgrade="true"` label must be set on the same entity that defines Istio usage for the workload:

* If injection is enabled at the namespace level with `istio-injection=enabled`, `istio.io/rev=<REVISION>`, or `istio.io/rev=default`, you can set `istio.deckhouse.io/auto-upgrade="true"` on the same Namespace.
* If sidecar injection is enabled at the workload or pod template level, for example with `sidecar.istio.io/inject="true"`, set `istio.deckhouse.io/auto-upgrade="true"` on the corresponding Deployment, DaemonSet, or StatefulSet.
* A namespace with only the `istio.deckhouse.io/auto-upgrade="true"` label does not enable automatic upgrading for a workload if injection is configured only at the workload or pod template level.

Automatic upgrading is supported only for Deployment, DaemonSet, and StatefulSet resources. Job, CronJob, standalone Pod, and custom controllers, including Kruise `AdvancedDaemonSet`, are not handled. If an ingress controller is managed by an `AdvancedDaemonSet`, the `istio.deckhouse.io/auto-upgrade="true"` label on that resource is ignored. Upgrade such ingress controllers manually following the ["Istio control plane upgrade"](#upgrading-istio-control-plane) procedure and the ["Ingress NGINX integration"](#ingress-nginx) section.

Use the [`D8IstioDataPlaneVersionMismatch`](/products/kubernetes-platform/documentation/v1/reference/alerts.html#istio-d8istiodataplaneversionmismatch) alert to detect Pods whose patch data-plane version differs from the control plane version — the scenario that automatic upgrading addresses. The [`D8IstioActualDataPlaneVersionNotEqualDesired`](/products/kubernetes-platform/documentation/v1/reference/alerts.html#istio-d8istioactualdataplaneversionnotequaldesired) alert indicates a revision mismatch and usually requires changing namespace or Pod labels before sidecars can be updated.

{% alert level="warning" %}
Do not delete the old Istio control plane manually during an upgrade. The old `istiod` and related resources are removed automatically after there are no sidecars connected to the old revision left in the cluster. Manual deletion can break the regular upgrade automation.
{% endalert %}

## Customizing istio-proxy sidecar resource management

You can override the global istio-proxy sidecar resource limits for specific workloads by adding annotations to your application Pods.

### Supported annotations

Use these Pod annotations to customize sidecar resources:

| Annotation                          | Description                 | Example Value |
|-------------------------------------|-----------------------------|---------------|
| `sidecar.istio.io/proxyCPU`         | CPU request for sidecar     | `200m`        |
| `sidecar.istio.io/proxyCPULimit`    | CPU limit for sidecar       | `"1"`         |
| `sidecar.istio.io/proxyMemory`      | Memory request for sidecar  | `128Mi`       |
| `sidecar.istio.io/proxyMemoryLimit` | Memory limit for sidecar    | `512Mi`       |

### Configuration Examples

For Deployments:

```yaml
apiVersion: apps/v1
kind: Deployment
metadata:
# ...
spec:
  template:
    metadata:
      annotations:
          sidecar.istio.io/proxyCPU: 200m
          sidecar.istio.io/proxyCPULimit: "1"
          sidecar.istio.io/proxyMemory: 128Mi
          sidecar.istio.io/proxyMemoryLimit: 512Mi
# ... rest of your deployment spec
```

For ReplicaSets:

```yaml
apiVersion: apps/v1
kind: ReplicaSet
metadata:
# ...
spec:
  template:
    metadata:
      annotations:
          sidecar.istio.io/proxyCPU: 200m
          sidecar.istio.io/proxyCPULimit: "1"
          sidecar.istio.io/proxyMemory: 128Mi
          sidecar.istio.io/proxyMemoryLimit: 512Mi
# ... rest of your deployment spec
```

For Pod:

```yaml
apiVersion: v1
kind: Pod
metadata:
  annotations:
    sidecar.istio.io/proxyCPU: 200m
    sidecar.istio.io/proxyCPULimit: "1"
    sidecar.istio.io/proxyMemory: 128Mi
    sidecar.istio.io/proxyMemoryLimit: 512Mi
# ... rest of your pod spec
```

{% alert level="warning" %}All four parameters must be defined together - if you set any of these annotations, you must specify all four (`sidecar.istio.io/proxyCPU`, `sidecar.istio.io/proxyCPULimit`, `sidecar.istio.io/proxyMemory`, and `sidecar.istio.io/proxyMemoryLimit`).{% endalert %}

## Providing a custom CA via a Secret reference

Instead of pasting the CA certificate and key inline into the module configuration (via `ca.cert` and `ca.key`), you can reference an existing Secret with the [`ca.secretRef`](configuration.html#parameters-ca-secretref) parameter. This lets you issue the CA with any preferred tooling, for example, cert-manager (self-signed issuer, Vault issuer, etc.).

The referenced Secret may be in one of the following formats (auto-detected):

- a cert-manager `kubernetes.io/tls` Secret with the `tls.crt`, `tls.key` and `ca.crt` keys;
- a native Istio `cacerts` Secret with the `ca-cert.pem`, `ca-key.pem`, `cert-chain.pem` and `root-cert.pem` keys.

The signing certificate must be a CA certificate (`isCA: true` / `basicConstraints = CA:TRUE`) whose key matches it.

### Example: self-signed CA issued by cert-manager

```yaml
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: istio-ca
  namespace: my-pki
spec:
  secretName: istio-ca
  commonName: istiod-ca
  isCA: true
  usages:
    - digital signature
    - key encipherment
    - cert sign
  issuerRef:
    kind: Issuer
    name: selfsigned-issuer
```

### Example: intermediate CA issued by a Vault issuer

If you already run a HashiCorp Vault PKI, you can have cert-manager issue the Istio CA as an intermediate signed by your Vault root/intermediate. The resulting Secret has exactly the same layout and is auto-detected the same way — the only requirement is `isCA: true`.

```yaml
apiVersion: cert-manager.io/v1
kind: Issuer
metadata:
  name: vault-issuer
  namespace: my-pki
spec:
  vault:
    # Path of the intermediate PKI role that is allowed to issue CA certificates.
    path: pki_int/sign/istio-ca
    server: https://vault.example.com:8200
    # Vault must return the CA chain so that ca.crt contains the root.
    caBundle: <base64-encoded Vault CA bundle>
    auth:
      kubernetes:
        role: istio-ca-issuer
        mountPath: /v1/auth/kubernetes
        serviceAccountRef:
          name: cert-manager
---
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: istio-ca
  namespace: my-pki
spec:
  secretName: istio-ca
  commonName: istiod-ca
  # Mandatory: the issued certificate must itself be a CA so istiod can sign workload certs.
  isCA: true
  duration: 87600h    # 10y, adjust to your rotation policy
  usages:
    - digital signature
    - key encipherment
    - cert sign
    - crl sign
  issuerRef:
    kind: Issuer
    name: vault-issuer
```

{% alert level="warning" %}
The Vault PKI role must permit issuing CA certificates (`isCA`), and the issuer must return the CA chain so that `ca.crt` contains the Vault root. Otherwise the module cannot determine the root and the leaf validation will fail, hard-blocking the rollout.
{% endalert %}

Then reference the resulting Secret in the module configuration (identical for both examples above):

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: istio
spec:
  version: 3
  enabled: true
  settings:
    ca:
      secretRef:
        name: istio-ca
        namespace: my-pki
```

{% alert level="info" %}
If `namespace` is omitted, the Secret is looked up in the `d8-istio` namespace.
{% endalert %}

{% alert level="warning" %}
If the referenced Secret is missing or malformed on the first resolution of this `secretRef`, the module will not proceed until the issue is fixed. It will not silently fall back to a self-signed CA — or to any CA that was in use before this `secretRef` was configured — to avoid unexpectedly running on an unrelated CA.

If the same `secretRef` was already resolved successfully and later becomes unavailable or invalid (for example, it is briefly deleted during rotation, or its chain expires), the module keeps using that last successfully-resolved CA instead of hard-blocking. It never switches to a different CA on its own — it only reuses the exact material istiod is already running with — so an already-working mesh is not regressed while the source is fixed. Repointing `secretRef` to a different Secret counts as a first resolution: if that new Secret cannot be resolved, the module hard-blocks rather than keeping the previous CA.
{% endalert %}

{% alert level="info" %}
The referenced Secret is re-resolved on a 5-minute schedule, so changes to the source Secret may propagate with a delay.

When using an intermediate CA, keep the root stable across rotations. The module publishes `root-cert.pem` (the `ca.crt` trust anchor) as the webhook `caBundle` and as the workload trust root, while the signing (intermediate) certificate may change. Rotating the intermediate under a stable root is seamless; changing the root is a mesh-wide trust change and requires the old and new roots to overlap in the trust bundle during the transition.
{% endalert %}

### Reverting to a self-signed CA

Removing `ca.secretRef` (or inline `ca.cert`) from the module configuration does not switch the mesh back to an auto-generated self-signed CA on its own. The module intentionally keeps the last-published CA — stored in the `d8-istio/cacerts` Secret — so an already-working mesh is never rotated implicitly: rotating the mesh root breaks mTLS cluster-wide until every workload re-trusts the new root.

To deliberately return to a self-signed CA:

1. Remove the `ca.secretRef` (or `ca.cert`) configuration from the `istio` ModuleConfig.
2. Delete the module-owned `d8-istio/cacerts` Secret:

   ```shell
   d8 k -n d8-istio delete secret cacerts
   ```

3. Restart the Deckhouse pod so the module drops the last-published CA it holds in memory:

   ```shell
   d8 k -n d8-system rollout restart deployment deckhouse
   ```

{% alert level="warning" %}
This is a mesh-wide trust change and triggers a rollout: istiod republishes the new root as the webhook `caBundle` and workloads must re-trust it. Perform it during a maintenance window.
{% endalert %}
