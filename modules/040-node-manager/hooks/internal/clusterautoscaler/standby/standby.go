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

// Package standby computes how many standby-holder Pods a NodeGroup keeps and what each of them
// requests. Holders have the PriorityClass standby, which is above the expendable-pods cutoff of
// cluster-autoscaler, so the autoscaler keeps Nodes for them, and any workload Pod preempts them.
//
// The package does no I/O: hooks/scheduling/discover_standby_ng.go reads NodeGroups, Nodes and holder
// Pods, calls Compute and writes the result to values and to the NodeGroup status.
package standby

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/deckhouse/deckhouse/modules/040-node-manager/hooks/internal/clusterautoscaler"
)

const mebibyte = 1024 * 1024

// Holders are sized from these while no Node of the group reports allocatable: a Node of 1 CPU and
// 2Gi, so that the first holders fit the Node template of any instance class and cluster-autoscaler
// starts Nodes for them.
var (
	defaultCPU    = resource.MustParse("1000m")
	defaultMemory = resource.MustParse("2Gi")
)

// Settings is the standby part of a NodeGroup.
type Settings struct {
	// Standby is spec.cloudInstances.standby: a number of holders or a percentage of the group maximum.
	Standby intstr.IntOrString
	// MaxPerZone is spec.cloudInstances.maxPerZone.
	MaxPerZone int
	// Zones is the number of zones the group spans: spec.cloudInstances.zones, or the zones of the
	// cloud provider when the NodeGroup does not list them.
	Zones int
	// OverprovisioningRate is spec.cloudInstances.standbyHolder.overprovisioningRate with its default
	// applied: the percentage of a Node's allocatable resources one holder requests.
	OverprovisioningRate int64
}

// Node is a Node of the group.
type Node struct {
	Ready         bool
	Unschedulable bool
	// CPU and Memory are status.allocatable, zero when the Node does not report them.
	CPU    resource.Quantity
	Memory resource.Quantity
	// Created is metadata.creationTimestamp.
	Created time.Time
}

// Input is one NodeGroup with its Nodes and holders.
type Input struct {
	Settings Settings
	// Nodes are all Nodes of the group, in any state and in any order.
	Nodes []Node
	// ReadyHolders is the number of Ready standby-holder Pods of the group.
	ReadyHolders int
	// Now is the time the age of the Nodes is measured at.
	Now time.Time
}

// Result is what the standby-holder Deployment of the group gets.
type Result struct {
	// Enabled is false when Standby is zero; the other fields are empty then.
	Enabled bool
	// Replicas is the number of holders, at least one.
	Replicas int
	// CPU and Memory are the requests of one holder in the form the standby-holder template takes:
	// CPU as a canonical quantity, Memory in whole mebibytes.
	CPU    string
	Memory string
}

// Requested reports whether spec.cloudInstances.standby asks for holders: it is set and is not zero
// in any notation (0, "0", "00", "0%"). A value that does not parse counts as requested, so that
// Compute reports it.
func Requested(standby *intstr.IntOrString) bool {
	if standby == nil {
		return false
	}
	value, _, err := parseStandby(*standby)
	return err != nil || value != 0
}

// Compute returns how many standby holders one NodeGroup keeps and what each of them requests.
func Compute(in Input) (Result, error) {
	standby, percent, err := parseStandby(in.Settings.Standby)
	if err != nil {
		return Result{}, err
	}
	if standby == 0 {
		return Result{}, nil
	}

	rate := in.Settings.OverprovisioningRate
	if rate < 1 || rate > 100 {
		return Result{}, fmt.Errorf("overprovisioning rate %d is not a percentage from 1 to 100", rate)
	}

	maxNodes := in.Settings.MaxPerZone * in.Settings.Zones
	replicas := standby
	if percent {
		replicas = maxNodes * standby / 100
	}
	replicas = min(replicas, holdersLimit(maxNodes, in.ReadyHolders, in.Nodes, in.Now))
	// Always keep one Pending holder to catch a Node on application scale down.
	replicas = max(replicas, 1)

	cpu, memory := smallestAllocatable(in.Nodes)
	return Result{
		Enabled:  true,
		Replicas: replicas,
		CPU:      percentOf(cpu, rate).String(),
		Memory:   fmt.Sprintf("%dMi", percentOf(memory, rate).Value()/mebibyte),
	}, nil
}

// parseStandby reads a number of holders or, with a trailing percent sign, a percentage.
func parseStandby(standby intstr.IntOrString) (int, bool, error) {
	if standby.Type == intstr.Int {
		if standby.IntVal < 0 {
			return 0, false, fmt.Errorf("standby %d is negative", standby.IntVal)
		}
		return int(standby.IntVal), false, nil
	}

	digits, percent := strings.CutSuffix(standby.StrVal, "%")
	value, err := strconv.Atoi(digits)
	if err != nil {
		return 0, false, fmt.Errorf("standby %q is neither a number nor a percentage", standby.StrVal)
	}
	if value < 0 {
		return 0, false, fmt.Errorf("standby %q is negative", standby.StrVal)
	}
	return value, percent, nil
}

// holdersLimit is the largest number of holders the group can keep without growing over maxNodes.
// The standby-holder template allows one holder per Node by anti-affinity, so a Ready holder keeps
// a Node of the group and a pending one waits for a new Node. Every Node of the group counts against
// the maximum, cordoned or not, except a NotReady Node younger than
// clusterautoscaler.MaxNodeStartupTime: it is still starting, most likely for a pending holder,
// and it is the room that holder waits for.
func holdersLimit(maxNodes, readyHolders int, nodes []Node, now time.Time) int {
	taken := 0
	for _, node := range nodes {
		if !node.Ready && now.Sub(node.Created) < clusterautoscaler.MaxNodeStartupTime {
			continue
		}
		taken++
	}
	return readyHolders + maxNodes - taken
}

// smallestAllocatable returns the smallest CPU and the smallest memory among the Nodes of the group
// that report both, so that a holder fits on any of them and the requests change only when the
// smallest Node changes. Ready schedulable Nodes come first: a NotReady or cordoned Node may be
// leaving the group. Without such Nodes every Node with allocatable counts, so that the requests
// survive the reboot or the drain of the only Node instead of falling to the defaults and back and
// recreating the holders twice. Without any Node with allocatable it returns the defaults.
func smallestAllocatable(nodes []Node) (resource.Quantity, resource.Quantity) {
	var candidates, fallback []Node
	for _, node := range nodes {
		if node.CPU.Sign() <= 0 || node.Memory.Sign() <= 0 {
			continue
		}
		fallback = append(fallback, node)
		if node.Ready && !node.Unschedulable {
			candidates = append(candidates, node)
		}
	}
	if len(candidates) == 0 {
		candidates = fallback
	}
	if len(candidates) == 0 {
		return defaultCPU.DeepCopy(), defaultMemory.DeepCopy()
	}

	cpu, memory := candidates[0].CPU, candidates[0].Memory
	for _, node := range candidates[1:] {
		if node.CPU.Cmp(cpu) < 0 {
			cpu = node.CPU
		}
		if node.Memory.Cmp(memory) < 0 {
			memory = node.Memory
		}
	}
	return cpu, memory
}

// percentOf divides milli-units by 100 before multiplying: the requests of running holders were
// computed this way, and an exact product would change them and recreate the holders.
func percentOf(quantity resource.Quantity, rate int64) *resource.Quantity {
	return resource.NewScaledQuantity(quantity.ScaledValue(resource.Milli)/100*rate, resource.Milli)
}
