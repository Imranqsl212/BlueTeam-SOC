import type { State } from '../api'

export type Scope = 'case' | 'test' | 'history'
export type Draft = {
  case_id: string
  scope: Scope
  rule: string
  from?: string
  to?: string
  test_id?: string
}
export type Summary = {
  id: string
  workspace: string
  case_id: string
  scope: Scope
  author: string
  role: State['role']
  service?: string
  environment?: string
  training?: boolean
  checked_at: string
  expires_at: string
  status: 'pass' | 'regression' | 'insufficient_data'
  action: 'inspect' | 'copy' | 'stream' | 'monitor' | 'submit'
  stage: 'checked' | 'pending' | 'rejected' | 'active' | 'superseded'
  coverage?: string
  needs_recheck?: boolean
  reviewer?: string
  through?: number
  destination?: string
}
export type Condition = { field: string; op: string; expected: string; state: string }
export type Change = {
  id: string
  kind: string
  before: Condition[]
  after: Condition[]
  reason: string
}
// Older archived checks stored only the verdict and the two lists of IDs.
export type TestVerdict = {
  id: string
  pass: boolean
  missed: string[]
  unexpected: string[]
  case_id?: string
  route?: string
  status?: Summary['status']
  required?: number
  excluded?: number
  snapshot?: string
  base_digest?: string
  limitations?: string[]
  changes?: Change[]
}
export type Check = Summary & {
  input: Draft
  rule_id?: string
  required_here?: boolean
  active_rule: string
  active_version: string
  high_water: number
  case_version: number
  expectations_digest: string
  positive: string[]
  negative: string[]
  confirmation: string
  tests: TestVerdict[]
  report: {
    status: Summary['status']
    snapshot: string
    base_digest: string
    candidate_digest: string
    engine: string
    mapping: string
    from: string
    to: string
    total: number
    base_matches: number
    candidate_matches: number
    retained: string[]
    added: string[]
    removed: string[]
    missed: string[]
    unexpected: string[]
    limitations: string[]
    changes: Change[]
    buckets: { service: string; hour: string; base: number; candidate: number }[]
  }
}
export type Monitor = {
  title: string
  rule_id?: string
  revision: string
  service: string
  digest: string
  rule: string
  through: number
  matches: number
  reviewer: string
  at: string
  recent: string[]
}

export function scopeDraft(
  caseID: string,
  rule: string,
  scope: Scope,
  testID: string,
  from: string,
  to: string,
): Draft {
  const input: Draft = { case_id: caseID, scope, rule }
  if (scope === 'test') input.test_id = testID
  if (scope === 'history') {
    // datetime-local fields are explicitly labelled UTC. Never apply the host offset.
    if (from) input.from = new Date(from + 'Z').toISOString()
    if (to) input.to = new Date(to + 'Z').toISOString()
    if (input.from && input.to && input.from > input.to) throw Error('range')
  }
  return input
}

export function permits(
  check: Check,
  state: Pick<State, 'actor' | 'role' | 'workspace' | 'profile' | 'can_create'>,
  now: number,
) {
  if (
    check.workspace !== state.workspace ||
    check.needs_recheck ||
    check.required_here !== true ||
    check.status !== 'pass' ||
    check.report.status !== 'pass' ||
    check.report.limitations.length > 0 ||
    check.report.missed.length > 0 ||
    check.report.unexpected.length > 0 ||
    check.tests.some(
      (test) =>
        !test.pass ||
        test.status !== 'pass' ||
        test.limitations?.length !== 0 ||
        test.missed.length > 0 ||
        test.unexpected.length > 0,
    ) ||
    !check.confirmation ||
    !(Date.parse(check.expires_at) > now)
  )
    return false
  if (check.action === 'submit') {
    return (
      state.profile === 'team' &&
      check.role === 'analyst' &&
      ((check.stage === 'checked' && state.role === 'analyst' && check.author === state.actor) ||
        (check.stage === 'pending' && state.role === 'approver' && check.author !== state.actor))
    )
  }
  if (
    state.profile !== 'lite' ||
    check.stage !== 'checked' ||
    state.actor !== check.author ||
    state.role !== check.role
  )
    return false
  if (check.action === 'monitor')
    return !check.training && (state.role === 'local' || state.role === 'admin')
  return (
    (check.action === 'stream' || check.action === 'copy') &&
    state.can_create &&
    (state.role === 'local' || state.role === 'admin')
  )
}

// The top-line comparison uses only this case's expectations (and any
// explicit input labels). Other tests have independent frozen snapshots.
export function inSelectedCase(check: Pick<Check, 'case_id' | 'scope' | 'input'>, test: TestVerdict) {
  if (check.scope === 'test')
    return (
      !!check.input.test_id &&
      test.id === check.input.test_id &&
      (!test.case_id || test.case_id === check.case_id)
    )
  return !!test.case_id && test.case_id === check.case_id
}

export function filterChecks(rows: Summary[], search: string): Summary[] {
  const prefix = search.trim().toLowerCase()
  if (!prefix) return rows
  if (!/^[a-f0-9]{1,24}$/.test(prefix)) return []
  return rows.filter((row) => row.id.startsWith(prefix))
}

export function differences(change: Change) {
  const side = change.kind === 'added' ? change.before : change.after
  return side.filter((p) => p.state !== 'pass')
}

export function utc(value?: string) {
  if (!value || !Number.isFinite(Date.parse(value))) return '—'
  return value
    .replace('T', ' ')
    .replace(/(\.\d{3})\d+Z$/, '$1Z')
    .replace(/(\.000)?Z$/, ' UTC')
}
