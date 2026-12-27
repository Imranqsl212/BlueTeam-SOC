import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  acceptedReceipt,
  lastSuccessfulCheck,
  peakErrors,
  regressionReason,
  siteRecord,
} from './daily.ts'
import { translate } from './model.ts'

const ts = '2026-09-22T09:45:00.008000001Z'
const next = '2026-09-22T09:45:00.008000002Z'

test('a newer heartbeat, attempt or record cannot stand in for a successful check', () => {
  const source = {
    id: 'node',
    mode: 'live',
    format: 'linux',
    checked_at: next,
    last_at: next,
    heartbeat_at: next,
  }
  const readiness = { source_id: 'probe', last_ok_at: ts }
  assert.equal(lastSuccessfulCheck(source, readiness), undefined)
  assert.equal(lastSuccessfulCheck({ ...source, last_ok_at: ts }, readiness), ts)
  assert.equal(lastSuccessfulCheck({ ...source, format: 'availability' }, readiness), undefined)
  assert.equal(lastSuccessfulCheck({ ...source, id: 'probe', format: 'availability' }, readiness), ts)
  assert.equal(lastSuccessfulCheck({ ...source, mode: 'import', last_ok_at: ts }), undefined)
})

test('a site receipt needs an HTTP request from the selected live export', () => {
  const source = { mode: 'live', format: 'nginx', id: 'edge', resource: 'front', accepted: 1 }
  const attrs = { source_id: 'edge', resource: 'front', reader: 'nginx/1' }
  const event = { kind: 'http_request', attrs, ingested: ts }
  for (const patch of [
    { mode: 'import' },
    { accepted: 0 },
    { status: 'revoked' },
    { format: 'linux' },
    { resource: 'other' },
    { id: 'example-nginx' },
  ])
    assert.equal(siteRecord({ ...source, ...patch }, [event]), undefined)
  for (const patch of [
    { kind: 'heartbeat' },
    { kind: 'reader_status' },
    { ingested: '' },
    { attrs: { ...attrs, reader: 'app/1' } },
    { attrs: { ...attrs, source_id: 'another' } },
  ])
    assert.equal(siteRecord(source, [{ ...event, ...patch }]), undefined)
  assert.equal(siteRecord({ ...source, status: 'offline' }, [event]), event)
})

test('channel confirmations distinguish tests, incident deliveries and stale retries', () => {
  const test = { kind: 'test', receiver: 'duty', status: 'accepted', accepted_at: ts }
  const accepted = { ...test, kind: 'incident' }
  const recovery = { ...accepted, kind: 'recovery', accepted_at: next }
  const page = [
    { ...test, accepted_at: '' },
    { ...test, status: 'retrying', accepted_at: next },
    test,
    accepted,
    recovery,
  ]
  assert.equal(acceptedReceipt(page, true), test)
  assert.equal(acceptedReceipt(page, false), recovery)
  assert.equal(acceptedReceipt([test], false), undefined)
  assert.equal(acceptedReceipt([accepted], true), undefined)
  assert.equal(acceptedReceipt([], true), undefined)
})

test('the most recent displayed 5xx peak retains precise server bounds', () => {
  const bucket = { from: ts, to: next, errors: 3, requests: 4 }
  assert.equal(peakErrors([{ errors: 3 }, bucket, { errors: 2 }]), bucket)
  assert.equal(peakErrors([{ errors: 0 }]), undefined)
  assert.equal(peakErrors([]), undefined)
})

test('regression guidance preserves new server reasons and translates known limitations', () => {
  const reason =
    'Review a complete set of linked gateway and application records with both 5xx and 2xx responses on this route.'
  assert.equal(regressionReason(reason, translate(false)), reason)
  assert.match(regressionReason(reason, translate(true)), /шлюза и приложения.*5xx.*2xx/)
  assert.match(regressionReason('', translate(true)), /недостаточно/)
  assert.equal(regressionReason('Future explanation.', translate(true)), 'Future explanation.')
})
