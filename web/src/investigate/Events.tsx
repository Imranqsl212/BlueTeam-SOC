import {
  Activity,
  BellRing,
  ChevronRight,
  Clock3,
  FilePlus2,
  Globe2,
  Inbox,
  LogIn,
  Workflow,
} from 'lucide-react'
import type { Case, EventRecord, InvestigationProps } from '../api'

import { useRussian } from '../language'
import { humanizeStatus } from '../operations/model'
import { file, label, countLabel, kindName } from './presentation'

function subtitle(e: EventRecord, ru: boolean) {
  if (e.kind === 'process_start')
    return file(e.attrs.ParentImage) || e.parent || (ru ? 'Запуск процесса' : 'Process start')
  if (e.kind === 'file_create') return ru ? 'Файл создан' : 'File created'
  if (e.kind === 'dns_query') return ru ? 'DNS-запрос' : 'DNS query'
  if (e.kind === 'process_observed' || e.kind === 'process_exit' || e.kind.startsWith('file_integrity_'))
    return kindName(e.kind, ru)
  return e.user
}

function EventIcon({ kind }: { kind: string }) {
  const Icon =
    kind === 'process_start'
      ? Workflow
      : kind === 'file_create'
        ? FilePlus2
        : kind === 'dns_query'
          ? Globe2
          : kind === 'login'
            ? LogIn
            : Activity
  return <Icon size={15} aria-hidden />
}
export function Timeline({ view, selected, select }: InvestigationProps) {
  const ru = useRussian()
  const matched = new Set(view.alerts.map((a) => a.event_id))
  const multipleDays = view.events[0]?.ts.slice(0, 10) !== view.events.at(-1)?.ts.slice(0, 10)
  return (
    <section className="inv-stream" aria-label={ru ? 'Хронология событий' : 'Timeline events'}>
      <div className="inv-caption">
        <span>{countLabel(view.events.length, 'event', ru)} · UTC</span>
        <span>
          <kbd>↑</kbd> <kbd>↓</kbd> {ru ? 'Выбрать событие' : 'Select event'}
        </span>
      </div>
      {!view.events.length && (
        <p className="inv-empty">
          {ru
            ? 'На этот момент событий нет. Перейдите к следующему событию.'
            : 'No events at this time. Step forward to inspect evidence.'}
        </p>
      )}
      {view.events.map((e, i) => {
        const alert = matched.has(e.id)
        const context = subtitle(e, ru)
        const parent = e.kind === 'process_start' && (file(e.attrs.ParentImage) || e.parent)
        return (
          <button
            key={e.id}
            type="button"
            className="inv-row"
            data-testid={'event-' + e.id}
            aria-pressed={e.id === selected}
            onClick={() => select(e.id)}
            aria-keyshortcuts="ArrowUp ArrowDown"
            onKeyDown={(ev) => {
              const next = i + (ev.key === 'ArrowDown' ? 1 : ev.key === 'ArrowUp' ? -1 : 0)
              if (next === i) return
              ev.preventDefault()
              if (!view.events[next]) return
              const row =
                ev.key === 'ArrowDown'
                  ? ev.currentTarget.nextElementSibling
                  : ev.currentTarget.previousElementSibling
              if (row instanceof HTMLButtonElement) row.focus()
              select(view.events[next].id)
            }}
          >
            <time title={e.ts} dateTime={e.ts}>
              {multipleDays && <small>{e.ts.slice(0, 10)}</small>}
              {e.ts.slice(11, 19)}
            </time>
            <span className="inv-node" data-match={alert}>
              <EventIcon kind={e.kind} />
            </span>
            <span className="inv-event">
              <strong>{label(e, ru)}</strong>
              {context && (
                <small>
                  {parent ? (ru ? 'Родитель · ' : 'Parent · ') : ''}
                  {context}
                </small>
              )}
            </span>
            {alert && (
              <span className="inv-match">
                <BellRing size={12} aria-hidden /> {ru ? 'Совпадение' : 'Match'}
              </span>
            )}
            <code title={e.id}>{e.id}</code>
          </button>
        )
      })}
    </section>
  )
}

