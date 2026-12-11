# Copyright 2026 Flant JSC
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

"""Extraction of documentation pages into a single printable document body."""

import html
import os
import re
from dataclasses import dataclass, field
from typing import Dict, List, Optional, Tuple

from bs4 import BeautifulSoup

from .menu import embedded_module_html_sort_key, traverse_menu_to_list
from .paths import fix_embedded_module_relative_resource_paths, fix_image_paths
from .postprocess import postprocess_extracted_docs_soup

# H1 before embedded-modules block.
MODULES_SECTION_H1: Dict[str, str] = {
    "ru": "Встроенные модули Deckhouse Platform",
    "en": "Embedded Deckhouse Platform modules",
}

# Headings that go into the table of contents and the PDF outline.
TOC_MAX_LEVEL = 3

_TOC_HEADING_RE = re.compile(rf"^h[1-{TOC_MAX_LEVEL}]$")


def content_base_path(lang: str) -> str:
    return os.path.join("content", lang)


def embedded_modules_root(lang: str) -> str:
    return os.path.join("embedded-modules", lang, "modules")


def extract_content_from_html(html_path: str) -> Optional[str]:
    """Returns <div class="docs"> of the HTML file."""
    if not os.path.isfile(html_path):
        return None
    try:
        with open(html_path, "r", encoding="utf-8") as f:
            soup = BeautifulSoup(f, "html.parser")
    except OSError as e:
        print(f"Error reading {html_path}: {e}")
        return None
    content_div = soup.find("div", class_="docs")
    return str(content_div) if content_div else None


def demote_headings_one_level(soup: BeautifulSoup) -> None:
    """h1→h2, …, h5→h6; h6 без изменений (чтобы не терять уровни в глубокой вложенности)."""
    for old_level in range(6, 0, -1):
        new_level = min(old_level + 1, 6)
        new_name = f"h{new_level}"
        for tag in list(soup.find_all(f"h{old_level}")):
            tag.name = new_name


def _extract_module_base_title_from_index_path(index_path: str) -> Optional[str]:
    """Название модуля из index.html (docs__title), для сокращения заголовков подстраниц."""
    if not os.path.isfile(index_path):
        return None
    try:
        with open(index_path, "r", encoding="utf-8") as f:
            soup = BeautifulSoup(f, "html.parser")
        root = soup.find("div", class_="docs") or soup
        h1 = root.find("h1", class_=lambda c: c and "docs__title" in c)
        if not h1:
            return None
        return " ".join(h1.get_text().split())
    except OSError as e:
        print(f"Warning: could not read module index for title: {index_path}: {e}")
        return None


def _strip_repeated_module_title_from_subpage(full_title: str, module_base: str) -> Optional[str]:
    """
    Если заголовок подстраницы начинается с того же названия, что и модуль, и затем разделитель
    (:, —, -), возвращает остаток с заглавной первой буквой. Иначе None.
    """
    full_n = " ".join(full_title.split())
    base_n = " ".join(module_base.split())
    if not base_n or len(full_n) <= len(base_n):
        return None
    if full_n[: len(base_n)].casefold() != base_n.casefold():
        return None
    rest = full_n[len(base_n) :]
    rest = re.sub(r"^\s*[:,—–\-]\s*", "", rest, count=1).strip()
    if not rest:
        return None
    return rest[0].upper() + rest[1:]


@dataclass(frozen=True)
class TocEntry:
    level: int
    anchor: str
    title: str


@dataclass
class GuideContent:
    """Body HTML of a guide and its table of contents, in document order."""

    lang: str
    fragments: List[str] = field(default_factory=list)
    toc: List[TocEntry] = field(default_factory=list)
    _page_count: int = 0

    @property
    def body_html(self) -> str:
        return "".join(self.fragments)

    def add_heading(self, level: int, anchor: str, title: str) -> None:
        self.toc.append(TocEntry(level, anchor, title))
        self.fragments.append(
            f'<h{level} id="{html.escape(anchor)}">{html.escape(title)}</h{level}>\n'
        )

    def add_page(self, soup: BeautifulSoup) -> BeautifulSoup:
        """Makes ids of the page unique within the guide and collects TOC entries.

        Pages are merged into one document, so the same heading id on two pages
        would break TOC links. Every id gets a page prefix, and in-page links
        are rewritten to match. Links that leave the page are not clickable in
        print and lose their href.
        """
        self._page_count += 1
        prefix = f"p{self._page_count}-"
        id_map: Dict[str, str] = {}
        used_ids = set()
        for tag in soup.find_all(id=True):
            if tag.find_parent("svg") is not None or tag.name == "svg":
                continue
            old = str(tag["id"])
            new = prefix + old
            suffix = 1
            while new in used_ids:
                suffix += 1
                new = f"{prefix}{old}-{suffix}"
            used_ids.add(new)
            id_map.setdefault(old, new)
            tag["id"] = new

        for a in soup.find_all("a", href=True):
            href = str(a["href"])
            target = id_map.get(href[1:]) if href.startswith("#") else None
            if target:
                a["href"] = "#" + target
            else:
                del a["href"]

        auto_id = 0
        for heading in soup.find_all(_TOC_HEADING_RE):
            if heading.find_parent("svg") is not None:
                continue
            title = " ".join(heading.get_text().split())
            if not title:
                continue
            if not heading.get("id"):
                auto_id += 1
                while f"{prefix}toc-{auto_id}" in used_ids:
                    auto_id += 1
                heading["id"] = f"{prefix}toc-{auto_id}"
                used_ids.add(heading["id"])
            self.toc.append(TocEntry(int(heading.name[1]), heading["id"], title))
        return soup

    def add_html(self, html: str) -> None:
        self.fragments.append(html)


