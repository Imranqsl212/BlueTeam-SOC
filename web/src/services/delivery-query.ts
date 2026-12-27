import type { Snapshot, QueueSummary, DeliveryQuery } from './types'

export const states = ['all', 'pending', 'paused', 'unavailable', 'failed', 'accepted'] as const
export const latest: DeliveryQuery = { state: 'all', before: [] }

const cursor = /^[a-f0-9]{64}$/

export function deliveryPath(base: string, query: DeliveryQuery) {
  const params = new URLSearchParams()
  if (query.state !== 'all') params.set('state', query.state)
  const before = query.before.at(-1)
  if (before && cursor.test(before)) params.set('before', before)
  return base + (params.size ? '?' + params : '')
}

export function older(query: DeliveryQuery, next?: string): DeliveryQuery | undefined {
  if (next && cursor.test(next) && !query.before.includes(next))
    return { state: query.state, before: [...query.before, next] }
}

export function newer(query: DeliveryQuery): DeliveryQuery | undefined {
  if (query.before.length) return { state: query.state, before: query.before.slice(0, -1) }
}

export function forState(value: string): DeliveryQuery {
  const state = states.find((s) => s === value) || 'all'
  return { state, before: [] }
}

// Older versions expose the same routes, receipts and pending/failed counters
// but no notion of total rows, retained history or delivery filters.
export function hasQueue(data: Snapshot): data is Snapshot & QueueSummary {
  const {
    total,
    matching,
    visible,
    accepted,
    pending,
    failed,
    paused,
    unavailable,
    oldest_pending_seconds,
  } = data
  if (
    total === undefined ||
    matching === undefined ||
    visible === undefined ||
    accepted === undefined ||
    paused === undefined ||
    unavailable === undefined ||
    oldest_pending_seconds === undefined
  )
    return false
  return (
    [
      total,
      matching,
      visible,
      accepted,
      failed,
      pending,
      paused,
      unavailable,
      oldest_pending_seconds,
    ].every((n) => Number.isSafeInteger(n) && n >= 0) &&
    total === accepted + failed + pending &&
    pending >= paused + unavailable &&
    matching <= total &&
    visible <= 100 &&
    visible <= matching &&
    visible === (data.deliveries?.length || 0) &&
    typeof data.oldest_pending_at === 'string' &&
    typeof data.next_before === 'string' &&
    (!data.next_before || cursor.test(data.next_before))
  )
}
