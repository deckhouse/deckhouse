// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package pkgsync

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/app"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1beta1"
	"github.com/deckhouse/deckhouse/go_lib/dependency"
	"github.com/deckhouse/deckhouse/go_lib/project"
	"github.com/deckhouse/deckhouse/pkg/log"
)

// newTestSyncer builds a syncer whose global hooks dir holds no schemas, so the global version
// it writes carries none either and only the embedded dir and the objects under test are asserted on.
func newTestSyncer(t *testing.T, version, embeddedDir string, objects ...client.Object) (*syncer, client.Client) {
	t.Helper()

	return newTestSyncerWithGlobal(t, version, embeddedDir, t.TempDir(), objects...)
}

// newTestSyncerWithGlobal builds a syncer over both dirs, for the tests that drive the global module.
func newTestSyncerWithGlobal(t *testing.T, version, embeddedDir, globalDir string, objects ...client.Object) (*syncer, client.Client) {
	t.Helper()

	// the module pass is gated off by default, and these tests drive it
	t.Setenv(app.EnvEnableModuleV2, "true")

	setDeckhouseVersion(t, version)

	sc, err := project.Scheme()
	require.NoError(t, err)

	cl := fake.NewClientBuilder().
		WithScheme(sc).
		WithStatusSubresource(&v1alpha1.ModulePackageVersion{}, &v1alpha1.ModulePackage{}, &v1beta1.Module{}).
		WithObjects(objects...).
		Build()

	syncer := newSyncer(cl, cl, dependency.NewMockedContainer(), nil, log.NewNop())
	syncer.embeddedModulesDir, syncer.globalHooksDir = embeddedDir, globalDir

	return syncer, cl
}

// setDeckhouseVersion names the version the packages of the image are named after. The syncer reads
// it off the app globals, so it is put back afterwards; no test in this package runs in parallel.
func setDeckhouseVersion(t *testing.T, version string) {
	t.Helper()

	previous := app.Version
	app.SetDeckhouseVersion(version)

	t.Cleanup(func() { app.SetDeckhouseVersion(previous) })
}

// writeLegacyOpenAPI writes the openapi files under the legacy config-values.yaml name the
// global hooks dir still uses.
func writeLegacyOpenAPI(t *testing.T, dir, settings, values string) {
	t.Helper()
	openAPIDir := filepath.Join(dir, "openapi")
	require.NoError(t, os.MkdirAll(openAPIDir, 0o755))
	if settings != "" {
		require.NoError(t, os.WriteFile(filepath.Join(openAPIDir, "config-values.yaml"), []byte(settings), 0o644))
	}
	if values != "" {
		require.NoError(t, os.WriteFile(filepath.Join(openAPIDir, "values.yaml"), []byte(values), 0o644))
	}
}

func writeModuleYAML(t *testing.T, dir, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "module.yaml"), []byte(content), 0o644))
}

func writePackageYAML(t *testing.T, dir, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "package.yaml"), []byte(content), 0o644))
}

func writeOpenAPI(t *testing.T, dir, settings, values string) {
	t.Helper()
	openAPIDir := filepath.Join(dir, "openapi")
	require.NoError(t, os.MkdirAll(openAPIDir, 0o755))
	if settings != "" {
		require.NoError(t, os.WriteFile(filepath.Join(openAPIDir, "settings.yaml"), []byte(settings), 0o644))
	}
	if values != "" {
		require.NoError(t, os.WriteFile(filepath.Join(openAPIDir, "values.yaml"), []byte(values), 0o644))
	}
}

// writeConversions writes the settings conversion files, file name to content, under dir/openapi/conversions.
func writeConversions(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	conversionsDir := filepath.Join(dir, "openapi", "conversions")
	require.NoError(t, os.MkdirAll(conversionsDir, 0o755))
	for name, content := range files {
		require.NoError(t, os.WriteFile(filepath.Join(conversionsDir, name), []byte(content), 0o644))
	}
}

func testModuleSource(name, repo string) *v1alpha1.ModuleSource {
	return &v1alpha1.ModuleSource{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: v1alpha1.ModuleSourceSpec{
			Registry: v1alpha1.ModuleSourceSpecRegistry{
				Scheme:    "HTTPS",
				Repo:      repo,
				DockerCFG: "ZG9ja2VyY2Zn",
				CA:        "test-ca",
			},
		},
	}
}

