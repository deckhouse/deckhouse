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
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/Masterminds/semver/v3"
	"github.com/gojuno/minimock/v3"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/fake"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"github.com/google/go-containerregistry/pkg/v1/static"
	crtypes "github.com/google/go-containerregistry/pkg/v1/types"
	"github.com/iancoleman/strcase"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/app"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/metrics"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha2"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/controller/module-controllers/utils"
	releaseUpdater "github.com/deckhouse/deckhouse/deckhouse-controller/pkg/releaseupdater"
	"github.com/deckhouse/deckhouse/go_lib/dependency"
	"github.com/deckhouse/deckhouse/go_lib/dependency/cr"
	"github.com/deckhouse/deckhouse/pkg/log"
	metricstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
)

func (suite *ControllerTestSuite) TestCheckDeckhouseRelease() {
	ctx := context.Background()

	var initValues = `{
"global": {
	"clusterConfiguration": {
		"kubernetesVersion": "1.29"
	},
	"modulesImages": {
		"registry": {
			"base": "my.registry.com/deckhouse"
		}
	},
	"discovery": {
		"clusterUUID": "21da7734-77a7-45ad-a795-ea0b629ee930"
	}
},
"deckhouse":{
	"bundle": "Default",
	"releaseChannel": "Stable"
}
}`

	var testDeckhouseVersionImage = &fake.FakeImage{
		ManifestStub: ManifestStub,
		LayersStub: func() ([]v1.Layer, error) {
			return []v1.Layer{&fakeLayer{}, &fakeLayer{
				FilesContent: map[string]string{
					"version.json": fmt.Sprintf("{`version`: `%s`}", testDeckhouseVersion),
				}}}, nil
		}}
	suite.Run("Have new deckhouse image", func() {
		targetImage := &fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{
					FilesContent: map[string]string{`version.json`: `{"version": "v1.16.3"}`}},
				}, nil
			},
			DigestStub: func() (v1.Hash, error) {
				return v1.NewHash("sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b777")
			},
		}
		dependency.TestDC.CRClient.ListTagsMock.Return([]string{"v1.16.3"}, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, testDeckhouseVersion).Then(testDeckhouseVersionImage, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "stable").Then(targetImage, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "v1.16.3").Then(targetImage, nil)

		suite.setupController("have-new-deckhouse-image.yaml", initValues, embeddedMUP)
		err := suite.ctr.checkDeckhouseRelease(ctx)
		require.NoError(suite.T(), err)
	})

	suite.Run("Have canary release wave 0", func() {
		targetImage := &fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{
					FilesContent: map[string]string{
						`version.json`: `{"version": "v1.16.0", "canary": {"stable": {"enabled": true, "waves": 5, "interval": "6m"}}}`,
					}}}, nil
			},
			DigestStub: func() (v1.Hash, error) {
				return v1.NewHash("sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855")
			},
		}
		dependency.TestDC.CRClient.ListTagsMock.Return([]string{"v1.16.0"}, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, testDeckhouseVersion).Then(testDeckhouseVersionImage, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "stable").Then(targetImage, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "v1.16.0").Then(targetImage, nil)

		suite.setupController("have-canary-release-wave-0.yaml", initValues, embeddedMUP)
		err := suite.ctr.checkDeckhouseRelease(ctx)
		require.NoError(suite.T(), err)
	})

	suite.Run("Have canary release wave 4", func() {
		targetImage := &fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{
					FilesContent: map[string]string{
						`version.json`: `{"version": "v1.16.5", "canary": {"stable": {"enabled": true, "waves": 5, "interval": "15m"}}}`,
					}}}, nil
			},
			DigestStub: func() (v1.Hash, error) {
				return v1.NewHash("sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b666")
			},
		}
		dependency.TestDC.CRClient.ListTagsMock.Return([]string{"v1.16.5"}, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, testDeckhouseVersion).Then(testDeckhouseVersionImage, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "stable").Then(targetImage, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "v1.16.5").Then(targetImage, nil)

		suite.setupController("have-canary-release-wave-4.yaml", initValues, embeddedMUP)
		err := suite.ctr.checkDeckhouseRelease(ctx)
		require.NoError(suite.T(), err)
	})

	suite.Run("Existed release suspended", func() {
		targetImage := &fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{
					FilesContent: map[string]string{`version.json`: `{"version": "v1.16.0", "suspend": true}`}}}, nil
			},
			DigestStub: func() (v1.Hash, error) {
				return v1.NewHash("sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855")
			},
		}
		dependency.TestDC.CRClient.ListTagsMock.Return([]string{"v1.16.0"}, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, testDeckhouseVersion).Then(testDeckhouseVersionImage, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "stable").Then(targetImage, nil)

		suite.setupController("existed-release-suspended.yaml", initValues, embeddedMUP)
		err := suite.ctr.checkDeckhouseRelease(ctx)
		require.NoError(suite.T(), err)
	})

	suite.Run("Deployed release suspended", func() {
		targetImage := &fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{
					FilesContent: map[string]string{`version.json`: `{"version": "v1.16.0", "suspend": true}`}}}, nil
			},
			DigestStub: func() (v1.Hash, error) {
				return v1.NewHash("sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855")
			},
		}
		dependency.TestDC.CRClient.ListTagsMock.Return([]string{"v1.16.0"}, nil)
		dependency.TestDC.CRClient.ImageMock.Return(targetImage, nil)

		suite.setupController("deployed-release-suspended.yaml", initValues, embeddedMUP)
		err := suite.ctr.checkDeckhouseRelease(ctx)
		require.NoError(suite.T(), err)
	})

	suite.Run("Release image not found in registry", func() {
		targetImage := &fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{
					FilesContent: map[string]string{`version.json`: `{"version": "v1.16.0"}`}}}, nil
			},
			DigestStub: func() (v1.Hash, error) {
				return v1.NewHash("sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855")
			},
		}
		// Digest fails — version tag v1.16.0 doesn't exist in release-channel repo.
		// This simulates a mirror registry with only channel tags (e.g., "beta").
		// Expected: error returned (no metric set), fetcher will retry on next cycle.
		dependency.TestDC.CRClient.DigestMock.Return("", &transport.Error{StatusCode: 404})
		dependency.TestDC.CRClient.ImageMock.Return(targetImage, nil)

		suite.setupController("no-version-tags-in-registry.yaml", initValues, embeddedMUP)
		err := suite.ctr.checkDeckhouseRelease(ctx)
		require.Error(suite.T(), err)
		assert.Contains(suite.T(), err.Error(), "not found in registry")
	})

	suite.Run("New release suspended", func() {
		targetImage := &fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{
					FilesContent: map[string]string{`version.json`: `{"version": "v1.16.0", "suspend": true}`}}}, nil
			},
			DigestStub: func() (v1.Hash, error) {
				return v1.NewHash("sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855")
			},
		}
		dependency.TestDC.CRClient.ListTagsMock.Return([]string{"v1.16.0"}, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, testDeckhouseVersion).Then(testDeckhouseVersionImage, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "stable").Then(targetImage, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "v1.16.0").Then(targetImage, nil)

		suite.setupController("new-release-suspended.yaml", initValues, embeddedMUP)
		err := suite.ctr.checkDeckhouseRelease(ctx)
		require.NoError(suite.T(), err)
	})

	suite.Run("Resume suspended release", func() {
		targetImage := &fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{
					FilesContent: map[string]string{`version.json`: `{"version": "v1.16.0"}`}}}, nil
			},
			DigestStub: func() (v1.Hash, error) {
				return v1.NewHash("sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855")
			},
		}
		dependency.TestDC.CRClient.ListTagsMock.Return([]string{"v1.16.0"}, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, testDeckhouseVersion).Then(testDeckhouseVersionImage, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "stable").Then(targetImage, nil)

		suite.setupController("resume-suspended-release.yaml", initValues, embeddedMUP)
		err := suite.ctr.checkDeckhouseRelease(ctx)
		require.NoError(suite.T(), err)
	})

	suite.Run("Image hash not changed", func() {
		channel := releaseTestImage(`{"version":"v1.15.0"}`)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, testDeckhouseVersion).Then(testDeckhouseVersionImage, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "stable").Then(channel, nil)
		dependency.TestDC.CRClient.ListTagsMock.Return([]string{testDeckhouseVersion}, nil)

		suite.setupController("image-hash-not-changed.yaml", initValues, embeddedMUP)
		require.NoError(suite.T(), suite.ctr.checkDeckhouseRelease(ctx))
		reads := channel.LayersCallCount()
		require.Positive(suite.T(), reads)

		require.NoError(suite.T(), suite.ctr.checkDeckhouseRelease(ctx))
		require.Equal(suite.T(), 2, channel.DigestCallCount())
		require.Equal(suite.T(), reads, channel.LayersCallCount())
	})

	suite.Run("Release has requirements", func() {
		targetImage := &fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{
					FilesContent: map[string]string{
						`version.json`: `{"version": "v1.16.0", "requirements": {"k8s": "1.19", "req1": "dep1"}}`,
					}}}, nil
			},
			DigestStub: func() (v1.Hash, error) {
				return v1.NewHash("sha256:e1752280e1115ac71ca734ed769f9a1af979aaee4013cdafb62d0f9090f66858")
			},
		}
		dependency.TestDC.CRClient.ListTagsMock.Return([]string{"v1.16.0"}, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, testDeckhouseVersion).Then(testDeckhouseVersionImage, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "stable").Then(targetImage, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "v1.16.0").Then(targetImage, nil)

		suite.setupController("release-has-requirements.yaml", initValues, embeddedMUP)
		err := suite.ctr.checkDeckhouseRelease(ctx)
		require.NoError(suite.T(), err)
	})

	suite.Run("Release has canary", func() {
		targetImage := &fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{
					FilesContent: map[string]string{
						"version.json": `{"version":"v1.16.1","canary":{"stable":{"enabled":true,"interval":"30m","waves":6},"alpha":{"enabled":true,"interval":"5m","waves":2}, "beta":{"enabled":false,"interval":"1m","waves":1},"early-access":{"enabled":true,"interval":"30m","waves":6},"rock-solid":{"enabled":false,"interval":"5m","waves":5}}}`}}}, nil
			},
			DigestStub: func() (v1.Hash, error) {
				return v1.NewHash("sha256:e1752280e1115ac71ca734ed769f9a1af979aaee4013cdafb62d0f9090f76859")
			},
		}
		dependency.TestDC.CRClient.ListTagsMock.Return([]string{"v1.16.1"}, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, testDeckhouseVersion).Then(testDeckhouseVersionImage, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "stable").Then(targetImage, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "v1.16.1").Then(targetImage, nil)

		suite.setupController("release-has-canary.yaml", initValues, embeddedMUP)
		err := suite.ctr.checkDeckhouseRelease(ctx)
		require.NoError(suite.T(), err)
	})

	suite.Run("Release has cooldown", func() {
		targetImage := &fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{FilesContent: map[string]string{
					"version.json": `{"version":"v1.16.0"}`,
				}}}, nil
			},
			DigestStub: func() (v1.Hash, error) {
				return v1.NewHash("sha256:e1752280e1115ac71ca734ed769f9a1af979aaee4013cdafb62d0f9090f76859")
			},
			ConfigFileStub: func() (*v1.ConfigFile, error) {
				return &v1.ConfigFile{
					Config: v1.Config{
						Labels: map[string]string{"cooldown": "2026-06-06 16:16:16"},
					},
				}, nil
			},
		}
		dependency.TestDC.CRClient.ListTagsMock.Return([]string{"v1.16.0"}, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, testDeckhouseVersion).Then(testDeckhouseVersionImage, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "stable").Then(targetImage, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "v1.16.0").Then(targetImage, nil)

		suite.setupController("release-has-cooldown.yaml", initValues, embeddedMUP)
		err := suite.ctr.checkDeckhouseRelease(ctx)
		require.NoError(suite.T(), err)
	})

	suite.Run("Inherit release cooldown", func() {
		targetImage := &fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{FilesContent: map[string]string{
					"version.json": `{"version":"v1.16.1"}`,
				}}}, nil
			},
			DigestStub: func() (v1.Hash, error) {
				return v1.NewHash("sha256:e1752280e1115ac71ca734ed769f9a1af979aaee4013cdafb62d0f9090f76869")
			},
			ConfigFileStub: func() (*v1.ConfigFile, error) {
				return &v1.ConfigFile{
					Config: v1.Config{
						Labels: map[string]string{"cooldown": "2026-06-06 16:16:16"},
					},
				}, nil
			},
		}
		dependency.TestDC.CRClient.ListTagsMock.Return([]string{"v1.16.1"}, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, testDeckhouseVersion).Then(testDeckhouseVersionImage, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "stable").Then(targetImage, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "v1.16.1").Then(targetImage, nil)

		suite.setupController("inherit-release-cooldown.yaml", initValues, embeddedMUP)
		err := suite.ctr.checkDeckhouseRelease(ctx)
		require.NoError(suite.T(), err)
	})

	suite.Run("Patch release has own cooldown", func() {
		targetImage := &fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{FilesContent: map[string]string{
					"version.json": `{"version":"v1.16.2"}`,
				}}}, nil
			},
			DigestStub: func() (v1.Hash, error) {
				return v1.NewHash("sha256:e1752280e1115ac71ca734ed769f9a1af979aaee4013cdafb62d0f9090f76879")
			},
			ConfigFileStub: func() (*v1.ConfigFile, error) {
				return &v1.ConfigFile{
					Config: v1.Config{
						Labels: map[string]string{"cooldown": "2030-05-05T15:15:15Z"},
					},
				}, nil
			},
		}
		dependency.TestDC.CRClient.ListTagsMock.Return([]string{"v1.16.2"}, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, testDeckhouseVersion).Then(testDeckhouseVersionImage, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "stable").Then(targetImage, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "v1.16.2").Then(targetImage, nil)

		suite.setupController("patch-release-has-own-cooldown.yaml", initValues, embeddedMUP)
		err := suite.ctr.checkDeckhouseRelease(ctx)
		require.NoError(suite.T(), err)
	})

	suite.Run("Release has disruptions", func() {
		targetImage := &fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{FilesContent: map[string]string{
					"version.json": `{"version": "v1.16.0", "disruptions":{"1.16":["ingressNginx"]}}`,
				}}}, nil
			},
			DigestStub: func() (v1.Hash, error) {
				return v1.NewHash("sha256:e1752280e1115ac71ca734ed769f9a1af979aaee4013cdafb62d0f9090f66859")
			},
		}
		dependency.TestDC.CRClient.ListTagsMock.Return([]string{"v1.16.0"}, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, testDeckhouseVersion).Then(testDeckhouseVersionImage, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "stable").Then(targetImage, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "v1.16.0").Then(targetImage, nil)

		suite.setupController("release-has-disruptions.yaml", initValues, embeddedMUP)
		err := suite.ctr.checkDeckhouseRelease(ctx)
		require.NoError(suite.T(), err)
	})

	suite.Run("Release with changelog", func() {
		changelogTemplate := `
cert-manager:
 fixes:
   - summary: Remove D8CertmanagerOrphanSecretsWithoutCorrespondingCertificateResources
     pull_request: https://github.com/deckhouse/deckhouse/pull/999
ci:
 fixes:
   - summary: Fix GitLab CI (.gitlab-ci-simple.yml)
     pull_request: https://github.com/deckhouse/deckhouse/pull/911
global:
 features:
   - description: All master nodes will have %s role in new exist clusters.
     note: Add migration for adding role. Bashible steps will be rerunned on master nodes.
     pull_request: https://github.com/deckhouse/deckhouse/pull/562
   - description: Update Kubernetes patch versions.
     pull_request: https://github.com/deckhouse/deckhouse/pull/558
 fixes:
   - description: Fix parsing deckhouse images repo if there is the sha256 sum in the image name
     pull_request: https://github.com/deckhouse/deckhouse/pull/527
   - description: Fix serialization of empty strings in secrets
     pull_request: https://github.com/deckhouse/deckhouse/pull/523
`

		changelog := fmt.Sprintf(changelogTemplate, "`control-plane`") // global.features[0].description

		targetImage := &fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{
					&fakeLayer{},
					&fakeLayer{FilesContent: map[string]string{
						"version.json":   `{"version": "v1.16.0"}`,
						"changelog.yaml": changelog,
					}},
				}, nil
			},
			DigestStub: func() (v1.Hash, error) {
				return v1.NewHash("sha256:e1752280e1115ac71ca734ed769f9a1af979aaee4013cdafb62d0f9090f66858")
			},
		}
		dependency.TestDC.CRClient.ListTagsMock.Return([]string{"v1.16.0"}, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, testDeckhouseVersion).Then(testDeckhouseVersionImage, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "stable").Then(targetImage, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "v1.16.0").Then(targetImage, nil)

		suite.setupController("release-with-changelog.yaml", initValues, embeddedMUP)
		err := suite.ctr.checkDeckhouseRelease(ctx)
		require.NoError(suite.T(), err)
	})

	suite.Run("Release with module.yaml", func() {
		moduleYaml := `
name: deckhouse
weight: 2
stage: "General Availability"
requirements:
  kubernetes: ">= 1.27"
subsystems:
  - deckhouse
namespace: d8-system
disable:
  confirmation: true
  message: "Disabling this module will completely stop normal operation of the Deckhouse Kubernetes Platform."
`
		targetImage := &fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{
					&fakeLayer{},
					&fakeLayer{FilesContent: map[string]string{
						"version.json": `{"version": "v1.16.0"}`,
						"module.yaml":  moduleYaml,
					}},
				}, nil
			},
			DigestStub: func() (v1.Hash, error) {
				return v1.NewHash("sha256:e1752280e1115ac71ca734ed769f9a1af979aaee4013cdafb62d0f9090f66858")
			},
		}
		dependency.TestDC.CRClient.ListTagsMock.Return([]string{"v1.16.0"}, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, testDeckhouseVersion).Then(testDeckhouseVersionImage, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "stable").Then(targetImage, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "v1.16.0").Then(targetImage, nil)

		suite.setupController("release-with-module-yaml.yaml", initValues, embeddedMUP)
		err := suite.ctr.checkDeckhouseRelease(ctx)
		require.NoError(suite.T(), err)
	})

	suite.Run("StepByStepUpdateFailed", func() {
		// Test case: v1.32.x is completely missing from registry
		// Expected behavior: create sequential releases (v1.31.1) and stop when gap detected (returning error)
		dependency.TestDC.CRClient.ListTagsMock.Return([]string{
			"v1.31.0",
			"v1.31.1",
			"v1.33.0",
			"v1.33.1",
			"v1.34.0",
		}, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "stable").Then(&fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{FilesContent: map[string]string{"version.json": `{"version":"v1.34.0"}`}}}, nil
			},
			DigestStub: func() (v1.Hash, error) {
				return v1.NewHash("sha256:e1752280e1115ac71ca734ed769f9a1af979aaee4013cdafb62d0f9090f76879")
			},
		}, nil)

		// Mock for v1.31.1 - needed because code processes versions sequentially
		// and will create this release before detecting the gap at v1.33.1
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "v1.31.1").Then(&fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{FilesContent: map[string]string{"version.json": `{"version":"v1.31.1"}`}}}, nil
			},
		}, nil)

		suite.setupController("step-by-step-update-failed.yaml", initValues, embeddedMUP)
		err := suite.ctr.checkDeckhouseRelease(ctx)
		require.Error(suite.T(), err)
	})

	suite.Run("StepByStepUpdateSuccessfully", func() {
		dependency.TestDC.CRClient.ListTagsMock.Return([]string{
			"v1.31.0",
			"v1.31.1",
			"v1.32.0",
			"v1.32.1",
			"v1.32.2",
			"v1.32.3",
			"v1.33.0",
			"v1.33.1",
		}, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "stable").Then(&fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{FilesContent: map[string]string{"version.json": `{"version":"v1.33.1"}`}}}, nil
			},
			DigestStub: func() (v1.Hash, error) {
				return v1.NewHash("sha256:e1752280e1115ac71ca734ed769f9a1af979aaee4013cdafb62d0f9090f76879")
			},
		}, nil)

		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "v1.31.1").Then(&fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{FilesContent: map[string]string{"version.json": `{"version":"v1.31.1"}`}}}, nil
			},
		}, nil)

		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "v1.32.3").Then(&fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{FilesContent: map[string]string{"version.json": `{"version":"v1.32.3"}`}}}, nil
			},
		}, nil)

		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "v1.33.1").Then(&fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{FilesContent: map[string]string{"version.json": `{"version":"v1.33.1"}`}}}, nil
			},
		}, nil)

		suite.setupController("step-by-step-update-successfully.yaml", initValues, embeddedMUP)
		err := suite.ctr.checkDeckhouseRelease(ctx)
		require.NoError(suite.T(), err)
	})

	suite.Run("StepByStepUpdateToSuspendedChannelRelease", func() {
		// The channel head (v1.33.1) is suspended on the release-channel image, but
		// the per-version images used for the step-by-step catch-up do not carry the
		// suspend flag. The target release must still be created suspended, while the
		// intermediate releases must not.
		dependency.TestDC.CRClient.ListTagsMock.Return([]string{
			"v1.31.0",
			"v1.31.1",
			"v1.32.0",
			"v1.32.1",
			"v1.32.2",
			"v1.32.3",
			"v1.33.0",
			"v1.33.1",
		}, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "stable").Then(&fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{FilesContent: map[string]string{"version.json": `{"version":"v1.33.1","suspend":true}`}}}, nil
			},
			DigestStub: func() (v1.Hash, error) {
				return v1.NewHash("sha256:e1752280e1115ac71ca734ed769f9a1af979aaee4013cdafb62d0f9090f76879")
			},
		}, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "v1.31.1").Then(&fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{FilesContent: map[string]string{"version.json": `{"version":"v1.31.1"}`}}}, nil
			},
		}, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "v1.32.3").Then(&fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{FilesContent: map[string]string{"version.json": `{"version":"v1.32.3"}`}}}, nil
			},
		}, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "v1.33.1").Then(&fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{FilesContent: map[string]string{"version.json": `{"version":"v1.33.1"}`}}}, nil
			},
		}, nil)

		suite.setupController("step-by-step-update-to-suspended.yaml", initValues, embeddedMUP)
		err := suite.ctr.checkDeckhouseRelease(ctx)
		require.NoError(suite.T(), err)
	})

	// The cluster lags several PATCHES behind
	// within the same minor (v1.76.9 -> v1.76.11). getNewVersions collapses a minor
	// to its highest patch, so the intermediate v1.76.10 is never created and the
	// cluster jumps straight to the suspended channel head. The head must still be
	// created suspended.
	suite.Run("StepByStepSameMinorJumpToSuspendedChannelRelease", func() {
		dependency.TestDC.CRClient.ListTagsMock.Return([]string{
			"v1.76.9",
			"v1.76.10",
			"v1.76.11",
		}, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "stable").Then(&fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{FilesContent: map[string]string{"version.json": `{"version":"v1.76.11","suspend":true}`}}}, nil
			},
			DigestStub: func() (v1.Hash, error) {
				return v1.NewHash("sha256:e1752280e1115ac71ca734ed769f9a1af979aaee4013cdafb62d0f9090f76879")
			},
		}, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "v1.76.11").Then(&fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{FilesContent: map[string]string{"version.json": `{"version":"v1.76.11"}`}}}, nil
			},
		}, nil)

		suite.setupController("step-by-step-same-minor-to-suspended.yaml", initValues, embeddedMUP)
		err := suite.ctr.checkDeckhouseRelease(ctx)
		require.NoError(suite.T(), err)
	})

	// A behind cluster reaches the suspended
	// channel head through step-by-step; after the release is created it must be
	// moved to the Suspended phase by the reconciler and must NOT deploy. Reconciling
	// a suspended release patches it to Suspended and then errors on the task
	// calculation, exactly like the existing "Suspend release" reconcile test.
	suite.Run("StepByStepToSuspendedReleaseIsNotDeployed", func() {
		dependency.TestDC.CRClient.ListTagsMock.Return([]string{
			"v1.76.9",
			"v1.76.10",
			"v1.76.11",
		}, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "stable").Then(&fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{FilesContent: map[string]string{"version.json": `{"version":"v1.76.11","suspend":true}`}}}, nil
			},
			DigestStub: func() (v1.Hash, error) {
				return v1.NewHash("sha256:e1752280e1115ac71ca734ed769f9a1af979aaee4013cdafb62d0f9090f76879")
			},
		}, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "v1.76.11").Then(&fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{FilesContent: map[string]string{"version.json": `{"version":"v1.76.11"}`}}}, nil
			},
		}, nil)

		suite.setupController("step-by-step-to-suspended-not-deployed.yaml", initValues, embeddedMUP)
		err := suite.ctr.checkDeckhouseRelease(ctx)
		require.NoError(suite.T(), err)

		created := suite.getDeckhouseRelease("v1.76.11")

		// First reconcile initializes the freshly created release (empty phase -> Pending).
		_, err = suite.ctr.createOrUpdateReconcile(ctx, created)
		require.NoError(suite.T(), err)

		// Second reconcile processes the pending release: the suspend annotation moves
		// it to Suspended and short-circuits the task calculation, so it never deploys.
		pending := suite.getDeckhouseRelease("v1.76.11")
		_, err = suite.ctr.createOrUpdateReconcile(ctx, pending)
		require.Error(suite.T(), err)
		require.Contains(suite.T(), err.Error(), "release phase is not pending")
	})

	// Same behind-cluster step-by-step, but the
	// channel head is NOT suspended. Neither the head nor the intermediates may get
	// the suspend annotation - guards against the propagation degenerating into
	// "always suspend".
	suite.Run("StepByStepToNotSuspendedChannelRelease", func() {
		dependency.TestDC.CRClient.ListTagsMock.Return([]string{
			"v1.76.9",
			"v1.76.10",
			"v1.76.11",
		}, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "stable").Then(&fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{FilesContent: map[string]string{"version.json": `{"version":"v1.76.11"}`}}}, nil
			},
			DigestStub: func() (v1.Hash, error) {
				return v1.NewHash("sha256:e1752280e1115ac71ca734ed769f9a1af979aaee4013cdafb62d0f9090f76879")
			},
		}, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "v1.76.11").Then(&fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{FilesContent: map[string]string{"version.json": `{"version":"v1.76.11"}`}}}, nil
			},
		}, nil)

		suite.setupController("step-by-step-not-suspended-control.yaml", initValues, embeddedMUP)
		err := suite.ctr.checkDeckhouseRelease(ctx)
		require.NoError(suite.T(), err)
	})

	// The head already sits
	// in the cluster in the Suspended phase; the channel drops the suspend flag, so
	// the suspend annotation must be removed (the equal-branch resume path).
	suite.Run("StepByStepResumePreviouslySuspendedHead", func() {
		dependency.TestDC.CRClient.ListTagsMock.Return([]string{
			"v1.33.0",
			"v1.33.1",
		}, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "stable").Then(&fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{FilesContent: map[string]string{"version.json": `{"version":"v1.33.1"}`}}}, nil
			},
			DigestStub: func() (v1.Hash, error) {
				return v1.NewHash("sha256:e1752280e1115ac71ca734ed769f9a1af979aaee4013cdafb62d0f9090f76879")
			},
		}, nil)

		suite.setupController("step-by-step-resume-suspended-head.yaml", initValues, embeddedMUP)
		err := suite.ctr.checkDeckhouseRelease(ctx)
		require.NoError(suite.T(), err)
	})

	// the registry holds a higher patch (v1.33.2) than the suspended
	// channel head (v1.33.1). getNewVersions substitutes the target, so only v1.33.1
	// is created and suspended; v1.33.2 must not be created (the channel still points
	// at v1.33.1).
	suite.Run("StepByStepSuspendedHeadIsNotHighestPatchInRegistry", func() {
		dependency.TestDC.CRClient.ListTagsMock.Return([]string{
			"v1.33.0",
			"v1.33.1",
			"v1.33.2",
		}, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "stable").Then(&fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{FilesContent: map[string]string{"version.json": `{"version":"v1.33.1","suspend":true}`}}}, nil
			},
			DigestStub: func() (v1.Hash, error) {
				return v1.NewHash("sha256:e1752280e1115ac71ca734ed769f9a1af979aaee4013cdafb62d0f9090f76879")
			},
		}, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "v1.33.1").Then(&fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{FilesContent: map[string]string{"version.json": `{"version":"v1.33.1"}`}}}, nil
			},
		}, nil)

		suite.setupController("step-by-step-head-not-highest-patch.yaml", initValues, embeddedMUP)
		err := suite.ctr.checkDeckhouseRelease(ctx)
		require.NoError(suite.T(), err)

		var higher v1alpha1.DeckhouseRelease
		err = suite.Client().Get(ctx, types.NamespacedName{Name: "v1.33.2"}, &higher)
		require.Error(suite.T(), err, "a patch higher than the channel head must not be created")
	})

	// the suspended channel head already exists in the cluster as a
	// Pending release (created by an earlier run) while a Deployed predecessor sits
	// behind it. There are no new versions to fetch (len(vers)==0), so the suspend
	// flag must reach the existing release through the equal-branch patch.
	suite.Run("StepByStepSuspendExistingPendingHead", func() {
		dependency.TestDC.CRClient.ListTagsMock.Return([]string{
			"v1.33.0",
			"v1.33.1",
		}, nil)
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "stable").Then(&fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{FilesContent: map[string]string{"version.json": `{"version":"v1.33.1","suspend":true}`}}}, nil
			},
			DigestStub: func() (v1.Hash, error) {
				return v1.NewHash("sha256:e1752280e1115ac71ca734ed769f9a1af979aaee4013cdafb62d0f9090f76879")
			},
		}, nil)

		suite.setupController("existing-pending-head-suspended-step-by-step.yaml", initValues, embeddedMUP)
		err := suite.ctr.checkDeckhouseRelease(ctx)
		require.NoError(suite.T(), err)

		head := suite.getDeckhouseRelease("v1.33.1")
		require.True(suite.T(), head.GetSuspend(), "existing pending head must receive the suspend annotation")
	})

	suite.Run("Restore absent releases from a registry", func() {
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "stable").Then(&fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{
					&fakeLayer{},
					&fakeLayer{FilesContent: map[string]string{
						"version.json": `{"version":"v1.60.2"}`,
					}},
				}, nil
			},
		}, nil)

		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "v1.58.1").Then(&fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{
					&fakeLayer{},
					&fakeLayer{FilesContent: map[string]string{
						"version.json": `{"version":"v1.58.1"}`,
					}},
				}, nil
			},
		}, nil)

		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "v1.59.3").Then(&fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{
					&fakeLayer{},
					&fakeLayer{FilesContent: map[string]string{
						"version.json": `{"version":"v1.59.3"}`,
					}},
				}, nil
			},
		}, nil)

		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "v1.60.2").Then(&fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{
					&fakeLayer{},
					&fakeLayer{FilesContent: map[string]string{
						"version.json": `{"version":"v1.60.2"}`,
					}},
				}, nil
			},
		}, nil)

		dependency.TestDC.CRClient.ListTagsMock.Return([]string{
			"v1.56.0",
			"v1.57.0",
			"v1.57.1",
			"v1.57.2",
			"v1.58.0",
			"v1.58.1",
			"v1.59.0",
			"v1.59.1",
			"v1.59.2",
			"v1.59.3",
			"v1.60.0",
			"v1.60.1",
			"v1.60.2",
		}, nil)

		suite.setupController("restore-absent-releases-from-registry.yaml", initValues, embeddedMUP)
		err := suite.ctr.checkDeckhouseRelease(ctx)
		require.NoError(suite.T(), err)
	})

	suite.Run("Check LTS release channel", func() {
		dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "lts").Then(&fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{
					&fakeLayer{},
					&fakeLayer{FilesContent: map[string]string{
						"version.json": `{"version":"v1.37.0"}`,
					}},
				}, nil
			},
		}, nil)

		suite.setupController("lts-release-channel.yaml", initValues, &v1alpha2.ModuleUpdatePolicySpec{
			Update: v1alpha2.ModuleUpdatePolicySpecUpdate{
				Mode: v1alpha2.UpdateModeAuto.String(),
			},
			ReleaseChannel: "LTS",
		})
		err := suite.ctr.checkDeckhouseRelease(ctx)
		require.NoError(suite.T(), err)
	})

	suite.Run("Correct links in registry", func() {
		dc := newMockedContainerWithData(suite.T(),
			"v1.18.0",
			// versions differ only in patch and we don't have requests to registry
			[]string{"v1.15.0", "v1.16.0", "v1.17.0", "v1.18.0"})
		suite.setupController("correct-link-registry.yaml", initValues, embeddedMUP, withDependencyContainer(dc))
		err := suite.ctr.checkDeckhouseRelease(context.TODO())
		require.NoError(suite.T(), err)
	})

	suite.Run("Prerelease versions are forbidden", func() {
		suite.Run("Prerelease version blocked from channel", func() {
			tags := []string{
				"v1.16.0",
				"v1.17.0-alpha.1", // Should be filtered out by regex
			}

			suite.setupRegistryMocks(tags, "v1.17.0-alpha.1")

			suite.setupController("prerelease-version-blocked-from-channel.yaml", initValues, embeddedMUP)

			repeatTest(func() {
				_ = suite.ctr.checkDeckhouseRelease(ctx)
			})
		})

		suite.Run("Prerelease versions blocked with step-by-step", func() {
			// Input tags: v1.16.0, v1.17.0-alpha.1, v1.18.0
			// Expected output: v1.15.0 (restored) + v1.16.0
			tags := []string{
				"v1.16.0",
				"v1.17.0-alpha.1", // Should be filtered out by regex
				"v1.18.0",
			}

			suite.setupRegistryMocks(tags, "v1.18.0")

			suite.setupController("prerelease-version-blocked-with-step-by-step.yaml", initValues, embeddedMUP)

			repeatTest(func() {
				_ = suite.ctr.checkDeckhouseRelease(ctx)
			})
		})
	})
}

