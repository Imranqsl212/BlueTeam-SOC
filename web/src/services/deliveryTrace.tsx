import { useState } from 'react'
import { AccessError, request, streamHeaders } from '../api'
import { useRussian } from '../language'
import { useAction, useRead } from './client'
import { servicePath, statusName, translate } from './model'
import { deliveryLabels, receiptReason } from './delivery'
import type { Delivery } from './types'
import './deliveryTrace.css'

type Receipt = { sent_at?: string; read_at?: string }
type Notice = {
  id: string
  kind: 'incident' | 'recovery'
  state: Delivery['status']
  attempts: number
  queued_at: string
  accepted_at?: string
  reason?: string
}
type Path = {
  reference: string
  position?: number
  service: string
  source: string
  received_at: string
  stored_at?: string
  projected_at?: string
  live: Receipt
  replay: Receipt
  checked_at: string
  source_state: string
  source_checked_at?: string
  source_ok_at?: string
  lag_ms: number
  service_dropped: number
  limited: boolean
  cases: { id: string; opened_at: string; trigger: boolean; notices: Notice[] }[]
}

type Props = { workspace: string; service: string; eventID: string; revoke: () => void }

async function checkStream({ workspace, service, eventID }: Props, signal: AbortSignal) {
  const headers = streamHeaders()
  if (headers['X-Workspace'] !== workspace) throw new AccessError('Workspace changed')
  const params = new URLSearchParams({ service, event: eventID })
  const response = await fetch('/api/v1/live?' + params, {
    headers,
    signal: AbortSignal.any([signal, AbortSignal.timeout(8000)]),
    redirect: 'error',
  })
  if (response.status === 401 || response.status === 403) throw new AccessError('Access changed')
  if (!response.ok || !response.headers.get('content-type')?.startsWith('text/event-stream'))
    throw new Error('Stream unavailable')
  // The single-frame endpoint closes after flushing one selected event.
  const lines = (await response.text()).split('\n')
  const frame = JSON.parse(lines.find((l) => l.startsWith('data: '))?.slice(6) || 'null')
  if (
    !frame?.cursor ||
    !lines.includes('id: ' + frame.cursor) ||
    !lines.includes('event: telemetry') ||
    frame.event?.id !== eventID ||
    frame.event.host !== service ||
    frame.event.workspace !== workspace ||
    streamHeaders()['X-Workspace'] !== workspace
  )
    throw new Error('Unexpected frame')
  const ack = await request<{ confirmed: number }>(
    servicePath(service) + '/trace/read',
    { cursors: [frame.cursor], replay: true },
    'POST',
    {},
    signal,
  )
  if (ack.confirmed !== 1) throw new Error('Read not confirmed')
}

export function DeliveryTrace(props: Props) {
  return <Trace key={JSON.stringify([props.workspace, props.service, props.eventID])} {...props} />
}

