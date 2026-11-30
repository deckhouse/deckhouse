// Copyright 2024 Flant JSC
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

package release

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	addonmodules "github.com/flant/addon-operator/pkg/module_manager/models/modules"
	crv1 "github.com/google/go-containerregistry/pkg/v1"
	crfake "github.com/google/go-containerregistry/pkg/v1/fake"
	promdto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"helm.sh/helm/v3/pkg/releaseutil"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	validationerrors "k8s.io/kube-openapi/pkg/validation/errors"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/app"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/metrics"
	installermock "github.com/deckhouse/deckhouse/deckhouse-controller/internal/module/installer/mock"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/addonutils"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha2"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/controller/module-controllers/utils"
	moduletypes "github.com/deckhouse/deckhouse/deckhouse-controller/pkg/controller/moduleloader/types"
	d8edition "github.com/deckhouse/deckhouse/deckhouse-controller/pkg/edition"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/helpers"
	releaseUpdater "github.com/deckhouse/deckhouse/deckhouse-controller/pkg/releaseupdater"
	"github.com/deckhouse/deckhouse/go_lib/d8env"
	"github.com/deckhouse/deckhouse/go_lib/dependency"
	"github.com/deckhouse/deckhouse/go_lib/dependency/cr"
	"github.com/deckhouse/deckhouse/go_lib/dependency/extenders"
	"github.com/deckhouse/deckhouse/go_lib/hooks/update"
	"github.com/deckhouse/deckhouse/pkg/log"
	metricstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
	"github.com/deckhouse/deckhouse/testing/controller/controllersuite"
	"github.com/deckhouse/deckhouse/testing/controller/reconcilertest"
)

var embeddedMUP = &v1alpha2.ModuleUpdatePolicySpec{
	Update: v1alpha2.ModuleUpdatePolicySpecUpdate{
		Mode:    v1alpha2.UpdateModeAuto.String(),
		Windows: make(update.Windows, 0),
	},
	ReleaseChannel: "Stable",
}

func TestReleaseControllerTestSuite(t *testing.T) {
	suite.Run(t, new(ReleaseControllerTestSuite))
}

type ReleaseControllerTestSuite struct {
	controllersuite.Suite

	client client.Client
	ctr    *reconciler

	testDataFileName string
	testMRName       string
}

func (suite *ReleaseControllerTestSuite) SetupSubTest() {
	suite.Suite.SetupSubTest()

	suite.T().Setenv(d8env.DownloadedModulesDir, suite.TmpDir())
	moduleDir := filepath.Join(suite.TmpDir(), "modules")
	err := os.MkdirAll(moduleDir, 0o777)
	if errors.Is(err, os.ErrExist) {
		err = nil
	}
	suite.Check(err)
}

func (suite *ReleaseControllerTestSuite) TearDownSubTest() {
	defer suite.Suite.TearDownSubTest()

	if suite.T().Skipped() || suite.T().Failed() {
		return
	}

	if suite.testDataFileName == "" {
		return
	}

	goldenFile := filepath.Join("./testdata/releases", "golden", suite.testDataFileName)
	reconcilertest.CompareOrUpdate(suite.T(), goldenFile, suite.fetchResults(), reconcilertest.PerDocument)
}

func (suite *ReleaseControllerTestSuite) TestFirstInstallBlockedByIncompatibleRelease() {
	const manifests = `
apiVersion: deckhouse.io/v1alpha1
kind: ModuleSource
metadata:
  name: deckhouse
spec:
  registry:
    repo: registry.example.com/deckhouse/modules
    scheme: HTTPS
status:
  modules:
    - name: operator-trivy
      version: v0.9.1
      checksum: %q
---
apiVersion: deckhouse.io/v1alpha1
kind: Module
metadata:
  name: operator-trivy
properties:
  source: deckhouse
  releaseChannel: Beta
status:
  phase: Downloading
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleRelease
metadata:
  name: operator-trivy-v0.8.4
  annotations:
    modules.deckhouse.io/apply-now: "true"
    modules.deckhouse.io/approved: "true"
  finalizers:
    - modules.deckhouse.io/metrics-registered
  labels:
    module: operator-trivy
    source: deckhouse
    modules.deckhouse.io/update-policy: ""
spec:
  moduleName: operator-trivy
  version: 0.8.4
  requirements:
    deckhouse: %q
status:
  phase: Pending
  approved: true
  pullDuration: 0s
  transitionTime: "2026-12-09T15:08:27Z"
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleRelease
metadata:
  name: operator-trivy-v0.9.1
  annotations:
    modules.deckhouse.io/approved: "true"
  finalizers:
    - modules.deckhouse.io/metrics-registered
  labels:
    module: operator-trivy
    source: deckhouse
    modules.deckhouse.io/update-policy: ""
spec:
  moduleName: operator-trivy
  version: 0.9.1
  requirements:
    deckhouse: %q
status:
  phase: Pending
  approved: true
  pullDuration: 0s
  transitionTime: "2026-12-09T15:10:54Z"
`
	const installedHistory = `
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleRelease
metadata:
  name: operator-trivy-v0.7.0
  labels:
    module: operator-trivy
    source: deckhouse
spec:
  moduleName: operator-trivy
  version: 0.7.0
status:
  phase: Superseded
`
	const awaiting = "awaiting for v0.8.4 release to be deployed"
	channelDigest := "sha256:" + strings.Repeat("a", 64)
	staleDigest := "sha256:" + strings.Repeat("b", 64)
	for _, tc := range []struct {
		name             string
		oldConstraint    string
		targetConstraint string
		observedDigest   string
		history          string
		wantMessage      string
	}{
		{
			name: "installs the compatible Beta release", oldConstraint: "<= 1.77, >= 1.76",
			targetConstraint: ">= 1.76", observedDigest: channelDigest,
		},
		{
			name: "checks target requirements", oldConstraint: "<= 1.77, >= 1.76",
			targetConstraint: ">= 1.79", observedDigest: channelDigest, wantMessage: "current deckhouse version is not suitable",
		},
		{
			name: "keeps an eligible predecessor", oldConstraint: ">= 1.76",
			targetConstraint: ">= 1.76", observedDigest: channelDigest, wantMessage: awaiting,
		},
		{
			name: "waits for the source to observe the current channel", oldConstraint: "<= 1.77, >= 1.76",
			targetConstraint: ">= 1.76", observedDigest: staleDigest, wantMessage: awaiting,
		},
		{
			name: "keeps the queue when a release has already run", oldConstraint: "<= 1.77, >= 1.76",
			targetConstraint: ">= 1.76", observedDigest: channelDigest, history: installedHistory, wantMessage: awaiting,
		},
	} {
		suite.Run(tc.name, func() {
			suite.testDataFileName = ""
			suite.T().Setenv("TEST_EXTENDER_DECKHOUSE_VERSION", "v1.78.5")

			dc := dependency.NewMockedContainer()
			dc.CRClientMap = map[string]cr.Client{
				"registry.example.com/deckhouse/modules/operator-trivy/release": cr.NewClientMock(suite.T()).DigestMock.Optional().Set(
					func(_ context.Context, tag string) (string, error) {
						suite.Equal("beta", tag)
						return channelDigest, nil
					},
				),
			}
			var installed []string
			suite.setupReleaseController(fmt.Sprintf(manifests, tc.observedDigest, tc.oldConstraint, tc.targetConstraint)+tc.history,
				func(r *reconciler) {
					// Use the underlying client for the inherited-policy merge patch.
					r.client = suite.Suite.Client().Client
					r.dependencyContainer = dc
					r.embeddedPolicy = helpers.NewModuleUpdatePolicySpecContainer(&v1alpha2.ModuleUpdatePolicySpec{
						ReleaseChannel: "Beta",
						Update: v1alpha2.ModuleUpdatePolicySpecUpdate{
							Mode:    v1alpha2.UpdateModeAutoPatch.String(),
							Windows: make(update.Windows, 0),
						},
					})
				},
				withInstaller(&installermock.Installer{
					DownloadFunc: func(context.Context, *v1alpha1.ModuleSource, string, string) (string, error) {
						return suite.T().TempDir(), nil
					},
					InstallFunc: func(_ context.Context, moduleName, version, _ string) error {
						suite.Equal("operator-trivy", moduleName)
						installed = append(installed, version)
						return nil
					},
				}),
			)
			ctx := suite.Context()
			const old = "operator-trivy-v0.8.4"
			const target = "operator-trivy-v0.9.1"

			if tc.wantMessage == "" {
				_, err := suite.ctr.handleRelease(ctx, suite.getModuleRelease(old))
				suite.Require().NoError(err)
				suite.Contains(suite.getModuleRelease(old).Status.Message, "current deckhouse version is not suitable")
				suite.Empty(installed)
			}

			_, err := suite.ctr.handleRelease(ctx, suite.getModuleRelease(target))
			suite.Require().NoError(err)
			got := suite.getModuleRelease(target)
			if tc.wantMessage != "" {
				suite.Equal(v1alpha1.ModuleReleasePhasePending, got.GetPhase())
				suite.Contains(got.Status.Message, tc.wantMessage)
				suite.Empty(installed)
				return
			}

			suite.Equal(v1alpha1.ModuleReleasePhaseDeployed, got.GetPhase())
			suite.Equal([]string{"v0.9.1"}, installed)
			_, err = suite.ctr.handleRelease(ctx, suite.getModuleRelease(old))
			suite.Require().NoError(err)
			suite.Equal(v1alpha1.ModuleReleasePhaseSkipped, suite.getModuleRelease(old).GetPhase())
		})
	}
}

