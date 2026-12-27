import assert from 'node:assert/strict'
import { test } from 'node:test'
import { deliveryOverview } from './delivery-overview.ts'

const duty = { receiver: 'duty', enabled: true }
const accepted = {
  id: 'a'.repeat(64),
  receiver: 'duty',
  kind: 'incident',
  status: 'accepted',
  accepted_at: '2026-01-05T16:09:05Z',
}
const retry = {
  ...accepted,
  id: 'b'.repeat(64),
  accepted_at: '',
  status: 'retrying',
  reason: 'receiver_unavailable',
}
function snapshot(deliveries, extra = {}) {
  return {
    routes: [duty],
    deliveries,
    total: deliveries.length,
    matching: deliveries.length,
    visible: deliveries.length,
    pending: 0,
    failed: 0,
    dropped: 0,
    accepted: deliveries.length,
    unavailable: 0,
    paused: 0,
    oldest_pending_at: '',
    oldest_pending_seconds: 0,
    next_before: '',
    ...extra,
  }
}

test('tests, missing timestamps and past routes cannot certify incident delivery', () => {
  for (const row of [
    { ...accepted, kind: 'test' },
    { ...accepted, receiver: 'another' },
    { ...accepted, accepted_at: '' },
  ]) {
    assert.equal(deliveryOverview(snapshot([row]), accepted.accepted_at).state, 'unconfirmed')
  }
  assert.equal(
    deliveryOverview(snapshot([accepted], { routes: [] }), accepted.accepted_at).state,
    'unconfigured',
  )
  const off = deliveryOverview(
    snapshot([accepted], { routes: [{ ...duty, enabled: false }] }),
    accepted.accepted_at,
  )
  assert.equal(off.state, 'off')
  assert.equal(off.row, undefined)
})

test('receipts older than the service period remain historical, with an addressable ID', () => {
  const page = snapshot([accepted])
  assert.equal(deliveryOverview(page, '').state, 'unconfirmed')
  assert.equal(deliveryOverview(page, accepted.accepted_at).state, 'accepted')
  const before = deliveryOverview(page, '2026-01-05T16:09:05.000000001Z')
  assert.equal(before.state, 'older')
  assert.equal(before.row.id, accepted.id)
})

test('a pending retry outranks prior receipts and remains addressable after acceptance', () => {
  for (const reason of ['receiver_unavailable', 'receiver_storage_unavailable', 'receiver_busy']) {
    const delayed = deliveryOverview(
      snapshot([accepted, { ...retry, reason }], {
        pending: 1,
        unavailable: 1,
        accepted: 1,
        oldest_pending_seconds: 22,
      }),
      accepted.accepted_at,
    )
    assert.equal(delayed.state, 'unavailable')
    assert.equal(delayed.row.id, retry.id)
    assert.equal(delayed.seconds, 22)
    assert.equal(delayed.filter, 'all')
  }
  const received = deliveryOverview(
    snapshot([
      accepted,
      {
        ...accepted,
        id: retry.id,
        accepted_at: '2026-01-05T16:09:05.000000001Z',
      },
    ]),
    accepted.accepted_at,
  )
  assert.equal(received.row.id, retry.id)
  assert.equal(received.state, 'accepted')
  assert.equal(received.row.acknowledged_at, undefined)
})

test('past the first page the overview opens a supported filter, never a different ID', () => {
  for (const state of ['unavailable', 'paused', 'pending', 'failed']) {
    const hidden = snapshot([accepted], {
      total: 2,
      matching: 2,
      pending: Number(state !== 'failed'),
      [state]: 1,
      next_before: accepted.id,
    })
    const summary = deliveryOverview(hidden, accepted.accepted_at)
    assert.equal(summary.state, state)
    assert.equal(summary.row, undefined)
    assert.equal(summary.filter, state)
  }
  const legacy = deliveryOverview(
    { deliveries: [accepted], pending: 2, failed: 0 },
    accepted.accepted_at,
  )
  assert.equal(legacy.state, 'pending')
  assert.equal(legacy.filter, 'all')
  assert.equal(legacy.row, undefined)
})

test('paused, in-flight and terminal failures have distinct labels', () => {
  const routes = [{ ...duty, enabled: false }]
  const paused = deliveryOverview(
    { routes, deliveries: [{ ...retry, reason: 'paused' }], pending: 1 },
    accepted.accepted_at,
  )
  assert.equal(paused.state, 'paused')
  assert.equal(paused.routing, 'off')
  for (const status of ['sending', 'failed']) {
    const result = deliveryOverview({ deliveries: [{ ...retry, status }] }, accepted.accepted_at)
    assert.equal(result.state, status === 'sending' ? 'pending' : 'failed')
    assert.equal(result.row.id, retry.id)
  }
})
