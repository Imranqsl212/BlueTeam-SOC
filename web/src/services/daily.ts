import { httpFormat, trainingSource, type Text } from './model.ts'
import { instant } from './snapshot-time.ts'
import type { Availability, Delivery, Detail, Source } from './types'

// The clock for a poll, the last heartbeat and the ingestion time of an
// actual HTTP request answer different questions. Never substitute one.
export function lastSuccessfulCheck(source: Source, readiness?: Availability) {
  if (source.mode !== 'live' || trainingSource(source.id)) return
  if (source.last_ok_at) return source.last_ok_at
  if (source.format === 'availability' && readiness?.source_id === source.id) return readiness.last_ok_at
}

export function siteRecord(source: Source, events: Detail['events']) {
  if (
    !httpFormat(source.format) ||
    source.mode !== 'live' ||
    source.status === 'revoked' ||
    trainingSource(source.id) ||
    !(source.accepted > 0)
  )
    return
  return events?.find(
    (event) =>
      event.kind === 'http_request' &&
      event.attrs?.source_id === source.id &&
      event.attrs?.resource === source.resource &&
      event.attrs?.reader === source.format + '/1' &&
      instant(event.ingested) !== undefined,
  )
}

// Receipts are paginated by creation, not acceptance. A retry can finish
// after a newer message. Report only the latest valid acceptance on this page.
export function acceptedReceipt(deliveries: Delivery[], test: boolean) {
  let result: Delivery | undefined
  let last: bigint | undefined
  for (const row of deliveries || []) {
    if (row.status !== 'accepted' || !row.receiver) continue
    if (test ? row.kind !== 'test' : row.kind !== 'incident' && row.kind !== 'recovery') continue
    const at = instant(row.accepted_at)
    if (at !== undefined && (last === undefined || at > last)) {
      result = row
      last = at
    }
  }
  return result
}

export function peakErrors(buckets: Detail['buckets']) {
  let highest: Detail['buckets'][number] | undefined
  for (const bucket of buckets || []) {
    if (bucket.errors > 0 && bucket.errors >= (highest?.errors || 0)) highest = bucket
  }
  return highest
}

export function regressionReason(reason: string, t: Text) {
  switch (reason) {
    case 'Review a complete set of linked gateway and application records with both 5xx and 2xx responses on this route.':
      return t(
        reason,
        'Сверьте полный набор связанных записей шлюза и приложения. Для этого маршрута нужны ответы и 5xx, и 2xx.',
      )
    case 'Choose an intact case with paired sign-in refusals.':
      return t(
        reason,
        'Выберите дело с полным набором записей и подтверждёнными на обоих уровнях отказами входа.',
      )
    case 'Review unpaired or unrelated denials before freezing an application filter.':
      return t(
        reason,
        'Перед сохранением фильтра приложения проверьте отказы без пары и отказы по другим маршрутам.',
      )
    case 'A confirmed refusal and an explicit successful sign-in on the same route are required.':
      return t(reason, 'На одном маршруте нужны подтверждённый отказ и явная запись об успешном входе.')
    default:
      return (
        reason ||
        t(
          'This case lacks a supported positive and negative pair.',
          'В деле недостаточно положительных и отрицательных примеров.',
        )
      )
  }
}
