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

package derived_status

import (
	"maps"
	"strconv"
	"sync"

	"github.com/prometheus/client_golang/prometheus"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
)

// capacityMissing is the only signal of a capacity that does not resolve outside the NodeGroup
// status: cluster-autoscaler counts no error when the template node it needs is missing.
var capacityMissing = prometheus.NewGaugeVec(
	prometheus.GaugeOpts{
		Name: "d8_node_group_capacity_missing",
		Help: "Set to 1 when the node capacity of a NodeGroup's InstanceClass does not resolve, so cluster-autoscaler has no template node for the group: with scale_from_zero=\"true\" the group gets no MachineDeployment, with \"false\" its MachineDeployments carry no capacity annotations",
	},
	[]string{"name", "instance_class_kind", "instance_class_name", "scale_from_zero"},
)

// capacityMissingLast remembers the labels of the series each NodeGroup holds, so that a pass that
// repeats the verdict only refreshes the series. Deleting it and setting it again would leave a gap
// a scrape can fall into, and the alert would start its `for` over; reconciles come on every Node,
// Machine and MachineDeployment event.
var (
	capacityMissingMu   sync.Mutex
	capacityMissingLast = map[string]prometheus.Labels{}
	// deleteCapacityMissing is the seam for the test that counts deletions.
	deleteCapacityMissing = func(labels prometheus.Labels) { capacityMissing.Delete(labels) }
)

func init() {
	ctrlmetrics.Registry.MustRegister(capacityMissing)
}

// TrackCapacityMissing publishes the capacity verdict of one pass of the cloud checks over a
// NodeGroup: a verdict that repeats the previous one refreshes the series, a different one replaces
// it, and a capacity that resolves again, or an InstanceClass the NodeGroup no longer references,
// leaves no series behind.
func TrackCapacityMissing(name string, result CloudCheckResult) {
	capacityMissingMu.Lock()
	defer capacityMissingMu.Unlock()

	var labels prometheus.Labels
	if missing := result.CapacityMissing; missing != nil {
		labels = prometheus.Labels{
			"name":                name,
			"instance_class_kind": missing.InstanceClassKind,
			"instance_class_name": missing.InstanceClassName,
			"scale_from_zero":     strconv.FormatBool(missing.ScaleFromZero),
		}
	}

	if last, ok := capacityMissingLast[name]; ok && !maps.Equal(last, labels) {
		deleteCapacityMissing(last)
	}
	if labels == nil {
		delete(capacityMissingLast, name)
		return
	}
	capacityMissing.With(labels).Set(1)
	capacityMissingLast[name] = labels
}

// ClearCapacityMissing drops every series of a NodeGroup, so a verdict does not outlive the
// NodeGroup that earned it.
func ClearCapacityMissing(name string) {
	capacityMissingMu.Lock()
	defer capacityMissingMu.Unlock()

	capacityMissing.DeletePartialMatch(prometheus.Labels{"name": name})
	delete(capacityMissingLast, name)
}
