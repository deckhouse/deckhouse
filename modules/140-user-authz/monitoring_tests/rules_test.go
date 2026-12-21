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

package monitoring_tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestServiceAccountAlert(t *testing.T) {
	promtool, err := exec.LookPath("promtool")
	if err != nil {
		promtool, err = filepath.Abs("../../../bin/promtool")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(promtool); os.IsNotExist(err) {
			t.Skip("promtool is not installed; run make bin/promtool")
		}
	}

	dir := t.TempDir()
	for _, file := range []string{"../monitoring/prometheus-rules/service-accounts.yaml", "service-accounts.test.yaml"} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Base(file) == "service-accounts.yaml" {
			// The chart wraps the module's list of groups under this key.
			data = append([]byte("groups:\n"), data...)
		}
		if err := os.WriteFile(filepath.Join(dir, filepath.Base(file)), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(t.Context(), promtool, "test", "rules", "service-accounts.test.yaml")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("promtool: %v\n%s", err, out)
	}
}
