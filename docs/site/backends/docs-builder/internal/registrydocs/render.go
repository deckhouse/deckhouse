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

package registrydocs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	v1 "github.com/google/go-containerregistry/pkg/v1"

	"github.com/deckhouse/deckhouse/pkg/log"
	metricsstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"

	"github.com/flant/docs-builder/internal/docs"
	"github.com/flant/docs-builder/internal/ondemand"
	"github.com/flant/docs-builder/internal/registry"
)

// Render takes the documentation of the version from the first source that
// has it and renders it with the site template from initDir. With ms it
// reports how long the download (by the image the documentation came from)
// and the Hugo render took.
func Render(sources ModuleSources, clients *registry.Clients, initDir string, logger *log.Logger, ms *metricsstorage.MetricStorage) ondemand.RenderFunc {
	return func(ctx context.Context, module, version, workDir, outDir string, withAI bool, stage func(ondemand.Stage)) error {
		stage(ondemand.StageDownload)

		start := time.Now()
		archivePath := filepath.Join(workDir, "docs.tar")
		image, err := fetchDocs(ctx, sources, clients, module, version, archivePath, logger)
		if err != nil {
			return fmt.Errorf("%w: %w", ondemand.ErrFetch, err)
		}
		ondemand.ObserveStage(ms, "download", image, start)

		stage(ondemand.StageRender)

		archive, err := os.Open(archivePath)
		if err != nil {
			return fmt.Errorf("open archive: %w", err)
		}
		defer archive.Close()

		start = time.Now()
		if err := docs.RenderVersion(ctx, initDir, filepath.Join(workDir, "site"), outDir, module, version, archive, withAI, logger); err != nil {
			return err
		}
		ondemand.ObserveStage(ms, "render", "", start)

		return nil
	}
}

// fetchDocs writes the documentation of the version to path. For each source
// it takes the release image first: it is much smaller than the full module
// image and carries the same documentation in recent module builds. Older
// builds have no docs in the release image, so then the full image is used.
// A development branch (a tag that is not a version, see ModulePullOverride)
// is taken from the full image only: that is the image the cluster runs.
// A release tag in one source does not guarantee the images, so the next
// source is tried when one has neither. An image without docs/ still leaves
// its archive at path: RenderVersion then reports ErrNoPages, unless another
// image could not be fetched for a reason other than its absence. An image
// that could not be fetched leaves path as it was (readArchive). It returns
// the kind of the image the archive came from: release or module.
//
// An image is read whole within the fallback of the source: where the store
// fails on a layer, or lacks it where its miss is not final, the upstream
// behind it is read, as for the manifest. A layer that no registry asked
// gives fails the fetch at once (errArchive).
func fetchDocs(ctx context.Context, sources ModuleSources, clients *registry.Clients, module, version, path string, logger *log.Logger) (string, error) {
	srcs, err := moduleSources(ctx, sources, module)
	if ondemand.Unpublished(err) {
		return "", fmt.Errorf("%w: %w", ondemand.ErrVersionNotFound, err)
	}
	if err != nil {
		return "", err
	}

	var errs []error
	notFound, fetched := true, false
	kind := ""
	for _, src := range srcs {
		client, err := clients.For(src)
		if err != nil {
			errs = append(errs, fmt.Errorf("source %s: %w", src.Name, err))
			notFound = false
			continue
		}

		type source struct {
			kind string
			read func(context.Context, string, string, func(v1.Image) error) error
		}
		images := []source{{"release", client.ReadReleaseImage}, {"module", client.ReadImage}}
		if docs.ValidateModuleVersion(module, version) != nil {
			images = images[1:]
		}
		for _, image := range images {
			hasDocs, err := readArchive(ctx, image.read, module, version, path)
			if errors.Is(err, errArchive) {
				return "", fmt.Errorf("source %s, %s image: %w", src.Name, image.kind, err)
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("source %s, %s image: %w", src.Name, image.kind, err))
				notFound = notFound && errors.Is(err, registry.ErrNotFound)
				continue
			}
			fetched, kind = true, image.kind

			if hasDocs {
				logger.Info("documentation fetched", slog.String("module", module), slog.String("version", version),
					slog.String("module_source", src.Name), slog.String("image", image.kind))
				return image.kind, nil
			}
		}
	}

	// An image without docs is the final answer only when every image that
	// was not fetched does not exist; a registry error may hide the docs.
	if fetched && notFound {
		return kind, nil
	}

	err = fmt.Errorf("no source has %s %s: %w", module, version, errors.Join(errs...))
	if notFound {
		return "", fmt.Errorf("%w: %w", ondemand.ErrVersionNotFound, err)
	}

	return "", err
}

// errArchive marks a failure while the archive of an image was written, of
// the archive itself or of a layer, since the layers download as it is
// written. fetchDocs fails on it at once, without trying the next image.
var errArchive = errors.New("write the documentation archive")

// readArchive writes the documentation of the image read gives to path. The
// archive is written within the read: the layers download as it is written,
// so a registry that fails on one passes the read on to the one behind it,
// and the archive is written anew there.
//
// It is written beside path and moved over it only once the read succeeds.
// A read that fails part way may still be answered as an image that is not
// there, since the fallback keeps the store's failure as text only and the
// upstream's "not found" is then the answer (withFallback). fetchDocs passes
// over such an image, and the archive at path has to stay the one of the
// image read before: one without docs, which is then the final answer.
func readArchive(ctx context.Context, read func(context.Context, string, string, func(v1.Image) error) error,
	module, version, path string,
) (bool, error) {
	part := path + ".part"
	var hasDocs bool
	err := read(ctx, module, version, func(img v1.Image) error {
		var err error
		if hasDocs, err = writeArchive(img, part); err != nil {
			return fmt.Errorf("%w: %w", errArchive, err)
		}
		return nil
	})
	if err != nil {
		_ = os.Remove(part)
		return false, err
	}

	if err := os.Rename(part, path); err != nil {
		_ = os.Remove(part)
		return false, fmt.Errorf("%w: move the archive into place: %w", errArchive, err)
	}

	return hasDocs, nil
}

// writeArchive writes the documentation of img to path. os.Create truncates
// the file, so a read passed on to the fallback writes it anew.
func writeArchive(img v1.Image, path string) (bool, error) {
	f, err := os.Create(path)
	if err != nil {
		return false, fmt.Errorf("create archive: %w", err)
	}

	hasDocs, err := DocsArchive(img, f)
	if err != nil {
		f.Close()
		return false, fmt.Errorf("extract documentation: %w", err)
	}

	if err := f.Close(); err != nil {
		return false, fmt.Errorf("close archive: %w", err)
	}

	return hasDocs, nil
}
