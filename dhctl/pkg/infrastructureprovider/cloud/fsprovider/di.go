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

package fsprovider

import (
	"context"
	"fmt"
	"os"
	"path"

	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructureprovider/cloud"
	"github.com/deckhouse/deckhouse/dhctl/pkg/util/fs"
)

type DIParams struct {
	InfraVersionsFile string
	BinariesDir       string
	CloudProviderDir  string
	PluginsDir        string
	// ProviderBundleDir is the unpacked bundle of the external provider the cluster runs.
	// Layouts, modules and provider settings missing from candi are read from it. May be empty.
	ProviderBundleDir string
}

func isDir(dir, errPrefix string) error {
	if !path.IsAbs(dir) {
		return fmt.Errorf("%s is not an absolute path", dir)
	}

	if !fs.IsDirExists(dir) {
		return fmt.Errorf("%s dir '%s' is empty or does not exist", errPrefix, dir)
	}

	return nil
}

func isFile(file, errPrefix string) error {
	if !path.IsAbs(file) {
		return fmt.Errorf("%s is not an absolute path", file)
	}

	stat, err := os.Stat(file)
	if err != nil {
		return fmt.Errorf("%s file '%s' does not exist or another fs error occurred: %w", errPrefix, file, err)
	}

	if stat.IsDir() {
		return fmt.Errorf("%s '%s' is not a file", errPrefix, file)
	}

	return nil
}

func GetDi(ctx context.Context, params *DIParams) (*cloud.ProviderDI, error) {
	if params == nil {
		return nil, fmt.Errorf("no fs.DI params provided")
	}

	if err := isDir(params.BinariesDir, "BinariesDir"); err != nil {
		return nil, err
	}

	if err := isFile(params.InfraVersionsFile, "InfraVersionsFile"); err != nil {
		return nil, err
	}

	settingsLoader := func(ctx context.Context, infraVersionsFile, bundleDir string) (settingsStore, error) {
		return loadOrGetStore(ctx, infraVersionsFile, params.CloudProviderDir, bundleDir)
	}

	return &cloud.ProviderDI{
		SettingsProvider:    newSettingsProvider(ctx, params.InfraVersionsFile, params.ProviderBundleDir, settingsLoader),
		InfraUtilProvider:   newInfrastructureUtilProvider(params.BinariesDir),
		InfraPluginProvider: newPluginsProvider(params.PluginsDir),
		ModulesProvider:     newModulesProvider(params.CloudProviderDir, params.ProviderBundleDir),
	}, nil
}
