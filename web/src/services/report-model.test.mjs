import { test } from 'node:test'
import assert from 'node:assert/strict'
import { analystSummary, deliverySummary, reportNotes, reportScope } from './report-model.ts'

const id = 'case-' + 'e'.repeat(24)
const row = { case_id: id }
const scope = { workspace: 'svc-site', service: 'site', environment: 'production' }
const incidentReport = { ...scope, incident: { id }, history: [row], operation: row, deliveries: [row] }
const matches = (report, key = id) =>
  reportScope(report, scope.workspace, scope.service, scope.environment, key)

test('A case report binds the returned case, decision history, operation and receipts to one scope', () => {
  assert.equal(matches(incidentReport), true)
  assert.equal(matches({ ...incidentReport, operation: undefined, history: [], deliveries: [] }), true)
  assert.equal(matches(scope, ''), true)
  assert.equal(matches({ ...scope, history: [row, { case_id: 'another' }], operation: row }, ''), true)
  assert.equal(matches(incidentReport, ''), false)
  assert.equal(matches(scope), false)
  const other = { case_id: 'another' }
  for (const changed of [
    { service: 'sibling' },
    { workspace: 'svc-alt' },
    { environment: 'staging' },
    { incident: { id: 'another' } },
    { operation: other },
    { history: [row, other] },
    { deliveries: [other, row] },
  ]) {
    assert.equal(matches({ ...incidentReport, ...changed }), false)
  }
})

test('Report notes localize known codes with a complete list, preserving the downloaded originals', () => {
  const notes = {
    limitations: ['One.', 'Two.', 'Three.', 'Four.'],
    limitation_codes: ['period', 'coverage', 'future_limit', '__proto__'],
  }
  const view = reportNotes(notes, true)
  assert.match(view[0].text, /период/)
  assert.equal(view[0].warning, false)
  assert.match(view[1].text, /неполное/)
  assert.equal(view[1].warning, true)
  assert.equal(view[2].text, 'Three.')
  assert.equal(view[3].text, 'Four.')
  assert.deepEqual(notes.limitations, ['One.', 'Two.', 'Three.', 'Four.'])
  for (const result of [
    reportNotes(notes, false),
    reportNotes({ limitations: notes.limitations }, true),
    reportNotes({ ...notes, limitation_codes: ['period'] }, true),
  ]) {
    assert.deepEqual(
      result.map((r) => r.text),
      notes.limitations,
    )
    assert.ok(result.every((r) => !r.localized))
  }
})

test('A confirmed channel receipt is counted independently of human acknowledgement and failed attempts', () => {
  const receipt = { status: 'accepted', accepted_at: '2026-01-01T00:00:00Z' }
  const ack = { acknowledged_at: '2026-01-01T00:01:00Z' }
  assert.deepEqual(
    deliverySummary([
      receipt,
      { ...receipt, ...ack },
      { status: 'queued' },
      { status: 'failed', ...ack },
      { status: 'accepted', ...ack },
    ]),
    { total: 5, accepted: 2, acknowledged: 1, failed: 1 },
  )
  assert.deepEqual(deliverySummary([]), { total: 0, accepted: 0, acknowledged: 0, failed: 0 })
})

test('Only the fixed redacted analyst changes appear in decision history', () => {
  const facts = 'Assignment changed. Disposition set to investigating. Note added.'
  assert.equal(analystSummary(facts, false), facts)
  assert.match(analystSummary(facts, true), /ответственного.*расследование.*заметка/)
  for (const unexpected of [
    'Private assignment.',
    'Note added. Private note',
    'Disposition set to unknown.',
    'constructor',
    '',
  ]) {
    assert.equal(analystSummary(unexpected, false), 'Open the case for details.')
    assert.equal(analystSummary(unexpected, true), 'Подробности доступны в деле.')
  }
})
