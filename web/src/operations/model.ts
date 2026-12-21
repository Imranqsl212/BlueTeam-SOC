import type { EventRecord } from '../api'
import type { SSEReconnectReason, SSEStopReason } from './live'

export type IngestionState = 'empty' | 'observed' | 'checkpointed'
export type StreamState = 'connecting' | 'live' | 'reconnecting' | 'offline' | 'unauthorized'
export type Severity = 'critical' | 'high' | 'medium' | 'low' | 'informational' | 'unknown'

export type ImportSummary = {
  accepted?: number | null
  duplicates?: number | null
  invalid?: number | null
  conflicts?: number | null
}

export type IngestionHealth = {
  workspace: string
  source: string
  state: IngestionState
  event_count: number
  alert_count: number
  cursor: string
  source_lines?: number | null
  commit_count: number | null
  last_commit?: string | null
  last_event?: string | null
  last_observed?: string | null
  last_ingested?: string | null
  transport_latency_ms?: number | null
  event_delay_ms?: number | null
  last_summary?: ImportSummary | null
  source_snapshot_stale?: boolean
  recent?: RecentEvent[]
}

export type LiveConnection = {
  status: StreamState
  cursor?: string | null
  retry_at?: string | null
  reconnect_attempt?: number | null
  message?: string | null
  reason?: SSEReconnectReason | SSEStopReason
  requires_resync?: boolean
}

export type ThroughputWindow = {
  window_seconds: number
  event_count: number
  alert_count?: number | null
}

export type OperationsEvent = {
  processName?: string
  id: string
  ts: string
  kind: string
  host: string
  source: string
  hash?: string
  ingested?: string
  delay_ms?: number | null
  received_ms?: number | null
  stored?: boolean
}

export type RecentEvent = Pick<
  EventRecord,
  'id' | 'workspace' | 'hash' | 'ts' | 'observed' | 'ingested' | 'kind' | 'host' | 'source'
> & { process_name?: string; attrs?: EventRecord['attrs'] }

// Keep only the fields needed by the list. A separate authorized lookup
// supplies original bytes when an operator follows an evidence link.
export function projectEvent(
  event: RecentEvent,
  workspace: string,
  receivedAt?: number,
): OperationsEvent {
  const { id, hash, ts, ingested, kind, host, source } = event
  if (
    event.workspace !== workspace ||
    ![id, hash, ts, ingested, kind, host, source].every((s) => typeof s === 'string' && s) ||
    !/^[a-f0-9]{64}$/.test(hash)
  )
    throw new Error('Invalid event in workspace feed.')
  const name = event.process_name ?? event.attrs?.name
  const received = instant(ingested)
  const occurred = instant(ts)
  return {
    id,
    hash,
    ts,
    ingested,
    kind,
    host,
    source,
    processName: kind.startsWith('process_') && typeof name === 'string' ? name : undefined,
    stored: receivedAt === undefined,
    delay_ms: received === null || occurred === null ? null : received - occurred,
    received_ms: received === null || receivedAt === undefined ? null : receivedAt - received,
  }
}

export type AlertSeverityBucket = {
  severity: Severity | string
  count: number
}

export type TelemetrySourceStatus = {
  id: string
  name: string
  status: 'connected' | 'delayed' | 'unavailable' | 'error' | 'fixture' | string
  last_event_at?: string | null
  lag_ms?: number | null
  pending?: number | null
  detail?: string | null
}

export type EndpointStatus = {
  id: string
  name: string
  os?: string | null
  status: 'online' | 'stale' | 'offline' | 'unsupported' | string
  last_seen?: string | null
  source?: string | null
}

export type OperationsIncident = {
  id: string
  host: string
  started_at: string
  alert_count: number
  disposition: string
  owner?: string | null
}

export type DetectionActivity = {
  rule_id: string
  revision: string
  alert_count: number
  last_match_at?: string | null
  evaluation_ms?: number | null
}