func releaseTestImage(versionJSON string) *fake.FakeImage {
	return &fake.FakeImage{
		ManifestStub: ManifestStub,
		DigestStub: func() (v1.Hash, error) {
			digest, _, err := v1.SHA256(strings.NewReader(versionJSON))
			return digest, err
		},
		LayersStub: func() ([]v1.Layer, error) {
			return []v1.Layer{&fakeLayer{FilesContent: map[string]string{"version.json": versionJSON}}}, nil
		},
	}
}

func setupChannelCheck(t *testing.T) (*deckhouseReleaseReconciler, *cr.ClientMock) {
	t.Helper()

	dc := dependency.NewMockedContainer()
	dc.CRClient = cr.NewClientMock(t)
	dc.CRClient.ListTagsMock.Return([]string{"v1.16.0"}, nil)
	r, cl := setupFakeController(t, "", initValues, embeddedMUP, withDependencyContainer(dc))

	deployed := &v1alpha1.DeckhouseRelease{}
	deployed.Name = testDeckhouseVersion
	deployed.Spec.Version = deployed.Name
	require.NoError(t, cl.Create(t.Context(), deployed))
	deployed.Status.Phase = v1alpha1.DeckhouseReleasePhaseDeployed
	require.NoError(t, cl.Status().Update(t.Context(), deployed))

	return r, dc.CRClient
}

