// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package capacity

import (
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/resource"
)

func TestInfraProviderCapacityParity(t *testing.T) {
	catalog := NewInstanceTypesCatalog([]InstanceType{{
		Name: "catalog-small", CPU: resource.MustParse("4"), Memory: resource.MustParse("8Gi"), RootDisk: resource.MustParse("40Gi"),
	}})
	tests := []struct {
		name    string
		kind    string
		spec    map[string]any
		catalog *InstanceTypesCatalog
		want    *InstanceType
		wantErr string
	}{
		{
			name: "AWS prefers the provider catalog over a conflicting generic capacity",
			kind: "AWSInstanceClass",
			spec: map[string]any{
				"instanceType": "catalog-small",
				"capacity":     map[string]any{"cpu": "16", "memory": "64Gi"},
			},
			catalog: catalog,
			want:    &InstanceType{Name: "catalog-small", CPU: resource.MustParse("4"), Memory: resource.MustParse("8Gi"), RootDisk: resource.MustParse("40Gi")},
		},
		{
			name:    "AWS falls back to generic capacity when there is no instance type",
			kind:    "AWSInstanceClass",
			spec:    map[string]any{"capacity": map[string]any{"cpu": "3", "memory": "6Gi"}},
			catalog: NewInstanceTypesCatalog(nil),
			want:    &InstanceType{CPU: resource.MustParse("3"), Memory: resource.MustParse("6Gi"), RootDisk: resource.MustParse("0")},
		},
		{
			name: "Azure falls back when the catalog does not know the instance type",
			kind: "AzureInstanceClass",
			spec: map[string]any{
				"machineSize": "unknown",
				"capacity":    map[string]any{"cpu": "2", "memory": "4Gi"},
			},
			catalog: catalog,
			want:    &InstanceType{CPU: resource.MustParse("2"), Memory: resource.MustParse("4Gi"), RootDisk: resource.MustParse("0")},
		},
		{
			name: "BareMetal generic capacity works without a catalog or instance type",
			kind: "BareMetalInstanceClass",
			spec: map[string]any{"capacity": map[string]any{"cpu": "8", "memory": "16Gi"}},
			want: &InstanceType{CPU: resource.MustParse("8"), Memory: resource.MustParse("16Gi"), RootDisk: resource.MustParse("0")},
		},
		{
			name:    "BareMetal empty generic capacity does not invent resources",
			kind:    "BareMetalInstanceClass",
			spec:    map[string]any{"capacity": map[string]any{}},
			wantErr: "Unknown cloud provider",
		},
		{
			name: "zVirt maps the real numCPUs field",
			kind: "ZvirtInstanceClass",
			spec: map[string]any{"numCPUs": 6, "memory": 12288, "rootDiskSizeGb": 50},
			want: &InstanceType{CPU: resource.MustParse("6"), Memory: resource.MustParse("12288Mi"), RootDisk: resource.MustParse("0"), BootDisk: diskGiB(50, 0)},
		},
		{
			name: "Dynamix maps the real numCPUs field",
			kind: "DynamixInstanceClass",
			spec: map[string]any{"numCPUs": 5, "memory": 10240, "rootDiskSizeGb": 45},
			want: &InstanceType{CPU: resource.MustParse("5"), Memory: resource.MustParse("10240Mi"), RootDisk: resource.MustParse("0"), BootDisk: diskGiB(45, 0)},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := CalculateNodeTemplateCapacity(tc.kind, tc.spec, tc.catalog)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}

			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}
