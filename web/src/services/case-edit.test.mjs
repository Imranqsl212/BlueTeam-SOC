import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  beginEdit,
  currentCase,
  editable,
  matchesCase,
  prepareEdit,
  recordedEdit,
  reviewDraft,
  sameSession,
} from './case-edit.ts'
import { timeline } from './case-timeline.ts'
import { reportNotes, reportScope } from './report-model.ts'

const workspace = 'svc-ops'
const session = { workspace, actor: 'operator', role: 'admin', profile: 'team' }
const id = 'case-' + 'a'.repeat(24)
const base = {
  id,
  workspace,
  host: 'store',
  source: 'service-journal',
  version: 7,
  disposition: 'open',
  owner: 'duty',
  notes: ['Reviewed the two samples.'],
  event_ids: ['record-1', 'record-2'],
}
const resolution = { owner: 'weekend', disposition: 'closed', note: 'Approved downtime confirmed.' }
const saved = {
  ...base,
  version: 8,
  disposition: 'closed',
  owner: 'weekend',
  notes: [...base.notes, resolution.note],
}
const started = '2026-02-01T10:00:00Z'
const sampled = '2026-02-01T10:00:00.000000009Z'
const changed = '2026-02-01T10:00:00.000000011Z'
const confirmed = '2026-02-01T10:00:00.000000038Z'
const issue = {
  id,
  service: 'store',
  status: 'open',
  started_at: started,
  evidence_at: sampled,
  updated_at: changed,
  case: base,
  rule: 'auth_denials',
}
const subject = {
  id,
  version: 7,
  started_at: started,
  updated_at: changed,
  rule: issue.rule,
  status: issue.status,
  disposition: base.disposition,
  evidence_ids: base.event_ids,
}
const receipt = {
  case_id: id,
  kind: 'incident',
  status: 'accepted',
  attempts: 1,
  created_at: '2026-02-01T10:00:00.000000031Z',
  accepted_at: '2026-02-01T10:00:00.000000032Z',
  acknowledged_at: confirmed,
  acknowledged_by: 'operator',
}
const entry = { case_id: id, action: 'opened', at: changed, actor: 'service-rules' }
const report = {
  workspace,
  service: 'store',
  environment: 'production',
  generated_at: confirmed,
  incident: subject,
  history: [entry],
  deliveries: [receipt],
  delivery_total: 1,
}
const assemble = (input, incident = issue) => timeline(input, incident, workspace, 'store', 'production')

test('service case editing requires the current tenant, role, live revision and host', () => {
  for (const role of ['local', 'admin', 'analyst'])
    assert.ok(editable({ ...session, role }, 'store', issue))
  for (const role of ['viewer', 'approver', '', undefined, 'unknown'])
    assert.ok(!editable({ ...session, role }, 'store', issue))
  assert.ok(!editable(session, 'api', issue))
  assert.ok(!editable(session, 'store', { ...issue, status: 'superseded' }))
  for (const change of [
    { workspace: 'svc-new' },
    { host: 'shop' },
    { superseded: true },
    { version: 0 },
    { id: 'other' },
  ])
    assert.ok(!editable(session, 'store', { ...issue, case: { ...base, ...change } }))
  assert.ok(sameSession(session, { ...session, cases: [saved] }))
  for (const change of [
    { workspace: 'svc-site' },
    { profile: 'lite' },
    { actor: 'another' },
    { role: 'viewer' },
  ])
    assert.ok(!sameSession(session, { ...session, ...change }))
})

test('the draft sends changed fields only and reopening is a reviewable decision', () => {
  const draft = beginEdit(base)
  assert.equal(prepareEdit(draft).patch, undefined)
  assert.equal(prepareEdit({ ...draft, note: '   ', owner: ' duty ' }).patch, undefined)
  assert.deepEqual(prepareEdit({ ...draft, owner: '  ' }).patch, { owner: '' })
  assert.deepEqual(prepareEdit({ ...draft, note: '  Manual review. \n' }).patch, {
    note: 'Manual review.',
  })
  assert.deepEqual(prepareEdit({ ...draft, ...resolution }).patch, resolution)
  assert.equal(prepareEdit({ ...draft, disposition: 'automatic' }).patch, undefined)
  for (const disposition of ['closed', 'benign'])
    assert.deepEqual(prepareEdit(beginEdit({ ...saved, disposition }, true)).patch, {
      disposition: 'open',
    })
  assert.equal(prepareEdit(beginEdit({ ...base, disposition: 'investigating' }, true)).patch, undefined)
})

test('UTF-8 limits, NUL and note capacity apply before submitting changes', () => {
  const draft = beginEdit(base)
  const update = (input) => prepareEdit({ ...draft, ...input })
  assert.ok(update({ owner: 'д'.repeat(64), note: '✉'.repeat(1365) + '!' }).patch)
  for (const invalid of [
    { owner: 'д'.repeat(65) },
    { owner: 'x\0x' },
    { note: 'x\0x' },
    { note: '📌'.repeat(1025) },
  ])
    assert.equal(update(invalid).patch, undefined)
  const full = { ...base, notes: Array(100).fill('Review') }
  assert.equal(update({ base: full, note: 'New note' }).patch, undefined)
  assert.deepEqual(update({ base: full, owner: 'owner' }).patch, { owner: 'owner' })
})

