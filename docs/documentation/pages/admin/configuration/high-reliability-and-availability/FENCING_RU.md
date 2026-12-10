---
title: "Автоматическая эвакуация нагрузки с отказавшего узла (fencing)"
permalink: ru/admin/configuration/high-reliability-and-availability/fencing.html
description: "Как fencing останавливает узел, потерявший control plane, и переносит с него нагрузку, режимы fencing, включение для группы узлов и ограничения."
search: fencing, watchdog, softdog, отказ узла, taint out-of-service, FencingSLAProfile, FencingFailedNodeState
lang: ru
relatedLinks:
  - title: "Принцип работы механизма ColdStandby"
    url: vm-reliability.html#coldstandby
---

Механизм [fencing](../../../glossary.html#fencing) защищает кластер от последствий потери связи между узлом и control plane. Fencing останавливает недоступный узел, после чего Deckhouse Platform переносит нагрузку с узла. Это предотвращает одновременную работу нескольких экземпляров одной нагрузки на разных узлах, в частности подов StatefulSet и подов с томами ReadWriteOnce.

## Принцип работы

Механизм fencing состоит из двух компонентов:

- **fencing-agent** — работает на узлах кластера, контролирует доступность control plane и управляет [watchdog-таймером](../../../glossary.html#watchdog);
- **fencing-controller** — работает на [master-узлах](../../../glossary.html#master-node) и управляет переносом нагрузки с отказавших узлов.

Модуль [`node-manager`](/modules/node-manager/) разворачивает эти компоненты, если fencing включён хотя бы для одной [группы узлов](../../../glossary.html#node-group).

При отказе узла fencing работает следующим образом:

1. Fencing-agent активирует на узле watchdog-таймер (`/dev/watchdog`) и регулярно сбрасывает его, пока узел сохраняет связь с control plane.
1. Если связь с control plane отсутствует дольше порога, заданного режимом fencing, агент прекращает сбрасывать таймер. По истечении таймера происходит kernel panic, и узел останавливается. Если связь с control plane восстанавливается до истечения таймера, агент возобновляет его сброс, и узел продолжает работать.
1. Агенты остальных узлов обнаруживают отказ. Один из узлов, сохраняющих связь с control plane, подтверждает остановку отказавшего узла.
1. После подтверждения остановки или истечения времени ожидания, заданного режимом fencing, fencing-controller устанавливает на узел taint `node.kubernetes.io/out-of-service`.
1. Fencing-controller удаляет поды отказавшего узла, кроме подов DaemonSet и [статических подов](../../../glossary.html#static-pod), и ждёт отключения томов узла. После этого нагрузка, включая поды StatefulSet и поды с томами ReadWriteOnce, может быть запущена на других узлах.
1. После переноса нагрузки fencing-controller действует в зависимости от типа узла:
   - [`CloudEphemeral`](/modules/node-manager/cr.html#nodegroup-v1-spec-nodetype) — удаляет объект Node или Machine, после чего [облачный провайдер](../../../glossary.html#cloud-provider) создаёт новую машину;
   - остальные типы узлов, включая master-узлы — оставляет узел в остановленном состоянии с taint до его повторного запуска. Когда узел возвращается в кластер, fencing-controller снимает taint автоматически.

В FAQ модуля `node-manager` приведена дополнительная информация:

- [условия, при которых контроллер устанавливает taint, фазы инцидента и алерты](/modules/node-manager/faq.html#как-механизм-fencing-обрабатывает-разные-типы-узлов);
- [настройка fencing для группы узлов](/modules/node-manager/faq.html#как-настроить-fencing-для-группы-узлов);
- [работа fencing на master-узлах](/modules/node-manager/faq.html#как-fencing-работает-на-master-узлах).

## Режимы fencing

Режим fencing определяет время ожидания при потере связи с control plane и скорость реакции на отказ узла. Каждому режиму соответствует встроенный профиль FencingSLAProfile:

| Режим | Порог потери связи с control plane | Реакция на отказ | Доступность в Deckhouse Platform |
| --- | --- | --- | --- |
| `Critical` | 4,15 с | Около 12 с | Коммерческие [редакции](../../../glossary.html#edition) |
| `Normal` | 9,1 с | Около 30 с | Все редакции |
| `Slow` | 20,2 с | Около 60 с | Все редакции |
| `Disabled` | — | — | Все редакции |

По умолчанию fencing отключён (`Disabled`). В редакции Open/Community Edition режим `Critical` работает аналогично `Normal`.

Чем быстрее fencing реагирует на потерю связи, тем выше риск ложной остановки узла при медленной работе кластера. Для групп узлов с нестабильной сетью или высокой нагрузкой используйте режим `Slow`.

Режим `Watchdog` устарел и работает аналогично `Slow`. Параметр `spec.fencing.watchdog.timeout` также устарел и игнорируется.

## Включение fencing

Перед включением fencing убедитесь, что выполнены следующие условия:

- В кластере больше одного master-узла. Deckhouse Platform не позволяет включить fencing в [кластере с одним master-узлом](../../../glossary.html#single-master).
- Между InternalIP-адресами всех узлов кластера открыт порт `8500` по TCP и UDP. Агенты fencing используют его для обнаружения отказов. Остальные необходимые порты описаны в разделе [«Сетевое взаимодействие компонентов платформы»](../../../reference/network_interaction.html).

Чтобы включить fencing, задайте режим [в параметре `spec.fencing.mode`](/modules/node-manager/cr.html#nodegroup-v1-spec-fencing-mode) объекта NodeGroup.

Следующий пример включает режим `Normal` для группы узлов `worker`:

```yaml
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: worker
spec:
  nodeType: Static
  fencing:
    mode: Normal
```

Fencing-agent работает на всех узлах кластера, но включает watchdog-таймер только на узлах групп с режимом, отличным от `Disabled`. На узлах остальных групп агент только участвует в обнаружении отказов.

### Проверка работы fencing

Чтобы проверить работу [fencing](../../../glossary.html#fencing), выведите список узлов с состоянием `Fencing`. Команда и описание её вывода приведены в [FAQ модуля `node-manager`](/modules/node-manager/faq.html#как-проверить-состояние-fencing-на-узлах).

Чтобы просмотреть узлы, для которых зарегистрированы инциденты fencing, выполните следующую команду:

```shell
d8 k get fencingfailednodestates
```

Если команда не возвращает объекты, зарегистрированные инциденты fencing отсутствуют.

## Ограничения

Учитывайте следующие ограничения перед включением fencing:

| Ограничение | Описание |
| --- | --- |
| Временная недоступность control plane | При потере связи с control plane узлы могут сохранять работоспособность до 7,35 с в режиме `Critical`, до 21,6 с в `Normal` и до 45,7 с в `Slow`. При более длительной потере связи узлы с активированным [watchdog-таймером](../../../glossary.html#watchdog) могут остановиться |
| Остановленный узел не перезапускается | Deckhouse Platform устанавливает `kernel.panic=0` на узлах групп с включённым fencing. После остановки узел необходимо запустить вручную. Если на узле работает etcd, его также необходимо вернуть в кластер etcd вручную |
| Смена режима fencing | Deckhouse Platform не позволяет сменить режим [группы узлов](../../../glossary.html#node-group), пока хотя бы для одного узла этой группы существует объект FencingFailedNodeState. Дождитесь окончания инцидента |
| Жёсткая блокировка ядра | Модуль `softdog` — таймер того же ядра, которое он защищает. Если ядро жёстко заблокировано, узел не останавливается. Подробнее — [в FAQ модуля `node-manager`](/modules/node-manager/faq.html#каковы-ограничения-softdog) |
| Задержка обработки отказа [master-узла](../../../glossary.html#master-node) | При отказе master-узла taint устанавливается позднее, чем при отказе [worker-узла](../../../glossary.html#worker-node). Обычно с дополнительной задержкой в 10–20 секунд |
