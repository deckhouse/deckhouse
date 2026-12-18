---
title: "Структура модуля"
permalink: ru/architecture/module-development/structure/
lang: ru
description: Структура директорий модуля Deckhouse Platform — charts, CRD, docs, хуки, образы, OpenAPI-схемы, шаблоны и метаданные module.yaml.
---

Исходный код модуля и правила его сборки должны находиться в директории с определённой структурой. Ближайший аналог — Helm chart.

Не все папки и файлы модуля обязательны. Кратко, можно руководствоваться следующим:
- Создайте файл [module.yaml](#moduleyaml), в котором опишите метаданные модуля.
- В папке [templates](#templates) разместите шаблоны Helm, которые будут применяться в кластере.

  Если необходимо чтобы объекты, создаваемые модулем, меняли своё поведение в зависимости от каких-либо параметров модуля, определите необходимые параметры [в спецификации](#config-valuesyaml) и используйте их в шаблонах.
- В папке [images](#images) разместите инструкции по сборке образов контейнеров, используемых модулем.

  Если в шаблонах используются только адреса *внешних* образов, папку можно не создавать.
- Если модуль должен реагировать на события или взаимодействовать с Kubernetes API, то необходимо создать [хуки](../../../glossary.html#module-hook), которые разместить в папке [hooks](#hooks).
- Разместите документацию к модулю в папке [docs](#docs). Если документация модуля отсутствует, то модуль не появится в списке модулей в веб-интерфейсе документации в кластере.
- Если у модуля есть вспомогательные чарты Helm, разместите их в папке [charts](#charts).
- Если модуль должен создавать кастомные ресурсы (CRD), разместите их спецификации в папке [crds](#crds).

Мы подготовили репозиторий [шаблона модуля](https://github.com/deckhouse/modules-template/), содержащий структуру файлов и директорий, с которой мы рекомендуем начинать разработку модуля.

Далее на этой странице вы найдёте более подробное описание структуры директорий и файлов модуля.

<details markdown="0"><summary>Пример структуры папки модуля...</summary>
<div markdown="1">

Пример структуры папки модуля, содержащий правила сборки и публикации с помощью GitHub Actions:  

```tree
📁 my-module/
├─ 📁 .github/
│  ├─ 📁 workflows/
│  │  ├─ 📝 build_dev.yaml
│  │  ├─ 📝 build_prod.yaml
│  │  ├─ 📝 checks.yaml
│  │  ├─ 📝 deploy_dev.yaml
│  │  └─ 📝 deploy_prod.yaml
├─ 📁 .werf/
│  ├─ 📁 workflows/
│  │  ├─ 📝 base-images.yaml
│  │  ├─ 📝 bundle.yaml
│  │  ├─ 📝 images.yaml
│  │  ├─ 📝 images-digest.yaml
│  │  ├─ 📝 batch-go.yaml
│  │  └─ 📝 release.yaml
├─ 📁 charts/
│  └─ 📁 helm_lib/
├─ 📁 crds/
│  ├─ 📝 crd1.yaml
│  ├─ 📝 doc-ru-crd1.yaml
│  ├─ 📝 crd2.yaml
│  └─ 📝 doc-ru-crd2.yaml
├─ 📁 docs/
│  ├─ 📝 README.md
│  ├─ 📝 README.ru.md
│  ├─ 📝 EXAMPLES.md
│  ├─ 📝 EXAMPLES.ru.md
│  ├─ 📝 CONFIGURATION.md
│  ├─ 📝 CONFIGURATION.ru.md
│  ├─ 📝 CR.md
│  ├─ 📝 CR.ru.md
│  ├─ 📝 FAQ.md
│  ├─ 📝 FAQ.ru.md
│  ├─ 📝 ADVANCED_USAGE.md
│  └─ 📝 ADVANCED_USAGE.ru.md
├─ 📁 hooks/
│  ├─ 📁 batch/
│  │  ├─ 📁 my-hooks/
│  │  │  ├─ 📝 my-hook1.go
│  │  │  └─ 📝 my-hook2.go
│  │  ├─ 📝 go.mod
│  │  ├─ 📝 go.sum
│  │  ├─ 📝 main.go
├─ 📁 images/
│  ├─ 📁 nginx
│  │  └─ 📝 Dockerfile
│  └─ 📁 backend
│     └─ 📝 werf.inc.yaml
├─ 📁 lib/
│  └─ 📁 python/
│     └─ 📝 requirements.txt
├─ 📁 openapi/
│  ├─ 📁 conversions
│  │  ├─ 📁 testdata
│  │  │  ├─ 📝 v1-1.yaml
│  │  │  └─ 📝 v2-1.yaml
│  │  ├─ 📝 conversions_test.go
│  │  └─ 📝 v2.yaml
│  ├─ 📝 config-values.yaml
│  ├─ 📝 doc-ru-config-values.yaml
│  └─ 📝 values.yaml
├─ 📁 templates/
│  ├─ 📝 a.yaml
│  └─ 📝 b.yaml
├─ 📝 .helmignore
├─ 📝 Chart.yaml
├─ 📝 module.yaml
├─ 📝 werf.yaml
└─ 📝 werf-giterminism.yaml
```

</div>
</details>

## charts

В папке `/charts` находятся вспомогательные чарты Helm, которые используются при рендере шаблонов.

У Deckhouse Platform существует собственная библиотека для работы с шаблонами – [lib-helm](https://github.com/deckhouse/lib-helm). О возможностях библиотеки можно почитать [в репозитории lib-helm](https://github.com/deckhouse/lib-helm/blob/main/charts/helm_lib/README.md). Чтобы положить библиотеку в модуль, загрузите [tgz-архив](https://github.com/deckhouse/lib-helm/releases/) с нужным релизом и переместите его в директорию `/charts` модуля.

## crds

В этой директории лежат [*CustomResourceDefinition*](https://kubernetes.io/docs/tasks/extend-kubernetes/custom-resources/custom-resource-definitions/) (CRD), которые используются компонентами модуля. CRD обновляются каждый раз, когда запускается модуль, если есть обновления.

Вложенные директории в папке `/crds` игнорируются.

{% alert level="info" %}
Если ресурсы вашего модуля содержат поля со ссылками на cluster-wide-ресурсы (например, StorageClass, ClusterIssuer или ClusterRole), зарегистрируйте такие поля с помощью GrantableClusterResourceReference. Это позволяет проверять доступность указанных cluster-wide-ресурсов для проекта и при необходимости автоматически подставлять значения по умолчанию. Подробнее о механизме управления доступом к cluster-wide-ресурсам — [в документации модуля `multitenancy-manager`](/modules/multitenancy-manager/#управление-доступом-к-cluster-wide-ресурсам).
{% endalert %}

Чтобы отобразить CRD из директории `/crds` в документации на сайте или модуле documentation в кластере, выполните следующие шаги:
* Создайте файл перевода со структурой аналогичной исходному файлу ресурса:
  - оставьте только параметры `description`, в которых укажите текст перевода;
  - используйте префикс `doc-ru-` в названии: например `/crds/doc-ru-crd.yaml` для `/crds/crd.yaml`.
* Создайте файлы `/docs/CR.md` и `/docs/CR.ru.md`.

## docs

{% alert %}
Статус [жизненного цикла](../versioning/#жизненный-цикл-модуля) модуля указывается в [module.yaml](#moduleyaml). [Доступность модуля](../../../glossary.html#module-accessibility) в [редакциях](../../../glossary.html#edition) Deckhouse Platform не определяется разработчиком модуля.
{% endalert %}

В папке `/docs` находится документация к модулю. Следующие вложенные директории в папке docs игнорируются при сборке документации:

- `internal`
- `internals`
- `development`
- `dev`

Следующие файлы обязательны:

* `README.md` и `README.ru.md` — описание, для чего нужен модуль, какую проблему он решает и общие архитектурные принципы.

  Метаданные файла ([front matter](https://gohugo.io/content-management/front-matter/)) в виде YAML-структуры должны быть во всех языковых версиях файла. Параметры, доступные для использования в метаданных:
  - `title` — **(рекомендуется)** Заголовок страницы описания модуля. Пример — "Веб-консоль администратора Deckhouse". Он же используется в навигации, если не указан параметр `linkTitle`.
  - `menuTitle` — **(желательно)** Название модуля в меню слева на странице (sidebar). Пример — "Deckhouse Admin". Если отсутствует, то используется название директории или репозитория, например `deckhouse-admin`.
  - `linkTitle` — **(опционально)** Отдельный заголовок для навигации, если, например, `title` очень длинный. Если отсутствует, то используется параметр `title`.
  - `description` — **(желательно)** Краткое уникальное описание содержимого страницы (до 150 символов). Не повторяет `title`. Служит продолжением названия и раскрывает его детальнее. Используется при генерации превью-ссылок и индексации поисковыми системами. Пример — «Модуль позволяет полностью управлять кластером Kubernetes через веб-интерфейс, имея только навыки работы мышью.»
  
  <div markdown="0">
  <details><summary>Пример метаданных...</summary>
  <div class="highlight">
  <pre class="highlight">
  <code>---
  title: "Веб-консоль администратора Deckhouse"
  menuTitle: "Deckhouse Admin"
  description: "Модуль позволяет полностью управлять кластером Kubernetes через веб-интерфейс, имея только навыки работы мышью."
  ---</code>
  </pre>
  </div>
  </details>
  </div>

Следующие файлы не обязательны, но имеют [предопределённое](https://github.com/deckhouse/deckhouse/blob/main/docs/site/backends/docs-builder-template/data/helpers.yaml#L1) название пункта в sidebar (меню слева) и заголовок страницы:

* `EXAMPLES.md` и `EXAMPLES.ru.md` — примеры конфигурации модуля с описанием.
  
  Метаданные файла ([front matter](https://gohugo.io/content-management/front-matter/)) в виде YAML-структуры должны быть во всех языковых версиях файла. Параметры, доступные для использования в метаданных:
  - `title` – **(рекомендуется)** Заголовок страницы. Пример: "Примеры". Он же используется в навигации, если нет `linkTitle`.
  - `description` – **(желательно)** Краткое уникальное описание содержимого страницы (до 150 символов). Не повторяет `title`. Служит продолжением названия и раскрывает его детальнее. Используется при генерации превью-ссылок, индексации поисковиками. Пример: "Примеры хранения секретов в нейронной сети с автоматической подстановкой в мысли при общении."
  - `linkTitle` – **(опционально)** Отдельный заголовок для навигации, если, например, `title` очень длинный. Если отсутствует, то используется `title`.  

  <div markdown="0">
  <details><summary>Пример метаданных...</summary>
  <div class="highlight">
  <pre class="highlight">
  <code>---
  title: "Примеры"
  description: "Примеры хранения секретов в нейронной сети с автоматической подстановкой в мысли при общении."
  ---</code>
  </pre>
  </div>
  </details>
  </div>

* `FAQ.md` и `FAQ.ru.md` — часто задаваемые вопросы, касающиеся эксплуатации модуля ("Какой сценарий выбрать: А или Б?").
  
  Метаданные файла ([front matter](https://gohugo.io/content-management/front-matter/)) в виде YAML-структуры должны быть во всех языковых версиях файла. Параметры, доступные для использования в метаданных:
  - `title` – **(рекомендуется)** Заголовок страницы.
  - `description` – **(желательно)** Краткое уникальное описание содержимого страницы (до 150 символов).
  - `linkTitle` – **(опционально)** Отдельный заголовок для навигации, если, например, `title` очень длинный. Если отсутствует, то используется `title`.  

  <div markdown="0">
  <details><summary>Пример метаданных...</summary>
  <div class="highlight">
  <pre class="highlight">
  <code>---
  title: "Часто задаваемые вопросы"
  description: "Часто задаваемые вопросы и ответы на них."
  ---</code>
  </pre>
  </div>
  </details>
  </div>
  
* `ADVANCED_USAGE.md` и `ADVANCED_USAGE.ru.md` — расширенные инструкции по использованию и отладке модуля.
  
  Метаданные файла ([front matter](https://gohugo.io/content-management/front-matter/)) в виде YAML-структуры должны быть во всех языковых версиях файла. Параметры, доступные для использования в метаданных:
  - `title` – **(рекомендуется)** Заголовок страницы.
  - `description` – **(желательно)** Краткое уникальное описание содержимого страницы (до 150 символов).
  - `linkTitle` – **(опционально)** Отдельный заголовок для навигации, если, например, `title` очень длинный. Если отсутствует, то используется `title`.  

  <div markdown="0">
  <details><summary>Пример метаданных...</summary>
  <div class="highlight">
  <pre class="highlight">
  <code>---
  title: "Отладка модуля"
  description: "В разделе разбираются все шаги по отладке модуля."
  ---</code>
  </pre>
  </div>
  </details>
  </div>
  
* `CR.md` и `CR.ru.md` — файлы для генерации ресурсов из папки `/crds/`. Добавьте эти файлы, если необходима генерация ресурсов из папки `/crds` модуля.

  <div markdown="0">
  <details><summary>Пример метаданных...</summary>
  <div class="highlight">
  <pre class="highlight">
  <code>---
  title: "Кастомные ресурсы"
  ---</code>
  </pre>
  </div>
  </details>
  </div>

* `CONFIGURATION.md` и `CONFIGURATION.ru.md` — файлы для рендеринга OpenAPI-спецификаций из файлов `/openapi/config-values.yaml` и `/openapi/doc-<LANG>-config-values.yaml`. Добавьте эти файлы, если необходима генерация таких спецификаций.

  <div markdown="0">
  <details><summary>Пример метаданных...</summary>
  <div class="highlight">
  <pre class="highlight">
  <code>---
  title: "Настройки модуля"
  ---</code>
  </pre>
  </div>
  </details>
  </div>
  
Все изображения, PDF-файлы и другие медиафайлы нужно хранить в директории `/docs` или её подкаталогах (например, `/docs/images/`). Все ссылки на файлы должны быть относительными.

Для каждого языка нужен файл с соответствующим суффиксом. Например, `image1.jpg` и `image1.ru.jpg`. Используйте ссылки:
- `[image1](image1.jpg)` в англоязычном документе;
- `[image1](image1.ru.jpg)` в русскоязычном документе.

## hooks

В директории `/hooks/batch` находятся [хуки](../../../glossary.html#module-hook) модуля. Хук — это исполняемый файл, выполняемый при реакции на событие. Хуки используются модулем также для динамического взаимодействия с API Kubernetes. Например, они могут быть использованы для обработки событий, связанных с созданием или удалением объектов в кластере.

[Познакомьтесь](../#прежде-чем-начать) с концепцией хуков, прежде чем начать разрабатывать свой собственный хук. Для ускорения разработки хуков можно воспользоваться [Go-библиотекой](https://github.com/deckhouse/module-sdk) от команды Deckhouse.

{% raw %}
Требования к работе хука:
- При запуске с аргументами `hook config` должна выводиться конфигурация хуков в формате JSON.
- При запуске с аргументами `hook list` должен выводиться список всех хуков с их порядковым номером.
- При запуске с аргументами `hook run 0` должна выполняться логика хука под номером 0.

Файлы хуков должны иметь права на выполнение. Добавьте их командой `chmod +x <путь до файла с хуком>`.

В репозитории [шаблона модуля](https://github.com/deckhouse/modules-template/) можно найти примеры хуков на Go. Примеры хуков на Go также можно найти в [SDK](https://github.com/deckhouse/module-sdk/tree/main/examples).

## images

В директории `/images` находятся инструкции по сборке образов контейнеров модуля. На первом уровне находятся директории для файлов, используемых при создании образа контейнера, на втором — контекст для сборки.

Существует два способа описания образа контейнера:

1. [Dockerfile](https://docs.docker.com/engine/reference/builder/) — файл, который содержит команды для быстрой сборки образов. Если необходимо собрать приложение из исходного кода, поместите его рядом с Dockerfile и включите его в образ с помощью команды `COPY`.
1. Файл `werf.inc.yaml`, который является аналогом [секции описания образа из `werf.yaml`](https://werf.io/documentation/v1.2/reference/werf_yaml.html#L33).

Имя образа совпадает с именем директории для этого модуля, записанным в нотации *camelCase* с маленькой буквы. Например, директории `/images/echo-server` соответствует имя образа `echoServer`.

Собранные образы имеют content-based теги, которые можно использовать в сборке других образов. Чтобы использовать content-based теги образов, [подключите библиотеку lib-helm](#charts). Вы также можете воспользоваться другими функциями [библиотеки helm_lib](https://github.com/deckhouse/lib-helm/tree/main/charts/helm_lib) Deckhouse Platform.

Пример использования content-based тега образа в Helm-чарте:

```yaml
image: {{ include "helm_lib_module_image" (list . "<имя образа>") }}
```

## openapi

### conversions

В директории `/openapi/conversions` находятся файлы конверсий параметров модуля и их тесты.

Конверсии параметров модуля позволяют конвертировать OpenAPI-спецификацию параметров модуля одной версии в другую. Конверсии могут быть необходимы в случаях, когда в новой версии OpenAPI-спецификации параметр переименовывается или переносится в другое место.

Каждая конверсия возможна только между двумя смежными версиями (например с первой версии на вторую). Конверсий может быть несколько, и цепочка конверсий должна последовательно покрывать все версии спецификации параметров модуля, без "пропусков".

Файл конверсии — это YAML-файл с именем `v<N>.yaml` или `v<N>.yml`, где `<N>` — версия конверсии. Его структура:

```yaml
# Номер версии спецификации параметров модуля, в которую преобразовываются данные при конверсии.
version: N
# Набор выражений jq, которые используются при конверсии в кластере для автоматического преобразования 
# параметров модуля предыдущей версии.
conversions: []
# Описание действий (на двух языках), которые необходимо выполнить, чтобы преобразовать данные 
# из предыдущей версии спецификации параметров модуля. 
description:
  ru: ""
  en: ""
```

Описание действий, указываемое в секции description файла конверсий, должно быть понятным и содержать информацию о том, какие параметры и в каком порядке нужно изменить в спецификации параметров модуля, чтобы перейти к новой версии.

Пример файла конверсии параметров модуля `v2.yaml`, где в версии 2 удаляется параметр `.auth.password`:

```yaml
version: 2
conversions:
  - del(.auth.password) | if .auth == {} then del(.auth) end
description:
  ru: "Удалите `.auth.password`, затем `auth`, если он пуст."
  en: "Remove `.auth.password`, then `auth` if empty."
```

#### Тесты конверсий

Для написания тестов конверсий можно использовать функцию `conversion.TestConvert`, которой нужно передать:
- путь до исходного файла конфигурации (версия до конвертации);
- путь до ожидаемого файла конфигурации (версия после конвертации).

[Пример](https://github.com/deckhouse/deckhouse/blob/main/modules/300-prometheus/openapi/conversions/conversions_test.go) теста конверсии.

### config-values.yaml

Необходим для проверки параметров модуля, которые пользователь может настроить через [ModuleConfig](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#moduleconfig).

Чтобы схема была представлена в документации на сайте или в модуле documentation в кластере, создайте:
- файл `doc-ru-config-values.yaml` со структурой, аналогичной структуре файла `config-values.yaml`. В файле `doc-ru-config-values.yaml` оставьте только переведенные параметры description;
- файлы `/docs/CONFIGURATION.md` и `/docs/CONFIGURATION.ru.md` — это включит показ данных из файлов `/openapi/config-values.yaml` и `/openapi/doc-ru-config-values.yaml`.

Пример схемы `/openapi/config-values.yaml` с одним настраиваемым параметром `nodeSelector`:

```yaml
type: object
properties:
  nodeSelector:
    type: object
    additionalProperties:
      type: string
    description: |
      The same as the Pods' `spec.nodeSelector` parameter in Kubernetes.

      If the parameter is omitted or `false`, `nodeSelector` will be determined
      automatically.</code>
```

Пример файла `/openapi/doc-ru-config-values.yaml` для русскоязычного перевода схемы:

```yaml
properties:
  nodeSelector:
    description: |
      Описание на русском языке. Разметка Markdown.</code>
```

#### Валидации x-deckhouse-validations (CEL)

При разработке модуля для Deckhouse Platform вы можете использовать расширение OpenAPI `x-deckhouse-validations` для описания сложных правил валидации параметров модуля на языке Common Expression Language (CEL).

При использовании таких правил валидации учитывайте следующие особенности:

- Валидации можно размещать как на корневом уровне, так и внутри любого свойства (в том числе внутри объектов, массивов и additionalProperties).
- В выражениях доступны все параметры текущего уровня через переменную `self`.
- Прежнее значение того же уровня доступно через переменную `oldSelf`. Правила, использующие `oldSelf`, считаются правилами перехода и проверяются только при обновлении (когда на этом уровне есть прежнее значение); при первичном создании или для впервые появившегося поддерева такие правила автоматически пропускаются. Поведение совпадает с `x-kubernetes-validations`.
- Валидация работает рекурсивно: все вложенные объекты, массивы и карты также могут содержать свои `x-deckhouse-validations`.
- Поддерживаются скалярные типы, массивы, объекты и карты (`additionalProperties`).
- В случае множественных ошибок валидации пользователю будут показаны все сообщения из соответствующих правил.

##### Примеры правил

Ниже представлены примеры описаний сложных правил валидации на языке CEL:

- Проверка попадания значения параметра в диапазон:
  
  ```yaml
  type: object
  properties:
    replicas:
      type: integer
    minReplicas:
      type: integer
    maxReplicas:
      type: integer
  x-deckhouse-validations:
    - expression: "self.minReplicas <= self.replicas && self.replicas <= self.maxReplicas"
      message: "replicas должно быть между minReplicas и maxReplicas"
  ```

- Проверка наличия ключа:
  
  ```yaml
  - expression: "'Available' in self.stateCounts"
    message: "Должен быть ключ Available"
  ```

- Проверка, что хотя бы один из двух списков не пуст:
  
  ```yaml
  - expression: "(self.list1.size() == 0) != (self.list2.size() == 0)"
    message: "Ровно один из списков должен быть непустым"
  ```

- Проверка значения по регулярному выражению:
  
  ```yaml
  - expression: "self.details.all(key, self.details[key].matches('^[a-zA-Z]*$'))"
    message: "Все значения должны содержать только буквы"
  ```

- Объявление поля неизменяемым (immutable) через переменную `oldSelf` (transition rule):

  ```yaml
  type: object
  properties:
    clusterDomain:
      type: string
  x-deckhouse-validations:
    - expression: "self.clusterDomain == oldSelf.clusterDomain"
      message: "Поле clusterDomain нельзя изменить после создания"
  ```

  Правило проверяется только на обновлении: при первичном создании (когда прежнего значения ещё нет) оно пропускается автоматически — так же, как правило перехода в `x-kubernetes-validations`.

- Запрет удалять элементы из списка (список можно только дополнять):

  ```yaml
  - expression: "oldSelf.items.all(x, x in self.items)"
    message: "Из items нельзя удалять элементы, можно только добавлять"
  ```

##### Валидация скалярных значений и массивов

Валидации скалярных значений и массивов имеют следующие особенности:

- Если свойство — скаляр (например, число или строка), то в выражении CEL переменная `self` будет этим значением.
- Если свойство — массив, то `self` будет массивом, и можно использовать методы `.size()`, `.all()`, `.exists()` и т.д.

Пример для массива:

```yaml
type: object
properties:
  items:
    type: array
    items:
      type: string
    x-deckhouse-validations:
      - expression: "self.size() > 0"
        message: "Список items не должен быть пустым"
```

##### Валидация additionalProperties (map)

Для объектов с additionalProperties (map) можно валидировать ключи и значения через методы `.all(key, ...)`, `.exists(key, ...)` и т.д.

Пример:

```yaml
type: object
properties:
  mymap:
    type: object
    additionalProperties:
      type: integer
    x-deckhouse-validations:
      - expression: "self.all(key, self[key] > 0)"
        message: "Все значения в mymap должны быть больше 0"
```

### values.yaml

Необходим для проверки исходных данных при рендере шаблонов без использования дополнительных функций Helm chart.
Ближайший аналог — [schema-файлы](https://helm.sh/docs/topics/charts/#schema-files) из Helm.

В `values.yaml` можно автоматически добавить валидацию параметров из `config-values.yaml`. В этом случае, минимальный `values.yaml` выглядит следующим образом:

```yaml
x-extend:
  schema: config-values.yaml
type: object
properties:
  internal:
    type: object
    default: {}
```

## templates

В директории `/templates` находятся [шаблоны Helm](https://helm.sh/docs/chart_template_guide/getting_started/).

* Для доступа к настройкам модуля в шаблонах используйте путь `.Values.<имяМодуля>`, а для глобальных настроек `.Values.global`. Имя модуля конвертируется в нотацию `camelCase`.

* Для упрощения работы с шаблонами используйте [lib-helm](https://github.com/deckhouse/lib-helm) – это набор дополнительных функций, которые облегчают работу с глобальными и модульными значениями.

* Доступы в registry из ресурса ModuleSource доступны по пути `.Values.<имяМодуля>.registry.dockercfg`.

* Чтобы использовать эти функции для пула образов в контроллерах, создайте секрет и добавьте его в соответствующий параметр: `"imagePullSecrets": [{"name":"registry-creds"}]`.

  ```yaml
  apiVersion: v1
  kind: Secret
  metadata:
    name: registry-creds
  type: kubernetes.io/dockerconfigjson
  data:
    .dockerconfigjson: {{ .Values.<имяМодуля>.registry.dockercfg }}
  ```

Модуль может иметь параметры, с помощью которых может менять своё поведение. Параметры модуля и схема их валидации описываются в OpenAPI-схемах в директории `/openapi`.

Настройки лежат в двух файлах: [`config-values.yaml`](#config-valuesyaml) и [`values.yaml`](#valuesyaml).

Пример OpenAPI-схемы можно найти в [шаблоне модуля](https://github.com/deckhouse/modules-template/blob/main/openapi/config-values.yaml).

## .helmignore

Исключите файлы из Helm-релиза с помощью `.helmignore`. В случае модулей Deckhouse Platform директории `/crds`, `/images`, `/hooks`, `/openapi` обязательно добавляйте в `.helmignore`, чтобы избежать превышения лимита размера Helm-релиза в 1 Мб.

## Chart.yaml

Файл для чарта, аналогичный [`Chart.yaml`](https://helm.sh/docs/topics/charts/#the-chartyaml-file) из Helm. Должен содержать, как минимум, параметр `name` с именем модуля и параметр `version` с версией.
Вы можете не создавать данный файл, Deckhouse создаст его автоматически.

Пример:

```yaml
name: echoserver
version: 0.0.1
dependencies:
- name: deckhouse_lib_helm
  version: 1.38.0
  repository: https://deckhouse.github.io/lib-helm
```

## module.yaml

Файл `module.yaml` в корне папки модуля содержит метаданные модуля.

Файл может отсутствовать, но рекомендуется его заполнить. Большинство метаданных будут доступны в объекте [Module](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#module) в кластере. Объект Module будет создан автоматически после настройки источника модулей (ресурс [ModuleSource](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#modulesource)) и успешной синхронизации.

Параметры, которые можно использовать в `module.yaml`:

| Параметр | Тип | Описание |
|---|---|---|
| `namespace` | Строка | Неймспейс, в котором будут развёрнуты компоненты модуля |
| `subsystems` | Массив строк | Список подсистем, к которым относится модуль |
| `accessibility` | Объект | Настройки доступности модуля |
| `accessibility.editions` | Объект | Настройки работы модуля в редакциях Deckhouse Platform |
| `accessibility.editions.available` | Булевый | Определяет доступность модуля в редакции Deckhouse Platform |
| `accessibility.editions.enabledInBundles` | Массив строк | Список наборов модулей, в которых модуль должен быть включён по умолчанию |
| `descriptions` | Объект | Произвольное текстовое описание назначения модуля |
| `descriptions.en` | Строка | Текстовое описание на английском языке |
| `descriptions.ru` | Строка | Текстовое описание на русском языке |
| `disable` | Объект | Параметры, связанные с поведением при отключении модуля |
| `disable.confirmation` | Булевый | Требовать подтверждение при отключении модуля |
| `disable.message` | Строка | Сообщение с информацией о том, что произойдёт при отключении модуля |

Если для отключения модуля требуется подтверждение (параметр `confirmation` установлен в `true`), то отключение будет возможно только в случае, если на соответствующем объекте ModuleConfig установлена аннотация `modules.deckhouse.io/allow-disabling=true`. Если такой аннотации нет, при попытке отключить модуль будет выведено предупреждение, включающее сообщение из параметра `message`.

Другие параметры `module.yaml`:

| Параметр | Тип | Описание |
|---|---|---|
| `name` | Строка, обязательный параметр | Имя модуля в Kebab Case. Например, `echo-server` |
| `exclusiveGroup` | Строка | Если несколько модулей имеют одно и то же значение этого параметра, то только один из них может быть активен в системе одновременно. Это предотвращает конфликты между модулями, выполняющими схожие или несовместимые задачи |
| `requirements` | Объект | [Зависимости](../dependencies/) модуля — условия, при которых Deckhouse Platform может запустить модуль |
| `requirements.deckhouse` | Строка | Зависимость от [версии Deckhouse Platform](../dependencies/#зависимость-от-версии-deckhouse-kubernetes-platform) |
| `requirements.kubernetes` | Строка | Зависимость от [версии Kubernetes](../dependencies/#зависимость-от-версии-kubernetes) |
| `requirements.modules` | Объект | Зависимость от [версий других модулей](../dependencies/#зависимость-от-версии-других-модулей) |
| `stage` | Строка | [Стадия жизненного цикла модуля](../versioning/#определение-стабильности-модуля). Допустимые значения: `Experimental`, `Preview`, `General Availability`, `Deprecated`. Если `stage` установлен в `Experimental`, модуль нельзя включить по умолчанию. Чтобы разрешить использовать такие модули, установите [соответствующий параметр](/modules/deckhouse/configuration.html#parameters-allowexperimentalmodules) в `true` |
| `tags` | Массив строк | Дополнительные теги модуля. Теги преобразуются в лейблы объекта [Module](../../../reference/api/global.html#parameters-modules) по шаблону `module.deckhouse.io/<TAG>=""`. Например, если указать два тега `test` и `example`, то объект Module получит лейблы `module.deckhouse.io/test=""` и `module.deckhouse.io/example=""` |
| `weight` | Число | Вес модуля. Влияет на порядок запуска модулей: модули с меньшим значением `weight` запускаются раньше. По умолчанию — `900`. На порядок запуска также влияют [зависимости модуля](../dependencies/) |
| `critical` | Булевый | Помечает модуль как критичный для начальной инициализации кластера. Такие модули (если они используются в кластере) запускаются в процессе начальной загрузки кластера, до того как кластер считается полностью готовым к работе. Остальные модули (не являющиеся критичными) запускаются только после того, как кластер полностью готов к работе. По умолчанию — `false` |

Пример описания метаданных модуля `hello-world`:

```yaml
name: hello-world
tags: ["test", "myTag"]
weight: 960
stage: "Experimental"
namespace: "test"
exclusiveGroup: "group"
subsystems:
  - test
  - test1
accessibility:
  editions:
    ee:
      available: true
      enabledInBundles:
        - Default
descriptions:
  en: "The module to say hello to the world."
  ru: "Модуль, который приветствует мир."
requirements:
  deckhouse: ">= 1.61"
  kubernetes: ">= 1.27"
disable:
  confirmation: true
  message: "Отключение этого модуля приведёт к удалению всех созданных им ресурсов."
```

### Настройка доступности модуля в редакциях Deckhouse Platform

Параметр `accessibility` позволяет задать редакции Deckhouse Platform и наборы модулей (bundles), в которых будет доступен модуль,
а также определить, будет ли он включаться по умолчанию.

```yaml
accessibility:
  editions:
    _default:
      available: true
      enabledInBundles:
        - Default
        - Managed
    ce:
      available: false
    ee:
      available: true
      enabledInBundles:
        - Managed   
```

{% endraw %}

Описание параметров:

- `accessibility` — *Объект.* Корневой блок настройки [доступности модуля](../../../glossary.html#module-accessibility).
- `editions` — *Объект.* Набор ключей с названиями [редакций](../../../glossary.html#edition).
  Для каждой редакции можно задать собственные настройки доступности.
- `_default` — *Объект.* Настройка по умолчанию, если отсутствует конфигурация для конкретной редакции.
- `available` — *Булевый.* Определяет, доступен ли модуль в рамках указанной редакции.
- `enabledInBundles` — *Массив строк.* [Наборы модулей](../../../glossary.html#module-bundle), в которых модуль будет включён по умолчанию.
  Поддерживаемые наборы модулей (состав каждого из наборов доступен [на этой странице](../../../admin/configuration/#наборы-модулей)):
  - `Default` — рекомендованный набор модулей для работы кластера.
    Включает средства мониторинга, контроля авторизации, организации работы сети и другие необходимые компоненты.
  - `Managed` — набор модулей для кластеров, управляемых [облачными провайдерами](../../../glossary.html#cloud-provider) (например, Google Kubernetes Engine).
  - `Minimal` — минимальный набор, включающий только текущий модуль.

    {% alert level="warning" %}
    Обратите внимание, что в этот набор не входят базовые модули (например, модуль работы с CNI).
    Без включения базовых модулей Deckhouse Platform может работать только в уже развёрнутом кластере.
    Список модулей, которые нужно включить вручную при установке, приведён в разделе [«Особенности работы с набором модулей Minimal»](../../../admin/configuration/#особенности-работы-с-набором-модулей-minimal).
    {% endalert %}
- Блоки с названиями редакций. Позволяют задать поведение модуля в указанных редакциях.
  Возможные значения: `be`, `ce`, `ee`, `se`, `se-plus`.

{% raw %}

#### Логика определения доступности модуля

Схема ниже показывает логику определения доступности и включения модуля в зависимости от настроек:

![Логика определения доступности модуля](../../../images/architecture/module-development/module_accessibility_ru.png)

#### Примеры конфигурации

В следующем примере конфигурации модуль будет недоступен во всех редакциях, кроме Deckhouse Platform Enterprise Edition.
В Deckhouse Platform Enterprise Edition модуль будет включён по умолчанию в наборе модулей `Managed`.

```yaml
accessibility:
  editions:
    _default:
      available: false
    ee:
      available: true
      enabledInBundles:
        - Managed
```

В следующем примере конфигурации модуль будет доступен во всех редакциях Deckhouse Platform.
В наборах модулей `Managed` и `Default` модуль будет включён по умолчанию.

```yaml
accessibility:
  editions:
    _default:
      available: true
      enabledInBundles:
        - Managed
        - Default
```

В следующем примере модуль будет доступен во всех редакциях Deckhouse Platform.
Модуль будет включён в наборах модулей `Default` и `Managed` во всех редакциях,
кроме Deckhouse Platform Basic Edition и Deckhouse Platform Community Edition.

```yaml
accessibility:
  editions:
    _default:                   
      available: true           
      enabledInBundles:         
        - Default
        - Managed
    be:
      available: false
    ce:                         
      available: false
```

{% endraw %}
