// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package pkgsync

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha2"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1beta1"
)

func TestSyncEmbeddedModules(t *testing.T) {
	ctx := context.Background()

	t.Run("places every embedded module", func(t *testing.T) {
		dir := t.TempDir()
		writeModuleYAML(t, filepath.Join(dir, "900-echo"), "name: echo\n")
		writePackageYAML(t, filepath.Join(dir, "380-ingress-nginx"), "name: ingress-nginx\nweight: 380\n")

		s, cl := newTestSyncer(t, "v1.80.0", dir)
		require.NoError(t, s.sync(ctx))

		assert.Equal(t, []string{"echo", "ingress-nginx"}, listModuleNamesExceptGlobal(t, cl))

		module := getModule(t, cl, "echo")
		assert.Equal(t, "embedded", module.Spec.PackageRepositoryName)
		assert.Equal(t, v1beta1.EmbeddedModuleVersion, module.Spec.PackageVersion)
		assert.True(t, module.IsEmbedded(), "the embedded repository identifies embedded modules")
	})

	t.Run("the global module gets an object of its own", func(t *testing.T) {
		dir := t.TempDir()
		globalDir := t.TempDir()
		writeLegacyOpenAPI(t, globalDir, "type: object\n", "type: object\n")

		s, cl := newTestSyncerWithGlobal(t, "v1.80.0", dir, globalDir)
		require.NoError(t, s.sync(ctx))

		assert.Equal(t, []string{"global"}, listModuleNames(t, cl))

		module := getModule(t, cl, "global")
		assert.Equal(t, "embedded", module.Spec.PackageRepositoryName)
		assert.Equal(t, v1beta1.EmbeddedModuleVersion, module.Spec.PackageVersion)
		assert.True(t, module.IsEmbedded())
		assert.Empty(t, module.Spec.ReleaseChannel, "the global module ships in the image, off no channel")
	})

	t.Run("a dir without a definition is skipped", func(t *testing.T) {
		dir := t.TempDir()
		writeModuleYAML(t, filepath.Join(dir, "900-echo"), "name: echo\n")
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "901-broken"), 0o755))

		s, cl := newTestSyncer(t, "v1.80.0", dir)
		require.NoError(t, s.sync(ctx))

		assert.Equal(t, []string{"echo"}, listModuleNamesExceptGlobal(t, cl))
	})

	t.Run("an existing module is left unchanged", func(t *testing.T) {
		dir := t.TempDir()
		writeModuleYAML(t, filepath.Join(dir, "900-echo"), "name: echo\n")

		existing := &v1beta1.Module{
			ObjectMeta: metav1.ObjectMeta{
				Name:        "echo",
				Annotations: map[string]string{"en.meta.deckhouse.io/description": "echoes back"},
			},
			Spec: v1beta1.ModuleSpec{
				PackageRepositoryName: "deckhouse-modules",
				PackageVersion:        "v1.2.3",
			},
		}

		s, cl := newTestSyncer(t, "v1.80.0", dir, existing)
		require.NoError(t, s.sync(ctx))

		module := getModule(t, cl, "echo")
		assert.Equal(t, "deckhouse-modules", module.Spec.PackageRepositoryName)
		assert.Equal(t, "v1.2.3", module.Spec.PackageVersion)
		assert.False(t, module.IsEmbedded())
		assert.Equal(t, "echoes back", module.Annotations["en.meta.deckhouse.io/description"])
	})

	t.Run("a second pass restores the embedded selector of an existing embedded module", func(t *testing.T) {
		dir := t.TempDir()
		writeModuleYAML(t, filepath.Join(dir, "900-echo"), "name: echo\n")

		s, cl := newTestSyncer(t, "v1.80.0", dir)
		require.NoError(t, s.sync(ctx))

		module := getModule(t, cl, "echo")
		module.Spec.PackageVersion = "v1.81.0"
		require.NoError(t, cl.Update(ctx, module))
		version := getModule(t, cl, "echo").ResourceVersion

		require.NoError(t, s.sync(ctx))
		assert.NotEqual(t, version, getModule(t, cl, "echo").ResourceVersion)
		assert.Equal(t, v1beta1.EmbeddedModuleVersion, getModule(t, cl, "echo").Spec.PackageVersion)

		version = getModule(t, cl, "echo").ResourceVersion
		require.NoError(t, s.sync(ctx))
		assert.Equal(t, version, getModule(t, cl, "echo").ResourceVersion)

		setDeckhouseVersion(t, "v1.82.0")
		require.NoError(t, s.sync(ctx))
		assert.Equal(t, v1beta1.EmbeddedModuleVersion, getModule(t, cl, "echo").Spec.PackageVersion)
		assert.Equal(t, version, getModule(t, cl, "echo").ResourceVersion)
		assert.Equal(t, "v1.82.0", getModulePackageVersion(t, cl, "embedded-echo").Spec.PackageVersion)
	})
}

