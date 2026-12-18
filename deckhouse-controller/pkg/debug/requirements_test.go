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
	"bytes"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/app"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func TestRequirementsUsesDebugSocket(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "d8-debug")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	for _, tc := range []struct{ name, mode, path string }{
		{"classic", "false", "/requirements"},
		{"packages", "true", "/api/v1/requirements/dump"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(app.EnvEnableModuleV2, tc.mode)
			path := filepath.Join(dir, tc.name)
			listener, err := net.Listen("unix", path)
			require.NoError(t, err)
			server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != tc.path {
					http.NotFound(w, r)
					return
				}
				_, _ = w.Write([]byte("requirements"))
			})}
			go server.Serve(listener)
			t.Cleanup(func() { server.Close() })
			for _, args := range [][]string{{"debug", "requirements"}, {"requirements"}} {
				root := &cobra.Command{}
				DefineRequirementsCommands(root)
				var out bytes.Buffer
				root.SetOut(&out)
				root.SetArgs(append(args, "--debug-unix-socket", path))
				require.NoError(t, root.Execute())
				require.Equal(t, "requirements", out.String())
			}
		})
	}
}
