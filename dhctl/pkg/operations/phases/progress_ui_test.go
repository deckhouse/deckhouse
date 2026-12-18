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

package phases

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testTitles(t *testing.T) *Titles {
	t.Helper()

	titles, err := LoadTitles()
	require.NoError(t, err)

	return titles
}

func TestPhaseToString_DeclaredPhasesHaveTitles(t *testing.T) {
	t.Parallel()

	titles := testTitles(t)

	for operation, list := range map[Operation][]PhaseWithSubPhases{
		OperationBootstrap: BootstrapPhases(),
		OperationConverge:  ConvergePhases(),
		OperationDestroy:   DestroyPhases(),
	} {
		for _, phase := range list {
			// Compare against the catalog itself rather than against the raw code: a missing
			// entry makes phaseToString fall back to the code, but an entry legitimately equal
			// to it exists too (Preparation: "Preparation"), so "rendered != code" proves nothing.
			require.NotEmptyf(t, titles.Phase(phase.Phase), "%s: phase %q has no catalog entry", operation, phase.Phase)

			rendered := strings.TrimSpace(phaseToString(titles, Progress{CurrentPhase: phase.Phase}, false))
			assert.Equalf(t, titles.Phase(phase.Phase), rendered, "%s: phase %q", operation, phase.Phase)

			for _, subPhase := range phase.SubPhases {
				require.NotEmptyf(t, titles.SubPhase(subPhase), "%s: sub-phase %q has no catalog entry", operation, subPhase)

				line := strings.TrimSpace(phaseToString(titles, Progress{CurrentPhase: phase.Phase, CurrentSubPhase: subPhase}, false))

				_, renderedSub, ok := strings.Cut(line, ": ")
				require.Truef(t, ok, "%s: sub-phase %q renders as %q", operation, subPhase, line)
				assert.Equalf(t, titles.SubPhase(subPhase), renderedSub, "%s: sub-phase %q", operation, subPhase)
			}
		}
	}
}

func TestConsumeProgress_BarIsFullWhenTheDeclaredTailDidNotRun(t *testing.T) {
	t.Parallel()

	var events []Progress
	tracker := NewProgressTracker(OperationConverge, func(progress Progress) error {
		events = append(events, progress)

		return nil
	})
	tracker.SetClusterConfig(ClusterConfig{ClusterType: "Static", HasClusterConfiguration: true})

	// CLI converge never announces DeckhouseConfiguration - converger.go puts it into skipPhases
	// for every non-commander run - so the run ends on AllNodes and Complete names AllNodes too.
	require.NoError(t, tracker.Progress("", ConvergeCheckPhase, "", ProgressOpts{}))
	require.NoError(t, tracker.Progress(ConvergeCheckPhase, InstallDeckhousePhase, "", ProgressOpts{}))
	require.NoError(t, tracker.Progress(InstallDeckhousePhase, AllNodesPhase, "", ProgressOpts{}))
	require.NoError(t, tracker.Progress(AllNodesPhase, "", "", ProgressOpts{}))
	require.NoError(t, tracker.Complete(AllNodesPhase))

	recorder := replay(t, events)

	assert.Equal(t, 1.0, recorder.bar())
	// The last phase that ran is named twice, by its own transition and by Complete. Only the
	// first of those is a phase transition; the second exists to carry the bar to the end.
	assert.Equal(t, []string{"Check cluster configuration", "Install Deckhouse", "Process all nodes"}, recorder.titles)
}

