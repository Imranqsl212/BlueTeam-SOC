export type EventRecord = {
  id: string
  workspace: string
  source: string
  host: string
  product: string
  user: string
  ts: string
  observed: string
  ingested: string
  original_ts: string
  kind: string
  proc: string
  parent: string
  attrs: Record<string, unknown>
  hash: string
  locator: string
  schema: number
}
export type Alert = {
  weight?: number
  evidence_ids?: string[]
  recommended?: string
  confidence?: string
  id: string
  event_id: string
  rule_id: string
  rule_digest?: string
  revision: string
  reason: string
}
export type Case = {
  id: string
  superseded?: boolean
  workspace: string
  source: string
  host: string
  user: string
  start: string
  end: string
  alerts: Alert[]
  event_ids: string[]
  version: number
  owner: string
  disposition: string
  notes: string[]
}
export type View = {
  events: EventRecord[]
  alerts: Alert[]
  nodes: { id: string; label: string; kind: string; event_id: string }[]
  edges: { from: string; to: string; reason: string; event_id: string }[]
  findings: { claim: string; event_ids: string[] }[]
}
export type Trace = {
  match: boolean
  reason: string
  predicates: {
    field: string
    op: string
    expected: string
    actual: string
    state: string
    matched_index?: number
  }[]
}
export type Evaluation = {
  matches: string[]
  traces: Record<string, Trace>
  digest: string
  engine: string
  mapping: string
  snapshot: string
  at: string
}
export type Preview = {
  base_rule?: string
  base: Evaluation
  candidate: Evaluation
  removed: string[]
  retained: string[]
  added: string[]
}
export type Summary = {
  accepted: number
  duplicates: number
  conflicts: number
  invalid: number
  issues: { line: number; kind: string; message: string }[]
}
export type Test = {
  id: string
  case_id: string
  rule: string
  positive: string[]
  negative: string[]
  snapshot: string
}
export type State = {
  gateway_rule?: string
  team_live?: boolean
  fleet_workspace?: string
  profile: 'lite' | 'team'
  local_model: string
  actor: string
  active_digest: string
  file_initial_digest?: string
  can_create: boolean
  role: 'local' | 'admin' | 'viewer' | 'analyst' | 'approver'
  minutes: number
  workspace: string
  workspaces: string[]
  source: string
  cases: Case[]
  superseded_cases?: Case[]
  count: number
  title: string
  rule_a: string
  rule_b: string
  tests: Test[]
  summary: Summary
}
export type CasePatch = { owner?: string; disposition?: string; note?: string }
export type InvestigationProps = {
  state: State
  current: Case
  view: View
  selected: string
  select: (id: string) => void
  choose: (caseId: string) => void
  compare: () => void
  refresh: () => Promise<Case>
  update: (p: CasePatch) => Promise<void>
  replay: React.ReactNode
  graph: React.ReactNode
  rewound: boolean
}
export type RulesProps = {
  state: State
  current: Case
  view: View
  selected: string
  select: (id: string) => void
  back: () => void
  saved: (t: Test) => void
  revoke: () => void
  done: (workspace: string) => void
}
export type ReplayProps = {
  events: EventRecord[]
  view: View
  until: string
  seek: (until: string) => void
  selected: string
  select: (id: string) => void
}
let token = ''
export function unlock(value: string) {
  token = value
}
export class AccessError extends Error {}

export class APIError extends Error {
  readonly code?: string
  readonly status?: number
  constructor(message: string, code: unknown, status?: number) {
    super(message)
    this.status = status
    if (typeof code === 'string') this.code = code
  }
}
let workspace =
  (globalThis.location?.hash !== '#start' && localStorage.getItem('workspace')) || 'demo-third-export'
export function useWorkspace(id: string) {
  workspace = id
  localStorage.setItem('workspace', id)
}
export function streamHeaders(): Record<string, string> {
  return {
    ...(token ? { Authorization: 'Bearer ' + token } : {}),
    'X-Workspace': workspace,
    Accept: 'text/event-stream',
  }
}
export async function request<T>(
  path: string,
  body?: unknown,
  method = body ? 'POST' : 'GET',
  headers: Record<string, string> = {},
  signal?: AbortSignal,
): Promise<T> {
  const timeout = AbortSignal.timeout(
    (path === '/rule-impact' && method === 'POST') ||
      ['/analyst/run', '/providers/compare'].includes(path)
      ? 45000
      : 20000,
  )
  const res = await fetch('/api/v1' + path, {
    method,
    redirect: 'error',
    signal: signal ? AbortSignal.any([signal, timeout]) : timeout,
    headers: {
      ...headers,
      ...(token ? { Authorization: 'Bearer ' + token } : {}),
      'X-Workspace': workspace,
      'Content-Type': 'application/json',
    },
    body: body ? JSON.stringify(body) : undefined,
  })
  if (res.status === 401 || res.status === 403)
    throw new AccessError('Access required. Check the workspace, token and role.')
  const data = await res.json()
  if (!res.ok) throw new APIError(data.error || 'Request failed', data.code, res.status)
  return data
}
const scope = (id: string) => '/cases/' + encodeURIComponent(id)
export const api = {
  state: () => request<State>('/state'),
  detail: (id: string) =>
    request<{ event: EventRecord; raw: string }>('/events/detail?id=' + encodeURIComponent(id)),
  replay: (id: string, until = '', version?: number) =>
    request<View>(
      scope(id) + '/replay?until=' + encodeURIComponent(until) + (version ? '&version=' + version : ''),
    ),
  patch: (id: string, version: number, patch: CasePatch) =>
    request<Case>(scope(id), { version, ...patch }, 'PATCH'),
  preview: (case_id: string, rule: string) => request<Preview>('/preview', { case_id, rule }),
  saveTest: (case_id: string, rule: string, positive: string[], negative: string[], snapshot: string) =>
    request<Test>('/tests', { case_id, rule, positive, negative, snapshot }),
}
