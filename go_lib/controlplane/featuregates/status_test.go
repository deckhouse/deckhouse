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

package featuregates

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestKubernetesVersionNormalizeAndCompare(t *testing.T) {
	t.Parallel()

	assert.Equal(t, KubernetesVersion("1.35"), KubernetesVersion(" v1.35.4 ").Normalize())
	assert.Equal(t, KubernetesVersion("1.35"), KubernetesVersion("V1.35.0").Normalize())
	assert.Equal(t, KubernetesVersion("1.35"), KubernetesVersion("1.35").Normalize())

	assert.True(t, KubernetesVersion("1.36").IsGreaterThan("1.35"))
	assert.True(t, KubernetesVersion("v1.36.0").IsGreaterThan("1.35.9"))
	assert.False(t, KubernetesVersion("1.35").IsGreaterThan("1.35"))
	assert.False(t, KubernetesVersion("1.34").IsGreaterThan("1.35"))
	assert.False(t, KubernetesVersion("invalid").IsGreaterThan("1.35"))
	assert.False(t, KubernetesVersion("2.abc").IsGreaterThan("1.35"))
}

func TestStatusForVersion(t *testing.T) {
	originalByVersion := ByVersion
	ByVersion = map[string]ComponentFeatures{
		"1.32": {
			APIServer:             []string{"StorageVersionAPI", "DynamicResourceAllocation", "APIServerIdentity", "TestDeprecatedGate"},
			KubeControllerManager: []string{"CronJobsScheduledAnnotation"},
			KubeScheduler:         []string{"SchedulerQueueingHints"},
			Kubelet:               []string{"MemoryManager", "CPUManager"},
		},
		"1.33": {
			Deprecated:            []string{"DynamicResourceAllocation"},
			Forbidden:             []string{"BrokenGate"},
			APIServer:             []string{"APIServerIdentity", "DynamicResourceAllocation", "BrokenGate", "TestDeprecatedGate"},
			KubeControllerManager: []string{"CronJobsScheduledAnnotation"},
			KubeScheduler:         []string{"SchedulerQueueingHints"},
			Kubelet:               []string{"CPUManager", "BrokenGate"},
		},
		"1.34": {
			Deprecated: []string{"TestDeprecatedGate", "DynamicResourceAllocation"},
		},
	}
	t.Cleanup(func() { ByVersion = originalByVersion })

	t.Run("builds sorted available gates and earliest future deprecation", func(t *testing.T) {
		status := StatusForVersion("v1.32.5")
		require.NotNil(t, status)

		assert.Equal(t, Available{
			APIServer:             []string{"APIServerIdentity", "DynamicResourceAllocation", "StorageVersionAPI", "TestDeprecatedGate"},
			KubeControllerManager: []string{"CronJobsScheduledAnnotation"},
			KubeScheduler:         []string{"SchedulerQueueingHints"},
			Kubelet:               []string{"CPUManager", "MemoryManager"},
		}, status.Available)
		assert.Nil(t, status.Deprecated)
		assert.Nil(t, status.Forbidden)
		assert.Equal(t, map[string]string{
			"DynamicResourceAllocation": "1.33",
			"TestDeprecatedGate":        "1.34",
		}, status.DeprecatedInFutureVersions)
	})

	t.Run("filters deprecated and forbidden gates out of available", func(t *testing.T) {
		status := StatusForVersion("1.33")
		require.NotNil(t, status)

		assert.Equal(t, Available{
			APIServer:             []string{"APIServerIdentity", "TestDeprecatedGate"},
			KubeControllerManager: []string{"CronJobsScheduledAnnotation"},
			KubeScheduler:         []string{"SchedulerQueueingHints"},
			Kubelet:               []string{"CPUManager"},
		}, status.Available)
		assert.Equal(t, []string{"DynamicResourceAllocation"}, status.Deprecated)
		assert.Equal(t, []string{"BrokenGate"}, status.Forbidden)
		assert.Equal(t, map[string]string{
			"TestDeprecatedGate": "1.34",
		}, status.DeprecatedInFutureVersions)
	})

	t.Run("returns nil for empty, invalid, or unknown version", func(t *testing.T) {
		assert.Nil(t, StatusForVersion(""))
		assert.Nil(t, StatusForVersion("invalid"))
		assert.Nil(t, StatusForVersion("1.99"))
	})

	t.Run("IsDeprecatedInFutureVersions picks earliest strictly newer version", func(t *testing.T) {
		ok, ver := IsDeprecatedInFutureVersions("1.32", "DynamicResourceAllocation")
		assert.True(t, ok)
		assert.Equal(t, KubernetesVersion("1.33"), ver)

		ok, ver = IsDeprecatedInFutureVersions("1.34", "DynamicResourceAllocation")
		assert.False(t, ok)
		assert.Empty(t, ver)
	})
}
