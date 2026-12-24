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
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/deckhouse/deckhouse/pkg/log"
)

func TestApplicationFrontMatter(t *testing.T) {
	const readme = `---
title: "Приложение a-s-package-test"
description: "Пример приложения"
type: other
layout: other
url: /other/
draft: true
---
Пакет приложения a-s-package-test для Deckhouse.

## Описание

Этот пакет развёртывает приложение.
`
	pages, err := RenderApplication(t.Context(), "../../../docs-builder-template", t.TempDir(), "a-s-package-test", "v1.0.0", map[string][]byte{
		"ru": []byte(readme),
		"en": []byte("---\ntitle: 'Example: App'\ndescription: Demo\n---\n# Example: App\n\nBody"),
	}, log.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	for lang, page := range map[string]string{"ru": string(pages["ru"]), "en": string(pages["en"])} {
		head, body, ok := strings.Cut(page, "<body>")
		if !ok {
			t.Fatalf("%s: missing body", lang)
		}
		title, description, content := "Приложение a-s-package-test", "Пример приложения", "Пакет приложения a-s-package-test для Deckhouse."
		if lang == "en" {
			title, description, content = "Example: App", "Demo", "Body"
		}
		if !strings.Contains(head, "<title>"+title+" |") || !strings.Contains(head, `<meta name="description" content="`+description+`">`) {
			t.Errorf("%s: missing metadata: %s", lang, head)
		}
		if strings.Count(body, "<h1") != 1 || strings.Count(body, title) != 1 || !strings.Contains(body, content) {
			t.Errorf("%s: unexpected title or content: %s", lang, body)
		}
		for _, unexpected := range []string{"title:", "description:", description, "<hr", "draft:", "/other/"} {
			if strings.Contains(body, unexpected) {
				t.Errorf("%s: front matter leaked into body: %s", lang, unexpected)
			}
		}
	}
}

func TestApplicationPlainMarkdown(t *testing.T) {
	pages, err := RenderApplication(t.Context(), "../../../docs-builder-template", t.TempDir(), "echo", "v1.0.0", map[string][]byte{
		"en": []byte("A plain README.\n\n---\n\nMore text."),
		"ru": []byte("\xef\xbb\xbf---\r\ndescription: Описание\r\n---\r\n# Заголовок\r\n"),
	}, log.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	for lang, want := range map[string]string{"en": "More text.", "ru": "Заголовок"} {
		page := string(pages[lang])
		if !strings.Contains(page, "<title>echo v1.0.0 |") || !strings.Contains(page, want) || strings.Contains(page, "docs__wrap-title") || strings.Contains(page, "description:") {
			t.Errorf("%s: unexpected page: %s", lang, page)
		}
	}
}

func TestApplicationTranslatedHeadings(t *testing.T) {
	pages, err := RenderApplication(t.Context(), "../../../docs-builder-template", t.TempDir(), "echo", "v1.0.0", map[string][]byte{
		"ru": []byte(`## Основные {{< translate "parameters" >}} {#settings}

### Другие {{< translate "parameters" >}} {#other}

### **TLS** & {{< translate "parameters" >}} {#tls}

## Описание
`),
		"en": []byte(`## Main {{< translate "parameters" >}} {#settings}`),
	}, log.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	for lang, title := range map[string]string{"ru": "Основные параметры", "en": "Main parameters"} {
		content, toc, ok := strings.Cut(string(pages[lang]), `id="toc-sidebar"`)
		if !ok || !strings.Contains(content, `<h2 id="settings">`+title+`</h2>`) {
			t.Fatalf("%s: missing heading: %s", lang, content)
		}
		if strings.Contains(toc, "HUGOSHORTCODE") || !strings.Contains(toc, `href="#settings">`+title+`</a>`) {
			t.Errorf("%s: wrong TOC: %s", lang, toc)
		}
		if lang == "ru" {
			for _, fragment := range []string{
				`href="#other">Другие параметры</a>`,
				`href="#tls">TLS &amp; параметры</a>`,
				`>Описание</a>`,
			} {
				if !strings.Contains(toc, fragment) {
					t.Errorf("missing %q in TOC: %s", fragment, toc)
				}
			}
		}
	}
}

func TestApplicationTabsAndDetails(t *testing.T) {
	const readme = `{{< tabs name="install" >}}
{{< tab name="Linux" >}}
**First panel**

<script>ignored()</script>

{{< details summary="More **information**" >}}
See the [guide](#guide).

{{< alert level="warning" >}}
Check settings.
{{< /alert >}}
{{< /details >}}
{{< /tab >}}
{{< tab "Windows" >}}
Second panel.

{{< tabs >}}
{{< tab "CLI" >}}Nested command{{< /tab >}}
{{< tab "GUI" >}}Nested interface{{< /tab >}}
{{< /tabs >}}
{{< /tab >}}
{{< /tabs >}}

{{< tabs "install" >}}
{{< tab "One" >}}Another group{{< /tab >}}
{{< tab "Two" >}}Other content{{< /tab >}}
{{< /tabs >}}

{{< details >}}Default summary{{< /details >}}
`
	pages, err := RenderApplication(t.Context(), "../../../docs-builder-template", t.TempDir(), "echo", "v1.0.0", map[string][]byte{"en": []byte(readme), "ru": []byte(readme)}, log.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	radio := regexp.MustCompile(`<input type="radio" name="([^"]+)" id="([^"]+)" aria-controls="([^"]+)"( checked)?>`)
	for lang, summary := range map[string]string{"en": "Details", "ru": "Подробнее"} {
		page := string(pages[lang])
		for _, want := range []string{`<strong>First panel</strong>`, `>Linux</label>`, `>Windows</label>`, `<details class="details">`, `More <strong>information</strong>`, `href="#guide"`, `warning alert__wrap`, `Nested interface`, ">" + summary + "</summary>"} {
			if !strings.Contains(page, want) {
				t.Errorf("%s: missing %s: %s", lang, want, page)
				break
			}
		}
		groups := make(map[string]int)
		for _, m := range radio.FindAllStringSubmatch(page, -1) {
			group, id, panel := m[1], m[2], m[3]
			if (groups[group] == 0) != (m[4] != "") {
				t.Errorf("%s: only the first option of %s should be checked", lang, group)
			}
			groups[group]++
			for _, attr := range []string{`for="` + id + `"`, `id="` + id + `"`, `id="` + panel + `"`} {
				if strings.Count(page, attr) != 1 {
					t.Errorf("%s: missing or duplicate %s", lang, attr)
				}
			}
		}
		if len(groups) != 3 {
			t.Errorf("%s: expected three independent groups, got %v", lang, groups)
		}
		for name, count := range groups {
			if count != 2 {
				t.Errorf("%s: %s has %d tabs", lang, name, count)
			}
		}
		for _, bad := range []string{"<script", "onclick=", "javascript:", "APPBLOCK", "HUGOSHORTCODE"} {
			if strings.Contains(page, bad) {
				t.Errorf("%s: unexpected %s", lang, bad)
			}
		}
	}
}

// Hugo parses even unused layouts. A syntax error in one domain must not
// prevent the other domain from rendering.
func TestApplicationTemplateIsolation(t *testing.T) {
	brokenTemplate := func(t *testing.T, name string) string {
		t.Helper()
		dir := t.TempDir()
		if err := os.CopyFS(dir, os.DirFS("../../../docs-builder-template")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{{ if }}"), 0600); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	t.Run("application without module layouts", func(t *testing.T) {
		dir := brokenTemplate(t, "layouts/modules/single.html")
		pages, err := RenderApplication(t.Context(), dir, t.TempDir(), "echo", "v1.0.0", map[string][]byte{"en": []byte("## Setup\n\n[Setup](#setup) and [Guide](/modules/echo/guide.html)")}, log.NewNop())
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{`class="docs docs-apps"`, `href="#setup"`, `href="/modules/echo/guide.html"`} {
			if !strings.Contains(string(pages["en"]), want) {
				t.Errorf("missing %s", want)
			}
		}
	})
	t.Run("module site without application layouts", func(t *testing.T) {
		dir := brokenTemplate(t, "apps/layouts/single.html")
		pages, err := RenderModulesList(t.Context(), dir, t.TempDir(), []byte(`{"modules":[{"module":"echo","title":{"en":"Echo"}}]}`), log.NewNop())
		if err != nil {
			t.Fatal(err)
		}
		page := string(pages["en"])
		if !strings.Contains(page, `href="echo/"`) || strings.Contains(page, "apps.css") || strings.Contains(page, "docs-apps") {
			t.Error("unexpected module layout")
		}
	})
}
