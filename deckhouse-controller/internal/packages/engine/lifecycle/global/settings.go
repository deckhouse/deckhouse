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

// Configuration state: pushed global settings validated and applied to the global module.

package global

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/lifecycle/configstate"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/lifecycle/model"
	"github.com/deckhouse/deckhouse/pkg/log"
)

// accept is Current's accept (current/settings.go) for the global settings; their checksum
// covers the effective values alone.
func (g *Global) accept(ctx context.Context, settings *model.Settings, checksum string) {
	out := g.state.settings.Accept(checksum, &g.state.accept, g.clock, func() (*configstate.Accepted, error) {
		res, err := g.module.ValidateSettings(ctx, settings.SchemaVersion, settings.Values)
		if err != nil {
			return nil, fmt.Errorf("validate settings: %w", err)
		}
		if !res.Valid {
			return nil, fmt.Errorf("validate settings: %s", res.Message)
		}

		return g.applySettings(ctx, settings)
	})

	if out.Err != nil {
		if ctx.Err() != nil {
			return
		}

		g.reporter.UpdateCurrent(func(r *model.CurrentReport) {
			r.Configured = model.FalseCondition(model.ReasonSettingsInvalid, out.Err.Error())
			r.Configured.RetryAt = out.Until
		})

		g.logger.Warn("global settings not accepted, the last accepted ones stay in force",
			slog.Duration("retry_in", out.Until.Sub(g.clock.Now())), log.Err(out.Err))

		return
	}

	g.reportAccepted()
}

// reportAccepted exposes the configuration in force before the next run.
func (g *Global) reportAccepted() {
	accepted := g.state.settings.Accepted

	// Reported before any run succeeds (CurrentReport.AcceptedValues).
	g.reporter.UpdateCurrent(func(r *model.CurrentReport) {
		r.Configured = model.TrueCondition()
		r.AcceptedValues, r.AcceptedChecksum = accepted.Values, accepted.Checksum
	})
}

// applySettings installs a trusted checkpoint or validated runtime settings.
func (g *Global) applySettings(ctx context.Context, settings *model.Settings) (*configstate.Accepted, error) {
	if err := g.module.ApplySettings(ctx, settings.SchemaVersion, settings.Values); err != nil {
		return nil, fmt.Errorf("apply settings: %w", err)
	}
	values := g.module.GetSettings()
	sum, err := configstate.Checksum(values)
	if err != nil {
		return nil, err
	}

	return &configstate.Accepted{Values: values, SchemaVersion: g.module.LatestSettingsVersion(), Checksum: sum}, nil
}
