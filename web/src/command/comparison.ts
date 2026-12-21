import type { Case, Preview, View } from '../api'

const fleet = 'authenticated-endpoint'

export function citations(c: Case) {
  return new Set(c.alerts.flatMap((a) => [a.event_id, ...(a.evidence_ids ?? [])]))
}

function device(id: string) {
  return /^([^:\s]+):[1-9]\d*$/.exec(id)?.[1]
}

// Cases are grouped by one rule revision and one source/host/user scope.
// An alias alone cannot identify an enrollment. Check every reference, even
// supporting observations that precede a temporal rule's trigger window.
function scope(c: Case) {
  const first = c.alerts[0]
  if (
    !c.id ||
    !c.workspace ||
    !c.source ||
    !c.host ||
    typeof c.user !== 'string' ||
    !first?.rule_id ||
    !first.revision
  )
    return null
  const start = Date.parse(c.start)
  const end = c.end == null ? undefined : Date.parse(c.end)
  if (!Number.isFinite(start) || (end !== undefined && (!Number.isFinite(end) || end <= start)))
    return null
  if (c.alerts.some((a) => a.rule_id !== first.rule_id || a.revision !== first.revision || !a.event_id))
    return null
  const cited = citations(c)
  const events = new Set(c.event_ids ?? cited)
  if (c.event_ids && events.size !== c.event_ids.length) return null
  for (const id of cited) if (!id || !events.has(id)) return null
  const enrollment = c.source === fleet ? device(first.event_id) : undefined
  if (c.source === fleet) {
    if (!enrollment) return null
    for (const id of events) if (device(id) !== enrollment) return null
  }
  return { start, end, rule: first.rule_id, revision: first.revision, enrollment }
}

function earlier(current: Case, history: Case[], differentRevision: boolean) {
  const basis = scope(current)
  if (!basis) return []
  const candidates: Case[] = []
  const seen = new Set<string>()
  for (const other of history) {
    if (
      other.id === current.id ||
      other.workspace !== current.workspace ||
      other.source !== current.source ||
      other.host !== current.host ||
      other.user !== current.user ||
      seen.has(other.id)
    )
      continue
    const past = scope(other)
    if (
      !past ||
      past.rule !== basis.rule ||
      past.enrollment !== basis.enrollment ||
      past.start >= basis.start ||
      (past.end !== undefined && past.end > basis.start) ||
      (past.revision !== basis.revision) !== differentRevision
    )
      continue
    seen.add(other.id)
    candidates.push(other)
  }
  return candidates
    .sort((a, b) => Date.parse(b.start) - Date.parse(a.start) || a.id.localeCompare(b.id))
    .slice(0, 5)
}

export function related(current: Case, history: Case[]) {
  return earlier(current, history, false)
}

export function previousRevisions(current: Case, history: Case[]) {
  return earlier(current, history, true)
}

function sameIDs(actual: string[], expected: Set<string>) {
  return (
    actual.length === expected.size &&
    new Set(actual).size === expected.size &&
    actual.every((id) => expected.has(id))
  )
}

// Require the complete case replay, including unchanged alert references.
// Repeated event IDs from a different workspace must never join on ID alone.
function scopedReplay(c: Case, v: View) {
  const basis = scope(c)
  if (
    !basis ||
    basis.end === undefined ||
    !c.event_ids ||
    !sameIDs(
      v.events.map((e) => e.id),
      new Set(c.event_ids),
    )
  )
    return false
  const expected = new Map(c.alerts.map((a) => [a.id, a]))
  if (
    !sameIDs(
      v.alerts.map((a) => a.id),
      new Set(expected.keys()),
    )
  )
    return false
  const triggers = new Set(c.alerts.map((a) => a.event_id))
  for (const a of v.alerts) {
    const old = expected.get(a.id)
    if (
      !old ||
      a.event_id !== old.event_id ||
      a.rule_id !== basis.rule ||
      a.revision !== basis.revision ||
      !sameIDs(a.evidence_ids ?? [], new Set(old.evidence_ids ?? []))
    )
      return false
  }
  const cited = citations(c)
  for (const e of v.events) {
    const at = Date.parse(e.ts)
    if (
      e.workspace !== c.workspace ||
      e.source !== c.source ||
      e.host !== c.host ||
      e.user !== c.user ||
      !e.hash ||
      !e.kind ||
      !Number.isFinite(at) ||
      at >= basis.end ||
      (at < basis.start && (triggers.has(e.id) || !cited.has(e.id)))
    )
      return false
    if (
      c.source === fleet &&
      (e.product !== 'bluesoc-endpoint' || e.attrs?.device_id !== basis.enrollment)
    )
      return false
  }
  return true
}

