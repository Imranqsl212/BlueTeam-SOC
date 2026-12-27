import assert from 'node:assert/strict'
import { test } from 'node:test'
import { deliveryInterval, followDelivery } from './delivery-follow.ts'
import { forState, latest } from './delivery-query.ts'

const id = 'a'.repeat(64)
const retry = {
  id,
  receiver: 'local-inbox',
  kind: 'incident',
  caseID: 'case-' + '1'.repeat(24),
  cycle: 2,
  attempts: 8,
}
const probe = { id, receiver: retry.receiver, kind: 'test' }
const item = {
  id,
  receiver: retry.receiver,
  kind: retry.kind,
  case_id: retry.caseID,
  status: 'queued',
  reason: '',
  attempts: 8,
  retry_count: 2,
  accepted_at: '',
  acknowledged_at: '',
}
const testRow = { ...item, kind: 'test', case_id: '', attempts: 0, retry_count: 0 }
const route = { receiver: item.receiver, channel: 'webhook', enabled: true }
const page = {
  routes: [route],
  deliveries: [item],
  total: 1,
  visible: 1,
  matching: 1,
  accepted: 0,
  failed: 0,
  pending: 1,
  paused: 0,
  unavailable: 0,
  oldest_pending_at: '2026-01-14T12:00:00Z',
  oldest_pending_seconds: 1,
  next_before: '',
}
const snapshot = (entry) => ({ ...page, deliveries: [entry] })
const setup = (target = retry, query = latest, hidden = false) => {
  const clock = { wall: 10000, tick: 500, hidden }
  const follow = followDelivery(
    'one-page',
    query,
    target,
    () => ({ ...clock }),
    () => clock.hidden,
  )
  return { clock, follow }
}

test('One confirmed action can shorten at most three non-overlapping page delays', () => {
  const { clock, follow } = setup()
  assert.equal(deliveryInterval, 3000)
  for (const [delay, status] of [
    [300, 'queued'],
    [600, 'sending'],
    [1200, 'sending'],
  ]) {
    // Undefined is the fallback before each GET. A failure uses that fallback.
    assert.equal(follow.interval(undefined), 3000)
    assert.equal(follow.interval(snapshot({ ...item, status })), delay)
    clock.tick += delay
    clock.wall += delay
  }
  assert.equal(follow.interval(page), 3000)
  assert.equal(follow.interval(page), 3000)
})

test('Stop at a changed receipt, another manual cycle, an absent row or a disabled route', () => {
  const changes = [
    { status: 'accepted' },
    { status: 'retrying' },
    { status: 'failed' },
    { reason: 'paused' },
    { reason: 'receiver_unavailable' },
    { accepted_at: '2026-01-14T12:00:00Z' },
    { acknowledged_at: '2026-01-14T12:00:00Z' },
    { id: 'b'.repeat(64) },
    { receiver: 'new-inbox' },
    { kind: 'recovery' },
    { case_id: 'case-' + 'b'.repeat(24) },
    { retry_count: 0 },
    { retry_count: 3 },
    { attempts: 7 },
    { attempts: 8.1 },
  ]
  for (const value of [
    ...changes.map((change) => snapshot({ ...item, ...change })),
    { ...page, deliveries: [] },
    { ...page, deliveries: [item, item] },
    { ...page, routes: [] },
    { ...page, routes: [{ ...route, enabled: false }] },
    { ...page, routes: [{ ...route, receiver: 'not-current' }] },
    { ...page, routes: [{ ...route, channel: 'unknown' }] },
    { routes: [route] },
    { deliveries: [item] },
  ]) {
    const { follow } = setup()
    assert.equal(follow.interval(value), deliveryInterval)
    assert.equal(
      follow.interval(page),
      deliveryInterval,
      'A later result cannot restart the same action',
    )
  }
  const recovery = setup({ ...retry, kind: 'recovery' }).follow
  assert.equal(
    recovery.interval(snapshot({ ...item, kind: 'recovery', status: 'sending', attempts: 9 })),
    300,
  )
})

test('A direct test may use a paused route but never a real incident row', () => {
  const paused = { ...snapshot(testRow), routes: [{ ...route, enabled: false }] }
  const { follow } = setup(probe)
  assert.equal(follow.interval(paused), 300)
  assert.equal(follow.interval({ ...paused, deliveries: [{ ...testRow, status: 'sending' }] }), 600)
  assert.equal(follow.interval(page), deliveryInterval)
  assert.equal(follow.interval(paused), deliveryInterval)
  for (const change of [
    { case_id: retry.caseID },
    { retry_count: 1 },
    { reason: 'receiver_unavailable' },
  ]) {
    assert.equal(setup(probe).follow.interval(snapshot({ ...testRow, ...change })), deliveryInterval)
  }
})

test('A filter must admit a queued row and the current page must contain it', () => {
  for (const state of ['failed', 'accepted', 'paused', 'unavailable']) {
    assert.equal(setup(retry, forState(state)).follow, undefined)
  }
  for (const query of [forState('pending'), { ...latest, before: ['b'.repeat(64)] }]) {
    assert.equal(setup(retry, query).follow.interval(page), 300)
    assert.equal(setup(retry, query).follow.interval({ ...page, visible: 0 }), deliveryInterval)
    assert.equal(
      setup(retry, query).follow.interval({ ...page, visible: 0, deliveries: [] }),
      deliveryInterval,
    )
  }
  for (const bad of [{ id: '' }, { id: 'x'.repeat(64) }, { receiver: '' }]) {
    assert.equal(setup({ ...probe, ...bad }).follow, undefined)
  }
})

test('Do not catch up after a slow response, clock change, hidden tab or cancelled scope', () => {
  for (const change of [
    { tick: 3200 },
    { wall: 12700 },
    { wall: 9999 },
    { tick: 499 },
    { hidden: true },
  ]) {
    const { follow, clock } = setup()
    Object.assign(clock, change)
    assert.equal(follow.interval(page), deliveryInterval)
    clock.hidden = false
    assert.equal(follow.interval(page), deliveryInterval)
  }
  const { follow, clock } = setup()
  assert.equal(follow.interval(page), 300)
  clock.wall += 2400
  assert.equal(follow.interval(page), deliveryInterval)
  assert.equal(setup(retry, latest, true).follow, undefined)
  const other = setup().follow
  other.stop()
  assert.equal(other.interval(page), deliveryInterval)
})
