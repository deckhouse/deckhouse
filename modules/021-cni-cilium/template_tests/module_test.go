/*
Copyright 2021 Flant JSC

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
	"os"
	"path/filepath"
	"testing"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	. "github.com/deckhouse/deckhouse/testing/helm"
)

func Test(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "")
}

const (
	globalValues = `
deckhouseVersion: test
enabledModules: ["vertical-pod-autoscaler", "prometheus", "operator-prometheus"]
clusterConfiguration:
  apiVersion: deckhouse.io/v1
  kind: ClusterConfiguration
  clusterDomain: cluster.local
  clusterType: Static
  kubernetesVersion: "Automatic"
  podSubnetCIDR: 10.111.0.0/16
  podSubnetNodeCIDRPrefix: "24"
  serviceSubnetCIDR: 10.222.0.0/16
discovery:
  clusterMasterCount: 3
  prometheusScrapeInterval: 30
  kubernetesVersion: "1.21.16"
  d8SpecificNodeCountByRole:
    system: 1
modules:
  https:
    mode: CustomCertificate
  publicDomainTemplate: "%s.example.com"
  placement: {}
`
	cniCiliumValues = `
bpfLBMode: "DSR"
internal:
  ipv4OptionsGuardMode: Audit
  ipv4OptionsGuardDefaultMode: Audit
  mode: "Direct"
  masqueradeMode: "BPF"
  hubble:
    certs:
      ca:
        cert: CERT
        key: KEY
      server:
        ca: CA
        key: KEY
        cert: CERT
    settings:
      extendedMetrics:
        enabled: false
        collectors: []
      flowLogs:
        enabled: false
        allowFilterList: []
        denyFilterList: []
        fieldMaskList: []
        fileMaxSizeMB: 10
  egressGatewaysMap:
    myeg:
      name: myeg
      nodeSelector:
        role: worker
      sourceIP:
        mode: VirtualIPAddress
        virtualIPAddress:
          ip: 10.2.2.8
  egressGatewayPolicies:
  - name: egp-dev
    egressGatewayName: myeg
    selectors:
    - podSelector:
        matchLabels:
          app: nginx
    destinationCIDRs:
    - 192.168.0.0/16
    excludedCIDRs:
    - 192.168.3.0/24
  - name: egp-dev-2
    egressGatewayName: myeg
    selectors:
    - podSelector:
        matchLabels:
          app: nginx-2
    destinationCIDRs:
    - 192.168.100.0/16
    excludedCIDRs:
    - 192.168.103.0/24
resourcesManagement:
  mode: VPA
  vpa:
    mode: Auto
    cpu:
      min: "50m"
      max: "2"
    memory:
      min: "256Mi"
      max: "2Gi"
nodePortAddresses: ["192.168.1.0/24", "10.10.10.0/24"]
`
)

const hubbleSettings = `
extendedMetrics:
  enabled: true
  collectors:
    - name: drop
      contextOptions: labelsContext=source_ip,source_namespace
    - name: flow
flowLogs:
  enabled: true
  allowFilterList:
    - verdict: ["DROPPED","ERROR"]
    - source_pod: ["kube-system/kube-dns"]
  denyFilterList:
    - source_pod: ["kube-system/"]
    - source_service: ["kube-system/kube-dns"]
  fieldMaskList: ["time","verdict"]
  fileMaxSizeMB: 30
`

func getSubdirs(dir string) ([]string, error) {
	var subdirs []string
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}

		if info.IsDir() && path != dir && filepath.Base(path) == info.Name() {
			subdirs = append(subdirs, info.Name())
			return filepath.SkipDir
		}

		return nil
	})

	if err != nil {
		return nil, err
	}

	return subdirs, nil
}

// The repository root: the tests run from modules/021-cni-cilium/template_tests.
var repoRoot = func() string {
	wd, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	return filepath.Join(wd, "..", "..", "..")
}()

var (
	// Templates of the edition overlays, rendered together with the module as in the editions that have them.
	ciliumEETemplatesPaths = []string{
		filepath.Join(repoRoot, "ee/se-plus/modules/021-cni-cilium/templates") + "/",
		filepath.Join(repoRoot, "ee/modules/021-cni-cilium/templates") + "/",
	}
	ciliumCETempaltesPath = filepath.Join(repoRoot, "modules/021-cni-cilium/templates") + "/"
)

var _ = Describe("Module :: cniCilium :: helm template ::", func() {

	BeforeSuite(func() {
		for _, edition := range []string{"ee", "ee/se-plus"} {
			translations := filepath.Join(repoRoot, edition, "modules/021-cni-cilium/i18n/security-policy-exceptions")
			entries, err := os.ReadDir(translations)
			Expect(err).ShouldNot(HaveOccurred())
			for _, entry := range entries {
				link := filepath.Join(repoRoot, "modules/021-cni-cilium/i18n/security-policy-exceptions", entry.Name())
				Expect(os.Symlink(filepath.Join(translations, entry.Name()), link)).To(Succeed())
			}
		}
		for _, eePath := range ciliumEETemplatesPaths {
			subDirs, err := getSubdirs(eePath)
			Expect(err).ShouldNot(HaveOccurred())
			for _, subDir := range subDirs {
				err := os.Symlink(eePath+subDir, ciliumCETempaltesPath+subDir)
				Expect(err).ShouldNot(HaveOccurred())
			}
		}
	})

	AfterSuite(func() {
		for _, edition := range []string{"ee", "ee/se-plus"} {
			translations := filepath.Join(repoRoot, edition, "modules/021-cni-cilium/i18n/security-policy-exceptions")
			entries, err := os.ReadDir(translations)
			Expect(err).ShouldNot(HaveOccurred())
			for _, entry := range entries {
				link := filepath.Join(repoRoot, "modules/021-cni-cilium/i18n/security-policy-exceptions", entry.Name())
				Expect(os.Remove(link)).To(Succeed())
			}
		}
		for _, eePath := range ciliumEETemplatesPaths {
			subDirs, err := getSubdirs(eePath)
			Expect(err).ShouldNot(HaveOccurred())
			for _, subDir := range subDirs {
				err := os.Remove(ciliumCETempaltesPath + subDir)
				Expect(err).ShouldNot(HaveOccurred())
			}
		}
	})

	f := SetupHelmConfig(``)

	Context("Cluster with cniCilium", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("cniCilium", cniCiliumValues)
			f.HelmRender()
		})

		It("Renders ConfigMap cilium-config with expected keys", func() {
			cm := f.KubernetesResource("ConfigMap", "d8-cni-cilium", "cilium-config")
			Expect(cm.Exists()).To(BeTrue())

			Expect(cm.Field("data.nodeport-addresses").String()).To(Equal("192.168.1.0/24,10.10.10.0/24"))
		})

		It("Everything must render properly", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			cegp1 := f.KubernetesGlobalResource("CiliumEgressGatewayPolicy", "d8.egp-dev")
			Expect(cegp1.Exists()).To(BeTrue())
			Expect(cegp1.Field("spec.destinationCIDRs").String()).To(MatchJSON(`["192.168.0.0/16"]`))
			Expect(cegp1.Field("spec.excludedCIDRs").String()).To(MatchJSON(`["192.168.3.0/24"]`))
			Expect(cegp1.Field("spec.selectors").String()).To(MatchJSON(`[{"podSelector": {"matchLabels": {"app": "nginx"}}}]`))
			Expect(cegp1.Field("spec.egressGateway.nodeSelector.matchLabels").String()).To(MatchJSON(`{"egress-gateway.network.deckhouse.io/active-for-myeg": ""}`))

			cegp2 := f.KubernetesGlobalResource("CiliumEgressGatewayPolicy", "d8.egp-dev-2")
			Expect(cegp2.Exists()).To(BeTrue())
			Expect(cegp2.Field("spec.destinationCIDRs").String()).To(MatchJSON(`["192.168.100.0/16"]`))
			Expect(cegp2.Field("spec.excludedCIDRs").String()).To(MatchJSON(`["192.168.103.0/24"]`))
			Expect(cegp2.Field("spec.selectors").String()).To(MatchJSON(`[{"podSelector": {"matchLabels": {"app": "nginx-2"}}}]`))
			Expect(cegp2.Field("spec.egressGateway.nodeSelector.matchLabels").String()).To(MatchJSON(`{"egress-gateway.network.deckhouse.io/active-for-myeg": ""}`))

			ceds := f.KubernetesResource("Daemonset", "d8-cni-cilium", "egress-gateway-agent")
			Expect(ceds.Exists()).To(BeTrue())

			Expect(ceds.Field("spec.template.spec.containers").String()).To(MatchJSON(`[
			{
            "command": [
              "/egress-gateway-agent"
            ],
            "env": [
              {
                "name": "NODE_NAME",
                "valueFrom": {
                  "fieldRef": {
                    "fieldPath": "spec.nodeName"
                  }
                }
              },
              {
                "name": "KUBERNETES_SERVICE_HOST",
                "value": "127.0.0.1"
              },
              {
                "name": "KUBERNETES_SERVICE_PORT",
                "value": "6445"
              }
            ],
            "image": "registry.example.com@imageHash-cniCilium-egressGatewayAgent",
            "livenessProbe": {
              "failureThreshold": 3,
              "httpGet": {
                "host": "127.0.0.1",
                "path": "/healthz",
                "port": 9870
              },
              "initialDelaySeconds": 10,
              "periodSeconds": 10,
              "successThreshold": 1,
              "timeoutSeconds": 1
            },
            "name": "egress-gateway-agent",
            "readinessProbe": {
              "failureThreshold": 3,
              "httpGet": {
                "host": "127.0.0.1",
                "path": "/readyz",
                "port": 9870
              },
              "initialDelaySeconds": 10,
              "periodSeconds": 10,
              "successThreshold": 1,
              "timeoutSeconds": 1
            },
            "resources": {
              "requests": {
                "cpu": "10m",
                "ephemeral-storage": "50Mi",
                "memory": "50Mi"
              }
            },
            "securityContext": {
              "allowPrivilegeEscalation": false,
              "capabilities": {
                "add": [
                  "NET_RAW"
                ],
                "drop": [
                  "ALL"
                ]
              },
              "readOnlyRootFilesystem": true
            }
          }
]`))
		})

	})

	Context("Static cluster with infra-provider-baremetal", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("global.enabledModules", `[vertical-pod-autoscaler, prometheus, operator-prometheus, infra-provider-baremetal]`)
			f.ValuesSetFromYaml("cniCilium", cniCiliumValues)
			f.HelmRender()
		})

		It("tolerates the CSI bootstrap taint on Cilium DaemonSets", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			for _, daemonSetName := range []string{"agent", "safe-agent-updater"} {
				daemonSet := f.KubernetesResource("DaemonSet", "d8-cni-cilium", daemonSetName)
				Expect(daemonSet.Exists()).To(BeTrue())
				Expect(daemonSet.Field("spec.template.spec.tolerations").String()).To(ContainSubstring("node.deckhouse.io/csi-not-bootstrapped"))
			}
		})
	})

	Context("ConfigMap cilium-config rendering (hubble enabled, extended metrics + flow logs)", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("cniCilium", cniCiliumValues)

			// Enable cilium-hubble module
			f.ValuesSetFromYaml("global.enabledModules", `[vertical-pod-autoscaler, prometheus, operator-prometheus, cilium-hubble]`)

			// Enable hubble settings
			f.ValuesSetFromYaml("cniCilium.internal.hubble.settings", hubbleSettings)

			f.HelmRender()
		})

		It("Renders ConfigMap cilium-config with expected hubble keys", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			cm := f.KubernetesResource("ConfigMap", "d8-cni-cilium", "cilium-config")
			Expect(cm.Exists()).To(BeTrue())

			Expect(cm.Field("data.enable-hubble").String()).To(Equal("true"))
			Expect(cm.Field("data.enable-hubble-open-metrics").String()).To(Equal("true"))
			Expect(cm.Field("data.hubble-metrics-server").String()).To(Equal("127.0.0.1:9091"))

			metrics := cm.Field("data.hubble-metrics").String()
			Expect(metrics).To(ContainSubstring("drop:labelsContext=source_ip,source_namespace"))
			Expect(metrics).To(ContainSubstring("flow"))

			Expect(cm.Field("data.hubble-export-file-path").String()).To(Equal("/var/log/cilium/hubble/flow.log"))
			Expect(cm.Field("data.hubble-export-file-max-size-mb").String()).To(Equal("30"))
			Expect(cm.Field("data.hubble-export-allowlist").String()).To(Equal(`{"verdict":["DROPPED","ERROR"]} {"source_pod":["kube-system/kube-dns"]}`))
			Expect(cm.Field("data.hubble-export-denylist").String()).To(Equal(`{"source_pod":["kube-system/"]} {"source_service":["kube-system/kube-dns"]}`))
			Expect(cm.Field("data.hubble-export-fieldmask").String()).To(Equal("time verdict"))
		})
	})

	Context("ConfigMap cilium-config rendering (hubble module disabled)", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("cniCilium", cniCiliumValues)

			f.HelmRender()
		})

		It("Renders ConfigMap cilium-config with disabled cilium-hubble module and without hubble export/metrics keys", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			cm := f.KubernetesResource("ConfigMap", "d8-cni-cilium", "cilium-config")
			Expect(cm.Exists()).To(BeTrue())

			Expect(cm.Field("data.enable-hubble").String()).To(Equal("false"))
			Expect(cm.Field("data.hubble-metrics-server").Exists()).To(BeFalse())
			Expect(cm.Field("data.hubble-metrics").Exists()).To(BeFalse())
			Expect(cm.Field("data.hubble-export-file-path").Exists()).To(BeFalse())
			Expect(cm.Field("data.hubble-export-allowlist").Exists()).To(BeFalse())
			Expect(cm.Field("data.hubble-export-denylist").Exists()).To(BeFalse())
			Expect(cm.Field("data.hubble-export-fieldmask").Exists()).To(BeFalse())
		})
	})

	Context("ipv4-options-guard", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global", globalValues)
			// Renders the SecurityPolicyException the sidecar host paths are checked against.
			f.ValuesSetFromYaml("global.enabledModules", `[vertical-pod-autoscaler, prometheus, operator-prometheus, admission-policy-engine]`)
			f.ValuesSet("global.modulesImages", GetModulesImages())
			f.ValuesSetFromYaml("cniCilium", cniCiliumValues)
		})

		It("runs the sidecar in Audit and strips the DSR option by default", func() {
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			ds := f.KubernetesResource("DaemonSet", "d8-cni-cilium", "agent")
			Expect(ds.Field(`spec.template.spec.containers.#(name=="ipv4-options-guard").securityContext.privileged`).Bool()).To(BeTrue())
			Expect(ds.Field(`spec.template.spec.containers.#(name=="ipv4-options-guard").volumeMounts.#(name=="cilium-netns").mountPropagation`).String()).To(Equal("HostToContainer"))
			// The state is kept on the host /run, and nothing comes from the host /etc: it is read-only
			// on Deckhouse Engine, where a hostPath there keeps the whole CNI agent pod from starting.
			Expect(ds.Field(`spec.template.spec.volumes.#(name=="ipv4-options-guard-state").hostPath.path`).String()).To(Equal("/run/ipv4-options-guard"))
			Expect(ds.Field(`spec.template.spec.containers.#(name=="ipv4-options-guard").volumeMounts.#(name=="ipv4-options-guard-state").mountPath`).String()).To(Equal("/run/ipv4-options-guard"))
			var allowedHostPaths []string
			for _, allowed := range f.KubernetesResource("SecurityPolicyException", "d8-cni-cilium", "agent").Field("spec.volumes.hostPath.allowedValues.#.path").Array() {
				allowedHostPaths = append(allowedHostPaths, allowed.String())
			}
			for _, mount := range ds.Field(`spec.template.spec.containers.#(name=="ipv4-options-guard").volumeMounts.#.name`).Array() {
				hostPath := ds.Field(`spec.template.spec.volumes.#(name=="` + mount.String() + `").hostPath.path`)
				if !hostPath.Exists() {
					continue
				}
				Expect(hostPath.String()).NotTo(HavePrefix("/etc"), "volume %s", mount.String())
				Expect(allowedHostPaths).To(ContainElement(hostPath.String()), "volume %s", mount.String())
			}
			Expect(ds.Field(`spec.template.spec.containers.#(name=="ipv4-options-guard").volumeMounts.#(name=="ipv4-options-guard-sbin").mountPath`).String()).To(Equal("/sbin"))
			Expect(ds.Field(`spec.template.spec.containers.#(name=="kube-rbac-proxy").env.#(name=="KUBE_RBAC_PROXY_CONFIG").value`).String()).To(ContainSubstring("path: /ipv4-options-guard/metrics"))

			Expect(f.KubernetesResource("ConfigMap", "d8-cni-cilium", "ipv4-options-guard").Field("data.settings\\.json").String()).To(MatchJSON(`{"mode":"Audit"}`))
			Expect(f.KubernetesResource("ConfigMap", "d8-cni-cilium", "ipv4-options-guard").Field("data.defaultMode").String()).To(Equal("Audit"))
			Expect(f.KubernetesResource("ConfigMap", "d8-cni-cilium", "cilium-config").Field("data.bpf-lb-dsr-strip-ipv4-option").String()).To(Equal("true"))
			Expect(f.KubernetesResource("PodMonitor", "d8-monitoring", "cilium-agent").Field(`spec.podMetricsEndpoints.#(path=="/ipv4-options-guard/metrics")`).Exists()).To(BeTrue())

			sau := f.KubernetesResource("DaemonSet", "d8-cni-cilium", "safe-agent-updater")
			Expect(sau.Field(`spec.template.spec.initContainers.#(name=="prepull-image-ipv4-options-guard").image`).String()).To(ContainSubstring("ipv4OptionsGuard"))
			Expect(sau.Field(`spec.template.spec.containers.#(name=="pause-ipv4-options-guard").command.0`).String()).To(Equal("/pause"))
		})

		It("passes the settings and stops stripping the DSR option when Disabled", func() {
			f.ValuesSetFromYaml("cniCilium.ipv4OptionsGuard", `{mode: Disabled, disableMPTCP: true, allowKernelModuleLoad: false}`)
			f.ValuesSet("cniCilium.internal.ipv4OptionsGuardMode", "Disabled")
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			Expect(f.KubernetesResource("ConfigMap", "d8-cni-cilium", "ipv4-options-guard").Field("data.settings\\.json").String()).
				To(MatchJSON(`{"mode":"Disabled","disableMPTCP":true,"allowKernelModuleLoad":false}`))
			Expect(f.KubernetesResource("ConfigMap", "d8-cni-cilium", "cilium-config").Field("data.bpf-lb-dsr-strip-ipv4-option").Exists()).To(BeFalse())
		})

		It("does not strip the DSR option without DSR", func() {
			f.ValuesSet("cniCilium.bpfLBMode", "SNAT")
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(f.KubernetesResource("ConfigMap", "d8-cni-cilium", "cilium-config").Field("data.bpf-lb-dsr-strip-ipv4-option").Exists()).To(BeFalse())

			f.ValuesSet("cniCilium.bpfLBMode", "Hybrid")
			f.ValuesSet("cniCilium.internal.mode", "VXLAN")
			f.HelmRender()
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			Expect(f.KubernetesResource("ConfigMap", "d8-cni-cilium", "cilium-config").Field("data.bpf-lb-dsr-strip-ipv4-option").Exists()).To(BeFalse())
		})
	})
})
