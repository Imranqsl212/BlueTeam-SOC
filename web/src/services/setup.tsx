import { useEffect, useState, type FormEvent } from 'react'
import {
  Activity,
  ArrowLeft,
  ArrowRight,
  Cloud,
  CloudDownload,
  Container,
  Globe2,
  Layers3,
  Plus,
  Server,
} from 'lucide-react'
import { useRussian } from '../language'
import { PairGuide, PrepareExport } from './prepare-export'
import { exportFormat } from './exports'
import { failure, post, useAction } from './client'
import {
  availableReaders,
  initialReader,
  formatName,
  formats,
  httpFormat,
  servicePath,
  serviceProblem,
  sourceProblem,
  trainingSource,
  translate,
  type Text,
} from './model'
import { FormatExample } from './format-example'
import { CheckScope } from './availability-panel'
import { ReaderGuide } from './connection-guide'
import { HTTPBinding } from './http-binding'
import { SiteGuide } from './daily-site'
import {
  connected,
  definition,
  sameService,
  slots,
  sourceLimit,
  sourceItems,
  validFileLabel,
  type ConnectionReceipt,
} from './source-connect'
import type {
  Catalog,
  Connector,
  Format,
  Props,
  Service,
  ServiceInput,
  Source,
  SourceInput,
} from './types'

type Setup = {
  catalog: Catalog
  refresh: () => void
  revoke: () => void
  go: Props['go']
}

export function Workspaces({
  catalog,
  refresh,
  revoke,
  enterWorkspace,
}: Setup & Pick<Props, 'enterWorkspace'>) {
  const t = translate(useRussian())
  const [creating, create] = useState(false)
  const [id, identify] = useState('')
  const action = useAction(revoke, refresh)
  return (
    <section className="svc-setup svc-stack">
      <h1>{t('Services', 'Сервисы')}</h1>
      <p>
        {t(
          'Open a service workspace to connect websites, APIs and servers. Its logs, cases and settings stay separate from the current workspace.',
          'Откройте пространство сервисов для подключения сайтов, API и серверов. Его журналы, дела и настройки будут отделены от текущего пространства.',
        )}
      </p>
      {!!catalog.workspaces?.length && (
        <div className="svc-actions">
          {catalog.workspaces.map((w) => (
            <button key={w} onClick={() => enterWorkspace(w)} disabled={action.busy}>
              {w}
              <ArrowRight size={16} />
            </button>
          ))}
        </div>
      )}
      {catalog.can_create ? (
        creating ? (
          <form
            className="svc-stack"
            onSubmit={(event) => {
              event.preventDefault()
              void action.run(
                (signal) => post<{ workspace: string }>('/services/workspaces', { id }, signal),
                (result) => enterWorkspace(result.workspace),
              )
            }}
          >
            <label>
              {t('Workspace ID', 'ID пространства')}
              <input
                required
                pattern="[a-z][a-z0-9_\-]{0,39}"
                maxLength={40}
                value={id}
                onChange={(e) => identify(e.target.value)}
                autoComplete="off"
                placeholder="shop"
              />
            </label>
            <p>
              {t(
                'Start with a lowercase letter. Use up to 40 lowercase letters, digits, hyphens or underscores.',
                'Начните со строчной латинской буквы. Используйте до 40 строчных латинских букв, цифр, дефисов и подчёркиваний.',
              )}
            </p>
            <div className="svc-actions">
              <button type="button" disabled={action.busy} onClick={() => create(false)}>
                {t('Cancel', 'Отмена')}
              </button>
              <button className="primary" disabled={!id || action.busy}>
                {t('Create workspace', 'Создать пространство')} {id && 'svc-' + id}
              </button>
            </div>
            {action.error && <p role="alert">{failure(t)}</p>}
          </form>
        ) : (
          <button className="primary" onClick={() => create(true)}>
            <Plus size={16} />
            {t('Add Infrastructure', 'Добавить инфраструктуру')}
          </button>
        )
      ) : (
        !catalog.workspaces?.length && (
          <p role="status">
            {t(
              'Ask an administrator for access to a service workspace.',
              'Запросите у администратора доступ к пространству сервисов.',
            )}
          </p>
        )
      )}
    </section>
  )
}

type WizardProps = Setup & {
  preferred: string
  startWith: 'all' | 'check' | 'http'
  workspace: string
  cancel: () => void
  registered: (service: string, ids: string[]) => void
}

const icons = {
  nginx: Globe2,
  app: Layers3,
  linux: Server,
  docker: Container,
  cloudtrail: Cloud,
  cloudflare: CloudDownload,
  availability: Activity,
}

