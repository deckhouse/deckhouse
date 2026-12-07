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

package suites

import (
	"context"

	libcon "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app/options"
	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
	preflight "github.com/deckhouse/deckhouse/dhctl/pkg/preflight"
	"github.com/deckhouse/deckhouse/dhctl/pkg/preflight/checks"
	"github.com/deckhouse/deckhouse/dhctl/pkg/system/providerinitializer"
)

type StaticDeps struct {
	SSHProviderInitializer *providerinitializer.SSHProviderInitializer
	MetaConfig             *config.MetaConfig
	InstallConfig          *config.DeckhouseInstaller

	// LegacyMode reflects whether the SSH client uses the legacy clissh
	// backend. Threaded into RegistryProxy for the SSH tunnel direction.
	LegacyMode            bool
	GlobalOpts            *options.GlobalOptions
	AdditionalMasterHosts []string
}

// NewStaticSuite assembles the checks; it opens nothing. The connection to the node is resolved
// by each check when it runs — see checks.NodeInterfaceFunc. Building it here used to open SSH
// during the pre-infra phase, before the preflight header had been printed, so a wrong credential
// arrived as a raw lib-connection line after a silent retry loop and static-ssh-credential, the
// check for exactly that, ran afterwards and was cosmetic.
func NewStaticSuite(deps StaticDeps) preflight.Suite {
	nodeInterface := nodeInterfaceResolver(deps.SSHProviderInitializer)
	endpoint := endpointOf(deps.SSHProviderInitializer)
	targets := staticHostTargets(deps.SSHProviderInitializer, deps.AdditionalMasterHosts)

	perHost := func(base preflight.Check, build func(int, staticHostTarget) preflight.Check) preflight.Check {
		if len(targets) <= 1 {
			return base
		}

		return forAllStaticHosts(base, targets, build)
	}

	baseNodeChecks := nodeChecks(nodeCheckDeps{
		MetaConfig:    deps.MetaConfig,
		InstallConfig: deps.InstallConfig,
		GlobalOpts:    deps.GlobalOpts,
		NodeInterface: nodeInterface,
	})

	built := make([]preflight.Check, 0, 12+len(baseNodeChecks))
	built = append(built,
		checks.StaticInstancesIPDuplication(deps.MetaConfig),
		checks.SingleSSHHost(nodeInterface, deps.AdditionalMasterHosts...),
		checks.BastionAvailability(deps.SSHProviderInitializer),
		checks.SSHConnectivity(deps.SSHProviderInitializer, deps.AdditionalMasterHosts...),
		perHost(
			checks.SSHCredential(nodeInterface, endpoint),
			func(_ int, t staticHostTarget) preflight.Check {
				return checks.SSHCredential(t.nodeInterface, t.endpoint)
			},
		),
		perHost(
			checks.SSHTunnel(nodeInterface, deps.GlobalOpts),
			func(_ int, t staticHostTarget) preflight.Check {
				return checks.SSHTunnel(t.nodeInterface, deps.GlobalOpts)
			},
		),
		checks.StaticInstancesSSHAccess(deps.MetaConfig, deps.SSHProviderInitializer),
		perHost(
			checks.NodeSystemRequirements(nodeInterface, deps.InstallConfig),
			func(_ int, t staticHostTarget) preflight.Check {
				return checks.NodeSystemRequirements(t.nodeInterface, deps.InstallConfig)
			},
		),
		perHost(
			checks.RegistryProxy(deps.MetaConfig, nodeInterface, deps.LegacyMode),
			func(_ int, t staticHostTarget) preflight.Check {
				return checks.RegistryProxy(deps.MetaConfig, t.nodeInterface, deps.LegacyMode)
			},
		),
		perHost(
			checks.RegistryFromMaster(deps.MetaConfig, nodeInterface),
			func(_ int, t staticHostTarget) preflight.Check {
				return checks.RegistryFromMaster(deps.MetaConfig, t.nodeInterface)
			},
		),
		perHost(
			checks.Ports(nodeInterface, deps.GlobalOpts),
			func(_ int, t staticHostTarget) preflight.Check {
				return checks.Ports(t.nodeInterface, deps.GlobalOpts)
			},
		),
		// Static only: a cloud master arrives on a disk dhctl asked the provider for, and it is
		// empty. A static node is a machine that has been doing something else.
		perHost(
			checks.StaticFreeDiskSpace(nodeInterface),
			func(_ int, t staticHostTarget) preflight.Check {
				return checks.StaticFreeDiskSpace(t.nodeInterface)
			},
		),
	)

	if len(targets) <= 1 {
		built = append(built, baseNodeChecks...)
		return preflight.NewSuite(built...)
	}

	perTargetNodeChecks := make([][]preflight.Check, len(targets))
	for i, target := range targets {
		perTargetNodeChecks[i] = nodeChecks(nodeCheckDeps{
			MetaConfig:    deps.MetaConfig,
			InstallConfig: deps.InstallConfig,
			GlobalOpts:    deps.GlobalOpts,
			NodeInterface: target.nodeInterface,
		})
	}

	for idx, base := range baseNodeChecks {
		if base.Name == checks.NodeHostnameCheckName {
			built = append(built, multiHostNodeHostnameCheck(base, targets))
			continue
		}

		checkIdx := idx
		built = append(built, forAllStaticHosts(base, targets, func(targetIdx int, _ staticHostTarget) preflight.Check {
			return perTargetNodeChecks[targetIdx][checkIdx]
		}))
	}

	return preflight.NewSuite(built...)
}

// nodeInterfaceResolver defers helper.GetNodeInterface to the moment a check runs.
func nodeInterfaceResolver(initializer *providerinitializer.SSHProviderInitializer) checks.NodeInterfaceFunc {
	return func(ctx context.Context) (libcon.Interface, error) {
		return checks.ResolveNodeInterface(ctx, initializer)
	}
}

// endpointOf names the machine from the configuration, for the failures that happen before there
// is a connection to read it from.
func endpointOf(initializer *providerinitializer.SSHProviderInitializer) checks.EndpointFunc {
	return checks.EndpointOfConfig(initializer.GetConfig())
}
