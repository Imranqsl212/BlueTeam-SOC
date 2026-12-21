import { useRussian } from '../language'
import { useEffect, useRef, useState } from 'react'
import { Bookmark, ChevronLeft, ChevronRight, Monitor, Search as Lens, Trash2 } from 'lucide-react'
import { api, request, type EventRecord, type State } from '../api'
import { permissions } from '../investigate/permissions'
import { Intel } from '../intel'
import { HuntScope, clean, type Filters, type Page } from './Hunt'
import './search.css'

type Item = { kind: 'bookmark' | 'search'; name: string; filters?: Filters }
type Host = { host: string; count: number; last: string; age_seconds: number }
type Library = { items: Item[]; hosts: Host[] }
type Change = Item & { remove?: boolean }

const filters = [
  ['host', 'Host', 'Узел'],
  ['user', 'User', 'Пользователь'],
  ['proc', 'Process ID', 'ID процесса'],
  ['kind', 'Event kind', 'Тип события'],
  ['device', 'Device ID', 'ID устройства'],
  ['rule', 'Rule ID', 'ID правила'],
  ['source', 'Source', 'Источник'],
  ['from', 'From · inclusive', 'С · включительно'],
  ['to', 'To · inclusive', 'По · включительно'],
] as const

function age(seconds: number, ru: boolean) {
  if (ru) {
    if (seconds < 0) return 'Время события в будущем'
    if (seconds < 60) return 'Менее минуты назад'
    if (seconds < 3600) return Math.floor(seconds / 60) + ' мин назад'
    if (seconds < 86400) return Math.floor(seconds / 3600) + ' ч назад'
    return Math.floor(seconds / 86400) + ' дн. назад'
  }
  if (seconds < 0) return 'Future timestamp'
  if (seconds < 60) return 'Under 1 min ago'
  if (seconds < 3600) return Math.floor(seconds / 60) + ' min ago'
  if (seconds < 86400) return Math.floor(seconds / 3600) + ' h ago'
  return Math.floor(seconds / 86400) + ' d ago'
}

function describe(e: EventRecord) {
  const x = e.attrs.Image ?? e.attrs.path ?? e.attrs.domain ?? e.attrs.result
  return typeof x === 'string' ? x.split(/[\\/]/).at(-1) : e.proc
}

function Inventory({ hosts, pick }: { hosts: Host[]; pick: (host: string) => void }) {
  const ru = useRussian()
  const [cap, setCap] = useState(40)
  return (
    <>
      <h3>
        <Monitor size={15} aria-hidden /> {ru ? 'Узлы в событиях' : 'Observed hosts'}{' '}
        <span>{hosts.length}</span>
      </h3>
      <p>
        {ru
          ? 'Возраст последнего события на момент загрузки. Импортированные данные не подтверждают, что узел сейчас доступен.'
          : 'Age of the latest event when loaded. Imported history cannot confirm current connectivity.'}
      </p>
      {!hosts.length && (
        <p>{ru ? 'В этом источнике нет данных об узлах.' : 'No host data in this source.'}</p>
      )}
      {hosts.slice(0, cap).map((h) => (
        <button
          type="button"
          className="ghost lib-host"
          key={h.host}
          title={(ru ? 'События узла ' : 'Show events from ') + h.host}
          onClick={() => pick(h.host)}
        >
          <strong>{h.host}</strong>
          <small>
            {ru ? 'Событий — ' + h.count : h.count + (h.count === 1 ? ' event' : ' events')} ·{' '}
            {age(h.age_seconds, ru)}
          </small>
          <time dateTime={h.last}>{h.last}</time>
        </button>
      ))}
      {hosts.length > cap && (
        <button type="button" onClick={() => setCap(cap + 40)}>
          {ru ? 'Ещё узлы' : 'More hosts'}
        </button>
      )}
    </>
  )
}

