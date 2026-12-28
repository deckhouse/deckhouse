// Copyright 2025 Flant JSC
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

package cloud

import (
	"context"
	"fmt"
	"io/fs"
	"math/rand"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	otattribute "go.opentelemetry.io/otel/attribute"

	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructure"
	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructure/plan"
	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructure/terraform"
	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructure/tofu"
	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructureprovider/cloud/fsproviderpath"
	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructureprovider/cloud/settings"
	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructureprovider/cloud/vmresource"
	"github.com/deckhouse/deckhouse/dhctl/pkg/telemetry"
	fsutils "github.com/deckhouse/deckhouse/dhctl/pkg/util/fs"
	"github.com/deckhouse/deckhouse/dhctl/pkg/util/stringsutil"
)

type (
	VersionsContentProviderGetter func(ctx context.Context, s settings.ProviderSettings, provider string) VersionContentProvider
)

type ProviderDI struct {
	SettingsProvider    SettingsProvider
	InfraUtilProvider   InfrastructureUtilProvider
	InfraPluginProvider InfrastructurePluginProvider
	ModulesProvider     ProviderModulesProvider

	VersionsContentProviderGetter VersionsContentProviderGetter
}

type Provider struct {
	prefix string
	layout string
	name   string
	uuid   string

	rootDirRoutinesMutex sync.Mutex
	rootDir              string

	additionalParams ProviderAdditionalParams
	settings         settings.ProviderSettings
	metaConfig       *config.MetaConfig

	di *ProviderDI

	cleanuper *infrastructure.AfterCleanupProviderRunner

	isDebug bool
}

type ProviderParams struct {
	MetaConfig       *config.MetaConfig
	UUID             string
	DI               *ProviderDI
	TmpDir           string
	IsDebug          bool
	Settings         settings.ProviderSettings
	AdditionalParams ProviderAdditionalParams
}

func NewProvider(params ProviderParams) *Provider {
	p := &Provider{
		prefix:           params.MetaConfig.ClusterPrefix,
		layout:           params.MetaConfig.Layout,
		name:             params.MetaConfig.ProviderName,
		uuid:             params.UUID,
		di:               params.DI,
		metaConfig:       params.MetaConfig,
		isDebug:          params.IsDebug,
		settings:         params.Settings,
		additionalParams: params.AdditionalParams,
	}

	p.cleanuper = infrastructure.NewAfterCleanupRunner(p.String())

	p.generateRootDir(params.TmpDir)
	return p
}

func (p *Provider) generateRootDir(tmpDir string) {
	id := fmt.Sprintf("%s/%s/%s/%s", p.prefix, p.uuid, p.name, p.layout)
	first16Runes := stringsutil.Sha256EncodeWithFirstLettersOfHash(id, 16)

	p.rootDir = filepath.Join(tmpDir, "infra", first16Runes)
}

func (p *Provider) Name() string {
	return p.name
}

func (p *Provider) RootDir() string {
	return p.rootDir
}

func (p *Provider) NeedToUseTofu() bool {
	return p.settings.UseOpenTofu()
}

func (p *Provider) IsVMChange(rc plan.ResourceChange) bool {
	if set, ok := p.settings.(interface{ VMResources() []*vmresource.Rule }); ok {
		for _, rule := range set.VMResources() {
			if vmresource.Match(rc, rule) {
				return true
			}
		}
	}

	rule := p.settings.VMResource()
	if rule == nil {
		// Legacy bundle: no vmResource rule in plan_rules.yml. Synthesise a
		// plain type-match rule from vmResourceType so the matcher path is
		// uniform.
		rule = &vmresource.Rule{Type: p.settings.VMResourceType()}
	}
	return vmresource.Match(rc, rule)
}

func (p *Provider) String() string {
	return fmt.Sprintf("provider %s for cluster %s/%s with layout %s", p.name, p.uuid, p.prefix, p.layout)
}