func (suite *ReleaseControllerTestSuite) TestCreateReconcile() {
	err := os.Setenv("TEST_EXTENDER_DECKHOUSE_VERSION", "v1.0.0")
	require.NoError(suite.T(), err)
	err = os.Setenv("TEST_EXTENDER_KUBERNETES_VERSION", "1.28.0")
	require.NoError(suite.T(), err)
	ctx := suite.Context()

	dependency.TestDC.CRClient.ImageMock.Return(&crfake.FakeImage{
		ManifestStub: func() (*crv1.Manifest, error) {
			return &crv1.Manifest{
				Layers: []crv1.Descriptor{},
			}, nil
		},
		LayersStub: func() ([]crv1.Layer, error) {
			return []crv1.Layer{&utils.FakeLayer{}}, nil
		},
	}, nil)

	suite.Run("simple", func() {
		suite.setupReleaseController(suite.fetchTestFileData("simple.yaml"))

		repeatTest(func() {
			mr := suite.getModuleRelease(suite.testMRName)
			_, err = suite.ctr.handleRelease(context.TODO(), mr)
			require.NoError(suite.T(), err)
		})
	})

	suite.Run("with annotation", func() {
		suite.setupReleaseController(suite.fetchTestFileData("with-annotation.yaml"))

		repeatTest(func() {
			mr := suite.getModuleRelease(suite.testMRName)
			_, err = suite.ctr.handleRelease(context.TODO(), mr)
			require.NoError(suite.T(), err)
		})
	})

	// The deploy is interrupted between the metadata write and the Deployed status write
	// (e.g. Deckhouse restarts). The first release must keep apply-now, otherwise it waits
	// for manual approval forever in AutoPatch mode.
	suite.Run("first release interrupted deploy", func() {
		interrupted := false
		interruptDeploy := func(r *reconciler) {
			r.client = interceptor.NewClient(suite.Suite.Client().Client.(client.WithWatch), interceptor.Funcs{
				SubResourceUpdate: func(ctx context.Context, c client.Client, subResource string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
					if mr, ok := obj.(*v1alpha1.ModuleRelease); ok && mr.Status.Phase == v1alpha1.ModuleReleasePhaseDeployed && !interrupted {
						interrupted = true
						return apierrors.NewInternalError(errors.New("deploy interrupted"))
					}
					return c.SubResource(subResource).Update(ctx, obj, opts...)
				},
			})
		}
		suite.setupReleaseController(suite.fetchTestFileData("first-release-interrupted-deploy.yaml"), interruptDeploy)

		for i := 0; i < repeatCount && !interrupted; i++ {
			_, _ = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease(suite.testMRName))
		}
		require.True(suite.T(), interrupted, "the deploy never reached the Deployed status write")

		mr := suite.getModuleRelease(suite.testMRName)
		require.Equal(suite.T(), v1alpha1.ModuleReleasePhasePending, mr.Status.Phase)
		require.True(suite.T(), mr.GetApplyNow(), "apply-now is lost after the interrupted deploy")

		repeatTest(func() {
			_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease(suite.testMRName))
			require.NoError(suite.T(), err)
		})
	})

	// The module was still embedded but its embedded copy is no longer on disk
	// (IsEmbeddedPresent == false), so the release is activated (Install) and the
	// active source is switched off the "Embedded" sentinel to the real source.
	suite.Run("embedded module switches source on install", func() {
		suite.setupReleaseController(
			suite.fetchTestFileData("embedded-module-source-switch.yaml"),
			withInstaller(&installermock.Installer{
				IsEmbeddedPresentFunc: func(string) bool { return false },
			}),
		)

		repeatTest(func() {
			mr := suite.getModuleRelease(suite.testMRName)
			_, err = suite.ctr.handleRelease(context.TODO(), mr)
			require.NoError(suite.T(), err)
		})
	})

	// The embedded copy is still on disk (IsEmbeddedPresent == true), so the release
	// is only staged: the module stays pinned to its embedded copy and the active
	// source must remain "Embedded".
	suite.Run("embedded module keeps source while staged", func() {
		suite.setupReleaseController(
			suite.fetchTestFileData("embedded-module-stage-keep-source.yaml"),
			withInstaller(&installermock.Installer{
				IsEmbeddedPresentFunc: func(string) bool { return true },
			}),
		)

		repeatTest(func() {
			mr := suite.getModuleRelease(suite.testMRName)
			_, err = suite.ctr.handleRelease(context.TODO(), mr)
			require.NoError(suite.T(), err)
		})
	})

	// The embedded copy still serves the module and the previous release is already
	// staged, so the next release waits for approval without the approval alerts.
	suite.Run("embedded module staged release awaits approval without alert", func() {
		storage := metricstorage.NewMetricStorage(metricstorage.WithNewRegistry())
		require.NoError(suite.T(), metrics.RegisterDeckhouseControllerMetrics(storage))
		suite.setupReleaseController(
			suite.fetchTestFileData("embedded-module-staged-release-manual.yaml"),
			withInstaller(&installermock.Installer{
				IsEmbeddedPresentFunc: func(string) bool { return true },
			}),
			withMetricsUpdater(releaseUpdater.NewMetricsUpdater(storage, releaseUpdater.ModuleReleaseBlockedMetricName)),
		)

		repeatTest(func() {
			_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("parca-v1.26.3"))
			require.NoError(suite.T(), err)
		})

		labels := suite.releaseMetricLabels(storage, "parca-v1.26.3")
		require.NotNil(suite.T(), labels)
		assert.Equal(suite.T(), "false", labels[metrics.LabelManualApprovalRequired])
		assert.Equal(suite.T(), "nil", labels[metrics.LabelReleaseQueueDepth])
	})

	// The embedded copy is gone, so the module runs the deployed release and the
	// next release waiting for approval keeps the approval alerts.
	suite.Run("module without embedded copy alerts on release awaiting approval", func() {
		storage := metricstorage.NewMetricStorage(metricstorage.WithNewRegistry())
		require.NoError(suite.T(), metrics.RegisterDeckhouseControllerMetrics(storage))
		suite.setupReleaseController(
			suite.fetchTestFileData("embedded-module-staged-release-manual.yaml"),
			withInstaller(&installermock.Installer{
				IsEmbeddedPresentFunc: func(string) bool { return false },
			}),
			withMetricsUpdater(releaseUpdater.NewMetricsUpdater(storage, releaseUpdater.ModuleReleaseBlockedMetricName)),
		)

		repeatTest(func() {
			_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("parca-v1.26.3"))
			require.NoError(suite.T(), err)
		})

		labels := suite.releaseMetricLabels(storage, "parca-v1.26.3")
		require.NotNil(suite.T(), labels)
		assert.Equal(suite.T(), "true", labels[metrics.LabelManualApprovalRequired])
		assert.Equal(suite.T(), "1", labels[metrics.LabelReleaseQueueDepth])
	})

	// Nothing is staged for the embedded module yet, so its first release waiting
	// for approval keeps the approval alerts.
	suite.Run("embedded module first release alerts on awaiting approval", func() {
		storage := metricstorage.NewMetricStorage(metricstorage.WithNewRegistry())
		require.NoError(suite.T(), metrics.RegisterDeckhouseControllerMetrics(storage))
		suite.setupReleaseController(
			suite.fetchTestFileData("embedded-module-first-release-manual.yaml"),
			withInstaller(&installermock.Installer{
				IsEmbeddedPresentFunc: func(string) bool { return true },
			}),
			withMetricsUpdater(releaseUpdater.NewMetricsUpdater(storage, releaseUpdater.ModuleReleaseBlockedMetricName)),
		)

		repeatTest(func() {
			_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("parca-v1.26.3"))
			require.NoError(suite.T(), err)
		})

		labels := suite.releaseMetricLabels(storage, "parca-v1.26.3")
		require.NotNil(suite.T(), labels)
		assert.Equal(suite.T(), "true", labels[metrics.LabelManualApprovalRequired])
	})

	// While the embedded copy serves the module, a release blocked by its requirements alerts
	// only when a Deckhouse release moves the module out in migratedModules.
	for _, tc := range []struct {
		name     string
		file     string
		embedded bool
		want     string
	}{
		{"embedded module release blocked by requirements does not alert", "embedded-module-requirements-not-met.yaml", true, "false"},
		{"migrated embedded module release blocked by requirements alerts", "embedded-migrated-module-requirements-not-met.yaml", true, "true"},
		{"module release blocked by requirements alerts without embedded copy", "embedded-module-requirements-not-met.yaml", false, "true"},
	} {
		suite.Run(tc.name, func() {
			storage := metricstorage.NewMetricStorage(metricstorage.WithNewRegistry())
			require.NoError(suite.T(), metrics.RegisterDeckhouseControllerMetrics(storage))
			suite.setupReleaseController(
				suite.fetchTestFileData(tc.file),
				withInstaller(&installermock.Installer{
					IsEmbeddedPresentFunc: func(string) bool { return tc.embedded },
				}),
				withMetricsUpdater(releaseUpdater.NewMetricsUpdater(storage, releaseUpdater.ModuleReleaseBlockedMetricName)),
			)

			repeatTest(func() {
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("local-path-provisioner-v0.1.0"))
				require.NoError(suite.T(), err)
			})

			labels := suite.releaseMetricLabels(storage, "local-path-provisioner-v0.1.0")
			require.NotNil(suite.T(), labels)
			assert.Equal(suite.T(), tc.want, labels[metrics.LabelRequirementsNotMet])
		})
	}

	suite.Run("deckhouse suitable version", func() {
		suite.setupReleaseController(suite.fetchTestFileData("dVersion-suitable.yaml"))

		repeatTest(func() {
			mr := suite.getModuleRelease(suite.testMRName)
			_, err = suite.ctr.handleRelease(context.TODO(), mr)
			require.NoError(suite.T(), err)
		})
	})

	suite.Run("deckhouse unsuitable version", func() {
		suite.setupReleaseController(suite.fetchTestFileData("dVersion-unsuitable.yaml"))

		repeatTest(func() {
			mr := suite.getModuleRelease(suite.testMRName)
			_, err = suite.ctr.handleRelease(context.TODO(), mr)
			require.NoError(suite.T(), err)
		})
	})

	suite.Run("kubernetes suitable version", func() {
		suite.setupReleaseController(suite.fetchTestFileData("kVersion-suitable.yaml"))

		repeatTest(func() {
			mr := suite.getModuleRelease(suite.testMRName)
			_, err = suite.ctr.handleRelease(context.TODO(), mr)
			require.NoError(suite.T(), err)
		})
	})

	suite.Run("kubernetes unsuitable version", func() {
		suite.setupReleaseController(suite.fetchTestFileData("kVersion-unsuitable.yaml"))

		repeatTest(func() {
			mr := suite.getModuleRelease(suite.testMRName)
			_, err = suite.ctr.handleRelease(context.TODO(), mr)
			require.NoError(suite.T(), err)
		})
	})

	suite.Run("deploy with outdated module releases", func() {
		dependency.TestDC.CRClient.ListTagsMock.Return([]string{}, nil)
		suite.setupReleaseController(suite.fetchTestFileData("clean-up-outdated-module-releases-when-deploy.yaml"))
		suite.updateModuleReleasesStatuses()

		repeatTest(func() {
			_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("echo-v0.4.54"))
			require.NoError(suite.T(), err)
		})
	})

	suite.Run("clean up for a deployed module release with outdated module releases", func() {
		dependency.TestDC.CRClient.ListTagsMock.Return([]string{}, nil)
		suite.setupReleaseController(suite.fetchTestFileData("clean-up-outdated-module-releases-for-deployed.yaml"))
		suite.updateModuleReleasesStatuses()

		repeatTest(func() {
			_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("echo-v0.4.54"))
			require.NoError(suite.T(), err)
		})
	})

	suite.Run("loop until deploy: canary", func() {
		dc := dependency.NewMockedContainer()
		dc.CRClient.ImageMock.Return(&crfake.FakeImage{LayersStub: func() ([]crv1.Layer, error) {
			return []crv1.Layer{&utils.FakeLayer{}}, nil
		}}, nil)

		mup := &v1alpha2.ModuleUpdatePolicySpec{
			Update: v1alpha2.ModuleUpdatePolicySpecUpdate{
				Mode:    "Auto",
				Windows: update.Windows{{From: update.MinTime, To: update.MaxTime, Days: []string{"Thu"}}},
			},
			ReleaseChannel: "Stable",
		}

		testData := suite.fetchTestFileData("loop-canary.yaml")
		suite.setupReleaseController(testData, withModuleUpdatePolicy(mup), withDependencyContainer(dc))

		repeatTest(func() {
			suite.loopUntilDeploy(dc, suite.testMRName)
		})
	})

	suite.Run("AutoPatch", func() {
		suite.Run("install new module in manual mode with module release approval annotation", func() {
			suite.setupReleaseController(suite.fetchTestFileData("manual-mode-release-approved.yaml"))

			repeatTest(func() {
				_, err = suite.ctr.handleRelease(ctx, suite.getModuleRelease(suite.testMRName))
				require.NoError(suite.T(), err)
			})
		})

		suite.Run("install new module in manual mode with module release without approval annotation", func() {
			suite.setupReleaseController(suite.fetchTestFileData("manual-mode-release-not-approved.yaml"))

			repeatTest(func() {
				_, err = suite.ctr.handleRelease(ctx, suite.getModuleRelease(suite.testMRName))
				require.NoError(suite.T(), err)
			})
		})
	})

	suite.Run("AutoPatch", func() {
		suite.Run("patch update respect window", func() {
			mup := &v1alpha2.ModuleUpdatePolicySpec{
				Update: v1alpha2.ModuleUpdatePolicySpecUpdate{
					Mode:    "AutoPatch",
					Windows: update.Windows{{From: "10:00", To: "11:00", Days: update.Everyday()}},
				},
				ReleaseChannel: "Stable",
			}

			testData := suite.fetchTestFileData("auto-patch-patch-update.yaml")
			suite.setupReleaseController(testData, withModuleUpdatePolicy(mup))

			repeatTest(func() {
				_, err = suite.ctr.handleRelease(ctx, suite.getModuleRelease("parca-1.26.2"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(ctx, suite.getModuleRelease("parca-1.26.3"))
				require.NoError(suite.T(), err)
			})
		})

		suite.Run("minor update don't respect window", func() {
			mup := &v1alpha2.ModuleUpdatePolicySpec{
				Update: v1alpha2.ModuleUpdatePolicySpecUpdate{
					Mode:    "AutoPatch",
					Windows: update.Windows{{From: "10:00", To: "11:00", Days: update.Everyday()}},
				},
				ReleaseChannel: "Stable",
			}

			testData := suite.fetchTestFileData("auto-patch-minor-update.yaml")
			suite.setupReleaseController(testData, withModuleUpdatePolicy(mup))

			repeatTest(func() {
				_, err = suite.ctr.handleRelease(ctx, suite.getModuleRelease("parca-1.26.2"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(ctx, suite.getModuleRelease("parca-1.27.0"))
				require.NoError(suite.T(), err)
			})
		})

		suite.Run("Postponed release", func() {
			mup := &v1alpha2.ModuleUpdatePolicySpec{
				Update: v1alpha2.ModuleUpdatePolicySpecUpdate{
					Mode:    "AutoPatch",
					Windows: update.Windows{{From: "10:00", To: "11:00", Days: update.Everyday()}},
				},
				ReleaseChannel: "Stable",
			}

			testData := suite.fetchTestFileData("auto-mode.yaml")
			suite.setupReleaseController(testData, withModuleUpdatePolicy(mup))

			repeatTest(func() {
				_, err = suite.ctr.handleRelease(ctx, suite.getModuleRelease("parca-1.26.2"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(ctx, suite.getModuleRelease("parca-1.27.0"))
				require.NoError(suite.T(), err)
			})
		})

		suite.Run("Postponed patch release", func() {
			mup := embeddedMUP.DeepCopy()
			mup.Update.Mode = v1alpha2.UpdateModeAutoPatch.String()

			testData := suite.fetchTestFileData("auto-patch-mode.yaml")
			suite.setupReleaseController(testData, withModuleUpdatePolicy(mup))

			repeatTest(func() {
				_, err = suite.ctr.handleRelease(ctx, suite.getModuleRelease("parca-1.26.2"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(ctx, suite.getModuleRelease("parca-1.26.3"))
				require.NoError(suite.T(), err)
			})
		})

		suite.Run("Postponed minor release", func() {
			mup := embeddedMUP.DeepCopy()
			mup.Update.Mode = v1alpha2.UpdateModeAutoPatch.String()

			testData := suite.fetchTestFileData("auto-patch-mode-minor-release.yaml")
			suite.setupReleaseController(testData, withModuleUpdatePolicy(mup))

			repeatTest(func() {
				_, err = suite.ctr.handleRelease(ctx, suite.getModuleRelease("parca-1.26.2"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(ctx, suite.getModuleRelease("parca-1.27.0"))
				require.NoError(suite.T(), err)
			})
		})

		suite.Run("Approved minor release", func() {
			mup := embeddedMUP.DeepCopy()
			mup.Update.Mode = v1alpha2.UpdateModeAutoPatch.String()

			testData := suite.fetchTestFileData("auto-patch-mode-minor-release-approved.yaml")
			suite.setupReleaseController(testData, withModuleUpdatePolicy(mup))

			repeatTest(func() {
				_, err = suite.ctr.handleRelease(ctx, suite.getModuleRelease("parca-1.26.2"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(ctx, suite.getModuleRelease("parca-1.27.0"))
				require.NoError(suite.T(), err)
			})
		})
	})

	suite.Run("Patch awaits update window", func() {
		mup := embeddedMUP.DeepCopy()
		mup.Update.Windows = update.Windows{{From: "8:00", To: "8:01", Days: update.Everyday()}}

		testData := suite.fetchTestFileData("patch-awaits-update-window.yaml")
		suite.setupReleaseController(testData, withModuleUpdatePolicy(mup))

		repeatTest(func() {
			_, err = suite.ctr.handleRelease(ctx, suite.getModuleRelease("parca-1.26.2"))
			require.NoError(suite.T(), err)
			_, err = suite.ctr.handleRelease(ctx, suite.getModuleRelease("parca-1.26.3"))
			require.NoError(suite.T(), err)
		})
	})

	suite.Run("Reinstall", func() {
		mup := &v1alpha2.ModuleUpdatePolicySpec{
			Update: v1alpha2.ModuleUpdatePolicySpecUpdate{
				Mode:    "AutoPatch",
				Windows: update.Windows{{From: "10:00", To: "11:00", Days: update.Everyday()}},
			},
			ReleaseChannel: "Stable",
		}

		testData := suite.fetchTestFileData("reinstall-annotation.yaml")
		suite.setupReleaseController(testData, withModuleUpdatePolicy(mup))

		repeatTest(func() {
			_, err = suite.ctr.handleRelease(ctx, suite.getModuleRelease("parca-1.26.2"))
			require.NoError(suite.T(), err)
			require.NoError(suite.T(), err)
		})
	})

	suite.Run("Process force release", func() {
		suite.setupReleaseController(suite.fetchTestFileData("apply-force-release.yaml"))

		repeatTest(func() {
			mr := suite.getModuleRelease("parca-1.2.1")
			_, err := suite.ctr.handleRelease(context.TODO(), mr)
			require.NoError(suite.T(), err)

			mr = suite.getModuleRelease("parca-1.5.2")
			_, err = suite.ctr.handleRelease(context.TODO(), mr)
			require.NoError(suite.T(), err)
		})
	})

	suite.Run("Sequential processing", func() {
		suite.Run("sequential processing with patch release", func() {
			testData := suite.fetchTestFileData("sequential-processing-patch.yaml")
			suite.setupReleaseController(testData)

			repeatTest(func() {
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("upmeter-v1.70.0"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("upmeter-v1.70.1"))
				require.NoError(suite.T(), err)
			})
		})

		suite.Run("sequential processing with minor release", func() {
			testData := suite.fetchTestFileData("sequential-processing-minor.yaml")
			suite.setupReleaseController(testData)

			repeatTest(func() {
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("upmeter-v1.70.0"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("upmeter-v1.71.0"))
				require.NoError(suite.T(), err)
			})
		})

		suite.Run("sequential processing with minor pending release", func() {
			testData := suite.fetchTestFileData("sequential-processing-minor-pending.yaml")
			suite.setupReleaseController(testData)

			repeatTest(func() {
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("upmeter-v1.70.0"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("upmeter-v1.71.0"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("upmeter-v1.72.0"))
				require.NoError(suite.T(), err)
			})
		})

		suite.Run("sequential processing with minor auto release", func() {
			testData := suite.fetchTestFileData("sequential-processing-minor-auto.yaml")
			suite.setupReleaseController(testData)

			repeatTest(func() {
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("upmeter-v1.70.0"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("upmeter-v1.71.0"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("upmeter-v1.72.0"))
				require.NoError(suite.T(), err)
			})
		})

		suite.Run("sequential processing with minor notready release", func() {
			testData := suite.fetchTestFileData("sequential-processing-minor-notready.yaml")
			suite.setupReleaseController(testData, withBasicModulePhase(addonmodules.Startup))

			repeatTest(func() {
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("upmeter-v1.70.0"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("upmeter-v1.71.0"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("upmeter-v1.72.0"))
				require.NoError(suite.T(), err)
			})
		})

		suite.Run("sequential processing with pending releases", func() {
			testData := suite.fetchTestFileData("sequential-processing-pending.yaml")
			suite.setupReleaseController(testData, withBasicModulePhase(addonmodules.Startup))

			repeatTest(func() {
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("upmeter-v1.70.0"))
				require.NoError(suite.T(), err)
				suite.setModulePhase(addonmodules.Ready)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("upmeter-v1.71.0"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("upmeter-v1.72.0"))
				require.NoError(suite.T(), err)
			})
		})
	})

	suite.Run("Process pending releases", func() {
		// Setup initial state
		suite.setupReleaseController(suite.fetchTestFileData("apply-pending-releases.yaml"))

		repeatTest(func() {
			// Test updating Parca module
			mr := suite.getModuleRelease("parca-1.2.2")
			_, err := suite.ctr.handleRelease(ctx, mr)
			require.NoError(suite.T(), err)

			// Test updating Commander module
			mr = suite.getModuleRelease("commander-1.0.3")
			_, err = suite.ctr.handleRelease(ctx, mr)
			require.NoError(suite.T(), err)
		})
	})

	suite.Run("Process major releases", func() {
		suite.Run("major release from 0 to 1 must be allowed", func() {
			// Setup initial state
			suite.setupReleaseController(suite.fetchTestFileData("update-major-version-0-1.yaml"))

			repeatTest(func() {
				mr := suite.getModuleRelease("parca-0.26.2")
				_, err := suite.ctr.handleRelease(ctx, mr)
				require.NoError(suite.T(), err)

				// Test updating Parca module
				mr = suite.getModuleRelease("parca-1.0.0")
				_, err = suite.ctr.handleRelease(ctx, mr)
				require.NoError(suite.T(), err)
			})
		})

		suite.Run("major release from 1 to 2 must be not allowed", func() {
			// Setup initial state
			suite.setupReleaseController(suite.fetchTestFileData("update-major-version-1-2.yaml"))

			repeatTest(func() {
				mr := suite.getModuleRelease("parca-1.26.2")
				_, err := suite.ctr.handleRelease(ctx, mr)
				require.NoError(suite.T(), err)

				// Test updating Parca module
				mr = suite.getModuleRelease("parca-2.0.0")
				_, err = suite.ctr.handleRelease(ctx, mr)
				require.NoError(suite.T(), err)
			})
		})
	})

	// LTS Channel Module Release Tests
	suite.Run("LTS Channel Module Release Tests", func() {
		// 1) LTS channel minor version jump (+20)
		suite.Run("LTS channel minor version jump +20", func() {
			testData := suite.fetchTestFileData("lts-channel-minor-jump.yaml")
			suite.setupReleaseController(testData)

			repeatTest(func() {
				// deployed is 0.5.0, pending is 0.25.0 - should allow large minor jump in LTS channel
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("testmodule-0.5.0"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("testmodule-0.25.0"))
				require.NoError(suite.T(), err)
			})
		})

		// 2) LTS channel major version jump (+1)
		suite.Run("LTS channel major version jump +1", func() {
			testData := suite.fetchTestFileData("lts-channel-major-jump.yaml")
			suite.setupReleaseController(testData)

			repeatTest(func() {
				// deployed is 0.8.0, pending is 1.0.0 - should allow major jump in LTS channel
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("testmodule-0.8.0"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("testmodule-1.0.0"))
				require.NoError(suite.T(), err)
			})
		})

		// 3) LTS channel multiple intermediate versions - should process only latest
		suite.Run("LTS channel multiple intermediate versions - should process only latest", func() {
			testData := suite.fetchTestFileData("lts-channel-multiple-versions.yaml")
			suite.setupReleaseController(testData)

			repeatTest(func() {
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("testmodule-0.3.0"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("testmodule-0.5.0"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("testmodule-0.7.0"))
				require.NoError(suite.T(), err)
			})
		})
	})

	// Module Release Skip Feature (from to)
	suite.Run("Module Release Skip Feature (from to)", func() {
		// 1) Sequential - should skip intermediate versions when constraint allows jump
		suite.Run("Sequential", func() {
			// deployed 1.67.0, pendings: 1.68.0, 1.69.0, 1.70.0 (with constraint from 1.67 to 1.70)
			testData := suite.fetchTestFileData("from-to-sequential.yaml")
			suite.setupReleaseController(testData)

			repeatTest(func() {
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.67.0"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.68.0"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.69.0"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.70.0"))
				require.NoError(suite.T(), err)
			})
		})

		// 2) Jump through n versions
		suite.Run("Jump through n versions", func() {
			testData := suite.fetchTestFileData("from-to-jump.yaml")
			suite.setupReleaseController(testData)

			repeatTest(func() {
				// deployed is 1.67.5, pendings: 1.68.4, 1.69.10, 1.75.2
				// constraints allow jump from 1.67.x -> 1.75.x, so earlier pendings must be skipped
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.67.5"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.68.4"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.69.10"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.75.2"))
				require.NoError(suite.T(), err)
			})
		})

		// 2.1) Jump through n versions, but approved not latest
		suite.Run("Jump through n versions", func() {
			testData := suite.fetchTestFileData("from-to-jump-approved-not-latest.yaml")
			suite.setupReleaseController(testData)

			repeatTest(func() {
				// deployed is 1.67.5, pendings: 1.75.1, 1.75.2 (approved), 1.75.3
				// release will not deployed and stuck on 1.75.3
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.67.5"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.75.1"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.75.2"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.75.3"))
				require.NoError(suite.T(), err)
			})
		})

		// 3) Jump when deployed is above 'from'
		suite.Run("Jump when deployed is above 'from'", func() {
			testData := suite.fetchTestFileData("from-to-deployed-above-from.yaml")
			suite.setupReleaseController(testData)

			// deployed 1.68.0, pendings: 1.69.0, 1.70.0, 1.71.0 (with constraint from 1.67 to 1.71)
			repeatTest(func() {
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.68.0"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.69.0"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.70.0"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.71.0"))
				require.NoError(suite.T(), err)
			})
		})

		// 4) No jump when deployed is below 'from'
		suite.Run("No jump when deployed is below 'from'", func() {
			testData := suite.fetchTestFileData("from-to-below-from.yaml")
			suite.setupReleaseController(testData)

			repeatTest(func() {
				// deployed is 1.66.0 which is below 'from'; no jumping allowed
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.66.25"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.67.0"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.68.4"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.75.2"))
				require.NoError(suite.T(), err)
			})
		})

		// 5) No backward jump if 'to' is less than deployed
		suite.Run("No backward jump if 'to' is less than deployed", func() {
			testData := suite.fetchTestFileData("from-to-to-less-than-deployed.yaml")
			suite.setupReleaseController(testData)

			// deployed is 1.76.0, constraints endpoint is lower than deployed, ensure we do not deploy any lower pending
			repeatTest(func() {
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.66.23"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.67.5"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.68.3"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.75.2"))
				require.NoError(suite.T(), err)
			})
		})

		// 6) Several update specs (approved version in second constraint)
		suite.Run("Several update specs, must choose jump to constrainted release", func() {
			testData := suite.fetchTestFileData("from-to-several-update-specs-must-choose-constrainted-release.yaml")
			suite.setupReleaseController(testData)

			// deployed is 1.67.5, pendings: 1.68.4, 1.69.10, 1.70.11
			// constraints allow jump from 1.67.x -> 1.70.x & 1.67.x -> 1.75.x, constrainted release must be chosen
			repeatTest(func() {
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.67.0"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.68.0"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.69.3"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.70.0"))
				require.NoError(suite.T(), err)
			})
		})

		// 7) Several update specs (different from maximum leap release is approved and matches constraint)
		suite.Run("Different from constrainted release is approved and matches constraint", func() {
			testData := suite.fetchTestFileData("from-to-several-update-specs-different-release.yaml")
			suite.setupReleaseController(testData)

			// deployed is 1.67.5, pendings: 1.68.4, 1.69.10, 1.70.11
			// constraints allow jump from 1.67.x -> 1.70.x no release can be processed
			repeatTest(func() {
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.67.0"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.68.0"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.69.0"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.70.0"))
				require.NoError(suite.T(), err)
			})
		})

		// 8) Update specis not for constrainted release
		suite.Run("Different from constrainted release is approved and not matches to constrainted release", func() {
			testData := suite.fetchTestFileData("from-to-update-spec-not-for-constrainted-release.yaml")
			suite.setupReleaseController(testData)

			// deployed is 1.67.5, pendings: 1.68.4, 1.69.10, 1.70.11
			// constraints allow jump from 1.67.x -> 1.69.x no release can be processed
			repeatTest(func() {
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.67.0"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.68.0"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.69.0"))
				require.NoError(suite.T(), err)
				_, err = suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease("demo-1.70.0"))
				require.NoError(suite.T(), err)
			})
		})
	})
}

