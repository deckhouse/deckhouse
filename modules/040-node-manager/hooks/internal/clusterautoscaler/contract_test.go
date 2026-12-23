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

package clusterautoscaler

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
)

// The expected strings are literals, not the output of the same format strings: a test built
// from the constants would follow any change of them.
func TestMCMNodesArg(t *testing.T) {
	tests := []struct {
		name       string
		minPerZone int32
		maxPerZone int32
		mdName     string
		want       string
	}{
		{
			name:       "scalable group",
			minPerZone: 1,
			maxPerZone: 3,
			mdName:     "whatever-worker-abcd1234",
			want:       "--nodes=1:3:d8-cloud-instance-manager.whatever-worker-abcd1234",
		},
		{
			name:       "fixed size group",
			minPerZone: 2,
			maxPerZone: 2,
			mdName:     "whatever-worker-abcd1234",
			want:       "--nodes=2:2:d8-cloud-instance-manager.whatever-worker-abcd1234",
		},
		{
			name:   "MachineDeployment being deleted",
			mdName: "whatever-worker-abcd1234",
			want:   "--nodes=0:0:d8-cloud-instance-manager.whatever-worker-abcd1234",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := MCMNodesArg(tt.minPerZone, tt.maxPerZone, tt.mdName); got != tt.want {
				t.Errorf("MCMNodesArg() = %q, want %q", got, tt.want)
			}
		})
	}
}

// The priority expander matches the regexps against node group IDs: <kind>/<namespace>/<name> for
// the clusterapi provider, the bare MachineDeployment name for the mcm provider.
func TestPriorityPatterns(t *testing.T) {
	tests := []struct {
		name     string
		pattern  string
		want     string
		match    []string
		notMatch []string
	}{
		{
			name:    "CAPI",
			pattern: CAPIPriorityPattern("whatever-worker-abcd1234"),
			want:    "^MachineDeployment/d8-cloud-instance-manager/whatever-worker-abcd1234$",
			match:   []string{"MachineDeployment/d8-cloud-instance-manager/whatever-worker-abcd1234"},
			notMatch: []string{
				"whatever-worker-abcd1234",
				"MachineDeployment/d8-cloud-instance-manager/whatever-worker-abcd12345",
				"MachineDeployment/d8-cloud-instance-manager/other-whatever-worker-abcd1234",
				"MachineDeployment/other-namespace/whatever-worker-abcd1234",
			},
		},
		{
			name:    "MCM",
			pattern: MCMPriorityPattern("whatever-worker-abcd1234"),
			want:    "^whatever-worker-abcd1234$",
			match:   []string{"whatever-worker-abcd1234"},
			notMatch: []string{
				"d8-cloud-instance-manager.whatever-worker-abcd1234",
				"whatever-worker-abcd12345",
				"other-whatever-worker-abcd1234",
			},
		},
		{
			name:     "a dot in the name is not a wildcard",
			pattern:  MCMPriorityPattern("spot-m5a.8xlarge-abcd1234"),
			want:     `^spot-m5a\.8xlarge-abcd1234$`,
			match:    []string{"spot-m5a.8xlarge-abcd1234"},
			notMatch: []string{"spot-m5a-8xlarge-abcd1234"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.pattern != tt.want {
				t.Fatalf("pattern = %q, want %q", tt.pattern, tt.want)
			}
			re := regexp.MustCompile(tt.pattern)
			for _, id := range tt.match {
				if !re.MatchString(id) {
					t.Errorf("%q does not match node group %q", tt.pattern, id)
				}
			}
			for _, id := range tt.notMatch {
				if re.MatchString(id) {
					t.Errorf("%q matches node group %q", tt.pattern, id)
				}
			}
		})
	}
}

// The constants are held to the values that really reach cluster-autoscaler, in the templates.
func TestConstantsMatchTemplates(t *testing.T) {
	deployment := readFile(t, "../../../templates/cluster-autoscaler/deployment.yaml")
	standby := readFile(t, "../../../../002-deckhouse/templates/priority-class/standby.yaml")

	if got := templateArg(t, deployment, "namespace"); got != Namespace {
		t.Errorf("deployment.yaml passes --namespace=%s, Namespace is %s", got, Namespace)
	}

	if got := templateArg(t, deployment, "node-group-auto-discovery"); got != "clusterapi:namespace="+Namespace {
		t.Errorf("deployment.yaml passes --node-group-auto-discovery=%s, not in namespace %s", got, Namespace)
	}

	cutoff, err := strconv.Atoi(templateArg(t, deployment, "expendable-pods-priority-cutoff"))
	if err != nil {
		t.Fatalf("parse --expendable-pods-priority-cutoff: %v", err)
	}
	if cutoff != ExpendablePodsPriorityCutoff {
		t.Errorf("deployment.yaml passes --expendable-pods-priority-cutoff=%d, ExpendablePodsPriorityCutoff is %d", cutoff, ExpendablePodsPriorityCutoff)
	}

	matches := regexp.MustCompile(`(?m)^value:\s*(-?\d+)\s*$`).FindAllStringSubmatch(standby, -1)
	if len(matches) != 1 {
		t.Fatalf("standby.yaml must carry one value, found %d", len(matches))
	}
	value, err := strconv.Atoi(matches[0][1])
	if err != nil {
		t.Fatalf("parse the standby priority: %v", err)
	}
	if value != StandbyPriorityClassValue {
		t.Errorf("standby.yaml has value %d, StandbyPriorityClassValue is %d", value, StandbyPriorityClassValue)
	}
	if value <= cutoff {
		t.Errorf("the standby priority %d must stay above --expendable-pods-priority-cutoff=%d", value, cutoff)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()

	data, err := os.ReadFile(filepath.FromSlash(path))
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}

	return string(data)
}

// templateArg returns the value a template passes, exactly once, for a cluster-autoscaler flag.
func templateArg(t *testing.T, template, flag string) string {
	t.Helper()

	matches := regexp.MustCompile(`(?m)^\s*- --`+regexp.QuoteMeta(flag)+`=(\S+)\s*$`).FindAllStringSubmatch(template, -1)
	if len(matches) != 1 {
		t.Fatalf("the template must pass --%s once, found %d", flag, len(matches))
	}

	return matches[0][1]
}
