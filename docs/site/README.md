# Deckhouse documentation website

> This README is a work in progress. Some information may be incomplete or outdated.

This document describes the architecture of Deckhouse documentation and explains how to run the documentation website locally.

## Running the documentation site locally

### Requirements

- Clone this repository.
- Ensure that port `80` is available for binding.

### Running the documentation site (option 1: watch mode)

Runs documentation containers in a werf watch mode — documentation will rebuild on a new commit (on `make up`) or any changes (on `make dev`).

#### Starting the documentation site

To start the documentation site follow these steps:

1. Run documentation:

   ```shell
   cd docs/site
   make up
   ```

   By default, local Docker images store is used (no registry required).

   If you want to use a local Docker registry at `localhost:4999` instead, set `USE_LOCALHOST_REPO=1`.
   In that case, the registry is started automatically if it is not already running:

   ```shell
   cd docs/site
   USE_LOCALHOST_REPO=1 make up
   ```

   If you want to work with uncommitted files, use `make dev` instead of `make up`.

1. Open the Deckhouse Platform documentation in your browser at <http://localhost/products/kubernetes-platform/documentation/v1/>.

#### Stopping the documentation site

To stop the documentation site, cancel the running process and run the following command:

```shell
make down
```

This also stops and removes the local Docker registry if it was started.

### Running the documentation site with an external module

Use this mode to preview the documentation of a module repository together with the local portal, as the public site renders it.

1. Run the following command from `docs/site`:

   ```bash
   make external-module MODULE_PATH=/path/to/module
   ```

   `MODULE_PATH` is the module repository (with `module.yaml` and `docs/`), or a directory of module repositories: every one with a `module.yaml` is served.

1. Open the list of modules at <http://localhost/products/kubernetes-platform/documentation/v1/modules/> and go to the module.

The pages are rendered by docs-builder (the `builder` container) from the files of the repository, the same way the public site renders a published version: the module appears on the list of modules, its version menu and the versions dialog work, and the search covers its pages. Every module is served as the version `v0.0.0-local` of its stable channel, so its pages are available under `/modules/<module-name>/` and `/modules/<module-name>/v0.0.0-local/`.

If you edit files in the module repository, docs-builder renders the module anew within a few seconds: reload the page to see the change. The render takes the files a published module image carries:

- `docs/`;
- `module.yaml`;
- `oss.yaml`;
- `openapi/`;
- root-level YAML files in `crds/`.

#### Stopping the external module workflow

To stop the workflow, cancel the running process and then run:

```bash
make down
```

### Running the documentation site (option 2: just run containers)

Just runs documentation containers.

#### Starting the documentation site

To start the documentation site, open a terminal and follow these steps:

1. Run the following command in the repository root:

   ```shell
   make docs
   ```

1. Open the documentation site in your browser at <http://localhost/products/kubernetes-platform/documentation/v1/>.

If you cloned the Deckhouse repository and made uncommitted changes, trying to run the documentation site will result in an error from werf stating that the changes must be committed first.

To bypass that restriction and run the documentation site with uncommitted changes, run the following command:

```shell
make docs-dev
```

#### Stopping the documentation site

To stop the documentation site, cancel the running process and run the following command in the terminal:

```shell
make docs-down
```

## Verifying an external module build (module author workflow)

Use this mode from within an external module repository to check that its
`docs/` directory renders successfully with the Deckhouse Hugo template. The
check runs Hugo in Docker — no local Deckhouse clone or Hugo install is
required.

Requirements on the machine running the check:

- `bash`, `docker`, `yq` on `PATH`;
- `git` (only when the script has to fetch the Deckhouse repo itself);
- network access to `github.com` and `ghcr.io`.

Run from the module repository root:

```bash
curl -sSfL https://raw.githubusercontent.com/deckhouse/deckhouse/main/tools/docs/check-external-module.sh | bash -s -- --module-path .
```

Or download and invoke explicitly:

```bash
curl -sSfL https://raw.githubusercontent.com/deckhouse/deckhouse/main/tools/docs/check-external-module.sh -o /tmp/check-external-module.sh
bash /tmp/check-external-module.sh --module-path "$(pwd)" --channel alpha
```

Useful flags: `--channel`, `--version`, `--output <dir>`, `--keep`,
`--deckhouse-repo <path>` (reuse a local checkout), `--deckhouse-ref <ref>`.
Run `check-external-module.sh --help` for the full list.

GitHub Actions example:

```yaml
jobs:
  docs:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - name: Install yq
        run: sudo snap install yq
      - name: Fetch Deckhouse docs checker
        run: |
          curl -sSfL https://raw.githubusercontent.com/deckhouse/deckhouse/main/tools/docs/check-external-module.sh \
            -o /tmp/check-external-module.sh
          chmod +x /tmp/check-external-module.sh
      - name: Verify module docs build
        run: /tmp/check-external-module.sh --module-path "$(pwd)"
```

## Architecture (WIP)

> [!NOTE]
> Architecture has been updated. This section is a work in progress. Some information may be incomplete or outdated.

The Deckhouse website consists of the following parts:

- **Main website**. Includes all sections except those specifically described below.
- **Non-versioned documentation**. Includes the following sections:

  - `/products/kubernetes-platform/gs/`
  - `/assets/`
  - `/images/`
  - `/presentations/`
  - `/products/virtualization-platform/documentation/`
  - `/products/virtualization-platform/gs/`
  - `/products/virtualization-platform/reference/`
  
  The content is generated using Jekyll from the `docs/site` directory.
  
- **Versioned documentation**. Includes the following sections:
  
  - `/products/kubernetes-platform/documentation/`

  The content is generated using Jekyll from the `docs/documentation` directory.
  Contains documentation for Deckhouse Platform and built-in modules.

- **Documentation for Deckhouse Platform modules**. Includes the following sections:

  - `/modules/`

  The content is generated using Hugo:
  
  - Project files for Hugo are located in the `docs/site/backends/docs-builder-template` directory.
  - The documentation builder (written in Go) is located in the `docs/site/backends/docs-builder` directory.

### Structure of the Jekyll-based projects

> Some information is outdated.

