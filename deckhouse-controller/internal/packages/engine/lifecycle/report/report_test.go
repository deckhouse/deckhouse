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

package report

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/lifecycle/model"
)

// TestProgressDoesNotNotify checks that only a changed failure reaches the status writer.
func TestProgressDoesNotNotify(t *testing.T) {
	notifications := 0
	r := New(func() { notifications++ })
	failed := model.FalseCondition(model.ReasonHookFailed, "boom")
	r.UpdateCurrent(func(c *model.CurrentReport) { c.HooksProcessed = failed })
	require.Equal(t, 1, notifications)

	failed.RetryAt = time.Now().Add(time.Minute)
	r.UpdateCurrent(func(c *model.CurrentReport) { c.HooksProcessed = failed })
	require.Equal(t, failed.RetryAt, r.Snapshot().Current.HooksProcessed.RetryAt)

	r.SetStep("beforeHelm")
	require.Equal(t, "beforeHelm", r.Snapshot().Step)
	require.True(t, r.Snapshot().Current.HooksProcessed.RetryAt.IsZero())
	r.SetStep("")
	require.Equal(t, 1, notifications)

	candidate := model.CandidateReport{Version: "v2", Step: "attach", Message: "boom"}
	r.SetCandidate(candidate)
	candidate.RetryAt = failed.RetryAt
	r.SetCandidate(candidate)
	require.Equal(t, candidate, r.Snapshot().Candidate)
	require.Equal(t, 2, notifications)
}
