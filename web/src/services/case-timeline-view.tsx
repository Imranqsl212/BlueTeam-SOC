import { Clock3 } from 'lucide-react'
import { useId, useLayoutEffect, useRef, useState } from 'react'
import { useRussian } from '../language'
import { actionLabel } from './protection-view'
import { analystSummary } from './report-model'
import { deliveryLabels } from './delivery'
import { useRead } from './client'
import { servicePath, stamp, translate } from './model'
import type { Report } from './protection'
import type { Incident, Service } from './types'
import { timeline, type TimelineRow } from './case-timeline'

type Props = {
  workspace: string
  service: Service
  issue: Incident
  minutes: number
  retry: () => void
  revoke: () => void
}

function Description({ row }: { row: TimelineRow }) {
  const ru = useRussian()
  const t = translate(ru)
  if (row.kind === 'signal') return <strong>{t('First signal', 'Первый сигнал')}</strong>
  if (row.kind === 'evidence') return <strong>{t('Latest evidence', 'Последнее свидетельство')}</strong>
  if (row.kind === 'assessment') return <strong>{t('Assessment updated', 'Оценка обновлена')}</strong>
  if (row.kind === 'action') {
    const { entry } = row
    return (
      <>
        <strong>{actionLabel(entry.action, t)}</strong>
        {entry.actor && <span> · {entry.actor}</span>}
        {entry.action === 'analyst_edit' && <p>{analystSummary(entry.reason, ru)}</p>}
        {entry.operation_id && (
          <small>
            {t('Operation', 'Операция')} · <code>{entry.operation_id}</code>
          </small>
        )}
        {entry.version && (
          <small>
            {t('Revision', 'Версия')} · <code>{entry.version}</code>
          </small>
        )}
      </>
    )
  }
  if (!('receipt' in row)) return null
  const { kinds, states } = deliveryLabels(t)
  const receipt = row.receipt
  return (
    <>
      <strong>
        {row.kind === 'acknowledged'
          ? t('Acknowledged by a person', 'Подтверждено человеком')
          : row.kind === 'accepted'
            ? states.accepted
            : t('Notification queued', 'Уведомление в очереди')}
      </strong>
      {' · '}
      {kinds[receipt.kind]}
      {row.kind === 'acknowledged' && receipt.acknowledged_by && (
        <span> · {receipt.acknowledged_by}</span>
      )}
      {row.kind === 'queued' && (
        <small>
          {t('At report time', 'На момент отчёта')} · {states[receipt.status]} ·{' '}
          {t('Attempts', 'Попыток')} {receipt.attempts}
        </small>
      )}
    </>
  )
}

function Snapshot({ workspace, service, issue, minutes, retry, revoke }: Props) {
  const t = translate(useRussian())
  const [read, bump] = useState(0)
  const [limit, show] = useState(20)
  const lines = useRef<HTMLOListElement>(null)
  const focus = useRef<number | undefined>(undefined)
  useLayoutEffect(() => {
    if (focus.current === undefined) return
    const row = lines.current?.children.item(focus.current)
    if (row instanceof HTMLElement) row.focus()
    focus.current = undefined
  }, [limit])
  const query = new URLSearchParams({ minutes: String(minutes), case: issue.id })
  const path = servicePath(service.id) + '/report?' + query
  const result = useRead<Report>(path, revoke, read, 0, path + '@' + read)
  const report = result?.data
  const rows = report && timeline(report, issue, workspace, service.id, service.environment)
  function reload() {
    show(20)
    bump((n) => n + 1)
    if (!rows) retry()
  }
  if (!result) return <p role="status">{t('Loading case timeline…', 'Загружаем хронологию дела…')}</p>
  if (result.failed || !report || !rows)
    return (
      <p role="alert">
        {t(
          'Timeline unavailable for this case revision.',
          'Хронология недоступна для этой версии дела.',
        )}{' '}
        <button type="button" onClick={reload}>
          {t('Refresh timeline', 'Обновить хронологию')}
        </button>
      </p>
    )
  const included = report.deliveries?.length || 0
  return (
    <div className="svc-stack">
      <div className="svc-spread">
        <small>
          {t('Snapshot', 'Снимок')} · {stamp(report.generated_at)}
        </small>
        <button type="button" onClick={reload}>
          {t('Refresh timeline', 'Обновить хронологию')}
        </button>
      </div>
      <p>
        {t(
          'Newest first. Up to 100 recorded actions and 100 notifications for this case. Signal times come from source records.',
          'Сначала новые записи. До 100 действий и 100 уведомлений по делу. Время сигнала указано по данным источника.',
        )}
      </p>
      {(report.delivery_total || 0) > included && (
        <p className="svc-warn">
          {t('Notifications shown', 'Показано уведомлений')} · {included} / {report.delivery_total}
        </p>
      )}
      <ol ref={lines} className="svc-case-times">
        {rows.slice(0, limit).map((row, index) => (
          <li key={index} tabIndex={-1}>
            <time dateTime={row.at} title={row.at}>
              {stamp(row.at)}
            </time>
            <div>
              <Description row={row} />
            </div>
          </li>
        ))}
      </ol>
      {rows.length > limit && (
        <button
          type="button"
          onClick={() => {
            focus.current = limit
            show((n) => n + 20)
          }}
        >
          {t('Show earlier entries', 'Показать более ранние записи')} · {limit} / {rows.length}
        </button>
      )}
    </div>
  )
}

export function CaseTimeline(props: Props) {
  const [open, expand] = useState(false)
  const panel = useId()
  const t = translate(useRussian())
  return (
    <section className="svc-case-timeline svc-stack" aria-label={t('Case timeline', 'Хронология дела')}>
      <button
        type="button"
        aria-expanded={open}
        aria-controls={open ? panel : undefined}
        onClick={() => expand((v) => !v)}
      >
        <Clock3 size={15} />
        {open ? t('Hide timeline', 'Скрыть хронологию') : t('Show timeline', 'Показать хронологию')}
      </button>
      {open && (
        <div id={panel}>
          <Snapshot key={props.issue.case.version} {...props} />
        </div>
      )}
    </section>
  )
}
