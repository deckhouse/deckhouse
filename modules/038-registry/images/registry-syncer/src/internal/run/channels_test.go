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

package run

import (
	"context"
	"io"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	registryv1alpha1 "github.com/deckhouse/deckhouse/go_lib/registry/apis/deckhouse.io/v1alpha1"

	"github.com/deckhouse/registry-syncer/internal/report"
	"github.com/deckhouse/registry-syncer/internal/storetest"
)

func seedImageOnDisk(t *testing.T, root, repo, tag string, img v1.Image) {
	t.Helper()
	rawConfig, err := img.RawConfigFile()
	require.NoError(t, err)
	configDigest := storetest.Blob(t, root, rawConfig)
	storetest.Layer(t, root, repo, configDigest)

	layers, err := img.Layers()
	require.NoError(t, err)
	for _, layer := range layers {
		rc, err := layer.Compressed()
		require.NoError(t, err)
		data, err := io.ReadAll(rc)
		require.NoError(t, rc.Close())
		require.NoError(t, err)
		layerDigest := storetest.Blob(t, root, data)
		storetest.Layer(t, root, repo, layerDigest)
	}

	rawManifest, err := img.RawManifest()
	require.NoError(t, err)
	manifestDigest := storetest.Blob(t, root, rawManifest)
	storetest.Revision(t, root, repo, manifestDigest)
	if tag != "" {
		storetest.Tag(t, root, repo, tag, manifestDigest)
	}
}

func channelTestClient(t *testing.T, objects ...client.Object) client.Client {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, registryv1alpha1.AddToScheme(scheme))
	for _, kind := range []string{"DeckhouseRelease", "ModuleRelease", "ModuleSource", "Module"} {
		gvk := schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha1", Kind: kind}
		scheme.AddKnownTypeWithName(gvk, &unstructured.Unstructured{})
		scheme.AddKnownTypeWithName(gvk.GroupVersion().WithKind(kind+"List"), &unstructured.UnstructuredList{})
	}
	return fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&registryv1alpha1.RegistryStorage{}).
		WithObjects(objects...).
		Build()
}

func assertTagExists(t *testing.T, address, reference string) {
	t.Helper()
	tag, err := name.NewTag(address+"/"+reference, name.Insecure)
	require.NoError(t, err)
	_, err = remote.Head(tag)
	assert.NoError(t, err, "expected %s to exist", reference)
}

