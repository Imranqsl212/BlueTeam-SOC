import { instant } from './snapshot-time.ts'
import type { Proposal } from './protection'
import type { Availability, ServiceInput } from './types'

export const handoffScope = 'workspace'
export type ShiftQueue = {
  open: number
  high: number
  unassigned: number
  first_case_id?: string
  pending: number
  failed: number
  unacknowledged: number
  opened: number
  corrected: number
  recovered: number
}

type Latest = Pick<Proposal, 'case_id' | 'created_at' | 'status'> & { training: boolean }
export type ShiftRow = {
  service: string
  environment: string
  owner_set: boolean
  live_readers: number
  responding_readers: number
  readiness: Availability['status'] | ''
  checked_at: string
  cases: ShiftQueue
  training: ShiftQueue
  latest?: Latest
}

export type Shift = {
  workspace: string
  environment: string
  generated_at: string
  from: string
  to: string
  services: ShiftRow[]
}
export type ShiftScope = {
  workspace: string
  environment: string
  minutes: number
  catalog: Pick<ServiceInput, 'id' | 'environment'>[]
}

export function shiftPath(environment: string, minutes: number) {
  const query = new URLSearchParams({ minutes: String(minutes) })
  if (environment) query.set('environment', environment)
  return '/services/workspaces/current/shift?' + query
}

const slug = (s: string) => typeof s === 'string' && /^[a-z][a-z0-9_-]{0,39}$/.test(s)
const reference = (id?: string) => typeof id === 'string' && /^case-[a-f0-9]{24}$/.test(id)
const count = (n: number) => Number.isSafeInteger(n) && n >= 0
const states: Latest['status'][] = [
  'pending',
  'applying',
  'active',
  'rolling_back',
  'rolled_back',
  'expired',
  'cancelled',
  'stale',
  'conflict',
  'unconfirmed',
]
const checks: ShiftRow['readiness'][] = ['', 'waiting', 'up', 'down', 'unknown', 'paused', 'revoked']

// Always rebuild exported data from known scalar fields. The live catalog
// can contain service names, owner aliases and domains that stay on screen.
function queue(value?: ShiftQueue): ShiftQueue | undefined {
  if (!value) return
  const {
    open,
    high,
    unassigned,
    first_case_id,
    pending,
    failed,
    unacknowledged,
    opened,
    corrected,
    recovered,
  } = value
  const counts = {
    open,
    high,
    unassigned,
    pending,
    failed,
    unacknowledged,
    opened,
    corrected,
    recovered,
  }
  if (!Object.values(counts).every(count) || high > open || unassigned > open) return
  if (open === 0) return first_case_id === undefined ? counts : undefined
  if (reference(first_case_id)) return { ...counts, first_case_id }
}

function readRow(value: ShiftRow, generated: bigint): ShiftRow | undefined {
  if (!value) return
  const {
    service,
    environment,
    owner_set,
    responding_readers,
    live_readers,
    readiness,
    checked_at,
    latest,
  } = value
  if (
    !slug(service) ||
    !slug(environment) ||
    typeof owner_set !== 'boolean' ||
    !count(responding_readers) ||
    !count(live_readers) ||
    responding_readers > live_readers ||
    !checks.includes(readiness) ||
    typeof checked_at !== 'string'
  )
    return
  const checked = instant(checked_at)
  if (checked_at && (!readiness || checked === undefined)) return
  if (
    (readiness === 'up' || readiness === 'down') &&
    (checked === undefined || checked > generated || generated - checked > 75000000000n)
  )
    return
  const cases = queue(value.cases),
    training = queue(value.training)
  if (!cases || !training || (cases.first_case_id && cases.first_case_id === training.first_case_id))
    return
  const row: ShiftRow = {
    service,
    environment,
    owner_set,
    live_readers,
    responding_readers,
    readiness,
    checked_at,
    cases,
    training,
  }
  if (latest !== undefined) {
    if (
      !latest ||
      !states.includes(latest.status) ||
      !reference(latest.case_id) ||
      instant(latest.created_at) === undefined ||
      typeof latest.training !== 'boolean' ||
      (latest.training ? cases : training).first_case_id === latest.case_id
    )
      return
    row.latest = {
      case_id: latest.case_id,
      status: latest.status,
      created_at: latest.created_at,
      training: latest.training,
    }
  }
  return row
}

export function checkedShift(reply: Shift | undefined, scope: ShiftScope): Shift | undefined {
  const { workspace, environment, minutes, catalog } = scope
  if (
    !reply ||
    reply.workspace !== workspace ||
    typeof workspace !== 'string' ||
    !workspace.startsWith('svc-') ||
    !slug(workspace.slice(4)) ||
    reply.environment !== environment ||
    (environment !== '' && !slug(environment)) ||
    !Number.isInteger(minutes) ||
    minutes < 1 ||
    minutes > 1440 ||
    !Array.isArray(reply.services) ||
    reply.services.length > 64
  )
    return
  const { generated_at, from, to } = reply
  const at = instant(generated_at),
    start = instant(from),
    end = instant(to)
  if (
    at === undefined ||
    start === undefined ||
    end === undefined ||
    end + 1n !== at ||
    at - start !== BigInt(minutes) * 60000000000n
  )
    return
  const known = catalog.filter((s) => !environment || s.environment === environment)
  const permitted = new Map(known.map((s) => [s.id, s.environment]))
  if (known.length !== permitted.size || permitted.size !== reply.services.length) return
  const services: ShiftRow[] = []
  const references = new Set<string>()
  for (const item of reply.services) {
    const row = readRow(item, at)
    if (!row || permitted.get(row.service) !== row.environment) return
    permitted.delete(row.service)
    const cases = new Set([row.cases.first_case_id, row.training.first_case_id, row.latest?.case_id])
    for (const id of cases) {
      if (!id) continue
      if (references.has(id)) return
      references.add(id)
    }
    services.push(row)
  }
  return { workspace, environment, generated_at, from, to, services }
}

export function hasWork(queue: ShiftQueue) {
  return (
    queue.open > 0 ||
    queue.pending > 0 ||
    queue.failed > 0 ||
    queue.unacknowledged > 0 ||
    queue.opened > 0 ||
    queue.corrected > 0 ||
    queue.recovered > 0
  )
}

// Training and the count of historical transitions never promote an
// operational service. Equal priorities retain the server's service order.
export function orderedServices(report: Shift) {
  return [...report.services].sort(
    (a, b) =>
      b.cases.high - a.cases.high ||
      b.cases.open - a.cases.open ||
      b.cases.failed - a.cases.failed ||
      b.cases.unacknowledged - a.cases.unacknowledged,
  )
}
