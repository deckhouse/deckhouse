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

package requirements

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/go_lib/dependency/requirements"
	"github.com/deckhouse/deckhouse/go_lib/set"
	"github.com/deckhouse/deckhouse/modules/021-cni-cilium/hooks"
)

func TestKubernetesVersionRequirement(t *testing.T) {
	t.Run("complies with the requirements", func(t *testing.T) {
		requirements.SaveValue("cniConfigurationSettled", "")
		ok, err := requirements.CheckRequirement("cniConfigurationSettled", "")
		assert.True(t, ok)
		require.NoError(t, err)
	})

	t.Run("fail: Misconfigured", func(t *testing.T) {
		requirements.SaveValue("cniConfigurationSettled", "false")
		ok, err := requirements.CheckRequirement("cniConfigurationSettled", "")
		assert.False(t, ok)
		require.Error(t, err)
	})
}

func TestLinuxKernelVersionRequirement(t *testing.T) {
	t.Cleanup(func() { requirements.RemoveValue(hooks.KernelVersionsRequirementKey) })

	saveMinimum := func(version string) {
		requirements.SaveValue(hooks.KernelVersionsRequirementKey, hooks.KernelVersionsState{Minimum: version, Complete: true})
	}

	t.Run("incomplete kernel snapshot", func(t *testing.T) {
		for _, tc := range []struct {
			minimum   string
			target    string
			wantError string
		}{
			{"5.7.0", "5.8.0", "is lower than required"},
			{"5.7.0", "5.10.0", "is lower than required"},
			{"5.9.0", "5.10.0", "is lower than required"},
			{"5.15.0", "5.8.0", ""},
			{"5.15.0", "5.10.0", "cannot verify"},
			{"", "5.8.0", ""},
			{"", "5.10.0", "cannot verify"},
		} {
			t.Run(tc.minimum+"-to-"+tc.target, func(t *testing.T) {
				requirements.SaveValue(hooks.KernelVersionsRequirementKey, hooks.KernelVersionsState{Minimum: tc.minimum})
				ok, err := requirements.CheckRequirement("nodesMinimalLinuxKernelVersion", tc.target, set.New("cni-cilium"))
				if tc.wantError == "" {
					require.NoError(t, err)
					require.True(t, ok)
				} else {
					require.ErrorContains(t, err, tc.wantError)
					require.False(t, ok)
				}
			})
		}
	})

	t.Run("missing kernel snapshot", func(t *testing.T) {
		requirements.RemoveValue(hooks.KernelVersionsRequirementKey)
		for _, target := range []string{"5.10.0", "5.15.0"} {
			ok, err := requirements.CheckRequirement("nodesMinimalLinuxKernelVersion", target, set.New("cni-cilium"))
			require.Error(t, err)
			assert.False(t, ok)
			assert.Contains(t, err.Error(), "kernel")
		}
		for _, target := range []string{"", "5.8.0"} {
			ok, err := requirements.CheckRequirement("nodesMinimalLinuxKernelVersion", target, set.New("cni-cilium"))
			require.NoError(t, err)
			assert.True(t, ok)
		}
		ok, err := requirements.CheckRequirement("nodesMinimalLinuxKernelVersion", "5.10.0", set.New("cni-flannel"))
		require.NoError(t, err)
		assert.True(t, ok)
	})

	t.Run("rejects malformed requirements and invalid snapshot types", func(t *testing.T) {
		requirements.RemoveValue(hooks.KernelVersionsRequirementKey)
		ok, err := requirements.CheckRequirement("nodesMinimalLinuxKernelVersion", "invalid", set.New("cni-cilium"))
		require.False(t, ok)
		require.ErrorContains(t, err, "unable to parse required")

		requirements.SaveValue(hooks.KernelVersionsRequirementKey, "5.15.0")
		ok, err = requirements.CheckRequirement("nodesMinimalLinuxKernelVersion", "5.10.0", set.New("cni-cilium"))
		require.False(t, ok)
		require.ErrorContains(t, err, "invalid type")
	})

	t.Run("kernel versions reported by nodes", func(t *testing.T) {
		for _, version := range []string{"5.10.0-90-generic", "6.1.0+", "6.1.0+deb13+1-cloud-amd64", "6.1.0~rc1", "6.1.0.42"} {
			saveMinimum(version)
			ok, err := requirements.CheckRequirement("nodesMinimalLinuxKernelVersion", "5.10.0", set.New("cni-cilium"))
			require.NoError(t, err, version)
			assert.True(t, ok, version)
		}
		for _, version := range []string{"5.9.0", "5.9.0+", "", "unknown"} {
			saveMinimum(version)
			ok, err := requirements.CheckRequirement("nodesMinimalLinuxKernelVersion", "5.10.0", set.New("cni-cilium"))
			require.Error(t, err, version)
			assert.False(t, ok, version)
		}
	})

	t.Run("Cilium 1.20 upgrade waits for the last incompatible node even with clean policies", func(t *testing.T) {
		t.Cleanup(func() { requirements.RemoveValue(hooks.DeprecatedPoliciesRequirementKey) })
		requirements.SaveValue(hooks.DeprecatedPoliciesRequirementKey, hooks.DeprecatedPoliciesState{})
		enabled := set.New("cni-cilium")
		saveMinimum("5.9.0")
		ok, err := requirements.CheckRequirement("ciliumReadyForUpgradeTo", "1.20", enabled)
		require.NoError(t, err)
		require.True(t, ok)

		ok, err = requirements.CheckRequirement("nodesMinimalLinuxKernelVersion", "5.10.0", enabled)
		require.False(t, ok)
		require.ErrorContains(t, err, "5.9.0")
		require.ErrorContains(t, err, "5.10.0")

		saveMinimum("5.10.0-90-generic")
		ok, err = requirements.CheckRequirement("nodesMinimalLinuxKernelVersion", "5.10.0", enabled)
		require.NoError(t, err)
		require.True(t, ok)
	})

	t.Run("SUCCESS: The version is above the required ", func(t *testing.T) {
		saveMinimum("5.10.0-90-generic")

		ok, err := requirements.CheckRequirement("nodesMinimalLinuxKernelVersion", "5.8.0")
		assert.True(t, ok)
		require.NoError(t, err)
	})

	t.Run("SUCCESS: The version is equal the required ", func(t *testing.T) {
		saveMinimum("5.8.0-90-generic")

		ok, err := requirements.CheckRequirement("nodesMinimalLinuxKernelVersion", "5.8.0")
		assert.True(t, ok)
		require.NoError(t, err)
	})

	t.Run("FAIL: The version is below the required ", func(t *testing.T) {
		saveMinimum("5.2.0-90-generic")

		ok, err := requirements.CheckRequirement("nodesMinimalLinuxKernelVersion", "5.8.0")
		assert.False(t, ok)
		require.Error(t, err)
	})
}

