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

package capi

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/intstr"
	sigsyaml "sigs.k8s.io/yaml"

	deckhousev1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	"github.com/deckhouse/node-controller/internal/clusterautoscaler/capacity"
	autoscalercapi "github.com/deckhouse/node-controller/internal/clusterautoscaler/capi"
	ngcommon "github.com/deckhouse/node-controller/internal/controller/nodegroup/common"
	"github.com/deckhouse/node-controller/internal/controller/nodegroup/derived_status"
)

// The goldens pin the whole MachineDeployment object, not the annotations alone: what reaches the
// API server through SSA is this object, and an unchanged object is what keeps a server-side apply
// a no-op — generation does not move and neither CAPI nor machine-controller-manager rolls a node.
// A refactoring of the code that builds it must leave every file byte for byte as it is; a diff
// here is a behaviour change and has to be explained, not regenerated.
var updateGoldens = flag.Bool("update-goldens", false, "rewrite the MachineDeployment goldens under testdata/md-golden")

const (
	goldenClusterUUID = "11111111-2222-3333-4444-555555555555"
	goldenPrefix      = "dev"
)

// goldenMDSuffix and goldenMDName are the per-zone names the CAPI and MCM reconcile loops give a
// NodeGroup, so the goldens pin the names too.
func goldenMDSuffix(ngName, zone string) string {
	return ngcommon.MachineDeploymentSuffix(ngName, goldenClusterUUID, zone)
}

func goldenMDName(prefix, ngName, zone string) string {
	return ngcommon.MachineDeploymentName(prefix, ngName, goldenClusterUUID, zone)
}

func goldenNodeGroup(name string, cloud deckhousev1.CloudInstancesSpec, mutate func(*deckhousev1.NodeGroup)) *deckhousev1.NodeGroup {
	cloud.ClassReference = deckhousev1.ClassReference{Kind: "D8TestInstanceClass", Name: name}
	ng := &deckhousev1.NodeGroup{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: deckhousev1.NodeGroupSpec{
			NodeType:       deckhousev1.NodeTypeCloudEphemeral,
			CloudInstances: &cloud,
		},
	}
	if mutate != nil {
		mutate(ng)
	}
	return ng
}

// goldenResolved resolves the NodeGroup the way derived_status hands it to the reconcilers: the
// spec passthrough comes from the typed spec, the capacities from the derived result.
func goldenResolved(ng *deckhousev1.NodeGroup, engine string, nodeCapacity, templateCapacity *capacity.InstanceType) derived_status.ResolvedNodeGroup {
	return derived_status.ResolveNodeGroup(derived_status.ResolveInput{
		Name:              ng.Name,
		NodeType:          ng.Spec.NodeType,
		Spec:              ng.Spec,
		CloudProcessed:    true,
		CloudProviderType: "d8test",
	}, derived_status.Result{
		Engine:           engine,
		Zones:            ng.Spec.CloudInstances.Zones,
		NodeCapacity:     nodeCapacity,
		TemplateCapacity: templateCapacity,
	})
}

func goldenInstanceType(cpu, memory, bootDisk string) *capacity.InstanceType {
	return &capacity.InstanceType{
		CPU:      resource.MustParse(cpu),
		Memory:   resource.MustParse(memory),
		BootDisk: resource.MustParse(bootDisk),
	}
}

// assertMachineDeploymentsMatchGolden compares the objects, serialized one YAML document each, with
// testdata/md-golden/<name>.yaml byte for byte.
func assertMachineDeploymentsMatchGolden(t *testing.T, name string, mds []*unstructured.Unstructured) {
	t.Helper()

	var buf bytes.Buffer
	for i, md := range mds {
		raw, err := sigsyaml.Marshal(md.Object)
		require.NoError(t, err)
		if i > 0 {
			buf.WriteString("---\n")
		}
		buf.Write(raw)
	}

	path := filepath.Join("testdata", "md-golden", name+".yaml")
	if *updateGoldens {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, buf.Bytes(), 0o644))
	}

	golden, err := os.ReadFile(path)
	require.NoError(t, err, "missing golden %s: regenerate with go test ./internal/controller/capi/ -run _Golden -update-goldens", path)
	assert.Equal(t, string(golden), buf.String(), "MachineDeployment %s differs from its golden", name)
}

