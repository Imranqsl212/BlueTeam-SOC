import assert from 'node:assert/strict'
import { test } from 'node:test'
import { validPlan, selection, sameSelection, saveRoute } from './notification-plan.ts'

const current = { receiver: 'duty', channel: 'webhook', enabled: false, min_severity: 'high' }
const proposed = { ...current, enabled: true }
const workspace = 'svc-shop'
const service = 'shop'
const revision = 'be'.repeat(32)
const base = {
  workspace,
  service,
  current,
  proposed,
  revision,
  from: '2026-03-14T12:10:00.123456789Z',
  to: '2026-03-15T12:10:00.123456788Z',
  rules: [
    { rule: 'auth_denials', severity: 'high', eligible: true },
    { rule: 'availability_failed', severity: 'medium', eligible: false },
  ],
  pending: 4,
  waiting: 1,
  sending: 2,
  capacity: 256,
  reviewed: 4,
  eligible: 2,
  training: 1,
  eligible_training: 1,
  truncated: false,
  examples: [
    {
      at: '2026-03-15T12:10:00.123456788Z',
      case_id: 'case-' + 'd'.repeat(24),
      rule: 'availability_failed',
      severity: 'low',
      action: 'recovered',
      training: false,
      eligible: true,
      reason: 'prior_incident',
    },
    {
      at: '2026-03-15T11:22:00Z',
      case_id: 'case-' + 'e'.repeat(24),
      rule: 'auth_denials',
      severity: 'high',
      action: 'corrected',
      training: false,
      eligible: false,
      reason: 'update_only',
    },
    {
      at: '2026-03-15T11:00:00Z',
      case_id: 'case-' + 'b'.repeat(24),
      rule: 'auth_denials',
      severity: 'high',
      action: 'opened',
      training: true,
      eligible: true,
      reason: 'above_threshold',
    },
    {
      at: '2026-03-14T12:10:00.123456789Z',
      case_id: 'case-' + 'c'.repeat(24),
      rule: 'auth_denials',
      severity: 'medium',
      action: 'opened',
      training: false,
      eligible: false,
      reason: 'below_threshold',
    },
  ],
}
const check = (plan) => validPlan(plan, workspace, service, current, selection(proposed))
const save = (plan, required = false) => saveRoute(workspace, service, current, proposed, plan, required)

test('a direct route save sends just three fields and a reviewed save keeps its own revision', () => {
  const expected = { receiver: 'duty', enabled: true, min_severity: 'high' }
  assert.deepEqual(selection({ ...proposed, extra: 1 }), expected)
  assert.equal(sameSelection(current, proposed), false)
  assert.equal(sameSelection(proposed, selection(proposed)), true)
  assert.deepEqual(save(undefined), expected)
  assert.equal(save(undefined, true), undefined)
  assert.equal(check(base), true)
  assert.deepEqual(save(base, true), { ...expected, revision })
  assert.equal(saveRoute(workspace, service, current, current, undefined, false), undefined)
  assert.equal(
    saveRoute(workspace, service, current, { ...proposed, receiver: 'other' }, undefined, false),
    undefined,
  )
  assert.equal(
    saveRoute(workspace, service, current, { ...proposed, min_severity: 'unknown' }, undefined, false),
    undefined,
  )
  // Queue movement does not change the route binding.
  assert.deepEqual(save({ ...base, pending: 256, waiting: 253, sending: 1 }), { ...expected, revision })
})

test('a preview is bound to its workspace, service, receiver, route controls and complete interval', () => {
  for (const delta of [
    { workspace: 'svc-other' },
    { service: 'second' },
    { current: { ...current, enabled: true } },
    { proposed: { ...proposed, min_severity: 'low' } },
    { current: { ...current, receiver: 'other' } },
    { proposed: { ...proposed, channel: 'unknown' } },
    { revision: 'X'.repeat(64) },
    { revision: '' },
    { from: 'bad' },
    { to: '2026-03-15T12:10:00.123456789Z' },
    { to: '2026-03-15T12:10:00Z' },
  ]) {
    const plan = { ...base, ...delta }
    assert.equal(check(plan), false)
    assert.equal(save(plan), undefined)
  }
})

test('an invalid sample cannot be shown as delivery evidence', () => {
  for (const delta of [
    { pending: 2 },
    { capacity: 3 },
    { waiting: -1 },
    { sending: 1.5 },
    { training: 0 },
    { eligible_training: 2 },
    { truncated: true },
    { eligible: 1 },
    { reviewed: 101 },
    { rules: [] },
    { examples: [] },
    { rules: [...base.rules, base.rules[0]] },
    { rules: [base.rules[0], { ...base.rules[1], eligible: true }] },
  ]) {
    assert.equal(check({ ...base, ...delta }), false)
  }
  for (const row of [
    { at: '2026-03-15T12:10:00.123456789Z' },
    { at: base.from },
    { reason: 'above_threshold' },
    { severity: 'unknown' },
    { action: 'opened' },
    { case_id: 'no-case' },
    { rule: 'other' },
    { training: true },
  ]) {
    assert.equal(
      check({ ...base, examples: [{ ...base.examples[0], ...row }, ...base.examples.slice(1)] }),
      false,
    )
  }
  const empty = { ...base, reviewed: 0, eligible: 0, training: 0, eligible_training: 0, examples: [] }
  assert.equal(check(empty), true)
  const noPrior = { ...base.examples[0], eligible: false, reason: 'no_prior_incident' }
  assert.equal(check({ ...base, eligible: 1, examples: [noPrior, ...base.examples.slice(1)] }), true)
})

test('pausing excludes incident and recovery notifications while retaining update-only reasons', () => {
  const enabled = { ...current, enabled: true }
  const paused = {
    ...base,
    current: enabled,
    proposed: current,
    eligible: 0,
    eligible_training: 0,
    rules: base.rules.map((rule) => ({ ...rule, eligible: false })),
    examples: base.examples.map((item) => ({
      ...item,
      eligible: false,
      reason: item.action === 'corrected' ? 'update_only' : 'paused',
    })),
  }
  assert.equal(validPlan(paused, workspace, service, enabled, current), true)
  assert.deepEqual(saveRoute(workspace, service, enabled, current, paused, true), {
    ...selection(current),
    revision,
  })
  paused.examples[0].reason = 'no_prior_incident'
  assert.equal(validPlan(paused, workspace, service, enabled, current), false)
})
