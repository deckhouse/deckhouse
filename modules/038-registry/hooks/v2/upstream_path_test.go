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
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/flant/shell-operator/pkg/kube/object_patch"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	sdkpkg "github.com/deckhouse/module-sdk/pkg"
)

// mergePatches records the merge patches a hook issues, which the real collector keeps unexported.
type mergePatches struct {
	*object_patch.PatchCollector
	calls []mergePatch
}

type mergePatch struct {
	Patch      any
	APIVersion string
	Kind       string
	Name       string
}

func (m *mergePatches) PatchWithMerge(
	patch any, apiVersion, kind, namespace, name string, opts ...sdkpkg.PatchCollectorOption,
) {
	m.calls = append(m.calls, mergePatch{Patch: patch, APIVersion: apiVersion, Kind: kind, Name: name})
	m.PatchCollector.PatchWithMerge(patch, apiVersion, kind, namespace, name, opts...)
}

func moduleConfigUnstructured(name string, settings map[string]any, annotations map[string]string) *unstructured.Unstructured {
	object := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "deckhouse.io/v1alpha1",
		"kind":       "ModuleConfig",
		"metadata":   map[string]any{"name": name},
		"spec":       map[string]any{"version": int64(1), "settings": settings},
	}}
	object.SetAnnotations(annotations)
	return object
}

func TestFilterDeckhouseImagesRepo(t *testing.T) {
	cases := []struct {
		name     string
		settings map[string]any
		want     legacyImagesRepo
	}{{
		name: "Direct",
		settings: map[string]any{"registry": map[string]any{
			"mode": "Direct",
			"direct": map[string]any{
				"imagesRepo": "registry.example.com/deckhouse/ee", "scheme": "HTTPS", "license": testPassword,
			},
		}},
		want: legacyImagesRepo{Mode: "Direct", ImagesRepo: "registry.example.com/deckhouse/ee"},
	}, {
		name: "a configurable Unmanaged",
		settings: map[string]any{"registry": map[string]any{
			"mode":      "Unmanaged",
			"unmanaged": map[string]any{"imagesRepo": "registry.example.com/deckhouse/ee"},
		}},
		want: legacyImagesRepo{Mode: "Unmanaged", ImagesRepo: "registry.example.com/deckhouse/ee"},
	}, {
		// The section of the mode it is in: a `direct` section left beside `Unmanaged` is not read.
		name: "Unmanaged with a direct section left over",
		settings: map[string]any{"registry": map[string]any{
			"direct": map[string]any{"imagesRepo": "registry.example.com/deckhouse/ee"},
		}},
		want: legacyImagesRepo{Mode: "Unmanaged"},
	}, {
		name:     "no registry settings",
		settings: map[string]any{"bundle": "Default"},
		want:     legacyImagesRepo{Mode: "Unmanaged"},
	}, {
		// The gate takes over from no other mode, so nothing is read from one.
		name: "Proxy",
		settings: map[string]any{"registry": map[string]any{
			"mode": "Proxy", "proxy": map[string]any{"imagesRepo": "registry.example.com/deckhouse/ee"},
		}},
		want: legacyImagesRepo{Mode: "Proxy"},
	}}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			result, err := filterDeckhouseImagesRepo(moduleConfigUnstructured("deckhouse", test.settings, nil))
			require.NoError(t, err)
			assert.Equal(t, test.want, result)

			encoded, err := json.Marshal(result)
			require.NoError(t, err)
			assert.NotContains(t, string(encoded), testPassword, "the license reached the snapshot")
		})
	}
}

func TestFilterRegistryAddressKeepsNoCredentials(t *testing.T) {
	result, err := filterRegistryAddress(secretObject(t, DeckhouseRegistrySecretName, map[string][]byte{
		"address":           []byte("registry.example.com"),
		"path":              []byte("/deckhouse/ee"),
		"scheme":            []byte("https"),
		".dockerconfigjson": []byte(`{"auths":{"registry.example.com":{"auth":"dXNlcm5hbWU6cGFzc3dvcmQ="}}}`),
	}))
	require.NoError(t, err)
	assert.Equal(t, registryAddress{Address: "registry.example.com", Path: "/deckhouse/ee"}, result)

	encoded, err := json.Marshal(result)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "dXNlcm5hbWU6cGFzc3dvcmQ=")
}

func TestFilterModuleConfigReadsTheUpstream(t *testing.T) {
	upstream := func(path string) map[string]any {
		up := map[string]any{"host": "registry.example.com", "auth": map[string]any{"license": testPassword}}
		if path != "" {
			up["path"] = path
		}
		return map[string]any{"mode": "Managed", "primary": map[string]any{"upstream": up}}
	}

	result, err := filterModuleConfig(moduleConfigUnstructured("registry", upstream(""), nil))
	require.NoError(t, err)
	assert.Equal(t, moduleConfigFacts{HasPrimary: true, Managed: true, UpstreamHost: "registry.example.com"}, result)

	result, err = filterModuleConfig(moduleConfigUnstructured("registry", upstream("/"), nil))
	require.NoError(t, err)
	assert.False(t, result.(moduleConfigFacts).HasPath, "a path of slashes only names nothing")

	result, err = filterModuleConfig(moduleConfigUnstructured("registry", upstream("/deckhouse/ee"),
		map[string]string{UpstreamPathFilledAnnotation: "deckhouse ModuleConfig registry.direct.imagesRepo"}))
	require.NoError(t, err)
	assert.True(t, result.(moduleConfigFacts).HasPath)
	assert.True(t, result.(moduleConfigFacts).PathFilled)

	encoded, err := json.Marshal(result)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), testPassword)
}

