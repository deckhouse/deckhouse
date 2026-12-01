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

	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/cluster"
	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/providertest/capicluster"
	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/providertest/fixture"
)

// yandexClusterSuite renders capi/cluster.yaml against the frozen Helm output in
// testdata/helm/yandex.
func yandexClusterSuite() capicluster.Suite {
	return capicluster.Suite{
		Module: fixture.Module{Provider: "yandex"},
		Ref: cluster.Ref{
			Kind:       "YandexCluster",
			APIVersion: "infrastructure.cluster.x-k8s.io/v1alpha1",
		},
		ProviderConfig: map[string]any{
			"folderID": "folder-id",
			"zoneToSubnetIdMap": map[string]any{
				"ru-central1-a": "subnet-a",
				"ru-central1-b": "subnet-b",
			},
		},
	}
}

func TestClusterTemplate(t *testing.T) {
	capicluster.Run(t, yandexClusterSuite())
}
