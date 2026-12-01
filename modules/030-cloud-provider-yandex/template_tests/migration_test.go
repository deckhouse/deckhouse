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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/go_lib/machinetemplate"
	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/providertest/fixture"
	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/providertest/migration"
)

// yandexMigrationSuite compares the v2 contract with the archived v1 output in testdata/v1.
func yandexMigrationSuite() migration.TemplateSuite {
	return migration.TemplateSuite{
		// The one yandex divergence is value-specific, not field-specific, so it cannot be
		// expressed here — see TestYandexDefaultDiskSizeDivergence.
		Current: yandexTemplateSuite(),
	}
}

func TestMigrationFromV1(t *testing.T) {
	migration.RunTemplate(t, yandexMigrationSuite())
}

// TestYandexDefaultDiskSizeDivergence pins the single known v1/v2 disagreement, which is about a
// value rather than a field: the v1 yandex checksum dropped diskSizeGB when it equalled the default
// 50, so writing an explicit `diskSizeGB: 50` into an InstanceClass that had none did not roll. v2
// compares values as they are, so it does.
//
// It cannot roll an existing cluster: on the first v2 reconcile node-controller adopts the live
// template and stores the spec as it is, so nothing differs until the user really edits the field.
func TestYandexDefaultDiskSizeDivergence(t *testing.T) {
	suite := yandexMigrationSuite()
	contract := suite.Contract(t)
	checksumTemplate := suite.LegacyChecksumTemplate(t)

	withoutDiskSize := fixture.DeepCopy(t, suite.Current.Data.InstanceClass)
	fixture.DeletePath(withoutDiskSize, "diskSizeGB")
	withDefaultDiskSize := fixture.DeepCopy(t, withoutDiskSize)
	withDefaultDiskSize["diskSizeGB"] = float64(50)

	v1Base := suite.LegacyChecksum(t, checksumTemplate, withoutDiskSize, "")
	v1Default := suite.LegacyChecksum(t, checksumTemplate, withDefaultDiskSize, "")
	assert.Equal(t, v1Base, v1Default, "v1 ignored an explicit default disk size")

	changes, err := machinetemplate.Changes(withoutDiskSize, withDefaultDiskSize, contract.RolloutFields)
	require.NoError(t, err)
	assert.Len(t, changes, 1, "v2 sees an added field as a change")
	assert.Equal(t, "diskSizeGB", changes[0].Path)
}

// yandexClusterMigrationSuite compares the cluster contract with the frozen Helm output in testdata/helm.
func yandexClusterMigrationSuite() migration.ClusterSuite {
	return migration.ClusterSuite{
		Current:    yandexClusterSuite(),
		ModulePath: "modules/030-cloud-provider-yandex",
	}
}

func TestClusterMigrationFromHelm(t *testing.T) {
	migration.RunCluster(t, yandexClusterMigrationSuite())
}
