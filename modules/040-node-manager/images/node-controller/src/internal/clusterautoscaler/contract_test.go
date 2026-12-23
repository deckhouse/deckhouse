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
	"fmt"
	"go/ast"
	"go/constant"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/tools/go/packages"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/node-controller/internal/common"
)

const (
	modulePath = "github.com/deckhouse/node-controller"
	// moduleRoot is the node-controller module, relative to this package.
	moduleRoot = "../.."

	contractPackage = modulePath + "/internal/clusterautoscaler"

	// copiedUpstreamPackage holds the Cluster API types copied from upstream with their header,
	// which tools/validation/copyright.go does not accept yet: an edit of any of those files turns
	// the copyright check red. So v1beta2/common_types.go keeps the two autoscaler constants
	// upstream declares, unused, and the guard leaves the package out until the validator accepts
	// the header and the constants can go. A use of them anywhere else is still reported.
	copiedUpstreamPackage = modulePath + "/api/cluster.x-k8s.io"
)

// autoscalerPatterns are the substrings a cluster-autoscaler key cannot be spelled without. Any
// constant string value holding one of them outside this folder is a second copy of the contract.
var autoscalerPatterns = []string{
	"cluster-autoscaler.kubernetes.io",
	"cluster-api-autoscaler-node-group",
	"capacity.cluster-autoscaler.kubernetes.io",
	"ToBeDeletedByClusterAutoscaler",
	"DeletionCandidateOfClusterAutoscaler",
}

// ownsContract reports a package of this folder, whose constants are the contract. Its testdata
// is not: the guard fixture lives there.
func ownsContract(pkgPath string) bool {
	if pkgPath != contractPackage && !strings.HasPrefix(pkgPath, contractPackage+"/") {
		return false
	}
	return !strings.Contains(pkgPath+"/", "/testdata/")
}

// copiedFromUpstream reports the package of the copied Cluster API types or one below it, and
// nothing that merely shares the beginning of its path.
func copiedFromUpstream(pkgPath string) bool {
	return pkgPath == copiedUpstreamPackage || strings.HasPrefix(pkgPath, copiedUpstreamPackage+"/")
}

type literalFinding struct {
	position token.Position
	value    string
}

func (f literalFinding) String() string {
	return fmt.Sprintf("%s:%d: %q", f.position.Filename, f.position.Line, f.value)
}

// checkedPackage is one package of the module, parsed and type-checked.
type checkedPackage struct {
	path  string
	fset  *token.FileSet
	files []*ast.File
	info  *types.Info
}

// loadPackages type-checks the patterns from the module root without their tests: a test asserts
// on the literal keys on purpose, and go list leaves testdata out of ./... by itself.
//
// go/packages lists the packages and builds the export data of their dependencies; the type check
// itself is go/types with the standard library's importer. The importer go/packages carries is a
// copy that lags the toolchain (x/tools v0.49.0 cannot read what Go 1.27 writes), while the standard
// library one is always the toolchain's own.
func loadPackages(t *testing.T, patterns ...string) []checkedPackage {
	t.Helper()

	root, err := filepath.Abs(moduleRoot)
	require.NoError(t, err)
	pkgs, err := packages.Load(&packages.Config{
		Mode: packages.NeedName | packages.NeedCompiledGoFiles | packages.NeedImports |
			packages.NeedDeps | packages.NeedExportFile,
		Dir: root,
	}, patterns...)
	require.NoError(t, err)

	exports := map[string]string{}
	packages.Visit(pkgs, nil, func(pkg *packages.Package) {
		exports[pkg.PkgPath] = pkg.ExportFile
	})

	fset := token.NewFileSet()
	imports := importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) {
		file, ok := exports[path]
		if !ok || file == "" {
			return nil, fmt.Errorf("no export data for %s", path)
		}
		return os.Open(file)
	})

	checked := make([]checkedPackage, 0, len(pkgs))
	for _, pkg := range pkgs {
		require.Empty(t, pkg.Errors, "package %s does not load", pkg.PkgPath)

		files := make([]*ast.File, 0, len(pkg.CompiledGoFiles))
		for _, name := range pkg.CompiledGoFiles {
			file, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
			require.NoError(t, err)
			files = append(files, file)
		}
		info := &types.Info{
			Types: map[ast.Expr]types.TypeAndValue{},
			Uses:  map[*ast.Ident]types.Object{},
		}
		_, err := (&types.Config{Importer: imports}).Check(pkg.PkgPath, fset, files, info)
		require.NoError(t, err, "type-check %s", pkg.PkgPath)
		checked = append(checked, checkedPackage{path: pkg.PkgPath, fset: fset, files: files, info: info})
	}
	return checked
}

