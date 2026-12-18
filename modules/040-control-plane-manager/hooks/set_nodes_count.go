/*
Copyright 2025 Flant JSC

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

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/sdk"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/metadata"

	"github.com/deckhouse/deckhouse/go_lib/dependency"
)

var _ = sdk.RegisterFunc(&go_hook.HookConfig{
	Queue:        moduleQueue,
	OnBeforeHelm: &go_hook.OrderedConfig{Order: 10},
}, dependency.WithExternalDependencies(handleSetNodesCount))

func handleSetNodesCount(ctx context.Context, input *go_hook.HookInput, dc dependency.Container) error {
	config, err := dc.GetClientConfig()
	if err != nil {
		return err
	}
	client, err := metadata.NewForConfig(config)
	if err != nil {
		return err
	}

	count, err := countNodes(ctx, client.Resource(corev1.SchemeGroupVersion.WithResource("nodes")))
	if err != nil {
		return err
	}
	input.Values.Set("controlPlaneManager.internal.nodesCount", count)
	return nil
}

func countNodes(ctx context.Context, nodes metadata.ResourceInterface) (int, error) {
	// An unfiltered list normally reports the remaining count on the first page.
	opts := metav1.ListOptions{Limit: 1}
	count := 0
	for {
		page, err := nodes.List(ctx, opts)
		if err != nil {
			return 0, err
		}
		count += len(page.Items)
		if page.RemainingItemCount != nil {
			return count + int(*page.RemainingItemCount), nil
		}
		if page.Continue == "" {
			return count, nil
		}
		// If the server omits the count, page through the same snapshot in batches.
		opts = metav1.ListOptions{Limit: 500, Continue: page.Continue}
	}
}
