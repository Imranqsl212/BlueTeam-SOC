import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  confirmation,
  effectBounds,
  effectDuration,
  equalSeconds,
  equivalentWindows,
  orderShare,
  probes,
  protectionMode,
  sameConfirmation,
  share,
} from './protection.ts'
import { labReady, translate } from './model.ts'
import { confidenceName, explain, ruleName } from './signals.ts'

const target = { id: 'shop', environment: 'production', name: 'Shop' }
const now = Date.parse('2026-02-18T18:00:00Z')
const caseID = 'case-' + 'd'.repeat(24)
const initial = {
  available: true,
  route: '/api/login',
  profile: 'login',
  duration_seconds: 600,
  policy: {
    mode: 'observe',
    version: 'v1',
    verified: true,
    controls: { login: 0, orders: 0, second: 0 },
  },
  can_propose: true,
}
const proposal = {
  id: 'proposal-3',
  revision: '1',
  case_id: caseID,
  profile: 'login',
  service: 'shop',
  environment: 'production',
  status: 'pending',
  policy_version: 'v1',
  evidence_version: 1,
  reason: 'Temporary profile',
  route: '/api/login',
  proposer: 'team-a',
  expires_at: new Date(now + 600_000).toISOString(),
  duration_seconds: 600,
}
const pending = { ...initial, proposal, can_approve: true, can_cancel: true, can_propose: false }
const active = {
  ...initial,
  can_rollback: true,
  proposal: {
    ...proposal,
    operation_id: 'operation-2',
    status: 'active',
    started_at: new Date(now).toISOString(),
  },
  policy: {
    mode: 'active',
    started_at: new Date(now).toISOString(),
    expires_at: new Date(now + 600000).toISOString(),
    version: 'v2',
    verified: true,
    operation_id: 'operation-2',
    controls: { login: 429, decision: 'REJECTED', orders: 200, second: 200, second_version: 's2' },
  },
}
const restored = {
  ...initial,
  proposal: { ...active.proposal, status: 'rolled_back' },
  policy: {
    ...active.policy,
    mode: 'observe',
    version: 'v3',
    ended_at: new Date(now + 7000).toISOString(),
    end_reason: 'manual',
    controls: { ...active.policy.controls, login: 200, decision: 'REJECTED_DRY_RUN' },
  },
}
const mode = (data) => protectionMode(data, target, caseID)
const review = (decision, data) => confirmation(decision, data, target, caseID, now)

test('Lab checks require both trusted live readers and a confirmed first record', () => {
  const first_at = new Date(now).toISOString()
  const sources = ['nginx', 'app'].map((format) => ({
    format,
    id: format,
    accepted: 1,
    mode: 'live',
    trusted_request_id: true,
    status: 'healthy',
    first_at,
  }))
  const catalog = {
    capabilities: { lab: true, manage: true },
    connectors: sources.map((s) => ({
      service: 'shop',
      environment: 'production',
      format: s.format,
      source: s.id,
      lab: true,
    })),
  }
  const service = { ...target, sources, gateway: 'configured' }
  assert.ok(labReady(catalog, service))
  assert.ok(!labReady({ ...catalog, capabilities: { manage: false, lab: true } }, service))
  assert.ok(!labReady(catalog, { ...service, id: 'second' }))
  assert.ok(!labReady({ ...catalog, connectors: catalog.connectors.slice(1) }, service))
  for (const patch of [
    { status: 'paused' },
    { mode: 'import' },
    { trusted_request_id: false },
    { first_at: '' },
    { accepted: 0 },
  ])
    assert.ok(!labReady(catalog, { ...service, sources: [sources[0], { ...sources[1], ...patch }] }))
})