func TestPathToFill(t *testing.T) {
	direct := pathSource{Host: "registry.example.com", Path: "deckhouse/ee", From: "deckhouse ModuleConfig registry.direct.imagesRepo"}
	secret := pathSource{Host: "mirror.example.com", Path: "d8/ee", From: "d8-system/deckhouse-registry secret"}
	configured := moduleConfigFacts{HasPrimary: true, Managed: true, UpstreamHost: "registry.example.com"}
	// Configured as the ModuleConfig with primary.upstream.host makes it: `Direct` is admitted then.
	v1Direct := gate{NodeConfig: &legacyNodeConfig{Mode: modeDirect}, ModuleConfigured: true}

	cases := []struct {
		name string
		gate gate
		fill pathFill
		want *pathSource
	}{{
		name: "the reported case: a v1 Direct cluster, the same host, no path",
		gate: v1Direct,
		fill: pathFill{Config: configured, Sources: []pathSource{direct}},
		want: &direct,
	}, {
		name: "the host is compared the way DNS does",
		gate: v1Direct,
		fill: pathFill{
			Config:  moduleConfigFacts{HasPrimary: true, Managed: true, UpstreamHost: "Registry.Example.com"},
			Sources: []pathSource{direct},
		},
		want: &direct,
	}, {
		name: "the source on the same host is the one taken",
		gate: gate{HandoverPending: true},
		fill: pathFill{
			Config:  moduleConfigFacts{Managed: true, UpstreamHost: "mirror.example.com"},
			Sources: []pathSource{direct, secret},
		},
		want: &secret,
	}, {
		// A different host is a different registry, whose layout nothing here knows.
		name: "no source on that host",
		gate: v1Direct,
		fill: pathFill{
			Config:  moduleConfigFacts{HasPrimary: true, Managed: true, UpstreamHost: "other.example.com"},
			Sources: []pathSource{direct, secret},
		},
	}, {
		name: "the path is set: whatever it is, it is the operator's",
		gate: v1Direct,
		fill: pathFill{
			Config:  moduleConfigFacts{HasPrimary: true, Managed: true, UpstreamHost: "registry.example.com", HasPath: true},
			Sources: []pathSource{direct},
		},
	}, {
		// Filled once: an operator who cleared it afterwards gets the refusal, not a module arguing.
		name: "filled in once already",
		gate: v1Direct,
		fill: pathFill{
			Config:  moduleConfigFacts{HasPrimary: true, Managed: true, UpstreamHost: "registry.example.com", PathFilled: true},
			Sources: []pathSource{direct},
		},
	}, {
		name: "the module is not Managed",
		gate: v1Direct,
		fill: pathFill{Config: moduleConfigFacts{HasPrimary: true, UpstreamHost: "registry.example.com"}, Sources: []pathSource{direct}},
	}, {
		name: "no upstream host",
		gate: v1Direct,
		fill: pathFill{Config: moduleConfigFacts{HasPrimary: true, Managed: true}, Sources: []pathSource{direct}},
	}, {
		// Not a migration: a cluster installed with this implementation.
		name: "no v1 trace",
		gate: gate{},
		fill: pathFill{Config: configured, Sources: []pathSource{direct}},
	}, {
		name: "after the handover",
		gate: gate{AlreadySwitched: true, NodeConfig: &legacyNodeConfig{Mode: modeDirect}},
		fill: pathFill{Config: configured, Sources: []pathSource{direct}},
	}, {
		// The v1 state refuses the handover whatever the configuration, and the alert asks the
		// operator not to touch the ModuleConfig then.
		name: "an unreadable v1 state",
		gate: gate{LegacyUnreadable: errors.New("unexpected EOF")},
		fill: pathFill{Config: configured, Sources: []pathSource{direct}},
	}, {
		name: "the v1 Proxy mode",
		gate: gate{Legacy: &legacyState{Mode: "Proxy"}},
		fill: pathFill{Config: configured, Sources: []pathSource{direct}},
	}, {
		name: "a v1 transition",
		gate: gate{Legacy: &legacyState{Mode: modeDirect, TargetMode: "Local"}},
		fill: pathFill{Config: configured, Sources: []pathSource{direct}},
	}, {
		// An Engine cluster is admitted whatever its v1 state says.
		name: "an Engine cluster with an unreadable v1 state",
		gate: gate{LegacyUnreadable: errors.New("unexpected EOF"), EngineOnly: true},
		fill: pathFill{Config: configured, Sources: []pathSource{direct}},
		want: &direct,
	}}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			source, ok := pathToFill(test.gate, test.fill)
			if test.want == nil {
				assert.False(t, ok, "filled in from %+v", source)
				return
			}
			require.True(t, ok)
			assert.Equal(t, *test.want, source)
		})
	}
}

