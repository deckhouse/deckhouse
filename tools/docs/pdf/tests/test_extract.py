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

from pdf_builder.extract import GuideContent


class GuideAnchorsTest(unittest.TestCase):
    def test_duplicate_heading_ids_get_distinct_toc_targets(self):
        soup = BeautifulSoup(
            '<h1 id="section">One</h1><h2 id="section">Two</h2>'
            '<h2 id="section-2">Three</h2><a href="#section">Link</a>',
            'html.parser',
        )
        guide = GuideContent('en')
        guide.add_page(soup)
        ids = [h['id'] for h in soup.find_all(['h1', 'h2'])]
        self.assertEqual(len(ids), len(set(ids)))
        self.assertEqual([e.anchor for e in guide.toc], ids)
        self.assertEqual(soup.a['href'], '#' + ids[0])

    def test_generated_ids_do_not_collide_with_existing_anchors(self):
        soup = BeautifulSoup(
            '<div id="toc-1"></div><h1>Title</h1>'
            '<svg><g id="icon"/><foreignObject><h2>SVG label</h2>'
            '</foreignObject><use href="#icon"/></svg>',
            'html.parser',
        )
        guide = GuideContent('en')
        guide.add_page(soup)
        self.assertEqual(soup.h1['id'], 'p1-toc-2')
        self.assertEqual(len(guide.toc), 1)
        self.assertEqual(soup.svg.g['id'], 'icon')
        self.assertEqual(soup.svg.use['href'], '#icon')


if __name__ == '__main__':
    unittest.main()
