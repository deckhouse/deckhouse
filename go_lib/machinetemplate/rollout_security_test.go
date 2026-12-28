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

package machinetemplate

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProviderRolloutFieldsRejectSecretLikeKeys(t *testing.T) {
	for _, field := range []string{"password", "auth.token", "clientSecret", "privateKey", "certificate", "cloudCredential"} {
		t.Run(field, func(t *testing.T) {
			_, err := ParseContract([]byte(`version: v2
rolloutFields: [image]
providerRolloutFields: [` + field + `]
template: |
  apiVersion: infrastructure.cluster.x-k8s.io/v1alpha1
  kind: TestMachineTemplate
  spec: {}
`))
			require.ErrorContains(t, err, "secret-like")
		})
	}
}

func TestFormatProviderChangesEmitsOnlyParameterPaths(t *testing.T) {
	changes := []Change{{Path: "image", Old: "old-sensitive-value", New: "new-sensitive-value"}}
	formatted := FormatProviderChanges(changes)
	require.Equal(t, "parameters.image", formatted)
	require.NotContains(t, formatted, "old-sensitive-value")
	require.NotContains(t, formatted, "new-sensitive-value")
}
