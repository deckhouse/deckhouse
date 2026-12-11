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

"""Rewriting of resource paths in extracted HTML.

All paths are made relative to the builder working directory (/app), which is
the base URL of the rendered document.
"""

import re


def fix_image_paths(
    content: str, apply_special_path_rewrites: bool = True, lang: str = "ru"
) -> str:
    """Fixes image, stylesheet and other resource paths in an extracted page.

    For fragments already prefixed with embedded-modules/.../MODULE/images/, set
    apply_special_path_rewrites=False: special_paths uses a ``/images/`` alternative that
    would otherwise consume the slash after the module slug (…/log-shipper + /images/ →
    …/log-shippercontent/images/).
    """
    if not content:
        return content

    # --- Site-absolute /modules/ → embedded-modules tree
    mod_fs_prefix = f"embedded-modules/{lang}/modules/"
    content = re.sub(
        r'((?:src|href|xlink:href)\s*=\s*["\'])/modules/',
        rf"\1{mod_fs_prefix}",
        content,
        flags=re.IGNORECASE,
    )

    # --- Relative ../.../images/ from source pages are wrong once the page is merged
    # into a single document with base URL /app/. Normalize to content/images/.
    content = re.sub(
        r'((?:src|href|xlink:href)\s*=\s*)(["\'])(?:\.\./)+images/',
        r"\1\2content/images/",
        content,
        flags=re.IGNORECASE,
    )

    # --- ../assets/ and /assets/ → content/assets/
    content = re.sub(
        r'((?:src|href)\s*=\s*)(["\'])(?:\.\./)+assets/',
        r"\1\2content/assets/",
        content,
        flags=re.IGNORECASE,
    )
    content = re.sub(
        r'((?:src|href)\s*=\s*)(["\'])/assets/',
        r"\1\2content/assets/",
        content,
        flags=re.IGNORECASE,
    )

    # Dictionary for special paths: filename -> subdirectory
    special_paths = {
        # virtualization-platform
        'vd-immediate': 'virtualization-platform',
        'vd-wffc': 'virtualization-platform',
        'vm-lifecycle': 'virtualization-platform',
        'vm-corefraction': 'virtualization-platform',
        'placement-nodeselector': 'virtualization-platform',
        'placement-node-affinity': 'virtualization-platform',
        'placement-vm-affinity': 'virtualization-platform',
        'placement-vm-antiaffinity': 'virtualization-platform',
        'lb-nodeport': 'virtualization-platform',
        'lb-loadbalancer': 'virtualization-platform',
        'lb-ingress': 'virtualization-platform',
        'migration': 'virtualization-platform',
        'vm-restore-clone': 'virtualization-platform',
        'cases-vms': 'virtualization-platform',
        'cases-pods-and-vms': 'virtualization-platform',
        'cases.dkp': 'virtualization-platform',
        'arch': 'virtualization-platform',
        'vm': 'virtualization-platform',
        'vmclass-examples': 'virtualization-platform',
        'drain': 'virtualization-platform',
        'coldstandby': 'virtualization-platform',
        # istio
        'istio-architecture': 'istio',
        # cni-cilium
        'dsr': 'cni-cilium',
        'snat': 'cni-cilium',
        # storage/sds/node-configurator
        'sds-node-configurator-scenaries': 'storage/sds/node-configurator',
        # log-shipper
        'log_shipper_architecture': 'log-shipper',
        'log_shipper_distributed': 'log-shipper',
        'log_shipper_centralized': 'log-shipper',
        'log_shipper_stream': 'log-shipper',
        'log_shipper_pipeline': 'log-shipper',
        'grafana_cloud': 'log-shipper',
        # prometheus
        'prometheus_monitoring': 'prometheus',
        # operator-prometheus
        'targets': 'operator-prometheus',
        'pod': 'operator-prometheus',
        'servicemonitors': 'operator-prometheus',
        'rules': 'operator-prometheus',
        # stronghold
        'admin-guide-image1': 'stronghold',
        'admin-guide-image2': 'stronghold',
        'admin-guide-image3': 'stronghold',
        'admin-guide-image4': 'stronghold',
        'admin-guide-image5': 'stronghold',
        'image2.ru': 'stronghold',
        # upmeter
        'image1': 'upmeter',
        'image2': 'upmeter',
        # runtime-audit-engine
        'falco_daemonset': 'runtime-audit-engine',
        'falco_pod': 'runtime-audit-engine',
        'falco_shop': 'runtime-audit-engine',
        # user-authn
        'dex_login': 'user-authn',
        'kubeconfig_dex': 'user-authn',
    }

    # First, fix special paths (skip for embedded-module HTML: breaks …/MODULE/images/foo paths)
    if apply_special_path_rewrites:
        for img_name, subdir in special_paths.items():
            escaped_img_name = re.escape(img_name)
            escaped_subdir = re.escape(subdir)
            pattern = (
                r'(?<!content/images/'
                + escaped_subdir
                + r'/)(content/images/|images/|/images/)'
                + escaped_img_name
                + r'(\.ru)?(\.png|\.svg|\.jpg|\.jpeg|\.gif)'
            )
            replacement = f'content/images/{subdir}/{img_name}\\2\\3'
            content = re.sub(pattern, replacement, content)

    # Then fix general paths: /images/ -> content/images/
    content = re.sub(r'src="/images/', 'src="content/images/', content)
    content = re.sub(r'xlink:href="/images/', 'xlink:href="content/images/', content)
    content = re.sub(r'href="/images/', 'href="content/images/', content)

    # Fix relative paths: images/ or ./images/ -> content/images/ (main site content only)
    if apply_special_path_rewrites:
        content = re.sub(r'src="(?<!content/)images/', 'src="content/images/', content)
        content = re.sub(r'src="\./images/', 'src="content/images/', content)
        content = re.sub(r'xlink:href="(?<!content/)images/', 'xlink:href="content/images/', content)
        content = re.sub(r'xlink:href="\./images/', 'xlink:href="content/images/', content)
        content = re.sub(r'href="(?<!content/)images/', 'href="content/images/', content)
        content = re.sub(r'href="\./images/', 'href="content/images/', content)

        content = re.sub(r"src='/images/", "src='content/images/", content)
        content = re.sub(r"xlink:href='/images/", "xlink:href='content/images/", content)
        content = re.sub(r"href='/images/", "href='content/images/", content)
        content = re.sub(r"src='(?<!content/)images/", "src='content/images/", content)
        content = re.sub(r"src='\./images/", "src='content/images/", content)
        content = re.sub(r"xlink:href='(?<!content/)images/", "xlink:href='content/images/", content)
        content = re.sub(r"xlink:href='\./images/", "xlink:href='content/images/", content)
        content = re.sub(r"href='(?<!content/)images/", "href='content/images/", content)
        content = re.sub(r"href='\./images/", "href='content/images/", content)
    else:
        # Still rewrite absolute /images/ for single-quoted attributes
        content = re.sub(r"src='/images/", "src='content/images/", content)
        content = re.sub(r"xlink:href='/images/", "xlink:href='content/images/", content)
        content = re.sub(r"href='/images/", "href='content/images/", content)

    # Fix erroneous paths .content/images/ -> content/images/
    content = re.sub(r'\.content/images/', 'content/images/', content)

    # Fix paths for stronghold files: remove .ru from name if file doesn't exist
    # Files are named admin-guide-image*.png, not admin-guide-image*.ru.png
    content = re.sub(r'content/images/stronghold/(admin-guide-image\d+)\.ru\.png', r'content/images/stronghold/\1.png', content)
    # Also fix image2.ru.png -> image2.png (if image2.ru.png file doesn't exist)
    content = re.sub(r'content/images/stronghold/image2\.ru\.png', r'content/images/stronghold/image2.png', content)

    return content


def fix_embedded_module_relative_resource_paths(
    content: str, module_slug: str, lang: str = "ru"
) -> str:
    """Module pages use images/foo.svg relative to the module dir; merge file is at repo root."""
    if not content:
        return content
    prefix = f"embedded-modules/{lang}/modules/{module_slug}/"
    # src="images/..." or src="./images/..." (not http(s), /, embedded-modules/, content/)
    pat = re.compile(
        r'(\b(?:src|href|xlink:href)\s*=\s*)(["\'])((?:\./)?images/)',
        re.IGNORECASE,
    )

    def repl(m: re.Match[str]) -> str:
        return f"{m.group(1)}{m.group(2)}{prefix}{m.group(3)}"

    return pat.sub(repl, content)
