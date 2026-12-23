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

package k8sversions

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEmbeddedVersions(t *testing.T) {
	versions := All()
	require.NotEmpty(t, versions)
	require.Contains(t, versions, Default())
	require.True(t, Default().Default, "Automatic must select the version marked default")
	require.Equal(t, versions[0], Oldest())
	require.Equal(t, versions[len(versions)-1], Newest())

	byStatus := map[Status][]Version{
		StatusAvailable: Available(),
		StatusEndOfLife: EndOfLife(),
		StatusPreview:   Preview(),
	}
	for _, v := range versions {
		require.Contains(t, byStatus[v.Status], v)
	}

	versions[0] = Version{}
	require.NotEmpty(t, Oldest().MajorMinor)
}

func TestShippedKubernetesVersionsAreConsecutive(t *testing.T) {
	versions := All()
	for i := 1; i < len(versions); i++ {
		previous := versions[i-1].MajorMinor
		var major, minor int
		_, err := fmt.Sscanf(previous, "%d.%d", &major, &minor)
		require.NoError(t, err)
		require.Equal(t, fmt.Sprintf("%d.%d", major, minor+1), versions[i].MajorMinor,
			"missing Kubernetes upgrade step after %s", previous)
	}
}

func TestKubernetesVersions(t *testing.T) {
	for _, tc := range []struct {
		name string
		data string
		want kubernetesVersions
	}{
		{
			name: "numeric ordering includes EOL and preview",
			data: `k8s:
  "1.11": {status: preview, patch: 0}
  "1.10": {status: available, patch: 12, default: true}
  "1.9": {status: end-of-life, patch: 7}`,
			want: kubernetesVersions{
				versions: []Version{
					{MajorMinor: "1.9", Full: "1.9.7", Status: StatusEndOfLife},
					{MajorMinor: "1.10", Full: "1.10.12", Status: StatusAvailable, Default: true},
					{MajorMinor: "1.11", Full: "1.11.0", Status: StatusPreview},
				},
				defaultVersion: Version{MajorMinor: "1.10", Full: "1.10.12", Status: StatusAvailable, Default: true},
			},
		},
		{
			name: "only version is both oldest and default",
			data: `k8s:
  "1.11": {status: available, patch: 0, default: true}`,
			want: kubernetesVersions{
				versions:       []Version{{MajorMinor: "1.11", Full: "1.11.0", Status: StatusAvailable, Default: true}},
				defaultVersion: Version{MajorMinor: "1.11", Full: "1.11.0", Status: StatusAvailable, Default: true},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseKubernetesVersions([]byte(tc.data))
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestMultipleEndOfLifeVersionsWithoutPreview(t *testing.T) {
	got, err := parseKubernetesVersions([]byte(`k8s:
  "1.11": {status: available, patch: 0, default: true}
  "1.10": {status: end-of-life, patch: 1}
  "1.9": {status: end-of-life, patch: 2}`))
	require.NoError(t, err)
	require.Equal(t, got.versions[:2], got.byStatus(StatusEndOfLife))
	require.Equal(t, []Version{got.defaultVersion}, got.byStatus(StatusAvailable))
	require.Empty(t, got.byStatus(StatusPreview))
}

func TestInvalidKubernetesVersions(t *testing.T) {
	for name, data := range map[string]string{
		"missing default":   `k8s: {"1.10": {patch: 1}}`,
		"multiple defaults": `k8s: {"1.10": {patch: 1, default: true}, "1.11": {patch: 0, default: true}}`,
		"invalid minor":     `k8s: {"1.10.2": {patch: 2, default: true}}`,
		"missing patch":     `k8s: {"1.10": {default: true}}`,
		"negative patch":    `k8s: {"1.10": {patch: -1, default: true}}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseKubernetesVersions([]byte(data))
			require.Error(t, err)
		})
	}
}
