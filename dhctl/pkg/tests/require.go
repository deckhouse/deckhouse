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

package tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app/options"
)

const (
	// EnvCandiDir overrides the candi schemas directory used by tests that
	// would otherwise look at /deckhouse/candi (CI-prepared).
	EnvCandiDir = "DHCTL_TEST_CANDI_DIR"

	// EnvModulesDir overrides /deckhouse/modules for tests that read a
	// provider's candi tree straight from its module.
	EnvModulesDir = "DHCTL_TEST_MODULES_DIR"

	// EnvDhctlTestsDir overrides /dhctl-tests for cloud provider tests.
	EnvDhctlTestsDir = "DHCTL_TEST_DHCTL_TESTS_DIR"

	// EnvSkipDocker forces tests that require docker to skip even when docker is in path.
	EnvSkipDocker = "DHCTL_SKIP_DOCKER_TEST"

	// EnvSkipProvider forces infrastructureprovider tests to skip even when
	// the /dhctl-tests + /deckhouse trees are present.
	EnvSkipProvider = "DHCTL_SKIP_PROVIDER_TEST"

	defaultDeckhouseRoot = "/deckhouse"

	// defaultCandiDir is the path where werf builds the cloud-providers
	// schemas in the CI test image.
	defaultCandiDir = "/deckhouse/candi"

	// defaultModulesDir is where werf puts the module trees (including each
	// provider's own candi) in the CI test image.
	defaultModulesDir = "/deckhouse/modules"

	// defaultDhctlTestsDir is the path CI populates with opentofu/terraform
	// binaries and provider plugins.
	defaultDhctlTestsDir = "/dhctl-tests"
)

var editionModulesSubdirs = []string{
	"modules",
	filepath.Join("ee", "modules"),
	filepath.Join("ee", "se-plus", "modules"),
}

// RequireDir skips the test when path is not a directory. Use it for fixtures
// that CI prepares (e.g. werf-built schema trees) but that may be missing on
// a developer machine — the skip message tells the developer what's missing.
func RequireDir(t *testing.T, path, reason string) {
	t.Helper()
	if isDir(path) {
		return
	}
	t.Skipf("%s missing (%s); skip", path, reason)
}

func RequireRepoRoot(t *testing.T) string {
	t.Helper()

	if root, ok := defaultPathResolver().repoRoot(); ok {
		return root
	}

	t.Skip("deckhouse repository root (candi/openapi and modules) not found; skip")

	return ""
}

// RequireCandiDir skips the test when neither /deckhouse/candi, a local
// checkout candi tree, nor a path pointed to by DHCTL_TEST_CANDI_DIR exists.
// Returns the resolved path so the test can use it directly.
func RequireCandiDir(t *testing.T) string {
	t.Helper()
	if dir := os.Getenv(EnvCandiDir); dir != "" {
		if isDir(dir) {
			return dir
		}
		t.Skipf("%s=%q is not a directory; skip", EnvCandiDir, dir)
	}

	if dir, ok := defaultPathResolver().candiDir(); ok {
		return dir
	}

	t.Skipf("candi schemas not found: %s missing, checkout candi missing, and %s not set; skip", defaultCandiDir, EnvCandiDir)

	return ""
}

func RepoGlobalOptions() (*options.GlobalOptions, bool) {
	return defaultPathResolver().globalOptions()
}

func GlobalOptions(t *testing.T) *options.GlobalOptions {
	t.Helper()

	opts, ok := RepoGlobalOptions()
	if !ok {
		t.Skipf("deckhouse tree not found: %s missing and checkout root unavailable; skip", defaultCandiDir)
	}

	opts.TmpDir = t.TempDir()
	opts.DownloadDir = t.TempDir()

	return opts
}

// ProviderModuleCandiDir returns the candi tree that lives inside a cloud
// provider module. External providers (dvp, yandex) are excluded from
// tools/build_includes/candi-cloud-providers-*.yaml — their candi bundle is
// delivered at runtime instead of being baked into the image — so the module
// tree is the only place their schemas and layouts can be read from in tests.
func ProviderModuleCandiDir(provider string) string {
	return defaultPathResolver().providerModuleCandiDir(provider)
}

