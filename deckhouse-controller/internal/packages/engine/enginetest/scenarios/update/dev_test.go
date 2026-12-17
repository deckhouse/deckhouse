// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package update_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	et "github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/enginetest"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/lifecycle/model"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/schedule"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/registry"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/addonutils"
)

// lookup is a registry call held until the test supplies a digest or the engine cancels it.
type lookup struct {
	repo     registry.Remote
	tag      string
	reply    chan string
	canceled chan struct{}
}

// lookups synchronizes the test with the registry worker.
type lookups chan lookup

// GetImageDigest simulates a registry that can return a late success after cancellation.
func (l lookups) GetImageDigest(ctx context.Context, repo registry.Remote, _, tag string) (string, error) {
	call := lookup{repo, tag, make(chan string, 1), make(chan struct{})}
	select {
	case l <- call:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	select {
	case digest := <-call.reply:
		if digest == "" {
			return "", errors.New("registry unavailable")
		}
		return digest, nil
	case <-ctx.Done():
		close(call.canceled)
		return "sha256:" + strings.Repeat("c", 64), nil
	}
}

// next checks the source of the next lookup.
func (l lookups) next(t *testing.T, d model.Desired) lookup {
	t.Helper()
	select {
	case call := <-l:
		require.Equal(t, d.Source.Repository, call.repo)
		require.Equal(t, d.DevTag, call.tag)
		return call
	case <-time.After(et.Timeout):
		t.Fatal("no registry request")
		return lookup{}
	}
}

// devModule follows a mutable image instead of a release.
func devModule() model.Desired {
	d := et.Module(mod, "")
	d.DevTag = "pr-1"
	d.Source.Repository.Name = "first"
	d.Policy.Force = true
	return d
}

// TestDevRefresh covers first failure, recovery, a new source and a new push.
func TestDevRefresh(t *testing.T) {
	l := make(lookups)
	k := et.New(t, et.WithGlobal(), et.WithRegistry(l))
	k.MustBoot()
	d := devModule()
	a, b := "sha256:"+strings.Repeat("a", 64), "sha256:"+strings.Repeat("b", 64)
	first, second := registry.DevVersion(a), registry.DevVersion(b)

	refresh := func(digest string) {
		t.Helper()
		k.ApplyModule(d, true)
		l.next(t, d).reply <- digest
	}
	failed := func(r model.Report) bool { return r.Candidate.Reason == model.ReasonResolveFailed }
	refresh("")
	r := k.WaitReport(mod, "first lookup failed", failed)
	require.Empty(t, r.CurrentVersion)
	require.Contains(t, r.Candidate.Message, "registry unavailable")

	refresh(a)
	k.WaitReport(mod, "first revision running", func(r model.Report) bool { return et.Running(r, first) })
	mark := k.Mark()
	refresh("")
	r = k.WaitReport(mod, "update lookup failed", failed)
	require.Equal(t, first, r.CurrentVersion)
	refresh(a)
	k.WaitReport(mod, "same revision recovered", func(r model.Report) bool { return et.Running(r, first) && r.Candidate.IsZero() })

	d.DevTag = "pr-2"
	refresh(a)
	d.Source.Repository.Name = "second"
	refresh("")
	k.WaitReport(mod, "new repository observed", func(r model.Report) bool {
		return failed(r) && r.Candidate.Repository == "second" && r.Candidate.DevTag == "pr-2"
	})
	refresh(a)
	k.WaitReport(mod, "new source resolved to current revision", func(r model.Report) bool {
		return et.Running(r, first) && r.Candidate.IsZero()
	})
	refresh(b)
	k.WaitReport(mod, "new push running", func(r model.Report) bool { return et.Running(r, second) })
	require.Zero(t, k.Count(mark, "attach:"+mod+"@"+first))
	require.Equal(t, 1, k.Count(mark, "attach:"+mod+"@"+second))
}

// TestDevCancellation checks that a late lookup cannot install anything after a source change.
func TestDevCancellation(t *testing.T) {
	for _, action := range []string{"release", "remove", "shutdown", "tag", "repository address"} {
		t.Run(action, func(t *testing.T) {
			l := make(lookups)
			k := et.New(t, et.WithGlobal(), et.WithRegistry(l))
			k.MustBoot()
			d := devModule()
			k.ApplyModule(d, true)
			call := l.next(t, d)
			switch action {
			case "release":
				k.ApplyModule(et.Module(mod, v1), true)
				k.WaitReport(mod, "release active", func(r model.Report) bool { return et.Running(r, v1) })
			case "remove":
				k.Engine.Remove(mod, model.KindModule)
				k.WaitReport(mod, "removed", func(r model.Report) bool { return r.Removed })
			case "shutdown":
				k.Shutdown()
			case "tag", "repository address":
				if action == "tag" {
					d.DevTag = "pr-2"
				} else {
					d.Source.Repository.Repository = "registry.example.org/modules"
				}
				k.ApplyModule(d, true)
				l.next(t, d).reply <- ""
				k.WaitReport(mod, "replacement failed", func(r model.Report) bool { return r.Candidate.DevTag == d.DevTag })
			}
			select {
			case <-call.canceled:
			case <-time.After(et.Timeout):
				t.Fatal("lookup not canceled")
			}
			k.Shutdown()
			require.Zero(t, k.Count(0, "attach:"+mod+"@dev-"+strings.Repeat("c", 64)))
		})
	}
}

// TestDevRestart restores the active digest before following the tag again.
func TestDevRestart(t *testing.T) {
	l := make(lookups)
	k := et.New(t, et.WithGlobal(), et.WithRegistry(l))
	a := "sha256:" + strings.Repeat("a", 64)
	version := registry.DevVersion(a)
	cp := et.Restored(et.Module(mod, version), addonutils.Values{})
	enabled := true
	cp.Intent = &enabled
	k.MustBoot(cp)
	k.WaitReport(mod, "restored", func(r model.Report) bool { return et.Running(r, version) })
	d := devModule()
	k.ApplyModule(d, true)
	call := l.next(t, d)
	k.ApplyModule(et.WithSettings(d, addonutils.Values{"a": 1}), true)
	k.WaitReport(mod, "settings during lookup", func(r model.Report) bool { return r.Current.AppliedValues["a"] == 1 })
	call.reply <- ""
	r := k.WaitReport(mod, "lookup failed", func(r model.Report) bool { return r.Candidate.Reason == model.ReasonResolveFailed })
	require.Equal(t, version, r.CurrentVersion)
	k.ApplyModule(d, true)
	l.next(t, d).reply <- a
	k.WaitReport(mod, "recovered", func(r model.Report) bool { return r.Candidate.IsZero() })
	require.Equal(t, 1, k.Count(0, "attach:"+mod+"@"+version))
}

// TestDevSourceSupersedesRelease withdraws the planned release while the dev lookup is pending.
func TestDevSourceSupersedesRelease(t *testing.T) {
	l := make(lookups)
	k := et.New(t, et.WithGlobal(), et.WithRegistry(l))
	k.MustBoot()
	k.ApplyModule(et.Module(mod, v1), true)
	k.WaitReport(mod, "running release", func(r model.Report) bool { return et.Running(r, v1) })
	d := et.Module(mod, v2)
	window := new(et.Window)
	window.OpenAt(k.Clock.Now().Add(time.Hour))
	d.Policy.Windows = window
	k.ApplyModule(d, true)
	k.WaitReport(mod, "waiting for release window", func(r model.Report) bool { return r.Candidate.Blocked == model.ReasonWaitingWindow })
	dev := devModule()
	k.ApplyModule(dev, true)
	l.next(t, dev)
	k.WaitReport(mod, "release withdrawn", func(r model.Report) bool { return r.Candidate.IsZero() })
	k.Clock.Advance(time.Hour)
	k.Shutdown()
	require.Zero(t, k.Count(0, "add-node:"+mod+"@"+v2))
}

// cancelingNotifier runs a callback between cancellation and the webhook returning.
type cancelingNotifier func()

// Notify waits for the engine to cancel the announcement.
func (onCancel cancelingNotifier) Notify(ctx context.Context, _ model.Announcement) error {
	<-ctx.Done()
	onCancel()
	return ctx.Err()
}

// TestDevSourceChangedDuringNotificationCancel prevents a forced release from
// activating if a dev request supersedes it while its notification stops.
func TestDevSourceChangedDuringNotificationCancel(t *testing.T) {
	l := make(lookups)
	k := et.New(t, et.WithGlobal(), et.WithRegistry(l))
	k.MustBoot()
	k.ApplyModule(et.Module(mod, v1), true)
	k.WaitReport(mod, "running release", func(r model.Report) bool { return et.Running(r, v1) })

	dev := devModule()
	release := et.Module(mod, v2)
	release.Policy.Notification = &model.Notification{
		Notifier: cancelingNotifier(func() { k.ApplyModule(dev, true) }),
	}
	k.ApplyModule(release, true)
	k.WaitReport(mod, "announcing release", func(r model.Report) bool {
		return r.Candidate.Blocked == model.ReasonWaitingNotification
	})

	release.Policy.Force = true
	k.ApplyModule(release, true)
	l.next(t, dev).reply <- ""
	report := k.WaitReport(mod, "dev lookup failed", func(r model.Report) bool {
		return r.Candidate.Reason == model.ReasonResolveFailed
	})
	require.Equal(t, v1, report.CurrentVersion)
	require.Zero(t, k.Count(0, "add-node:"+mod+"@"+v2))
}

// TestDevSourceChangedDuringValidation rejects the old decision even if the latest tag is identical.
func TestDevSourceChangedDuringValidation(t *testing.T) {
	l := make(lookups)
	k := et.New(t, et.WithGlobal(), et.WithRegistry(l))
	k.MustBoot()
	k.ApplyModule(et.Module(mod, v1), true)
	k.WaitReport(mod, "running release", func(r model.Report) bool { return et.Running(r, v1) })

	a := "sha256:" + strings.Repeat("a", 64)
	version := registry.DevVersion(a)
	checking := make(chan struct{}, 1)
	release := make(chan struct{})
	k.Loader.Set(mod, version, et.Spec{Validate: func(addonutils.Values) error {
		checking <- struct{}{}
		select {
		case <-release:
			return nil
		case <-t.Context().Done():
			return t.Context().Err()
		}
	}})
	d := devModule()
	k.ApplyModule(d, true)
	l.next(t, d).reply <- a
	select {
	case <-checking:
	case <-time.After(et.Timeout):
		t.Fatal("candidate never validated")
	}
	next := d
	next.DevTag = "other"
	k.ApplyModule(next, true)
	k.ApplyModule(d, true)
	close(release)
	l.next(t, d).reply <- ""
	k.WaitReport(mod, "latest lookup failed", func(r model.Report) bool { return r.Candidate.Reason == model.ReasonResolveFailed })
	require.Zero(t, k.Count(0, "add-node:"+mod+"@"+version))
}

// TestDevImageRequirements checks the image even with forced updates.
func TestDevImageRequirements(t *testing.T) {
	l := make(lookups)
	k := et.New(t, et.WithGlobal(), et.WithRegistry(l))
	k.MustBoot()
	a := "sha256:" + strings.Repeat("a", 64)
	k.Loader.Set(mod, registry.DevVersion(a), et.Spec{Constraints: schedule.Constraints{
		Dependencies: map[string]schedule.Dependency{"dep": {}},
	}})
	d := devModule()
	k.ApplyModule(d, true)
	l.next(t, d).reply <- a
	r := k.WaitReport(mod, "blocked by dependency", func(r model.Report) bool { return r.Candidate.Blocked == model.ReasonRequirementsNotMet })
	require.Empty(t, r.CurrentVersion)
	k.ApplyModule(et.Module("dep", v1), true)
	k.WaitReport(mod, "dependency satisfied", func(r model.Report) bool { return et.Running(r, registry.DevVersion(a)) })
}

// TestDevBootAttachFailure preserves the normal restore failure before the first Apply.
func TestDevBootAttachFailure(t *testing.T) {
	k := et.New(t, et.WithGlobal())
	version := registry.DevVersion("sha256:" + strings.Repeat("a", 64))
	k.Faults.Fail("attach:"+mod+"@"+version, errors.New("registry unavailable"))
	err := k.Boot(et.Restored(et.Module(mod, version), addonutils.Values{}))
	require.ErrorContains(t, err, "registry unavailable")
	_, known := k.Engine.Report(mod)
	require.False(t, known)
}
