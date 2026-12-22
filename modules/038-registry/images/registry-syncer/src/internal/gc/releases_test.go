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

package gc

import (
	"context"
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/deckhouse/registry-syncer/internal/fill"
)

func release(name, version, phase string) *unstructured.Unstructured {
	object := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "deckhouse.io/v1alpha1",
		"kind":       "DeckhouseRelease",
		"metadata":   map[string]any{"name": name},
		"spec":       map[string]any{"version": version},
		"status":     map[string]any{"phase": phase},
	}}
	return object
}

func releaseClient(t *testing.T, objects ...client.Object) client.Client {
	t.Helper()

	scheme := runtime.NewScheme()
	scheme.AddKnownTypeWithName(
		schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha1", Kind: "DeckhouseRelease"},
		&unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(releaseGVK, &unstructured.UnstructuredList{})

	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
}

func TestFromCluster(t *testing.T) {
	c := releaseClient(t,
		release("v1-76-6", "v1.76.6", phaseDeployed),
		release("v1-75-0", "v1.75.0", phaseSuperseded),
		release("v1-74-3", "v1.74.3", phaseSuperseded),
		release("v1-77-0", "v1.77.0", "Pending"),
	)

	releases, err := FromCluster(context.Background(), c)
	require.NoError(t, err)
	assert.Equal(t, "v1.76.6", releases.Deployed)
	assert.Equal(t, "v1.75.0", releases.Previous)
	assert.Equal(t, []string{"v1.77.0"}, releases.Pending, "an update waiting to be deployed is part of the set")
}

// TestFromClusterPicksTheMostRecentSuperseded is the ordering trap: the API returns objects in
// name order, names are versions as strings, and v1.9.0 sorts after v1.10.0 that way.
func TestFromClusterPicksTheMostRecentSuperseded(t *testing.T) {
	c := releaseClient(t,
		release("a", "v1.76.6", phaseDeployed),
		release("b", "v1.10.0", phaseSuperseded),
		release("c", "v1.9.0", phaseSuperseded),
	)

	releases, err := FromCluster(context.Background(), c)
	require.NoError(t, err)
	assert.Equal(t, "v1.10.0", releases.Previous, "the previous release was picked by string order")
}

// TestFromClusterWithoutADeployedRelease: the collector needs that version to justify any
// deletion, and an empty answer would read as "keep nothing".
func TestFromClusterWithoutADeployedRelease(t *testing.T) {
	c := releaseClient(t, release("a", "v1.75.0", phaseSuperseded))

	_, err := FromCluster(context.Background(), c)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no release is deployed")
}

func TestFromClusterWithNoReleasesAtAll(t *testing.T) {
	_, err := FromCluster(context.Background(), releaseClient(t))
	require.Error(t, err)
}

// TestFromClusterWithoutAPreviousRelease is a cluster that has never updated. One version to
// judge against, and that is not an error.
func TestFromClusterWithoutAPreviousRelease(t *testing.T) {
	c := releaseClient(t, release("a", "v1.76.6", phaseDeployed))

	releases, err := FromCluster(context.Background(), c)
	require.NoError(t, err)
	assert.Equal(t, "v1.76.6", releases.Deployed)
	assert.Empty(t, releases.Previous)
}

// TestFromClusterIgnoresReleasesWithoutAVersion keeps a malformed object from becoming the
// version everything else is judged against.
func TestFromClusterIgnoresReleasesWithoutAVersion(t *testing.T) {
	broken := release("broken", "", phaseDeployed)
	unstructured.RemoveNestedField(broken.Object, "spec", "version")

	c := releaseClient(t, broken, release("good", "v1.76.6", phaseDeployed))

	releases, err := FromCluster(context.Background(), c)
	require.NoError(t, err)
	assert.Equal(t, "v1.76.6", releases.Deployed)
}

// deployment is how a cluster says what it runs when no release object does.
func deployment(image string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1",
		"kind":       "Deployment",
		"metadata":   map[string]any{"name": "deckhouse", "namespace": "d8-system"},
		"spec": map[string]any{"template": map[string]any{"spec": map[string]any{
			"containers": []any{
				map[string]any{"name": "kube-rbac-proxy", "image": "example.com/proxy:v1"},
				map[string]any{"name": "deckhouse", "image": image},
			},
		}}},
	}}
}