func TestConsumeProgress_DeleteResourcesUsesTrackerFractions(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		clusterType string
		expected    []float64
	}{
		{clusterType: "Cloud", expected: []float64{0, 0.06, 0.13, 0.19, 0.25, 0.25}},
		{clusterType: "Static", expected: []float64{0, 0.17, 0.33, 0.38, 0.42, 0.46, 0.5, 0.5}},
	} {
		t.Run(tt.clusterType, func(t *testing.T) {
			var events []Progress
			tracker := NewProgressTracker(OperationDestroy, func(progress Progress) error {
				events = append(events, progress)
				return nil
			})
			tracker.SetClusterConfig(ClusterConfig{ClusterType: tt.clusterType, HasClusterConfiguration: true})
			var completed OperationPhase
			if tt.clusterType == "Static" {
				require.NoError(t, tracker.Progress("", CreateStaticDestroyerNodeUserPhase, "", ProgressOpts{}))
				require.NoError(t, tracker.Progress(CreateStaticDestroyerNodeUserPhase, WaitStaticDestroyerNodeUserPhase, "", ProgressOpts{}))
				completed = WaitStaticDestroyerNodeUserPhase
			}
			require.NoError(t, tracker.Progress(completed, DeleteResourcesPhase, "", ProgressOpts{}))
			for _, step := range []OperationSubPhase{
				DeleteResourcesSubPhaseDeckhouseController,
				DeleteResourcesSubPhaseServices,
				DeleteResourcesSubPhaseStorage,
				DeleteResourcesSubPhaseMachineManagement,
			} {
				require.NoError(t, tracker.Progress("", "", step, ProgressOpts{}))
			}
			require.NoError(t, tracker.Progress(DeleteResourcesPhase, SetDeckhouseResourcesDeletedPhase, "", ProgressOpts{}))

			recorder := replay(t, events)
			assert.Equal(t, tt.expected, recorder.values)
		})
	}
}

// replay drives consumeProgress with the recorded events and returns what it logged.
func replay(t *testing.T, events []Progress) *progressRecorder {
	t.Helper()

	recorder := &progressRecorder{}
	titles := testTitles(t)
	progressCh := make(chan Progress)
	stop := make(chan struct{})
	done := make(chan struct{})

	go func() {
		defer close(done)

		consumeProgress(t.Context(), slog.New(recorder), titles, progressCh, stop)
	}()

	for _, event := range events {
		progressCh <- event
	}

	close(stop)
	<-done

	require.NotEmpty(t, recorder.values, "the bar was never advanced")

	return recorder
}

// progressRecorder collects the bar fractions, which dhlog.Progress puts on the record under the
// progress_value attribute, and the phase titles logged beside them.
type progressRecorder struct {
	values []float64
	titles []string
}

func (r *progressRecorder) bar() float64 { return r.values[len(r.values)-1] }

func (r *progressRecorder) Enabled(context.Context, slog.Level) bool { return true }

func (r *progressRecorder) Handle(_ context.Context, record slog.Record) error {
	isBar := false

	record.Attrs(func(attr slog.Attr) bool {
		if attr.Key == "progress_value" {
			r.values = append(r.values, attr.Value.Float64())
			isBar = true
		}

		return true
	})

	if !isBar && record.Message != "progress:end" {
		r.titles = append(r.titles, record.Message)
	}

	return nil
}

func (r *progressRecorder) WithAttrs([]slog.Attr) slog.Handler { return r }

func (r *progressRecorder) WithGroup(string) slog.Handler { return r }

func TestPhaseToString_UnknownNameFallsBackToRawName(t *testing.T) {
	t.Parallel()

	const unknown OperationPhase = "PhaseAddedLater"

	assert.Equal(t, string(unknown), strings.TrimSpace(phaseToString(testTitles(t), Progress{CurrentPhase: unknown}, false)))
}

func TestPhaseLists_MatchWhatIsAnnounced(t *testing.T) {
	t.Parallel()

	i := slices.IndexFunc(BootstrapPhases(), func(p PhaseWithSubPhases) bool { return p.Phase == InstallKubernetesPhase })
	require.GreaterOrEqual(t, i, 0, "InstallKubernetes is not declared")

	subPhases := BootstrapPhases()[i].SubPhases
	assert.Equal(t,
		slices.Index(subPhases, InstallKubernetesSubPhaseNodePreparation)+1,
		slices.Index(subPhases, InstallKubernetesSubPhaseModulesPreparation),
		"ModulesPreparation must be declared right after NodePreparation, as it is completed in steps_bashible.go",
	)

	for _, phase := range ConvergePhases() {
		assert.NotEqual(t, ScaleToMultiMasterPhase, phase.Phase, "ScaleToMultiMaster is a converge state value, not a phase")
	}
}