// TestBuildCAPIMachineDeployment_Golden builds the MachineDeployments a CAPI NodeGroup gets on its
// first reconcile, one per zone, with the inputs reconcileCloudMDsRendered derives from it.
func TestBuildCAPIMachineDeployment_Golden(t *testing.T) {
	cases := []struct {
		name             string
		prefix           string
		ng               *deckhousev1.NodeGroup
		templateCapacity *capacity.InstanceType
	}{
		{
			// The autoscaler builds the template node from the annotations: the group has no node
			// to learn the size from.
			name:   "capi-scale-from-zero",
			prefix: goldenPrefix,
			ng: goldenNodeGroup("worker", deckhousev1.CloudInstancesSpec{
				MinPerZone: 0,
				MaxPerZone: 3,
				Zones:      []string{"ru-central1-a"},
			}, nil),
			templateCapacity: goldenInstanceType("4", "8Gi", "30Gi"),
		},
		{
			// The capacity did not resolve and the group does not scale from zero: no capacity
			// annotations at all. Also the empty-prefix name and the non-default rollout and drain.
			name: "capi-fixed-without-capacity",
			ng: goldenNodeGroup("fixed", deckhousev1.CloudInstancesSpec{
				MinPerZone:            2,
				MaxPerZone:            4,
				MaxSurgePerZone:       ptr(int32(2)),
				MaxUnavailablePerZone: ptr(int32(1)),
				Zones:                 []string{"ru-central1-b"},
			}, func(ng *deckhousev1.NodeGroup) {
				ng.Spec.NodeDrainTimeoutSecond = ptr(300)
			}),
		},
		{
			// Taints out of order, one without a value; labels next to the three node-manager sets.
			name:   "capi-labels-and-taints",
			prefix: goldenPrefix,
			ng: goldenNodeGroup("gpu", deckhousev1.CloudInstancesSpec{
				MinPerZone: 1,
				MaxPerZone: 5,
				Zones:      []string{"ru-central1-a"},
			}, func(ng *deckhousev1.NodeGroup) {
				ng.Spec.NodeTemplate = &deckhousev1.NodeTemplate{
					Labels: map[string]string{
						"team":                  "ml",
						"node.deckhouse.io/gpu": "",
						"tier":                  "b",
					},
					Annotations: map[string]string{"example.com/owner": "ml"},
					Taints: []corev1.Taint{
						{Key: "dedicated", Value: "gpu", Effect: corev1.TaintEffectNoSchedule},
						{Key: "accelerator", Effect: corev1.TaintEffectNoExecute},
					},
				}
			}),
			templateCapacity: goldenInstanceType("8", "32Gi", "100Gi"),
		},
		{
			// A disk above the 20G evictionHard cap with a Static ephemeral-storage reservation, on
			// an immutable group, whose bootstrap goes through configRef.
			name:   "capi-ephemeral-storage",
			prefix: goldenPrefix,
			ng: goldenNodeGroup("storage", deckhousev1.CloudInstancesSpec{
				MinPerZone: 0,
				MaxPerZone: 2,
				Zones:      []string{"ru-central1-d"},
			}, func(ng *deckhousev1.NodeGroup) {
				ng.Spec.SystemType = deckhousev1.SystemTypeLegacyImmutable
				ng.Spec.Kubelet = &deckhousev1.KubeletSpec{
					ResourceReservation: &deckhousev1.ResourceReservationSpec{
						Mode:   "Static",
						Static: &deckhousev1.StaticResourceReservation{EphemeralStorage: ptr(intstr.FromString("5Gi"))},
					},
				}
			}),
			templateCapacity: goldenInstanceType("16", "64Gi", "1000Gi"),
		},
		{
			// Three zones, three names; a boot disk node-controller does not know leaves the
			// ephemeral-disk annotation out.
			name:   "capi-several-zones",
			prefix: goldenPrefix,
			ng: goldenNodeGroup("multi", deckhousev1.CloudInstancesSpec{
				MinPerZone: 1,
				MaxPerZone: 3,
				Zones:      []string{"ru-central1-a", "ru-central1-b", "ru-central1-d"},
			}, func(ng *deckhousev1.NodeGroup) {
				ng.Spec.NodeTemplate = &deckhousev1.NodeTemplate{Labels: map[string]string{"role": "multi"}}
			}),
			templateCapacity: goldenInstanceType("2", "4Gi", "0"),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ng := tc.ng
			resolved := goldenResolved(ng, engineCAPI, nil, tc.templateCapacity)
			cloud := ng.Spec.CloudInstances

			// The rest mirrors the reconcile loop in reconcileCloudMDsRendered for a
			// MachineDeployment that does not exist yet.
			drainTimeout := 600
			if ng.Spec.NodeDrainTimeoutSecond != nil && *ng.Spec.NodeDrainTimeoutSecond > 0 {
				drainTimeout = *ng.Spec.NodeDrainTimeoutSecond
			}

			mds := make([]*unstructured.Unstructured, 0, len(resolved.Zones))
			for _, zone := range resolved.Zones {
				suffix := goldenMDSuffix(ng.Name, zone)
				md, _ := buildCAPIMachineDeployment(capiMDInput{
					ng:                  ng,
					resolved:            resolved,
					mdName:              goldenMDName(tc.prefix, ng.Name, zone),
					templateName:        suffix + "-0a1b2c3d",
					bootstrapSecretName: suffix,
					clusterName:         "dev",
					infraAPIGroup:       "infrastructure.cluster.x-k8s.io",
					infraKind:           "D8TestMachineTemplate",
					desired:             desiredReplicas(nil, cloud.MinPerZone, cloud.MaxPerZone),
					minReplicas:         cloud.MinPerZone,
					maxReplicas:         cloud.MaxPerZone,
					maxSurge:            int32(intOrDefault(cloud.MaxSurgePerZone, 1)),
					maxUnavailable:      int32(intOrDefault(cloud.MaxUnavailablePerZone, 0)),
					drainTimeout:        drainTimeout,
				})
				mds = append(mds, md)
			}
			assertMachineDeploymentsMatchGolden(t, tc.name, mds)
		})
	}
}

