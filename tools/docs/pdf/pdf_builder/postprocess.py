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

"""Print-oriented cleanup of an extracted documentation page."""

import re
from typing import Any, Dict, List, Optional

from bs4 import BeautifulSoup, Comment

_HEADING_TAG_RE = re.compile(r"^h[1-6]$", re.IGNORECASE)

# Text-heavy tables need room for identifiers as well as their descriptions.
_TABLE_COLUMN_WIDTHS = {
    ("Компонент", "Описание"): (25, 75),
    ("Component", "Description"): (25, 75),
    (
        "Имя определения", "Cluster-wide-ресурс", "Где используется",
        "Режим подстановки значения по умолчанию",
    ): (24, 22, 27, 27),
    (
        "Definition name", "Cluster-wide resource", "Where it is used",
        "Default assignment mode",
    ): (24, 22, 27, 27),
}


def _heading_level_from_tag(tag: Any) -> int:
    name = getattr(tag, "name", None) or ""
    if len(name) == 2 and name.lower().startswith("h") and name[1].isdigit():
        return int(name[1])
    return 99


def remove_sections_with_exact_heading(soup: BeautifulSoup, exact_title: str) -> None:
    """Удаляет заголовок и узлы-сиблинги до следующего заголовка того же или более высокого уровня."""
    want = " ".join(exact_title.split())
    while True:
        found: Optional[Any] = None
        for hn in soup.find_all(_HEADING_TAG_RE):
            if " ".join(hn.get_text().split()) == want:
                found = hn
                break
        if found is None:
            break
        lvl = _heading_level_from_tag(found)
        to_remove: List[Any] = [found]
        cur = found.next_sibling
        while cur is not None:
            if getattr(cur, "name", None) and _HEADING_TAG_RE.match(str(cur.name)):
                if _heading_level_from_tag(cur) <= lvl:
                    break
            to_remove.append(cur)
            cur = cur.next_sibling
        for node in to_remove:
            if hasattr(node, "decompose"):
                node.decompose()
            else:
                node.extract()


