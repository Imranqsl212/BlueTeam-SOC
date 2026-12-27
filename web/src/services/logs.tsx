import { useEffect, useId, useLayoutEffect, useRef, useState } from 'react'
import {
  ArrowLeft,
  ArrowRight,
  BookmarkPlus,
  CirclePause,
  CirclePlay,
  ExternalLink,
  Search as Lens,
  SlidersHorizontal,
  X,
} from 'lucide-react'
import { useRussian } from '../language'
import type { EventRecord } from '../api'
import { useRead } from './client'
import { resultName } from './availability'
import { edgeAction, edgeActions, edgeEvent, edgeModule, edgeSources } from './edge'
import { EdgeScopeNote } from './edge-view'
import { RelatedIncidents } from './related-incidents'
import { DeliveryTrace } from './deliveryTrace'
import { useLogPage } from './log-page'
import { nearbyRequestWindow } from './request-window'
import { preciseUTC, recordInstant } from './snapshot-time'
import { isFrozen } from './watch'
import {
  attr,
  eventLink,
  fileCheck,
  fileSnapshot,
  filterProblem,
  filterTime,
  inputTime,
  inScope,
  servicePath,
  stamp,
  summary,
  translate,
} from './model'
import type { Detail, Filters, Page, Query, Search } from './types'

type Props = {
  minutes: number
  workspace: string
  detail: Detail
  query: Query
  setQuery: (query: Query) => void
  takeFileFocus: () => boolean
  searches: Search[]
  save: (searches: Search[]) => void
  inspect: (id: string) => void
  back?: { label: string; run: () => void }
  revoke: () => void
  refresh: number
  retry: () => void
}

