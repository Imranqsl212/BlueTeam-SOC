import type { EventRecord } from '../api'
import { serviceSelection, serviceEventID } from '../serviceLink.ts'
import { cloudAction, exportActions, region } from './exports.ts'
import { edgeAction, edgeActions, edgeEvent, edgeSources } from './edge.ts'
import { resultName } from './availability.ts'
import { validFileLabel } from './source-connect.ts'
import { instant } from './snapshot-time.ts'
import type {
  Catalog,
  Connector,
  Detail,
  Filters,
  Format,
  Query,
  Service,
  ServiceInput,
  Source,
  SourceInput,
  View,
} from './types'

export const translate = (ru: boolean) => (en: string, russian: string) => (ru ? russian : en)
export type Text = ReturnType<typeof translate>

export const servicePath = (id: string) => '/services/' + encodeURIComponent(id)
export const sourcePath = (service: string, source: string) =>
  servicePath(service) + '/sources/' + encodeURIComponent(source)

const slug = /^[a-z][a-z0-9_-]{0,39}$/
const resource = /^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$/
const hostpart = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/
const route = /^\/[A-Za-z0-9_./:{}-]{0,95}$/

export function validRouteTemplate(value: string) {
  return typeof value === 'string' && route.test(value) && !value.includes('..') && !value.includes('//')
}

export function serviceProblem(service: ServiceInput, t: Text) {
  if (!slug.test(service.id) || !slug.test(service.environment))
    return t(
      'Use up to 40 lowercase letters, digits, hyphens or underscores in each ID. Start with a letter.',
      'Для ID сервиса и среды используйте до 40 строчных латинских букв, цифр, дефисов и подчёркиваний. Начните с буквы.',
    )
  if (!service.name.trim() || [...service.name].length > 80 || /\p{Cc}/u.test(service.name))
    return t(
      'Enter a service name of 1–80 characters.',
      'Введите название сервиса длиной от 1 до 80 символов.',
    )
  if (/[@\p{Cc}]/u.test(service.owner) || [...service.owner].length > 64)
    return t(
      'Use a team alias up to 64 characters. Leave out email addresses.',
      'Укажите псевдоним команды до 64 символов без адреса электронной почты.',
    )
  if (
    service.domain &&
    (service.domain.length > 253 || !service.domain.split('.').every((v) => hostpart.test(v)))
  )
    return t(
      'Use a lowercase hostname without protocol, port or path.',
      'Введите домен строчными латинскими буквами без протокола, порта и пути.',
    )
  if (
    !service.routes.length ||
    service.routes.length > 32 ||
    new Set(service.routes).size !== service.routes.length ||
    service.routes.some((v) => !validRouteTemplate(v))
  )
    return t(
      'List 1–32 distinct route templates, one per line. Start each with / and omit query strings and personal IDs.',
      'Укажите от 1 до 32 уникальных шаблонов маршрута, каждый с / на отдельной строке. Исключите параметры запроса и личные идентификаторы.',
    )
}

export const trainingSource = (id: string) => id === 'example-nginx' || id === 'example-app'
export const formats: Format[] = [
  'nginx',
  'app',
  'linux',
  'docker',
  'cloudtrail',
  'cloudflare',
  'availability',
]
export const httpFormat = (format: Format) => format === 'nginx' || format === 'app'

export function sourceProblem(source: SourceInput, t: Text) {
  if (source.format === 'cloudflare' && source.mode !== 'import')
    return t(
      'Cloudflare requires a prepared offline file.',
      'Для Cloudflare нужен подготовленный локальный файл.',
    )
  if (source.format === 'availability' && source.mode !== 'live')
    return t(
      'Use an approved local application check. File imports cannot provide these results.',
      'Нужна разрешённая локальная проверка приложения. Такие результаты нельзя загружать из файла.',
    )
  if (source.trusted_request_id && !httpFormat(source.format))
    return t(
      'Request IDs apply only to Nginx and application records.',
      'ID запросов допустимы только в записях Nginx и приложения.',
    )
  if (!slug.test(source.id))
    return t(
      'Start the source ID with a lowercase letter. Use up to 40 lowercase letters, digits, hyphens and underscores.',
      'Начните ID источника со строчной латинской буквы. Допустимо до 40 строчных латинских букв, цифр, дефисов и подчёркиваний.',
    )
  if (!resource.test(source.resource))
    return t(
      'Use a resource alias up to 64 characters. Start with a letter or digit. Dots, underscores and hyphens are allowed.',
      'Укажите псевдоним узла до 64 символов. Начните с латинской буквы или цифры. Допустимы точки, подчёркивания и дефисы.',
    )
}