export type OperationsSnapshot = {
  observed_at: string
  health: IngestionHealth
  connection: LiveConnection
  throughput?: ThroughputWindow | null
  latest_events: readonly OperationsEvent[]
  alert_distribution?: readonly AlertSeverityBucket[] | null
  source_health?: readonly TelemetrySourceStatus[] | null
  endpoints?: readonly EndpointStatus[] | null
  endpoint_state?: 'outside-fleet' | 'loading' | 'unavailable'
  incidents?: readonly OperationsIncident[] | null
  detections?: readonly DetectionActivity[] | null
}

export type OperationsSummary = {
  storedEvents: number | null
  storedAlerts: number | null
  committedBatches: number | null
  eventsPerSecond: number | null
  openIncidents: number | null
  onlineEndpoints: number | null
  severityTotal: number | null
}

const formats = {
  en: new Intl.NumberFormat('en-US', { maximumFractionDigits: 2 }),
  ru: new Intl.NumberFormat('ru-RU', { maximumFractionDigits: 2 }),
}

function number(value: number, ru: boolean) {
  return formats[ru ? 'ru' : 'en'].format(value)
}

export function unavailable(ru: boolean) {
  return ru ? 'Нет данных' : 'Unavailable'
}

export function safeCount(value: number | null | undefined): number | null {
  return Number.isSafeInteger(value) && Number(value) >= 0 ? Number(value) : null
}

export function formatCount(value: number | null | undefined, ru = false): string {
  const count = safeCount(value)
  return count === null ? unavailable(ru) : number(count, ru)
}

// Only count arrivals from the current continuous subscription. Once a full
// second has elapsed, an idle stream is a measured zero rather than missing data.
export function measureWindow(
  arrivals: readonly { at: number; alerts: number }[],
  startedAt: number,
  now: number,
): ThroughputWindow | null {
  const duration = now - startedAt
  if (!Number.isFinite(duration) || duration < 1000) return null
  const windowMs = Math.min(60000, duration)
  let events = 0,
    alerts = 0
  for (const arrival of arrivals) {
    if (arrival.at < now - windowMs || arrival.at > now) continue
    events++
    alerts += arrival.alerts
  }
  return { window_seconds: windowMs / 1000, event_count: events, alert_count: alerts }
}

export function eventsPerSecond(window: ThroughputWindow | null | undefined): number | null {
  const count = safeCount(window?.event_count)
  if (count === null || !window || !Number.isFinite(window.window_seconds) || window.window_seconds <= 0)
    return null
  return count / window.window_seconds
}

export function formatRate(window: ThroughputWindow | null | undefined, ru = false): string {
  const rate = eventsPerSecond(window)
  return rate === null ? unavailable(ru) : number(rate, ru) + (ru ? ' соб./с' : ' events/s')
}

export function formatWindow(seconds: number | null | undefined, ru = false): string {
  if (!Number.isFinite(seconds) || Number(seconds) <= 0) return unavailable(ru)
  const value = Number(seconds)
  if (value % 3600 === 0) return number(value / 3600, ru) + (ru ? ' ч' : ' h')
  if (value % 60 === 0) return number(value / 60, ru) + (ru ? ' мин' : ' min')
  return number(value, ru) + (ru ? ' с' : ' s')
}

export function formatLatency(milliseconds: number | null | undefined, ru = false): string {
  if (!Number.isFinite(milliseconds) || Number(milliseconds) < 0) return unavailable(ru)
  const value = Number(milliseconds)
  if (value > 0 && value < 1) return ru ? '<1 мс' : '<1 ms'
  if (value < 1000) return number(value, ru) + (ru ? ' мс' : ' ms')
  return number(value / 1000, ru) + (ru ? ' с' : ' s')
}

