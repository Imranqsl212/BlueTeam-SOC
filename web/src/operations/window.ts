import { projectEvent, type IngestionHealth, type OperationsEvent } from './model'

// A stored position can exceed Number.MAX_SAFE_INTEGER. Compare row numbers
// exactly and leave validation of the attached evidence digest to the server.
export function cursorPosition(cursor: string): bigint | undefined {
  if (cursor === '0') return 0n
  const match = /^([1-9]\d{0,18})\.[0-9a-f]{64}$/.exec(cursor)
  if (!match) return
  const position = BigInt(match[1])
  return position <= 9223372036854775807n ? position : undefined
}

function position(cursor: string) {
  const n = cursorPosition(cursor)
  if (n === undefined) throw new Error('Invalid workspace cursor.')
  return n
}

export function recentEvents(health: IngestionHealth): OperationsEvent[] {
  const rows = health.recent || []
  if (
    rows.length > 50 ||
    rows.length > health.event_count ||
    new Set(rows.map((row) => row.id)).size !== rows.length
  )
    throw new Error('Inconsistent recent event window.')
  return rows.map((event) => projectEvent(event, health.workspace))
}

// The SSE subscription, initial event list and persisted health summary
// progress independently. A refresh can count events before their frames
// arrive. Those rows must still appear, without incrementing totals again.
export class DeliveryWindow {
  private through: bigint
  private readonly listed: bigint
  private last: string

  constructor(health: IngestionHealth, after: string) {
    this.through = position(health.cursor)
    this.listed = health.recent?.length ? this.through : 0n
    this.last = after
  }

  reconcile(cursor: string) {
    const n = position(cursor)
    if (n < this.through) return false
    this.through = n
    return true
  }

  advance(cursor: string) {
    if (cursor === this.last) return 'duplicate'
    const n = position(cursor)
    if (n <= position(this.last)) throw new Error('Non-increasing workspace cursor.')
    this.last = cursor
    if (n <= this.listed) return 'snapshot'
    if (n <= this.through) return 'counted'
    this.through = n
    return 'new'
  }
}
