import { test } from 'node:test'
import assert from 'node:assert/strict'
import { allCases, anotherPage, casesPath, pageMatches, validCase } from './case-page.ts'
import { urgentCases } from './model.ts'

const workspace = 'svc-lab',
  service = 'shop',
  id = 'case-' + 'd'.repeat(24)
const example = {
  id,
  service,
  status: 'open',
  severity: 'high',
  example: true,
  case: { workspace, host: service, id },
}
const page = { cases: [example], total: 1 }
const matches = (value, query = allCases) => pageMatches(value, query, workspace, service)

test('An incident response must match the selected case and host in its workspace', () => {
  assert.equal(matches(page), true)
  for (const c of [{ id: 'other' }, { host: 'second' }, { workspace: 'svc-other' }]) {
    const issue = { ...example, case: { ...example.case, ...c } }
    assert.equal(validCase(issue, workspace, service), false)
    assert.equal(matches({ cases: [issue], total: 1 }), false)
  }
  assert.equal(matches({ cases: [{ ...example, service: 'second' }], total: 1 }), false)
  assert.equal(matches({ cases: [example, example], total: 2 }), false)
  assert.equal(matches({ ...page, total: 0 }), false)
  assert.equal(matches({ cases: [], total: 0 }), true)
  assert.equal(matches({ cases: [], next: 'next', total: 1 }), false)
  assert.equal(matches({ ...page, next: 'next' }), false)
})

test('Incident pagination keeps state, scope and opaque page selectors together', () => {
  const query = { ...allCases, state: 'open', scope: 'training' }
  const cursor = 'a/b+c=d ?'
  const next = anotherPage(query, cursor)
  assert.equal(
    casesPath(service, next),
    '/services/shop/cases?state=open&scope=training&cursor=a%2Fb%2Bc%3Dd+%3F',
  )
  assert.deepEqual(anotherPage(next), query)
  assert.equal(matches({ ...page, total: 2, next: cursor }, query), true)
  assert.equal(matches({ ...page, total: 2, next: cursor }, next), false)
  assert.equal(matches({ ...page, total: 2, next: 'x'.repeat(257) }, query), false)
  assert.equal(matches(page, { ...query, scope: 'service' }), false)
  assert.equal(matches({ ...page, cases: [{ ...example, status: 'closed' }] }, query), false)
})

test('Open service activity takes priority over training records on the overview', () => {
  const recent = { ...example, updated_at: '2026-01-14T11:58:00Z' }
  const normal = { ...recent, example: false, severity: 'low', id: 'normal' }
  const important = { ...normal, severity: 'high', id: 'high' }
  const older = { ...important, id: 'older', evidence_at: '2026-01-14T11:45:00Z' }
  const closed = { ...important, id: 'resolved', status: 'closed' }
  assert.deepEqual(
    urgentCases([recent, closed, older, important, normal]).map((c) => c.id),
    ['high', 'older', 'normal', id],
  )
})
