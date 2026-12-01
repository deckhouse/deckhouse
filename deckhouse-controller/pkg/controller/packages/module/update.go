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

package module

import (
	"context"
	"slices"

	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/app"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha2"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1beta1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/controller/packages/module/status"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/releaseupdater"
	"github.com/deckhouse/deckhouse/go_lib/hooks/update"
	"github.com/deckhouse/deckhouse/pkg/log"
)

// deckhouseSettings hands out the deckhouse update settings and release channel, parsed outside the controller once
// per change of the deckhouse ModuleConfig.
type deckhouseSettings interface {
	Ready() bool
	GetUpdateSettings() releaseupdater.Settings
	GetReleaseChannel() string
	SubscribeUpdate() <-chan struct{}
}

// updateSettings resolves the update settings the module follows: its own spec.update, the deckhouse update settings
// without it. The notification is always the deckhouse one. Blocks until the deckhouse settings first arrive.
func (r *reconciler) updateSettings(module *v1beta1.Module) releaseupdater.Settings {
	deckhouse := r.deckhouseSettings.GetUpdateSettings()

	// The disruption approval is a Deckhouse release matter, so it is not passed on.
	settings := releaseupdater.Settings{
		Mode:               deckhouse.Mode,
		Windows:            deckhouse.Windows,
		NotificationConfig: deckhouse.NotificationConfig,
		BlockOnAlerts:      deckhouse.BlockOnAlerts,
	}

	if module.Spec.Update == nil {
		return settings
	}

	// An empty mode is AutoPatch, the default of spec.update.mode.
	settings.Mode = v1alpha2.ParseUpdateMode(module.Spec.Update.Mode)
	settings.Windows = toUpdateWindows(module.Spec.Update.Windows)

	if block := module.Spec.Update.BlockOnAlerts; block != nil {
		settings.BlockOnAlerts.Enabled = block.Enabled
		if block.Severity != nil {
			settings.BlockOnAlerts.Severity = int(*block.Severity)
		}
	}

	return settings
}

// releaseChannel returns the channel the module follows: spec.releaseChannel, the Deckhouse one without it.
func (r *reconciler) releaseChannel(module *v1beta1.Module) string {
	if module.Spec.ReleaseChannel != "" {
		return module.Spec.ReleaseChannel
	}

	if channel := r.deckhouseSettings.GetReleaseChannel(); channel != "" {
		return channel
	}

	return app.DefaultReleaseChannel
}

// toUpdateWindows copies the windows rather than aliasing them, because the result outlives this reconcile in the
// runtime.
func toUpdateWindows(windows []v1beta1.ModuleUpdateWindow) update.Windows {
	if len(windows) == 0 {
		return nil
	}

	out := make(update.Windows, 0, len(windows))
	for _, window := range windows {
		out = append(out, update.Window{
			From: window.From,
			To:   window.To,
			Days: slices.Clone(window.Days),
		})
	}

	return out
}

// updateInputChanged passes an update of the status the automatic update steps on: the installed version,
// UpdateInstalled or Ready, which the status service writes and which bump no generation.
func updateInputChanged() predicate.Funcs {
	return predicate.Funcs{
		UpdateFunc: func(e event.UpdateEvent) bool {
			oldModule, ok := e.ObjectOld.(*v1beta1.Module)
			if !ok {
				return false
			}

			newModule, ok := e.ObjectNew.(*v1beta1.Module)
			if !ok {
				return false
			}

			return installedVersion(oldModule) != installedVersion(newModule) ||
				conditionFlipped(oldModule, newModule, status.ConditionUpdateInstalled) ||
				conditionFlipped(oldModule, newModule, status.ConditionReady)
		},
	}
}

// conditionFlipped reports whether the condition became True or stopped being True.
func conditionFlipped(oldModule, newModule *v1beta1.Module, condType string) bool {
	return apimeta.IsStatusConditionTrue(oldModule.Status.Conditions, condType) !=
		apimeta.IsStatusConditionTrue(newModule.Status.Conditions, condType)
}

