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

import unittest

from bs4 import BeautifulSoup

from pdf_builder.postprocess import postprocess_extracted_docs_soup


class PrintContentTest(unittest.TestCase):
    def test_text_heavy_tables_keep_identifiers_and_descriptions(self):
        cases = (
            ("ru", ("Компонент", "Описание"), (25, 75)),
            ("en", ("Component", "Description"), (25, 75)),
            ("ru", ("Имя определения", "Cluster-wide-ресурс", "Где используется",
                    "Режим подстановки значения по умолчанию"), (24, 22, 27, 27)),
            ("en", ("Definition name", "Cluster-wide resource", "Where it is used",
                    "Default assignment mode"), (24, 22, 27, 27)),
        )
        for lang, headers, widths in cases:
            with self.subTest(lang=lang, headers=headers):
                soup = BeautifulSoup(
                    '<table><tr>' + ''.join(f'<th>{h}</th>' for h in headers)
                    + '</tr><tr>' + ''.join(
                        '<td><code>.spec.storageClassName</code> Description</td>'
                        for _ in headers
                    ) + '</tr></table>',
                    'html.parser',
                )
                original_text = soup.get_text()
                postprocess_extracted_docs_soup(soup, lang)
                self.assertEqual(soup.get_text(), original_text)
                self.assertIn('pdf-table-columns', soup.table['class'])
                self.assertEqual(
                    [col['style'] for col in soup.table.colgroup.find_all('col')],
                    [f'width: {width}%;' for width in widths],
                )

    def test_other_tables_keep_their_layout(self):
        soup = BeautifulSoup(
            '<table><tr><th>Name</th><th>Value</th></tr>'
            '<tr><td>setting</td><td>enabled</td></tr></table>',
            'html.parser',
        )
        postprocess_extracted_docs_soup(soup, 'en')
        self.assertIsNone(soup.table.find('colgroup'))
        self.assertNotIn('pdf-table-columns', soup.table.get('class', []))

    def test_download_dialog_is_not_printed_or_added_to_toc(self):
        soup = BeautifulSoup(
            '<h1>Documentation</h1><a data-open-pdf-modal="">Download PDF</a>'
            '<div id="pdf-download-modal" style="display:none">'
            '<h3>Download PDF</h3></div><p>Guide content</p>',
            'html.parser',
        )
        postprocess_extracted_docs_soup(soup, 'en')
        self.assertNotIn('Download PDF', soup.get_text())
        self.assertIn('Guide content', soup.get_text())

    def test_unicode_statuses_keep_their_meaning(self):
        soup = BeautifulSoup(
            '<table><tr><td>applications</td><td>✅</td><td>❌</td></tr></table>',
            "html.parser",
        )
        postprocess_extracted_docs_soup(soup, "ru")
        self.assertEqual([c.get_text() for c in soup.find_all("td")],
                         ["applications", "✓", "✗"])

    def test_notes_are_printed_with_formatting_in_both_languages(self):
        for lang, message in (("ru", "Поддержка прекращена"),
                              ("en", "Support discontinued")):
            with self.subTest(lang=lang):
                soup = BeautifulSoup(
                    '<table class="supported_versions"><tr>'
                    '<td>Linux</td><td>10</td>'
                    '<td style="width: 170px; padding: 0 10px; '
                    'white-space: nowrap; text-align: center;">CE</td><td>'
                    f'<span data-tippy-content="&lt;b&gt;{message}&lt;/b&gt;'
                    '&lt;br&gt;&lt;ul&gt;&lt;li&gt;A &amp; B ✅&lt;/li&gt;&lt;/ul&gt;">'
                    '<svg><image href="/images/icons/note_v2.svg"/></svg>'
                    '</span></td></tr></table>',
                    "html.parser",
                )
                postprocess_extracted_docs_soup(soup, lang)
                cell = soup.find_all("td")[-1]
                self.assertEqual(cell.b.get_text(), message)
                self.assertEqual(cell.li.get_text(), "A & B ✓")
                self.assertIsNone(cell.find("svg"))
                self.assertIsNone(cell.find(attrs={"data-tippy-content": True}))
                self.assertEqual(soup.find_all("td")[2]["style"], "text-align: center")

    def test_supported_and_unsupported_svg_statuses_remain_distinct(self):
        soup = BeautifulSoup(
            '<table><tr><td><span><svg><image href="/images/icons/supported.svg"/>'
            '</svg></span></td><td><span data-tippy-content="Unavailable">'
            '<svg><image href="/images/icons/not_supported.svg"/></svg>'
            '</span></td></tr></table>',
            "html.parser",
        )
        postprocess_extracted_docs_soup(soup, "en")
        cells = soup.find_all("td")
        self.assertEqual(cells[0].get_text(), "✓")
        self.assertEqual(cells[1].get_text(" "), "✗ Unavailable")


if __name__ == "__main__":
    unittest.main()