// TestFromClusterFallsBackToTheRunningImage is the case that left a whole class of clusters with
// an empty cache.
//
// A release object is not the only way to be running a version. On a cluster installed from a
// development or pull-request image none is ever deployed, and this function used to fail on every
// pass: every replica reported "no release is deployed" and the store held nothing at all. The cache
// was empty by construction on the very axis the module exists for.
//
// The fallback answers with the same set by a shorter route: the version is only used to find the
// installer image that declares the image set, the same file `d8 mirror pull` reads, and the running
// image names its own installer.
func TestFromClusterFallsBackToTheRunningImage(t *testing.T) {
	t.Run("no release at all", func(t *testing.T) {
		c := releaseClient(t, deployment("registry.d8-system.svc:5001/system/deckhouse:pr1234"))

		releases, err := FromCluster(context.Background(), c)
		require.NoError(t, err)
		assert.Equal(t, "pr1234", releases.Deployed,
			"the tag names the installer image that declares the set")
		assert.Empty(t, releases.Previous, "there is no previous version to roll back to")
	})

	t.Run("releases exist but none is deployed", func(t *testing.T) {
		c := releaseClient(t,
			release("a", "v1.75.0", phaseSuperseded),
			deployment("registry.d8-system.svc:5001/system/deckhouse:v1.78.0"),
		)

		releases, err := FromCluster(context.Background(), c)
		require.NoError(t, err)
		assert.Equal(t, "v1.78.0", releases.Deployed)
		assert.Equal(t, "v1.75.0", releases.Previous,
			"a superseded release is still worth keeping for a rollback")
	})

	t.Run("a deployed release still wins", func(t *testing.T) {
		c := releaseClient(t,
			release("a", "v1.76.6", phaseDeployed),
			deployment("registry.d8-system.svc:5001/system/deckhouse:pr1234"),
		)

		releases, err := FromCluster(context.Background(), c)
		require.NoError(t, err)
		assert.Equal(t, "v1.76.6", releases.Deployed,
			"where the cluster records its version, that record is the answer")
	})

	t.Run("a digest-pinned image cannot answer", func(t *testing.T) {
		c := releaseClient(t, deployment("registry.d8-system.svc:5001/system/deckhouse@sha256:abc"))

		_, err := FromCluster(context.Background(), c)
		require.Error(t, err, "an unknown set must not justify deleting anything")
		assert.Contains(t, err.Error(), "names no tag")
	})

	t.Run("no deployment either", func(t *testing.T) {
		_, err := FromCluster(context.Background(), releaseClient(t))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no release is deployed")
	})
}

// TestImageTagTellsAPortFromATag: the two colons in a reference mean different things, and reading
// the wrong one would send the fill looking for an installer named after a port number.
func TestImageTagTellsAPortFromATag(t *testing.T) {
	tests := []struct {
		image string
		want  string
		ok    bool
	}{
		{image: "registry.d8-system.svc:5001/system/deckhouse:v1.78.0", want: "v1.78.0", ok: true},
		{image: "registry.example.com/deckhouse/ee:pr123", want: "pr123", ok: true},
		{image: "deckhouse:stable", want: "stable", ok: true},
		// A port with no tag must not be read as one.
		{image: "registry.d8-system.svc:5001/system/deckhouse", want: "", ok: false},
		{image: "registry.d8-system.svc:5001/system/deckhouse@sha256:abc", want: "", ok: false},
		{image: "", want: "", ok: false},
	}

	for _, tt := range tests {
		t.Run(tt.image, func(t *testing.T) {
			tag, ok := imageTag(tt.image)
			assert.Equal(t, tt.ok, ok)
			assert.Equal(t, tt.want, tag)
		})
	}
}

func moduleRelease(name, module, version, phase, source string) *unstructured.Unstructured {
	object := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "deckhouse.io/v1alpha1",
		"kind":       "ModuleRelease",
		"metadata":   map[string]any{"name": name},
		"spec":       map[string]any{"moduleName": module, "version": version},
		"status":     map[string]any{"phase": phase},
	}}
	if source != "" {
		object.SetLabels(map[string]string{"source": source})
	}
	return object
}

