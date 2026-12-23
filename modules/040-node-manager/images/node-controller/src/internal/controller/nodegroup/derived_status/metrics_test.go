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
	"errors"
	"fmt"
	"sort"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	v1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
)

// capacityMissingSeries lists the series d8_node_group_capacity_missing holds for a NodeGroup, as
// "<kind>/<name> scale_from_zero=<bool> <value>".
func capacityMissingSeries(t *testing.T, name string) []string {
	t.Helper()
	ch := make(chan prometheus.Metric, 16)
	capacityMissing.Collect(ch)
	close(ch)

	series := []string{}
	for metric := range ch {
		m := &dto.Metric{}
		require.NoError(t, metric.Write(m))
		labels := map[string]string{}
		for _, lp := range m.GetLabel() {
			labels[lp.GetName()] = lp.GetValue()
		}
		if labels["name"] == name {
			series = append(series, fmt.Sprintf("%s/%s scale_from_zero=%s %v",
				labels["instance_class_kind"], labels["instance_class_name"], labels["scale_from_zero"], m.GetGauge().GetValue()))
		}
	}
	sort.Strings(series)
	return series
}

// The gauge follows the verdict of the latest pass over a NodeGroup: check #3's error, the warning,
// a capacity that resolves again, and the NodeGroup gone.
func TestTrackCapacityMissing(t *testing.T) {
	const name, other = "worker", "other"
	t.Cleanup(func() {
		ClearCapacityMissing(name)
		ClearCapacityMissing(other)
	})

	checks := func(minPerZone int32, capacityErr error) CloudCheckResult {
		in := CloudCheckInput{
			NodeType:        v1.NodeTypeCloudEphemeral,
			KindInUse:       "D8TestInstanceClass",
			ClassRefKind:    "D8TestInstanceClass",
			ClassRefName:    "proper1",
			KnownClassNames: []string{"proper1"},
			MinPerZone:      minPerZone,
			MaxPerZone:      3,
			Engine:          EngineCAPI,
		}
		if minPerZone == 0 {
			in.CapacityErr = capacityErr
		} else {
			in.TemplateCapacityErr = capacityErr
		}
		return RunCloudChecks(in)
	}
	unresolved := errors.New("not found")

	TrackCapacityMissing(other, checks(1, unresolved))

	for _, step := range []struct {
		name   string
		result CloudCheckResult
		want   []string
	}{
		{name: "check #3 sets it for scale from zero", result: checks(0, unresolved),
			want: []string{"D8TestInstanceClass/proper1 scale_from_zero=true 1"}},
		{name: "the warning replaces it for a group with nodes", result: checks(1, unresolved),
			want: []string{"D8TestInstanceClass/proper1 scale_from_zero=false 1"}},
		{name: "a capacity that resolves clears it", result: checks(1, nil), want: []string{}},
		{name: "and the next failure sets it again", result: checks(1, unresolved),
			want: []string{"D8TestInstanceClass/proper1 scale_from_zero=false 1"}},
	} {
		TrackCapacityMissing(name, step.result)
		assert.Equal(t, step.want, capacityMissingSeries(t, name), step.name)
	}

	ClearCapacityMissing(name)
	assert.Empty(t, capacityMissingSeries(t, name), "a deleted NodeGroup leaves no series")
	assert.Equal(t, []string{"D8TestInstanceClass/proper1 scale_from_zero=false 1"}, capacityMissingSeries(t, other),
		"another NodeGroup keeps its own")
}

// Finding 4 of the MR review: a pass that repeats the verdict must not delete the series before
// setting it again — a scrape between the two calls would miss it and restart the alert's `for`.
func TestTrackCapacityMissing_RepeatedVerdictDeletesNothing(t *testing.T) {
	const name = "worker"
	t.Cleanup(func() { ClearCapacityMissing(name) })

	deletions := 0
	orig := deleteCapacityMissing
	deleteCapacityMissing = func(labels prometheus.Labels) {
		deletions++
		orig(labels)
	}
	t.Cleanup(func() { deleteCapacityMissing = orig })

	verdict := func(className string) CloudCheckResult {
		return CloudCheckResult{Processed: true, CapacityMissing: &CapacityMissing{InstanceClassKind: "D8TestInstanceClass", InstanceClassName: className}}
	}

	for range 3 {
		TrackCapacityMissing(name, verdict("proper1"))
	}
	assert.Equal(t, 0, deletions, "the same verdict three times deletes nothing")
	assert.Equal(t, []string{"D8TestInstanceClass/proper1 scale_from_zero=false 1"}, capacityMissingSeries(t, name))

	TrackCapacityMissing(name, verdict("proper2"))
	assert.Equal(t, 1, deletions, "a different verdict deletes the old series once")
	assert.Equal(t, []string{"D8TestInstanceClass/proper2 scale_from_zero=false 1"}, capacityMissingSeries(t, name))

	TrackCapacityMissing(name, CloudCheckResult{Processed: true})
	assert.Equal(t, 2, deletions, "a capacity that resolves deletes the series once")
	assert.Empty(t, capacityMissingSeries(t, name))

	TrackCapacityMissing(name, CloudCheckResult{Processed: true})
	assert.Equal(t, 2, deletions, "nothing to delete for a group without a series")
}
