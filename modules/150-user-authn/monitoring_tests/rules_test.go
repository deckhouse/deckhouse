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
	"strings"
	"testing"
)

// alertingRules are the rules of the shared dex-authenticator, the ones the test files of this
// directory cover.
const alertingRules = "../monitoring/prometheus-rules/shared-dex-authenticator.yaml"

// scrapeIntervals renders the placeholders of the rules as helm_lib_prometheus_rules_recursion does
// with the default scrape interval of 30s, the interval of the test files.
var scrapeIntervals = strings.NewReplacer(
	"__SCRAPE_INTERVAL__", "30s",
	"__SCRAPE_INTERVAL_X_2__", "60s",
	"__SCRAPE_INTERVAL_X_3__", "90s",
	"__SCRAPE_INTERVAL_X_4__", "120s",
)

func TestPromtoolRules(t *testing.T) {
	promtool, err := exec.LookPath("promtool")
	if err != nil {
		promtool, err = filepath.Abs("../../../bin/promtool")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(promtool); err != nil {
			t.Skip("promtool is not installed; run make bin/promtool")
		}
	}

	body, err := os.ReadFile(alertingRules)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	// Module rules contain groups without the top-level key added by the chart.
	if err := os.WriteFile(filepath.Join(dir, "shared-dex-authenticator.yaml"), []byte("groups:\n"+scrapeIntervals.Replace(string(body))), 0o600); err != nil {
		t.Fatal(err)
	}
	testFiles, err := filepath.Glob("*.test.yaml")
	if err != nil || len(testFiles) == 0 {
		t.Fatalf("no test files: %v", err)
	}
	for _, testFile := range testFiles {
		body, err = os.ReadFile(testFile)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, testFile), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	command := exec.Command(promtool, append([]string{"test", "rules"}, testFiles...)...)
	command.Dir = dir
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("promtool: %v\n%s", err, out)
	}
}
