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

package boot_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/core"
	et "github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/enginetest"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/lifecycle/model"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/schedule"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/schedule/rule/script"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/addonutils"
)

// providerScript disables the parent when its restored configuration is missing.
func (s *restartSuite) providerScript() *script.Descriptor {
	path := filepath.Join(s.T().TempDir(), "enabled")
	body := `#!/bin/sh
if grep -q '"provider"' "$CONFIG_VALUES_PATH"; then
    echo true > "$MODULE_ENABLED_RESULT"
else
    echo false > "$MODULE_ENABLED_RESULT"
fi
`
	s.Require().NoError(os.WriteFile(path, []byte(body), 0o755))
	return &script.Descriptor{Path: path}
}

// TestSlowCheckpointPreservesDependents blocks application of an installed dependency across a restart.
func (s *restartSuite) TestSlowCheckpointPreservesDependents() {
	parent := et.WithSettings(et.Embedded("parent", "v1.0.0"), addonutils.Values{"provider": "custom"})
	child := et.Embedded("child", "v1.0.0")
	leaf := et.Embedded("leaf", "v1.0.0")
	modules := []model.Desired{parent, child, leaf}
	spec := et.Spec{EnabledScript: s.providerScript()}
	cluster := func() *et.Kit {
		k := et.New(s.T(), et.WithGlobal())
		k.Loader.Set(parent.Name, "", spec)
		for i, m := range modules[1:] {
			k.Loader.Set(m.Name, "", et.Spec{Constraints: schedule.Constraints{
				Dependencies: map[string]schedule.Dependency{modules[i].Name: {}},
			}})
		}
		return k
	}

	previous := cluster()
	previous.MustBoot()
	packages := make([]model.BootPackage, 0, len(modules))
	for _, m := range modules {
		previous.ApplyModule(m, true)
		running(previous, m.Name, m.Version)
		bp := checkpoint(previous, m)
		s.Require().NotNil(bp.Settings)
		packages = append(packages, bp)
	}
	global := previous.Report(schedule.GlobalNode).Current
	s.Require().NotNil(global.AppliedValues)
	previous.Shutdown()
	for _, m := range modules {
		s.Require().True(previous.Nelm.Installed(m.Name))
	}

	k := cluster()
	k.Nelm.RestoreReleases(previous.Nelm)
	k.GlobalSettings = &model.Settings{Values: global.AppliedValues, SchemaVersion: global.AppliedSettingsVersion}
	key := "apply-settings:" + parent.Name + "@" + parent.Version
	release := k.Faults.Block(key)
	defer release()
	booted := make(chan error, 1)
	go func() { booted <- k.Boot(packages...) }()

	k.WaitLog(0, "blocked:"+key)
	s.Zero(k.Count(0, "add-node:"+child.Name+"@"+child.Version))
	s.False(k.Engine.Converged())
	release()
	s.Require().NoError(<-booted)

	for _, m := range modules {
		running(k, m.Name, m.Version)
		s.True(k.Nelm.Installed(m.Name))
		s.Equal(1, k.Count(0, "apply-settings:"+m.Name+"@"+m.Version))
		s.Zero(k.Count(0, "delete:"+m.Name), "restart must preserve %s", m.Name)
	}
}

// TestInvalidGlobalCheckpointStopsStartup rejects an unusable Global before any hook runs.
func (s *restartSuite) TestInvalidGlobalCheckpointStopsStartup() {
	k := et.New(s.T(), et.WithGlobal())
	failure := errors.New("schema mismatch")
	k.Faults.Fail("apply-settings:global@"+et.GlobalVersion, failure)
	err := k.Boot()
	s.Require().ErrorIs(err, failure)
	s.NotErrorIs(err, core.ErrPackagePreparation)
	s.Zero(k.Count(0, "hook:global:onStartup"))
	s.Zero(k.Count(0, "add-node:global@"+et.GlobalVersion))
}

