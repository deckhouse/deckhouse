/*
Copyright 2026 Flant JSC

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

	 http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package template_tests

import (
	"crypto"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"

	constant "github.com/deckhouse/deckhouse/go_lib/registry/const"
	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	"github.com/tidwall/gjson"
	"gopkg.in/yaml.v3"

	v2pki "github.com/deckhouse/deckhouse/modules/038-registry/hooks/v2/pki"
	. "github.com/deckhouse/deckhouse/testing/helm"
	"github.com/deckhouse/deckhouse/testing/library/object_store"
)

// The discriminator is what keeps the two implementations from ever owning the
// image pull path at the same time, and it does so by deciding what is rendered
// at all. So both sides of it are asserted here: with it off, not a single object
// of the new implementation may appear.

const v2Disabled = `
internal:
  v2:
    enabled: false
`

// Values with no `v2` branch at all, before any hook has filled it. Templates must tolerate
// that instead of failing to render the whole module.
const v2Absent = `
internal: {}
`

const v2Enabled = `
internal:
  v2:
    enabled: true
    apiserverCert:
      ca: APISERVER-CA
      crt: APISERVER-CRT
      key: APISERVER-KEY
    bashibleConfig:
      agent:
        endpoint: 127.0.0.1:5001
        layout: '{"backends":[{"name":"Upstream","host":"registry.deckhouse.io"}]}'
      mode: Managed
      version: "abc123"
      imagesBase: registry.d8-system.svc:5001/system/deckhouse
      proxyEndpoints: []
      hosts:
        registry.d8-system.svc:5001:
          mirrors:
            - host: registry.d8-system.svc:5001
              scheme: https
    registryConfig:
      mode: Managed
      primary:
        upstream:
          scheme: HTTPS
          host: registry.deckhouse.io
          path: /deckhouse/ee
      storage:
        cache: true
        size: 50Gi
        garbageCollection:
          enabled: true
          schedule: "17 3 * * *"
    storageAddresses: ["10.0.0.1", "10.0.0.2"]
    pki:
      ca:
        cert: CA-CERT
        key: CA-KEY
      distribution:
        cert: DISTRIBUTION-CERT
        key: DISTRIBUTION-KEY
      auth:
        cert: AUTH-CERT
        key: AUTH-KEY
      token:
        cert: TOKEN-CERT
        key: TOKEN-KEY
      ingressClient:
        cert: INGRESS-CLIENT-CERT
        key: INGRESS-CLIENT-KEY
      httpSecret: HTTP-SECRET
      ro:
        name: registry-ro
        password: RO-PASSWORD
        passwordHash: RO-HASH
      sync:
        name: registry-sync
        password: SYNC-PASSWORD
        passwordHash: SYNC-HASH
      rw:
        name: registry-rw
        password: RW-PASSWORD
        passwordHash: RW-HASH
      pods:
        name: registry-pods
        password: PODS-PASSWORD
        passwordHash: PODS-HASH
`

// v2AirGapPublished is v2AirGap with the publication fields of the previous schema filled in — the
// three an operator could already set before this model existed.
const v2AirGapPublished = `
whitelistSourceRanges: ["10.0.0.0/10", "192.168.0.0/16"]
ingressClass: registry-ingress
https:
  mode: CustomCertificate
` + v2AirGapBody

const v2AirGap = `
whitelistSourceRanges: ["10.0.0.0/10", "192.168.0.0/16"]
` + v2AirGapBody

const v2AirGapBody = `
internal:
  v2:
    enabled: true
    registryConfig:
      mode: Managed
      storage:
        cache: true
        size: 50Gi
    storageAddresses: ["10.0.0.1", "10.0.0.2"]
    pki:
      ca:
        cert: CA-CERT
        key: CA-KEY
      distribution:
        cert: DISTRIBUTION-CERT
        key: DISTRIBUTION-KEY
      auth:
        cert: AUTH-CERT
        key: AUTH-KEY
      token:
        cert: TOKEN-CERT
        key: TOKEN-KEY
      ingressClient:
        cert: INGRESS-CLIENT-CERT
        key: INGRESS-CLIENT-KEY
      httpSecret: HTTP-SECRET
      ro:
        name: registry-ro
        password: RO-PASSWORD
        passwordHash: RO-HASH
      sync:
        name: registry-sync
        password: SYNC-PASSWORD
        passwordHash: SYNC-HASH
      rw:
        name: registry-rw
        password: RW-PASSWORD
        passwordHash: RW-HASH
      pods:
        name: registry-pods
        password: PODS-PASSWORD
        passwordHash: PODS-HASH
`

// The module at its default. `enabled` is the switch discriminator — this implementation
// owns the cluster rather than the previous one — and it says nothing about the module
// having been asked to manage anything. The hook still generates the PKI and publishes a
// resolved config, so these values are what a brand-new cluster actually has.
// A drain: the user has asked for `Unmanaged`, and workloads that have not been re-rendered
// yet still name the in-cluster registry, so the module keeps serving it. What the values look
// like is the point — the resolved mode says `Managed`, because serving is what `Managed`
// means, and every template gates on it without knowing a drain exists.
const v2Draining = v2Enabled + `
    drain:
      active: true
      references: 3
      startedAt: "2026-08-21T11:21:52Z"
      config:
        mode: Managed
        primary:
          upstream:
            scheme: HTTPS
            host: registry.deckhouse.io
            path: /deckhouse/ee
        storage:
          cache: true
          size: 50Gi
`

const v2EnabledUnmanaged = `
internal:
  v2:
    enabled: true
    registryConfig:
      mode: Unmanaged
    pki:
      ca:
        cert: CA-CERT
        key: CA-KEY
      distribution:
        cert: DISTRIBUTION-CERT
        key: DISTRIBUTION-KEY
      auth:
        cert: AUTH-CERT
        key: AUTH-KEY
      token:
        cert: TOKEN-CERT
        key: TOKEN-KEY
      ingressClient:
        cert: INGRESS-CLIENT-CERT
        key: INGRESS-CLIENT-KEY
      httpSecret: HTTP-SECRET
      ro:
        name: registry-ro
        password: RO-PASSWORD
        passwordHash: RO-HASH
      sync:
        name: registry-sync
        password: SYNC-PASSWORD
        passwordHash: SYNC-HASH
      rw:
        name: registry-rw
        password: RW-PASSWORD
        passwordHash: RW-HASH
      pods:
        name: registry-pods
        password: PODS-PASSWORD
        passwordHash: PODS-HASH
`

// Managed with the cache turned off: the node agent owns the pull path, and nothing is
// cached. The storage must not appear anywhere.
const v2ManagedNoCache = `
internal:
  v2:
    enabled: true
    apiserverCert:
      ca: APISERVER-CA
      crt: APISERVER-CRT
      key: APISERVER-KEY
    registryConfig:
      mode: Managed
      primary:
        upstream:
          scheme: HTTPS
          host: registry.deckhouse.io
          path: /deckhouse/ee
      storage:
        cache: false
    proxyUpstream:
      host: registry.deckhouse.io
      path: /deckhouse/ee
      scheme: https
    pki:
      ca:
        cert: CA-CERT
        key: CA-KEY
      distribution:
        cert: DISTRIBUTION-CERT
        key: DISTRIBUTION-KEY
      auth:
        cert: AUTH-CERT
        key: AUTH-KEY
      token:
        cert: TOKEN-CERT
        key: TOKEN-KEY
      ingressClient:
        cert: INGRESS-CLIENT-CERT
        key: INGRESS-CLIENT-KEY
      httpSecret: HTTP-SECRET
      ro:
        name: registry-ro
        password: RO-PASSWORD
        passwordHash: RO-HASH
      sync:
        name: registry-sync
        password: SYNC-PASSWORD
        passwordHash: SYNC-HASH
      rw:
        name: registry-rw
        password: RW-PASSWORD
        passwordHash: RW-HASH
      pods:
        name: registry-pods
        password: PODS-PASSWORD
        passwordHash: PODS-HASH
`

// A cluster on its first converge: this module has weight 38 and cert-manager 101, so
// cert-manager is not enabled yet and the https mode is the default CertManager. The
// ingress helpers refuse that combination, and they refuse it by failing the render.
const globalValuesBeforeCertManager = `
clusterIsBootstrapped: false
enabledModules: ["vertical-pod-autoscaler", "registry"]
modules:
  https:
    mode: CertManager
  publicDomainTemplate: "%s.example.com"
  placement: {}
discovery:
  d8SpecificNodeCountByRole:
    system: 1
    master: 1
`

var _ = Describe("Module :: registry :: helm template :: v2 controller", func() {
	f := SetupHelmConfig(``)

	renderWith := func(registryValues string) {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("registry", registryValues)
		f.HelmRender()
	}

	Context("discriminator off", func() {
		BeforeEach(func() { renderWith(v2Disabled) })

		It("renders nothing of the new implementation", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			Expect(f.KubernetesResource("Deployment", "d8-system", "registry-controller").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("ServiceAccount", "d8-system", "registry-controller").Exists()).To(BeFalse())
			Expect(f.KubernetesGlobalResource("ClusterRole", "d8:registry:controller").Exists()).To(BeFalse())
			Expect(f.KubernetesGlobalResource("ClusterRole", "d8:registry:agent").Exists()).To(BeFalse())
		})
	})

	Context("v2 branch absent from internal values", func() {
		BeforeEach(func() { renderWith(v2Absent) })

		It("renders without error and without the new implementation", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(f.KubernetesResource("Deployment", "d8-system", "registry-controller").Exists()).To(BeFalse())
		})
	})

	Context("discriminator on", func() {
		BeforeEach(func() { renderWith(v2Enabled) })

		It("renders the controller Deployment on the master nodes", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			deployment := f.KubernetesResource("Deployment", "d8-system", "registry-controller")
			Expect(deployment.Exists()).To(BeTrue())
			Expect(deployment.Field("spec.template.spec.serviceAccountName").String()).To(Equal("registry-controller"))
			// The storage lives on the master nodes, and so does the controller that
			// drives it.
			Expect(deployment.Field("spec.template.spec.nodeSelector").String()).
				To(ContainSubstring("node-role.deckhouse.io/control-plane"))

			container := deployment.Field("spec.template.spec.containers.0")
			Expect(container.Get("name").String()).To(Equal("registry-controller"))
			// No --leader-elect: election is not optional and the binary has no switch for it.
			// The manifest used to pass `false` on a non-HA cluster, which the binary ignored —
			// a control that described the opposite of what ran.
			Expect(container.Get("args").String()).ShouldNot(ContainSubstring("leader-elect"))
			Expect(container.Get("securityContext.readOnlyRootFilesystem").Bool()).To(BeTrue())
			// POD_NAMESPACE scopes the leader election lease; without it the manager
			// would try to elect in the wrong namespace.
			Expect(container.Get("env.0.name").String()).To(Equal("POD_NAMESPACE"))
		})

		It("serves the images of the cache as registry.deckhouse.io through an APIService", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			apiService := f.KubernetesGlobalResource("APIService", "v1alpha1.registry.deckhouse.io")
			Expect(apiService.Exists()).To(BeTrue())
			Expect(apiService.Field("spec.group").String()).To(Equal("registry.deckhouse.io"))
			Expect(apiService.Field("spec.service.name").String()).To(Equal("registry-controller"))
			Expect(apiService.Field("spec.caBundle").String()).To(Equal(base64.StdEncoding.EncodeToString([]byte("APISERVER-CA"))))

			service := f.KubernetesResource("Service", "d8-system", "registry-controller")
			Expect(service.Exists()).To(BeTrue())
			Expect(service.Field("spec.selector.app").String()).To(Equal("registry-controller"))
			Expect(service.Field("spec.ports.0.targetPort").String()).To(Equal("apiserver"))

			secret := f.KubernetesResource("Secret", "d8-system", "registry-controller-apiserver-tls")
			Expect(secret.Exists()).To(BeTrue())

			deployment := f.KubernetesResource("Deployment", "d8-system", "registry-controller")
			container := deployment.Field("spec.template.spec.containers.0")
			Expect(container.Get("ports").String()).To(ContainSubstring(`"name":"apiserver"`))
			Expect(container.Get("volumeMounts").String()).To(ContainSubstring("/etc/registry-controller/apiserver"))
			Expect(deployment.Field("spec.template.spec.volumes").String()).To(ContainSubstring("registry-controller-apiserver-tls"))

			// Delegated authentication and authorization.
			Expect(f.KubernetesGlobalResource("ClusterRoleBinding", "d8:registry:controller:auth-delegator").
				Field("roleRef.name").String()).To(Equal("system:auth-delegator"))
			Expect(f.KubernetesResource("RoleBinding", "kube-system", "d8:registry:controller:extension-apiserver-authentication-reader").
				Exists()).To(BeTrue())
			// And the index of each replica, through the storage pods' proxy.
			Expect(f.KubernetesResource("Role", "d8-system", "registry:controller").Field("rules").String()).
				To(ContainSubstring("statefulsets/images"))
		})

		It("grants the controller its own resources and the nodes theirs", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			Expect(f.KubernetesResource("ServiceAccount", "d8-system", "registry-controller").Exists()).To(BeTrue())

			controllerRole := f.KubernetesGlobalResource("ClusterRole", "d8:registry:controller")
			Expect(controllerRole.Exists()).To(BeTrue())
			controllerVerbs := grantedVerbs(controllerRole)
			Expect(controllerVerbs["registryconfigs/sensitive"]).To(ConsistOf("get", "list", "watch", "patch"))
			Expect(controllerVerbs["registryupstreams/sensitive"]).To(ConsistOf("get", "list", "watch", "patch"))
			// The controller may only write the status of the objects other writers
			// own, never their spec.
			Expect(controllerRole.Field("rules").String()).To(ContainSubstring("registryconfigs/status"))
			Expect(controllerRole.Field("rules").String()).To(ContainSubstring("registryupstreams/status"))

			// The agent authenticates with the kubelet's kubeconfig, so the binding
			// is to the system:nodes group rather than to a ServiceAccount.
			agentBinding := f.KubernetesGlobalResource("ClusterRoleBinding", "d8:registry:agent")
			Expect(agentBinding.Exists()).To(BeTrue())
			Expect(agentBinding.Field("subjects").String()).To(ContainSubstring("system:nodes"))

			// And to that group alone. The bootstrap group was listed here and in the
			// Role below on the reasoning that a node reads its layout before the
			// kubelet has an identity; the agent has no code path that opens the
			// bootstrap kubeconfig, so all the grant ever did was make a leaked
			// bootstrap token a reader of every registry credential in the cluster.
			secretBinding := f.KubernetesResource("RoleBinding", "d8-system", "registry:agent")
			Expect(secretBinding.Exists()).To(BeTrue())
			Expect(secretBinding.Field("subjects").String()).To(ContainSubstring("system:nodes"))
			for _, binding := range []string{
				agentBinding.Field("subjects").String(),
				secretBinding.Field("subjects").String(),
			} {
				Expect(binding).ShouldNot(ContainSubstring("bootstrappers"))
			}

			// The credentials themselves stay named down to the one object, which is
			// what keeps the grant above from being a grant over every secret a node
			// might want.
			secretRole := f.KubernetesResource("Role", "d8-system", "registry:agent")
			Expect(secretRole.Exists()).To(BeTrue())
			Expect(secretRole.Field("rules").String()).To(ContainSubstring("registry-resolved-auth"))
			Expect(secretRole.Field("rules").String()).ShouldNot(ContainSubstring("list"))

			// Leader election is namespaced, so it must be a Role and not part of the
			// ClusterRole.
			Expect(f.KubernetesResource("Role", "d8-system", "registry:controller").
				Field("rules").String()).To(ContainSubstring("leases"))
			// Quoted, so the resource is matched and not every name that ends in it: the
			// controller reads deckhousereleases cluster-wide.
			Expect(controllerRole.Field("rules").String()).ShouldNot(ContainSubstring(`"leases"`))
		})

		// The grant above is cluster-wide because RegistryNode is cluster-scoped and RBAC cannot
		// narrow a verb to "this node's own object". Every kubelet in the cluster therefore holds
		// update on every RegistryNode's status — and that status is what decides, cluster-wide,
		// whether image references may name the in-cluster registry: the hook publishes the address
		// once every node reports the layout applied, and never takes it back.
		//
		// So one node could report on behalf of all the others and move the whole cluster onto an
		// address the other nodes have not been configured for, permanently. This policy is the
		// compensating control, the same one node-manager uses for NodeConfig, and it is what makes
		// a node's report a statement about itself.
		It("lets a node write its own RegistryNode and no other", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			policy := f.KubernetesGlobalResource("ValidatingAdmissionPolicy",
				"registrynodes-own-node-only.deckhouse.io")
			Expect(policy.Exists()).To(BeTrue())

			// Covering the subresources too: status is the write surface that matters, and a verb
			// added to the agent's role later must not open a door the policy never looked at.
			rules := policy.Field("spec.matchConstraints.resourceRules").String()
			Expect(rules).To(ContainSubstring("registrynodes"))
			Expect(rules).To(ContainSubstring("registrynodes/*"))
			Expect(rules).To(ContainSubstring("CREATE"))
			Expect(rules).To(ContainSubstring("UPDATE"))
			Expect(rules).To(ContainSubstring("DELETE"))

			// Only kubelets are constrained: the controller and Deckhouse write every node's
			// object by design and are not in that group.
			Expect(policy.Field("spec.matchConditions").String()).To(ContainSubstring("system:nodes"))
			// A compensating control that fails open compensates for nothing.
			Expect(policy.Field("spec.failurePolicy").String()).To(Equal("Fail"))

			// The object is named after its node, so the caller's identity is what it is checked
			// against — on DELETE off the request, since there is no object to read.
			Expect(policy.Field("spec.validations").String()).
				To(ContainSubstring("request.userInfo.username == variables.owner"))
			owner := policy.Field("spec.variables").String()
			Expect(owner).To(ContainSubstring("system:node:"))
			Expect(owner).To(ContainSubstring("object.metadata.name"))
			Expect(owner).To(ContainSubstring("request.name"))

			binding := f.KubernetesGlobalResource("ValidatingAdmissionPolicyBinding",
				"registrynodes-own-node-only.deckhouse.io")
			Expect(binding.Exists()).To(BeTrue())
			Expect(binding.Field("spec.policyName").String()).
				To(Equal("registrynodes-own-node-only.deckhouse.io"))
			// Audit alone would leave the grant unnarrowed.
			Expect(binding.Field("spec.validationActions").String()).To(ContainSubstring("Deny"))
		})
	})

	// The policy exists for exactly as long as the grant it narrows, and the grant is rendered
	// under the implementation discriminator: a policy left behind would refuse writes nothing
	// makes, and a policy missing while the grant stands is the hole itself.
	Context("discriminator off", func() {
		BeforeEach(func() { renderWith(v2Disabled) })

		It("renders neither the grant nor the policy that narrows it", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(f.KubernetesGlobalResource("ClusterRole", "d8:registry:agent").Exists()).To(BeFalse())
			Expect(f.KubernetesGlobalResource("ValidatingAdmissionPolicy",
				"registrynodes-own-node-only.deckhouse.io").Exists()).To(BeFalse())
		})
	})
})

var _ = Describe("Module :: registry :: helm template :: v2 storage", func() {
	f := SetupHelmConfig(``)

	renderWith := func(registryValues string) {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("registry", registryValues)
		f.HelmRender()
	}

	Context("discriminator off", func() {
		BeforeEach(func() { renderWith(v2Disabled) })

		It("renders no storage at all", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			Expect(f.KubernetesResource("StatefulSet", "d8-system", "registry-storage").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("DaemonSet", "d8-system", "registry-storage-image-holder").Exists()).To(BeFalse())
			// The endpoint every image reference in the cluster is built from must not
			// appear while the legacy implementation still owns it.
			Expect(f.KubernetesResource("Service", "d8-system", "registry").Exists()).To(BeFalse())
		})
	})

	Context("discriminator on", func() {
		BeforeEach(func() { renderWith(v2Enabled) })

		// One registry, two listeners: the address the cluster pulls through and the address a push
		// lands on. It used to be two containers over one data directory, which needed two rendered
		// configurations that must not be swapped — mount the wrong one and that container crash-loops
		// waiting for a file nobody can put there, while every other container in the pod reports
		// ready.
		It("serves the write endpoint from the same container as the cache", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			set := f.KubernetesResource("StatefulSet", "d8-system", "registry-storage")
			Expect(set.Exists()).To(BeTrue())

			var ports []string
			var mounts []string
			for _, c := range set.Field("spec.template.spec.containers").Array() {
				if c.Get("name").String() != "distribution" {
					continue
				}
				for _, port := range c.Get("ports").Array() {
					ports = append(ports, port.Get("name").String())
				}
				for _, mount := range c.Get("volumeMounts").Array() {
					mounts = append(mounts, mount.Get("mountPath").String())
				}
			}

			Expect(ports).To(ConsistOf("registry", "registry-push"),
				"the cache and the write endpoint are two listeners of one process")
			Expect(mounts).To(ContainElement("/config"),
				"and they are configured by one file, so neither can drift from the other")

			// Nothing left of the second container: a stale volume would be a directory nobody writes
			// and a reader nobody starts.
			for _, volume := range set.Field("spec.template.spec.volumes").Array() {
				Expect(volume.Get("name").String()).ToNot(Equal("config-push"))
			}
		})

		It("renders the storage on the master nodes", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			set := f.KubernetesResource("StatefulSet", "d8-system", "registry-storage")
			Expect(set.Exists()).To(BeTrue())
			Expect(set.Field("spec.serviceName").String()).To(Equal("registry"))
			Expect(set.Field("spec.template.spec.nodeSelector").String()).
				To(ContainSubstring("node-role.deckhouse.io/control-plane"))

			// The syncer signals the registry process to make it re-read its
			// configuration, which needs a shared process namespace. Without this the
			// whole "reconfigure while the operator is down" path does not work.
			Expect(set.Field("spec.template.spec.shareProcessNamespace").Bool()).To(BeTrue())

			containers := set.Field("spec.template.spec.containers").Array()
			names := []string{}
			for _, container := range containers {
				names = append(names, container.Get("name").String())
			}
			// One registry container. The write endpoint a `d8 mirror push` lands on is a second listener
			// of that same process: a pull-through cache answers every write with UNSUPPORTED, so the
			// writes need a non-proxying view of the store, and the registry serves one itself.
			Expect(names).To(ConsistOf("distribution", "auth", "kube-rbac-proxy", "syncer"))

			// One replica per node, since each owns the store on its own host.
			Expect(set.Field("spec.template.spec.affinity.podAntiAffinity").String()).
				To(ContainSubstring("kubernetes.io/hostname"))

			// The registry binds the node address, which does not exist for the container outside
			// the host network namespace.
			Expect(set.Field("spec.template.spec.hostNetwork").Bool()).To(BeTrue())
			Expect(set.Field("spec.template.spec.dnsPolicy").String()).To(Equal("ClusterFirstWithHostNet"))
			Expect(containers[0].Get("ports.0.hostPort").Exists()).To(BeFalse())
		})

		// Where the store answers, which a host firewall written from the documentation has to let
		// through: both listeners cross between nodes, and the documented rules open 4200-4299. The
		// node agent's 127.0.0.1:5001 is a static pod of its own and is not among them.
		It("serves inside the platform port range", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			set := f.KubernetesResource("StatefulSet", "d8-system", "registry-storage")
			distribution := containerNamed(set, "distribution")
			Expect(distribution.Get("ports.#").Int()).To(BeEquivalentTo(2))
			Expect(distribution.Get(`ports.#(name=="registry").containerPort`).Int()).To(BeEquivalentTo(4281))
			Expect(distribution.Get(`ports.#(name=="registry-push").containerPort`).Int()).To(BeEquivalentTo(4283))
			Expect(distribution.Get("readinessProbe.tcpSocket.port").Int()).To(BeEquivalentTo(4281),
				"the probe has to reach the registry, and the loopback has nothing there")

			for _, container := range set.Field("spec.template.spec.containers").Array() {
				for _, port := range container.Get("ports").Array() {
					Expect(port.Get("containerPort").Int()).NotTo(BeEquivalentTo(5001),
						"%s declares the node agent's port", container.Get("name").String())
				}
			}

			// The headless Service keeps the number in the name the cluster's images are built from;
			// only where it leads changed.
			service := f.KubernetesResource("Service", "d8-system", "registry")
			Expect(service.Field("spec.ports.0.port").Int()).To(BeEquivalentTo(5001))
			Expect(service.Field("spec.ports.0.targetPort").Int()).To(BeEquivalentTo(4281))
		})

		// The one thing that keeps the store off a master where the previous implementation's registry
		// static pod still runs over the same directory: they declare the same token service port, and a
		// host-networked pod's ports are the node's. The registry ports used to do this by colliding on
		// 5001, and no longer collide.
		It("declares the token service port the previous registry static pod holds", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			set := f.KubernetesResource("StatefulSet", "d8-system", "registry-storage")
			auth := containerNamed(set, "auth")
			Expect(auth.Get(`ports.#(name=="auth").containerPort`).Int()).To(BeEquivalentTo(5051))
			Expect(auth.Get("livenessProbe.httpGet.port").Int()).To(BeEquivalentTo(5051),
				"the declared port is the one the token service listens on")
		})

		// The update path of the cache: the StatefulSet must not replace pods on its own.
		//
		// Its RollingUpdate goes by ordinal and the fill lease has nothing to do with the ordinal,
		// so the built-in order takes the leader down first about as often as not. What replaces
		// the replicas instead is the registry-storage-update controller, which knows which one
		// leads, keeps it for last, and replaces the only replica of an air-gapped cache only once
		// its node holds the new images — nothing else there could serve them.
		It("leaves the replacing of its replicas to the controller", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			set := f.KubernetesResource("StatefulSet", "d8-system", "registry-storage")
			Expect(set.Field("spec.updateStrategy.type").String()).To(Equal("OnDelete"))
		})

		// The holder is what lets the only replica of an air-gapped cache be replaced at all: the
		// controller waits until the holder on the replica's node runs every image of the pod
		// template, and compares the references one for one. A container added to the storage
		// without its image here would leave that wait unending; an image named differently here
		// would hold something the replica never pulls. Hence the comparison of the whole sets.
		It("keeps every image of the storage pod pulled on the masters", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			set := f.KubernetesResource("StatefulSet", "d8-system", "registry-storage")
			holder := f.KubernetesResource("DaemonSet", "d8-system", "registry-storage-image-holder")
			Expect(set.Exists()).To(BeTrue())
			Expect(holder.Exists()).To(BeTrue())

			var storageImages []string
			for _, path := range []string{"spec.template.spec.initContainers", "spec.template.spec.containers"} {
				for _, c := range set.Field(path).Array() {
					storageImages = append(storageImages, c.Get("image").String())
				}
			}
			Expect(storageImages).To(HaveLen(4))

			var heldImages []string
			for _, c := range holder.Field("spec.template.spec.containers").Array() {
				heldImages = append(heldImages, c.Get("image").String())

				// `/pause` and nothing else: it is in every one of these images, and it does
				// nothing that could fail or need configuring.
				Expect(c.Get("command").String()).To(MatchJSON(`["/pause"]`), c.Get("name").String())
				Expect(c.Get("imagePullPolicy").String()).To(Equal("IfNotPresent"))
				Expect(c.Get("resources.requests.cpu").String()).To(Equal("10m"))
				Expect(c.Get("resources.requests.memory").String()).To(Equal("10Mi"))
				Expect(c.Get("securityContext.runAsNonRoot").Bool()).To(BeTrue())
				Expect(c.Get("securityContext.allowPrivilegeEscalation").Bool()).To(BeFalse())
			}
			Expect(heldImages).To(ConsistOf(storageImages),
				"the holder must run exactly the images of the storage pod, or the controller waits on it forever")

			// On every node the storage can run on, and a node it cannot reach is no use.
			Expect(holder.Field("spec.template.spec.nodeSelector").String()).
				To(MatchJSON(set.Field("spec.template.spec.nodeSelector").String()))
			Expect(holder.Field("spec.template.spec.tolerations").String()).
				To(MatchJSON(set.Field("spec.template.spec.tolerations").String()))
			Expect(holder.Field("spec.template.spec.priorityClassName").String()).To(Equal("system-cluster-critical"))

			// Pulled the way the storage pulls, with the node's credentials, so that a holder that
			// started proves the replica can.
			Expect(holder.Field("spec.template.spec.imagePullSecrets").Exists()).To(BeFalse())
			Expect(holder.Field("spec.template.spec.automountServiceAccountToken").Bool()).To(BeFalse())

			// And under the label the controller looks for, which must not be the storage's own:
			// a holder counted as a replica would stop every update at "a replica is missing".
			Expect(holder.Field("spec.template.metadata.labels.app").String()).To(Equal("registry-storage-image-holder"))
			Expect(holder.Field("spec.updateStrategy.type").String()).To(Equal("RollingUpdate"))

			// An autoscaler like every controller of the platform, and one that can never move the
			// requests: Off, and every bound equal to them.
			vpa := f.KubernetesResource("VerticalPodAutoscaler", "d8-system", "registry-storage-image-holder")
			Expect(vpa.Exists()).To(BeTrue())
			Expect(vpa.Field("spec.updatePolicy.updateMode").String()).To(Equal("Off"))
			Expect(vpa.Field("spec.targetRef.kind").String()).To(Equal("DaemonSet"))
			var policies []string
			for _, policy := range vpa.Field("spec.resourcePolicy.containerPolicies").Array() {
				policies = append(policies, policy.Get("containerName").String())
				for _, bound := range []string{"minAllowed", "maxAllowed"} {
					Expect(policy.Get(bound + ".cpu").String()).To(Equal("10m"))
					Expect(policy.Get(bound + ".memory").String()).To(Equal("10Mi"))
				}
			}
			var containers []string
			for _, c := range holder.Field("spec.template.spec.containers").Array() {
				containers = append(containers, c.Get("name").String())
			}
			Expect(policies).To(ConsistOf(containers))
		})

		It("keeps the blobs on the host at the fixed path", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			set := f.KubernetesResource("StatefulSet", "d8-system", "registry-storage")
			// Not a persistent volume claim: the storage has to come up before any
			// storage provisioner, whose own images come from here.
			Expect(set.Field("spec.template.spec.volumes").String()).
				To(ContainSubstring("/opt/deckhouse/registry/local_data"))
		})

		// One replica per master, asserted on the number rather than on the anti-affinity
		// that spreads them.
		//
		// The two are not the same claim, and taking the second for the first is what hid a
		// three-master cluster running a single replica: no redundancy, no replication, and a
		// StatefulSet reporting 1/1 ready, so every check comparing ready against desired
		// passed. The count came from `d8SpecificNodeCountByRole.master`, which is keyed by
		// `node-role.deckhouse.io/<role>` labels that master nodes do not carry — the key was
		// simply absent and the default applied. These test values used to set that key, which
		// is precisely why no test noticed.
		renderWithMasters := func(masters int) {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			// Dropped, because it is the value a real cluster does not have.
			f.ValuesSet("global.discovery.d8SpecificNodeCountByRole", map[string]interface{}{"system": 1})
			if masters > 0 {
				f.ValuesSet("global.discovery.clusterMasterCount", masters)
			}
			f.ValuesSetFromYaml("registry", v2Enabled)
			f.HelmRender()
		}

		storageReplicas := func() string {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			set := f.KubernetesResource("StatefulSet", "d8-system", "registry-storage")
			Expect(set.Exists()).To(BeTrue())
			return set.Field("spec.replicas").String()
		}

		It("runs a replica on each of three masters", func() {
			renderWithMasters(3)
			Expect(storageReplicas()).To(Equal("3"))
		})

		It("runs one on a single-master cluster", func() {
			renderWithMasters(1)
			Expect(storageReplicas()).To(Equal("1"))
		})

		It("falls back to one before the master count is known", func() {
			// A render that happens: the discovery hook has not run yet.
			renderWithMasters(0)
			Expect(storageReplicas()).To(Equal("1"))
		})

		It("publishes the endpoint the whole cluster pulls from", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			service := f.KubernetesResource("Service", "d8-system", "registry")
			Expect(service.Exists()).To(BeTrue())
			Expect(service.Field("spec.ports.0.port").String()).To(Equal("5001"))
			// No selector with the cache: the registry controller points it at the leader, the replica
			// that holds everything published, as it points the nodes.
			Expect(service.Field("spec.selector").Exists()).To(BeFalse())
		})

		It("serves the index of the store through the proxy, on its own subresource and the registry's certificate", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			pod := f.KubernetesResource("StatefulSet", "d8-system", "registry-storage").Field("spec.template.spec")
			var proxy gjson.Result
			pod.Get("containers").ForEach(func(_, container gjson.Result) bool {
				if container.Get("name").String() == "kube-rbac-proxy" {
					proxy = container
				}
				return true
			})
			Expect(proxy.Exists()).To(BeTrue())
			Expect(proxy.Get("args").String()).To(ContainSubstring("--tls-cert-file=/pki/distribution.crt"))
			Expect(proxy.Get("volumeMounts").String()).To(ContainSubstring(`"mountPath":"/pki"`))

			config := ""
			proxy.Get("env").ForEach(func(_, env gjson.Result) bool {
				if env.Get("name").String() == "KUBE_RBAC_PROXY_CONFIG" {
					config = env.Get("value").String()
				}
				return true
			})
			Expect(config).To(ContainSubstring("upstream: http://127.0.0.1:4284/images"))
			// Not the metrics' subresource: being allowed to scrape is not being allowed to read the store.
			Expect(config).To(ContainSubstring("subresource: images"))
		})

		It("lets a syncer write only its own report and take the lease", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			Expect(f.KubernetesResource("ServiceAccount", "d8-system", "registry-storage").Exists()).To(BeTrue())

			role := f.KubernetesGlobalResource("ClusterRole", "d8:registry:storage")
			Expect(role.Exists()).To(BeTrue())
			// What the storage should do is the controller's decision; a syncer only
			// reports what it holds.
			Expect(role.Field("rules").String()).To(ContainSubstring("registrystorages/status"))
			// And its own progress on an operation.
			Expect(role.Field("rules").String()).To(ContainSubstring("registryoperations/status"))

			Expect(f.KubernetesResource("Role", "d8-system", "registry:storage").
				Field("rules").String()).To(ContainSubstring("leases"))
		})
	})
})

var _ = Describe("Module :: registry :: helm template :: v2 storage PKI", func() {
	f := SetupHelmConfig(``)

	BeforeEach(func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("registry", v2Enabled)
		f.HelmRender()
	})

	It("keeps the signing key away from the storage", func() {
		Expect(f.RenderError).ShouldNot(HaveOccurred())

		secret := f.KubernetesResource("Secret", "d8-system", "registry-storage-pki")
		Expect(secret.Exists()).To(BeTrue())

		data := secret.Field("data").Map()
		Expect(data).To(HaveKey("token.crt"))
		// The storage only verifies tokens. Handing it the signing key would let a
		// compromised storage mint its own.
		Expect(data).ShouldNot(HaveKey("token.key"))
	})

	It("keeps the write credentials out of the read secret", func() {
		Expect(f.RenderError).ShouldNot(HaveOccurred())

		access := f.KubernetesResource("Secret", "d8-system", "registry-storage-access")
		Expect(access.Exists()).To(BeTrue())
		Expect(access.Field("data.username").String()).To(Equal(base64.StdEncoding.EncodeToString([]byte("registry-ro"))))
		// No private key at all: the controller reads this to build the node layouts,
		// and it must not become a way to obtain the storage's identity.
		Expect(access.Field("data").Map()).ShouldNot(HaveKey("distribution.key"))

		push := f.KubernetesResource("Secret", "d8-system", "registry-storage-push")
		Expect(push.Exists()).To(BeTrue())
		Expect(push.Field("data.password").String()).To(Equal(base64.StdEncoding.EncodeToString([]byte("RW-PASSWORD"))))
		// Granting the ability to read the pull credentials must not grant the ability
		// to replace images.
		Expect(access.Field("data.password").String()).ShouldNot(Equal(push.Field("data.password").String()))
	})

	It("persists the whole state so a restart does not reissue the authority", func() {
		Expect(f.RenderError).ShouldNot(HaveOccurred())

		secret := f.KubernetesResource("Secret", "d8-system", "registry-storage-pki-state")
		state, err := base64.StdEncoding.DecodeString(secret.Field(`data.state\.yaml`).String())
		Expect(err).ShouldNot(HaveOccurred())
		Expect(string(state)).To(ContainSubstring("CA-KEY"))
	})

	// The whole state is every private key the cluster's registry has, and it used to sit in the
	// secret the storage pod mounts — so `/pki/state.yaml` handed all three containers the
	// certificate authority, the token signing key, the publication password and the ingress
	// client key. Every protection the two secrets above are split for was still in force and
	// none of it held: the signing key was withheld from `/pki/token.key` and readable at
	// `/pki/state.yaml` in the same directory, and with the authority's key any of those
	// containers can issue a certificate every node agent in the cluster trusts.
	It("keeps the state out of what the storage mounts", func() {
		Expect(f.RenderError).ShouldNot(HaveOccurred())

		mounted := f.KubernetesResource("Secret", "d8-system", "registry-storage-pki")
		Expect(mounted.Exists()).To(BeTrue())
		Expect(mounted.Field("data").Map()).ShouldNot(HaveKey("state.yaml"))

		for key, value := range mounted.Field("data").Map() {
			decoded, err := base64.StdEncoding.DecodeString(value.String())
			Expect(err).ShouldNot(HaveOccurred())
			Expect(string(decoded)).ShouldNot(ContainSubstring("CA-KEY"),
				"%s carries the authority's private key, which nothing in the pod may hold", key)
			Expect(string(decoded)).ShouldNot(ContainSubstring("TOKEN-KEY"),
				"%s carries the signing key the auth service is given alone", key)
		}
	})

	It("mounts the state nowhere", func() {
		Expect(f.RenderError).ShouldNot(HaveOccurred())

		set := f.KubernetesResource("StatefulSet", "d8-system", "registry-storage")
		Expect(set.Exists()).To(BeTrue())
		// A secret that is only ever read through the API, by the hook that wrote it: giving it a
		// mount is how it got into the containers in the first place.
		Expect(set.Field("spec.template.spec.volumes").String()).
			ShouldNot(ContainSubstring("registry-storage-pki-state"))
	})
})

// The publication endpoint is the only way into the storage from outside the
// cluster, and the only path that can replace an image. So both sides are asserted:
// it must appear where pushing is the only way images get in, and must not appear
// where it buys nothing.
var _ = Describe("Module :: registry :: helm template :: v2 publication endpoint", func() {
	f := SetupHelmConfig(``)

	renderWith := func(registryValues string) {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("registry", registryValues)
		f.HelmRender()
	}

	Context("a pass-through cache", func() {
		BeforeEach(func() { renderWith(v2Enabled) })

		It("is published anyway, and points at the write instance", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			// Published on every managed cluster now. Gating it on air-gap made the documented order
			// unwalkable — a push needs this endpoint, the endpoint needed air-gap, and air-gap drops
			// the upstream — so a bundle could never reach the store before the transition it is meant
			// to make safe. It costs the cache nothing because the push lands on the other listener.
			Expect(f.KubernetesResource("Ingress", "d8-system", "registry-push").Exists()).To(BeTrue())

			service := f.KubernetesResource("Service", "d8-system", "registry-push")
			Expect(service.Exists()).To(BeTrue())

			// At the write instance specifically: sending it to the serving one would mean pushing into
			// a registry that proxies, which refuses every write.
			Expect(service.Field("spec.ports.0.targetPort").Int()).To(BeEquivalentTo(4283))
			// And at the leader only: no selector, so the only endpoint is the one the controller
			// writes — see applyPushEndpoint. A selector over every replica let a push land on a
			// follower, where the cluster never reads it.
			Expect(service.Field("spec.selector").Exists()).To(BeFalse())
			Expect(service.Field("spec.ports.0.name").String()).To(Equal("registry-push"),
				"the controller's EndpointSlice names this port")
		})

		// The write listener refuses a handshake without a client certificate of the module's
		// authority, so the ingress presenting one is what `d8 mirror push` stands on. ingress-nginx
		// presents the pair of a `proxy-ssl-secret` only when the secret also carries `ca.crt`, and
		// says nothing when it does not: the annotation alone is not evidence.
		It("presents the client certificate the write listener requires", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			ingress := f.KubernetesResource("Ingress", "d8-system", "registry-push")
			Expect(ingress.Exists()).To(BeTrue())
			Expect(ingress.Field(`metadata.annotations.nginx\.ingress\.kubernetes\.io/proxy-ssl-secret`).String()).
				To(Equal("d8-system/registry-storage-ingress-client"))
			Expect(ingress.Field(`metadata.annotations.nginx\.ingress\.kubernetes\.io/backend-protocol`).String()).
				To(Equal("HTTPS"))

			client := f.KubernetesResource("Secret", "d8-system", "registry-storage-ingress-client")
			Expect(client.Exists()).To(BeTrue())
			data := client.Field("data").Map()
			Expect(data).To(HaveKey("tls.crt"))
			Expect(data).To(HaveKey("tls.key"))
			Expect(data).To(HaveKey("ca.crt"), "without it ingress-nginx renders no proxy_ssl_certificate")

			// The authority the storage requires the certificate from, and nothing else: the
			// secret is the ingress controller's, so a private key other than its own leaf's
			// must not appear in it.
			pki := f.KubernetesResource("Secret", "d8-system", "registry-storage-pki")
			Expect(data["ca.crt"].String()).To(Equal(pki.Field(`data.ingress-client-ca\.crt`).String()))
			for key, value := range data {
				decoded, err := base64.StdEncoding.DecodeString(value.String())
				Expect(err).ShouldNot(HaveOccurred())
				Expect(string(decoded)).ShouldNot(ContainSubstring("CA-KEY"),
					"%s carries the authority's private key", key)
			}
		})

		// A layer of `d8 mirror push` is one request of up to several gigabytes. Buffered, the
		// ingress controller writes all of it to its own disk before the registry sees a byte.
		It("streams a push to the registry instead of collecting it on the controller", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			annotations := f.KubernetesResource("Ingress", "d8-system", "registry-push").
				Field("metadata.annotations").Map()
			Expect(annotations["nginx.ingress.kubernetes.io/proxy-request-buffering"].String()).To(Equal("off"))
			// Idle timeouts, kept: they end a stalled connection, not a long transfer.
			Expect(annotations["nginx.ingress.kubernetes.io/proxy-read-timeout"].String()).To(Equal("600"))
			Expect(annotations["nginx.ingress.kubernetes.io/proxy-send-timeout"].String()).To(Equal("600"))
		})
	})

	// ingress-nginx loads the key of a `proxy-ssl-secret` with OpenSSL, which reads a
	// "PRIVATE KEY" block as PKCS#8 and nothing else, and one key it cannot load fails
	// nginx's whole configuration. The fixtures above hold no real key, so this renders
	// the state the hook generates.
	Context("with the PKI the hook generates", func() {
		BeforeEach(func() {
			state, err := v2pki.Generate(v2pki.Hosts{Service: "registry.d8-system.svc"})
			Expect(err).ShouldNot(HaveOccurred())
			raw, err := json.Marshal(state)
			Expect(err).ShouldNot(HaveOccurred())

			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("registry", v2Enabled)
			f.ValuesSetFromYaml("registry.internal.v2.pki", string(raw))
			f.HelmRender()
		})

		It("gives the ingress controller a key OpenSSL can load", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			client := f.KubernetesResource("Secret", "d8-system", "registry-storage-ingress-client")
			Expect(client.Exists()).To(BeTrue())
			field := func(name string) []byte {
				decoded, err := base64.StdEncoding.DecodeString(client.Field("data." + name).String())
				Expect(err).ShouldNot(HaveOccurred())
				return decoded
			}

			block, rest := pem.Decode(field(`tls\.key`))
			Expect(block).NotTo(BeNil())
			Expect(rest).To(BeEmpty())
			Expect(block.Type).To(Equal("PRIVATE KEY"))
			key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
			Expect(err).ShouldNot(HaveOccurred(), "OpenSSL reads this label as PKCS#8 and nothing else")

			block, _ = pem.Decode(field(`tls\.crt`))
			Expect(block).NotTo(BeNil())
			certificate, err := x509.ParseCertificate(block.Bytes)
			Expect(err).ShouldNot(HaveOccurred())
			Expect(certificate.Subject.CommonName).To(Equal(v2pki.CommonNameIngressClient))

			public, ok := certificate.PublicKey.(interface{ Equal(crypto.PublicKey) bool })
			Expect(ok).To(BeTrue())
			Expect(public.Equal(key.(crypto.Signer).Public())).To(BeTrue(), "the key is the certificate's")
		})
	})

	Context("an air-gapped cache", func() {
		BeforeEach(func() { renderWith(v2AirGap) })

		It("is published, since pushing is the only way images get in", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			ingress := f.KubernetesResource("Ingress", "d8-system", "registry-push")
			Expect(ingress.Exists()).To(BeTrue())

			annotations := ingress.Field("metadata.annotations").Map()
			// A client certificate is required on the write listener behind this path, so a
			// leaked password alone cannot be used to replace an image around the ingress. It is
			// also what tells the storage whose client address to trust.
			Expect(annotations).To(HaveKey("nginx.ingress.kubernetes.io/proxy-ssl-secret"))
			Expect(annotations["nginx.ingress.kubernetes.io/proxy-ssl-secret"].String()).
				To(Equal("d8-system/registry-storage-ingress-client"))
			// An image layer has no meaningful size limit.
			Expect(annotations["nginx.ingress.kubernetes.io/proxy-body-size"].String()).To(Equal("0"))
			// No choice of replica is left to the ingress: the Service has one endpoint, the leader.
			Expect(annotations).NotTo(HaveKey("nginx.ingress.kubernetes.io/upstream-hash-by"))

			// A routable service, unlike the headless one the cluster pulls through.
			service := f.KubernetesResource("Service", "d8-system", "registry-push")
			Expect(service.Exists()).To(BeTrue())
			Expect(service.Field("spec.clusterIP").Exists()).To(BeFalse())
		})

		It("honours the publication settings that predate the new model", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			ingress := f.KubernetesResource("Ingress", "d8-system", "registry-push")
			Expect(ingress.Field(`metadata.annotations.nginx\.ingress\.kubernetes\.io/whitelist-source-range`).String()).
				To(Equal("10.0.0.0/10,192.168.0.0/16"))
		})

		// The other two fields of the same era. All three were configured against the previous
		// implementation's publication endpoint, and the design ADR asks what becomes of them here:
		// they are projected onto this model's write endpoint rather than being reinvented or dropped.
		// Untested until now, which for `ingressClass` and `https` meant the projection rested on two
		// helm_lib helpers behaving as expected and nothing saying so.
		It("projects the ingress class and the https mode of the old schema", func() {
			renderWith(v2AirGapPublished)
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			ingress := f.KubernetesResource("Ingress", "d8-system", "registry-push")
			Expect(ingress.Exists()).To(BeTrue())

			// Stated in the module's own configuration, and it must win over the global class:
			// an operator who named a class for the registry's endpoint named it for this one.
			Expect(ingress.Field("spec.ingressClassName").String()).To(Equal("registry-ingress"))

			// `https: CustomCertificate` has to reach the endpoint as TLS with the copied
			// secret, or the endpoint publishes plaintext while the configuration says otherwise.
			Expect(ingress.Field("spec.tls").Exists()).To(BeTrue())
			Expect(ingress.Field("spec.tls.0.secretName").String()).ToNot(BeEmpty())
			Expect(ingress.Field("spec.tls.0.hosts").Exists()).To(BeTrue())
		})
	})
})

// The node-facing secret is where the two implementations would collide most directly:
// its content decides which writer owns /etc/containerd/registry.d on every node. Only
// one of them may ever author it.
var _ = Describe("Module :: registry :: helm template :: v2 node configuration", func() {
	f := SetupHelmConfig(``)

	renderWith := func(registryValues string) {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("registry", registryValues)
		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())
	}

	Context("discriminator off", func() {
		BeforeEach(func() { renderWith(v2Disabled) })

		// The secret carries `helm.sh/resource-policy: keep`, so not rendering it leaves whatever the
		// previous release wrote in place: nodes keep the configuration they were already given.
		It("tells nodes nothing new", func() {
			Expect(f.KubernetesResource("Secret", "d8-system", "registry-bashible-config").Exists()).To(BeFalse())
		})

		It("renders no marker of a switch that has not happened", func() {
			Expect(f.KubernetesResource("Secret", "d8-system", "registry-v2-switch").Exists()).To(BeFalse())
		})

		It("renders no RegistryConfig", func() {
			Expect(f.KubernetesResource("RegistryConfig", "", "registry").Exists()).To(BeFalse())
		})
	})

	Context("discriminator on", func() {
		BeforeEach(func() { renderWith(v2Enabled) })

		It("hands the container runtime configuration to the agent", func() {
			secret := f.KubernetesResource("Secret", "d8-system", "registry-bashible-config")
			Expect(secret.Exists()).To(BeTrue())

			config := decodeBashibleConfig(secret)
			Expect(config).To(ContainSubstring("agent"))
			Expect(config).To(ContainSubstring("127.0.0.1:5001"))
			// The layout the node routes by before it can reach the API server, without
			// which a node joining a new cluster cannot pull the control plane.
			Expect(config).To(ContainSubstring("backends"))
		})

		It("records that the switch happened, so a restart does not re-ask the gate", func() {
			Expect(f.KubernetesResource("Secret", "d8-system", "registry-v2-switch").Exists()).To(BeTrue())
		})

		It("renders the singleton RegistryConfig from the resolved configuration", func() {
			config := f.KubernetesGlobalResource("RegistryConfig", "registry")
			Expect(config.Exists()).To(BeTrue())
			Expect(config.Field("spec.mode").String()).To(Equal("Managed"))
			Expect(config.Field("spec.primary.upstream.host").String()).To(Equal("registry.deckhouse.io"))
			Expect(config.Field("spec.primary.upstream.path").String()).To(Equal("/deckhouse/ee"))
			Expect(config.Field("spec.storage.cache").Bool()).To(BeTrue())
			Expect(config.Field("spec.storage.size").String()).To(Equal("50Gi"))
		})

		// The release applies the object server-side, which resets only what the release set: a field
		// left out when it is empty is a field a hand edit keeps — a `ca` patched in for another
		// registry, applied to this one after the configuration went back.
		It("sets the path, the authority and the mirrors, the empty ones too, so that a hand edit is reverted", func() {
			upstream := f.KubernetesGlobalResource("RegistryConfig", "registry").Field("spec.primary.upstream")

			for _, field := range []string{"path", "ca"} {
				Expect(upstream.Get(field).Exists()).To(BeTrue(), "%s is not rendered", field)
			}
			Expect(upstream.Get("ca").String()).To(BeEmpty())
			Expect(upstream.Get("mirrors").IsArray()).To(BeTrue(), "the mirrors are not rendered")
			Expect(upstream.Get("mirrors").Array()).To(BeEmpty())

			// Not the credentials of an anonymous upstream: the API server masks a sensitive field that
			// is present, empty or not, and a reader without `registryconfigs/sensitive` would take the
			// mask for a credential.
			Expect(upstream.Get("auth").Exists()).To(BeFalse(), "an upstream without credentials got an auth")
		})
	})

	// An upstream at the root of its host, with a login: the path and the encoded form are empty, and
	// both are rendered, so that a hand edit of either is reverted.
	Context("an upstream at the root of its host, with a login", func() {
		BeforeEach(func() {
			renderWith(strings.Replace(v2Enabled, `
          host: registry.deckhouse.io
          path: /deckhouse/ee
`, `
          host: registry.deckhouse.io
          auth:
            username: license-token
            password: dh-test-secret-0123456789abcdef
`, 1))
		})

		It("renders the empty path and the empty encoded form", func() {
			upstream := f.KubernetesGlobalResource("RegistryConfig", "registry").Field("spec.primary.upstream")

			Expect(upstream.Get("path").Exists()).To(BeTrue(), "the path is not rendered")
			Expect(upstream.Get("path").String()).To(BeEmpty())
			Expect(upstream.Get("auth.username").String()).To(Equal("license-token"))
			Expect(upstream.Get("auth.password").String()).To(Equal("dh-test-secret-0123456789abcdef"))
			Expect(upstream.Get("auth.auth").Exists()).To(BeTrue(), "the encoded form is not rendered")
			Expect(upstream.Get("auth.auth").String()).To(BeEmpty())
		})
	})

	// The upstream a drain pins: the one the controller holds, with the encoded credentials it keeps
	// for it and a mirror with credentials of its own.
	Context("the configuration names the upstream a drain pinned", func() {
		BeforeEach(func() {
			renderWith(strings.Replace(v2Enabled, `
          host: registry.deckhouse.io
          path: /deckhouse/ee
`, `
          host: harbor.example.com
          path: /deckhouse/sys/deckhouse-oss
          ca: HARBOR-CA
          auth:
            auth: dXNlcm5hbWU6cGFzc3dvcmQ=
          mirrors:
            - scheme: HTTPS
              host: 192.0.2.11
              auth:
                auth: dGVzdC12YWx1ZQ==
`, 1))
		})

		It("renders the credentials in the form they are kept, and empties the other form", func() {
			upstream := f.KubernetesGlobalResource("RegistryConfig", "registry").Field("spec.primary.upstream")

			Expect(upstream.Get("host").String()).To(Equal("harbor.example.com"))
			Expect(upstream.Get("ca").String()).To(Equal("HARBOR-CA"))
			Expect(upstream.Get("auth.auth").String()).To(Equal("dXNlcm5hbWU6cGFzc3dvcmQ="))
			// A username and password a hand edit left are reset, not kept beside the encoded form.
			for _, field := range []string{"auth.username", "auth.password"} {
				Expect(upstream.Get(field).Exists()).To(BeTrue(), "%s is not rendered", field)
				Expect(upstream.Get(field).String()).To(BeEmpty(), field)
			}

			Expect(upstream.Get("mirrors").Array()).To(HaveLen(1))
			Expect(upstream.Get("mirrors.0.host").String()).To(Equal("192.0.2.11"))
			Expect(upstream.Get("mirrors.0.auth.auth").String()).To(Equal("dGVzdC12YWx1ZQ=="))
		})
	})

	Context("an air-gapped cluster", func() {
		BeforeEach(func() { renderWith(v2AirGap) })

		It("renders a RegistryConfig with no upstream at all", func() {
			config := f.KubernetesGlobalResource("RegistryConfig", "registry")
			Expect(config.Exists()).To(BeTrue())
			Expect(config.Field("spec.primary").Exists()).To(BeFalse())
			Expect(config.Field("spec.storage.cache").Bool()).To(BeTrue())
		})
	})
})

// containerNamed is one container of a workload's pod template, failing the test when it is absent.
func containerNamed(workload object_store.KubeObject, name string) gjson.Result {
	for _, container := range workload.Field("spec.template.spec.containers").Array() {
		if container.Get("name").String() == name {
			return container
		}
	}
	Fail(fmt.Sprintf("%s has no container %q", workload.Field("metadata.name").String(), name))
	return gjson.Result{}
}

func decodeBashibleConfig(secret object_store.KubeObject) string {
	decoded, err := base64.StdEncoding.DecodeString(secret.Field("data.config").String())
	Expect(err).ShouldNot(HaveOccurred())
	return string(decoded)
}

// What a client needs to reach the storage. The addresses are the part that is easy to
// get wrong: the Service name is what image references are built from, but everything
// that dials the storage does so from a node, in the host network, where a cluster DNS
// name does not exist.
var _ = Describe("Module :: registry :: helm template :: v2 storage access", func() {
	f := SetupHelmConfig(``)

	BeforeEach(func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("registry", v2Enabled)
		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())
	})

	It("publishes the replica addresses, not the service name", func() {
		secret := f.KubernetesResource("Secret", "d8-system", "registry-storage-access")
		Expect(secret.Exists()).To(BeTrue())

		addresses, err := base64.StdEncoding.DecodeString(secret.Field("data.addresses").String())
		Expect(err).ShouldNot(HaveOccurred())
		Expect(string(addresses)).To(Equal("10.0.0.1,10.0.0.2"))
	})

	It("keeps the private key out of what clients read", func() {
		secret := f.KubernetesResource("Secret", "d8-system", "registry-storage-access")
		Expect(secret.Field("data").Map()).ToNot(HaveKey("ca.key"))
		Expect(secret.Field("data").Map()).ToNot(HaveKey("tls.key"))
	})

	// What the controller reads, and all it reads: the authority, the read account and the addresses.
	//
	// The access secret carries the same values beside the sync account and the upload signing secret,
	// which only the storage pod uses. Any key added here is one more thing a compromised controller
	// holds, so the set is pinned exactly, and the values are pinned to the access secret's so the two
	// cannot drift apart.
	It("gives the controller a secret with the read account and nothing that can write", func() {
		client := f.KubernetesResource("Secret", "d8-system", "registry-storage-client")
		Expect(client.Exists()).To(BeTrue())

		data := client.Field("data").Map()
		keys := make([]string, 0, len(data))
		for key := range data {
			keys = append(keys, key)
		}
		Expect(keys).To(ConsistOf("ca.crt", "username", "password", "addresses"))

		access := f.KubernetesResource("Secret", "d8-system", "registry-storage-access")
		for _, key := range keys {
			Expect(client.Field("data."+strings.ReplaceAll(key, ".", "\\.")).String()).
				To(Equal(access.Field("data."+strings.ReplaceAll(key, ".", "\\.")).String()), key)
		}
		Expect(client.Field("data.username").String()).
			To(Equal(base64.StdEncoding.EncodeToString([]byte("registry-ro"))))
	})

	// The storage pod's secret keeps every key it had.
	//
	// The StatefulSet is updated OnDelete, and a replica that nothing replaces — a single master with
	// no upstream — runs on the spec it was created with indefinitely, resolving these keys again on
	// every container restart. A key moved out of this secret is a syncer that cannot start after its
	// next crash.
	//
	// The read pair and the addresses stay as well, although the client secret now carries them for
	// the controller and the packages proxy: dhctl reads them from here on two paths. From outside the
	// cluster it opens a tunnel to the address and takes the read pair and the authority as they are;
	// a missing address means "no store". Inside it, as the infrastructure converger and the state
	// exporter, it reads the read pair and the authority but not the addresses; a missing one of those
	// means "no store". Neither path fails on a missing key: each falls back to the installer's registry
	// and its certificate. Nothing else would notice the keys gone.
	It("leaves the storage pod's secret as old replicas and dhctl expect it", func() {
		access := f.KubernetesResource("Secret", "d8-system", "registry-storage-access")
		data := access.Field("data").Map()

		// The StatefulSet's environment.
		for _, key := range []string{"sync-username", "sync-password", "http-secret", "token-issuer", "ca.crt"} {
			Expect(data).To(HaveKey(key))
		}

		// dhctl's reads of the store, with the same values the client secret carries.
		client := f.KubernetesResource("Secret", "d8-system", "registry-storage-client")
		for _, key := range []string{"username", "password", "addresses"} {
			Expect(data).To(HaveKey(key))
			Expect(data[key].String()).To(Equal(client.Field("data."+key).String()), key)
		}
	})
})

// The token service. The registry advertises a token endpoint to every client and
// exchanges credentials there; without one running, every authenticated pull from the
// cache fails at the exchange with an error that says nothing about a missing container.
var _ = Describe("Module :: registry :: helm template :: v2 token service", func() {
	f := SetupHelmConfig(``)

	BeforeEach(func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("registry", v2Enabled)
		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())
	})

	It("runs beside the registry it issues tokens for", func() {
		set := f.KubernetesResource("StatefulSet", "d8-system", "registry-storage")
		containers := set.Field("spec.template.spec.containers").Array()

		var auth gjson.Result
		for _, container := range containers {
			if container.Get("name").String() == "auth" {
				auth = container
			}
		}
		Expect(auth.Exists()).To(BeTrue())
		Expect(auth.Get("args").Array()).To(HaveLen(2))
		Expect(auth.Get("args.1").String()).To(Equal("/auth/auth_config.yaml"))

		// Probed on the loopback address explicitly: the pod shares the host network, so
		// the default probe host is the node address, where this does not listen.
		Expect(auth.Get("livenessProbe.httpGet.host").String()).To(Equal("127.0.0.1"))
		Expect(auth.Get("readinessProbe.httpGet.host").String()).To(Equal("127.0.0.1"))
	})

	It("grants the read account pulls and the write account pulls and pushes", func() {
		secret := f.KubernetesResource("Secret", "d8-system", "registry-storage-auth-config")
		Expect(secret.Exists()).To(BeTrue())

		config := secret.Field("stringData.auth_config\\.yaml").String()
		// Loopback only. The registry fetches tokens on a client's behalf, so nothing
		// outside the pod talks to this — which is what keeps it off every node address
		// and out of every certificate.
		Expect(config).To(ContainSubstring(`addr: "127.0.0.1:5051"`))

		// The key ID format, and the one line without which nothing in a managed mode can pull.
		//
		// This module's registry is now upstream distribution v3, which indexes the keys it trusts by
		// RFC 7638 JWK thumbprint (`GetJWKThumbprint` over the certificate in `rootcertbundle`) and
		// looks a token's `kid` up in that map. docker_auth defaults to libtrust's legacy key ID —
		// `7KJG:LEYJ:FHNV:...` — which is the SAME key by a name v3 cannot find, so every request is
		// answered `token signed by untrusted key with ID` and 401 — containerd and the syncer both
		// refused by a registry holding the very key that signed their tokens. The fork carries the
		// switch for exactly this (`Add support for registry v3 key ID format`), and it is off by
		// default.
		Expect(config).To(ContainSubstring("disable_legacy_key_id: true"))

		// The hashes, never the plaintext: this is the service that verifies a password,
		// not one that presents it.
		Expect(config).To(ContainSubstring("RO-HASH"))
		Expect(config).To(ContainSubstring("RW-HASH"))
		Expect(config).ToNot(ContainSubstring("RO-PASSWORD"))
		Expect(config).ToNot(ContainSubstring("RW-PASSWORD"))

		Expect(config).To(ContainSubstring(`actions: ["pull"]`))

		// The publication account uploads and nothing else: "*" also granted delete and the catalogue,
		// and `d8 mirror push` uses neither.
		rw := aclRulesOf(config, "registry-rw")
		Expect(rw).To(HaveLen(1))
		Expect(rw[0].Actions).To(Equal([]string{"pull", "push"}))
	})

	// A replica writes into its own store, and needs an account that may.
	//
	// Neither of the other two fits: the node account is on every node and must never be able to
	// change what a node pulls, and the publication one guards a path reachable from outside. Holding
	// the node account, a follower asks its own registry for `pull,push`, is issued `pull` and has
	// every reference refused with "insufficient scope", while reporting only that it is replicating.
	//
	// Counting what the store holds belongs to the same account: it is a read of the catalogue, a
	// resource of its own that "pull" does not cover, and in an air-gapped cluster it is the only
	// accounting there is — the images arrive through `d8 mirror push`, which the syncer never sees.
	It("gives a replica a write account of its own, separate from the node and publication ones", func() {
		secret := f.KubernetesResource("Secret", "d8-system", "registry-storage-auth-config")
		config := secret.Field("stringData.auth_config\\.yaml").String()

		Expect(config).To(ContainSubstring("SYNC-HASH"))
		Expect(config).ToNot(ContainSubstring("SYNC-PASSWORD"))
		// And delete, which the garbage collection needs through this same account: without it every
		// DELETE is refused with 401 and nothing is ever reclaimed.
		Expect(config).To(ContainSubstring(`actions: ["pull", "push", "delete"]`))

		// Three distinct identities, and the syncer holding neither of the other two: the node
		// account is on every node, and the publication one guards a path reachable from outside.
		access := f.KubernetesResource("Secret", "d8-system", "registry-storage-access")
		Expect(access.Field("data.sync-username").String()).
			To(Equal(base64.StdEncoding.EncodeToString([]byte("registry-sync"))))
		Expect(access.Field("data.username").String()).
			To(Equal(base64.StdEncoding.EncodeToString([]byte("registry-ro"))))

		set := f.KubernetesResource("StatefulSet", "d8-system", "registry-storage")
		var syncer gjson.Result
		for _, container := range set.Field("spec.template.spec.containers").Array() {
			if container.Get("name").String() == "syncer" {
				syncer = container
			}
		}
		Expect(syncer.Exists()).To(BeTrue())

		var user, password string
		for _, env := range syncer.Get("env").Array() {
			switch env.Get("name").String() {
			case "REGISTRY_LOCAL_USER":
				user = env.Get("valueFrom.secretKeyRef.key").String()
			case "REGISTRY_LOCAL_PASSWORD":
				password = env.Get("valueFrom.secretKeyRef.key").String()
			}
		}
		Expect(user).To(Equal("sync-username"),
			"the syncer must not be given the account the nodes pull with; it cannot write")
		Expect(password).To(Equal("sync-password"))
	})

	It("lets the read account list the catalogue, which is how a replica counts what it holds", func() {
		secret := f.KubernetesResource("Secret", "d8-system", "registry-storage-auth-config")
		config := secret.Field("stringData.auth_config\\.yaml").String()

		Expect(config).To(ContainSubstring(`type: "registry", name: "catalog"`))

		// Before the account's own rule, because docker_auth stops at the first match and
		// that one grants "pull" — which is not the action a catalogue read asks for.
		catalogue := strings.Index(config, `name: "catalog"`)
		pullOnly := strings.Index(config, `actions: ["pull"]`)
		Expect(catalogue).To(BeNumerically(">", -1))
		Expect(pullOnly).To(BeNumerically(">", -1))
		Expect(catalogue).To(BeNumerically("<", pullOnly),
			"the catalogue rule must be matched before the rule that grants only pull")
	})
})

// The token service's rules, evaluated the way the service evaluates them.
//
// A substring test cannot tell a rule that works from one that denies every pull in the cluster:
// docker_auth takes a pattern between slashes as a regular expression and anything else as a
// `path.Match` glob, matches an unanchored expression anywhere in the name, stops at the first rule
// that matches, and denies a request no rule matches. A pattern that is one character off is
// accepted by its validation and then matches nothing — the cluster finds out when no node can pull.
var _ = Describe("Module :: registry :: helm template :: v2 token service rules", func() {
	f := SetupHelmConfig(``)

	var acl []aclRule

	BeforeEach(func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("registry", v2Enabled)
		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())

		secret := f.KubernetesResource("Secret", "d8-system", "registry-storage-auth-config")
		acl = aclRules(secret.Field("stringData.auth_config\\.yaml").String())
		Expect(acl).NotTo(BeEmpty())
	})

	platform := strings.Trim(constant.Path, "/")

	It("holds every repository rule to the platform's path", func() {
		for _, rule := range acl {
			if rule.Match["type"] == "registry" && rule.Match["name"] == "catalog" {
				continue
			}
			if len(rule.Actions) == 0 {
				Expect(rule.Match["name"]).To(HavePrefix(`/^system/deckhouse/`),
					"a denying rule for %s narrows the platform's path, nothing else", rule.Match["account"])
				continue
			}
			Expect(rule.Match).To(HaveKeyWithValue("name", `/^system/deckhouse(/.*)?$/`),
				"the rule for %s reaches repositories outside the platform's path", rule.Match["account"])
		}
	})

	// The account in the global registry values, so in the pull secrets of every module's namespace: the
	// image set, and not the module sources the store keeps beside it, which may be someone's private
	// modules.
	It("knows the pods' account, by its hash", func() {
		config := f.KubernetesResource("Secret", "d8-system", "registry-storage-auth-config").
			Field("stringData.auth_config\\.yaml").String()
		var parsed struct {
			Users map[string]struct {
				Password string `yaml:"password"`
			} `yaml:"users"`
		}
		Expect(yaml.Unmarshal([]byte(config), &parsed)).To(Succeed())
		Expect(parsed.Users).To(HaveKey("registry-pods"),
			"without it every pod reading the in-cluster address gets 401")
		Expect(parsed.Users["registry-pods"].Password).To(Equal("PODS-HASH"))
		Expect(config).NotTo(ContainSubstring("PODS-PASSWORD"))
	})

	It("lets the pods' account pull the image set and not the module sources", func() {
		for _, repository := range []string{platform, platform + "/install", platform + "/modules/console", platform + "/security/trivy-db"} {
			Expect(aclAuthorize(acl, "registry-pods", "repository", repository, "pull")).
				To(Equal([]string{"pull"}), repository)
		}
		for _, repository := range []string{
			platform + "/module-sources",
			platform + "/module-sources/partner/some-module",
			platform + "/module-sources/flant/console",
			"other/x",
		} {
			Expect(aclAuthorize(acl, "registry-pods", "repository", repository, "pull")).
				To(BeEmpty(), repository)
		}
		Expect(aclAuthorize(acl, "registry-pods", "repository", platform+"/x", "pull", "push")).
			To(Equal([]string{"pull"}), "never writes")
		Expect(aclAuthorize(acl, "registry-pods", "registry", "catalog", "*")).
			To(BeEmpty(), "does not list the catalogue")
	})

	It("lets the node account pull the platform's path and nothing else", func() {
		for _, repository := range []string{
			platform,
			platform + "/install",
			platform + "/modules/console",
			platform + "/module-sources/partner/some-module",
		} {
			Expect(aclAuthorize(acl, "registry-ro", "repository", repository, "pull")).
				To(Equal([]string{"pull"}), repository)
		}

		for _, repository := range []string{
			"other/x",
			"library/alpine",
			platform + "-extra",
			platform + "-extra/x",
			"other/" + platform,
			"other/" + platform + "/x",
		} {
			Expect(aclAuthorize(acl, "registry-ro", "repository", repository, "pull")).
				To(BeEmpty(), repository)
		}

		Expect(aclAuthorize(acl, "registry-ro", "repository", platform+"/x", "pull", "push")).
			To(Equal([]string{"pull"}), "the node account must never write")
		Expect(aclAuthorize(acl, "registry-ro", "registry", "catalog", "*")).
			To(Equal([]string{"*"}), "a replica counts what it holds by listing the catalogue")
	})

	It("lets a replica fill, replicate and collect the platform's path and nothing else", func() {
		Expect(aclAuthorize(acl, "registry-sync", "repository", platform+"/modules/console", "pull", "push", "delete")).
			To(Equal([]string{"delete", "pull", "push"}))
		Expect(aclAuthorize(acl, "registry-sync", "repository", platform, "delete")).
			To(Equal([]string{"delete"}), "the garbage collection deletes through this account")
		Expect(aclAuthorize(acl, "registry-sync", "registry", "catalog", "*")).
			To(Equal([]string{"*"}))

		Expect(aclAuthorize(acl, "registry-sync", "repository", "other/x", "pull", "push", "delete")).
			To(BeEmpty())
		Expect(aclAuthorize(acl, "registry-sync", "repository", platform+"-extra", "push")).
			To(BeEmpty())
	})

	It("lets the publication account upload the platform's path and nothing else", func() {
		Expect(aclAuthorize(acl, "registry-rw", "repository", platform+"/release-channel", "pull", "push")).
			To(Equal([]string{"pull", "push"}))
		Expect(aclAuthorize(acl, "registry-rw", "repository", platform+"/modules/console", "delete")).
			To(BeEmpty(), "removing images is the garbage collection's, not the internet-facing endpoint's")
		Expect(aclAuthorize(acl, "registry-rw", "registry", "catalog", "*")).
			To(BeEmpty(), "`d8 mirror push` does not list the catalogue")
		Expect(aclAuthorize(acl, "registry-rw", "repository", "other/x", "pull", "push")).
			To(BeEmpty())
	})

	It("denies an account the service does not know", func() {
		Expect(aclAuthorize(acl, "someone", "repository", platform+"/x", "pull")).To(BeEmpty())
	})
})

// aclRule is one entry of the token service's ACL, as much of it as these tests read.
type aclRule struct {
	Match   map[string]string `yaml:"match"`
	Actions []string          `yaml:"actions"`
}

func aclRules(config string) []aclRule {
	var parsed struct {
		ACL []aclRule `yaml:"acl"`
	}
	Expect(yaml.Unmarshal([]byte(config), &parsed)).To(Succeed())
	return parsed.ACL
}

// aclRulesOf is the rules naming an account, in their order.
func aclRulesOf(config, account string) []aclRule {
	var rules []aclRule
	for _, rule := range aclRules(config) {
		if rule.Match["account"] == account {
			rules = append(rules, rule)
		}
	}
	return rules
}

// aclAuthorize answers a request the way docker_auth's static ACL does (auth_server/authz/acl.go of
// the fork the module builds): the first rule whose every condition matches decides, "*" grants
// whatever was asked, anything else grants the intersection (sorted, as the service returns it), and
// no matching rule denies.
func aclAuthorize(acl []aclRule, account, kind, name string, actions ...string) []string {
	request := map[string]string{"account": account, "type": kind, "name": name}
	for _, rule := range acl {
		matched := true
		for field, pattern := range rule.Match {
			if !aclMatchString(pattern, request[field]) {
				matched = false
				break
			}
		}
		if !matched {
			continue
		}

		if len(rule.Actions) == 1 && rule.Actions[0] == "*" {
			return actions
		}
		var granted []string
		for _, action := range actions {
			for _, allowed := range rule.Actions {
				if action == allowed {
					granted = append(granted, action)
				}
			}
		}
		sort.Strings(granted)
		return granted
	}
	return nil
}

// aclMatchString is docker_auth's matchString: between slashes a regular expression matched
// anywhere in the value, otherwise a `path.Match` glob.
func aclMatchString(pattern, value string) bool {
	if len(pattern) > 2 && pattern[0] == '/' && pattern[len(pattern)-1] == '/' {
		matched, err := regexp.MatchString(pattern[1:len(pattern)-1], value)
		return err == nil && matched
	}
	matched, err := path.Match(pattern, value)
	return err == nil && matched
}

// The garbage collection instruction, which reaches the replicas through the resource rather
// than through each of them reading the ModuleConfig: three replicas taking turns behind one
// lease have to agree on when a turn comes round.
var _ = Describe("Module :: registry :: helm template :: v2 garbage collection", func() {
	f := SetupHelmConfig(``)

	BeforeEach(func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("registry", v2Enabled)
		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())
	})

	It("carries the schedule into the RegistryConfig", func() {
		config := f.KubernetesGlobalResource("RegistryConfig", "registry")
		Expect(config.Field("spec.storage.garbageCollection.enabled").Bool()).To(BeTrue())
		Expect(config.Field("spec.storage.garbageCollection.schedule").String()).To(Equal("17 3 * * *"))
	})

	It("gives the syncer the store to reclaim", func() {
		set := f.KubernetesResource("StatefulSet", "d8-system", "registry-storage")
		containers := set.Field("spec.template.spec.containers").Array()

		var syncer gjson.Result
		for _, container := range containers {
			if container.Get("name").String() == "syncer" {
				syncer = container
			}
		}
		Expect(syncer.Exists()).To(BeTrue())

		// The collector walks the filesystem directly, which is why reclaiming cannot be
		// done through the registry API alone.
		mounts := []string{}
		for _, mount := range syncer.Get("volumeMounts").Array() {
			mounts = append(mounts, mount.Get("mountPath").String())
		}
		Expect(mounts).To(ContainElement("/data"))
	})

	It("lets the syncer take a lease and read what the cluster is running", func() {
		role := f.KubernetesResource("Role", "d8-system", "registry:storage")
		Expect(role.Exists()).To(BeTrue())
		Expect(role.Field("rules").String()).To(ContainSubstring("coordination.k8s.io"))

		cluster := f.KubernetesGlobalResource("ClusterRole", "d8:registry:storage")
		Expect(cluster.Field("rules").String()).To(ContainSubstring("deckhousereleases"))
		// Read-only: this is the one input that justifies a deletion.
		Expect(cluster.Field("rules").String()).ToNot(ContainSubstring("deckhousereleases/status"))

		// And which modules the cluster keeps. Without this the syncer cannot enumerate the images
		// its modules run, so every pass ends in an error instead of an accounting — and a store that
		// counted the platform's images alone would call itself complete while missing them, which is
		// what authorizes cutting an air-gapped cluster off from its upstream.
		Expect(cluster.Field("rules").String()).To(ContainSubstring("modulereleases"))
		Expect(cluster.Field("rules").String()).ToNot(ContainSubstring("modulereleases/status"))

		// And the modules run through a ModulePullOverride, with the source each module records:
		// without them the collection deleted those modules' images under their pods.
		var overrides, modules bool
		for _, rule := range cluster.Field("rules").Array() {
			for _, resource := range rule.Get("resources").Array() {
				switch resource.String() {
				case "modulepulloverrides":
					overrides = true
					Expect(rule.Get("verbs").String()).To(Equal(`["get","list","watch"]`))
				case "modules":
					modules = true
					Expect(rule.Get("verbs").String()).To(Equal(`["get","list","watch"]`))
				}
			}
		}
		Expect(overrides).To(BeTrue())
		Expect(modules).To(BeTrue())
	})

	// A pod does not leave a node that dies, so the syncer reads the node a report came from to tell a
	// lost replica from a live one. Without the permission every read is refused, refused is taken as
	// "alive", and the election waits on a dead leader again.
	It("lets the syncer read the nodes the replicas run on, and nothing more", func() {
		cluster := f.KubernetesGlobalResource("ClusterRole", "d8:registry:storage")
		Expect(cluster.Exists()).To(BeTrue())

		var nodes []gjson.Result
		for _, rule := range cluster.Field("rules").Array() {
			for _, resource := range rule.Get("resources").Array() {
				if resource.String() == "nodes" {
					nodes = append(nodes, rule)
				}
			}
		}

		Expect(nodes).To(HaveLen(1), "one rule, so what it grants is legible at a glance")
		rule := nodes[0]
		texts := func(values []gjson.Result) []string {
			out := make([]string, 0, len(values))
			for _, value := range values {
				out = append(out, value.String())
			}
			return out
		}
		Expect(texts(rule.Get("apiGroups").Array())).To(ConsistOf(""))
		// Read by name, one per report: no list of every node in the cluster, and no write.
		Expect(texts(rule.Get("verbs").Array())).To(ConsistOf("get"))
	})

	// A release object is not the only way a cluster can be running a version: installed from a
	// development or pull-request image, it has none, and then the fill has nothing to fill towards
	// and the collector nothing to justify a deletion by. The running image names its own installer,
	// which declares the image set — so the syncer reads the Deployment.
	//
	// Without the permission every replica fails that read with `deployments.apps "deckhouse" is
	// forbidden`, the store stays unfilled and nothing is ever collected. A read a component cannot
	// perform is not a fallback, it is a second failure.
	It("lets the syncer read the version the cluster is actually running", func() {
		role := f.KubernetesResource("Role", "d8-system", "registry:storage")
		Expect(role.Exists()).To(BeTrue())

		var deployments []gjson.Result
		for _, rule := range role.Field("rules").Array() {
			for _, resource := range rule.Get("resources").Array() {
				if resource.String() == "deployments" {
					deployments = append(deployments, rule)
				}
			}
		}

		Expect(deployments).To(HaveLen(1), "one rule, so what it grants is legible at a glance")
		rule := deployments[0]

		// One object, by name, and nothing beyond reading it: the syncer asks this Deployment
		// exactly which tag its image carries. Read-only matters here for the same reason it does
		// for the releases — this is an input to deletions, not something to change.
		Expect(rule.Get("resourceNames").String()).To(ContainSubstring("deckhouse"))
		Expect(rule.Get("verbs").String()).To(Equal(`["get"]`))
	})
})

// What the module deploys is decided by three separate questions, and conflating them is
// what once made a default installation fail: everything rendered at `Unmanaged`, and the
// publication endpoint — whose own condition is "no upstream", which `Unmanaged` satisfies
// vacuously — could not render for want of cert-manager and took the module down with it.
var _ = Describe("Module :: registry :: helm template :: v2 what gets deployed", func() {
	f := SetupHelmConfig(``)

	renderWith := func(global, registryValues string) {
		f.ValuesSetFromYaml("global", global)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("registry", registryValues)
		f.HelmRender()
	}

	Context("the module manages nothing", func() {
		BeforeEach(func() { renderWith(globalValues, v2EnabledUnmanaged) })

		It("renders without error", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
		})

		It("deploys no components at all", func() {
			Expect(f.KubernetesResource("Deployment", "d8-system", "registry-controller").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("StatefulSet", "d8-system", "registry-storage").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("DaemonSet", "d8-system", "registry-storage-image-holder").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Service", "d8-system", "registry").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Service", "d8-system", "registry-push").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Ingress", "d8-system", "registry-push").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Secret", "d8-system", "registry-storage-pki").Exists()).To(BeFalse())
			Expect(f.KubernetesGlobalResource("RegistryConfig", "registry").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("PodMonitor", "d8-monitoring", "registry-controller").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("PodMonitor", "d8-monitoring", "registry-storage").Exists()).To(BeFalse())
		})

		It("still records that the switch happened", func() {
			// Not conditional on the mode: the record answers whether the previous
			// implementation has handed over, and going Unmanaged does not hand it back.
			Expect(f.KubernetesResource("Secret", "d8-system", "registry-v2-switch").Exists()).To(BeTrue())
		})
	})

	Context("managed with the cache turned off", func() {
		BeforeEach(func() { renderWith(globalValues, v2ManagedNoCache) })

		// No cache: the proxy for pods behind the Service, and nothing of the cache's.
		It("deploys the controller and the proxy for pods, but no cache", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			Expect(f.KubernetesResource("Deployment", "d8-system", "registry-controller").Exists()).To(BeTrue())
			Expect(f.KubernetesGlobalResource("RegistryConfig", "registry").Exists()).To(BeTrue())

			Expect(f.KubernetesResource("Deployment", "d8-system", "registry-storage-proxy").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("Service", "d8-system", "registry").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("Secret", "d8-system", "registry-storage-pki").Exists()).To(BeTrue())

			Expect(f.KubernetesResource("StatefulSet", "d8-system", "registry-storage").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("DaemonSet", "d8-system", "registry-storage-image-holder").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Secret", "d8-system", "registry-storage-access").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Secret", "d8-system", "registry-storage-client").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Service", "d8-system", "registry-push").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("PodMonitor", "d8-monitoring", "registry-storage").Exists()).To(BeFalse())
		})

		// Nothing to list without the cache, and an APIService nobody answers for keeps every
		// namespace in the cluster from finishing its deletion. The certificate is there, so its
		// absence is not what keeps the APIService out.
		It("does not register registry.deckhouse.io, but keeps the controller's certificate and Service", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			Expect(f.KubernetesGlobalResource("APIService", "v1alpha1.registry.deckhouse.io").Exists()).To(BeFalse())

			// Turning the cache on must not restart the controller or leave it waiting for its
			// certificate: both are already there.
			Expect(f.KubernetesResource("Secret", "d8-system", "registry-controller-apiserver-tls").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("Service", "d8-system", "registry-controller").Exists()).To(BeTrue())
		})
	})

	Context("air-gapped, on the converge before cert-manager exists", func() {
		BeforeEach(func() { renderWith(globalValuesBeforeCertManager, v2AirGap) })

		It("renders the cache without the publication endpoint, rather than failing", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			Expect(f.KubernetesResource("StatefulSet", "d8-system", "registry-storage").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("Ingress", "d8-system", "registry-push").Exists()).To(BeFalse())
			Expect(f.KubernetesResource("Service", "d8-system", "registry-push").Exists()).To(BeFalse())
		})
	})
})

// Two definitions of one object are not merged. Helm renders both, the object store here
// keys by kind/namespace/name and so silently keeps the last, and nelm refuses the release
// on install — which means a duplicate is invisible to every other spec in this file and
// fatal in a cluster, where it leaves the module unable to start.
var _ = Describe("Module :: registry :: helm template :: no duplicated objects", func() {
	f := SetupHelmConfig(``)

	// Every configuration that renders anything, since a duplicate can hide in a branch.
	for name, fixture := range map[string]string{
		"unmanaged":             v2EnabledUnmanaged,
		"managed without cache": v2ManagedNoCache,
		"a pass-through cache":  v2Enabled,
		"an air-gapped cache":   v2AirGap,
	} {
		name, fixture := name, fixture

		It("renders each object exactly once with "+name, func() {
			rendered := map[string]string{}
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("registry", fixture)
			f.HelmRender(WithRenderOutput(rendered))
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			type identity struct{ kind, namespace, name string }
			seen := map[identity][]string{}

			for path, manifests := range rendered {
				for _, doc := range strings.Split(manifests, "\n---") {
					if strings.TrimSpace(doc) == "" {
						continue
					}
					var obj struct {
						Kind     string `yaml:"kind"`
						Metadata struct {
							Name      string `yaml:"name"`
							Namespace string `yaml:"namespace"`
						} `yaml:"metadata"`
					}
					if err := yaml.Unmarshal([]byte(doc), &obj); err != nil || obj.Kind == "" {
						continue
					}
					id := identity{obj.Kind, obj.Metadata.Namespace, obj.Metadata.Name}
					seen[id] = append(seen[id], path)
				}
			}

			for id, paths := range seen {
				Expect(paths).To(HaveLen(1),
					"%s %s/%s is defined %d times (%v); one definition would silently win",
					id.kind, id.namespace, id.name, len(paths), paths)
			}
		})
	}
})

// The name of the auth Secret appears in a Helm template and in a Go constant, and the two
// have to agree: the components resolve credentials against the constant, while RBAC grants
// access to the name in the template. A drift between them is silent — the agent gets a
// forbidden error on a Secret nobody granted, and the pull fails with a 401 that mentions
// neither.
var _ = Describe("Module :: registry :: helm template :: the auth Secret is granted by name", func() {
	f := SetupHelmConfig(``)

	BeforeEach(func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("registry", v2Enabled)
		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())
	})

	It("grants the node agent exactly that Secret and nothing else", func() {
		role := f.KubernetesResource("Role", "d8-system", "registry:agent")
		Expect(role.Exists()).To(BeTrue())

		rule := role.Field("rules.0")
		Expect(rule.Get("resources").Array()).To(HaveLen(1))
		Expect(rule.Get("resources.0").String()).To(Equal("secrets"))
		Expect(rule.Get("resourceNames").Array()).To(HaveLen(1),
			"without resourceNames this grants every Secret in the namespace to system:nodes")
		Expect(rule.Get("resourceNames.0").String()).To(Equal(constant.AuthSecretName))
		Expect(rule.Get("verbs").Array()).NotTo(ContainElement(gjsonString("create")))
		// The agent reads this with an uncached client, which is what lets the grant stay
		// name-scoped: a cached read would need a list nobody can authorize by name.
		Expect(rule.Get("verbs").Array()).NotTo(ContainElement(gjsonString("list")))
	})

	It("grants the storage the same one", func() {
		role := f.KubernetesResource("Role", "d8-system", "registry:storage")
		Expect(role.Exists()).To(BeTrue())

		var granted []string
		for _, rule := range role.Field("rules").Array() {
			for _, name := range rule.Get("resourceNames").Array() {
				granted = append(granted, name.String())
			}
		}
		Expect(granted).To(ContainElement(constant.AuthSecretName))
	})
})

func gjsonString(s string) gjson.Result {
	return gjson.Result{Type: gjson.String, Str: s}
}

// The controller's own access to the two Secrets it cannot work without.
//
// Missing, this fails in the least legible way there is: a cached client backs every read
// with an informer, the informer's first list is refused, the cache never starts, and every
// controller in the manager stalls. Nothing in the module's own status says so — the symptom
// is an empty cluster (no RegistryStorage, no RegistryNode) and nodes that cannot pull. It
// took a three-master install to notice, because on a single master the control plane comes
// up on images the installer pulled and never needs the module at all.
var _ = Describe("Module :: registry :: helm template :: the controller can reach its Secrets", func() {
	f := SetupHelmConfig(``)

	BeforeEach(func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("registry", v2Enabled)
		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())
	})

	It("may read the storage client secret and write the resolved auth secret", func() {
		role := f.KubernetesResource("Role", "d8-system", "registry:controller")
		Expect(role.Exists()).To(BeTrue())

		// The rule this encodes, which cost two cluster installs to get right: resourceNames
		// authorizes only the verbs that address an object already there — get, update,
		// patch, delete. A create names itself in the body, and a list names nothing at all,
		// so a rule carrying resourceNames never matches either and the request is refused.
		//
		// So the shape has to be: everything that reads or modifies these two Secrets is
		// named, `create` stands alone unnamed because it cannot be named, and list and watch
		// appear nowhere — the components read uncached for exactly that reason.
		named := map[string][]string{}
		var unnamed []string
		for _, rule := range role.Field("rules").Array() {
			isSecrets := false
			for _, resource := range rule.Get("resources").Array() {
				if resource.String() == "secrets" {
					isSecrets = true
				}
			}
			if !isSecrets {
				continue
			}

			names := rule.Get("resourceNames").Array()
			for _, verb := range rule.Get("verbs").Array() {
				if len(names) == 0 {
					unnamed = append(unnamed, verb.String())
					continue
				}
				for _, name := range names {
					named[name.String()] = append(named[name.String()], verb.String())
				}
			}
		}

		Expect(named).To(HaveKey("registry-storage-client"))
		Expect(named["registry-storage-client"]).To(ContainElement("get"))
		// Not the storage pod's own secret: beside the same read account it carries the sync account,
		// which writes into and deletes from the store, and nothing the controller does needs it.
		Expect(named).NotTo(HaveKey("registry-storage-access"),
			"the controller must not be able to read the sync account")

		Expect(named).To(HaveKey(constant.AuthSecretName))
		Expect(named[constant.AuthSecretName]).To(ContainElements("get", "update", "patch"),
			"the controller is the only writer of the credentials its layouts reference")

		// The other half of that contract, pinned from this side: the controller must never reach
		// for a delete on this Secret. A rule restricted by resourceNames cannot carry delete for
		// an object the API refuses to look up first, so the answer is 403 rather than 404 — and
		// this call stands ahead of the storage and the node layouts in the reconcile. A cluster
		// with an anonymous upstream and no cache has no credentials to resolve, and emptying the
		// Secret is what says so; deleting it left such a cluster with no layout at all.
		Expect(named[constant.AuthSecretName]).NotTo(ContainElement("delete"),
			"an empty set of credentials is written as an empty Secret, never deleted")

		Expect(unnamed).To(ConsistOf("create"),
			"create is the one verb that cannot be restricted by name; nothing else belongs "+
				"in an unnamed rule, least of all a read")

		for name, granted := range named {
			Expect(granted).NotTo(ContainElement("list"),
				"%s: list cannot be authorized by name, so this grant is a trap", name)
			Expect(granted).NotTo(ContainElement("watch"),
				"%s: watch cannot be authorized by name, so this grant is a trap", name)
			Expect(granted).NotTo(ContainElement("create"),
				"%s: create cannot be authorized by name, so this grant does nothing", name)
		}
	})
})

// The storage runs as root, and says so.
//
// Not a preference — a requirement of what it touches. The registry reads its certificate
// material from a Secret mount, and a Secret volume's files are owned by root with mode 0400;
// it writes its store to a hostPath owned by root on the node. The base image is distroless and
// runs as 64535, so an unset security context is not "root by default", it is "whatever the
// image says, decided in a file this one does not mention" — and the result is a pod that
// crash-loops on `permission denied` opening a token bundle that is plainly there.
var _ = Describe("Module :: registry :: helm template :: the storage runs as root explicitly", func() {
	f := SetupHelmConfig(``)

	BeforeEach(func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("registry", v2Enabled)
		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())
	})

	It("sets the user in the pod spec rather than inheriting it from the image", func() {
		sts := f.KubernetesResource("StatefulSet", "d8-system", "registry-storage")
		Expect(sts.Exists()).To(BeTrue())

		security := sts.Field("spec.template.spec.securityContext")
		Expect(security.Exists()).To(BeTrue(),
			"an unset security context takes the user from the distroless base image, which is not root")
		Expect(security.Get("runAsUser").Int()).To(BeEquivalentTo(0),
			"the registry reads root-owned 0400 files from a Secret mount and writes a root-owned hostPath")
		Expect(security.Get("runAsNonRoot").Bool()).To(BeFalse())
		Expect(security.Get("seccompProfile.type").String()).To(Equal("RuntimeDefault"))
	})
})

// Who may sign a token, and who may only check one.
//
// The registry answers the network; the auth service beside it issues the tokens the registry
// checks. Both facts have to hold at once: the signer needs the private key, and the registry
// must not have it — otherwise a compromised registry can mint a token granting more than it
// already holds. Getting this wrong in either direction is quiet. Without the key the auth
// container cannot start and every pull fails with a 401 raised two containers away; with the
// key in the shared mount nothing fails at all and the property is simply gone.
var _ = Describe("Module :: registry :: helm template :: only the auth service can sign tokens", func() {
	f := SetupHelmConfig(``)

	BeforeEach(func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("registry", v2Enabled)
		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())
	})

	It("gives the signing key to the auth service and to nothing else", func() {
		authConfig := f.KubernetesResource("Secret", "d8-system", "registry-storage-auth-config")
		Expect(authConfig.Exists()).To(BeTrue())
		// stringData, because that is how this secret is written: the config is meant to be
		// readable in a manifest review, and the key travels with it.
		Expect(authConfig.Field("stringData").Get("token\\.key").Exists()).To(BeTrue(),
			"without the signing key the auth service cannot start, and no pull can be authorized")

		pki := f.KubernetesResource("Secret", "d8-system", "registry-storage-pki")
		Expect(pki.Exists()).To(BeTrue())
		Expect(pki.Field("data").Get("token\\.crt").Exists()).To(BeTrue(),
			"the registry verifies tokens, so it needs the certificate")
		Expect(pki.Field("data").Get("token\\.key").Exists()).To(BeFalse(),
			"the registry answers the network; it must not be able to issue tokens")
	})

	It("points the auth service at the key it actually has", func() {
		authConfig := f.KubernetesResource("Secret", "d8-system", "registry-storage-auth-config")
		config := authConfig.Field("stringData").Get("auth_config\\.yaml").String()
		Expect(config).NotTo(BeEmpty())

		// The path has to name the mount only this container has, not the shared one.
		Expect(config).To(ContainSubstring(`key: "/auth/token.key"`))
		Expect(config).NotTo(ContainSubstring(`key: "/pki/token.key"`),
			"the shared PKI does not carry the signing key, so this path cannot resolve")
	})
})

// The address image references are rendered from, published for a reader outside this module.
//
// A global hook renders the image references of every embedded module, and until this
// existed it took the address from the `deckhouse-registry` secret — the contour this
// implementation removes. It runs before any module and cannot see module values, so the
// answer has to be a cluster object.
//
// What these specs are really about is the withdrawal. Its absence means "render images from
// the registry the cluster was installed with", and that has to be what happens the instant
// the module stops managing the pull path — including when the module is disabled outright,
// when no hook of it runs to clean up after itself. That is why the object is rendered by
// Helm rather than written by the hook: the release is what takes it away.
var _ = Describe("Module :: registry :: helm template :: the published image address", func() {
	f := SetupHelmConfig(``)

	renderWith := func(registryValues, imageAddress string) {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("registry", registryValues)
		if imageAddress != "" {
			f.ValuesSet("registry.internal.v2.imageAddress", imageAddress)
		}
		f.HelmRender()
	}

	published := func() object_store.KubeObject {
		return f.KubernetesResource("ConfigMap", "d8-system", "registry-image-address")
	}

	Context("managing the pull path, with every node applying its layout", func() {
		BeforeEach(func() { renderWith(v2Enabled, constant.HostWithPath) })

		It("publishes the in-cluster address", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(published().Exists()).To(BeTrue())
			Expect(published().Field("data.base").String()).To(Equal(constant.HostWithPath))
		})

		It("publishes the same address the nodes were given", func() {
			// Two halves of one decoupling: nodes learn this through bashible, the
			// platform through the ConfigMap. If they disagree, image references name a
			// registry the node's agent does not recognise as its own, and the agent
			// forwards them to an upstream that has never heard of the repository.
			config := decodeBashibleConfig(f.KubernetesResource("Secret", "d8-system", "registry-bashible-config"))
			Expect(config).To(ContainSubstring(published().Field("data.base").String()))
		})
	})

	Context("managing the pull path, before the nodes have applied their layouts", func() {
		BeforeEach(func() { renderWith(v2Enabled, "") })

		It("publishes nothing, so image references stay on the upstream registry", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(published().Exists()).To(BeFalse())
		})
	})

	Context("no longer managing the pull path", func() {
		// The address is still in the values — nothing clears it on the way to Unmanaged,
		// and the hook that would is beside the point here. It is the render condition
		// that has to withdraw the object.
		BeforeEach(func() { renderWith(v2EnabledUnmanaged, constant.HostWithPath) })

		It("withdraws it, so the cluster falls back to the registry it was installed with", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(published().Exists()).To(BeFalse())
		})
	})

	Context("leaving the pull path while the cluster still names the in-cluster registry", func() {
		// The whole decoupling, in one place. The alternative — withdrawing the service
		// together with the address — leaves the platform's own Deployment naming a registry
		// that no longer exists, and workloads unable to pull, until every release has been
		// re-rendered one at a time.
		//
		// The address is empty because the hook clears it the moment a drain starts, which
		// is what makes every render from then on name the upstream registry.
		BeforeEach(func() { renderWith(v2Draining, "") })

		It("withdraws the address at once, so the platform starts moving off it", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(published().Exists()).To(BeFalse())
		})

		It("keeps serving the address it just stopped advertising", func() {
			// Withdrawing both at the same time is the bug this exists to prevent: what has
			// not moved yet has to keep being able to pull.
			Expect(f.KubernetesResource("StatefulSet", "d8-system", "registry-storage").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("Service", "d8-system", "registry").Exists()).To(BeTrue())
			Expect(f.KubernetesResource("Deployment", "d8-system", "registry-controller").Exists()).To(BeTrue())
			Expect(f.KubernetesGlobalResource("RegistryConfig", "registry").Exists()).To(BeTrue())
		})

		It("keeps telling the nodes the same thing, so pulls keep going through the agent", func() {
			Expect(f.KubernetesResource("Secret", "d8-system", "registry-bashible-config").Exists()).To(BeTrue())
		})
	})

	Context("still on the previous implementation", func() {
		BeforeEach(func() { renderWith(v2Disabled, constant.HostWithPath) })

		It("publishes nothing", func() {
			// The previous implementation moves the address by rewriting the
			// `deckhouse-registry` secret. Publishing here would put two answers to one
			// question in front of the same global hook.
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(published().Exists()).To(BeFalse())
		})
	})
})

// The metrics have to be scrapable, which is a second grant and not the one next to it.
//
// `access-to-registry-prometheus-metrics` says Prometheus may READ these metrics. This one says the
// kube-rbac-proxy beside each component may ASK the API server whether the token it was handed is
// valid — a TokenReview it must be allowed to create. Having only the first is silent: every scrape
// was rejected with "cannot create resource tokenreviews", `up` was 0 for both components, no
// `d8_registry_*` series reached Prometheus, and all nine alerts this module ships were inert,
// because every one of their expressions opens with `max(d8_registry_managed) > 0`.
var _ = Describe("Module :: registry :: helm template :: v2 metrics are scrapable", func() {
	f := SetupHelmConfig(``)

	BeforeEach(func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		// The PodMonitor is rendered only where the CRD it is an instance of exists, so the
		// module that ships that CRD has to be in the fixture for this block to mean anything.
		f.ValuesSetFromYaml("global.enabledModules",
			`["vertical-pod-autoscaler", "registry", "prometheus", "operator-prometheus-crd"]`)
		f.ValuesSetFromYaml("registry", v2Enabled)
		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())
	})

	It("lets each component's kube-rbac-proxy authenticate the scraper", func() {
		for _, item := range []struct{ binding, account string }{
			{"d8:registry:controller:rbac-proxy", "registry-controller"},
			{"d8:registry:storage:rbac-proxy", "registry-storage"},
		} {
			binding := f.KubernetesGlobalResource("ClusterRoleBinding", item.binding)
			Expect(binding.Exists()).To(BeTrue(),
				"without this binding the proxy cannot create a TokenReview and every scrape is refused")
			Expect(binding.Field("roleRef.name").String()).To(Equal("d8:rbac-proxy"))
			Expect(binding.Field("subjects.0.name").String()).To(Equal(item.account))
			Expect(binding.Field("subjects.0.namespace").String()).To(Equal("d8-system"))
		}
	})

	// The other half, kept beside it so that removing either one fails here rather than in a
	// cluster three weeks later.
	It("lets Prometheus read them", func() {
		role := f.KubernetesResource("Role", "d8-system", "access-to-registry-prometheus-metrics")
		Expect(role.Exists()).To(BeTrue())

		monitor := f.KubernetesResource("PodMonitor", "d8-monitoring", "registry-controller")
		Expect(monitor.Exists()).To(BeTrue())
		Expect(monitor.Field("metadata.labels.prometheus").String()).To(Equal("main"),
			"Prometheus selects PodMonitors by this label; without it the target is never discovered")
	})

	// D8RegistryControllerDown asks whether anything answers on `job="registry-controller"`, and
	// the job is not written anywhere: Prometheus takes it from the pod's `app` label because the
	// PodMonitor says `jobLabel: app`. Changing either the label or that setting renames the job
	// under the rule, which then reads an absence on every cluster and fires on all of them.
	It("scrapes the controller under the job its availability alert asks about", func() {
		monitor := f.KubernetesResource("PodMonitor", "d8-monitoring", "registry-controller")
		Expect(monitor.Exists()).To(BeTrue())
		Expect(monitor.Field("spec.jobLabel").String()).To(Equal("app"))
		Expect(monitor.Field("spec.selector.matchLabels.app").String()).To(Equal("registry-controller"))

		controller := f.KubernetesResource("Deployment", "d8-system", "registry-controller")
		Expect(controller.Exists()).To(BeTrue(),
			"the alert is guarded by this Deployment existing, under this name and namespace")
		Expect(controller.Field("spec.template.metadata.labels.app").String()).To(Equal("registry-controller"))
	})
})

// The absence of an imagePullSecret is a decision, so it is pinned like one.
//
// Credentials for the registry live on the node — the agent writes them into containerd's per-registry
// configuration, and bashible writes them there before the agent exists — so a pod of this module needs
// none of its own, including on an air-gapped cluster pulling out of its own store.
//
// What the test protects is not the tidiness. `deckhouse-registry` is the contour design ADR decision 22
// asks to retire — written by dhctl, rendered by module 002 — and this module referencing it is exactly
// what made retiring it impossible. Someone adding the secret back "to be safe" would restore that
// dependency without meaning to, which is what this catches.
var _ = Describe("Module :: registry :: helm template :: v2 pulls without an imagePullSecret", func() {
	f := SetupHelmConfig(``)

	BeforeEach(func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("registry", v2AirGap)
		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())
	})

	It("the storage carries no imagePullSecrets", func() {
		storage := f.KubernetesResource("StatefulSet", "d8-system", "registry-storage")
		Expect(storage.Exists()).To(BeTrue())
		Expect(storage.Field("spec.template.spec.imagePullSecrets").Exists()).To(BeFalse(),
			"credentials come from the node; a secret here is a dependency on the contour ADR 22 retires")
	})

	It("the controller carries no imagePullSecrets", func() {
		controller := f.KubernetesResource("Deployment", "d8-system", "registry-controller")
		Expect(controller.Exists()).To(BeTrue())
		Expect(controller.Field("spec.template.spec.imagePullSecrets").Exists()).To(BeFalse())
	})
})