func (p *Provider) OutputExecutor(ctx context.Context) (infrastructure.OutputExecutor, error) {
	p.rootDirRoutinesMutex.Lock()
	defer p.rootDirRoutinesMutex.Unlock()

	const errPrefix = "Failed init output executor"
	err := p.makeRootDir(ctx, errPrefix)
	if err != nil {
		return nil, err
	}

	rootDir := p.rootDir

	infraUtilDestination, err := p.downloadInfraUtil(ctx, rootDir, errPrefix)
	if err != nil {
		return nil, err
	}

	executorID := p.executorID()

	if !p.settings.UseOpenTofu() {
		dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Creating terraform output executor for %s with id %s", p.String(), executorID))
		return terraform.NewOutputExecutor(terraform.OutputExecutorParams{
			RunExecutorParams: terraform.RunExecutorParams{
				RootDir:          rootDir,
				TerraformBinPath: infraUtilDestination,
				ExecutorID:       executorID,
				IsDebug:          p.isDebug,
			},
		})
	}

	dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Creating opentofu output executor for %s with id %s", p.String(), executorID))

	return tofu.NewOutputExecutor(tofu.OutputExecutorParams{
		RunExecutorParams: tofu.RunExecutorParams{
			RootDir:     rootDir,
			TofuBinPath: infraUtilDestination,
			ExecutorID:  executorID,
			IsDebug:     p.isDebug,
		},
	})
}

func (p *Provider) Executor(ctx context.Context, step infrastructure.Step) (infrastructure.Executor, error) {
	p.rootDirRoutinesMutex.Lock()
	defer p.rootDirRoutinesMutex.Unlock()

	ctx, span := telemetry.StartSpan(ctx, "cloud.Executor")
	defer span.End()
	span.SetAttributes(
		otattribute.String("provider.name", p.name),
		otattribute.String("provider.layout", p.layout),
		otattribute.String("provider.step", string(step)),
		otattribute.String("provider.uuid", p.uuid),
		otattribute.String("provider.prefix", p.prefix),
	)

	const errPrefix = "Failed init executor"

	if p.di.VersionsContentProviderGetter == nil {
		return nil, fmt.Errorf("%s. No VersionsContentProviderGetter defined for %s", errPrefix, p.String())
	}

	if err := p.makeRootDir(ctx, errPrefix); err != nil {
		return nil, err
	}

	dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Getting version content for %s", p.String()))

	vContentProvider := p.di.VersionsContentProviderGetter(ctx, p.settings, p.name)
	versionContent, version, err := vContentProvider(ctx, p.settings, p.metaConfig)
	if err != nil {
		return nil, fmt.Errorf("Cannot get version content for %s: %w", p.String(), err)
	}

	infraRootDir := filepath.Join(p.rootDir, version)

	dhlog.FromContext(ctx).DebugContext(ctx, strings.TrimRight(fmt.Sprintf(
		"Got version %s for %s with content:\n%s\nInfra root dir will be %s\n",
		version,
		p.String(),
		versionContent,
		infraRootDir,
	), "\n"))

	err = p.makeDir(ctx, infraRootDir, errPrefix)
	if err != nil {
		return nil, err
	}

	infraUtilDestination, err := p.downloadInfraUtil(ctx, infraRootDir, errPrefix)
	if err != nil {
		return nil, err
	}

	pluginsDir, err := p.downloadPluginVersion(ctx, infraRootDir, version)
	if err != nil {
		return nil, err
	}

	modulesDir, err := p.downloadModules(ctx, infraRootDir)
	if err != nil {
		return nil, err
	}

	stepStr := string(step)
	stepDir := filepath.Join(modulesDir, fsproviderpath.LayoutsDir, p.layout, stepStr)

	span.SetAttributes(
		otattribute.String("provider.version", version),
		otattribute.String("provider.infraRootDir", infraRootDir),
		otattribute.String("provider.modulesDir", modulesDir),
		otattribute.String("provider.stepDir", stepDir),
		otattribute.String("provider.pluginsDir", pluginsDir),
		otattribute.String("provider.infraUtil", infraUtilDestination),
		otattribute.String("provider.versionContent", string(versionContent)),
	)

	err = p.fillVersionsToModulesAndLayoutStep(ctx, versionContent, infraRootDir, stepDir, modulesDir)
	if err != nil {
		return nil, err
	}

	p.logRootDir(ctx)

	executorID := p.executorID()

	if !p.settings.UseOpenTofu() {
		dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Creating terraform executor for %s with step %s with id %s", p.String(), step, executorID))
		return terraform.NewExecutor(terraform.ExecutorParams{
			WorkingDir: stepDir,
			PluginsDir: pluginsDir,
			RunExecutorParams: terraform.RunExecutorParams{
				RootDir:          infraRootDir,
				TerraformBinPath: infraUtilDestination,
				ExecutorID:       executorID,
				IsDebug:          p.isDebug,
			},
			Step:           step,
			VMChangeTester: p.IsVMChange,
		})
	}

	dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Creating opentofu executor for %s with step %s with id %s", p.String(), step, executorID))

	return tofu.NewExecutor(tofu.ExecutorParams{
		WorkingDir: stepDir,
		PluginsDir: pluginsDir,
		RunExecutorParams: tofu.RunExecutorParams{
			RootDir:     infraRootDir,
			TofuBinPath: infraUtilDestination,
			ExecutorID:  executorID,
			IsDebug:     p.isDebug,
		},
		Step:           step,
		VMChangeTester: p.IsVMChange,
	})
}

