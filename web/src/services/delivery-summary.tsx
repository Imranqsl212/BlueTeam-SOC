import { ArrowRight, Bell } from 'lucide-react'
import { useRussian } from '../language'
import { formatWindow } from '../operations/model'
import type { useReceipts } from './daily-status'
import { deliveryLabels } from './delivery'
import { deliveryOverview } from './delivery-overview'
import { stamp, translate } from './model'
import type { DeliveryState } from './types'

export type OpenDelivery = (filter: DeliveryState, id?: string) => void

export function DeliverySummary({
  receipts,
  from,
  open,
}: {
  receipts: ReturnType<typeof useReceipts>
  from: string
  open: OpenDelivery
}) {
  const ru = useRussian()
  const t = translate(ru)
  const data = receipts?.failed ? undefined : receipts?.data
  const summary = data && deliveryOverview(data, from)
  const row = summary?.row
  const labels = {
    off: t('Incident notifications off', 'Уведомления об инцидентах выключены'),
    unconfigured: t('No receiver configured', 'Получатель не настроен'),
    unconfirmed: t('No recent incident receipt', 'Нет недавних квитанций об инцидентах'),
    older: t('Last receipt predates this period', 'Последняя квитанция до начала периода'),
    accepted: t('Message accepted by channel', 'Сообщение принято каналом'),
    unavailable:
      row?.reason === 'receiver_storage_unavailable'
        ? t('Receiver could not save the message', 'Получатель не смог сохранить сообщение')
        : row?.reason === 'receiver_busy'
          ? t('Receiver busy or timed out', 'Получатель занят или не ответил вовремя')
          : t('Receiver unavailable', 'Получатель недоступен'),
    paused: t('Delivery paused', 'Доставка приостановлена'),
    pending: t('Delivery pending', 'Ожидается доставка'),
    failed: t('Failed deliveries', 'Есть ошибки доставки'),
  }
  const warning = receipts?.failed || data?.pending || data?.failed || data?.dropped
  const seconds = summary?.seconds
  const facts = [
    row && deliveryLabels(t).kinds[row.kind],
    row?.receiver,
    summary?.routing && labels[summary.routing],
    data?.pending && t('Pending', 'В очереди') + '\u00a0' + data.pending,
    seconds !== undefined &&
      t('Longest wait', 'Макс. ожидание') +
        '\u00a0' +
        (seconds ? formatWindow(seconds, ru) : t('<1 s', '<1 с')).replace(' ', '\u00a0'),
    data?.failed && t('Failed', 'С ошибкой') + '\u00a0' + data.failed,
    data?.dropped && t('Total dropped', 'Всего потеряно при переполнении') + '\u00a0' + data.dropped,
    row?.status === 'accepted' && stamp(row.accepted_at).replace(' UTC', '\u00a0UTC'),
    row?.status === 'accepted' &&
      !row.acknowledged_at &&
      t('No human acknowledgement', 'Нет подтверждения от человека'),
  ].filter(Boolean)
  return (
    <div className="svc-daily-channel" data-delivery-state={summary?.state}>
      <Bell size={18} aria-hidden="true" />
      <div>
        <h3 aria-live="polite" aria-atomic="true" data-tone={warning ? 'warn' : ''}>
          {summary
            ? labels[summary.state]
            : receipts
              ? t('Delivery state unavailable', 'Статус доставки недоступен')
              : t('Checking delivery…', 'Проверяем доставку…')}
        </h3>
        {!!facts.length && <p>{facts.join(' · ')}</p>}
      </div>
      {receipts && (
        <button
          type="button"
          data-receipt-id={row?.id}
          title={row?.id}
          onClick={() => open(summary?.filter || 'all', row?.id)}
        >
          {row?.id ? (
            <>
              {t('Open delivery', 'К доставке')} <code>{row.id.slice(0, 12)}…</code>
            </>
          ) : summary && summary.filter !== 'all' ? (
            t('Review queue', 'К очереди')
          ) : (
            t('Check channel', 'Проверить канал')
          )}
          <ArrowRight size={15} />
        </button>
      )}
    </div>
  )
}