test('An active journal needs the same gateway operation, version and all control responses', () => {
  assert.equal(mode(initial), 'observe')
  assert.equal(probes(initial.policy), 'none')
  assert.equal(mode(pending), 'observe')
  assert.equal(mode(active), 'active')
  assert.equal(mode({ ...active, proposal: undefined }), 'unconfirmed')
  assert.equal(mode({ ...active, available: false }), 'unconfirmed')
  assert.equal(mode({ ...active, policy: undefined }), 'unconfirmed')
  for (const patch of [
    { version: '' },
    { version: 'v1' },
    { started_at: '' },
    { expires_at: new Date(now + 599999).toISOString() },
    { verified: false },
    { operation_id: 'different' },
    { mode: 'observe' },
  ])
    assert.equal(mode({ ...active, policy: { ...active.policy, ...patch } }), 'unconfirmed')
  for (const change of [
    { login: 200 },
    { decision: 'PASSED' },
    { second_version: '' },
    { orders: 500 },
    { orders: 204 },
    { second: 201 },
    { second: 429 },
  ])
    assert.equal(
      mode({
        ...active,
        policy: { ...active.policy, controls: { ...active.policy.controls, ...change } },
      }),
      'unconfirmed',
    )
  for (const patch of [
    { case_id: 'other' },
    { service: 'second' },
    { environment: 'stage' },
    { route: '/api/orders' },
    { status: 'applying' },
  ])
    assert.equal(mode({ ...active, proposal: { ...active.proposal, ...patch } }), 'unconfirmed')
  assert.equal(mode({ ...active, policy: { ...active.policy, mode: 'conflict' } }), 'conflict')
  assert.equal(mode({ ...initial, available: false, policy: { mode: 'unavailable' } }), 'unavailable')
})

test('Rollback or expiry needs a new observation check, expiry of an unused proposal has no effect', () => {
  assert.equal(mode(restored), 'restored')
  assert.equal(
    mode({
      ...restored,
      proposal: { ...restored.proposal, status: 'expired' },
      policy: { ...restored.policy, end_reason: 'expired' },
    }),
    'restored',
  )
  for (const patch of [
    { ended_at: '' },
    { end_reason: 'other' },
    { controls: { ...restored.policy.controls, login: 401 } },
  ])
    assert.equal(mode({ ...restored, policy: { ...restored.policy, ...patch } }), 'unconfirmed')
  assert.equal(mode({ ...pending, proposal: { ...proposal, status: 'expired' } }), 'observe')
  assert.equal(
    mode({ ...restored, policy: { ...restored.policy, controls: active.policy.controls } }),
    'unconfirmed',
  )
  assert.equal(mode({ ...restored, policy: { ...restored.policy, operation_id: '' } }), 'unconfirmed')
  assert.equal(review('rollback', restored), undefined)
  assert.equal(review('rollback', active).body.id, proposal.id)
  assert.equal(review('rollback', { ...active, can_rollback: false }), undefined)
})

test('Confirmation snapshots cannot silently adopt new evidence, revisions, policies or roles', () => {
  assert.deepEqual(review('propose', initial).body, { case_id: caseID, policy_version: 'v1' })
  assert.equal(review('propose', { ...initial, can_propose: false }), undefined)
  assert.equal(review('propose', pending), undefined)
  assert.equal(review('propose', active), undefined)
  const snapshot = review('approve', pending)
  assert.deepEqual(snapshot.body, { id: proposal.id, revision: '1', confirm: true })
  assert.ok(sameConfirmation(snapshot, review('approve', pending)))
  assert.ok(!sameConfirmation(snapshot, review('cancel', pending)))
  assert.equal(review('cancel', { ...pending, can_cancel: false }), undefined)
  assert.equal(review('approve', { ...pending, can_approve: false }), undefined)
  for (const change of [
    { policy_version: 'old' },
    { duration_seconds: 1 },
    { revision: '' },
    { expires_at: 'invalid' },
    { expires_at: new Date(now).toISOString() },
  ])
    assert.equal(review('approve', { ...pending, proposal: { ...proposal, ...change } }), undefined)
  for (const change of [
    { revision: '2' },
    { evidence_version: 2 },
    { reason: 'Changed' },
    { proposer: 'other' },
  ])
    assert.ok(
      !sameConfirmation(
        snapshot,
        review('approve', { ...pending, proposal: { ...proposal, ...change } }),
      ),
    )
})

test('Effect comparisons require valid, equal and disjoint measured intervals', () => {
  const metric = { from: '2026-02-18T18:00:00Z', to: '2026-02-18T18:01:00Z', requests: 4, success: 3 }
  const effect = {
    comparable: true,
    before: metric,
    after: { ...metric, from: metric.to, to: '2026-02-18T18:02:00Z' },
  }
  assert.equal(share(metric), 0.75)
  assert.equal(share({ ...metric, success: 0 }), 0)
  for (const bad of [
    { requests: 0 },
    { requests: -1 },
    { success: 5 },
    { success: NaN },
    { success: undefined },
  ])
    assert.equal(share({ ...metric, ...bad }), null)
  assert.ok(equivalentWindows(effect))
  assert.ok(!equivalentWindows({ ...effect, comparable: false }))
  for (const bad of [metric, { requests: 0 }, { from: 'invalid' }, { to: '2026-02-18T18:02:01Z' }])
    assert.ok(!equivalentWindows({ ...effect, after: { ...effect.after, ...bad } }))
})

