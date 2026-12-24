/*
Copyright 2026 Flant JSC

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

	http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package bashible_tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBashibleBootID(t *testing.T) {
	chdirToRepositoryRoot(t)

	ctx := bashibleContext("Normal", map[string]any{"rppGet": "sha256:test"})
	ctx["configurationChecksum"] = "current"

	script := renderFile(t, "candi/bashible/bashible.sh.tpl", ctx)
	requireBashSyntax(t, script)

	for _, tc := range []struct {
		name, savedID, currentID, checksum, annotation, uptime string
		skip                                                   bool
	}{
		{"same boot within a second", "boot-a", "boot-a", "current", "null", "123.40", true},
		{"reboot with higher uptime", "boot-a", "boot-b", "current", "null", "10.00", false},
		{"upgrade from uptime", "missing", "boot-a", "current", "null", "10.00", false},
		{"unreadable boot ID", "boot-a", "missing", "current", "null", "10.00", false},
		{"empty boot IDs", "", "", "current", "null", "10.00", false},
		{"changed configuration", "boot-a", "boot-a", "old", "null", "missing", false},
		{"reboot requested", "boot-a", "boot-a", "current", "true", "10.00", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := prepareBashibleNode(t, map[string]string{
				"configuration_checksum": tc.checksum,
				"uptime":                 tc.uptime,
				"proc-uptime":            "123.41 0.00",
				"boot_id":                tc.savedID,
				"proc-boot-id":           tc.currentID,
				"bundle_steps/001.sh":    "touch ran-step",
			})

			out, err := runLocalBashible(t, script, dir, tc.annotation)
			require.NoError(t, err, "%s", out)

			if tc.skip {
				require.NoFileExists(t, filepath.Join(dir, "ran-step"), "%s", out)
				require.Contains(t, out, "Configuration is in sync")
			} else {
				require.FileExists(t, filepath.Join(dir, "ran-step"), "%s", out)
				require.NoFileExists(t, filepath.Join(dir, "uptime"))
			}

			require.Contains(t, out, "StepsCompleted")
			require.Equal(t, "current\n", readFile(t, filepath.Join(dir, "configuration_checksum")))

			if tc.currentID != "missing" {
				require.Equal(t, tc.currentID+"\n", readFile(t, filepath.Join(dir, "boot_id")))
			}
		})
	}

	t.Run("failed step does not record a new boot", func(t *testing.T) {
		dir := prepareBashibleNode(t, map[string]string{
			"configuration_checksum": "current",
			"uptime":                 "10.00",
			"boot_id":                "boot-a",
			"proc-boot-id":           "boot-b",
			"bundle_steps/001.sh":    "exit 1",
		})

		out, err := runLocalBashible(t, script, dir, "null")
		require.ErrorAs(t, err, new(*exec.ExitError))
		require.Contains(t, out, "Failed to execute step 001.sh")
		require.NoFileExists(t, filepath.Join(dir, "configuration_checksum"))
		require.Equal(t, "10.00\n", readFile(t, filepath.Join(dir, "uptime")))
		require.Equal(t, "boot-a\n", readFile(t, filepath.Join(dir, "boot_id")))
	})
}

func prepareBashibleNode(t *testing.T, files map[string]string) string {
	t.Helper()

	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "bundle_steps"), 0700))

	require.NoError(t, os.WriteFile(filepath.Join(dir, "kubelet.conf"), nil, 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "bashbooster.sh"), nil, 0600))

	for name, value := range files {
		if value == "missing" {
			continue
		}

		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(value+"\n"), 0600))
	}

	return dir
}

func runLocalBashible(t *testing.T, script, dir, annotation string) (string, error) {
	t.Helper()

	const stubs = `
bb-discover-node-name() { :; }
bb-d8-node-name() { echo worker; }
bb-curl-kube() { printf '{"metadata":{"labels":{"node.deckhouse.io/group":"worker"},"annotations":{"update.node.deckhouse.io/reboot":%s}}}' "$REBOOT"; }
bb-label-node-bashible-first-run-finished() { :; }
bb-node-has-bashible-uninitialized-taint() { return 1; }
annotate_node() { :; }
bb-bashible-ready-converge-in-progress() { :; }
bb-bashible-ready-steps-completed() { echo StepsCompleted; }
bb-event-info-create() { :; }
bb-event-error-create() { :; }
bb-bashible-ready-steps-failed() { :; }
bb-telemetry-start-span() { :; }
bb-telemetry-end-span() { :; }
`

	body, args, ok := strings.Cut(script, "\nwhile true ; do")
	require.True(t, ok)

	isolated := strings.NewReplacer(
		"/var/lib/bashible", dir,
		"/var/log/d8/bashible", dir+"/logs",
		"/opt/deckhouse", dir,
		"/etc/kubernetes/kubelet.conf", dir+"/kubelet.conf",
		"/proc/sys/kernel/random/boot_id", dir+"/proc-boot-id",
		"/proc/uptime", dir+"/proc-uptime",
	).Replace(body)

	cmd := exec.CommandContext(t.Context(), "bash", "-s", "--", "--local", "--no-lock", "--max-retries", "0")
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "REBOOT=" + annotation}
	cmd.Stdin = strings.NewReader(isolated + stubs + "\nwhile true ; do" + args)

	out, err := cmd.CombinedOutput()

	return string(out), err
}
