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

package engine

import (
	"time"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/metrics"
)

// recordConvergence publishes the duration measured by the scheduler when the engine owns operator metrics.
func (e *Engine) recordConvergence(elapsed time.Duration) {
	e.metrics.CounterAdd(metrics.ConvergenceSeconds, elapsed.Seconds(), map[string]string{})
	e.metrics.CounterAdd(metrics.ConvergenceTotal, 1, map[string]string{})
	e.metrics.GaugeSet(metrics.ConvergenceLastSeconds, elapsed.Seconds(), map[string]string{})
}