func TestChannelMetadataRetriesMissingVersionAndRestoresRelease(t *testing.T) {
	ctx := t.Context()
	r, registry := setupChannelCheck(t)
	channel := releaseTestImage(`{"version":"v1.16.0"}`)
	version := releaseTestImage(`{"version":"v1.16.0"}`)
	registry.ImageMock.When(minimock.AnyContext, "stable").Then(channel, nil)
	registry.ImageMock.When(minimock.AnyContext, "v1.16.0").Then(version, nil)

	// A mirror can publish the channel before the target version.
	ready := false
	registry.DigestMock.Set(func(_ context.Context, tag string) (string, error) {
		require.Equal(t, "v1.16.0", tag)
		if !ready {
			return "", &transport.Error{StatusCode: http.StatusNotFound}
		}
		return "sha256:test", nil
	})
	require.ErrorContains(t, r.checkDeckhouseRelease(ctx), "not found in registry")
	failedReads := channel.LayersCallCount()

	ready = true
	require.NoError(t, r.checkDeckhouseRelease(ctx))
	reads := channel.LayersCallCount()
	require.Greater(t, reads, failedReads)

	key := types.NamespacedName{Name: "v1.16.0"}
	target := &v1alpha1.DeckhouseRelease{}
	require.NoError(t, r.client.Get(ctx, key, target))
	require.NoError(t, r.client.Delete(ctx, target))
	require.NoError(t, r.checkDeckhouseRelease(ctx))
	require.NoError(t, r.client.Get(ctx, key, &v1alpha1.DeckhouseRelease{}))
	require.Equal(t, reads, channel.LayersCallCount())
}

