---
title: Istio module maintenance
searchable: false
---

Upstream Istio ships as a Helm chart, which we converted to our own format, dropping unnecessary parts and replacing their crutches with ours.

Each Istio release contains:

* The `istioctl` binary with embedded Helm charts (not used by Deckhouse for deployment, but handy for utilities).
* An image with the Sail operator and the `Istio` CR (`sailoperator.io/v1`) — **only for versions below 1.27.9** (`supportsOperator: true`), i.e. currently only for Istio 1.25. The legacy `IstioOperator` CR (`install.istio.io/v1alpha1`) is no longer created: it remains only to clean up objects inherited from the discontinued version 1.21.
* A set of images with Istio components (istiod, proxyv2, cni, …).
* Upstream Helm charts.

## Adding a new Istio version

### Common steps (any version)

1. Images in `images/` — following the example of the previous minor.
2. The version in `oss.yaml`.
3. The shared set of CRDs in `crds/vendor/`. Configuration CRDs are taken from Istio 1.29.6, while operator/Sail CRDs are kept for compatibility with Istio 1.25. To update them, run `go run ./update-crds` from `modules/110-istio/tools`; the parameters are described in [`crds/vendor/README.md`](../../crds/vendor/README.md).
4. Validating the CRD bundle — a mandatory step after any changes in `crds/vendor/`, including manual edits of the files:

   ```shell
   cd modules/110-istio/tools
   go run ./update-crds --check
   ```

   The check does not access the network and validates the already committed bundle: one object per file, the complete set of CRD names, exactly one storage version per CRD, and the preservation of legacy versions in `served`.
5. **Without the operator:** `_rules_v-<major>-<minor>.tpl` + a branch in `_istiod_clusterroles.tpl`.
6. Grafana — [`istio-grafana-dashboards.sh`](istio-grafana-dashboards.sh).
7. **Without the operator:** the `files/<revision>/` directory — see below.
8. [`template_tests/module_test.go`](../../template_tests/module_test.go).

---

## Version without the operator: the `files/<revision>/` directory

Read this only if `supportsOperator: false`. Otherwise injection happens via the IOP/Istio CR ([`istios.yaml`](../../templates/control-plane/iop/istios.yaml)).

`<revision>` = `versionMap.<ver>.revision` (1.29.x → `v1x29`).

### What it is

Deckhouse creates the **`istio-sidecar-injector-<revision>`** ConfigMap ([`configmap-inject.yaml`](../../templates/control-plane/configmap-inject.yaml)) from the directory:

```none
files/<revision>/
├── static/      sidecar-injection-template.yaml, gateway-injection-template.yaml,
│                default-sidecar-injection-values.yaml (upstream defaults, YAML)
└── templates/   sidecar-injection-values.yaml (Deckhouse overrides, JSON template),
                 sidecar-injection-config.yaml
        │
        └─► data.values (JSON = mergeOverwrite(default-sidecar-injection-values, sidecar-injection-values))
            data.config (YAML)
```

The mesh (`istio-<revision>`) lives in [`configmap-mesh.yaml`](../../templates/control-plane/configmap-mesh.yaml), **not** in `files/`.

The sample to copy from is **`files/v1x29/`**.

### How to add a new revision (1.30 as an example)

**A. The module as a whole** — images, oss, CRDs, hooks, `_rules_v-1-30.tpl`, tests (as in the common steps above).

**B. The `files/<revision>` directory** — 3 commands and a re-apply step

#### 1. Clone the required Istio tag

```bash
git clone --depth 1 --branch 1.30.0 <ISTIO_REPO.git> /tmp/istio
UP=/tmp/istio/manifests/charts/istio-control/istio-discovery
```

#### 2. Copy the whole previous revision

```bash
cp -r files/v1x29 files/v1x30
```

#### 3. Replace the upstream template bodies

```bash
cp "$UP/files/injection-template.yaml"         files/v1x30/static/sidecar-injection-template.yaml
cp "$UP/files/gateway-injection-template.yaml" files/v1x30/static/gateway-injection-template.yaml
```

#### 4. Re-apply the Deckhouse deltas

Step 3 overwrites them, so they have to go back in. **Both** static files carry deltas. Every
one of them is marked with a `[Deckhouse]` comment — `grep -c '\[Deckhouse\]' files/v1x29/static/*.yaml`
tells you how many to expect per file, and `diff` against the upstream bodies you just copied
tells you whether anything else drifted.

As of 1.29 the deltas are:

| Delta | File | Where | Why |
|-------|------|-------|-----|
| `readOnlyRootFilesystem: true` | sidecar | init container, non-CNI branch | it needs no writable rootfs in practice |
| `livenessProbe` | sidecar | `istio-proxy`, inside the status-port guard | admission-policy-engine's `requiredProbes` rejects a container without one |
| `seccompProfile` | gateway | `istio-proxy` `securityContext` | Pod Security Standards `restricted` demands an explicit profile. Upstream sets none on templated gateways |
| `livenessProbe` | gateway | `istio-proxy`, unconditional | same `requiredProbes` policy; the gateway template has no status-port switch |

