import { serviceEventID } from '../serviceLink.ts'
import type { Analysis } from './analysis'
import { instant } from './snapshot-time.ts'

export type Minute = { requests: number; errors: number; p95_ms: number }
export type Comparison = {
  end: string
  previous?: Minute
  current: Minute
  errors_met: boolean
  latency_met: boolean
}
type ObservedRequest = {
  ts: string
  status: number
  latency_ms: number
  proxy_id?: string
  app_id?: string
}
type Deployment = { ts: string; event_id: string }
export type APIProjection = {
  route: string
  partial: boolean
  requests: ObservedRequest[]
  deployments: Deployment[]
  comparison?: Comparison
}
export type Observation = { at: bigint } & (ObservedRequest | Deployment)
export type Observations = {
  rows: Observation[]
  route: string
  partial: boolean
  comparison?: Comparison
}

function latency(value: number) {
  return Number.isFinite(value) && value >= 0 && value <= 86400000
}

function validMinute(m: Minute) {
  return (
    !!m &&
    Number.isSafeInteger(m.requests) &&
    m.requests >= 5 &&
    Number.isSafeInteger(m.errors) &&
    m.errors >= 0 &&
    m.errors <= m.requests &&
    latency(m.p95_ms)
  )
}

// A stored comparison describes the last positive assessment. Its input
// can include more observations than the retained evidence shown below.
function validComparison(c: Comparison) {
  return (
    !!c &&
    instant(c.end) !== undefined &&
    validMinute(c.current) &&
    (c.previous === undefined || validMinute(c.previous)) &&
    typeof c.errors_met === 'boolean' &&
    typeof c.latency_met === 'boolean' &&
    (c.errors_met || c.latency_met) &&
    (!c.latency_met || c.previous !== undefined)
  )
}

// Pass only a validated built-in summary. The optional model answer cannot
// supply chart rows, categories, record links or an alternative comparison.
export function observations(review: Analysis, route: string): Observations | undefined {
  const api = review.api
  if (
    !api ||
    review.provider !== 'built-in' ||
    review.rule !== 'api_errors' ||
    !route ||
    api.route !== route ||
    typeof api.partial !== 'boolean' ||
    !Array.isArray(api.requests) ||
    !Array.isArray(api.deployments) ||
    api.requests.length + api.deployments.length > 256 ||
    (api.comparison === undefined ? !api.partial : !validComparison(api.comparison))
  )
    return
  const records = review.facts.find((f) => f.kind === 'records')
  const errors = review.facts.find((f) => f.kind === 'server_errors')
  const deployments = review.facts.find((f) => f.kind === 'deployments')
  if (!records || (deployments?.count ?? 0) !== api.deployments.length) return
  const available = new Set(records.event_ids)
  const failures = new Set(errors?.event_ids)
  const changes = new Set(deployments?.event_ids)
  const rows: Observation[] = []
  let errorCount = 0
  let last: bigint | undefined
  for (const r of api.requests) {
    const at = instant(r?.ts)
    if (
      !r ||
      at === undefined ||
      (last !== undefined && last > at) ||
      !Number.isInteger(r.status) ||
      r.status < 100 ||
      r.status > 599 ||
      !latency(r.latency_ms) ||
      (!r.proxy_id && !r.app_id) ||
      (!api.partial && (!r.proxy_id || !r.app_id))
    )
      return
    last = at
    const failed = r.status >= 500
    for (const id of [r.proxy_id, r.app_id]) {
      if (id === undefined) continue
      if (typeof id !== 'string' || !serviceEventID.test(id) || !available.delete(id) || changes.has(id))
        return
      if (failures.delete(id) !== failed) return
    }
    if (failed) errorCount++
    const { ts, status, latency_ms, proxy_id, app_id } = r
    rows.push({ at, ts, status, latency_ms, proxy_id, app_id })
  }
  if (errorCount !== (errors?.count ?? 0) || failures.size) return
  last = undefined
  for (const change of api.deployments) {
    const at = instant(change?.ts)
    if (
      !change ||
      at === undefined ||
      (last !== undefined && last > at) ||
      !changes.delete(change.event_id) ||
      !available.delete(change.event_id)
    )
      return
    last = at
    rows.push({ at, ts: change.ts, event_id: change.event_id })
  }
  if (changes.size) return
  if (!api.partial && api.comparison) {
    const { current, previous } = api.comparison
    const end = instant(api.comparison.end)
    if (end === undefined) return
    const minute = 60000000000n
    const matches = (sample: Minute, until: bigint) => {
      const points = rows.filter((r) => 'status' in r && r.at > until - minute && r.at <= until)
      // Cross-check a complete sample against the server's nearest rank.
      // The chart still uses its own maximum, never a sampled percentile.
      const delays = points.flatMap((p) => ('status' in p ? [p.latency_ms] : [])).sort((a, b) => a - b)
      return (
        points.length === sample.requests &&
        points.filter((p) => 'status' in p && p.status >= 500).length === sample.errors &&
        delays[Math.ceil(delays.length * 0.95) - 1] === sample.p95_ms
      )
    }
    if (!matches(current, end) || (previous && !matches(previous, end - minute))) return
  }
  rows.sort((a, b) => (a.at < b.at ? -1 : a.at > b.at ? 1 : 0))
  return { rows, route, partial: api.partial, comparison: api.comparison }
}

const windowNS = 120000000000n
const secondsPerBar = 20
const sliceNS = BigInt(secondsPerBar) * 1000000000n
export type Slice = {
  start: bigint
  end: bigint
  rows: Observation[]
  peak?: number
  errors: number
  deployments: number
}

// The detector uses (start, end]. Never average percentiles, smooth over
// missing intervals, or move an old point into the most recent bucket.
export function slices({ comparison, rows }: Observations): Slice[] {
  if (!comparison || !rows.length) return []
  const end = instant(comparison.end)
  if (end === undefined) return []
  const start = end - windowNS
  const result: Slice[] = Array.from({ length: Number(windowNS / sliceNS) }, (_, i) => ({
    start: start + BigInt(i) * sliceNS,
    end: start + BigInt(i + 1) * sliceNS,
    rows: [],
    errors: 0,
    deployments: 0,
  }))
  for (const row of rows) {
    if (row.at <= start || row.at > end) return []
    const bin = result[Number((row.at - start - 1n) / sliceNS)]
    bin.rows.push(row)
    if ('status' in row) {
      bin.peak = Math.max(bin.peak ?? 0, row.latency_ms)
      if (row.status >= 500) bin.errors++
    } else bin.deployments++
  }
  return result
}

export { preciseUTC } from './snapshot-time.ts'