func TestChannelMetadataTracksSuspendForSameVersion(t *testing.T) {
	ctx := t.Context()
	r, registry := setupChannelCheck(t)
	registry.DigestMock.Return("sha256:test", nil)
	version := releaseTestImage(`{"version":"v1.16.0"}`)
	channel := releaseTestImage(`{"version":"v1.16.0"}`)
	var channelErr error
	registry.ImageMock.Set(func(_ context.Context, tag string) (v1.Image, error) {
		if tag == "stable" {
			return channel, channelErr
		}
		require.Equal(t, "v1.16.0", tag)
		return version, nil
	})
	getRelease := func() *v1alpha1.DeckhouseRelease {
		t.Helper()
		target := &v1alpha1.DeckhouseRelease{}
		require.NoError(t, r.client.Get(ctx, types.NamespacedName{Name: "v1.16.0"}, target))
		return target
	}

	require.NoError(t, r.checkDeckhouseRelease(ctx))
	target := getRelease()
	target.Status.Phase = v1alpha1.DeckhouseReleasePhasePending
	require.NoError(t, r.client.Status().Update(ctx, target))

	channel = releaseTestImage(`{"version":"v1.16.0","suspend":true}`)
	require.NoError(t, r.checkDeckhouseRelease(ctx))
	reads := channel.LayersCallCount()
	target = getRelease()
	require.Equal(t, "true", target.Annotations[v1alpha1.DeckhouseReleaseAnnotationSuspended])

	delete(target.Annotations, v1alpha1.DeckhouseReleaseAnnotationSuspended)
	require.NoError(t, r.client.Update(ctx, target))

	// A cached suspend flag is valid only after the registry confirms the digest.
	channelErr = &transport.Error{StatusCode: http.StatusUnauthorized}
	require.ErrorIs(t, r.checkDeckhouseRelease(ctx), channelErr)
	require.NotContains(t, getRelease().Annotations, v1alpha1.DeckhouseReleaseAnnotationSuspended)

	channelErr = nil
	require.NoError(t, r.checkDeckhouseRelease(ctx))
	target = getRelease()
	require.Equal(t, "true", target.Annotations[v1alpha1.DeckhouseReleaseAnnotationSuspended])
	require.Equal(t, reads, channel.LayersCallCount())

	target.Status.Phase = v1alpha1.DeckhouseReleasePhaseSuspended
	require.NoError(t, r.client.Status().Update(ctx, target))
	channel = releaseTestImage(`{"version":"v1.16.0"}`)
	require.NoError(t, r.checkDeckhouseRelease(ctx))
	target = getRelease()
	require.Empty(t, target.Annotations[v1alpha1.DeckhouseReleaseAnnotationSuspended])
	require.Equal(t, v1alpha1.DeckhouseReleasePhasePending, target.Status.Phase)
}