// findAutoscalerLiterals reports every expression outside this folder whose constant string value
// carries an autoscaler pattern: a literal, a constant concatenation, a format string, a constant
// of another package (cluster-api exports the CAPI keys too). A constant of this folder named by its
// identifier is the one way to spell a key. A comment is not an expression; a value built at run
// time is not constant and is an accepted gap — the guard catches inattention, not intent.
func findAutoscalerLiterals(pkgs []checkedPackage) []literalFinding {
	var found []literalFinding
	for _, pkg := range pkgs {
		if ownsContract(pkg.path) || copiedFromUpstream(pkg.path) {
			continue
		}
		found = append(found, packageAutoscalerLiterals(pkg)...)
	}
	sort.Slice(found, func(i, j int) bool { return found[i].String() < found[j].String() })
	return found
}

// packageAutoscalerLiterals is findAutoscalerLiterals for one package, whichever it is.
func packageAutoscalerLiterals(pkg checkedPackage) []literalFinding {
	var found []literalFinding
	for _, file := range pkg.files {
		ast.Inspect(file, func(node ast.Node) bool {
			expr, ok := node.(ast.Expr)
			if !ok {
				return true
			}
			tv, ok := pkg.info.Types[expr]
			if !ok || tv.Value == nil || tv.Value.Kind() != constant.String {
				return true
			}
			value := constant.StringVal(tv.Value)
			if !containsAutoscalerPattern(value) {
				return true
			}
			if namesContractConstant(pkg.info, expr) {
				return false
			}
			// The outermost expression only: its parts are the same finding.
			found = append(found, literalFinding{position: pkg.fset.Position(expr.Pos()), value: value})
			return false
		})
	}
	return found
}

func containsAutoscalerPattern(value string) bool {
	for _, pattern := range autoscalerPatterns {
		if strings.Contains(value, pattern) {
			return true
		}
	}
	return false
}

func namesContractConstant(info *types.Info, expr ast.Expr) bool {
	var ident *ast.Ident
	switch e := expr.(type) {
	case *ast.Ident:
		ident = e
	case *ast.SelectorExpr:
		ident = e.Sel
	default:
		return false
	}
	c, ok := info.Uses[ident].(*types.Const)
	return ok && c.Pkg() != nil && ownsContract(c.Pkg().Path())
}

// Done criterion 1: the cluster-autoscaler keys live in this folder only. A grep cannot say so —
// it finds comments and tests, and misses an upstream constant and a concatenation.
func TestNoAutoscalerLiteralsOutsidePackage(t *testing.T) {
	found := findAutoscalerLiterals(loadPackages(t, "./..."))
	assert.Empty(t, found, "cluster-autoscaler keys outside internal/clusterautoscaler; use its constants instead:\n%s", joinFindings(found))
}

