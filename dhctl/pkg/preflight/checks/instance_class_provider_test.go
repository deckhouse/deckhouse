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

package checks_test

import (
	"testing"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructureprovider"
	preflight "github.com/deckhouse/deckhouse/dhctl/pkg/preflight"
	"github.com/deckhouse/deckhouse/dhctl/pkg/preflight/checks"
	"github.com/deckhouse/deckhouse/dhctl/pkg/preflight/suites"
)

func runCloudInstanceClassCheck(t *testing.T, metaConfig *config.MetaConfig) error {
	t.Helper()

	for _, check := range suites.NewCloudSuite(suites.CloudDeps{MetaConfig: metaConfig}).Checks() {
		if check.Name == checks.InstanceClassProviderCheckName {
			_, err := check.Run(t.Context())
			return err
		}
	}

	t.Fatal("cloud suite has no InstanceClass provider check")

	return nil
}

func TestBootstrapAndParseFromCluster_ExplicitInstanceClassGVKAndModuleConfigConvention(t *testing.T) {
	provider := &v1alpha1.InfraProvider{
		ObjectMeta: metav1.ObjectMeta{Name: "yandex"},
		Spec: v1alpha1.InfraProviderSpec{Machines: v1alpha1.MachinesSpec{
			InstanceClass: v1alpha1.InstanceClassSpec{
				APIVersion: "infrastructure.example.io/v1beta1",
				Kind:       "ExternalMachineFlavor",
			},
		}},
	}

	t.Run("cloud preflight accepts and collects the exact nonstandard GVK", func(t *testing.T) {
		metaConfig := &config.MetaConfig{
			ProviderName:  "yandex",
			InfraProvider: provider,
			ResourcesYAML: `apiVersion: infrastructure.example.io/v1beta1
kind: ExternalMachineFlavor
metadata:
  name: worker
`,
		}
		require.NoError(t, runCloudInstanceClassCheck(t, metaConfig))

		classes, err := infrastructureprovider.NewInstanceClassValidator(metaConfig).InstanceClasses()
		require.NoError(t, err)
		require.Len(t, classes, 1)
		require.Equal(t, "ExternalMachineFlavor", classes[0].GetKind())
	})

	t.Run("a legacy kind is not accepted for an explicit external GVK", func(t *testing.T) {
		metaConfig := &config.MetaConfig{
			ProviderName:  "yandex",
			InfraProvider: provider,
			ResourcesYAML: `apiVersion: deckhouse.io/v1
kind: YandexInstanceClass
metadata:
  name: worker
`,
		}
		err := runCloudInstanceClassCheck(t, metaConfig)
		require.Error(t, err)

		var failure *preflight.Failure
		require.ErrorAs(t, err, &failure)
	})

	t.Run("the apiGroup is part of the match", func(t *testing.T) {
		metaConfig := &config.MetaConfig{
			ProviderName: "yandex",
			InfraProvider: &v1alpha1.InfraProvider{Spec: v1alpha1.InfraProviderSpec{Machines: v1alpha1.MachinesSpec{
				InstanceClass: v1alpha1.InstanceClassSpec{
					APIVersion: "infrastructure.example.io/v1beta1",
					Kind:       "YandexInstanceClass",
				},
			}}},
			ResourcesYAML: `apiVersion: deckhouse.io/v1
kind: YandexInstanceClass
metadata:
  name: worker
`,
		}
		err := runCloudInstanceClassCheck(t, metaConfig)
		require.Error(t, err)

		var failure *preflight.Failure
		require.ErrorAs(t, err, &failure)
	})

	t.Run("the same custom Kind under another apiVersion is rejected", func(t *testing.T) {
		metaConfig := &config.MetaConfig{
			ProviderName:  "yandex",
			InfraProvider: provider,
			ResourcesYAML: `apiVersion: other.example/v1
kind: ExternalMachineFlavor
metadata:
  name: worker
`,
		}
		err := runCloudInstanceClassCheck(t, metaConfig)
		require.Error(t, err)

		var failure *preflight.Failure
		require.ErrorAs(t, err, &failure)
	})
}
