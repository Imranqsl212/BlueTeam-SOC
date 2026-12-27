import type { Case, EventRecord } from '../api'
export type ServiceInput = {
  id: string
  name: string
  environment: string
  domain: string
  owner: string
  routes: string[]
} // canonical route template list (lab ['/','/api/login','/api/orders']); owner alias, no email.
export type SourceInput = {
  id: string
  format: 'nginx' | 'app' | 'linux' | 'docker' | 'cloudtrail' | 'cloudflare' | 'availability'
  mode: 'live' | 'import'
  resource: string
  trusted_request_id: boolean
}
export type Source = SourceInput & {
  file_label?: string
  file_observed_at?: string
  file_integrity?: 'match' | 'different' | 'unavailable'
  status:
    | 'waiting'
    | 'healthy'
    | 'quiet'
    | 'delayed'
    | 'offline'
    | 'paused'
    | 'revoked'
    | 'imported'
    | 'error'
  checked_at: string
  last_ok_at?: string
  heartbeat_at?: string
  first_at: string
  last_at: string
  lag_ms: number
  accepted: number
  duplicates: number
  invalid: number
  conflicts: number
  reason: string
  version: string
}
export type Availability = {
  source_id: string
  status: 'waiting' | 'up' | 'down' | 'unknown' | 'paused' | 'revoked'
  reason: '' | 'http' | 'timeout' | 'connection' | 'identity' | 'stale' | 'reader' | 'configuration'
  checked_at: string
  last_ok_at: string
  http_status: number
  latency_ms: number
  failures: number
  interval_seconds: 30
}
export type Service = ServiceInput & {
  availability?: Availability
  created_at: string
  sources: Source[]
  status: string
  open_cases: number
  gateway: string
  last_at: string
}
export type Catalog = {
  enabled: boolean
  atomic_connect?: boolean
  can_create: boolean
  workspaces: string[]
  services: Service[]
  connectors: Array<{
    service: string
    environment: string
    source: string
    format: string
    resource: string
    lab: boolean
    via?: 'fleet' | 'local-check'
    file_label?: string
  }>
  capabilities: Capabilities
}
export type Capabilities = {
  manage: boolean
  propose: boolean
  approve: boolean
  notify: boolean
  lab: boolean
}
export type Traffic = {
  requests: number
  paired: number
  ambiguous: number
  success: number
  denied: number
  limited: number
  errors: number
  p95_ms: number
  by_method: Record<string, number>
  by_status: Record<string, number>
  by_route: Record<string, number>
  by_decision?: Record<string, number>
  training_requests?: number
}
export type Incident = {
  id: string
  service: string
  rule: string
  route: string
  severity: 'high' | 'medium' | 'low'
  confidence: string
  status: 'open' | 'recovered' | 'closed' | 'superseded'
  reason: string
  next: string
  count: number
  truncated?: boolean
  example?: boolean
  minimum?: number
  rule_profile?: string
  subject?: string
  started_at: string
  updated_at: string
  evidence_at?: string
  case: Case
}
export type EdgeStats = {
  decisions: number
  by_action: Record<string, number>
  by_source: Record<string, number>
}

export type Detail = {
  edge?: EdgeStats
  revision?: string
  service: Service
  capabilities: Capabilities
  traffic: Traffic
  buckets: Array<{ from: string; to: string; requests: number; errors: number; limited: number }>
  events: EventRecord[]
  cases: Incident[]
  from: string
  to: string
  truncated: boolean
}
export type Related = { case_ids: string[]; total: number }
export type Page = { related?: Related; events: EventRecord[]; next?: string; truncated: boolean }

export type Format = SourceInput['format']
export type Connector = Catalog['connectors'][number]
export type Section =
  | 'overview'
  | 'logs'
  | 'infrastructure'
  | 'incidents'
  | 'notifications'
  | 'protection'
  | 'reports'
export type Props = {
  state: import('../api').State
  onAccessRevoked: () => void
  onRefresh: (state: import('../api').State) => void
  onCaseSaved?: (fresh: import('../api').State, edited: Case) => void
  open: (incident: Case, focus?: string, destination?: 'Cases' | 'Rules') => void
  enterWorkspace: (workspace: string) => void
  go: (name: string) => void
}
export type Filters = Partial<
  Record<
    | 'from'
    | 'to'
    | 'route'
    | 'status'
    | 'process'
    | 'request_id'
    | 'source_id'
    | 'kind'
    | 'method'
    | 'auth'
    | 'decision'
    | 'action'
    | 'edge_source'
    | 'container_ref'
    | 'actor_ref'
    | 'resource_ref'
    | 'region',
    string
  >
>
export type Range = Pick<Detail, 'from' | 'to'>
export type Query = {
  filters: Filters
  frozen?: Range
  cursors?: string[]
  focused?: string
  related?: CaseQuery
}
export type Search = { name: string; filters: Filters }
export type View = {
  selected: string
  environment: string
  minutes: number
  section: Section
  query: Query
  deliveryQuery?: DeliveryQuery
  caseQuery?: CaseQuery
  incident?: string
  protectionCase?: string
  reportCase?: string
}

export type Route = {
  receiver: string
  channel: 'webhook'
  min_severity: Incident['severity']
  enabled: boolean
}
export type Delivery = {
  id: string
  receiver: string
  kind: 'incident' | 'recovery' | 'test'
  case_id: string
  rule: string
  route: string
  severity: Incident['severity']
  status: 'queued' | 'retrying' | 'sending' | 'accepted' | 'failed'
  attempts: number
  retryable?: boolean
  retry_count?: number
  reason: string
  created_at: string
  next_at: string
  accepted_at: string
  acknowledged_at: string
  acknowledged_by: string
}
export type CaseQuery = {
  state: 'all' | 'open'
  scope: 'all' | 'service' | 'training'
  cursors: string[]
}
export type CasePage = { cases: Incident[]; next?: string; total: number }
export type DeliveryState = 'all' | 'pending' | 'paused' | 'unavailable' | 'failed' | 'accepted'
export type DeliveryQuery = { state: DeliveryState; before: string[] }
export type QueueSummary = {
  total: number
  matching: number
  visible: number
  paused: number
  unavailable: number
  accepted: number
  oldest_pending_at: string
  oldest_pending_seconds: number
  next_before: string
}
export type Snapshot = Partial<QueueSummary> & {
  routes: Route[]
  deliveries: Delivery[]
  pending: number
  failed: number
  dropped: number
}
