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

package hooks

/*
1. No nodes in the cluster;
2. Some nodes exist;
3. There are Pods with control-plane.
*/

import (
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/ginkgo/extensions/table"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/util/version"

	"github.com/deckhouse/deckhouse/go_lib/dependency/requirements"
	"github.com/deckhouse/deckhouse/go_lib/k8sversions"
	. "github.com/deckhouse/deckhouse/testing/hooks"
)

type input struct {
	nodeVersions         []string
	configVersion        string
	controlPlaneVersions []string
	apiserverVersions    []string // nil uses controlPlaneVersions; an empty slice models bootstrap

	// The three interchangeable sources of the maxUsed floor, in descending freshness. An empty
	// string means "this source has nothing", which is a supported state for each of them.
	maxUsedInValues            string
	maxUsedInConfigMap         string
	maxUsedControlPlaneVersion string // the d8-cluster-configuration Secret key (migration seed)

	defaultVersionInSecret string
}

type output struct {
	maxUsedControlPlaneVersion string
	effectiveVersion           string
	minUsedVersion             string
}

func nodeVersions(minor string, patches ...int) []string {
	versions := make([]string, len(patches))
	for i, patch := range patches {
		versions[i] = fmt.Sprintf("v%s.%d", minor, patch)
	}
	return versions
}

func controlPlaneVersions(minor string) []string {
	return []string{minor, minor, minor}
}

