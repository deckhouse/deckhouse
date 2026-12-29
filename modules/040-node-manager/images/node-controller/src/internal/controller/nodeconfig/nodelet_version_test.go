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

package nodeconfig

import (
	"context"
	"errors"
	"testing"

	gcrv1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	registry "github.com/deckhouse/deckhouse/pkg/registry"

	v1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	internalv1alpha1 "github.com/deckhouse/node-controller/api/internal.deckhouse.io/v1alpha1"
)

type multiDigestStubSource struct {
	configs map[string]*gcrv1.ConfigFile
	errs    map[string]error
	calls   map[string]int
}

func (s *multiDigestStubSource) GetImageConfig(_ context.Context, tag string) (*gcrv1.ConfigFile, error) {
	if s.calls == nil {
		s.calls = make(map[string]int)
	}
	s.calls[tag]++
	if err := s.errs[tag]; err != nil {
		return nil, err
	}
	return s.configs[tag], nil
}

func (s *multiDigestStubSource) GetImage(_ context.Context, _ string, _ ...registry.ImageGetOption) (registry.Image, error) {
	return nil, errors.New("unexpected GetImage call: version resolver must read config labels only")
}

func TestNodeletVersionResolverReadsOCILabelAndCachesByDigest(t *testing.T) {
	sysextDigest := "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	pkgDigest := "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	unlabeledDigest := "sha256:3333333333333333333333333333333333333333333333333333333333333333"
	nextDigest := "sha256:4444444444444444444444444444444444444444444444444444444444444444"

	src := &multiDigestStubSource{
		configs: map[string]*gcrv1.ConfigFile{
			sysextDigest:    {Config: gcrv1.Config{Labels: map[string]string{nodeletVersionLabel: "v0.2.9"}}},
			pkgDigest:       {Config: gcrv1.Config{Labels: map[string]string{nodeletVersionLabel: "v0.2.9"}}},
			unlabeledDigest: {Config: gcrv1.Config{Labels: map[string]string{"distro": "deckhouse-engine"}}},
			nextDigest:      {Config: gcrv1.Config{Labels: map[string]string{nodeletVersionLabel: "v0.2.10"}}},
		},
		errs: map[string]error{
			pkgDigest: errors.New("temporary registry timeout"),
		},
	}

	resolver := &nodeletVersionResolver{
		newSource: func(*internalv1alpha1.Registry, string) (imageSource, error) { return src, nil },
		versions:  make(map[string]string),
	}
	ctx := context.Background()
	reg := testRegistry()

	// Pass 1: sysext succeeds, pkg fails transiently (must not be cached).
	resolver.refresh(ctx, reg, "registry.example.com/deckhouse/ce", sysextDigest, pkgDigest)
	require.Equal(t, "v0.2.9", resolver.known(sysextDigest))
	require.Equal(t, "", resolver.known(pkgDigest))
	require.True(t, resolver.needsRefresh(sysextDigest, pkgDigest))
	require.Equal(t, 1, src.calls[sysextDigest])
	require.Equal(t, 1, src.calls[pkgDigest])

	// Pass 2: transient error clears -> only pkgDigest is queried; sysextDigest stays cached.
	delete(src.errs, pkgDigest)
	resolver.refresh(ctx, reg, "registry.example.com/deckhouse/ce", sysextDigest, pkgDigest)
	require.Equal(t, "v0.2.9", resolver.known(sysextDigest))
	require.Equal(t, "v0.2.9", resolver.known(pkgDigest))
	require.False(t, resolver.needsRefresh(sysextDigest, pkgDigest))
	require.Equal(t, 1, src.calls[sysextDigest])
	require.Equal(t, 2, src.calls[pkgDigest])

	// Pass 3: unlabeled older digest caches "" and does not re-poll on repeat ticks.
	resolver.refresh(ctx, reg, "registry.example.com/deckhouse/ce", unlabeledDigest)
	require.Equal(t, "", resolver.known(unlabeledDigest))
	require.False(t, resolver.needsRefresh(unlabeledDigest))
	resolver.refresh(ctx, reg, "registry.example.com/deckhouse/ce", unlabeledDigest)
	require.Equal(t, 1, src.calls[unlabeledDigest])
	// Old digests pruned when no longer active.
	require.Equal(t, "", resolver.known(sysextDigest))

	// Pass 4: digest rotation resolves new digest and drops old one.
	resolver.refresh(ctx, reg, "registry.example.com/deckhouse/ce", nextDigest)
	require.Equal(t, "v0.2.10", resolver.known(nextDigest))
	require.Equal(t, 1, src.calls[nextDigest])
}

