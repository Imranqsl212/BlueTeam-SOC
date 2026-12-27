import { checkLifetime } from './snapshot-time.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { checkState, resultName } from './availability.ts'
import {
  availableReaders,
  initialReader,
  observation,
  sourceProblem,
  statusName,
  summary,
  translate,
} from './model.ts'
import { checkFile, example } from './import.ts'
import { reportNotes } from './report-model.ts'
import { explain, openQuestion, ruleName } from './signals.ts'
import { recentLiveResponse, trafficCoverage } from './traffic.ts'

const t = translate(false)
const ru = translate(true)
const confirmed = '2026-01-14T11:58:45.123456789Z'
const check = {
  id: 'local-app',
  format: 'availability',
  resource: 'web',
  mode: 'live',
  trusted_request_id: false,
  status: 'healthy',
  checked_at: confirmed,
  last_at: confirmed,
  accepted: 1,
}
const binding = {
  service: 'shop',
  environment: 'production',
  source: check.id,
  resource: check.resource,
  format: 'availability',
  via: 'local-check',
  lab: false,
}
const atLimit = '2026-01-14T12:00:00.123456789Z'
const response = {
  source_id: check.id,
  status: 'up',
  reason: '',
  interval_seconds: 30,
  checked_at: confirmed,
  last_ok_at: confirmed,
  failures: 0,
  http_status: 204,
  latency_ms: 3,
}
const registry = (change = {}, sources = [check]) => ({
  sources,
  availability: { ...response, ...change },
})
const read = (change = {}, to = atLimit) => checkState(registry(change), to)

test('a local monitor requires a scoped approval and cannot use import or request IDs', () => {
  function readers(connector = {}, sources = [], manage = true) {
    return availableReaders({
      capabilities: { manage },
      connectors: [{ ...binding, ...connector }],
      services: [{ id: binding.service, environment: binding.environment, sources }],
    })
  }
  assert.deepEqual(readers(), [binding])
  assert.deepEqual(readers({}, [], false), [])
  for (const change of [
    { environment: 'staging' },
    { resource: 'bad/alias' },
    { resource: undefined },
    { source: undefined },
    { source: 'example-app' },
    { format: 'linux' },
    { format: 'nginx' },
    { via: 'fleet' },
    { via: undefined },
  ])
    assert.deepEqual(readers(change), [])
  const alternate = { source: 'replacement' }
  for (const status of ['paused', 'healthy', 'offline', 'waiting', 'error']) {
    assert.deepEqual(readers(alternate, [{ ...check, status }]), [])
  }
  const revoked = { ...check, status: 'revoked' }
  assert.deepEqual(readers({}, [revoked]), [])
  assert.deepEqual(readers(alternate, [revoked]), [{ ...binding, ...alternate }])
  assert.equal(sourceProblem(check, t), undefined)
  assert.ok(sourceProblem({ ...check, trusted_request_id: true }, t))
  assert.ok(sourceProblem({ ...check, mode: 'import' }, t))
  assert.equal(example('availability', '/'), '')
  const data = example('app', '/', confirmed)
  assert.match(checkFile(data, { ...check, mode: 'import' }, ['/'], t).error, /cannot be imported/)
})

test('a successful check requires an identified live reader, matching timestamps and an exact 75-second window', () => {
  assert.equal(checkState({ sources: [] }, atLimit), undefined)
  assert.equal(checkState({ sources: [check] }, atLimit).status, 'unknown')
  const value = read()
  assert.equal(value.status, 'up')
  assert.equal(value.expiresIn, 1)
  assert.equal(read({}, confirmed).expiresIn, 75001)
  assert.equal(read({ http_status: 200, latency_ms: 0 }).status, 'up')
  for (const badTime of [
    '2026-01-14T12:00:00.123456790Z',
    '2026-01-14T11:58:45.123456788Z',
    '2026-01-14T11:58:46+00:00',
    '2026-01-14T11:58:46.1234567890Z',
    '2026-01-14T11:58:46',
    '',
  ])
    assert.equal(read({}, badTime).reason, 'stale', badTime)
  for (const change of [
    { last_ok_at: '2026-01-14T11:58:45.123456788Z' },
    { checked_at: '' },
    { last_ok_at: '' },
    { failures: 1 },
    { reason: 'http' },
    { http_status: 201 },
    { http_status: 503 },
    { http_status: 0 },
    { source_id: 'other' },
    { interval_seconds: 60 },
    { latency_ms: -1 },
    { latency_ms: 0.5 },
    { status: 'invalid' },
  ])
    assert.equal(read(change).status, 'unknown', JSON.stringify(change))
  const invalidDate = '2026-02-29T11:58:45Z'
  assert.equal(
    read({ checked_at: invalidDate, last_ok_at: invalidDate }, '2026-03-01T11:58:45Z').status,
    'unknown',
  )
  for (const sources of [
    [],
    [{ ...check, status: 'error' }],
    [{ ...check, status: 'offline' }],
    [{ ...check, mode: 'import' }],
    [{ ...check, status: 'quiet' }],
    [{ ...check, last_at: '' }],
    [{ ...check, checked_at: atLimit }],
    [{ ...check, trusted_request_id: true }],
    [{ ...check, format: 'app' }],
    [check, { ...check, id: 'other' }],
  ])
    assert.equal(checkState(registry({}, sources), atLimit).status, 'unknown')
})