// transitionTime is the time of the release status change: a release that waited as Pending
// (e.g. for the update window) and was deployed later must show the deploy time,
// exactly like the release it supersedes.
func (suite *ReleaseControllerTestSuite) TestTransitionTimeOnDeploy() {
	suite.testDataFileName = ""

	suite.Run("pending release gets the deploy time", func() {
		dc := dependency.NewMockedContainer()
		dc.CRClient.ImageMock.Return(&crfake.FakeImage{
			ManifestStub: func() (*crv1.Manifest, error) {
				return &crv1.Manifest{Layers: []crv1.Descriptor{}}, nil
			},
			LayersStub: func() ([]crv1.Layer, error) {
				return []crv1.Layer{&utils.FakeLayer{}}, nil
			},
		}, nil)

		suite.setupReleaseController(
			suite.readTestFileData("transition-time-on-deploy.yaml"),
			withDependencyContainer(dc),
		)

		const (
			deployedName = "upmeter-v1.70.0"
			pendingName  = "upmeter-v1.70.1"
		)

		pendingSince := time.Date(2019, time.October, 17, 14, 0, 0, 0, time.UTC)
		require.True(suite.T(), pendingSince.Equal(suite.getModuleRelease(pendingName).Status.TransitionTime.Time),
			"fixture must have the Pending transitionTime %s, got %s",
			pendingSince, suite.getModuleRelease(pendingName).Status.TransitionTime.Time)

		// move the clock only to make the deploy time clearly differ from the Pending
		// transitionTime set in the fixture; the phase itself is already Pending there
		dc.GetFakeClock().Advance(50 * time.Minute)
		deployedAt := dc.GetFakeClock().Now().UTC()

		repeatTest(func() {
			_, err := suite.ctr.handleRelease(context.TODO(), suite.getModuleRelease(pendingName))
			require.NoError(suite.T(), err)
		})

		release := suite.getModuleRelease(pendingName)
		require.Equal(suite.T(), v1alpha1.ModuleReleasePhaseDeployed, release.Status.Phase)
		assert.True(suite.T(), deployedAt.Equal(release.Status.TransitionTime.Time),
			"deployed release must get the deploy time %s, got %s", deployedAt, release.Status.TransitionTime.Time)

		superseded := suite.getModuleRelease(deployedName)
		require.Equal(suite.T(), v1alpha1.ModuleReleasePhaseSuperseded, superseded.Status.Phase)
		assert.True(suite.T(), deployedAt.Equal(superseded.Status.TransitionTime.Time),
			"superseded release must get the supersede time %s, got %s", deployedAt, superseded.Status.TransitionTime.Time)
	})
}