func TestRootHashWatcherRefreshesNodeletVersionsWithoutOSImage(t *testing.T) {
	sysextDigest := "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	pkgDigest := "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))

	digestsCM := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: cloudInstanceManagerNS, Name: imagesDigestsConfigMapName},
		Data: map[string]string{
			imagesDigestsKey: `{"` + registryPackagesDigestsKey + `":{"` + nodeletSysextImage + `":"` + sysextDigest + `","` + nodeletExtension + `":"` + pkgDigest + `"}}`,
		},
	}
	regSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: d8SystemNS, Name: deckhouseRegistrySecret},
		Data: map[string][]byte{
			registryAddressKey:      []byte("registry.example.com"),
			registryPathKey:         []byte("/deckhouse/ce"),
			registrySchemeKey:       []byte("HTTPS"),
			registryDockerConfigKey: []byte(`{"auths":{}}`),
		},
	}

	cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(digestsCM, regSecret).Build()
	src := &multiDigestStubSource{
		configs: map[string]*gcrv1.ConfigFile{
			sysextDigest: {Config: gcrv1.Config{Labels: map[string]string{nodeletVersionLabel: "v0.2.9"}}},
			pkgDigest:    {Config: gcrv1.Config{Labels: map[string]string{nodeletVersionLabel: "v0.2.9"}}},
		},
	}
	nodeletRes := &nodeletVersionResolver{
		newSource: func(*internalv1alpha1.Registry, string) (imageSource, error) { return src, nil },
		versions:  make(map[string]string),
	}
	watcher := &rootHashWatcher{
		sources:  &sourceReader{Reader: cli, nodeletVersion: nodeletRes},
		resolver: newRootHashResolver(),
		nodelet:  nodeletRes,
	}

	watcher.tick(context.Background())
	require.Equal(t, "v0.2.9", nodeletRes.known(sysextDigest))
	require.Equal(t, "v0.2.9", nodeletRes.known(pkgDigest))
	require.Equal(t, 1, src.calls[sysextDigest])
	require.Equal(t, 1, src.calls[pkgDigest])

	// Second tick with unchanged digests makes zero registry calls.
	watcher.tick(context.Background())
	require.Equal(t, 1, src.calls[sysextDigest])
	require.Equal(t, 1, src.calls[pkgDigest])
}

