#!/usr/bin/env python3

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

"""Builds the Deckhouse Platform PDF guides with WeasyPrint.

Inputs (relative to the working directory): main.yml, content/{lang}/,
embedded-modules/{lang}/modules/. Settings come from environment variables,
see the README of the documentation site.
"""

import logging
import os
import sys
from typing import List, Optional, Tuple

from pdf_builder.extract import build_guide_content
from pdf_builder.render import guide_labels, render_pdf

# Languages to build (order = PDF generation order).
SUPPORTED_LANGS: Tuple[str, ...] = ("ru", "en")

SIDEBAR_YAML = "main.yml"

# Upper bound for rendering one PDF, in seconds.
RENDER_TIMEOUT = int(os.environ.get("PDF_RENDER_TIMEOUT", "1800"))


def pdf_output_path_for_lang(base_pdf_path: str, lang: str) -> str:
    base, ext = os.path.splitext(base_pdf_path)
    return f"{base}_{lang}{ext or '.pdf'}"


def selected_pdf_langs() -> Tuple[str, ...]:
    """BUILD_LANG=ru|en restricts build to one language; unset means both."""
    build_lang = os.environ.get("BUILD_LANG", "").strip().lower()
    if not build_lang:
        return SUPPORTED_LANGS
    if build_lang not in SUPPORTED_LANGS:
        print(
            f"Error: BUILD_LANG must be one of {SUPPORTED_LANGS}, got '{build_lang}'.",
            file=sys.stderr,
        )
        sys.exit(2)
    return (build_lang,)


def _env_list(name: str) -> Optional[List[str]]:
    raw = os.environ.get(name, "").strip()
    return [s.strip() for s in raw.split(",") if s.strip()] or None


def main() -> None:
    logging.basicConfig(
        level=logging.WARNING, format="%(levelname)s %(name)s: %(message)s"
    )
    logging.getLogger("weasyprint.progress").setLevel(logging.INFO)

    base_pdf = os.environ.get("PDF_OUTPUT_PATH", "deckhouse-admin-guide.pdf")
    doc_version = os.environ.get("DOC_VERSION", "").strip()
    section_filter = os.environ.get("SECTION_FILTER", "").strip() or None
    exclude_sections = _env_list("EXCLUDE_SECTIONS")
    guide_titles = {
        "en": os.environ.get("GUIDE_TITLE_EN", "").strip() or "Administrator's guide",
        "ru": os.environ.get("GUIDE_TITLE_RU", "").strip()
        or "Руководство администратора",
    }
    base_dir = os.getcwd()

    for lang in selected_pdf_langs():
        print(f"Extracting HTML content ({lang})...")
        guide = build_guide_content(
            SIDEBAR_YAML,
            lang,
            section_filter=section_filter,
            exclude_sections=exclude_sections,
            include_embedded_modules=(section_filter is None),
        )
        print(f"Collected {len(guide.fragments)} fragments, {len(guide.toc)} TOC entries.")

        pdf_out = pdf_output_path_for_lang(base_pdf, lang)
        print(f"Generating PDF ({lang}) → {pdf_out}...")
        labels = guide_labels(lang, doc_version, guide_titles[lang])
        try:
            render_pdf(guide, labels, base_dir, pdf_out, timeout=RENDER_TIMEOUT)
        except (TimeoutError, RuntimeError) as e:
            print(f"Error: {e}", file=sys.stderr)
            sys.exit(1)
        if not os.path.isfile(pdf_out):
            print(f"Error: PDF was not created at {pdf_out!r}.", file=sys.stderr)
            sys.exit(1)
        print(f"PDF generated successfully: {pdf_out}")


if __name__ == "__main__":
    main()