// TestBuildMCMMachineDeployment_Golden builds the MachineDeployments an MCM NodeGroup gets on its
// first reconcile, one per zone, with the inputs reconcileCloudMCMs derives from it.
func TestBuildMCMMachineDeployment_Golden(t *testing.T) {
	cases := []struct {
		name             string
		prefix           string
		machineClassKind string
		creationTimeout  string
		ng               *deckhousev1.NodeGroup
		nodeCapacity     *capacity.InstanceType
	}{
		{
			// A group that never scales from zero publishes no nodeCapacity: only the zone.
			name:             "mcm-defaults",
			prefix:           goldenPrefix,
			machineClassKind: "YandexMachineClass",
			ng: goldenNodeGroup("worker", deckhousev1.CloudInstancesSpec{
				MinPerZone: 1,
				MaxPerZone: 2,
				Zones:      []string{"ru-central1-a"},
			}, nil),
		},
		{
			name:             "mcm-scale-from-zero",
			prefix:           goldenPrefix,
			machineClassKind: "YandexMachineClass",
			ng: goldenNodeGroup("zero", deckhousev1.CloudInstancesSpec{
				MinPerZone: 0,
				MaxPerZone: 3,
				Zones:      []string{"ru-central1-b"},
			}, nil),
			nodeCapacity: goldenInstanceType("4", "8Gi", "30Gi"),
		},
		{
			// nodeTemplate travels to the node verbatim; quickShutdown picks the short drain.
			name:             "mcm-labels-and-taints",
			machineClassKind: "YandexMachineClass",
			ng: goldenNodeGroup("gpu", deckhousev1.CloudInstancesSpec{
				MinPerZone:    1,
				MaxPerZone:    4,
				Zones:         []string{"ru-central1-a"},
				QuickShutdown: ptr(true),
			}, func(ng *deckhousev1.NodeGroup) {
				ng.Spec.NodeTemplate = &deckhousev1.NodeTemplate{
					Labels:      map[string]string{"team": "ml", "node.deckhouse.io/gpu": ""},
					Annotations: map[string]string{"example.com/owner": "ml"},
					Taints: []corev1.Taint{
						{Key: "dedicated", Value: "gpu", Effect: corev1.TaintEffectNoSchedule},
						{Key: "accelerator", Effect: corev1.TaintEffectNoExecute},
					},
				}
			}),
		},
		{
			// aws spot instances get the creation timeout; non-default rollout and drain.
			name:             "mcm-aws-spot",
			prefix:           goldenPrefix,
			machineClassKind: "AWSMachineClass",
			creationTimeout:  "5m",
			ng: goldenNodeGroup("spot", deckhousev1.CloudInstancesSpec{
				MinPerZone:            2,
				MaxPerZone:            6,
				MaxSurgePerZone:       ptr(int32(3)),
				MaxUnavailablePerZone: ptr(int32(1)),
				Zones:                 []string{"eu-west-1a"},
			}, func(ng *deckhousev1.NodeGroup) {
				ng.Spec.NodeDrainTimeoutSecond = ptr(400)
			}),
		},
		{
			name:             "mcm-several-zones",
			prefix:           goldenPrefix,
			machineClassKind: "YandexMachineClass",
			ng: goldenNodeGroup("multi", deckhousev1.CloudInstancesSpec{
				MinPerZone: 0,
				MaxPerZone: 2,
				Zones:      []string{"ru-central1-a", "ru-central1-b", "ru-central1-d"},
			}, nil),
			nodeCapacity: goldenInstanceType("2", "4Gi", "20Gi"),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ng := tc.ng
			resolved := goldenResolved(ng, engineMCM, tc.nodeCapacity, tc.nodeCapacity)
			minReplicas, _ := getMinMax(ng)

			mds := make([]*unstructured.Unstructured, 0, len(resolved.Zones))
			for _, zone := range resolved.Zones {
				mds = append(mds, buildMCMMachineDeployment(mcmMachineDeploymentInput{
					resolved:         resolved,
					ngName:           ng.Name,
					zone:             zone,
					mdName:           goldenMDName(tc.prefix, ng.Name, zone),
					machineClassName: goldenMDSuffix(ng.Name, zone),
					machineClassKind: tc.machineClassKind,
					region:           "ru-central1",
					checksum:         "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
					// mcmDesiredReplicas for a MachineDeployment that does not exist yet.
					replicas:        int64(minReplicas),
					creationTimeout: tc.creationTimeout,
				}))
			}
			assertMachineDeploymentsMatchGolden(t, tc.name, mds)
		})
	}
}