// Offer a live reader only for its operator-configured service, environment and source.
// A revoked source still owns its ID, so never suggest that it can be registered again.
export function availableReaders(catalog: Catalog): Connector[] {
  return (catalog.connectors || []).filter((reader) => {
    if (reader.format === 'cloudflare' || !formats.includes(reader.format as Format)) return false
    if (
      reader.file_label !== undefined &&
      (catalog.atomic_connect !== true ||
        reader.via !== 'fleet' ||
        reader.format !== 'linux' ||
        !validFileLabel(reader.file_label))
    )
      return false
    const checking = reader.format === 'availability'
    const monitored = checking || reader.file_label !== undefined
    if (checking !== (reader.via === 'local-check')) return false
    const service = catalog.services?.find((s) => s.id === reader.service)
    if (
      monitored &&
      (!catalog.capabilities?.manage ||
        ![reader.service, reader.environment, reader.source].every(
          (value) => typeof value === 'string' && slug.test(value),
        ) ||
        trainingSource(reader.source) ||
        typeof reader.resource !== 'string' ||
        !resource.test(reader.resource) ||
        (checking &&
          service?.sources?.some((s) => s.format === 'availability' && s.status !== 'revoked')))
    )
      return false
    return (
      !service ||
      (service.environment === reader.environment &&
        !service.sources?.some((source) => source.id === reader.source))
    )
  })
}

// The general wizard should not preselect a recurring application check
// when the operator can still attach a prepared log stream elsewhere.
export function initialReader(
  readers: Connector[],
  preferred: string,
  startWith: 'all' | 'http' | 'check',
) {
  const here = readers.filter((r) => r.service === preferred)
  if (startWith === 'check') return here.find((r) => r.format === 'availability')
  if (startWith === 'http') return here.find((r) => r.format === 'nginx' || r.format === 'app')
  return (
    here.find((r) => r.format !== 'availability') ||
    readers.find((r) => r.lab && r.service === 'shop' && r.format === 'nginx') ||
    readers.find((r) => r.format === 'nginx') ||
    readers.find((r) => r.format !== 'availability') ||
    here[0] ||
    readers[0]
  )
}

// Ordinary order sampling can prove first delivery. The multi-source lab
// exercises require confirmed delivery from both trusted live readers.
export function labReady(catalog: Catalog, service: Service): boolean {
  return (
    catalog.capabilities.lab &&
    catalog.capabilities.manage &&
    service.id === 'shop' &&
    service.gateway === 'configured' &&
    ['nginx', 'app'].every((format) =>
      service.sources?.some(
        (source) =>
          source.format === format &&
          source.mode === 'live' &&
          source.trusted_request_id &&
          !!source.first_at &&
          source.accepted > 0 &&
          ['healthy', 'quiet'].includes(source.status) &&
          catalog.connectors?.some(
            (reader) =>
              reader.lab &&
              reader.service === service.id &&
              reader.environment === service.environment &&
              reader.source === source.id &&
              reader.format === format,
          ),
      ),
    )
  )
}

export function canSample(catalog: Catalog, service: Service): boolean {
  return (
    catalog.capabilities.lab &&
    catalog.capabilities.manage &&
    !!catalog.connectors?.some(
      (reader) =>
        reader.lab &&
        reader.service === service.id &&
        reader.environment === service.environment &&
        ['nginx', 'app'].includes(reader.format) &&
        service.sources?.some(
          (source) =>
            source.id === reader.source &&
            source.mode === 'live' &&
            source.format === reader.format &&
            source.resource === reader.resource &&
            !['paused', 'revoked'].includes(source.status),
        ),
    )
  )
}

export function formatName(format: Format, t: Text) {
  return {
    nginx: t('Website · Nginx', 'Сайт · Nginx'),
    app: t('API · application', 'API · приложение'),
    linux: t('Linux server', 'Сервер Linux'),
    docker: t('Docker export', 'Экспорт Docker'),
    cloudtrail: t('AWS CloudTrail export', 'Экспорт AWS CloudTrail'),
    cloudflare: t('Cloudflare Logpush export', 'Экспорт Cloudflare Logpush'),
    availability: t('Local application check', 'Локальная проверка приложения'),
  }[format]
}