func moduleSource(name, repo string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "deckhouse.io/v1alpha1",
		"kind":       "ModuleSource",
		"metadata":   map[string]any{"name": name},
		"spec":       map[string]any{"registry": map[string]any{"repo": repo}},
	}}
}

func moduleClient(t *testing.T, withSources bool, objects ...client.Object) client.Client {
	t.Helper()

	scheme := runtime.NewScheme()
	scheme.AddKnownTypeWithName(
		schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha1", Kind: "ModuleRelease"},
		&unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(moduleReleaseGVK, &unstructured.UnstructuredList{})
	scheme.AddKnownTypeWithName(
		schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha2", Kind: "ModulePullOverride"},
		&unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(modulePullOverrideGVK, &unstructured.UnstructuredList{})
	scheme.AddKnownTypeWithName(
		schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha1", Kind: "Module"},
		&unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(moduleGVK, &unstructured.UnstructuredList{})
	if withSources {
		scheme.AddKnownTypeWithName(
			schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha1", Kind: "ModuleSource"},
			&unstructured.Unstructured{})
		scheme.AddKnownTypeWithName(moduleSourceGVK, &unstructured.UnstructuredList{})
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
}

func names(modules []fill.ModuleRef) []string {
	out := make([]string, 0, len(modules))
	for _, module := range modules {
		out = append(out, module.Name+"@"+module.Version+"<"+module.Source.Name)
	}
	sort.Strings(out)
	return out
}

// TestEveryModuleIsPartOfTheSetWithItsSource: a module the operator installed from a source of their
// own is one the cluster needs, and after the move to air-gap the store is the only place left to
// get it from. So it is kept, and what its source says travels with it.
func TestEveryModuleIsPartOfTheSetWithItsSource(t *testing.T) {
	c := moduleClient(t, true,
		moduleSource("deckhouse", "registry.d8-system.svc:5001/system/deckhouse/modules"),
		moduleSource("sds-node-configurator", "registry.deckhouse.io/deckhouse/ee/modules"),

		moduleRelease("console-v1.2.0", "console", "1.2.0", "Deployed", "deckhouse"),
		moduleRelease("sds-node-configurator-v0.7.5", "sds-node-configurator", "v0.7.5", "Deployed", "sds-node-configurator"),
		moduleRelease("stronghold-v1.0.0", "stronghold", "1.0.0", "Deployed", ""),
		moduleRelease("sds-node-configurator-v0.7.4", "sds-node-configurator", "v0.7.4", "Superseded", "sds-node-configurator"),
	)

	modules, err := ModulesFromCluster(context.Background(), c)
	require.NoError(t, err)

	assert.Equal(t, []string{
		"console@v1.2.0<deckhouse",
		"sds-node-configurator@v0.7.5<sds-node-configurator",
		"stronghold@v1.0.0<",
	}, names(modules))
	for _, module := range modules {
		if module.Name == "sds-node-configurator" {
			assert.Equal(t, "registry.deckhouse.io/deckhouse/ee/modules", module.Source.Repository)
		}
	}
}

// TestWithoutSourcesEveryModuleIsKept: a cluster without the ModuleSource CRD leaves the modules
// without a source, which a fill reads from the upstream, as it did before sources were looked at.
func TestWithoutSourcesEveryModuleIsKept(t *testing.T) {
	c := moduleClient(t, false,
		moduleRelease("console-v1.2.0", "console", "1.2.0", "Deployed", "deckhouse"),
		moduleRelease("sds-node-configurator-v0.7.5", "sds-node-configurator", "v0.7.5", "Deployed", "sds-node-configurator"),
	)

	modules, err := ModulesFromCluster(context.Background(), c)
	require.NoError(t, err)
	assert.Equal(t, []string{"console@v1.2.0<", "sds-node-configurator@v0.7.5<"}, names(modules))
}

// TestModulesFailWhenTheSourcesCannotBeRead: the previous round's finding. A ModuleSource list the
// apiserver refused — a 429, a timeout — left every module without its source, so a collection looked
// for a module of another source under the platform's path, did not find its package, and deleted its
// images as protected by nothing. A source that cannot be read now fails the read, like the releases.
func TestModulesFailWhenTheSourcesCannotBeRead(t *testing.T) {
	scheme := runtime.NewScheme()
	scheme.AddKnownTypeWithName(
		schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha1", Kind: "ModuleRelease"},
		&unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(moduleReleaseGVK, &unstructured.UnstructuredList{})
	scheme.AddKnownTypeWithName(
		schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha1", Kind: "ModuleSource"},
		&unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(moduleSourceGVK, &unstructured.UnstructuredList{})

	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(
			moduleSource("partner", "registry.partner.example/modules"),
			moduleRelease("console-v1.2.0", "console", "1.2.0", "Deployed", "partner"),
		).
		WithInterceptorFuncs(interceptor.Funcs{
			List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
				if list.GetObjectKind().GroupVersionKind() == moduleSourceGVK {
					return apierrors.NewTooManyRequests("the apiserver is busy", 1)
				}
				return c.List(ctx, list, opts...)
			},
		}).
		Build()

	modules, err := ModulesFromCluster(context.Background(), c)
	require.Error(t, err)
	assert.Nil(t, modules)
}

// TestAModuleOfASourceTheClusterDoesNotHaveSaysSo: a release whose source label names no ModuleSource
// leaves the module without a source, and the name it gave travels with it, so that a collection does
// not take its package missing from the platform's path for one that never arrived.
func TestAModuleOfASourceTheClusterDoesNotHaveSaysSo(t *testing.T) {
	c := moduleClient(t, true,
		moduleSource("partner", "registry.partner.example/modules"),

		moduleRelease("console-v1.2.0", "console", "1.2.0", "Deployed", "partner"),
		moduleRelease("stronghold-v1.0.0", "stronghold", "1.0.0", "Deployed", "gone"),
		moduleRelease("commander-v1.1.0", "commander", "1.1.0", "Deployed", "deckhouse"),
		moduleRelease("csi-ceph-v0.5.0", "csi-ceph", "0.5.0", "Deployed", ""),
	)

	modules, err := ModulesFromCluster(context.Background(), c)
	require.NoError(t, err)

	unplaced := map[string]bool{}
	for _, module := range modules {
		unplaced[module.Name] = module.Unplaced()
		if module.Name == "stronghold" {
			assert.Equal(t, "gone", module.MissingSource)
			assert.Empty(t, module.Source.Name)
		}
	}
	assert.Equal(t, map[string]bool{
		"console":    false,
		"stronghold": true,
		// The platform's own source is kept under the platform's path whether or not its object is
		// there, so nothing about it is a guess.
		"commander": false,
		"csi-ceph":  false,
	}, unplaced)
}

// TestAPendingModuleUpdateIsPartOfTheSet: a module update waiting for its window has to be in every
// replica before it is applied, the same as a platform update.
func TestAPendingModuleUpdateIsPartOfTheSet(t *testing.T) {
	c := moduleClient(t, false,
		moduleRelease("console-v1.2.0", "console", "1.2.0", "Deployed", ""),
		moduleRelease("console-v1.3.0", "console", "1.3.0", "Pending", ""),
		moduleRelease("console-v1.1.0", "console", "1.1.0", "Superseded", ""),
	)

	modules, err := ModulesFromCluster(context.Background(), c)
	require.NoError(t, err)
	assert.Equal(t, []string{"console@v1.2.0<", "console@v1.3.0<"}, names(modules))
}

func pullOverride(name, tag, digest string) *unstructured.Unstructured {
	object := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "deckhouse.io/v1alpha2",
		"kind":       "ModulePullOverride",
		"metadata":   map[string]any{"name": name},
		"spec":       map[string]any{"imageTag": tag},
	}}
	if digest != "" {
		object.Object["status"] = map[string]any{"imageDigest": digest}
	}
	return object
}

func installedModule(name, source string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "deckhouse.io/v1alpha1",
		"kind":       "Module",
		"metadata":   map[string]any{"name": name},
		"properties": map[string]any{"source": source},
	}}
}

// TestAnOverriddenModuleIsPartOfTheSet: a module run through a ModulePullOverride has no release at
// the tag it runs. Left out, its images are deleted under its pods.
// It is kept at the override's tag as written, from the module's own source; an override that has
// deployed nothing — disabled, embedded, not found — claims nothing.
func TestAnOverriddenModuleIsPartOfTheSet(t *testing.T) {
	c := moduleClient(t, true,
		moduleSource("deckhouse", "registry.d8-system.svc:5001/system/deckhouse/modules"),
		moduleSource("partner", "registry.partner.example/modules"),

		moduleRelease("console-v1.2.0", "console", "1.2.0", "Deployed", "deckhouse"),

		installedModule("cloud-provider-dvp", "deckhouse"),
		pullOverride("cloud-provider-dvp", "v1.0.2", "sha256:60f7"),
		installedModule("virtualization", "partner"),
		pullOverride("virtualization", "main", "sha256:aaaa"),
		installedModule("stronghold", "gone"),
		pullOverride("stronghold", "mr12", "sha256:bbbb"),
		installedModule("commander", "deckhouse"),
		pullOverride("commander", "main", ""),
	)

	modules, err := ModulesFromCluster(context.Background(), c)
	require.NoError(t, err)

	assert.Equal(t, []string{
		"cloud-provider-dvp@v1.0.2<deckhouse",
		"console@v1.2.0<deckhouse",
		"stronghold@mr12<",
		"virtualization@main<partner",
	}, names(modules))
	for _, module := range modules {
		switch module.Name {
		case "virtualization":
			assert.Equal(t, "registry.partner.example/modules", module.Source.Repository)
		case "stronghold":
			assert.Equal(t, "gone", module.MissingSource)
		}
		assert.False(t, module.Pending, module.Name)
	}
}

// TestModulesFailWhenTheOverriddenModulesCannotBeRead: an override whose module could not be read
// would be looked for under the platform's path, so a failed read fails the whole, like the sources.
func TestModulesFailWhenTheOverriddenModulesCannotBeRead(t *testing.T) {
	scheme := runtime.NewScheme()
	for kind, list := range map[schema.GroupVersionKind]schema.GroupVersionKind{
		{Group: "deckhouse.io", Version: "v1alpha1", Kind: "ModuleRelease"}:      moduleReleaseGVK,
		{Group: "deckhouse.io", Version: "v1alpha1", Kind: "ModuleSource"}:       moduleSourceGVK,
		{Group: "deckhouse.io", Version: "v1alpha2", Kind: "ModulePullOverride"}: modulePullOverrideGVK,
		{Group: "deckhouse.io", Version: "v1alpha1", Kind: "Module"}:             moduleGVK,
	} {
		scheme.AddKnownTypeWithName(kind, &unstructured.Unstructured{})
		scheme.AddKnownTypeWithName(list, &unstructured.UnstructuredList{})
	}

	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(
			installedModule("cloud-provider-dvp", "deckhouse"),
			pullOverride("cloud-provider-dvp", "v1.0.2", "sha256:60f7"),
		).
		WithInterceptorFuncs(interceptor.Funcs{
			List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
				if list.GetObjectKind().GroupVersionKind() == moduleGVK {
					return apierrors.NewTooManyRequests("the apiserver is busy", 1)
				}
				return c.List(ctx, list, opts...)
			},
		}).
		Build()

	modules, err := ModulesFromCluster(context.Background(), c)
	require.Error(t, err)
	assert.Nil(t, modules)
}

