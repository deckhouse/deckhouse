// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package metrics

import (
	"testing"

	"github.com/stretchr/testify/require"

	metricsstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
)

// TestPackageStateExpiry checks independent cleanup of packages sharing a short name.
func TestPackageStateExpiry(t *testing.T) {
	storage := metricsstorage.NewMetricStorage(metricsstorage.WithNewRegistry())
	require.NoError(t, RegisterDeckhouseControllerMetrics(storage))
	gauges := storage.Grouped()
	expected := []map[string]string{
		{"kind": "Module", "package": "echo", "package_namespace": ""},
		{"kind": "Application", "package": "one.echo", "package_namespace": "one"},
		{"kind": "Application", "package": "two.echo", "package_namespace": "two"},
	}
	for _, labels := range expected {
		gauges.GaugeSet(PackageStateGroup(labels[LabelPackage]), PackageRunFailed, 1, PackageLabels(labels[LabelKind], labels[LabelPackage]))
	}
	read := func() []map[string]string {
		families, err := storage.Gather()
		require.NoError(t, err)
		var result []map[string]string
		for _, family := range families {
			if family.GetName() != PackageRunFailed {
				continue
			}
			for _, sample := range family.Metric {
				labels := map[string]string{}
				for _, label := range sample.Label {
					labels[label.GetName()] = label.GetValue()
				}
				result = append(result, labels)
			}
		}
		return result
	}
	for i, labels := range expected {
		require.ElementsMatch(t, expected[i:], read())
		gauges.ExpireGroupMetrics(PackageStateGroup(labels[LabelPackage]))
	}
	require.Empty(t, read())
}