test('failed, unconfirmed, paused and revoked checks stay distinct from application readiness', () => {
  const failure = { status: 'down', failures: 2, last_ok_at: '2026-01-14T11:00:00Z' }
  for (const [reason, http_status] of [
    ['timeout', 0],
    ['connection', 0],
    ['http', 503],
    ['http', 301],
  ]) {
    const bad = read({ ...failure, reason, http_status })
    assert.equal(bad.status, 'down')
    assert.equal(bad.reason, reason)
    assert.equal(bad.reading.failures, 2)
  }
  for (const [reason, http_status] of [
    ['timeout', 503],
    ['connection', 200],
    ['http', 204],
    ['identity', 200],
    ['identity', 503],
    ['other', 503],
  ]) {
    assert.equal(read({ ...failure, reason, http_status }).status, 'unknown')
  }
  for (const reason of ['identity', 'configuration', 'reader', 'stale']) {
    const state = read({ ...failure, reason, status: 'unknown' })
    assert.equal(state.status, 'unknown')
    assert.equal(state.reason, reason)
  }
  for (const status of ['paused', 'revoked']) {
    assert.equal(checkState(registry({}, [{ ...check, status }]), atLimit).status, status)
  }
  const waiting = { status: 'waiting', checked_at: '', last_ok_at: '', http_status: 0 }
  const pending = (last_ok_at = '') =>
    checkState(
      registry({ ...waiting, last_ok_at }, [{ ...check, status: 'waiting', checked_at: '' }]),
      atLimit,
    )
  assert.equal(pending().status, 'waiting')
  const resumed = pending(confirmed)
  assert.equal(resumed.status, 'waiting')
  assert.equal(resumed.lastOK, confirmed)
  assert.equal(resumed.reading, undefined)
  assert.equal(pending('2027-01-14T12:00:00Z').status, 'unknown')
  const old = { ...check, id: 'old', status: 'revoked' }
  assert.equal(checkState(registry({}, [old, check]), atLimit).status, 'up')
  assert.equal(checkState(registry({ source_id: old.id }, [old, check]), atLimit).status, 'unknown')
  assert.equal(statusName('healthy', t, 'availability'), 'Monitor working')
})

test('the client expires an old status across backgrounding without comparing machine clocks', () => {
  const received = { wall: 75123000, tick: 200.4 }
  assert.equal(checkLifetime(1000, received, received), 1000)
  assert.equal(checkLifetime(1000, received, { wall: 75123999, tick: 300 }), 1)
  assert.equal(checkLifetime(1000, received, { wall: 75123005, tick: 701 }), 500)
  assert.equal(checkLifetime(1000, received, { wall: 75125000, tick: 300 }), 0)
  assert.equal(checkLifetime(1000, received, { wall: 75120000, tick: 300 }), 0)
  assert.equal(checkLifetime(1000, received, { wall: 75123000, tick: 20 }), 0)
})

test('local observations have separate result text, log coverage and incident limits', () => {
  const event = {
    kind: 'availability',
    attrs: {
      reader: 'availability/1',
      resource: 'web',
      source_id: check.id,
      outcome: 'up',
      status: 200,
      latency_ms: 0,
    },
  }
  assert.equal(summary(event, t), 'Application ready · 200')
  assert.equal(resultName(event, ru), 'Приложение готово')
  for (const changes of [
    { outcome: 'identity' },
    { status: 401 },
    { reader: 'nginx/1' },
    { latency_ms: undefined },
    { outcome: 'unknown' },
  ]) {
    assert.notEqual(
      resultName({ ...event, attrs: { ...event.attrs, ...changes } }, t),
      'Application ready',
    )
  }
  const view = { events: [event], service: registry() }
  assert.equal(recentLiveResponse(view), false)
  assert.equal(trafficCoverage(view), 'stored')
  assert.equal(observation([check], t).active, 0)
  assert.equal(observation([{ ...check, status: 'offline' }], t).failed.length, 0)
  const rule = 'availability_failed'
  assert.equal(ruleName(rule, t), 'Local application readiness')
  assert.match(openQuestion(rule, ru), /извне/)
  assert.match(
    explain({ rule, status: 'open', reason: '', next: '' }, true).reason,
    /Две локальные проверки/,
  )
  assert.match(
    explain({ rule, status: 'recovered', reason: '', next: '' }, true).reason,
    /снова подтвердило/,
  )
  assert.match(
    reportNotes({ limitation_codes: ['local_check'], limitations: ['Local only.'] }, true)[0].text,
    /извне/,
  )
})

test('the general wizard prefers another site’s logs to an optional local check', () => {
  const monitor = { service: 'shop', format: 'availability', via: 'local-check' }
  const edge = { service: 'second', format: 'nginx' }
  const app = { service: 'second', format: 'app' }
  const node = { service: 'shop', format: 'linux' }
  const available = [monitor, app, edge]
  assert.equal(initialReader(available, 'shop', 'all'), edge)
  assert.equal(initialReader([monitor, app], 'shop', 'all'), app)
  assert.equal(initialReader([...available, node], 'shop', 'all'), node)
  assert.equal(initialReader([monitor], 'shop', 'all'), monitor)
  assert.equal(initialReader(available, 'shop', 'check'), monitor)
  assert.equal(initialReader(available, 'second', 'check'), undefined)
  assert.equal(initialReader(available, 'shop', 'http'), undefined)
  assert.equal(initialReader(available, 'second', 'http'), app)
  assert.equal(initialReader([], 'shop', 'all'), undefined)
})