func (p *Provider) executorID() string {
	i := rand.New(rand.NewSource(time.Now().UnixNano())).Int()
	strForHash := fmt.Sprintf("%s/%s/%s/%s/%d", p.prefix, p.uuid, p.name, p.layout, i)
	return stringsutil.Sha256EncodeWithFirstLettersOfHash(strForHash, 10)
}

func (p *Provider) logRootDir(ctx context.Context) {
	var entries []string
	err := filepath.WalkDir(p.rootDir, func(fullPath string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if fullPath == p.rootDir {
			return nil
		}

		isLink, source, err := fsutils.IsSymlinkFromDirEntry(fullPath, d)
		if err != nil {
			return err
		}

		msg := "is file"
		if d.IsDir() {
			msg = "is dir"
		}
		if isLink {
			msg = fmt.Sprintf("is symlink with source %s", source)
		}

		entries = append(entries, fmt.Sprintf("%s: %s", strings.TrimPrefix(fullPath, p.rootDir), msg))

		return nil
	})
	if err != nil {
		dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Failed to fully log root dir '%s' for %s: %v", p.rootDir, p.String(), err))
		return
	}

	dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Entries (%d) that root dir %s has: %s", len(entries), p.rootDir, strings.Join(entries, ", ")))
}

func doNotCheckSourceLink(string) error {
	return nil
}

func getVersionsFile(root string) string {
	return filepath.Join(root, "versions.tf")
}

func (p *Provider) createLinkToRootVersionsFileInModule(ctx context.Context, dir, rootVersionFile string) error {
	dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Creating link to root versions file %s for module %s for %s", rootVersionFile, dir, p.String()))

	fullPath := getVersionsFile(dir)

	return fsutils.CreateLinkIfNotExists(ctx, rootVersionFile, doNotCheckSourceLink, fullPath)
}

func (p *Provider) needNewRootVersionsContentWrite(ctx context.Context, versionsRootFile, versionsSum string) (bool, error) {
	rootVersionsContent, err := os.ReadFile(versionsRootFile)
	if err == nil {
		rootVersionsContentSum := stringsutil.Sha256EncodeBytes(rootVersionsContent)
		dhlog.FromContext(ctx).DebugContext(ctx, strings.TrimRight(fmt.Sprintf(`Got root version content for %s:
%s
SHA sum is %s
Root versions file %s
Versions content SHA sum is %s
`,
			p.String(),
			rootVersionsContent,
			rootVersionsContentSum,
			versionsRootFile,
			versionsSum,
		), "\n"))

		return rootVersionsContentSum != versionsSum, nil
	}

	if os.IsNotExist(err) {
		dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Root versions file %s for %s not found. Should be written", versionsRootFile, p.String()))
		return true, nil
	}

	return false, fmt.Errorf("Cannot get root versions file %s for %s: %w", versionsRootFile, p.String(), err)
}