function Evidence({
  event,
  pivot,
  bookmarked,
  mark,
  disabled,
}: {
  event: EventRecord
  pivot: (f: Filters) => void
  bookmarked: boolean
  mark: () => void
  disabled: boolean
}) {
  const ru = useRussian()
  const [raw, setRaw] = useState('')
  const [error, setError] = useState('')
  useEffect(() => {
    let active = true
    api
      .detail(event.id)
      .then((result) => {
        if (!active) return
        if (result.event.workspace !== event.workspace || result.event.hash !== event.hash) {
          setError('Evidence changed. Refresh the query.')
        } else setRaw(result.raw)
      })
      .catch((e) => {
        if (active) setError(e.message)
      })
    return () => {
      active = false
    }
  }, [event])
  return (
    <>
      <div className="lib-title">
        <h2>{ru ? 'Доказательство' : 'Evidence'}</h2>
        <button type="button" disabled={disabled} aria-pressed={bookmarked} onClick={mark}>
          <Bookmark size={15} fill={bookmarked ? 'currentColor' : 'none'} aria-hidden />
          {bookmarked ? (ru ? 'В закладках' : 'Bookmarked') : ru ? 'В закладки' : 'Bookmark'}
        </button>
      </div>
      <code>{event.id}</code>
      <p>
        {event.ts} · {event.kind}
      </p>
      <Intel event={event} />
      <h3>{ru ? 'Связанные записи' : 'Pivot from this event'}</h3>
      <div className="lib-pivots">
        <button type="button" onClick={() => pivot({ host: event.host })}>
          {ru ? 'Узел' : 'Host'} · {event.host}
        </button>
        {event.user && (
          <button type="button" onClick={() => pivot({ user: event.user })}>
            {ru ? 'Пользователь' : 'User'} · {event.user}
          </button>
        )}
        {event.proc && (
          <button type="button" onClick={() => pivot({ host: event.host, proc: event.proc })}>
            {ru ? 'Процесс на узле' : 'Process on host'} · {event.proc}
          </button>
        )}
        {typeof event.attrs.device_id === 'string' && event.attrs.device_id && (
          <button type="button" onClick={() => pivot({ device: String(event.attrs.device_id) })}>
            {ru ? 'Устройство' : 'Device'} · {event.attrs.device_id}
          </button>
        )}
        <button type="button" onClick={() => pivot({ source: event.source })}>
          {ru ? 'Источник' : 'Source'} · {event.source}
        </button>
        <button type="button" onClick={() => pivot({ from: event.ts })}>
          {ru ? 'С этого момента' : 'From this time'}
        </button>
        <button type="button" onClick={() => pivot({ to: event.ts })}>
          {ru ? 'До этого момента' : 'Until this time'}
        </button>
      </div>
      <h3>{ru ? 'Исходная запись' : 'Raw record'}</h3>
      {error ? <p role="alert">{error}</p> : <pre>{raw || (ru ? 'Загрузка…' : 'Loading…')}</pre>}
      <h3>{ru ? 'Происхождение' : 'Provenance'}</h3>
      <p>
        {event.source} · {event.locator}
      </p>
      <p>
        {ru ? 'Зафиксировано' : 'Observed'} {event.observed}
        <br />
        {ru ? 'Получено' : 'Ingested'} {event.ingested}
      </p>
      <code>SHA-256 · {event.hash}</code>
    </>
  )
}

export function Search({ state }: { state: State }) {
  return <Explorer key={JSON.stringify([state.workspace, state.count])} state={state} />
}

