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

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app"
	"github.com/deckhouse/deckhouse/dhctl/pkg/app/options"
)

// TestRootWritesFileAndTTY pins that the debug-log pointer reaches the terminal as well as the
// file. It is tagged for the compact view the same way initLogger tags it: untagged Info is
// ordinary detail and a terminal shows the curated view, so without the tag the one message a user
// needs when something goes wrong would be the one they never see.
func TestRootWritesFileAndTTY(t *testing.T) {
	var file, tty bytes.Buffer
	root := logger.NewRoot(logger.Options{FileWriter: &file, TTYWriter: &tty, IsTTY: true})
	root.LogAttrs(context.Background(), slog.LevelInfo, "Debug log file: /tmp/x.log", logger.ShowInCompacted())

	if !strings.Contains(file.String(), "Debug log file") {
		t.Fatalf("file missing notice: %q", file.String())
	}
	if !strings.Contains(tty.String(), "Debug log file") {
		t.Fatalf("tty missing notice: %q", tty.String())
	}
}

// Environment errors arrive before the real logger: they must read as text on stderr, not as
// debug-file JSON.
func TestFallbackLoggerWritesText(t *testing.T) {
	stderr, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	require.NoError(t, err)

	orig := os.Stderr
	os.Stderr = stderr

	t.Cleanup(func() { os.Stderr = orig })

	l := newActionIniter(options.New()).Logger()
	l.Debug("bootstrap")
	l.Error(`--resources-timeout: time: invalid duration "x"`)

	out, err := os.ReadFile(stderr.Name())
	require.NoError(t, err)
	require.Contains(t, string(out), `--resources-timeout: time: invalid duration "x"`)
	require.NotContains(t, string(out), `"level"`)
	require.NotContains(t, string(out), "bootstrap")
}

func TestInitLoggerOutputFormats(t *testing.T) {
	cases := []struct {
		name               string
		cmdName            string
		loggerType         string
		noDebugLogFile     bool
		wantStdoutJSON     bool
		wantDebugLogExists bool
	}{
		{
			name:           "json without debug log file",
			cmdName:        autoConvergeCmd,
			loggerType:     "json",
			noDebugLogFile: true,
			wantStdoutJSON: true,
		},
		{
			name:           "pretty without debug log file",
			cmdName:        autoConvergeCmd,
			loggerType:     "pretty",
			noDebugLogFile: true,
			wantStdoutJSON: false,
		},
		{
			name:               "json with debug log file",
			cmdName:            "converge",
			loggerType:         "json",
			noDebugLogFile:     false,
			wantStdoutJSON:     true,
			wantDebugLogExists: true,
		},
		{
			name:               "pretty with debug log file",
			cmdName:            "converge",
			loggerType:         "pretty",
			noDebugLogFile:     false,
			wantStdoutJSON:     false,
			wantDebugLogExists: true,
		},
		{
			name:           "grpc server defaults to json",
			cmdName:        grpcServerCmd,
			loggerType:     "pretty",
			noDebugLogFile: false,
			wantStdoutJSON: true,
		},
		{
			name:           "oneshot server defaults to json",
			cmdName:        oneShotDhctlServerCmd,
			loggerType:     "pretty",
			noDebugLogFile: true,
			wantStdoutJSON: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stdoutPath := filepath.Join(t.TempDir(), "stdout")
			stdoutFile, err := os.Create(stdoutPath)
			require.NoError(t, err)

			origStdout := os.Stdout
			origDefault := slog.Default()
			os.Stdout = stdoutFile

			t.Cleanup(func() {
				os.Stdout = origStdout

				slog.SetDefault(origDefault)

				_ = stdoutFile.Close()
			})

			opts := options.New()
			opts.Global.LoggerType = tc.loggerType
			opts.Global.DoNotWriteDebugLogFile = tc.noDebugLogFile

			root := &cobra.Command{Use: app.AppName}
			cmd := &cobra.Command{Use: tc.cmdName}
			root.AddCommand(cmd)
			cmd.SetContext(t.Context())

			initer := newActionIniter(opts)
			tmpDir := t.TempDir()

			finalize, err := initer.initLogger(cmd, tmpDir)
			require.NoError(t, err)

			ctx := cmd.Context()
			l := logger.FromContext(ctx)
			l.DebugContext(ctx, "debug detail")

			err = logger.RunProcess(ctx, l, "Connect to Kubernetes API", func(ctx context.Context) error {
				logger.FromContext(ctx).InfoContext(ctx, "connected")
				return nil
			})
			require.NoError(t, err)

			finalize()
			require.NoError(t, stdoutFile.Close())

			stdoutBytes, err := os.ReadFile(stdoutPath)
			require.NoError(t, err)

			stdout := string(stdoutBytes)
			require.NotEmpty(t, stdout)

			if tc.wantStdoutJSON {
				assertAllLinesJSON(t, stdout)
				require.Contains(t, stdout, `"msg":"connected"`)
				require.NotContains(t, stdout, "┌")
				require.NotContains(t, stdout, "└")
			} else {
				require.Contains(t, stdout, "┌ Connect to Kubernetes API")
				require.Contains(t, stdout, "connected")
				require.NotContains(t, stdout, `"level":"INFO"`)
				require.NotContains(t, stdout, `"level":"DEBUG"`)
			}

			if tc.wantDebugLogExists {
				require.NotEmpty(t, initer.logFile)

				fileBytes, err := os.ReadFile(initer.logFile)
				require.NoError(t, err)

				fileContent := string(fileBytes)
				assertAllLinesJSON(t, fileContent)
				require.Contains(t, fileContent, `"msg":"debug detail"`)
				require.Contains(t, fileContent, `"msg":"connected"`)
			} else {
				require.Empty(t, initer.logFile)
			}
		})
	}
}

func assertAllLinesJSON(t *testing.T, output string) {
	t.Helper()

	lines := strings.Split(strings.TrimSpace(output), "\n")
	require.NotEmpty(t, lines)

	for _, line := range lines {
		var record map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &record), "line is not valid JSON: %q", line)
	}
}