test('Known signal templates localize facts and history while unknown evidence stays literal', () => {
  const ru = translate(true)
  const signal = {
    rule: 'auth_denials',
    reason:
      'The application and proxy confirm 4 refusals among 8 requests to this route in 60 seconds. The preceding minute had 1 of 6.',
    next: 'Check',
    status: 'open',
  }
  assert.match(explain(signal, true).reason, /4 из 8.+1 из 6/)
  assert.equal(explain(signal, false).reason, signal.reason)
  assert.deepEqual(explain({ ...signal, rule: 'new_rule' }, true), {
    reason: signal.reason,
    next: 'Check',
  })
  assert.equal(ruleName('auth_denials', ru), 'Отказы входа')
  assert.equal(ruleName('constructor', ru), 'constructor')
  assert.equal(confidenceName('custom', ru), 'custom')
  assert.match(
    explain({ ...signal, rule: 'service_stopped', status: 'recovered' }, true).reason,
    /вновь запустилась/,
  )
})

test('Ordinary order success uses its own observations, independent of login traffic', () => {
  const metric = { orders: 10, order_success: 8, requests: 20, success: 10 }
  assert.equal(orderShare(metric), 0.8)
  assert.equal(share(metric), 0.5)
  assert.equal(orderShare({ ...metric, order_success: 0 }), 0)
  for (const changes of [
    { orders: 0 },
    { orders: 2 },
    { orders: undefined },
    { orders: 9.2 },
    { order_success: undefined },
    { order_success: -1 },
    { order_success: 0.5 },
  ])
    assert.equal(orderShare({ ...metric, ...changes }), null)
})

test('the same 8.4 second span can look like nine seconds then eight if seconds are truncated', () => {
  const a = '2026-02-18T17:16:20.700000007Z'
  const b = '2026-02-18T17:16:29.100000007Z'
  const c = '2026-02-18T17:16:37.500000007Z'
  const metric = { requests: 4, success: 3 }
  const before = { ...metric, from: a, to: b }
  const after = { ...metric, from: b, to: c }
  const effect = { comparable: true, before, after }
  assert.equal(effectDuration(effect), 8.4)
  assert.equal(equalSeconds(effect, false), '8.400')
  assert.equal(equalSeconds(effect, true), '8,400')
  assert.deepEqual(effectBounds(before), {
    start: '17:16:20.700',
    end: '17:16:29.100',
    exact: '[' + a + ', ' + b + ')',
  })
  assert.deepEqual(effectBounds(after), {
    start: '17:16:29.100',
    end: '17:16:37.500',
    exact: '[' + b + ', ' + c + ')',
  })
  assert.equal(effectBounds({ ...before, from: 'bad' }), undefined)
  for (const change of [
    { comparable: false },
    { comparable: 'true' },
    { reason: 'source_gap' },
    { reason: 'mixed_modes' },
    { after: { ...after, to: '2026-02-18T17:16:37.500000008Z' } },
    {
      after: { ...after, from: '2026-02-18T17:16:29.100000008Z', to: '2026-02-18T17:16:37.500000008Z' },
    },
    {
      after: { ...after, from: '2026-02-18T17:16:29.100000006Z', to: '2026-02-18T17:16:37.500000006Z' },
    },
    {
      before: { ...before, from: '2026-02-18T17:16:20Z', to: '2026-02-18T17:16:29Z' },
      after: { ...after, from: '2026-02-18T17:16:29Z', to: '2026-02-18T17:16:37Z' },
    },
    {
      before: { ...before, from: '2026-02-18T17:16:29.099500007Z' },
      after: { ...after, to: '2026-02-18T17:16:29.100500007Z' },
    },
    {
      before: { ...before, from: '2026-02-18T17:15:28.100000007Z' },
      after: { ...after, to: '2026-02-18T17:17:30.100000007Z' },
    },
  ]) {
    assert.equal(equalSeconds({ ...effect, ...change }, false), undefined)
    assert.equal(equivalentWindows({ ...effect, ...change }), false)
  }
})
