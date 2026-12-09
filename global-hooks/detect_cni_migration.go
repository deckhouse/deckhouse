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
	"fmt"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/sdk"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

var _ = sdk.RegisterFunc(&go_hook.HookConfig{
	Queue: "/modules/deckhouse/detect-cni-migration",
	Kubernetes: []go_hook.KubernetesConfig{
		{
			Name:       "cni_migrations",
			ApiVersion: "network.deckhouse.io/v1alpha1",
			Kind:       "CNIMigration",
			FilterFunc: applyCNIMigrationFilter,
		},
	},
}, detectCNIMigration)

type CNIMigrationInfo struct {
	Name                    string
	Created                 int64
	IsSucceeded             bool
	IsDeleting              bool
	LegacyAdmissionDisabled bool
	VPADisabled             bool
	WebhookPodsReady        bool
}

func applyCNIMigrationFilter(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	conditions, _, _ := unstructured.NestedSlice(obj.Object, "status", "conditions")
	status := make(map[string]string, len(conditions))
	for _, condition := range conditions {
		if c, ok := condition.(map[string]any); ok {
			name, _ := c["type"].(string)
			value, _ := c["status"].(string)
			status[name] = value
		}
	}

	phase, _, _ := unstructured.NestedString(obj.Object, "status", "phase")
	webhookPodsReady, hasWebhookCondition := status["WebhookPodsReady"]
	return CNIMigrationInfo{
		Name:                    obj.GetName(),
		Created:                 obj.GetCreationTimestamp().UnixNano(),
		IsSucceeded:             status["Succeeded"] == "True",
		IsDeleting:              !obj.GetDeletionTimestamp().IsZero(),
		LegacyAdmissionDisabled: phase != "" && status["VPADisabled"] == "",
		VPADisabled:             status["VPADisabled"] == "True",
		// Older managers reported webhook readiness as part of PodsRestarted.
		WebhookPodsReady: webhookPodsReady == "True" || (!hasWebhookCondition && status["PodsRestarted"] == "True"),
	}, nil
}

func detectCNIMigration(_ context.Context, input *go_hook.HookInput) error {
	snapshots := input.Snapshots.Get("cni_migrations")

	if len(snapshots) == 0 {
		input.Logger.Info("No CNIMigration resources found. Clearing values.")
		input.Values.Remove("global.internal.cniMigrationEnabled")
		input.Values.Remove("global.internal.cniMigrationName")
		input.Values.Remove("global.internal.cniMigrationWebhooksDisable")
		return nil
	}

	// Find the oldest migration (Active)
	var activeMigration CNIMigrationInfo
	found := false

	for _, s := range snapshots {
		var info CNIMigrationInfo
		if err := s.UnmarshalTo(&info); err != nil {
			input.Logger.Error(fmt.Sprintf("Failed to unmarshal CNIMigrationInfo: %v", err))
			continue
		}

		isOlder := info.Created < activeMigration.Created
		isSameTimeButSmallerName := info.Created == activeMigration.Created && info.Name < activeMigration.Name

		// Choose the oldest migration. If creation time is equal, choose by name to be deterministic.
		if !found || isOlder || isSameTimeButSmallerName {
			activeMigration = info
			found = true
		}
	}

	if !found {
		return nil
	}

	input.Logger.Info(fmt.Sprintf(
		"Active CNI migration detected: %s (Succeeded: %v)",
		activeMigration.Name,
		activeMigration.IsSucceeded,
	))

	input.Values.Set("global.internal.cniMigrationName", activeMigration.Name)
	input.Values.Set("global.internal.cniMigrationEnabled", true)

	if !activeMigration.IsSucceeded && !activeMigration.IsDeleting && !activeMigration.WebhookPodsReady &&
		(activeMigration.VPADisabled || activeMigration.LegacyAdmissionDisabled) {
		input.Values.Set("global.internal.cniMigrationWebhooksDisable", true)
	} else {
		input.Values.Remove("global.internal.cniMigrationWebhooksDisable")
	}

	return nil
}