// Invariant 8 of the contract: the autoscaler's template node carries the labels and taints the
// real node gets. Both the MachineDeployment annotations and the NodeGroup element bashible
// configures the node from are made of derived_status.NodeLabelsAndTaints; only the format differs
// — the annotation sorts the taints, the element keeps their order, which its checksum depends on.
func TestInvariant8_TemplateNodeMatchesNode(t *testing.T) {
	ng := goldenNodeGroup("gpu", deckhousev1.CloudInstancesSpec{
		MinPerZone: 1,
		MaxPerZone: 2,
		Zones:      []string{"ru-central1-a"},
	}, func(ng *deckhousev1.NodeGroup) {
		ng.Spec.NodeTemplate = &deckhousev1.NodeTemplate{
			Labels: map[string]string{"team": "ml", "node.deckhouse.io/gpu": ""},
			Taints: []corev1.Taint{
				{Key: "dedicated", Value: "gpu", Effect: corev1.TaintEffectNoSchedule},
				{Key: "accelerator", Effect: corev1.TaintEffectNoExecute},
			},
		}
	})

	element, err := derived_status.Derive(t.Context(), ng, derived_status.Snapshot{})
	require.NoError(t, err)
	md, _ := buildCAPIMachineDeployment(capiMDInput{ng: ng, minReplicas: 1, maxReplicas: 2})
	annotations, _, err := unstructured.NestedStringMap(md.Object, "metadata", "annotations")
	require.NoError(t, err)

	labelSet := func(serialized string) map[string]string {
		set := map[string]string{}
		for _, pair := range strings.Split(serialized, ",") {
			key, value, _ := strings.Cut(pair, "=")
			set[key] = value
		}
		return set
	}
	assert.Equal(t, labelSet(element.SerializedLabels), labelSet(annotations[autoscalercapi.LabelsAnnotation]))
	assert.Len(t, labelSet(element.SerializedLabels), 5, "three node-manager labels and two of the NodeTemplate")
	assert.ElementsMatch(t,
		strings.Split(element.SerializedTaints, ","),
		strings.Split(annotations[autoscalercapi.TaintsAnnotation], ","))
}