function SearchForm({
  detail,
  query,
  setQuery,
  searches,
  save,
  expanded,
}: Props & { expanded: boolean }) {
  const t = translate(useRussian())
  const [draft, edit] = useState(query.filters)
  const [problem, warn] = useState('')
  const [name, rename] = useState('')
  const set = (key: keyof Filters, value: string) => {
    edit({ ...draft, [key]: value })
    warn('')
  }
  function apply(filters: Filters) {
    const error = filterProblem(filters, t)
    if (error) return warn(error)
    const frozen =
      query.frozen || filters.to ? query.frozen || { from: detail.from, to: detail.to } : undefined
    setQuery({ filters, frozen })
    edit(filters)
    warn('')
  }
  const docker = detail.service.sources?.some((s) => s.format === 'docker')
  const cloud = detail.service.sources?.some((s) => s.format === 'cloudtrail')
  const edge = detail.service.sources?.some((s) => s.format === 'cloudflare')
  const suggestions = useId()
  const exportFields: Array<[keyof Filters, string, number]> = []
  if (docker || cloud || edge)
    exportFields.push(['action', t('Export action', 'Действие из выгрузки'), 128])
  if (docker) exportFields.push(['container_ref', t('Container reference', 'Ссылка на контейнер'), 32])
  if (cloud)
    exportFields.push(
      ['actor_ref', t('Actor reference', 'Ссылка на субъект'), 32],
      ['resource_ref', t('Resource reference', 'Ссылка на ресурс'), 32],
      ['region', t('AWS region', 'Регион AWS'), 64],
    )
  const options: [keyof Filters, string, string[]][] = [
    ['source_id', t('Source', 'Источник'), (detail.service.sources || []).map((s) => s.id)],
    ['route', t('Route', 'Маршрут'), detail.service.routes],
    [
      'method',
      t('Method', 'Метод'),
      ['GET', 'POST', 'PUT', 'DELETE', 'PATCH', 'OPTIONS', 'HEAD', 'CONNECT', 'TRACE'],
    ],
    [
      'kind',
      t('Event type', 'Тип события'),
      [
        'http_request',
        'deploy',
        'service_start',
        'service_stop',
        'service_failed',
        'reader_status',
        ...(detail.service.sources?.some((s) => fileSnapshot(s, t)) ? ['file_check'] : []),
        ...(detail.service.sources?.some((s) => s.format === 'availability') ? ['availability'] : []),
        'login',
        'process_start',
        'process_observed',
        'process_exit',
        'heartbeat',
        'shutdown',
        ...(docker
          ? [
              'container_create',
              'container_start',
              'container_restart',
              'container_stop',
              'container_die',
              'container_destroy',
              'container_log',
            ]
          : []),
        ...(cloud ? ['cloud_management'] : []),
        ...(edge ? ['edge_decision'] : []),
      ],
    ],
    [
      'decision',
      t('Gateway decision', 'Решение шлюза'),
      ['PASSED', 'DELAYED', 'REJECTED', 'DELAYED_DRY_RUN', 'REJECTED_DRY_RUN'],
    ],
    [
      'auth',
      t('Auth result', 'Результат авторизации'),
      ['success', 'denied', 'admin_success', 'role_changed'],
    ],
  ]
  const select = ([key, label, items]: (typeof options)[number]) => (
    <label key={key}>
      {label}
      <select value={draft[key] || ''} onChange={(e) => set(key, e.target.value)}>
        <option value="">{t('Any', 'Любой')}</option>
        {items.map((item) => (
          <option key={item} value={item}>
            {key === 'kind' && item === 'file_check'
              ? t('File check · file_check', 'Проверка файла · file_check')
              : item === 'edge_decision'
                ? 'Cloudflare · edge_decision'
                : key === 'edge_source' && edgeModule(item, t).toLowerCase() !== item
                  ? item + ' · ' + edgeModule(item, t)
                  : item}
          </option>
        ))}
      </select>
    </label>
  )
  return (
    <form
      id="svc-log-filters"
      className="svc-stack svc-query-form"
      data-expanded={expanded}
      onSubmit={(e) => {
        e.preventDefault()
        apply(draft)
      }}
    >
      <div className="svc-fields svc-search">
        {options.slice(0, 2).map(select)}
        <label>
          {t('HTTP status', 'Код HTTP')}
          <input
            value={draft.status || ''}
            maxLength={3}
            inputMode="numeric"
            placeholder="200"
            onChange={(e) => set('status', e.target.value)}
          />
        </label>
        <label>
          {t('Process', 'Процесс')}
          <input
            value={draft.process || ''}
            maxLength={64}
            autoComplete="off"
            onChange={(e) => set('process', e.target.value)}
          />
        </label>
        <label>
          {t('Request ID', 'ID запроса')}
          <input
            type="search"
            value={draft.request_id || ''}
            maxLength={32}
            autoComplete="off"
            spellCheck={false}
            onChange={(e) => set('request_id', e.target.value.trim())}
          />
        </label>
      </div>
      <details>
        <summary>
          {t('Time, method, outcome and event type', 'Время, метод, результат и тип события')}
        </summary>
        <div className="svc-fields">
          {(['from', 'to'] as const).map((key) => (
            <label key={key}>
              {key === 'from' ? t('From (UTC)', 'С (UTC)') : t('Through (UTC)', 'По (UTC)')}
              <input
                type="datetime-local"
                step={1}
                value={inputTime(draft[key])}
                onChange={(e) => set(key, filterTime(e.target.value))}
              />
            </label>
          ))}
          {options.slice(2).map(select)}
        </div>
        <p>
          {t(
            'An explicit time range overrides the service period. Both bounds are inclusive.',
            'Заданные даты заменяют период сервиса. Обе границы включаются.',
          )}
        </p>
      </details>
      {!!exportFields.length && (
        <details
          open={
            edge && (query.filters.kind === 'edge_decision' || !!query.filters.edge_source)
              ? true
              : undefined
          }
        >
          <summary>{t('Export actions and references', 'Действия и ссылки из выгрузок')}</summary>
          <div className="svc-fields">
            {edge && select(['edge_source', t('Cloudflare module', 'Модуль Cloudflare'), edgeSources])}
            {exportFields.map(([key, text, length]) => (
              <label key={key}>
                {text}
                <input
                  type="search"
                  autoComplete="off"
                  spellCheck={false}
                  maxLength={length}
                  list={edge && key === 'action' ? suggestions : undefined}
                  value={draft[key] || ''}
                  onChange={(e) => set(key, e.target.value.trim())}
                />
              </label>
            ))}
          </div>
          {edge && (
            <>
              <datalist id={suggestions}>
                {edgeActions.map((code) => (
                  <option key={code} value={code}>
                    {edgeAction(code, t)}
                  </option>
                ))}
              </datalist>
              <p>
                {t(
                  'Select Cloudflare · edge_decision under Event type to isolate these imports. An action such as log can occur in more than one export format.',
                  'Для отдельного просмотра записей Cloudflare выберите тип события Cloudflare · edge_decision. Одно действие, например log, бывает в разных форматах выгрузки.',
                )}
              </p>
            </>
          )}
          {(docker || cloud) && (
            <p>
              {t(
                'Use the reference shown in a stored event. It links records for the same service and resource. Leave out names and account numbers.',
                'Ссылка из сохранённой записи связывает события того же сервиса и ресурса. Не вводите имена и номера аккаунтов.',
              )}
            </p>
          )}
        </details>
      )}
      {problem && <p role="alert">{problem}</p>}
      <div className="svc-actions">
        <button className="primary">
          <Lens size={15} />
          {t('Apply filters', 'Применить фильтры')}
        </button>
        <button
          type="button"
          onClick={() => {
            warn('')
            edit({})
            setQuery({ filters: {} })
          }}
        >
          {t('Reset to live', 'Вернуть поток')}
        </button>
      </div>
      <details>
        <summary>
          {t('Saved searches', 'Сохранённые запросы')} · {searches.length}
        </summary>
        <p>
          {t(
            'Save the filters in this tab until reload. No records are saved.',
            'Фильтры доступны в этой вкладке до перезагрузки. Записи в запросе не сохраняются.',
          )}
        </p>
        <div className="svc-actions">
          <label>
            {t('Search name', 'Название запроса')}
            <input
              value={name}
              maxLength={48}
              autoComplete="off"
              onChange={(e) => rename(e.target.value)}
            />
          </label>
          <button
            type="button"
            disabled={
              !name.trim() || searches.length >= 12 || searches.some((s) => s.name === name.trim())
            }
            onClick={() => {
              const error = filterProblem(draft, t)
              if (error) return warn(error)
              save([...searches, { name: name.trim(), filters: { ...draft } }])
              rename('')
            }}
          >
            <BookmarkPlus size={15} />
            {t('Save filters', 'Сохранить фильтры')}
          </button>
        </div>
        {searches.map((s) => (
          <div className="svc-actions" key={s.name}>
            <button type="button" onClick={() => apply(s.filters)}>
              {s.name}
            </button>
            <button
              type="button"
              aria-label={t('Remove ', 'Удалить ') + s.name}
              onClick={() => save(searches.filter((item) => item !== s))}
            >
              <X size={14} />
            </button>
          </div>
        ))}
      </details>
    </form>
  )
}