const purpose = (format: Format, t: Text) =>
  ({
    nginx: t(
      'See request volume, status codes, routes and recorded gateway decisions.',
      'Увидите объём запросов, коды ответов, маршруты и зафиксированные решения шлюза.',
    ),
    app: t(
      'Trace requests, latency, deployments and explicit sign-in outcomes.',
      'Увидите связанные запросы, задержки, развёртывания и результаты входа.',
    ),
    docker: t(
      'Follow container starts, restarts, exits and log levels from approved exports.',
      'Увидите запуски, перезапуски, завершения и уровни сообщений из разрешённых выгрузок.',
    ),
    cloudflare: t(
      'Review imported WAF actions by module for one service.',
      'Сравните действия модулей веб-фильтра Cloudflare для одного сервиса.',
    ),
    cloudtrail: t(
      'Review management actions, regions and identity types in an approved audit export.',
      'Увидите действия управления, регионы и типы субъектов в разрешённой выгрузке аудита.',
    ),
    availability: t(
      'Verify that the local application responds with its expected service label.',
      'Проверьте, что локальное приложение отвечает с ожидаемой меткой сервиса.',
    ),
    linux: t(
      'Follow service state, sign-ins and process events from an authorized log.',
      'Увидите состояние служб, события входа и процессов из разрешённого журнала.',
    ),
  })[format]

const keyFor = (r: Connector) =>
  JSON.stringify([r.service, r.environment, r.source, r.format, r.resource, r.lab, r.via, r.file_label])
const inputFor = (reader: Connector): SourceInput => ({
  id: reader.source,
  resource: reader.resource,
  format: reader.format as Format,
  mode: 'live',
  trusted_request_id: false,
})

function slotGuidance(available: number, fits: boolean, t: Text) {
  if (available === 0)
    return t(
      'This service has used all 32 IDs. Revocation does not free a slot.',
      'Все 32 ID этого сервиса заняты. Отзыв не освобождает место.',
    )
  if (available === sourceLimit)
    return fits
      ? t('Choose up to 32 readers.', 'Выберите до 32 источников.')
      : t(
          'Reduce the selection to 32 source IDs before registering.',
          'Сократите выбор до 32 ID источников перед регистрацией.',
        )
  if (!fits)
    return t(
      'Reduce the selection before registering. Revoked IDs stay reserved.',
      'Сократите выбор до регистрации. Отозванные ID остаются занятыми.',
    )
  return t('Revoked IDs stay reserved.', 'Отозванные ID остаются занятыми.')
}

function serviceFor(reader: Connector | undefined, t: Text): ServiceInput {
  const id = reader?.service || ''
  const lab = reader?.lab
  return {
    id,
    environment: reader?.environment || 'production',
    name:
      lab && id === 'shop'
        ? t('Shop', 'Магазин')
        : lab && id === 'second'
          ? t('Second service', 'Второй сервис')
          : id,
    domain: lab ? id + '.test' : '',
    owner: '',
    routes: lab ? ['/', '/api/login', '/api/orders'] : ['/'],
  }
}

const newSource = (format: Format): SourceInput => ({
  id: format === 'availability' ? '' : format + '-file',
  resource: '',
  format,
  mode: format === 'availability' ? 'live' : 'import',
  trusted_request_id: false,
})