func (p *Provider) fillVersionsToModulesAndLayoutStep(ctx context.Context, versionContent []byte, infraRoot, stepDir, modulesDir string) error {
	versionsSum := stringsutil.Sha256EncodeBytes(versionContent)

	versionsRootFile := getVersionsFile(infraRoot)

	dhlog.FromContext(ctx).DebugContext(ctx, strings.TrimRight(fmt.Sprintf(`Got version content for %s:
%s
SHA sum is %s
Root versions file %s
`,
		p.String(),
		versionContent,
		versionsSum,
		versionsRootFile,
	), "\n"))

	rewriteRootVersionsFile, err := p.needNewRootVersionsContentWrite(ctx, versionsRootFile, versionsSum)
	if err != nil {
		return err
	}

	if rewriteRootVersionsFile {
		dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Root versions file %s for %s needs to be rewritten", versionsRootFile, p.String()))

		err = os.WriteFile(versionsRootFile, versionContent, 0o644)
		if err != nil {
			return fmt.Errorf("Cannot write root versions %s file for %s: %w", versionsRootFile, p.String(), err)
		}
		dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Root versions file %s for %s written", versionsRootFile, p.String()))
	} else {
		dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Root versions file %s for %s does not need to be rewritten", versionsRootFile, p.String()))
	}

	if err := p.createLinkToRootVersionsFileInModule(ctx, stepDir, versionsRootFile); err != nil {
		return err
	}

	if !fsutils.IsDirExists(modulesDir) {
		dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Modules dir %s for %s does not exist. Skipping creation of links to root versions file", modulesDir, p.String()))
		return nil
	}

	return filepath.WalkDir(modulesDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if path == modulesDir {
			return nil
		}

		if !d.IsDir() {
			return nil
		}

		if strings.HasSuffix(path, fmt.Sprintf("/%s", fsproviderpath.LayoutsDir)) {
			return nil
		}

		return p.createLinkToRootVersionsFileInModule(ctx, path, versionsRootFile)
	})
}

func (p *Provider) makeDir(ctx context.Context, dir, errPrefix string) error {
	err := os.MkdirAll(dir, 0o777)
	if err == nil {
		return nil
	}

	if os.IsExist(err) {
		dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Directory %s already exists for %s, skipping creation", dir, p.String()))
		return nil
	}

	return fmt.Errorf("%s. Failed to make dir %s for %s: %w", errPrefix, dir, p.String(), err)
}

func (p *Provider) makeRootDir(ctx context.Context, errPrefix string) error {
	return p.makeDir(ctx, p.rootDir, errPrefix)
}

func (p *Provider) downloadModules(ctx context.Context, rootDir string) (string, error) {
	destination := filepath.Join(rootDir, "modules")

	dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Creating modules destination %s for %s", destination, p.String()))

	err := os.MkdirAll(destination, 0o777)
	if err != nil {
		return "", fmt.Errorf("Cannot create destination modules dir %s for %s: %w", destination, p.String(), err)
	}

	dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Downloading modules config %s for %s", destination, p.String()))

	err = p.di.ModulesProvider.DownloadModules(ctx, DownloadModulesParams{
		ModulesParams: ModulesParams{
			Settings: p.settings,
		},
	}, destination)
	if err != nil {
		return "", fmt.Errorf("Cannot download modules for %s: %w", p.String(), err)
	}

	return destination, nil
}