The project uses [werf](https://werf.io) to build and deploy documentation.

Things to note:

- The `_tools` directory contains scripts used for building the documentation.
  `_tools/islandkit` renders the site header at build time, see [Site header](#site-header).
- The `_assets` directory stores assets (styles and scripts), which are used by Jekyll Asset Pipeline plugin.
  Assets are compiled and minified into the `/assets` directory (absolute path) and include a digest in their path.
  If you don't need a digest in the path, use the `/css` or `/js` directory instead.
  In this case, assets will be processed by Jekyll as usual.
  
  Example of including JavaScript assets:

  ```liquid
  <script type="text/javascript" src="
  {%- javascript_asset_tag jquery %}
  - _assets/js/jquery.min.js
  - _assets/js/jquery.cookie.min.js
  {% endjavascript_asset_tag -%}
  "></script>
  ```

  Example of including CSS assets:

  ```liquid
  <link href='
  {%- css_asset_tag fonts %}
  - _assets/css/font-awesome.min.css
  - _assets/css/fonts.css
  {% endcss_asset_tag -%}
  ' rel='stylesheet' type='text/css' crossorigin="anonymous" />
  ```

- If you need to include assets and use a relative link, use the following syntax:

  ```liquid
  {% capture asset_url %}{%- css_asset_tag supported_versions %}[_assets/css/supported_versions.css]{% endcss_asset_tag %}{% endcapture %}
  <link rel="stylesheet" type="text/css" href='{{ asset_url | strip_newlines  | true_relative_url }}' />
  ```

### Dependencies

- Jekyll 4+
- [Jekyll Asset Pipeline](https://github.com/matthodan/jekyll-asset-pipeline)
- [Jekyll Regex Replace](https://github.com/joshdavenport/jekyll-regex-replace)
- [Jekyll Include Plugin](https://github.com/flant/jekyll_include_plugin)

### Jekyll data

> Some information is outdated.

Some data is stored in the `_data` directory of the Jekyll project,
while other data is generated from the repo by the scripts or Jekyll hooks.
Below are some data structures used in the Jekyll projects.

- (documentation) `site.data.bundles.raw.[<EDITION>]`. Added in `werf.yaml` to build the followings data in `docs/documentation/_plugins/custom_hooks.rb`:
  - `site.data.bundles.byModule`: A list of bundles for each module. Example:

    ```json
    {
      "node-local-dns": {
        "Default": "true"
      },
      "admission-policy-engine": {
        "Default": "true",
        "Managed": "true"
      }
    }
    ```

  - `site.data.bundles.bundleNames`: A list of available bundles. Example: `["Default", "Managed", "Minimal"]`.
  - `site.data.bundles.bundleModules`: A list of modules for each bundle. Example:

    ```json
    {
      "Default": [
        "node-local-dns",
        "admission-policy-engine"
      ],
      "Managed": [
        "admission-policy-engine",
        "cert-manager"
      ],
      "Minimal": [
        "deckhouse"
      ]
    }
    ```

- `site.data.modules.internal`: A list of embedded modules with the following structure:

  ```text
  {
    "module-name": {
      "path": "A path to the documentation on the site",  <-- null, if the module doesn't have documentation
      "editionMinimumAvailable": "<EDITION>" <-- the "smallest" edition, where module is available. It is computed from the repo folder structure. **Don't use it in logic.**
    }
  }
  ```

  The data is generated by the `docs/documentation/_tools/modules_list.sh` script.
  
  Example:
  
  ```json
  {
    "admission-policy-engine": {
      "path": "modules/admission-policy-engine/",
      "editionMinimumAvailable": "ce"
    },
    "chrony": {
      "path": "modules/chrony/",
      "editionMinimumAvailable": "ce"
    },
    "cloud-provider-dynamix": {
      "path": "modules/cloud-provider-dynamix/",
      "editionMinimumAvailable": "ee"
    },
    "node-local-dns": {
      "path": "modules/node-local-dns/",
      "editionMinimumAvailable": "be"
    }
  }
  ```

- `site.data.modules.all`: A list of all modules.

  The data is defined by `docs/documentation/werf-web.inc.yaml`.
  
  - `editionFullyAvailable`: A list of editions where the module available without restrictions. Used for overriding computed values. Takes precedence over `excludeModules` and `includeModules` from the `site.data.editions` file (see below). The `editionFullyAvailable` for a module can be set in the `docs/documentation/_data/modules/modules-addition.json` file. It's recommended that you don't use it in logic (but you can use it for adding editions to the module).
  - `editionsWithRestrictions`: A list of editions where the module is available with restrictions. Used for overriding computed values. Takes precedence over `excludeModules` and `includeModules` from the `site.data.editions` file (see below). Takes precedence over `editionFullyAvailable`. The `editionsWithRestrictions` for a module can be set in the `docs/documentation/_data/modules/modules-addition.json` file.
  - `editions`: A list of editions where the module is available **with or without** restrictions.
  - `extensions`: A list of extensions (see `extensions` in `docs/site/backends/docs-builder-template/data/helpers.yaml`) the module is included in **with or without** restrictions. Used by the `Extension` filter on the modules list page and by the extensions alert on the module page.
  - `extensionsWithRestrictions`: A list of extensions where the module is included with restrictions (a subset of `extensions`). Doesn't affect filtering.
  - `extensionsWithRestrictionsComments`: Comments for the restrictions, `all` or `<extension-id>` → `{en, ru}`. Shown as a tooltip in the extensions alert on the module page.

  The `extensions*` fields for **embedded** modules are set in the `docs/documentation/_data/modules/embedded_modules_extensions.json` file (the same structure, `<module-kebab-name>` → `{extensions, extensionsWithRestrictions, extensionsWithRestrictionsComments}`). The file is merged into `embedded_modules.json` by the `d8-docs-artifacts` stage (see `docs/site/werf-docs-builder.inc.yaml`), similar to `embedded_modules_tags.json`, and is read directly by the Jekyll documentation build (`module-extensions.liquid`).
  
  ```text
  {
    "<module-kebab-name>": {
    "editionMinimumAvailable": "<EDITION>",  <-- the "smallest" edition according to the edition weight (_data/modules/editions-weight.yml) where a module is available. It is computed from the module folder of the repo (_tools/modules_list.sh), can be specified in the `_data/modules/modules-addition.json`. **Don't use it in logic.** Use editions array instead.
    "editions": [],  <-- a list of editions where the module is available with or without restrictions
    "external": "true|false", <-- Optional, true if the module is installed from the modulesource
    "path": "modules/<module-kebab-name>/",  <-- Optional, path to the module documentation on the site.
    "editionsWithRestrictions": [ <-- editions where the module is available with restrictions
      "se",
      "se-plus",
      "cse-lite"
    ],
    "editionsWithRestrictionsComments": { <-- comments for restrictions. `all` - for all editions
      "all": {
        "en": "Restriction on working with BGP",
        "ru": "Restriction on working with BGP"
      }
    },
    "editionFullyAvailable": [ <-- a list of editions, where the module is available without restrictions. Used for overriding computed values.
      "be",
      "se",
      "se-plus"
    ],  
    "extensions": [ <-- extensions the module is included in (with or without restrictions), ids from data/helpers.yaml
      "storage",
      "advanced_storage"
    ],
    "extensionsWithRestrictions": [ <-- extensions where the module is included with restrictions
      "advanced_storage"
    ],
    "extensionsWithRestrictionsComments": { <-- comments for restrictions. `all` - for all extensions
      "advanced_storage": {
        "en": "Local volumes only",
        "ru": "Только локальные тома"
      }
    },
    "parameters-ee": {  <-- deprecated. A list of parameters for EE
      "some uniq key name": {
        "linkAnchor": "securitypolicy-v1alpha1-spec-policies-verifyimagesignatures",  <-- anchor to the CRD field
        "resourceType": "crd",
        "title": "SecurityPolicy: verifyImageSignatures"
      }
    }
  }
  ```

- `site.data.editions`

  - `docs/documentation/_data/modules/editions-addition.json`: Merged with the data from the `/editions.yaml` file.
  - Each edition in the file can include both `excludeModules` and `includeModules` filters. In this case, the module will be added to the edition if its name is in `includeModules` and not in `excludeModules`.
  - `docs/documentation/_data/modules/modules-addition.json`
  
  ```json
  {
    "ce": {
      "name": "Open/CE",
      "versionMapFile": "candi/version_map.yml",
      "modulesDir": "modules",
      "terraformProviders": [
        "aws",
        "azure",
        "gcp",
        "yandex"
      ],
      "skipFixingImports": true,
      "buildIncludes": {
        "skipCandi": true,
        "skipModules": true
      }
    },
    "be": {
      "name": "BE",
      "versionMapFile": "ee/be/candi/version_map.yml",
      "modulesDir": "ee/be/modules",
      "excludeModules": [
        "openvpn",
        ...,
        "csi-nfs"
      ]
    },
    "se": {
      "name": "SE",
      "modulesDir": "ee/se/modules",
      "excludeModules": [
        "dashboard"
      ]
    },
    "se-plus": {
      "name": "SE+",
      "modulesDir": "ee/se-plus/modules",
      "terraformProviders": [
        "vsphere",
        "ovirt"
      ],
      "excludeModules": [
        "cloud-provider-dynamix",
        ...,
        "virtualization"
      ],
      "languages": [
        "ru"
      ],
      "includeModules": [
        "cloud-provider-vsphere",
        "cloud-provider-zvirt"
      ]
    },
    "ee": {
      "name": "Ultimate/EE",
      "modulesDir": "ee/modules",
      "terraformProviders": [
        "huaweicloud"
      ]
    },
    "fe": {
      "name": "FE",
      "modulesDir": "ee/fe/modules"
    },
    "cse-lite": {
      "name": "CSE Lite",
      "languages": [
        "ru"
      ],
      "excludeModules": [
        "basic-auth",
        ...,
        "virtualization"
      ]
    },
    "cse-pro": {
      "name": "CSE Pro",
      "languages": [
        "ru"
      ],
      "excludeModules": [
        "basic-auth",
        ...,
        "virtualization"
      ]
    }
  }
  ```

## Site header

The header of every documentation page is the `site-header` component of the islandKit library (Vue, the `@web/islandkit` package), and its look comes from the `@web/deckhouse-islands` package, shared with the WordPress site. Both are published to the private npm registry on fox (the `web/npm-components` project). It is a content island: its markup must be in the server response, so it is not assembled by a script after load. Instead, the same Vue component that runs in the browser renders the fragments at build time through Vue's server renderer.

The header is rendered once per product and language and published as a static include. nginx inserts it with SSI into the Jekyll pages, the Hugo pages of the modules library and the documentation served inside a cluster.

### Build

The `islandkit-artifact` stage (`werf-islandkit.inc.yaml`, included from `werf-web-frontend.inc.yaml`) installs `@web/islandkit`, `@web/deckhouse-islands`, `vue` and `@vue/server-renderer` with exactly pinned versions, runs `_tools/islandkit/render-header.mjs` and passes four things to the site build:

| Path | Content |
| --- | --- |
| `_includes/_generated/header-<product>-<lang>.html` | the rendered fragments, one per product and language |
| `_data/islandkit_header.json` | the index of the fragments: the product codes and the asset version that `head-site.html` links |
| `assets/islandkit/<version>/` | the self-contained JS and CSS bundle of the library |
| `_sass/deckhouse-islands/` | the Sass of the header styles package, used by `_sass/components/_islandkit-package.scss` |

These paths are not committed: they are in `.gitignore`, and `werf-web-frontend.inc.yaml` excludes them from `git.add` so that locally rendered copies cannot override what the stage built. The only generated files in the repository are the [islandKit snapshot](#build-without-a-token).

The stage reads the menu from the same source as Jekyll: in production environments from `site-external-artifacts` (the API data), otherwise from `_data/topnav.json` and `_data/topnav-l2-products.json` in the repository.

To update the header, change `islandkit` in `_tools/islandkit/versions.json` (the two packages share one version) and rebuild. `vue` is pinned separately there and has to stay within the `peerDependencies` of the library. Update the [islandKit snapshot](#build-without-a-token) in the same change: a pipeline build of the site fails while the snapshot is of another version.

#### Access to the registry

The registry is private. In a pipeline the stage uses the job's `CI_JOB_TOKEN`: the `deckhouse/deckhouse` project is on the job-token allowlist of the registry's project. The token is a werf secret, so it never reaches an image layer (`.werf/defines/npm-private-registry.tmpl`).

A local build (`make docs`, `make docs-dev`, `make up`, `make dev`) with the current header needs the registry's shared read-only token: a deploy token of the `npm-components` project with the `read_package_registry` scope (ask its maintainers for the value; no access to the project itself is needed):

```shell
export FOX_NPM_TOKEN=<token>
```

The Makefiles pass it to werf as `CI_JOB_TOKEN`. The stage is cached, so the token is needed when the stage is rebuilt: on the first build, after the versions change, or when its inputs (the header data, `_config.yml`, `_data/i18n.yaml`) change.

#### Build without a token

To edit pages, the token is not needed. When neither `FOX_NPM_TOKEN` nor `CI_JOB_TOKEN` is set, the Makefiles set `DOCS_ISLANDKIT_SNAPSHOT=1`, and the islandKit stage takes its output (for now, the header) from the snapshot in `_tools/islandkit/snapshot` instead of the registry. The build log says so, names the version of the snapshot and warns when it is not the pinned one. A pipeline build of the site checks that the snapshot is of the pinned version, so in the main branch it is. It can still be older than the menu and the header data in the repository, and a branch that changes the pin may build locally before its snapshot is updated, so do not use this mode to work on the header itself.

The snapshot holds only what the site publishes anyway, and no source of the private packages:

| Path | Content |
| --- | --- |
| `site/_generated/`, `site/islandkit_header.json` | the fragments of the site and their index |
| `module/<EDITION>/`, `module/islandkit_header.json` | the fragments of the documentation module, one directory per edition from `editions.yaml`, and their index |
| `assets/<version>/` | the JS and CSS bundle of the library |
| `styles/` | the compiled CSS of `_sass/components/_islandkit-package.scss`, and empty mixins that stand in for the Sass of the styles package |

A build of the `documentation` module from the root of the repository takes the snapshot the same way, by the edition of the build:

```shell
DOCS_ISLANDKIT_SNAPSHOT=1 make build FOCUS=documentation/web
```

To update the snapshot, run the following command and commit the result. It needs node and `FOX_NPM_TOKEN`. Without the token npm has to find the `@web` packages through `~/.npmrc`, as in [Rendering locally](#rendering-locally).

```shell
cd docs/site
FOX_NPM_TOKEN=<token> make islandkit-snapshot
```

Pipelines never set `DOCS_ISLANDKIT_SNAPSHOT`: every published build renders the islands from the registry.

### Templates and data

- `_includes/header.html` and `_includes/header_ru.html` are the entry points of the layouts. They pick the fragment by `page.product_code`; a product without a fragment gets the Deckhouse Platform header.
- `_data/header-products.json` holds the "Products" mega menu, `_data/header-solutions.json` holds the "Solutions" cards of the Russian header, which sit in the Deckhouse Platform product row after "Extensions" (the feed's `/solutions/` entry gets them as children, or the entry is inserted when the feed lacks it).
- `_data/i18n.yaml` holds the interface strings of the header and of the mobile table of contents.
- `_sass/components/_islandkit-package.scss` is the only file that includes the mixins of the styles package: the islandKit snapshot compiles it ahead of time. Styles of the documentation itself go to `_sass/components/_islandkit-header.scss`.
- The header has the design of the WordPress site in both languages. Its `--ik-*` variables come from the `@web/deckhouse-islands` package: `_sass/components/_islandkit-package.scss` includes its mixins with the scopes of this site (English — `.header` without `.header--ik-ru`, Russian — `.header--ik-ru`), and `_sass/components/_islandkit-header.scss` keeps only what belongs to the documentation: the frame of the Russian header and the section tree in the collapsed second row. A change of the look is made in the package and arrives with a new version. The Russian header is the same island with other data and variable values, not other markup.
- `images/header/` holds the wordmark, the product icons and the lockups of the second row.
- `assets/js/islandkit-doc-tree.js` fills the section tree in the second row of the Russian header.
- The header has no language link in either language: the English one is in the footer, where `assets/js/language-switch.js` puts the address of the current page into it.

The island highlights the current section by the page address, so the layouts contain no script for it.

### Documentation inside a cluster

The documentation module (`modules/810-documentation`, `site.mode: module`) is another site with the same island: its menu is `modules/810-documentation/images/web/documentation/_data/topnav.yml`, the links carry the language prefix, some items exist only in some editions, and there are no products, buttons or second row.

The same `werf-islandkit.inc.yaml`, included from `modules/810-documentation/images/web/werf.inc.yaml`, builds the `documentation/web/islandkit-artifact` image for the edition of the build. It renders `_includes/_generated/header-module-<lang>.html`, which `werf-documentation-static.inc.yaml` and `werf-modules-static.inc.yaml` import, and `header.html` and `header_ru.html` include it when `site.mode == "module"`.

### Rendering locally

Usually a rebuild is enough. To look at the fragments without a build:

```shell
cd docs/site
npm install --no-save @web/islandkit@<version> @web/deckhouse-islands@<version> vue@3 @vue/server-renderer@3
node _tools/islandkit/render-header.mjs
```

npm finds the `@web` packages through `~/.npmrc` (the registry address and `FOX_NPM_TOKEN`, see the README of the `npm-components` repository). `--islandkit <path to packages/islandkit of an npm-components checkout>` renders an unreleased build of the library, with the styles from `packages/deckhouse-islands` next to it; the asset directory then gets the `-dev` suffix so that it does not take the address of a published version. `--mode module --menu <topnav.yml> --edition <EDITION>` renders the header of the documentation module. See `_tools/islandkit/README.md` for details.

## Link rewriting in HTML output

The documentation site has two build pipelines — Jekyll for the main portal (`docs/documentation`) and Hugo for the external modules docs builder (`docs/site/backends/docs-builder-template`). Both have the same link-rewriting feature with matching config keys and semantics; the only difference is how a link is marked as "do not touch" (see Behavior).

### Jekyll implementation

The plugin at `docs/documentation/_plugins/link_rewrite.rb` post-processes the generated HTML and rewrites `<a href>` links according to the rules from `_config.yml`. It runs on `:post_render` for both `:documents` and `:pages`, edits `<a>` tags in the output via a regex (the rest of the HTML is preserved byte-for-byte), and only touches files with `.html` output — `sitemap.xml`, `search.json` and other artifacts are ignored.

Configuration in `docs/documentation/_config.yml`:

```yaml
# Link rewriting in generated HTML (see _plugins/link_rewrite.rb).
# When enabled, an <a href="..."> whose host is not in whitelistHosts (and is
# not a subdomain of a listed host) is unwrapped — the tag is dropped, the link
# text stays. Per-link opt-out: <a data-keep-link="true">.
linkRewriteEnable: true
linkRewrite:
  whitelistHosts:
    - deckhouse.ru
    - deckhouse.io
    - flant.com
    - flant.ru
  # Ruby regexp syntax; use \1, \2 for capture groups in the replacement.
  replace:
    - from: '^https?://old\.example\.com/(.*)$'
      to:   'https://new.example.com/\1'
  # Regex patterns for explicit removal (Ruby regexp syntax).
  remove:
    - '^https?://internal\.example\.com/.*$'
```

### Hugo implementation

Hugo has no hook to post-process a page's final HTML (render hooks fire only for Markdown-originated elements). So the logic lives in a shared partial that both the Markdown render hook and the HTML templates call:

- `layouts/_partials/helpers/rewrite-href.html` — the decision logic (replace → remove → whitelist). Takes `{href, keep}`, returns `{strip, href}` via `return`. This is the single source of truth, mirroring the Jekyll plugin.
- `layouts/_partials/helpers/rewrite-link.html` — a thin formatter over the decision helper. Takes `{href, inner, attrs, keep}` and emits either the `<a>` tag or the bare link text.
- `layouts/_markup/render-link.html` — the Markdown link render hook; delegates to `rewrite-link` (covers Markdown links, including auto-linked bare URLs from `linkify: true`).

Unlike Jekyll — which post-processes the whole HTML output and therefore catches every `<a>` automatically — the Hugo side only rewrites links that are routed through the helper. Markdown links are covered by the render hook. Links emitted directly by HTML templates must call the helper explicitly; the ones that can carry external or rule-targetable URLs already do:

- `layouts/_partials/related-links.html` (external "see also" links)
- `layouts/_partials/module-oss.html` (upstream/source links)
- `layouts/_partials/module-requirements.html` (cross-doc links, incl. the architecture link caught by `remove`)

Pure-UI anchors (`href="#"`, `href="javascript:void(0)"`, tab toggles, anchorjs icons) and internal structural navigation (`sidebar`, version dropdown) are intentionally left as raw `<a>`: they are relative or non-navigational, so the rewriter would be a no-op on them anyway. **When adding a new template link that may point outside the module docs, render it through `helpers/rewrite-link` (or `helpers/rewrite-href`) instead of a raw `<a>`.**

Configuration in `config/_default/hugo.yaml` under `params`:

```yaml
params:
  linkRewriteEnable: true
  linkRewrite:
    whitelistHosts:
      - deckhouse.ru
      - deckhouse.io
      - flant.com
      - flant.ru
    # Go regexp syntax (RE2); use $1, $2 for capture groups in the replacement.
    replace:
      - from: '^https?://old\.example\.com/(.*)$'
        to: 'https://new.example.com/$1'
    # Regex patterns for explicit removal (Go RE2 syntax).
    remove:
      - '^.*/products/kubernetes-platform/documentation/architecture/.*$'
```

### Per-link opt-out

To keep a specific link even if its host is not in `whitelistHosts`, mark it in the Markdown source. The syntax differs between the two pipelines — Hugo/goldmark does not accept inline Kramdown-style attributes on links (`{:data-keep-link="true"}` in a Hugo source silently becomes plain text after the closing paren), so the Hugo hook uses the link title as the marker instead.

**Jekyll** — Kramdown IAL, `data-keep-link` attribute:

```markdown
[text](https://github.com/foo){:data-keep-link="true"}
```

Renders to `<a href="https://github.com/foo" data-keep-link="true">text</a>`. The plugin skips any `<a>` element that has the `data-keep-link` attribute (its value does not matter).

**Hugo** — Markdown link title equal to the literal string `keep-link`:

```markdown
[text](https://github.com/foo "keep-link")
```

Renders to `<a href="https://github.com/foo">text</a>`. The `keep-link` marker is consumed by the hook and is **not** emitted as a `title` attribute (no browser tooltip). Any other title value is passed through as usual — `[t](https://deckhouse.io "hover text")` → `<a href="https://deckhouse.io" title="hover text">t</a>`. Comparison is exact and case-sensitive: only the literal string `keep-link` works.

The opt-out short-circuits the whole pipeline: a marked link is not touched by `replace`, `remove`, or the whitelist check. This matters for relative links too — if a link would otherwise be caught by a `remove` pattern, mark it to keep it.

### Behavior (shared)

Pipeline for every `<a href>`, in order:

1. **Opt-out** — if the link is marked (`data-keep-link` in Jekyll, `title="keep-link"` in Hugo), the whole pipeline is short-circuited.
2. **`replace`** — applied to **every** link, relative or absolute, and applied **iteratively**: the first matching rule rewrites the href, then the scan restarts from the top, repeating until a full pass changes nothing. This lets rules chain (rule A's output feeds rule B). A rule may also rewrite an absolute URL into a relative one (e.g. `https://deckhouse.ru/documentation/v1/foo.html` → `/reference/api/foo.html`) — the result then skips the whitelist check. Loop protection: a hard cap of 5 passes plus cycle detection (a repeated href value) guarantee termination; if the rules do not converge (e.g. `a → aa` or an `x → y`, `y → x` ping-pong), a build-log warning is emitted and the last value is kept. Keep rules non-overlapping to avoid this.
3. **`remove`** — a list of regex patterns matched against the (possibly rewritten) href. If any pattern matches, the `<a>` tag is unwrapped (text stays). Works on relative and absolute links alike. Use this when you want to strip a specific link that would otherwise not be caught by the whitelist rule — for instance, a relative link that points to a page you don't ship.
4. **`whitelistHosts`** — applied only to absolute http(s) URLs. If the host (or one of its parent domains) is listed, the link is kept as is; otherwise the `<a>` tag is unwrapped.

Additional behavior:

- Unwrapping means the `<a>` tag is dropped but the link text (with any inline formatting like `<b>`, `<code>`) stays in place.
- Host matching is case-insensitive. An entry in `whitelistHosts` matches the host itself and any of its subdomains — e.g. `deckhouse.ru` matches `deckhouse.ru`, `www.deckhouse.ru`, `registry.deckhouse.ru`.
- Per-link opt-outs (see the section above) short-circuit the whole pipeline — a marked link is never touched by `replace` or the whitelist check.
- `linkRewriteEnable: false` (or the key being absent) disables the feature entirely — the HTML is left untouched.
- Regex flavour differs between the two implementations: Jekyll uses Ruby regexp (backrefs `\1`, `\2`), Hugo uses Go RE2 (`$1`, `$2`, no backreferences in patterns). Keep patterns simple to avoid divergence between the two configs.

## Glossary

The glossary is a single page of the Deckhouse Platform documentation (`/products/kubernetes-platform/documentation/v1/glossary.html`) with one section per term. Any documentation page can link to a term; the link gets a tooltip with the short definition, and a click leads to the term on the glossary page. The same mechanism works for the Deckhouse Platform documentation, embedded modules and external modules (Hugo), because all of them share `docs/site/_includes/head-site.html`.

### Term files

Terms live in the Jekyll collection `docs/documentation/_glossary/`: one Markdown file per term and language, `<id>.md` (English) and `<id>_RU.md` (Russian). The file name is the term id: latin kebab-case, never renamed (it is the anchor other pages link to). Front matter has three fields, body is the full description in Markdown:

```yaml
---
title: Project
description: A mechanism for isolating and managing workloads in Deckhouse Platform.
lang: en
---

Projects provide isolation and are compatible with Kubernetes [namespaces](glossary.html#namespace).
```

- `description` is the short definition shown in the tooltip: one or two sentences of inline Markdown. Inline code, emphasis and links are allowed, block elements (lists, headings, code blocks) are not. Links inside it must be `glossary.html#<id>` or a path from the documentation root (the tooltip script resolves them against the glossary page), never a path relative to another page.
- The body is rendered on the glossary page after the short definition. Link to other terms as `glossary.html#<id>`, to other pages of the Deckhouse Platform documentation by their path from the documentation root (`admin/multitenancy.html`).
- Keep the English and Russian files of a term in the same change.

### How to link to a term

Use an ordinary Markdown link to the glossary page with the term id as the anchor. The link text is any form of the word. There is no language segment in the path: the site picks the language by domain, and the in-cluster documentation module adds `/<lang>/` by its link rewriting rules.

| From | Link |
| --- | --- |
| A Deckhouse Platform documentation page (`docs/documentation/pages/**`) | relative path to the documentation root, for example `[projects](../../../glossary.html#project)` from `pages/admin/configuration/access/` |
| An embedded module (`modules/*/docs`, `ee/**/docs`) or an external module | `[projects](/products/kubernetes-platform/documentation/v1/glossary.html#project)` |
| A CRD or OpenAPI description (`crds/*.yaml`, `openapi/*.yaml`, `doc-ru-*.yaml`) | the same absolute link inside the Markdown of `description` |
| The body of another term (`_glossary/*.md`) | `[namespace](glossary.html#namespace)` |

### Rendering

- `docs/documentation/pages/GLOSSARY.md` and `GLOSSARY_RU.md` render the page with `_includes/glossary.liquid`: terms sorted by title, `<h2 id="<id>">` per term, then `description` and the body.
- `docs/documentation/glossary.json` and `glossary-ru.json` publish `{ "<id>": {"title", "description"} }` with `_includes/glossary-json.liquid`; `description` is the inline Markdown rendered to HTML without the wrapping paragraph; full descriptions are not included, so the file stays small.
- `docs/site/assets/js/glossary.js` (loaded from `head-site.html`) finds links inside `.post-content` whose path ends with `/glossary.html` and has an anchor, adds the `glossary-term` class and, on the first hover or focus (or when the browser is idle after load), fetches the JSON next to the glossary page once and creates interactive tippy tooltips (links inside a tooltip are clickable, relative ones are resolved against the glossary page). Pages without glossary links make no request. The style of `.glossary-term` is in `docs/site/_sass/components/common/_tooltip.scss`.

### Linking terms automatically

Links to glossary terms on the pages under `docs/documentation/pages` are placed by a script, not by hand:

```bash
make docs-glossary-link           # report: what would be linked, per page and per term
make docs-glossary-link APPLY=1   # write the links
```

The rules the script follows:

- A term is linked at its first mention in a second-level section (the text before the first H2 counts as a section). In later sections it is linked again only if the previous link to the same term is more than 60 lines above, so short pages get one link per term and long pages get a link where the reader has scrolled past the previous one.
- Headings, code blocks (fenced, also inside lists), inline code, existing links, Liquid tags, HTML tags, block-level HTML elements and names in «quotes» (UI elements) are never changed.
- A term that is already linked in a section is skipped, so the script can be re-run at any time: it only adds links to new or changed text and never removes any. Review the diff before committing: the patterns match word forms, not meaning.

Two options of the script itself help to check a term before writing anything:

```bash
python3 tools/docs/glossary/link_terms.py --pages docs/documentation/pages/admin/configuration/update   # one directory only
python3 tools/docs/glossary/link_terms.py --context project,edition                                      # every match of these terms with context
```

### Term patterns (`term-patterns.yaml`)

The script cannot find terms by their titles alone: Russian words change their endings («канал обновлений», «каналу обновлений», «каналов обновлений»), some terms have several spellings, and some words mean the Deckhouse Platform concept only in part of the documentation. `tools/docs/glossary/term-patterns.yaml` describes, for every term id from `_glossary/`, what to look for and where:

```yaml
skip:          # terms that exist in the glossary but are too generic to link automatically
  - cluster
  - system
terms:
  release-channel:
    en: ['release channels?']
    ru: ['канал\w{0,3} обновлени[йя]']
  project:
    paths: ['user/', 'admin/configuration/multitenancy', 'admin/configuration/access']
    en: ['projects?']
    ru: ['проект(а|у|ом|е|ы|ов|ам|ами|ах)?']
  alb:
    paths: ['admin/configuration/network']
    en: ['(?-i:ALB)']
    ru: ['(?-i:ALB)']
```

- `en` and `ru` are Python regular expressions, matched case-insensitively with word boundaries added around them; the matched text becomes the link text, so endings are kept. Use `(?-i:...)` for tokens that must keep their case (acronyms, `CloudEphemeral`).
- `paths` restricts a term to pages whose path, relative to `docs/documentation/pages`, starts with one of the prefixes. Use it when the word means something else elsewhere: `project` is not linked on cloud provider or Argo CD pages, `ALB` is not linked where it means the AWS load balancer.
- `skip` lists glossary terms that are not linked automatically because they appear on almost every page (`api`, `cluster`, `system`, `workload`, `namespace`, `module`, `alert`, `control-plane`). They can still be linked by hand.

The file must stay in sync with `_glossary/`: every term id must be either under `terms` or in `skip`, and nothing else may be listed. The script refuses to run otherwise and names the ids that differ.

### Adding or changing a term

There are two ways to add a term. Both start with the same files; they differ in how the links from the pages appear.

**Recommended: with automatic linking.**

1. Create `_glossary/<id>.md` and `_glossary/<id>_RU.md` with `title`, `description` and `lang` in the front matter and the full description in the body. The id is the file name, it is the anchor other pages link to, so do not rename it later.
1. Add the id to `term-patterns.yaml`: regular expressions for `en` and `ru` word forms, and `paths` if the word means something else outside its section.
1. Check the patterns: `python3 tools/docs/glossary/link_terms.py --context <id>` prints every match with its context, nothing is written yet.
1. Run `make docs-glossary-link APPLY=1` and review the diff: the first mention of the term in every section of every page becomes a link. The same command links the term on pages written later.
1. Run `make docs-glossary-check`.

**Manual: without scripts.**

1. Create the same two files in `_glossary/`.
1. Put a link to `glossary.html#<id>` on the pages where the term is needed, with an ordinary Markdown link (see the table above). Jekyll builds the glossary page and `glossary.json` from the files, and the link gets its tooltip, so no script or `make` target is required.
1. Add the id to the `skip` list of `term-patterns.yaml`. This is the only connection to the scripts: `make docs-glossary-link` refuses to run while a term is listed neither under `terms` nor in `skip`. A term in `skip` is never linked automatically; move it under `terms` later to switch to the recommended way.

`make docs-glossary-check` runs in CI for both ways: it verifies that both language files exist and that every `glossary.html#<anchor>` in the documentation points to an existing term.

Changing the text of a term needs no other action. Removing a term breaks the links to its anchor: `make docs-glossary-check` lists the pages to fix.

### Checks

`make docs-glossary-check` (`tools/docs/glossary/check.sh`) verifies that every term has both language files with non-empty `title` and `description`, that ids are kebab-case and that every `glossary.html#<anchor>` in the documentation, module docs, CRDs and OpenAPI schemas points to an existing term. Term files are also covered by `make lint-markdown`.

## Version menu of an embedded module

The page of a module embedded into Deckhouse Platform has a version menu in the breadcrumbs. The menu is built in the browser by `assets/js/channel-menu-module.js`, which every page takes from the site with the `/includes/channel-menu-module.html` include. A change of the script therefore reaches the pages of all the versions without rebuilding them.

The menu lists the release channels of Deckhouse Platform from `/includes/release-channels/channels.yaml`, from Rock Solid to Alpha, and then `latest` (the `main` branch). A channel links the same page in the version of the channel: `/modules/<module>/v1.NN/`.

A module may be missing from the version of a channel: a new module has not reached the more stable channels yet. The script asks docs-builder for the minor versions that have the module (`/modules/.versions/<module>`, built from the history of the embedded modules) and treats the channels as follows:

- A channel whose version has the module is a link.
- A channel whose version has no such module is shown gray, without a link, and with a hint in its `title` (`unavailable` in `assets/js/version-dialog-i18n.js`).
- `latest` is always a link: the history has minor versions only.
- A module that is only in the `main` branch (docs-builder answers 404) has all the channels gray and `latest` as the only link.
- When the list of versions cannot be loaded, every channel is a link, as if the list were not used. The same happens in a cluster, where there is no such address.

"Show other versions" opens the dialog of `assets/js/version-dialog.js` with every minor version that has the module. The dialog takes the same answer of docs-builder as the menu, so the list is requested once per page.

The address of the module without a version (`/modules/<module>/`) is described in the [README of docs-builder](backends/docs-builder/README.md).

## Search

This feature allows you to display a contextual message above the "ready" search message to inform users about what they're searching in.

### Usage

```html
<input type="text" id="search-input" 
       placeholder="Search..." 
       class="input"
       data-search-index-path="/path/to/search.json"
       data-search-context="Searching in modules documentation"> 
```

### Examples

#### Modules documentation

```html
<input type="text" id="search-input" 
       placeholder="Search modules..." 
       class="input"
       data-search-index-path="/modules/search-embedded-modules-index.json"
       data-search-context="Searching in modules documentation">
```

#### Platform documentation

```html
<input type="text" id="search-input" 
       placeholder="Search..." 
       class="input"
       data-search-index-path="/search.json"
       data-search-context="Searching in platform documentation and modules">
```

#### Product-specific documentation

```html
<input type="text" id="search-input" 
       placeholder="Search..." 
       class="input"
       data-search-index-path="/products/kubernetes-platform/documentation/search.json"
       data-search-context="Searching in Deckhouse Platform documentation">
```

### Behavior

- The context message only appears when the search is ready and no query has been entered
- It appears above the "What are we looking for?" message
- If no `data-search-context` attribute is provided, the normal ready message is displayed
- The context message is hidden when search results are shown
- Above the results there is a row of tabs with the number of results in each: the search scopes, then `All`. On a module page the scopes are Deckhouse Platform and the module, and the module tab is open by default; on other pages that search the module indexes they are Deckhouse Platform and the modules: the modules tab is open by default on the modules list page, the Deckhouse Platform tab on the others. If the default tab has no results, the first tab with results is open. A tab filters the results, and a scope with nothing found is shown disabled. A page that searches one product documentation without the module indexes has no scopes, so the row is not shown

### Internationalization

Jekyll/Liquid:

```html
data-search-context="{{ site.data.i18n.search.context[page.lang] }}"
```

Hugo:

```html
data-search-context="{{ T "search_context" }}"
```

### Result blocks and pagination

Results are rendered in three blocks in a fixed order — Modules, API (OpenAPI parameters and resources) and Documentation (pages) — and nothing moves a result from one block to another.

- The API and Documentation blocks show 5 results each; the "show more" button below a block adds 5 more (`pageSize` in `search-v3.js`). The button is not rendered once the block has nothing left.
- The button also states how much is left in its own block — «Показать еще 5 (осталось 43)» — so the number of clicks to the end of the list is visible. On the last click the remainder equals the batch, and the label drops the parentheses.
- Inside the API block results are ordered by four internal priorities (resource name match, parameter name match, other resources, other parameters), but the block is paginated as a single list — one counter, one button.
- The Modules row shows up to 14 badges and then `... and N more` as plain text, without a way to expand it.
- The search itself is not limited: Lunr returns every match and grouping keeps them all, so a block may hold hundreds of results with 5 of them rendered. Only the rendering is capped.

### Ranking a single page (`searchBoost`)

Search results are scored by Lunr (field weights: `title` 10, `keywords` 9, `module` 6, `summary` 3, `content` 1) and then adjusted by `search-v3.js`. To move one specific page up or down without touching those global weights, set `searchBoost` in its front matter:

```yaml
---
title: "Overview"
searchBoost: 1.5
---
```

Behavior:

- The value is a multiplier applied to the page's score. `> 1` promotes, `< 1` demotes (`0.3` is a good starting point for release notes and other low-value pages).
- The value is not capped. A missing, zero, negative or non-numeric value is ignored (multiplier `1`), so a typo cannot break the search — but a wrong *number* is applied as written, so keep an eye on it in review. Note that the value is a multiplier, not a percentage: `searchBoost: 300` is enormous, not "300 %".
- Start at `2` and check the results. A page competing only on `content` matches usually needs `1.5`–`3`. Beating a competitor that matches in `title` takes roughly `40`+ — in that case add `search` keywords instead (see below), which is both cheaper and less disruptive.
- It **reorders results within a group only**. Results are rendered as Modules → API → Documentation, and that order is fixed — no boost will lift a documentation page above the API block.
- It reorders matches, it does not create them. A page that the query does not match at all will not appear no matter how high the boost.
- Works in both generators: `page.searchBoost` for Jekyll (`docs/documentation`), `.Params.searchBoost` for Hugo (external modules).
- Applies to pages only. OpenAPI parameters have no front matter — use `x-doc-search` keywords for those.

The related key `search` (comma-separated keywords) is often the better first tool: the `keywords` field already carries a weight of 9 and picks up an extra multiplier during post-processing. Reach for `searchBoost` when the page already matches and simply needs to rank higher.

### Query syntax

The search box takes plain text. Lunr's query language is not exposed to visitors: every operator is rewritten before the query reaches the index by the `LUNR_SYNTAX_RULES` table in `docs/site/assets/js/search-v3.js`. That file is the only owner of query syntax — it sanitizes the query before handing it to the worker in the `SEARCH` message (along with a `requireAllWords` flag for the `key: value` case) and sanitizes the synonym map it sends on `INIT`, so `search-v3-worker.js` never sees raw input and needs no copy of the table. The rules are idempotent, because `buildPhraseQuery()` re-adds `+` afterwards.

| Typed | Searched | Note |
|---|---|---|
| `+ingress`, `-nginx`, `install --dry-run` | `ingress`, `nginx`, `install dry-run` | presence operators are inert in any script |
| `ingress~5` | `ingress` | fuzzy matching is off: an edit distance of 5 matched 2464 pages in 76 ms |
| `ingress^10 nginx` | `ingress nginx` | boosting is off: relevance belongs to the field boosts |
| `kind: configmap`, `content:nginx` | `+kind +configmap`, `+content +nginx` | see below |
| `ingres*` | `ingres*` | **the one supported operator** |
| `a*`, `*gress`, `in*ss` | `a`, `gress`, `in ss` | only a trailing `*` on a term of 3+ characters survives; a leading one cost 111 ms against 2 ms, and `*` alone meant the whole corpus (7154 pages, 993 ms) |
| `*`, `+`, `:` | — | a query made only of operators sanitizes to nothing and reports "not found"; an empty Lunr query would otherwise return every page |

A colon is read as a `key: value` pair pasted from a manifest, so **both parts are required**: `kind: configmap` matches 29 pages where the same words OR-ed match 381. `kind:configmap` and `kind: configmap` are the same query — the index holds the token `kind`, not `kind:`, because `lunr.trimmer` strips it. If nothing contains all the words, the search falls back to the ordinary OR query, so a pair is never a dead end. This also removes a trap: `content:`, `title:`, `module:`, `summary:` and `keywords:` are real index fields, and such a query used to be silently scoped to one field (`content:nginx` returned 107 pages instead of 218, with nothing in the UI to show it).

Malformed input cannot break the search: `searchWithFallback()` retries once with every non-word character stripped, and a failure after that shows an error message instead of an empty dropdown.

### Synonyms (`synonymGroups`)

Synonyms let a query find pages that do not contain its words at all — for example, «провайдеры аутентификации» finds the `DexProvider` resource. They live in `options.synonymGroups` in `docs/site/assets/js/search-v3.js` as groups of equivalent terms:

```js
synonymGroups: [
  ['moduleupdatepolicy', 'update policy', 'module update policy', 'политика обновления'],
  ['dexprovider', 'dex providers', 'провайдеры аутентификации'],
],
```

Every member of a group expands to all the others, so a link works in both directions with no reverse entries to maintain. If a term must expand *without* the reverse link, use the `options.synonyms` map instead (`{ 'what the user types': ['extra query'] }`); it is merged on top of the groups.

Editing rules:

- `search-v3.js` is the only place to edit. The search itself runs in `search-v3-worker.js`, but the worker receives the derived map with the `INIT` message and keeps no list of its own — a group added there has no effect.
- Case and extra spaces do not matter: terms are normalized (lowercased, whitespace collapsed) and sanitized once, when the map is built, and lookups use the same normalization. Keep them lowercase anyway, for consistency with the existing groups.
- Expansion is matched against the whole query and against every window of up to 4 consecutive words in it, so `update policy for a module` expands as well as `update policy`.

Behavior:

- Each expansion is run as a separate Lunr query and its results are merged into the original set with a 1.15 multiplier. Synonyms therefore add and reorder results — they do not turn an irrelevant page into a match.
- A multi-word synonym is matched as a whole. Lunr has no phrase queries, so the expansion is rewritten into required terms (`Security Information and Event Management` → `+security +information +event +management`) and a page has to contain all of them. Passed as a plain string it would be an OR over the words: 1031 hits instead of 3, everything that merely says «management». Stop words (`and`, `и`, `в`) are left out of such a query — they are dropped when the index is built, so requiring one empties the result set.
- Every applied term is highlighted, not just what the user typed: searching «провайдеры аутентификации» marks `DexProvider` in titles, breadcrumbs and snippets, and the snippet itself is picked by coverage of all the terms, so a sentence mentioning only the synonym still wins.
- A synonym is highlighted exactly as written, never word by word: `siem` marks «Security Information and Event Management» and leaves a stray «management» alone. Words of the *query* are still highlighted separately, because Lunr does match them independently. The trade-off: a page found through a synonym whose phrase it does not contain literally gets a snippet with nothing marked.
- Highlighting tolerates inflections (a Russian query «провайдеры» also marks «провайдеров»), prefers whole phrases over separate words, and anchors matches at word starts.

## Release notes and patch changelogs

The Release notes page (`docs/documentation/pages/RELEASE-NOTES{,_RU}.md`) combines two sources:

- Editorial descriptions of minor versions in `docs/documentation/_includes/release-notes/RELEASE-NOTES{,_RU}.md`.
  Each minor version is a `## Version X.Y` (`## Версия X.Y`) section. These files are the only source for minor versions.
- Patch changelogs `CHANGELOG/CHANGELOG-vX.Y.Z.yml` generated by CI.
  `docs/documentation/werf-git-section.inc.yaml` copies them to the `_changelog/` directory of the documentation source.
  Minor changelogs (`CHANGELOG-vX.Y.md`), the `.md` patch changelogs and `CHANGELOG-vX.Y.0.yml` (the minor release itself, described by the editorial text) are not used.

The files are not placed in `_data/`, because Jekyll strips dots from data file names (`CHANGELOG-v1.77.5` becomes `CHANGELOG-v1775`).
The generator in `docs/documentation/_plugins/release_notes_patches.rb` indexes `_changelog/` into `site.data.patch_changelogs`.
The filter parses only the files of minor versions that have a section in the include: `CHANGELOG/` also keeps files of old versions in outdated formats.
It fails the build if a file name does not match `CHANGELOG-vX.Y.Z.yml`, or if a parsed file is not valid YAML or has an entry without `summary`.

The page renders the editorial include with the `inject_patch_releases` filter:

```liquid
{% capture release_notes %}{% include release-notes/RELEASE-NOTES.md %}{% endcapture %}
{{ release_notes | inject_patch_releases: page.lang }}
```

The filter works as follows:

- It splits the include by H2 headings and appends the patches of a minor version to the end of its `## Version X.Y` section.
  The editorial text is not changed. Minor versions without patch files are not changed. Patches of minor versions missing from the include are not shown.
- Patches go in descending order, one H3 subsection per patch, wrapped in `<div class="collapsible-sections">`.
  The heading has a stable anchor `#vX-Y-Z` (for example, `#v1-77-5`), so the console or a GitHub release can link to a patch.
- Inside a patch, sections are bold paragraphs (not H4, to keep them out of the page TOC) in this order:
  "Know before update" (unique `impact` values of all entries, sorted), "Features", "Fixes", "Chore", then unknown sections alphabetically.
  Entries are sorted by module: `**[module]** summary`, with `impact` on the next line.
- The text is in English on both language versions of the site.
- Links to internal resources are not published: `pull_request` is not rendered, and links to `fox.flant.com` and `github.com/deckhouse/deckhouse/pull/` are removed from `summary` and `impact` (`[#N](...)` entirely, other links keep their text).

Section labels and the note at the top of the page are in the `release_notes` section of `docs/documentation/_data/i18n.yml`.

Patch subsections are collapsed by default with the same code as FAQ pages: `assets/js/faq.js` and `assets/css/faq.scss` handle every `.docs.faq__container` and `.collapsible-sections` container.
A click on an H3 heading expands or collapses its section. Opening the page with a `#vX-Y-Z` hash expands that patch.
The "Expand all" / "Collapse all" buttons are optional and exist only on FAQ pages.

The documentation of version `vX.Y` is built from the `release-X.Y` branch on every push, so a merged changelog MR updates the page without manual steps.

To check the page locally, run `make dev` (see [Running the documentation site locally](#running-the-documentation-site-locally)) and open `release-notes.html` in the English and Russian versions of the Deckhouse Platform documentation, for example <http://localhost/products/kubernetes-platform/documentation/v1/release-notes.html>.

## OpenAPI specifications rendering

The `x-doc-` prefix in the parameter names is reserved in the OpenAPI specifications for rendering the documentation. Parameters with this prefix are only used for rendering the documentation and are not mandatory.
A list of `x-doc-` parameters:

- `x-doc-deprecated:` (boolean). It is used to indicate that the parameter is deprecated.
- `x-doc-required:` (boolean). It is used to indicate explicitly on the site if a particular parameter is mandatory or optional.
- `x-doc-default:` (arbitrary type). The default value to show on the site. It is helpful if you cannot specify the `default` parameter for some reason. The x-doc specification value must be of the same type as the target parameter, and it **must not contain** Markdown elements or arbitrary text: they are not rendered correctly. **Only** the value from the English version of the resource is used.
- `x-doc-d8Editions` (array of strings). Array of Deckhouse Platform editions the target parameter can be used with. E.g. `["se", "ee"]`. Legacy.
- `x-doc-example` (arbitrary type). Provides an example of the target parameter's value. If specified, it takes precedence over the `example` and `x-examples` parameters. The x-doc-example specification value can contain markdown elements or arbitrary text. **Only** the value from the English version of the resource is used. Use `x-doc-examples` for specifying an array of YAMLs.
- `x-doc-examples` (arbitrary type). Provides an ARRAY of examples of the target parameter's value. If specified, it takes precedence over the `example` and `x-examples` parameters.
- `x-doc-search` (string). Comma-separated search keywords. Are used in the search index on the site to search parameters better.
- `x-doc-skip` (boolean). If true, skip parameter for rendering.
- `x-doc-map-key-name` (string). Used to specify the name of an additional parameter (object key) when describing `additionalProperties`.
- `x-doc-pattern-name` (string). Used to specify the name of a pattern inside `patternProperties` object.

## AI-friendly exports (llms.txt and corpus.json)

Alongside the HTML, every build publishes the same content in a form an LLM agent can consume:

- a Markdown copy of each page, next to its HTML (`…/faq.html` → `…/faq.md`);
- an [llms.txt](https://llmstxt.org/) index — the page list grouped by the site navigation, with a description and a link to the `.md` for each entry;
- a `corpus.json` for RAG — the same pages with their metadata, full Markdown and pre-split chunks. It carries its own JSON Schema (draft 2020-12) under the top-level `schema` key, so the file describes itself.

The exports are built from the *rendered* HTML, not from the source Markdown: includes, shortcodes and the OpenAPI schemas rendered by `render-jsonschema.rb` are already expanded there, and an agent gets the page as a reader sees it.

Each `.md` is made to stand on its own, so it can be read — or split into chunks — without ever going back to the HTML:

- a **YAML frontmatter** header carries the page's provenance (`title`, `canonical`, `lang`, and, when they apply, `version`, `module`, `moduleType`, `channel`, `editions`, `stage`). The field names match the `corpus.json` document, so the two artifacts share one vocabulary. The corpus keeps the bare body (and hashes it); the frontmatter fields are already columns there, so they are not repeated inside its `markdown`.
- **internal links point at the `.md` twin** of the target page: `…/faq.html` → `…/faq.md`, and a directory link `…/foo/` → `…/foo/index.md`. This applies to same-site links whether they are root-relative or written out in full (`https://deckhouse.io/…`); links to other hosts are left alone. The rewrite is unconditional (it does not check that the target `.md` exists), which is what keeps a link from one build into another — an embedded module page into the documentation — working. Both generators apply the directory → `index.md` step under the documentation and modules templates (`/products/*/documentation/` and `/modules/`), leaving any other directory link (e.g. `/downloads/…/`) on its HTML URL. For the target file to actually be `index.md`, the external-modules export (Hugo) normalizes a module's directory README: `README.md` renders to `readme.html`, but its Markdown twin is written as `index.md` — unless the directory already has an authored `index.html`, in which case the README keeps `readme.md` so it does not clobber that index. The Jekyll embedded modules keep `readme.md` and rely on the web server to redirect `index.md` → `readme.md`.
- **headings carry their HTML anchor** as a kramdown/Pandoc attribute (`## Title {#id}`), so an in-page link (`cr.md#customresourcedefinition`) resolves. The text alone is not enough — for Cyrillic the HTML slug is not what a Markdown renderer would derive.

### What is published where

| Content | Generator | Files |
| --- | --- | --- |
| Deckhouse Platform documentation and built-in modules | Jekyll, `docs/documentation` | `/products/kubernetes-platform/documentation/v1/{llms.txt,corpus.json}` |
| Embedded modules library | Jekyll, the `modules-embedded` build of the same sources | `/modules/{embedded-llms.txt,embedded-corpus.json}` |
| External modules library | Hugo + docs-builder | `/modules/{external-llms.txt,external-corpus.json}` |

The documentation `llms.txt` is the entry point: it links to the two module indexes and to all three corpora.

### Jekyll (`_plugins/ai_export.rb`)

The plugin runs on the `site, :post_write` hook — `page.output` is complete only there, while `page.content` inside Liquid depends on the page render order.

All settings live under the `ai_export` mapping in the site config (not to be confused with the per-page `ai_export: false` front-matter flag, which excludes a page):

| Parameter | Meaning |
| --- | --- |
| `ai_export.enabled` | Enables the export. Nothing is generated unless it is `true`. |
| `ai_export.root` | Adds the `Optional` section with the links to the corpora. Set it in the build whose llms.txt is the entry point of the site. |
| `ai_export.llmsFileName` | Name of the llms.txt file. Default: `llms.txt`. |
| `ai_export.corpusFileName` | Name of the corpus file. Default: `corpus.json`. |
| `ai_export.title` | The `# heading` of llms.txt. Accepts a per-language hash. Falls back to `site_title`. |
| `ai_export.summaryI18nKey` | Name of an `i18n.common` entry (`_data/i18n.yml`, per-language) to use as the `> summary` of llms.txt. Lets each build point at its own text — e.g. the embedded-modules build at a module-specific summary. Falls back to `site_description` when unset or empty. |

The file names are parameters because `docs/documentation` is built more than once and the results are published side by side. The main build takes them from `_config.yml`, the embedded modules build deep-merges its overrides into the `ai_export` block via `/tmp/_config_additional.yml` (see `werf-modules-static.inc.yaml`).

A page is exported if it is `searchable: true`, or if it is a `CONFIGURATION`/`CR`/`CLUSTER_CONFIGURATION` page generated from an OpenAPI schema — those are dropped from the search index but are the most valuable reference an agent can get. Set `ai_export: false` in the front matter (or in `defaults` of `_config.yml`, the way `pages/internal` and `pages/drafts` do) to keep a page out.

### External modules (Hugo + docs-builder)

Hugo does not write the export itself. The `ai` output format renders a manifest, `<lang>/ai/ai.json`, listing every module page with its metadata; the Go exporter (`backends/docs-builder/internal/aiexport`) then converts the rendered HTML and writes the `.md` files, `external-llms.txt` and `external-corpus.json`. docs-builder runs it for every module version it renders and merges the files of one version of every module into `external-llms.txt` and `external-corpus.json`.

The names here are fixed rather than configurable: the modules library shares its URL space with the documentation, so the artifacts have to be told apart by name.

### The embedded schema

Every `corpus.json` embeds its own JSON Schema under the top-level `schema` key. The schema is generated by reflection from the Go structs that produce the data (`Corpus`/`Document`/`Chunk` in `internal/aiexport`, with per-field `desc` tags), so it cannot drift from what the exporter writes. The Go exporter builds it at run time; the Jekyll exporter embeds a checked-in copy at `docs/documentation/_data/corpus_schema.json`, which `internal/aiexport/schema_test.go` keeps equal to the structs — regenerate it after any struct change with:

```shell
go test ./internal/aiexport -run TestCorpusSchema -update
```

Both generators emit the same document shape (optional fields — `module`, `moduleType`, `version`, `stage`, `channel`, chunk `anchor` — are omitted, never `null`), so the one schema validates the output of both. `TestExport` checks that the corpus the Go side writes validates against the schema it embeds.

### Generating the external modules export locally

```shell
make ai-export
```

The target runs Hugo and the exporter directly over a prepared tree and needs no docs-builder container. It expects a prepared `content/modules` + `data/modules` tree - by default `backends/docs-builder-template`, override with `AI_EXPORT_SRC=/path/to/tree`. A module missing from `data/modules/channels.yaml` is silently skipped, as it is on the site.

### Serving

The artifacts are static files, but they are published under URLs that do not match their location on disk, so every nginx config has to know about them: `.werf/nginx-local.conf` (local site), `.helm/templates/10-cm-moduleslibrary.yaml` (deckhouse.io) and `modules/810-documentation/templates/configmap.yaml` (the documentation module in a cluster). The per-page `.md` files are served by the generic page locations; the configs also declare `text/markdown` for `.md`, otherwise nginx offers them for download.

## Markup (external modules documentation)

[Hugo](https://gohugo.io) SSG is used for rendering.

The documentation content is written in Markdown with some custom shortcodes.

### Page parameters (front matter)

#### Related links

```yaml
params:
  relatedLinks:
    - title: "Link"
      url: link.html
    - title: "External link"
      url: "http://domain/external/link.html"
    - url: /modules/monitoring-kubernetes/
```

### Shortcodes

<div id="alert-details"></div>

#### Alert

There are following levels of alerts: `info`, `warning`, `danger`. The default level is `info`.

```go
{{< alert level="warning" >}}
The warning message...
{{< /alert >}}
```

#### Tabs

```go
{{< tabs name="tabs_uniq_name" >}}
{{% tab name="Tab caption 1" %}}Tab 1 Content {{% /tab %}}
{{% tab name="Tab caption 2" %}}Tab 2 Content {{% /tab %}}
{{< /tabs >}}
```

#### Translate

Translates content based on the current language using the translations defined in the `i18n` folder.

```go
{{< translate "version_of_module" >}}
```

<div id="shortcode-details"></div>

#### Details

```go
{{% details "Summary..."%}}
## Markdown content

Markdown content...
{{% /details %}}
```

### Partials

#### Details

The same as the [details shortcode](#user-content-shortcode-details), but used in templates.

```go-html-template
{{ partial "details" ( dict "summary" "Summary..." "content" "Markdown content..." ) }}
```

#### Alert

The same as the [alert shortcode](#user-content-alert-details), but used in templates.

```go-html-template
{{ partial "alert" ( dict "level" "warning" "content" "Markdown content..." ) }}
```

## PDF generation

Documentation PDFs are produced in two independent ways:

- a user can export the current documentation page in the browser;
- maintainers can generate complete administrator and user guides with `make docs-generate-pdf`.

### Exporting a page in the browser

Browser PDF export is disabled by default. To enable it on a page and display a localized **Download page as PDF** button, add the following front matter:

```yaml
allowPDFDownload: true
```

The button is rendered by `_includes/pdf-download-button.html` in the `page` layout. When the setting is disabled, the button and the PDF export script are not added to the page.

The export runs entirely in the browser:

1. `assets/js/pdf-export.js` clones the `.post-content` element and removes interactive controls that must not appear in the PDF.
1. Relative links are converted to absolute URLs. Images are converted to embedded PNG data URLs because pdfmake cannot load page images while creating the document.
1. `html-to-pdfmake.min.js` converts the HTML into a pdfmake document definition.
1. `pdfmake.min.js` downloads the result using a file name derived from the page title.

The generated document contains a title page, the source URL, the generation time, a running header, and page numbers. The export also applies print-specific formatting:

- alerts and blockquotes use colored callout boxes;
- expanded `details` content uses a gray callout box, and its summary is rendered as text rather than a link;
- code blocks, inline code, headings, nested lists, tables, and images are normalized for pdfmake;
- colored square status emoji are rendered as vector shapes;
- headings are kept with the content that follows them when possible.

pdfmake and html-to-pdfmake are loaded only after the first click. The DejaVu Sans files under `assets/fonts/dejavu/` are also loaded on demand and registered as the default PDF font. DejaVu Sans provides Cyrillic, box-drawing characters, and common symbols used in command output. The four font files provide regular, bold, oblique, and bold-oblique styles.

The asset version from `head-site.html` is appended to lazy-loaded scripts and fonts for cache invalidation. If a library or font fails to load, the button is enabled again so the user can retry the export.

### Generating complete guides

The batch generator creates an administrator's guide and a user's guide, each in English and Russian.

#### Output files

| File | Content |
|------|---------|
| `pdf/deckhouse-admin-guide_en.pdf` | Administrator's guide, English |
| `pdf/deckhouse-admin-guide_ru.pdf` | Administrator's guide, Russian |
| `pdf/deckhouse-user-guide_en.pdf` | User's guide, English |
| `pdf/deckhouse-user-guide_ru.pdf` | User's guide, Russian |

#### How it works

1. **Build werf images** — `generate-pdf.sh` builds three werf images from `docs/documentation`:
   - `website-docs/web/static` — rendered Jekyll documentation site (HTML/CSS/assets);
   - `website-docs/modules-embedded/static-artifact` — built-in module documentation;
   - `website-docs/pdf-builder` — WeasyPrint and Python scripts for PDF rendering.

1. **Export content** — static HTML is exported from the built images into a temporary directory via `docker create` + `docker cp`.

1. **Generate PDF** — `docker run` executes `get_pdf_page.py` inside the `pdf-builder` image. The script reads `main.yml` from the current repository (not baked into the image) to build the document structure, merges the pages into a single HTML document with a cover and a table of contents, and renders it with WeasyPrint. The rendering only reads local files from the exported content; network access is refused.

1. **Upload to S3** (CI only) — the generated PDFs are uploaded to `s3://<bucket>/deckhouse-web-<env>/<version>/docs-dkp/<lang>/pdf/`.

#### `main.yml` sidebar file

`docs/documentation/_data/sidebars/main.yml` defines the document structure (table of contents). It is mounted into the `pdf-builder` container at runtime (`-v .../main.yml:/app/main.yml:ro`) so that each branch uses its own version of the file without rebuilding the image.

#### Generating PDFs locally

Run from the repository root:

```shell
make docs-generate-pdf
```

Options:

| Variable | Description |
|----------|-------------|
| `DOC_VERSION=X.Y` | Version string shown in PDF headers and on the cover page. Defaults to `latest` on `main`, to the version number on `release-X.Y` branches, and to `dev` on other branches. |
| `BUILD_LANG=ru` | Generate Russian PDFs only. |
| `BUILD_LANG=en` | Generate English PDFs only. |

Example:

```shell
make docs-generate-pdf DOC_VERSION=1.67
```

Local builds use a local Docker registry at `localhost:4999/docs`. `generate-pdf.sh` does not start it. Before running, start the registry with `make -C docs/site registry` (or run `USE_LOCALHOST_REPO=1 make up` in `docs/site`).

#### werf image definition

The `pdf-builder` image is defined in `docs/documentation/werf-pdf-builder.inc.yaml`. It is based on `debian-trixie-slim` and includes:

- Pango, HarfBuzz and fontconfig from Debian packages;
- DejaVu fonts;
- a Python virtual environment in `/opt/venv` with WeasyPrint, `beautifulsoup4` and `PyYAML`, installed from `tools/docs/pdf/requirements.txt` with pinned versions and hashes.

The image contains `get_pdf_page.py`, the `pdf_builder` package and `requirements.txt` from `tools/docs/pdf/`. The `main.yml` sidebar file is **not** included in the image — it is mounted at runtime.

| File | Purpose |
|------|---------|
| `get_pdf_page.py` | Entry point: reads the settings from environment variables and builds the PDF for each language. |
| `pdf_builder/menu.py` | Reads `main.yml` and orders the pages of embedded modules. |
| `pdf_builder/extract.py` | Extracts page content, makes element ids unique and collects the table of contents. |
| `pdf_builder/postprocess.py` | Prepares page content for print: alerts, tabs, `details`, `supported_versions` tables. |
| `pdf_builder/paths.py` | Rewrites image and asset paths to the exported content. |
| `pdf_builder/render.py` | Builds the cover, the table of contents and the running header, and renders the PDF. |
| `pdf_builder/print.css` | Print styles: page size and margins, header and footer, table of contents, content. |

To update the Python dependencies, change `requirements.in` and regenerate `requirements.txt` with the command from its header.

Rendering of one PDF is stopped after 30 minutes. To change the limit, set `PDF_RENDER_TIMEOUT` (seconds) in the `docker run` calls of `generate-pdf.sh`.

#### CI workflows

| Workflow | Trigger | Behavior on failure |
|----------|---------|---------------------|
| `build-and-test_pre-release.yml` | Push to `release-*` branch | `continue-on-error: true` — pipeline stays green |
| `docs-pdf-daily.yml` | Daily at 03:00 UTC, or manual `workflow_dispatch` | Fails the job — alerts on broken `main` |

The pre-release workflow runs after `doc_web_build` completes. The daily workflow runs independently on the default branch (`main`) and generates PDFs with `DOC_VERSION=latest`.

Both workflows upload PDFs to the production S3 bucket using secrets `DOC_S3_ACCESS_KEY_ID_PROD`, `DOC_S3_SECRET_ACCESS_KEY_PROD`, `DOC_S3_BUCKET_PROD`, `DOC_S3_REGION`, and `DOC_S3_EP`.
