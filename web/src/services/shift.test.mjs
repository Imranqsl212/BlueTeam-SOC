import assert from 'node:assert/strict'
import { test } from 'node:test'
import { checkedShift, shiftPath, hasWork, orderedServices } from './shift.ts'

const scope = {
  workspace: 'svc-watch',
  environment: '',
  minutes: 15,
  catalog: [
    {
      id: 'api',
      environment: 'test',
      name: 'Private shop',
      domain: 'private.test',
      owner: 'shift-west',
    },
    { id: 'web', environment: 'production' },
  ],
}
const zero = {
  open: 0,
  high: 0,
  unassigned: 0,
  pending: 0,
  failed: 0,
  unacknowledged: 0,
  opened: 0,
  corrected: 0,
  recovered: 0,
}
const id = 'case-' + 'a'.repeat(24)
const other = 'case-' + 'b'.repeat(24)
const created = '2026-01-13T11:55:00Z'
const base = {
  service: 'api',
  environment: 'test',
  owner_set: true,
  live_readers: 0,
  responding_readers: 0,
  readiness: '',
  checked_at: '',
  cases: zero,
  training: { ...zero, open: 5, high: 5, unassigned: 4, first_case_id: other, failed: 2, opened: 20 },
  latest: { case_id: other, created_at: created, status: 'active', training: true },
}
const live = {
  service: 'web',
  environment: 'production',
  owner_set: false,
  live_readers: 2,
  responding_readers: 1,
  readiness: 'up',
  checked_at: '2026-01-14T11:58:45.000000017Z',
  cases: {
    ...zero,
    open: 1,
    high: 0,
    unassigned: 1,
    first_case_id: id,
    pending: 1,
    failed: 2,
    unacknowledged: 3,
    opened: 0,
    corrected: 2,
    recovered: 4,
  },
  training: zero,
}
const report = {
  workspace: scope.workspace,
  environment: '',
  generated_at: '2026-01-14T12:00:00.000000017Z',
  from: '2026-01-14T11:45:00.000000017Z',
  to: '2026-01-14T12:00:00.000000016Z',
  services: [base, live],
}
const read = (change) => checkedShift({ ...report, ...change }, scope)
const invalidRow = (delta) => assert.equal(read({ services: [base, { ...live, ...delta }] }), undefined)

test('handoff checks the complete catalog and uses exact server bounds for the selected period', () => {
  assert.equal(shiftPath('', 15), '/services/workspaces/current/shift?minutes=15')
  assert.equal(
    shiftPath('test', 1440),
    '/services/workspaces/current/shift?minutes=1440&environment=test',
  )
  assert.deepEqual(read({}), report)
  assert.deepEqual(
    checkedShift({ ...report, environment: 'test', services: [base] }, { ...scope, environment: 'test' })
      .services,
    [base],
  )
  assert.deepEqual(checkedShift({ ...report, services: [] }, { ...scope, catalog: [] }).services, [])
  for (const delta of [
    { workspace: 'svc-other' },
    { environment: 'production' },
    { to: report.generated_at },
    { generated_at: 'invalid' },
    { from: '2026-01-14T11:45:00.000000018Z' },
    { services: [base] },
    { services: [base, base] },
    { services: [base, { ...live, service: 'foreign' }] },
    { services: [base, { ...live, environment: 'test' }] },
  ])
    assert.equal(read(delta), undefined)
  assert.equal(checkedShift(report, { ...scope, minutes: 60 }), undefined)
  assert.equal(
    checkedShift(report, { ...scope, catalog: [...scope.catalog, scope.catalog[0]] }),
    undefined,
  )
})

test('handoff separates training, active work and retained transitions and keeps the download order', () => {
  const result = read({})
  assert.deepEqual(
    orderedServices(result).map((item) => item.service),
    ['web', 'api'],
  )
  assert.deepEqual(
    result.services.map((item) => item.service),
    ['api', 'web'],
  )
  assert.equal(hasWork(result.services[0].cases), false)
  assert.equal(hasWork(result.services[0].training), true)
  assert.equal(hasWork({ ...zero, recovered: 1 }), true)
  assert.equal(result.services[1].cases.open, 1)
  assert.equal(result.services[1].cases.opened, 0)
  assert.equal(result.services[1].cases.recovered, 4)
  assert.equal(result.services[1].cases.failed, 2)
  assert.equal(result.services[1].cases.unacknowledged, 3)
})

test('a reviewed handoff is rebuilt without aliases, domains, evidence or unexpected nested fields', () => {
  const original = structuredClone(report)
  const extra = {
    owner: 'shift-west',
    domain: 'private.test',
    notes: ['private text'],
    receiver: 'on-call',
    actor: 'someone',
    id: 'unknown',
    event_ids: ['evidence'],
  }
  for (const node of [
    original,
    original.services[0],
    original.services[0].latest,
    original.services[0].training,
    original.services[1].cases,
  ])
    Object.assign(node, extra)
  const clean = checkedShift(original, scope)
  assert.deepEqual(clean, report)
  original.services[1].cases.high = 10
  original.services[0].latest.training = false
  assert.deepEqual(clean, report)
  for (const value of Object.values(extra)) assert.ok(!JSON.stringify(clean).includes(String(value)))
})

test('handoff refuses ambiguous case references, delivery counts and stale positive availability', () => {
  for (const delta of [
    { responding_readers: 3 },
    { live_readers: 1.5 },
    { owner_set: 'shift-west' },
    { checked_at: '' },
    { checked_at: '2026-01-14T11:58:45.000000016Z' },
    { checked_at: '2026-01-14T12:00:00.000000018Z' },
    { readiness: 'online' },
    { training: { ...zero, first_case_id: id } },
    { training: { ...zero, open: 1, first_case_id: id } },
    { latest: base.latest },
    { latest: { ...base.latest, case_id: id } },
    { latest: { ...base.latest, status: 'invalid' } },
    { latest: { ...base.latest, case_id: 'unknown', created_at: 'bad' } },
    { latest: null },
  ])
    invalidRow(delta)
  for (const delta of [
    { open: 0 },
    { high: 2 },
    { unassigned: 2 },
    { pending: -1 },
    { unacknowledged: 1.5 },
    { failed: 'unknown' },
    { opened: Number.MAX_VALUE },
    { first_case_id: other },
    { first_case_id: '' },
    { first_case_id: undefined },
  ])
    invalidRow({ cases: { ...live.cases, ...delta } })
  assert.ok(read({ services: [base, { ...live, readiness: 'unknown', checked_at: created }] }))
})
