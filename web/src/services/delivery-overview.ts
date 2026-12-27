import { acceptedReceipt } from './daily.ts'
import { hasQueue } from './delivery-query.ts'
import { instant } from './snapshot-time.ts'
import type { Delivery, DeliveryState, Snapshot } from './types'

type Routing = 'off' | 'unconfigured'
type Attention = Exclude<DeliveryState, 'all' | 'accepted'>
type Summary = {
  state: Attention | 'accepted' | 'older' | 'unconfirmed' | Routing
  row?: Delivery
  filter: DeliveryState
  routing?: Routing
  seconds?: number
}

function pending(row: Delivery) {
  return row.status === 'queued' || row.status === 'retrying'
}

const matches: Record<Attention, (row: Delivery) => boolean> = {
  unavailable: (row) =>
    pending(row) &&
    ['receiver_busy', 'receiver_unavailable', 'receiver_storage_unavailable'].includes(row.reason),
  paused: (row) => pending(row) && row.reason === 'paused',
  pending: (row) => pending(row) || row.status === 'sending',
  failed: (row) => row.status === 'failed',
}

// Counts cover the whole history, the rows only its newest page. Link a
// visible receipt through the unfiltered list so a retry can change state
// between the summary and the click without hiding the selected ID.
export function deliveryOverview(data: Snapshot, from: string): Summary {
  const rows = data.deliveries || []
  const active = new Set(data.routes?.filter((r) => r.enabled).map((r) => r.receiver))
  const routing = active.size ? undefined : data.routes?.length ? 'off' : 'unconfigured'
  const queue = hasQueue(data) ? data : undefined
  for (const state of ['unavailable', 'paused', 'pending', 'failed'] as const) {
    const row = rows.find(matches[state])
    const count = state === 'pending' || state === 'failed' ? data[state] : queue?.[state]
    if (!row && !count) continue
    return {
      state,
      row,
      routing,
      filter: row?.id || !queue ? 'all' : state,
      seconds: queue?.pending ? queue.oldest_pending_seconds : undefined,
    }
  }
  if (routing) return { state: routing, filter: 'all' }
  // A test works even with incident routing switched off. A timestamped
  // incident receipt is historical evidence, never a probe of current health.
  const row = acceptedReceipt(
    rows.filter((r) => active.has(r.receiver)),
    false,
  )
  const at = row && instant(row.accepted_at)
  const start = instant(from)
  if (at === undefined || start === undefined) return { state: 'unconfirmed', filter: 'all' }
  return { state: at < start ? 'older' : 'accepted', row, filter: 'all' }
}
