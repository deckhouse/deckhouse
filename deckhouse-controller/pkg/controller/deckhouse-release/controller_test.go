/*
Copyright 2024 Flant JSC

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

package deckhouse_release

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	addonapp "github.com/flant/addon-operator/pkg/app"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"github.com/tidwall/sjson"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/app"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/metrics"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha2"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/envconfig"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/helpers"
	updater "github.com/deckhouse/deckhouse/deckhouse-controller/pkg/releaseupdater"
	"github.com/deckhouse/deckhouse/go_lib/dependency"
	"github.com/deckhouse/deckhouse/go_lib/dependency/cr"
	"github.com/deckhouse/deckhouse/go_lib/dependency/requirements"
	"github.com/deckhouse/deckhouse/go_lib/hooks/update"
	"github.com/deckhouse/deckhouse/go_lib/libapi"
	"github.com/deckhouse/deckhouse/pkg/log"
	metricstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
	"github.com/deckhouse/deckhouse/testing/controller/reconcilertest"
)

var embeddedMUP = &v1alpha2.ModuleUpdatePolicySpec{
	Update: v1alpha2.ModuleUpdatePolicySpecUpdate{
		Mode: v1alpha2.UpdateModeAuto.String(),
	},
	ReleaseChannel: "Stable",
}

var initValues = `{
	"global": {
		"clusterIsBootstrapped": true,
		"clusterConfiguration": {
			"kubernetesVersion": "1.35"
		},
		"modulesImages": {
			"registry": {
				"base": "my.registry.com/deckhouse"
			}
		}
	},
	"deckhouse": {
		"bundle": "Default",
		"internal": {},
		"releaseChannel": "Stable",
		"update": {
			"mode": "Auto",
			"windows": [{"from": "00:00", "to": "23:00"}]
		}
	}
}`

func TestControllerTestSuite(t *testing.T) {
	suite.Run(t, new(ControllerTestSuite))
}

type ControllerTestSuite struct {
	reconcilertest.Suite

	ctr *deckhouseReleaseReconciler

	backupTZ *time.Location
}

func (suite *ControllerTestSuite) SetupSuite() {
	suite.Init(reconcilertest.Config{
		StatusSubresources: []client.Object{&v1alpha1.DeckhouseRelease{}},
		SnapshotKinds: []schema.GroupVersionKind{
			v1alpha1.SchemeGroupVersion.WithKind(v1alpha1.DeckhouseReleaseKind),
			corev1.SchemeGroupVersion.WithKind("Pod"),
			appsv1.SchemeGroupVersion.WithKind("Deployment"),
			corev1.SchemeGroupVersion.WithKind("ConfigMap"),
		},
		GoldenMode: reconcilertest.PerDocument,
	})
	suite.backupTZ = time.Local
	time.Local = dependency.TestTimeZone
}

func (suite *ControllerTestSuite) SetupSubTest() {
	dependency.TestDC.CRClient = cr.NewClientMock(suite.T())
	dependency.TestDC.CRClient.DigestMock.Optional().Return("sha256:test", nil)
	dependency.TestDC.HTTPClient.DoMock.
		Expect(&http.Request{}).
		Return(&http.Response{
			StatusCode: http.StatusOK,
		}, nil)
}

func (suite *ControllerTestSuite) TearDownSuite() {
	time.Local = suite.backupTZ
}

func (suite *ControllerTestSuite) TearDownSubTest() {
	suite.AssertGolden()
}

func (suite *ControllerTestSuite) setupController(
	filename string,
	initValues string,
	mup *v1alpha2.ModuleUpdatePolicySpec,
	options ...reconcilerOption,
) {
	suite.setupControllerSettings(filename, initValues, newDeckhouseSettings(mup), options...)
}

func (suite *ControllerTestSuite) setupControllerSettings(
	filename string,
	initValues string,
	ds *helpers.DeckhouseSettings,
	options ...reconcilerOption,
) {
	suite.SeedRaw(filename, []byte(fetchTestFileData(suite.T(), filename, initValues)))
	suite.ctr = newDeckhouseReleaseReconciler(suite.Client(), ds, options...)
}

func (suite *ControllerTestSuite) TestCreateReconcile() {
	ctx := context.Background()

	suite.Run("Set initial state", func() {
		suite.setupController("set-initial-state.yaml", initValues, embeddedMUP)
		dr := suite.getDeckhouseRelease("v1.26.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Update out of window", func() {
		mup := embeddedMUP.DeepCopy()
		mup.Update.Windows = update.Windows{{From: "8:00", To: "10:00"}}

		suite.setupController("update-out-of-window.yaml", initValues, mup)
		dr := suite.getDeckhouseRelease("v1.26.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("No update windows configured", func() {
		values, err := sjson.SetRaw(initValues, "deckhouse.releaseChannel", `"Alpha"`)
		require.NoError(suite.T(), err)

		suite.setupController("no-update-windows-configured.yaml", values, embeddedMUP)
		dr := suite.getDeckhouseRelease("v1.26.0")
		_, err = suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Update out of day window", func() {
		mup := embeddedMUP.DeepCopy()
		mup.Update.Windows = update.Windows{{From: "8:00", To: "23:00", Days: []string{"Mon", "Tue"}}}

		suite.setupController("update-out-of-day-window.yaml", initValues, mup)
		dr := suite.getDeckhouseRelease("v1.26.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Loop until deploy: canary", func() {
		dc := newDependencyContainer(suite.T())

		mup := embeddedMUP.DeepCopy()
		mup.Update.Windows = update.Windows{{From: "8:00", To: "23:00", Days: []string{"Mon", "Tue"}}}

		suite.setupController("loop-until-deploy-canary.yaml", initValues, mup, withDependencyContainer(dc))
		suite.loopUntilDeploy(dc, "v1.26.0")
	})

	suite.Run("Update in day window", func() {
		mup := embeddedMUP.DeepCopy()
		mup.Update.Windows = update.Windows{{From: "8:00", To: "23:00", Days: []string{"Fri", "Sun", "Thu"}}}

		suite.setupController("update-in-day-window.yaml", initValues, mup)
		dr := suite.getDeckhouseRelease("v1.26.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Shutdown and evicted pods", func() {
		suite.setupController("shutdown-and-evicted-pods.yaml", initValues, embeddedMUP)
		dr := suite.getDeckhouseRelease("v1.26.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Patch awaits update window", func() {
		mup := embeddedMUP.DeepCopy()
		mup.Update.Windows = update.Windows{{From: "8:00", To: "8:01"}}

		suite.setupController("patch-awaits-update-window.yaml", initValues, mup)
		dr := suite.getDeckhouseRelease("v1.26.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
		dr = suite.getDeckhouseRelease("v1.25.1")
		_, err = suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Deckhouse previous release is not ready", func() {
		mup := embeddedMUP.DeepCopy()
		mup.Update.Windows = update.Windows{{From: "00:00", To: "23:59"}}

		dependency.TestDC.HTTPClient.DoMock.
			Expect(&http.Request{}).
			Return(&http.Response{
				StatusCode: http.StatusInternalServerError,
			}, errors.New("some internal error"))

		suite.setupController("deckhouse-previous-release-is-not-ready.yaml", initValues, mup)
		dr := suite.getDeckhouseRelease("v1.26.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Manual approval mode is set", func() {
		mup := embeddedMUP.DeepCopy()
		mup.Update.Mode = v1alpha2.UpdateModeManual.String()

		suite.setupController("manual-approval-mode-is-set.yaml", initValues, mup)
		dr := suite.getDeckhouseRelease("v1.26.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("After setting manual approve", func() {
		mup := embeddedMUP.DeepCopy()
		mup.Update.Mode = v1alpha2.UpdateModeManual.String()

		suite.setupController("after-setting-manual-approve.yaml", initValues, mup)
		dr := suite.getDeckhouseRelease("v1.26.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Auto deploy Patch release in Manual mode", func() {
		mup := embeddedMUP.DeepCopy()
		mup.Update.Mode = v1alpha2.UpdateModeManual.String()

		suite.setupController("auto-deploy-patch-release-in-manual-mode.yaml", initValues, mup)
		dr := suite.getDeckhouseRelease("v1.26.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
		dr = suite.getDeckhouseRelease("v1.25.1")
		_, err = suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Manual approval mode with canary process", func() {
		mup := embeddedMUP.DeepCopy()
		mup.Update.Mode = v1alpha2.UpdateModeManual.String()
		suite.setupController("manual-approval-mode-with-canary-process.yaml", initValues, mup)
		dr := suite.getDeckhouseRelease("v1.36.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("After setting manual approve with canary process", func() {
		mup := embeddedMUP.DeepCopy()
		mup.Update.Mode = v1alpha2.UpdateModeManual.String()

		suite.setupController("after-setting-manual-approve-with-canary-process.yaml", initValues, mup)
		dr := suite.getDeckhouseRelease("v1.36.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Manual mode", func() {
		mup := embeddedMUP.DeepCopy()
		mup.Update.Mode = v1alpha2.UpdateModeManual.String()

		suite.setupController("manual-mode.yaml", initValues, mup)
		dr := suite.getDeckhouseRelease("v1.27.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Second run of the hook in a Manual mode should not change state", func() {
		mup := embeddedMUP.DeepCopy()
		mup.Update.Mode = v1alpha2.UpdateModeManual.String()

		suite.setupController("second-run-of-the-hook-in-a-manual-mode-should-not-change-state.yaml", initValues, mup)
		dr := suite.getDeckhouseRelease("v1.27.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)

		dr = suite.getDeckhouseRelease("v1.27.0")
		_, err = suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Single First Release", func() {
		suite.setupController("single-first-release.yaml", initValues, embeddedMUP)
		dr := suite.getDeckhouseRelease("v1.25.1")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Few patch releases", func() {
		dependency.TestDC.HTTPClient.DoMock.
			Expect(&http.Request{}).
			Return(&http.Response{
				StatusCode: http.StatusInternalServerError,
			}, errors.New("some internal error"))

		suite.setupController("few-patch-releases.yaml", initValues, embeddedMUP)
		dr := suite.getDeckhouseRelease("v1.31.1")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
		dr = suite.getDeckhouseRelease("v1.31.2")
		_, err = suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
		dr = suite.getDeckhouseRelease("v1.31.3")
		_, err = suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
		dr = suite.getDeckhouseRelease("v1.32.0")
		_, err = suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("few minor releases", func() {
		dependency.TestDC.HTTPClient.DoMock.
			Expect(&http.Request{}).
			Return(&http.Response{
				StatusCode: http.StatusOK,
			}, nil)

		suite.setupController("few-minor-releases.yaml", initValues, embeddedMUP)
		dr := suite.getDeckhouseRelease("v1.31.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
		dr = suite.getDeckhouseRelease("v1.32.0")
		_, err = suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)

		dependency.TestDC.HTTPClient.DoMock.
			Expect(&http.Request{}).
			Return(&http.Response{
				StatusCode: http.StatusInternalServerError,
			}, errors.New("some internal error"))

		dr = suite.getDeckhouseRelease("v1.33.0")
		_, err = suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
		dr = suite.getDeckhouseRelease("v1.34.0")
		_, err = suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
		dr = suite.getDeckhouseRelease("v1.35.0")
		_, err = suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("few minor releases with version more than one from deployed", func() {
		dependency.TestDC.HTTPClient.DoMock.
			Expect(&http.Request{}).
			Return(&http.Response{
				StatusCode: http.StatusOK,
			}, nil)

		suite.setupController("few-minor-releases-version-more-than-one.yaml", initValues, embeddedMUP)
		dr := suite.getDeckhouseRelease("v1.33.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
		dr = suite.getDeckhouseRelease("v1.34.0")
		_, err = suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)

		dependency.TestDC.HTTPClient.DoMock.
			Expect(&http.Request{}).
			Return(&http.Response{
				StatusCode: http.StatusInternalServerError,
			}, errors.New("some internal error"))

		dr = suite.getDeckhouseRelease("v1.33.0")
		_, err = suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
		dr = suite.getDeckhouseRelease("v1.34.0")
		_, err = suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
		dr = suite.getDeckhouseRelease("v1.35.0")
		_, err = suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("minor release and patch release", func() {
		mup := embeddedMUP.DeepCopy()
		mup.Update.Mode = v1alpha2.UpdateModeAuto.String()
		mup.Update.Windows = update.Windows{{From: "8:00", To: "10:00"}}

		dependency.TestDC.HTTPClient.DoMock.
			Expect(&http.Request{}).
			Return(&http.Response{
				StatusCode: http.StatusOK,
			}, nil)

		suite.setupController("minor-release-and-patch-release.yaml", initValues, mup)
		dr := suite.getDeckhouseRelease("v1.31.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
		dr = suite.getDeckhouseRelease("v1.32.0")
		_, err = suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
		dr = suite.getDeckhouseRelease("v1.32.1")
		_, err = suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("forced through few minor releases", func() {
		dependency.TestDC.HTTPClient.DoMock.
			Expect(&http.Request{}).
			Return(&http.Response{
				StatusCode: http.StatusInternalServerError,
			}, errors.New("some internal error"))

		suite.setupController("forced-few-minor-releases.yaml", initValues, embeddedMUP)
		dr := suite.getDeckhouseRelease("v1.31.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
		dr = suite.getDeckhouseRelease("v1.32.0")
		_, err = suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
		dr = suite.getDeckhouseRelease("v1.33.0")
		_, err = suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
		dr = suite.getDeckhouseRelease("v1.34.0")
		_, err = suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
		dr = suite.getDeckhouseRelease("v1.35.0")
		_, err = suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Process major releases", func() {
		suite.Run("major release from 1 to 2 must be not allowed", func() {
			dependency.TestDC.HTTPClient.DoMock.
				Expect(&http.Request{}).
				Return(&http.Response{
					StatusCode: http.StatusOK,
				}, nil)

			suite.setupController("major-release-from-1-to-2.yaml", initValues, embeddedMUP)
			dr := suite.getDeckhouseRelease("v2.10.0")
			_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
			require.NoError(suite.T(), err)
			dr = suite.getDeckhouseRelease("v1.31.0")
			_, err = suite.ctr.createOrUpdateReconcile(ctx, dr)
			require.NoError(suite.T(), err)
		})
	})

	suite.Run("Pending Manual release on cluster bootstrap", func() {
		mup := embeddedMUP.DeepCopy()
		mup.Update.Mode = v1alpha2.UpdateModeManual.String()

		values, err := sjson.Delete(initValues, "global.clusterIsBootstrapped")
		require.NoError(suite.T(), err)

		suite.setupController("pending-manual-release-on-cluster-bootstrap.yaml", values, mup)
		dr := suite.getDeckhouseRelease("v1.46.0")
		_, err = suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Forced release", func() {
		suite.setupController("forced-release.yaml", initValues, embeddedMUP)
		dr := suite.getDeckhouseRelease("v1.31.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
		dr = suite.getDeckhouseRelease("v1.31.1")
		_, err = suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Postponed release", func() {
		suite.setupController("postponed-release.yaml", initValues, embeddedMUP)
		dr := suite.getDeckhouseRelease("v1.25.1")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Release applyAfter time passed", func() {
		suite.setupController("release-apply-after-time-passed.yaml", initValues, embeddedMUP)
		dr := suite.getDeckhouseRelease("v1.25.1")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Suspend release", func() {
		suite.setupController("suspend-release.yaml", initValues, embeddedMUP)
		dr := suite.getDeckhouseRelease("v1.25.1")

		metricStorage := metricstorage.NewMetricStorage(metricstorage.WithNewRegistry())
		require.NoError(suite.T(), metrics.RegisterDeckhouseControllerMetrics(metricStorage))
		suite.ctr.metricsUpdater = updater.NewMetricsUpdater(metricStorage, updater.D8ReleaseBlockedMetricName)
		metricsHandler := metricStorage.Handler()
		scrapeMetrics := func() string {
			response := httptest.NewRecorder()
			metricsHandler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/metrics", nil))
			require.Equal(suite.T(), http.StatusOK, response.Code)
			return response.Body.String()
		}

		labels := updater.NewReleaseMetricLabels(dr)
		labels.SetTrue(metrics.LabelRequirementsNotMet)
		suite.ctr.metricsUpdater.UpdateReleaseMetric(dr.GetName(), labels)
		require.Regexp(suite.T(), updater.D8ReleaseBlockedMetricName+`\{[^\n]*name="v1\.25\.1"[^\n]*requirementsNotMet="true"`, scrapeMetrics())

		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.Error(suite.T(), err)
		require.Contains(suite.T(), err.Error(), "release phase is not pending")
		assert.NotContains(suite.T(), scrapeMetrics(), updater.D8ReleaseBlockedMetricName+"{")

		dr = suite.getDeckhouseRelease("v1.25.2")
		_, err = suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Release with not met requirements", func() {
		requirements.RegisterCheck("k8s", func(requirementValue string, getter requirements.ValueGetter) (bool, error) {
			v, _ := getter.Get("global.discovery.kubernetesVersion")
			if v != requirementValue {
				return false, errors.New("min k8s version failed")
			}

			return true, nil
		})
		requirements.SaveValue("global.discovery.kubernetesVersion", "1.16.0")

		suite.setupController("release-with-not-met-requirements.yaml", initValues, embeddedMUP)
		dr := suite.getDeckhouseRelease("v1.30.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Release requirements passed", func() {
		requirements.RegisterCheck("k8s", func(requirementValue string, getter requirements.ValueGetter) (bool, error) {
			v, _ := getter.Get("global.discovery.kubernetesVersion")
			if v != requirementValue {
				return false, errors.New("min k8s version failed")
			}

			return true, nil
		})
		requirements.SaveValue("global.discovery.kubernetesVersion", "1.19.0")

		suite.setupController("release-requirements-passed.yaml", initValues, embeddedMUP)
		dr := suite.getDeckhouseRelease("v1.30.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Disruption release", func() {
		var df requirements.DisruptionFunc = func(_ requirements.ValueGetter) (bool, string) {
			return true, "some test reason"
		}
		requirements.RegisterDisruption("testme", df)

		ds := &helpers.DeckhouseSettings{
			ReleaseChannel: embeddedMUP.ReleaseChannel,
		}
		ds.Update.Mode = embeddedMUP.Update.Mode
		ds.Update.Windows = embeddedMUP.Update.Windows
		ds.Update.DisruptionApprovalMode = v1alpha2.UpdateModeManual.String()

		suite.setupControllerSettings("disruption-release.yaml", initValues, ds)
		dr := suite.getDeckhouseRelease("v1.36.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Disruption release approved", func() {
		ds := &helpers.DeckhouseSettings{
			ReleaseChannel: embeddedMUP.ReleaseChannel,
		}
		ds.Update.Mode = embeddedMUP.Update.Mode
		ds.Update.Windows = embeddedMUP.Update.Windows
		ds.Update.DisruptionApprovalMode = v1alpha2.UpdateModeManual.String()

		suite.setupControllerSettings("disruption-release-approved.yaml", initValues, ds)
		dr := suite.getDeckhouseRelease("v1.36.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Update: Release is deployed", func() {
		suite.setupController("update-release-is-deployed.yaml", initValues, embeddedMUP)
		dr := suite.getDeckhouseRelease("v1.26.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	// Helm of the deckhouse module on the old leader rolled the bump back.
	suite.Run("Deployed release: Helm rolled the image back", func() {
		suite.setupController("deployed-release-image-rolled-back.yaml", initValues, embeddedMUP)
		suite.ctr.apiReader = imageOwnedBy{suite.Client(), helmFieldManager}
		recorder := record.NewFakeRecorder(1)
		suite.ctr.eventRecorder = recorder

		dr := suite.getDeckhouseRelease("v1.26.0")
		res, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
		require.Equal(suite.T(), defaultCheckInterval, res.RequeueAfter)
		require.Len(suite.T(), recorder.Events, 1)
		require.Contains(suite.T(), <-recorder.Events, "DeploymentReverted")
	})

	suite.Run("Deployed release: Helm rolled the image back, deckhouse is not ready", func() {
		dependency.TestDC.HTTPClient.DoMock.
			Expect(&http.Request{}).
			Return(&http.Response{
				StatusCode: http.StatusInternalServerError,
			}, errors.New("some internal error"))

		suite.setupController("deployed-release-image-rolled-back-not-ready.yaml", initValues, embeddedMUP)
		suite.ctr.apiReader = imageOwnedBy{suite.Client(), helmFieldManager}
		dr := suite.getDeckhouseRelease("v1.26.0")
		res, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
		require.Equal(suite.T(), defaultCheckInterval, res.RequeueAfter)
	})

	// `kubectl set image` back from a broken release ends the update.
	suite.Run("Deployed release: image changed by hand during the update", func() {
		suite.setupController("deployed-release-image-changed-by-hand.yaml", initValues, embeddedMUP)
		suite.ctr.apiReader = imageOwnedBy{suite.Client(), "kubectl-set"}
		recorder := record.NewFakeRecorder(1)
		suite.ctr.eventRecorder = recorder

		dr := suite.getDeckhouseRelease("v1.26.0")
		res, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
		require.Zero(suite.T(), res.RequeueAfter)
		require.Len(suite.T(), recorder.Events, 1)
		require.Contains(suite.T(), <-recorder.Events, "UpdateInterrupted")
	})

	// The old pod is still ready right after the bump, and Helm on it may yet roll it back.
	suite.Run("Deployed release: old deckhouse is ready after the bump", func() {
		suite.setupController("deployed-release-bumped.yaml", initValues, embeddedMUP)
		dr := suite.getDeckhouseRelease("v1.26.0")
		res, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
		require.Equal(suite.T(), defaultCheckInterval, res.RequeueAfter)
	})

	suite.Run("Deployed release: deckhouse runs the release", func() {
		suite.setupController("deployed-release-runs.yaml", initValues, embeddedMUP)
		suite.ctr.deckhouseVersion = "v1.26.0"
		dr := suite.getDeckhouseRelease("v1.26.0")
		res, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
		require.Zero(suite.T(), res.RequeueAfter)
	})

	// By now Helm owns the image: nelm takes over fields of other managers on every run.
	suite.Run("Deployed release: image pinned by hand after the update", func() {
		suite.setupController("deployed-release-image-pinned-after-update.yaml", initValues, embeddedMUP)
		suite.ctr.apiReader = imageOwnedBy{suite.Client(), helmFieldManager}

		dr := suite.getDeckhouseRelease("v1.26.0")
		res, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
		require.Zero(suite.T(), res.RequeueAfter)
	})

	suite.Run("apply now annotation", func() {
		suite.Run("Minor update out of window", func() {
			mup := embeddedMUP.DeepCopy()
			mup.Update.Mode = v1alpha2.UpdateModeAuto.String()
			mup.Update.Windows = update.Windows{{From: "8:00", To: "10:00"}}

			suite.setupController("release-with-apply-now-annotation-out-of-window.yaml", initValues, mup)
			dr := suite.getDeckhouseRelease("v1.26.0")
			_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
			require.NoError(suite.T(), err)
		})

		suite.Run("Minor update respect requirements", func() {
			mup := embeddedMUP.DeepCopy()
			mup.Update.Windows = update.Windows{{From: "8:00", To: "10:00"}}

			requirements.RegisterCheck("k8s", func(requirementValue string, getter requirements.ValueGetter) (bool, error) {
				v, _ := getter.Get("global.discovery.kubernetesVersion")
				if v != requirementValue {
					return false, errors.New("min k8s version failed")
				}

				return true, nil
			})
			requirements.SaveValue("global.discovery.kubernetesVersion", "1.16.0")

			suite.setupController("release-with-apply-now-annotation-requirements.yaml", initValues, mup)
			dr := suite.getDeckhouseRelease("v1.26.0")
			_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
			require.NoError(suite.T(), err)
		})

		suite.Run("Minor update respect disruption", func() {
			mup := embeddedMUP.DeepCopy()
			mup.Update.Windows = update.Windows{{From: "8:00", To: "10:00"}}

			var df requirements.DisruptionFunc = func(_ requirements.ValueGetter) (bool, string) {
				return true, "some test reason"
			}
			requirements.RegisterDisruption("testme", df)

			suite.setupController("release-with-apply-now-annotation-disruption.yaml", initValues, mup)
			dr := suite.getDeckhouseRelease("v1.26.0")
			_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
			require.NoError(suite.T(), err)
		})

		suite.Run("Patch update out of window", func() {
			mup := embeddedMUP.DeepCopy()
			mup.Update.Mode = v1alpha2.UpdateModeAutoPatch.String()
			mup.Update.Windows = update.Windows{{From: "8:00", To: "10:00"}}

			suite.setupController("patch-release-with-apply-now-annotation-out-of-window.yaml", initValues, mup)
			dr := suite.getDeckhouseRelease("v1.25.1")
			_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
			require.NoError(suite.T(), err)
		})

		suite.Run("Deckhouse previous release is not ready", func() {
			mup := embeddedMUP.DeepCopy()
			mup.Update.Windows = update.Windows{{From: "8:00", To: "23:59"}}

			dependency.TestDC.HTTPClient.DoMock.
				Expect(&http.Request{}).
				Return(&http.Response{
					StatusCode: http.StatusInternalServerError,
				}, errors.New("some internal error"))

			suite.setupController("apply-now-deckhouse-previous-release-is-not-ready.yaml", initValues, mup)
			dr := suite.getDeckhouseRelease("v1.26.0")
			_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
			require.NoError(suite.T(), err)
		})

		suite.Run("Manual approval mode is set", func() {
			mup := embeddedMUP.DeepCopy()
			mup.Update.Mode = v1alpha2.UpdateModeManual.String()

			dependency.TestDC.HTTPClient.DoMock.
				Expect(&http.Request{}).
				Return(&http.Response{
					StatusCode: http.StatusOK,
				}, nil)

			suite.setupController("apply-now-manual-approval-mode-is-set.yaml", initValues, mup)
			dr := suite.getDeckhouseRelease("v1.26.0")
			_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
			require.NoError(suite.T(), err)
		})

		suite.Run("Postponed release", func() {
			suite.setupController("applied-now-postponed-release.yaml", initValues, embeddedMUP)
			dr := suite.getDeckhouseRelease("v1.25.1")
			_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
			require.NoError(suite.T(), err)
		})
	})

	suite.Run("Test auto-mode for postponed release", func() {
		suite.setupController("auto-mode.yaml", initValues, embeddedMUP)
		dr := suite.getDeckhouseRelease("v1.27.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Test auto-mode for postponed release with previous suspend", func() {
		suite.setupController("auto-mode-with-previous-suspend.yaml", initValues, embeddedMUP)
		dr := suite.getDeckhouseRelease("v1.70.17")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
		dr = suite.getDeckhouseRelease("v1.72.10")
		_, err = suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Test autoPatch-mode for postponed patch release", func() {
		mup := embeddedMUP.DeepCopy()
		mup.Update.Mode = v1alpha2.UpdateModeAutoPatch.String()

		dependency.TestDC.HTTPClient.DoMock.
			Expect(&http.Request{}).
			Return(&http.Response{
				StatusCode: http.StatusOK,
			}, nil)

		suite.setupController("auto-patch-mode.yaml", initValues, mup)
		dr := suite.getDeckhouseRelease("v1.26.2")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
		dr = suite.getDeckhouseRelease("v1.26.3")
		_, err = suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Test autoPatch-mode for postponed minor release", func() {
		mup := embeddedMUP.DeepCopy()
		mup.Update.Mode = v1alpha2.UpdateModeAutoPatch.String()

		dependency.TestDC.HTTPClient.DoMock.
			Expect(&http.Request{}).
			Return(&http.Response{
				StatusCode: http.StatusOK,
			}, nil)

		suite.setupController("auto-patch-mode-minor-release.yaml", initValues, mup)
		dr := suite.getDeckhouseRelease("v1.27.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Test autoPatch-mode for approved minor release", func() {
		mup := embeddedMUP.DeepCopy()
		mup.Update.Mode = v1alpha2.UpdateModeAutoPatch.String()

		dependency.TestDC.HTTPClient.DoMock.
			Expect(&http.Request{}).
			Return(&http.Response{
				StatusCode: http.StatusOK,
			}, nil)

		suite.setupController("auto-patch-mode-minor-release-approved.yaml", initValues, mup)
		dr := suite.getDeckhouseRelease("v1.27.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Test unknown-mode for postponed patch release", func() {
		mup := embeddedMUP.DeepCopy()
		mup.Update.Mode = "unknown"

		dependency.TestDC.HTTPClient.DoMock.
			Expect(&http.Request{}).
			Return(&http.Response{
				StatusCode: http.StatusOK,
			}, nil)

		suite.setupController("unknown-mode.yaml", initValues, mup)
		dr := suite.getDeckhouseRelease("v1.26.3")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Test unknown-mode for postponed minor release", func() {
		mup := embeddedMUP.DeepCopy()
		mup.Update.Mode = "unknown"

		dependency.TestDC.HTTPClient.DoMock.
			Expect(&http.Request{}).
			Return(&http.Response{
				StatusCode: http.StatusOK,
			}, nil)

		suite.setupController("unknown-mode-minor-release.yaml", initValues, mup)
		dr := suite.getDeckhouseRelease("v1.27.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Test manual-mode for approved minor release", func() {
		mup := embeddedMUP.DeepCopy()
		mup.Update.Mode = v1alpha2.UpdateModeManual.String()

		dependency.TestDC.HTTPClient.DoMock.
			Expect(&http.Request{}).
			Return(&http.Response{
				StatusCode: http.StatusOK,
			}, nil)

		suite.setupController("manual-mode-with-approved.yaml", initValues, mup)
		dr := suite.getDeckhouseRelease("v1.27.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("ApplyNow: AutoPatch mode is set", func() {
		mup := embeddedMUP.DeepCopy()
		mup.Update.Mode = v1alpha2.UpdateModeAutoPatch.String()

		dependency.TestDC.HTTPClient.DoMock.
			Expect(&http.Request{}).
			Return(&http.Response{
				StatusCode: http.StatusOK,
			}, nil)

		suite.setupController("apply-now-autopatch-mode-is-set.yaml", initValues, mup)
		dr := suite.getDeckhouseRelease("v1.26.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("AutoPatch", func() {
		suite.Run("patch update respect window", func() {
			mup := &v1alpha2.ModuleUpdatePolicySpec{
				Update: v1alpha2.ModuleUpdatePolicySpecUpdate{
					Mode:    "AutoPatch",
					Windows: update.Windows{{From: "10:00", To: "11:00"}},
				},
				ReleaseChannel: "Stable",
			}

			suite.setupController("auto-patch-patch-update.yaml", initValues, mup)
			dr := suite.getDeckhouseRelease("v1.26.3")
			_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
			require.NoError(suite.T(), err)
		})

		suite.Run("minor update don't respect window", func() {
			mup := &v1alpha2.ModuleUpdatePolicySpec{
				Update: v1alpha2.ModuleUpdatePolicySpecUpdate{
					Mode:    "AutoPatch",
					Windows: update.Windows{{From: "10:00", To: "11:00"}},
				},
				ReleaseChannel: "Stable",
			}

			suite.setupController("auto-patch-minor-update.yaml", initValues, mup)
			dr := suite.getDeckhouseRelease("v1.27.0")
			_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
			require.NoError(suite.T(), err)
		})
	})
	suite.Run("LTS Release channel", func() {
		suite.Run("auto", func() {
			mup := &v1alpha2.ModuleUpdatePolicySpec{
				Update: v1alpha2.ModuleUpdatePolicySpecUpdate{
					Mode: "Auto",
				},
				ReleaseChannel: "LTS",
			}

			suite.setupController("lts-release-channel-update.yaml", initValues, mup)
			// first run - change status to pending
			dr := suite.getDeckhouseRelease("v1.37.0")
			_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
			require.NoError(suite.T(), err)
			// second run - process pending release
			dr = suite.getDeckhouseRelease("v1.37.0")
			_, err = suite.ctr.createOrUpdateReconcile(ctx, dr)
			require.NoError(suite.T(), err)
		})
		suite.Run("several releases", func() {
			mup := &v1alpha2.ModuleUpdatePolicySpec{
				Update: v1alpha2.ModuleUpdatePolicySpecUpdate{
					Mode: "Auto",
				},
				ReleaseChannel: "LTS",
			}

			suite.setupController("lts-release-channel-update-several-versions.yaml", initValues, mup)
			dr := suite.getDeckhouseRelease("v1.65.6")
			_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
			require.NoError(suite.T(), err)
			dr = suite.getDeckhouseRelease("v1.70.7")
			_, err = suite.ctr.createOrUpdateReconcile(ctx, dr)
			require.NoError(suite.T(), err)
		})
		suite.Run("cannot upgrade", func() {
			mup := &v1alpha2.ModuleUpdatePolicySpec{
				Update: v1alpha2.ModuleUpdatePolicySpecUpdate{
					Mode: "Auto",
				},
				ReleaseChannel: "LTS",
			}

			suite.setupController("lts-release-channel-cannot-upgrade.yaml", initValues, mup)
			dr := suite.getDeckhouseRelease("v1.65.6")
			_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
			require.NoError(suite.T(), err)
			dr = suite.getDeckhouseRelease("v1.76.7")
			_, err = suite.ctr.createOrUpdateReconcile(ctx, dr)
			require.NoError(suite.T(), err)
		})
		suite.Run("clear data after deploy", func() {
			mup := embeddedMUP.DeepCopy()
			mup.Update.Mode = v1alpha2.UpdateModeManual.String()

			dependency.TestDC.HTTPClient.DoMock.
				Expect(&http.Request{}).
				Return(&http.Response{
					StatusCode: http.StatusNotFound,
				}, nil)
			suite.setupController("clear-data-after-deploy.yaml", initValues, mup)
			dr := suite.getDeckhouseRelease("v1.31.0")
			_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
			require.NoError(suite.T(), err)
			require.Empty(suite.T(), dr.Status.Message)
		})
	})

	suite.Run("Migrated Modules", func() {
		suite.Run("No migrated modules", func() {
			suite.setupController("migrated-modules-no-migrated-modules.yaml", initValues, embeddedMUP)
			dr := suite.getDeckhouseRelease("v1.50.0")
			_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
			require.NoError(suite.T(), err)

			// Check that v1.49.0 is superseded and v1.50.0 is deployed
			oldRelease := suite.getDeckhouseRelease("v1.49.0")
			require.Equal(suite.T(), "Superseded", oldRelease.Status.Phase)

			newRelease := suite.getDeckhouseRelease("v1.50.0")
			require.Equal(suite.T(), "Deployed", newRelease.Status.Phase)
		})

		suite.Run("Empty migrated modules", func() {
			suite.setupController("migrated-modules-empty-migrated-modules.yaml", initValues, embeddedMUP)
			dr := suite.getDeckhouseRelease("v1.50.0")
			_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
			require.NoError(suite.T(), err)

			// Check that v1.49.0 is superseded and v1.50.0 is deployed
			oldRelease := suite.getDeckhouseRelease("v1.49.0")
			require.Equal(suite.T(), "Superseded", oldRelease.Status.Phase)

			newRelease := suite.getDeckhouseRelease("v1.50.0")
			require.Equal(suite.T(), "Deployed", newRelease.Status.Phase)
		})

		suite.Run("Modules available", func() {
			suite.setupController("migrated-modules-modules-available.yaml", initValues, embeddedMUP)
			dr := suite.getDeckhouseRelease("v1.50.0")
			_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
			require.NoError(suite.T(), err)

			// Check that v1.49.0 is superseded and v1.50.0 is deployed
			oldRelease := suite.getDeckhouseRelease("v1.49.0")
			require.Equal(suite.T(), "Superseded", oldRelease.Status.Phase)

			newRelease := suite.getDeckhouseRelease("v1.50.0")
			require.Equal(suite.T(), "Deployed", newRelease.Status.Phase)
		})

		suite.Run("Module missing", func() {
			suite.setupController("migrated-modules-module-missing.yaml", initValues, embeddedMUP)
			dr := suite.getDeckhouseRelease("v1.50.0")
			_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
			require.NoError(suite.T(), err)
		})

		suite.Run("Module pull error", func() {
			suite.setupController("migrated-modules-module-pull-error.yaml", initValues, embeddedMUP)
			dr := suite.getDeckhouseRelease("v1.50.0")
			_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
			require.NoError(suite.T(), err)
		})

		suite.Run("MC disabled not in source", func() {
			suite.setupController("migrated-modules-mc-disabled-not-in-source.yaml", initValues, embeddedMUP)
			dr := suite.getDeckhouseRelease("v1.50.0")
			_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
			require.NoError(suite.T(), err)

			oldRelease := suite.getDeckhouseRelease("v1.49.0")
			require.Equal(suite.T(), "Superseded", oldRelease.Status.Phase)

			newRelease := suite.getDeckhouseRelease("v1.50.0")
			require.Equal(suite.T(), "Deployed", newRelease.Status.Phase)
		})

		suite.Run("MC enabled not in source", func() {
			suite.setupController("migrated-modules-mc-enabled-not-in-source.yaml", initValues, embeddedMUP)
			dr := suite.getDeckhouseRelease("v1.50.0")
			_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
			require.NoError(suite.T(), err)

			oldRelease := suite.getDeckhouseRelease("v1.49.0")
			require.Equal(suite.T(), "Deployed", oldRelease.Status.Phase)

			newRelease := suite.getDeckhouseRelease("v1.50.0")
			require.Equal(suite.T(), "Pending", newRelease.Status.Phase)
			require.Contains(suite.T(), newRelease.Status.Message, "not found in any ModuleSource registry")
		})

		suite.Run("MC enabled in source", func() {
			suite.setupController("migrated-modules-mc-enabled-in-source.yaml", initValues, embeddedMUP)
			dr := suite.getDeckhouseRelease("v1.50.0")
			_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
			require.NoError(suite.T(), err)

			oldRelease := suite.getDeckhouseRelease("v1.49.0")
			require.Equal(suite.T(), "Superseded", oldRelease.Status.Phase)

			newRelease := suite.getDeckhouseRelease("v1.50.0")
			require.Equal(suite.T(), "Deployed", newRelease.Status.Phase)
		})
	})
}

func newDependencyContainer(t *testing.T) *dependency.MockedContainer {
	t.Helper()

	dc := dependency.NewMockedContainer()
	dc.CRClient = cr.NewClientMock(t)
	dc.HTTPClient.DoMock.
		Expect(&http.Request{}).
		Return(&http.Response{
			StatusCode: http.StatusOK,
		}, nil)

	return dc
}

func (suite *ControllerTestSuite) getDeckhouseRelease(name string) *v1alpha1.DeckhouseRelease {
	var release v1alpha1.DeckhouseRelease
	err := suite.Client().Get(context.TODO(), types.NamespacedName{Name: name}, &release)
	require.NoError(suite.T(), err)

	return &release
}

func (suite *ControllerTestSuite) loopUntilDeploy(dc *dependency.MockedContainer, releaseName string) {
	const maxIterations = 3
	suite.T().Skip("TODO: requeue all releases after got deckhouse module config update")

	var (
		result = ctrl.Result{Requeue: true}
		err    error
		i      int
	)

	for result.Requeue || result.RequeueAfter > 0 {
		dc.GetFakeClock().Advance(result.RequeueAfter)

		dr := suite.getDeckhouseRelease(releaseName)
		if dr.Status.Phase == v1alpha1.ModuleReleasePhaseDeployed {
			suite.T().Log("Deployed")
			return
		}

		result, err = suite.ctr.createOrUpdateReconcile(context.TODO(), dr)
		require.NoError(suite.T(), err)

		i++
		if i > maxIterations {
			suite.T().Fatal("Too many iterations")
		}
	}

	suite.T().Fatal("Loop was broken")
}

type stubModulesManager struct{}

func (s stubModulesManager) GetEnabledModuleNames() []string {
	return []string{
		"cert-manager",
		"prometheus",
		"test-module-1",
		"test-module-2",
		"test-module-missing",
		"enabled-module-not-found",
		"enabled-module",
	}
}

func (s stubModulesManager) IsModuleEnabled(_ string) bool {
	return true
}

func (suite *ControllerTestSuite) TestWebhookNotifications() {
	ctx := context.Background()

	suite.Run("Notification: release with notification settings", func() {
		var httpBody string
		svr := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			data, _ := io.ReadAll(r.Body)
			httpBody = string(data)
		}))
		defer svr.Close()

		ds := &helpers.DeckhouseSettings{
			ReleaseChannel: embeddedMUP.ReleaseChannel,
		}
		ds.Update.Mode = embeddedMUP.Update.Mode
		ds.Update.Windows = embeddedMUP.Update.Windows
		ds.Update.NotificationConfig.WebhookURL = svr.URL
		ds.Update.NotificationConfig.MinimalNotificationTime = libapi.Duration{Duration: time.Hour}

		suite.setupControllerSettings("notifier-webhook-release-with-settings.yaml", initValues, ds)
		dr := suite.getDeckhouseRelease("v1.26.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)

		require.Contains(suite.T(), httpBody, "New Deckhouse Release 1.26.0 is available. Release will be applied at: Thursday, 17-Oct-19 16:33:00 UTC")
		require.Contains(suite.T(), httpBody, `"version":"1.26.0"`)
		require.Contains(suite.T(), httpBody, `"subject":"Deckhouse"`)
	})

	suite.Run("Notification: after met conditions", func() {
		suite.setupController("notifier-webhook-after-met-conditions.yaml", initValues, embeddedMUP)
		dr := suite.getDeckhouseRelease("v1.26.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Notification: release applyAfter time is after notification period", func() {
		var httpBody string
		svr := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			data, _ := io.ReadAll(r.Body)
			httpBody = string(data)
		}))
		defer svr.Close()

		ds := &helpers.DeckhouseSettings{
			ReleaseChannel: embeddedMUP.ReleaseChannel,
		}
		ds.Update.Mode = embeddedMUP.Update.Mode
		ds.Update.Windows = embeddedMUP.Update.Windows
		ds.Update.NotificationConfig.WebhookURL = svr.URL
		ds.Update.NotificationConfig.MinimalNotificationTime = libapi.Duration{Duration: 4*time.Hour + 10*time.Minute}

		suite.setupControllerSettings("notifier-webhook-release-apply-after-time-is-after-notifier-webhook-period.yaml", initValues, ds)
		dr := suite.getDeckhouseRelease("v1.36.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)

		require.Contains(suite.T(), httpBody, "New Deckhouse Release 1.36.0 is available. Release will be applied at: Monday, 11-Nov-22 23:23:23 UTC")
		require.Contains(suite.T(), httpBody, `"version":"1.36.0"`)
		require.Contains(suite.T(), httpBody, `"subject":"Deckhouse"`)
	})

	suite.Run("Notification: basic auth", func() {
		var (
			username string
			password string
		)
		svr := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			username, password, _ = r.BasicAuth()
		}))
		defer svr.Close()

		ds := &helpers.DeckhouseSettings{
			ReleaseChannel: embeddedMUP.ReleaseChannel,
		}
		ds.Update.Mode = embeddedMUP.Update.Mode
		ds.Update.Windows = embeddedMUP.Update.Windows
		ds.Update.NotificationConfig.WebhookURL = svr.URL
		ds.Update.NotificationConfig.Auth = &updater.Auth{Basic: &updater.BasicAuth{Username: "user", Password: "pass"}}

		suite.setupControllerSettings("notifier-webhook-basic-auth.yaml", initValues, ds)
		dr := suite.getDeckhouseRelease("v1.36.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)

		require.Equal(suite.T(), username, "user")
		require.Equal(suite.T(), password, "pass")
	})

	suite.Run("Notification: bearer token auth", func() {
		var headerValue string
		svr := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			headerValue = r.Header.Get("Authorization")
		}))
		defer svr.Close()

		ds := &helpers.DeckhouseSettings{
			ReleaseChannel: embeddedMUP.ReleaseChannel,
		}
		ds.Update.Mode = embeddedMUP.Update.Mode
		ds.Update.Windows = embeddedMUP.Update.Windows
		ds.Update.NotificationConfig.WebhookURL = svr.URL
		ds.Update.NotificationConfig.Auth = &updater.Auth{Token: ptr.To("the_token")}

		suite.setupControllerSettings("notifier-webhook-bearer-token-auth.yaml", initValues, ds)
		dr := suite.getDeckhouseRelease("v1.36.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)

		require.Equal(suite.T(), headerValue, "Bearer the_token")
	})

	suite.Run("Update minimal notification time without configuring notification webhook", func() {
		svr := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {}))
		defer svr.Close()

		ds := &helpers.DeckhouseSettings{
			ReleaseChannel: embeddedMUP.ReleaseChannel,
		}
		ds.Update.Mode = embeddedMUP.Update.Mode
		ds.Update.Windows = embeddedMUP.Update.Windows
		ds.Update.NotificationConfig.WebhookURL = svr.URL
		ds.Update.NotificationConfig.MinimalNotificationTime = libapi.Duration{Duration: 2 * time.Hour}

		suite.setupControllerSettings("notifier-webhook-update-minimal-time-without-configuring-notifier-webhook.yaml", initValues, ds)
		dr := suite.getDeckhouseRelease("v1.26.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)
	})

	suite.Run("Patch release notification", func() {
		var httpBody string
		svr := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			data, _ := io.ReadAll(r.Body)
			httpBody = string(data)
		}))
		defer svr.Close()

		ds := &helpers.DeckhouseSettings{
			ReleaseChannel: embeddedMUP.ReleaseChannel,
		}
		ds.Update.Mode = embeddedMUP.Update.Mode
		ds.Update.Windows = embeddedMUP.Update.Windows
		ds.Update.NotificationConfig.WebhookURL = svr.URL
		ds.Update.NotificationConfig.MinimalNotificationTime = libapi.Duration{Duration: 2 * time.Hour}
		ds.Update.NotificationConfig.ReleaseType = updater.ReleaseTypeAll

		suite.setupControllerSettings("notifier-webhook-patch-release.yaml", initValues, ds)
		dr := suite.getDeckhouseRelease("v1.26.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)

		require.Contains(suite.T(), httpBody, "New Deckhouse Release 1.25.1 is available. Release will be applied at: Thursday, 17-Oct-19 17:33:00 UTC")
		require.Contains(suite.T(), httpBody, `"version":"1.25.1"`)
		require.Contains(suite.T(), httpBody, `"subject":"Deckhouse"`)
	})

	suite.Run("Webhook returns 4 bad status codes then succeeds", func() {
		attemptCount := 0
		svr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			attemptCount++
			switch attemptCount {
			case 1:
				w.WriteHeader(http.StatusBadRequest)
				if _, err := w.Write([]byte("Bad Request")); err != nil {
					suite.T().Fatalf("failed to write response: %v", err)
				}
			case 2:
				w.WriteHeader(http.StatusUnauthorized)
				if _, err := w.Write([]byte("Unauthorized")); err != nil {
					suite.T().Fatalf("failed to write response: %v", err)
				}
			case 3:
				w.WriteHeader(http.StatusForbidden)
				if _, err := w.Write([]byte("Forbidden")); err != nil {
					suite.T().Fatalf("failed to write response: %v", err)
				}
			case 4:
				w.WriteHeader(http.StatusNotFound)
				if _, err := w.Write([]byte("Not Found")); err != nil {
					suite.T().Fatalf("failed to write response: %v", err)
				}
			default:
				w.WriteHeader(http.StatusOK)
				if _, err := w.Write([]byte("Success")); err != nil {
					suite.T().Fatalf("failed to write response: %v", err)
				}
			}
		}))
		defer svr.Close()

		ds := &helpers.DeckhouseSettings{
			ReleaseChannel: embeddedMUP.ReleaseChannel,
		}
		ds.Update.Mode = embeddedMUP.Update.Mode
		ds.Update.Windows = embeddedMUP.Update.Windows
		ds.Update.NotificationConfig.WebhookURL = svr.URL
		ds.Update.NotificationConfig.RetryMinTime = libapi.Duration{Duration: 10 * time.Millisecond} // Fast retry for testing

		suite.setupControllerSettings("notifier-webhook-4-bad-then-success.yaml", initValues, ds)
		dr := suite.getDeckhouseRelease("v1.26.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)

		// Should succeed after 5th attempt
		require.NoError(suite.T(), err)
		require.Equal(suite.T(), 5, attemptCount)
	})

	suite.Run("Webhook returns success status codes", func() {
		suite.Run("Webhook returns 200 - should succeed immediately", func() {
			var httpBody string
			svr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				data, _ := io.ReadAll(r.Body)
				httpBody = string(data)
				w.WriteHeader(http.StatusOK)
				if _, err := w.Write([]byte("Success")); err != nil {
					suite.T().Fatalf("failed to write response: %v", err)
				}
			}))
			defer svr.Close()

			ds := &helpers.DeckhouseSettings{
				ReleaseChannel: embeddedMUP.ReleaseChannel,
			}
			ds.Update.Mode = embeddedMUP.Update.Mode
			ds.Update.Windows = embeddedMUP.Update.Windows
			ds.Update.NotificationConfig.WebhookURL = svr.URL
			ds.Update.NotificationConfig.RetryMinTime = libapi.Duration{Duration: 10 * time.Millisecond}

			suite.setupControllerSettings("notifier-webhook-200-success.yaml", initValues, ds)
			dr := suite.getDeckhouseRelease("v1.26.0")
			_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)

			require.NoError(suite.T(), err)
			require.Contains(suite.T(), httpBody, "New Deckhouse Release 1.26.0 is available")
		})

		suite.Run("Webhook returns 201 - should succeed (2xx range)", func() {
			svr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusCreated)
				if _, err := w.Write([]byte("Created")); err != nil {
					suite.T().Fatalf("failed to write response: %v", err)
				}
			}))
			defer svr.Close()

			ds := &helpers.DeckhouseSettings{
				ReleaseChannel: embeddedMUP.ReleaseChannel,
			}
			ds.Update.Mode = embeddedMUP.Update.Mode
			ds.Update.Windows = embeddedMUP.Update.Windows
			ds.Update.NotificationConfig.WebhookURL = svr.URL
			ds.Update.NotificationConfig.RetryMinTime = libapi.Duration{Duration: 10 * time.Millisecond}

			suite.setupControllerSettings("notifier-webhook-201-success.yaml", initValues, ds)
			dr := suite.getDeckhouseRelease("v1.26.0")
			_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)

			require.NoError(suite.T(), err)
		})

		suite.Run("Webhook returns 299 - should succeed (2xx range)", func() {
			svr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(299) // Custom 2xx status
				if _, err := w.Write([]byte("Custom Success")); err != nil {
					suite.T().Fatalf("failed to write response: %v", err)
				}
			}))
			defer svr.Close()

			ds := &helpers.DeckhouseSettings{
				ReleaseChannel: embeddedMUP.ReleaseChannel,
			}
			ds.Update.Mode = embeddedMUP.Update.Mode
			ds.Update.Windows = embeddedMUP.Update.Windows
			ds.Update.NotificationConfig.WebhookURL = svr.URL
			ds.Update.NotificationConfig.RetryMinTime = libapi.Duration{Duration: 10 * time.Millisecond}

			suite.setupControllerSettings("notifier-webhook-299-success.yaml", initValues, ds)
			dr := suite.getDeckhouseRelease("v1.26.0")
			_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)

			require.NoError(suite.T(), err)
		})
	})

	suite.Run("Webhook returns error status codes", func() {
		suite.Run("Webhook returns 300 - should block release (3xx range)", func() {
			svr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusMultipleChoices)
			}))
			defer svr.Close()

			ds := &helpers.DeckhouseSettings{
				ReleaseChannel: embeddedMUP.ReleaseChannel,
			}
			ds.Update.Mode = embeddedMUP.Update.Mode
			ds.Update.Windows = embeddedMUP.Update.Windows
			ds.Update.NotificationConfig.WebhookURL = svr.URL
			ds.Update.NotificationConfig.RetryMinTime = libapi.Duration{Duration: 10 * time.Millisecond}

			suite.setupControllerSettings("notifier-webhook-300-fail.yaml", initValues, ds)
			dr := suite.getDeckhouseRelease("v1.26.0")
			_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)

			// Should not fail, but release should be blocked
			require.NoError(suite.T(), err)

			// Check that release is still pending with notification error
			dr = suite.getDeckhouseRelease("v1.26.0")
			require.Equal(suite.T(), "Pending", dr.Status.Phase)
		})

		suite.Run("Webhook returns 404 with large body - should block release", func() {
			largeBody := string(make([]byte, 4000))
			svr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNotFound)
				if _, err := w.Write([]byte(largeBody)); err != nil {
					suite.T().Fatalf("failed to write response: %v", err)
				}
			}))
			defer svr.Close()

			ds := &helpers.DeckhouseSettings{
				ReleaseChannel: embeddedMUP.ReleaseChannel,
			}
			ds.Update.Mode = embeddedMUP.Update.Mode
			ds.Update.Windows = embeddedMUP.Update.Windows
			ds.Update.NotificationConfig.WebhookURL = svr.URL
			ds.Update.NotificationConfig.RetryMinTime = libapi.Duration{Duration: 10 * time.Millisecond}

			suite.setupControllerSettings("notifier-webhook-404-large-body.yaml", initValues, ds)
			dr := suite.getDeckhouseRelease("v1.26.0")
			_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)

			// Should not fail, but release should be blocked
			require.NoError(suite.T(), err)

			// Check that release is still pending with notification error
			dr = suite.getDeckhouseRelease("v1.26.0")
			require.Equal(suite.T(), "Pending", dr.Status.Phase)
		})

		suite.Run("Webhook returns 500 error - should block release", func() {
			attemptCount := 0
			svr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				attemptCount++
				w.WriteHeader(http.StatusInternalServerError)
			}))
			defer svr.Close()

			ds := &helpers.DeckhouseSettings{
				ReleaseChannel: embeddedMUP.ReleaseChannel,
			}
			ds.Update.Mode = embeddedMUP.Update.Mode
			ds.Update.Windows = embeddedMUP.Update.Windows
			ds.Update.NotificationConfig.WebhookURL = svr.URL
			ds.Update.NotificationConfig.RetryMinTime = libapi.Duration{Duration: 10 * time.Millisecond}

			suite.setupControllerSettings("notifier-webhook-500-error.yaml", initValues, ds)
			dr := suite.getDeckhouseRelease("v1.26.0")
			_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)

			// Should not fail, but release should be blocked
			require.NoError(suite.T(), err)

			// Should have made 5 attempts (initial + 4 retries)
			require.Equal(suite.T(), 5, attemptCount)

			// Check that release is still pending with notification error
			dr = suite.getDeckhouseRelease("v1.26.0")
			require.Equal(suite.T(), "Pending", dr.Status.Phase)
		})

		suite.Run("Webhook returns 500 error with not json response - should block release", func() {
			attemptCount := 0
			svr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				attemptCount++
				w.WriteHeader(http.StatusInternalServerError)
				if _, err := w.Write([]byte("Internal Server Error")); err != nil {
					suite.T().Fatalf("failed to write response: %v", err)
				}
			}))
			defer svr.Close()

			ds := &helpers.DeckhouseSettings{
				ReleaseChannel: embeddedMUP.ReleaseChannel,
			}
			ds.Update.Mode = embeddedMUP.Update.Mode
			ds.Update.Windows = embeddedMUP.Update.Windows
			ds.Update.NotificationConfig.WebhookURL = svr.URL
			ds.Update.NotificationConfig.RetryMinTime = libapi.Duration{Duration: 10 * time.Millisecond}

			suite.setupControllerSettings("notifier-webhook-500-not-json-error.yaml", initValues, ds)
			dr := suite.getDeckhouseRelease("v1.26.0")
			_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)

			// Should not fail, but release should be blocked
			require.NoError(suite.T(), err)

			// Should have made 5 attempts (initial + 4 retries)
			require.Equal(suite.T(), 5, attemptCount)

			// Check that release is still pending with notification error
			dr = suite.getDeckhouseRelease("v1.26.0")
			require.Equal(suite.T(), "Pending", dr.Status.Phase)
		})
	})

	suite.Run("Webhook network error - should retry and fail", func() {
		attemptCount := 0
		svr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			attemptCount++
			if attemptCount < 3 {
				// Simulate network error by closing connection
				hj, ok := w.(http.Hijacker)
				if ok {
					conn, _, _ := hj.Hijack()
					conn.Close()
					return
				}
			}
			w.WriteHeader(http.StatusOK)
			if _, err := w.Write([]byte("Success after retries")); err != nil {
				suite.T().Fatalf("failed to write response: %v", err)
			}
		}))
		defer svr.Close()

		ds := &helpers.DeckhouseSettings{
			ReleaseChannel: embeddedMUP.ReleaseChannel,
		}
		ds.Update.Mode = embeddedMUP.Update.Mode
		ds.Update.Windows = embeddedMUP.Update.Windows
		ds.Update.NotificationConfig.WebhookURL = svr.URL
		ds.Update.NotificationConfig.RetryMinTime = libapi.Duration{Duration: 10 * time.Millisecond}

		suite.setupControllerSettings("notifier-webhook-network-error.yaml", initValues, ds)
		dr := suite.getDeckhouseRelease("v1.26.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)

		// Should succeed after network errors are resolved
		require.NoError(suite.T(), err)
		require.GreaterOrEqual(suite.T(), attemptCount, 3)
	})

	suite.Run("Notification: minor release uses ReleaseApplyTime instead of ReleaseApplyAfterTime", func() {
		// This test verifies that notification uses ReleaseApplyTime (the actual deploy time)
		// instead of ReleaseApplyAfterTime. When canary and window are set,
		// these times can differ: ReleaseApplyTime is adjusted by window,
		// while ReleaseApplyAfterTime may retain the notification period time.
		var httpBody string
		var webhookData updater.WebhookData
		svr := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			data, _ := io.ReadAll(r.Body)
			httpBody = string(data)
			_ = json.Unmarshal(data, &webhookData)
		}))
		defer svr.Close()

		ds := &helpers.DeckhouseSettings{
			ReleaseChannel: embeddedMUP.ReleaseChannel,
		}
		ds.Update.Mode = embeddedMUP.Update.Mode
		// Set a narrow window to ensure ReleaseApplyTime is adjusted
		ds.Update.Windows = update.Windows{{From: "08:00", To: "09:00"}}
		ds.Update.NotificationConfig.WebhookURL = svr.URL
		ds.Update.NotificationConfig.MinimalNotificationTime = libapi.Duration{Duration: time.Hour}

		suite.setupControllerSettings("notifier-webhook-minor-release-apply-time.yaml", initValues, ds)
		dr := suite.getDeckhouseRelease("v1.26.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)

		// Parse the applyTime from webhook message
		require.NotEmpty(suite.T(), webhookData.ApplyTime, "ApplyTime should be set in webhook data")

		// Parse the time from the message to verify it matches ApplyTime
		// The message format is: "Release will be applied at: Friday, 18-Oct-19 08:00:00 UTC"
		messageTimeMatch := regexp.MustCompile(`Release will be applied at: ([^"]+)`)
		matches := messageTimeMatch.FindStringSubmatch(httpBody)
		require.Len(suite.T(), matches, 2, "Message should contain 'Release will be applied at:'")

		// Trim any trailing whitespace or quotes
		messageTimeStr := strings.TrimSpace(matches[1])
		messageTime, err := time.Parse(time.RFC850, messageTimeStr)
		require.NoError(suite.T(), err, "Message time should be parseable")

		applyTime, err := time.Parse(time.RFC3339, webhookData.ApplyTime)
		require.NoError(suite.T(), err, "ApplyTime should be parseable")

		// Verify that the time in message matches ApplyTime field (ReleaseApplyTime)
		// The times should be approximately equal (within 1 minute tolerance for formatting differences)
		require.WithinDuration(suite.T(), applyTime, messageTime, time.Minute,
			"Message time should match ApplyTime field (ReleaseApplyTime), not ReleaseApplyAfterTime")

		require.Contains(suite.T(), httpBody, "New Deckhouse Release 1.26.0 is available")
		require.Contains(suite.T(), httpBody, `"version":"1.26.0"`)
		require.Contains(suite.T(), httpBody, `"subject":"Deckhouse"`)
	})

	suite.Run("Notification: patch release uses ReleaseApplyTime instead of ReleaseApplyAfterTime", func() {
		// This test verifies that notification for patch releases uses ReleaseApplyTime (the actual deploy time)
		// instead of ReleaseApplyAfterTime. When window is set, these times can differ:
		// ReleaseApplyTime is adjusted by window, while ReleaseApplyAfterTime may retain the notification period time.
		var httpBody string
		var webhookData updater.WebhookData
		svr := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			data, _ := io.ReadAll(r.Body)
			httpBody = string(data)
			_ = json.Unmarshal(data, &webhookData)
		}))
		defer svr.Close()

		ds := &helpers.DeckhouseSettings{
			ReleaseChannel: embeddedMUP.ReleaseChannel,
		}
		ds.Update.Mode = embeddedMUP.Update.Mode
		// Set a narrow window to ensure ReleaseApplyTime is adjusted
		ds.Update.Windows = update.Windows{{From: "08:00", To: "09:00"}}
		ds.Update.NotificationConfig.WebhookURL = svr.URL
		ds.Update.NotificationConfig.MinimalNotificationTime = libapi.Duration{Duration: time.Hour}
		ds.Update.NotificationConfig.ReleaseType = updater.ReleaseTypeAll

		suite.setupControllerSettings("notifier-webhook-patch-release-apply-time.yaml", initValues, ds)
		dr := suite.getDeckhouseRelease("v1.26.0")
		_, err := suite.ctr.createOrUpdateReconcile(ctx, dr)
		require.NoError(suite.T(), err)

		// Parse the applyTime from webhook message
		require.NotEmpty(suite.T(), webhookData.ApplyTime, "ApplyTime should be set in webhook data")

		// Parse the time from the message to verify it matches ApplyTime
		// The message format is: "Release will be applied at: Friday, 18-Oct-19 08:00:00 UTC"
		messageTimeMatch := regexp.MustCompile(`Release will be applied at: ([^"]+)`)
		matches := messageTimeMatch.FindStringSubmatch(httpBody)
		require.Len(suite.T(), matches, 2, "Message should contain 'Release will be applied at:'")

		// Trim any trailing whitespace or quotes
		messageTimeStr := strings.TrimSpace(matches[1])
		messageTime, err := time.Parse(time.RFC850, messageTimeStr)
		require.NoError(suite.T(), err, "Message time should be parseable")

		applyTime, err := time.Parse(time.RFC3339, webhookData.ApplyTime)
		require.NoError(suite.T(), err, "ApplyTime should be parseable")

		// Verify that the time in message matches ApplyTime field (ReleaseApplyTime)
		// The times should be approximately equal (within 1 minute tolerance for formatting differences)
		require.WithinDuration(suite.T(), applyTime, messageTime, time.Minute,
			"Message time should match ApplyTime field (ReleaseApplyTime), not ReleaseApplyAfterTime")

		require.Contains(suite.T(), httpBody, "New Deckhouse Release 1.25.1 is available")
		require.Contains(suite.T(), httpBody, `"version":"1.25.1"`)
		require.Contains(suite.T(), httpBody, `"subject":"Deckhouse"`)
	})
}

// The readiness of the Deckhouse pod is asked over the scheme of the controller API.
// The protected API presents a certificate that the check does not verify.
func TestPodReadinessFollowsControllerAPIScheme(t *testing.T) {
	for _, tt := range []struct {
		name      string
		protected bool
		tls       bool
		want      bool
	}{
		{name: "plain API", want: true},
		{name: "protected API with an untrusted certificate", protected: true, tls: true, want: true},
		{name: "protected API expected, plain listener", protected: true, want: false},
		{name: "plain API expected, TLS listener", tls: true, want: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				assert.Equal(t, http.MethodGet, req.Method)
				assert.Equal(t, "/readyz", req.URL.RequestURI())
				assert.Empty(t, req.Header.Get("Authorization"))
				w.WriteHeader(http.StatusOK)
			}))
			if tt.tls {
				server.StartTLS()
			} else {
				server.Start()
			}
			t.Cleanup(server.Close)

			host, port, err := net.SplitHostPort(server.Listener.Addr().String())
			require.NoError(t, err)
			previousAddress := addonapp.ListenAddress
			addonapp.ListenAddress = host
			t.Cleanup(func() { addonapp.ListenAddress = previousAddress })
			t.Setenv(envconfig.EnvListenPort, port)
			t.Setenv(app.EnvEnableProtectedControllerAPI, strconv.FormatBool(tt.protected))
			t.Setenv("D8_IS_TESTS_ENVIRONMENT", "false")

			r := &deckhouseReleaseReconciler{dc: dependency.NewDependencyContainer(), logger: log.NewNop()}
			require.Equal(t, tt.want, r.isDeckhousePodReady(t.Context()))
		})
	}
}

// TestImageAtVersionKeepsTheRegistry is why a release bump composes from the running image
// rather than from an address in the registry secret.
//
// Image references are rendered from `global.modulesImages.registry.base`, which the registry
// module may point at the in-cluster registry, while the secret describes the registry as seen
// from outside the cluster. Recomposing from the secret would apply an address that whatever
// rendered the Deployment does not use, and the two field managers would take turns
// overwriting each other on every reconciliation.
func TestImageAtVersionKeepsTheRegistry(t *testing.T) {
	tests := []struct {
		name    string
		current string
		version string
		want    string
		wantErr bool
	}{{
		name:    "the in-cluster address the registry module publishes",
		current: "registry.d8-system.svc:5001/system/deckhouse:v1.70.1",
		version: "v1.70.2",
		want:    "registry.d8-system.svc:5001/system/deckhouse:v1.70.2",
	}, {
		name:    "an upstream registry, which is every unmanaged cluster",
		current: "registry.deckhouse.io/deckhouse/ee:v1.70.1",
		version: "v1.70.2",
		want:    "registry.deckhouse.io/deckhouse/ee:v1.70.2",
	}, {
		// A port in the host is what makes splitting on the last colon insufficient on its
		// own: the colon before the port is not the one that separates the tag.
		name:    "a registry with a port and no tag",
		current: "registry.example.com:5000/deckhouse",
		version: "v1.70.2",
		want:    "registry.example.com:5000/deckhouse:v1.70.2",
	}, {
		name:    "pinned by digest, as a rendered pod spec names it",
		current: "registry.d8-system.svc:5001/system/deckhouse@sha256:0000000000000000000000000000000000000000000000000000000000000000",
		version: "v1.70.2",
		want:    "registry.d8-system.svc:5001/system/deckhouse:v1.70.2",
	}, {
		name:    "nothing to go on",
		current: "",
		version: "v1.70.2",
		wantErr: true,
	}}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := imageAtVersion(tt.current, tt.version)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// imageOwnedBy reads through a client that drops managedFields, as the fake one
// does, and reports manager as the only owner of the deckhouse image.
type imageOwnedBy struct {
	client.Reader
	manager string
}

func (r imageOwnedBy) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if err := r.Reader.Get(ctx, key, obj, opts...); err != nil {
		return err
	}

	obj.SetManagedFields([]metav1.ManagedFieldsEntry{{
		Manager:    r.manager,
		Operation:  metav1.ManagedFieldsOperationApply,
		FieldsType: "FieldsV1",
		FieldsV1:   &metav1.FieldsV1{Raw: []byte(`{"f:spec":{"f:template":{"f:spec":{"f:containers":{"k:{\"name\":\"deckhouse\"}":{".":{},"f:image":{},"f:name":{}}}}}}}`)},
	}})

	return nil
}
