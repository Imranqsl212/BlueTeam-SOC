import { createRoot } from 'react-dom/client'
import { Language } from './language'
import { useEffect, useRef, useState } from 'react'
import {
  GraduationCap,
  ClipboardList,
  ShieldHalf,
  BrainCircuit,
  LayoutDashboard,
  Layers3,
  Menu,
  X,
  PanelsTopLeft,
  Sun,
  Moon,
  FlaskConical,
  Upload,
  Activity,
  Gauge,
  Server,
  Search as Lens,
} from 'lucide-react'
import './theme.css'
import { Welcome } from './welcome'
import { Overview } from './overview'
import { Services, type ServiceReturn } from './services'
import { serviceWorkspace } from './serviceLink'
import { Palette } from './command/palette'
import { CommandCenter } from './command'
import { ConnectedFleet } from './fleet/connected'
import { TeamAdmin } from './team'
import {
  api,
  request,
  AccessError,
  unlock,
  useWorkspace,
  type State,
  type Case,
  type Test,
  type View,
} from './api'
import { Investigation } from './investigate'
import { permissions } from './investigate/permissions'
import { SupersededCases } from './superseded'
import { Rules } from './rules'
import { Replay, Graph } from './replay'
import { Search } from './search'
import { Handoff, Revisions } from './revisions'
import { Health } from './health'
import { Coverage } from './coverage'
import { Modes } from './modes'
import { Assist } from './assist'
import { Academy } from './academy'
import { Tests, Import, Export } from './transfer'
import { parseEvidenceLink } from './operations/evidence'
import { OperationsWorkspace } from './operations/workspace'
import { FleetWorkbench, TRANSPARENT_PROFILE_ID, type FleetDraft, type FleetLocale } from './fleet'

// A disclosure keeps all destinations in one navigation landmark at every
// width. It is not modal. Leaving it by tab, pointer or command closes it.
function useNavigation(page: string, workspace?: string) {
  const [expanded, expand] = useState(false)
  const trigger = useRef<HTMLButtonElement>(null)
  const navigation = useRef<HTMLElement>(null)
  useEffect(() => expand(false), [page, workspace])
  useEffect(() => {
    if (!expanded) return
    const menu = navigation.current
    const toggle = trigger.current
    if (!menu || !toggle) return
    const outside = (event: Event) => {
      const target = event.target
      if (target instanceof Node && !menu.contains(target) && !toggle.contains(target)) expand(false)
    }
    const resize = () => {
      if (!toggle.getClientRects().length) expand(false)
    }
    const first =
      menu.querySelector<HTMLButtonElement>('button[aria-current="true"]:enabled') ||
      menu.querySelector<HTMLButtonElement>('button:enabled')
    first?.focus({ preventScroll: true })
    first?.scrollIntoView({ block: 'nearest' })
    window.addEventListener('resize', resize)
    document.addEventListener('pointerdown', outside)
    document.addEventListener('focusin', outside)
    return () => {
      window.removeEventListener('resize', resize)
      document.removeEventListener('pointerdown', outside)
      document.removeEventListener('focusin', outside)
    }
  }, [expanded])
  return { expanded, expand, trigger, navigation }
}