// The guard against its fixture, line by line: the lines marked "guard: caught" in fixture.go are
// reported, the comment and the literal in fixture_test.go are not.
func TestNoAutoscalerLiteralsOutsidePackage_Fixture(t *testing.T) {
	const fixtureDir = "testdata/guard"

	found := findAutoscalerLiterals(loadPackages(t, "./internal/clusterautoscaler/"+fixtureDir))
	got := make([]string, 0, len(found))
	for _, f := range found {
		got = append(got, fmt.Sprintf("%s:%d", filepath.Base(f.position.Filename), f.position.Line))
	}

	content, err := os.ReadFile(filepath.Join(fixtureDir, "fixture.go"))
	require.NoError(t, err)
	var want []string
	for i, line := range strings.Split(string(content), "\n") {
		if strings.HasSuffix(line, "// guard: caught") {
			want = append(want, "fixture.go:"+strconv.Itoa(i+1))
		}
	}
	require.Len(t, want, 7, "the fixture covers an upstream constant and its copy in this module, a constant concatenation, a local alias, a format string and two plain literals")
	sort.Strings(want)

	assert.Equal(t, want, got, "findings:\n%s", joinFindings(found))
}

// The copied Cluster API types are the one package left out besides this folder, and narrowly: that
// package and the ones below it by import path, and in it the two constants of common_types.go and
// nothing else. Their uses outside it are reported (the fixture). When the copyright validator
// accepts the upstream header and the constants are deleted, the second part fails: delete the
// exclusion with them.
func TestNoAutoscalerLiteralsOutsidePackage_CopiedUpstream(t *testing.T) {
	t.Run("by import path", func(t *testing.T) {
		for pkgPath, want := range map[string]bool{
			copiedUpstreamPackage:                                    true,
			copiedUpstreamPackage + "/v1beta2":                       true,
			copiedUpstreamPackage + "-fork/v1beta2":                  false,
			modulePath + "/api/deckhouse.io/v1":                      false,
			contractPackage + "/testdata/guard/api/cluster.x-k8s.io": false,
			"sigs.k8s.io/cluster-api/api/core/v1beta2":               false,
		} {
			assert.Equal(t, want, copiedFromUpstream(pkgPath), pkgPath)
		}
	})

	t.Run("two constants of common_types.go", func(t *testing.T) {
		var got []string
		for _, pkg := range loadPackages(t, "./api/cluster.x-k8s.io/...") {
			require.True(t, copiedFromUpstream(pkg.path), "%s is not under the excluded path", pkg.path)
			for _, f := range packageAutoscalerLiterals(pkg) {
				got = append(got, filepath.Base(f.position.Filename)+": "+f.value)
			}
		}
		sort.Strings(got)

		assert.Equal(t, []string{
			"common_types.go: cluster.x-k8s.io/cluster-api-autoscaler-node-group-max-size",
			"common_types.go: cluster.x-k8s.io/cluster-api-autoscaler-node-group-min-size",
		}, got)
	})
}

func joinFindings(found []literalFinding) string {
	lines := make([]string, 0, len(found))
	for _, f := range found {
		lines = append(lines, f.String())
	}
	return strings.Join(lines, "\n")
}

// The folder holds rules, not controllers: it must stay movable into a module of its own (form B2,
// see README.md) the day a second consumer appears, and a controller import would tie it to
// node-controller's reconcilers.
func TestClusterAutoscalerDoesNotImportControllers(t *testing.T) {
	forbidden := modulePath + "/internal/controller"

	files := 0
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == "testdata" {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		files++
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, spec := range file.Imports {
			importPath, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			if importPath == forbidden || strings.HasPrefix(importPath, forbidden+"/") {
				t.Errorf("%s imports %s: internal/clusterautoscaler must not depend on internal/controller", path, importPath)
			}
		}
		return nil
	})
	require.NoError(t, err)
	require.NotZero(t, files)
}

// Invariant 2 of the contract. node-controller keeps its own name for the namespace, used far
// beyond the autoscaler; the two must stay one value.
func TestInvariant2_Namespace(t *testing.T) {
	assert.Equal(t, Namespace, common.MachineNamespace)
}

// repositoryRoot is the deckhouse repository, relative to this package.
const repositoryRoot = "../../../../../../.."

