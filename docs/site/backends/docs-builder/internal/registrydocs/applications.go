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
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/mutate"

	"github.com/deckhouse/deckhouse/pkg/log"

	"github.com/flant/docs-builder/internal/docs"
	"github.com/flant/docs-builder/internal/ondemand"
	"github.com/flant/docs-builder/internal/registry"
)

const maxAppPage = 512 << 10

// Applications renders both languages and their shared images in one cache entry.
func Applications(sources *registry.Sources, clients *registry.Clients, initDir string, logger *log.Logger) ondemand.RenderFunc {
	return func(ctx context.Context, name, version, workDir, outDir string, _ bool, stage func(ondemand.Stage)) error {
		stage(ondemand.StageDownload)
		src, err := sources.ForApplication(ctx, name, version)
		if err != nil {
			return err
		}
		client, err := clients.For(src)
		if err != nil {
			return err
		}
		var files *docs.ApplicationFiles
		err = client.ReadImage(ctx, name, version, func(img v1.Image) error {
			var err error
			files, err = applicationFiles(img)
			return err
		})
		if err != nil {
			return err
		}
		if len(files.Pages) == 0 {
			return docs.ErrNoPages
		}
		stage(ondemand.StageRender)
		pages, err := docs.RenderApplication(ctx, initDir, filepath.Join(workDir, "site"), name, version, files.Pages, logger)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(outDir, 0700); err != nil {
			return err
		}
		for lang, page := range pages {
			if len(page) > maxAppPage {
				return docs.ErrDocsTooLarge
			}
			if err := os.WriteFile(filepath.Join(outDir, lang+".html"), page, 0600); err != nil {
				return err
			}
		}
		for rel, data := range files.Images {
			path := filepath.Join(outDir, "images", rel)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				return err
			}
			if err := os.WriteFile(path, data, 0600); err != nil {
				return err
			}
		}
		return nil
	}
}

// applicationFiles reads the README files and local images in the same pass.
func applicationFiles(img v1.Image) (*docs.ApplicationFiles, error) {
	fs := mutate.Extract(img)
	defer fs.Close()
	tr := tar.NewReader(fs)
	files := &docs.ApplicationFiles{Pages: make(map[string][]byte), Images: make(map[string][]byte)}
	remaining := int64(8 << 20)

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		file, ok := docsPath(hdr)
		if !ok {
			continue
		}
		var lang string
		switch file {
		case "docs/README.md":
			lang = "en"
		case "docs/README.ru.md":
			lang = "ru"
		default:
			rel, ok := strings.CutPrefix(file, "docs/")
			if !ok || docs.ApplicationImageType(rel) == "" {
				continue
			}
			if hdr.Size > remaining || len(files.Images) >= 128 {
				return nil, docs.ErrDocsTooLarge
			}
			remaining -= hdr.Size
			data, err := io.ReadAll(tr)
			if err != nil {
				return nil, err
			}
			files.Images[rel] = data
			continue
		}
		if hdr.Size > maxAppPage {
			return nil, docs.ErrDocsTooLarge
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			return nil, err
		}
		if len(bytes.TrimSpace(data)) == 0 {
			continue
		}
		files.Pages[lang] = data
	}
	// mutate.Extract can report layer errors after the end of the tar.
	if _, err := io.Copy(io.Discard, fs); err != nil {
		return nil, err
	}
	if len(files.Pages) == 0 {
		files.Images = nil
	}
	return files, nil
}
