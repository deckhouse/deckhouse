/*
Copyright 2021 Flant JSC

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

package core

import (
	"context"
	"encoding/json"
	"fmt"

	cljson "github.com/clarketm/json"
	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/sdk"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	sdkobjectpatch "github.com/deckhouse/module-sdk/pkg/object-patch"

	ngv1 "github.com/deckhouse/deckhouse/modules/040-node-manager/hooks/internal/v1"
)

type NodeGroupCrdInfo struct {
	Name   string
	Spec   ngv1.NodeGroupSpec
	Engine ngv1.NodeGroupEngine
	UseMCM bool
}

const useMCMAnnotation = "node.deckhouse.io/use-mcm"

// applyNodeGroupCrdFilter returns name, spec, status.engine and use-mcm annotation from the NodeGroup.
func applyNodeGroupCrdFilter(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	var nodeGroup ngv1.NodeGroup
	err := sdk.FromUnstructured(obj, &nodeGroup)
	if err != nil {
		return nil, err
	}

	return NodeGroupCrdInfo{
		Name:   nodeGroup.GetName(),
		Spec:   nodeGroup.Spec,
		Engine: nodeGroup.Status.Engine,
		UseMCM: nodeGroup.GetAnnotations()[useMCMAnnotation] != "",
	}, nil
}

var getCRDsHookConfig = &go_hook.HookConfig{
	Queue:        "/modules/node-manager",
	OnBeforeHelm: &go_hook.OrderedConfig{Order: 10},
	Kubernetes: []go_hook.KubernetesConfig{
		{
			Name:       "ngs",
			ApiVersion: "deckhouse.io/v1",
			Kind:       "NodeGroup",
			FilterFunc: applyNodeGroupCrdFilter,
		},
	},
	Schedule: []go_hook.ScheduleConfig{
		{
			Name:    "sync",
			Crontab: "*/10 * * * *",
		},
	},
}

var _ = sdk.RegisterFunc(getCRDsHookConfig, getCRDsHandler)

// getCRDsHandler builds the nodeManager.internal.nodeGroups blob with name, nodeType, engine and GPU settings.
func getCRDsHandler(_ context.Context, input *go_hook.HookInput) error {
	finalNodeGroups := make([]interface{}, 0)

	for nodeGroup, err := range sdkobjectpatch.SnapshotIter[NodeGroupCrdInfo](input.Snapshots.Get("ngs")) {
		if err != nil {
			return fmt.Errorf("failed to iterate over 'ngs' snapshots: %w", err)
		}

		ngForValues := nodeGroupForValues(nodeGroup.Spec.DeepCopy())
		ngForValues["name"] = nodeGroup.Name
		ngForValues["engine"] = string(calculateNodeGroupEngine(input, nodeGroup))

		ngBytes, _ := cljson.Marshal(ngForValues)
		finalNodeGroups = append(finalNodeGroups, json.RawMessage(ngBytes))
	}

	if !input.Values.Exists("nodeManager.internal") {
		input.Values.Set("nodeManager.internal", map[string]interface{}{})
	}

	input.Values.Set("nodeManager.internal.nodeGroups", finalNodeGroups)
	return nil
}

func nodeGroupForValues(nodeGroupSpec *ngv1.NodeGroupSpec) map[string]interface{} {
	res := make(map[string]interface{})

	res["nodeType"] = nodeGroupSpec.NodeType
	if !nodeGroupSpec.GPU.IsEmpty() {
		res["gpu"] = nodeGroupSpec.GPU
	}
	return res
}

func calculateNodeGroupEngine(input *go_hook.HookInput, nodeGroup NodeGroupCrdInfo) ngv1.NodeGroupEngine {
	if nodeGroup.Engine != "" {
		return nodeGroup.Engine
	}

	defaultEngine := defaultCloudEphemeralNodeGroupEngineForNewNodeGroups(input, nodeGroup.UseMCM)

	switch nodeGroup.Spec.NodeType {
	case ngv1.NodeTypeCloudEphemeral:
		return defaultEngine
	case ngv1.NodeTypeStatic:
		if nodeGroup.Spec.StaticInstances != nil {
			return ngv1.NodeGroupEngineCAPI
		}
		return ngv1.NodeGroupEngineNone
	default:
		return ngv1.NodeGroupEngineNone
	}
}

func defaultCloudEphemeralNodeGroupEngineForNewNodeGroups(input *go_hook.HookInput, useMCM bool) ngv1.NodeGroupEngine {
	hasMCM := input.Values.Get("nodeManager.internal.mcmEnabled").Bool() ||
		valueExistsAndNotEmpty(input, "nodeManager.internal.cloudProvider.machineClassKind")
	hasCAPI := input.Values.Get("nodeManager.internal.capiEnabled").Bool() ||
		valueExistsAndNotEmpty(input, "nodeManager.internal.cloudProvider.capiClusterKind")

	switch {
	case hasMCM && hasCAPI:
		if useMCM {
			return ngv1.NodeGroupEngineMCM
		}
		return ngv1.NodeGroupEngineCAPI
	case hasMCM:
		return ngv1.NodeGroupEngineMCM
	case hasCAPI:
		return ngv1.NodeGroupEngineCAPI
	default:
		return ngv1.NodeGroupEngineNone
	}
}