// contractGolden is testdata/contract.golden.yaml, the file the hooks' parity test reads too.
type contractGolden struct {
	Namespace                    string `json:"namespace"`
	ExpendablePodsPriorityCutoff int    `json:"expendablePodsPriorityCutoff"`
	StandbyPriorityClassValue    int    `json:"standbyPriorityClassValue"`
	NodeGroupAutoDiscovery       string `json:"nodeGroupAutoDiscovery"`
	MaxNodeStartupTime           string `json:"maxNodeStartupTime"`
	MachineDeployment            struct {
		Name                string `json:"name"`
		MinPerZone          int    `json:"minPerZone"`
		MaxPerZone          int    `json:"maxPerZone"`
		MCMNodesArg         string `json:"mcmNodesArg"`
		MCMNodesArgDeleting string `json:"mcmNodesArgDeleting"`
		CAPIPriorityPattern string `json:"capiPriorityPattern"`
		MCMPriorityPattern  string `json:"mcmPriorityPattern"`
	} `json:"machineDeployment"`
}

func readContractGolden(t *testing.T) contractGolden {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "contract.golden.yaml"))
	require.NoError(t, err)
	var golden contractGolden
	require.NoError(t, yaml.UnmarshalStrict(raw, &golden))
	return golden
}

// templateArg returns the single value a template passes for a cluster-autoscaler flag, and false
// when the template does not pass the flag.
func templateArg(t *testing.T, template, flag string) (string, bool) {
	t.Helper()
	matches := regexp.MustCompile(`(?m)^\s*- --`+regexp.QuoteMeta(flag)+`=(\S+)\s*$`).FindAllStringSubmatch(template, -1)
	if len(matches) == 0 {
		return "", false
	}
	require.Len(t, matches, 1, "--%s is passed more than once", flag)
	return matches[0][1], true
}

// The golden is what the hooks are held to; this side holds it to contract.go and to the values
// that really reach cluster-autoscaler, in the Helm templates of two modules. A test comparing
// the two constants of contract.go with each other would prove nothing.
func TestContractGolden(t *testing.T) {
	golden := readContractGolden(t)

	deployment, err := os.ReadFile(filepath.Join(repositoryRoot, "modules/040-node-manager/templates/cluster-autoscaler/deployment.yaml"))
	require.NoError(t, err)
	standby, err := os.ReadFile(filepath.Join(repositoryRoot, "modules/002-deckhouse/templates/priority-class/standby.yaml"))
	require.NoError(t, err)

	t.Run("namespace", func(t *testing.T) {
		assert.Equal(t, Namespace, golden.Namespace)
		namespace, ok := templateArg(t, string(deployment), "namespace")
		require.True(t, ok, "deployment.yaml passes no --namespace")
		assert.Equal(t, golden.Namespace, namespace)
	})

	t.Run("expendable pods priority cutoff", func(t *testing.T) {
		assert.Equal(t, ExpendablePodsPriorityCutoff, golden.ExpendablePodsPriorityCutoff)
		cutoff, ok := templateArg(t, string(deployment), "expendable-pods-priority-cutoff")
		require.True(t, ok, "deployment.yaml passes no --expendable-pods-priority-cutoff")
		assert.Equal(t, strconv.Itoa(golden.ExpendablePodsPriorityCutoff), cutoff)
	})

	t.Run("standby priority class", func(t *testing.T) {
		assert.Equal(t, StandbyPriorityClassValue, golden.StandbyPriorityClassValue)
		matches := regexp.MustCompile(`(?m)^value:\s*(-?\d+)\s*$`).FindAllStringSubmatch(string(standby), -1)
		require.Len(t, matches, 1, "standby.yaml must carry one value")
		value, err := strconv.Atoi(matches[0][1])
		require.NoError(t, err)
		assert.Equal(t, golden.StandbyPriorityClassValue, value)
		// The values the templates really carry, not the constants: below the cutoff the
		// placeholders are expendable and reserve nothing.
		cutoff, _ := templateArg(t, string(deployment), "expendable-pods-priority-cutoff")
		cutoffValue, err := strconv.Atoi(cutoff)
		require.NoError(t, err)
		assert.Greater(t, value, cutoffValue, "the standby priority class must stay above --expendable-pods-priority-cutoff")
	})

	t.Run("node group auto-discovery", func(t *testing.T) {
		assert.Equal(t, "clusterapi:namespace="+Namespace, golden.NodeGroupAutoDiscovery)
		// TODO(cluster-autoscaler MR 1): deployment.yaml passes no --node-group-auto-discovery on
		// main until MR 1 lands. Once it does, require the flag here instead of checking it only
		// when present.
		if discovery, ok := templateArg(t, string(deployment), "node-group-auto-discovery"); ok {
			assert.Equal(t, golden.NodeGroupAutoDiscovery, discovery)
		}
	})

	t.Run("max node startup time", func(t *testing.T) {
		window, err := time.ParseDuration(golden.MaxNodeStartupTime)
		require.NoError(t, err)
		require.Positive(t, window)
		if arg, ok := templateArg(t, string(deployment), "max-node-startup-time"); ok {
			flag, err := time.ParseDuration(arg)
			require.NoError(t, err)
			assert.Equal(t, flag, window)
			return
		}
		// Without the flag cluster-autoscaler runs with its default, and the golden has to say so:
		// the hooks' standby cap counts a NotReady Node younger than this as room for its holder.
		assert.Equal(t, 15*time.Minute, window,
			"deployment.yaml passes no --max-node-startup-time, so the golden carries the cluster-autoscaler default")
	})

	t.Run("machine deployment examples name the namespace", func(t *testing.T) {
		md := golden.MachineDeployment
		require.NotEmpty(t, md.Name)
		assert.Equal(t, fmt.Sprintf("--nodes=%d:%d:%s.%s", md.MinPerZone, md.MaxPerZone, Namespace, md.Name), md.MCMNodesArg)
		assert.Equal(t, fmt.Sprintf("--nodes=0:0:%s.%s", Namespace, md.Name), md.MCMNodesArgDeleting)
		assert.Equal(t, "^MachineDeployment/"+Namespace+"/"+md.Name+"$", md.CAPIPriorityPattern)
		assert.Equal(t, "^"+md.Name+"$", md.MCMPriorityPattern)
	})
}