function App() {
  const [guided, welcome] = useState(location.hash === '#start')
  const [locked, lock] = useState(false)
  const [state, set] = useState<State>(),
    [error, fail] = useState('')
  const [page, go] = useState('Cases'),
    [light, theme] = useState(localStorage.getItem('theme') === 'light')
  const [fleetLocale, setFleetLocale] = useState<FleetLocale>(
    localStorage.getItem('blue.language') === 'ru' ? 'ru' : 'en',
  )
  const [fleetDraft, setFleetDraft] = useState<FleetDraft>({
    workspaceID: '',
    label: 'local-server',
    os: 'macos',
    arch: 'arm64',
    profileID: TRANSPARENT_PROFILE_ID,
    receiverMode: 'same_machine',
  })
  const [modal, show] = useState<'import' | Test>(),
    [file, attach] = useState<File>()
  const [id, choose] = useState(''),
    [selected, select] = useState('')
  const [full, remember] = useState<View>(),
    [view, display] = useState<View>(),
    [until, cut] = useState('')
  const ru = fleetLocale === 'ru'
  const menu = useNavigation(page, state?.workspace)
  useEffect(() => {
    localStorage.setItem('blue.language', fleetLocale)
    document.documentElement.lang = fleetLocale
  }, [fleetLocale])
  const serial = useRef(0)
  const serviceReturn = useRef<ServiceReturn | null>(null)
  const current = state?.cases.find((c) => c.id === id)
  function open(c: Case, focus?: string, destination: 'Cases' | 'Rules' | 'Review' = 'Cases') {
    const k = ++serial.current
    choose(c.id)
    go(destination)
    cut('')
    remember(undefined)
    display(undefined)
    api
      .replay(c.id, '', state?.team_live ? c.version : undefined)
      .then((v) => {
        if (k !== serial.current) return
        remember(v)
        display(v)
        select(
          focus && v.events.some((e) => e.id === focus)
            ? focus
            : v.alerts.at(-1)?.event_id || v.events[0]?.id || '',
        )
      })
      .catch((e) => {
        if (k === serial.current) {
          if (e instanceof AccessError) revokeAccess()
          else fail(String(e))
        }
      })
  }
  function revokeAccess() {
    serviceReturn.current = null
    ++serial.current
    unlock('')
    set(undefined)
    remember(undefined)
    display(undefined)
    choose('')
    select('')
    go('Cases')
    show(undefined)
    attach(undefined)
    fail(
      ru
        ? 'Доступ к рабочему пространству отозван. Войдите с действующей учётной записью.'
        : 'Workspace access was revoked. Unlock again with a currently authorized account.',
    )
    lock(true)
  }
  async function load(w?: string) {
    serviceReturn.current = null
    const k = ++serial.current
    if (w) useWorkspace(w)
    show(undefined)
    set(undefined)
    remember(undefined)
    display(undefined)
    select('')
    attach(undefined)
    cut('')
    fail('')
    choose('')
    go('Cases')
    try {
      const s = await api.state()
      if (k !== serial.current) return
      lock(false)
      set(s)
      if (
        location.hash === '#services' ||
        location.hash.startsWith('#services?') ||
        (s.source === 'service-journal' && !location.hash.startsWith('#operations?'))
      )
        go('Services')
      else if (location.hash.startsWith('#operations?') || (s.team_live && !s.fleet_workspace))
        go('Operations')
      else if (s.fleet_workspace === s.workspace) go('Fleet')
      else if (s.cases.length) open(s.cases[0])
      else go('Data')
    } catch (e) {
      if (k === serial.current) {
        lock(e instanceof AccessError)
        fail(String(e))
      }
    }
  }
  useEffect(() => {
    if (!state || state.workspace !== state.fleet_workspace || page !== 'Fleet') return
    let active = true
    const timer = setInterval(() => {
      void api
        .state()
        .then((fresh) => {
          if (active) set((prev) => (prev?.workspace === fresh.workspace ? fresh : prev))
        })
        .catch((err) => {
          if (active && err instanceof AccessError) revokeAccess()
        })
    }, 4000)
    return () => {
      active = false
      clearInterval(timer)
    }
  }, [page, state?.workspace, state?.fleet_workspace])
  // Case and rule pages can remain open without a live subscription.
  useEffect(() => {
    if (state?.profile !== 'team' || page === 'Operations') return
    const controller = new AbortController()
    const { signal } = controller
    let timer: ReturnType<typeof setTimeout>
    async function check() {
      try {
        const session = await request<{ workspace: string; actor: string; role?: State['role'] }>(
          '/session',
          undefined,
          'GET',
          {},
          signal,
        )
        if (
          !signal.aborted &&
          (session.workspace !== state?.workspace ||
            session.actor !== state?.actor ||
            (session.role !== undefined && session.role !== state?.role))
        )
          return revokeAccess()
      } catch (error) {
        if (!signal.aborted && error instanceof AccessError) return revokeAccess()
      }
      if (!signal.aborted) timer = setTimeout(check, 5000)
    }
    timer = setTimeout(check, 5000)
    return () => {
      controller.abort()
      clearTimeout(timer)
    }
  }, [state?.profile, state?.actor, state?.workspace, state?.role, page, ru])
  useEffect(() => {
    void load(parseEvidenceLink(location.hash)?.workspace ?? serviceWorkspace(location.hash))
  }, [])
  useEffect(() => {
    const follow = () => {
      if (state && (location.hash === '#services' || location.hash.startsWith('#services?'))) {
        const target = serviceWorkspace(location.hash)
        if (target && state.workspaces.includes(target)) void load(target)
        else go('Services')
        return
      }
      const link = parseEvidenceLink(location.hash)
      if (!state || !location.hash.startsWith('#operations?')) return
      if (link && link.workspace !== state.workspace && state.workspaces.includes(link.workspace))
        void load(link.workspace)
      else go('Operations')
    }
    window.addEventListener('hashchange', follow)
    return () => window.removeEventListener('hashchange', follow)
  }, [state])
  useEffect(() => {
    document.documentElement.dataset.theme = light ? 'light' : 'dark'
    localStorage.setItem('theme', light ? 'light' : 'dark')
  }, [light])
  useEffect(() => {
    if (state?.workspace) {
      setFleetDraft((draft) => ({ ...draft, workspaceID: state.workspace }))
    }
  }, [state?.workspace])
  async function seek(t: string) {
    const k = ++serial.current
    try {
      const v = t ? await api.replay(id, t, state?.team_live ? current?.version : undefined) : full!
      if (k !== serial.current) return
      cut(t)
      display(v)
      if (!v.events.some((e) => e.id === selected)) select(v.events.at(-1)?.id || '')
    } catch (e) {
      if (k === serial.current) fail(String(e))
    }
  }
  const rp = full && view ? { events: full.events, view, until, seek, selected, select } : undefined
  if (locked)
    return (
      <section className="sheet">
        <div className="spread">
          <h1>{ru ? 'Вход в Blue SOC' : 'Unlock Blue SOC'}</h1>
          <button type="button" onClick={() => setFleetLocale(ru ? 'en' : 'ru')}>
            {ru ? 'English' : 'Русский'}
          </button>
        </div>
        <form
          className="unlock"
          autoComplete="off"
          onSubmit={(e) => {
            e.preventDefault()
            const f = new FormData(e.currentTarget)
            unlock(String(f.get('token')))
            void load(String(f.get('scope')))
          }}
        >
          <p role={error ? 'alert' : 'status'}>
            {error ||
              (ru ? 'Введите рабочее пространство и токен.' : 'Enter your local workspace and token.')}
          </p>
          <label>
            {ru ? 'Рабочее пространство' : 'Workspace ID'}
            <input
              name="scope"
              required
              defaultValue={
                parseEvidenceLink(location.hash)?.workspace ||
                serviceWorkspace(location.hash) ||
                'demo-third-export'
              }
            />
          </label>
          <label>
            {ru ? 'Токен доступа' : 'Access token'}
            <input
              name="token"
              autoComplete="off"
              type="password"
              required
              minLength={64}
              maxLength={64}
            />
          </label>
          <button className="primary">{ru ? 'Войти' : 'Unlock'}</button>
          <p>
            {ru
              ? 'Токен хранится в памяти этой вкладки. Перезагрузите страницу, чтобы удалить его.'
              : 'The token stays in this tab’s memory. Reload the page to clear it.'}
          </p>
        </form>
      </section>
    )
  if (error)
    return (
      <section className="sheet">
        <p role="alert">{error}</p>
        <button onClick={() => load('demo-third-export')}>{ru ? 'Открыть пример' : 'Open demo'}</button>
      </section>
    )
  if (!state) return <p role="status">{ru ? 'Открываем пространство…' : 'Opening workspace…'}</p>
  // A save in the Services dialog can finish after a workspace switch.
  // Keep its filters and focus intact. Defer evidence loading until the
  // investigator actually opens a case, rule or review in the main desk.
  const serviceVisit = serial.current
  function serviceCaseSaved(fresh: State, edited: Case) {
    if (serial.current !== serviceVisit || !state) return
    if (
      fresh.workspace !== state.workspace ||
      fresh.actor !== state.actor ||
      fresh.role !== state.role ||
      fresh.profile !== state.profile ||
      fresh.source !== state.source ||
      fresh.team_live !== state.team_live
    )
      return revokeAccess()
    const currentCase = fresh.cases.find((c) => c.id === edited.id)
    if (
      edited.workspace !== state.workspace ||
      currentCase?.workspace !== state.workspace ||
      currentCase.version < edited.version ||
      currentCase.superseded
    )
      return
    ++serial.current
    set(fresh)
    choose(currentCase.id)
    cut('')
    remember(undefined)
    display(undefined)
    select('')
  }
  const sum = state.summary
  const { role, admin, canEdit, canReview } = permissions(state.role)
  const canImport =
    state.profile !== 'team' && admin && (state.can_create || state.workspace.startsWith('local-'))
  const review = canReview && !!current && !until
  const academy = canEdit && state.workspace === 'demo-third-export'
  const nav: Record<string, string> = {
    Overview: 'Обзор',
    Services: 'Сервисы',
    Operations: 'Мониторинг',
    Fleet: 'Серверы',
    Cases: 'Дела',
    Search: 'Поиск',
    AI: 'ИИ',
    Tests: 'Тесты',
    Review: 'Проверка',
    Academy: 'Академия',
    Data: 'Данные',
  }
  const navigate = (name: string) => {
    if (name === 'Welcome') {
      welcome(true)
      return
    }
    if (name === 'Language') {
      setFleetLocale(ru ? 'en' : 'ru')
      return
    }
    if (name === 'Theme') {
      theme((v) => !v)
      return
    }
    if (name === 'Rules' && canEdit && state.cases.length) {
      open(current || state.cases[0], undefined, 'Rules')
      return
    }
    if (name === 'Review' && review && current && !view) {
      open(current, undefined, 'Review')
      return
    }
    if (name === 'Cases' && (!current || !view) && state.cases.length) {
      open(current || state.cases[0])
      return
    }
    go(name)
  }
  const shortcuts: [string, string][] = [
    ['Overview', ru ? 'Обзор · активы и оповещения' : 'Overview · assets and alerts'],
    ['Services', ru ? 'Сервисы · добавить инфраструктуру' : 'Services · Add Infrastructure'],
    ['Operations', ru ? 'Мониторинг событий' : 'Live monitor'],
    ['Fleet', ru ? 'Серверы и сертификаты' : 'Fleet · devices and certificates'],
    ['Cases', ru ? 'Инциденты и расследования' : 'Incidents and investigations'],
    ['Search', ru ? 'Поиск угроз' : 'Threat hunting'],
    ['Tests', ru ? 'Тесты обнаружения' : 'Detection tests'],
    ['Data', ru ? 'Интеграции и администрирование' : 'Integrations and administration'],
    ['Language', ru ? 'Switch to English' : 'Переключить на русский'],
    ['Theme', ru ? 'Сменить тему' : 'Toggle light or dark theme'],
  ]
  if (canEdit && state.cases.length)
    shortcuts.push(['Rules', ru ? 'Редактор правил' : 'Detection Studio'])
  if (canReview) shortcuts.push(['AI', ru ? 'Центр ИИ и отчёты' : 'AI Command Center and reports'])
  if (canReview)
    shortcuts.push(['Connections', ru ? 'Настройки · подключения ИИ' : 'Settings · AI Connections'])
  if (review) shortcuts.push(['Review', ru ? 'Проверка и согласование' : 'Review and approval'])
  if (academy) shortcuts.push(['Academy', ru ? 'Академия' : 'Academy'])
  if (role === 'local') shortcuts.push(['Welcome', ru ? 'Начало работы' : 'Getting started'])

  if (guided && role === 'local') {
    const enter = (workspace?: string) => {
      welcome(false)
      if (location.hash === '#start')
        window.history.replaceState(null, '', location.pathname + location.search)
      void load(workspace)
    }
    return (
      <Language.Provider value={fleetLocale}>
        <main id="main">
          <Welcome
            state={state}
            ru={ru}
            language={() => navigate('Language')}
            enter={enter}
            upload={() => {
              attach(undefined)
              show('import')
            }}
          />
          {modal === 'import' && (
            <Import state={state} file={file} done={enter} close={() => show(undefined)} />
          )}
        </main>
      </Language.Provider>
    )
  }

  return (
    <Language.Provider value={fleetLocale}>
      <div
        className="shell"
        onDragOver={(e) => e.preventDefault()}
        onDrop={(e) => {
          e.preventDefault()
          if (!canImport) return
          attach(e.dataTransfer.files[0])
          show('import')
        }}
      >
        <a href="#main" className="skip">
          {ru ? 'Перейти к рабочей области' : 'Skip to workspace'}
        </a>
        <header
          className={role === 'local' ? 'top' : 'top guarded'}
          onKeyDown={(event) => {
            if (event.key === 'Escape' && !event.defaultPrevented && menu.expanded) {
              event.preventDefault()
              menu.expand(false)
              menu.trigger.current?.focus()
            }
          }}
        >
          <div className="word">
            <ShieldHalf size={26} strokeWidth={2.25} />
            {state.profile === 'team' ? 'Blue SOC Team' : 'Blue SOC'}
          </div>
          <button
            type="button"
            ref={menu.trigger}
            className="ghost site-menu"
            aria-controls="main-navigation"
            aria-expanded={menu.expanded}
            aria-label={ru ? 'Основное меню' : 'Main menu'}
            onClick={() => menu.expand(!menu.expanded)}
          >
            {menu.expanded ? <X size={20} /> : <Menu size={20} />}
          </button>
          <nav
            id="main-navigation"
            ref={menu.navigation}
            aria-label={ru ? 'Разделы' : 'Main navigation'}
            data-expanded={menu.expanded}
          >
            {[
              ['Overview', LayoutDashboard],
              ['Services', Layers3],
              ['Operations', Gauge],
              ['Fleet', Server],
              ['Cases', PanelsTopLeft],
              ['Search', Lens],
              ['AI', BrainCircuit],
              ['Tests', FlaskConical],
              ['Review', ClipboardList],
              ['Academy', GraduationCap],
              ['Data', Activity],
            ].map(([name, Icon]) => (
              <button
                key={String(name)}
                disabled={
                  (name === 'AI' && !canReview) ||
                  (name === 'Review' && !review) ||
                  (name === 'Academy' && !academy)
                }
                title={
                  name === 'Review' && !review
                    ? canReview
                      ? ru
                        ? 'Выберите инцидент для проверки'
                        : 'Review needs a complete incident'
                      : ru
                        ? 'Проверка недоступна наблюдателю'
                        : 'Viewers cannot open reviews'
                    : name === 'Academy' && !academy
                      ? canEdit
                        ? ru
                          ? 'Доступно в демонстрационном пространстве'
                          : 'Available in the demo workspace'
                        : ru
                          ? 'Нужны права аналитика или администратора'
                          : 'Academy requires analyst or admin access'
                      : undefined
                }
                aria-current={page === name || (page === 'Rules' && name === 'Cases')}
                onClick={() => {
                  if (menu.expanded) {
                    menu.expand(false)
                    const main = document.getElementById('main')
                    main?.focus({ preventScroll: true })
                    if (main) main.scrollTop = 0
                  }
                  navigate(String(name))
                }}
              >
                <Icon size={16} />
                {ru ? nav[String(name)] : String(name)}
              </button>
            ))}
          </nav>
          <select
            aria-label={ru ? 'Рабочее пространство' : 'Workspace'}
            title={state.workspace}
            value={state.workspace}
            onChange={(e) => load(e.target.value)}
          >
            {state.workspaces.map((w) => (
              <option key={w} value={w}>
                {w}
              </option>
            ))}
          </select>
          <Palette items={shortcuts} run={navigate} ru={ru} />
          <button
            className="ghost language-switch"
            lang={ru ? 'en' : 'ru'}
            title={ru ? 'Switch to English' : 'Переключить на русский'}
            aria-label={ru ? 'Switch to English' : 'Переключить на русский'}
            onClick={() => navigate('Language')}
          >
            {ru ? 'EN' : 'RU'}
          </button>
          <button
            className="ghost"
            aria-label={ru ? 'Сменить тему' : 'Toggle theme'}
            aria-pressed={light}
            onClick={() => theme(!light)}
          >
            {light ? <Moon size={17} /> : <Sun size={17} />}
          </button>
          {role !== 'local' && (
            <div className="session">
              <span id="current-role" title={state.actor}>
                {role}
              </span>
              <button
                aria-describedby="current-role"
                title={ru ? 'Заблокировать доступ к рабочему пространству' : 'Lock this workspace'}
                onClick={() => location.reload()}
              >
                {ru ? 'Выйти' : 'Lock'}
              </button>
            </div>
          )}
          {canImport && (
            <button
              className="site-import"
              aria-label={ru ? 'Импорт' : 'Import'}
              title={ru ? 'Импорт' : 'Import'}
              onClick={() => {
                attach(undefined)
                show('import')
              }}
            >
              <Upload size={15} />
              <span>{ru ? 'Импорт' : 'Import'}</span>
            </button>
          )}
        </header>
        <main id="main" tabIndex={-1}>
          {page === 'Services' ? (
            <Services
              key={state.workspace}
              returnTo={serviceReturn}
              state={state}
              enterWorkspace={(w) => void load(w)}
              go={navigate}
              open={open}
              onCaseSaved={serviceCaseSaved}
              onAccessRevoked={revokeAccess}
              onRefresh={(fresh) => set((prev) => (prev?.workspace === fresh.workspace ? fresh : prev))}
            />
          ) : page === 'Overview' ? (
            <Overview
              onAccessRevoked={revokeAccess}
              onRefresh={(fresh) => set((prev) => (prev?.workspace === fresh.workspace ? fresh : prev))}
              state={state}
              ru={ru}
              open={open}
              go={navigate}
            />
          ) : page === 'Operations' ? (
            <OperationsWorkspace
              ru={ru}
              state={state}
              onOpenCase={open}
              onOpenSearch={() => go('Search')}
              onRefresh={(fresh) => set((prev) => (prev?.workspace === fresh.workspace ? fresh : prev))}
              onAccessRevoked={revokeAccess}
            />
          ) : (page === 'AI' || page === 'Connections') && canReview ? (
            <CommandCenter
              key={state.workspace + page}
              settings={page === 'Connections'}
              state={state}
              current={current}
              open={open}
              revoke={revokeAccess}
              admin={admin}
              ru={fleetLocale === 'ru'}
            />
          ) : page === 'Fleet' ? (
            <div className="fleet-page">
              <div className="fleet-locale-control">
                <label>
                  Fleet language / Язык Fleet
                  <select
                    value={fleetLocale}
                    onChange={(event) => setFleetLocale(event.currentTarget.value as FleetLocale)}
                  >
                    <option value="en">English</option>
                    <option value="ru">Русский</option>
                  </select>
                </label>
              </div>
              {state.fleet_workspace ? (
                <ConnectedFleet
                  key={state.workspace}
                  ru={fleetLocale === 'ru'}
                  state={state}
                  admin={admin}
                  live={() => go('Operations')}
                  select={(w) => load(w)}
                  revoke={revokeAccess}
                />
              ) : state.team_live ? (
                <section className="sheet">
                  <h1>{ru ? 'Устройства команды' : 'Team devices'}</h1>
                  <p>
                    {ru
                      ? 'Управление устройствами доступно на основном узле приёма.'
                      : 'Manage devices on the primary receiver.'}
                  </p>
                  <button className="primary" onClick={() => go('Operations')}>
                    {ru ? 'Мониторинг событий' : 'Live monitor'}
                  </button>
                </section>
              ) : (
                <FleetWorkbench
                  locale={fleetLocale}
                  draft={fleetDraft}
                  onDraftChange={setFleetDraft}
                  workspaces={state.workspaces.map((workspace) => ({ id: workspace, label: workspace }))}
                  receiver={{
                    state: 'unavailable',
                    tls: 'unavailable',
                    detail:
                      state.profile === 'team'
                        ? ru
                          ? 'В этом режиме Team работает со снимком. Для регистрации устройств запустите make team-fleet в отдельном пространстве.'
                          : 'This Team profile uses a snapshot. Run make team-fleet for a separate live workspace with enrollment.'
                        : ru
                          ? 'Панель не принимает события. Loopback доступен только на этой машине. При повторном подключении сохраните исходные -home, каталог приёмника, -fleet-workspace, -fleet-host, адрес и порт -fleet-listen и режим -fleet-indexed. ' +
                            (role === 'local'
                              ? 'Для первой настройки выберите Ctrl+K → Начало работы → Подключить сервер.'
                              : 'Попросите администратора проверить приёмник.')
                          : 'The dashboard does not receive events. Loopback reaches only this server. When reconnecting, keep the original -home, receiver directory, -fleet-workspace, -fleet-host, -fleet-listen IP and port, and -fleet-indexed setting. ' +
                            (role === 'local'
                              ? 'For first setup, use Ctrl+K → Getting started → Connect a server.'
                              : 'Ask your administrator to check the receiver.'),
                  }}
                  localStorage={{
                    spoolCapBytes: 8_388_608,
                    retention: ru
                      ? 'По умолчанию 8 МиБ. При регистрации можно выбрать 1–64 МиБ. Заполненная очередь приостанавливает сбор до подтверждения доставки.'
                      : 'Default 8 MiB. Choose 1–64 MiB at enrollment. A full queue pauses collection until delivery is acknowledged.',
                  }}
                  artifact={{
                    state: 'not_prepared',
                    signature: 'unsigned',
                    signatureDetail: ru
                      ? 'Пакеты этой версии не подписаны. Перед установкой сравните SHA-256 с доверенной суммой.'
                      : 'Packages in this preview are unsigned. Compare SHA-256 with a trusted digest before installing.',
                  }}
                  enrollment={{
                    grant: 'unavailable',
                    state: 'not_enrolled',
                    detail: ru
                      ? 'Включите приёмник и откройте пространство серверов для выдачи одноразового приглашения.'
                      : 'Enable the receiver and open the dedicated Fleet workspace to issue a single-use grant.',
                  }}
                  verification={{
                    state: 'unavailable',
                    detail: ru
                      ? 'Для проверки связи нужны активный приёмник и зарегистрированный агент.'
                      : 'Connection verification requires an enabled receiver and an enrolled agent.',
                  }}
                />
              )}
            </div>
          ) : page === 'Academy' && academy ? (
            <Academy />
          ) : page === 'Search' ? (
            <Search state={state} />
          ) : page === 'Data' ? (
            <section className="sheet">
              <h1>
                {state.profile === 'team'
                  ? ru
                    ? 'Данные команды'
                    : 'Team data'
                  : ru
                    ? 'Локальные данные'
                    : 'Local data'}
              </h1>
              {canReview && (
                <button onClick={() => navigate('Connections')}>
                  {ru ? 'Настройки · подключения ИИ' : 'Settings · AI Connections'}
                </button>
              )}
              <h3>
                {state.source} ·{' '}
                {ru ? 'Событий в хранилище — ' + state.count : state.count + ' stored events'}
              </h3>
              <p>
                {ru ? (
                  'Последний импорт · принято ' +
                  sum.accepted +
                  ' · повторов ' +
                  sum.duplicates +
                  ' · конфликтов ' +
                  sum.conflicts +
                  ' · ошибок ' +
                  sum.invalid
                ) : (
                  <>
                    Last import · {sum.accepted} accepted · {sum.duplicates} duplicates · {sum.conflicts}{' '}
                    conflicts · {sum.invalid} invalid
                  </>
                )}
              </p>
              {sum.issues.map((i) => (
                <p role="alert" key={i.line}>
                  {ru ? 'Строка' : 'Line'} {i.line} · {i.message}
                </p>
              ))}
              <SupersededCases state={state} revoke={revokeAccess} />
              <TeamAdmin key={state.workspace} state={state} />
              <Health state={state} />
              <Coverage key={'coverage-' + state.workspace} />
              {admin && <Modes key={state.workspace} state={state} inspect={open} />}
              {admin && current && !until && <Handoff current={current} />}
              {admin && <Revisions state={state} done={load} />}
            </section>
          ) : page === 'Tests' ? (
            <Tests key={state.workspace} state={state} review={show} revoke={revokeAccess} done={load} />
          ) : !current ? (
            <section className="sheet">
              <h1>{ru ? 'Подходящих инцидентов нет' : 'No matching incidents'}</h1>
              {state.superseded_cases?.length ? (
                <SupersededCases state={state} revoke={revokeAccess} />
              ) : (
                <p>
                  {ru
                    ? 'Результаты импорта доступны в разделе «Данные».'
                    : 'Check Data for import details.'}
                </p>
              )}
            </section>
          ) : !view || !rp ? (
            <p role="status">{ru ? 'Загружаем доказательства…' : 'Loading evidence…'}</p>
          ) : page === 'Review' && review ? (
            <Assist current={current} view={view} role={role} model={state.local_model} />
          ) : page === 'Rules' && canEdit && !until ? (
            <Rules
              revoke={revokeAccess}
              done={load}
              {...{ state, current, view, selected, select }}
              back={() => go('Cases')}
              saved={(t) => {
                set({ ...state, tests: [t, ...state.tests.filter((x) => x.id !== t.id)] })
                if (admin) show(t)
                else go('Tests')
              }}
            />
          ) : (
            <Investigation
              {...{ state, current, view, selected, select }}
              choose={(id) => open(state.cases.find((c) => c.id === id)!)}
              compare={() => go('Rules')}
              replay={<Replay {...rp} />}
              graph={<Graph {...rp} />}
              rewound={!!until}
              refresh={async () => {
                const k = serial.current
                const latest = await api.state()
                const next = latest.cases.find((c) => c.id === id)
                if (
                  k !== serial.current ||
                  latest.workspace !== state.workspace ||
                  !next ||
                  next.version < current.version
                )
                  throw new Error('The active case has changed. Return to Cases and try again.')
                if (latest.team_live) {
                  const evidence = await api.replay(id, '', next.version)
                  if (k !== serial.current) throw new Error('The active case has changed.')
                  remember(evidence)
                  display(evidence)
                  cut('')
                  if (!evidence.events.some((e) => e.id === selected))
                    select(evidence.events[0]?.id || '')
                }
                set(latest)
                return next
              }}
              update={async (p) => {
                const next = await api.patch(id, current.version, p)
                set((s) =>
                  s && s.workspace === next.workspace
                    ? { ...s, cases: s.cases.map((c) => (c.id === next.id ? next : c)) }
                    : s,
                )
              }}
            />
          )}
        </main>
        {admin &&
          (modal === 'import' ? (
            <Import state={state} file={file} done={load} close={() => show(undefined)} />
          ) : modal ? (
            <Export test={modal} close={() => show(undefined)} />
          ) : null)}
      </div>
    </Language.Provider>
  )
}
createRoot(document.getElementById('root')!).render(<App />)