func TestChannelMetadataIsScopedToRegistryAndChannel(t *testing.T) {
	ctx := t.Context()
	r, registry := setupChannelCheck(t)
	channel := releaseTestImage(`{"version":"v1.16.0"}`)
	registry.DigestMock.Return("sha256:test", nil)
	registry.ImageMock.When(minimock.AnyContext, "stable").Then(channel, nil)
	registry.ImageMock.When(minimock.AnyContext, "beta").Then(channel, nil)
	registry.ImageMock.When(minimock.AnyContext, "v1.16.0").Then(releaseTestImage(`{"version":"v1.16.0"}`), nil)
	require.NoError(t, r.checkDeckhouseRelease(ctx))
	reads := channel.LayersCallCount()

	settings := *r.updateSettings.Get()
	settings.ReleaseChannel = "Beta"
	r.updateSettings.Set(&settings)
	require.NoError(t, r.checkDeckhouseRelease(ctx))
	require.Greater(t, channel.LayersCallCount(), reads)
	reads = channel.LayersCallCount()

	secret := &corev1.Secret{}
	key := types.NamespacedName{Namespace: app.NamespaceDeckhouse, Name: app.SecretRegistry}
	require.NoError(t, r.client.Get(ctx, key, secret))
	secret.Data["imagesRegistry"] = []byte("mirror.example.com/deckhouse")
	require.NoError(t, r.client.Update(ctx, secret))
	require.NoError(t, r.checkDeckhouseRelease(ctx))
	require.Greater(t, channel.LayersCallCount(), reads)
}