// TestTheCatalogueIsWhatTheSourcesOffer: read from the sources' status, so that every replica gets
// the same answer however far behind its own store is.
func TestTheCatalogueIsWhatTheSourcesOffer(t *testing.T) {
	offering := func(name string, modules ...string) *unstructured.Unstructured {
		source := moduleSource(name, "registry.d8-system.svc:5001/system/deckhouse/modules")
		listed := make([]any, 0, len(modules))
		for _, module := range modules {
			listed = append(listed, map[string]any{"name": module, "version": "v1.0.0"})
		}
		source.Object["status"] = map[string]any{"modules": listed}
		return source
	}
	c := moduleClient(t, true,
		offering("deckhouse", "console", "stronghold"),
		offering("vendor", "virtualization"),
		moduleSource("empty", "registry.example.com/modules"),
	)

	catalogue, err := CatalogueFromCluster(context.Background(), c)
	require.NoError(t, err)
	assert.Equal(t, []string{"deckhouse/console", "deckhouse/stronghold", "vendor/virtualization"}, catalogue)

	none, err := CatalogueFromCluster(context.Background(), moduleClient(t, false))
	require.NoError(t, err, "a cluster without ModuleSource offers nothing, which is not an error")
	assert.Empty(t, none)
}

// TestPendingVersionsAreInVersionOrder: the review's finding — sorted as strings, v1.10.0 came before
// v1.9.0, and the order is what the set's fingerprint is built from.
func TestPendingVersionsAreInVersionOrder(t *testing.T) {
	c := releaseClient(t,
		release("v1-69-0", "v1.69.0", phaseDeployed),
		release("v1-70-10", "v1.70.10", "Pending"),
		release("v1-70-9", "v1.70.9", "Pending"),
		release("not-a-version", "not-a-version", "Pending"),
		release("v1-71-0", "v1.71.0", "Pending"),
	)
	got, err := FromCluster(context.Background(), c)
	require.NoError(t, err)
	assert.Equal(t, []string{"v1.70.9", "v1.70.10", "v1.71.0", "not-a-version"}, got.Pending)
}