var (
	readmeTableRow = regexp.MustCompile(`^\| (\d+|—) \| ([^|]+) \| ` + "`" + `([^` + "`" + `]+)` + "`" + ` \| ` + "`" + `([^` + "`" + `]+)` + "`" + ` \|$`)
	ginkgoSpec     = regexp.MustCompile(`^It\("(.+)"\)$`)
)

// Done criterion 7 of the contract: every invariant has a test, and every test the README names
// exists. A rename of a test without the README, or a row left with no test, fails here.
func TestReadmeInvariantTable(t *testing.T) {
	readme, err := os.ReadFile("README.md")
	require.NoError(t, err)

	const header = "| # | Invariant | Test | File |"
	lines := strings.Split(string(readme), "\n")
	start := -1
	for i, line := range lines {
		if line == header {
			start = i + 2 // the separator row follows the header
			break
		}
	}
	require.NotEqual(t, -1, start, "README.md has no invariant table")

	covered := map[string]bool{}
	for _, line := range lines[start:] {
		if !strings.HasPrefix(line, "|") {
			break
		}
		row := readmeTableRow.FindStringSubmatch(line)
		require.NotNil(t, row, "malformed or incomplete row: %s", line)
		invariant, test, file := row[1], row[3], row[4]
		covered[invariant] = true

		content, err := os.ReadFile(filepath.Join(moduleRoot, file))
		require.NoError(t, err, "row %q names a file that does not exist", line)
		if spec := ginkgoSpec.FindStringSubmatch(test); spec != nil {
			assert.Contains(t, string(content), `It("`+spec[1]+`"`, "%s has no spec %q", file, spec[1])
			continue
		}
		require.True(t, strings.HasPrefix(test, "Test"), "row %q names neither a test function nor a spec", line)
		assert.Contains(t, string(content), "func "+test+"(t *testing.T)", "%s has no %s", file, test)
	}

	for invariant := 1; invariant <= 9; invariant++ {
		assert.True(t, covered[strconv.Itoa(invariant)], "invariant %d has no test in README.md", invariant)
	}
}