export function statusName(status: string, t: Text, format?: Format) {
  if (format === 'availability') {
    switch (status) {
      case 'healthy':
        return t('Monitor working', 'Проверки выполняются')
      case 'waiting':
        return t('Waiting for first check', 'Ожидается проверка')
      case 'quiet':
        return t('Waiting for a result', 'Ожидание результата')
      case 'delayed':
        return t('Delayed checks', 'Задержка проверок')
      case 'offline':
        return t('Monitor offline', 'Проверки остановились')
      case 'error':
        return t('Monitor error', 'Ошибка проверок')
    }
  }
  const label: Record<Source['status'], string> = {
    waiting: t('Awaiting records', 'Ожидаем записи'),
    healthy: t('Reading', 'Чтение идёт'),
    quiet: t('Reader active, no new records', 'Чтение идёт, новых данных нет'),
    delayed: t('Behind', 'Отставание'),
    offline: t('Reader offline', 'Чтение остановилось'),
    paused: t('Paused', 'Пауза'),
    revoked: t('Revoked', 'Доступ отозван'),
    imported: t('Imported snapshot', 'Импортирован снимок'),
    error: t('Reader error', 'Ошибка чтения'),
  }
  return Object.hasOwn(label, status) ? label[status as Source['status']] : t('Unknown', 'Неизвестно')
}

// Rank the server's coverage states without reinterpreting timestamps using
// the browser clock. Equal priorities keep the original registration order.
function coverageRank(source: Source) {
  if (source.status === 'revoked') return 6
  if (source.mode === 'import') return 5
  switch (source.status) {
    case 'paused':
      return 4
    case 'quiet':
      return 3
    case 'healthy':
      return 2
    case 'waiting':
      return 1
    default:
      return 0
  }
}

export function coverageSources(sources: Source[]) {
  return sources
    .filter((s) => s.format !== 'availability')
    .sort((a, b) => coverageRank(a) - coverageRank(b))
}

export function observation(sources: Source[], t: Text) {
  const live = sources.filter(
    (s) => s.format !== 'availability' && s.mode === 'live' && s.status !== 'revoked',
  )
  const failed = live.filter((s) => !['quiet', 'healthy'].includes(s.status))
  const active = live.length - failed.length
  if (!live.length)
    return { tone: 'pending', label: t('No live readers', 'Нет работающих источников'), active, failed }
  if (failed.length)
    return { tone: 'warn', label: t('Check sources', 'Проверить источники'), active, failed }
  if (!live.some((s) => s.accepted > 0))
    return { tone: 'pending', label: t('Awaiting first event', 'Ждём первое событие'), active, failed }
  return { tone: 'ok', label: t('Monitoring', 'Наблюдение идёт'), active, failed }
}

export function startView(fragment: string, workspace?: string): View {
  const base: View = {
    selected: '',
    environment: '',
    minutes: 15,
    section: 'overview',
    query: { filters: {} },
  }
  const link = serviceSelection(fragment)
  if (!link?.service || (link.workspace && link.workspace !== workspace)) return base
  const selected = link.service
  if (link.incident) return { ...base, selected, incident: link.incident, section: 'incidents' }
  if (link.event)
    return { ...base, selected, section: 'logs', query: { filters: {}, focused: link.event } }
  return { ...base, selected }
}

export function caseLink(workspace: string, service: string, id: string) {
  return '#services?' + new URLSearchParams({ workspace, service, case: id })
}

export function eventLink(workspace: string, service: string, event: string) {
  if (!serviceEventID.test(event)) return
  return '#services?' + new URLSearchParams({ workspace, service, event })
}

export function stamp(ts: string | undefined, short = false): string {
  if (!ts || ts.startsWith('0001-01-01')) return '—'
  const value = Date.parse(ts)
  if (!Number.isFinite(value)) return '—'
  const iso = new Date(value).toISOString()
  return short ? iso.slice(11, 19) : iso.slice(0, 19).replace('T', ' ') + ' UTC'
}

export function inputTime(ts?: string) {
  return ts?.replace(/\.\d+Z$/, '').replace(/Z$/, '') || ''
}

