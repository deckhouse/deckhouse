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

import tempfile
import unittest
import xml.etree.ElementTree as ET
from pathlib import Path

from pdf_builder.render import LocalFileFetcher, _prepare_svg


class SvgResourceTest(unittest.TestCase):
    def test_only_empty_image_placeholders_are_removed(self):
        source = b'''<svg xmlns="http://www.w3.org/2000/svg"
          xmlns:xlink="http://www.w3.org/1999/xlink">
          <image id="empty"/><image href=" "/>
          <image id="modern" href="data:image/png;base64,dGVzdC12YWx1ZQ=="/>
          <image id="legacy" xlink:href="local.png"/>
          <text>Diagram label</text></svg>'''
        root = ET.fromstring(_prepare_svg(source))
        images = root.findall('{http://www.w3.org/2000/svg}image')
        self.assertEqual([image.get('id') for image in images], ['modern', 'legacy'])
        self.assertIn('Diagram label', ''.join(root.itertext()))

    def test_drawio_warning_does_not_hide_diagram_labels(self):
        source = b'''<svg xmlns="http://www.w3.org/2000/svg"
          xmlns:xlink="http://www.w3.org/1999/xlink">
          <switch><text>Prometheus</text></switch>
          <switch><g/><a xlink:href="https://www.drawio.com/doc/faq/svg-export-text-problems">
          <text>Text is not SVG - cannot display</text></a></switch></svg>'''
        root = ET.fromstring(_prepare_svg(source))
        self.assertIn('Prometheus', ''.join(root.itertext()))
        self.assertNotIn('cannot display', ''.join(root.itertext()))

    def test_invalid_svg_is_left_for_the_renderer_to_report(self):
        source = b'<svg><'
        self.assertEqual(_prepare_svg(source), source)

    def test_local_fetcher_cleans_svg_and_keeps_access_restrictions(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            svg = root / 'diagram.svg'
            svg.write_text('<svg xmlns="http://www.w3.org/2000/svg"><image/></svg>')
            fetcher = LocalFileFetcher(directory)
            response = fetcher.fetch(svg.as_uri())
            try:
                self.assertEqual(response.content_type, 'image/svg+xml')
                self.assertEqual(len(ET.fromstring(response.read())), 0)
            finally:
                response.close()
            with self.assertRaises(ValueError):
                fetcher.fetch((root.parent / 'outside.svg').as_uri())
            with self.assertRaises(ValueError):
                fetcher.fetch('https://example.com/image.svg')


if __name__ == '__main__':
    unittest.main()
