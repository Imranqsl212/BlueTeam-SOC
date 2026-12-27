import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  canEnable,
  canSetRetention,
  mayApply,
  periodLabel,
  periods,
  retentionRequest,
  scopedUsage,
  selectedPeriod,
  storageSize,
  validPreview,
} from './storage.ts'

const scope = { workspace: 'svc-shop', service: 'shop', profile: 'lite', role: 'local' }
const now = Date.parse('2026-01-15T12:00:00Z')
const data = {
  workspace: scope.workspace,
  service: scope.service,
  profile: scope.profile,
  manage: true,
  records: 1024,
  bytes: 1024 * 200,
  workspace_records: 1100,
  workspace_bytes: 1100 * 200,
  max_records: 100000,
  max_bytes: 128 * 1024 * 1024,
  disk: 'ok',
  reserve_bytes: 512 * 1024 * 1024,
  hours: 0,
  protected: 40,
  eligible: 0,
  oldest_at: '2026-01-05T13:15:55.000000002Z',
  last_sweep_at: '',
  expired: 0,
  workspace_expired: 100,
  max_expired: 500000,
  paused: '',
}
const plan = {
  workspace: data.workspace,
  service: data.service,
  hours: 24,
  preview_id: 'a'.repeat(64),
  expires_at: '2026-01-15T12:05:00.000000000Z',
  cutoff: '2026-01-14T12:00:00.123456789Z',
  eligible: 964,
  eligible_bytes: 964 * 200,
  protected: 40,
  batch_limit: 200,
}
const off = { ...plan, hours: 0, cutoff: '', eligible: 0, eligible_bytes: 0 }

test('the period selector accepts exactly the supported whole-hour values', () => {
  assert.deepEqual([...periods], [0, 1, 24, 168, 720, 2160])
  for (const value of periods) {
    assert.equal(selectedPeriod(String(value)), value)
    assert.ok(periodLabel(value, true))
    assert.ok(periodLabel(value, false))
  }
  for (const invalid of ['+1', ' 1', '01', '1e0', '24.0', '1d', '60', '-1', '', 0, null]) {
    assert.equal(selectedPeriod(invalid), undefined)
  }
  assert.equal(periodLabel(168, false), '7 days')
  assert.equal(periodLabel(2160, true), '90 дней')
  assert.equal(storageSize(128 * 1024 * 1024, false), '128 MiB')
  assert.equal(storageSize(1024, true), '1 КиБ')
  assert.equal(storageSize(1025, false), '1,025 B')
})

test('usage and active settings must belong to the selected service and profile', () => {
  assert.ok(scopedUsage(data, scope))
  assert.ok(scopedUsage({ ...data, records: 0, bytes: 0, protected: 0, oldest_at: '' }, scope))
  assert.ok(scopedUsage({ ...data, hours: 1, eligible: 984 }, scope))
  assert.equal(scopedUsage(undefined, scope), false)
  for (const fields of [
    { workspace: 'svc-second' },
    { service: 'second' },
    { profile: 'team' },
    { manage: 1 },
    { hours: 2 },
    { hours: 1, eligible: 985 },
    { eligible: 2 },
    { protected: 1025 },
    { bytes: -1 },
    { records: 1.5 },
    { disk: 'high' },
    { paused: 'maybe' },
    { max_bytes: 0 },
    { workspace_records: 1023 },
    { workspace_bytes: 1024 },
    { expired: 101 },
    { workspace_expired: Number.MAX_SAFE_INTEGER + 1 },
    { oldest_at: '' },
    { oldest_at: '2026-02-30T12:00:00Z' },
    { last_sweep_at: '2026-01-01T12:00:00' },
  ]) {
    assert.equal(scopedUsage({ ...data, ...fields }, scope), false, JSON.stringify(fields))
  }
})

test('Team stays read only even with an inconsistent grant, as do ungranted Lite users', () => {
  for (const profile of ['lite', 'team']) {
    for (const role of ['admin', 'local', 'analyst', 'approver', 'viewer']) {
      for (const manage of [true, false]) {
        const actor = { ...scope, profile, role }
        const state = { ...data, profile, manage }
        const allowed = profile === 'lite' && manage && ['admin', 'local'].includes(role)
        assert.equal(canSetRetention(state, actor), allowed)
        assert.equal(!!retentionRequest(actor, state, plan, 24, true, now), allowed)
      }
    }
  }
})

test('only a current scoped preview and a fresh explicit confirmation authorize a change', () => {
  assert.equal(validPreview(plan, data, 24), true)
  assert.deepEqual(retentionRequest(scope, data, plan, 24, true, now), {
    hours: 24,
    preview_id: plan.preview_id,
    confirm: true,
  })
  for (const consent of [undefined, 0, false, 1, 'true'])
    assert.equal(retentionRequest(scope, data, plan, 24, consent, now), undefined)
  for (const time of [Date.parse(plan.expires_at), Date.parse(plan.expires_at) + 1, NaN]) {
    assert.equal(retentionRequest(scope, data, plan, 24, true, time), undefined)
  }
  assert.equal(retentionRequest(scope, data, plan, 1, true, now), undefined)
  assert.equal(retentionRequest(scope, { ...data, hours: 24 }, plan, 24, true, now), undefined)
  assert.equal(retentionRequest(scope, data, undefined, 24, true, now), undefined)
  assert.equal(validPreview({ ...plan, hours: 48 }, data, 48), false)
  for (const fields of [
    { service: 'second' },
    { workspace: 'svc-second' },
    { preview_id: 'a'.repeat(63) },
    { preview_id: 'A'.repeat(64) },
    { hours: 1 },
    { eligible: -2 },
    { eligible_bytes: 0 },
    { eligible: 0 },
    { protected: 1.5 },
    { batch_limit: 0 },
    { cutoff: '' },
    { expires_at: '' },
    { cutoff: plan.expires_at },
  ]) {
    const value = { ...plan, ...fields }
    assert.equal(validPreview(value, data, 24), false, JSON.stringify(fields))
    assert.equal(retentionRequest(scope, data, value, 24, true, now), undefined)
  }
  assert.ok(retentionRequest(scope, data, { ...plan, eligible: 0, eligible_bytes: 0 }, 24, true, now))
})

test('a paused Lite policy can always be turned off after a new preview and consent', () => {
  for (const fields of [
    { paused: 'disk' },
    { paused: 'storage' },
    { paused: 'receipts_full' },
    { paused: 'profile' },
    { disk: 'reserve' },
    { disk: 'unavailable' },
    { workspace_expired: data.max_expired },
  ]) {
    const state = { ...data, hours: 168, ...fields }
    assert.equal(canEnable(state), false)
    assert.equal(mayApply(state, 24), false)
    assert.equal(retentionRequest(scope, state, plan, 24, true, now), undefined)
    assert.equal(retentionRequest(scope, state, off, 0, false, now), undefined)
    assert.equal(
      retentionRequest(scope, state, { ...off, eligible: 1, eligible_bytes: 200 }, 0, true, now),
      undefined,
    )
    assert.equal(
      retentionRequest(scope, state, { ...off, cutoff: plan.cutoff }, 0, true, now),
      undefined,
    )
    assert.deepEqual(retentionRequest(scope, state, off, 0, true, now), {
      hours: 0,
      preview_id: off.preview_id,
      confirm: true,
    })
  }
  assert.equal(retentionRequest(scope, data, off, 0, true, now), undefined)
})
