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
	"go/ast"
	"go/constant"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"testing"
	"time"

	"sigs.k8s.io/yaml"
)

// nodeControllerContract is node-controller's half of the contract. node-controller is a separate Go
// module, so the test reads its files instead of importing it.
const nodeControllerContract = "../../../images/node-controller/src/internal/clusterautoscaler"

// contractGolden is testdata/contract.golden.yaml of node-controller: node-controller's
// contract_test.go holds it to its contract.go and the templates, this test holds the hooks to it.
type contractGolden struct {
	Namespace                    string `json:"namespace"`
	ExpendablePodsPriorityCutoff int    `json:"expendablePodsPriorityCutoff"`
	StandbyPriorityClassValue    int    `json:"standbyPriorityClassValue"`
	NodeGroupAutoDiscovery       string `json:"nodeGroupAutoDiscovery"`
	MaxNodeStartupTime           string `json:"maxNodeStartupTime"`
	MachineDeployment            struct {
		Name                string `json:"name"`
		MinPerZone          int32  `json:"minPerZone"`
		MaxPerZone          int32  `json:"maxPerZone"`
		MCMNodesArg         string `json:"mcmNodesArg"`
		MCMNodesArgDeleting string `json:"mcmNodesArgDeleting"`
		CAPIPriorityPattern string `json:"capiPriorityPattern"`
		MCMPriorityPattern  string `json:"mcmPriorityPattern"`
	} `json:"machineDeployment"`
}

func TestContractParity(t *testing.T) {
	skipWithoutNodeControllerContract(t)

	golden := readContractGolden(t)
	nodeController := nodeControllerConstants(t)

	t.Run("namespace", func(t *testing.T) {
		if golden.Namespace != Namespace {
			t.Errorf("the golden has namespace %q, Namespace is %q", golden.Namespace, Namespace)
		}
		if got := constant.StringVal(nodeController.lookup(t, "Namespace", constant.String)); got != Namespace {
			t.Errorf("node-controller has Namespace %q, the hooks %q", got, Namespace)
		}
		if want := "clusterapi:namespace=" + Namespace; golden.NodeGroupAutoDiscovery != want {
			t.Errorf("the golden discovers node groups with %q, not in Namespace (%q)", golden.NodeGroupAutoDiscovery, want)
		}
	})

	t.Run("expendable pods priority cutoff", func(t *testing.T) {
		if golden.ExpendablePodsPriorityCutoff != ExpendablePodsPriorityCutoff {
			t.Errorf("the golden has cutoff %d, ExpendablePodsPriorityCutoff is %d", golden.ExpendablePodsPriorityCutoff, ExpendablePodsPriorityCutoff)
		}
		if got := nodeController.intVal(t, "ExpendablePodsPriorityCutoff"); got != ExpendablePodsPriorityCutoff {
			t.Errorf("node-controller has ExpendablePodsPriorityCutoff %d, the hooks %d", got, ExpendablePodsPriorityCutoff)
		}
	})

	t.Run("standby priority class", func(t *testing.T) {
		if golden.StandbyPriorityClassValue != StandbyPriorityClassValue {
			t.Errorf("the golden has standby priority %d, StandbyPriorityClassValue is %d", golden.StandbyPriorityClassValue, StandbyPriorityClassValue)
		}
		if got := nodeController.intVal(t, "StandbyPriorityClassValue"); got != StandbyPriorityClassValue {
			t.Errorf("node-controller has StandbyPriorityClassValue %d, the hooks %d", got, StandbyPriorityClassValue)
		}
	})

	// node-controller keeps no constant for the window: it is the hooks' number, held to the golden
	// here and to templates/cluster-autoscaler/deployment.yaml by node-controller's TestContractGolden.
	t.Run("max node startup time", func(t *testing.T) {
		window, err := time.ParseDuration(golden.MaxNodeStartupTime)
		if err != nil {
			t.Fatalf("the golden has maxNodeStartupTime %q: %v", golden.MaxNodeStartupTime, err)
		}
		if window != MaxNodeStartupTime {
			t.Errorf("the golden has maxNodeStartupTime %s, MaxNodeStartupTime is %s", window, MaxNodeStartupTime)
		}
	})

	t.Run("machine deployment", func(t *testing.T) {
		md := golden.MachineDeployment
		if md.Name == "" {
			t.Fatal("the golden names no MachineDeployment")
		}

		for _, tt := range []struct {
			name string
			got  string
			want string
		}{
			{"MCMNodesArg", MCMNodesArg(md.MinPerZone, md.MaxPerZone, md.Name), md.MCMNodesArg},
			{"MCMNodesArg of a MachineDeployment being deleted", MCMNodesArg(0, 0, md.Name), md.MCMNodesArgDeleting},
			{"CAPIPriorityPattern", CAPIPriorityPattern(md.Name), md.CAPIPriorityPattern},
			{"MCMPriorityPattern", MCMPriorityPattern(md.Name), md.MCMPriorityPattern},
		} {
			if tt.got != tt.want {
				t.Errorf("%s = %q, the golden has %q", tt.name, tt.got, tt.want)
			}
		}
	})
}