func setStateFromTestCase(hec *HookExecutionConfig, caseInput input) {
	const nodeTemplate = `
---
apiVersion: v1
kind: Node
metadata:
  name: test-<<INDEX>>
status:
  nodeInfo:
    kubeletVersion: "<<PLACEHOLDER>>"
`

	const kubeApiserverPodTemplate = `
---
apiVersion: v1
kind: Pod
metadata:
  name: kube-apiserver-kube-master-<<INDEX>>
  namespace: kube-system
  labels:
    component: kube-apiserver
    tier: control-plane
  annotations:
    control-plane-manager.deckhouse.io/kubernetes-version: "<<PLACEHOLDER>>"
`

	const kubeControllerManagerPodTemplate = `
---
apiVersion: v1
kind: Pod
metadata:
  name: kube-controller-manager-kube-master-<<INDEX>>
  namespace: kube-system
  labels:
    component: kube-controller-manager
    tier: control-plane
  annotations:
    control-plane-manager.deckhouse.io/kubernetes-version: "<<PLACEHOLDER>>"
`

	const kubeSchedulerPodTemplate = `
---
apiVersion: v1
kind: Pod
metadata:
  name: kube-scheduler-kube-master-<<INDEX>>
  namespace: kube-system
  labels:
    component: kube-scheduler
    tier: control-plane
  annotations:
    control-plane-manager.deckhouse.io/kubernetes-version: "<<PLACEHOLDER>>"
`

	const d8ConfigurationSecretTemplate = `
---
apiVersion: v1
kind: Secret
metadata:
  name: d8-cluster-configuration
  namespace: kube-system
data:
  <<PLACEHOLDER_MAX_USED>>
  <<PLACEHOLDER_DEFAULT>>
`

	const clusterKubernetesConfigMapTemplate = `
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: d8-cluster-kubernetes
  namespace: kube-system
data:
  spec: |
    desiredVersion: "<<PLACEHOLDER_DESIRED>>"
    updateMode: Manual
  status: |
    maxUsedKubernetesVersion: "<<PLACEHOLDER_MAX_USED>>"
`

	var b strings.Builder

	for index, nodeVersion := range caseInput.nodeVersions {
		nodeManifest := strings.ReplaceAll(nodeTemplate, "<<PLACEHOLDER>>", nodeVersion)
		nodeManifest = strings.ReplaceAll(nodeManifest, "<<INDEX>>", strconv.Itoa(index))

		b.WriteString(nodeManifest)
	}

	for index, controlPlaneVersion := range caseInput.controlPlaneVersions {
		kubeApiserverManifest := strings.ReplaceAll(kubeApiserverPodTemplate, "<<PLACEHOLDER>>", controlPlaneVersion)
		kubeApiserverManifest = strings.ReplaceAll(kubeApiserverManifest, "<<INDEX>>", strconv.Itoa(index))
		if caseInput.apiserverVersions == nil {
			b.WriteString(kubeApiserverManifest)
		}

		kubeControllerManager := strings.ReplaceAll(kubeControllerManagerPodTemplate, "<<PLACEHOLDER>>", controlPlaneVersion)
		kubeControllerManager = strings.ReplaceAll(kubeControllerManager, "<<INDEX>>", strconv.Itoa(index))
		b.WriteString(kubeControllerManager)

		kubeSchedulerManifest := strings.ReplaceAll(kubeSchedulerPodTemplate, "<<PLACEHOLDER>>", controlPlaneVersion)
		kubeSchedulerManifest = strings.ReplaceAll(kubeSchedulerManifest, "<<INDEX>>", strconv.Itoa(index))
		b.WriteString(kubeSchedulerManifest)
	}

	for index, version := range caseInput.apiserverVersions {
		manifest := strings.ReplaceAll(kubeApiserverPodTemplate, "<<PLACEHOLDER>>", version)
		b.WriteString(strings.ReplaceAll(manifest, "<<INDEX>>", strconv.Itoa(index)))
	}

	// Both Secret keys are omitted rather than emitted empty when unset: an empty value is not the
	// same state as an absent key, and only the absent one models a cluster that has never
	// recorded the version.
	maxUsedInSecret := ""
	if caseInput.maxUsedControlPlaneVersion != "" {
		maxUsedInSecret = fmt.Sprintf("maxUsedControlPlaneKubernetesVersion: %s", base64.StdEncoding.EncodeToString([]byte(caseInput.maxUsedControlPlaneVersion)))
	}
	secretContent := strings.ReplaceAll(d8ConfigurationSecretTemplate, "<<PLACEHOLDER_MAX_USED>>", maxUsedInSecret)
	deckhouseDefaultKubernetesVersion := ""
	if caseInput.defaultVersionInSecret != "" {
		deckhouseDefaultKubernetesVersion = fmt.Sprintf("deckhouseDefaultKubernetesVersion: %s", base64.StdEncoding.EncodeToString([]byte(caseInput.defaultVersionInSecret)))
	}
	b.WriteString(strings.ReplaceAll(secretContent, "<<PLACEHOLDER_DEFAULT>>", deckhouseDefaultKubernetesVersion))

	if caseInput.maxUsedInConfigMap != "" {
		configMap := strings.ReplaceAll(clusterKubernetesConfigMapTemplate, "<<PLACEHOLDER_MAX_USED>>", caseInput.maxUsedInConfigMap)
		configMap = strings.ReplaceAll(configMap, "<<PLACEHOLDER_DESIRED>>", caseInput.configVersion)
		b.WriteString(configMap)
	}

	clusterConf := fmt.Sprintf(`
apiVersion: deckhouse.io/v1
cloud:
  prefix: sandbox
  provider: OpenStack
clusterDomain: cluster.local
clusterType: Cloud
defaultCRI: Containerd
kind: ClusterConfiguration
kubernetesVersion: "%s"
podSubnetCIDR: 10.111.0.0/16
podSubnetNodeCIDRPrefix: "24"
serviceSubnetCIDR: 10.222.0.0/16
`, caseInput.configVersion)
	hec.ValuesSetFromYaml("global.clusterConfiguration", []byte(clusterConf))
	hec.ValuesSet("global.discovery.targetKubernetesVersion", caseInput.configVersion)
	if caseInput.maxUsedInValues != "" {
		hec.ValuesSet("controlPlaneManager.internal.maxUsedKubernetesVersion", caseInput.maxUsedInValues)
	}
	hec.BindingContexts.Set(hec.KubeStateSet(b.String()))
}