func testModuleRelease(module, source, version, phase string) *v1alpha1.ModuleRelease {
	return &v1alpha1.ModuleRelease{
		ObjectMeta: metav1.ObjectMeta{
			Name:   module + "-v" + version,
			Labels: map[string]string{"source": source},
		},
		Spec:   v1alpha1.ModuleReleaseSpec{ModuleName: module, Version: version},
		Status: v1alpha1.ModuleReleaseStatus{Phase: phase},
	}
}

func listModulePackageVersionNames(t *testing.T, cl client.Client) []string {
	t.Helper()

	list := new(v1alpha1.ModulePackageVersionList)
	require.NoError(t, cl.List(context.Background(), list))

	names := make([]string, 0, len(list.Items))
	for _, item := range list.Items {
		names = append(names, item.Name)
	}

	return names
}

func listModulePackageNames(t *testing.T, cl client.Client) []string {
	t.Helper()

	list := new(v1alpha1.ModulePackageList)
	require.NoError(t, cl.List(context.Background(), list))

	names := make([]string, 0, len(list.Items))
	for _, item := range list.Items {
		names = append(names, item.Name)
	}

	return names
}

// listModulePackageVersionNamesExceptGlobal lists every version except the global module's, whose name carries
// the running Deckhouse version and so is matched by prefix. Every sync writes that one, so a
// test about the embedded modules dir or the releases drops it to keep asserting only on its
// own producer; TestSyncGlobalModulePackageVersion covers it directly.
func listModulePackageVersionNamesExceptGlobal(t *testing.T, cl client.Client) []string {
	t.Helper()

	return slices.DeleteFunc(listModulePackageVersionNames(t, cl), func(name string) bool {
		return name == repositoryNameEmbedded+"-"+packageNameGlobal
	})
}

// listModulePackageNamesExceptGlobal is listModulePackageVersionNamesExceptGlobal for the catalog entries.
func listModulePackageNamesExceptGlobal(t *testing.T, cl client.Client) []string {
	t.Helper()

	return slices.DeleteFunc(listModulePackageNames(t, cl), func(name string) bool {
		return name == packageNameGlobal
	})
}

func getModulePackageVersion(t *testing.T, cl client.Client, name string) *v1alpha1.ModulePackageVersion {
	t.Helper()

	mpv := new(v1alpha1.ModulePackageVersion)
	require.NoError(t, cl.Get(context.Background(), client.ObjectKey{Name: name}, mpv))

	return mpv
}

func getPackageRepository(t *testing.T, cl client.Client, name string) *v1alpha1.PackageRepository {
	t.Helper()

	repo := new(v1alpha1.PackageRepository)
	require.NoError(t, cl.Get(context.Background(), client.ObjectKey{Name: name}, repo))

	return repo
}

func listPackageRepositoryNames(t *testing.T, cl client.Client) []string {
	t.Helper()

	list := new(v1alpha1.PackageRepositoryList)
	require.NoError(t, cl.List(context.Background(), list))

	names := make([]string, 0, len(list.Items))
	for _, item := range list.Items {
		names = append(names, item.Name)
	}

	return names
}

func TestPackageRepositoryNameForModuleSource(t *testing.T) {
	cases := []struct {
		source string
		want   string
	}{
		{source: "deckhouse", want: "deckhouse-modules"},
		{source: "example", want: "example"},
		{source: "deckhouse-prod", want: "deckhouse-prod"},
		{source: "", want: ""},
	}

	for _, c := range cases {
		assert.Equal(t, c.want, packageRepositoryNameForModuleSource(c.source), c.source)
	}
}