function ExactBounds({ from, to }: Pick<Filters, 'from' | 'to'>) {
  const t = translate(useRussian())
  if (from && from === to)
    return (
      <small>
        <code>{from}</code>
      </small>
    )
  return (
    <small>
      {t('From', 'С')} <code>{from || '…'}</code>
      <br />
      {t('Through', 'По')} <code>{to || '…'}</code>
    </small>
  )
}

type RecordClock = 'seconds' | 'exact' | 'date'

function RecordTime({ ts, clock }: { ts: string; clock: RecordClock }) {
  const nanos = clock === 'seconds' ? undefined : recordInstant(ts)
  if (nanos === undefined) return <time dateTime={ts}>{stamp(ts, true)}</time>
  const utc = preciseUTC(nanos)
  const fraction = utc.slice(20, 29).replace(/0+$/, '')
  return (
    <time dateTime={utc} title={utc}>
      {clock === 'date' && (
        <>
          {utc.slice(0, 10)}
          <br />
        </>
      )}
      {utc.slice(11, 19)}
      {fraction && (
        <>
          <wbr />.{fraction.padEnd(3, '0')}
        </>
      )}
    </time>
  )
}

function Reading({ event, clock }: { event: EventRecord; clock: RecordClock }) {
  const t = translate(useRussian())
  const decision = attr(event, 'decision')
  const verified = event.kind !== 'file_check' || !!fileCheck(event, t)
  return (
    <>
      <span>
        <RecordTime clock={clock} ts={event.ts} />
        <small>{(verified && attr(event, 'source_id')) || event.kind}</small>
      </span>
      <span>
        <code>{summary(event, t)}</code>
        <small>
          {event.kind}
          {verified && <> · {attr(event, 'resource')}</>}
        </small>
      </span>
      <span>
        {event.kind === 'file_check' ? null : event.kind === 'edge_decision' ? (
          edgeEvent(event) && (
            <small>
              {t('Match index', 'Индекс совпадения')} · {attr(event, 'match_index')}
            </small>
          )
        ) : (
          <>
            {attr(event, 'latency_ms') && attr(event, 'latency_ms') + t(' ms', ' мс')}
            <small>{decision || attr(event, 'auth')}</small>
          </>
        )}
      </span>
    </>
  )
}