func TestSyncModulesFromModuleReleases(t *testing.T) {
	ctx := context.Background()

	t.Run("a deployed release names the repository and the version", func(t *testing.T) {
		release := testModuleRelease("echo", "deckhouse", "1.2.3", v1alpha1.ModuleReleasePhaseDeployed)

		s, cl := newTestSyncer(t, "v1.80.0", t.TempDir(), release)
		require.NoError(t, s.sync(ctx))

		module := getModule(t, cl, "echo")
		assert.Equal(t, "deckhouse-modules", module.Spec.PackageRepositoryName, "the deckhouse source serves the deckhouse-modules repository")
		assert.Equal(t, "v1.2.3", module.Spec.PackageVersion)
		assert.False(t, module.IsEmbedded())
	})

	t.Run("a release that is not deployed places nothing", func(t *testing.T) {
		s, cl := newTestSyncer(t, "v1.80.0", t.TempDir(),
			testModuleRelease("echo", "example", "1.2.3", v1alpha1.ModuleReleasePhasePending))
		require.NoError(t, s.sync(ctx))

		assert.Empty(t, listModuleNamesExceptGlobal(t, cl))
	})

	t.Run("a release with no source is skipped", func(t *testing.T) {
		sourceless := testModuleRelease("echo", "example", "1.2.3", v1alpha1.ModuleReleasePhaseDeployed)
		sourceless.Labels = nil

		s, cl := newTestSyncer(t, "v1.80.0", t.TempDir(), sourceless)
		require.NoError(t, s.sync(ctx))

		assert.Empty(t, listModuleNamesExceptGlobal(t, cl))
	})

	t.Run("an existing deployed module is preserved when an embedded copy exists", func(t *testing.T) {
		dir := t.TempDir()
		writeModuleYAML(t, filepath.Join(dir, "900-echo"), "name: echo\n")

		s, cl := newTestSyncer(t, "v1.80.0", dir,
			testModuleRelease("echo", "example", "1.2.3", v1alpha1.ModuleReleasePhaseDeployed))
		require.NoError(t, s.sync(ctx))

		module := getModule(t, cl, "echo")
		assert.Equal(t, "example", module.Spec.PackageRepositoryName)
		assert.Equal(t, "v1.2.3", module.Spec.PackageVersion)
		assert.False(t, module.IsEmbedded())
	})

	t.Run("a pull override takes precedence over the deployed release", func(t *testing.T) {
		override := &v1alpha2.ModulePullOverride{
			ObjectMeta: metav1.ObjectMeta{Name: "echo"},
			Spec:       v1alpha2.ModulePullOverrideSpec{ImageTag: "pr-42"},
		}

		s, cl := newTestSyncer(t, "v1.80.0", t.TempDir(), override,
			testModuleRelease("echo", "deckhouse", "1.2.3", v1alpha1.ModuleReleasePhaseDeployed))
		require.NoError(t, s.sync(ctx))

		module := getModule(t, cl, "echo")
		assert.Equal(t, "pr-42", module.Spec.PackageVersion)
		assert.True(t, module.IsDevMode())
		assert.Equal(t, "deckhouse-modules", module.Spec.PackageRepositoryName)
	})

	t.Run("every release is deleted, finalizers and all", func(t *testing.T) {
		deployed := testModuleRelease("echo", "deckhouse", "1.2.3", v1alpha1.ModuleReleasePhaseDeployed)
		deployed.Finalizers = []string{
			v1alpha1.ModuleReleaseFinalizerExistOnFs,
			v1alpha1.ModuleReleaseFinalizerMetricsRegistered,
		}

		s, cl := newTestSyncer(t, "v1.80.0", t.TempDir(), deployed,
			testModuleRelease("echo", "deckhouse", "1.3.0", v1alpha1.ModuleReleasePhasePending))
		require.NoError(t, s.sync(ctx))

		releases := new(v1alpha1.ModuleReleaseList)
		require.NoError(t, cl.List(ctx, releases))
		assert.Empty(t, releases.Items)
		assert.Equal(t, "v1.2.3", getModule(t, cl, "echo").Spec.PackageVersion)
	})

	t.Run("a version changed after the migration survives the next sync", func(t *testing.T) {
		s, cl := newTestSyncer(t, "v1.80.0", t.TempDir(),
			testModuleRelease("echo", "deckhouse", "1.2.3", v1alpha1.ModuleReleasePhaseDeployed))
		require.NoError(t, s.sync(ctx))

		module := getModule(t, cl, "echo")
		module.Spec.PackageVersion = "v1.4.0"
		require.NoError(t, cl.Update(ctx, module))

		require.NoError(t, s.sync(ctx))
		assert.Equal(t, "v1.4.0", getModule(t, cl, "echo").Spec.PackageVersion)
	})
}

// TestMigrateEmbeddedSelector verifies migration to a concrete external version survives later starts.
func TestMigrateEmbeddedSelector(t *testing.T) {
	ctx := context.Background()
	enabled := true
	module := &v1beta1.Module{
		ObjectMeta: metav1.ObjectMeta{Name: "echo"},
		Spec:       v1beta1.ModuleSpec{PackageRepositoryName: repositoryNameEmbedded, PackageVersion: v1beta1.EmbeddedModuleVersion},
		Status:     v1beta1.ModuleStatus{Enabled: &enabled, CurrentVersion: &v1beta1.ModuleStatusVersion{Version: "v1.79.0"}},
	}
	version := &v1alpha1.ModulePackageVersion{
		ObjectMeta: metav1.ObjectMeta{Name: "deckhouse-modules-echo-v1.2.3", Labels: map[string]string{
			v1alpha1.PackageLabelRepository: repositoryNameDeckhouseModules,
			v1alpha1.PackageLabelPackage:    "echo",
		}},
		Spec: v1alpha1.ModulePackageVersionSpec{PackageName: "echo", PackageRepositoryName: repositoryNameDeckhouseModules, PackageVersion: "v1.2.3"},
	}
	draft := version.DeepCopy()
	draft.Name = "deckhouse-modules-echo-v2.0.0"
	draft.Spec.PackageVersion = "v2.0.0"
	draft.Labels[v1alpha1.PackageLabelDraft] = "true"
	s, cl := newTestSyncer(t, "dev", t.TempDir(), module, version, draft)
	require.NoError(t, s.sync(ctx))
	migrated := getModule(t, cl, "echo")
	assert.Equal(t, repositoryNameDeckhouseModules, migrated.Spec.PackageRepositoryName)
	assert.Equal(t, "v1.2.3", migrated.Spec.PackageVersion)
	assert.Equal(t, "v1.2.3", migrated.InstalledVersion())

	setDeckhouseVersion(t, "v1.81.0")
	require.NoError(t, s.sync(ctx))
	assert.Equal(t, migrated.Spec, getModule(t, cl, "echo").Spec)
}

// TestMissingEmbeddedModule distinguishes an unavailable version from a failed catalog read.
func TestMissingEmbeddedModule(t *testing.T) {
	for _, tc := range []struct {
		name      string
		enabled   bool
		missing   bool
		readError bool
	}{
		{name: "disabled with a published version"},
		{name: "enabled with no available version", enabled: true, missing: true},
		{name: "catalog unavailable", enabled: true, readError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &v1beta1.Module{
				ObjectMeta: metav1.ObjectMeta{Name: "echo", Finalizers: []string{v1beta1.ModuleFinalizerStatisticRegistered}},
				Spec:       v1beta1.ModuleSpec{PackageRepositoryName: repositoryNameEmbedded, PackageVersion: v1beta1.EmbeddedModuleVersion},
				Status:     v1beta1.ModuleStatus{Enabled: &tc.enabled},
			}
			version := &v1alpha1.ModulePackageVersion{
				ObjectMeta: metav1.ObjectMeta{Name: "deckhouse-modules-echo-v1.2.3", Labels: map[string]string{
					v1alpha1.PackageLabelRepository: repositoryNameDeckhouseModules,
					v1alpha1.PackageLabelPackage:    "echo",
				}},
				Spec: v1alpha1.ModulePackageVersionSpec{PackageName: "echo", PackageVersion: "v1.2.3"},
			}
			if tc.missing {
				version.Labels[v1alpha1.PackageLabelExistInRegistry] = "false"
			}
			s, cl := newTestSyncer(t, "v1.81.0", t.TempDir(), m, version)
			failure := errors.New("catalog unavailable")
			if tc.readError {
				s.reader = interceptor.NewClient(cl.(client.WithWatch), interceptor.Funcs{
					List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
						if _, ok := list.(*v1alpha1.ModulePackageVersionList); ok {
							return failure
						}
						return c.List(ctx, list, opts...)
					},
				})
			}
			err := s.dropStaleEmbeddedModules(t.Context(), nil)
			got := getModule(t, cl, "echo")
			if tc.readError {
				require.ErrorIs(t, err, failure)
				require.True(t, got.DeletionTimestamp.IsZero())
				require.Empty(t, got.Annotations)
				return
			}
			require.NoError(t, err)
			require.False(t, got.DeletionTimestamp.IsZero())
			require.Equal(t, "true", got.Annotations[v1alpha1.PackageAnnotationForceRemove])
		})
	}
}

