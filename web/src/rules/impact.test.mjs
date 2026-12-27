import assert from 'node:assert/strict'
import test from 'node:test'
import { differences, filterChecks, inSelectedCase, permits, scopeDraft, utc } from './impact.ts'

test('a local ID filter keeps ambiguous prefixes and identifies an exact check', () => {
  const rows = [
    { id: 'a12345678aaaaa0123456789' },
    { id: 'a12345678bbbbb0123456789' },
    { id: 'f'.repeat(24) },
  ]
  assert.equal(filterChecks(rows, ' '), rows)
  assert.deepEqual(filterChecks(rows, 'A12345678'), rows.slice(0, 2))
  assert.deepEqual(filterChecks(rows, ' ' + rows[1].id + ' '), [rows[1]])
  for (const unrelated of ['?', 'shop', 'a123-456', rows[2].id + 'f', '12345678', 'a12345678 bb'])
    assert.deepEqual(filterChecks(rows, unrelated), [])
})

test('mark only the source of the displayed comparison labels', () => {
  const selected = { case_id: 'issue', scope: 'test', input: { test_id: 'two' } }
  const first = { case_id: 'issue', id: 'one', route: '/api/cart' }
  const second = { ...first, id: 'two' }
  const other = { ...second, case_id: 'sibling' }
  assert.ok(inSelectedCase(selected, second))
  assert.ok(!inSelectedCase(selected, first))
  assert.ok(!inSelectedCase(selected, other))
  assert.ok(inSelectedCase(selected, { id: 'two' }))
  for (const scope of ['case', 'history']) {
    const check = { case_id: 'issue', scope, input: {} }
    assert.ok(inSelectedCase(check, first))
    assert.ok(inSelectedCase(check, second))
    assert.ok(!inSelectedCase(check, other))
    assert.ok(!inSelectedCase(check, { id: 'two' }))
  }
})

const passing = { pass: true, status: 'pass', missed: [], unexpected: [], limitations: [] }

test('history controls are UTC and cannot leak into another scope', () => {
  const params = ['2026-03-10T09:00', '2026-03-10T10:00:03.021']
  const input = scopeDraft('row', 'b', 'history', 'hidden', ...params)
  assert.equal(input.from, '2026-03-10T09:00:00.000Z')
  assert.equal(input.to, '2026-03-10T10:00:03.021Z')
  assert.equal(utc(input.to), '2026-03-10 10:00:03.021 UTC')
  assert.equal(input.test_id, undefined)
  assert.deepEqual(scopeDraft('row', 'b', 'test', 'saved', ...params), {
    case_id: 'row',
    rule: 'b',
    scope: 'test',
    test_id: 'saved',
  })
  assert.deepEqual(scopeDraft('row', 'b', 'case', 'saved', ...params), {
    case_id: 'row',
    rule: 'b',
    scope: 'case',
  })
  assert.throws(() => scopeDraft('row', 'b', 'history', '', params[1], params[0]))
})

test('a check is bound to its owner and independent reviewer until expiry', () => {
  const user = { workspace: 'w', profile: 'team', role: 'analyst', actor: 'worker' }
  const post = {
    workspace: 'w',
    status: 'pass',
    stage: 'checked',
    role: 'analyst',
    author: 'worker',
    action: 'submit',
    required_here: true,
    report: { status: 'pass', missed: [], unexpected: [], limitations: [] },
    tests: [passing],
    confirmation: 'x',
    expires_at: '2031-01-01T00:00:00Z',
  }
  const review = { ...user, role: 'approver', actor: 'reviewer' }
  const pending = { ...post, stage: 'pending' }
  assert.ok(permits(post, user, 0))
  assert.ok(!permits(post, review, 0))
  assert.ok(!permits(pending, user, 0))
  assert.ok(permits(pending, review, 0))
  assert.ok(!permits(pending, { ...review, actor: 'worker' }, 0))
  assert.ok(!permits(pending, review, Date.parse(post.expires_at)))
  for (const d of [
    { stage: 'active' },
    { workspace: 'other' },
    { status: 'regression' },
    { confirmation: '' },
    { needs_recheck: true },
    { required_here: false },
    { required_here: undefined },
    { report: { ...post.report, missed: ['one'] } },
    { tests: [{ pass: false }] },
    { tests: [passing, { ...passing, missed: ['missing'] }] },
    { tests: [passing, { ...passing, unexpected: ['extra'] }] },
    { tests: [passing, { ...passing, status: 'insufficient_data' }] },
    { tests: [passing, { ...passing, limitations: ['test_detail_limit'] }] },
    { tests: [{ pass: true, missed: [], unexpected: [] }] },
    { report: { ...post.report, limitations: ['gap'] } },
  ]) {
    assert.ok(!permits({ ...pending, ...d }, review, 0))
  }
})
test('explain the failed side of a change, including missing telemetry', () => {
  const before = [{ field: 'source', state: 'missing' }]
  const after = [
    { field: 'reader', state: 'pass' },
    { field: 'code', state: 'fail' },
  ]
  assert.deepEqual(differences({ kind: 'added', before, after }), before)
  assert.deepEqual(differences({ kind: 'removed', before, after }), [after[1]])
})

test('a scoped Lite owner can confirm a monitor for their service, separate from Team review', () => {
  const owner = {
    workspace: 'svc-site',
    profile: 'lite',
    role: 'admin',
    actor: 'owner',
    can_create: false,
  }
  const check = {
    workspace: owner.workspace,
    status: 'pass',
    stage: 'checked',
    author: owner.actor,
    role: 'admin',
    action: 'monitor',
    required_here: true,
    report: { status: 'pass', missed: [], unexpected: [], limitations: [] },
    tests: [passing],
    confirmation: 'check',
    expires_at: '2032-01-01T00:00:00Z',
  }
  assert.ok(permits(check, owner, 0))
  assert.ok(!permits({ ...check, needs_recheck: true }, owner, 0))
  assert.ok(!permits({ ...check, required_here: false, positive: ['other-case'] }, owner, 0))
  assert.ok(!permits({ ...check, required_here: undefined }, owner, 0))
  assert.ok(
    !permits({ ...check, report: { ...check.report, limitations: ['test_detail_limit'] } }, owner, 0),
  )
  assert.ok(!permits({ ...check, training: true }, owner, 0))
  assert.ok(!permits({ ...check, action: 'copy' }, owner, 0))
  for (const d of [
    { profile: 'team' },
    { actor: 'peer' },
    { role: 'analyst' },
    { workspace: 'svc-other' },
  ]) {
    assert.ok(!permits(check, { ...owner, ...d }, 0))
  }
})