// RequireProviderCandiDir resolves a single provider's candi tree, preferring
// the build-assembled candi/cloud-providers/<provider> and falling back to the
// provider module (in /deckhouse or the local checkout). Skips the test when
// neither is present. Returns the resolved path so the test can read schemas
// or layouts from it.
//
// A candidate counts only when it carries openapi/cluster_configuration.yaml:
// for an external provider the build bakes a partial tree into the image (just
// bashible, see externalCloudProviders in tools/build.go), so the directory
// existing is not enough. Prefer this over RequireDir on candi/cloud-providers
// for the same reason — that directory exists in the CI test image even when the
// provider a test needs is not in it.
func RequireProviderCandiDir(t *testing.T, provider string) string {
	t.Helper()

	dir, candidates, ok := defaultPathResolver().providerCandiDir(provider)
	if ok {
		return dir
	}

	t.Skipf("candi tree for provider %q not found in any of %v; skip", strings.ToLower(provider), candidates)

	return ""
}

// RequireDhctlTestsDir skips the test when neither /dhctl-tests nor a path
// pointed to by DHCTL_TEST_DHCTL_TESTS_DIR exists. Returns the resolved path.
func RequireDhctlTestsDir(t *testing.T) string {
	t.Helper()
	if dir := os.Getenv(EnvDhctlTestsDir); dir != "" {
		if isDir(dir) {
			return dir
		}
		t.Skipf("%s=%q is not a directory; skip", EnvDhctlTestsDir, dir)
	}
	if isDir(defaultDhctlTestsDir) {
		return defaultDhctlTestsDir
	}
	t.Skipf("test fixtures dir not found: %s missing and %s not set; skip", defaultDhctlTestsDir, EnvDhctlTestsDir)
	return ""
}

// RequireDocker skips the test when the docker CLI is not on PATH or the
// daemon is unreachable. DHCTL_SKIP_DOCKER_TEST=true forces a skip even when
// docker is available.
func RequireDocker(t *testing.T) {
	t.Helper()
	if os.Getenv(EnvSkipDocker) == "true" {
		t.Skipf("%s=true; skip", EnvSkipDocker)
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skipf("docker not on PATH (%v); skip", err)
	}
	if err := exec.Command("docker", "info").Run(); err != nil {
		t.Skipf("docker daemon not reachable (%v); skip", err)
	}
}

// RequireProviderEnv combines RequireDhctlTestsDir + RequireCandiDir +
// DHCTL_SKIP_PROVIDER_TEST opt-out into a single skip gate for the
// infrastructureprovider test suite.
func RequireProviderEnv(t *testing.T) {
	t.Helper()
	if os.Getenv(EnvSkipProvider) == "true" {
		t.Skipf("%s=true; skip", EnvSkipProvider)
	}
	RequireDhctlTestsDir(t)
	RequireCandiDir(t)
}

type pathResolver struct {
	defaultRoot   string
	envCandiDir   string
	envModulesDir string
	sourceFile    string
	workDir       string
}

func defaultPathResolver() pathResolver {
	var sourceFile string
	if _, file, _, ok := runtime.Caller(0); ok {
		sourceFile = file
	}

	workDir, err := os.Getwd()
	if err != nil {
		workDir = ""
	}

	return pathResolver{
		defaultRoot:   defaultDeckhouseRoot,
		envCandiDir:   os.Getenv(EnvCandiDir),
		envModulesDir: os.Getenv(EnvModulesDir),
		sourceFile:    sourceFile,
		workDir:       workDir,
	}
}

func (r pathResolver) defaultPath(elem string) string {
	if r.defaultRoot == "" {
		return ""
	}

	return filepath.Join(r.defaultRoot, elem)
}

func (r pathResolver) globalOptions() (*options.GlobalOptions, bool) {
	candiDir, ok := r.candiDir()
	if !ok {
		return nil, false
	}

	modulesDir, ok := r.modulesDir()
	if !ok {
		return nil, false
	}

	globalHooksDir, ok := r.globalHooksDir(candiDir, modulesDir)
	if !ok {
		return nil, false
	}

	deckhouseDir := filepath.Dir(candiDir)

	return &options.GlobalOptions{
		DeckhouseDir:           deckhouseDir,
		CandiDir:               candiDir,
		InfrastructureVersions: filepath.Join(candiDir, "terraform_versions.yml"),
		GlobalHooksModule:      globalHooksDir,
		VersionMap:             filepath.Join(candiDir, "version_map.yml"),
		ModulesDir:             modulesDir,
		ModuleConfigCRDPath:    moduleConfigCRDPath(deckhouseDir),
	}, true
}

