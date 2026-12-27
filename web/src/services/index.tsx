import { type RefObject, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { ArrowRight, CheckCircle2, Plus, RefreshCw } from 'lucide-react'
import { useRussian } from '../language'
import { useRead } from './client'
import { IncidentDialog } from './incident'
import type { EvidencePosition } from './evidence-position'
import { Logs } from './logs'
import { detailDelay } from './watch'
import { Exercise } from './exercise'
import {
  availableReaders,
  inScope,
  labReady,
  observation,
  servicePath,
  stamp,
  startView,
  summary,
  translate,
} from './model'
import { Notifications } from './notifications'
import { forState } from './delivery-query'
import { Incidents } from './case-list'
import { HTTPGuide, Overview, type Moves } from './overview'
import { missingHTTP } from './traffic'
import { RoutePanel } from './route-panel'
import { ProtectionPanel } from './protection-panel'
import { Reports } from './reports'
import { handoffScope } from './shift'
import { useHandoff } from './shift-read'
import { StoragePanel } from './storage-panel'
import { DetectionRules } from './rules'
import { Wizard, Workspaces } from './setup'
import { Sample } from './sources'
import { SourceList } from './source-list'
import { Verification } from './daily-status'
import { SiteGuide } from './daily-site'
import type { Catalog, Detail, Filters, Props, Range, Search, Section, View } from './types'
import './services.css'
import './daily.css'

// Keep only navigation and explicit query choices across a case investigation.
// The shell clears this ref on load and revocation. A same-session state
// refresh can replace the State object without losing this navigation.
type Position = { main: number; document: number }
const position = (): Position => ({
  main: document.getElementById('main')?.scrollTop || 0,
  document: window.scrollY,
})
type ConsoleView = View & {
  returnPoint?: EvidencePosition
  chart?: Range
  brief?: boolean
  deliveryFocus?: { id?: string }
}
type Memory = {
  view: ConsoleView
  searches: Record<string, Search[]>
  offset?: Position
  caseEntry?: string
}
export type ServiceReturn = Memory & { scope: string }
type ServiceProps = Props & { returnTo: RefObject<ServiceReturn | null> }

function jumpToTop() {
  const panel = document.getElementById('main')
  if (panel) {
    panel.scrollTop = 0
    if (window.scrollY) panel.scrollIntoView({ block: 'start' })
    panel.focus({ preventScroll: true })
  }
}

export function Services(props: ServiceProps) {
  const { workspace, actor, role, profile, source, team_live } = props.state
  const scope = JSON.stringify([workspace, actor, role, profile, source, team_live])
  return <Console key={scope} {...props} scope={scope} />
}

function Console(props: ServiceProps & { scope: string }) {
  const { state, onAccessRevoked: revoke, go } = props
  const ru = useRussian()
  const t = translate(ru)
  const [memory] = useState<Memory>(() => {
    const previous = props.returnTo.current
    return previous?.scope === props.scope
      ? previous
      : { view: startView(location.hash, state.workspace), searches: {} }
  })
  useLayoutEffect(() => {
    props.returnTo.current = null
  }, [props.returnTo])
  const [view, setView] = useState<ConsoleView>(memory.view)
  const [queries, store] = useState(memory.searches)
  const [origin, rememberOrigin] = useState<{ view: ConsoleView; offset: Position; event: string }>()
  const landing = useRef<{ entry: 'case' | 'report' | 'title' | 'chart'; id?: string } | undefined>(
    undefined,
  )
  const [adding, add] = useState<false | 'all' | 'check' | 'http'>(false)
  const [recent, created] = useState<string[]>([])
  const fileFocus = useRef<Filters | undefined>(undefined)
  const [revision, bump] = useState(0)
  const refresh = () => bump((v) => v + 1)
  const { minutes, section, environment } = view
  const current = useRead<Catalog>('/services', revoke, revision, 12000)
  const catalog = current?.data
  const all = catalog?.services || []
  const viewingHandoff =
    view.reportCase === handoffScope &&
    (section === 'reports' || (section === 'logs' && origin?.view.section === 'reports'))
  const handoff = useHandoff(
    { workspace: state.workspace, environment, minutes, catalog: all },
    !!catalog?.enabled && viewingHandoff,
    revoke,
  )
  const available = all.filter((s) => !environment || s.environment === environment)
  const selected = view.selected || available[0]?.id || ''
  const item = available.find((s) => s.id === selected)
  const result = useRead<Detail>(
    catalog?.enabled && selected && (item || recent.length) && !adding
      ? servicePath(selected) + '?minutes=' + minutes
      : '',
    revoke,
    revision,
    section === 'logs' ? detailDelay : 3000,
  )
  const detail = result?.data
  const service = detail?.service || item
  const ok =
    detail &&
    service &&
    service.id === selected &&
    (!item || service.environment === item.environment) &&
    (detail.events || []).every((e) => inScope(e, state.workspace, service)) &&
    (detail.cases || []).every(
      (c) => c.service === service.id && (!c.case || c.case.workspace === state.workspace),
    )
  // A modal can outlive its original button after an evidence pivot.
  // Restore by stable ID when that section remounts. Never steal focus
  // from a different visible control chosen while the user was waiting.
  useLayoutEffect(() => {
    const move = landing.current
    const root = document.getElementById('main')
    if (!move || !root || view.incident) return
    landing.current = undefined
    if (move.entry === 'chart') {
      const saved = root.querySelector<HTMLButtonElement>('.svc [data-chart-return]')
      saved?.focus({ preventScroll: true })
      // The delivery and monitor rows above can still grow after the first
      // read. Leave room below the button without re-focusing on every poll.
      saved?.scrollIntoView({ block: 'center' })
      return
    }
    if (move.entry === 'title') {
      jumpToTop()
      root.querySelector<HTMLElement>('.svc [data-section-title]')?.focus({ preventScroll: true })
      return
    }
    const attribute = move.entry === 'case' ? 'data-case-entry' : 'data-report-entry'
    const active = document.activeElement
    const candidates = Array.from(
      root.querySelectorAll<HTMLButtonElement>('.svc button[' + attribute + ']'),
    )
    const target = candidates.find(
      (el) => el.getAttribute(attribute) === move.id && el.getClientRects().length,
    )
    // Native dialog close can restore focus to the old log context itself.
    // Move into its matching case button without stealing focus elsewhere.
    if (
      active &&
      active !== document.body &&
      active !== root &&
      active.getClientRects().length &&
      !(target && active.contains(target))
    )
      return
    const button = target || root
    button.focus({ preventScroll: true })
    if (move.entry === 'case') target?.scrollIntoView({ block: 'nearest' })
  }, [section, view.incident, origin])
  // A related incident link can arrive after the catalog and the record.
  // Follow it once, and give up as soon as the user starts navigating.
  useLayoutEffect(() => {
    const id = memory.caseEntry
    const main = document.getElementById('main')
    if (!id || !main) return
    const observer = new MutationObserver(focusEntry)
    const timer = window.setTimeout(cancel, 5000)
    function cancel() {
      observer.disconnect()
      window.clearTimeout(timer)
      document.removeEventListener('keydown', cancel, true)
      document.removeEventListener('pointerdown', cancel, true)
      document.removeEventListener('wheel', cancel, true)
    }
    function focusEntry() {
      if (!main) return
      const entries = main.querySelectorAll<HTMLButtonElement>('.svc button[data-case-entry]')
      const match = Array.from(entries).find(
        (el) => el.dataset.caseEntry === id && el.getClientRects().length && !el.disabled,
      )
      if (!match) return
      cancel()
      match.focus({ preventScroll: true })
      // Keep the selected record at its reading position. A different
      // viewport or language can move its incident button off screen.
      if (memory.view.section === 'logs' && memory.offset) {
        main.scrollTop = memory.offset.main
        window.scrollTo(0, memory.offset.document)
        const bounds = main.getBoundingClientRect()
        const button = match.getBoundingClientRect()
        if (
          button.top >= Math.max(bounds.top, 0) &&
          button.bottom <= Math.min(bounds.bottom, innerHeight)
        )
          return
      }
      match.scrollIntoView({ block: 'center' })
    }
    document.addEventListener('keydown', cancel, true)
    document.addEventListener('pointerdown', cancel, true)
    document.addEventListener('wheel', cancel, { capture: true, passive: true })
    observer.observe(main, { subtree: true, childList: true })
    focusEntry()
    return cancel
  }, [memory])
  const marker = useRef(memory.caseEntry ? undefined : memory.offset)
  useLayoutEffect(() => {
    if (!ok || !marker.current) return
    const element = document.getElementById('main')
    if (!element) return
    const offset = marker.current
    marker.current = undefined
    const observer = new ResizeObserver(() => {
      const root = document.scrollingElement || document.documentElement
      if (
        element.scrollHeight + 1 >= offset.main + element.clientHeight &&
        root.scrollHeight + 1 >= offset.document + root.clientHeight
      ) {
        element.scrollTop = offset.main
        window.scrollTo(0, offset.document)
        observer.disconnect()
      }
    })
    if (element.firstElementChild) observer.observe(element.firstElementChild)
    const timeout = window.setTimeout(() => observer.disconnect(), 5000)
    return () => {
      observer.disconnect()
      window.clearTimeout(timeout)
    }
  }, [ok, section, view.incident, origin])
  useEffect(() => {
    function follow() {
      if (!location.hash.startsWith('#services?')) return
      add(false)
      created([])
      rememberOrigin(undefined)
      setView(startView(location.hash, state.workspace))
    }
    window.addEventListener('hashchange', follow)
    return () => window.removeEventListener('hashchange', follow)
  }, [state.workspace])

  function update(patch: Partial<ConsoleView>) {
    setView((prev) => ({ ...prev, selected, returnPoint: undefined, ...patch }))
  }
  function remember(caseEntry?: string) {
    props.returnTo.current = {
      scope: props.scope,
      view: { ...view, selected, incident: undefined, returnPoint: undefined, deliveryFocus: undefined },
      searches: queries,
      offset: position(),
      caseEntry,
    }
  }
  function close() {
    landing.current = { entry: 'case', id: view.incident }
    update({ incident: undefined })
    if (location.hash.startsWith('#services?')) window.history.replaceState(null, '', '#services')
  }
  function select(id: string, env: string, keepHandoff = false) {
    rememberOrigin(undefined)
    if (location.hash.startsWith('#services?')) window.history.replaceState(null, '', '#services')
    created([])
    if (keepHandoff) handoff.regenerate()
    setView({
      selected: id,
      environment: env,
      minutes,
      brief: view.brief,
      section: keepHandoff ? 'reports' : 'overview',
      reportCase: keepHandoff ? handoffScope : undefined,
      query: { filters: {} },
    })
  }
  function startHandoff() {
    handoff.regenerate()
    landing.current = { entry: 'title' }
    show('reports')
    update({ reportCase: handoffScope })
  }
  function handoffJump(id: string, caseID?: string) {
    if (!viewingHandoff || !available.some((service) => service.id === id)) return
    if (!caseID) {
      select(id, environment)
      jumpToTop()
      return
    }
    if (selected === id) {
      inspect(caseID)
      return
    }
    // A different service needs its own detail response before opening
    // the case. Retain the frozen handoff above that service boundary.
    marker.current = position()
    rememberOrigin(undefined)
    created([])
    if (location.hash.startsWith('#services?')) window.history.replaceState(null, '', '#services')
    setView({
      selected: id,
      environment,
      minutes,
      section: 'reports',
      reportCase: handoffScope,
      incident: caseID,
      query: { filters: {} },
    })
  }
  function show(page: Section) {
    rememberOrigin(undefined)
    if (location.hash.startsWith('#services?')) window.history.replaceState(null, '', '#services')
    update({ section: page, incident: undefined, deliveryFocus: undefined })
    jumpToTop()
  }
  function logs(filters: Filters, focused?: string) {
    const chart =
      section === 'overview' && filters.from && filters.to
        ? { from: filters.from, to: filters.to }
        : undefined
    update({
      section: 'logs',
      incident: undefined,
      chart,
      query: {
        filters,
        focused,
        frozen: detail && (focused || filters.to) ? { from: detail.from, to: detail.to } : undefined,
      },
    })
    jumpToTop()
  }
  function inspect(id: string) {
    if (origin?.view.incident === id) {
      returnToOrigin()
      return
    }
    update({ incident: id })
  }
  function evidence(event: string, returnPoint?: EvidencePosition) {
    rememberOrigin({ view: { ...view, selected, returnPoint }, offset: position(), event })
    logs({}, event)
  }
  function returnToOrigin() {
    if (!origin || origin.view.selected !== selected) return
    if (origin.view.section === 'reports' && !origin.view.incident)
      landing.current = { entry: 'report', id: origin.event }
    marker.current = origin.offset
    rememberOrigin(undefined)
    setView(origin.view)
  }
  function search(query: View['query']) {
    if (location.hash.startsWith('#services?') && query.focused !== view.query.focused)
      window.history.replaceState(null, '', '#services')
    update({
      chart: query.frozen || query.filters.from || query.filters.to ? view.chart : undefined,
      query:
        query.focused && query.focused === view.query.focused ? query : { ...query, related: undefined },
    })
  }
  const error = (message: string) => (
    <p role="alert">
      {message} <button onClick={refresh}>{t('Retry', 'Повторить')}</button>
    </p>
  )
  const button = (
    <button
      className={all.length ? '' : 'primary'}
      aria-label={t('Add Infrastructure', 'Добавить инфраструктуру')}
      title={t('Add Infrastructure', 'Добавить инфраструктуру')}
      type="button"
      onClick={() => {
        add('all')
        jumpToTop()
      }}
    >
      <Plus size={16} />
      <span className="svc-add-text">{t('Add Infrastructure', 'Добавить инфраструктуру')}</span>
    </button>
  )
  const page = (content: React.ReactNode) => (
    <article className="svc svc-stack" lang={ru ? 'ru' : 'en'}>
      {content}
    </article>
  )
  if (!current) return page(<p role="status">{t('Loading services…', 'Загружаем сервисы…')}</p>)
  if (!catalog || current.failed)
    return page(
      error(t('Service access could not be checked.', 'Не удалось проверить доступ к сервисам.')),
    )
  const setup = { catalog, refresh, revoke, go }
  if (!catalog.enabled) return page(<Workspaces {...setup} enterWorkspace={props.enterWorkspace} />)
  if (adding && catalog.capabilities.manage)
    return page(
      <Wizard
        {...setup}
        preferred={selected}
        workspace={state.workspace}
        startWith={adding}
        cancel={() => {
          add(false)
          refresh()
          jumpToTop()
        }}
        registered={(id, ids) => {
          add(false)
          created(ids)
          setView({
            selected: id,
            environment: '',
            minutes,
            section: 'infrastructure',
            query: { filters: {} },
          })
          refresh()
          jumpToTop()
        }}
      />,
    )
  if (!all.length && !recent.length)
    return page(
      <section className="svc-setup svc-stack">
        <h1>{t('Services', 'Сервисы')}</h1>
        <p>
          {t(
            'Connect a website, an API or a Linux server. Check incoming records before making any decisions.',
            'Подключите сайт, API или сервер Linux. Перед принятием решений проверьте поступление записей.',
          )}
        </p>
        {catalog.capabilities.manage ? (
          <>
            {button}
            {!catalog.capabilities.lab && <SiteGuide />}
          </>
        ) : (
          <p role="status">
            {t('Only an administrator can add a service here.', 'Добавить сервис может администратор.')}
          </p>
        )}
        {catalog.capabilities.lab && (
          <p>
            {t(
              'Private lab · only synthetic traffic and dedicated test services.',
              'Частный стенд · только вымышленные данные и выделенные тестовые сервисы.',
            )}
          </p>
        )}
      </section>,
    )
  if (!item && !recent.length)
    return page(
      <>
        <h1>{t('Services', 'Сервисы')}</h1>
        <p role="alert">
          {t(
            'The selected service is unavailable in this workspace.',
            'Выбранный сервис недоступен в этом пространстве.',
          )}
        </p>
        <button onClick={() => select('', '')}>
          {t('Show available services', 'Показать доступные сервисы')}
        </button>
      </>,
    )
  const sections: [Section, string][] = [
    ['overview', t('Overview', 'Обзор сервиса')],
    ['logs', t('Log Explorer', 'Журнал событий')],
    ['infrastructure', t('Infrastructure', 'Инфраструктура')],
    ['incidents', t('Incidents', 'Инциденты')],
    ['protection', t('Active protection', 'Активная защита')],
    ['notifications', t('Notifications', 'Уведомления')],
    ['reports', t('Reports', 'Отчёты')],
  ]
  const compactIdentity =
    service &&
    (Array.from(service.name).length > 36 ||
      [service.domain, service.environment, service.owner].join(' · ').length > 84)
  const header = (
    <>
      <header className="svc-spread svc-head">
        <div>
          <h1 className={compactIdentity ? 'svc-heading-long' : undefined}>
            {service?.name || selected}
          </h1>
          <p>
            <code>{selected}</code> · {service?.environment}
            {!compactIdentity && service?.domain && ' · ' + service.domain}
            {!compactIdentity && service?.owner && ' · ' + service.owner}
            {catalog.capabilities.lab && <> · {t('Private lab', 'Частный стенд')}</>}
          </p>
          {compactIdentity && service && (
            <details className="svc-identity">
              <summary>{t('Full service details', 'Полные сведения о сервисе')}</summary>
              <dl className="svc-values">
                <div>
                  <dt>{t('Service name', 'Название сервиса')}</dt>
                  <dd>{service.name}</dd>
                </div>
                {service.domain && (
                  <div>
                    <dt>{t('Domain', 'Домен')}</dt>
                    <dd>{service.domain}</dd>
                  </div>
                )}
                {service.owner && (
                  <div>
                    <dt>{t('Owner', 'Ответственный')}</dt>
                    <dd>{service.owner}</dd>
                  </div>
                )}
              </dl>
            </details>
          )}
        </div>
        <div className="svc-actions">
          <button
            title={t('Refresh', 'Обновить')}
            aria-label={t('Refresh services', 'Обновить сервисы')}
            onClick={refresh}
          >
            <RefreshCw size={15} />
          </button>
          {catalog.capabilities.manage && button}
        </div>
      </header>
      <div className="svc-scopes">
        <label>
          {t('Environment', 'Среда')}
          <select
            value={environment}
            onChange={(e) => {
              const env = e.target.value
              select(
                !env || service?.environment === env
                  ? selected
                  : all.find((s) => s.environment === env)?.id || '',
                env,
                viewingHandoff && section === 'reports',
              )
            }}
          >
            <option value="">{t('All environments', 'Все среды')}</option>
            {[...new Set(all.map((s) => s.environment))].map((env) => (
              <option key={env}>{env}</option>
            ))}
          </select>
        </label>
        <label>
          {t('Service', 'Сервис')}
          <select value={selected} onChange={(e) => select(e.target.value, environment)}>
            {available.map((s) => (
              <option key={s.id} value={s.id}>
                {Array.from(s.name).length > 36 ? s.id + ' · ' + s.name : s.name + ' · ' + s.id}
              </option>
            ))}
          </select>
        </label>
        <label>
          {t('Period', 'Период')}
          <select
            value={minutes}
            onChange={(e) =>
              update({
                minutes: Number(e.target.value),
                chart: undefined,
                query: { filters: { ...view.query.filters, from: undefined, to: undefined } },
              })
            }
          >
            {[5, 15, 60, 360, 1440].map((m) => (
              <option key={m} value={m}>
                {m >= 60 ? m / 60 + t(' h', ' ч') : m + t(' min', ' мин')}
              </option>
            ))}
          </select>
        </label>
        <label className="svc-tools">
          {t('Service tools', 'Раздел сервиса')}
          <select value={section} onChange={(e) => show(e.target.value as Section)}>
            {sections.map(([key, label]) => (
              <option key={key} value={key}>
                {label}
                {key === 'incidents' && service?.open_cases ? ' · ' + service.open_cases : ''}
              </option>
            ))}
          </select>
        </label>
        {detail && !result?.failed && (
          <small>
            {t('Updated', 'Обновлено')} · {stamp(detail.to, true)} UTC
          </small>
        )}
      </div>
      <nav aria-label={t('Service tools', 'Работа с сервисом')} className="svc-nav">
        {sections.map(([key, label]) => (
          <button
            key={key}
            type="button"
            aria-current={section === key ? 'page' : undefined}
            onClick={() => show(key)}
          >
            {label}
            {key === 'incidents' && !!service?.open_cases && <span>{service.open_cases}</span>}
          </button>
        ))}
      </nav>
    </>
  )
  if (!result)
    return page(
      <>
        {header}
        <p role="status">{t('Loading service…', 'Загружаем сервис…')}</p>
      </>,
    )
  if (result.failed || !ok || !detail || !service)
    return page(
      <>
        {header}
        {error(
          t(
            'Service data is unavailable. Check the connection and refresh.',
            'Данные сервиса недоступны. Проверьте подключение и обновите.',
          ),
        )}
      </>,
    )
  const reads = { detail, refresh: revision, retry: refresh, revoke }
  const canAddCheck =
    catalog.capabilities.manage &&
    !service.sources?.some((s) => s.format === 'availability' && s.status !== 'revoked') &&
    availableReaders(catalog).some(
      (reader) =>
        reader.service === service.id &&
        reader.environment === service.environment &&
        reader.format === 'availability',
    )
  const addCheck = canAddCheck
    ? () => {
        add('check')
        jumpToTop()
      }
    : undefined
  const addHTTP =
    catalog.capabilities.manage && detail.capabilities.manage
      ? () => {
          add('http')
          jumpToTop()
        }
      : undefined
  const moves: Moves = { ...reads, show, inspect, logs, received: result.received, addCheck, addHTTP }
  const sourceControls = {
    catalog,
    service,
    refresh,
    revoke,
    logs: (filters: Filters, focusResult = false) => {
      fileFocus.current = focusResult ? filters : undefined
      logs(filters)
    },
    workspace: state.workspace,
    received: result.received,
    to: detail.to,
  }
  const registered = recent.flatMap(
    (id) => service.sources?.filter((s) => s.id === id && s.status !== 'revoked') || [],
  )
  const first = detail.events?.find(
    (e) => e.kind !== 'reader_status' && registered.some((s) => s.id === e.attrs?.source_id),
  )
  const key = JSON.stringify([service.id, service.environment])
  // An evidence pivot should return to the reviewed report, including the
  // original generation time and expanded references. Keep it in memory only.
  const returningToReport =
    section === 'logs' &&
    origin?.view.section === 'reports' &&
    origin.view.selected === selected &&
    origin.view.minutes === minutes &&
    origin.view.reportCase === view.reportCase
  return page(
    <>
      {header}
      {detail.truncated && (
        <p className="svc-warn" role="status">
          {t(
            'Only part of the interval was processed. Shorten the period to check totals.',
            'Обработана часть интервала. Сократите период для проверки итогов.',
          )}
        </p>
      )}
      <div className="svc-stack" key={key}>
        {section === 'overview' && (
          <Overview
            {...moves}
            state={state}
            brief={!!view.brief}
            changeView={(brief) => update({ brief })}
            openDelivery={(filter, id) => {
              show('notifications')
              update({
                deliveryQuery: forState(filter),
                deliveryFocus: id || filter !== 'all' ? { id } : undefined,
              })
            }}
            chart={view.chart}
          />
        )}
        {section === 'logs' && (
          <Logs
            minutes={minutes}
            workspace={state.workspace}
            detail={detail}
            query={view.query}
            setQuery={search}
            takeFileFocus={() => {
              const take = fileFocus.current === view.query.filters
              fileFocus.current = undefined
              return take
            }}
            back={
              origin && origin.view.selected === selected
                ? {
                    label: origin.view.incident
                      ? t('Back to incident', 'К инциденту')
                      : t('Back to report', 'К отчёту'),
                    run: returnToOrigin,
                  }
                : view.chart && !view.query.focused
                  ? {
                      label: t('Back to chart', 'К графику'),
                      run: () => {
                        landing.current = { entry: 'chart' }
                        update({ brief: false })
                        show('overview')
                      },
                    }
                  : undefined
            }
            searches={queries[key] || []}
            save={(items) => store({ ...queries, [key]: items })}
            inspect={inspect}
            revoke={revoke}
            refresh={revision}
            retry={refresh}
          />
        )}
        {section === 'infrastructure' && (
          <>
            {!!registered.length && (
              <section className="svc-notice svc-stack">
                <h2>{t('Verify incoming records', 'Проверка приёма записей')}</h2>
                {first ? (
                  <p role="status">
                    <CheckCircle2 size={15} /> {t('Stored record', 'Запись сохранена')} ·{' '}
                    <code>{summary(first, t)}</code> · {stamp(first.ingested)}
                  </p>
                ) : registered.some((s) => s.mode === 'import' && s.accepted > 0) ? (
                  <p>
                    {t(
                      'The imported records are outside this preview. Choose Open file interval on the receipt if available, or select the dates in Log Explorer.',
                      'Записей из файла нет в этом обзоре. Нажмите «Открыть период файла» в квитанции, если кнопка доступна, или укажите даты в журнале событий.',
                    )}
                  </p>
                ) : registered.some((s) => s.accepted > 0) ? (
                  <p>
                    {t(
                      'Records were accepted but are outside this preview. Open the source logs and check the period.',
                      'Записи приняты, но не попали в эту выборку. Откройте журнал источника и проверьте период.',
                    )}
                  </p>
                ) : (
                  <p role="status">
                    {t(
                      'Source registered. Waiting for the first accepted record.',
                      'Источник зарегистрирован. Ожидаем первую принятую запись.',
                    )}
                  </p>
                )}
                <div className="svc-actions">
                  {first && (
                    <button onClick={() => logs({}, first.id)}>
                      {t('Inspect record', 'Открыть запись')}
                      <ArrowRight size={15} />
                    </button>
                  )}
                  <button onClick={() => show('notifications')}>
                    {t('Set up notifications', 'Настроить уведомления')}
                  </button>
                  <button
                    onClick={() => {
                      created([])
                      show('overview')
                    }}
                  >
                    {t('Service overview', 'К обзору сервиса')}
                  </button>
                </div>
              </section>
            )}
            {!!service.sources?.length && <Verification {...moves} />}
            {catalog.capabilities.manage && !catalog.capabilities.lab && <SiteGuide />}
            {service.sources?.some((s) => s.format === 'availability') &&
              missingHTTP(service.sources, detail.traffic.requests) && <HTTPGuide addHTTP={addHTTP} />}
            <Sample {...sourceControls} />
            <Exercise {...sourceControls} cases={detail.cases} inspect={inspect} />
            <section className="svc-panel svc-stack">
              <h2>
                {t('Infrastructure', 'Инфраструктура')} · {service.name}
              </h2>
              <p>
                {t('Allowed routes', 'Разрешённые маршруты')} ·{' '}
                {service.routes.map((r) => (
                  <code key={r}>{r} </code>
                ))}
              </p>
              {catalog.capabilities.manage &&
                !catalog.capabilities.lab &&
                detail.capabilities.manage &&
                !detail.capabilities.lab && (
                  <RoutePanel
                    access={detail.capabilities}
                    service={service}
                    refresh={refresh}
                    revoke={revoke}
                  />
                )}
              <StoragePanel
                scope={{
                  workspace: state.workspace,
                  service: service.id,
                  profile: state.profile,
                  role: state.role,
                }}
                refresh={revision}
                revoke={revoke}
                retry={refresh}
              />
              {!catalog.capabilities.manage && (
                <p>
                  {t(
                    'Only an administrator can change sources.',
                    'Менять источники может только администратор.',
                  )}
                </p>
              )}
              <SourceList {...sourceControls} />
            </section>
          </>
        )}
        {section === 'incidents' && (
          <>
            <Incidents
              {...reads}
              workspace={state.workspace}
              inspect={inspect}
              query={view.caseQuery}
              move={(caseQuery) => update({ caseQuery })}
            />
            <DetectionRules key={detail.service.id} {...reads} />
          </>
        )}
        {section === 'protection' && (
          <ProtectionPanel
            {...reads}
            allowObservation={labReady(catalog, detail.service)}
            key={view.protectionCase || 'latest'}
            inspect={inspect}
            selected={view.protectionCase || ''}
            choose={(id) => update({ protectionCase: id })}
          />
        )}
        {(section === 'reports' || returningToReport) && (
          <div hidden={section !== 'reports'}>
            <Reports
              {...reads}
              workspace={state.workspace}
              minutes={minutes}
              selected={view.reportCase || ''}
              deliveryHistory={() => {
                show('notifications')
                update({ deliveryQuery: undefined })
              }}
              openEdge={(filters, entry) => {
                rememberOrigin({ view: { ...view, selected }, offset: position(), event: entry })
                logs(filters)
              }}
              handoff={handoff}
              handoffJump={handoffJump}
              choose={(id) => {
                if (id === handoffScope) handoff.regenerate()
                update({ reportCase: id })
              }}
              inspect={inspect}
              evidence={evidence}
            />
          </div>
        )}
        {section === 'notifications' && (
          <Notifications
            lab={detail.capabilities.lab}
            workspace={state.workspace}
            query={view.deliveryQuery}
            landing={view.deliveryFocus}
            move={(deliveryQuery) => update({ deliveryQuery, deliveryFocus: undefined })}
            service={selected}
            manage={detail.capabilities.notify}
            acknowledge={state.role !== 'viewer'}
            refresh={revision}
            retry={refresh}
            revoke={revoke}
            inspect={inspect}
          />
        )}
        {section === 'overview' && (
          <section className="svc-panel">
            <div className="svc-spread">
              <h2>{t('Services in scope', 'Сервисы в выбранной области')}</h2>
              <button type="button" onClick={startHandoff}>
                {t('Workspace handoff', 'Передача смены')} <ArrowRight size={15} />
              </button>
            </div>
            <ul className="svc-list">
              {available.map((s) => {
                const status = observation(s.sources || [], t)
                return (
                  <li key={s.id}>
                    <button
                      type="button"
                      aria-current={selected === s.id}
                      onClick={() => select(s.id, environment)}
                    >
                      <span>
                        <strong>{s.name}</strong>
                        <small>
                          {s.environment} · {s.domain || s.id}
                        </small>
                      </span>
                      <span data-tone={status.tone}>{status.label}</span>
                      <span>
                        {t('Open incidents', 'Открытые дела')} · {s.open_cases}
                      </span>
                    </button>
                  </li>
                )
              })}
            </ul>
          </section>
        )}
      </div>
      {view.incident && (
        <IncidentDialog
          key={JSON.stringify([service.id, service.environment, view.incident])}
          {...props}
          id={view.incident}
          linkedEvent={section === 'logs' ? view.query.focused : undefined}
          minutes={minutes}
          service={service}
          close={close}
          focusLog={evidence}
          returnPoint={view.returnPoint}
          protect={(id) => {
            landing.current = { entry: 'title' }
            update({ section: 'protection', protectionCase: id, incident: undefined })
          }}
          report={(id) => {
            landing.current = { entry: 'title' }
            update({ section: 'reports', reportCase: id, incident: undefined })
          }}
          go={(page) => {
            remember(view.incident)
            go(page)
          }}
          recall={remember}
          refresh={revision}
          retry={refresh}
        />
      )}
    </>,
  )
}
