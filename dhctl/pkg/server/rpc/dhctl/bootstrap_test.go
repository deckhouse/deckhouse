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

package dhctl

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app/options"
	preflight "github.com/deckhouse/deckhouse/dhctl/pkg/preflight"
	"github.com/deckhouse/deckhouse/dhctl/pkg/preflight/checks"
)

func TestPreparePostBootstrapScript(t *testing.T) {
	t.Run("empty script leaves path empty and writes no file", func(t *testing.T) {
		tmpDir := t.TempDir()
		t.Setenv("TMPDIR", tmpDir)

		for _, script := range []string{"", "   \n\t  "} {
			path, cleanup, err := preparePostBootstrapScript(script)
			require.NoError(t, err)
			require.Empty(t, path)
			require.Nil(t, cleanup)

			entries, err := os.ReadDir(tmpDir)
			require.NoError(t, err)
			require.Empty(t, entries)

			check := checks.ImmutablePostBootstrapScript(&options.BootstrapOptions{
				PostBootstrapScriptPath: path,
			})
			_, err = check.Run(t.Context())
			require.NoError(t, err)
		}
	})

	t.Run("non-empty script writes executable temp file and cleanup removes it", func(t *testing.T) {
		tmpDir := t.TempDir()
		t.Setenv("TMPDIR", tmpDir)

		const content = "#!/bin/sh\necho ok\n"

		path, cleanup, err := preparePostBootstrapScript(content)
		require.NoError(t, err)
		require.NotEmpty(t, path)
		require.NotNil(t, cleanup)

		got, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, content, string(got))

		info, err := os.Stat(path)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o555), info.Mode().Perm())

		check := checks.ImmutablePostBootstrapScript(&options.BootstrapOptions{
			PostBootstrapScriptPath: path,
		})
		_, err = check.Run(t.Context())
		require.ErrorIs(t, err, preflight.ErrWarning)
		require.ErrorContains(t, err, "an immutable master does not support --post-bootstrap-script-path")

		require.NoError(t, cleanup())

		_, err = os.Stat(path)
		require.ErrorIs(t, err, os.ErrNotExist)
	})
}
