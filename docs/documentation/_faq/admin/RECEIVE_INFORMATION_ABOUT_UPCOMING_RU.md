---
title: Как заранее получать информацию о предстоящем обновлении?
subsystems:
  - deckhouse
lang: ru
editionsNotAvailable: [cse]
---

Получать заранее информацию об обновлении минорных версий Deckhouse Platform на канале обновлений можно следующими способами:

- Настроить [ручной режим обновлений](../admin/configuration/update/configuration.html#ручное-подтверждение-обновлений). В этом случае при появлении новой версии на канале обновлений загорится [алерт `DeckhouseReleaseIsWaitingManualApproval`](../reference/alerts.html#deckhouse-deckhousereleaseiswaitingmanualapproval), и в кластере появится новый [кастомный ресурс DeckhouseRelease](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#deckhouserelease).
- Настроить [автоматический режим обновлений](admin/configuration/update/configuration.html#автоматическое-обновление-всех-версий-auto) и указать минимальное время в [параметре `minimalNotificationTime`](/modules/deckhouse/configuration.html#parameters-update-notification-minimalnotificationtime), на которое будет отложено обновление. В этом случае при появлении новой версии на канале обновлений в кластере появится новый [кастомный ресурс DeckhouseRelease](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#deckhouserelease). Если указать URL в параметре [`update.notification.webhook`](/modules/deckhouse/configuration.html#parameters-update-notification-webhook), через указанный вебхук будет отправлено уведомление об предстоящем обновлении.