function Trace(props: Props) {
  const { service, eventID, revoke } = props
  const t = translate(useRussian())
  const [open, setOpen] = useState(false)
  const [revision, refresh] = useState(0)
  const read = useRead<Path>(
    open ? servicePath(service) + '/trace?id=' + encodeURIComponent(eventID) : '',
    revoke,
    revision,
    3000,
  )
  const replay = useAction(revoke, () => refresh((n) => n + 1))
  const d = read?.data
  const no = t('Unconfirmed', 'Не подтверждено')
  const clock = (s?: string) => (
    <>
      {s ? (
        <time dateTime={s} title={s}>
          {new Date(s).toISOString().replace('T', ' ').replace('Z', ' UTC')}
        </time>
      ) : (
        no
      )}
    </>
  )
  const stage = (label: string, ts?: string, position?: string | number) => (
    <li data-done={!!ts}>
      <span>{label}</span>
      <span>
        {clock(ts)}
        {ts && position && <small>#{position}</small>}
      </span>
    </li>
  )
  return (
    <details className="svc-trace" onToggle={(e) => setOpen(e.currentTarget.open)}>
      <summary>{t('Trace event delivery', 'Путь события')}</summary>
      <div className="svc-stack">
        {read?.failed && (
          <p role="alert" className="svc-warn">
            {t(
              'Connection lost. Showing the last confirmed state. Retrying…',
              'Связь прервана. Показано последнее подтверждённое состояние. Повторяем запрос…',
            )}
          </p>
        )}
        {!d && !read?.failed && <p role="status">{t('Reading the journal…', 'Читаем журнал…')}</p>}
        {d && (
          <>
            <p>
              <strong>{d.source}</strong> · <code>{d.reference}</code>
            </p>
            <p>
              {t('Last check', 'Последняя проверка')} · {clock(d.checked_at)}
              <br />
              {t('Source', 'Источник')} · {statusName(d.source_state, t)} ·{' '}
              {t('event delay', 'задержка события')} {d.lag_ms} {t('ms', 'мс')}
              <br />
              {t('Source checked', 'Проверка источника')} · {clock(d.source_checked_at)}
              <br />
              {t('Last successful read', 'Успешное чтение')} · {clock(d.source_ok_at)}
            </p>
            <ol aria-label={t('Event path', 'Этапы доставки')}>
              {stage(t('Received', 'Приём'), d.received_at, d.position)}
              {stage(t('Stored', 'Сохранение'), d.stored_at, d.position)}
              {stage(t('Indexed', 'Индексация'), d.projected_at, d.position)}
              {stage(t('Live stream flushed', 'Отправка по SSE'), d.live.sent_at, d.position)}
              {stage(t('Live client read', 'Чтение в браузере'), d.live.read_at, d.position)}
            </ol>
            {d.cases.length === 0 && (
              <p>
                {t(
                  'No linked case in the retained evidence.',
                  'В сохранённых данных нет связанного дела.',
                )}
              </p>
            )}
            {d.cases.map((c) => (
              <div key={c.id}>
                <ol>
                  {stage(
                    c.trigger
                      ? t('Case opened by this record', 'Запись открыла дело')
                      : t('Related case opened', 'Открыто связанное дело'),
                    c.opened_at,
                    c.id,
                  )}
                </ol>
                {!c.notices.length && (
                  <p>
                    {t(
                      'No retained notice for this case. Check routing, thresholds and queue limits.',
                      'В истории нет уведомления по делу. Проверьте маршрут, порог и лимит очереди.',
                    )}
                  </p>
                )}
                {c.notices.map((n) => (
                  <div key={n.id}>
                    <p>
                      {n.kind === 'incident'
                        ? t('Incident', 'Инцидент')
                        : t('Recovery', 'Восстановление')}{' '}
                      · {deliveryLabels(t).states[n.state] || n.state} · {t('attempts', 'попыток')}{' '}
                      {n.attempts} {n.reason && receiptReason(n.reason, t)}
                    </p>
                    <ol>
                      {stage(t('Queued', 'В очереди'), n.queued_at, n.id)}
                      {stage(t('Channel accepted', 'Канал принял'), n.accepted_at, n.id)}
                    </ol>
                  </div>
                ))}
              </div>
            ))}
            {d.service_dropped > 0 && (
              <p className="svc-warn">
                {t('Service queue overflow, all cases', 'Переполнение очереди по всем делам сервиса')} ·{' '}
                {d.service_dropped}
              </p>
            )}
            {d.limited && (
              <p role="alert">
                {t(
                  'Only the first 64 linked rows are shown.',
                  'Видны только первые 64 связанные строки.',
                )}
              </p>
            )}
            <p>
              {t(
                'Live readings cover recent frames in this console session. Channel acceptance is separate from human acknowledgement.',
                'Здесь видны недавние кадры текущего сеанса консоли. Подтверждение канала и отметка человека учитываются отдельно.',
              )}
            </p>
            <button
              type="button"
              disabled={replay.busy}
              onClick={() => void replay.run((signal) => checkStream(props, signal))}
            >
              {t('Replay this frame in the browser', 'Повторить кадр в браузере')}
            </button>
            <p>
              {t(
                'A replay sends no notification and leaves the live record unchanged.',
                'Повтор не отправляет уведомлений и не меняет данные исходной доставки.',
              )}
            </p>
            {replay.error && (
              <p role="alert">
                {t(
                  'Replay unconfirmed. Check your connection.',
                  'Повтор не подтверждён. Проверьте соединение.',
                )}
              </p>
            )}
            {d.replay.sent_at && (
              <ol aria-label={t('Stream replay', 'Повтор потока')}>
                {stage(t('Replay sent', 'Повтор отправлен'), d.replay.sent_at, d.position)}
                {stage(t('Replay read', 'Повтор прочитан'), d.replay.read_at, d.position)}
              </ol>
            )}
          </>
        )}
      </div>
    </details>
  )
}
