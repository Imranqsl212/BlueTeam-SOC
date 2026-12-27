import { test } from 'node:test'
import assert from 'node:assert/strict'
import { allCases, anotherPage, casesPath, pageMatches } from './case-page.ts'
import { relatedCases } from './related.ts'

const workspace = 'svc-lab'
const service = 'shop'
const event = 'request:bundle'
const id = (i) => 'case-' + i.toString(16).padStart(24, '0')
const recent = { id: id(1), service, case: { id: id(1), workspace, host: service, event_ids: [event] } }
const related = (reply) => relatedCases(reply, [recent], workspace, service, event)

test('a current event reference takes priority over the short list, even for zero matches', () => {
  assert.deepEqual(related(undefined), { case_ids: [id(1)], total: 1 })
  assert.deepEqual(related({ case_ids: [], total: 0 }), { case_ids: [], total: 0 })
  const older = { case_ids: [id(2)], total: 1 }
  assert.deepEqual(related(older), older)
  const many = { case_ids: Array.from({ length: 50 }, (_, i) => id(i)), total: 97 }
  assert.deepEqual(related(many), many)
  for (const invalid of [
    null,
    {},
    { case_ids: [id(1)], total: 0 },
    { case_ids: [], total: 1 },
    { case_ids: [id(1), id(1)], total: 2 },
    { case_ids: ['plain'], total: 1 },
    { ...many, case_ids: many.case_ids.slice(1) },
    { ...many, total: 1.25 },
  ])
    assert.equal(related(invalid), undefined)
  assert.equal(relatedCases(undefined, [recent], workspace, 'other', event).total, 0)
  assert.equal(relatedCases(undefined, [recent], workspace, service, 'unrelated').total, 0)
})

test('every incident page stays scoped to the event and requires the cited record', () => {
  const query = anotherPage(allCases, 'cursor1')
  assert.equal(
    casesPath(service, query, event),
    '/services/shop/cases?state=all&scope=all&event_id=request%3Abundle&cursor=cursor1',
  )
  assert.equal(
    casesPath(service, anotherPage(query), event),
    '/services/shop/cases?state=all&scope=all&event_id=request%3Abundle',
  )
  const page = { cases: [recent], total: 1 }
  assert.equal(pageMatches(page, allCases, workspace, service, event), true)
  assert.equal(pageMatches(page, allCases, workspace, service, 'different'), false)
  assert.equal(
    pageMatches(
      { cases: [{ ...recent, case: { ...recent.case, event_ids: null } }], total: 1 },
      allCases,
      workspace,
      service,
      event,
    ),
    false,
  )
})
