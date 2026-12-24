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

package docs

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/gohugoio/hugo/parser/pageparser"
	"gopkg.in/yaml.v3"

	"github.com/deckhouse/deckhouse/pkg/log"
)

// ApplicationFiles belongs to one published version. Images are shared by both languages.
type ApplicationFiles struct {
	Pages  map[string][]byte
	Images map[string][]byte
}

// ApplicationImageType limits the files served from an application image.
func ApplicationImageType(file string) string {
	if hasBlockedPrefix("/" + file) {
		return ""
	}
	switch strings.ToLower(path.Ext(file)) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".svg":
		return "image/svg+xml"
	}
	return ""
}

// Keep application layouts outside the module site's Hugo lookup path.
// Only bring in the shared helpers used by the application templates.
func prepareApplicationSite(siteDir, initDir string) error {
	for src, dst := range map[string]string{
		"config":        "config",
		"i18n":          "i18n",
		"apps/layouts":  "layouts/apps",
		"apps/partials": "layouts/_partials/apps",
	} {
		if err := os.CopyFS(filepath.Join(siteDir, dst), os.DirFS(filepath.Join(initDir, src))); err != nil {
			return fmt.Errorf("copy application template %s: %w", src, err)
		}
	}
	for _, file := range []string{
		"_default/section.html",
		"_markup/render-codeblock.html",
		"_markup/render-codeblock-mermaid.html",
		"_partials/alert.html",
		"_partials/get-description-from-content.html",
		"_partials/helpers/rewrite-href.html",
		"_partials/tab-content.html",
		"_shortcodes/translate.html",
	} {
		data, err := os.ReadFile(filepath.Join(initDir, "layouts", file))
		if err != nil {
			return err
		}
		target := filepath.Join(siteDir, "layouts", file)
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return err
		}
		if err := os.WriteFile(target, data, 0600); err != nil {
			return err
		}
	}
	return nil
}

// RenderApplication renders one Markdown page per language.
// The apps section selects the iframe view. The builder controls the
// layout and output path regardless of the package front matter.
func RenderApplication(ctx context.Context, initDir, siteDir, name, version string, markdown map[string][]byte, logger *log.Logger) (map[string][]byte, error) {
	if err := ValidateModuleVersion(name, version); err != nil {
		return nil, err
	}
	if err := prepareApplicationSite(siteDir, initDir); err != nil {
		return nil, err
	}
	// Module documentation permits raw HTML. Keep it disabled for packages.
	if err := os.WriteFile(filepath.Join(siteDir, "config", "production", "markup.yaml"), []byte("goldmark:\n  renderer:\n    unsafe: false\n"), 0600); err != nil {
		return nil, err
	}
	rel := filepath.Join("apps", name, version)
	dir := filepath.Join(siteDir, "content", rel)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}

	for _, lang := range Languages {
		if len(markdown[lang]) == 0 {
			continue
		}
		page, err := applicationPage(markdown[lang], name+" "+version)
		if err != nil {
			return nil, fmt.Errorf("application README (%s): %w", lang, err)
		}
		path := filepath.Join(dir, "overview."+lang+".md")
		if err := os.WriteFile(path, page, 0600); err != nil {
			return nil, err
		}
	}
	site := &Service{baseDir: siteDir, logger: logger}
	if err := site.buildHugo(ctx); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBuild, err)
	}
	pages := make(map[string][]byte)
	for _, lang := range Languages {
		if len(markdown[lang]) == 0 {
			continue
		}
		page, err := os.ReadFile(filepath.Join(siteDir, "public", lang, rel, "overview.html"))
		if err != nil {
			return nil, err
		}
		pages[lang] = page
	}
	return pages, nil
}

// applicationPage replaces the optional YAML header with a single trusted
// header. Never pass through routing or publishing options from an image.
func applicationPage(raw []byte, fallbackTitle string) ([]byte, error) {
	body := bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	var title, description string
	if bytes.HasPrefix(body, []byte("---")) {
		parsed, err := pageparser.ParseFrontMatterAndContent(bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		if parsed.FrontMatterFormat != "" {
			body = parsed.Content
			title, _ = parsed.FrontMatter["title"].(string)
			description, _ = parsed.FrontMatter["description"].(string)
		}
	}
	title = strings.TrimSpace(title)
	header := map[string]any{"type": "apps", "title": fallbackTitle}
	if title != "" {
		header["title"] = title
		header["params"] = map[string]bool{"showTitle": true}
	}
	if description != "" {
		header["description"] = description
	}
	data, err := yaml.Marshal(header)
	if err != nil {
		return nil, err
	}
	page := append([]byte("---\n"), data...)
	page = append(page, "---\n"...)
	return append(page, body...), nil
}