func TestFilterNodeletDowngradeOnEngineAndMutable(t *testing.T) {
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-0"}}
	engineGroup := &v1.NodeGroup{
		ObjectMeta: metav1.ObjectMeta{Name: "engine"},
		Spec:       v1.NodeGroupSpec{SystemType: v1.SystemTypeDeckhouseEngine},
	}
	mutableGroup := &v1.NodeGroup{
		ObjectMeta: metav1.ObjectMeta{Name: "worker"},
		Spec:       v1.NodeGroupSpec{SystemType: v1.SystemTypeGenericOS},
	}

	platformExts := []internalv1alpha1.Extension{
		{Name: "containerd", Digest: "sha256:1111"},
		{Name: nodeletExtension, Digest: "sha256:2222"},
	}

	cases := []struct {
		name        string
		runningVer  string
		bundledVer  string
		wantNodelet bool
	}{
		{name: "newer running blocks downgrade", runningVer: "v0.2.10", bundledVer: "v0.2.9", wantNodelet: false},
		{name: "older running upgrades", runningVer: "v0.2.8", bundledVer: "v0.2.9", wantNodelet: true},
		{name: "equal version stays published", runningVer: "v0.2.9", bundledVer: "v0.2.9", wantNodelet: true},
		{name: "unresolved bundled version fails open", runningVer: "v0.2.10", bundledVer: "", wantNodelet: true},
		{name: "dev running build is not blocked", runningVer: "v0.2.10-dev.abc123", bundledVer: "v0.2.9", wantNodelet: true},
		{name: "dev prerelease running build is not blocked", runningVer: "v0.3.0-rc.1-dev.abc123", bundledVer: "v0.2.9", wantNodelet: true},
		{name: "sha bundled build is not blocked", runningVer: "v0.2.10", bundledVer: "e4666ece7314500f1afb994f4e73e71b5e80edd6", wantNodelet: true},
		{name: "empty running version is not blocked", runningVer: "", bundledVer: "v0.2.9", wantNodelet: true},
		{name: "nil agent status is not blocked", runningVer: "<nil>", bundledVer: "v0.2.9", wantNodelet: true},
	}

	for _, tc := range cases {
		t.Run("engine/"+tc.name, func(t *testing.T) {
			existing := &internalv1alpha1.NodeConfig{
				ObjectMeta: metav1.ObjectMeta{Name: "worker-0"},
			}
			if tc.runningVer != "<nil>" {
				existing.Status.Agent = &internalv1alpha1.AgentStatus{Version: tc.runningVer}
			}
			in := clusterInputs{
				SysextDigests: map[string]string{
					"containerd":     "sha256:1111",
					nodeletExtension: "sha256:2222",
				},
				NodeletVersion: tc.bundledVer,
			}
			spec := renderSpecForNode(engineGroup, node, existing, in)
			names := make([]string, 0, len(spec.Extensions))
			for _, ext := range spec.Extensions {
				names = append(names, ext.Name)
			}
			require.Contains(t, names, "containerd")
			if tc.wantNodelet {
				require.Contains(t, names, nodeletExtension)
			} else {
				require.NotContains(t, names, nodeletExtension)
			}
		})

		t.Run("mutable/"+tc.name, func(t *testing.T) {
			existing := &internalv1alpha1.NodeConfig{
				ObjectMeta: metav1.ObjectMeta{Name: "worker-0"},
			}
			if tc.runningVer != "<nil>" {
				existing.Status.Agent = &internalv1alpha1.AgentStatus{Version: tc.runningVer}
			}
			in := clusterInputs{
				Platform:       platformDocument{Extensions: platformExts},
				NodeletVersion: tc.bundledVer,
			}
			spec := renderMutableSpecForNode(mutableGroup, node, existing, in)
			names := make([]string, 0, len(spec.Extensions))
			for _, ext := range spec.Extensions {
				names = append(names, ext.Name)
			}
			require.Contains(t, names, "containerd")
			if tc.wantNodelet {
				require.Contains(t, names, nodeletExtension)
			} else {
				require.NotContains(t, names, nodeletExtension)
			}
		})
	}
}

func TestRunsShippedNodeletCountsNewerAgentWhenNodeletOmitted(t *testing.T) {
	existing := &internalv1alpha1.NodeConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "engine-0", Generation: 3},
		Spec:       internalv1alpha1.NodeSpec{SystemType: internalv1alpha1.SystemTypeLegacyImmutable},
		Status: internalv1alpha1.NodeConfigStatus{
			AppliedGeneration: 3,
			Agent:             &internalv1alpha1.AgentStatus{Version: "v0.2.10"},
			Conditions: []metav1.Condition{{
				Type:               "ConfigurationApplied",
				Status:             metav1.ConditionTrue,
				ObservedGeneration: 3,
			}},
		},
	}
	desired := internalv1alpha1.NodeSpec{
		SystemType: internalv1alpha1.SystemTypeDeckhouseEngine,
		Extensions: []internalv1alpha1.Extension{{Name: "containerd", Digest: "sha256:1111"}},
	}

	require.True(t, runsShippedNodelet(desired, existing, "v0.2.9"))
	require.Equal(t, internalv1alpha1.SystemTypeDeckhouseEngine, publishedSystemTypeForNodelet(desired, existing, "v0.2.9"))
	require.Equal(t, internalv1alpha1.OSImage{}, publishedOSImageForNodelet(desired, existing, "v0.2.9"))
}
