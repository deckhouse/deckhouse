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

package scheduling

import (
	"context"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/pkg/module_manager/go_hook/metrics"
	"github.com/flant/addon-operator/sdk"

	sdkpkg "github.com/deckhouse/module-sdk/pkg"
)

const (
	instancePrefixMetricGroup = "d8_node_manager_instance_prefix"
	instancePrefixMetricName  = "d8_node_manager_instance_prefix_mismatch"
)

// nodeManager.instancePrefix is deprecated and ignored: node-controller names MachineDeployments
// after the cluster prefix, and the cluster-autoscaler hook takes the names from NodeGroup status.
// The metric finds the clusters that still set it: 1 when the parameter differs from the cluster
// prefix, 0 when it is equal, no series when it is not set.
//
// The hook reads only config and global values, so it needs no bindings: every change of either
// re-runs the module and with it this hook.
var _ = sdk.RegisterFunc(&go_hook.HookConfig{
	Queue:        "/modules/node-manager",
	OnBeforeHelm: &go_hook.OrderedConfig{Order: 10},
}, handleInstancePrefixMetric)

func handleInstancePrefixMetric(_ context.Context, input *go_hook.HookInput) error {
	input.MetricsCollector.Expire(instancePrefixMetricGroup)

	instancePrefix, ok := input.Values.GetOk("nodeManager.instancePrefix")
	if !ok {
		return nil
	}

	clusterPrefix := resolveClusterPrefix(input.Values)

	mismatch := 0.0
	if instancePrefix.String() != clusterPrefix {
		mismatch = 1.0
	}

	input.MetricsCollector.Set(
		instancePrefixMetricName,
		mismatch,
		map[string]string{
			"instance_prefix": instancePrefix.String(),
			"cluster_prefix":  clusterPrefix,
		},
		metrics.WithGroup(instancePrefixMetricGroup),
	)

	return nil
}

// resolveClusterPrefix mirrors internal/clusterprefix of node-controller: the global ModuleConfig
// prefix (global.prefix) when it is not empty, otherwise ClusterConfiguration.cloud.prefix from
// the d8-cluster-configuration Secret (global.clusterConfiguration.cloud.prefix). A static cluster
// has neither, and node-controller then uses an empty prefix.
func resolveClusterPrefix(values sdkpkg.PatchableValuesCollector) string {
	if prefix := values.Get("global.prefix").String(); prefix != "" {
		return prefix
	}

	return values.Get("global.clusterConfiguration.cloud.prefix").String()
}