func TestChannelHintsFromCluster(t *testing.T) {
	moduleWithChannel := func(name, source, channel string) *unstructured.Unstructured {
		obj := installedModule(name, source)
		props := obj.Object["properties"].(map[string]any)
		props["releaseChannel"] = channel
		return obj
	}
	sourceWithModules := func(name string, entries ...map[string]any) *unstructured.Unstructured {
		src := moduleSource(name, "registry.d8-system.svc:5001/system/deckhouse/modules")
		listed := make([]any, 0, len(entries))
		for _, e := range entries {
			listed = append(listed, e)
		}
		src.Object["status"] = map[string]any{"modules": listed}
		return src
	}

	c := moduleClient(t, true,
		sourceWithModules("deckhouse",
			map[string]any{"name": "console", "version": "v1.76.0", "checksum": "sha256:aaa"},
			map[string]any{"name": "broken", "version": "unknown", "checksum": "sha256:bbb", "error": "MANIFEST_UNKNOWN"},
			map[string]any{"name": "devmod", "version": "v1.0.0", "checksum": "sha256:ccc", "overridden": true},
			map[string]any{"name": "nochecksum", "version": "v1.0.0"},
		),
		sourceWithModules("flant",
			map[string]any{"name": "flant-mod", "version": "v0.5.0", "checksum": "sha256:ddd"},
		),
		sourceWithModules("unused",
			map[string]any{"name": "unused-mod", "version": "v0.1.0", "checksum": "sha256:eee"},
		),
		moduleWithChannel("console", "deckhouse", "Beta"),
		moduleWithChannel("broken", "deckhouse", "Beta"),
		moduleWithChannel("devmod", "deckhouse", "Stable"),
		moduleWithChannel("nochecksum", "deckhouse", "EarlyAccess"),
		moduleWithChannel("flant-mod", "flant", "EarlyAccess"),
		moduleWithChannel("unused-mod", "unused", "RockSolid"),
	)

	kept := []fill.ModuleRef{
		{Name: "flant-mod", Version: "v0.5.0", Source: fill.ModuleSource{Name: "flant"}},
	}
	hints, err := ChannelHintsFromCluster(context.Background(), c, kept)
	require.NoError(t, err)
	assert.Equal(t, []fill.ReleaseChannelHint{
		{StorePath: "module-sources/flant/flant-mod/release", Tag: "early-access"},
		{StorePath: "modules/console/release", Tag: "beta"},
	}, hints, "only verified, non-errored, non-overridden modules of active sources")
}