**For most minor bumps, this is enough.**
`templates/sidecar-injection-values.yaml` and `sidecar-injection-config.yaml` are already present in the copy — **leave them alone** unless the static templates require new settings.

**C. Control plane** (not `files/`) — istiod, webhooks, mesh: the templates in `templates/control-plane/`, the env in [`deployment.yaml`](../../templates/control-plane/deployment.yaml).

### When to edit `templates/` (rarely)

| File | When to change it |
|------|----------------|
| `sidecar-injection-values.yaml` | A new static template references a `.Values.…` that is missing from our JSON. Or the D8 logic is being changed deliberately (images, CNI, sidecar ranges). |
| `sidecar-injection-config.yaml` | Upstream changed `defaultTemplates`, the inject selectors, or new template names are needed. The **`d8-*`** blocks are Deckhouse-only and are usually copied as is. |

**How to check whether values need updating:** after `cp`-ing the static files, open the new `static/*.yaml` and search for `.Values.` — if a field is used without a fallback default in the template, add it to `sidecar-injection-values.yaml` (with the D8 helpers, as in `v1x29`).

**How to check the config:** open the upstream
`$UP/templates/istiod-injector-configmap.yaml`, the `config:` section (up to `templates:`) — and compare it with the top of our `sidecar-injection-config.yaml`. If Istio hasn't changed the policy/selectors, leave it alone.

### Keeping `default-sidecar-injection-values.yaml` in sync with upstream

In `istiod-injector-configmap.yaml`, upstream builds `data.values` from `values.yaml` (`_internal_defaults_do_not_set`) using:
- top-level keys `global`, `sidecarInjectorWebhook`, `revision`;
- `pilot: { cni, env }`;
- `gateways: { securityContext, seccompProfile }`.

`static/default-sidecar-injection-values.yaml` stores that exact upstream slice for the revision's Istio tag, and `templates/sidecar-injection-values.yaml` merges Deckhouse-specific overrides on top via `mergeOverwrite`. Keeping the full upstream slice prevents silent regressions in Go consumers that read `data.values` directly (`istiod`'s `pkg/kube/inject` reading `sidecarInjectorWebhook.rewriteAppHTTPProbe`, `istio-config-analyzer` reading `sidecarInjectorWebhook.enableNamespacesByDefault`, etc.).

When doing a bump, look at:
1. **The diff of the static files** (`sidecar-injection-template.yaml`, `gateway-injection-template.yaml`, and refreshed `default-sidecar-injection-values.yaml`) — what changed in inject and upstream defaults.
2. **Deckhouse overrides in `templates/sidecar-injection-values.yaml`** — whether any new upstream default needs a Deckhouse override.
3. **The tests** — `go test` in `template_tests/`.

### Where things come from upstream

Istio tag → `manifests/charts/istio-control/istio-discovery/`:

| What we need | Upstream file |
|-----------|---------------|
| static sidecar | `files/injection-template.yaml` |
| static gateway | `files/gateway-injection-template.yaml` |
| static default values | `values.yaml` (`_internal_defaults_do_not_set`, sliced as in `templates/istiod-injector-configmap.yaml`) |
| operator-backed revisions only: `static/d8-seccomp-injection-template.yaml` | nothing — it is Deckhouse's own injection template, not an upstream file |
| operator-backed revisions only: `static/d8-hold-injection-template.yaml` | nothing — it is Deckhouse's own injection template, not an upstream file. Newer revisions have no such file: their `d8-hold-istio-proxy-termination-until-application-stops` key in `sidecar-injection-config.yaml` is a no-op |
| operator-backed revisions only: `static/gateway-injection-template.yaml` | `files/gateway-injection-template.yaml` — vendored here as well, because `istios.yaml` overrides the `gateway` key and that replaces the chart's own copy outright |
| for reference: what Istio puts into the CM | `templates/istiod-injector-configmap.yaml` |

[`istios.yaml`](../../templates/control-plane/iop/istios.yaml) — how it used to be with the operator; for the operator-free case, **do not copy it as a whole**, just take a look at the D8 logic.

### `files/` checklist

- [ ] `cp -r files/<prev> files/<revision>`
- [ ] `static/` — 2 files from upstream, then re-apply the `[Deckhouse]` deltas in **both** of them
- [ ] `diff` each result against its upstream body — nothing unmarked may differ
- [ ] if necessary — edits in `templates/` (see the table above)
- [ ] `template_tests/module_test.go`

---

## Grafana dashboards

The [`istio-grafana-dashboards.sh`](istio-grafana-dashboards.sh) script → JSON in `monitoring/grafana-dashboards/istio/`:

* Clones the required Istio version.
* `irate` → `rate`, `Resolution` → `1/1`, removes Min Step.
* Graphs → Staircase (Stack+Percent may need manual fixing).
* datasource → null, fixes the links to dashboards.