export function Wizard({
  catalog,
  preferred,
  startWith,
  workspace,
  refresh,
  revoke,
  cancel,
  registered,
  go,
}: WizardProps) {
  const t = translate(useRussian())
  const action = useAction(revoke, refresh)
  const preferCheck = startWith === 'check'
  const readers = availableReaders(catalog).filter((c) => startWith === 'all' || c.service === preferred)
  const defaultReader = initialReader(readers, preferred, startWith)
  const [access, chooseAccess] = useState<'live' | 'import' | 'domain'>(
    defaultReader || preferCheck ? 'live' : 'import',
  )
  const [format, pick] = useState<Format>(
    preferCheck ? 'availability' : (defaultReader?.format as Format) || 'nginx',
  )
  const local = format === 'availability'
  const edge = format === 'cloudflare'
  const hasCheck = readers.some((c) => c.format === 'availability')
  const [binding, bind] = useState('')
  const [existing, attach] = useState(preferred)
  const candidates = readers.filter((c) => c.format === format)
  const selected =
    candidates.find((r) => keyFor(r) === binding) ||
    candidates.find((r) => r.service === preferred) ||
    candidates.find((r) => r.service === 'shop' && r.lab) ||
    candidates[0]
  const [setup, review] = useState<{ reader?: Connector; existing?: Service; atomic?: boolean }>()
  const [service, define] = useState<ServiceInput>(serviceFor(undefined, t))
  const [routeList, setRoutes] = useState('')
  const [source, setSource] = useState<SourceInput>(newSource(format))
  const [linked, include] = useState<Connector[]>([])
  const [trusted, trust] = useState(false)
  const [consent, agree] = useState(false)
  const [checkConsent, allowCheck] = useState(false)
  const [fileConsent, allowFiles] = useState(false)
  const [problem, warn] = useState('')
  const [partial, setPartial] = useState(false)

  function begin() {
    if ((local && (access !== 'live' || !selected)) || (edge && access !== 'import')) return
    const reader = access === 'live' ? selected : undefined
    const current = catalog.services?.find((s) => s.id === (reader?.service || existing))
    const value = current || serviceFor(reader, t)
    define(value)
    setRoutes(value.routes.join('\n'))
    setSource(reader ? inputFor(reader) : newSource(format))
    review({ reader, existing: current, atomic: catalog.atomic_connect })
    include([])
    trust(!!reader?.lab && httpFormat(format))
    resetConsent()
    warn('')
  }

  const update = (key: 'id' | 'name' | 'environment' | 'domain' | 'owner', value: string) => {
    define({ ...service, [key]: value })
    resetConsent()
  }

  // Authorizations apply once, to the reviewed connection and data scope.
  function resetConsent() {
    agree(false)
    allowCheck(false)
    allowFiles(false)
  }
  const options = setup?.reader
    ? readers.filter(
        (c) =>
          c.service === service.id &&
          c.environment === service.environment &&
          c.source !== source.id &&
          (!local || c.format !== 'availability') &&
          c.lab === setup.reader?.lab,
      )
    : []
  const sources = [source, ...linked.map(inputFor)].map((s) => ({
    ...s,
    trusted_request_id: trusted && httpFormat(s.format),
  }))
  const check = sources.find((s) => s.format === 'availability')
  const fileLabels = new Map<string, string>()
  for (const reader of [setup?.reader, ...linked]) {
    if (reader && validFileLabel(reader.file_label)) fileLabels.set(reader.source, reader.file_label)
  }
  const fileFormats = sources.filter((s) => s.format !== 'availability' && !fileLabels.has(s.id))
  const validReaders = setup?.reader
    ? [setup.reader, ...linked].every((choice) => readers.some((c) => keyFor(choice) === keyFor(c))) &&
      sources.filter((s) => s.format === 'availability').length <= 1
    : !check
  const current = setup?.existing && catalog.services?.find((item) => item.id === setup.existing?.id)
  const available = slots(current)
  const fits = sources.length <= available
  const unchanged =
    (!setup?.existing || sameService(setup.existing, current)) &&
    setup?.atomic === catalog.atomic_connect &&
    (catalog.atomic_connect === undefined || catalog.atomic_connect === true)
  const ready = fits && unchanged && validReaders
  const approved = consent && (!check || checkConsent) && (!fileLabels.size || fileConsent)
  const locked = action.busy || partial || !!action.error
  useEffect(() => {
    if (!ready) resetConsent()
  }, [ready])
  function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!approved || !ready || !setup || locked) return
    resetConsent()
    const input: ServiceInput = setup.existing
      ? definition(setup.existing)
      : {
          id: service.id,
          name: service.name.trim(),
          domain: service.domain.trim().toLowerCase(),
          owner: service.owner.trim(),
          environment: service.environment,
          routes: routeList
            .split('\n')
            .map((row) => row.trim())
            .filter(Boolean),
        }
    const issue =
      (!setup.existing && serviceProblem(input, t)) ||
      sources.map((s) => sourceProblem(s, t)).find(Boolean) ||
      (trainingSource(source.id) &&
        t(
          'This source ID is reserved for training. Choose another ID.',
          'Этот ID зарезервирован для стенда. Выберите другой ID источника.',
        )) ||
      (!setup.existing &&
        catalog.services?.some((s) => s.id === service.id) &&
        t(
          'Choose the existing service or another ID.',
          'Выберите существующий сервис или другой ID.',
        )) ||
      (!setup.reader &&
        catalog.connectors?.some((c) => c.service === input.id && c.source === source.id) &&
        t(
          'This source ID is reserved for a live reader. Choose a new file source ID.',
          'Этот ID зарезервирован для потока. Выберите другой ID файлового источника.',
        )) ||
      (current?.sources?.some((s) => sources.some((selected) => selected.id === s.id)) &&
        t('This source ID is already in use.', 'Этот ID источника уже занят.'))
    if (issue) return warn(issue)
    warn('')
    void action.run(
      async (signal) => {
        const items = sourceItems(sources, fileLabels)
        if (catalog.atomic_connect === true) {
          const result = await post<ConnectionReceipt>(
            servicePath(input.id) + '/connect',
            {
              create: !setup.existing,
              service: input,
              sources: items,
            },
            signal,
          )
          if (!connected(input, items, result)) throw new Error('Unconfirmed service registration')
          return
        }
        // Only servers without the capability flag support this legacy path.
        if (!setup.existing) {
          await post<Service>('/services', input, signal)
          if (!signal.aborted) setPartial(true)
        }
        for (const item of items) {
          if (signal.aborted) return
          await post<Source>(servicePath(input.id) + '/sources', item, signal)
          if (!signal.aborted) setPartial(true)
        }
      },
      () =>
        registered(
          input.id,
          sources.map((s) => s.id),
        ),
    )
  }

  return (
    <section className="svc-setup svc-stack" aria-labelledby="svc-add">
      <div className="svc-spread">
        <h1 id="svc-add">{t('Add Infrastructure', 'Добавить инфраструктуру')}</h1>
        <button type="button" className="ghost" disabled={action.busy} onClick={cancel}>
          {t('Close', 'Закрыть')}
        </button>
      </div>
      {!catalog.capabilities.lab && httpFormat(format) && <SiteGuide />}
      {!setup ? (
        <>
          <fieldset className="svc-choices">
            <legend>{t('What do you want to monitor?', 'За чем нужно наблюдать?')}</legend>
            {formats.map((f) => {
              if (f === 'availability' && !local && !hasCheck) return null
              const Icon = icons[f]
              return (
                <label className="svc-choice" key={f}>
                  <input
                    type="radio"
                    name="format"
                    autoFocus={startWith !== 'all' && format === f}
                    checked={format === f}
                    onChange={() => {
                      pick(f)
                      bind('')
                      if (f === 'availability') chooseAccess('live')
                      else if (f === 'cloudflare') chooseAccess('import')
                      else if (access === 'domain' && !httpFormat(f))
                        chooseAccess(readers.some((r) => r.format === f) ? 'live' : 'import')
                    }}
                  />
                  <Icon size={20} />
                  <span>
                    <strong>{formatName(f, t)}</strong>
                    <small>{purpose(f, t)}</small>
                  </span>
                </label>
              )
            })}
          </fieldset>
          <div className="svc-fields">
            <label>
              {t('What can you access?', 'К чему у вас есть доступ?')}
              <select
                value={access}
                disabled={local || edge}
                onChange={(e) => chooseAccess(e.target.value as typeof access)}
              >
                {!edge && (
                  <option value="live">
                    {local
                      ? t('Approved local check', 'Разрешённая локальная проверка')
                      : t('Configured live reader', 'Настроенный поток')}
                  </option>
                )}
                {!local && (
                  <option value="import">{t('Sanitized JSONL file', 'Очищенный файл JSONL')}</option>
                )}
                {httpFormat(format) && (
                  <option value="domain">{t('Only a domain name', 'Только домен')}</option>
                )}
              </select>
            </label>
            {access === 'live' && selected && (
              <label>
                {t('Service and source', 'Сервис и источник')}
                <select
                  value={keyFor(selected)}
                  onChange={(e) => bind(e.target.value)}
                  aria-describedby="svc-reader-binding"
                >
                  {candidates.map((c) => (
                    <option key={keyFor(c)} value={keyFor(c)}>
                      {c.service} · {c.environment} · {c.source}
                      {c.via === 'fleet' && ' · Fleet'}
                      {c.lab && t(' · lab', ' · стенд')}
                    </option>
                  ))}
                </select>
              </label>
            )}
            {access === 'import' && (
              <label>
                {t('Service', 'Сервис')}
                <select value={existing} onChange={(e) => attach(e.target.value)}>
                  <option value="">{t('Create service', 'Создать сервис')}</option>
                  {catalog.services?.map((s) => (
                    <option key={s.id} value={s.id}>
                      {s.id} · {s.environment} · {s.name}
                    </option>
                  ))}
                </select>
              </label>
            )}
          </div>
          {access === 'live' && selected && (
            <p id="svc-reader-binding" role="status">
              {t('Workspace', 'Пространство')} · <code>{workspace}</code>
              {' · '}
              {t('Resource alias', 'Псевдоним узла')} · <code>{selected.resource}</code>
              {selected.file_label && (
                <>
                  {' '}
                  · {t('File label', 'Метка файла')} · <code>{selected.file_label}</code>
                </>
              )}
            </p>
          )}
          {(format === 'docker' || format === 'cloudtrail') && (
            <p>
              {t(
                'Use only a prepared JSONL export. An operator may configure a local file reader. No Docker socket, cloud connection or access keys are needed.',
                'Используйте только подготовленную выгрузку JSONL. Администратор может настроить чтение локального файла. Сокет Docker, подключение к облаку и ключи доступа не нужны.',
              )}
            </p>
          )}
          {edge && (
            <p role="status">
              {t(
                'Manual import only. Prepare one service’s firewall_events file locally. Blue SOC reads the approved records without contacting Cloudflare or changing the gateway.',
                'Только ручной импорт. Подготовьте локально выгрузку firewall_events для одного сервиса. Blue SOC прочитает проверенные записи без подключения к Cloudflare и изменения шлюза.',
              )}
            </p>
          )}
          {access === 'import' && exportFormat(format) && <PrepareExport key={format} format={format} />}
          {access === 'domain' && (
            <p role="status">
              {t(
                'A domain alone gives no log access. Ask the operator for a configured reader or a sanitized JSONL export. No website will be contacted.',
                'Домен не даёт доступа к журналам. Попросите администратора настроить чтение или предоставить очищенный JSONL. Запросы к сайту не отправляются.',
              )}
            </p>
          )}
          {access === 'live' && selected?.via === 'fleet' && (
            <p>
              {t(
                'This reader uses an enrolled Linux device. Only new records selected in its approved profile arrive after registration.',
                'Источник подключён к зарегистрированному устройству Linux. После регистрации поступают только новые записи из согласованного профиля.',
              )}
            </p>
          )}
          {local && (
            <p role="status">
              {selected
                ? t(
                    'The operator selected this application on the same host as Blue SOC. A successful local check cannot confirm public access.',
                    'Администратор выбрал приложение на том же сервере, где работает Blue SOC. Локальная проверка не подтверждает доступность извне.',
                  )
                : t(
                    'The approved local check is no longer available. Refresh the reader list or ask the operator to check the binding.',
                    'Разрешённая проверка больше недоступна. Обновите список источников или попросите администратора проверить привязку.',
                  )}
            </p>
          )}
          {access === 'live' && !selected && !local && (
            <p role="status">
              {t(
                'No unused reader for this format. Configure the approved source on the server with -service-inputs, or select a sanitized export.',
                'Свободных источников этого формата нет. Настройте разрешённый источник на сервере через -service-inputs или выберите очищенный файл.',
              )}
            </p>
          )}
          {access === 'import' && (
            <p>
              {t(
                'A file provides a snapshot. A live reader is needed for continuous monitoring.',
                'Файл даёт снимок. Для постоянного наблюдения настройте чтение потока.',
              )}
            </p>
          )}
          {access === 'import' && httpFormat(format) && <PairGuide key={format} />}
          {access !== 'import' && !local && !catalog.capabilities.lab && <ReaderGuide format={format} />}
          {access === 'live' && !selected && (
            <button type="button" onClick={refresh}>
              {t('Refresh reader list', 'Обновить список источников')}
            </button>
          )}
          {(access === 'import' || (access === 'live' && selected)) && (
            <button className="primary" onClick={begin}>
              {t('Review connection', 'Проверить подключение')}
              <ArrowRight size={16} />
            </button>
          )}
          <details>
            <summary>{t('Other infrastructure and access', 'Другие ресурсы и доступ')}</summary>
            <p>
              {t(
                'For agent enrollment, profiles and certificates, open Fleet. Use Team to separate customers and approvals. A cloud account or a Docker socket cannot be connected here.',
                'Для регистрации агентов, профилей и сертификатов откройте «Серверы». Разделяйте клиентов и согласования в Team. Здесь нельзя подключить облачную учётную запись или сокет Docker.',
              )}
            </p>
            <button type="button" onClick={() => go('Fleet')}>
              {t('Open Fleet', 'Открыть серверы')}
              <ArrowRight size={15} />
            </button>
          </details>
        </>
      ) : (
        <form className="svc-stack" onSubmit={save}>
          <h2>
            {formatName(format, t)} ·{' '}
            {setup.reader?.lab
              ? t('Private lab', 'Частный стенд')
              : setup.reader
                ? t('Live reader', 'Поток')
                : t('File import', 'Импорт файла')}
          </h2>
          {setup.existing ? (
            <p>
              {service.name} · {service.id} · {service.environment} · {service.domain || '—'}
            </p>
          ) : (
            <div className="svc-fields">
              <label>
                {t('Service name', 'Название сервиса')}
                <input
                  required
                  value={service.name}
                  maxLength={80}
                  onChange={(e) => update('name', e.target.value)}
                />
              </label>
              <label>
                {t('Service ID', 'ID сервиса')}
                <input
                  required
                  readOnly={!!setup.reader}
                  maxLength={40}
                  value={service.id}
                  placeholder="shop"
                  onChange={(e) => update('id', e.target.value)}
                />
              </label>
              <label>
                {t('Environment', 'Среда')}
                <input
                  required
                  readOnly={!!setup.reader}
                  maxLength={40}
                  value={service.environment}
                  onChange={(e) => update('environment', e.target.value)}
                />
              </label>
              <label>
                {t('Domain (optional)', 'Домен (необязательно)')}
                <input
                  readOnly={!!setup.reader?.lab}
                  maxLength={253}
                  placeholder="shop.example"
                  value={service.domain}
                  onChange={(e) => update('domain', e.target.value)}
                />
              </label>
              <label>
                {t('Team alias (optional)', 'Команда (необязательно)')}
                <input
                  maxLength={64}
                  placeholder="on-call"
                  value={service.owner}
                  onChange={(e) => update('owner', e.target.value)}
                />
              </label>
              <label>
                {t('Route templates, one per line', 'Шаблоны маршрутов по одному в строке')}
                {!httpFormat(format) && (
                  <small>
                    {t(
                      'These apply only to HTTP sources on the service. Keep / if none are planned.',
                      'Шаблоны нужны только для HTTP-источников сервиса. Без них достаточно /.',
                    )}
                  </small>
                )}
                <textarea
                  required
                  readOnly={!!setup.reader?.lab}
                  rows={3}
                  aria-describedby={setup.reader?.lab ? undefined : 'svc-route-help'}
                  maxLength={3104}
                  value={routeList}
                  onChange={(e) => {
                    setRoutes(e.target.value)
                    resetConsent()
                  }}
                />
              </label>
            </div>
          )}
          {!setup.existing && !setup.reader?.lab && (
            <p id="svc-route-help">
              {edge
                ? t(
                    'Cloudflare records contain no HTTP routes. Confirm the service, environment and approved export before importing. Choose a resource alias without hostnames or account details.',
                    'В записях Cloudflare нет маршрутов HTTP. Сверьте сервис, среду и согласованную выгрузку до импорта. Выберите псевдоним ресурса без имени хоста и данных аккаунта.',
                  )
                : t(
                    'Routes must match the exported templates exactly. A single / matches only the root. Include approved paths for future HTTP readers. Leave out query strings and personal IDs.',
                    'Маршруты должны точно совпадать с шаблонами в выгрузке. Один / соответствует только корневому пути. Укажите разрешённые маршруты для будущих HTTP-источников. Исключите параметры запроса и личные идентификаторы.',
                  )}
              {!catalog.capabilities.lab && (
                <>
                  {' '}
                  {t(
                    'You can add more templates later in Infrastructure.',
                    'Позже можно добавить шаблоны в разделе «Инфраструктура».',
                  )}
                </>
              )}
            </p>
          )}
          {setup.existing && sources.some((s) => httpFormat(s.format)) && (
            <div>
              <h3>{t('Approved route templates', 'Разрешённые шаблоны маршрутов')}</h3>
              <p>
                {service.routes.map((route) => (
                  <code key={route}>{route} </code>
                ))}
              </p>
              <small>
                {t(
                  'Check that each exported route matches a template here exactly.',
                  'Проверьте, что каждый маршрут в выгрузке точно совпадает с одним из этих шаблонов.',
                )}
                {!catalog.capabilities.lab && service.routes.length < 32 && (
                  <>
                    {' '}
                    {t(
                      'If one is missing, add it in Infrastructure before accepting new records.',
                      'Добавьте недостающий шаблон в разделе «Инфраструктура» до приёма новых записей.',
                    )}
                  </>
                )}
              </small>
            </div>
          )}
          <div className="svc-fields">
            <label>
              {t('Source ID', 'ID источника')}
              <input
                required
                readOnly={!!setup.reader}
                maxLength={40}
                value={source.id}
                onChange={(e) => {
                  setSource({ ...source, id: e.target.value })
                  resetConsent()
                }}
              />
            </label>
            <label>
              {t('Resource alias', 'Псевдоним узла')}
              <input
                required
                readOnly={!!setup.reader}
                maxLength={64}
                placeholder="web-01"
                value={source.resource}
                onChange={(e) => {
                  setSource({ ...source, resource: e.target.value })
                  resetConsent()
                }}
              />
            </label>
          </div>
          {!!options.length && (
            <fieldset className="svc-stack">
              <legend>{t('Also connect to this service', 'Подключить к этому же сервису')}</legend>
              {options.map((c) => (
                <label key={keyFor(c)} className="svc-check">
                  <input
                    type="checkbox"
                    disabled={
                      locked || (c.format === 'availability' && !!check && check.id !== c.source)
                    }
                    checked={linked.some((l) => l.source === c.source)}
                    onChange={(e) => {
                      include(
                        e.target.checked ? [...linked, c] : linked.filter((l) => l.source !== c.source),
                      )
                      resetConsent()
                    }}
                  />
                  {formatName(c.format as Format, t)} · {c.source} · {c.resource}
                  {c.via === 'fleet' && ' · Fleet'}
                  {c.file_label && ' · ' + t('File label', 'Метка файла') + ' · ' + c.file_label}
                </label>
              ))}
            </fieldset>
          )}
          {(setup.existing || options.length >= sourceLimit) &&
            unchanged &&
            !partial &&
            !action.error && (
              <p className={fits ? '' : 'svc-warn'} role={fits ? 'status' : 'alert'}>
                {t('Source IDs available', 'Свободно ID источников')} · {available} / {sourceLimit}
                {' · '}
                {t('Selected', 'Выбрано')} {sources.length}. {slotGuidance(available, fits, t)}
              </p>
            )}
          {sources.some((s) => httpFormat(s.format)) && (
            <label className="svc-check">
              <input
                type="checkbox"
                checked={trusted}
                disabled={locked}
                onChange={(e) => {
                  trust(e.target.checked)
                  resetConsent()
                }}
              />
              {t(
                'The gateway replaces incoming request IDs. Only this gateway can reach the application. Correlate all selected HTTP sources using its generated IDs.',
                'Шлюз заменяет входящие ID запросов. Приложение принимает запросы только от этого шлюза. Связывать все выбранные HTTP-источники по ID, созданным шлюзом.',
              )}
            </label>
          )}
          {[setup.reader, ...linked].some((c) => c?.via === 'fleet') && (
            <p>
              {t(
                'Fleet can forward health checks and approved service, process or sign-in events. Pausing or revoking this reader leaves device enrollment unchanged.',
                'Fleet передаёт сведения о состоянии и разрешённые события служб, процессов или входа. Пауза и отзыв источника не отменяют регистрацию устройства.',
              )}
            </p>
          )}
          {!!fileLabels.size && (
            <section className="svc-notice svc-stack" aria-labelledby="svc-file-heading">
              <h3 id="svc-file-heading">{t('File checks via Fleet', 'Проверки файлов через Fleet')}</h3>
              <dl className="svc-values">
                {Array.from(fileLabels, ([id, label]) => (
                  <div key={id}>
                    <dt>
                      {t('Source', 'Источник')} · <code>{id}</code>
                    </dt>
                    <dd>
                      {t('File label', 'Метка файла')} · <code>{label}</code>
                    </dd>
                  </div>
                ))}
              </dl>
              <p id="svc-file-scope">
                {t(
                  'The operator already approved one file per source on the Linux device. Only new comparison results arrive after registration. A difference or an unavailable check opens a case. A heartbeat alone cannot confirm the file.',
                  'Оператор заранее выбрал на устройстве Linux по одному файлу для каждого источника. После подключения поступят только новые результаты сравнения. При отличии или невозможности проверки откроется дело. Сигнал связи с устройством не подтверждает состояние файла.',
                )}
              </p>
              <label className="svc-check">
                <input
                  required
                  type="checkbox"
                  aria-describedby="svc-file-scope"
                  disabled={locked || !ready}
                  checked={fileConsent}
                  onChange={(e) => allowFiles(e.target.checked)}
                />
                {t(
                  'I authorize file checks for every label listed above.',
                  'Разрешаю проверки файлов для всех перечисленных меток.',
                )}
              </label>
            </section>
          )}
          {!!fileFormats.length && (
            <>
              <details>
                <summary>{t('Accepted format and data scope', 'Формат и состав данных')}</summary>
                <p>
                  {t(
                    'Use timestamps with a time zone. Omit credentials, request bodies, query parameters and personal data. Format examples are never sent.',
                    'Укажите время с часовым поясом. Исключите секреты, тела запросов, параметры URL и личные данные. Примеры не отправляются.',
                  )}
                </p>
                {fileFormats.map((s) => (
                  <FormatExample key={s.id} format={s.format} route={routeList.split('\n')[0]} />
                ))}
              </details>
              <p>
                {setup.reader
                  ? t(
                      'Blue SOC will read the selected sources while the browser is closed. Pause or revoke them under Infrastructure.',
                      'Blue SOC продолжит чтение при закрытом браузере. Пауза и отзыв доступны в разделе «Инфраструктура».',
                    )
                  : t(
                      'After registration, select a reviewed JSONL file. Automatic collection stays off.',
                      'После регистрации выберите проверенный файл JSONL. Автоматический сбор останется выключенным.',
                    )}
              </p>
            </>
          )}
          <HTTPBinding
            workspace={workspace}
            service={service}
            sources={sources}
            lab={!!setup.reader?.lab}
          />
          {sources.some((s) => httpFormat(s.format)) && (
            <p>
              {setup.reader
                ? t(
                    'Authorize only the selected readers and their per-site exports. Match the request time, method, route and status to a fresh record after connecting. Only trust request IDs generated by the gateway and forwarded unchanged to the application. Test notifications separately.',
                    'Разрешите только выбранные потоки и отдельные выгрузки этого сайта. После подключения сверьте время, метод, маршрут и код ответа свежего запроса. Доверяйте только ID, созданным шлюзом и переданным приложению без изменений. Проверьте уведомления отдельно.',
                  )
                : t(
                    'An import verifies only the selected records. To verify current site traffic, cancel and choose a configured live reader.',
                    'Импорт проверит только выбранные записи. Чтобы проверить текущий трафик сайта, отмените импорт и выберите настроенный поток.',
                  )}
            </p>
          )}
          {check && (
            <>
              <CheckScope workspace={workspace} service={service} source={check.id} />
              <label className="svc-check">
                <input
                  required
                  type="checkbox"
                  disabled={locked || !ready}
                  checked={checkConsent}
                  onChange={(e) => allowCheck(e.target.checked)}
                />
                {t(
                  'I authorize the recurring local check for this application.',
                  'Разрешаю регулярную локальную проверку этого приложения.',
                )}
              </label>
            </>
          )}
          <label className="svc-check">
            <input
              required
              type="checkbox"
              disabled={locked || !ready}
              checked={consent}
              onChange={(e) => (e.target.checked ? agree(true) : resetConsent())}
            />
            {t(
              'I have permission to collect these records for this service.',
              'У меня есть разрешение на сбор этих записей для указанного сервиса.',
            )}
          </label>
          {problem && (
            <p role="alert" className="svc-warn">
              {problem}
            </p>
          )}
          {action.error && (
            <p role="alert" className="svc-warn">
              {setup.atomic
                ? t(
                    'Registration unconfirmed. Return to services and refresh the list before trying again. Check each selected ID. Blue SOC will not resend this request.',
                    'Регистрация не подтверждена. Вернитесь к сервисам и обновите список перед новой попыткой. Сверьте каждый выбранный ID. Blue SOC не отправит запрос повторно.',
                  )
                : failure(t)}{' '}
              {partial &&
                t(
                  'Some registrations succeeded. Check Infrastructure before adding any missing sources.',
                  'Часть регистраций выполнена. Проверьте раздел «Инфраструктура» перед добавлением недостающих источников.',
                )}
            </p>
          )}
          {!unchanged && !partial && !action.busy && !action.error && (
            <p role="alert" className="svc-warn">
              {t(
                'The service or connection settings changed. Go back and refresh the list.',
                'Сервис или параметры подключения изменились. Вернитесь и обновите список.',
              )}
            </p>
          )}
          {!validReaders && unchanged && !partial && !action.busy && !action.error && (
            <p role="alert">
              {t(
                'The reader list changed. Go back and check the connection.',
                'Список источников изменился. Вернитесь и проверьте подключение.',
              )}
            </p>
          )}
          <div className="svc-actions">
            <button
              type="button"
              disabled={action.busy}
              onClick={() => {
                if (action.error || partial) return cancel()
                resetConsent()
                review(undefined)
              }}
            >
              <ArrowLeft size={15} />
              {action.error || partial ? t('Back to services', 'К сервисам') : t('Back', 'Назад')}
            </button>
            <button className="primary" disabled={locked || !approved || !ready}>
              {action.busy
                ? t('Registering…', 'Регистрация…')
                : setup.reader
                  ? t('Connect sources', 'Подключить источники')
                  : t('Register file source', 'Зарегистрировать источник')}
            </button>
          </div>
        </form>
      )}
    </section>
  )
}
