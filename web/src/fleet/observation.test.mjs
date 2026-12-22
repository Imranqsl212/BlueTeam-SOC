import assert from 'node:assert/strict'
import { test } from 'node:test'
import { deviceObservation } from './enrollment.ts'

const event = '2026-11-27T13:10:06.123456789Z'
const check = '2026-11-27T13:00:00Z'
const heartbeat = '2026-11-27T13:09:58.007Z'
const started = '2026-11-27T13:08:00Z'
const device = {
  status: 'online',
  profile: 'standard',
  events: 7,
  verified_at: check,
  last_event: event,
  last_process_start: '',
  readings: [],
}

test('registration, generic records and verification do not imply a heartbeat or process start', () => {
  const empty = { ...device, status: 'enrolled', events: 0, last_event: '', verified_at: '' }
  assert.equal(deviceObservation(empty, false).kind, 'enrolled')
  assert.equal(deviceObservation({ ...empty, status: 'online' }, false).kind, 'waiting')
  assert.equal(deviceObservation({ ...device, verified_at: '' }, false).kind, 'record')
  const result = deviceObservation(device, false)
  assert.equal(result.kind, 'verified')
  assert.equal(result.record, event)
  assert(!result.heartbeat && !result.started)
})

test('health has its own observation time and cannot infer a process start from the event count', () => {
  const health = { ...device, events: 253, readings: [{ ts: check }, { ts: heartbeat }] }
  const result = deviceObservation(health, false)
  assert.equal(result.kind, 'heartbeat')
  assert.equal(result.heartbeat, heartbeat)
  assert.equal(result.record, event)
  assert(!result.started)
  assert.match(deviceObservation({ ...health, profile: 'minimal' }, false).help, /minimal/i)
  assert.match(deviceObservation({ ...health, profile: 'minimal' }, true).help, /minimal/i)
  for (const ru of [true, false]) {
    const legacy = deviceObservation({ ...health, last_process_start: undefined }, ru)
    assert(!legacy.started)
    assert.match(legacy.help, ru ? /мониторинг/i : /live monitor/i)
  }
})

test('process_start is historical evidence and cannot override a disconnected or revoked status', () => {
  const row = { ...device, readings: [{ ts: heartbeat }], last_process_start: started }
  for (const [status, en, ru] of [
    ['offline', /connection|contact/i, /связ/i],
    ['expired', /expired/i, /ист[её]к/i],
    ['revoked', /revoked/i, /отозван/i],
  ]) {
    const result = deviceObservation({ ...row, status }, false)
    assert.equal(result.kind, 'process-start')
    assert.equal(result.started, started)
    assert.equal(result.heartbeat, heartbeat)
    assert.equal(result.record, event)
    assert.match(result.help, en)
    assert.match(deviceObservation({ ...row, status }, true).help, ru)
  }
})

test('invalid or incomplete timestamps do not create positive confirmations', () => {
  for (const ts of [undefined, '2026-11-27', '2026-02-31T11:00:00Z', [started], 0]) {
    const result = deviceObservation(
      { ...device, last_process_start: ts, last_event: ts, verified_at: ts, readings: [{ ts }] },
      false,
    )
    assert.equal(result.kind, 'record')
    assert(!result.record && !result.heartbeat && !result.started)
  }
  const empty = deviceObservation(
    { ...device, events: 0, last_process_start: started, readings: [{ ts: heartbeat }] },
    false,
  )
  assert.equal(empty.kind, 'waiting')
  assert(!empty.record && !empty.heartbeat && !empty.started)
})
