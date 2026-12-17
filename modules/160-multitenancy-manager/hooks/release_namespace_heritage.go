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

package hooks

import (
	"context"
	"log/slog"
	"time"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/sdk"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	typedv1 "k8s.io/client-go/kubernetes/typed/core/v1"

	"github.com/deckhouse/deckhouse/go_lib/dependency"
	"github.com/deckhouse/deckhouse/modules/160-multitenancy-manager/hooks/internal/namespacecleanup"
)

// While the release is installed, its admission webhook protects heritage and the
// project controllers put it back. On enable they reconcile the projects again.
var _ = sdk.RegisterFunc(&go_hook.HookConfig{
	OnAfterDeleteHelm: &go_hook.OrderedConfig{Order: 1},
	Queue:             "/modules/160-multitenancy-manager",
}, dependency.WithExternalDependencies(releaseNamespaceHeritage))

var newCleanupClient = func(dc dependency.Container) (typedv1.CoreV1Interface, error) {
	config, err := dc.GetClientConfig()
	if err != nil {
		return nil, err
	}
	// Limit the rate independently of other hooks, including on large clusters.
	config.QPS, config.Burst = 50, 100
	return typedv1.NewForConfig(config)
}

func releaseNamespaceHeritage(ctx context.Context, input *go_hook.HookInput, dc dependency.Container) error {
	// ModuleDelete runs synchronously in the main queue. Returning a cleanup
	// error here would block every subsequent module until the error clears.
	client, err := newCleanupClient(dc)
	if err != nil {
		input.Logger.Warn("Cannot create namespace cleanup client", slog.Any("error", err))
		return nil
	}

	result, err := namespacecleanup.Run(ctx, client, func(name string, err error) {
		input.Logger.Warn("Cannot remove namespace heritage label", slog.String("namespace", name), slog.Any("error", err))
	})
	processed, failed := slog.Int("processed", result.Processed), slog.Int("failed", result.Failed)
	if err == nil && result.Failed == 0 {
		input.Logger.Info("Namespace heritage cleanup finished", processed, failed)
		return nil
	}

	input.Logger.Warn("Namespace heritage cleanup incomplete", processed, failed, slog.Any("error", err))
	if eventErr := warnIncompleteCleanup(ctx, client); eventErr != nil {
		input.Logger.Warn("Cannot record namespace cleanup warning", slog.Any("error", eventErr))
	}
	return nil
}

// Report once per run. The failed count excludes namespaces on unvisited pages.
func warnIncompleteCleanup(ctx context.Context, client typedv1.CoreV1Interface) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	now := metav1.Now()
	_, err := client.Events(metav1.NamespaceDefault).Create(ctx, &corev1.Event{
		ObjectMeta: metav1.ObjectMeta{GenerateName: "multitenancy-manager-", Namespace: metav1.NamespaceDefault},
		InvolvedObject: corev1.ObjectReference{
			APIVersion: "deckhouse.io/v1alpha1", Kind: "Module", Name: "multitenancy-manager",
		},
		Source:         corev1.EventSource{Component: "deckhouse"},
		Type:           corev1.EventTypeWarning,
		Reason:         "NamespaceCleanupIncomplete",
		Message:        "Namespace cleanup was incomplete. To find remaining labels, run d8 k get ns -l heritage=multitenancy-manager",
		FirstTimestamp: now,
		LastTimestamp:  now,
		Count:          1,
	}, metav1.CreateOptions{})
	return err
}
