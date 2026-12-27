import type { Availability, Delivery, EdgeStats, Service, Source, Traffic } from './types'
import { instant } from './snapshot-time.ts'
export type Gateway = {
  mode: 'observe' | 'active' | 'conflict' | 'unconfirmed' | 'unavailable'
  version: string
  operation_id?: string
  verified: boolean
  started_at?: string
  expires_at?: string
  ended_at?: string
  last_verified_at?: string
  end_reason?: string
  reason?: string
  controls: { login: number; decision: string; orders: number; second: number; second_version: string }
}
export type Proposal = {
  id: string
  revision: string
  case_id: string
  service: string
  environment: string
  route: string
  profile: string
  duration_seconds: number
  policy_version: string
  evidence_version: number
  expires_at: string
  created_at: string
  proposer: string
  approver: string
  reason: string
  approved_at: string
  started_at: string
  ended_at: string
  end_reason: string
  operation_id: string
  status:
    | 'pending'
    | 'applying'
    | 'active'
    | 'rolling_back'
    | 'rolled_back'
    | 'expired'
    | 'cancelled'
    | 'stale'
    | 'conflict'
    | 'unconfirmed'
}
export type Preview = {
  requests: number
  observed: number
  would_limit: number
  enough: boolean
  from: string
  to: string
}
export type Metrics = {
  from: string
  to: string
  requests: number
  passed: number
  limited: number
  success: number
  errors: number
  p95_ms: number
  orders: number
  order_success: number
}
export type Effect = { comparable: boolean; before: Metrics; after: Metrics; reason: string }
export type ActionLog = {
  actor: string
  action: string
  at: string
  case_id: string
  operation_id: string
  version: string
  reason: string
}
export type Protection = {
  available: boolean
  reason: string
  profile: string
  route: string
  duration_seconds: number
  policy: Gateway
  proposal?: Proposal
  history: ActionLog[]
  preview: Preview
  effect: Effect
  can_propose: boolean
  can_approve: boolean
  can_cancel: boolean
  can_rollback: boolean
}
export type ReportOperation = Pick<
  Proposal,
  | 'operation_id'
  | 'case_id'
  | 'route'
  | 'profile'
  | 'proposer'
  | 'created_at'
  | 'approver'
  | 'approved_at'
  | 'status'
  | 'started_at'
  | 'ended_at'
  | 'end_reason'
  | 'duration_seconds'
> & {
  original_version: string
  active_version: string
  last_version: string
  second_version: string
}
export type ReportDelivery = Pick<
  Delivery,
  | 'case_id'
  | 'kind'
  | 'status'
  | 'attempts'
  | 'created_at'
  | 'accepted_at'
  | 'acknowledged_at'
  | 'acknowledged_by'
>
export type Report = {
  edge?: EdgeStats
  workspace: string
  service: string
  environment: string
  generated_at: string
  from: string
  to: string
  traffic: Traffic
  open_cases: number
  availability?: Availability
  sources: Array<
    Pick<Source, 'id' | 'format' | 'status' | 'last_at' | 'checked_at' | 'reason' | 'lag_ms' | 'mode'>
  >
  operation?: ReportOperation
  deliveries?: ReportDelivery[]
  delivery_total?: number
  limitations: string[]
  limitation_codes?: string[]
  incident?: {
    example?: boolean
    id: string
    rule: string
    status: string
    confidence: string
    reason: string
    next: string
    owner: string
    started_at?: string
    updated_at?: string
    route?: string
    severity?: string
    disposition?: string
    version?: number
    evidence_ids: string[]
  }
  history: ActionLog[]
  effect: Effect
}

export type Decision = 'propose' | 'approve' | 'cancel' | 'rollback'
export type Target = Pick<Service, 'id' | 'environment' | 'name'>
export type Mode = Gateway['mode'] | 'restored'

export function validTarget(data: Protection, target: Target, caseID = '') {
  const p = data.proposal
  return (
    !p ||
    (p.service === target.id &&
      p.environment === target.environment &&
      p.profile === data.profile &&
      p.route === data.route &&
      (!caseID || p.case_id === caseID))
  )
}

export function probes(gateway: Gateway) {
  const c = gateway.controls
  if (!c || (!c.login && !c.orders && !c.second)) return 'none'
  if (c.orders !== 200 || c.second !== 200 || !c.second_version) return 'incomplete'
  if (gateway.mode === 'active' && c.login === 429 && c.decision === 'REJECTED') return 'limited'
  if (gateway.mode === 'observe' && c.login === 200 && c.decision === 'REJECTED_DRY_RUN')
    return 'observed'
  return 'incomplete'
}