function instant(value: string | null | undefined): number | null {
  if (!value) return null
  const normalized = value.trim().replace(/(\.\d{3})\d+(?=Z|[+-]\d\d:\d\d$)/, '$1')
  const parsed = Date.parse(normalized)
  return Number.isFinite(parsed) ? parsed : null
}

export function formatTimestamp(value: string | null | undefined, ru = false): string {
  if (instant(value) === null || !value) return unavailable(ru)
  const label = value.trim().replace('T', ' ').replace(/Z$/, ' UTC')
  return ru ? label.replace(/^(\d{4})-(\d{2})-(\d{2}) /, '$3.$2.$1 ') : label
}

export function formatAge(value: string | null | undefined, observedAt: string, ru = false): string {
  const time = instant(value)
  const observed = instant(observedAt)
  if (time === null || observed === null) return unavailable(ru)
  const duration = formatDuration(Math.floor(Math.abs(observed - time) / 1000), ru)
  if (observed < time) return ru ? 'Опережение на ' + duration : duration + ' ahead'
  return duration + (ru ? ' назад' : ' ago')
}

function formatDuration(seconds: number, ru: boolean): string {
  const sec = ru ? ' с' : ' s',
    min = ru ? ' мин' : ' min',
    h = ru ? ' ч' : ' h',
    d = ru ? ' дн.' : ' d'
  const n = (value: number) => number(Math.floor(value), ru)
  if (seconds < 1) return '<1' + sec
  if (seconds < 60) return n(seconds) + sec
  if (seconds < 3600) return n(seconds / 60) + min + ' ' + n(seconds % 60) + sec
  if (seconds < 86400) return n(seconds / 3600) + h + ' ' + n((seconds % 3600) / 60) + min
  return n(seconds / 86400) + d + ' ' + n((seconds % 86400) / 3600) + h
}

const russianStatus = new Map(
  Object.entries({
    live: 'Подключено',
    connecting: 'Подключение',
    reconnecting: 'Повторное подключение',
    unauthorized: 'Доступ отозван',
    online: 'В сети',
    offline: 'Нет связи',
    stale: 'Данные устарели',
    unsupported: 'Не поддерживается',
    expired: 'Срок истёк',
    enrolled: 'Зарегистрировано',
    revoked: 'Доступ отозван',
    connected: 'Подключено',
    delayed: 'С задержкой',
    unavailable: 'Нет данных',
    error: 'Ошибка',
    fixture: 'Тестовый источник',
    empty: 'Пусто',
    observed: 'Есть события',
    checkpointed: 'Позиция сохранена',
    open: 'Открыт',
    investigating: 'Расследование',
    benign: 'Безопасно',
    escalated: 'Передан выше',
    closed: 'Закрыт',
    critical: 'Критический',
    high: 'Высокий',
    medium: 'Средний',
    low: 'Низкий',
    informational: 'Информация',
    unweighted: 'Без веса',
    unknown: 'Неизвестно',
  }),
)

export function humanizeStatus(value: string, ru = false): string {
  if (ru) {
    const translated = russianStatus.get(value.trim())
    if (translated) return translated
  }
  const text = value.trim().replace(/[_-]+/g, ' ')
  return text ? text[0].toUpperCase() + text.slice(1) : unavailable(ru)
}

export function streamMessage(connection: LiveConnection, ru = false) {
  if (connection.message) return connection.message
  const t = (en: string, rus: string) => (ru ? rus : en)
  if (connection.requires_resync)
    return t(
      'This cursor belongs to a different evidence snapshot. Review stored events before resynchronizing future delivery.',
      'Позиция относится к другому набору данных. Проверьте сохранённые события перед возобновлением потока.',
    )
  switch (connection.reason) {
    case 'idle':
      return t(
        'The server stopped sending heartbeats. Resuming after the last confirmed event.',
        'Сервер перестал отвечать. Возобновляем поток после последнего подтверждённого события.',
      )
    case 'network':
      return t('Check the network connection.', 'Проверьте подключение к сети.')
    case 'http':
      return t('The server could not open the stream.', 'Сервер не смог открыть поток.')
    case 'eof':
      return t('The connection ended unexpectedly.', 'Соединение неожиданно закрылось.')
    case 'unavailable':
    case 'server-stop':
      return t(
        'The server closed live delivery. Stored evidence remains available.',
        'Сервер закрыл поток. Сохранённые события доступны для поиска.',
      )
    case 'protocol-error':
      return t(
        'An invalid stream response interrupted delivery.',
        'Поток остановлен из-за некорректного ответа сервера.',
      )
    case 'handler-error':
      return t(
        'An event could not be processed. Review the stored events.',
        'Не удалось обработать событие. Проверьте сохранённые события.',
      )
  }
}

