---
title: Fencing
description: Механизм, который изолирует узел, потерявший связь с кластером. Узел выключается, а при необходимости удаляется его объект Node, чтобы на нём не осталось работающей нагрузки в неопределённом состоянии.
lang: ru
---

Fencing останавливает узел, потерявший связь с control plane, с помощью watchdog-таймера. Затем fencing-controller устанавливает на остановленный узел taint `node.kubernetes.io/out-of-service`, удаляет его поды и, для узла, который заменяет облако, удаляет объект Node или Machine. Механизм включается для [группы узлов](glossary.html#node-group) с помощью [параметра `spec.fencing.mode`](/modules/node-manager/cr.html#nodegroup-v1-spec-fencing-mode) ресурса NodeGroup. Fencing необходим для работы механизма [ColdStandby](glossary.html#coldstandby): без него недоступная виртуальная машина остаётся на отказавшем узле и возобновляет работу вместе с ним.

Подробнее — в разделе [«Автоматическая эвакуация нагрузки с отказавшего узла (fencing)»](admin/configuration/high-reliability-and-availability/fencing.html).
