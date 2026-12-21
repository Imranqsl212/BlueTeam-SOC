import { useRussian } from '../language'
import { useState } from 'react'
import { Download } from 'lucide-react'
import type { State, EventRecord } from '../api'
import { permissions } from '../investigate/permissions'
import { Dialog } from '../transfer'

const fields = [
  'q',
  'id',
  'host',
  'user',
  'proc',
  'kind',
  'source',
  'device',
  'rule',
  'order',
  'from',
  'to',
] as const
export type Filters = Partial<Record<(typeof fields)[number], string>>
export type Page = { events: EventRecord[]; next: string }
type Scope = {
  state: Pick<State, 'workspace' | 'source' | 'role'>
  filters: Filters
  page: Page & { received: string }
  pageNumber: number
}

// Use the same allowlist for the query, saved filters and report. Whitespace
// and timestamp precision can affect matching. The pagination cursor is private.
export function clean(input: Filters) {
  const filters: Filters = {}
  for (const key of fields) {
    const value = input[key]
    if (typeof value === 'string' && value !== '') filters[key] = value
  }
  return filters
}

export function summarize({ state, filters, page, pageNumber }: Scope) {
  const applied = clean(filters)
  const kinds = new Map<string, number>()
  for (const { kind } of page.events) kinds.set(kind, (kinds.get(kind) || 0) + 1)
  return {
    schema: 'bluesoc.hunt.v1',
    privacy: 'private',
    workspace: state.workspace,
    source: state.source,
    received_at: page.received,
    filters: applied,
    interval: { from: applied.from ?? null, to: applied.to ?? null, inclusive: true },
    page: {
      number: pageNumber,
      limit: 100,
      returned: page.events.length,
      has_previous: pageNumber > 1,
      has_more: Boolean(page.next),
      first_event_time: page.events[0]?.ts ?? null,
      last_event_time: page.events.at(-1)?.ts ?? null,
      kinds: Array.from(kinds, ([kind, count]) => ({ kind, count })),
    },
    limits:
      'Only stored events in this source were searched. Missing records, outages and uncollected activity are unknown. A match alone cannot confirm compromise.',
  }
}

function download(report: ReturnType<typeof summarize>) {
  const file = new Blob([JSON.stringify(report, null, 2)], { type: 'application/json' })
  const link = document.createElement('a')
  link.href = URL.createObjectURL(file)
  link.download = 'private-hunt.json'
  link.click()
  setTimeout(() => URL.revokeObjectURL(link.href), 1000)
}

export function HuntReport(scope: Scope) {
  const ru = useRussian()
  const report = summarize(scope)
  const { interval, page, filters } = report
  const partial = page.has_previous || page.has_more
  return (
    <div className="lib-hunt">
      <dl>
        <dt>{ru ? 'Пространство' : 'Workspace'}</dt>
        <dd>{report.workspace}</dd>
        <dt>{ru ? 'Источник' : 'Source'}</dt>
        <dd>{report.source}</dd>
        <dt>{ru ? 'Получено' : 'Received'}</dt>
        <dd>
          <time dateTime={report.received_at}>{report.received_at}</time>
        </dd>
        <dt>{ru ? 'С · включительно' : 'From · inclusive'}</dt>
        <dd>{interval.from || (ru ? 'Без нижней границы' : 'No lower bound')}</dd>
        <dt>{ru ? 'По · включительно' : 'To · inclusive'}</dt>
        <dd>{interval.to || (ru ? 'Без верхней границы' : 'No upper bound')}</dd>
      </dl>
      <h3>{ru ? 'Применённые фильтры' : 'Applied filters'}</h3>
      {Object.keys(filters).length ? (
        <pre>{JSON.stringify(filters, null, 2)}</pre>
      ) : (
        <p>{ru ? 'Все сохранённые события из этого источника.' : 'All stored events in this source.'}</p>
      )}
      {filters.q && (
        <p>
          {ru
            ? 'Текст ищется в нормализованном JSON. Остальные фильтры требуют точного совпадения. Обе границы времени включены.'
            : 'Text searches normalized JSON. Other fields use exact values or inclusive time bounds.'}
        </p>
      )}
      <h3>
        {ru ? 'Страница' : 'Page'} {page.number} ·{' '}
        {ru ? 'Показано — ' + page.returned : page.returned + ' shown'} · {ru ? 'Лимит' : 'Limit'}{' '}
        {page.limit}
      </h3>
      <p>
        {partial
          ? ru
            ? 'Частичная выдача. '
            : 'Partial results. '
          : page.returned
            ? ru
              ? 'Все совпадения на этой странице. '
              : 'All matching rows fit on this page. '
            : ru
              ? 'Совпадений нет. '
              : 'No matching events. '}
        {page.has_previous && (ru ? 'Предыдущие страницы не учтены. ' : 'Earlier pages are excluded. ')}
        {page.has_more &&
          (ru
            ? 'Откройте следующую страницу, чтобы увидеть остальные совпадения.'
            : 'Use Next page to see more matches.')}
      </p>
      {page.first_event_time && (
        <p>
          {ru ? 'Время событий на странице' : 'Event times on this page'} · {page.first_event_time} —{' '}
          {page.last_event_time}
        </p>
      )}
      {page.kinds.length > 0 && (
        <ul aria-label={ru ? 'Число событий на странице' : 'Event counts on this page'}>
          {page.kinds.map(({ kind, count }) => (
            <li key={kind}>
              <code>{kind}</code> · {count}
            </li>
          ))}
        </ul>
      )}
      <p>
        {ru
          ? 'Поиск охватывает только сохранённые события этого источника. Пропуски и периоды недоступности остаются неизвестными. Совпадение ещё не доказывает компрометацию.'
          : report.limits}
      </p>
      {permissions(scope.state.role).admin && (
        <>
          <p>
            {ru
              ? 'Сводка содержит источник, пространство, точные фильтры и счётчики страницы. Исходные записи исключены. Храните файл в закрытом доступе.'
              : 'Keep this summary private. It includes the source, workspace, exact filters and page counts. Raw records are excluded.'}
          </p>
          <button type="button" onClick={() => download(report)}>
            <Download size={15} aria-hidden />
            {ru ? 'Скачать закрытую сводку JSON' : 'Download private JSON'}
          </button>
        </>
      )}
    </div>
  )
}

export function HuntScope(scope: Scope) {
  const ru = useRussian()
  const [open, show] = useState(false)
  return (
    <>
      <button type="button" aria-haspopup="dialog" onClick={() => show(true)}>
        {ru ? 'Границы поиска' : 'Hunt scope'}
      </button>
      {open && (
        <Dialog title={ru ? 'Границы поиска' : 'Hunt scope'} close={() => show(false)}>
          <HuntReport {...scope} />
        </Dialog>
      )}
    </>
  )
}