// Limit comparisons to explicit telemetry fields. Never inspect free-form
// command lines, raw log text, arbitrary attributes or analyst notes here.
const fields = [
  'Image',
  'ParentImage',
  'name',
  'service',
  'change',
  'result',
  'action',
  'protocol',
  'src_ip',
  'dst_ip',
  'dst_port',
  'domain',
  'sha256',
  'collection_profile',
] as const

export type Feature = {
  product: string
  kind: string
  field: string
  value: string | number
  prior: string[]
  current: string[]
}

export function evidenceDiff(current: Case, prior: Case, now: View, then: View) {
  if (!related(current, [prior]).length && !previousRevisions(current, [prior]).length) return null
  if (!scopedReplay(current, now) || !scopedReplay(prior, then)) return null
  const fingerprints = new Map(then.events.map((e) => [e.id, e.hash]))
  if (now.events.some((e) => fingerprints.has(e.id) && fingerprints.get(e.id) !== e.hash)) return null
  const features = new Map<string, Feature>()
  function collect(c: Case, v: View, side: 'prior' | 'current') {
    const cited = citations(c)
    for (const e of v.events) {
      if (!cited.has(e.id)) continue
      const { kind, product } = e
      const record = (field: string, value: unknown) => {
        if (typeof value === 'string') {
          if (!value.trim() || value.length > 256) return
        } else if (typeof value !== 'number' || !Number.isSafeInteger(value)) return
        const key = JSON.stringify([product, kind, field, value])
        let feature = features.get(key)
        if (!feature) {
          feature = { product, kind, field, value, prior: [], current: [] }
          features.set(key, feature)
        }
        feature[side].push(e.id)
      }
      record('kind', kind)
      for (const field of fields)
        if (e.attrs && Object.hasOwn(e.attrs, field)) record('attrs.' + field, e.attrs[field])
    }
  }
  collect(prior, then, 'prior')
  collect(current, now, 'current')
  const facts = [...features.values()]
  return {
    shared: facts.filter((f) => f.prior.length && f.current.length),
    previousOnly: facts.filter((f) => !f.current.length),
    currentOnly: facts.filter((f) => !f.prior.length),
  }
}

// Compare the active Sigma rule and its proposed revision on identical
// evidence. This is separate from observations in different historical windows.
export function revisionDiff(c: Case, p: Preview) {
  const basis = scope(c)
  const { base, candidate } = p
  if (
    !basis ||
    basis.revision !== 'A' ||
    !c.event_ids ||
    !base.snapshot ||
    base.snapshot !== candidate.snapshot ||
    !base.digest ||
    !candidate.digest ||
    base.engine !== candidate.engine ||
    base.mapping !== candidate.mapping
  )
    return null
  const expected = new Set(c.event_ids)
  const triggers = new Set(c.alerts.map((a) => a.event_id))
  if (!sameIDs(base.matches, triggers)) return null
  for (const run of [base, candidate]) {
    if (!sameIDs(Object.keys(run.traces), expected)) return null
    const matches = new Set(c.event_ids.filter((id) => run.traces[id].match))
    if (!sameIDs(run.matches, matches)) return null
  }
  const proposed = new Set(candidate.matches)
  const added = c.event_ids.filter((id) => !triggers.has(id) && proposed.has(id))
  const retained = c.event_ids.filter((id) => triggers.has(id) && proposed.has(id))
  const removed = c.event_ids.filter((id) => triggers.has(id) && !proposed.has(id))
  if (
    !sameIDs(p.added, new Set(added)) ||
    !sameIDs(p.retained, new Set(retained)) ||
    !sameIDs(p.removed, new Set(removed))
  )
    return null
  const changedFields = new Set<string>()
  for (const id of [...added, ...removed]) {
    const before = base.traces[id].predicates ?? []
    const after = candidate.traces[id].predicates ?? []
    for (const [rows, other] of [
      [before, after],
      [after, before],
    ]) {
      for (const pred of rows) {
        if (
          !other.some(
            (q) =>
              pred.field === q.field &&
              pred.op === q.op &&
              pred.expected === q.expected &&
              pred.state === q.state,
          )
        )
          changedFields.add(pred.field)
      }
    }
  }
  return {
    before: base.digest,
    after: candidate.digest,
    added,
    retained,
    removed,
    changedFields: [...changedFields],
  }
}