func (suite *ReleaseControllerTestSuite) loopUntilDeploy(dc *dependency.MockedContainer, releaseName string) {
	const maxIterations = 3
	suite.T().Skip("TODO: requeue all releases after got deckhouse module config update")

	var (
		result = ctrl.Result{Requeue: true}
		err    error
		i      int
	)

	// Setting releaseWasProcessed field in real code causes the process to reboot.
	// And at the next startup, Reconcile will be called for existing objects.
	// Therefore, this condition emulates the behavior in real code.
	for result.Requeue || result.RequeueAfter > 0 || suite.ctr.releaseWasProcessed.Load() {
		suite.ctr.releaseWasProcessed.Store(false)
		dc.GetFakeClock().Advance(result.RequeueAfter)

		dr := suite.getModuleRelease(releaseName)
		if dr.Status.Phase == v1alpha1.ModuleReleasePhaseDeployed {
			return
		}

		result, err = suite.ctr.handleRelease(context.TODO(), dr)
		require.NoError(suite.T(), err)

		i++
		if i > maxIterations {
			suite.T().Fatal("Too many iterations")
		}
		suite.ctr.log.Info("Iteration result:", slog.Int("iteration", i), slog.Any("result", result))
	}

	suite.T().Fatal("Loop was broken")
}

func (suite *ReleaseControllerTestSuite) updateModuleReleasesStatuses() {
	releases := new(v1alpha1.ModuleReleaseList)
	require.NoError(suite.T(), suite.client.List(context.TODO(), releases))

	caser := cases.Title(language.English)
	for _, release := range releases.Items {
		release.Status.Phase = caser.String(release.Labels[v1alpha1.ModuleReleaseLabelStatus])
		require.NoError(suite.T(), suite.client.Status().Update(context.TODO(), &release))
	}
}

func (suite *ReleaseControllerTestSuite) setModulePhase(phase addonmodules.ModuleRunPhase) {
	suite.ctr.moduleManager = stubModulesManager{
		modulePhase: phase,
	}
}

type reconcilerOption func(*reconciler)

func withModuleUpdatePolicy(mup *v1alpha2.ModuleUpdatePolicySpec) reconcilerOption {
	return func(r *reconciler) {
		r.embeddedPolicy = helpers.NewModuleUpdatePolicySpecContainer(mup)
	}
}

func withDependencyContainer(dc dependency.Container) reconcilerOption {
	return func(r *reconciler) {
		r.dependencyContainer = dc
	}
}

func withBasicModulePhase(phase addonmodules.ModuleRunPhase) reconcilerOption {
	return func(r *reconciler) {
		r.moduleManager = stubModulesManager{modulePhase: phase}
	}
}

func withInstaller(inst Installer) reconcilerOption {
	return func(r *reconciler) {
		r.installer = inst
	}
}

func withMetricsUpdater(mu MetricsUpdater) reconcilerOption {
	return func(r *reconciler) {
		r.metricsUpdater = mu
	}
}

func (suite *ReleaseControllerTestSuite) setupReleaseController(yamlDoc string, options ...reconcilerOption) {
	manifests := releaseutil.SplitManifests(yamlDoc)

	manifests["deckhouse-discovery"] = `
---
apiVersion: v1
data:
  bundle: RGVmYXVsdA==
  releaseChannel: VW5rbm93bg==
  updateSettings.json: eyJkaXNydXB0aW9uQXBwcm92YWxNb2RlIjoiQXV0byIsIm1vZGUiOiJNYW51YWwifQ==
kind: Secret
metadata:
  annotations:
    meta.helm.sh/release-name: deckhouse
    meta.helm.sh/release-namespace: d8-system
  creationTimestamp: "2024-01-18T14:29:03Z"
  labels:
    app.kubernetes.io/managed-by: Helm
    heritage: deckhouse
    module: deckhouse
  name: deckhouse-discovery
  namespace: d8-system
  resourceVersion: "134952280"
  uid: 7016bec6-b17c-4e90-bd35-16456d0df532
type: Opaque
`

	initObjects := make([]client.Object, 0, len(manifests))

	// Collect module names from ModuleRelease objects to create ModuleConfig objects
	moduleNames := make(map[string]bool)
	for _, manifest := range manifests {
		obj := suite.assembleInitObject(manifest)
		initObjects = append(initObjects, obj)

		// Check if this is a ModuleRelease and collect the module name
		if mr, ok := obj.(*v1alpha1.ModuleRelease); ok {
			moduleNames[mr.GetModuleName()] = true
		}
	}

	// Create ModuleConfig objects for each module
	for moduleName := range moduleNames {
		moduleConfig := &v1alpha1.ModuleConfig{
			ObjectMeta: metav1.ObjectMeta{
				Name: moduleName,
			},
			Spec: v1alpha1.ModuleConfigSpec{
				Version:  1,
				Settings: nil,
			},
		}
		initObjects = append(initObjects, moduleConfig)
	}

	err := suite.Suite.SetupNoLock(initObjects)
	require.NoError(suite.T(), err)
	logger := log.NewNop()

	rec := &reconciler{
		client:               suite.Suite.Client(),
		downloadedModulesDir: d8env.GetDownloadedModulesDir(),
		dependencyContainer:  dependency.NewDependencyContainer(),
		log:                  logger,
		symlinksDir:          filepath.Join(d8env.GetDownloadedModulesDir(), "modules"),
		moduleManager:        stubModulesManager{},
		restartCheckTicker:   time.NewTicker(3 * time.Second),
		metricStorage:        metricstorage.NewMetricStorage(metricstorage.WithNewRegistry(), metricstorage.WithLogger(logger)),
		installer:            &installermock.Installer{},

		embeddedPolicy: helpers.NewModuleUpdatePolicySpecContainer(embeddedMUP),
		metricsUpdater: releaseUpdater.NewMetricsUpdater(metricstorage.NewMetricStorage(metricstorage.WithNewRegistry(), metricstorage.WithLogger(logger)), releaseUpdater.ModuleReleaseBlockedMetricName),
		exts:           extenders.NewExtendersStack(app.Version, new(d8edition.Edition), nil, log.NewNop()),
	}

	for _, option := range options {
		option(rec)
	}

	c := suite.Client()
	mup := &v1alpha2.ModuleUpdatePolicy{
		TypeMeta: metav1.TypeMeta{
			Kind:       v1alpha2.ModuleUpdatePolicyGVK.Kind,
			APIVersion: v1alpha2.ModuleUpdatePolicyGVK.GroupVersion().String(),
		},
		Spec: ptr.Deref(rec.embeddedPolicy.Get(), v1alpha2.ModuleUpdatePolicySpec{}),
	}
	result := c.Validator().Validate(mup)
	if result != nil {
		for _, warn := range skipNotSpecErrors(result.Warnings) {
			suite.Logger().Warn(warn.Error())
		}

		result.Errors = skipNotSpecErrors(result.Errors)
		if len(result.Errors) > 0 {
			suite.Check(fmt.Errorf("custom resource validation: %w", errors.Join(result.Errors...)))
		}
	}

	suite.ctr = rec
	suite.client = c
}