// Keep the unedited bounds at server precision, including RFC3339 nanoseconds.
export function filterTime(value: string) {
  if (!value) return ''
  return value + (value.length === 16 ? ':00' : '') + 'Z'
}

export function filterProblem(filters: Filters, t: Text) {
  if (filters.status && !/^[1-5]\d\d$/.test(filters.status))
    return t('Enter a three-digit HTTP status from 100 to 599.', 'Введите код HTTP от 100 до 599.')
  if (filters.request_id && !/^[a-f0-9]{32}$/.test(filters.request_id))
    return t(
      'Use a trusted 32-character lowercase hexadecimal request ID.',
      'ID доверенного запроса состоит из 32 строчных шестнадцатеричных символов.',
    )
  if (filters.edge_source && !edgeSources.includes(filters.edge_source))
    return t('Choose a Cloudflare module from the list.', 'Выберите модуль Cloudflare из списка.')
  if (
    (filters.kind === 'edge_decision' || filters.edge_source) &&
    filters.action &&
    !edgeActions.includes(filters.action)
  )
    return t('Use the Cloudflare action shown on the record.', 'Укажите действие Cloudflare из записи.')
  if (filters.action && !exportActions.includes(filters.action) && !cloudAction.test(filters.action))
    return t(
      'Use the exact Docker or Cloudflare action, or a CloudTrail event name.',
      'Укажите точное действие Docker или Cloudflare либо имя события CloudTrail.',
    )
  if (filters.region && !region.test(filters.region))
    return t('Use an AWS region such as us-east-1.', 'Укажите регион AWS, например us-east-1.')
  if (
    [filters.container_ref, filters.actor_ref, filters.resource_ref].some(
      (ref) => ref && !/^[a-f0-9]{32}$/.test(ref),
    )
  )
    return t(
      'Use the 32-character reference from an event in this service.',
      'Введите 32-значную ссылку из записи этого сервиса.',
    )
  if (filters.from && filters.to && Date.parse(filters.from) > Date.parse(filters.to))
    return t('The end must follow the start.', 'Окончание интервала должно быть позже начала.')
}

export function eventsPath(service: string, query: Query, detail: Pick<Detail, 'from' | 'to'>) {
  const range = query.frozen || detail
  const parameters = new URLSearchParams()
  const filters = query.filters
  if (!filters.from && !filters.to) {
    parameters.set('from', range.from)
    parameters.set('to', range.to)
  }
  for (const [key, value] of Object.entries(filters)) if (value) parameters.set(key, value)
  if (query.frozen && filters.from && !filters.to) parameters.set('to', query.frozen.to)
  const cursor = query.cursors?.at(-1)
  if (cursor) parameters.set('cursor', cursor)
  return servicePath(service) + '/events?' + parameters
}

export function attr(event: EventRecord, key: string) {
  const value = event.attrs?.[key]
  return typeof value === 'string' || typeof value === 'number' ? String(value) : ''
}

export function inScope(event: EventRecord, workspace: string, service: ServiceInput) {
  return (
    event.workspace === workspace &&
    attr(event, 'service') === service.id &&
    attr(event, 'environment') === service.environment
  )
}

function fileResult(integrity: unknown, t: Text) {
  switch (integrity) {
    case 'match':
      return t('Matches approved value', 'Совпадает с эталоном')
    case 'different':
      return t('Differs from approved value', 'Отличается от эталона')
    case 'unavailable':
      return t('File check unavailable', 'Проверить файл не удалось')
  }
}

export function fileCheck(event: EventRecord, t: Text) {
  const attrs = event.attrs
  if (
    event.kind !== 'file_check' ||
    event.product !== 'bluesoc-service' ||
    !event.id ||
    !event.workspace ||
    !event.source ||
    !event.host ||
    attrs?.service !== event.host ||
    !attrs.environment ||
    !validFileLabel(attrs.source_id) ||
    attrs.reader !== 'linux/1' ||
    typeof attrs.resource !== 'string' ||
    !resource.test(attrs.resource) ||
    !validFileLabel(attrs.file_label)
  )
    return
  const result = fileResult(attrs.integrity, t)
  return result ? { label: attrs.file_label, result } : undefined
}

