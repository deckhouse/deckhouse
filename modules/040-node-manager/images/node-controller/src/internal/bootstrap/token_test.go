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

package bootstrap

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRenewBootstrapTokenOnlyChangesToken(t *testing.T) {
	const token = "dh-test-secret-0123456789abcdef"

	tests := []struct {
		name    string
		payload string
	}{
		{
			name:    "cloud config token file",
			payload: "write_files:\n- path: '/var/lib/bashible/ca.crt'\n  content: unchanged\n- path: /var/lib/bashible/bootstrap-token\n  content: expired\n  permissions: '0600'\n",
		},
		{
			name:    "static bootstrap heredoc",
			payload: "cat > /var/lib/bashible/bootstrap-token <<\"EOF\"\nexpired\nEOF\nchmod 0600 /var/lib/bashible/bootstrap-token\n",
		},
		{
			name:    "node config inside cloud config",
			payload: "#cloud-config\nwrite_files:\n- path: /config/nodeconfig.yaml\n  content: |\n    apiVersion: internal.deckhouse.io/v1alpha1\n    spec:\n      kubelet:\n        bootstrapToken: expired\n",
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			updated, changed := RenewBootstrapToken([]byte(testCase.payload), token)
			require.True(t, changed)
			require.Contains(t, string(updated), token)
			require.NotContains(t, string(updated), "expired")
			require.Len(t, updated, len(testCase.payload)-len("expired")+len(token))
			again, changed := RenewBootstrapToken(updated, token)
			require.False(t, changed)
			require.Equal(t, updated, again)
		})
	}
}