function Explorer({ state }: { state: State }) {
  const ru = useRussian()
  const activeRequest = useRef<AbortController | undefined>(undefined)
  const { canEdit } = permissions(state.role)
  const [draft, setDraft] = useState<Filters>({})
  const [query, setQuery] = useState<{ filters: Filters; history: string[] }>({
    filters: {},
    history: [],
  })
  const [page, setPage] = useState<Page & { received: string }>()
  const [selected, select] = useState('')
  const [name, setName] = useState('')
  const [library, setLibrary] = useState<Library>()
  const [busy, setBusy] = useState(false)
  const [saveError, setSaveError] = useState('')
  const [error, setError] = useState('')
  const event = page?.events.find((e) => e.id === selected)
  const saved = library?.items || []
  const marked = new Set(saved.filter((i) => i.kind === 'bookmark').map((i) => i.name))
  const canSave =
    !!page &&
    Object.keys(query.filters).length > 0 &&
    Object.keys({ ...draft, ...query.filters }).every(
      (k) => (draft[k as keyof Filters] || '') === (query.filters[k as keyof Filters] || ''),
    )

  useEffect(() => {
    let active = true
    request<Library>('/library')
      .then((data) => {
        if (active) setLibrary(data)
      })
      .catch((e) => {
        if (active) setSaveError(e.message)
      })
    return () => {
      active = false
    }
  }, [])

  useEffect(() => {
    let active = true
    const controller = new AbortController()
    activeRequest.current = controller
    const params = new URLSearchParams(query.filters)
    const cursor = query.history.at(-1)
    if (cursor) params.set('cursor', cursor)
    request<Page>('/events?' + params, undefined, 'GET', {}, controller.signal)
      .then((result) => {
        if (!active || controller.signal.aborted) return
        if (
          result.events.some((row) => row.workspace !== state.workspace || row.source !== state.source)
        ) {
          setError('The result scope changed. Reopen this workspace to search again.')
          return
        }
        setPage({ ...result, received: new Date().toISOString() })
        select(result.events[0]?.id || '')
      })
      .catch((e) => {
        if (active && !controller.signal.aborted) setError(e.message)
      })
    return () => {
      active = false
      controller.abort()
    }
  }, [query, state.workspace, state.source])

  function show(input: Filters, history: string[] = []) {
    const f = clean(input)
    setDraft(f)
    setQuery({ filters: f, history })
    setPage(undefined)
    setError('')
    select('')
  }

  async function change(input: Change) {
    if (!canEdit) return
    setBusy(true)
    setSaveError('')
    try {
      setLibrary(await request<Library>('/library', input))
      if (input.kind === 'search' && !input.remove) setName('')
    } catch (e) {
      setSaveError((e as Error).message)
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="lib">
      <aside className="lib-side" aria-label={ru ? 'Библиотека поиска' : 'Search library'}>
        <h2>{ru ? 'Библиотека' : 'Library'}</h2>
        {canEdit ? (
          <>
            <form
              className="lib-save"
              onSubmit={(e) => {
                e.preventDefault()
                change({ kind: 'search', name, filters: query.filters })
              }}
            >
              <input
                aria-label={ru ? 'Название запроса' : 'Search name'}
                placeholder={ru ? 'Название запроса' : 'Search name'}
                maxLength={128}
                value={name}
                onChange={(e) => setName(e.target.value)}
              />
              <button type="submit" disabled={!canSave || !name.trim() || !library || busy}>
                {ru ? 'Сохранить' : 'Save'}
              </button>
            </form>
            {!canSave && (
              <p>
                {ru
                  ? 'Чтобы сохранить запрос, выполните поиск с фильтром.'
                  : 'Run a filtered search to save it.'}
              </p>
            )}
          </>
        ) : (
          <p>
            {ru
              ? 'Ваша роль позволяет просматривать сохранённые запросы и закладки.'
              : 'Saved searches and bookmarks are read only for your role.'}
          </p>
        )}
        {saveError && <p role="alert">{saveError}</p>}
        {(['search', 'bookmark'] as const).map((kind) => {
          const items = saved.filter((i) => i.kind === kind)
          return (
            <section key={kind}>
              <h3>
                {kind === 'search'
                  ? ru
                    ? 'Сохранённые запросы'
                    : 'Saved searches'
                  : ru
                    ? 'Закладки'
                    : 'Bookmarks'}{' '}
                <span>{items.length}</span>
              </h3>
              {!items.length && (
                <p>
                  {kind === 'search'
                    ? ru
                      ? 'Сохранённых запросов пока нет.'
                      : 'No saved searches yet.'
                    : canEdit
                      ? ru
                        ? 'Добавьте событие в закладки из панели доказательств.'
                        : 'Bookmark an event from its evidence panel.'
                      : ru
                        ? 'Закладок пока нет.'
                        : 'No bookmarks yet.'}
                </p>
              )}
              {items.map((item) => (
                <div className="lib-entry" key={item.name}>
                  <button
                    type="button"
                    className="ghost"
                    title={item.name}
                    onClick={() => show(kind === 'search' ? item.filters! : { id: item.name })}
                  >
                    <span>{item.name}</span>
                  </button>
                  {canEdit && (
                    <button
                      type="button"
                      className="ghost"
                      disabled={busy}
                      aria-label={
                        (ru
                          ? kind === 'search'
                            ? 'Удалить запрос '
                            : 'Удалить закладку '
                          : 'Remove ' + kind + ' ') + item.name
                      }
                      onClick={() => change({ ...item, remove: true })}
                    >
                      <Trash2 size={14} aria-hidden />
                    </button>
                  )}
                </div>
              ))}
            </section>
          )
        })}
        {library && <Inventory hosts={library.hosts} pick={(host) => show({ host })} />}
      </aside>
      <section className="lib-center" aria-label={ru ? 'Поиск событий' : 'Search events'}>
        <header>
          <div className="lib-title">
            <h1>{ru ? 'Поиск событий' : 'Event search'}</h1>
            <p>
              {state.source} · {ru ? 'Событий — ' + state.count : state.count + ' events'}
            </p>
          </div>
          <form
            onSubmit={(e) => {
              e.preventDefault()
              show(draft)
            }}
          >
            <div className="lib-query">
              <input
                type="search"
                aria-label={ru ? 'Текст запроса' : 'Search text'}
                placeholder={ru ? 'Текст в нормализованном JSON' : 'Text in normalized JSON'}
                maxLength={512}
                value={draft.q || ''}
                onChange={(e) => setDraft({ ...draft, q: e.target.value })}
              />
              <button type="submit" className="primary">
                <Lens size={15} aria-hidden />
                {ru ? 'Искать' : 'Search'}
              </button>
              <button type="button" className="ghost" onClick={() => show({})}>
                {ru ? 'Сбросить' : 'Clear'}
              </button>
            </div>
            <div className="lib-filters">
              {filters.map(([key, label, translated]) => (
                <label key={key}>
                  {ru ? translated : label}
                  <input
                    value={draft[key] || ''}
                    maxLength={512}
                    placeholder={
                      key === 'from' || key === 'to'
                        ? 'YYYY-MM-DDTHH:MM:SSZ'
                        : ru
                          ? 'Точное значение'
                          : 'Exact value'
                    }
                    onChange={(e) => setDraft({ ...draft, [key]: e.target.value })}
                  />
                </label>
              ))}
            </div>
            {draft.id && (
              <button type="button" className="lib-id" onClick={() => show({ ...draft, id: '' })}>
                {ru ? 'Событие' : 'Event'} · {draft.id} ×
              </button>
            )}
          </form>
        </header>
        {error ? (
          <div className="lib-message">
            <p role={error === 'cancelled' ? 'status' : 'alert'}>
              {error === 'cancelled' ? (ru ? 'Поиск отменён' : 'Search cancelled') : error}
            </p>
            <button type="button" onClick={() => show(query.filters, query.history)}>
              {ru ? 'Повторить запрос' : 'Retry search'}
            </button>
          </div>
        ) : !page ? (
          <div className="lib-message">
            <p role="status">{ru ? 'Идёт поиск…' : 'Searching…'}</p>
            <button
              type="button"
              onClick={() => {
                activeRequest.current?.abort()
                setError('cancelled')
              }}
            >
              {ru ? 'Отменить поиск' : 'Cancel search'}
            </button>
          </div>
        ) : (
          <>
            <div className="lib-pager">
              <span role="status">
                {ru
                  ? 'Показано — ' + page.events.length + ' · UTC · Страница'
                  : page.events.length + ' shown · UTC · Page'}{' '}
                {query.history.length + 1}
              </span>
              <select
                aria-label={ru ? 'Сортировка по времени' : 'Event time order'}
                value={query.filters.order || 'asc'}
                onChange={(e) =>
                  show({ ...query.filters, order: e.currentTarget.value === 'desc' ? 'desc' : '' })
                }
              >
                <option value="asc">{ru ? 'Сначала старые' : 'Oldest first'}</option>
                <option value="desc">{ru ? 'Сначала новые' : 'Newest first'}</option>
              </select>
              <HuntScope
                state={state}
                filters={query.filters}
                page={page}
                pageNumber={query.history.length + 1}
              />
              <button
                type="button"
                className="ghost"
                aria-label={ru ? 'Предыдущая страница' : 'Previous page'}
                disabled={!query.history.length}
                onClick={() => show(query.filters, query.history.slice(0, -1))}
              >
                <ChevronLeft size={16} aria-hidden />
              </button>
              <button
                type="button"
                className="ghost"
                aria-label={ru ? 'Следующая страница' : 'Next page'}
                disabled={!page.next}
                onClick={() => show(query.filters, [...query.history, page.next])}
              >
                <ChevronRight size={16} aria-hidden />
              </button>
            </div>
            <div className="lib-results">
              {!page.events.length && (
                <p>
                  {ru
                    ? 'В этом пространстве нет совпадений. Сбросьте фильтры или расширьте интервал.'
                    : 'No matching events in this workspace. Clear filters or widen the time range.'}
                </p>
              )}
              {page.events.map((row) => (
                <button
                  type="button"
                  className="lib-row"
                  key={row.id}
                  aria-pressed={selected === row.id}
                  onClick={() => select(row.id)}
                >
                  <time dateTime={row.ts} title={row.ts}>
                    {row.ts.slice(0, 10)}
                    <br />
                    {row.ts.slice(11, 19)}
                  </time>
                  <span>
                    <strong>{describe(row) || row.kind}</strong>
                    <small>
                      {row.host} · {row.kind}
                    </small>
                  </span>
                  {marked.has(row.id) && (
                    <Bookmark size={14} aria-label={ru ? 'В закладках' : 'Bookmarked'} />
                  )}
                  <code>{row.id}</code>
                </button>
              ))}
            </div>
          </>
        )}
      </section>
      <aside className="lib-detail" aria-label={ru ? 'Доказательства события' : 'Event evidence'}>
        {event ? (
          <Evidence
            key={event.id}
            event={event}
            bookmarked={marked.has(event.id)}
            disabled={!canEdit || busy || !library}
            mark={() => change({ kind: 'bookmark', name: event.id, remove: marked.has(event.id) })}
            pivot={(filter) => show({ ...query.filters, id: '', ...filter })}
          />
        ) : (
          <p>
            {ru
              ? 'Выберите событие, чтобы посмотреть исходную запись.'
              : 'Select a result to inspect the original record.'}
          </p>
        )}
      </aside>
    </div>
  )
}