// A reader heartbeat, the latest general receipt and a file observation
// have separate clocks. Never use one to fill a gap in the others.
export function fileSnapshot(source: Source, t: Text) {
  if (source.format !== 'linux' || source.mode !== 'live' || !validFileLabel(source.file_label)) return
  const observed = source.file_observed_at
  const result = fileResult(source.file_integrity, t)
  const label = source.file_label
  const historical = source.status === 'revoked' || source.status === 'paused'
  if (result && observed && instant(observed) !== undefined)
    return { label, historical, observed, result }
  if (observed || source.file_integrity)
    return {
      label,
      historical,
      result: t('File result unconfirmed', 'Результат проверки файла не подтверждён'),
    }
  return {
    label,
    historical,
    result: historical
      ? t('No file result recorded', 'Результата проверки файла нет')
      : t('Waiting for the first file check', 'Ждём первую проверку файла'),
  }
}

export function summary(event: EventRecord, t: Text = translate(false)) {
  if (event.kind === 'file_check') {
    const file = fileCheck(event, t)
    return file
      ? [file.label, file.result].join(' · ')
      : t('Unverified file check', 'Проверка файла не подтверждена')
  }
  if (event.kind === 'availability')
    return [resultName(event, t), attr(event, 'status')].filter(Boolean).join(' · ')
  if (event.kind === 'reader_status')
    return [event.kind, attr(event, 'state'), attr(event, 'reason')].filter(Boolean).join(' · ')
  if (event.kind === 'edge_decision')
    return edgeEvent(event)
      ? ['Cloudflare', edgeAction(attr(event, 'action'), t), attr(event, 'edge_source')].join(' · ')
      : t('Unverified Cloudflare record', 'Непроверенная запись Cloudflare')
  if (event.kind === 'cloud_management')
    return (
      [attr(event, 'action'), attr(event, 'cloud_service'), attr(event, 'region')]
        .filter(Boolean)
        .join(' · ') || event.kind
    )
  if (event.kind?.startsWith('container_'))
    return [event.kind, attr(event, 'level'), attr(event, 'container_ref').slice(0, 12)]
      .filter(Boolean)
      .join(' · ')
  return (
    [
      attr(event, 'method'),
      attr(event, 'route'),
      attr(event, 'status') || attr(event, 'unit') || attr(event, 'process') || event.proc,
    ]
      .filter(Boolean)
      .join(' ') || event.kind
  )
}

// Preserve exact server bounds when several adjacent slices share a button
// at narrow screen widths. Do not fill missing intervals with observations.
export function chartBuckets(buckets: Detail['buckets'], limit = 20) {
  const span = Math.max(1, Math.ceil(buckets.length / Math.max(1, limit)))
  const result: Detail['buckets'] = []
  for (let i = 0; i < buckets.length; i += span) {
    const rows = buckets.slice(i, i + span)
    result.push({
      from: rows[0].from,
      to: rows[rows.length - 1].to,
      requests: rows.reduce((n, b) => n + b.requests, 0),
      errors: rows.reduce((n, b) => n + b.errors, 0),
      limited: rows.reduce((n, b) => n + b.limited, 0),
    })
  }
  return result
}

export function intervalRate(
  traffic: Detail['traffic'],
  range: Pick<Detail, 'from' | 'to'>,
  live = false,
) {
  const seconds = (Date.parse(range.to) - Date.parse(range.from)) / 1000
  return (traffic.requests > 0 || (traffic.requests === 0 && live)) &&
    Number.isFinite(seconds) &&
    seconds > 0
    ? traffic.requests / seconds
    : null
}

export function urgentCases(cases: Detail['cases']) {
  const rank = { high: 3, medium: 2, low: 1 }
  return (cases || [])
    .filter((c) => c.status === 'open')
    .sort(
      (a, b) =>
        Number(!!a.example) - Number(!!b.example) ||
        rank[b.severity] - rank[a.severity] ||
        Date.parse(b.evidence_at || b.updated_at) - Date.parse(a.evidence_at || a.updated_at),
    )
}

export function incidentLabel(status: string, t: Text) {
  switch (status) {
    case 'open':
      return t('Open', 'Открыто')
    case 'closed':
      return t('Closed by analyst', 'Закрыто аналитиком')
    case 'recovered':
      return t('Recovered', 'Восстановлено')
    case 'superseded':
      return t('Withdrawn', 'Отозвано')
    default:
      return t('Unknown', 'Неизвестно')
  }
}