// TestFollowerReplicatesAllReleaseChannels is the regression test for air-gapped failover:
// `d8 mirror push` writes platform `release-channel:*` and module `modules/<m>/release:*` onto
// the leader alone. A follower replicating from that leader must copy every channel tag and kept
// version tag so a subsequent leader change does not break module or platform update checks with
// MANIFEST_UNKNOWN.
func TestFollowerReplicatesAllReleaseChannels(t *testing.T) {
	leaderAddr := startRegistry(t)
	followerAddr := startRegistry(t)

	// Leader holds a full bundle: platform release, platform release channels, module catalogue,
	// installed module (`console`) with channels + version, and available module (`upmeter`) with channels.
	platformImg := pushDigest(t, leaderAddr, "system/deckhouse")
	pushImage(t, leaderAddr, "system/deckhouse:v1.78.7")
	pushInstaller(t, leaderAddr, "system/deckhouse/install:v1.78.7", []string{platformImg})
	pushImage(t, leaderAddr, "system/deckhouse/release-channel:beta")
	pushImage(t, leaderAddr, "system/deckhouse/release-channel:stable")
	pushImage(t, leaderAddr, "system/deckhouse/release-channel:v1.78.7")

	pushImage(t, leaderAddr, "system/deckhouse/modules:console")
	pushImage(t, leaderAddr, "system/deckhouse/modules:upmeter")
	consoleImg := pushDigest(t, leaderAddr, "system/deckhouse/modules/console")
	pushModulePackage(t, leaderAddr, "system/deckhouse/modules/console:v1.76.0", map[string]string{"web": consoleImg})
	pushImage(t, leaderAddr, "system/deckhouse/modules/console/release:beta")
	pushImage(t, leaderAddr, "system/deckhouse/modules/console/release:stable")
	pushImage(t, leaderAddr, "system/deckhouse/modules/console/release:v1.76.0")
	pushImage(t, leaderAddr, "system/deckhouse/modules/upmeter/release:beta")
	pushImage(t, leaderAddr, "system/deckhouse/modules/upmeter/release:early-access")

	modRelease := &unstructured.Unstructured{Object: map[string]any{
		"spec":   map[string]any{"moduleName": "console", "version": "1.76.0"},
		"status": map[string]any{"phase": "Deployed"},
	}}
	modRelease.SetGroupVersionKind(schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha1", Kind: "ModuleRelease"})
	modRelease.SetName("console-v1.76.0")
	modRelease.SetLabels(map[string]string{"source": "deckhouse"})

	loop, _, _ := newLoop(t, false, nil)
	loop.Client = channelTestClient(t, deployedRelease("v1.78.7"), modRelease)
	loop.LocalAddress = followerAddr
	loop.WriteAddress = followerAddr
	loop.DataDir = "" // in-memory registry has no on-disk layer check

	state := report.State{Node: "master-2", Role: registryv1alpha1.ReplicaRoleFollower}
	leader := &Leader{Node: "master-0", Address: leaderAddr, Full: true}

	copier := loop.applyReplicate(context.Background(), leader, &state)
	require.NotNil(t, copier)
	assert.Empty(t, state.Error)
	assert.True(t, state.Full)

	assertTagExists(t, followerAddr, "system/deckhouse/release-channel:beta")
	assertTagExists(t, followerAddr, "system/deckhouse/release-channel:stable")
	assertTagExists(t, followerAddr, "system/deckhouse/release-channel:v1.78.7")
	assertTagExists(t, followerAddr, "system/deckhouse/modules/console/release:beta")
	assertTagExists(t, followerAddr, "system/deckhouse/modules/console/release:stable")
	assertTagExists(t, followerAddr, "system/deckhouse/modules/console/release:v1.76.0")
	assertTagExists(t, followerAddr, "system/deckhouse/modules/upmeter/release:beta")
	assertTagExists(t, followerAddr, "system/deckhouse/modules/upmeter/release:early-access")
}

// TestCompletenessFailsWhenFollowerLacksHintedModuleReleaseChannel verifies that a replica whose
// store has the platform release and module package on disk — but is missing `modules/console/release:beta`
// that ModuleSource already confirmed exists on the leader — cannot report Full=true.
func TestCompletenessFailsWhenFollowerLacksHintedModuleReleaseChannel(t *testing.T) {
	local := startRegistry(t)
	dataDir := t.TempDir()

	platformImg := pushDigest(t, local, "system/deckhouse")
	pushImage(t, local, "system/deckhouse:v1.78.7")
	pushInstaller(t, local, "system/deckhouse/install:v1.78.7", []string{platformImg})
	consoleImg := pushDigest(t, local, "system/deckhouse/modules/console")
	pushModulePackage(t, local, "system/deckhouse/modules/console:v1.76.0", map[string]string{"web": consoleImg})

	// Seed the on-disk layout for everything EXCEPT `modules/console/release:beta`.
	seed := func(repo, ref string) {
		tag, err := name.NewTag(local+"/"+ref, name.Insecure)
		require.NoError(t, err)
		desc, err := remote.Get(tag)
		require.NoError(t, err)
		img, err := desc.Image()
		require.NoError(t, err)
		seedImageOnDisk(t, dataDir, repo, tag.TagStr(), img)
	}
	seedDigest := func(repo, digest string) {
		ref, err := name.NewDigest(local+"/"+repo+"@"+digest, name.Insecure)
		require.NoError(t, err)
		desc, err := remote.Get(ref)
		require.NoError(t, err)
		img, err := desc.Image()
		require.NoError(t, err)
		seedImageOnDisk(t, dataDir, repo, "", img)
	}
	seed("system/deckhouse", "system/deckhouse:v1.78.7")
	seedDigest("system/deckhouse", platformImg)
	seed("system/deckhouse/modules/console", "system/deckhouse/modules/console:v1.76.0")
	seedDigest("system/deckhouse/modules/console", consoleImg)

	modRelease := &unstructured.Unstructured{Object: map[string]any{
		"spec":   map[string]any{"moduleName": "console", "version": "1.76.0"},
		"status": map[string]any{"phase": "Deployed"},
	}}
	modRelease.SetGroupVersionKind(schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha1", Kind: "ModuleRelease"})
	modRelease.SetName("console-v1.76.0")
	modRelease.SetLabels(map[string]string{"source": "deckhouse"})

	modSource := &unstructured.Unstructured{Object: map[string]any{
		"spec": map[string]any{"registry": map[string]any{"repo": "registry.d8-system.svc:5001/system/deckhouse/modules"}},
		"status": map[string]any{
			"modules": []any{
				map[string]any{"name": "console", "version": "v1.76.0", "checksum": "sha256:abc"},
			},
		},
	}}
	modSource.SetGroupVersionKind(schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha1", Kind: "ModuleSource"})
	modSource.SetName("deckhouse")

	modObj := &unstructured.Unstructured{Object: map[string]any{
		"properties": map[string]any{
			"source":         "deckhouse",
			"releaseChannel": "Beta",
		},
	}}
	modObj.SetGroupVersionKind(schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha1", Kind: "Module"})
	modObj.SetName("console")

	loop, _, _ := newLoop(t, false, nil)
	loop.Client = channelTestClient(t, deployedRelease("v1.78.7"), modRelease, modSource, modObj)
	loop.LocalAddress = local
	loop.DataDir = dataDir

	state := report.State{Node: "master-2", Role: registryv1alpha1.ReplicaRoleFollower}
	loop.applyCatalogue(context.Background(), &state)
	assert.Empty(t, state.Error)
	assert.False(t, state.Full, "a replica missing modules/console/release:beta must not report Full=true")

	// Once `modules/console/release:beta` arrives in the store and on disk, the replica becomes Full.
	pushImage(t, local, "system/deckhouse/modules/console/release:beta")
	seed("system/deckhouse/modules/console/release", "system/deckhouse/modules/console/release:beta")
	loop.declaredAt = loop.declaredAt.Add(-2 * loop.Interval)
	loop.surveyStale.Store(true)
	// Clear cached declared set so the store is re-read fresh.
	loop.declaredMu.Lock()
	loop.declared = nil
	loop.declaredMu.Unlock()

	state = report.State{Node: "master-2", Role: registryv1alpha1.ReplicaRoleFollower}
	loop.applyCatalogue(context.Background(), &state)
	assert.Empty(t, state.Error)
	assert.True(t, state.Full, "once modules/console/release:beta is present, the replica is Full")
}
