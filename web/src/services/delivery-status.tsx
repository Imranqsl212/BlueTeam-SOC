import { useRussian } from '../language'
import { formatWindow } from '../operations/model'
import { stamp, translate } from './model'
import { forState, hasQueue, newer, older, states } from './delivery-query'
import type { Snapshot, DeliveryQuery, QueueSummary } from './types'

export function DeliveryHealth({ data }: { data: Snapshot }) {
  const ru = useRussian(),
    t = translate(ru)
  const queue = hasQueue(data) ? data : undefined
  return (
    <>
      <dl className="svc-facts">
        <div>
          <dt>{t('Pending', 'Ожидают')}</dt>
          <dd>{data.pending}</dd>
        </div>
        {queue && (
          <div>
            <dt>{t('Paused', 'На паузе')}</dt>
            <dd>{queue.paused}</dd>
          </div>
        )}
        {queue && (
          <div>
            <dt>{t('Receiver unavailable', 'Получатель недоступен')}</dt>
            <dd data-tone={queue.unavailable ? 'warn' : ''}>{queue.unavailable}</dd>
          </div>
        )}
        <div>
          <dt>{t('Failed', 'Ошибки')}</dt>
          <dd data-tone={data.failed ? 'high' : ''}>{data.failed}</dd>
        </div>
        {queue && (
          <div>
            <dt>{t('Accepted by channel', 'Принято каналом')}</dt>
            <dd>{queue.accepted}</dd>
          </div>
        )}
        <div>
          <dt>{t('Queue overflow · total', 'Переполнение очереди · всего')}</dt>
          <dd data-tone={data.dropped ? 'high' : ''}>{data.dropped}</dd>
        </div>
      </dl>
      {queue && (
        <div>
          {queue.pending > 0 && queue.oldest_pending_at && (
            <p>
              {t('Oldest pending cycle', 'Самый долгий незавершённый цикл')} ·{' '}
              <strong>
                {queue.oldest_pending_seconds === 0
                  ? t('<1 s', '<1 с')
                  : formatWindow(queue.oldest_pending_seconds, ru)}
              </strong>{' '}
              · {stamp(queue.oldest_pending_at)}
            </p>
          )}
          <small>
            {t(
              'Counts cover retained deliveries. Paused routes and unavailable receivers are included in pending. Overflow is cumulative.',
              'Счётчики охватывают сохранённую историю. В ожидание входят приостановленные маршруты и недоступные получатели. Переполнение считается за всё время.',
            )}
          </small>
        </div>
      )}
    </>
  )
}

type Props = {
  query: DeliveryQuery
  queue: Snapshot & QueueSummary
  busy: boolean
  move: (query: DeliveryQuery) => void
}
export function DeliveryPages({ query, queue, busy, move }: Props) {
  const t = translate(useRussian())
  const prev = newer(query),
    next = older(query, queue.next_before)
  if (!prev && !next) return null
  return (
    <div className="svc-actions">
      <button type="button" disabled={busy || !prev} onClick={() => prev && move(prev)}>
        {t('Newer deliveries', 'Более новые')}
      </button>
      <button type="button" disabled={busy || !next} onClick={() => next && move(next)}>
        {t('Older deliveries', 'Более ранние')}
      </button>
    </div>
  )
}
export function DeliveryFilter({ query, queue, busy, move, loading }: Props & { loading: boolean }) {
  const t = translate(useRussian())
  const labels = {
    all: t('All', 'Все'),
    pending: t('Pending', 'Ожидают'),
    paused: t('Paused', 'На паузе'),
    unavailable: t('Receiver unavailable', 'Получатель недоступен'),
    failed: t('Failed', 'Ошибки'),
    accepted: t('Accepted by channel', 'Принято каналом'),
  }
  return (
    <div className="svc-spread">
      <label>
        {t('Delivery state', 'Статус доставки')}
        <select
          value={query.state}
          disabled={busy}
          onChange={(event) => move(forState(event.target.value))}
        >
          {states.map((state) => (
            <option key={state} value={state}>
              {labels[state]} · {state === 'all' ? queue.total : queue[state]}
            </option>
          ))}
        </select>
      </label>
      {!loading && (
        <>
          <p>
            {t('Shown', 'Показано')} · {queue.visible} / {queue.matching}
          </p>
          <DeliveryPages {...{ query, queue, busy, move }} />
        </>
      )}
    </div>
  )
}
