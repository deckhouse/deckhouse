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

"""Assembly of the printable HTML document and its rendering to PDF."""

import html
import multiprocessing
import os
import xml.etree.ElementTree as ET
from dataclasses import dataclass
from datetime import datetime
from typing import List, Optional
from urllib.parse import unquote, urlsplit

from weasyprint import CSS, HTML
from weasyprint.urls import URLFetcher, URLFetcherResponse

from .extract import GuideContent, TocEntry

PRINT_CSS = os.path.join(os.path.dirname(os.path.abspath(__file__)), "print.css")
SVG_NAMESPACE = "http://www.w3.org/2000/svg"
XLINK_NAMESPACE = "http://www.w3.org/1999/xlink"


def _prepare_svg(content: bytes) -> bytes:
    """Discard empty images and draw.io's non-SVG-viewer warning."""
    try:
        root = ET.fromstring(content)
    except ET.ParseError:
        return content
    changed = False
    for parent in root.iter():
        for child in list(parent):
            if (
                child.tag == f"{{{SVG_NAMESPACE}}}a"
                and child.get(f"{{{XLINK_NAMESPACE}}}href")
                == "https://www.drawio.com/doc/faq/svg-export-text-problems"
                and "".join(child.itertext()).strip() == "Text is not SVG - cannot display"
            ):
                parent.remove(child)
                changed = True
                continue
            if child.tag not in ("image", f"{{{SVG_NAMESPACE}}}image"):
                continue
            href = child.get("href") or child.get(f"{{{XLINK_NAMESPACE}}}href")
            if not href or not href.strip():
                parent.remove(child)
                changed = True
    if not changed:
        return content
    ET.register_namespace("", SVG_NAMESPACE)
    ET.register_namespace("xlink", XLINK_NAMESPACE)
    return ET.tostring(root, encoding="utf-8")


@dataclass(frozen=True)
class GuideLabels:
    """Localized strings of a guide."""

    lang: str
    doc_version: str
    header_prefix: str
    page_label: str
    toc_title: str
    cover_title: str


def guide_labels(lang: str, doc_version: str, guide_title: str) -> GuideLabels:
    version_part = f" {doc_version}" if doc_version else ""
    return GuideLabels(
        lang=lang,
        doc_version=doc_version,
        header_prefix=f"Deckhouse Platform{version_part}. {guide_title} - ",
        page_label="Page " if lang == "en" else "Страница ",
        toc_title="Contents" if lang == "en" else "Содержание",
        cover_title=f"Deckhouse Platform {guide_title}",
    )


def _css_string(value: str) -> str:
    escaped = value.replace("\\", "\\\\").replace('"', '\\"').replace("\n", " ")
    return f'"{escaped}"'


def running_header_css(labels: GuideLabels) -> str:
    return (
        "@page {\n"
        f"  @top-left {{ content: {_css_string(labels.header_prefix)} string(section); }}\n"
        f"  @bottom-right {{ content: {_css_string(labels.page_label)} counter(page); }}\n"
        "}\n"
    )


def cover_html(labels: GuideLabels, now: Optional[datetime] = None) -> str:
    now = now or datetime.now()
    if labels.lang == "ru":
        date_label = f"Дата генерации: {now.strftime('%d.%m.%Y')}"
        version_label = f"Версия {labels.doc_version}"
    else:
        date_label = f"Generated: {now.strftime('%B %d, %Y')}"
        version_label = f"Version {labels.doc_version}"
    version_line = (
        f'<p class="version">{html.escape(version_label)}</p>'
        if labels.doc_version
        else ""
    )
    return f"""<section class="cover">
  <div class="cover-title">
    <h1>{html.escape(labels.cover_title)}</h1>
    {version_line}
  </div>
  <div class="cover-date">{html.escape(date_label)}</div>
</section>
"""


def toc_html(entries: List[TocEntry], title: str) -> str:
    """Nested lists of TOC links; page numbers come from target-counter() in CSS."""
    parts = [f'<nav class="toc">\n<h1>{html.escape(title)}</h1>\n']
    depth = 0
    for entry in entries:
        level = max(1, entry.level)
        if level > depth:
            parts.append("<ul><li>" * (level - depth))
        else:
            parts.append("</li></ul>" * (depth - level) + "</li><li>")
        depth = level
        parts.append(
            f'<a href="#{html.escape(entry.anchor)}">{html.escape(entry.title)}</a>'
        )
    parts.append("</li></ul>" * depth)
    parts.append("</nav>\n")
    return "".join(parts)


def document_html(guide: GuideContent, labels: GuideLabels) -> str:
    return (
        f'<!DOCTYPE html>\n<html lang="{guide.lang}">\n<head>\n'
        f'<meta charset="utf-8">\n<title>{html.escape(labels.cover_title)}</title>\n'
        "</head>\n<body>\n"
        + cover_html(labels)
        + toc_html(guide.toc, labels.toc_title)
        + guide.body_html
        + "</body>\n</html>\n"
    )


class LocalFileFetcher(URLFetcher):
    """Loads only local files under the root directory and data: URLs.

    The documentation is rendered offline: network access is refused, and
    so are paths that leave the root (e.g. via ../).
    """

    def __init__(self, root: str, **kwargs) -> None:
        super().__init__(allowed_protocols=("file", "data"), **kwargs)
        self._root = os.path.realpath(root)

    def fetch(self, url, headers=None):
        parts = urlsplit(url)
        if parts.scheme == "file":
            path = os.path.realpath(unquote(parts.path))
            if os.path.commonpath([path, self._root]) != self._root:
                raise ValueError(f"Path outside of {self._root}: {path}")
        response = super().fetch(url, headers)
        if response.content_type != "image/svg+xml":
            return response
        try:
            content = response.read()
        finally:
            response.close()
        return URLFetcherResponse(
            response.url, _prepare_svg(content), response.headers, response.status
        )


def _render(document: str, base_dir: str, out_path: str, extra_css: str) -> None:
    HTML(
        string=document,
        base_url=base_dir + os.sep,
        url_fetcher=LocalFileFetcher(base_dir),
    ).write_pdf(
        out_path,
        stylesheets=[CSS(filename=PRINT_CSS), CSS(string=extra_css)],
        optimize_images=True,
        dpi=150,
    )


def render_pdf(
    guide: GuideContent,
    labels: GuideLabels,
    base_dir: str,
    out_path: str,
    timeout: int,
) -> None:
    """Renders the guide in a child process, so that a hung render is stopped."""
    document = document_html(guide, labels)
    ctx = multiprocessing.get_context("fork")
    proc = ctx.Process(
        target=_render,
        args=(document, base_dir, out_path, running_header_css(labels)),
    )
    proc.start()
    proc.join(timeout)
    if proc.is_alive():
        proc.kill()
        proc.join()
        raise TimeoutError(f"PDF rendering exceeded {timeout} seconds")
    if proc.exitcode != 0:
        raise RuntimeError(f"PDF rendering failed with exit code {proc.exitcode}")
