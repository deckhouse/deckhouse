// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package disk

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/tools/verity"
)

// CleanupLegacyModules removes V1 downloads, then releases devices still holding deleted images.
func CleanupLegacyModules(ctx context.Context, downloaded string) error {
	// Only the deployment's dedicated volume is safe to sweep.
	downloaded = filepath.Clean(downloaded)
	if downloaded != "/deckhouse/downloaded" {
		return nil
	}

	err := removeLegacyFiles(ctx, downloaded)

	return errors.Join(err, verity.CloseLegacyModuleMappers(ctx))
}

// removeLegacyFiles preserves both V2 package trees.
func removeLegacyFiles(ctx context.Context, downloaded string) error {
	entries, err := os.ReadDir(downloaded)
	if err != nil {
		return err
	}

	var errs error

	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return errors.Join(errs, err)
		}

		if entry.Name() == "apps" || entry.Name() == "modules" {
			continue
		}

		if err := os.RemoveAll(filepath.Join(downloaded, entry.Name())); err != nil {
			errs = errors.Join(errs, fmt.Errorf("remove legacy download %q: %w", entry.Name(), err))
		}
	}

	return errs
}
