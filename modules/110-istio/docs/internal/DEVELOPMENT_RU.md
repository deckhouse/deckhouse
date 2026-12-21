---
title: Поддержка модуля istio
searchable: false
---

Оригинальный Istio поставляется в виде helm-чарта, который мы преобразовали в наш формат, выкинув лишнее и переделав их костыли на наши.

Каждый релиз Istio содержит:

* Исполняемый файл `istioctl` с встроенными helm-чартами (для Deckhouse не используется при деплое, полезен для утилит).
* Image с sail-оператором и CR `Istio` (`sailoperator.io/v1`) — **только для версий ниже 1.27.9** (`supportsOperator: true`), то есть сейчас только для Istio 1.25. Legacy-CR `IstioOperator` (`install.istio.io/v1alpha1`) больше не создаётся: он остался только для очистки объектов, унаследованных от снятой с поддержки версии 1.21.
* Набор образов с компонентами Istio (istiod, proxyv2, cni, …).
* helm-чарты upstream.

## Добавление новой версии Istio

### Общие шаги (любая версия)

1. Images в `images/` — по аналогии с предыдущим minor.
2. Версия в `oss.yaml`.
3. Общий набор CRD в `crds/vendor/`. Конфигурационные CRD берутся из Istio 1.29.6, а operator/Sail CRD сохраняются для совместимости с Istio 1.25. Для обновления выполните `go run ./update-crds` из `modules/110-istio/tools`; параметры описаны в [`crds/vendor/README.md`](../../crds/vendor/README.md).
4. Проверка бандла CRD — обязательный шаг после любых изменений в `crds/vendor/`, в том числе после правки файлов вручную:

   ```shell
   cd modules/110-istio/tools
   go run ./update-crds --check
   ```

   Проверка не ходит в сеть и валидирует уже закоммиченный бандл: по одному объекту на файл, полный набор имён CRD, ровно одна storage-версия у каждого CRD и сохранение legacy-версий в `served`.
5. **Без оператора:** `_rules_v-<major>-<minor>.tpl` + ветка в `_istiod_clusterroles.tpl`.
6. Grafana — [`istio-grafana-dashboards.sh`](istio-grafana-dashboards.sh).
7. **Без оператора:** каталог `files/<revision>/` — см. ниже.
8. [`template_tests/module_test.go`](../../template_tests/module_test.go).

---

## Версия без оператора: каталог `files/<revision>/`

Читать только если `supportsOperator: false`. Иначе inject через IOP/Istio CR ([`istios.yaml`](../../templates/control-plane/iop/istios.yaml)).

`<revision>` = `versionMap.<ver>.revision` (1.29.x → `v1x29`).

### Что это

Deckhouse создаёт ConfigMap **`istio-sidecar-injector-<revision>`** ([`configmap-inject.yaml`](../../templates/control-plane/configmap-inject.yaml)) из каталога:

```none
files/<revision>/
├── static/      sidecar-injection-template.yaml, gateway-injection-template.yaml,
│                default-sidecar-injection-values.yaml (upstream-дефолты, YAML)
└── templates/   sidecar-injection-values.yaml (переопределения Deckhouse, JSON-шаблон),
                 sidecar-injection-config.yaml
        │
        └─► data.values (JSON = mergeOverwrite(default-sidecar-injection-values, sidecar-injection-values))
            data.config (YAML)
```

Mesh (`istio-<revision>`) — в [`configmap-mesh.yaml`](../../templates/control-plane/configmap-mesh.yaml), **не** в `files/`.

Образец для копирования: **`files/v1x29/`**.

### Как добавить новую revision (пример 1.30)

**A. Модуль в целом** — images, oss, CRD, hooks, `_rules_v-1-30.tpl`, тесты (как в общих шагах выше).

**B. Каталог `files/<revision>`** — 3 команды плюс возврат правок

#### 1. Клон нужного тега Istio

```bash
git clone --depth 1 --branch 1.30.0 <ISTIO_REPO.git> /tmp/istio
UP=/tmp/istio/manifests/charts/istio-control/istio-discovery
```

#### 2. Скопировать предыдущую revision целиком

```bash
cp -r files/v1x29 files/v1x30
```

#### 3. Заменить upstream-тела шаблонов

```bash
cp "$UP/files/injection-template.yaml"         files/v1x30/static/sidecar-injection-template.yaml
cp "$UP/files/gateway-injection-template.yaml" files/v1x30/static/gateway-injection-template.yaml
```

#### 4. Вернуть правки Deckhouse

Шаг 3 их затирает, поэтому их нужно внести заново. Правки есть в **обоих** static-файлах.
Каждая помечена комментарием `[Deckhouse]`: `grep -c '\[Deckhouse\]' files/v1x29/static/*.yaml`
покажет, сколько их должно быть в каждом файле, а `diff` со скопированными upstream-телами —
не разъехалось ли что-то ещё.

По состоянию на 1.29 правки такие:

| Правка | Файл | Где | Зачем |
|--------|------|-----|-------|
| `readOnlyRootFilesystem: true` | sidecar | init-контейнер, ветка без CNI | на практике писать в rootfs ему не нужно |
| `livenessProbe` | sidecar | `istio-proxy`, внутри проверки status-порта | `requiredProbes` из admission-policy-engine отклоняет контейнер без неё |
| `seccompProfile` | gateway | `securityContext` контейнера `istio-proxy` | Pod Security Standards `restricted` требует явный профиль, а upstream для templated gateway его не ставит |
| `livenessProbe` | gateway | `istio-proxy`, безусловно | та же политика `requiredProbes`; в gateway-шаблоне нет переключателя status-порта |

