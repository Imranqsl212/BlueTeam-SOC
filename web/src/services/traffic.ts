import type { Detail, Source } from './types'

// A dedicated application check cannot measure HTTP traffic. Keep actual
// zeros when an HTTP reader exists, and preserve old retained traffic.
export function missingHTTP(sources: Pick<Source, 'format' | 'status'>[] | undefined, requests: number) {
  return (
    requests === 0 &&
    !(sources || []).some((s) => (s.format === 'nginx' || s.format === 'app') && s.status !== 'revoked')
  )
}

// Keep a whole number of equal-sized source buckets when possible. A chart
// has at most 20 stops and leaves room for 24 px targets and a 3 px gutter.
export function barLimit(width: number, total: number) {
  const limit = Math.min(20, Math.max(1, Math.floor((width + 3) / 27)))
  if (!Number.isFinite(width)) return 20
  if (total <= limit) return limit
  for (let count = limit; count > 1; count--) if (total % count === 0) return count
  return limit
}

type Input = Pick<Detail, 'service' | 'events' | 'truncated'>

function liveWeb(input: Input) {
  return (input.service.sources || []).filter(
    (s) => s.mode === 'live' && s.status !== 'revoked' && (s.format === 'nginx' || s.format === 'app'),
  )
}

export function trafficCoverage(input: Input) {
  if (input.truncated) return 'sample'
  const live = liveWeb(input)
  if (!live.length) return 'stored'
  if (live.some((s) => s.status !== 'healthy' && s.status !== 'quiet')) return 'incomplete'
  if (!live.some((s) => s.accepted > 0)) return 'waiting'
  return 'live'
}

// Totals may include exercise records or a file import. A recent retained row
// from a live reader is sufficient for an observation, never an uptime claim.
export function recentLiveResponse(input: Input) {
  const readers = liveWeb(input).filter(
    (s) => s.accepted > 0 && (s.status === 'healthy' || s.status === 'quiet'),
  )
  return (input.events || []).some((event) => {
    const attrs = event.attrs
    return (
      event.kind === 'http_request' &&
      typeof attrs.status === 'number' &&
      attrs.status >= 200 &&
      attrs.status < 300 &&
      readers.some((reader) => reader.id === attrs.source_id && reader.resource === attrs.resource)
    )
  })
}
