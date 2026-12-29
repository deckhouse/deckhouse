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

package modules

import (
	"context"
	"testing"

	addonhooks "github.com/flant/addon-operator/pkg/module_manager/models/hooks"
	"github.com/flant/addon-operator/pkg/module_manager/models/hooks/kind"
	"github.com/flant/shell-operator/pkg/executor"
	bctx "github.com/flant/shell-operator/pkg/hook/binding_context"
	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/metrics"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/hooks"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/addonutils"
	"github.com/deckhouse/deckhouse/pkg/log"
	metricsstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
	"github.com/deckhouse/deckhouse/pkg/metrics-storage/operation"
)

type metricsHook struct {
	hooks.Hook
	ops []operation.MetricOperation
}

func (metricsHook) GetName() string                             { return "reserved_uid" }
func (metricsHook) GetConfigVersion() string                    { return "v1" }
func (metricsHook) GetHookConfig() *addonhooks.ModuleHookConfig { return nil }

func (h metricsHook) Execute(context.Context, string, []bctx.BindingContext, string, addonutils.Values, addonutils.Values, map[string]string) (*kind.HookResult, error) {
	return &kind.HookResult{Usage: &executor.CmdUsage{}, Metrics: h.ops}, nil
}

func TestHookMetricsSeparateFromRunStatistics(t *testing.T) {
	controller := metricsstorage.NewMetricStorage(metricsstorage.WithNewRegistry())
	published := metricsstorage.NewMetricStorage(metricsstorage.WithNewRegistry())
	require.NoError(t, metrics.RegisterDeckhouseControllerMetrics(controller))
	require.NoError(t, metrics.RegisterAddonHookMetrics(controller))

	m, err := NewModuleByConfig("istio", &Config{
		Definition:         Definition{Name: "istio", Version: "v1.0.0"},
		Metrics:            metrics.Stores{Controller: controller, Hooks: published},
		GlobalValuesGetter: func() addonutils.Values { return addonutils.Values{} },
	}, log.NewNop())
	require.NoError(t, err)

	const name = "d8_istio_pod_container_reserved_uid"
	one := 1.0
	hook := metricsHook{ops: []operation.MetricOperation{
		{Group: "conflicts", Action: operation.ActionExpireMetrics},
		{
			Group: "conflicts", Action: operation.ActionGaugeSet, Name: name, Value: &one,
			Labels: map[string]string{"namespace": "shop", "pod": "api-7", "container": "app"},
		},
	}}
	require.NoError(t, m.runHook(t.Context(), hook, nil))

	checkController := func() {
		t.Helper()
		families, err := controller.Gather()
		require.NoError(t, err)
		var names []string
		for _, family := range families {
			names = append(names, family.GetName())
		}
		require.Contains(t, names, metrics.ModuleHookRunSeconds)
		require.Contains(t, names, metrics.ModuleHookRunMaxRSSBytes)
		require.NotContains(t, names, name)
	}
	checkController()

	families, err := published.Gather()
	require.NoError(t, err)
	require.Len(t, families, 1)
	require.Equal(t, name, families[0].GetName())
	require.Len(t, families[0].GetMetric(), 1)
	labels := map[string]string{}
	for _, pair := range families[0].GetMetric()[0].GetLabel() {
		labels[pair.GetName()] = pair.GetValue()
	}
	require.Equal(t, map[string]string{
		"hook": "reserved_uid", "module": "istio",
		"namespace": "shop", "pod": "api-7", "container": "app",
	}, labels)

	// A hook with no conflicts clears its group without removing the run statistics.
	hook.ops = hook.ops[:1]
	require.NoError(t, m.runHook(t.Context(), hook, nil))
	families, err = published.Gather()
	require.NoError(t, err)
	require.Empty(t, families)
	checkController()
}