**На этом для большинства minor bump достаточно.**
`templates/sidecar-injection-values.yaml` и `sidecar-injection-config.yaml` уже лежат в копии — **не трогаем**, если static не требует новых настроек.

**C. Control plane** (не `files/`) — istiod, webhooks, mesh: шаблоны в `templates/control-plane/`, env в [`deployment.yaml`](../../templates/control-plane/deployment.yaml).

### Когда править `templates/` (редко)

| Файл | Когда менять |
|------|----------------|
| `sidecar-injection-values.yaml` | Новый static-шаблон ссылается на `.Values.…`, которого нет в нашем JSON. Или осознанно меняется D8-логика (образы, CNI, sidecar ranges). |
| `sidecar-injection-config.yaml` | Upstream изменил `defaultTemplates`, селекторы inject, или нужны новые имена шаблонов. Блоки **`d8-*`** — только Deckhouse, обычно копируются как есть. |

**Как проверить, нужен ли values:** после `cp` static откройте новые `static/*.yaml`, поищите `.Values.` — если поле используется без запасного default в шаблоне, добавьте его в `sidecar-injection-values.yaml` (с D8-хелперами, как в `v1x29`).

**Как проверить config:** откройте upstream
`$UP/templates/istiod-injector-configmap.yaml`, секция `config:` (до `templates:`) — сравните с верхом нашего `sidecar-injection-config.yaml`. Если Istio не менял policy/селекторы — не трогайте.

### Как поддерживать `default-sidecar-injection-values.yaml` в актуальном состоянии

Upstream в `istiod-injector-configmap.yaml` собирает `data.values` из `values.yaml` (`_internal_defaults_do_not_set`) по формуле:
- ключи верхнего уровня `global`, `sidecarInjectorWebhook`, `revision`;
- `pilot: { cni, env }`;
- `gateways: { securityContext, seccompProfile }`.

В `static/default-sidecar-injection-values.yaml` хранится ровно этот upstream-срез для тега Istio данной revision, а `templates/sidecar-injection-values.yaml` накладывает сверху Deckhouse-переопределения через `mergeOverwrite`. Хранение полного upstream-среза защищает от скрытых регрессий в Go-потребителях `data.values` (`istiod` в `pkg/kube/inject` читает `sidecarInjectorWebhook.rewriteAppHTTPProbe`, `istio-config-analyzer` читает `sidecarInjectorWebhook.enableNamespacesByDefault` и т. д.).

При bump смотрите:
1. **Diff static-файлов** (`sidecar-injection-template.yaml`, `gateway-injection-template.yaml` и обновлённого `default-sidecar-injection-values.yaml`) — что изменилось в inject и upstream-дефолтах.
2. **Переопределения Deckhouse в `templates/sidecar-injection-values.yaml`** — нужно ли переопределить какие-то новые upstream-дефолты.
3. **Тесты** — `go test` в `template_tests/`.

### Откуда что в upstream

Тег Istio → `manifests/charts/istio-control/istio-discovery/`:

| Нужно нам | Файл upstream |
|-----------|---------------|
| static sidecar | `files/injection-template.yaml` |
| static gateway | `files/gateway-injection-template.yaml` |
| static default values | `values.yaml` (`_internal_defaults_do_not_set`, срез как в `templates/istiod-injector-configmap.yaml`) |
| только для revision с оператором: `static/d8-seccomp-injection-template.yaml` | ничего — это собственный injection-шаблон Deckhouse, а не upstream-файл |
| только для revision с оператором: `static/d8-hold-injection-template.yaml` | ничего — это собственный injection-шаблон Deckhouse, а не upstream-файл. В новых revision такого файла нет: их ключ `d8-hold-istio-proxy-termination-until-application-stops` в `sidecar-injection-config.yaml` ничего не делает |
| только для revision с оператором: `static/gateway-injection-template.yaml` | `files/gateway-injection-template.yaml` — вендорим и его, потому что `istios.yaml` переопределяет ключ `gateway`, а это целиком заменяет копию из чарта |
| справочно: что Istio кладёт в CM | `templates/istiod-injector-configmap.yaml` |

[`istios.yaml`](../../templates/control-plane/iop/istios.yaml) — как было с оператором; для operator-free **не копировать целиком**, только подсмотреть D8-логику.

### Чеклист `files/`

- [ ] `cp -r files/<prev> files/<revision>`
- [ ] `static/` — 2 файла из upstream, затем вернуть правки `[Deckhouse]` в **оба**
- [ ] `diff` каждого результата с его upstream-телом — ничего непомеченного отличаться не должно
- [ ] при необходимости — правки `templates/` (см. таблицу выше)
- [ ] `template_tests/module_test.go`

---

## Grafana-дашборды

Скрипт [`istio-grafana-dashboards.sh`](istio-grafana-dashboards.sh) → JSON в `monitoring/grafana-dashboards/istio/`:

* Клонирует Istio нужной версии.
* `irate` → `rate`, `Resolution` → `1/1`, убирает Min Step.
* Графики → Staircase (Stack+Percent при необходимости править вручную).
* datasource → null, правит ссылки на дашборды.
