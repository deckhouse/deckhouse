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

// Package capi formats what the clusterapi provider of cluster-autoscaler reads from a Cluster API
// MachineDeployment: the node group bounds and the template node it builds when the group has no
// Node to learn from.
package capi

import (
	"sort"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/labels"

	"github.com/deckhouse/node-controller/internal/clusterautoscaler/capacity"
)

// The keys the clusterapi provider reads (cluster-autoscaler/cloudprovider/clusterapi). The bounds
// are also how it discovers a node group at all; the capacity.* keys describe the template node.
const (
	MinSizeAnnotation = "cluster.x-k8s.io/cluster-api-autoscaler-node-group-min-size"
	MaxSizeAnnotation = "cluster.x-k8s.io/cluster-api-autoscaler-node-group-max-size"

	CPUAnnotation           = "capacity.cluster-autoscaler.kubernetes.io/cpu"
	MemoryAnnotation        = "capacity.cluster-autoscaler.kubernetes.io/memory"
	EphemeralDiskAnnotation = "capacity.cluster-autoscaler.kubernetes.io/ephemeral-disk"
	LabelsAnnotation        = "capacity.cluster-autoscaler.kubernetes.io/labels"
	TaintsAnnotation        = "capacity.cluster-autoscaler.kubernetes.io/taints"
)

// NodeGroupInput is one zone's MachineDeployment as cluster-autoscaler sees it.
type NodeGroupInput struct {
	MinReplicas int32
	MaxReplicas int32

	// Labels and Taints are what a node of the group carries, the set node-controller puts on the
	// Node, not the raw nodeTemplate: a template node that differs from the real one makes the
	// autoscaler scale a group whose nodes the pending pods then cannot use.
	Labels map[string]string
	Taints []corev1.Taint

	// Capacity is the size of a node of the group; nil when it did not resolve.
	Capacity *capacity.InstanceType
	// TemplateEphemeralStorage is what the kubelet of such a node leaves to pods, nil when the boot
	// disk is unknown. node-controller computes it: the kubelet reserves are its knowledge.
	TemplateEphemeralStorage *resource.Quantity
}

type Result struct {
	Annotations map[string]string

	// CapacityMissing reports a group cluster-autoscaler may scale that gets no template node: the
	// cpu, memory and ephemeral-disk annotations are absent. A group at zero nodes then cannot be
	// scaled up at all, and a group with nodes cannot while none of its nodes is registered ("No
	// node info for: <group>"): up to cluster-autoscaler 1.34 that fails the scale-up of every other
	// group too, from 1.35 only this group is skipped.
	CapacityMissing bool
}

// Annotations returns the cluster-autoscaler annotations of a CAPI MachineDeployment.
//
// The capacity annotations are written for every group that can hold a node, not only for the ones
// that scale from zero: the provider needs a template node for every group it discovers while none
// of the group's nodes is registered.
func Annotations(in NodeGroupInput) Result {
	out := map[string]string{
		MinSizeAnnotation: strconv.FormatInt(int64(in.MinReplicas), 10),
		MaxSizeAnnotation: strconv.FormatInt(int64(in.MaxReplicas), 10),
	}
	if s := TemplateLabels(in.Labels); s != "" {
		out[LabelsAnnotation] = s
	}
	if s := TemplateTaints(in.Taints); s != "" {
		out[TaintsAnnotation] = s
	}

	if in.Capacity == nil {
		return Result{Annotations: out, CapacityMissing: in.MaxReplicas > 0}
	}
	out[CPUAnnotation] = in.Capacity.CPU.String()
	out[MemoryAnnotation] = in.Capacity.Memory.String()
	// Without it the template node has no ephemeral-storage at all: a pod requesting any fails
	// NodeResourcesFit there, and the DaemonSet pods the autoscaler adds to the template drive its
	// free ephemeral-storage negative, which makes --balance-similar-node-groups treat identical
	// zones as dissimilar and put a whole scale-up into one of them.
	if in.TemplateEphemeralStorage != nil {
		out[EphemeralDiskAnnotation] = in.TemplateEphemeralStorage.String()
	}
	return Result{Annotations: out}
}

// TemplateLabels formats node labels the way the labels annotation carries them: k=v pairs joined
// by commas, keys sorted. Empty for no labels.
func TemplateLabels(nodeLabels map[string]string) string {
	if len(nodeLabels) == 0 {
		return ""
	}
	return labels.FormatLabels(nodeLabels)
}

// TemplateTaints formats node taints the way the taints annotation carries them: k=v:Effect, or
// k:Effect for a taint without a value, joined by commas and sorted. Empty for no taints.
func TemplateTaints(taints []corev1.Taint) string {
	if len(taints) == 0 {
		return ""
	}
	res := make([]string, 0, len(taints))
	for _, taint := range taints {
		res = append(res, taint.ToString())
	}
	sort.Strings(res)
	return strings.Join(res, ",")
}
