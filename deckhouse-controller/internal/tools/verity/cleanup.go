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

package verity

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// verityUUIDPrefix starts the uuid veritysetup sets on the devices it creates
const verityUUIDPrefix = "CRYPT-VERITY-"

// CloseLegacyModuleMappers releases unused mappings of deleted V1 module images.
func CloseLegacyModuleMappers(ctx context.Context) error {
	dirs, err := filepath.Glob("/sys/block/dm-*/dm")
	if err != nil {
		return err
	}

	var errs error

	for _, dir := range dirs {
		if err := ctx.Err(); err != nil {
			return errors.Join(errs, err)
		}

		if err := closeLegacyModuleMapper(ctx, dir); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = errors.Join(errs, fmt.Errorf("inspect %s: %w", dir, err))
		}
	}

	return errs
}

// closeLegacyModuleMapper ignores unrelated device types before invoking veritysetup.
func closeLegacyModuleMapper(ctx context.Context, dir string) error {
	uuid, err := os.ReadFile(filepath.Join(dir, "uuid"))
	if err != nil || !strings.HasPrefix(string(uuid), verityUUIDPrefix) {
		return err
	}

	data, err := os.ReadFile(filepath.Join(dir, "name"))
	if err != nil {
		return err
	}

	name := strings.TrimSuffix(string(data), "\n")
	if name == "" || strings.HasPrefix(name, "-") || strings.Contains(name, "@") {
		return nil
	}

	image, err := GetImagePathByDevice(ctx, name)
	if err != nil || !deletedLegacyImage(name, image) {
		return err
	}

	return closeUnusedMapper(ctx, name, strings.TrimSpace(string(uuid)))
}

// deletedLegacyImage requires the full V1 path and the module name used as the mapper name.
func deletedLegacyImage(name, image string) bool {
	if name == "apps" || name == "modules" {
		return false
	}

	file, ok := strings.CutPrefix(image, "/deckhouse/downloaded/"+name+"/")

	return ok && !strings.Contains(file, "/") && strings.HasSuffix(file, ".erofs (deleted)")
}
