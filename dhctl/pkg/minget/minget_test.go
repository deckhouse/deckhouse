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

package minget

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
)

func TestBytesFallbackLogging(t *testing.T) {
	missingDefault := filepath.Join(t.TempDir(), "missing-default-minget")
	missingExplicit := filepath.Join(t.TempDir(), "missing-explicit-minget")
	dirPath := t.TempDir()

	existingFile := filepath.Join(t.TempDir(), "minget")
	if err := os.WriteFile(existingFile, []byte("test-minget"), 0o600); err != nil {
		t.Fatalf("write test minget: %v", err)
	}

	origPath := mingetBinaryPath
	origEmbeddedFS := mingetEmbeddedFS

	t.Cleanup(func() {
		mingetBinaryPath = origPath
		mingetEmbeddedFS = origEmbeddedFS
	})

	embeddedData := "embedded-minget"
	mingetEmbeddedFS = fstest.MapFS{
		mingetEmbeddedPath: &fstest.MapFile{Data: []byte(embeddedData)},
	}

	notDirPath := filepath.Join(existingFile, "minget")

	tests := []struct {
		name        string
		defaultPath string
		envPath     string
		logLevel    slog.Level
		wantLog     string
		wantNoLog   bool
		wantData    string
	}{
		{
			name:        "missing default path is silent at info level",
			defaultPath: missingDefault,
			logLevel:    slog.LevelInfo,
			wantNoLog:   true,
			wantData:    embeddedData,
		},
		{
			name:        "missing default path logs at debug level",
			defaultPath: missingDefault,
			logLevel:    slog.LevelDebug,
			wantLog:     "level=DEBUG msg=\"" + missingDefault + " does not exist. Falling back to embedded minget\"",
			wantData:    embeddedData,
		},
		{
			name:        "missing explicit env path logs warning",
			defaultPath: missingDefault,
			envPath:     missingExplicit,
			logLevel:    slog.LevelInfo,
			wantLog:     "level=WARN msg=\"" + missingExplicit + " does not exist. Falling back to embedded minget\"",
			wantData:    embeddedData,
		},
		{
			name:        "stat error other than not-exist logs warning",
			defaultPath: notDirPath,
			logLevel:    slog.LevelInfo,
			wantLog:     "level=WARN msg=\"Failed to stat " + notDirPath + ":",
			wantData:    embeddedData,
		},
		{
			name:        "directory path logs warning",
			defaultPath: missingDefault,
			envPath:     dirPath,
			logLevel:    slog.LevelInfo,
			wantLog:     "level=WARN msg=\"" + dirPath + " is a directory. Falling back to embedded minget\"",
			wantData:    embeddedData,
		},
		{
			name:        "existing explicit file returns bytes and logs debug",
			defaultPath: missingDefault,
			envPath:     existingFile,
			logLevel:    slog.LevelDebug,
			wantLog:     "level=DEBUG msg=\"Using " + existingFile + "\"",
			wantData:    "test-minget",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mingetBinaryPath = tc.defaultPath
			t.Setenv(mingetBinaryPathEnv, tc.envPath)

			var logs bytes.Buffer

			logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: tc.logLevel}))
			ctx := dhlog.ToContext(t.Context(), logger)

			data, err := Bytes(ctx)
			if err != nil {
				t.Fatalf("Bytes() unexpected error: %v", err)
			}

			if string(data) != tc.wantData {
				t.Fatalf("Bytes() = %q, want %q", string(data), tc.wantData)
			}

			gotLog := strings.TrimSpace(logs.String())
			if tc.wantNoLog {
				if gotLog != "" {
					t.Fatalf("expected no log output, got %q", gotLog)
				}

				return
			}

			if !strings.Contains(gotLog, tc.wantLog) {
				t.Fatalf("log output %q does not contain %q", gotLog, tc.wantLog)
			}
		})
	}
}
