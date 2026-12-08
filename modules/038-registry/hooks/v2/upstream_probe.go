/*
Copyright 2026 Flant JSC

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

	http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package v2

import (
	"context"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/sdk"
	"github.com/flant/shell-operator/pkg/kube_events_manager/types"
	"k8s.io/utils/ptr"

	"github.com/deckhouse/deckhouse/go_lib/dependency"
	"github.com/deckhouse/deckhouse/modules/038-registry/hooks/helpers"
)

// The request to the upstream that the gate in switch.go reads the verdict of. In a hook of its own,
// on a queue of its own: the gate runs before every Helm run of the module, in the main queue, and a
// registry that does not answer must not hold that queue, nor this module's other hooks.
const (
	upstreamProbeQueue = "/modules/registry/upstream-probe"

	probeSwitchSnapName = "probe-v2-switch"
	probeImageSnapName  = "probe-deckhouse-image"
	probeConfigSnapName = "probe-module-config"
)

var _ = sdk.RegisterFunc(
	&go_hook.HookConfig{
		Queue: upstreamProbeQueue,
		// addon-operator drops schedule events until its first converge is done, and an update
		// converges for as long as every module takes to roll out. The handover waits on this hook,
		// and the watch events it also runs on can be lost while the API server is busy.
		Settings: &go_hook.HookConfigSettings{EnableSchedulesOnStartup: true},
		// Every minute, so that a registry that was down, or an image pushed after a refusal, is
		// picked up. The gate reads the verdict half a minute later, see switchRecheckSchedule.
		Schedule: []go_hook.ScheduleConfig{
			{Name: "probe-upstream", Crontab: "* * * * *"},
		},
		Kubernetes: []go_hook.KubernetesConfig{
			{
				// Once the handover is recorded there is nothing to ask.
				Name:       probeSwitchSnapName,
				ApiVersion: "v1",
				Kind:       "Secret",
				NameSelector: &types.NameSelector{
					MatchNames: []string{SwitchSecretName},
				},
				NamespaceSelector: &types.NamespaceSelector{
					NameSelector: &types.NameSelector{MatchNames: []string{"d8-system"}},
				},
				ExecuteHookOnEvents:          ptr.To(false),
				ExecuteHookOnSynchronization: ptr.To(false),
				FilterFunc:                   filterSwitchSecret,
			},
			{
				Name:       probeImageSnapName,
				ApiVersion: "apps/v1",
				Kind:       "Deployment",
				NameSelector: &types.NameSelector{
					MatchNames: []string{"deckhouse"},
				},
				NamespaceSelector: &types.NamespaceSelector{
					NameSelector: &types.NameSelector{MatchNames: []string{"d8-system"}},
				},
				ExecuteHookOnEvents:          ptr.To(false),
				ExecuteHookOnSynchronization: ptr.To(false),
				FilterFunc:                   filterDeckhouseImage,
			},
			{
				// A changed configuration is asked about at once rather than on the next minute. The
				// values may not carry it yet on this event, and the schedule catches up then.
				Name:       probeConfigSnapName,
				ApiVersion: "deckhouse.io/v1alpha1",
				Kind:       "ModuleConfig",
				NameSelector: &types.NameSelector{
					MatchNames: []string{moduleConfigName},
				},
				FilterFunc: filterModuleConfig,
			},
		},
	},
	dependency.WithExternalDependencies(handleUpstreamProbe),
)

// handleUpstreamProbe asks the configured upstream for the image Deckhouse runs, unless the handover
// is recorded, the module's values are not `Managed`, the configuration fails without a request, or a
// fresh verdict is already recorded for it.
func handleUpstreamProbe(ctx context.Context, input *go_hook.HookInput, dc dependency.Container) error {
	if _, err := helpers.SnapshotToSingle[string](input, probeSwitchSnapName); err == nil {
		return nil
	}

	settings, err := readSettings(input)
	if err != nil || settings.Mode != managedMode {
		return nil
	}

	image, _ := helpers.SnapshotToSingle[string](input, probeImageSnapName)
	target, refusal := newUpstreamTarget(buildRegistryConfig(settings).Primary.Upstream, image)
	if refusal != "" {
		return nil
	}

	key := target.key()
	now := dc.GetClock().Now()
	if verdict, ok := verdicts.get(key); ok && verdict.fresh(now) {
		return nil
	}

	verdicts.put(key, upstreamVerdict{At: now, Refusal: probeUpstream(ctx, input.Logger, target)})
	return nil
}
