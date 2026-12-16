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

package bootstrap

import (
	"os"
	"os/exec"
	"testing"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg/settings"
	sshconfig "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg/ssh/config"
	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app/options"
	"github.com/deckhouse/deckhouse/dhctl/pkg/state"
	"github.com/deckhouse/deckhouse/dhctl/pkg/state/cache"
	"github.com/deckhouse/deckhouse/dhctl/pkg/system/providerinitializer"
)

func TestCloudFirstMasterOnResumedBootstrap(t *testing.T) {
	// GetSSHProvider loads hosts from the process-wide cache.
	const child = "DHCTL_TEST_FIRST_MASTER_CACHE"
	if os.Getenv(child) != "1" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestCloudFirstMasterOnResumedBootstrap$")
		cmd.Env = append(os.Environ(), child+"=1")
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", output)
		return
	}

	ctx := t.Context()
	require.NoError(t, cache.Init(ctx, t.Name(), options.CacheOptions{Dir: t.TempDir()}))
	stateCache := cache.Global()
	const firstMaster = "192.0.2.10"
	state.SaveMasterHostsToCache(ctx, stateCache, map[string]string{
		"master-0": firstMaster,
		"master-1": "192.0.2.11",
		"master-2": "192.0.2.12",
	})

	initializer := providerinitializer.NewSSHProviderInitializer(
		&settings.BaseProviders{},
		&sshconfig.ConnectionConfig{Config: &sshconfig.Config{BastionHost: "jump.example.org"}},
	)
	preflightProvider, err := initializer.GetSSHProvider(ctx)
	require.NoError(t, err)
	require.Len(t, initializer.GetConfig().Hosts, 3)

	b := &ClusterBootstrapper{Params: &Params{SSHProviderInitializer: initializer}}
	b.configureCloudFirstMasterConnection(ctx, stateCache, "", firstMaster)

	provider, err := initializer.GetSSHProvider(ctx)
	require.NoError(t, err)
	require.NotSame(t, preflightProvider, provider)
	require.Equal(t, []sshconfig.Host{{Host: firstMaster}}, initializer.GetConfig().Hosts)
	require.Equal(t, "jump.example.org", initializer.GetConfig().Config.BastionHost)
}