// TestCheckpointRetry prepares all packages again before publishing any nodes.
func (s *restartSuite) TestCheckpointRetry() {
	k := et.New(s.T(), et.WithGlobal())
	app := et.App("ns", "app", "v1.0.0")
	m := et.Module("mod", "v1.0.0")
	packages := []model.BootPackage{enabled(et.Restored(m, addonutils.Values{})), et.Restored(app, addonutils.Values{})}
	packages[1].Settings.SchemaVersion = 1
	key := "apply-settings:" + app.Name + "@" + app.Version
	k.Faults.FailTimes(key, 1, errors.New("catalog unavailable"))
	for _, name := range []string{schedule.GlobalNode, app.Name, m.Name} {
		k.Hooks.SettingsError(name, errors.New("runtime validation must not run at boot"))
	}
	s.Require().ErrorIs(k.Boot(packages...), core.ErrPackagePreparation)
	for _, pkg := range packages {
		_, ok := k.Engine.Report(pkg.Name)
		s.False(ok)
		s.Zero(k.Count(0, "add-node:"+pkg.Name+"@"+pkg.Version))
	}
	s.Require().NoError(k.Engine.BootPackages(s.T().Context(), packages))
	for _, pkg := range packages {
		running(k, pkg.Name, pkg.Version)
		s.Zero(k.Count(0, "validate:"+pkg.Name+"@"+pkg.Version))
	}
	s.Zero(k.Count(0, "validate:global@"+et.GlobalVersion))
	s.Equal(2, k.Count(0, key))
	s.Equal(1, k.Count(0, "hook:global:onStartup"))
	// Replaying the same spec with an omitted version must not recheck revoked grants.
	k.Engine.Apply(et.WithSettings(app, addonutils.Values{}))
	s.False(k.WaitFor(quiet, func() bool { return k.Count(0, "validate:"+app.Name+"@"+app.Version) > 0 }))
	k.Engine.Apply(et.WithSettings(app, addonutils.Values{"new": true}))
	k.WaitReport(app.Name, "new settings rejected", func(r model.Report) bool {
		return et.False(r.Current.Configured, model.ReasonSettingsInvalid)
	})
	s.True(k.Nelm.Installed(app.Name))
}

// TestRemovingSkipsCheckpoint lets an interrupted uninstall finish with an unusable checkpoint.
func (s *restartSuite) TestRemovingSkipsCheckpoint() {
	k := et.New(s.T())
	app := et.App("ns", "app", "v1.0.0")
	bp := et.Restored(app, addonutils.Values{})
	bp.Removing = true
	bp.Settings.SchemaVersion = 2
	key := "apply-settings:" + app.Name + "@" + app.Version
	k.Faults.Fail(key, errors.New("invalid checkpoint"))
	k.MustBoot(bp)
	k.WaitReport(app.Name, "removed", func(r model.Report) bool { return r.Removed })
	s.Zero(k.Count(0, key))
}

// TestCancelledRestoreWithoutGlobal keeps an early Resume pending until a successful retry.
func (s *restartSuite) TestCancelledRestoreWithoutGlobal() {
	k := et.New(s.T())
	app := et.App("ns", "app", "v1.0.0")
	packages := []model.BootPackage{et.Restored(app, addonutils.Values{})}
	key := "apply-settings:" + app.Name + "@" + app.Version
	release := k.Faults.Block(key)
	defer release()
	ctx, cancel := context.WithCancel(s.T().Context())
	defer cancel()
	k.Engine.Resume()
	booted := make(chan error, 1)
	go func() { booted <- k.Engine.BootPackages(ctx, packages) }()
	k.WaitLog(0, "blocked:"+key)
	cancel()
	select {
	case err := <-booted:
		s.Require().ErrorIs(err, context.Canceled)
	case <-time.After(et.Timeout):
		s.T().Fatal("boot did not stop after cancellation")
	}
	s.Zero(k.Count(0, "add-node:"+app.Name+"@"+app.Version))
	release()
	s.Require().NoError(k.Engine.BootPackages(s.T().Context(), packages))
	running(k, app.Name, app.Version)
}