def postprocess_extracted_docs_soup(soup: BeautifulSoup, lang: str) -> None:
    """In-place cleanup of extracted <div class=\"docs\"> fragment (main.yml + embedded, per locale)."""
    # Print styles come only from print.css; site stylesheets and scripts are dropped.
    for tag in soup.find_all(["link", "script"]):
        tag.decompose()

    # The download dialog belongs to the website, not the guide or its TOC.
    for dialog in soup.find_all(id="pdf-download-modal"):
        dialog.decompose()
    for control in soup.find_all(attrs={"data-open-pdf-modal": True}):
        control.decompose()

    page_nav_divs = soup.find_all("div", class_="page-navigation")
    for div in page_nav_divs:
        div.decompose()

    for btn in soup.find_all("button", class_=lambda c: c and "show__containers" in c):
        btn.decompose()

    # Баннер про «документацию ещё не вышедшей версии Deckhouse» / EN prerelease notice
    for div in soup.find_all("div", id="notice-latest-doc-version-block"):
        div.decompose()
    if lang == "en":
        prerelease_markers = (
            "not yet been released",
            "has not been released",
            "preliminary documentation",
        )
    else:
        prerelease_markers = ("не вышедшей версии Deckhouse",)
    for div in soup.find_all(
        "div",
        class_=lambda c: c and "alert__wrap" in c and "warning" in c,
    ):
        p_text = " ".join(div.get_text().split())
        if any(m in p_text for m in prerelease_markers):
            div.decompose()

    # alert-блоки про доступность в редакциях / Available in editions
    for div in list(
        soup.find_all(
            "div",
            class_=lambda c: c
            and "alert__wrap" in c
            and ("info" in c or "warning" in c),
        )
    ):
        t = " ".join(div.get_text().split())
        if lang == "en":
            tl = t.lower()
            if "available" in tl and "edition" in tl:
                div.decompose()
        elif "Доступно" in t and (
            "в редакциях" in t or "следующих редакциях" in t
        ):
            div.decompose()

    # Блок «Стадия жизненного цикла модуля» / Module lifecycle (info alert)
    if lang == "en":
        lc_href_markers = ("module-lifecycle", "жизненный-цикл-модуля")
        lc_link_markers = ("Module lifecycle", "Lifecycle stage")
    else:
        lc_href_markers = ("жизненный-цикл-модуля", "module-lifecycle")
        lc_link_markers = ("Стадия жизненного цикла",)
    for a in list(soup.find_all("a", href=True)):
        attrs_a = getattr(a, "attrs", None)
        if not isinstance(attrs_a, dict):
            continue
        href = str(attrs_a.get("href") or "")
        if not any(m in href for m in lc_href_markers):
            continue
        link_text = " ".join(a.get_text().split())
        if not any(m in link_text for m in lc_link_markers):
            continue
        block = a.find_parent(
            "div",
            class_=lambda c: c and "alert__wrap" in c and "info" in c,
        )
        if block is not None:
            block.decompose()

    info_alert_divs = soup.find_all("div", class_="info alert__wrap")
    for div in info_alert_divs:
        paragraphs = div.find_all("p")
        for p in paragraphs:
            p_text = " ".join(p.get_text().split())
            if lang == "en":
                targets = (
                    "Links to related documentation and API:",
                    "Links to related documentation",
                )
            else:
                targets = ("Ссылки на связанную документацию и API:",)
            if any(target_text in p_text for target_text in targets):
                div.decompose()
                break

    _alert_symbols = {"danger": "✖", "warning": "⚠", "info": "ℹ"}
    for div in soup.find_all("div", class_="alert__wrap"):
        for svg in div.find_all("svg", class_="alert__icon"):
            svg.decompose()
        classes = div.get("class", [])
        for level, symbol in _alert_symbols.items():
            if level in classes:
                icon_span = soup.new_tag("span", attrs={"class": "alert-icon"})
                icon_span.string = symbol
                div.insert(0, icon_span)
                break

    for bq in soup.find_all("blockquote"):
        bq["class"] = bq.get("class", []) + ["pdf-blockquote"]
        icon_span = soup.new_tag("span", attrs={"class": "alert-icon"})
        icon_span.string = "ℹ"
        bq.insert(0, icon_span)

    plus_icon_spans = soup.find_all("span", class_="plus-icon")
    for span in plus_icon_spans:
        span.decompose()

    minus_icon_spans = soup.find_all("span", class_="minus-icon")
    for span in minus_icon_spans:
        span.decompose()

    details_divs = soup.find_all("div", class_="details")
    for div in details_divs:
        links = div.find_all("a")
        for link in links:
            link_text = " ".join(link.get_text().split())
            if lang == "en":
                module_enable_markers = (
                    "How to explicitly enable or disable the module",
                    "How to explicitly enable",
                )
            else:
                module_enable_markers = ("Как явно включить или отключить модуль",)
            if any(m in link_text for m in module_enable_markers):
                link.decompose()
                break

    ancestor_spans = soup.find_all("span", class_="ancestors")
    for span in ancestor_spans:
        parent_div = span.find_parent("div")
        if parent_div:
            parent_div.wrap(soup.new_tag("b"))

    font_tags = soup.find_all("font", {"size": "-1"})
    for font_tag in font_tags:
        font_tag.attrs.pop("size", None)
        if not font_tag.attrs:
            font_tag.unwrap()

    def _is_nested_in_tabs_container(tag: Any, container: Any) -> bool:
        """True if tag has a tabs__content ancestor between itself and container."""
        cur = tag.parent
        while cur is not None and cur is not container:
            cls = getattr(cur, "attrs", {}).get("class") or []
            if "tabs__content" in cls:
                return True
            cur = cur.parent
        return False

    tabs_divs = soup.find_all("div", class_="tabs")
    for tabs_div in tabs_divs:
        parent = tabs_div.parent
        if not parent:
            continue

        # Build label map: panel-id → button text (skip panels nested in sibling panels)
        btn_label: Dict[str, str] = {}
        for btn in tabs_div.find_all("a", class_=lambda x: x and "tabs__btn" in x):
            store_val = (btn.get("data-store-val") or "").strip()
            label = " ".join(btn.get_text().split())
            if store_val:
                for panel in parent.find_all(
                    "div",
                    class_=lambda x: x and "tabs__content" in x,
                    id=lambda pid: pid and pid.endswith("_" + store_val),
                ):
                    if not _is_nested_in_tabs_container(panel, parent):
                        btn_label[panel.get("id")] = label

        # Show all direct (non-nested) panels with a bold label; remove tab button bar
        panels = [
            p for p in parent.find_all("div", class_=lambda x: x and "tabs__content" in x)
            if not _is_nested_in_tabs_container(p, parent)
        ]
        for panel in panels:
            panel_id = panel.get("id") or ""
            label = btn_label.get(panel_id, "")
            # Make panel visible (remove display:none imposed by tabs__content CSS)
            panel["style"] = "display:block;"
            if label:
                # Find the first real child element to decide insertion strategy
                first_child = next(
                    (c for c in panel.children if getattr(c, "name", None)),
                    None,
                )
                if first_child and first_child.name in ("ol", "ul"):
                    # Panel starts with a list — fix the list's padding-left explicitly,
                    # then give the label the same indent so they align pixel-perfect.
                    _list_indent = "40px"
                    existing_style = (first_child.get("style") or "").rstrip(";")
                    first_child["style"] = (
                        (existing_style + "; " if existing_style else "")
                        + f"padding-left:{_list_indent};"
                    )
                    label_tag = soup.new_tag(
                        "div",
                        style=f"font-weight:bold; padding-left:{_list_indent}; margin:0.3em 0 0.1em 0;",
                    )
                    label_tag.string = label
                    panel.insert(0, label_tag)
                else:
                    label_tag = soup.new_tag(
                        "div",
                        style="font-weight:bold; margin:0.3em 0 0.1em 0;",
                    )
                    label_tag.string = label
                    panel.insert(0, label_tag)

        tabs_div.decompose()

    # Исправить layout таблиц supported_versions:
    # - убрать table-layout: fixed и colgroup с пиксельными ширинами
    # - убрать width из ячеек
    # - Linux-таблица: явные ширины колонок через colgroup
    # - revision-comparison: первая колонка шире, остальные поровну
    # - Kubernetes: удалить первую колонку с иконками (SVG не рендерятся в PDF)
    for table in soup.find_all("table", class_="supported_versions"):
        classes = table.get("class", [])
        # stability__table тоже несёт table__small, но у неё двухуровневая шапка
        # с colspan — расчёт ширин по первому <tr> дал бы 2 колонки вместо 6.
        is_stability = "stability__table" in classes
        is_revision = "table__small" in classes and not is_stability
        is_kubernetes = ("supported_versions__kubernetes" in classes
                         and "supported_versions__kubernetes-container" not in classes)
        is_linux = (not is_revision and not is_kubernetes and not is_stability
                    and "supported_versions__kubernetes-container" not in classes)

        # Убрать table-layout из инлайн-стиля (зададим ниже явно)
        inline = table.get("style", "")
        inline = re.sub(r"table-layout\s*:\s*\w+\s*;?\s*", "", inline).strip()
        if inline:
            table["style"] = inline
        elif "style" in table.attrs:
            del table["style"]

        # Убрать colgroup с пиксельными ширинами
        for colgroup in table.find_all("colgroup"):
            colgroup.decompose()

        # Print CSS controls widths, wrapping and padding instead of site styles.
        for cell in table.find_all(["th", "td"]):
            original_style = cell.get("style", "")
            cell_style = re.sub(
                r"(?<![\w-])(?:width|white-space|padding(?:-(?:top|right|bottom|left))?)"
                r"\s*:\s*[^;]+;?\s*",
                "",
                original_style,
            ).strip().rstrip(";").strip()
            if cell_style != original_style:
                if cell_style:
                    cell["style"] = cell_style
                elif "style" in cell.attrs:
                    del cell["style"]

        # Kubernetes-таблица: удалить первую колонку (иконки SVG — пустые в PDF)
        if is_kubernetes:
            for row in table.find_all("tr"):
                cells = row.find_all(["th", "td"])
                if cells:
                    cells[0].decompose()

        def _col_count(tbl: Any) -> int:
            """Считает реальное число колонок с учётом colspan."""
            max_cols = 0
            for row in tbl.find_all("tr"):
                cols = sum(int(c.get("colspan", 1)) for c in row.find_all(["th", "td"]))
                if cols > max_cols:
                    max_cols = cols
            return max_cols

        # Reserve space for printed notes instead of the website's note icons.
        if is_linux:
            col_count = _col_count(table)
            if col_count == 6:
                widths = ["18%", "19%", "10%", "12%", "13%", "28%"]
            elif col_count == 4:
                # EN: distribution, versions, editions, notes.
                widths = ["25%", "20%", "20%", "35%"]
            else:
                w = 100 // col_count
                widths = [f"{w}%"] * col_count
            colgroup = soup.new_tag("colgroup")
            for w in widths:
                col = soup.new_tag("col")
                col["style"] = f"width: {w};"
                colgroup.append(col)
            table.insert(0, colgroup)
            table["style"] = "table-layout: fixed;"

        # stability__table: стадия жизненного цикла + каналы обновлений поровну.
        # Иконки задаются фоном из сайтового CSS, которого в PDF нет, поэтому
        # смысл ячейки несёт подпись .stability__table-label из разметки.
        if is_stability:
            col_count = _col_count(table)
            first_pct = 25
            rest = col_count - 1
            if rest > 0:
                widths = [first_pct] + [(100 - first_pct) // rest] * rest
            else:
                widths = [100]
            widths[0] += 100 - sum(widths)
            colgroup = soup.new_tag("colgroup")
            for w in widths:
                col = soup.new_tag("col")
                col["style"] = f"width: {w}%;"
                colgroup.append(col)
            table.insert(0, colgroup)
            table["style"] = "table-layout: fixed;"

        # revision-comparison: первая колонка — модуль, остальные — редакции.
        # Короткие (CE, BE, SE, SE+, EE) — минимальная фиксированная ширина,
        # длинные (CSE Lite, CSE Pro) — больше.
        if is_revision:
            col_count = _col_count(table)
            if col_count > 1:
                header_row = table.find("tr")
                headers = header_row.find_all(["th", "td"]) if header_row else []
                other_count = col_count - 1
                short_w = 7
                long_threshold = 5
                other_texts = [h.get_text(strip=True) for h in headers[1:]]
                long_count = sum(1 for t in other_texts if len(t) > long_threshold)
                short_count = other_count - long_count
                short_total = short_count * short_w
                first_pct = 30
                long_w = (100 - first_pct - short_total) // max(long_count, 1) if long_count else 0
                widths = [first_pct]
                for t in other_texts:
                    widths.append(long_w if len(t) > long_threshold else short_w)
                adj = 100 - sum(widths)
                widths[0] += adj
                colgroup = soup.new_tag("colgroup")
                for w in widths:
                    col = soup.new_tag("col")
                    col["style"] = f"width: {w}%;"
                    colgroup.append(col)
                table.insert(0, colgroup)
                table["style"] = "table-layout: fixed;"

    for table in soup.find_all("table"):
        if "supported_versions" in table.get("class", []):
            continue
        first_row = table.find("tr")
        if first_row is None:
            continue
        headers = first_row.find_all("th", recursive=False)
        if any(h.get("colspan", "1") != "1" for h in headers):
            continue
        widths = _TABLE_COLUMN_WIDTHS.get(
            tuple(" ".join(h.get_text().split()) for h in headers)
        )
        if widths is None:
            continue
        table["class"] = table.get("class", []) + ["pdf-table-columns"]
        for colgroup in table.find_all("colgroup", recursive=False):
            colgroup.decompose()
        colgroup = soup.new_tag("colgroup")
        for width in widths:
            colgroup.append(soup.new_tag("col", style=f"width: {width}%;"))
        table.insert(0, colgroup)

    # Инлайн-код: убираем inline-стили сайта, оформление задаёт print.css.
    for code in soup.find_all("code"):
        if code.find_parent("pre"):
            continue
        if "style" in code.attrs:
            del code["style"]

    # Заменить SVG-иконки статуса (supported/not_supported/intermediate) на текстовые символы.
    # Иконки ссылаются на ресурсы сайта; в печати смысл передаёт символ и подпись.
    # Порядок важен: not_supported проверяем раньше supported (иначе подстрока "supported" даст ложный матч).
    _svg_icon_map = [
        ("not_supported", "✗"),
        ("intermediate", "~"),
        ("supported", "✓"),
    ]
    for svg in list(soup.find_all("svg")):
        img_tag = svg.find("image")
        if img_tag is None:
            continue
        href = img_tag.get("href", "") or img_tag.get("xlink:href", "")
        parent = svg.parent
        tippy = parent.get("data-tippy-content", "") if parent else ""
        if (
            "note_v2.svg" in href
            and tippy
            and svg.find_parent("table", class_="supported_versions") is not None
        ):
            note = soup.new_tag("div", attrs={"class": "pdf-table-note"})
            fragment = BeautifulSoup(tippy, "html.parser")
            for child in list(fragment.contents):
                note.append(child)
            parent.replace_with(note)
            continue
        symbol = None
        for key, sym in _svg_icon_map:
            if key in href:
                symbol = sym
                break
        if symbol is None:
            continue
        new_content = symbol
        if tippy:
            new_content += f'<br><small style="font-size:8pt; color:#444;">{tippy}</small>'
        svg.replace_with(BeautifulSoup(new_content, "html.parser"))

    # Раскрыть все нативные <details>: в печати скрытого содержимого быть не должно.
    for details in soup.find_all("details"):
        details["open"] = ""
        details["style"] = "display:block;"
        summary = details.find("summary")
        if summary:
            summary["style"] = "font-weight:bold; display:block; margin-bottom:0.3em;"

    if lang == "en":
        remove_sections_with_exact_heading(soup, "External components")
    else:
        remove_sections_with_exact_heading(soup, "Внешние компоненты")

    # OSS info page: remove logo images, bold titles
    for logo_div in soup.find_all("div", class_="oss__item-logo"):
        logo_div.decompose()
    for title_a in soup.find_all("a", class_="oss__item-title"):
        title_a["style"] = "font-weight:bold; display:block; margin-top:1em;"

    # Include text extracted from tooltips; DejaVu lacks these emoji variants.
    for text in soup.find_all(string=re.compile("[✅❌]")):
        if isinstance(text, Comment) or text.find_parent(["script", "style"]):
            continue
        text.replace_with(str(text).replace("✅", "✓").replace("❌", "✗"))
