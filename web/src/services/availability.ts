import type { EventRecord } from '../api'
import type { Text } from './model'
import { instant } from './snapshot-time.ts'
import type { Availability, Source } from './types'

type Monitor = Pick<Source, 'id' | 'format' | 'status' | 'mode' | 'checked_at' | 'last_at'> &
  Partial<Pick<Source, 'trusted_request_id'>>
type Registry = { sources: Monitor[]; availability?: Availability }

export type Check = Pick<Availability, 'status' | 'reason'> & {
  source?: Monitor
  reading?: Availability
  lastOK?: string
  expiresIn?: number
}

function validResponse(outcome: unknown, status: unknown, latency: unknown) {
  if (typeof latency !== 'number' || !Number.isInteger(latency) || latency < 0 || latency > 60000)
    return false
  if (outcome === 'timeout' || outcome === 'connection') return status === 0
  if (typeof status !== 'number' || !Number.isInteger(status) || status < 100 || status > 599)
    return false
  if (outcome === 'identity') return true
  if (outcome === 'up') return status === 200 || status === 204
  return outcome === 'http' && status !== 200 && status !== 204
}

export function checkState(service: Registry, to: string): Check | undefined {
  const readers = (service.sources || []).filter((s) => s.format === 'availability')
  const value = service.availability
  if (!readers.length && !value) return
  const active = readers.filter((s) => s.status !== 'revoked')
  if (active.length > 1) return { status: 'unknown', reason: 'configuration' }
  const source = active[0] || readers.find((s) => s.id === value?.source_id) || readers.at(-1)
  if (!source || source.mode !== 'live' || source.trusted_request_id)
    return { status: 'unknown', reason: 'configuration' }
  const snapshot = instant(to)
  const ok = instant(value?.last_ok_at || '')
  const lastOK =
    value?.source_id === source.id && ok !== undefined && snapshot !== undefined && ok <= snapshot
      ? value.last_ok_at
      : undefined
  if (source.status === 'revoked' || source.status === 'paused')
    return { source, status: source.status, reason: '', lastOK }
  if (!value || value.source_id !== source.id || value.interval_seconds !== 30)
    return { source, status: 'unknown', reason: 'configuration' }
  // Resume preserves an earlier success but clears the last attempted check.
  // Keep it as history until the monitor completes a fresh request.
  if (
    value.status === 'waiting' &&
    !value.checked_at &&
    value.failures === 0 &&
    (!value.last_ok_at || lastOK) &&
    source.status === 'waiting' &&
    !source.checked_at
  )
    return { source, status: 'waiting', reason: '', lastOK }
  const checked = instant(value.checked_at)
  const validTimes =
    checked !== undefined &&
    snapshot !== undefined &&
    checked <= snapshot &&
    (!value.last_ok_at || (ok !== undefined && ok <= checked))
  const validSample =
    validTimes &&
    Number.isSafeInteger(value.failures) &&
    value.failures >= 0 &&
    Number.isInteger(value.latency_ms) &&
    value.latency_ms >= 0 &&
    value.latency_ms <= 60000 &&
    Number.isInteger(value.http_status) &&
    (value.http_status === 0 || (value.http_status >= 100 && value.http_status <= 599))
  const unknown = (reason: Availability['reason']): Check => ({
    source,
    status: 'unknown',
    reason,
    reading: validSample ? value : undefined,
    lastOK,
  })
  if (value.status === 'unknown' && value.reason === 'configuration') return unknown('configuration')
  if (value.status === 'unknown' && value.reason === 'stale') return unknown('stale')
  if (
    source.status !== 'healthy' ||
    source.checked_at !== value.checked_at ||
    instant(source.last_at) === undefined
  )
    return unknown('reader')
  if (!validTimes) return unknown('stale')
  const remaining = 75000000000n - (snapshot - checked)
  if (remaining < 0) return unknown('stale')
  if (value.reason === 'identity') return unknown('identity')
  if (value.status === 'unknown') return unknown('reader')
  const up =
    value.status === 'up' &&
    value.reason === '' &&
    value.failures === 0 &&
    value.checked_at === value.last_ok_at
  const down = value.status === 'down' && value.failures > 0 && (ok === undefined || ok < checked)
  if (
    !validSample ||
    (!up && !down) ||
    !validResponse(up ? 'up' : value.reason, value.http_status, value.latency_ms)
  )
    return unknown('reader')
  return {
    source,
    status: value.status,
    reason: value.reason,
    reading: value,
    lastOK,
    expiresIn: Number(remaining / 1000000n) + 1,
  }
}

export function resultName(event: EventRecord, t: Text) {
  const a = event.attrs
  if (
    event.kind === 'availability' &&
    a?.reader === 'availability/1' &&
    a.source_id &&
    a.resource &&
    validResponse(a.outcome, a.status === undefined ? 0 : a.status, a.latency_ms)
  ) {
    switch (a.outcome) {
      case 'up':
        return t('Application ready', 'Приложение готово')
      case 'identity':
        return t('Application identity unconfirmed', 'Метка приложения не подтверждена')
      case 'http':
        return t('Unexpected HTTP status', 'Неожиданный код HTTP')
      case 'connection':
        return t('Connection failed', 'Нет соединения')
      case 'timeout':
        return t('Check timed out', 'Время проверки истекло')
    }
  }
  return t('Readiness unknown', 'Готовность неизвестна')
}
