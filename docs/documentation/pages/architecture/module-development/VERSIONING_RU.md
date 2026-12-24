---
title: "Версионирование модуля"
permalink: ru/architecture/module-development/versioning/
lang: ru
description: Семантическое версионирование, каналы обновлений и версионирование API для модулей Deckhouse Platform, включая этапы жизненного цикла модуля.
---

В Deckhouse Platform используется принцип [семантического версионирования](https://semver.org/lang/ru/) для модулей.

При выборе номера версии используйте следующие рекомендации:

- изменение **[патч-версии](../../../glossary.html#patch-version)** (например, c `0.0.1` на `0.0.2`) — исправление дефекта;
- изменение **[минорной версии](../../../glossary.html#minor-version)** (например, c `0.0.1` на `0.1.0`) — добавление новой функции;
- изменение **мажорной версии** (например, c `0.0.1` на `1.0.0`) — добавление функции, которая кардинально меняет возможности модуля; масштабное изменение интерфейса или завершение крупного этапа работы.

Перед номером версии в теге git и контейнере registry **всегда** добавляется буква "v". Например: `v0.0.73`, `v1.0.0`.

## Каналы обновлений

[Каналы обновлений](../../../glossary.html#release-channel) позволяют выпускать новую версию модуля постепенно, сначала для ограниченного числа пользователей, а затем для более широкой аудитории. Вы самостоятельно определяете, насколько стабильна новая версия и на какой канал обновлений её можно опубликовать.

Важно понимать, что выбор канала обновлений не определяет стабильность модуля в целом. Каналы являются инструментом доставки обновлений и определяют степень стабильности конкретного релиза.

При публикации новой версии модуля на [канал обновлений](../../../reference/release-channels.html) сначала используйте канал обновлений `Alpha`. Далее, если работа версии модуля не вызывает нареканий, публикуйте версию модуля последовательно на другие каналы обновлений, с учетом их стабильности: `Alpha` → `Beta` → `Early Access` → `Stable` → `Rock Solid`. Если версия модуля требует исправления ошибок, то публикация такой версии должна быть остановлена. После выпуска версии с исправлениями, необходимо повторить этап публикации версии начиная с канала обновлений `Alpha`.

### Порядок публикации новой версии

Рекомендуемая последовательность публикации версии модуля в каналах обновлений:

1. Опубликуйте новую версию модуля в канале `Alpha`.
1. Если версия работает стабильно, последовательно публикуйте ее в следующих каналах:
   `Beta` → `EarlyAccess` → `Stable` → `RockSolid`.
1. При возникновении ошибок остановите публикацию и исправьте их.
1. Повторите публикацию версии, начиная с канала `Alpha`.

## Жизненный цикл модуля

За время своего жизненного цикла модуль проходит следующие стадии:

- **Experimental** — экспериментальная версия. Функциональность модуля может сильно измениться. Совместимость с будущими версиями не гарантируется.
  > Модули на стадии `Experimental` по умолчанию включить нельзя.
  > Чтобы разрешить использовать такие модули установите [параметр `allowExperimentalModules`](/modules/deckhouse/configuration.html#parameters-allowexperimentalmodules) в `true`.
- **Preview** — предварительная версия. Функциональность модуля может измениться, но основные возможности сохранятся. Совместимость с будущими версиями обеспечивается, но может потребоваться миграция.
- **General Availability (GA)** — общедоступная версия. Модуль готов к использованию в production-средах.
- **Deprecated** — модуль устарел. Дальнейшее развитие прекращено, но уязвимости (CVE) по-прежнему устраняются.

## Определение стабильности модуля

В зависимости от [стадии жизненного цикла](../../../glossary.html#module-lifecycle-stage) модуля и канала обновлений, из которого была установлена версия модуля, общую стабильность можно определить по следующей таблице:

<table class="supported_versions table__small stability__table">
<thead class="versioning-table">
    <tr class="header-row">
      <th rowspan="2">Стадия жизненного цикла</th>
      <th colspan="5">Каналы обновлений</th>
    </tr>
    <tr class="sub-header">
      <th>Alpha</th>
      <th>Beta</th>
      <th class="middle">Early Access</th>
      <th>Stable</th>
      <th>Rock Solid</th>
    </tr>
  </thead>
  <tbody>
    <tr>
      <td><strong>Experimental</strong></td>
      <td class="stability__table--experiments"><span class="stability__table-label">Эксперименты</span></td>
      <td class="stability__table--experiments"><span class="stability__table-label">Эксперименты</span></td>
      <td class="stability__table--experiments"><span class="stability__table-label">Эксперименты</span></td>
      <td class="stability__table--pilot-operation"><span class="stability__table-label">Опытная эксплуатация</span></td>
      <td class="stability__table--pilot-operation"><span class="stability__table-label">Опытная эксплуатация</span></td>
    </tr>
    <tr>
      <td><strong>Preview</strong></td>
      <td class="stability__table--experiments"><span class="stability__table-label">Эксперименты</span></td>
      <td class="stability__table--limited-operation"><span class="stability__table-label">Ограниченная эксплуатация</span></td>
      <td class="stability__table--limited-operation"><span class="stability__table-label">Ограниченная эксплуатация</span></td>
      <td class="stability__table--industrial-operation"><span class="stability__table-label">Промышленная эксплуатация</span></td>
      <td class="stability__table--industrial-operation"><span class="stability__table-label">Промышленная эксплуатация</span></td>
    </tr>
    <tr>
      <td><strong>General Availability</strong></td>
      <td class="stability__table--experiments"><span class="stability__table-label">Эксперименты</span></td>
      <td class="stability__table--limited-operation"><span class="stability__table-label">Ограниченная эксплуатация</span></td>
      <td class="stability__table--limited-operation"><span class="stability__table-label">Ограниченная эксплуатация</span></td>
      <td class="stability__table--industrial-operation"><span class="stability__table-label">Промышленная эксплуатация</span></td>
      <td class="stability__table--critical-systems"><span class="stability__table-label">Промышленная эксплуатация в ответственных системах</span></td>
    </tr>
    <tr>
      <td><strong>Deprecated</strong></td>
      <td class="stability__table--discontinuation"><span class="stability__table-label">Отказ от использования</span></td>
      <td class="stability__table--discontinuation"><span class="stability__table-label">Отказ от использования</span></td>
      <td class="stability__table--discontinuation"><span class="stability__table-label">Отказ от использования</span></td>
      <td class="stability__table--discontinuation"><span class="stability__table-label">Отказ от использования</span></td>
      <td class="stability__table--discontinuation"><span class="stability__table-label">Отказ от использования</span></td>
    </tr>
  </tbody>
</table>

- **Эксперименты** — проверка функциональности, эксперименты и тестирование.
- **Опытная эксплуатация** — проверка функциональности, эксперименты и тестирование. Точечное использование опытными пользователями в окружениях, приравненных к production.
- **Ограниченная эксплуатация** — окружения разработки, пилотные проекты, малозначимые production-окружения.
- **Промышленная эксплуатация** — production-окружения и приравненные к ним.
- **Промышленная эксплуатация в ответственных системах** — критически важные production-окружения и приравненные к ним.
- **Отказ от использования** — необходимо выводить из использования.

Выводы:

- Модуль на стадии `Experimental` на канале `Stable` рекомендовано использовать в production-средах только ограниченно.
- Модуль на стадии `General Availability` на канале `Alpha` также не рекомендуется использовать в production-средах.
- Для production-сред подходят только модули, находящиеся на стадии `General Availability`, установленные из каналов `Early Access`, `Stable` или `Rock Solid`.
- Модули на стадии `Deprecated` рекомендуется заменить.

## Версионирование API

Модули в Deckhouse Platform используют кастомные ресурсы для взаимодействия с пользователями. Параметр `apiVersion` с версией API этих ресурсов обновляется в соответствии со следующими правилами:

- `v1alphaX` — недавно опубликованный API. Требуется проверка удобства использования, а также структуры и корректности настроек.
- `v1betaX` — API прошел первичное тестирование. Продолжается его логическое развитие и доработка.
- `v1stableX` — стабильная версия API. С этого момента его поля не удаляются из спецификации и правила валидации не меняются в сторону большей строгости.

При необходимости можно выпустить новую версию API v2, которая проходит те же этапы, но с префиксом `v2`. Важно помнить, что после выпуска версии `v1stableX` Kubernetes будет считать её более приоритетной, чем `alpha`- или `beta`-версии, до выпуска новой стабильной версии `v2stableX`. При выполнении команд `kubectl apply` и `kubectl edit` по умолчанию будет использоваться версия `v1stableX`.

### Выпуск новой версии API

Причины для выпуска новой версии:

- изменение структуры;
- обновление устаревших параметров.

Добавлять новые параметры можно без изменения версии.

### Автоматическая конвертация API

Для автоматической конвертации параметров модуля из одной версии в другую включите в модуль соответствующие [конверсии](../structure/#conversions).
Это может понадобиться, например, при переименовании или перемещении параметра в новой версии OpenAPI-спецификации.

### Рекомендации по выпуску новых версий CRD

При выходе новой версии CustomResourceDefinition (CRD) используйте следующие рекомендации:

- Установите предыдущим версиям CRD параметр `deprecated: true`. За подробностями о работе с устаревшими версиями CRD обратитесь [к документации Kubernetes](https://kubernetes.io/docs/tasks/extend-kubernetes/custom-resources/custom-resource-definition-versioning/#version-deprecation).
- Не меняйте [storage-версию](https://kubernetes.io/docs/tasks/extend-kubernetes/custom-resources/custom-resource-definition-versioning/#upgrade-existing-objects-to-a-new-stored-version), в которой данные хранятся внутри etcd, пока не пройдет как минимум два месяца после выхода новой версии.
