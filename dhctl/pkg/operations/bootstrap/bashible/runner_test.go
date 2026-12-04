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

package bashible

import (
	"context"
	"errors"
	"testing"
	"time"

	libcon "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg/ssh/testssh"
	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/retry"
	"github.com/stretchr/testify/require"
)

type recordedCommand struct {
	libcon.Command

	name    string
	args    []string
	sudo    bool
	timeout time.Duration
}

func (c *recordedCommand) Sudo(ctx context.Context) {
	c.sudo = true
	c.Command.Sudo(ctx)
}

func (c *recordedCommand) WithTimeout(timeout time.Duration) {
	c.timeout = timeout
	c.Command.WithTimeout(timeout)
}

func (c *recordedCommand) Output(ctx context.Context) ([]byte, []byte, error) {
	if !c.sudo {
		return nil, []byte("cat: permission denied"), errors.New("exit status 1")
	}

	return c.Command.Output(ctx)
}

type sudoCheckInterface struct {
	libcon.Interface

	commands []*recordedCommand
	fileErr  error
	outputs  map[string]*testssh.Command
}

func (s *sudoCheckInterface) Command(name string, args ...string) libcon.Command {
	var base *testssh.Command
	if name == "cat" && len(args) == 1 {
		base = s.outputs[args[0]]
	}

	if base == nil {
		base = testssh.NewCommand(nil).WithErr(errors.New("unexpected command"))
	}

	cmd := &recordedCommand{
		Command: base,
		name:    name,
		args:    args,
	}
	s.commands = append(s.commands, cmd)

	return cmd
}

func (s *sudoCheckInterface) File() libcon.File {
	return testssh.NewFile(nil, func(string) ([]byte, error) {
		return nil, s.fileErr
	})
}

func TestRunnerReadNodeInfo(t *testing.T) {
	catErr := errors.New("exit status 1")

	tests := []struct {
		name     string
		outputs  map[string]*testssh.Command
		want     *NodeInfo
		wantErr  error
		errParts []string
	}{
		{
			name: "reads with sudo and strips SUDO-SUCCESS marker with newline",
			outputs: map[string]*testssh.Command{
				"/var/lib/bashible/discovered-node-name": testssh.NewCommand([]byte("SUDO-SUCCESS\nmaster-0\n")),
				"/var/lib/bashible/discovered-node-ip":   testssh.NewCommand([]byte("SUDO-SUCCESS\n10.0.0.1\n")),
			},
			want: &NodeInfo{
				NodeName: "master-0",
				NodeIP:   "10.0.0.1",
			},
		},
		{
			name: "reads plain output without SUDO-SUCCESS marker",
			outputs: map[string]*testssh.Command{
				"/var/lib/bashible/discovered-node-name": testssh.NewCommand([]byte("  master-1 \n")),
				"/var/lib/bashible/discovered-node-ip":   testssh.NewCommand([]byte("10.0.0.2\n")),
			},
			want: &NodeInfo{
				NodeName: "master-1",
				NodeIP:   "10.0.0.2",
			},
		},
		{
			name: "returns wrapped error with stderr on cat failure",
			outputs: map[string]*testssh.Command{
				"/var/lib/bashible/discovered-node-name": testssh.NewCommand(nil).
					WithStdErr([]byte("cat: /var/lib/bashible/discovered-node-name: No such file or directory\n")).
					WithErr(catErr),
				"/var/lib/bashible/discovered-node-ip": testssh.NewCommand(nil).
					WithStdErr([]byte("cat: /var/lib/bashible/discovered-node-ip: No such file or directory\n")).
					WithErr(catErr),
			},
			wantErr:  catErr,
			errParts: []string{"No such file or directory"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			node := &sudoCheckInterface{
				fileErr: errors.New("scp: /var/lib/bashible/discovered-node-name: Permission denied"),
				outputs: tc.outputs,
			}
			runner := NewRunner(node, dhlog.Discard()).WithLoopParams(LoopsParams{
				ReadFileForInfo: retry.NewEmptyParams(retry.WithAttempts(1), retry.WithWait(time.Millisecond)),
			})

			got, err := runner.ReadNodeInfo(t.Context())
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)

				for _, part := range tc.errParts {
					require.ErrorContains(t, err, part)
				}

				return
			}

			require.NoError(t, err)
			require.Equal(t, tc.want, got)
			require.Len(t, node.commands, 2)

			for _, cmd := range node.commands {
				require.Equal(t, "cat", cmd.name)
				require.Len(t, cmd.args, 1)
				require.True(t, cmd.sudo)
				require.Equal(t, 10*time.Second, cmd.timeout)
			}
		})
	}
}