func (suite *ControllerTestSuite) setupRegistryMocks(tags []string, channelVersion string) {
	// Setup ListTagsMock
	dependency.TestDC.CRClient.ListTagsMock.Optional().Return(tags, nil)

	// Additional mock for current deployed release restoration
	dependency.TestDC.CRClient.ImageMock.Optional().When(minimock.AnyContext, "v1.15.0").Then(&fake.FakeImage{
		ManifestStub: ManifestStub,
		LayersStub: func() ([]v1.Layer, error) {
			return []v1.Layer{&fakeLayer{}, &fakeLayer{
				FilesContent: map[string]string{
					"version.json": `{"version": "v1.15.0"}`,
				}}}, nil
		},
	}, nil)

	// Setup channel image mock (stable, lts, etc.)
	dependency.TestDC.CRClient.ImageMock.When(minimock.AnyContext, "stable").Then(&fake.FakeImage{
		ManifestStub: ManifestStub,
		LayersStub: func() ([]v1.Layer, error) {
			return []v1.Layer{&fakeLayer{}, &fakeLayer{
				FilesContent: map[string]string{
					"version.json": fmt.Sprintf(`{"version": "%s"}`, channelVersion),
				}}}, nil
		},
		DigestStub: func() (v1.Hash, error) {
			return v1.NewHash("sha256:e1752280e1115ac71ca734ed769f9a1af979aaee4013cdafb62d0f9090f76880")
		},
	}, nil)

	// Setup image mocks for all tags
	for _, tag := range tags {
		dependency.TestDC.CRClient.ImageMock.Optional().When(minimock.AnyContext, tag).Then(&fake.FakeImage{
			ManifestStub: ManifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{&fakeLayer{}, &fakeLayer{
					FilesContent: map[string]string{
						"version.json": fmt.Sprintf(`{"version": "%s"}`, tag),
					}}}, nil
			},
		}, nil)
	}
}

