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

package template

import (
	"crypto/sha256"
	"testing"

	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"
)

func TestInputChecksum(t *testing.T) {
	const base = `
clusterDomain: cluster.local
bootstrapTokens:
  worker: dh-test-secret-0123456789abcdef
nodeGroups:
- name: worker
`

	checksum := func(t *testing.T, doc string) string {
		t.Helper()

		var input inputData
		if err := yaml.Unmarshal([]byte(doc), &input); err != nil {
			t.Fatalf("unmarshal input: %v", err)
		}

		sum, err := inputChecksum(input)
		if err != nil {
			t.Fatalf("inputChecksum: %v", err)
		}

		return sum
	}

	baseSum := checksum(t, base)
	if len(baseSum) != 2*sha256.Size {
		t.Fatalf("checksum %q has %d characters, want %d", baseSum, len(baseSum), 2*sha256.Size)
	}

	tests := []struct {
		name     string
		doc      string
		wantSame bool
	}{
		{
			name:     "rotated bootstrap token",
			doc:      "clusterDomain: cluster.local\nbootstrapTokens:\n  worker: dh-test-secret-012345678\nnodeGroups:\n- name: worker\n",
			wantSame: true,
		},
		{
			name:     "no bootstrap tokens",
			doc:      "clusterDomain: cluster.local\nnodeGroups:\n- name: worker\n",
			wantSame: true,
		},
		{
			name:     "changed cluster domain",
			doc:      "clusterDomain: example.local\nbootstrapTokens:\n  worker: dh-test-secret-0123456789abcdef\nnodeGroups:\n- name: worker\n",
			wantSame: false,
		},
		{
			name:     "added node group",
			doc:      base + "- name: master\n",
			wantSame: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sum := checksum(t, tt.doc)
			if same := sum == baseSum; same != tt.wantSame {
				t.Fatalf("checksum %s vs base %s: same = %v, want %v", sum, baseSum, same, tt.wantSame)
			}
		})
	}
}

type noopUpdateHandler struct {
	calls int
}

func (h *noopUpdateHandler) OnUpdate() {
	h.calls++
}

type noopSecretUpdater struct {
	calls int
}

func (u *noopSecretUpdater) OnChecksumUpdate(map[string][]byte) {
	u.calls++
}

func TestUpdatePreservesPreviousBundleOnChecksumError(t *testing.T) {
	stepsStorage := &StepsStorage{
		systemScripts: map[string]map[string][]byte{
			"all:": {
				"001_common.sh.tpl": []byte("echo {{ .nodeGroup.name }}"),
			},
		},
		nodeGroupConfigurations:  make(map[string][]*nodeConfigurationScript),
		cloudProviderStepSecrets: make(map[string]cloudProviderStepsSecret),
	}

	cb := NewContextBuilder(t.Context(), stepsStorage)
	cb.SetInputData(inputData{
		NodeGroups: []nodeGroup{
			{"name": "worker", "kubernetesVersion": "1.32"},
		},
	})
	cb.SetVersionMapData(map[string]any{"k8s": map[string]any{}, "bashible": map[string]any{}})
	cb.SetImagesData(map[string]map[string]string{})
	cb.SetRegistryData(map[string]any{})

	updateHandler := &noopUpdateHandler{}
	secretHandler := &noopSecretUpdater{}
	bc := &BashibleContext{
		ctx:                    t.Context(),
		contextBuilder:         cb,
		stepsStorage:           stepsStorage,
		updateHandler:          updateHandler,
		secretHandler:          secretHandler,
		registrySynced:         true,
		contextSynced:          true,
		configurationChecksums: make(map[string]string),
	}

	bc.update("initial")
	require.Equal(t, 1, updateHandler.calls)
	require.Equal(t, 1, secretHandler.calls)

	initialBundle, initialChecksum, err := bc.GetNodeGroupBundle("worker")
	require.NoError(t, err)
	require.NotEmpty(t, initialChecksum)
	require.Equal(t, map[string]string{"001_common.sh": "echo worker"}, initialBundle)

	// Trigger a checksum error on the next update via non-string cloudProvider.type.
	cb.SetInputData(inputData{
		CloudProvider: map[string]any{"type": 42},
		NodeGroups: []nodeGroup{
			{"name": "worker", "kubernetesVersion": "1.32"},
		},
	})

	bc.update("broken")
	require.Equal(t, 1, updateHandler.calls)
	require.Equal(t, 1, secretHandler.calls)

	afterBundle, afterChecksum, err := bc.GetNodeGroupBundle("worker")
	require.NoError(t, err)
	require.Equal(t, initialChecksum, afterChecksum)
	require.Equal(t, initialBundle, afterBundle)
}
