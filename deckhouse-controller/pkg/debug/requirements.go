// Copyright 2024 Flant JSC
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

package debug

import (
	"github.com/spf13/cobra"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/app"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/envconfig"
)

func DefineRequirementsCommands(rootCmd *cobra.Command) {
	group := &cobra.Command{Use: "debug", Short: "Inspect the running controller."}
	rootCmd.AddCommand(group)
	group.AddCommand(requirementsCommand())
	rootCmd.AddCommand(requirementsCommand())
}

func requirementsCommand() *cobra.Command {
	socket, path := app.DebugUnixSocket(), "requirements"
	if app.ModuleV2Enabled() {
		socket = envconfig.EnvOr(envconfig.EnvPackagesDebugUnixSocket, packagesDebugSocket)
		path = "api/v1/requirements/dump"
	}
	cmd := &cobra.Command{
		Use:   "requirements",
		Short: "Dump all requirements from memory storage.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := newSocketClient(socket)
			if err != nil {
				return err
			}
			defer client.Close()
			data, err := client.Get(cmd.Context(), path)
			if err != nil {
				return err
			}
			_, err = cmd.OutOrStdout().Write(data)
			return err
		},
	}
	cmd.Flags().StringVar(&socket, "debug-unix-socket", socket, "Path to the debug Unix socket.")
	return cmd
}
