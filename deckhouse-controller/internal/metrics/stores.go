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
	"github.com/deckhouse/deckhouse/pkg/log"
	metricsstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
)

// Stores keeps hook execution costs separate from the measurements hooks publish.
type Stores struct {
	Controller metricsstorage.Storage
	Hooks      metricsstorage.Storage
}

// NewStores gives hook samples their own registry so Prometheus can preserve workload labels
// on /metrics/hooks while identifying the controller pod on /metrics.
func NewStores(logger *log.Logger) Stores {
	return Stores{
		Controller: metricsstorage.NewMetricStorage(metricsstorage.WithLogger(logger.Named("metric-storage"))),
		Hooks: metricsstorage.NewMetricStorage(
			metricsstorage.WithNewRegistry(),
			metricsstorage.WithLogger(logger.Named("hook-metric-storage")),
		),
	}
}
