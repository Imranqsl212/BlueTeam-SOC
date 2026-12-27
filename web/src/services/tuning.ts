export type Minimums = { min_denied: number; min_errors: number }
export type Settings = Minimums & {
  revision: string
  changed_at: string
  actor: string
  can_change: boolean
}
export type ComparisonRow = {
  rule: string
  route: string
  training: boolean
  requests: number
  before: boolean
  after: boolean
  reason: string
}
export type Proposal = Minimums & { revision: string }
export type Comparison = Proposal & {
  preview_id: string
  expires_at: string
  observations: number
  truncated: boolean
  rows: ComparisonRow[]
}

export const defaults: Minimums = { min_denied: 4, min_errors: 3 }

export function profileDraft(settings: Proposal) {
  return {
    revision: settings.revision,
    denied: String(settings.min_denied),
    errors: String(settings.min_errors),
  }
}
export type ProfileDraft = ReturnType<typeof profileDraft>

export function validProfile(settings?: Settings): settings is Settings {
  return (
    !!settings &&
    typeof settings.revision === 'string' &&
    !!settings.revision &&
    Number.isSafeInteger(settings.min_denied) &&
    settings.min_denied >= defaults.min_denied &&
    settings.min_denied <= 20 &&
    Number.isSafeInteger(settings.min_errors) &&
    settings.min_errors >= defaults.min_errors &&
    settings.min_errors <= 20
  )
}

export function parseMinimums(draft: ProfileDraft): Minimums | undefined {
  if (![draft.denied, draft.errors].every((v) => /^(?:[1-9]|1\d|20)$/.test(v))) return
  const min_denied = Number(draft.denied)
  const min_errors = Number(draft.errors)
  if (min_denied < defaults.min_denied || min_errors < defaults.min_errors) return
  return { min_denied, min_errors }
}

export function sameMinimums(a: Minimums, b: Minimums) {
  return a.min_denied === b.min_denied && a.min_errors === b.min_errors
}

export function previewRequest(
  settings: Settings,
  draft: ProfileDraft,
  manage: boolean,
): Proposal | undefined {
  if (!manage || !validProfile(settings) || !settings.can_change || settings.revision !== draft.revision)
    return
  const values = parseMinimums(draft)
  if (!values || sameMinimums(settings, values)) return
  return { revision: settings.revision, ...values }
}

export function validComparison(request: Proposal, value?: Comparison): value is Comparison {
  return (
    !!value &&
    !!value.preview_id &&
    typeof value.preview_id === 'string' &&
    value.revision === request.revision &&
    sameMinimums(request, value) &&
    Number.isFinite(Date.parse(value.expires_at)) &&
    Number.isSafeInteger(value.observations) &&
    value.observations >= 0 &&
    typeof value.truncated === 'boolean' &&
    Array.isArray(value.rows) &&
    value.rows.every(
      (row) =>
        !!row &&
        typeof row.rule === 'string' &&
        typeof row.route === 'string' &&
        typeof row.training === 'boolean' &&
        Number.isSafeInteger(row.requests) &&
        row.requests >= 0 &&
        typeof row.before === 'boolean' &&
        typeof row.after === 'boolean' &&
        typeof row.reason === 'string' &&
        (!row.training || row.before === row.after),
    )
  )
}

// A confirmation is good for one reviewed response. Re-validate at the click
// as well as on render because background tabs can defer expiry timers.
export function applyRequest(
  request: Proposal | undefined,
  comparison: Comparison | undefined,
  confirmed: boolean,
  now: number,
) {
  if (
    !confirmed ||
    !request ||
    !validComparison(request, comparison) ||
    !Number.isFinite(now) ||
    now >= Date.parse(comparison.expires_at)
  )
    return
  const { revision, min_denied, min_errors } = request
  return { revision, preview_id: comparison.preview_id, min_denied, min_errors, confirm: true }
}

export function applied(request: Proposal, settings?: Settings): settings is Settings {
  return (
    validProfile(settings) && settings.revision !== request.revision && sameMinimums(settings, request)
  )
}

export function compareRows(rows: ComparisonRow[], training: boolean) {
  const subset = rows.filter((row) => row.training === training)
  const changed = subset.filter((row) => row.before !== row.after)
  const steady = subset.filter((row) => row.before === row.after)
  return {
    matchingBefore: subset.filter((row) => row.before).length,
    matchingAfter: subset.filter((row) => row.after).length,
    changed,
    steady,
  }
}
