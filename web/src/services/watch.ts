import type { Detail, Query, Range } from './types'
import { servicePath } from './model.ts'

export type WindowHint = Range & { revision: string }
const revision = /^[0-9a-f]{64}$/
const utc = /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d{1,9})?Z$/

export function canWatch(detail?: Pick<Detail, 'revision'>) {
  return typeof detail?.revision === 'string' && revision.test(detail.revision)
}

export function detailDelay(detail?: Detail) {
  return canWatch(detail) ? 12000 : 3000
}

export function isFrozen(query: Query) {
  return !!(query.frozen || query.focused || query.cursors?.length || query.filters.to)
}

export function changesPath(service: string, minutes: number, since?: string) {
  const args = new URLSearchParams({ minutes: String(minutes) })
  if (since && revision.test(since)) args.set('since', since)
  return servicePath(service) + '/changes?' + args
}

// Keep the inclusive server timestamps verbatim, including nanoseconds.
// The client wall clock is never a bound for a service query.
export function currentWindow(value?: WindowHint): value is WindowHint {
  return (
    !!value &&
    canWatch(value) &&
    utc.test(value.from) &&
    utc.test(value.to) &&
    Date.parse(value.from) < Date.parse(value.to)
  )
}

// The last long-poll result can be newer than the detail card. Prefer its
// complete interval after a failed wait. A millisecond parse would discard
// valid differences at the inclusive upper boundary.
export function recentRange(detail: Range, known?: Range): Range {
  function order(value: string) {
    if (!utc.test(value) || !Number.isFinite(Date.parse(value))) return ''
    const [seconds, nanos = ''] = value.slice(0, -1).split('.')
    return seconds + nanos.padEnd(9, '0')
  }
  return known && order(known.to) > order(detail.to) ? known : detail
}
