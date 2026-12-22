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

package lifecycle

import (
	"context"
	"testing"
	"time"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/lifecycle/model"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/schedule"
	"github.com/deckhouse/deckhouse/pkg/log"
)

// removalProbe observes the loop lifetime through the release deletion.
type removalProbe struct {
	done <-chan struct{}
}

// RemoveMonitor has no monitor to stop.
func (*removalProbe) RemoveMonitor(string) {}

// Delete records the cancellation signal before completing the removal.
func (p *removalProbe) Delete(ctx context.Context, _, _ string) error {
	p.done = ctx.Done()
	return nil
}

// TestRemovalCancelsLoop checks that normal removal releases the context before Done closes.
func TestRemovalCancelsLoop(t *testing.T) {
	probe := new(removalProbe)
	r := NewReconciler(Config{Name: "test", Kind: model.KindModule}, Deps{
		Scheduler: schedule.NewScheduler(log.NewNop()),
		Releases:  probe,
	})
	r.Start(t.Context(), nil)
	defer r.Shutdown()
	r.Remove()

	select {
	case <-r.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("removal did not finish")
	}
	select {
	case <-probe.done:
	default:
		t.Fatal("removal left the loop context active")
	}
}
