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
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/metrics"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/core"
	et "github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/enginetest"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/lifecycle/model"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/lifecycle/retry"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/schedule"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/schedule/rule"
	"github.com/deckhouse/deckhouse/pkg/log"
	metricsstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
)

// TestConvergenceDuration checks startup and a later convergence against the same metrics.
func TestConvergenceDuration(t *testing.T) {
	storage := metricsstorage.NewMetricStorage(metricsstorage.WithNewRegistry())
	require.NoError(t, metrics.RegisterDeckhouseControllerMetrics(storage))
	e := &Engine{core: new(core.Engine), metrics: storage}

	synctest.Test(t, func(t *testing.T) {
		s := schedule.NewScheduler(log.NewNop(), schedule.WithConvergenceHook(e.recordConvergence))
		defer s.Stop()
		e.scheduler = s
		dump := func() ConvergeDump { return e.Converge().(ConvergeDump) }
		node := schedule.Node{Name: "test", Module: true, Constraints: schedule.Constraints{Floor: rule.Static(rule.Enable)}}
		require.NoError(t, s.AddNode(node))
		time.Sleep(time.Minute)
		require.Equal(t, ConvergeDump{Paused: true, Packages: map[string]ConvergePackageDump{}}, dump())

		s.Resume()
		time.Sleep(time.Second)
		s.Recheck()
		time.Sleep(250 * time.Millisecond)
		require.Equal(t, new(1.25), dump().DurationSeconds)

		s.RemoveNode(node.Name)
		time.Sleep(time.Minute)
		s.Recheck()
		done := dump()
		require.True(t, done.Converged)
		require.Nil(t, done.DurationSeconds)

		require.NoError(t, s.AddNode(node))
		time.Sleep(2 * time.Second)
		data, err := json.Marshal(e.Converge())
		require.NoError(t, err)
		require.JSONEq(t, `{"converged":false,"durationSeconds":2,"packages":{"test":{}}}`, string(data))
		s.RemoveNode(node.Name)
	})

	families, err := storage.Gather()
	require.NoError(t, err)
	values := make(map[string]float64)
	for _, f := range families {
		switch f.GetName() {
		case metrics.ConvergenceLastSeconds, metrics.ConvergenceSeconds, metrics.ConvergenceTotal:
			require.Len(t, f.Metric, 1)
			m := f.Metric[0]
			require.Empty(t, m.Label)
			if f.GetName() == metrics.ConvergenceLastSeconds {
				values[f.GetName()] = m.GetGauge().GetValue()
			} else {
				values[f.GetName()] = m.GetCounter().GetValue()
			}
		}
	}
	require.Equal(t, map[string]float64{metrics.ConvergenceSeconds: 3.25, metrics.ConvergenceTotal: 2, metrics.ConvergenceLastSeconds: 2}, values)
}

// TestConvergenceWithoutMetrics checks that timing works without a metrics hook, even at zero seconds.
func TestConvergenceWithoutMetrics(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := schedule.NewScheduler(log.NewNop())
		defer s.Stop()

		e := &Engine{core: new(core.Engine), scheduler: s}
		require.NoError(t, s.AddNode(schedule.Node{Name: schedule.GlobalNode, Constraints: schedule.Constraints{Floor: rule.Static(rule.Enable)}}))
		s.Resume()

		data, err := json.Marshal(e.Converge())
		require.NoError(t, err)
		require.JSONEq(t, `{"converged":false,"durationSeconds":0,"packages":{"global":{}}}`, string(data))

		s.RemoveNode(schedule.GlobalNode)
		data, err = json.Marshal(e.Converge())
		require.NoError(t, err)
		require.JSONEq(t, `{"converged":true}`, string(data))
	})
}

// TestConvergenceStepAndRetry follows a failed hook through backoff, retry and recovery.
func TestConvergenceStepAndRetry(t *testing.T) {
	k := et.New(t, et.WithGlobal())
	k.MustBoot()
	e := &Engine{core: k.Engine, scheduler: k.Scheduler}

	k.Faults.FailTimes("run:mod:beforeHelm", 1, errors.New("boom"))
	k.ApplyModule(et.Module("mod", "v1.0.0"), true)
	k.WaitReport("mod", "hook failed", func(r model.Report) bool { return et.False(r.Current.HooksProcessed, model.ReasonHookFailed) })

	now := k.Clock.Now()
	failed := e.converge(now.Add(100 * time.Millisecond)).Packages["mod"]
	require.Empty(t, failed.Step)
	require.Contains(t, failed.Error, "beforeHelm")
	require.Equal(t, int64(1), failed.RetryInSeconds)
	require.Zero(t, e.converge(now.Add(retry.Min)).Packages["mod"].RetryInSeconds)

	release := k.Faults.Block("upgrade:mod")
	defer release()

	require.Equal(t, retry.Min, k.AdvanceToNextTimer("hook retry"))
	k.WaitLog(0, "blocked:upgrade:mod")
	active := e.converge(k.Clock.Now()).Packages["mod"]
	require.Equal(t, "apply", active.Step)
	require.Zero(t, active.RetryInSeconds)

	release()
	k.Wait("converged", k.Engine.Converged)
	require.Empty(t, k.Report("mod").Step)
	require.True(t, e.converge(k.Clock.Now()).Converged)
}

// TestGlobalConvergenceRetry checks diagnostics before the scheduler resumes.
func TestGlobalConvergenceRetry(t *testing.T) {
	k := et.New(t, et.WithGlobal())
	e := &Engine{core: k.Engine, scheduler: k.Scheduler}
	k.Faults.FailTimes("enable-hooks:global", 1, errors.New("boom"))

	booted := make(chan error, 1)
	go func() { booted <- k.Boot() }()

	now := k.Clock.Now()
	k.Wait("global sync backoff", func() bool { return k.Clock.ArmedAt(now.Add(retry.Min)) > 0 })
	d := e.converge(now)
	k.AdvanceToNextTimer("global sync retry")
	require.NoError(t, <-booted)

	require.True(t, d.Paused)
	g := d.Packages[schedule.GlobalNode]
	require.True(t, g.WaitingForHooks)
	require.Contains(t, g.Error, "startHooks")
	require.Equal(t, int64(1), g.RetryInSeconds)
}
