import { test } from 'node:test'
import assert from 'node:assert/strict'
import { retryPlan, sameRetry, receiptReason } from './delivery.ts'
import { translate } from './model.ts'

const failed = {
  id: 'f'.repeat(64),
  receiver: 'duty',
  kind: 'incident',
  case_id: 'case-' + 'a'.repeat(24),
  rule: 'auth_denials',
  route: '/api/login',
  severity: 'high',
  status: 'failed',
  attempts: 4,
  retryable: true,
  retry_count: 0,
  reason: 'receiver_busy',
  created_at: '2026-01-01T00:00:00Z',
  accepted_at: '',
  acknowledged_at: '',
}

test('Only a current failed delivery explicitly allowed by the server can be retried by a manager', () => {
  const plan = retryPlan(failed, true)
  assert.equal(plan.cycle, 1)
  assert.ok(retryPlan({ ...failed, kind: 'recovery', reason: 'receiver_unavailable' }, true))
  assert.ok(retryPlan({ ...failed, reason: 'delivery_unconfirmed', retry_count: 2 }, true))
  assert.ok(retryPlan({ ...failed, reason: 'receiver_storage_unavailable' }, true))
  assert.equal(retryPlan(failed, false), undefined)
  assert.equal(retryPlan(undefined, true), undefined)
  for (const change of [
    { id: 'bad' },
    { case_id: '' },
    { receiver: '' },
    { kind: 'test' },
    { kind: 'other' },
    { status: 'accepted' },
    { status: 'queued' },
    { status: 'sending' },
    { status: 'retrying' },
    { attempts: 0 },
    { attempts: 1.5 },
    { retry_count: 3 },
    { retry_count: -1 },
    { retry_count: 1.5 },
    { retryable: false },
    { retryable: undefined },
    { retryable: 1 },
    { accepted_at: failed.created_at },
    { acknowledged_at: failed.created_at },
    { reason: 'receiver_rejected' },
    { reason: 'stale_case' },
  ]) {
    assert.equal(retryPlan({ ...failed, ...change }, true), undefined)
  }
})

test('Retry consent expires after a role, episode, receiver or receipt change', () => {
  const plan = retryPlan(failed, true)
  assert.ok(sameRetry(plan, retryPlan({ ...failed }, true)))
  assert.equal(sameRetry(plan, retryPlan(failed, false)), false)
  for (const change of [
    { id: 'e'.repeat(64) },
    { attempts: 8 },
    { retry_count: 1 },
    { severity: 'medium' },
    { receiver: 'secondary' },
    { kind: 'recovery' },
    { route: '/api/reset' },
    { case_id: 'case-' + 'b'.repeat(24) },
    { reason: 'delivery_unconfirmed' },
    { retryable: false },
  ]) {
    assert.equal(sameRetry(plan, retryPlan({ ...failed, ...change }, true)), false)
  }
})

test('Receiver errors distinguish an unconfirmed response from a channel rejection', () => {
  const en = translate(false)
  const ru = translate(true)
  assert.match(receiptReason('delivery_unconfirmed', en), /no confirmed receipt/)
  assert.match(receiptReason('receiver_rejected', en), /declined/)
  assert.match(receiptReason('receiver_storage_unavailable', en), /inbox capacity/)
  assert.match(receiptReason('receiver_storage_unavailable', ru), /свободное место/)
  assert.match(receiptReason('incident_not_accepted', ru), /исходное уведомление/)
  assert.match(receiptReason('stale_case', ru), /Дело изменилось/)
  assert.equal(receiptReason('new_result', en), 'new_result')
})
