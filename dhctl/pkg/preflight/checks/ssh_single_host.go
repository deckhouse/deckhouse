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
	"fmt"
	"strings"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg/ssh"

	preflight "github.com/deckhouse/deckhouse/dhctl/pkg/preflight"
)

type SingleSSHHostCheck struct {
	// NodeInterface resolves the connection at the moment the check runs — see NodeInterfaceFunc.
	NodeInterface   NodeInterfaceFunc
	AdditionalHosts []string
}

const SingleSSHHostCheckName preflight.CheckName = "static-single-ssh-host"

func (SingleSSHHostCheck) Description() string {
	return "the SSH hosts configured for bootstrap are unique"
}

func (SingleSSHHostCheck) Phase() preflight.Phase {
	return preflight.PhasePostInfra
}

func (SingleSSHHostCheck) RetryPolicy() preflight.RetryPolicy {
	return preflight.NoRetry
}

func (c SingleSSHHostCheck) Run(ctx context.Context) (string, error) {
	nodeInterface, err := c.NodeInterface(ctx)
	if err != nil {
		return "", err
	}

	wrapper, ok := nodeInterface.(*ssh.NodeInterfaceWrapper)
	if !ok {
		return "", preflight.NotApplicable("dhctl was given no SSH host")
	}

	sessionHosts := wrapper.Client().Session().AvailableHosts()
	addresses := make([]string, 0, len(sessionHosts)+len(c.AdditionalHosts))

	for _, host := range sessionHosts {
		if trimmed := strings.TrimSpace(host.Host); trimmed != "" {
			addresses = append(addresses, trimmed)
		}
	}

	for _, host := range c.AdditionalHosts {
		if trimmed := strings.TrimSpace(host); trimmed != "" {
			addresses = append(addresses, trimmed)
		}
	}

	if len(addresses) == 0 {
		return "", preflight.NotApplicable("dhctl was given no SSH host")
	}

	seen := make(map[string]struct{}, len(addresses))

	var duplicates []string

	for _, addr := range addresses {
		if _, dup := seen[addr]; dup {
			duplicates = append(duplicates, addr)
			continue
		}

		seen[addr] = struct{}{}
	}

	if len(duplicates) > 0 {
		return "", preflight.Permanent(&preflight.Failure{
			Checked:  "the --ssh-host arguments (or the SSHHost resources of --connection-config)",
			Observed: fmt.Sprintf("duplicate SSH host addresses were given: %s", strings.Join(duplicates, ", ")),
			Expected: "a distinct SSH host address for every static master node",
			Fix:      "remove duplicate --ssh-host arguments (or duplicate SSHHost entries in --connection-config)",
		})
	}

	if len(addresses) == 1 {
		return fmt.Sprintf("one SSH host was given: %s", addresses[0]), nil
	}

	return fmt.Sprintf("%d unique SSH hosts were given: %s", len(addresses), strings.Join(addresses, ", ")), nil
}

func SingleSSHHost(nodeInterface NodeInterfaceFunc, additionalHosts ...string) preflight.Check {
	check := SingleSSHHostCheck{
		NodeInterface:   nodeInterface,
		AdditionalHosts: additionalHosts,
	}
	return preflight.Check{
		Name:        SingleSSHHostCheckName,
		Description: check.Description(),
		Phase:       check.Phase(),
		Retry:       check.RetryPolicy(),
		Run:         check.Run,
	}
}
