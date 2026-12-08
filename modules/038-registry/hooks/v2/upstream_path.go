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
	"fmt"
	"strings"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/sdk"
	v1core "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	deckhouse_registry "github.com/deckhouse/deckhouse/go_lib/registry/models/deckhouseregistry"
	"github.com/deckhouse/deckhouse/modules/038-registry/hooks/helpers"
)

// The one field of the ModuleConfig this module writes: an empty primary.upstream.path never works, so
// there is no intent in it to override. Written once; the record is a secret rather than the annotation,
// which GitOps drops when it puts the ModuleConfig back.
const (
	// UpstreamPathFilledAnnotation is set on the registry ModuleConfig when this module has filled in
	// primary.upstream.path, to the source it took the path from.
	UpstreamPathFilledAnnotation = "registry.deckhouse.io/upstream-path-filled-from"

	// UpstreamPathFilledSecretName records that this module has filled in the path. Removed with the
	// v1 leftovers once the handover is recorded, see legacyLeftovers.
	UpstreamPathFilledSecretName = "registry-v2-upstream-path-filled"
	pathFilledSnapName           = "upstream-path-filled"

	deckhouseModuleConfigSnapName = "deckhouse-module-config"
	legacyRegistrySecretSnapName  = "legacy-registry-secret"

	// inClusterAddressPrefix is how the v1 implementation's `Direct` mode names the registry in the
	// deckhouse-registry secret. That address is not an upstream and has no path to offer.
	inClusterAddressPrefix = "registry.d8-system.svc"
)

// legacyImagesRepo is the repository the deckhouse ModuleConfig names for the v1 implementation:
// `registry.direct.imagesRepo` or `registry.unmanaged.imagesRepo`, whichever its mode reads. Nothing
// else of that section, which also holds the license.
type legacyImagesRepo struct {
	Mode       string `json:"mode,omitempty"`
	ImagesRepo string `json:"imagesRepo,omitempty"`
}

// filterDeckhouseImagesRepo reads the repository of the `Direct` and `Unmanaged` modes only: the gate
// takes over from no other.
func filterDeckhouseImagesRepo(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	mode, _, err := unstructured.NestedString(obj.Object, "spec", "settings", "registry", "mode")
	if err != nil {
		return nil, fmt.Errorf("reading registry.mode of the deckhouse ModuleConfig: %w", err)
	}
	if mode == "" {
		mode = "Unmanaged"
	}
	if mode != modeDirect && mode != "Unmanaged" {
		return legacyImagesRepo{Mode: mode}, nil
	}

	section := strings.ToLower(mode)
	repo, _, err := unstructured.NestedString(obj.Object, "spec", "settings", "registry", section, "imagesRepo")
	if err != nil {
		return nil, fmt.Errorf("reading registry.%s.imagesRepo of the deckhouse ModuleConfig: %w", section, err)
	}
	return legacyImagesRepo{Mode: mode, ImagesRepo: repo}, nil
}

// registryAddress is where the deckhouse-registry secret says the cluster pulls from, without the
// credentials the same secret holds.
type registryAddress struct {
	Address string `json:"address,omitempty"`
	Path    string `json:"path,omitempty"`
}

func filterRegistryAddress(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	var secret v1core.Secret
	if err := sdk.FromUnstructured(obj, &secret); err != nil {
		return nil, fmt.Errorf("converting the secret: %w", err)
	}

	var config deckhouse_registry.Config
	config.FromSecretData(secret.Data)
	return registryAddress{Address: config.Address, Path: config.Path}, nil
}

// pathSource is a place the path the cluster pulls from can be read from.
type pathSource struct {
	Host string
	Path string

	// From names the source, for the annotation and the log.
	From string
}

// pathFill is what deciding on the fill needs, read from the snapshots.
type pathFill struct {
	Config  moduleConfigFacts
	Sources []pathSource
}

