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

package namespace

import (
	"context"
	"encoding/json"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"controller/apis/deckhouse.io/v1alpha3"
)

// LabelOrphaned puts the projects.deckhouse.io/orphaned label with the state on the namespace of the UID,
// or takes it off when state is nil, with a merge patch that checks UID and resourceVersion: a namespace created again
// under the name since is not touched, and a namespace that is gone is not an error.
func LabelOrphaned(ctx context.Context, c client.Client, ns *corev1.Namespace, state *string) error {
	var value any
	if state != nil {
		value = *state
	}
	patch, err := json.Marshal(map[string]any{"metadata": map[string]any{
		"uid": ns.UID, "resourceVersion": ns.ResourceVersion,
		"labels": map[string]any{v1alpha3.NamespaceLabelOrphaned: value},
	}})
	if err != nil {
		return fmt.Errorf("encode the patch of the '%s' namespace: %w", ns.Name, err)
	}
	target := new(corev1.Namespace)
	target.Name = ns.Name
	if err := c.Patch(ctx, target, client.RawPatch(types.MergePatchType, patch)); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("label the '%s' namespace as orphaned: %w", ns.Name, err)
	}
	return nil
}
