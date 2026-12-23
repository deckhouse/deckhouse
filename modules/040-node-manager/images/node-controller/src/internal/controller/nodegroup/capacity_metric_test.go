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

package nodegroup

import (
	"sort"
	"testing"

	"github.com/stretchr/testify/require"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"

	derivedstatus "github.com/deckhouse/node-controller/internal/controller/nodegroup/derived_status"
)

// capacityMissingMetric is the name NodeGroupCapacityMissing selects on.
const capacityMissingMetric = "d8_node_group_capacity_missing"

// capacityMissingSeries lists the series of a NodeGroup that the registry Prometheus scrapes holds
// under capacityMissingMetric, as "<kind>/<name> scale_from_zero=<bool>". An error is returned, not
// asserted, so an Eventually can poll it.
func capacityMissingSeries(name string) ([]string, error) {
	families, err := ctrlmetrics.Registry.Gather()
	if err != nil {
		return nil, err
	}
	series := []string{}
	for _, family := range families {
		if family.GetName() != capacityMissingMetric {
			continue
		}
		for _, m := range family.GetMetric() {
			labels := map[string]string{}
			for _, lp := range m.GetLabel() {
				labels[lp.GetName()] = lp.GetValue()
			}
			if labels["name"] == name && m.GetGauge().GetValue() == 1 {
				series = append(series, labels["instance_class_kind"]+"/"+labels["instance_class_name"]+
					" scale_from_zero="+labels["scale_from_zero"])
			}
		}
	}
	sort.Strings(series)
	return series, nil
}

// A deleted NodeGroup leaves no capacity verdict behind: the pass that finds it gone drops the
// series an earlier pass published.
func TestReconcile_NodeGroupNotFound_ClearsCapacityMissing(t *testing.T) {
	setEnv(t)
	const name = "deleted"
	derivedstatus.TrackCapacityMissing(name, derivedstatus.CloudCheckResult{
		CapacityMissing: &derivedstatus.CapacityMissing{InstanceClassKind: "D8TestInstanceClass", InstanceClassName: "proper1"},
	})
	t.Cleanup(func() { derivedstatus.ClearCapacityMissing(name) })
	series, err := capacityMissingSeries(name)
	require.NoError(t, err)
	require.Equal(t, []string{"D8TestInstanceClass/proper1 scale_from_zero=false"}, series)

	r, _ := newReconciler(t)
	doReconcile(t, r, name)

	series, err = capacityMissingSeries(name)
	require.NoError(t, err)
	require.Empty(t, series)
}
