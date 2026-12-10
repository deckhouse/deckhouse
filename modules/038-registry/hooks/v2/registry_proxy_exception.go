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
	"fmt"
	"slices"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/sdk"
	v1core "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	v1meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/deckhouse/go_lib/dependency"
	"github.com/deckhouse/deckhouse/go_lib/registry/models/bashible"
	"github.com/deckhouse/deckhouse/modules/038-registry/hooks/helpers"
)

const (
	proxyExceptionValue       = "registry.internal.registryProxyException"
	proxyNodesSnapName        = "registry-proxy-nodes"
	proxyEngineGroupsSnapName = "registry-proxy-engine-groups"
	proxyMirrorPodsSnapName   = "registry-proxy-mirror-pods"
	proxyName                 = "registry-proxy"
	registryVersionAnnotation = "registry.deckhouse.io/version"

	// bashible-apiserver uses this version when falling back to deckhouse-registry.
	fallbackRegistryVersion = "unknown"
)

type proxyConfig struct {
	Endpoints  bool   `json:"endpoints"`
	Version    string `json:"version"`
	Unreadable bool   `json:"unreadable"`
}

// The installer, legacy registry and v2 all write this Secret. Keep only the
// fields used here. The rest of the document includes registry credentials.
func filterProxyConfig(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	var secret v1core.Secret
	if err := sdk.FromUnstructured(obj, &secret); err != nil {
		return proxyConfig{Unreadable: true}, nil
	}
	var config struct {
		ProxyEndpoints []string `json:"proxyEndpoints"`
		Version        string   `json:"version"`
	}
	if err := yaml.Unmarshal(secret.Data["config"], &config); err != nil {
		return proxyConfig{Unreadable: true}, nil
	}
	return proxyConfig{
		Endpoints:  len(config.ProxyEndpoints) > 0,
		Version:    config.Version,
		Unreadable: config.Version == "",
	}, nil
}

type proxyNode struct {
	Group   string `json:"group"`
	Version string `json:"version"`
}

func filterProxyNode(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	return proxyNode{
		Group:   obj.GetLabels()["node.deckhouse.io/group"],
		Version: obj.GetAnnotations()[registryVersionAnnotation],
	}, nil
}

func filterProxyEngineGroup(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	systemType, err := filterNodeGroupSystemType(obj)
	if err != nil {
		return nil, err
	}
	if isDeckhouseEngine(systemType.(string)) {
		return obj.GetName(), nil
	}
	return nil, nil
}

func filterProxyMirrorPod(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	if obj.GetAnnotations()[v1core.MirrorPodAnnotationKey] == "" {
		return nil, nil
	}
	node, _, err := unstructured.NestedString(obj.Object, "spec", "nodeName")
	if err != nil {
		return nil, err
	}
	owner := v1meta.GetControllerOfNoCopy(obj)
	if node != "" && obj.GetName() == proxyName+"-"+node && owner != nil &&
		owner.APIVersion == "v1" && owner.Kind == "Node" && owner.Name == node && owner.UID != "" {
		return obj.GetName(), nil
	}
	return nil, nil
}

func registryProxyExceptionNeeded(ctx context.Context, input *go_hook.HookInput, dc dependency.Container, desired *bashible.Config) (bool, error) {
	// An old manifest can still run after its Secret was replaced, including
	// on the first install of the exception, before the manifest has its SPE label.
	if len(input.Snapshots.Get(proxyMirrorPodsSnapName)) > 0 || (desired != nil && len(desired.ProxyEndpoints) > 0) {
		return true, nil
	}

	// Step 052 uses the configuration from the current Secret, including
	// installer and kept legacy documents. The module may replace or withdraw
	// that Secret in the same Helm cycle.
	active := proxyConfig{Version: fallbackRegistryVersion}
	if len(input.Snapshots.Get(bashibleConfigSnapName)) > 0 {
		var err error
		active, err = helpers.SnapshotToSingle[proxyConfig](input, bashibleConfigSnapName)
		if err != nil {
			return false, err
		}
	}
	if active.Endpoints {
		return true, nil
	}

	nodes, err := helpers.SnapshotToList[proxyNode](input, proxyNodesSnapName)
	if err != nil {
		return false, err
	}
	engineGroups, err := helpers.SnapshotToList[string](input, proxyEngineGroupsSnapName)
	if err != nil {
		return false, err
	}
	pending := slices.ContainsFunc(nodes, func(node proxyNode) bool {
		// 098 reports the version after 052 removes the manifest. Engine
		// groups never run bashible and do not publish this annotation.
		return node.Group != "" && !slices.Contains(engineGroups, node.Group) && node.Version != active.Version
	})
	if !active.Unreadable && !pending {
		return false, nil
	}

	// Helm may not have applied the first render yet. Keep observed bootstrap
	// demand until step 052 has converged even during that window.
	if input.Values.Get(proxyExceptionValue).Bool() {
		return true, nil
	}

	// The existing Helm resource remembers the transition across restarts.
	// An unrelated node that has yet to converge must not grant an exception
	// on a cluster that has never used the proxy. The API kind is optional.
	client, err := dc.GetK8sClient()
	if err != nil {
		return false, fmt.Errorf("getting the Kubernetes client for the registry proxy exception: %w", err)
	}
	resource := schema.GroupVersionResource{Group: "deckhouse.io", Version: "v1alpha1", Resource: "securitypolicyexceptions"}
	_, err = client.Dynamic().Resource(resource).Namespace("kube-system").Get(ctx, proxyName, v1meta.GetOptions{})
	switch {
	case apierrors.IsNotFound(err), apimeta.IsNoMatchError(err):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("reading the registry proxy exception: %w", err)
	default:
		return true, nil
	}
}