func readPathFill(input *go_hook.HookInput) pathFill {
	var result pathFill

	if facts, err := helpers.SnapshotToSingle[moduleConfigFacts](input, moduleConfigSnapName); err == nil {
		result.Config = facts
	}
	if _, err := helpers.SnapshotToSingle[string](input, pathFilledSnapName); err == nil {
		result.Config.PathFilled = true
	}

	// The deckhouse ModuleConfig first: in `Direct` it is the only source, since the secret names the
	// in-cluster address there.
	if repo, err := helpers.SnapshotToSingle[legacyImagesRepo](input, deckhouseModuleConfigSnapName); err == nil {
		if host, path, ok := splitImagesRepo(repo.ImagesRepo); ok {
			result.Sources = append(result.Sources, pathSource{
				Host: host,
				Path: path,
				From: fmt.Sprintf("deckhouse ModuleConfig registry.%s.imagesRepo", strings.ToLower(repo.Mode)),
			})
		}
	}

	if address, err := helpers.SnapshotToSingle[registryAddress](input, legacyRegistrySecretSnapName); err == nil {
		path := strings.Trim(address.Path, "/")
		if address.Address != "" && path != "" && !strings.HasPrefix(address.Address, inClusterAddressPrefix) {
			result.Sources = append(result.Sources, pathSource{
				Host: address.Address,
				Path: path,
				From: "d8-system/deckhouse-registry secret",
			})
		}
	}

	return result
}

// splitImagesRepo splits `host[:port]/path` into its host and its path.
func splitImagesRepo(repo string) (string, string, bool) {
	host, path, found := strings.Cut(strings.TrimSpace(repo), "/")
	path = strings.Trim(path, "/")
	if !found || host == "" || path == "" {
		return "", "", false
	}
	return host, path, true
}

// pathToFill answers whether this module fills in primary.upstream.path, and with what.
//
// Only during a handover from the v1 implementation that the v1 state admits, only when the path is
// empty and has never been filled in before, and only from a source on the same host: a different
// host is a different registry, whose layout nothing here knows.
func pathToFill(g gate, fill pathFill) (pathSource, bool) {
	config := fill.Config
	if g.AlreadySwitched || !g.hasV1Trace() {
		return pathSource{}, false
	}
	// A `Proxy`, `Local`, moving or unreadable v1 state is refused whatever the configuration, and the
	// alert asks the operator not to touch the ModuleConfig then; neither does the module.
	if admitted, _ := g.decideHandover(); !admitted {
		return pathSource{}, false
	}
	if !config.Managed || config.UpstreamHost == "" || config.HasPath || config.PathFilled {
		return pathSource{}, false
	}

	for _, source := range fill.Sources {
		if strings.EqualFold(source.Host, config.UpstreamHost) {
			return source, true
		}
	}
	return pathSource{}, false
}

// fillUpstreamPath writes the path into the registry ModuleConfig, see pathToFill. The change reaches
// the values, and the next pass of the gate checks the upstream at that path as it would any other:
// the source is not taken on trust.
func fillUpstreamPath(input *go_hook.HookInput, g gate, fill pathFill) {
	source, ok := pathToFill(g, fill)
	if !ok {
		return
	}

	path := "/" + source.Path
	input.Logger.Info("primary.upstream.path is empty in the registry ModuleConfig; filling it in once "+
		"with the path the cluster pulls from on the same host",
		"path", path, "from", source.From)

	input.PatchCollector.CreateOrUpdate(&v1core.Secret{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
		ObjectMeta: metav1.ObjectMeta{
			Name:        UpstreamPathFilledSecretName,
			Namespace:   "d8-system",
			Labels:      map[string]string{"heritage": "deckhouse", "module": "registry"},
			Annotations: map[string]string{UpstreamPathFilledAnnotation: source.From},
		},
		Type: v1core.SecretTypeOpaque,
	})
	input.PatchCollector.PatchWithMerge(map[string]any{
		"metadata": map[string]any{
			"annotations": map[string]any{UpstreamPathFilledAnnotation: source.From},
		},
		"spec": map[string]any{
			"settings": map[string]any{
				"primary": map[string]any{
					"upstream": map[string]any{"path": path},
				},
			},
		},
	}, "deckhouse.io/v1alpha1", "ModuleConfig", "", moduleConfigName)
}
