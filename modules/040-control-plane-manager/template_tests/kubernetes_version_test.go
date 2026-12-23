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

package template_tests

import (
	"os"
	"testing"

	"github.com/flant/addon-operator/pkg/utils"
	"github.com/flant/addon-operator/pkg/values/validation"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/util/version"

	"github.com/deckhouse/deckhouse/go_lib/controlplane/featuregates"
	"github.com/deckhouse/deckhouse/go_lib/k8sversions"
)

func TestFeatureGatesCoverShippedKubernetesVersions(t *testing.T) {
	for _, v := range k8sversions.All() {
		if _, ok := featuregates.ByVersion[v.MajorMinor]; !ok {
			t.Errorf("missing Kubernetes %s in feature_gates_map.yml", v.MajorMinor)
		}
	}
}

func TestKubernetesVersionBoundaries(t *testing.T) {
	schema, err := os.ReadFile("../openapi/config-values.yaml")
	require.NoError(t, err)
	storage, err := validation.NewSchemaStorage(schema, nil)
	require.NoError(t, err)

	validate := func(minor string) error {
		return storage.ValidateConfigValues("controlPlaneManager", utils.Values{
			"controlPlaneManager": map[string]any{"kubernetesVersion": minor},
		})
	}

	oldest := k8sversions.Oldest().MajorMinor
	newest := k8sversions.Newest().MajorMinor
	require.NoError(t, validate(oldest))
	require.NoError(t, validate(newest))
	require.Error(t, validate(version.MustParseGeneric(oldest).OffsetMinor(-1).String()))
	require.Error(t, validate(version.MustParseGeneric(newest).OffsetMinor(1).String()))
}