function Context({ workspace, detail, query, setQuery, inspect, revoke, refresh, retry, back }: Props) {
  const t = translate(useRussian())
  const focus = query.focused || ''
  const href = eventLink(workspace, detail.service.id, focus)
  const close = back?.run || (() => setQuery({ ...query, focused: undefined }))
  const panel = useRef<HTMLElement>(null)
  const align = useRef(false)
  const fromEvidence = !!back
  useEffect(() => {
    const element = panel.current
    // When returning to a case, let the dialog own focus and let the saved
    // list offset win over this context panel's normal opening alignment.
    if (!element || element.closest('.svc')?.querySelector('.svc-dialog[open]')) return
    const previous = document.activeElement
    element.focus({ preventScroll: true })
    // A direct reference opens before the async record has filled the panel.
    // Expose its start even on a short screen. Keep a visible row in place.
    const fromRow = previous?.closest('.svc-records')
    const mobile = getComputedStyle(element).position === 'static'
    align.current = mobile || !fromRow
    element.scrollIntoView({ block: align.current ? 'start' : 'nearest' })
  }, [focus, fromEvidence])
  const result = useRead<Page>(
    servicePath(detail.service.id) + '/events?context=' + encodeURIComponent(focus),
    revoke,
    refresh,
  )
  // The loading message can be shorter than the available scroll range.
  // Align once after the real record arrives, unless the user has moved on.
  useEffect(() => {
    if (!result || !align.current) return
    align.current = false
    const element = panel.current
    if (
      element &&
      document.activeElement === element &&
      element.getBoundingClientRect().top > window.innerHeight / 4
    ) {
      element.scrollIntoView({ block: 'start' })
    }
  }, [focus, result])
  const records = result?.data?.events || []
  const safe = records.every((e) => inScope(e, workspace, detail.service))
  const event = safe && records.find((e) => e.id === focus)
  const check = event && event.kind === 'file_check'
  const file = event && fileCheck(event, t)
  const id = event && !check && attr(event, 'request_id')
  const nearby = event && !check && nearbyRequestWindow(event, workspace, detail.service, query.frozen)
  const refs = (['container_ref', 'actor_ref', 'resource_ref'] as const).filter(
    (key) => event && !check && attr(event, key),
  )
  const fieldNames = {
    container_ref: t('Container reference', 'Ссылка на контейнер'),
    actor_ref: t('Actor reference', 'Ссылка на субъект'),
    resource_ref: t('Resource reference', 'Ссылка на ресурс'),
  }
  const actions = {
    container_ref: t('Follow container', 'События контейнера'),
    actor_ref: t('Follow actor', 'События субъекта'),
    resource_ref: t('Follow resource', 'События ресурса'),
  }
  const edge = event && edgeEvent(event)
  const outcome = event && attr(event, 'outcome')
  const identity = [
    [t('Event ID', 'ID события'), focus],
    [t('Occurred', 'Произошло'), event && event.ts],
    [t('Received', 'Принято'), event && event.ingested],
    ...(check && !file
      ? []
      : [
          [t('Source', 'Источник'), event && attr(event, 'source_id')],
          [t('Resource alias', 'Псевдоним ресурса'), event && attr(event, 'resource')],
          [t('Reader', 'Модуль чтения'), event && attr(event, 'reader')],
        ]),
  ]
  const fields = check
    ? [
        ...identity,
        [t('File label', 'Метка файла'), file && file.label],
        [t('Comparison', 'Результат сравнения'), file && file.result],
      ]
    : [
        ...identity,
        [t('Service unit', 'Служба'), event && attr(event, 'unit')],
        [t('Process name', 'Имя процесса'), event && attr(event, 'process')],
        [t('Reader state', 'Состояние чтения'), event && attr(event, 'state')],
        [
          t('Reader reason', 'Причина'),
          event && event.kind === 'reader_status' && attr(event, 'reason'),
        ],
        [t('Cloudflare module', 'Модуль Cloudflare'), edge && event && attr(event, 'edge_source')],
        [t('Match index', 'Индекс совпадения'), edge && event && attr(event, 'match_index')],
        [
          t('Action', 'Действие'),
          event && (event.kind !== 'edge_decision' || edge) && attr(event, 'action'),
        ],
        [t('Cloud service', 'Облачный сервис'), event && attr(event, 'cloud_service')],
        [t('AWS region', 'Регион AWS'), event && attr(event, 'region')],
        [t('Identity type', 'Тип субъекта'), event && attr(event, 'identity_type')],
        [
          t('Read only', 'Только чтение'),
          event &&
            typeof event.attrs.read_only === 'boolean' &&
            (event.attrs.read_only ? t('Yes', 'Да') : t('No', 'Нет')),
        ],
        [
          t('Outcome', 'Результат'),
          event && event.kind === 'availability'
            ? resultName(event, t)
            : outcome === 'error_reported'
              ? t('Error reported', 'Есть ошибка')
              : outcome === 'unconfirmed'
                ? t('Outcome unconfirmed', 'Результат не подтверждён')
                : outcome,
        ],
        [
          t('HTTP latency', 'Задержка HTTP'),
          event &&
            event.kind === 'http_request' &&
            attr(event, 'latency_ms') &&
            attr(event, 'latency_ms') + t(' ms', ' мс'),
        ],
        [t('HTTP status', 'Код HTTP'), event && event.kind === 'availability' && attr(event, 'status')],
        [
          t('Check latency', 'Время проверки'),
          event &&
            event.kind === 'availability' &&
            attr(event, 'latency_ms') &&
            attr(event, 'latency_ms') + t(' ms', ' мс'),
        ],
        [t('Exit code', 'Код завершения'), event && attr(event, 'exit_code')],
        [t('Log level', 'Уровень сообщения'), event && attr(event, 'level')],
        [t('Stream', 'Поток'), event && attr(event, 'stream')],
        ...refs.map((key) => [fieldNames[key], event && attr(event, key)]),
        [t('Request ID', 'ID запроса'), id],
        [t('Auth result', 'Результат авторизации'), event && attr(event, 'auth')],
        [t('Gateway decision', 'Решение шлюза'), event && attr(event, 'decision')],
      ]
  return (
    <aside
      className="svc-panel svc-stack svc-context"
      tabIndex={-1}
      ref={panel}
      onKeyDown={(event) => {
        if (event.key === 'Escape') {
          // Native Escape can also cancel the incident dialog reopened by this key.
          event.preventDefault()
          event.stopPropagation()
          close()
        }
      }}
      aria-label={t('Event context', 'Контекст записи')}
    >
      <div className="svc-spread">
        <h2>{t('Event context', 'Контекст записи')}</h2>
        {/* Remove the old return control when it becomes a standalone
            close action. A modal must not restore focus to the wrong action. */}
        <button key={back ? 'return' : 'close'} onClick={close}>
          {back ? <ArrowLeft size={14} /> : <X size={14} />}
          {back?.label || t('Close', 'Закрыть')}
        </button>
      </div>
      {!result ? (
        <p role="status">{t('Loading surrounding records…', 'Загружаем соседние записи…')}</p>
      ) : result.failed || !event ? (
        <p role="alert">
          {t('The selected record is unavailable.', 'Выбранная запись недоступна.')}{' '}
          <button onClick={retry}>{t('Retry', 'Повторить')}</button>
        </p>
      ) : (
        <>
          <h3>{summary(event, t)}</h3>
          {edge && <EdgeScopeNote />}
          <RelatedIncidents
            key={focus}
            {...{ workspace, detail, query, setQuery, inspect, revoke, refresh, retry }}
            related={result.data?.related}
          />
          <DeliveryTrace
            key={'trace-' + event.id}
            workspace={workspace}
            service={detail.service.id}
            eventID={event.id}
            revoke={revoke}
          />
          <dl className="svc-values">
            {fields.map(([label, value]) =>
              value ? (
                <div key={String(label)}>
                  <dt>{label}</dt>
                  <dd>
                    <code>{value}</code>
                  </dd>
                </div>
              ) : null,
            )}
          </dl>
          <div className="svc-actions">
            {href && (
              <a href={href} target="_blank" rel="noreferrer">
                {t('Open record in a new tab', 'Открыть запись в новой вкладке')}{' '}
                <ExternalLink size={13} />
              </a>
            )}
            {refs.map((key) => (
              <button
                key={key}
                onClick={() => setQuery({ filters: { [key]: attr(event, key) }, frozen: query.frozen })}
              >
                {actions[key]}
                <ArrowRight size={15} />
              </button>
            ))}
            {id && (
              <button onClick={() => setQuery({ filters: { request_id: id }, frozen: query.frozen })}>
                {t('Follow request', 'Проследить запрос')}
                <ArrowRight size={15} />
              </button>
            )}
          </div>
          {id && nearby && (
            <div className="svc-notice svc-stack">
              <p>
                {t(
                  'The other source may record a different time. This search replaces the current filters with the same request ID across this service, up to five minutes before and after this record.',
                  'Время у второго источника может отличаться. Поиск заменит текущие фильтры. Будем искать этот ID во всём сервисе за пять минут до и после записи.',
                )}
              </p>
              <ExactBounds {...nearby} />
              <button
                type="button"
                onClick={() => setQuery({ filters: { request_id: id, ...nearby }, frozen: nearby })}
              >
                {t('Same ID · ±5 min', 'Тот же ID · ±5 мин')}
                <ArrowRight size={15} />
              </button>
            </div>
          )}
          {check ? (
            <p>
              {t(
                'This comparison covers the approved file at the recorded time. An unavailable check leaves the file state unknown. Device heartbeats and log rotation are separate events.',
                'Сравнение относится к согласованному файлу на момент записи. Если проверить файл не удалось, его состояние неизвестно. Сигнал связи с устройством и ротация журнала учитываются отдельно.',
              )}
            </p>
          ) : (
            <details>
              <summary>{t('Stored sanitized record', 'Сохранённая очищенная запись')}</summary>
              <pre tabIndex={0}>{JSON.stringify(event, null, 2)}</pre>
            </details>
          )}
          <h3>{t('Nearby records in the service', 'Соседние записи сервиса')}</h3>
          <p>
            {t(
              'Time proximity alone does not establish a relationship.',
              'Близость по времени сама по себе не подтверждает связь.',
            )}
          </p>
          <ul className="svc-list">
            {records.map((e) => (
              <li key={e.id}>
                <button
                  aria-current={e.id === focus}
                  onClick={() => setQuery({ ...query, focused: e.id })}
                >
                  <RecordTime
                    ts={e.ts}
                    clock={e.ts.slice(0, 10) === event.ts.slice(0, 10) ? 'exact' : 'date'}
                  />
                  <code>{summary(e, t)}</code>
                </button>
              </li>
            ))}
          </ul>
        </>
      )}
    </aside>
  )
}

