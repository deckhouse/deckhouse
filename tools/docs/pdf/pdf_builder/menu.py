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

"""Sidebar (main.yml) traversal and ordering of embedded-module pages."""

from typing import Any, Dict, List, Optional, Tuple

import yaml


def traverse_menu_to_list(
    yaml_file_path: str,
    lang: str,
    only_top_section: Optional[str] = None,
    exclude_top_sections: Optional[List[str]] = None,
) -> List[Dict[str, Optional[str]]]:
    """Collects sidebar entries with localized title (lang, fallback ru/en, or plain string).

    When only_top_section is set, only entries under the matching top-level section are returned.
    When exclude_top_sections is set, entries under matching top-level sections are skipped.
    The match is checked against both EN and RU title values of level-0 entries.
    """
    with open(yaml_file_path, "r", encoding="utf-8") as f:
        data = yaml.safe_load(f)

    results: List[Dict[str, Optional[str]]] = []

    def get_localized_title(obj: Any) -> str:
        if isinstance(obj, dict):
            title = obj.get("title")
            if isinstance(title, dict):
                return (
                    (title.get(lang) or "").strip()
                    or (title.get("ru") or "").strip()
                    or (title.get("en") or "").strip()
                )
            if isinstance(title, str):
                return title
        return ""

    _exclude = set(exclude_top_sections) if exclude_top_sections else set()

    def walk(node: Any, level: int, in_section: Optional[bool] = None) -> None:
        if isinstance(node, list):
            for item in node:
                walk(item, level, in_section)
        elif isinstance(node, dict):
            if node.get("draft"):
                return
            if level == 0:
                raw = node.get("title", {})
                en_title = (raw.get("en") or "").strip() if isinstance(raw, dict) else ""
                ru_title = (raw.get("ru") or "").strip() if isinstance(raw, dict) else ""
                if only_top_section is not None:
                    in_section = (en_title == only_top_section or ru_title == only_top_section)
                elif _exclude and (en_title in _exclude or ru_title in _exclude):
                    in_section = False
            if in_section is None or in_section:
                title_loc = get_localized_title(node)
                if title_loc:
                    url = node.get("url")
                    results.append({
                        "title": title_loc,
                        "level": level,
                        "url": url
                    })
                folders = node.get("folders")
                if folders is not None:
                    walk(folders, level + 1, in_section)
            else:
                folders = node.get("folders")
                if folders is not None:
                    walk(folders, level + 1, False)

    entries = data.get("entries", [])
    walk(entries, level=0)
    return results


def embedded_module_html_sort_key(filename: str) -> Tuple[int, str]:
    """Order: Описание → Настройки → CRD → Использование → FAQ → остальные (по имени)."""
    n = filename.lower()
    if n == "index.html":
        return (0, "")
    if n == "configuration.html":
        return (1, "0")
    if n == "cluster_configuration.html":
        return (1, "1")
    if n == "environment.html":
        return (1, "2")
    if n == "cr.html":
        return (2, "0")
    if n.endswith("-cr.html"):
        return (2, "1" + n)
    if n == "usage.html":
        return (3, "")
    if n == "faq.html":
        return (4, "")
    return (5, n)
