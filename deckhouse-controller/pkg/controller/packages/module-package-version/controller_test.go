/*
Copyright 2025 Flant JSC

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

package modulepackageversion

import (
	"context"
	"fmt"
	"testing"
	"time"

	crv1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metautils "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/event"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/registry"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1beta1"
	moduletypes "github.com/deckhouse/deckhouse/deckhouse-controller/pkg/controller/moduleloader/types"
	"github.com/deckhouse/deckhouse/go_lib/dependency"
	"github.com/deckhouse/deckhouse/go_lib/project"
	"github.com/deckhouse/deckhouse/pkg/log"
	"github.com/deckhouse/deckhouse/testing/controller/reconcilertest"
)

func TestControllerTestSuite(t *testing.T) {
	suite.Run(t, new(ControllerTestSuite))
}

type ControllerTestSuite struct {
	reconcilertest.Suite

	ctr *reconciler
}

func (suite *ControllerTestSuite) SetupSuite() {
	suite.Init(reconcilertest.Config{
		StatusSubresources: []client.Object{&v1alpha1.ModulePackageVersion{}},
		SnapshotKinds: []schema.GroupVersionKind{
			v1alpha1.SchemeGroupVersion.WithKind("ModulePackageVersion"),
			v1alpha1.SchemeGroupVersion.WithKind("PackageRepository"),
		},
		GoldenMode:    reconcilertest.PerDocument,
		SeedViaCreate: true,
	})
}

func (suite *ControllerTestSuite) SetupSubTest() {
	reconcilertest.RespondHTTPOK()
}

type reconcilerOption func(*reconciler)

func withDependencyContainer(dc dependency.Container) reconcilerOption {
	return func(r *reconciler) {
		r.dc = dc
		r.registry = registry.NewService(dc, log.NewNop())
	}
}

func newReconciler(cl client.Client, dc dependency.Container) *reconciler {
	return &reconciler{
		client:   cl,
		logger:   log.NewNop(),
		dc:       dc,
		registry: registry.NewService(dc, log.NewNop()),
	}
}

func (suite *ControllerTestSuite) setupController(filename string, options ...reconcilerOption) {
	suite.Seed(filename)
	suite.ctr = newReconciler(suite.Client(), dependency.NewDependencyContainer())

	for _, opt := range options {
		opt(suite.ctr)
	}
}

// setupFakeController builds a reconciler and a seeded client for standalone
// (non-suite) tests, reusing the framework's fixture decoding.
func setupFakeController(t *testing.T, filename string) (*reconciler, client.Client) {
	t.Helper()

	sc, err := project.Scheme()
	require.NoError(t, err)

	raw, err := reconcilertest.LoadFixture("./testdata", filename)
	require.NoError(t, err)

	objs, err := reconcilertest.Decode(sc, raw)
	require.NoError(t, err)

	cl := fake.NewClientBuilder().
		WithScheme(sc).
		WithStatusSubresource(&v1alpha1.ModulePackageVersion{}).
		Build()
	for _, obj := range objs {
		require.NoError(t, cl.Create(context.TODO(), obj))
	}

	return newReconciler(cl, dependency.NewDependencyContainer()), cl
}

const testModuleV2YAML = `name: test-module
descriptions:
  en: Test module
disable:
  confirmation: true
  messages:
    ru: "RU disable message"
    en: "EN disable message"
stage: GA
type: Module
version: "1.0.0"
versionCompatibilityRules:
  upgrade:
    step:
      minor: 2
  downgrade:
    step:
      patches: -1
`

func (suite *ControllerTestSuite) TestReconcile() {
	ctx := context.Background()

	dependency.TestDC.CRClient.ImageMock.Return(reconcilertest.Image(nil), nil)

	suite.Run("resource not found", func() {
		suite.setupController("resource-not-found.yaml")
		_, err := suite.ctr.Reconcile(ctx, suite.Request("non-existent-mpv", ""))
		require.NoError(suite.T(), err)
	})

	suite.Run("successful reconcile with v2 package metadata", func() {
		dc := dependency.NewMockedContainer()
		dc.CRClient.ImageMock.Return(reconcilertest.Image(map[string]string{
			"package.yaml":          testModuleV2YAML,
			"version.json":          `{"version": "1.0.0"}`,
			"changelog.yaml":        "features:\n- Added new feature\nfixes:\n- Fixed a bug\n",
			"openapi/settings.yaml": "type: object\nproperties:\n  logLevel:\n    type: string\n",
			"openapi/values.yaml":   "type: object\nproperties:\n  internal:\n    type: object\n",
		}), nil)
		dc.CRClient.DigestMock.Return("sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", nil)

		suite.setupController("successful-reconcile-v2.yaml", withDependencyContainer(dc))

		mpv := suite.getModulePackageVersion("deckhouse-test-module-v1.0.0")
		_, err := suite.ctr.Reconcile(ctx, suite.Request(mpv.Name, ""))
		require.NoError(suite.T(), err)
	})

	suite.Run("successful reconcile with legacy module metadata", func() {
		dc := dependency.NewMockedContainer()
		dc.CRClient.ImageMock.Return(reconcilertest.Image(map[string]string{
			"module.yaml": `name: test-module
descriptions:
  en: Legacy test module
stage: Sandbox
requirements:
  deckhouse: ">= 1.60"
  kubernetes: ">= 1.27"
disable:
  confirmation: true
  message: "Fallback disable message"
  messages:
    ru: "RU disable message"
`,
			"version.json":               `{"version": "1.0.0"}`,
			"changelog.yml":              "features:\n  General:\n    - Legacy feature\n",
			"openapi/config-values.yaml": "type: object\nproperties:\n  legacyOption:\n    type: boolean\n",
		}), nil)
		dc.CRClient.DigestMock.Return("sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", nil)

		suite.setupController("successful-reconcile-legacy.yaml", withDependencyContainer(dc))

		mpv := suite.getModulePackageVersion("deckhouse-test-module-v1.0.0")
		_, err := suite.ctr.Reconcile(ctx, suite.Request(mpv.Name, ""))
		require.NoError(suite.T(), err)
	})

	suite.Run("legacy module from old registry", func() {
		dc := dependency.NewMockedContainer()
		dc.CRClient.ImageMock.Return(reconcilertest.Image(map[string]string{
			"module.yaml": `name: test-module
descriptions:
  en: Legacy module from old registry
stage: Sandbox
`,
			"version.json": `{"version": "1.0.0"}`,
		}), nil)
		dc.CRClient.DigestMock.Return("sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", nil)

		suite.setupController("release-path-segment.yaml", withDependencyContainer(dc))

		mpv := suite.getModulePackageVersion("deckhouse-test-module-v1.0.0")
		_, err := suite.ctr.Reconcile(ctx, suite.Request(mpv.Name, ""))
		require.NoError(suite.T(), err)
	})

	suite.Run("registry error reconcile", func() {
		dc := dependency.NewMockedContainer()
		dc.CRClient.ImageMock.Return(nil, fmt.Errorf("registry error"))

		suite.setupController("registry-error-reconcile.yaml", withDependencyContainer(dc))

		mpv := suite.getModulePackageVersion("deckhouse-test-module-v1.0.0")
		_, err := suite.ctr.Reconcile(ctx, suite.Request(mpv.Name, ""))
		require.Error(suite.T(), err)
	})

	suite.Run("broken schema fails the promotion", func() {
		dc := dependency.NewMockedContainer()
		dc.CRClient.ImageMock.Return(reconcilertest.Image(map[string]string{
			"package.yaml":          testModuleV2YAML,
			"version.json":          `{"version": "1.0.0"}`,
			"openapi/settings.yaml": "{broken",
		}), nil)

		suite.setupController("broken-schema-reconcile.yaml", withDependencyContainer(dc))

		mpv := suite.getModulePackageVersion("deckhouse-test-module-v1.0.0")
		_, err := suite.ctr.Reconcile(ctx, suite.Request(mpv.Name, ""))
		require.Error(suite.T(), err)
	})

	suite.Run("non-draft resource skip", func() {
		suite.setupController("non-draft-resource.yaml")
		mpv := suite.getModulePackageVersion("deckhouse-test-module-v1.0.0")
		_, err := suite.ctr.Reconcile(ctx, suite.Request(mpv.Name, ""))
		require.NoError(suite.T(), err)
	})
}

func (suite *ControllerTestSuite) getModulePackageVersion(name string) *v1alpha1.ModulePackageVersion {
	var mpv v1alpha1.ModulePackageVersion
	err := suite.Client().Get(context.TODO(), client.ObjectKey{Name: name}, &mpv)
	require.NoError(suite.T(), err)
	return &mpv
}

// TestMissingDefinition checks that incomplete versions stay in draft until a corrected image is available.
func TestMissingDefinition(t *testing.T) {
	for _, tc := range []struct {
		name      string
		fixture   string
		corrected map[string]string
	}{
		{"legacy", "release-path-segment.yaml", map[string]string{"module.yaml": "name: test-module\n"}},
		{"v2", "successful-reconcile-v2.yaml", map[string]string{"package.yaml": testModuleV2YAML}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			c, cl := setupFakeController(t, tc.fixture)
			dc := dependency.NewMockedContainer()
			withDependencyContainer(dc)(c)
			dc.CRClient.ImageMock.Return(reconcilertest.Image(map[string]string{
				"version.json":   `{"version":"1.0.0"}`,
				"changelog.yaml": "fixes: []\n",
			}), nil)

			req := ctrl.Request{NamespacedName: client.ObjectKey{Name: "deckhouse-test-module-v1.0.0"}}
			result, err := c.Reconcile(ctx, req)
			require.NoError(t, err)
			require.Equal(t, 6*time.Hour, result.RequeueAfter)

			mpv := new(v1alpha1.ModulePackageVersion)
			require.NoError(t, cl.Get(ctx, req.NamespacedName, mpv))
			require.True(t, mpv.IsDraft())
			require.Nil(t, mpv.Status.PackageMetadata)
			cond := metautils.FindStatusCondition(mpv.Status.Conditions, v1alpha1.ModulePackageVersionConditionTypeMetadataLoaded)
			require.NotNil(t, cond)
			require.Equal(t, metav1.ConditionFalse, cond.Status)
			require.Equal(t, "DefinitionMissing", cond.Reason)

			repo := new(v1alpha1.PackageRepository)
			require.NoError(t, cl.Get(ctx, client.ObjectKey{Name: mpv.Spec.PackageRepositoryName}, repo))
			repo.Spec.ScanInterval = &metav1.Duration{Duration: time.Hour}
			require.NoError(t, cl.Update(ctx, repo))

			rv := mpv.ResourceVersion
			retry, err := c.Reconcile(ctx, req)
			require.NoError(t, err)
			require.Equal(t, time.Hour, retry.RequeueAfter)
			require.NoError(t, cl.Get(ctx, req.NamespacedName, mpv))
			require.Equal(t, rv, mpv.ResourceVersion)

			dc.CRClient.ImageMock.Return(reconcilertest.Image(tc.corrected), nil)
			dc.CRClient.DigestMock.Return("sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", nil)
			result, err = c.Reconcile(ctx, req)
			require.NoError(t, err)
			require.Zero(t, result)
			require.NoError(t, cl.Get(ctx, req.NamespacedName, mpv))
			require.False(t, mpv.IsDraft())
			require.NotNil(t, mpv.Status.PackageMetadata)
			require.True(t, metautils.IsStatusConditionTrue(mpv.Status.Conditions, v1alpha1.ModulePackageVersionConditionTypeMetadataLoaded))
		})
	}
}

// TestShouldReconcileVersion checks that only the missing-definition status notification is skipped.
func TestShouldReconcileVersion(t *testing.T) {
	before := new(v1alpha1.ModulePackageVersion)
	before.Labels = map[string]string{v1alpha1.PackageLabelDraft: "true"}
	missing := before.DeepCopy()
	missing.Status.Conditions = []metav1.Condition{{
		Type:   v1alpha1.ModulePackageVersionConditionTypeMetadataLoaded,
		Status: metav1.ConditionFalse,
		Reason: v1alpha1.ModulePackageVersionConditionReasonDefinitionMissing,
	}}

	require.False(t, shouldReconcileVersion(event.UpdateEvent{ObjectOld: before, ObjectNew: missing}))
	require.True(t, shouldReconcileVersion(event.UpdateEvent{ObjectOld: missing, ObjectNew: missing}))

	for name, change := range map[string]func(*v1alpha1.ModulePackageVersion){
		"generation": func(v *v1alpha1.ModulePackageVersion) {
			v.Generation++
			v.Status.Conditions[0].ObservedGeneration = v.Generation
		},
		"deletion": func(v *v1alpha1.ModulePackageVersion) {
			now := metav1.Now()
			v.DeletionTimestamp = &now
		},
		"label":       func(v *v1alpha1.ModulePackageVersion) { v.Labels["updated"] = "true" },
		"annotation":  func(v *v1alpha1.ModulePackageVersion) { v.Annotations = map[string]string{"refresh": "true"} },
		"finalizer":   func(v *v1alpha1.ModulePackageVersion) { v.Finalizers = []string{"example.com/test"} },
		"replacement": func(v *v1alpha1.ModulePackageVersion) { v.UID = "new" },
	} {
		t.Run(name, func(t *testing.T) {
			next := missing.DeepCopy()
			change(next)
			require.True(t, shouldReconcileVersion(event.UpdateEvent{ObjectOld: before, ObjectNew: next}))
		})
	}
}

func TestDeleteBlockedWhileUsed(t *testing.T) {
	ctx := context.Background()
	ctr, kubeClient := setupFakeController(t, "delete-with-used-by.yaml")

	mpvName := "deckhouse-test-module-v1.0.0"

	// First reconcile adds the finalizer
	_, err := ctr.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKey{Name: mpvName}})
	require.NoError(t, err)

	// Trigger deletion (fake client sets DeletionTimestamp because finalizer exists)
	var mpv v1alpha1.ModulePackageVersion
	require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Name: mpvName}, &mpv))
	require.NoError(t, kubeClient.Delete(ctx, &mpv))

	// Reconcile should block deletion because the version is still used
	result, err := ctr.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKey{Name: mpvName}})
	require.NoError(t, err)
	assert.Equal(t, 15*time.Second, result.RequeueAfter, "should requeue while the version is used")

	// Verify finalizer is still present (object not deleted)
	var updated v1alpha1.ModulePackageVersion
	require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Name: mpvName}, &updated))
	assert.Contains(t, updated.Finalizers, v1alpha1.ModulePackageVersionFinalizer)
}

func TestDeleteSucceedsWhenUnused(t *testing.T) {
	ctx := context.Background()
	ctr, kubeClient := setupFakeController(t, "delete-unused.yaml")

	mpvName := "deckhouse-test-module-v1.0.0"

	// First reconcile adds the finalizer
	_, err := ctr.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKey{Name: mpvName}})
	require.NoError(t, err)

	// Trigger deletion
	var mpv v1alpha1.ModulePackageVersion
	require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Name: mpvName}, &mpv))
	require.NoError(t, kubeClient.Delete(ctx, &mpv))

	// Reconcile should remove finalizer because the version is unused
	result, err := ctr.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKey{Name: mpvName}})
	require.NoError(t, err)
	assert.Zero(t, result.RequeueAfter, "should not requeue when unused")

	// Object should be fully deleted (finalizer removed, fake client garbage-collected it)
	var updated v1alpha1.ModulePackageVersion
	err = kubeClient.Get(ctx, client.ObjectKey{Name: mpvName}, &updated)
	assert.True(t, apierrors.IsNotFound(err), "object should be deleted after finalizer removal")
}

func TestSetFromModuleDefinitionMapsLegacyAccessibilityToLicensing(t *testing.T) {
	mpv := new(v1alpha1.ModulePackageVersion)
	def := &moduletypes.Definition{
		Accessibility: &moduletypes.ModuleAccessibility{
			Editions: map[string]moduletypes.ModuleEdition{
				"_default": {
					Available:        true,
					EnabledInBundles: []string{"Default"},
				},
				"ee": {
					Available:        false,
					EnabledInBundles: []string{"Minimal", "Managed"},
				},
			},
		},
	}

	setFromModuleDefinition(mpv, def)

	require.NotNil(t, mpv.Status.PackageMetadata)
	require.NotNil(t, mpv.Status.PackageMetadata.Licensing)
	assert.True(t, mpv.Status.PackageMetadata.Licensing.Editions["_default"].Available)
	assert.Equal(t, []string{"Default"}, mpv.Status.PackageMetadata.Licensing.Editions["_default"].EnabledInBundles)
	assert.False(t, mpv.Status.PackageMetadata.Licensing.Editions["ee"].Available)
	assert.Equal(t, []string{"Minimal", "Managed"}, mpv.Status.PackageMetadata.Licensing.Editions["ee"].EnabledInBundles)
}

func TestLegacyDisableOptionsToCR(t *testing.T) {
	t.Run("nil and empty options yield nil", func(t *testing.T) {
		assert.Nil(t, legacyDisableOptionsToCR(nil))
		assert.Nil(t, legacyDisableOptionsToCR(&v1alpha1.ModuleDisableOptions{}))
	})

	t.Run("confirmation survives without messages", func(t *testing.T) {
		opts := legacyDisableOptionsToCR(&v1alpha1.ModuleDisableOptions{Confirmation: true})

		require.NotNil(t, opts)
		assert.True(t, opts.Confirmation)
		assert.Nil(t, opts.Messages)
	})

	t.Run("a language without its own message falls back to the deprecated one", func(t *testing.T) {
		opts := legacyDisableOptionsToCR(&v1alpha1.ModuleDisableOptions{
			Confirmation: true,
			Message:      "fallback",
			Messages:     v1alpha1.ModuleDisableMessages{Ru: "ru text"},
		})

		require.NotNil(t, opts)
		require.NotNil(t, opts.Messages)
		assert.Equal(t, "ru text", opts.Messages.Ru)
		assert.Equal(t, "fallback", opts.Messages.En)
	})
}

func TestLegacyRequirementsToCR(t *testing.T) {
	t.Run("optional suffix routes a dependency to conditional", func(t *testing.T) {
		req := legacyRequirementsToCR(&v1alpha1.ModuleRequirements{
			ParentModules: map[string]string{
				"cert-manager": ">= 1.0.0",
				"prometheus":   ">= 2.0.0 !optional",
			},
		})

		require.NotNil(t, req)
		require.NotNil(t, req.Modules)
		require.Len(t, req.Modules.Mandatory, 1)
		assert.Equal(t, "cert-manager", req.Modules.Mandatory[0].Name)
		require.Len(t, req.Modules.Conditional, 1)
		assert.Equal(t, "prometheus", req.Modules.Conditional[0].Name)
		assert.Equal(t, ">= 2.0.0", req.Modules.Conditional[0].Constraint, "the suffix is stripped")
	})

	t.Run("dependencies come out sorted by name", func(t *testing.T) {
		req := legacyRequirementsToCR(&v1alpha1.ModuleRequirements{
			ParentModules: map[string]string{
				"delta": ">= 1", "alpha": ">= 1", "charlie": ">= 1", "bravo": ">= 1",
			},
		})

		require.NotNil(t, req)
		names := make([]string, 0, len(req.Modules.Mandatory))
		for _, dep := range req.Modules.Mandatory {
			names = append(names, dep.Name)
		}
		assert.Equal(t, []string{"alpha", "bravo", "charlie", "delta"}, names,
			"the projection must not depend on the map iteration order")
	})

	t.Run("no requirements collapse to nil", func(t *testing.T) {
		assert.Nil(t, legacyRequirementsToCR(&v1alpha1.ModuleRequirements{}))
	})
}

// The release channel comes from the deckhouse Module first: on Module v2 its ModuleConfig is only a mirror.
func TestIsReleaseVersionReadsChannelFromDeckhouseModule(t *testing.T) {
	ctx := context.Background()

	sc, err := project.Scheme()
	require.NoError(t, err)

	cl := fake.NewClientBuilder().WithScheme(sc).WithObjects(
		&v1alpha1.PackageRepository{
			ObjectMeta: metav1.ObjectMeta{Name: "deckhouse"},
			Spec:       v1alpha1.PackageRepositorySpec{Registry: v1alpha1.PackageRepositorySpecRegistry{Repo: "registry.example.com/test"}},
		},
		&v1beta1.Module{
			ObjectMeta: metav1.ObjectMeta{Name: "deckhouse"},
			Spec:       v1beta1.ModuleSpec{Settings: &v1alpha1.MappedFields{Raw: []byte(`{"releaseChannel":"EarlyAccess"}`)}},
		},
		&v1alpha1.ModuleConfig{
			ObjectMeta: metav1.ObjectMeta{Name: "deckhouse"},
			Spec:       v1alpha1.ModuleConfigSpec{Settings: &v1alpha1.MappedFields{Raw: []byte(`{"releaseChannel":"Alpha"}`)}},
		},
	).Build()

	var tags []string

	dc := dependency.NewMockedContainer()
	dc.CRClient.ImageMock.Set(func(_ context.Context, tag string) (crv1.Image, error) {
		tags = append(tags, tag)

		return reconcilertest.Image(map[string]string{"version.json": `{"version": "v1.0.0"}`}), nil
	})

	mpv := &v1alpha1.ModulePackageVersion{
		Spec: v1alpha1.ModulePackageVersionSpec{PackageName: "test-module", PackageRepositoryName: "deckhouse", PackageVersion: "v1.0.0"},
	}

	release, err := newReconciler(cl, dc).isReleaseVersion(ctx, mpv)
	require.NoError(t, err)
	assert.True(t, release)
	assert.Equal(t, []string{"early-access"}, tags)
}