def _menu_item_html_path(url: str, lang: str) -> str:
    clean_url = url.lstrip("/")
    if clean_url.startswith("modules/"):
        clean_url = clean_url.replace("modules/", "embedded-modules/", 1)
    html_path = os.path.join(content_base_path(lang), clean_url)
    if url.endswith("/"):
        return os.path.join(html_path, "index.html")
    if not html_path.endswith(".html"):
        html_path += ".html"
    return html_path


def build_guide_content(
    yaml_file_path: str,
    lang: str,
    section_filter: Optional[str] = None,
    exclude_sections: Optional[List[str]] = None,
    include_embedded_modules: bool = True,
) -> GuideContent:
    """Collects pages from main.yml (content/{lang}), then embedded modules."""
    menu_items = traverse_menu_to_list(
        yaml_file_path,
        lang,
        only_top_section=section_filter,
        exclude_top_sections=exclude_sections,
    )
    guide = GuideContent(lang)

    for item in menu_items:
        url = item["url"]
        if not url:
            continue
        content = extract_content_from_html(_menu_item_html_path(url, lang))
        if not content:
            continue
        soup = BeautifulSoup(content, "html.parser")
        postprocess_extracted_docs_soup(soup, lang)
        guide.add_page(soup)
        guide.add_html(fix_image_paths(str(soup), lang=lang))

    if include_embedded_modules:
        _append_embedded_modules(guide, lang)

    return guide


def _list_embedded_modules(lang: str) -> List[Tuple[str, str, List[str]]]:
    root = embedded_modules_root(lang)
    if not os.path.isdir(root):
        print(f"Note: embedded modules path not found, skipping: {root}")
        return []

    module_jobs: List[Tuple[str, str, List[str]]] = []
    for slug in sorted(
        d for d in os.listdir(root) if os.path.isdir(os.path.join(root, d))
    ):
        mod_path = os.path.join(root, slug)
        try:
            names = os.listdir(mod_path)
        except OSError as e:
            print(f"Warning: cannot list {mod_path}: {e}")
            continue
        html_files = sorted(
            (
                n
                for n in names
                if n.lower().endswith(".html")
                and os.path.isfile(os.path.join(mod_path, n))
            ),
            key=embedded_module_html_sort_key,
        )
        if html_files:
            module_jobs.append((slug, mod_path, html_files))
    return module_jobs


def _set_module_heading_id(
    soup: BeautifulSoup, slug: str, fname: str, module_base_title: Optional[str]
) -> None:
    if fname.lower() == "index.html":
        h_mod = soup.find("h2", class_=lambda c: c and "docs__title" in c)
        if h_mod is not None:
            h_mod["id"] = f"embedded-mod-{slug}"
        return

    h_sub = soup.find("h3", class_=lambda c: c and "docs__title" in c)
    if h_sub is None:
        return
    if module_base_title:
        shortened = _strip_repeated_module_title_from_subpage(
            h_sub.get_text(), module_base_title
        )
        if shortened is not None:
            h_sub.clear()
            h_sub.append(shortened)
    page_stem = os.path.splitext(fname)[0]
    safe_page = re.sub(r"[^a-zA-Z0-9_-]+", "-", page_stem).strip("-")
    h_sub["id"] = f"embedded-mod-{slug}-{safe_page}"


def _append_embedded_modules(guide: GuideContent, lang: str) -> None:
    module_jobs = _list_embedded_modules(lang)
    if not module_jobs:
        return

    guide.add_heading(1, "deckhouse-platform-modules-section", MODULES_SECTION_H1[lang])

    for slug, mod_path, html_files in module_jobs:
        module_base_title = _extract_module_base_title_from_index_path(
            os.path.join(mod_path, "index.html")
        )
        for fname in html_files:
            content = extract_content_from_html(os.path.join(mod_path, fname))
            if not content:
                continue
            soup = BeautifulSoup(content, "html.parser")
            postprocess_extracted_docs_soup(soup, lang)
            demote_headings_one_level(soup)
            if fname.lower() != "index.html":
                demote_headings_one_level(soup)
            _set_module_heading_id(soup, slug, fname, module_base_title)
            guide.add_page(soup)
            page_html = fix_embedded_module_relative_resource_paths(
                str(soup), slug, lang
            )
            guide.add_html(
                fix_image_paths(page_html, apply_special_path_rewrites=False, lang=lang)
            )