func TestSyncControlPlaneManagerAdmissionPlugins(t *testing.T) {
	for _, tc := range []struct {
		name     string
		module   string
		settings string
		want     string
	}{
		{
			name:   "drops every occurrence of the always enabled plugins and keeps the remaining order",
			module: "control-plane-manager",
			settings: `{"apiserver":{"bindToWildcard":true,"admissionPlugins":[
				"PodNodeSelector","NamespaceAutoProvision","PodTolerationRestriction","AlwaysPullImages","PodNodeSelector"
			]},"kubernetesVersion":"1.35"}`,
			want: `{"apiserver":{"bindToWildcard":true,"admissionPlugins":["NamespaceAutoProvision","AlwaysPullImages"]},"kubernetesVersion":"1.35"}`,
		},
		{
			name:     "only always enabled plugins leave an empty list",
			module:   "control-plane-manager",
			settings: `{"apiserver":{"admissionPlugins":["PodTolerationRestriction","PodNodeSelector"]}}`,
			want:     `{"apiserver":{"admissionPlugins":[]}}`,
		},
		{
			name:     "an absent list stays absent",
			module:   "control-plane-manager",
			settings: `{"apiserver":{"bindToWildcard":true}}`,
			want:     `{"apiserver":{"bindToWildcard":true}}`,
		},
		{
			name:     "another module keeps the same settings",
			module:   "echo",
			settings: `{"apiserver":{"admissionPlugins":["PodNodeSelector","PodTolerationRestriction"]}}`,
			want:     `{"apiserver":{"admissionPlugins":["PodNodeSelector","PodTolerationRestriction"]}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeModuleYAML(t, filepath.Join(dir, "040-"+tc.module), "name: "+tc.module+"\n")
			config := testModuleConfig(tc.module)
			config.Spec.Version = 3
			config.Spec.Settings = &v1alpha1.MappedFields{Raw: []byte(tc.settings)}

			s, cl := newTestSyncer(t, "v1.79.0", dir, config)
			require.NoError(t, s.sync(t.Context()))

			module := getModule(t, cl, tc.module)
			assert.Equal(t, config.Spec.Version, module.Spec.SettingsVersion)
			require.NotNil(t, module.Spec.Settings)
			assert.JSONEq(t, tc.want, string(module.Spec.Settings.Raw))
			assert.JSONEq(t, tc.settings, string(getModuleConfig(t, cl, tc.module).Spec.Settings.Raw))

			require.NoError(t, s.sync(t.Context()))
			assert.Equal(t, module.ResourceVersion, getModule(t, cl, tc.module).ResourceVersion)
		})
	}
}

func TestSyncModulesFromModuleConfig(t *testing.T) {
	ctx := context.Background()

	echoOnDisk := func(t *testing.T) string {
		t.Helper()

		dir := t.TempDir()
		writeModuleYAML(t, filepath.Join(dir, "900-echo"), "name: echo\n")

		return dir
	}

	t.Run("mirrors the config into the spec", func(t *testing.T) {
		enabled := true
		moduleConfig := testModuleConfig("echo")
		moduleConfig.Spec.Enabled = &enabled
		moduleConfig.Spec.Version = 2
		moduleConfig.Spec.Maintenance = "NoResourceReconciliation"
		moduleConfig.Spec.Settings = &v1alpha1.MappedFields{Raw: []byte(`{"logLevel":"Debug"}`)}

		s, cl := newTestSyncer(t, "v1.80.0", echoOnDisk(t), moduleConfig)
		require.NoError(t, s.sync(ctx))

		module := getModule(t, cl, "echo")
		require.NotNil(t, module.Spec.Enabled)
		assert.True(t, *module.Spec.Enabled)
		assert.Equal(t, 2, module.Spec.SettingsVersion)
		assert.Equal(t, "NoResourceReconciliation", module.Spec.Maintenance)
		require.NotNil(t, module.Spec.Settings)
		assert.JSONEq(t, `{"logLevel":"Debug"}`, string(module.Spec.Settings.Raw))

		assert.NotContains(t, getModuleConfig(t, cl, "echo").Annotations, v1alpha1.ModuleConfigAnnotationMigrated, "the ModuleConfig controller marks the config, not the sync")
	})

	t.Run("a migrated config is not applied again", func(t *testing.T) {
		disabled := false
		existing := &v1beta1.Module{
			ObjectMeta: metav1.ObjectMeta{Name: "echo"},
			Spec: v1beta1.ModuleSpec{
				PackageRepositoryName: repositoryNameEmbedded,
				PackageVersion:        v1beta1.EmbeddedModuleVersion,
				Enabled:               &disabled,
				SettingsVersion:       2,
				Settings:              &v1alpha1.MappedFields{Raw: []byte(`{"logLevel":"Info"}`)},
			},
		}

		enabled := true
		moduleConfig := testModuleConfig("echo")
		moduleConfig.Annotations = map[string]string{v1alpha1.ModuleConfigAnnotationMigrated: "true"}
		moduleConfig.Spec.Enabled = &enabled
		moduleConfig.Spec.Version = 1
		moduleConfig.Spec.Settings = &v1alpha1.MappedFields{Raw: []byte(`{"logLevel":"Debug"}`)}

		s, cl := newTestSyncer(t, "v1.80.0", echoOnDisk(t), existing, moduleConfig)
		require.NoError(t, s.sync(ctx))

		assert.Equal(t, existing.Spec, getModule(t, cl, "echo").Spec, "the module is the source once the config is migrated")
	})

	t.Run("preserves the settings of an existing module with no config", func(t *testing.T) {
		enabled := true
		existing := &v1beta1.Module{
			ObjectMeta: metav1.ObjectMeta{Name: "echo"},
			Spec: v1beta1.ModuleSpec{
				PackageRepositoryName: repositoryNameEmbedded,
				PackageVersion:        v1beta1.EmbeddedModuleVersion,
				Enabled:               &enabled,
				SettingsVersion:       2,
				Maintenance:           "NoResourceReconciliation",
				Settings:              &v1alpha1.MappedFields{Raw: []byte(`{"logLevel":"Debug"}`)},
			},
		}

		s, cl := newTestSyncer(t, "v1.80.0", echoOnDisk(t), existing)
		require.NoError(t, s.sync(ctx))

		module := getModule(t, cl, "echo")
		assert.Equal(t, existing.Spec, module.Spec)
	})

	t.Run("mirrors the config into an existing module", func(t *testing.T) {
		disabled := false
		existing := &v1beta1.Module{
			ObjectMeta: metav1.ObjectMeta{Name: "echo"},
			Spec: v1beta1.ModuleSpec{
				PackageRepositoryName: repositoryNameEmbedded,
				PackageVersion:        v1beta1.EmbeddedModuleVersion,
				Enabled:               &disabled,
				SettingsVersion:       1,
				Settings:              &v1alpha1.MappedFields{Raw: []byte(`{"logLevel":"Info"}`)},
			},
		}

		enabled := true
		moduleConfig := testModuleConfig("echo")
		moduleConfig.Spec.Enabled = &enabled
		moduleConfig.Spec.Version = 2
		moduleConfig.Spec.Settings = &v1alpha1.MappedFields{Raw: []byte(`{"logLevel":"Debug"}`)}

		s, cl := newTestSyncer(t, "v1.80.0", echoOnDisk(t), existing, moduleConfig)
		require.NoError(t, s.sync(ctx))

		module := getModule(t, cl, "echo")
		require.NotNil(t, module.Spec.Enabled)
		assert.True(t, *module.Spec.Enabled)
		assert.Equal(t, 2, module.Spec.SettingsVersion)
		require.NotNil(t, module.Spec.Settings)
		assert.JSONEq(t, `{"logLevel":"Debug"}`, string(module.Spec.Settings.Raw))
	})

	t.Run("a config under deletion counts as gone", func(t *testing.T) {
		enabled := true
		moduleConfig := testModuleConfig("echo")
		moduleConfig.Spec.Enabled = &enabled
		moduleConfig.DeletionTimestamp = &metav1.Time{Time: time.Now()}
		moduleConfig.Finalizers = []string{"modules.deckhouse.io/test"}

		s, cl := newTestSyncer(t, "v1.80.0", echoOnDisk(t), moduleConfig)
		require.NoError(t, s.sync(ctx))

		assert.Nil(t, getModule(t, cl, "echo").Spec.Enabled)
	})
}

func TestDeleteUnresolvableModules(t *testing.T) {
	ctx := context.Background()

	t.Run("a module with no repository and no version is deleted", func(t *testing.T) {
		stale := &v1beta1.Module{ObjectMeta: metav1.ObjectMeta{Name: "never-downloaded"}}

		s, cl := newTestSyncer(t, "v1.80.0", t.TempDir(), stale)
		require.NoError(t, s.sync(ctx))

		assert.Empty(t, listModuleNamesExceptGlobal(t, cl))
	})

	t.Run("a module that names its package is kept", func(t *testing.T) {
		versioned := &v1beta1.Module{
			ObjectMeta: metav1.ObjectMeta{Name: "echo"},
			Spec:       v1beta1.ModuleSpec{PackageRepositoryName: "deckhouse-modules", PackageVersion: "v1.2.3"},
		}
		versionOnly := &v1beta1.Module{
			ObjectMeta: metav1.ObjectMeta{Name: "pinned"},
			Spec:       v1beta1.ModuleSpec{PackageVersion: "v1.0.0"},
		}

		s, cl := newTestSyncer(t, "v1.80.0", t.TempDir(), versioned, versionOnly)
		require.NoError(t, s.sync(ctx))

		assert.Equal(t, []string{"echo", "pinned"}, listModuleNamesExceptGlobal(t, cl))
	})

	t.Run("a module the old stack left for a shipped module is recreated as embedded", func(t *testing.T) {
		dir := t.TempDir()
		writeModuleYAML(t, filepath.Join(dir, "900-echo"), "name: echo\n")

		legacy := &v1beta1.Module{
			ObjectMeta: metav1.ObjectMeta{
				Name:   "echo",
				Labels: map[string]string{"modules.deckhouse.io/embedded": "true"},
			},
		}

		s, cl := newTestSyncer(t, "v1.80.0", dir, legacy)
		require.NoError(t, s.sync(ctx))

		module := getModule(t, cl, "echo")
		assert.True(t, module.IsEmbedded())
		assert.Equal(t, v1beta1.EmbeddedModuleVersion, module.Spec.PackageVersion)
	})

	t.Run("an embedded module is kept", func(t *testing.T) {
		embedded := &v1beta1.Module{
			ObjectMeta: metav1.ObjectMeta{Name: "shipped"},
			Spec:       v1beta1.ModuleSpec{PackageRepositoryName: repositoryNameEmbedded},
		}

		s, cl := newTestSyncer(t, "v1.80.0", t.TempDir(), embedded)
		require.NoError(t, s.deleteUnresolvableModules(ctx))

		assert.Equal(t, []string{"shipped"}, listModuleNamesExceptGlobal(t, cl))
	})
}

func TestSyncDevModules(t *testing.T) {
	ctx := context.Background()

	released := func(name string) *v1beta1.Module {
		return &v1beta1.Module{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec:       v1beta1.ModuleSpec{PackageRepositoryName: "deckhouse-modules", PackageVersion: "v1.2.3"},
		}
	}

	t.Run("an override replaces the release version and is deleted", func(t *testing.T) {
		s, cl := newTestSyncer(t, "v1.80.0", t.TempDir(), released("echo"), testModulePullOverride("echo", "pr333"))
		require.NoError(t, s.sync(ctx))

		module := getModule(t, cl, "echo")
		assert.Equal(t, "true", module.Annotations[v1alpha1.PackageAnnotationDevMode])
		assert.Equal(t, "pr333", module.Spec.PackageVersion)
		assert.Empty(t, listModulePullOverrideNames(t, cl), "the finalizer is dropped and the override deleted")
	})

	t.Run("a rejected module patch keeps the override for retry", func(t *testing.T) {
		s, cl := newTestSyncer(t, "v1.80.0", t.TempDir(), released("echo"), testModulePullOverride("echo", "pr333"))
		s.writer = interceptor.NewClient(cl.(client.WithWatch), interceptor.Funcs{
			Patch: func(_ context.Context, _ client.WithWatch, obj client.Object, _ client.Patch, _ ...client.PatchOption) error {
				m := obj.(*v1beta1.Module)
				require.True(t, m.IsDevMode())
				require.Equal(t, "pr333", m.Spec.PackageVersion)
				return errors.New("patch rejected")
			},
		})
		require.ErrorContains(t, s.syncDevModules(ctx), "patch rejected")
		assert.Equal(t, []string{"echo"}, listModulePullOverrideNames(t, cl))
		assert.Equal(t, "v1.2.3", getModule(t, cl, "echo").Spec.PackageVersion)
	})

	t.Run("an already transferred override is deleted without patching the module", func(t *testing.T) {
		m := released("echo")
		m.Annotations = map[string]string{v1alpha1.PackageAnnotationDevMode: "true"}
		m.Spec.PackageVersion = "pr333"
		s, cl := newTestSyncer(t, "v1.80.0", t.TempDir(), m, testModulePullOverride("echo", "pr333"))
		before := getModule(t, cl, "echo").ResourceVersion
		require.NoError(t, s.syncDevModules(ctx))
		assert.Equal(t, before, getModule(t, cl, "echo").ResourceVersion)
		assert.Empty(t, listModulePullOverrideNames(t, cl))
	})

	t.Run("the next start carries nothing again", func(t *testing.T) {
		s, cl := newTestSyncer(t, "v1.80.0", t.TempDir(), released("echo"), testModulePullOverride("echo", "pr333"))
		require.NoError(t, s.sync(ctx))

		version := getModule(t, cl, "echo").ResourceVersion

		require.NoError(t, s.sync(ctx))
		assert.Equal(t, version, getModule(t, cl, "echo").ResourceVersion)
	})

	t.Run("an override of a missing module is preserved", func(t *testing.T) {
		s, cl := newTestSyncer(t, "v1.80.0", t.TempDir(), testModulePullOverride("echo", "pr333"))
		require.NoError(t, s.sync(ctx))

		assert.Empty(t, listModuleNamesExceptGlobal(t, cl))
		assert.Equal(t, []string{"echo"}, listModulePullOverrideNames(t, cl))
	})

	t.Run("an override of an embedded module is preserved", func(t *testing.T) {
		dir := t.TempDir()
		writeModuleYAML(t, filepath.Join(dir, "900-echo"), "name: echo\n")

		s, cl := newTestSyncer(t, "v1.80.0", dir, testModulePullOverride("echo", "pr333"))
		require.NoError(t, s.sync(ctx))

		assert.NotContains(t, getModule(t, cl, "echo").Annotations, v1alpha1.PackageAnnotationDevMode)
		assert.Equal(t, []string{"echo"}, listModulePullOverrideNames(t, cl))
	})

	t.Run("an override being deleted is not carried", func(t *testing.T) {
		deleting := testModulePullOverride("echo", "pr333")
		deleting.DeletionTimestamp = &metav1.Time{Time: time.Now()}

		s, cl := newTestSyncer(t, "v1.80.0", t.TempDir(), released("echo"), deleting)
		require.NoError(t, s.sync(ctx))

		assert.NotContains(t, getModule(t, cl, "echo").Annotations, v1alpha1.PackageAnnotationDevMode)
		assert.Empty(t, listModulePullOverrideNames(t, cl))
	})
}

// testModulePullOverride is an override of the module to tag, with the finalizer its old controller set.
func testModulePullOverride(name, tag string) *v1alpha2.ModulePullOverride {
	return &v1alpha2.ModulePullOverride{
		ObjectMeta: metav1.ObjectMeta{Name: name, Finalizers: []string{v1alpha2.ModulePullOverrideFinalizer}},
		Spec:       v1alpha2.ModulePullOverrideSpec{ImageTag: tag},
	}
}

// listModulePullOverrideNames returns the names of the overrides left in the cluster.
func listModulePullOverrideNames(t *testing.T, cl client.Client) []string {
	t.Helper()

	overrides := new(v1alpha2.ModulePullOverrideList)
	require.NoError(t, cl.List(context.Background(), overrides))

	names := make([]string, 0, len(overrides.Items))
	for _, override := range overrides.Items {
		names = append(names, override.Name)
	}

	return names
}

func testModuleConfig(name string) *v1alpha1.ModuleConfig {
	return &v1alpha1.ModuleConfig{ObjectMeta: metav1.ObjectMeta{Name: name}}
}

func TestSyncModulesReleaseChannel(t *testing.T) {
	ctx := context.Background()

	deckhouseConfig := func(releaseChannel string) *v1alpha1.ModuleConfig {
		moduleConfig := testModuleConfig("deckhouse")
		moduleConfig.Spec.Settings = &v1alpha1.MappedFields{Raw: []byte(`{"releaseChannel":"` + releaseChannel + `"}`)}

		return moduleConfig
	}

	echoOnDisk := func(t *testing.T) string {
		t.Helper()

		dir := t.TempDir()
		writeModuleYAML(t, filepath.Join(dir, "900-echo"), "name: echo\n")

		return dir
	}

	t.Run("an embedded module follows no channel, whatever Deckhouse follows", func(t *testing.T) {
		s, cl := newTestSyncer(t, "v1.80.0", echoOnDisk(t), deckhouseConfig("EarlyAccess"))
		require.NoError(t, s.sync(ctx))

		assert.Empty(t, getModule(t, cl, "echo").Spec.ReleaseChannel, "the image ships it, off no channel")
	})

	t.Run("an existing embedded module uses the embedded selector and preserves its channel", func(t *testing.T) {
		existing := &v1beta1.Module{
			ObjectMeta: metav1.ObjectMeta{Name: "echo"},
			Spec: v1beta1.ModuleSpec{
				PackageRepositoryName: "embedded",
				PackageVersion:        "v1.79.0",
				ReleaseChannel:        "Stable",
			},
		}

		s, cl := newTestSyncer(t, "v1.80.0", echoOnDisk(t), existing)
		require.NoError(t, s.sync(ctx))

		module := getModule(t, cl, "echo")
		assert.Equal(t, "Stable", module.Spec.ReleaseChannel)
		assert.Equal(t, v1beta1.EmbeddedModuleVersion, module.Spec.PackageVersion)
	})

	t.Run("a released module follows the channel of its update policy", func(t *testing.T) {
		moduleConfig := testModuleConfig("echo")
		moduleConfig.Spec.UpdatePolicy = "nightly"

		updatePolicy := &v1alpha2.ModuleUpdatePolicy{
			ObjectMeta: metav1.ObjectMeta{Name: "nightly"},
			Spec:       v1alpha2.ModuleUpdatePolicySpec{ReleaseChannel: "Alpha"},
		}

		s, cl := newTestSyncer(t, "v1.80.0", t.TempDir(), moduleConfig, updatePolicy,
			testModuleRelease("echo", "example", "1.2.3", v1alpha1.ModuleReleasePhaseDeployed))
		require.NoError(t, s.sync(ctx))

		assert.Equal(t, "Alpha", getModule(t, cl, "echo").Spec.ReleaseChannel)
	})

	t.Run("a released module with no update policy gets no channel of its own", func(t *testing.T) {
		s, cl := newTestSyncer(t, "v1.80.0", t.TempDir(), deckhouseConfig("EarlyAccess"),
			testModuleRelease("echo", "example", "1.2.3", v1alpha1.ModuleReleasePhaseDeployed))
		require.NoError(t, s.sync(ctx))

		assert.Empty(t, getModule(t, cl, "echo").Spec.ReleaseChannel,
			"the module controller follows the channel of Deckhouse as it changes, so none is copied")
	})

	t.Run("a released module naming a policy the cluster lost gets no channel of its own", func(t *testing.T) {
		moduleConfig := testModuleConfig("echo")
		moduleConfig.Spec.UpdatePolicy = "gone"

		s, cl := newTestSyncer(t, "v1.80.0", t.TempDir(), deckhouseConfig("EarlyAccess"), moduleConfig,
			testModuleRelease("echo", "example", "1.2.3", v1alpha1.ModuleReleasePhaseDeployed))
		require.NoError(t, s.sync(ctx))

		assert.Empty(t, getModule(t, cl, "echo").Spec.ReleaseChannel)
	})

	t.Run("a released module that lost its update policy drops the channel copied from it", func(t *testing.T) {
		existing := &v1beta1.Module{
			ObjectMeta: metav1.ObjectMeta{Name: "echo"},
			Spec:       v1beta1.ModuleSpec{PackageRepositoryName: "example", PackageVersion: "1.2.3", ReleaseChannel: "Stable"},
		}

		s, cl := newTestSyncer(t, "v1.80.0", t.TempDir(), deckhouseConfig("EarlyAccess"), existing,
			testModuleRelease("echo", "example", "1.2.3", v1alpha1.ModuleReleasePhaseDeployed))
		require.NoError(t, s.sync(ctx))

		assert.Empty(t, getModule(t, cl, "echo").Spec.ReleaseChannel)
	})
}

// listModuleNamesExceptGlobal drops the global module, which every sync writes, so a test about the
// embedded dir, the releases or the overrides asserts only on its own producer.
func listModuleNamesExceptGlobal(t *testing.T, cl client.Client) []string {
	t.Helper()

	return slices.DeleteFunc(listModuleNames(t, cl), func(name string) bool {
		return name == packageNameGlobal
	})
}

func listModuleNames(t *testing.T, cl client.Client) []string {
	t.Helper()

	list := new(v1beta1.ModuleList)
	require.NoError(t, cl.List(context.Background(), list))

	names := make([]string, 0, len(list.Items))
	for _, item := range list.Items {
		names = append(names, item.Name)
	}

	return names
}

// getModuleConfig reads the module config back from the client.
func getModuleConfig(t *testing.T, cl client.Client, name string) *v1alpha1.ModuleConfig {
	t.Helper()

	config := new(v1alpha1.ModuleConfig)
	require.NoError(t, cl.Get(context.Background(), client.ObjectKey{Name: name}, config))

	return config
}

func getModule(t *testing.T, cl client.Client, name string) *v1beta1.Module {
	t.Helper()

	module := new(v1beta1.Module)
	require.NoError(t, cl.Get(context.Background(), client.ObjectKey{Name: name}, module))

	return module
}

// TestEmbeddedSelectorConflict preserves an external version selected between the read and patch.
func TestEmbeddedSelectorConflict(t *testing.T) {
	m := &v1beta1.Module{ObjectMeta: metav1.ObjectMeta{Name: "echo"}}
	applyModuleVersion(m, repositoryNameEmbedded, "v1.79.0")
	s, cl := newTestSyncer(t, "v1.80.0", t.TempDir(), m)
	s.writer = interceptor.NewClient(cl.(client.WithWatch), interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			current := getModule(t, cl, m.Name)
			applyModuleVersion(current, "external", "v2.0.0")
			require.NoError(t, cl.Update(ctx, current))
			return c.Patch(ctx, obj, patch, opts...)
		},
	})

	require.NoError(t, s.createEmbeddedModules(t.Context(), []string{m.Name}))
	after := getModule(t, cl, m.Name)
	assert.Equal(t, "external", after.Spec.PackageRepositoryName)
	assert.Equal(t, "v2.0.0", after.Spec.PackageVersion)
}

func TestSyncCNIConfiguration(t *testing.T) {
	ctx := context.Background()

	cniOnDisk := func(t *testing.T) string {
		t.Helper()

		dir := t.TempDir()
		writeModuleYAML(t, filepath.Join(dir, "021-cni-cilium"), "name: cni-cilium\n")
		writeModuleYAML(t, filepath.Join(dir, "035-cni-flannel"), "name: cni-flannel\n")
		writeModuleYAML(t, filepath.Join(dir, "035-cni-simple-bridge"), "name: cni-simple-bridge\n")

		return dir
	}

	t.Run("the cilium secret goes over the config settings", func(t *testing.T) {
		moduleConfig := testModuleConfig("cni-cilium")
		moduleConfig.Spec.Version = 1
		moduleConfig.Spec.Settings = &v1alpha1.MappedFields{Raw: []byte(`{"logLevel":"Debug","tunnelMode":"VXLAN"}`)}

		secret := testCNISecret("cilium", map[string]string{"cilium": `{"mode":"DirectWithNodeRoutes","masqueradeMode":"Netfilter"}`})

		s, cl := newTestSyncer(t, "v1.80.0", cniOnDisk(t), moduleConfig, secret)
		require.NoError(t, s.sync(ctx))

		module := getModule(t, cl, "cni-cilium")
		require.NotNil(t, module.Spec.Enabled)
		assert.True(t, *module.Spec.Enabled)
		require.NotNil(t, module.Spec.Settings)
		assert.JSONEq(t, `{"logLevel":"Debug","tunnelMode":"Disabled","createNodeRoutes":true,"masqueradeMode":"Netfilter"}`, string(module.Spec.Settings.Raw))

		assert.Empty(t, getCNISecret(t, cl).Annotations, "the secret is never written")
		assert.Nil(t, getModule(t, cl, "cni-flannel").Spec.Enabled, "only the CNI the secret names is touched")
	})

	t.Run("the flannel secret sets the pod network mode", func(t *testing.T) {
		secret := testCNISecret("flannel", map[string]string{"flannel": `{"podNetworkMode":"vxlan"}`})

		s, cl := newTestSyncer(t, "v1.80.0", cniOnDisk(t), testModuleConfig("cni-flannel"), secret)
		require.NoError(t, s.sync(ctx))

		module := getModule(t, cl, "cni-flannel")
		require.NotNil(t, module.Spec.Enabled)
		assert.True(t, *module.Spec.Enabled)
		require.NotNil(t, module.Spec.Settings)
		assert.JSONEq(t, `{"podNetworkMode":"VXLAN"}`, string(module.Spec.Settings.Raw))
	})

	t.Run("the simple-bridge secret only enables the module", func(t *testing.T) {
		s, cl := newTestSyncer(t, "v1.80.0", cniOnDisk(t), testModuleConfig("cni-simple-bridge"), testCNISecret("simple-bridge", nil))
		require.NoError(t, s.sync(ctx))

		module := getModule(t, cl, "cni-simple-bridge")
		require.NotNil(t, module.Spec.Enabled)
		assert.True(t, *module.Spec.Enabled)
		assert.Nil(t, module.Spec.Settings)
	})

	t.Run("an annotated secret fills only the keys the config leaves unset", func(t *testing.T) {
		moduleConfig := testModuleConfig("cni-cilium")
		moduleConfig.Spec.Version = 1
		moduleConfig.Spec.Settings = &v1alpha1.MappedFields{Raw: []byte(`{"tunnelMode":"VXLAN"}`)}

		secret := testCNISecret("cilium", map[string]string{"cilium": `{"mode":"Direct","masqueradeMode":"Netfilter"}`})
		secret.Annotations = map[string]string{cniSourcePriorityAnnotation: "ModuleConfig"}

		s, cl := newTestSyncer(t, "v1.80.0", cniOnDisk(t), moduleConfig, secret)
		require.NoError(t, s.sync(ctx))

		module := getModule(t, cl, "cni-cilium")
		require.NotNil(t, module.Spec.Settings)
		assert.JSONEq(t, `{"tunnelMode":"VXLAN","masqueradeMode":"Netfilter"}`, string(module.Spec.Settings.Raw))
	})

	for _, tc := range []struct {
		name     string
		settings string
		mode     string
		priority string
		delay    time.Duration
		want     string
	}{
		{
			name:     "a recreated Cilium secret preserves the older VXLAN config",
			settings: `{"tunnelMode":"VXLAN"}`,
			mode:     "DirectWithNodeRoutes",
			delay:    time.Hour,
			want:     `{"tunnelMode":"VXLAN","masqueradeMode":"BPF"}`,
		},
		{
			name:     "direct mode from the secret clears stale node routes",
			settings: `{"createNodeRoutes":true}`,
			mode:     "Direct",
			want:     `{"tunnelMode":"Disabled","createNodeRoutes":false,"masqueradeMode":"BPF"}`,
		},
		{
			name:     "without tunnelMode false preserves the inherited DirectWithNodeRoutes mode",
			settings: `{"createNodeRoutes":false}`,
			mode:     "DirectWithNodeRoutes",
			priority: "ModuleConfig",
			want:     `{"tunnelMode":"Disabled","createNodeRoutes":true,"masqueradeMode":"BPF"}`,
		},
		{
			name:     "unset createNodeRoutes inherits node routes from the secret",
			settings: `{"tunnelMode":"Disabled"}`,
			mode:     "DirectWithNodeRoutes",
			priority: "ModuleConfig",
			want:     `{"tunnelMode":"Disabled","createNodeRoutes":true,"masqueradeMode":"BPF"}`,
		},
		{
			name:     "explicit routes override an inherited VXLAN mode",
			settings: `{"createNodeRoutes":true}`,
			mode:     "VXLAN",
			priority: "ModuleConfig",
			want:     `{"tunnelMode":"Disabled","createNodeRoutes":true,"masqueradeMode":"BPF"}`,
		},
		{
			name:     "explicit VXLAN wins over routes from the secret",
			settings: `{"tunnelMode":"VXLAN"}`,
			mode:     "DirectWithNodeRoutes",
			priority: "ModuleConfig",
			want:     `{"tunnelMode":"VXLAN","masqueradeMode":"BPF"}`,
		},
		{
			name:     "explicit direct mode without routes stays direct",
			settings: `{"tunnelMode":"Disabled","createNodeRoutes":false}`,
			mode:     "DirectWithNodeRoutes",
			priority: "ModuleConfig",
			want:     `{"tunnelMode":"Disabled","createNodeRoutes":false,"masqueradeMode":"BPF"}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mc := testModuleConfig("cni-cilium")
			mc.CreationTimestamp = metav1.NewTime(time.Unix(1000, 0))
			mc.Spec.Enabled = new(true)
			mc.Spec.Version = 1
			mc.Spec.Settings = &v1alpha1.MappedFields{Raw: []byte(tc.settings)}
			secret := testCNISecret("cilium", map[string]string{"cilium": `{"mode":"` + tc.mode + `"}`})
			secret.CreationTimestamp = metav1.NewTime(mc.CreationTimestamp.Add(tc.delay))
			if tc.priority != "" {
				secret.Annotations = map[string]string{cniSourcePriorityAnnotation: tc.priority}
			}

			s, cl := newTestSyncer(t, "v1.80.0", cniOnDisk(t), mc, secret)
			require.NoError(t, s.sync(ctx))
			module := getModule(t, cl, mc.Name)
			require.NotNil(t, module.Spec.Settings)
			assert.JSONEq(t, tc.want, string(module.Spec.Settings.Raw))
		})
	}

	for _, tc := range []struct {
		name     string
		delay    time.Duration
		priority string
		want     string
	}{
		{"at ten minutes the secret still wins", 10 * time.Minute, "", "VXLAN"},
		{"a recreated secret yields to the older config", 10*time.Minute + time.Second, "", "HostGW"},
		{"explicit secret priority overrides age", time.Hour, "Secret", "VXLAN"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mc := testModuleConfig("cni-flannel")
			mc.CreationTimestamp = metav1.NewTime(time.Unix(1000, 0))
			mc.Spec.Enabled = new(true)
			mc.Spec.Version = 1
			mc.Spec.Settings = &v1alpha1.MappedFields{Raw: []byte(`{"podNetworkMode":"HostGW"}`)}
			secret := testCNISecret("flannel", map[string]string{"flannel": `{"podNetworkMode":"vxlan"}`})
			secret.CreationTimestamp = metav1.NewTime(mc.CreationTimestamp.Add(tc.delay))
			if tc.priority != "" {
				secret.Annotations = map[string]string{cniSourcePriorityAnnotation: tc.priority}
			}

			s, cl := newTestSyncer(t, "v1.80.0", cniOnDisk(t), mc, secret)
			require.NoError(t, s.sync(ctx))
			assert.Equal(t, tc.want, getModule(t, cl, mc.Name).Spec.Settings.GetMap()["podNetworkMode"])
		})
	}

	for _, migrated := range []bool{false, true} {
		name := "explicit Flannel config prevents implicit Cilium enablement"
		if migrated {
			name = "migrated Flannel module takes precedence over its stale config"
		}

		t.Run(name, func(t *testing.T) {
			cilium := testModuleConfig("cni-cilium")
			cilium.Spec.Version = 1
			cilium.Spec.Settings = &v1alpha1.MappedFields{Raw: []byte(`{"debugLogging":false}`)}
			flannel := testModuleConfig("cni-flannel")
			flannel.Spec.Enabled = new(!migrated)
			secret := testCNISecret("cilium", map[string]string{"cilium": `{"mode":"VXLAN"}`})
			objects := []client.Object{cilium, flannel, secret}
			if migrated {
				flannel.Annotations = map[string]string{v1alpha1.ModuleConfigAnnotationMigrated: "true"}
				objects = append(objects, &v1beta1.Module{
					ObjectMeta: metav1.ObjectMeta{Name: flannel.Name},
					Spec: v1beta1.ModuleSpec{
						PackageRepositoryName: repositoryNameEmbedded,
						PackageVersion:        v1beta1.EmbeddedModuleVersion,
						Enabled:               new(true),
					},
				})
			}

			s, cl := newTestSyncer(t, "v1.80.0", cniOnDisk(t), objects...)
			require.NoError(t, s.sync(ctx))
			assert.Nil(t, getModule(t, cl, cilium.Name).Spec.Enabled)
			assert.Equal(t, new(true), getModule(t, cl, flannel.Name).Spec.Enabled)
		})
	}

	t.Run("two explicitly enabled CNIs stay enabled during migration", func(t *testing.T) {
		cilium := testModuleConfig("cni-cilium")
		cilium.Spec.Enabled = new(true)
		flannel := testModuleConfig("cni-flannel")
		flannel.Spec.Enabled = new(true)
		secret := testCNISecret("cilium", map[string]string{"cilium": `{"mode":"VXLAN"}`})

		s, cl := newTestSyncer(t, "v1.80.0", cniOnDisk(t), cilium, flannel, secret)
		require.NoError(t, s.sync(ctx))
		assert.Equal(t, new(true), getModule(t, cl, cilium.Name).Spec.Enabled)
		assert.Equal(t, new(true), getModule(t, cl, flannel.Name).Spec.Enabled)
	})

	t.Run("a migrated config carries the secret no more", func(t *testing.T) {
		existing := &v1beta1.Module{
			ObjectMeta: metav1.ObjectMeta{Name: "cni-flannel"},
			Spec: v1beta1.ModuleSpec{
				PackageRepositoryName: repositoryNameEmbedded,
				PackageVersion:        v1beta1.EmbeddedModuleVersion,
				Settings:              &v1alpha1.MappedFields{Raw: []byte(`{"podNetworkMode":"HostGW"}`)},
			},
		}

		moduleConfig := testModuleConfig("cni-flannel")
		moduleConfig.Annotations = map[string]string{v1alpha1.ModuleConfigAnnotationMigrated: "true"}

		secret := testCNISecret("flannel", map[string]string{"flannel": `{"podNetworkMode":"vxlan"}`})

		s, cl := newTestSyncer(t, "v1.80.0", cniOnDisk(t), existing, moduleConfig, secret)
		require.NoError(t, s.sync(ctx))

		assert.Equal(t, existing.Spec, getModule(t, cl, "cni-flannel").Spec, "the module is the source once the config is migrated")
	})

	t.Run("a CNI with no config carries no secret", func(t *testing.T) {
		secret := testCNISecret("flannel", map[string]string{"flannel": `{"podNetworkMode":"vxlan"}`})

		s, cl := newTestSyncer(t, "v1.80.0", cniOnDisk(t), secret)
		require.NoError(t, s.sync(ctx))

		module := getModule(t, cl, "cni-flannel")
		assert.Nil(t, module.Spec.Enabled)
		assert.Nil(t, module.Spec.Settings)
	})

	t.Run("an explicitly disabled module stays disabled", func(t *testing.T) {
		disabled := false
		moduleConfig := testModuleConfig("cni-cilium")
		moduleConfig.Spec.Enabled = &disabled

		secret := testCNISecret("cilium", map[string]string{"cilium": `{"mode":"VXLAN"}`})

		s, cl := newTestSyncer(t, "v1.80.0", cniOnDisk(t), moduleConfig, secret)
		require.NoError(t, s.sync(ctx))

		module := getModule(t, cl, "cni-cilium")
		require.NotNil(t, module.Spec.Enabled)
		assert.False(t, *module.Spec.Enabled)
		require.NotNil(t, module.Spec.Settings)
		assert.JSONEq(t, `{"tunnelMode":"VXLAN","masqueradeMode":"BPF"}`, string(module.Spec.Settings.Raw))
	})

	t.Run("an unreadable secret is skipped, the config is still migrated", func(t *testing.T) {
		moduleConfig := testModuleConfig("cni-cilium")
		moduleConfig.Spec.Version = 1
		moduleConfig.Spec.Settings = &v1alpha1.MappedFields{Raw: []byte(`{"logLevel":"Debug"}`)}

		secret := testCNISecret("cilium", map[string]string{"cilium": `{broken`})

		s, cl := newTestSyncer(t, "v1.80.0", cniOnDisk(t), moduleConfig, secret)
		require.NoError(t, s.sync(ctx))

		module := getModule(t, cl, "cni-cilium")
		assert.Nil(t, module.Spec.Enabled)
		require.NotNil(t, module.Spec.Settings)
		assert.JSONEq(t, `{"logLevel":"Debug"}`, string(module.Spec.Settings.Raw))
	})
}

// testCNISecret builds the CNI secret naming the CNI, with the given keys.
func testCNISecret(cni string, keys map[string]string) *corev1.Secret {
	data := map[string][]byte{"cni": []byte(cni)}
	for key, value := range keys {
		data[key] = []byte(value)
	}

	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: cniSecretNamespace, Name: cniSecretName},
		Data:       data,
	}
}

// getCNISecret reads the CNI secret back from the client.
func getCNISecret(t *testing.T, cl client.Client) *corev1.Secret {
	t.Helper()

	secret := new(corev1.Secret)
	require.NoError(t, cl.Get(context.Background(), client.ObjectKey{Namespace: cniSecretNamespace, Name: cniSecretName}, secret))

	return secret
}