// skipWithoutNodeControllerContract skips the test in a tree that carries the hooks' half of the
// contract only: the hooks MR is reviewed apart from the node-controller MR that brings
// internal/clusterautoscaler. Once both are in one tree, the test runs and nothing skips it.
func skipWithoutNodeControllerContract(t *testing.T) {
	t.Helper()

	for _, name := range []string{
		filepath.Join(nodeControllerContract, "contract.go"),
		filepath.Join(nodeControllerContract, "testdata", "contract.golden.yaml"),
	} {
		if _, err := os.Stat(name); err != nil {
			t.Skipf("node-controller contract files are not in this tree (%s): the parity test runs once cluster-autoscaler/mr-node-controller is merged", name)
		}
	}
}

func readContractGolden(t *testing.T) contractGolden {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join(nodeControllerContract, "testdata", "contract.golden.yaml"))
	if err != nil {
		t.Fatalf("read the contract golden of node-controller: %v", err)
	}

	// Strict: a field added to the golden is a change of the contract the hooks must look at.
	var golden contractGolden
	if err := yaml.UnmarshalStrict(raw, &golden); err != nil {
		t.Fatalf("parse the contract golden of node-controller: %v", err)
	}

	return golden
}

// constants are the package-level constants of a Go file, evaluated by go/types.
type constants map[string]constant.Value

// nodeControllerConstants type-checks contract.go of node-controller on its own: it imports nothing
// from its module, and a constant it computed from another file would fail the check here.
func nodeControllerConstants(t *testing.T) constants {
	t.Helper()

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filepath.Join(nodeControllerContract, "contract.go"), nil, 0)
	if err != nil {
		t.Fatalf("parse contract.go of node-controller: %v", err)
	}

	pkg, err := (&types.Config{Importer: importer.Default()}).Check(file.Name.Name, fset, []*ast.File{file}, nil)
	if err != nil {
		t.Fatalf("type-check contract.go of node-controller: %v", err)
	}

	consts := constants{}
	for _, name := range pkg.Scope().Names() {
		if c, ok := pkg.Scope().Lookup(name).(*types.Const); ok {
			consts[name] = c.Val()
		}
	}

	return consts
}

func (c constants) lookup(t *testing.T, name string, kind constant.Kind) constant.Value {
	t.Helper()

	value, ok := c[name]
	if !ok {
		t.Fatalf("contract.go of node-controller has no constant %s", name)
	}
	if value.Kind() != kind {
		t.Fatalf("%s of node-controller is a %s constant, not %s", name, value.Kind(), kind)
	}

	return value
}

func (c constants) intVal(t *testing.T, name string) int {
	t.Helper()

	value, exact := constant.Int64Val(c.lookup(t, name, constant.Int))
	if !exact {
		t.Fatalf("%s of node-controller does not fit in int64", name)
	}

	return int(value)
}
