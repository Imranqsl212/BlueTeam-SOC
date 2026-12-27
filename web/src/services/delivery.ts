import type { Delivery } from './types'
import type { Text } from './model'

export const cycleLimit = 3

// The backend decides whether the episode is current and may be retried.
// Bind the review to the exact failed delivery and cumulative attempt count.
export function retryPlan(item: Delivery | undefined, manage: boolean) {
  const cycles = item?.retry_count ?? 0
  if (
    !manage ||
    item?.retryable !== true ||
    item.status !== 'failed' ||
    (item.kind !== 'incident' && item.kind !== 'recovery') ||
    ![
      'receiver_busy',
      'receiver_storage_unavailable',
      'receiver_unavailable',
      'delivery_unconfirmed',
    ].includes(item.reason) ||
    !/^[a-f0-9]{64}$/.test(item.id) ||
    !item.case_id ||
    !item.receiver ||
    !!item.accepted_at ||
    !!item.acknowledged_at ||
    !Number.isSafeInteger(item.attempts) ||
    item.attempts <= 0 ||
    !Number.isSafeInteger(cycles) ||
    cycles < 0 ||
    cycles >= cycleLimit
  )
    return
  return {
    id: item.id,
    attempts: item.attempts,
    cycle: cycles + 1,
    kind: item.kind,
    caseID: item.case_id,
    receiver: item.receiver,
    route: item.route,
    rule: item.rule,
    severity: item.severity,
    created: item.created_at,
    reason: item.reason,
  }
}
export type RetryPlan = NonNullable<ReturnType<typeof retryPlan>>

export function sameRetry(a: RetryPlan, b?: RetryPlan) {
  return !!b && JSON.stringify(a) === JSON.stringify(b)
}

export function receiptReason(code: string, t: Text) {
  const reason: Record<string, string> = {
    receiver_busy: t(
      'The receiver timed out or is temporarily busy.',
      'Получатель занят или не ответил вовремя.',
    ),
    receiver_storage_unavailable: t(
      'The receiver could not save the notification. Check free space and local inbox capacity.',
      'Приёмник не смог сохранить уведомление. Проверьте свободное место и ёмкость локального ящика.',
    ),
    receiver_unavailable: t(
      'Check the connection and the configured receiver.',
      'Проверьте подключение и настройки получателя.',
    ),
    paused: t('The delivery route is paused.', 'Маршрут доставки приостановлен.'),
    receiver_rejected: t(
      'The receiver declined the delivery. Check its settings.',
      'Получатель отклонил сообщение. Проверьте его настройки.',
    ),
    delivery_unconfirmed: t(
      'The last attempt has no confirmed receipt. Check the receiver before retrying.',
      'По последней попытке нет подтверждения. Перед повтором проверьте получателя.',
    ),
    invalid_message: t('The message did not pass validation.', 'Сообщение не прошло проверку.'),
    invalid_receiver: t('Check the configured receiver.', 'Проверьте настройки получателя.'),
    incident_not_accepted: t(
      'The receiver has not accepted the original incident notification.',
      'Получатель не подтвердил исходное уведомление об инциденте.',
    ),
    stale_case: t(
      'The case changed. Review the current incident before notifying anyone.',
      'Дело изменилось. Перед отправкой проверьте актуальное состояние инцидента.',
    ),
  }
  return Object.hasOwn(reason, code) ? reason[code] : code
}

export function deliveryLabels(t: Text) {
  const kinds = {
    incident: t('Incident', 'Инцидент'),
    recovery: t('Recovery', 'Восстановление'),
    test: t('Test', 'Проверка'),
  }
  const states = {
    queued: t('Queued', 'В очереди'),
    retrying: t('Retry scheduled', 'Ожидает повтора'),
    sending: t('Sending', 'Отправляется'),
    accepted: t('Accepted by channel', 'Принято каналом'),
    failed: t('Delivery failed', 'Ошибка доставки'),
  }
  return { kinds, states }
}
