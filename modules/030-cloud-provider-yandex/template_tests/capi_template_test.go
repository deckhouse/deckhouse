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

	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/providertest/capitemplate"
	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/providertest/fixture"
)

// yandexTemplateSuite is the capitemplate suite of the module.
func yandexTemplateSuite() capitemplate.Suite {
	return capitemplate.Suite{
		Module: fixture.Module{Provider: "yandex"},
		Data:   yandexData(),
		NotInMachineTemplate: map[string]string{
			"etcdDiskSizeGB": "master and etcd nodes only: the worker MachineTemplate never reads it, " +
				"the validation webhook does",
		},
	}
}

func TestCAPITemplate(t *testing.T) {
	capitemplate.Run(t, yandexTemplateSuite())
}

// TestYandexPreemptibleGatedEmission pins the gated emission of preemptible: the v1 reference
// template never rendered it into the YandexMachineTemplate (it only fed the rollout checksum), so
// v2 renders spec.template.spec.preemptible only when truthy and omits the key otherwise — an
// unconditional emit would add a key v1 never had and break the render parity for the yandex
// fixture, whose instanceClass carries "preemptible": false.
func TestYandexPreemptibleGatedEmission(t *testing.T) {
	suite := yandexTemplateSuite()
	contract := suite.Contract(t)

	withPreemptible := fixture.DeepCopy(t, suite.Data.InstanceClass)
	withPreemptible["preemptible"] = true

	obj, err := suite.Render(t, contract, withPreemptible, suite.Data.ProviderConfig)
	require.NoError(t, err)
	spec := obj["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)
	assert.Equal(t, true, spec["preemptible"], "preemptible: true must render into the YandexMachineTemplate")

	withoutPreemptible := fixture.DeepCopy(t, suite.Data.InstanceClass)
	delete(withoutPreemptible, "preemptible")

	obj, err = suite.Render(t, contract, withoutPreemptible, suite.Data.ProviderConfig)
	require.NoError(t, err)
	spec = obj["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)
	assert.NotContains(t, spec, "preemptible", "an absent preemptible must not appear in the rendered object")
}