func skipNotSpecErrors(errs []error) []error {
	result := make([]error, 0, len(errs))
	for _, err := range errs {
		var vErr *validationerrors.Validation
		ok := errors.As(err, &vErr)
		if !ok || !strings.HasPrefix(vErr.Name, "spec.") {
			continue
		}

		result = append(result, err)
	}

	return result
}

func (suite *ReleaseControllerTestSuite) assembleInitObject(strObj string) client.Object {
	raw := []byte(strObj)

	metaType := new(runtime.TypeMeta)
	err := yaml.Unmarshal(raw, metaType)
	require.NoError(suite.T(), err)

	var obj client.Object

	switch metaType.Kind {
	case v1alpha1.ModuleSourceGVK.Kind:
		source := new(v1alpha1.ModuleSource)
		err = yaml.Unmarshal(raw, source)
		require.NoError(suite.T(), err)
		obj = source

	case v1alpha1.ModuleReleaseGVK.Kind:
		release := new(v1alpha1.ModuleRelease)
		err = yaml.Unmarshal(raw, release)
		require.NoError(suite.T(), err)
		obj = release
		suite.testMRName = release.Name

	case v1alpha2.ModuleUpdatePolicyGVK.Kind:
		policy := new(v1alpha2.ModuleUpdatePolicy)
		err = yaml.Unmarshal(raw, policy)
		require.NoError(suite.T(), err)
		obj = policy

	case v1alpha1.ModuleGVK.Kind:
		module := new(v1alpha1.Module)
		err = yaml.Unmarshal(raw, module)
		require.NoError(suite.T(), err)
		obj = module

	case v1alpha2.ModulePullOverrideGVK.Kind:
		mpo := new(v1alpha2.ModulePullOverride)
		err = yaml.Unmarshal(raw, mpo)
		require.NoError(suite.T(), err)
		obj = mpo

	case "DeckhouseRelease":
		release := new(v1alpha1.DeckhouseRelease)
		err = yaml.Unmarshal(raw, release)
		require.NoError(suite.T(), err)
		obj = release

	case "Secret":
		secret := new(corev1.Secret)
		err = yaml.Unmarshal(raw, secret)
		require.NoError(suite.T(), err)
		obj = secret
	}

	return obj
}

func (suite *ReleaseControllerTestSuite) fetchTestFileData(filename string) string {
	suite.testDataFileName = filename

	return suite.readTestFileData(filename)
}

// readTestFileData reads a fixture without registering it for the golden comparison.
func (suite *ReleaseControllerTestSuite) readTestFileData(filename string) string {
	dir := "./testdata/releases"
	data, err := os.ReadFile(filepath.Join(dir, filename))
	require.NoError(suite.T(), err)

	return string(data)
}

func (suite *ReleaseControllerTestSuite) getModuleRelease(name string) *v1alpha1.ModuleRelease {
	release := new(v1alpha1.ModuleRelease)
	err := suite.client.Get(context.TODO(), client.ObjectKey{Name: name}, release)
	require.NoError(suite.T(), err)

	return release
}

func (suite *ReleaseControllerTestSuite) fetchResults() []byte {
	got, err := reconcilertest.Snapshot(suite.Context(), suite.client, suite.client.Scheme(), reconcilertest.SnapshotSpec{
		Kinds: []schema.GroupVersionKind{
			v1alpha1.SchemeGroupVersion.WithKind("ModuleSource"),
			v1alpha1.SchemeGroupVersion.WithKind("ModuleRelease"),
			v1alpha1.SchemeGroupVersion.WithKind("Module"),
		},
		ObjectNormalizers: []reconcilertest.ObjectNormalizer{stripDeletionTimestamp},
	})
	require.NoError(suite.T(), err)

	return got
}

// stripDeletionTimestamp clears the non-deterministic deletionTimestamp field
// so golden snapshots stay stable.
func stripDeletionTimestamp(obj client.Object) {
	obj.SetDeletionTimestamp(nil)
}

type stubModulesManager struct {
	modulePhase addonmodules.ModuleRunPhase
	// pushed, when set, records the modules a run task was pushed for
	pushed *[]string
	// modules, when set, keeps the module returned for a name, so the values injected into it can be read back
	modules map[string]*addonmodules.BasicModule
	// disabled reports every module as disabled
	disabled bool
}

func (s stubModulesManager) AreModulesInited() bool {
	return true
}

func (s stubModulesManager) DisableModuleHooks(_ string) {
}

func (s stubModulesManager) GetModule(name string) *addonmodules.BasicModule {
	if bm, ok := s.modules[name]; ok {
		return bm
	}

	bm, _ := addonmodules.NewBasicModule(name, "", 900, nil, []byte{}, []byte{}, addonmodules.WithLogger(log.NewNop()))
	bm.SetPhase(addonmodules.Ready)
	if s.modulePhase != "" {
		bm.SetPhase(s.modulePhase)
	}

	if s.modules != nil {
		s.modules[name] = bm
	}

	return bm
}

func (s stubModulesManager) GetEnabledModuleNames() []string {
	return nil
}

func (s stubModulesManager) IsModuleEnabled(_ string) bool {
	return !s.disabled
}

func (s stubModulesManager) PushRunModuleTask(name string, _ bool) error {
	if s.pushed != nil {
		*s.pushed = append(*s.pushed, name)
	}

	return nil
}

func TestValidateModule(t *testing.T) {
	check := func(name string, failed bool, values addonutils.Values) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			def := moduletypes.Definition{
				Name:   name,
				Weight: 900,
				Path:   filepath.Join("./testdata", name),
			}

			err := def.Validate(values, log.NewNop())
			if !failed {
				require.NoError(t, err, "%s: unexpected error: %v", name, err)
			}

			if failed {
				require.Error(t, err, "%s: got nil error", name)
			}
		})
	}

	check("validation/module", false, nil)
	check("validation/module-not-valid", true, nil)
	check("validation/module-failed", true, nil)
	check("validation/module-values-failed", true, nil)
	check("validation/virtualization", false, addonutils.Values{
		"virtualMachineCIDRs": []any{},
		"dvcr": map[string]any{
			"storage": map[string]any{
				"persistentVolumeClaim": map[string]any{
					"size": "50G",
				},

				"type": "PersistentVolumeClaim",
			},
		},
	})
	check("validation/virtualization", true, nil)
}

var (
	basicReleaseTestData = `---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleSource
metadata:
  name: deckhouse
spec:
  registry:
    repo: registry.deckhouse.io/deckhouse/modules
    ca: ""
    dockerCfg: ""
    scheme: HTTPS
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleRelease
metadata:
  name: basic-module-v1.0.0
  labels:
    source: deckhouse
    module: basic-module
spec:
  moduleName: basic-module
  version: 1.0.0
  applyAfter: "2000-01-01T00:00:00Z"
status:
  phase: Pending
`
	concurrentDryRunTestData = `---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleSource
metadata:
  name: deckhouse
spec:
  registry:
    repo: registry.deckhouse.io/deckhouse/modules
    ca: ""
    dockerCfg: ""
    scheme: HTTPS
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleRelease
metadata:
  name: module-a-v1.0.0
  annotations:
    dryrun: "true"
  labels:
    source: deckhouse
    module: module-a
spec:
  moduleName: module-a
  version: 1.0.0
  applyAfter: "2000-01-01T00:00:00Z"
status:
  phase: Pending
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleRelease
metadata:
  name: module-b-v1.0.0
  annotations:
    dryrun: "true"
  labels:
    source: deckhouse
    module: module-b
spec:
  moduleName: module-b
  version: 1.0.0
  applyAfter: "2000-01-01T00:00:00Z"
status:
  phase: Pending
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleRelease
metadata:
  name: module-c-v1.0.0
  annotations:
    dryrun: "true"
  labels:
    source: deckhouse
    module: module-c
spec:
  moduleName: module-c
  version: 1.0.0
  applyAfter: "2000-01-01T00:00:00Z"
status:
  phase: Pending
`
)

// TestRegistrySpecChanged covers the fan-out of changed source registry settings to a deployed release:
// the settings reach the module, unless a ModulePullOverride has deployed it from another source.
// Applying them there made overridden modules pull <releaseSourceRepo>/<module>@<overrideDigest>, which
// does not exist, every time Deckhouse re-applied the source. An override from the release source pulls
// with these very settings, so its module keeps getting them. Besides the run task, every case checks
// which registry reached the module values: the run alone does not tell one source from another.
func (suite *ReleaseControllerTestSuite) TestRegistrySpecChanged() {
	const module = "sds-local-volume"

	cases := []struct {
		name     string
		file     string
		embedded bool
		disabled bool
		// injected is whether the registry of the release source reaches the module values
		injected bool
		pushed   []string
	}{
		{name: "settings reach a module served by the release", file: "registry-spec-changed.yaml", injected: true, pushed: []string{module}},
		{name: "settings skip a module overridden from another source", file: "registry-spec-changed-overridden.yaml"},
		{name: "settings reach a module overridden from the release source", file: "registry-spec-changed-overridden-same-source.yaml", injected: true, pushed: []string{module}},
		{name: "settings skip a module whose embedded copy is shipped", file: "registry-spec-changed.yaml", embedded: true},
		{name: "settings reach a disabled module without running it", file: "registry-spec-changed.yaml", disabled: true, injected: true},
	}

	for _, tc := range cases {
		suite.Run(tc.name, func() {
			suite.setupReleaseController(suite.fetchTestFileData(tc.file), withInstaller(&installermock.Installer{
				IsEmbeddedPresentFunc: func(string) bool { return tc.embedded },
			}))

			var pushed []string
			modules := make(map[string]*addonmodules.BasicModule)
			suite.ctr.moduleManager = stubModulesManager{pushed: &pushed, modules: modules, disabled: tc.disabled}

			mr := suite.getModuleRelease(suite.testMRName)
			_, err := suite.ctr.handleRelease(context.TODO(), mr)
			require.NoError(suite.T(), err)

			assert.Equal(suite.T(), tc.pushed, pushed)

			var want any
			if tc.injected {
				source := new(v1alpha1.ModuleSource)
				require.NoError(suite.T(), suite.client.Get(context.TODO(), client.ObjectKey{Name: mr.GetModuleSource()}, source))
				want = map[string]any{
					"base":      source.Spec.Registry.Repo,
					"dockercfg": source.Spec.Registry.DockerCFG,
					"scheme":    source.Spec.Registry.Scheme,
				}
			}
			assert.EqualValues(suite.T(), want, injectedRegistry(modules, module), "registry in the module values")

			_, set := suite.getModuleRelease(suite.testMRName).GetAnnotations()[v1alpha1.ModuleReleaseAnnotationRegistrySpecChanged]
			assert.False(suite.T(), set, "the annotation is handled in every case and must be dropped")
		})
	}
}

