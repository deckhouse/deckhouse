# Docs Builder

A Go HTTP service built on [Hugo](https://gohugo.io/) that renders the documentation of Deckhouse Platform modules on demand. It runs next to nginx: nginx serves the rendered pages from a shared cache volume and asks docs-builder for a page it does not have yet.

## How it works

1. A reader opens a page of a module version. nginx does not find it in the cache volume and passes the request to docs-builder.
2. docs-builder answers with a placeholder page, downloads the module image from the registry and renders the version as a Hugo site of its own (EN and RU).
3. The rendered pages land in the cache volume, the placeholder reloads, and nginx serves the pages from then on.

docs-builder also builds:

- the page of the list of modules from the modules it knows;
- the search index, `llms.txt` and the corpus of the AI export from one version of every module: the installed one (or the branch of a ModulePullOverride) of an enabled module of a cluster, the most stable release channel otherwise.

Modules come from one of two places:

- **Cluster** (module `documentation`): every module with a registry source, enabled or not, from the `Module` and `ModuleSource` objects and the package repositories (`ModulePackage`, `PackageRepository`); embedded modules come with the Deckhouse image. A module whose `Module` has the source `Embedded` is embedded even when a source offers it too (a module moving out of Deckhouse): Deckhouse runs the embedded copy, so docs-builder offers no version of it. Once the source changes, the next pass of the pinned versions (every 15 minutes) makes it a module from a source.
- **Public site**: the registries given in `--ondemand-registries`, with a page per release channel. A module embedded into Deckhouse has no registry: nginx serves its address without a version (`/modules/<module>/`) from the version of the Stable channel of Deckhouse. When that version has no such module, docs-builder redirects the address to the most stable of the newer minor versions of Deckhouse that have it, by the history of the embedded modules (`data/embedded_modules_list.json`): the version the module appeared in. The address never leads to a version older than that of the Stable channel (Rock Solid and before): a module Deckhouse has no longer gets 404, and so does a module that is only in the main branch.
- **Local modules** (a developer's machine, `make -C docs/site external-module` of the DP repository): the module repositories under `--ondemand-local-modules-dir`, each served as one version (`--ondemand-local-version`) of the public site, without a cluster or a registry. The files are polled every second; a module whose files changed is rendered anew and the pages are replaced at once.

With S3 (`--ondemand-s3-dir`) rendered versions survive restarts and are shared by the replicas. The replica holding the `docs-builder-ondemand-leader` Lease reads the registry; the others follow what it recorded in S3.

## Application documentation in a cluster

Console can embed `/ru/apps/ai-gateway/v1.0.0` in an iframe. Use `spec.packageName` and `spec.packageVersion` from an `ApplicationPackageVersion`, including the leading `v`. The application does not need to be installed. The trailing slash is optional. Application pages are absent from navigation, search and AI exports.

Include a single Markdown page per language in the package image at `docs/README.md` (English) and `docs/README.ru.md` (Russian). Russian requests fall back to English. Hugo renders the iframe with dedicated layouts in `apps/layouts/` and partials in `apps/partials/`. The application site shares the documentation styles, translation shortcode, code highlighting and selected helpers. Hugo loads application templates only for application builds. The iframe omits module navigation, release channels and search. Optional YAML front matter can set `title` and `description`. The title appears as a heading unless the Markdown already contains an H1. Without a title, the browser tab uses the package name and version. Other front matter fields are ignored. Raw HTML is disabled. Scripts and external assets are disabled. Both the Markdown file and rendered page must fit within 512 KiB each.

The right sidebar links to level 2 and 3 Markdown headings. By default it hides when it occupies more than 35% of the iframe width (below 715 px for a 250 px sidebar). Browsers supporting CSS `:target-current` highlight the current section. There is no left navigation tree.

Reference images relative to the README, for example `![Dashboard](images/dashboard.png)` for `docs/images/dashboard.png`. Each version can include up to 128 images totaling 8 MiB (PNG, JPEG, GIF, WebP and SVG). Files in `docs/internal`, `docs/internals`, `docs/development` and `docs/dev` are excluded. Both languages share the same images.

On a cache miss the builder lists `ApplicationPackageVersion` objects by the `packages.deckhouse.io/package` label and matches the package name and version in the spec. It skips drafts (`packages.deckhouse.io/draft=true`) and versions pending deletion. A missing version, image or page returns HTTP 404. When multiple repositories publish the same version, the URL is ambiguous and returns HTTP 409.

The first request waits for the builder to read `<repository>/<package>:<version>` and render both languages. Concurrent requests for the same version share that render. Each replica reserves 128 MiB of the on-demand disk cache for application pages and images in `.apps/`. Cache hits skip Kubernetes and the registry. Entries expire 15 minutes after rendering or earlier under storage pressure. A version removed or marked as a draft can remain visible until expiry. Failed requests can be retried after one minute.

Set `tocMaxPercent` in the iframe URL to hide the sidebar only when its width exceeds that percentage of the iframe viewport. For example, `/ru/apps/ai-gateway/v1.0.0?tocMaxPercent=60` keeps the 250 px sidebar visible at 417 px and hides it at 416 px. The sidebar retains its standard width (297 px at viewport widths of 1200 px and above, 250 px otherwise). Use an integer from 1 to 100. Missing or invalid values use 35%. All values share the same cached page.

### Tabs and collapsible sections

Use the module shortcode syntax in the application README. Each tab needs a caption. The group name is optional. A details block without a summary uses "Details" in English and "Подробнее" in Russian.

```markdown
{{< tabs name="installation" >}}
{{< tab name="Linux" >}}
Follow the **Linux** instructions.
{{< details summary="Example output" >}}
The service is running.
{{< /details >}}
{{< /tab >}}
{{< tab name="Windows" >}}
Follow the **Windows** instructions.
{{< /tab >}}
{{< /tabs >}}
```

The iframe uses native radio buttons and disclosure controls without JavaScript. The first tab is selected by default. Tab groups are independent, including nested groups. The application does not save the selection in session storage or switch tabs when following an anchor. Place headings targeted by the sidebar outside tabs.

## API

| Method | Endpoint | Description |
|--------|----------|-------------|
| `GET`  | `/{lang}/apps/{package}/{version}` | Application documentation for Console (cluster only) |
| `GET`  | `/{lang}/modules/` | Page of the list of modules (a placeholder until it is built) |
| `GET`  | `/{lang}/modules/{module}/...` | Pages of a module version, rendered on demand |
| `GET`  | `/{lang}/modules/{module}/versions/` | Page with the versions of a module |
| `GET`  | `/api/v2/render/{module}/{version}` | State of the render of a version, polled by the placeholder |
| `GET`  | `/api/v2/modules/{module}/versions` | Versions of a module |
| `GET`  | `/api/v2/modules/{module}/menu` | Menu of a module |
| `GET`  | `/readyz` | 200 once the pod may take traffic (with S3: once it took the versions from there) |
| `GET`  | `/healthz` | 200 while the service runs; 500 once a pass of the pinned versions is 10 minutes past its deadline of an hour |

## Configuration

Flags are listed by `docs-builder -help`. `--ondemand-cache-dir` is required.

| Variable | Description |
|----------|-------------|
| `LOG_LEVEL` | Logging level: debug, info, warn, error, fatal |
| `POD_NAME` | Identity in the leader Lease (the host name when empty) |
| `POD_NAMESPACE` | Namespace of the leader Lease |

## Module archive

A module version is rendered from these files of the module image:

```
├── docs/          → content/modules/{module}/{version}/
├── openapi/       → data/modules/{module}/{version}/
├── crds/          → data/modules/{module}/{version}/
├── module.yaml    → data/modules/{module}/{version}/
└── oss.yaml       → data/modules/{module}/{version}/
```

- Files with the `_RU.md` suffix become `.ru.md`.
- `docs/internal`, `docs/development` and similar directories are skipped.
- A module whose files break the Hugo build is dropped from the site and the error is logged.