func (r pathResolver) repoRoot() (string, bool) {
	if isDeckhouseRoot(r.defaultRoot) {
		return r.defaultRoot, true
	}

	if r.sourceFile != "" {
		root := filepath.Clean(filepath.Join(filepath.Dir(r.sourceFile), "..", "..", ".."))
		if isDeckhouseRoot(root) {
			return root, true
		}
	}

	if r.workDir == "" {
		return "", false
	}

	dir := r.workDir
	for {
		if isDeckhouseRoot(dir) {
			return dir, true
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}

		dir = parent
	}
}

func (r pathResolver) candiDir() (string, bool) {
	if r.envCandiDir != "" {
		return r.envCandiDir, isDir(r.envCandiDir)
	}

	if dir := r.defaultPath("candi"); isDir(dir) {
		return dir, true
	}

	if root, ok := r.repoRoot(); ok {
		candidate := filepath.Join(root, "candi")
		if isDir(candidate) {
			return candidate, true
		}
	}

	return "", false
}

func (r pathResolver) modulesDir() (string, bool) {
	if r.envModulesDir != "" {
		return r.envModulesDir, isDir(r.envModulesDir)
	}

	if dir := r.defaultPath("modules"); isDir(dir) {
		return dir, true
	}

	if root, ok := r.repoRoot(); ok {
		candidate := filepath.Join(root, "modules")
		if isDir(candidate) {
			return candidate, true
		}
	}

	return "", false
}

func (r pathResolver) globalHooksDir(candiDir, modulesDir string) (string, bool) {
	for _, base := range []string{filepath.Dir(candiDir), filepath.Dir(modulesDir)} {
		candidate := filepath.Join(base, "global-hooks")
		if isDir(candidate) {
			return candidate, true
		}
	}

	if dir := r.defaultPath("global-hooks"); isDir(dir) {
		return dir, true
	}

	if root, ok := r.repoRoot(); ok {
		candidate := filepath.Join(root, "global-hooks")
		if isDir(candidate) {
			return candidate, true
		}
	}

	return "", false
}

func (r pathResolver) providerModuleCandiDir(provider string) string {
	moduleName := "030-cloud-provider-" + strings.ToLower(provider)
	if r.envModulesDir != "" {
		return filepath.Join(r.envModulesDir, moduleName, "candi")
	}

	defaultModules := r.defaultPath("modules")
	if isDir(defaultModules) {
		return filepath.Join(defaultModules, moduleName, "candi")
	}

	if root, ok := r.repoRoot(); ok {
		for _, sub := range editionModulesSubdirs {
			candidate := filepath.Join(root, sub, moduleName, "candi")
			if isDir(candidate) {
				return candidate
			}
		}

		return filepath.Join(root, "modules", moduleName, "candi")
	}

	if defaultModules != "" {
		return filepath.Join(defaultModules, moduleName, "candi")
	}

	return filepath.Join(defaultModulesDir, moduleName, "candi")
}

func (r pathResolver) providerCandiDir(provider string) (string, []string, bool) {
	provider = strings.ToLower(provider)
	moduleName := "030-cloud-provider-" + provider
	candidates := make([]string, 0, 2+len(editionModulesSubdirs))

	if candiDir := r.resolvedCandiOrDefault(); candiDir != "" {
		candidates = append(candidates, filepath.Join(candiDir, "cloud-providers", provider))
	}

	candidates = append(candidates, r.providerModuleCandiDir(provider))

	if root, ok := r.repoRoot(); ok {
		for _, sub := range editionModulesSubdirs {
			candidates = append(candidates, filepath.Join(root, sub, moduleName, "candi"))
		}
	}

	for _, dir := range candidates {
		if isFile(filepath.Join(dir, "openapi", "cluster_configuration.yaml")) {
			return dir, candidates, true
		}
	}

	return "", candidates, false
}

func (r pathResolver) resolvedCandiOrDefault() string {
	if r.envCandiDir != "" {
		return r.envCandiDir
	}

	if resolved, ok := r.candiDir(); ok {
		return resolved
	}

	return r.defaultPath("candi")
}

func moduleConfigCRDPath(deckhouseDir string) string {
	crdPath := filepath.Join(deckhouseDir, "crds", "module-config.yaml")
	if isFile(crdPath) {
		return crdPath
	}

	repoCRD := filepath.Join(deckhouseDir, "deckhouse-controller", "crds", "module-config.yaml")
	if isFile(repoCRD) {
		return repoCRD
	}

	return crdPath
}

func isDeckhouseRoot(dir string) bool {
	if dir == "" {
		return false
	}

	return isDir(filepath.Join(dir, "candi", "openapi")) && isDir(filepath.Join(dir, "modules"))
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