func ManifestStub() (*v1.Manifest, error) {
	return &v1.Manifest{
		SchemaVersion: 2,
		Layers:        []v1.Descriptor{},
	}, nil
}

type fakeLayer struct {
	FilesContent map[string]string // pair: filename - file content
}

func (fl fakeLayer) Uncompressed() (io.ReadCloser, error) {
	result := bytes.NewBuffer(nil)
	if fl.FilesContent == nil {
		fl.FilesContent = make(map[string]string)
	}

	if len(fl.FilesContent) == 0 {
		return io.NopCloser(result), nil
	}

	wr := tar.NewWriter(result)

	// create files in a single layer, in the same order every time to keep the digest
	for _, filename := range slices.Sorted(maps.Keys(fl.FilesContent)) {
		content := fl.FilesContent[filename]
		hdr := &tar.Header{
			Name: filename,
			Mode: 0600,
			Size: int64(len(content)),
		}
		_ = wr.WriteHeader(hdr)
		_, _ = wr.Write([]byte(content))
	}
	_ = wr.Close()

	return io.NopCloser(result), nil
}

// layer serves the content as an uncompressed layer, so an image of fake layers
// can be copied like an image from a registry
func (fl fakeLayer) layer() v1.Layer {
	rc, _ := fl.Uncompressed()
	content, _ := io.ReadAll(rc)

	return static.NewLayer(content, crtypes.OCIUncompressedLayer)
}

