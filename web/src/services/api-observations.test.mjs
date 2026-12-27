import assert from 'node:assert/strict'
import { test } from 'node:test'
import { observations, preciseUTC, slices } from './api-observations.ts'
import { instant } from './snapshot-time.ts'
import { explain } from './signals.ts'

const id = (n) => '2'.repeat(32) + ':svc-' + n.toString(16).padStart(64, '0')
const route = '/api/orders'
const end = '2026-01-15T00:00:00.123456789Z'
const at = instant(end)
const earlier = (delta) => preciseUTC(at - delta)
const comparison = {
  end,
  current: { requests: 150, errors: 47, p95_ms: 1350.25 },
  previous: { requests: 32, errors: 2, p95_ms: 30 },
  errors_met: true,
  latency_met: true,
}
const requests = [
  { ts: earlier(119999999999n), status: 200, latency_ms: 0, proxy_id: id(1), app_id: id(2) },
  { ts: earlier(60000000000n), status: 200, latency_ms: 10, proxy_id: id(3) },
  { ts: earlier(59999999999n), status: 503, latency_ms: 1120.5, proxy_id: id(4), app_id: id(5) },
  { ts: end, status: 201, latency_ms: 41, app_id: id(6) },
]
const deployments = [{ ts: earlier(60000000000n), event_id: id(7) }]
const facts = [
  { kind: 'records', count: 7, event_ids: [1, 2, 3, 4, 5, 6, 7].map(id) },
  { kind: 'trigger', count: 1, event_ids: [id(4)] },
  { kind: 'deployments', count: 1, event_ids: [id(7)] },
  { kind: 'server_errors', count: 1, event_ids: [id(4), id(5)] },
]
const review = {
  provider: 'built-in',
  rule: 'api_errors',
  facts,
  api: { route, partial: true, requests, deployments, comparison },
}
const checked = (changes = {}) => observations({ ...review, api: { ...review.api, ...changes } }, route)

test('Retained request pairs keep both links and one latency, independent of assessment totals', () => {
  const value = checked()
  assert.equal(value.rows.length, 5)
  assert.equal(value.rows[2].event_id, id(7))
  assert.deepEqual(value.rows[3], { ...requests[2], at: at - 59999999999n })
  assert.equal(value.comparison.current.requests, 150)
  assert.equal(value.comparison.current.errors, 47)
  assert.equal(value.comparison.previous.p95_ms, 30)
  const bars = slices(value)
  assert.deepEqual(
    bars.map((b) => b.peak),
    [0, undefined, 10, 1120.5, undefined, 41],
  )
  assert.deepEqual(
    bars.map((b) => b.errors),
    [0, 0, 0, 1, 0, 0],
  )
  assert.deepEqual(
    bars.map((b) => b.deployments),
    [0, 0, 1, 0, 0, 0],
  )
  assert.equal(preciseUTC(bars[0].start), '2026-01-14T23:58:00.123456789Z')
  assert.equal(preciseUTC(bars[2].end), '2026-01-14T23:59:00.123456789Z')
  assert.equal(preciseUTC(bars[3].start), preciseUTC(bars[2].end))
  assert.equal(preciseUTC(bars.at(-1).end), end)
  assert.equal(preciseUTC(-1n), '1969-12-31T23:59:59.999999999Z')
})

test('Old cases and out-of-window records do not create a misleading chart', () => {
  const old = checked({ comparison: undefined })
  assert.equal(old.rows.length, 5)
  assert.equal(old.comparison, undefined)
  assert.deepEqual(slices(old), [])
  const before = checked({
    requests: [{ ...requests[0], ts: earlier(120000000000n) }, ...requests.slice(1)],
  })
  assert.deepEqual(slices(before), [])
  assert.equal(before.rows[0].proxy_id, id(1))
  assert.deepEqual(slices({ ...before, rows: [] }), [])
  const without = { ...comparison, previous: undefined, latency_met: false }
  assert.equal(checked({ comparison: without }).comparison.previous, undefined)
})