test('PATCH must return the exact revision, notes and ordered evidence, without overwriting later work', () => {
  assert.ok(recordedEdit(base, resolution, saved))
  for (const change of [
    { version: 7 },
    { version: 9 },
    { workspace: 'svc-alt' },
    { host: 'proxy' },
    { id: 'new' },
    { source: 'exercise' },
    { owner: 'other' },
    { disposition: 'open' },
    { notes: base.notes },
    { notes: [resolution.note] },
    { event_ids: [...base.event_ids].reverse() },
    { superseded: true },
  ])
    assert.ok(!recordedEdit(base, resolution, { ...saved, ...change }))
  assert.ok(!matchesCase(base, saved))
  const fresh = { ...session, cases: [saved] }
  assert.equal(currentCase(fresh, saved), saved)
  const later = { ...saved, version: 9, owner: 'next' }
  assert.equal(currentCase({ ...session, cases: [later] }, saved), later)
  for (const cases of [
    [],
    [base],
    [{ ...saved, owner: 'other' }],
    [{ ...saved, workspace: 'svc-foreign' }],
    [{ ...later, superseded: true }],
  ])
    assert.equal(currentCase({ ...session, cases }, saved), undefined)
  assert.equal(currentCase({ ...fresh, workspace: 'svc-alt' }, saved), undefined)
})

test('review after a lost response resets stale decisions and avoids duplicating an appended note', () => {
  const draft = { ...beginEdit(base), ...resolution }
  const reloaded = reviewDraft(draft, { ...saved, notes: base.notes })
  assert.equal(reloaded.draft.note, draft.note)
  assert.equal(reloaded.present, false)
  const already = reviewDraft(draft, saved)
  assert.equal(already.present, true)
  assert.equal(prepareEdit(already.draft).patch, undefined)
  const another = reviewDraft(draft, { ...saved, owner: 'someone', disposition: 'open' })
  assert.equal(another.draft.owner, 'someone')
  assert.equal(another.draft.disposition, 'open')
  for (const change of [{ version: 6 }, { host: 'api' }, { workspace: 'svc-lab' }, { superseded: true }])
    assert.equal(reviewDraft(draft, { ...saved, ...change }), undefined)
})

test('chronology sorts nanosecond timestamps and separates receipt from human acknowledgement', () => {
  const rows = assemble(report)
  assert.deepEqual(
    rows.map((x) => x.kind),
    ['acknowledged', 'accepted', 'queued', 'action', 'evidence', 'signal'],
  )
  assert.equal(rows[3].entry, entry)
  assert.equal(rows[0].receipt, receipt)
  const withoutAck = { ...receipt, acknowledged_at: '', acknowledged_by: '' }
  const pending = { ...withoutAck, status: 'queued', accepted_at: '' }
  const cases = assemble({
    ...report,
    deliveries: [withoutAck, pending],
    delivery_total: 2,
    history: [],
  })
  assert.deepEqual(
    cases.map((x) => x.kind),
    ['accepted', 'queued', 'queued', 'assessment', 'evidence', 'signal'],
  )
  assert.deepEqual(
    assemble(
      { ...report, history: [], deliveries: [], delivery_total: 0 },
      { ...issue, evidence_at: started },
    ).map((x) => x.kind),
    ['assessment', 'signal'],
  )
})

test('a mismatched case, report entry, receipt or revision cannot decorate another case', () => {
  const other = 'case-' + 'e'.repeat(24)
  for (const invalid of [
    { workspace: 'svc-other' },
    { service: 'other' },
    { environment: 'test' },
    { generated_at: '' },
    { history: [{ ...entry, case_id: other }] },
    { operation: { case_id: other } },
    { history: [{ ...entry, at: 'x' }] },
    { deliveries: [{ ...receipt, case_id: other }] },
    { deliveries: [{ ...receipt, kind: 'test' }] },
    { deliveries: [{ ...receipt, accepted_at: '' }] },
    { deliveries: [{ ...receipt, status: 'failed' }] },
  ])
    assert.equal(assemble({ ...report, ...invalid }), undefined)
  for (const invalid of [
    { id: other },
    { version: 8 },
    { status: 'closed' },
    { disposition: 'closed' },
    { started_at: changed },
    { updated_at: started },
    { rule: 'other' },
    { evidence_ids: ['another'] },
  ])
    assert.equal(assemble({ ...report, incident: { ...subject, ...invalid } }), undefined)
})

test('receipt totals describe retained incident and recovery records before truncation', () => {
  const page = { ...report, deliveries: Array(100).fill(receipt), delivery_total: 145 }
  assert.ok(reportScope(page, workspace, 'store', 'production', id))
  assert.ok(reportScope({ ...page, delivery_total: undefined }, workspace, 'store', 'production', id))
  for (const delivery_total of [-1, 99, 100.5, '145'])
    assert.ok(!reportScope({ ...page, delivery_total }, workspace, 'store', 'production', id))
  assert.ok(!reportScope({ ...report, delivery_total: 145 }, workspace, 'store', 'production', id))
  const data = {
    limitation_codes: ['delivery_sample'],
    limitations: ['Only the most recent matching receipts.'],
  }
  assert.match(reportNotes(data, true)[0].text, /100/)
  assert.equal(reportNotes(data, false)[0].text, data.limitations[0])
  assert.equal(reportNotes(data, true)[0].warning, true)
})