func TestSyncIsIdempotent(t *testing.T) {
	ctx := context.Background()

	dir := t.TempDir()
	writeModuleYAML(t, filepath.Join(dir, "900-echo"), "name: echo\nstage: General Availability\n")

	s, cl := newTestSyncer(t, "v1.80.0", dir,
		testModuleSource("external", "registry.example.io/external"),
		testModuleRelease("parca", "deckhouse", "1.4.3", v1alpha1.ModuleReleasePhaseDeployed),
		testModuleRelease("console", "deckhouse", "1.60.1", v1alpha1.ModuleReleasePhasePending),
	)

	require.NoError(t, s.sync(ctx))

	versions := make(map[string]string)
	for _, name := range listModulePackageVersionNames(t, cl) {
		versions[name] = getModulePackageVersion(t, cl, name).ResourceVersion
	}
	require.Len(t, versions, 4, "two releases, one embedded module and the global one")
	repositoryRV := getPackageRepository(t, cl, "external").ResourceVersion

	require.NoError(t, s.sync(ctx))

	assert.Len(t, listModulePackageVersionNames(t, cl), 4)
	for name, rv := range versions {
		assert.Equal(t, rv, getModulePackageVersion(t, cl, name).ResourceVersion, name)
	}
	assert.Equal(t, repositoryRV, getPackageRepository(t, cl, "external").ResourceVersion)
}

// TestSyncTrace checks that each pass appears under its caller in the startup trace.
func TestSyncTrace(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))
	t.Cleanup(func() { otel.SetTracerProvider(previous) })

	s, _ := newTestSyncer(t, "v1.80.0", t.TempDir())
	ctx, parent := otel.Tracer("test").Start(t.Context(), "Controller.Start")
	err := s.sync(ctx)
	parent.End()
	require.NoError(t, err)

	spans := make(map[string]sdktrace.ReadOnlySpan)
	for _, span := range recorder.Ended() {
		spans[span.Name()] = span
	}

	for caller, children := range map[string][]string{
		"Controller.Start":          {"PackageSync"},
		"PackageSync":               {"SyncPackageRepositories", "SyncModulePackageVersions", "SyncModules"},
		"SyncModulePackageVersions": {"SyncModulePackageVersionsFromFS", "SyncModulePackageVersionsFromModuleReleases", "SyncGlobalModulePackageVersion"},
		"SyncEmbeddedModules":       {"CreateEmbeddedModules", "DropStaleEmbeddedModules"},
		"SyncModules": {"DeleteUnresolvableModules", "SyncDeployedModules", "SyncEmbeddedModules",
			"SyncGlobalModule", "SyncDevModules", "SyncModuleConfigs", "DropLegacyConditions"},
	} {
		require.Contains(t, spans, caller)
		for _, child := range children {
			require.Contains(t, spans, child)
			assert.Equal(t, spans[caller].SpanContext().SpanID(), spans[child].Parent().SpanID(), child)
		}
	}
}

// TestEmbeddedRestartReads ensures a warm restart reads each collection once regardless of module count.
func TestEmbeddedRestartReads(t *testing.T) {
	dir := t.TempDir()
	names := []string{"echo", "bravo"}
	for _, name := range names {
		writeModuleYAML(t, filepath.Join(dir, "900-"+name), "name: "+name+"\nstage: General Availability\n")
	}
	s, cl := newTestSyncer(t, "v1.80.0", dir)
	require.NoError(t, s.sync(t.Context()))

	var lists []reflect.Type
	s.reader = interceptor.NewClient(cl.(client.WithWatch), interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			t.Errorf("unexpected GET %T %s", obj, key.Name)
			return c.Get(ctx, key, obj, opts...)
		},
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			lists = append(lists, reflect.TypeOf(list))
			if _, ok := list.(*v1alpha1.ModulePackageVersionList); ok {
				options := (&client.ListOptions{}).ApplyOptions(opts)
				require.NotNil(t, options.LabelSelector)
				assert.Equal(t, v1alpha1.PackageLabelRepository+"=embedded", options.LabelSelector.String())
			}
			return c.List(ctx, list, opts...)
		},
	})

	require.NoError(t, s.createEmbeddedModules(t.Context(), names))
	require.NoError(t, s.syncModulePackageVersionsFromFS(t.Context(), nil))
	assert.ElementsMatch(t, []reflect.Type{
		reflect.TypeFor[*v1beta1.ModuleList](), reflect.TypeFor[*v1alpha1.ModulePackageList](), reflect.TypeFor[*v1alpha1.ModulePackageVersionList](),
	}, lists)
}
