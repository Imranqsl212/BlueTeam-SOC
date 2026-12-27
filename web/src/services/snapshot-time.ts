import type { Receipt } from './client'

export const browserTime = (): Receipt => ({ wall: Date.now(), tick: performance.now() })

// Keep server timestamps at nanosecond precision. Client wall time
// never supplies a bound for comparing two server observations.
export function instant(ts: string) {
  if (typeof ts !== 'string') return
  const parts = /^(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(?:\.(\d{1,9}))?Z$/.exec(ts)
  if (!parts || ts.startsWith('0001-01-01')) return
  const ms = Date.parse(parts[1] + 'Z')
  if (!Number.isFinite(ms) || new Date(ms).toISOString().slice(0, 19) !== parts[1]) return
  return BigInt(ms) * 1000000n + BigInt((parts[2] || '').padEnd(9, '0'))
}

// Both differences use browser clocks only. Elapsed wall time also covers
// devices where the monotonic timer stops while the device sleeps.
export function checkLifetime(ms: number, received: Receipt, now: Receipt) {
  if (now.wall < received.wall || now.tick < received.tick) return 0
  return Math.max(0, Math.ceil(ms - Math.max(now.wall - received.wall, now.tick - received.tick)))
}

export function preciseUTC(ns: bigint) {
  const ms = ns / 1000000n
  const remainder = ns % 1000000n
  const adjusted = remainder < 0n
  return (
    new Date(Number(adjusted ? ms - 1n : ms)).toISOString().slice(0, -1) +
    (adjusted ? remainder + 1000000n : remainder).toString().padStart(6, '0') +
    'Z'
  )
}

// File records may carry an explicit offset. Validate the original calendar
// time separately, then apply the offset only to whole seconds. A timestamp
// in year one is a valid record even though the server uses a zero-time
// placeholder for missing operational dates.
export function recordInstant(value: unknown) {
  if (typeof value !== 'string' || value.startsWith('0000-')) return
  const parts = /^(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(?:\.(\d{1,9}))?(Z|[+-]\d\d:\d\d)$/.exec(value)
  if (!parts) return
  const local = Date.parse(parts[1] + 'Z')
  if (!Number.isFinite(local) || new Date(local).toISOString().slice(0, 19) !== parts[1]) return
  const ms = parts[3] === 'Z' ? local : Date.parse(parts[1] + parts[3])
  if (!Number.isFinite(ms)) return
  const year = new Date(ms).getUTCFullYear()
  if (year < 1 || year > 9999) return
  return BigInt(ms) * 1000000n + BigInt((parts[2] || '').padEnd(9, '0'))
}