func TestCiliumReadyForUpgradeToRequirement(t *testing.T) {
	cleanup := func(t *testing.T) {
		t.Helper()
		t.Cleanup(func() {
			requirements.RemoveValue(hooks.DeprecatedPoliciesRequirementKey)
		})
	}

	t.Run("SUCCESS: Confirmed zero requires and zero removed L7 policies", func(t *testing.T) {
		cleanup(t)
		requirements.SaveValue(hooks.DeprecatedPoliciesRequirementKey, hooks.DeprecatedPoliciesState{
			RequiresCount: 0,
			RemovedL7:     []string{},
		})

		ok, err := requirements.CheckRequirement("ciliumReadyForUpgradeTo", "1.20", set.New("cni-cilium"))
		assert.True(t, ok)
		require.NoError(t, err)
	})

	t.Run("SUCCESS: cni-cilium module is disabled and no discovery results exist", func(t *testing.T) {
		cleanup(t)
		requirements.RemoveValue(hooks.DeprecatedPoliciesRequirementKey)

		ok, err := requirements.CheckRequirement("ciliumReadyForUpgradeTo", "1.20", set.New("cni-flannel"))
		assert.True(t, ok)
		require.NoError(t, err)
	})

	t.Run("SUCCESS: Check is not requested by the release", func(t *testing.T) {
		cleanup(t)
		requirements.SaveValue(hooks.DeprecatedPoliciesRequirementKey, hooks.DeprecatedPoliciesState{
			RequiresCount: 2,
			RemovedL7:     []string{"CiliumNetworkPolicy/ns/kafka"},
		})

		ok, err := requirements.CheckRequirement("ciliumReadyForUpgradeTo", "", set.New("cni-cilium"))
		assert.True(t, ok)
		require.NoError(t, err)
	})

	t.Run("SUCCESS: Target version 1.18 still supports both requires and Kafka/proxylib", func(t *testing.T) {
		cleanup(t)
		requirements.SaveValue(hooks.DeprecatedPoliciesRequirementKey, hooks.DeprecatedPoliciesState{
			RequiresCount: 2,
			RemovedL7:     []string{"CiliumNetworkPolicy/ns/kafka"},
		})

		ok, err := requirements.CheckRequirement("ciliumReadyForUpgradeTo", "1.18", set.New("cni-cilium"))
		assert.True(t, ok)
		require.NoError(t, err)
	})

	t.Run("SUCCESS: Target version 1.19 preserves pass-through when discovery snapshot is absent", func(t *testing.T) {
		cleanup(t)
		requirements.RemoveValue(hooks.DeprecatedPoliciesRequirementKey)

		ok, err := requirements.CheckRequirement("ciliumReadyForUpgradeTo", "1.19", set.New("cni-cilium"))
		assert.True(t, ok)
		require.NoError(t, err)
	})

	t.Run("SUCCESS: Target version 1.19 ignores removed L7 policies when requires count is zero", func(t *testing.T) {
		cleanup(t)
		requirements.SaveValue(hooks.DeprecatedPoliciesRequirementKey, hooks.DeprecatedPoliciesState{
			RequiresCount: 0,
			RemovedL7:     []string{"CiliumNetworkPolicy/ns/kafka"},
		})

		ok, err := requirements.CheckRequirement("ciliumReadyForUpgradeTo", "1.19", set.New("cni-cilium"))
		assert.True(t, ok)
		require.NoError(t, err)
	})

	t.Run("FAIL: Policies with requires exist for 1.19 and 1.20", func(t *testing.T) {
		cleanup(t)
		requirements.SaveValue(hooks.DeprecatedPoliciesRequirementKey, hooks.DeprecatedPoliciesState{
			RequiresCount: 2,
			RemovedL7:     []string{},
		})

		for _, ver := range []string{"1.19", "1.20"} {
			ok, err := requirements.CheckRequirement("ciliumReadyForUpgradeTo", ver, set.New("cni-cilium"))
			assert.False(t, ok)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "fromRequires or toRequires")
		}
	})

	t.Run("FAIL: Policies with removed L7 rules exist for 1.20 and later", func(t *testing.T) {
		cleanup(t)
		requirements.SaveValue(hooks.DeprecatedPoliciesRequirementKey, hooks.DeprecatedPoliciesState{
			RequiresCount: 0,
			RemovedL7: []string{
				"CiliumClusterwideNetworkPolicy/cluster-kafka",
				"CiliumNetworkPolicy/shop/broker-kafka",
			},
		})

		for _, ver := range []string{"1.20", "1.20.1", "1.21"} {
			ok, err := requirements.CheckRequirement("ciliumReadyForUpgradeTo", ver, set.New("cni-cilium"))
			assert.False(t, ok)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "CiliumClusterwideNetworkPolicy/cluster-kafka")
			assert.Contains(t, err.Error(), "CiliumNetworkPolicy/shop/broker-kafka")
		}
	})

	t.Run("FAIL: Both requires and removed L7 policies exist for 1.20", func(t *testing.T) {
		cleanup(t)
		requirements.SaveValue(hooks.DeprecatedPoliciesRequirementKey, hooks.DeprecatedPoliciesState{
			RequiresCount: 1,
			RemovedL7: []string{
				"CiliumNetworkPolicy/shop/broker-kafka",
			},
		})

		ok, err := requirements.CheckRequirement("ciliumReadyForUpgradeTo", "1.20", set.New("cni-cilium"))
		assert.False(t, ok)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "fromRequires or toRequires")
		assert.Contains(t, err.Error(), "CiliumNetworkPolicy/shop/broker-kafka")
	})

	t.Run("FAIL: Truncates long removed L7 policy list", func(t *testing.T) {
		cleanup(t)
		many := make([]string, 0, 12)
		for i := range 12 {
			many = append(many, fmt.Sprintf("CiliumNetworkPolicy/ns/p-%02d", i))
		}
		requirements.SaveValue(hooks.DeprecatedPoliciesRequirementKey, hooks.DeprecatedPoliciesState{
			RequiresCount: 0,
			RemovedL7:     many,
		})

		ok, err := requirements.CheckRequirement("ciliumReadyForUpgradeTo", "1.20", set.New("cni-cilium"))
		assert.False(t, ok)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "CiliumNetworkPolicy/ns/p-00")
		assert.Contains(t, err.Error(), "CiliumNetworkPolicy/ns/p-09")
		assert.NotContains(t, err.Error(), "CiliumNetworkPolicy/ns/p-10")
		assert.Contains(t, err.Error(), "and 2 more")
	})

	t.Run("FAIL: Discovery has not published results yet on cluster with cni-cilium enabled for 1.20", func(t *testing.T) {
		cleanup(t)
		requirements.RemoveValue(hooks.DeprecatedPoliciesRequirementKey)

		ok, err := requirements.CheckRequirement("ciliumReadyForUpgradeTo", "1.20", set.New("cni-cilium"))
		assert.False(t, ok)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "has not checked")
	})

	t.Run("FAIL: Invalid stored value type", func(t *testing.T) {
		cleanup(t)
		requirements.SaveValue(hooks.DeprecatedPoliciesRequirementKey, "unexpected")

		ok, err := requirements.CheckRequirement("ciliumReadyForUpgradeTo", "1.20", set.New("cni-cilium"))
		assert.False(t, ok)
		require.Error(t, err)
	})

	t.Run("FAIL: Invalid target version", func(t *testing.T) {
		cleanup(t)
		requirements.SaveValue(hooks.DeprecatedPoliciesRequirementKey, hooks.DeprecatedPoliciesState{
			RequiresCount: 0,
			RemovedL7:     []string{},
		})

		ok, err := requirements.CheckRequirement("ciliumReadyForUpgradeTo", "true", set.New("cni-cilium"))
		assert.False(t, ok)
		require.Error(t, err)
	})
}
