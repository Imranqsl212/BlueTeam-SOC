import type { State } from '../api'

export const periods = [0, 1, 24, 168, 720, 2160] as const
export type Hours = (typeof periods)[number]
export type StorageScope = Pick<State, 'workspace' | 'profile' | 'role'> & { service: string }
export type Usage = {
  workspace: string
  service: string
  profile: 'lite' | 'team'
  manage: boolean
  records: number
  bytes: number
  workspace_records: number
  workspace_bytes: number
  max_records: number
  max_bytes: number
  disk: 'ok' | 'reserve' | 'unavailable'
  reserve_bytes: number
  hours: Hours
  protected: number
  eligible: number
  oldest_at: string
  last_sweep_at: string
  expired: number
  workspace_expired: number
  max_expired: number
  paused: '' | 'receipts_full' | 'disk' | 'storage' | 'profile'
}
export type RetentionPreview = {
  workspace: string
  service: string
  hours: Hours
  preview_id: string
  expires_at: string
  cutoff: string
  eligible: number
  eligible_bytes: number
  protected: number
  batch_limit: number
}

export function selectedPeriod(input: string) {
  return periods.find((value) => String(value) === input)
}

function count(n: number) {
  return Number.isSafeInteger(n) && n >= 0
}
function instant(ts: string) {
  return (
    typeof ts === 'string' &&
    /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d{1,9})?Z$/.test(ts) &&
    Number.isFinite(Date.parse(ts)) &&
    new Date(ts).toISOString().slice(0, 19) === ts.slice(0, 19)
  )
}

export function scopedUsage(data: Usage | undefined, scope: StorageScope): data is Usage {
  return (
    !!data &&
    data.workspace === scope.workspace &&
    data.profile === scope.profile &&
    data.service === scope.service &&
    typeof data.manage === 'boolean' &&
    periods.includes(data.hours) &&
    ['ok', 'reserve', 'unavailable'].includes(data.disk) &&
    ['', 'receipts_full', 'disk', 'storage', 'profile'].includes(data.paused) &&
    [
      data.records,
      data.bytes,
      data.workspace_records,
      data.workspace_bytes,
      data.max_records,
      data.max_bytes,
      data.reserve_bytes,
      data.protected,
      data.eligible,
      data.expired,
      data.workspace_expired,
      data.max_expired,
    ].every(count) &&
    data.max_records > 0 &&
    data.max_bytes > 0 &&
    data.max_expired > 0 &&
    data.protected + data.eligible <= data.records &&
    (data.hours !== 0 || data.eligible === 0) &&
    data.workspace_records >= data.records &&
    data.bytes >= data.records &&
    data.workspace_bytes >= data.workspace_records &&
    data.workspace_bytes >= data.bytes &&
    data.workspace_expired >= data.expired &&
    (data.records === 0 ? data.oldest_at === '' : instant(data.oldest_at)) &&
    (data.last_sweep_at === '' || instant(data.last_sweep_at))
  )
}

export function canSetRetention(data: Usage, scope: StorageScope) {
  return (
    scopedUsage(data, scope) &&
    data.manage === true &&
    data.profile === 'lite' &&
    (scope.role === 'local' || scope.role === 'admin')
  )
}

// The server gates both preview and application of a nonzero period.
// A current operator can still disable a policy after pressure or a role change.
export function canEnable(data: Usage) {
  return data.paused === '' && data.disk === 'ok' && data.workspace_expired < data.max_expired
}

export function mayApply(data: Usage, hours: Hours) {
  return periods.includes(hours) && hours !== data.hours && (hours === 0 || canEnable(data))
}

export function validPreview(
  plan: RetentionPreview | undefined,
  data: Usage,
  hours: Hours,
): plan is RetentionPreview {
  return (
    !!plan &&
    periods.includes(hours) &&
    plan.workspace === data.workspace &&
    plan.service === data.service &&
    plan.hours === hours &&
    typeof plan.preview_id === 'string' &&
    /^[a-f0-9]{64}$/.test(plan.preview_id) &&
    instant(plan.expires_at) &&
    [plan.eligible, plan.eligible_bytes, plan.protected, plan.batch_limit].every(count) &&
    (plan.eligible === 0 ? plan.eligible_bytes === 0 : plan.eligible_bytes >= plan.eligible) &&
    (hours === 0
      ? plan.cutoff === '' && plan.eligible === 0 && plan.eligible_bytes === 0
      : instant(plan.cutoff) &&
        Date.parse(plan.cutoff) < Date.parse(plan.expires_at) &&
        plan.batch_limit > 0)
  )
}

// Even when the UI has disabled the button, check the exact reviewed
// service, policy, grant and expiry again immediately before submission.
export function retentionRequest(
  scope: StorageScope,
  data: Usage,
  plan: RetentionPreview | undefined,
  hours: Hours,
  consent: boolean,
  now = Date.now(),
) {
  if (
    consent !== true ||
    !Number.isFinite(now) ||
    !canSetRetention(data, scope) ||
    !mayApply(data, hours) ||
    !validPreview(plan, data, hours) ||
    !(now < Date.parse(plan.expires_at))
  )
    return
  return { preview_id: plan.preview_id, hours, confirm: true }
}

export function periodLabel(hours: Hours, ru: boolean) {
  const names: Record<Hours, [string, string]> = {
    0: ['Off', 'Выключено'],
    1: ['1 hour', '1 час'],
    24: ['1 day', '1 день'],
    168: ['7 days', '7 дней'],
    720: ['30 days', '30 дней'],
    2160: ['90 days', '90 дней'],
  }
  return names[hours][ru ? 1 : 0]
}

export function storageSize(bytes: number, ru: boolean) {
  const number = new Intl.NumberFormat(ru ? 'ru-RU' : 'en-US')
  const mib = 1024 * 1024
  if (bytes >= mib && bytes % mib === 0) return number.format(bytes / mib) + (ru ? ' МиБ' : ' MiB')
  if (bytes >= 1024 && bytes % 1024 === 0) return number.format(bytes / 1024) + (ru ? ' КиБ' : ' KiB')
  return number.format(bytes) + (ru ? ' Б' : ' B')
}
