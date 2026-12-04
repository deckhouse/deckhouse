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

package checks

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app/options"
	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
	"github.com/deckhouse/deckhouse/dhctl/pkg/immutable"
	preflight "github.com/deckhouse/deckhouse/dhctl/pkg/preflight"
	"github.com/deckhouse/deckhouse/dhctl/pkg/util/cache"
)

// dhctl-server writes no default kubeconfig and its bootstrap response carries
// none, so a Commander-mode run without --kubeconfig-out would end with no way
// into the cluster. Caught before anything is created rather than after.
func TestImmutableKubeconfigOut(t *testing.T) {
	tests := []struct {
		name          string
		commanderMode bool
		kubeconfigOut string
		wantErr       bool
	}{
		{name: "the CLI writes a default path", commanderMode: false},
		{name: "the CLI with an explicit path", kubeconfigOut: "/tmp/admin.kubeconfig"},
		{name: "Commander with a path", commanderMode: true, kubeconfigOut: "/tmp/admin.kubeconfig"},
		{name: "Commander without a path", commanderMode: true, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			check := ImmutableKubeconfigOut(
				&options.BootstrapOptions{KubeconfigOut: tt.kubeconfigOut},
				tt.commanderMode,
			)

			_, err := check.Run(t.Context())
			if !tt.wantErr {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, immutable.ErrKubeconfigOutRequired)
			require.Contains(t, err.Error(), "--kubeconfig-out")
		})
	}
}

// The admin kubeconfig is collected once and is the only way into the cluster,
// so a path the tmp cleaner sweeps at exit is caught before anything is created.
func TestImmutableKubeconfigKept(t *testing.T) {
	tmpDir := t.TempDir()

	tests := []struct {
		name          string
		kubeconfigOut string
		wantMessage   string
	}{
		{name: "no path at all"},
		{name: "a path outside the tmp directory", kubeconfigOut: filepath.Join(t.TempDir(), "admin.kubeconfig")},
		{
			name:          "a path dhctl empties on its way out",
			kubeconfigOut: filepath.Join(tmpDir, "admin.yaml"),
			wantMessage:   "which dhctl empties when it exits",
		},
		{
			// The tmp cleaner spares this suffix, so the path survives.
			name:          "a path inside it that the cleaner spares",
			kubeconfigOut: filepath.Join(tmpDir, cache.AdminKubeconfigName),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			check := ImmutableKubeconfigKept(
				&options.BootstrapOptions{KubeconfigOut: tt.kubeconfigOut},
				&options.GlobalOptions{TmpDir: tmpDir},
			)

			_, err := check.Run(t.Context())
			if tt.wantMessage == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			require.Contains(t, err.Error(), tt.wantMessage)
		})
	}
}

// An immutable master is only tried on DVP and on a static cluster, so every
// other cloud has to be named and refused before anything is created.
func TestImmutableSupportedProvider(t *testing.T) {
	tests := []struct {
		name        string
		clusterType string
		provider    string
		wantMessage string
	}{
		{name: "a static cluster", clusterType: config.StaticClusterType},
		{name: "the DVP cloud", clusterType: config.CloudClusterType, provider: "dvp"},
		{name: "DVP as written in the config", clusterType: config.CloudClusterType, provider: "DVP"},
		{name: "AWS", clusterType: config.CloudClusterType, provider: "aws", wantMessage: `"aws"`},
		{name: "OpenStack", clusterType: config.CloudClusterType, provider: "openstack", wantMessage: `"openstack"`},
		{name: "Yandex Cloud", clusterType: config.CloudClusterType, provider: "yandex", wantMessage: `"yandex"`},
		{name: "vSphere", clusterType: config.CloudClusterType, provider: "vsphere", wantMessage: `"vsphere"`},
		{name: "Zvirt", clusterType: config.CloudClusterType, provider: "zvirt", wantMessage: `"zvirt"`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			check := ImmutableSupportedProvider(&config.MetaConfig{
				ClusterType:           tt.clusterType,
				ProviderName:          tt.provider,
				ProviderClusterConfig: map[string]json.RawMessage{"provider": json.RawMessage(`{}`)},
			})

			_, err := check.Run(t.Context())
			if tt.wantMessage == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			require.Contains(t, err.Error(), tt.wantMessage)
			require.Contains(t, err.Error(), "DVP")
			require.Contains(t, err.Error(), config.StaticClusterType)
		})
	}
}

func TestImmutableSupportedProviderWithoutProviderClusterConfigurationIsNotApplicable(t *testing.T) {
	check := ImmutableSupportedProvider(&config.MetaConfig{
		ClusterType:  config.CloudClusterType,
		ProviderName: "aws",
	})

	_, err := check.Run(t.Context())
	require.ErrorIs(t, err, preflight.ErrNotApplicable)
}

// A cloud bootstrap of immutable masters names no machines with --master-host: the provider
// creates them. The check used to pass there, printing "the machines named with --master-host
// answer and match the configuration written for them" about machines that did not exist —
// a claim the operator has no way to tell apart from a real one. Seen live on
// bootstrap_dh_engine_dvp.
func TestImmutableMachinesAvailability(t *testing.T) {
	t.Run("a cloud bootstrap, where no machine is named", func(t *testing.T) {
		_, err := ImmutableMachinesAvailability(nil).Run(t.Context())

		require.ErrorIs(t, err, preflight.ErrNotApplicable)
		require.Contains(t, err.Error(), "--master-host")
	})

	t.Run("machines are named and answer", func(t *testing.T) {
		called := false
		_, err := ImmutableMachinesAvailability(func(context.Context) error {
			called = true
			return nil
		}).Run(t.Context())

		require.NoError(t, err)
		require.True(t, called, "the bootstrapper's inventory read is what the check is for")
	})

	t.Run("a machine does not answer", func(t *testing.T) {
		_, err := ImmutableMachinesAvailability(func(context.Context) error {
			return errors.New("192.0.2.10: maintenance port is closed")
		}).Run(t.Context())

		require.ErrorContains(t, err, "maintenance port is closed")
		require.NotErrorIs(t, err, preflight.ErrNotApplicable)
	})
}

func TestImmutablePostBootstrapScriptWarnsInsteadOfFailing(t *testing.T) {
	t.Run("empty path passes", func(t *testing.T) {
		_, err := ImmutablePostBootstrapScript(&options.BootstrapOptions{}).Run(t.Context())
		require.NoError(t, err)
	})

	t.Run("non-empty path warns and lets bootstrap continue", func(t *testing.T) {
		_, err := ImmutablePostBootstrapScript(&options.BootstrapOptions{
			PostBootstrapScriptPath: "/tmp/post.sh",
		}).Run(t.Context())

		require.ErrorIs(t, err, preflight.ErrWarning)
		require.ErrorContains(t, err, "--post-bootstrap-script-path (/tmp/post.sh)")
	})
}