function InboxItem({
  item,
  active,
  choose,
  count,
}: {
  item: Case
  active: boolean
  choose: (id: string) => void
  count: number
}) {
  const ru = useRussian()
  return (
    <button type="button" className="inv-case" aria-current={active} onClick={() => choose(item.id)}>
      <span>
        <strong>{item.host || (ru ? 'Узел неизвестен' : 'Unknown host')}</strong>
        <time dateTime={item.start}>{item.start.slice(11, 16)}</time>
      </span>
      <span>
        <span>{item.user || (ru ? 'Без пользователя' : 'Unknown user')}</span>
        <small>{countLabel(count, 'alert', ru)}</small>
      </span>
      <span className="inv-work">
        <span title={item.owner}>{item.owner || (ru ? 'Не назначен' : 'Unassigned')}</span>
        <small>{humanizeStatus(item.disposition, ru)}</small>
      </span>
    </button>
  )
}

export function Queue({ state, current, choose, view, selected, select, rewound }: InvestigationProps) {
  const ru = useRussian()
  const events = new Map(view.events.map((e) => [e.id, e]))
  return (
    <aside className="inv-side inv-queue" aria-label={ru ? 'Очередь инцидентов' : 'Incident queue'}>
      <h2>
        <Inbox size={17} aria-hidden /> {ru ? 'Инциденты' : 'Incident queue'}{' '}
        {!rewound && <small>{state.cases.length}</small>}
      </h2>
      {rewound ? (
        <p className="inv-empty">
          {ru
            ? 'Воспроизведение инцидента. Вернитесь в конец, чтобы увидеть другие инциденты.'
            : 'Replaying this case. Return to the end to view other incidents.'}
        </p>
      ) : (
        <div className="inv-list">
          {state.cases.map((item) => (
            <InboxItem
              key={item.id}
              item={item}
              active={item.id === current.id}
              choose={choose}
              count={item.id === current.id ? view.alerts.length : item.alerts.length}
            />
          ))}
          {!state.cases.length && (
            <p className="inv-empty">{ru ? 'Инцидентов нет.' : 'No open incidents.'}</p>
          )}
        </div>
      )}
      <h3>
        {ru ? 'Срабатывания' : 'Matching alerts'} <small>{view.alerts.length}</small>
      </h3>
      {!view.alerts.length && (
        <p className="inv-empty">
          {ru ? 'За этот период срабатываний нет.' : 'No matching alerts in this view.'}
        </p>
      )}
      {view.alerts.map((a) => {
        const e = events.get(a.event_id)
        if (!e)
          return (
            <p key={a.id} className="inv-empty">
              {ru ? 'Данные недоступны' : 'Evidence unavailable'}
            </p>
          )
        return (
          <button
            key={a.id}
            type="button"
            data-testid={'alert-' + e.id}
            className="inv-alert"
            aria-pressed={e.id === selected}
            onClick={() => select(e.id)}
          >
            <BellRing size={14} aria-hidden />
            <span>
              <span>
                <code>{e.id}</code> <time dateTime={e.ts}>{e.ts.slice(11, 19)}</time>
              </span>
              <small>
                {e.parent || file(e.attrs.ParentImage)
                  ? (ru ? 'Через ' : 'Via ') + subtitle(e, ru)
                  : label(e, ru)}
              </small>
            </span>
            <ChevronRight size={14} aria-hidden />
          </button>
        )
      })}
      {view.alerts.length > 0 && (
        <div className="inv-group">
          <h3>
            <Clock3 size={14} aria-hidden /> {ru ? 'Группировка' : 'Grouping'}
          </h3>
          {ru
            ? `Одно пространство, источник, узел, пользователь и версия правила. Интервал — ${state.minutes} мин.`
            : `Same workspace, source, host, user and rule revision in a fixed ${state.minutes}-minute window.`}
          <span>
            {current.start.slice(11, 16)}–{current.end.slice(11, 16)} UTC
          </span>
        </div>
      )}
    </aside>
  )
}