// TestOverriddenFromAnotherSource covers the decision behind skipping the registry settings: an override pulls
// the module from its active source, and a module that does not tell its active source counts as another one.
// An override that has not deployed the module does not count, a failing one that has deployed it does.
func (suite *ReleaseControllerTestSuite) TestOverriddenFromAnotherSource() {
	suite.testDataFileName = ""

	const release = `
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleRelease
metadata:
  labels:
    module: sds-local-volume
    source: deckhouse
  name: sds-local-volume-v0.3.19
  ownerReferences:
    - apiVersion: deckhouse.io/v1alpha1
      controller: true
      kind: ModuleSource
      name: deckhouse
      uid: 71d2300f-700b-452a-896a-6a3805f9cef7
spec:
  moduleName: sds-local-volume
  version: 0.3.19
status:
  phase: Deployed
`

	override := func(message, digest string) string {
		return fmt.Sprintf(`
---
apiVersion: deckhouse.io/v1alpha2
kind: ModulePullOverride
metadata:
  name: sds-local-volume
spec:
  imageTag: main
status:
  message: %q
  imageDigest: %q
`, message, digest)
	}

	deployed := override(v1alpha2.ModulePullOverrideMessageReady, "sha256:cafe")
	failing := override("Download error: MANIFEST_UNKNOWN", "sha256:cafe")
	neverDeployed := override("Download error: MANIFEST_UNKNOWN", "")

	module := func(source string) string {
		return fmt.Sprintf(`
---
apiVersion: deckhouse.io/v1alpha1
kind: Module
metadata:
  name: sds-local-volume
properties:
  source: %q
`, source)
	}

	cases := []struct {
		name string
		doc  string
		want bool
	}{
		{name: "no override", doc: release + module("deckhouse-dev"), want: false},
		{name: "override from the release source", doc: release + module("deckhouse") + deployed, want: false},
		{name: "override from another source", doc: release + module("deckhouse-dev") + deployed, want: true},
		{name: "failing override from another source", doc: release + module("deckhouse-dev") + failing, want: true},
		{name: "override from another source that never deployed", doc: release + module("deckhouse-dev") + neverDeployed, want: false},
		{name: "override of a module without an active source", doc: release + module("") + deployed, want: true},
		{name: "override of a module without the Module object", doc: release + deployed, want: true},
	}

	for _, tc := range cases {
		suite.Run(tc.name, func() {
			suite.setupReleaseController(tc.doc)

			got, err := suite.ctr.overriddenFromAnotherSource(context.TODO(), suite.getModuleRelease(suite.testMRName))
			require.NoError(suite.T(), err)
			assert.Equal(suite.T(), tc.want, got)
		})
	}
}

// injectedRegistry returns the registry values injected into the module, nil when the module got none
func injectedRegistry(modules map[string]*addonmodules.BasicModule, name string) any {
	module, ok := modules[name]
	if !ok {
		return nil
	}

	return module.GetValues(false)["registry"]
}