var _ = Describe("Modules :: control-plane-manager :: hooks :: effective_kubernetes_version ::", func() {
	// These scenarios model relative minor distances, even outside the edition's release window.
	base := version.MustParseGeneric(k8sversions.Default().MajorMinor)
	older := base.OffsetMinor(-2).String()
	previous := base.OffsetMinor(-1).String()
	current := base.String()
	next := base.OffsetMinor(1).String()
	newer := base.OffsetMinor(2).String()

	DefaultKubernetesVersion = current

	Context("Empty cluster", func() {
		f := HookExecutionConfigInit(`{"controlPlaneManager":{"internal": {}}}`, `{}`)

		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(``))
			f.RunHook()
		})

		It("Hook must fail", func() {
			Expect(f).NotTo(ExecuteSuccessfully())
			Expect(f.GoHookError.Error()).To(BeEquivalentTo("kubernetesVersion required (global.discovery.targetKubernetesVersion is empty)"))
		})
	})

	Context("Empty cluster", func() {
		f := HookExecutionConfigInit(`{"controlPlaneManager":{"internal": {}}}`, `{}`)

		DescribeTable("version change",
			func(in input, out output) {
				setStateFromTestCase(f, in)
				f.RunHook()

				Expect(f).To(ExecuteSuccessfully())

				// maxUsed now travels through values (and from there into the DaemonSet env and
				// the ConfigMap), not through the Secret.
				Expect(f.ValuesGet("controlPlaneManager.internal.maxUsedKubernetesVersion").String()).To(Equal(out.maxUsedControlPlaneVersion))

				d8ClusterConfigSecret := f.KubernetesResource("Secret", "kube-system", "d8-cluster-configuration")
				// The Secret key is read as a migration seed and never written back: whatever the
				// fixture put there must survive the hook untouched.
				decodedMaxUsedKubernetesVersion, err := base64.StdEncoding.DecodeString(d8ClusterConfigSecret.Field("data.maxUsedControlPlaneKubernetesVersion").String())
				Expect(err).To(BeNil())
				Expect(string(decodedMaxUsedKubernetesVersion)).To(Equal(in.maxUsedControlPlaneVersion))

				defaultKubernetesVersion, err := base64.StdEncoding.DecodeString(d8ClusterConfigSecret.Field("data.deckhouseDefaultKubernetesVersion").String())
				Expect(err).To(BeNil())
				Expect(string(defaultKubernetesVersion)).To(Equal(DefaultKubernetesVersion))

				Expect(f.ValuesGet("controlPlaneManager.internal.effectiveKubernetesVersion").String()).To(Equal(out.effectiveVersion))

				minVer, ok := requirements.GetValue(minK8sVersionRequirementKey)
				Expect(ok).To(BeTrue())
				Expect(minVer.(string)).To(Equal(out.minUsedVersion))
			},
			Entry("upgrade: Node version lower than control plane, do not allow to bump effective version and max used version",
				input{
					nodeVersions:               nodeVersions(older, 3, 1, 5, 2),
					maxUsedControlPlaneVersion: previous,
					configVersion:              current,
					controlPlaneVersions:       controlPlaneVersions(previous),
				},
				output{
					maxUsedControlPlaneVersion: previous,
					effectiveVersion:           previous,
					minUsedVersion:             older + ".1",
				},
			),
			Entry("upgrade: control plane and nodes are on the same version, allow bumping effective version and max used version", input{
				nodeVersions:               nodeVersions(older, 10, 3, 5, 2),
				maxUsedControlPlaneVersion: older,
				configVersion:              previous,
				controlPlaneVersions:       controlPlaneVersions(older),
			},
				output{
					maxUsedControlPlaneVersion: previous,
					effectiveVersion:           previous,
					minUsedVersion:             older + ".2",
				},
			),
			Entry("upgrade: control plane and nodes are on the same version (but kube-scheduler is on a lower version), do not bump effective version and max used version",
				input{
					nodeVersions:               nodeVersions(previous, 10, 3, 5, 2),
					maxUsedControlPlaneVersion: previous,
					configVersion:              current,
					controlPlaneVersions:       []string{previous, previous, older},
				},
				output{
					maxUsedControlPlaneVersion: previous,
					effectiveVersion:           previous,
					minUsedVersion:             previous + ".2",
				},
			),
			Entry("downgrade: control plane and nodes are on the same version, do not lower effective version",
				input{
					nodeVersions:               nodeVersions(previous, 10, 3, 5, 2),
					maxUsedControlPlaneVersion: previous,
					configVersion:              older,
					controlPlaneVersions:       controlPlaneVersions(previous),
				},
				output{
					maxUsedControlPlaneVersion: previous,
					effectiveVersion:           previous,
					minUsedVersion:             previous + ".2",
				},
			),
			Entry("downgrade: nodes are downgraded already, lower effective version",
				input{
					nodeVersions:               nodeVersions(previous, 10, 3, 5, 2),
					maxUsedControlPlaneVersion: previous,
					configVersion:              older,
					controlPlaneVersions:       controlPlaneVersions(current),
				},
				output{
					maxUsedControlPlaneVersion: current,
					effectiveVersion:           current,
					minUsedVersion:             previous + ".2",
				},
			),
			Entry("downgrade: nodes are downgraded already, but configVersion is 2 minor versions lower, lower effective version by one",
				input{
					nodeVersions:               nodeVersions(previous, 10, 3, 5, 2),
					maxUsedControlPlaneVersion: current,
					configVersion:              older,
					controlPlaneVersions:       controlPlaneVersions(current),
				},
				output{
					maxUsedControlPlaneVersion: current,
					effectiveVersion:           previous,
					minUsedVersion:             previous + ".2",
				},
			),
			Entry("downgrade: nodes are downgraded already, but maxUsedControlPlaneVersion does not allow us to downgrade by more than 1",
				input{
					nodeVersions:               nodeVersions(older, 4, 3, 5, 2),
					maxUsedControlPlaneVersion: current,
					configVersion:              older,
					controlPlaneVersions:       controlPlaneVersions(previous),
				},
				output{
					maxUsedControlPlaneVersion: current,
					effectiveVersion:           previous,
					minUsedVersion:             older + ".2",
				},
			),
			Entry("downgrade: nodes are downgraded already, maxUsedControlPlaneVersion does not allow us to downgrade by more than 1, but we already violating maxUsedControlPlaneVersion",
				input{
					nodeVersions:               nodeVersions(older, 4, 3, 5, 2),
					maxUsedControlPlaneVersion: next,
					configVersion:              previous,
					controlPlaneVersions:       controlPlaneVersions(previous),
				},
				output{
					maxUsedControlPlaneVersion: next,
					effectiveVersion:           previous,
					minUsedVersion:             older + ".2",
				},
			),
			Entry("deckhouse default version should be changed",
				input{
					nodeVersions:               nodeVersions(older, 4, 3, 5, 2),
					maxUsedControlPlaneVersion: next,
					configVersion:              previous,
					controlPlaneVersions:       controlPlaneVersions(previous),
					defaultVersionInSecret:     previous,
				},
				output{
					maxUsedControlPlaneVersion: next,
					effectiveVersion:           previous,
					minUsedVersion:             older + ".2",
				},
			),
			// Recording a distant target instead of the first upgrade step would permanently
			// raise the downgrade floor on a typo.
			Entry("no history anywhere: maxUsed follows the effective version, not the declared one",
				input{
					nodeVersions:         nodeVersions(older, 4, 3, 5, 2),
					configVersion:        newer,
					controlPlaneVersions: controlPlaneVersions(older),
				},
				output{
					maxUsedControlPlaneVersion: previous,
					effectiveVersion:           previous,
					minUsedVersion:             older + ".2",
				},
			),
			// Upgrade from a release that only ever wrote the Secret: the ConfigMap key and values
			// are both empty, and the floor must still come out at the historical maximum instead
			// of collapsing onto the version the cluster happens to sit on today.
			Entry("upgrade from the previous release: the Secret alone carries the floor",
				input{
					nodeVersions:               nodeVersions(previous, 4, 3, 5, 2),
					maxUsedControlPlaneVersion: next,
					configVersion:              previous,
					controlPlaneVersions:       controlPlaneVersions(previous),
				},
				output{
					maxUsedControlPlaneVersion: next,
					effectiveVersion:           previous,
					minUsedVersion:             previous + ".2",
				},
			),
			Entry("the ConfigMap outranks a stale Secret",
				input{
					nodeVersions:               nodeVersions(previous, 4, 3, 5, 2),
					maxUsedControlPlaneVersion: previous,
					maxUsedInConfigMap:         next,
					configVersion:              previous,
					controlPlaneVersions:       controlPlaneVersions(previous),
				},
				output{
					maxUsedControlPlaneVersion: next,
					effectiveVersion:           previous,
					minUsedVersion:             previous + ".2",
				},
			),
			// values hold what this hook published on its previous run, before the DaemonSet
			// rolled out and update-observer could write it down. Without this source the floor
			// would drop back for the duration of the rollout.
			Entry("values outrank a ConfigMap that has not caught up yet",
				input{
					nodeVersions:               nodeVersions(previous, 4, 3, 5, 2),
					maxUsedControlPlaneVersion: previous,
					maxUsedInConfigMap:         current,
					maxUsedInValues:            next,
					configVersion:              previous,
					controlPlaneVersions:       controlPlaneVersions(previous),
				},
				output{
					maxUsedControlPlaneVersion: next,
					effectiveVersion:           previous,
					minUsedVersion:             previous + ".2",
				},
			),
			// The floor gates the downgrade step: standing exactly on it means the downgrade has
			// not started yet, so one minor down is allowed.
			Entry("the ConfigMap floor gates the downgrade step",
				input{
					nodeVersions:         nodeVersions(previous, 10, 3, 5, 2),
					maxUsedInConfigMap:   current,
					configVersion:        older,
					controlPlaneVersions: controlPlaneVersions(current),
				},
				output{
					maxUsedControlPlaneVersion: current,
					effectiveVersion:           previous,
					minUsedVersion:             previous + ".2",
				},
			),
		)
	})

	Context("Observed apiserver minimum", func() {
		f := HookExecutionConfigInit(`{"controlPlaneManager":{"internal": {}}}`, `{}`)

		DescribeTable("publishes only the apiserver minimum",
			func(components, apiserverVersions []string, want string) {
				setStateFromTestCase(f, input{
					nodeVersions: nodeVersions(older, 1), configVersion: older,
					maxUsedControlPlaneVersion: previous,
					controlPlaneVersions:       components, apiserverVersions: apiserverVersions,
				})
				f.RunHook()
				Expect(f).To(ExecuteSuccessfully())
				Expect(f.ValuesGet("controlPlaneManager.internal.minAPIServerKubernetesVersion").String()).To(Equal(want))
			},
			Entry("mixed apiserver versions", []string{previous}, []string{previous + ".2", older + ".12"}, older),
			Entry("old scheduler and controller-manager do not lower it", []string{older}, []string{previous + ".2", previous + ".1"}, previous),
			Entry("bootstrap has no observed apiserver minimum", []string{older}, []string{}, ""),
		)

		It("fails on an invalid observed version without publishing a new minimum", func() {
			setStateFromTestCase(f, input{
				nodeVersions: nodeVersions(older, 1), configVersion: previous,
				maxUsedControlPlaneVersion: older,
				controlPlaneVersions:       []string{older}, apiserverVersions: []string{"invalid-version"},
			})
			f.ValuesSet("controlPlaneManager.internal.minAPIServerKubernetesVersion", older)
			f.RunHook()
			Expect(f).NotTo(ExecuteSuccessfully())
			Expect(f.GoHookError.Error()).To(ContainSubstring("invalid semver"))
			Expect(f.ValuesGet("controlPlaneManager.internal.minAPIServerKubernetesVersion").String()).To(Equal(older))
		})
	})

	Context("ModuleConfig kubernetesVersion override", func() {
		f := HookExecutionConfigInit(`{"controlPlaneManager":{"internal": {}}}`, `{}`)

		It("MC kubernetesVersion takes precedence over ClusterConfiguration", func() {
			// Global discovery already resolved MC-over-CC into targetKubernetesVersion.
			setStateFromTestCase(f, input{
				nodeVersions:               nodeVersions(current, 3, 1, 5, 2),
				maxUsedControlPlaneVersion: current,
				configVersion:              next,
				controlPlaneVersions:       controlPlaneVersions(current),
			})
			f.RunHook()

			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("controlPlaneManager.internal.effectiveKubernetesVersion").String()).To(Equal(next))
		})

		It("Automatic target follows the resolved ClusterConfiguration version", func() {
			setStateFromTestCase(f, input{
				nodeVersions:               nodeVersions(current, 3, 1, 5, 2),
				maxUsedControlPlaneVersion: current,
				configVersion:              current,
				controlPlaneVersions:       controlPlaneVersions(current),
			})
			f.RunHook()

			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("controlPlaneManager.internal.effectiveKubernetesVersion").String()).To(Equal(current))
		})
	})
})
