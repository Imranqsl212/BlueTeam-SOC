import assert from 'node:assert/strict'
import { test } from 'node:test'
import { barLimit, recentLiveResponse, trafficCoverage } from './traffic.ts'
import { chartBuckets } from './model.ts'

test('request charts preserve counts and time coverage on narrow through wide screens', () => {
  const raw = Array.from({ length: 30 }, (_, n) => ({
    from: String(n),
    to: String(n + 1),
    requests: n,
    limited: n % 3,
    errors: n % 4,
  }))
  for (const pixels of [210, 265, 315, 318, 360, 405, 645, 920, 1400]) {
    const buckets = chartBuckets(raw, barLimit(pixels, raw.length))
    assert.ok((pixels - 3 * (buckets.length - 1)) / buckets.length >= 24)
    assert.ok(buckets.length <= 20)
    assert.equal(buckets[0].from, '0')
    assert.equal(buckets.at(-1).to, '30')
    assert.equal(new Set(buckets.map((b) => +b.to - +b.from)).size, 1)
    for (const key of ['requests', 'limited', 'errors']) {
      const sum = (list) => list.reduce((a, v) => a + v[key], 0)
      assert.equal(sum(raw), sum(buckets))
    }
  }
})

test('availability statements require a recent successful response from a responding live web source', () => {
  const source = {
    id: 'edge',
    resource: 'edge-1',
    format: 'nginx',
    status: 'quiet',
    mode: 'live',
    accepted: 2,
  }
  const event = { kind: 'http_request', attrs: { source_id: 'edge', resource: 'edge-1', status: 200 } }
  const view = { service: { sources: [source] }, events: [event], truncated: false }
  assert.equal(trafficCoverage(view), 'live')
  assert.equal(recentLiveResponse(view), true)
  assert.equal(trafficCoverage({ ...view, truncated: true }), 'sample')
  for (const [change, coverage] of [
    [{ mode: 'import' }, 'stored'],
    [{ format: 'linux' }, 'stored'],
    [{ status: 'revoked' }, 'stored'],
    [{ status: 'paused' }, 'incomplete'],
    [{ status: 'delayed' }, 'incomplete'],
    [{ status: 'offline' }, 'incomplete'],
    [{ accepted: 0 }, 'waiting'],
  ]) {
    const detail = { ...view, service: { sources: [{ ...source, ...change }] } }
    assert.equal(trafficCoverage(detail), coverage)
    assert.equal(recentLiveResponse(detail), false)
  }
  for (const fields of [
    { source_id: 'example-nginx' },
    { resource: 'lab' },
    { status: 401 },
    { status: 300 },
    { status: 199 },
  ]) {
    assert.equal(
      recentLiveResponse({ ...view, events: [{ ...event, attrs: { ...event.attrs, ...fields } }] }),
      false,
    )
  }
})