func (suite *ReleaseControllerTestSuite) TestRestartLoop() {
	ctx := suite.Context()

	suite.testDataFileName = ""

	suite.Run("no restart when no releases processed", func() {
		suite.setupReleaseController(basicReleaseTestData)

		// Mock shutdownFunc to track restart calls
		restartCalled := &atomic.Bool{}
		suite.ctr.shutdownFunc = func() error {
			restartCalled.Store(true)
			return nil
		}

		// Override ticker for faster testing
		suite.ctr.restartCheckTicker.Stop()
		suite.ctr.restartCheckTicker = time.NewTicker(50 * time.Millisecond)
		defer suite.ctr.restartCheckTicker.Stop()

		// Initialize state
		suite.ctr.readyForRestart.Store(true)
		suite.ctr.releaseWasProcessed.Store(false)
		suite.ctr.activeApplyCount.Store(0)

		// Start restart loop
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		go suite.ctr.restartLoop(ctx)

		// Wait a few ticks
		time.Sleep(200 * time.Millisecond)

		// Verify no restart occurred
		require.False(suite.T(), restartCalled.Load(), "restart should not be called when no releases processed")
	})

	suite.Run("restart when release processed and ready", func() {
		suite.setupReleaseController(basicReleaseTestData)

		restartCalled := &atomic.Bool{}
		suite.ctr.shutdownFunc = func() error {
			restartCalled.Store(true)
			return nil
		}

		// Override ticker for faster testing
		suite.ctr.restartCheckTicker.Stop()
		suite.ctr.restartCheckTicker = time.NewTicker(50 * time.Millisecond)
		defer suite.ctr.restartCheckTicker.Stop()

		// Set state for restart
		suite.ctr.readyForRestart.Store(true)
		suite.ctr.releaseWasProcessed.Store(true)
		suite.ctr.activeApplyCount.Store(0)

		// Start restart loop
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		go suite.ctr.restartLoop(ctx)

		// Wait for restart
		timeout := time.NewTimer(2 * time.Second)
		defer timeout.Stop()

		for i := 0; i < 50; i++ {
			if restartCalled.Load() {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}

		require.True(suite.T(), restartCalled.Load(), "restart should be called when conditions are met")
	})

	suite.Run("no restart when modules are active", func() {
		suite.setupReleaseController(basicReleaseTestData)

		restartCalled := &atomic.Bool{}
		suite.ctr.shutdownFunc = func() error {
			restartCalled.Store(true)
			return nil
		}

		// Override ticker for faster testing
		suite.ctr.restartCheckTicker.Stop()
		suite.ctr.restartCheckTicker = time.NewTicker(50 * time.Millisecond)
		defer suite.ctr.restartCheckTicker.Stop()

		// Set state with active modules
		suite.ctr.readyForRestart.Store(true)
		suite.ctr.releaseWasProcessed.Store(true)
		suite.ctr.activeApplyCount.Store(2) // Active modules

		// Start restart loop
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		go suite.ctr.restartLoop(ctx)

		// Wait several ticks
		time.Sleep(300 * time.Millisecond)

		require.False(suite.T(), restartCalled.Load(), "restart should not be called when modules are active")
		require.False(suite.T(), suite.ctr.readyForRestart.Load(), "readyForRestart should be false when modules are active")
	})

	suite.Run("readyForRestart set to true after modules finish", func() {
		suite.setupReleaseController(basicReleaseTestData)

		restartCalled := &atomic.Bool{}
		suite.ctr.shutdownFunc = func() error {
			restartCalled.Store(true)
			return nil
		}

		// Override ticker for faster testing
		suite.ctr.restartCheckTicker.Stop()
		suite.ctr.restartCheckTicker = time.NewTicker(50 * time.Millisecond)
		defer suite.ctr.restartCheckTicker.Stop()

		// Initial state with active modules
		suite.ctr.readyForRestart.Store(false)
		suite.ctr.releaseWasProcessed.Store(true)
		suite.ctr.activeApplyCount.Store(1)

		// Start restart loop
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		go suite.ctr.restartLoop(ctx)

		// Wait a bit, then simulate modules finishing
		time.Sleep(100 * time.Millisecond)
		suite.ctr.activeApplyCount.Store(0)

		// Wait for readyForRestart to be set
		for i := 0; i < 50; i++ {
			if suite.ctr.readyForRestart.Load() {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}

		require.True(suite.T(), suite.ctr.readyForRestart.Load(), "readyForRestart should be true after modules finish")

		// Wait for restart
		for i := 0; i < 50; i++ {
			if restartCalled.Load() {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}

		require.True(suite.T(), restartCalled.Load(), "restart should be called after readyForRestart is set")
	})

	suite.Run("context cancellation stops restart loop", func() {
		suite.setupReleaseController(basicReleaseTestData)

		restartCalled := &atomic.Bool{}
		suite.ctr.shutdownFunc = func() error {
			restartCalled.Store(true)
			return nil
		}

		// Override ticker for faster testing
		suite.ctr.restartCheckTicker.Stop()
		suite.ctr.restartCheckTicker = time.NewTicker(50 * time.Millisecond)
		defer suite.ctr.restartCheckTicker.Stop()

		// Set state that would normally trigger restart
		suite.ctr.readyForRestart.Store(true)
		suite.ctr.releaseWasProcessed.Store(true)
		suite.ctr.activeApplyCount.Store(0)

		// Start restart loop with cancellable context
		ctx, cancel := context.WithCancel(ctx)
		go suite.ctr.restartLoop(ctx)

		// Cancel context immediately
		cancel()

		// Wait a bit to ensure loop would have had chance to restart
		time.Sleep(200 * time.Millisecond)

		require.False(suite.T(), restartCalled.Load(), "restart should not be called after context cancellation")
	})

	suite.Run("edge case - rapid state changes", func() {
		suite.setupReleaseController(basicReleaseTestData)

		restartCalled := &atomic.Bool{}
		suite.ctr.shutdownFunc = func() error {
			restartCalled.Store(true)
			return nil
		}

		// Very fast ticker to test rapid state changes
		suite.ctr.restartCheckTicker.Stop()
		suite.ctr.restartCheckTicker = time.NewTicker(10 * time.Millisecond)
		defer suite.ctr.restartCheckTicker.Stop()

		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		go suite.ctr.restartLoop(ctx)

		// Rapidly change states
		for i := 0; i < 10; i++ {
			suite.ctr.activeApplyCount.Store(int32(i % 3))
			suite.ctr.releaseWasProcessed.Store(i%2 == 0)
			suite.ctr.readyForRestart.Store(i%2 == 1)
			time.Sleep(25 * time.Millisecond)
		}

		// Set final state for restart
		suite.ctr.activeApplyCount.Store(0)
		suite.ctr.releaseWasProcessed.Store(true)
		suite.ctr.readyForRestart.Store(true)

		// Wait for restart
		for i := 0; i < 200; i++ {
			if restartCalled.Load() {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}

		require.True(suite.T(), restartCalled.Load(), "restart should eventually be called despite rapid state changes")
	})

	suite.Run("concurrent module apply tracking", func() {
		suite.setupReleaseController(concurrentDryRunTestData)

		restartCalled := &atomic.Bool{}
		suite.ctr.shutdownFunc = func() error {
			restartCalled.Store(true)
			return nil
		}

		// Override ticker for faster testing
		suite.ctr.restartCheckTicker.Stop()
		suite.ctr.restartCheckTicker = time.NewTicker(50 * time.Millisecond)
		defer suite.ctr.restartCheckTicker.Stop()

		// Initial state
		suite.ctr.readyForRestart.Store(true)
		suite.ctr.releaseWasProcessed.Store(false)
		suite.ctr.activeApplyCount.Store(0)

		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		go suite.ctr.restartLoop(ctx)

		// Simulate concurrent module applies
		const numModules = 3
		var wg sync.WaitGroup

		for i := 0; i < numModules; i++ {
			wg.Add(1)
			go func(_ int) {
				defer wg.Done()

				// Simulate module apply start
				suite.ctr.activeApplyCount.Add(1)
				suite.ctr.releaseWasProcessed.Store(true)

				// Hold for a while to simulate processing
				time.Sleep(200 * time.Millisecond)

				// Simulate module apply finish
				suite.ctr.activeApplyCount.Add(-1)
			}(i)

			// Stagger starts slightly
			time.Sleep(20 * time.Millisecond)
		}

		// Wait for all modules to start
		time.Sleep(100 * time.Millisecond)

		// Verify restart is not called while modules are active
		require.False(suite.T(), restartCalled.Load(), "restart should not be called while modules are active")
		require.True(suite.T(), suite.ctr.activeApplyCount.Load() > 0, "should have active modules")

		// Wait for all modules to complete
		wg.Wait()

		// Wait for restart to be triggered
		for i := 0; i < 50; i++ {
			if restartCalled.Load() {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}

		require.Equal(suite.T(), int32(0), suite.ctr.activeApplyCount.Load(), "all modules should be finished")
		require.True(suite.T(), restartCalled.Load(), "restart should be called after all modules finish")
	})
}

var (
	sequentialProcessingTestData = `---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleSource
metadata:
  name: deckhouse
spec:
  registry:
    repo: registry.deckhouse.io/deckhouse/modules
    ca: ""
    dockerCfg: ""
    scheme: HTTPS
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleRelease
metadata:
  name: upmeter-v1.70.0
  labels:
    source: deckhouse
    module: upmeter
spec:
  moduleName: upmeter
  version: 1.70.0
  applyAfter: "2000-01-01T00:00:00Z"
status:
  phase: Pending
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleRelease
metadata:
  name: upmeter-v1.71.0
  labels:
    source: deckhouse
    module: upmeter
spec:
  moduleName: upmeter
  version: 1.71.0
  applyAfter: "2000-01-01T00:00:00Z"
status:
  phase: Pending
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleRelease
metadata:
  name: upmeter-v1.72.0
  labels:
    source: deckhouse
    module: upmeter
spec:
  moduleName: upmeter
  version: 1.72.0
  applyAfter: "2000-01-01T00:00:00Z"
status:
  phase: Pending
---
apiVersion: deckhouse.io/v1alpha1
kind: Module
metadata:
  name: upmeter
status:
  phase: Ready
`
	mixedProcessingTestData = `---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleSource
metadata:
  name: deckhouse
spec:
  registry:
    repo: registry.deckhouse.io/deckhouse/modules
    ca: ""
    dockerCfg: ""
    scheme: HTTPS
---
apiVersion: deckhouse.io/v1alpha2
kind: ModuleUpdatePolicy
metadata:
  name: test-policy
spec:
  releaseChannel: Stable
  update:
    mode: Auto
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleRelease
metadata:
  name: parca-1.26.2
  labels:
    source: deckhouse
    module: parca
    modules.deckhouse.io/update-policy: test-policy
spec:
  moduleName: parca
  version: 1.26.2
  weight: 200
  applyAfter: "2000-01-01T00:00:00Z"
status:
  phase: Pending
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleRelease
metadata:
  name: commander-1.0.3
  labels:
    source: deckhouse
    module: commander
    modules.deckhouse.io/update-policy: test-policy
spec:
  moduleName: commander
  version: 1.0.3
  weight: 300
  applyAfter: "2000-01-01T00:00:00Z"
status:
  phase: Pending
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleRelease
metadata:
  name: upmeter-v1.70.0
  labels:
    source: deckhouse
    module: upmeter
    modules.deckhouse.io/update-policy: test-policy
spec:
  moduleName: upmeter
  version: 1.70.0
  weight: 100
  applyAfter: "2000-01-01T00:00:00Z"
status:
  phase: Pending
---
apiVersion: deckhouse.io/v1alpha1
kind: Module
metadata:
  name: upmeter
status:
  phase: Ready
---
apiVersion: deckhouse.io/v1alpha1
kind: Module
metadata:
  name: parca
status:
  phase: Ready
---
apiVersion: deckhouse.io/v1alpha1
kind: Module
metadata:
  name: commander
status:
  phase: Ready
`
)

func (suite *ReleaseControllerTestSuite) TestConcurrentModuleRestartFlow() {
	ctx := suite.Context()

	dependency.TestDC.CRClient.ImageMock.Return(&crfake.FakeImage{
		ManifestStub: func() (*crv1.Manifest, error) {
			return &crv1.Manifest{
				Layers: []crv1.Descriptor{},
			}, nil
		},
		LayersStub: func() ([]crv1.Layer, error) {
			return []crv1.Layer{&utils.FakeLayer{}}, nil
		},
	}, nil)

	suite.Run("concurrent dry run releases", func() {
		suite.setupReleaseController(concurrentDryRunTestData)

		// Override ticker for faster testing
		suite.ctr.restartCheckTicker.Stop()
		suite.ctr.restartCheckTicker = time.NewTicker(100 * time.Millisecond)
		defer suite.ctr.restartCheckTicker.Stop()

		// Initialize readyForRestart as done in controller
		suite.ctr.readyForRestart.Store(true)

		// Track restart calls
		restartCalled := &atomic.Bool{}
		suite.ctr.shutdownFunc = func() error {
			restartCalled.Store(true)
			return nil
		}

		ctx, cancel := context.WithCancel(ctx)
		defer cancel()

		// Start the restart monitoring goroutine
		go suite.ctr.restartLoop(ctx)

		const numModules = 3
		var wg sync.WaitGroup
		moduleStarted := make(chan struct{}, numModules)
		allowCompletion := make(chan struct{})

		// Function to simulate concurrent module processing
		applyReleaseWithControl := func(releaseName string) {
			defer wg.Done()

			mr := suite.getModuleRelease(releaseName)

			// Simulate applyRelease behavior
			suite.ctr.activeApplyCount.Add(1)
			defer func() {
				suite.ctr.activeApplyCount.Add(-1)
				suite.ctr.releaseWasProcessed.Store(true)
			}()

			moduleStarted <- struct{}{}
			<-allowCompletion

			// Simulate processing time
			time.Sleep(50 * time.Millisecond)

			_, err := suite.ctr.handleRelease(ctx, mr)
			require.NoError(suite.T(), err)
		}

		// Start concurrent processing with staggered timing
		releases := []string{"module-a-v1.0.0", "module-b-v1.0.0", "module-c-v1.0.0"}
		for i, releaseName := range releases {
			wg.Add(1)
			go func(name string, delay time.Duration) {
				time.Sleep(delay)
				applyReleaseWithControl(name)
			}(releaseName, time.Duration(i)*500*time.Millisecond)
		}

		// Wait for all modules to start
		for range numModules {
			<-moduleStarted
		}

		// Verify concurrent state
		require.Equal(suite.T(), int32(numModules), suite.ctr.activeApplyCount.Load())
		require.False(suite.T(), restartCalled.Load(), "restart should not be called while modules are active")

		// Allow completion
		close(allowCompletion)
		wg.Wait()

		// Wait for restart trigger with timeout
		for range 50 {
			if restartCalled.Load() {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}

		// Verify final state
		require.True(suite.T(), restartCalled.Load(), "restart should be triggered after graceful delay")
		require.Equal(suite.T(), int32(0), suite.ctr.activeApplyCount.Load(), "no modules should be active")
	})

	suite.Run("sequential module processing", func() {
		suite.setupReleaseController(sequentialProcessingTestData)

		// Test sequential processing doesn't trigger restart prematurely
		releases := []string{"upmeter-v1.70.0", "upmeter-v1.71.0", "upmeter-v1.72.0"}

		for _, releaseName := range releases {
			mr := suite.getModuleRelease(releaseName)
			_, err := suite.ctr.handleRelease(ctx, mr)
			require.NoError(suite.T(), err)

			// Verify sequential processing
			require.Equal(suite.T(), int32(0), suite.ctr.activeApplyCount.Load(),
				"active count should be 0 between sequential releases")
		}
	})

	suite.Run("mixed concurrent and sequential", func() {
		suite.setupReleaseController(mixedProcessingTestData)

		concurrentReleases := []string{"commander-1.0.3", "upmeter-v1.70.0"}

		repeatTest(func() {
			// First process some releases sequentially
			mr1 := suite.getModuleRelease("parca-1.26.2")
			_, err := suite.ctr.handleRelease(ctx, mr1)
			require.NoError(suite.T(), err)

			// Then simulate concurrent processing
			var wg sync.WaitGroup

			for _, releaseName := range concurrentReleases {
				wg.Add(1)
				go func(name string) {
					defer wg.Done()
					mr := suite.getModuleRelease(name)
					_, err := suite.ctr.handleRelease(ctx, mr)
					require.NoError(suite.T(), err)
				}(releaseName)
			}

			wg.Wait()
		})

		// Verify all releases processed successfully
		for _, releaseName := range append([]string{"parca-1.26.2"}, concurrentReleases...) {
			mr := suite.getModuleRelease(releaseName)
			require.NotEqual(suite.T(), v1alpha1.ModuleReleasePhasePending, mr.Status.Phase,
				"release %s should not be in pending state", releaseName)
		}
	})
}

const repeatCount = 5

func repeatTest(fn func()) {
	for range repeatCount {
		fn()
	}
}

func (suite *ReleaseControllerTestSuite) TestResetConfigurationErrorMetric() {
	// Disable golden file checking for these tests
	suite.testDataFileName = ""

	const moduleName = "test-module"

	suite.Run("metric is expired from group", func() {
		// Setup metric storage with new registry to isolate metrics
		metricStorage := metricstorage.NewMetricStorage(
			metricstorage.WithNewRegistry(),
			metricstorage.WithLogger(log.NewNop()),
		)

		release := &v1alpha1.ModuleRelease{
			ObjectMeta: metav1.ObjectMeta{
				Name: "test-module-v1.2.3",
			},
			Spec: v1alpha1.ModuleReleaseSpec{
				ModuleName: moduleName,
				Version:    "1.2.3",
			},
		}

		r := &reconciler{
			metricStorage: metricStorage,
			log:           log.NewNop(),
		}

		// First, set metric using Grouped to simulate an existing error
		groupName := metrics.ModuleReleaseMetricsGroupName(release.GetModuleName(), release.GetVersion().String())
		metricStorage.Grouped().GaugeSet(
			groupName,
			metrics.ModuleConfigurationError,
			1,
			metrics.ModuleConfigurationErrorLabels(release.GetModuleName(), release.GetVersion().String(), "some error"),
		)

		// Verify metric exists with value 1
		metricFamilies, err := metricStorage.Gather()
		require.NoError(suite.T(), err)
		initialValue := suite.getMetricValue(metricFamilies, metrics.ModuleConfigurationError, release)
		assert.Equal(suite.T(), 1.0, initialValue, "%s metric should be 1 before reset", metrics.ModuleConfigurationError)

		// Call the reset function - this should expire the metric from the group
		r.resetConfigurationErrorMetric(release)

		// Verify metric is expired (not found or returns -1)
		metricFamilies, err = metricStorage.Gather()
		require.NoError(suite.T(), err)
		resetValue := suite.getMetricValue(metricFamilies, metrics.ModuleConfigurationError, release)
		// After ExpireGroupMetricByName, the metric should be removed from the group
		// getMetricValue returns -1 if metric is not found
		assert.Equal(suite.T(), -1.0, resetValue, "%s metric should be expired (not found) after calling reset function", metrics.ModuleConfigurationError)
	})

	suite.Run("metric expiration is idempotent", func() {
		metricStorage := metricstorage.NewMetricStorage(
			metricstorage.WithNewRegistry(),
			metricstorage.WithLogger(log.NewNop()),
		)

		release := &v1alpha1.ModuleRelease{
			ObjectMeta: metav1.ObjectMeta{Name: "test-module-v1.0.0"},
			Spec: v1alpha1.ModuleReleaseSpec{
				ModuleName: moduleName,
				Version:    "1.0.0",
			},
		}

		r := &reconciler{
			metricStorage: metricStorage,
			log:           log.NewNop(),
		}

		// Call the reset function without setting any metric first
		// This should not panic or error - it's a no-op if metric doesn't exist
		r.resetConfigurationErrorMetric(release)

		// Verify metric is not found (expected behavior)
		metricFamilies, err := metricStorage.Gather()
		require.NoError(suite.T(), err)
		value := suite.getMetricValue(metricFamilies, metrics.ModuleConfigurationError, release)
		assert.Equal(suite.T(), -1.0, value, "%s metric should not be found when it was never set", metrics.ModuleConfigurationError)

		// Call again to verify idempotency
		r.resetConfigurationErrorMetric(release)

		metricFamilies, err = metricStorage.Gather()
		require.NoError(suite.T(), err)
		value = suite.getMetricValue(metricFamilies, metrics.ModuleConfigurationError, release)
		assert.Equal(suite.T(), -1.0, value, "%s metric should still not be found after second reset", metrics.ModuleConfigurationError)
	})
}

// releaseMetricLabels returns the labels of the release metric series gathered for the release
func (suite *ReleaseControllerTestSuite) releaseMetricLabels(storage *metricstorage.MetricStorage, releaseName string) map[string]string {
	families, err := storage.Gather()
	require.NoError(suite.T(), err)

	for _, family := range families {
		if family.GetName() != releaseUpdater.ModuleReleaseBlockedMetricName {
			continue
		}

		for _, metric := range family.GetMetric() {
			labels := make(map[string]string)
			for _, labelPair := range metric.GetLabel() {
				labels[labelPair.GetName()] = labelPair.GetValue()
			}

			if labels[metrics.LabelName] == releaseName {
				return labels
			}
		}
	}

	return nil
}

// Helper function to get metric value from gathered metrics
func (suite *ReleaseControllerTestSuite) getMetricValue(metricFamilies []*promdto.MetricFamily, metricName string, release *v1alpha1.ModuleRelease) float64 {
	for _, family := range metricFamilies {
		if family.GetName() != metricName {
			continue
		}

		for _, metric := range family.GetMetric() {
			labels := make(map[string]string)
			for _, labelPair := range metric.GetLabel() {
				labels[labelPair.GetName()] = labelPair.GetValue()
			}

			if labels["module"] == release.GetModuleName() && labels["version"] == release.GetVersion().String() {
				if metric.GetGauge() != nil {
					return metric.GetGauge().GetValue()
				}
			}
		}
	}

	return -1 // Not found
}

// deletedReleaseYAML is a deployed release under deletion and its module served by it.
const deletedReleaseYAML = `
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleRelease
metadata:
  deletionTimestamp: "2024-05-03T21:00:00Z"
  finalizers:
    - modules.deckhouse.io/exist-on-fs
  labels:
    module: parca
    source: foxtrot
    status: deployed
  name: parca-v1.4.3
spec:
  moduleName: parca
  version: 1.4.3
  weight: 900
status:
  phase: Terminating
---
apiVersion: deckhouse.io/v1alpha1
kind: Module
metadata:
  name: parca
properties:
  source: %s
  version: v1.4.3
  updatePolicy: foxtrot-alpha
status:
  phase: Ready
  hooksState: "ok"
  conditions:
    - type: EnabledByModuleConfig
      status: "True"
    - type: EnabledByModuleManager
      status: "True"
    - type: IsReady
      status: "True"
    - type: LastReleaseDeployed
      status: "True"
`

func (suite *ReleaseControllerTestSuite) TestDeleteDeployedRelease() {
	suite.Run("downloaded module is reset to not installed", func() {
		suite.testDataFileName = ""
		uninstalled := ""
		suite.setupReleaseController(fmt.Sprintf(deletedReleaseYAML, "foxtrot"), withInstaller(&installermock.Installer{
			UninstallFunc: func(_ context.Context, module string) error {
				uninstalled = module
				return nil
			},
		}))

		_, err := suite.ctr.deleteRelease(context.TODO(), suite.getModuleRelease("parca-v1.4.3"))
		require.NoError(suite.T(), err)
		suite.Equal("parca", uninstalled)

		module := new(v1alpha1.Module)
		require.NoError(suite.T(), suite.client.Get(context.TODO(), client.ObjectKey{Name: "parca"}, module))
		suite.Empty(module.Properties.Version)
		suite.Equal("foxtrot", module.Properties.Source)
		suite.Equal("foxtrot-alpha", module.Properties.UpdatePolicy)
		suite.Equal(v1alpha1.ModulePhaseAvailable, module.Status.Phase)
		suite.Empty(module.Status.HooksState)
		suite.True(module.IsCondition(v1alpha1.ModuleConditionIsReady, corev1.ConditionFalse))
		suite.True(module.IsCondition(v1alpha1.ModuleConditionEnabledByModuleManager, corev1.ConditionFalse))
		suite.True(module.IsCondition(v1alpha1.ModuleConditionLastReleaseDeployed, corev1.ConditionUnknown))
		suite.True(module.IsCondition(v1alpha1.ModuleConditionEnabledByModuleConfig, corev1.ConditionTrue))
	})

	suite.Run("embedded module keeps its status", func() {
		suite.testDataFileName = ""
		suite.setupReleaseController(fmt.Sprintf(deletedReleaseYAML, "Embedded"))

		_, err := suite.ctr.deleteRelease(context.TODO(), suite.getModuleRelease("parca-v1.4.3"))
		require.NoError(suite.T(), err)

		module := new(v1alpha1.Module)
		require.NoError(suite.T(), suite.client.Get(context.TODO(), client.ObjectKey{Name: "parca"}, module))
		suite.Equal("v1.4.3", module.Properties.Version)
		suite.Equal(v1alpha1.ModulePhaseReady, module.Status.Phase)
		suite.True(module.IsCondition(v1alpha1.ModuleConditionIsReady, corev1.ConditionTrue))
	})
}

// A scrape can read the metric storage at any moment of a reconcile. Each API call of the
// reconciler stands for such a moment: once the series of a pending release is published,
// it must be there at every one of them, or Prometheus marks it stale and the alerts over it
// resolve and fire again.
func (suite *ReleaseControllerTestSuite) TestReleaseMetricIsKeptDuringReconcile() {
	var (
		storage   *metricstorage.MetricStorage
		published bool
		missing   []string
	)

	check := func(call string) {
		if published && !hasReleaseMetric(suite.T(), storage, suite.testMRName) {
			missing = append(missing, call)
		}
	}

	observe := func(r *reconciler) {
		r.init = new(sync.WaitGroup)
		storage = metricstorage.NewMetricStorage(metricstorage.WithNewRegistry(), metricstorage.WithLogger(log.NewNop()))
		r.metricsUpdater = releaseUpdater.NewMetricsUpdater(storage, releaseUpdater.ModuleReleaseBlockedMetricName)
		r.client = interceptor.NewClient(suite.Suite.Client().Client.(client.WithWatch), interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				check("get")
				return c.Get(ctx, key, obj, opts...)
			},
			List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
				check("list")
				return c.List(ctx, list, opts...)
			},
			Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
				check("update")
				return c.Update(ctx, obj, opts...)
			},
			Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
				check("patch")
				return c.Patch(ctx, obj, patch, opts...)
			},
			SubResourceUpdate: func(ctx context.Context, c client.Client, subResource string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
				check("status update")
				return c.SubResource(subResource).Update(ctx, obj, opts...)
			},
			SubResourcePatch: func(ctx context.Context, c client.Client, subResource string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
				check("status patch")
				return c.SubResource(subResource).Patch(ctx, obj, patch, opts...)
			},
		})
	}

	reconcile := func() {
		_, err := suite.ctr.Reconcile(suite.Context(), ctrl.Request{NamespacedName: client.ObjectKey{Name: suite.testMRName}})
		require.NoError(suite.T(), err)
	}

	suite.Run("pending release awaiting manual approval", func() {
		published, missing = false, nil
		suite.setupReleaseController(suite.fetchTestFileData("manual-mode-release-not-approved.yaml"), observe)
		// the reconciles below differ from the golden scenario
		suite.testDataFileName = ""

		for range repeatCount {
			reconcile()
			if hasReleaseMetric(suite.T(), storage, suite.testMRName) {
				published = true
			}
		}

		require.True(suite.T(), published, "the release metric is never published")
		require.Equal(suite.T(), v1alpha1.ModuleReleasePhasePending, suite.getModuleRelease(suite.testMRName).Status.Phase)
		assert.Empty(suite.T(), missing, "the release metric is missing during these API calls of a reconcile")
	})

	suite.Run("deployed release has no series", func() {
		published, missing = false, nil
		suite.setupReleaseController(suite.fetchTestFileData("manual-mode-release-approved.yaml"), observe)
		suite.testDataFileName = ""

		for range repeatCount {
			reconcile()
		}

		require.Equal(suite.T(), v1alpha1.ModuleReleasePhaseDeployed, suite.getModuleRelease(suite.testMRName).Status.Phase)
		assert.False(suite.T(), hasReleaseMetric(suite.T(), storage, suite.testMRName), "a deployed release keeps the metric")
	})

	suite.Run("deleted release has no series", func() {
		published, missing = false, nil
		suite.setupReleaseController(suite.fetchTestFileData("manual-mode-release-not-approved.yaml"), observe)
		suite.testDataFileName = ""

		for range repeatCount {
			reconcile()
		}
		require.True(suite.T(), hasReleaseMetric(suite.T(), storage, suite.testMRName), "the release metric is never published")

		published = false
		require.NoError(suite.T(), suite.client.Delete(suite.Context(), suite.getModuleRelease(suite.testMRName)))
		reconcile()

		assert.False(suite.T(), hasReleaseMetric(suite.T(), storage, suite.testMRName), "a deleted release keeps the metric")
	})

	suite.Run("release awaiting the module has no series", func() {
		published, missing = false, nil
		suite.setupReleaseController(suite.fetchTestFileData("manual-mode-minor-release-not-approved.yaml"), observe)
		suite.testDataFileName = ""
		// the fixture has the deployed release too
		suite.testMRName = "echo-v0.5.0"

		for range repeatCount {
			reconcile()
		}
		require.True(suite.T(), hasReleaseMetric(suite.T(), storage, suite.testMRName), "the release metric is never published")

		module := new(v1alpha1.Module)
		require.NoError(suite.T(), suite.client.Get(suite.Context(), client.ObjectKey{Name: "echo"}, module))
		module.Status.Phase = v1alpha1.ModulePhaseError
		require.NoError(suite.T(), suite.client.Status().Update(suite.Context(), module))
		reconcile()

		require.Equal(suite.T(), "awaiting for module v0.4.69 to be ready", suite.getModuleRelease(suite.testMRName).Status.Message)
		assert.False(suite.T(), hasReleaseMetric(suite.T(), storage, suite.testMRName), "a release awaiting the module keeps the metric")
	})

	suite.Run("release without its update policy has no series", func() {
		published, missing = false, nil
		suite.setupReleaseController(suite.fetchTestFileData("manual-mode-release-not-approved.yaml"), observe)
		suite.testDataFileName = ""

		for range repeatCount {
			reconcile()
		}
		require.True(suite.T(), hasReleaseMetric(suite.T(), storage, suite.testMRName), "the release metric is never published")

		require.NoError(suite.T(), suite.client.Delete(suite.Context(), &v1alpha2.ModuleUpdatePolicy{ObjectMeta: metav1.ObjectMeta{Name: "echo"}}))
		reconcile()

		require.Equal(suite.T(), "Update policy echo not found", suite.getModuleRelease(suite.testMRName).Status.Message)
		assert.False(suite.T(), hasReleaseMetric(suite.T(), storage, suite.testMRName), "a release without its update policy keeps the metric")
	})
}

func hasReleaseMetric(t *testing.T, storage *metricstorage.MetricStorage, release string) bool {
	t.Helper()

	families, err := storage.Gather()
	require.NoError(t, err)

	for _, family := range families {
		if family.GetName() != releaseUpdater.ModuleReleaseBlockedMetricName {
			continue
		}
		for _, metric := range family.GetMetric() {
			for _, label := range metric.GetLabel() {
				if label.GetName() == metrics.LabelName && label.GetValue() == release {
					return true
				}
			}
		}
	}

	return false
}
