---
title: Триггер
description: Правило мониторинга, которое задаёт условия, при которых система мониторинга Deckhouse Platform создаёт [алерт](glossary.html#alert).
lang: ru
---

Триггер (alerting rule) содержит имя алерта и выражение на языке PromQL (`expr`), которое система мониторинга периодически вычисляет. Если условие выполняется в течение времени из поля `for`, алерт переходит в состояние `firing`. Триггеры объединяются в [группы правил](glossary.html#monitoring-rule-group) и создаются в [веб-интерфейсе Deckhouse](glossary.html#web-ui) или с помощью кастомных ресурсов модуля [`observability`](/modules/observability/).

Подробнее в разделе [«Алерты»](user/monitoring/alerts.html).
