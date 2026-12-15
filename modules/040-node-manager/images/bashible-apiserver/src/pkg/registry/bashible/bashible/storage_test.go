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

package bashible

import (
	"testing"

	"github.com/stretchr/testify/require"

	bashibleapi "bashible-apiserver/pkg/apis/bashible"
	"bashible-apiserver/pkg/util"
)

type testBashibleContext struct {
	data     map[string]any
	checksum string
}

func (c *testBashibleContext) Get(string) (map[string]any, error) {
	return c.data, nil
}

func (c *testBashibleContext) GetBootstrapContext(string) (map[string]any, error) {
	return nil, nil
}

func (c *testBashibleContext) GetConfigurationChecksum(string) (string, bool) {
	return c.checksum, c.checksum != ""
}

func (c *testBashibleContext) GetNodeGroupBundle(string) (map[string]string, string, error) {
	return nil, "", nil
}

func TestStorageRenderUsesContextChecksumAnnotation(t *testing.T) {
	tests := []struct {
		name           string
		data           map[string]any
		liveChecksum   string
		wantAnnotation string
	}{
		{
			name: "prefers configurationChecksum from fetched context snapshot",
			data: map[string]any{
				"configurationChecksum": "sum-gen-1",
			},
			liveChecksum:   "sum-gen-2",
			wantAnnotation: "sum-gen-1",
		},
		{
			name:           "falls back to GetConfigurationChecksum when absent in context",
			data:           map[string]any{},
			liveChecksum:   "sum-fallback",
			wantAnnotation: "sum-fallback",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			storage := Storage{
				templateContent:        []byte("echo {{ .configurationChecksum }}"),
				cleanupTemplateContent: []byte("echo cleanup"),
				bashibleContext: &testBashibleContext{
					data:     tt.data,
					checksum: tt.liveChecksum,
				},
			}

			obj, err := storage.Render("worker")
			require.NoError(t, err)

			rendered, ok := obj.(*bashibleapi.Bashible)
			require.True(t, ok)
			require.Equal(t, tt.wantAnnotation, rendered.Annotations[util.ConfigurationChecksumAnnotation])
		})
	}
}