func (p *Provider) downloadPluginVersion(ctx context.Context, rootDir, version string) (string, error) {
	pluginsDir := filepath.Join(rootDir, "plugins")

	arch := p.arch()

	destination := fsproviderpath.GetPluginDir(pluginsDir, p.settings, version, arch)
	destinationDir := path.Dir(destination)
	destinationDir = strings.TrimRight(destinationDir, "/")
	// for windows
	destinationDir = strings.TrimRight(destinationDir, "\\")

	dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Creating plugins dir destination %s for %s version %s", destinationDir, p.String(), version))

	err := os.MkdirAll(destinationDir, 0o755)
	if err != nil {
		return "", fmt.Errorf("Cannot create plugins destination dir %s for %s: %w", destinationDir, p.String(), err)
	}
	params := InfrastructurePluginProviderParams{
		Version: Version{
			Version: version,
			Arch:    arch,
		},
		Settings: p.settings,
	}

	dhlog.FromContext(ctx).DebugContext(ctx, strings.TrimRight(fmt.Sprintf(
		"Download cloud %s plugin %s version %s to destination %s for %s\n",
		p.name,
		params.Version.String(),
		version,
		destinationDir,
		p.String(),
	), "\n"))

	err = dhlog.RunProcess(ctx, dhlog.FromContext(ctx), "Download plugins", func(ctx context.Context) error {
		return p.di.InfraPluginProvider.DownloadPlugin(ctx, params, destination, p.metaConfig)
	})
	if err != nil {
		return "", fmt.Errorf("Cannot download plugin version %s to %s for %s: %w", version, destination, p.String(), err)
	}

	return pluginsDir, nil
}

func (p *Provider) downloadInfraUtil(ctx context.Context, rootDir, errPrefix string) (string, error) {
	useTofu := p.settings.UseOpenTofu()
	bin := "terraform"
	if useTofu {
		bin = "opentofu"
	}

	destination := path.Join(rootDir, bin)

	params := InfrastructureUtilProviderParams{
		Version{
			Version: p.settings.InfrastructureVersion(),
			Arch:    p.arch(),
		},
	}

	var err error

	_ = dhlog.RunProcess(ctx, dhlog.FromContext(ctx), "Preparing infrastructure util", func(ctx context.Context) error {
		if useTofu {
			dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Downloading opentofu %s for %s", params.Version.String(), p.String()))
			err = p.di.InfraUtilProvider.DownloadOpenTofu(ctx, params, destination, p.metaConfig)
		} else {
			dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Downloading terraform %s for %s", params.Version.String(), p.String()))
			err = p.di.InfraUtilProvider.DownloadTerraform(ctx, params, destination, p.metaConfig)
		}
		return nil
	})

	if err != nil {
		return "", fmt.Errorf("%s. Cannot download infrastructure util to %s for %s: %w", errPrefix, destination, p.String(), err)
	}

	return destination, nil
}

func (p *Provider) arch() string {
	return runtime.GOOS + "_" + runtime.GOARCH
}

func (p *Provider) AddAfterCleanupFunc(group string, f infrastructure.AfterCleanupProviderFunc) {
	p.cleanuper.Add(group, f)
}

func (p *Provider) Cleanup() error {
	ctx := context.Background()

	rootDir := p.rootDir

	defer func() {
		p.cleanuper.Cleanup()
	}()

	if p.isDebug {
		dhlog.FromContext(ctx).InfoContext(ctx, strings.TrimRight(fmt.Sprintf(
			"Cloud %s was not cleaned up because you are using debug mode. Root dir is: '%s'. Clean up manually if needed.\n",
			p.String(),
			rootDir,
		), "\n"))
		return nil
	}

	p.rootDirRoutinesMutex.Lock()
	defer p.rootDirRoutinesMutex.Unlock()

	_, err := os.Stat(rootDir)
	if err == nil {
		dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Removing root dir %s for %s", rootDir, p.String()))
		err := os.RemoveAll(rootDir)
		if err != nil {
			return fmt.Errorf("Cannot remove root dir %s for %s: %w", rootDir, p.String(), err)
		}
		return nil
	}

	if !os.IsNotExist(err) {
		return fmt.Errorf("Cannot remove root dir %s for %s: %w", rootDir, p.String(), err)
	}

	dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Root dir %s for %s already removed", rootDir, p.String()))

	return nil
}