export function streamDescription(
  connection: LiveConnection,
  ru = false,
): { title: string; detail: string } {
  switch (connection.status) {
    case 'live':
      return ru
        ? {
            title: 'Поток подключён',
            detail: 'Здесь появляются новые события после сохранения в этом пространстве.',
          }
        : { title: 'Live', detail: 'Receiving committed events for this workspace.' }
    case 'connecting':
      return ru
        ? { title: 'Подключение', detail: 'Открываем поток событий с проверкой доступа к пространству.' }
        : { title: 'Connecting', detail: 'Opening the authorized workspace event stream.' }
    case 'reconnecting':
      return ru
        ? {
            title: 'Повторное подключение',
            detail: 'Связь прервалась. Пока идёт подключение, сохранённые события доступны для поиска.',
          }
        : {
            title: 'Reconnecting',
            detail:
              'The stream was interrupted. Stored events remain available while the client retries.',
          }
    case 'unauthorized':
      return ru
        ? {
            title: 'Доступ отозван',
            detail: 'Поток остановлен. У этого сеанса больше нет доступа к пространству.',
          }
        : {
            title: 'Access revoked',
            detail: 'Live delivery stopped because this session no longer has workspace access.',
          }
    default:
      return ru
        ? { title: 'Нет связи', detail: 'Поток закрыт. Сохранённые события доступны для поиска.' }
        : {
            title: 'Disconnected',
            detail: 'The live stream is closed. Stored events remain available.',
          }
  }
}

export function statusTone(value: string): 'good' | 'warn' | 'bad' | 'neutral' {
  switch (value) {
    case 'live':
    case 'connected':
    case 'online':
    case 'checkpointed':
      return 'good'
    case 'connecting':
    case 'reconnecting':
    case 'delayed':
    case 'stale':
    case 'observed':
      return 'warn'
    case 'unauthorized':
    case 'error':
    case 'expired':
    case 'revoked':
    case 'offline':
    case 'unavailable':
      return 'bad'
    default:
      return 'neutral'
  }
}

export function severityShare(count: number, total: number): string {
  const usableCount = safeCount(count)
  const usableTotal = safeCount(total)
  if (usableCount === null || usableTotal === null || usableTotal === 0) return '0%'
  return Math.min(100, (usableCount / usableTotal) * 100).toFixed(2) + '%'
}

export function summarizeOperations(snapshot: OperationsSnapshot): OperationsSummary {
  const distribution = snapshot.alert_distribution
  const severityTotal = distribution
    ? distribution.reduce((sum, bucket) => sum + (safeCount(bucket.count) ?? 0), 0)
    : null
  return {
    storedEvents: safeCount(snapshot.health.event_count),
    storedAlerts: safeCount(snapshot.health.alert_count),
    committedBatches: safeCount(snapshot.health.commit_count),
    eventsPerSecond: eventsPerSecond(snapshot.throughput),
    openIncidents: snapshot.incidents ? snapshot.incidents.length : null,
    onlineEndpoints: snapshot.endpoints
      ? snapshot.endpoints.filter((endpoint) => endpoint.status === 'online').length
      : null,
    severityTotal,
  }
}