// installedVersion returns status.currentVersion of the module, empty before the first install.
func installedVersion(module *v1beta1.Module) string {
	if module.Status.CurrentVersion == nil {
		return ""
	}

	return module.Status.CurrentVersion.Version
}

// planInputChanged passes an update of a package version that changes the update plan; the used flag the controller
// itself writes to the version's status does not pass.
func planInputChanged() predicate.Funcs {
	return predicate.Funcs{
		UpdateFunc: func(e event.UpdateEvent) bool {
			oldMpv, ok := e.ObjectOld.(*v1alpha1.ModulePackageVersion)
			if !ok {
				return false
			}

			newMpv, ok := e.ObjectNew.(*v1alpha1.ModulePackageVersion)
			if !ok {
				return false
			}

			return oldMpv.IsDraft() != newMpv.IsDraft() ||
				oldMpv.IsMissingFromRegistry() != newMpv.IsMissingFromRegistry() ||
				!equality.Semantic.DeepEqual(oldMpv.Status.PackageMetadata, newMpv.Status.PackageMetadata)
		},
	}
}

// channelsChanged passes an update of a package whose release channels moved; the used-by entry the controller
// itself writes does not pass.
func channelsChanged() predicate.Funcs {
	return predicate.Funcs{
		UpdateFunc: func(e event.UpdateEvent) bool {
			oldPkg, ok := e.ObjectOld.(*v1alpha1.ModulePackage)
			if !ok {
				return false
			}

			newPkg, ok := e.ObjectNew.(*v1alpha1.ModulePackage)
			if !ok {
				return false
			}

			return !equality.Semantic.DeepEqual(oldPkg.Status.ReleaseChannels, newPkg.Status.ReleaseChannels)
		},
	}
}

// requestForVersion returns a request for the module of the version's package when it runs from the version's
// repository, whose plan the version may change.
func (r *reconciler) requestForVersion(ctx context.Context, obj client.Object) []reconcile.Request {
	return r.requestForModule(ctx, obj.GetLabels()[v1alpha1.PackageLabelPackage], obj.GetLabels()[v1alpha1.PackageLabelRepository])
}

// requestForPackage returns a request for the module named after the package, whose channel version may have moved.
func (r *reconciler) requestForPackage(ctx context.Context, obj client.Object) []reconcile.Request {
	return r.requestForModule(ctx, obj.GetName(), "")
}

// requestForModule returns a request for the named module when the cluster carries it, and, with a repository set,
// only when the module runs from it.
func (r *reconciler) requestForModule(ctx context.Context, name, repository string) []reconcile.Request {
	if name == "" {
		return nil
	}

	module := new(v1beta1.Module)
	if err := r.client.Get(ctx, client.ObjectKey{Name: name}, module); err != nil {
		if !apierrors.IsNotFound(err) {
			r.logger.Warn("failed to get the module to recompute its update plan", log.Err(err))
		}

		return nil
	}

	if repository != "" && module.Spec.PackageRepositoryName != repository {
		return nil
	}

	return []reconcile.Request{{NamespacedName: client.ObjectKey{Name: name}}}
}

// requeueOnSettingsChange requeues every module whenever the deckhouse update settings or release channel change, so
// a module without its own ones follows them. The subscription is taken before the controller starts, so a change
// that lands in between is still pending on its channel.
func (r *reconciler) requeueOnSettingsChange(changed <-chan struct{}) source.Func {
	return func(ctx context.Context, queue workqueue.TypedRateLimitingInterface[reconcile.Request]) error {
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-changed:
					for _, request := range r.moduleRequests(ctx) {
						queue.Add(request)
					}
				}
			}
		}()

		return nil
	}
}

// moduleRequests returns a request for every module.
func (r *reconciler) moduleRequests(ctx context.Context) []reconcile.Request {
	modules := new(v1beta1.ModuleList)
	if err := r.client.List(ctx, modules); err != nil {
		r.logger.Warn("failed to list modules to merge the update settings again", log.Err(err))

		return nil
	}

	requests := make([]reconcile.Request, 0, len(modules.Items))
	for _, module := range modules.Items {
		requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKey{Name: module.Name}})
	}

	return requests
}
