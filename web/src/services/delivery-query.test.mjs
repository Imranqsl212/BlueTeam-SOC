import { test } from 'node:test'
import assert from 'node:assert/strict'
import { deliveryPath, forState, hasQueue, latest, newer, older, states } from './delivery-query.ts'

const path = '/services/shop/notifications'
const first = 'a'.repeat(64),
  second = 'b'.repeat(64)
const summary = {
  pending: 3,
  failed: 2,
  accepted: 4,
  paused: 1,
  unavailable: 2,
  dropped: 12,
  total: 9,
  matching: 3,
  visible: 1,
  oldest_pending_at: '2026-01-14T11:47:00Z',
  oldest_pending_seconds: 243,
  next_before: first,
  deliveries: [{}],
}

test('The initial notification request works on a server with no delivery filters', () => {
  assert.equal(deliveryPath(path, latest), path)
  assert.equal(hasQueue({ pending: 1, failed: 2, dropped: 4, deliveries: [{}] }), false)
  assert.equal(hasQueue(summary), true)
  assert.equal(hasQueue({ ...summary, visible: 0, deliveries: [], matching: 0, next_before: '' }), true)
})

test('Changing state resets the cursor, and previous pages retain the selected state', () => {
  for (const state of states) {
    const query = forState(state)
    const page = older(query, first)
    const next = older(page, second)
    assert.deepEqual(newer(next), page)
    assert.deepEqual(newer(page), query)
    const params = new URL(deliveryPath(path, next), 'http://127.0.0.1').searchParams
    assert.equal(params.get('state') || 'all', state)
    assert.equal(params.get('before'), second)
    assert.equal(newer(query), undefined)
    assert.equal(older(next, first), undefined)
    assert.deepEqual(forState(state), { state, before: [] })
  }
  assert.deepEqual(forState('unknown'), latest)
  assert.equal(older(latest, ''), undefined)
  assert.equal(older(latest, first + '?body='), undefined)
})

test('Retained totals and pending subsets cannot be mistaken for lifetime counts', () => {
  for (const change of [
    { total: 21 },
    { visible: 10 },
    { matching: 10 },
    { paused: 3 },
    { accepted: -1 },
    { unavailable: 1.5 },
    { oldest_pending_seconds: -1 },
    { next_before: 'invalid' },
    { deliveries: [] },
    { accepted: undefined },
  ]) {
    assert.equal(hasQueue({ ...summary, ...change }), false)
  }
})