export function Logs(props: Props) {
  const { workspace, detail, query, setQuery, retry } = props
  const t = translate(useRussian())
  const cursors = query.cursors || []
  const [expanded, expand] = useState(false)
  const toggle = useRef<HTMLButtonElement>(null)
  const restoreRow = useRef(query.focused || '')
  const title = useRef<HTMLHeadingElement>(null)
  const results = useRef<HTMLHeadingElement>(null)
  const entry = useRef<Query | undefined>(undefined)
  const list = useRef<HTMLOListElement>(null)
  const paused = isFrozen(query)
  const result = useLogPage(props)
  const { from, to } = result?.range || query.frozen || detail
  const freeze = { from, to }
  const page = result?.data
  const records = page?.events || []
  const safe = records.every((e) => inScope(e, workspace, detail.service))
  const { takeFileFocus } = props
  useLayoutEffect(() => {
    // A keyboard entry from a receipt is a one-time handoff. It is not
    // part of saved filters, a deep link or the remembered navigation state.
    if (takeFileFocus()) entry.current = query
    if (!entry.current) return
    if (entry.current !== query || document.activeElement !== document.getElementById('main')) {
      entry.current = undefined
      return
    }
    if (!result) return
    entry.current = undefined
    const target = list.current?.querySelector('button') || results.current
    target?.focus({ preventScroll: true })
    target?.scrollIntoView({ block: 'nearest' })
  }, [takeFileFocus, query, result])
  useEffect(() => {
    if (query.focused) {
      restoreRow.current = query.focused
      return
    }
    if (!restoreRow.current || !result) return
    const target = restoreRow.current
    restoreRow.current = ''
    const row = Array.from(list.current?.children || []).find(
      (li) => li.getAttribute('data-event-id') === target,
    )
    if (
      document.activeElement === document.body ||
      document.activeElement === row?.querySelector('button')
    ) {
      const target = row?.querySelector('button') || title.current
      target?.focus({ preventScroll: true })
      target?.scrollIntoView({ block: 'nearest' })
    }
  }, [result, query.focused])
  const custom = !!(query.filters.from || query.filters.to)
  const clock =
    custom || query.filters.request_id
      ? from.slice(0, 10) === to.slice(0, 10)
        ? 'exact'
        : 'date'
      : 'seconds'
  const filters = Object.entries(query.filters).filter(([, v]) => v)
  return (
    <div className="svc-stack">
      <section className="svc-panel svc-stack">
        <div className="svc-spread">
          <h2 ref={title} tabIndex={-1}>
            {t('Log Explorer', 'Журнал событий')}
          </h2>
          <div className="svc-actions">
            <button
              type="button"
              ref={toggle}
              className="svc-filter-toggle"
              aria-expanded={expanded}
              aria-controls="svc-log-filters"
              onClick={() => expand(!expanded)}
            >
              <SlidersHorizontal size={15} />
              {t('Filters', 'Фильтры')}
            </button>
            {props.back && !query.focused && (
              <button onClick={props.back.run}>
                <ArrowLeft size={14} />
                {props.back.label}
              </button>
            )}
            <button
              onClick={() =>
                setQuery(
                  paused
                    ? { filters: { ...query.filters, from: undefined, to: undefined } }
                    : { ...query, frozen: freeze },
                )
              }
            >
              {paused ? <CirclePlay size={16} /> : <CirclePause size={16} />}
              {paused
                ? t('Resume live', 'Возобновить поток')
                : t('Pause live updates', 'Приостановить поток')}
            </button>
          </div>
        </div>
        <SearchForm
          key={JSON.stringify(query.filters)}
          {...props}
          expanded={expanded}
          setQuery={(next) => {
            if (toggle.current?.offsetWidth) {
              expand(false)
              toggle.current.focus()
            }
            setQuery(next)
          }}
        />
      </section>
      <div className={query.focused ? 'svc-layout svc-inspector' : 'svc-stack'}>
        <section className="svc-panel svc-stack">
          <div className="svc-spread">
            <h2 ref={results} tabIndex={-1}>
              {custom && result && (result.failed || !safe)
                ? t('Log results unavailable', 'Не удалось загрузить записи журнала')
                : custom && result && !records.length
                  ? t('No matching log records', 'В журнале нет подходящих записей')
                  : paused
                    ? t('Paused', 'Пауза')
                    : t('Live records', 'Поток записей')}
            </h2>
            {custom ? (
              <ExactBounds from={query.filters.from} to={query.filters.to} />
            ) : (
              <small>{stamp(from) + ' – ' + stamp(to)}</small>
            )}
          </div>
          {result?.delayed && (
            <p role="status" className="svc-warn">
              {t(
                'Live updates are delayed. Showing the last service interval while reconnecting.',
                'Обновления запаздывают. До восстановления связи показан последний доступный интервал сервиса.',
              )}
            </p>
          )}
          {!!filters.length && (
            <div className="svc-actions">
              {filters.map(([k, v]) => (
                <button
                  key={k}
                  onClick={() => {
                    const next = { ...query.filters }
                    delete next[k as keyof Filters]
                    setQuery({ filters: next, frozen: query.frozen })
                  }}
                >
                  <code>
                    {k}={v}
                  </code>
                  <X size={14} />
                </button>
              ))}
            </div>
          )}
          {query.filters.request_id && (
            <p>
              {t(
                'Matching IDs alone cannot confirm one request. Compare both sources, the method, route and timestamps. Missing or repeated observations can leave the match uncertain.',
                'Одинаковый ID сам по себе не доказывает, что запрос один. Сверьте источники, метод, маршрут и время. При пропусках и повторах связь может остаться неясной.',
              )}
            </p>
          )}
          {!result ? (
            <p role="status">{t('Loading logs…', 'Загружаем журнал…')}</p>
          ) : result.failed || !safe ? (
            <p role="alert">
              {t(
                'Logs are unavailable. Check the source and filters.',
                'Журнал недоступен. Проверьте источник и фильтры.',
              )}{' '}
              <button onClick={retry}>{t('Retry', 'Повторить')}</button>
            </p>
          ) : !records.length ? (
            <p>
              {t(
                'No records match this interval and filters. Expand the period or clear the filters.',
                'За этот интервал совпадений нет. Увеличьте период или сбросьте фильтры.',
              )}
            </p>
          ) : (
            <>
              <small>
                {t(
                  'Newest first · UTC. Opening a record pauses this view. Readers keep running.',
                  'Сначала новые · UTC. Открытие записи приостанавливает обновление списка. Чтение продолжается.',
                )}
              </small>
              <ol ref={list} className="svc-list svc-records">
                {records.map((event) => (
                  <li key={event.id} data-event-id={event.id}>
                    <button
                      aria-current={query.focused === event.id}
                      onClick={() => {
                        restoreRow.current = event.id
                        setQuery({ ...query, frozen: freeze, focused: event.id })
                      }}
                    >
                      <Reading event={event} clock={clock} />
                    </button>
                  </li>
                ))}
              </ol>
              {page?.truncated && (
                <p className="svc-warn">
                  {t(
                    'This search is bounded. Narrow the time interval for more detail.',
                    'Поиск ограничен. Сократите интервал для уточнения.',
                  )}
                </p>
              )}
              <div className="svc-actions">
                {!!cursors.length && (
                  <button
                    onClick={() =>
                      setQuery({ ...query, cursors: cursors.slice(0, -1), focused: undefined })
                    }
                  >
                    <ArrowLeft size={15} />
                    {t('Newer', 'Новее')}
                  </button>
                )}
                {page?.next && (
                  <button
                    onClick={() =>
                      setQuery({
                        ...query,
                        frozen: freeze,
                        cursors: [...cursors, page.next!],
                        focused: undefined,
                      })
                    }
                  >
                    {t('Older', 'Старше')}
                    <ArrowRight size={15} />
                  </button>
                )}
              </div>
            </>
          )}
        </section>
        {query.focused && <Context {...props} query={{ ...query, frozen: query.frozen || freeze }} />}
      </div>
    </div>
  )
}