test('Reject a changed route, record, observation type, chronology, pairing, count or assessment', () => {
  for (const changed of [
    { provider: 'ollama-local' },
    { rule: 'auth_denials' },
    { api: null },
    { facts: facts.slice(1) },
    { facts: facts.slice(0, -1) },
    { facts: [...facts.slice(0, -1), { ...facts.at(-1), count: 2 }] },
  ])
    assert.equal(observations({ ...review, ...changed }, route), undefined)
  for (const invalid of [
    { route: '/other' },
    { partial: 0 },
    { partial: false },
    { requests: null },
    { deployments: null },
    { requests: Array(257).fill(requests[0]) },
    { requests: [...requests].reverse() },
    { deployments: [] },
    { deployments: [{ ...deployments[0], event_id: id(1) }] },
    { deployments: [{ ...deployments[0], ts: 'not a date' }] },
    { requests: [null] },
    { deployments: [null] },
    { comparison: null },
  ])
    assert.equal(checked(invalid), undefined)
  for (const change of [
    { proxy_id: id(3) },
    { app_id: id(9) },
    { app_id: id(7) },
    { proxy_id: id(2) },
    { proxy_id: undefined, app_id: undefined },
    { status: 500 },
    { status: 99 },
    { status: 600 },
    { latency_ms: -1 },
    { latency_ms: 86400001 },
    { latency_ms: NaN },
    { ts: 'missing zone' },
  ])
    assert.equal(checked({ requests: [{ ...requests[0], ...change }, ...requests.slice(1)] }), undefined)
  for (const change of [
    { end: '2026-12-22' },
    { previous: null },
    { current: null },
    { errors_met: 1 },
    { latency_met: null },
    { errors_met: false, latency_met: false },
    { previous: undefined },
    { previous: { ...comparison.previous, requests: 4 } },
    { current: { ...comparison.current, errors: 151 } },
    { current: { ...comparison.current, p95_ms: Infinity } },
  ])
    assert.equal(checked({ comparison: { ...comparison, ...change } }), undefined)
})

test('A complete sample matches both minute totals and keeps an explicit zero latency', () => {
  const all = Array.from({ length: 10 }, (_, i) => ({
    ts: earlier(BigInt(9 - i) * 12000000000n),
    status: 200,
    latency_ms: i * 400,
    proxy_id: id(i * 2 + 1),
    app_id: id(i * 2 + 2),
  }))
  const minute = { requests: 5, errors: 0, p95_ms: 3600 }
  const snapshot = {
    provider: 'built-in',
    rule: 'api_errors',
    facts: [{ kind: 'records', count: 20, event_ids: all.flatMap((p) => [p.proxy_id, p.app_id]) }],
    api: {
      route,
      partial: false,
      requests: all,
      deployments: [],
      comparison: {
        end,
        previous: { ...minute, p95_ms: 1600 },
        current: minute,
        errors_met: false,
        latency_met: true,
      },
    },
  }
  const sample = observations(snapshot, route)
  assert.equal(sample.rows.length, 10)
  assert.equal(sample.rows[0].latency_ms, 0)
  assert.equal(sample.partial, false)
  for (const key of ['previous', 'current']) {
    const stale = structuredClone(snapshot)
    stale.api.comparison[key].requests++
    assert.equal(observations(stale, route), undefined)
    stale.api.comparison[key].requests--
    stale.api.comparison[key].errors++
    assert.equal(observations(stale, route), undefined)
    stale.api.comparison[key].errors--
    stale.api.comparison[key].p95_ms++
    assert.equal(observations(stale, route), undefined)
  }
})

test('The Russian API summary keeps the previous minute and states when comparison was impossible', () => {
  const reason =
    'Availability signal. 3 of 5 requests returned 5xx. The 95th percentile was 1090.2 ms over 60 seconds.'
  const issue = {
    rule: 'api_errors',
    status: 'open',
    reason: reason + ' The previous minute had 0 of 7 and 304.9 ms.',
  }
  assert.match(explain(issue, true).reason, /0 из 7, p95 — 304,9 мс/)
  assert.match(
    explain({ ...issue, reason: reason + ' Limited prior traffic.' }, true).reason,
    /данных мало/,
  )
  assert.equal(explain(issue, false).reason, issue.reason)
})