func (fl fakeLayer) Digest() (v1.Hash, error) {
	return fl.layer().Digest()
}

func (fl fakeLayer) DiffID() (v1.Hash, error) {
	return fl.layer().DiffID()
}

func (fl fakeLayer) Compressed() (io.ReadCloser, error) {
	return fl.layer().Compressed()
}

func (fl fakeLayer) Size() (int64, error) {
	return fl.layer().Size()
}

func (fl fakeLayer) MediaType() (crtypes.MediaType, error) {
	return fl.layer().MediaType()
}

func TestSort(t *testing.T) {
	s1 := &v1alpha1.DeckhouseRelease{
		Spec: v1alpha1.DeckhouseReleaseSpec{Version: "v1.29.0"},
	}
	s2 := &v1alpha1.DeckhouseRelease{
		Spec: v1alpha1.DeckhouseReleaseSpec{Version: "v1.29.1"},
	}
	s3 := &v1alpha1.DeckhouseRelease{
		Spec: v1alpha1.DeckhouseReleaseSpec{Version: "v1.29.2"},
	}
	s4 := &v1alpha1.DeckhouseRelease{
		Spec: v1alpha1.DeckhouseReleaseSpec{Version: "v1.29.3"},
	}
	s5 := &v1alpha1.DeckhouseRelease{
		Spec: v1alpha1.DeckhouseReleaseSpec{Version: "v1.29.4"},
	}

	releases := []*v1alpha1.DeckhouseRelease{s3, s4, s1, s5, s2}

	sort.Sort(sort.Reverse(releaseUpdater.ByVersion[*v1alpha1.DeckhouseRelease](releases)))

	for i, rl := range releases {
		if rl.GetVersion().String() != "1.29."+strconv.FormatInt(int64(4-i), 10) {
			t.Fail()
		}
	}
}

func TestKebabCase(t *testing.T) {
	cases := map[string]string{
		"Alpha":       "alpha",
		"Beta":        "beta",
		"EarlyAccess": "early-access",
		"Stable":      "stable",
		"RockSolid":   "rock-solid",
		"LTS":         "lts",
	}

	for original, kebabed := range cases {
		result := strcase.ToKebab(original)

		assert.Equal(t, result, kebabed)
	}
}

// D8DeckhouseHasNoAccessToRegistry is built on this counter, and a cluster with a release
// channel only reaches the registry through the release fetcher.
func TestGetReleaseImageInfoCountsRegistryErrors(t *testing.T) {
	registryClient := cr.NewClientMock(t)
	registryClient.ImageMock.Return(nil, &transport.Error{StatusCode: http.StatusUnauthorized})
	metricStorage := metricstorage.NewMetricStorage(metricstorage.WithNewRegistry(), metricstorage.WithLogger(log.NewNop()))

	fetcher := NewDeckhouseReleaseFetcher(&DeckhouseReleaseFetcherConfig{
		registryClient: registryClient,
		releaseChannel: "stable",
		metricStorage:  metricStorage,
		logger:         log.NewNop(),
	})

	_, err := fetcher.GetReleaseImageInfo(context.Background(), "")
	require.Error(t, err)

	families, err := metricStorage.Gather()
	require.NoError(t, err)

	counters := make(map[string]float64)
	for _, family := range families {
		counters[family.GetName()] = family.GetMetric()[0].GetCounter().GetValue()
	}
	assert.Equal(t, 1.0, counters[metrics.DeckhouseRegistryCheckTotal])
	assert.Equal(t, 1.0, counters[metrics.DeckhouseRegistryCheckErrorsTotal])
}

func newMockedContainerWithData(t minimock.Tester, versionInChannel string, tags []string) *dependency.MockedContainer {
	var manifestStub = func() (*v1.Manifest, error) {
		return &v1.Manifest{
			Layers: []v1.Descriptor{},
		}, nil
	}
	deckhouseVersionsMock := cr.NewClientMock(t)

	dc := dependency.NewMockedContainer()

	dc.CRClientMap = map[string]cr.Client{}

	deckhouseVersionsMock = deckhouseVersionsMock.ListTagsMock.Return(tags, nil)
	deckhouseVersionsMock.DigestMock.Optional().Return("sha256:test", nil)

	dc.CRClientMap["my.registry.com/deckhouse/release-channel"] = deckhouseVersionsMock.ImageMock.Set(func(_ context.Context, imageTag string) (v1.Image, error) {
		_, err := semver.NewVersion(imageTag)
		if err != nil {
			imageTag = versionInChannel
		}

		moduleYaml := `
name: deckhouse
weight: 2
stage: "General Availability"
requirements:
  kubernetes: ">= 1.27"
`

		return &fake.FakeImage{
			ManifestStub: manifestStub,
			LayersStub: func() ([]v1.Layer, error) {
				return []v1.Layer{
					&utils.FakeLayer{},
					&utils.FakeLayer{FilesContent: map[string]string{
						"version.json": `{"version": "` + imageTag + `"}`,
						"module.yaml":  moduleYaml,
					}},
				}, nil
			},
			DigestStub: func() (v1.Hash, error) {
				return v1.Hash{Algorithm: "sha256"}, nil
			},
		}, nil
	})

	return dc
}

const repeatCount = 3

func repeatTest(fn func()) {
	for range repeatCount {
		fn()
	}
}