func TestSplitImagesRepo(t *testing.T) {
	host, path, ok := splitImagesRepo("registry.example.com:5000/deckhouse/ee/")
	assert.True(t, ok)
	assert.Equal(t, "registry.example.com:5000", host)
	assert.Equal(t, "deckhouse/ee", path)

	_, _, ok = splitImagesRepo("registry.example.com")
	assert.False(t, ok, "no path to offer")
	_, _, ok = splitImagesRepo("")
	assert.False(t, ok)
}

// TestTheMissingPathIsFilledInOnce plays the reported case through the hooks: a v1 `Direct` cluster
// whose registry ModuleConfig names the registry the cluster pulls from, without its path.
func TestTheMissingPathIsFilledInOnce(t *testing.T) {
	resetUpstreamVerdicts(t)
	r := newTestRegistry(t, true, "", "")
	r.push(t, testImagePath, testDeckhouseTag)

	values := managedValues(r.upstream(""))
	snapshots := func(facts moduleConfigFacts, filled bool) map[string]any {
		result := map[string]any{
			legacyNodeConfigSnapName: legacyNodeConfig{Mode: modeDirect},
			moduleConfigSnapName:     facts,
			deckhouseImageSnapName:   testDeckhouseImage,
			deckhouseModuleConfigSnapName: legacyImagesRepo{
				Mode: "Direct", ImagesRepo: r.host + "/" + testImagePath,
			},
			// The secret of a v1 `Direct` cluster names the in-cluster address, which offers nothing.
			legacyRegistrySecretSnapName: registryAddress{Address: "registry.d8-system.svc:5001", Path: "/system/deckhouse"},
		}
		if filled {
			result[pathFilledSnapName] = UpstreamPathFilledSecretName
		}
		return result
	}

	input, _ := newHookInput(t, snapshots(moduleConfigFacts{HasPrimary: true, Managed: true, UpstreamHost: r.host}, false), values)
	patches := &mergePatches{PatchCollector: input.PatchCollector.(*object_patch.PatchCollector)}
	input.PatchCollector = patches
	require.NoError(t, handleSwitch(context.Background(), input))

	// This pass still refuses: its values have no path yet. The written ModuleConfig reaches the
	// values, and the upstream at that path is checked as any other.
	current := valuesAfter(t, input)
	assert.False(t, current.Enabled)
	assert.Contains(t, current.SwitchBlockedReason, "primary.upstream.path is empty")

	require.Len(t, patches.calls, 1)
	call := patches.calls[0]
	assert.Equal(t, "deckhouse.io/v1alpha1", call.APIVersion)
	assert.Equal(t, "ModuleConfig", call.Kind)
	assert.Equal(t, "registry", call.Name)
	encoded, err := json.Marshal(call.Patch)
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"metadata": {"annotations": {"registry.deckhouse.io/upstream-path-filled-from": "deckhouse ModuleConfig registry.direct.imagesRepo"}},
		"spec": {"settings": {"primary": {"upstream": {"path": "/deckhouse/ee"}}}}
	}`, string(encoded))

	recorded := false
	for _, op := range patches.PatchCollector.Operations() {
		if strings.Contains(op.Description(), UpstreamPathFilledSecretName) {
			recorded = true
		}
	}
	assert.True(t, recorded, "the fill was not recorded in its secret")

	// The ModuleConfig as written back; the probe hook asks the upstream at the filled-in path.
	values = managedValues(r.upstream("/" + testImagePath))
	probe := probeInput(t, false, values)
	require.NoError(t, handleUpstreamProbe(context.Background(), probe.input, probe.dc))

	again, _ := newHookInput(t, snapshots(moduleConfigFacts{
		HasPrimary: true, Managed: true, UpstreamHost: r.host, HasPath: true, PathFilled: true,
	}, true), values)
	againPatches := &mergePatches{PatchCollector: again.PatchCollector.(*object_patch.PatchCollector)}
	again.PatchCollector = againPatches
	require.NoError(t, handleSwitch(context.Background(), again))

	assert.Empty(t, againPatches.calls)
	assert.True(t, valuesAfter(t, again).Enabled, "the filled-in path was not checked and admitted")

	// GitOps puts the ModuleConfig back without the path and the annotation: the secret still records
	// the fill, and the module does not write the path again.
	reverted, _ := newHookInput(t, snapshots(moduleConfigFacts{HasPrimary: true, Managed: true, UpstreamHost: r.host}, true),
		managedValues(r.upstream("")))
	revertedPatches := &mergePatches{PatchCollector: reverted.PatchCollector.(*object_patch.PatchCollector)}
	reverted.PatchCollector = revertedPatches
	require.NoError(t, handleSwitch(context.Background(), reverted))
	assert.Empty(t, revertedPatches.calls, "the path was written again after GitOps put it back")
	assert.Contains(t, valuesAfter(t, reverted).SwitchBlockedReason, "primary.upstream.path is empty")
}