// A proposal status is a journal record. It cannot stand in for an independent
// reading of the configured version, operation and transition controls.
export function protectionMode(data: Protection, target: Target, caseID = ''): Mode {
  const gateway = data.policy
  const p = data.proposal
  if (gateway?.mode === 'conflict' || p?.status === 'conflict') return 'conflict'
  if (!data.available && !p && (!gateway || gateway.mode === 'unavailable')) return 'unavailable'
  if (!data.available || !gateway?.verified || !gateway.version || !validTarget(data, target, caseID))
    return 'unconfirmed'
  const same = !!p?.operation_id && gateway.operation_id === p.operation_id
  if (gateway.mode === 'active') {
    const start = Date.parse(gateway.started_at || '')
    const expires = Date.parse(gateway.expires_at || '')
    return same &&
      p?.status === 'active' &&
      gateway.version !== p.policy_version &&
      p.duration_seconds > 0 &&
      expires - start === p.duration_seconds * 1000 &&
      probes(gateway) === 'limited'
      ? 'active'
      : 'unconfirmed'
  }
  if (gateway.mode !== 'observe') return 'unconfirmed'
  if (p && ['active', 'applying', 'rolling_back', 'unconfirmed'].includes(p.status)) return 'unconfirmed'
  if (p?.status === 'rolled_back' || (p?.status === 'expired' && !!p.started_at))
    return same &&
      probes(gateway) === 'observed' &&
      Number.isFinite(Date.parse(gateway.ended_at || '')) &&
      ['manual', 'expired'].includes(gateway.end_reason || '')
      ? 'restored'
      : 'unconfirmed'
  return 'observe'
}

export type Confirmation = {
  decision: Decision
  service: string
  environment: string
  caseID: string
  route: string
  profile: string
  seconds: number
  policy: string
  operation: string
  reason: string
  approver: string
  proposer: string
  evidence: number
  expires: string
  body: { case_id: string; policy_version: string } | { id: string; revision: string; confirm: true }
}

export function confirmation(
  decision: Decision,
  data: Protection,
  target: Target,
  caseID: string,
  now: number,
  reason = '',
  evidence = 0,
): Confirmation | undefined {
  if (
    !data.available ||
    !validTarget(data, target, caseID) ||
    !caseID ||
    !data.policy?.version ||
    !data.profile ||
    !data.route ||
    !(data.duration_seconds > 0)
  )
    return
  const mode = protectionMode(data, target, caseID)
  const p = data.proposal
  const base = {
    decision,
    service: target.id,
    environment: target.environment,
    caseID,
    route: data.route,
    profile: data.profile,
    policy: data.policy.version,
    seconds: data.duration_seconds,
  }
  if (decision === 'propose') {
    if (!data.can_propose || !['observe', 'restored'].includes(mode) || p?.status === 'pending') return
    return {
      ...base,
      reason,
      operation: '',
      approver: '',
      proposer: '',
      evidence,
      expires: '',
      body: { case_id: caseID, policy_version: data.policy.version },
    }
  }
  if (!p?.id || !p.revision || p.duration_seconds !== data.duration_seconds) return
  if (decision === 'rollback') {
    if (!data.can_rollback || mode !== 'active') return
  } else {
    if (p.status !== 'pending') return
    if (
      decision === 'approve' &&
      (!data.can_approve ||
        mode !== 'observe' ||
        p.policy_version !== data.policy.version ||
        !(Date.parse(p.expires_at) > now))
    )
      return
    if (decision === 'cancel' && !data.can_cancel) return
  }
  return {
    ...base,
    operation: p.operation_id,
    approver: p.approver,
    proposer: p.proposer,
    reason: p.reason,
    evidence: p.evidence_version,
    expires: p.expires_at,
    body: { id: p.id, revision: p.revision, confirm: true },
  }
}

export function sameConfirmation(a: Confirmation, b?: Confirmation) {
  return !!b && JSON.stringify(a) === JSON.stringify(b)
}

export function share(metrics: Metrics) {
  if (
    !Number.isSafeInteger(metrics?.requests) ||
    metrics.requests <= 0 ||
    !Number.isSafeInteger(metrics.success) ||
    metrics.success < 0 ||
    metrics.success > metrics.requests
  )
    return null
  return metrics.success / metrics.requests
}

export function orderShare(metrics: Metrics) {
  if (
    !Number.isSafeInteger(metrics?.orders) ||
    metrics.orders <= 0 ||
    !Number.isSafeInteger(metrics.order_success) ||
    metrics.order_success < 0 ||
    metrics.order_success > metrics.orders
  )
    return null
  return metrics.order_success / metrics.orders
}

// The gateway measures two adjacent half-open windows. Comparing truncated
// milliseconds can hide a gap or manufacture a length difference.
export function effectDuration(effect: Effect) {
  if (
    effect?.comparable !== true ||
    effect.reason ||
    share(effect.before) === null ||
    share(effect.after) === null
  )
    return
  const from = instant(effect.before.from),
    middle = instant(effect.before.to),
    next = instant(effect.after.from),
    end = instant(effect.after.to)
  if (from === undefined || middle === undefined || next !== middle || end === undefined) return
  const span = middle - from
  if (span !== end - middle || span < 1000000n || span > 60000000000n) return
  return Number(span) / 1000000000
}

export function equivalentWindows(effect: Effect) {
  return effectDuration(effect) !== undefined
}

export function equalSeconds(effect: Effect, ru: boolean) {
  const seconds = effectDuration(effect)
  if (seconds === undefined) return
  return new Intl.NumberFormat(ru ? 'ru-RU' : 'en-US', {
    minimumFractionDigits: 3,
    maximumFractionDigits: 3,
  }).format(seconds)
}

export function effectBounds(metrics: Metrics) {
  const from = instant(metrics?.from),
    to = instant(metrics?.to)
  if (from === undefined || to === undefined || to <= from) return
  return {
    start: new Date(metrics.from).toISOString().slice(11, 23),
    end: new Date(metrics.to).toISOString().slice(11, 23),
    exact: '[' + metrics.from + ', ' + metrics.to + ')',
  }
}
