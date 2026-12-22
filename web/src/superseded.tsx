import { useEffect, useState } from 'react'
import { AccessError, request, type Case, type State } from './api'
import { History } from './investigate/CaseNotes'
import { useRussian } from './language'
import { verifyOriginal, type OriginalRecord, type RecordDetail } from './operations/evidence'
import { formatTimestamp, humanizeStatus } from './operations/model'
import './superseded.css'

type Props = { state: State; revoke: () => void }

export function SupersededCases({ state, revoke }: Props) {
  const ru = useRussian()
  const [expanded, expand] = useState(false)
  const [id, select] = useState('')
  const cases = state.superseded_cases?.filter((c) => c.workspace === state.workspace)
  if (!cases?.length) return null
  const current = cases.find((c) => c.id === id) ?? cases[0]
  return (
    <details className="superseded-cases" onToggle={(e) => expand(e.currentTarget.open)}>
      <summary>
        {ru ? 'Отозванные инциденты' : 'Superseded cases'} · {cases.length}
      </summary>
      {expanded && (
        <>
          <p>
            {ru
              ? 'После поступления запоздавших событий эти срабатывания больше не подтверждаются. Они сохранены для просмотра и исключены из очереди и оценки риска.'
              : 'Late events changed the detection results. These read-only cases no longer count toward the incident queue or device risk.'}
          </p>
          {cases.length > 1 && (
            <select
              aria-label={ru ? 'Отозванный инцидент' : 'Superseded case'}
              value={current.id}
              onChange={(e) => select(e.target.value)}
            >
              {cases.map((c) => (
                <option key={c.id} value={c.id}>
                  {c.host} · {formatTimestamp(c.start, ru)} · {c.id}
                </option>
              ))}
            </select>
          )}
          <article key={current.id}>
            <strong>{current.host}</strong> · {formatTimestamp(current.start, ru)} ·{' '}
            <code>{current.id}</code>
            <p>
              {ru ? 'Прежний статус' : 'Prior disposition'} · {humanizeStatus(current.disposition, ru)}
              {current.owner && (ru ? ' · Ответственный · ' : ' · Owner · ') + current.owner}
            </p>
            {!!current.notes?.length && <h3>{ru ? 'Заметки аналитика' : 'Analyst notes'}</h3>}
            {current.notes?.map((note, i) => (
              <p key={i}>{note}</p>
            ))}
            <h3>{ru ? 'Исходные оповещения' : 'Original alerts'}</h3>
            {current.alerts.map((alert) => (
              <p key={alert.id}>
                <code>
                  {alert.rule_id} · {alert.event_id}
                </code>
                <br />
                {alert.reason}
              </p>
            ))}
            <Evidence current={current} revoke={revoke} />
            {state.profile === 'team' && (
              <History id={current.id} workspace={state.workspace} version={current.version} />
            )}
          </article>
        </>
      )}
    </details>
  )
}

function Evidence({ current, revoke }: { current: Case; revoke: () => void }) {
  const ru = useRussian()
  const [expanded, expand] = useState(false)
  const [id, select] = useState(current.alerts[0]?.event_id || current.event_ids[0])
  const [record, show] = useState<OriginalRecord | 'error'>()
  const workspace = current.workspace
  useEffect(() => {
    if (!expanded) return
    const controller = new AbortController()
    const { signal } = controller
    request<RecordDetail>('/events/detail?id=' + encodeURIComponent(id), undefined, 'GET', {}, signal)
      .then(async (detail) => {
        if (signal.aborted) return
        const original = await verifyOriginal({ workspace, event: id, hash: detail.event.hash }, detail)
        if (!signal.aborted) show(original || 'error')
      })
      .catch((error) => {
        if (signal.aborted) return
        if (error instanceof AccessError) revoke()
        else show('error')
      })
    return () => controller.abort()
  }, [expanded, id, workspace])

  return (
    <details
      onToggle={(e) => {
        show(undefined)
        expand(e.currentTarget.open)
      }}
    >
      <summary>
        {ru ? 'Исходные доказательства' : 'Original evidence'} · {current.event_ids.length}
      </summary>
      {expanded && (
        <>
          <select
            aria-label={ru ? 'Событие' : 'Evidence event'}
            value={id}
            onChange={(e) => {
              show(undefined)
              select(e.target.value)
            }}
          >
            {current.event_ids.map((event) => (
              <option key={event}>{event}</option>
            ))}
          </select>
          {record === 'error' ? (
            <p role="alert">
              {ru ? 'Не удалось получить или проверить запись.' : 'Could not load or verify the record.'}
            </p>
          ) : record ? (
            <>
              <p>
                {record.event.kind} · {formatTimestamp(record.event.ts, ru)} · SHA-256 ·{' '}
                <code>{record.hash}</code>
              </p>
              <pre tabIndex={0}>{record.text}</pre>
            </>
          ) : (
            <p role="status">{ru ? 'Проверяем запись…' : 'Verifying record…'}</p>
          )}
        </>
      )}
    </details>
  )
}
