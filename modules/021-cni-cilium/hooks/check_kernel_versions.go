/*
Copyright 2024 Flant JSC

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
	"log/slog"
	"regexp"
	"strings"

	"github.com/Masterminds/semver/v3"
	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/pkg/module_manager/go_hook/metrics"
	"github.com/flant/addon-operator/sdk"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	sdkobjectpatch "github.com/deckhouse/module-sdk/pkg/object-patch"

	"github.com/deckhouse/deckhouse/go_lib/dependency/requirements"
	"github.com/deckhouse/deckhouse/go_lib/set"
	"github.com/deckhouse/deckhouse/pkg/log"
)

const (
	nodeKernelCheckMetricsGroup          = "node_kernel_check"
	nodeKernelCheckMetricName            = "d8_node_kernel_does_not_satisfy_requirements"
	minKernelVersionForExtraLBAlgorithms = "5.15"
	minimalKernelVersionKey              = "currentMinimalLinuxKernelVersion"
	KernelVersionsRequirementKey         = "cniCilium:kernelVersions"
)

// KernelVersionsState contains the lowest known Linux kernel and whether
// every relevant node reported a usable version in this snapshot.
type KernelVersionsState struct {
	Minimum  string `json:"minimum"`
	Complete bool   `json:"complete"`
}

var kernelVersionPrefix = regexp.MustCompile(`^[0-9]+(\.[0-9]+){0,2}`)

// ParseKernelVersion reads the numeric prefix used by check-kernel-version.
// Distribution suffixes such as "+" and "-90-generic" do not affect ordering.
func ParseKernelVersion(release string) (*semver.Version, error) {
	return semver.NewVersion(kernelVersionPrefix.FindString(release))
}

var _ = sdk.RegisterFunc(&go_hook.HookConfig{
	Kubernetes: []go_hook.KubernetesConfig{
		{
			Name:       "nodes",
			ApiVersion: "v1",
			Kind:       "Node",
			FilterFunc: filterNodes,
		},
	},
}, handleNodes)

type nodeKernelVersion struct {
	Name          string
	KernelVersion string
}

func filterNodes(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	var node corev1.Node
	if err := sdk.FromUnstructured(obj, &node); err != nil {
		return nil, err
	}
	// Both DaemonSets can run on Linux nodes without a NodeGroup. Keep
	// unclassified nodes until kubelet publishes their OS and kernel.
	os := node.Status.NodeInfo.OperatingSystem
	if os == "" {
		os = node.Labels[corev1.LabelOSStable]
	}
	if os != "" && os != "linux" {
		return nil, nil
	}
	return nodeKernelVersion{
		Name:          node.Name,
		KernelVersion: node.Status.NodeInfo.KernelVersion,
	}, nil
}

func handleNodes(_ context.Context, input *go_hook.HookInput) error {
	currentConstraint := input.Values.Get("cniCilium.internal.minimalRequiredKernelVersionConstraint").String()
	if input.Values.Get("cniCilium.extraLoadBalancerAlgorithmsEnabled").Bool() {
		currentVersionStr := strings.TrimSpace(strings.TrimPrefix(currentConstraint, ">="))
		currentVersion, err := semver.NewVersion(currentVersionStr)
		if err != nil {
			return fmt.Errorf("failed to parse current version from constraint %q: %v", currentConstraint, err)
		}
		extraLBMinVersion, err := semver.NewVersion(minKernelVersionForExtraLBAlgorithms)
		if err != nil {
			return fmt.Errorf("invalid minKernelVersionForExtraLBAlgorithms %q: %v", minKernelVersionForExtraLBAlgorithms, err)
		}
		if extraLBMinVersion.GreaterThan(currentVersion) {
			currentConstraint = fmt.Sprintf(">= %s", extraLBMinVersion.String())
		}
	}

	enabledModules := set.NewFromValues(input.Values, "global.enabledModules")
	var constraint *semver.Constraints
	if enabledModules.Has("cni-cilium") {
		var err error
		constraint, err = semver.NewConstraint(currentConstraint)
		if err != nil {
			return fmt.Errorf("invalid kernel version constraint %q: %w", currentConstraint, err)
		}
		input.Values.Set("cniCilium.internal.minimalRequiredKernelVersionConstraint", currentConstraint)
	}

	input.MetricsCollector.Expire(nodeKernelCheckMetricsGroup)
	state := KernelVersionsState{Complete: true}
	var minimum *semver.Version
	for node, err := range sdkobjectpatch.SnapshotIter[nodeKernelVersion](input.Snapshots.Get("nodes")) {
		if err != nil {
			state.Complete = false
			input.Logger.Error("failed to read node snapshot", log.Err(err))
			continue
		}

		version, err := ParseKernelVersion(node.KernelVersion)
		if err != nil {
			state.Complete = false
			input.Logger.Error("failed to parse kernel version", slog.String("node", node.Name), slog.String("version", node.KernelVersion), log.Err(err))
			continue
		}
		if minimum == nil || version.LessThan(minimum) {
			minimum = version
			state.Minimum = node.KernelVersion
		}
		if constraint == nil || constraint.Check(version) {
			continue
		}

		input.MetricsCollector.Set(
			nodeKernelCheckMetricName,
			1,
			map[string]string{
				"node":            node.Name,
				"kernel_version":  node.KernelVersion,
				"affected_module": "cni-cilium",
				"constraint":      currentConstraint,
			},
			metrics.WithGroup(nodeKernelCheckMetricsGroup),
		)
		input.Logger.Error("kernel on node does not satisfy kernel constraint for modules",
			slog.String("kernel_version", node.KernelVersion),
			slog.String("node", node.Name),
			slog.String("constraint", currentConstraint),
			slog.String("modules", "cni-cilium"),
		)
	}
	if minimum == nil {
		state.Complete = false
	}

	// A release check must read both fields from the same hook execution.
	requirements.SaveValue(KernelVersionsRequirementKey, state)
	// Preserve the existing diagnostics key only for a verified cluster minimum.
	if state.Complete {
		requirements.SaveValue(minimalKernelVersionKey, state.Minimum)
	} else {
		requirements.RemoveValue(minimalKernelVersionKey)
	}
	return nil
}
