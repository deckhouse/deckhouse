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

package providerdir

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/normalize"
)

const providerYAMLFileName = "provider.yaml"

func InstanceClassAPIVersions(apiVersion string) []string {
	if apiVersion == "deckhouse.io/v1" {
		return []string{apiVersion, "deckhouse.io/v1alpha1"}
	}

	return []string{apiVersion}
}

func LoadProviderYAML(bundleDir string) (*v1alpha1.InfraProvider, bool, error) {
	filename := filepath.Join(bundleDir, providerYAMLFileName)

	raw, err := os.ReadFile(filename)
	if errors.Is(err, fs.ErrNotExist) {
		filename = filepath.Join(bundleDir, "candi", providerYAMLFileName)
		raw, err = os.ReadFile(filename)
	}

	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}

	if err != nil {
		return nil, true, fmt.Errorf("read %s: %w", filename, err)
	}

	provider, err := normalize.ParseAndNormalize(raw)
	if err != nil {
		return nil, true, fmt.Errorf("parse %s: %w", filename, err)
	}

	return provider, true, nil
}

func hasCandiContent(dir string) bool {
	for _, entry := range []struct {
		path  string
		isDir bool
	}{
		{path: filepath.Join(dir, "openapi", "cluster_configuration.yaml"), isDir: false},
		{path: filepath.Join(dir, "layouts"), isDir: true},
		{path: filepath.Join(dir, providerYAMLFileName), isDir: false},
		{path: filepath.Join(dir, "cni-bootstrap.yml"), isDir: false},
	} {
		stat, err := os.Stat(entry.path)
		if err == nil && stat.IsDir() == entry.isDir {
			return true
		}
	}

	return false
}

func CandiRoot(unpackedDir string) string {
	if hasCandiContent(unpackedDir) {
		return unpackedDir
	}

	nestedCandi := filepath.Join(unpackedDir, "candi")
	if hasCandiContent(nestedCandi) {
		return nestedCandi
	}

	return unpackedDir
}

func ResolveBundleRoots(unpackedDir string) (string, string, error) {
	candiRoot := CandiRoot(unpackedDir)
	artifactsRoot := filepath.Join(unpackedDir, "terraform-manager")

	stat, err := os.Stat(artifactsRoot)
	if err != nil {
		return "", "", fmt.Errorf("resolve provider bundle artifacts root: %w", err)
	}

	if !stat.IsDir() {
		return "", "", fmt.Errorf("resolve provider bundle artifacts root: %s is not a directory", artifactsRoot)
	}

	return candiRoot, artifactsRoot, nil
}
