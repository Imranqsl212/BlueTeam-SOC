// The same ordinary browser journey is used for repeatable acceptance and
// the optional local demonstration. No HTTP calls are mocked.
import assert from 'node:assert/strict'
import { setTimeout as delay } from 'node:timers/promises'
import { browse, withBrowser } from './browser.mjs'
import { api, shop, protection, confirm, proposal, changeGrant } from './client.mjs'
import { until } from '../../ops/protection/processes.mjs'

export const noop = async () => {}

export async function clickDecision(ui, label, capture = noop) {
  const { page, button } = ui
  await button(label).click()
  const dialog = page.getByRole('dialog')
  const submit = button('Confirm decision', dialog)
  assert.ok(await submit.isDisabled())
  await dialog.getByText('/api/login', { exact: true }).first().waitFor()
  await dialog.getByLabel(/I confirm this exact action/).check()
  await capture('review', ui)
  const t0 = performance.now()
  await submit.click()
  await dialog.waitFor({ state: 'detached' })
  return t0
}

export async function realRead(lab, site, route) {
  assert.ok(['shop', 'second'].includes(site) && ['/api/orders', '/api/login'].includes(route))
  const port = lab.ports[site]
  const result = await fetch('http://127.0.0.1:' + port + route, {
    redirect: 'error',
    headers: { Connection: 'close' },
    signal: AbortSignal.timeout(3000),
  })
  if (result.status === 200) assert.deepEqual(await result.json(), { service: site, ready: true })
  else await result.body?.cancel()
  const version = result.headers.get('X-Blue-Version')
  assert.match(version, /^[a-f0-9]{64}$/)
  return {
    version,
    mode: result.headers.get('X-Blue-Mode'),
    status: result.status,
    decision: result.headers.get('X-Blue-Decision') || '',
  }
}

export function checkGateway(state, active, secondVersion) {
  assert.ok(state.verified)
  assert.equal(state.mode, active ? 'active' : 'observe')
  const expected = active ? [429, 'REJECTED'] : [200, 'REJECTED_DRY_RUN']
  const { login, decision, orders, second, second_version } = state.controls
  assert.deepEqual([login, decision], expected)
  assert.deepEqual([orders, second, second_version], [200, 200, secondVersion])
  assert.match(state.operation_id, /^[a-f0-9]{24}$/)
}

function ns(stamp) {
  const [whole, part] = stamp.slice(0, -1).split('.')
  return BigInt(Date.parse(whole + 'Z')) * 1000000n + BigInt((part || '').padEnd(9, '0'))
}
export function effectResult(effect) {
  const { before: b, after: a } = effect
  assert.ok(effect.comparable)
  assert.equal(b.to, a.from)
  const width = ns(a.to) - ns(a.from)
  assert.equal(ns(b.to) - ns(b.from), width)
  assert.ok(width > 0n && width <= 60000000000n)
  assert.ok(b.passed >= 2 && b.limited === 0 && b.orders >= 1 && b.order_success === b.orders)
  assert.ok(a.limited >= 1 && a.passed >= 1 && a.orders >= 1 && a.order_success === a.orders)
  assert.equal(a.errors + b.errors, 0)
  for (const v of [a, b]) {
    assert.equal(v.requests, v.passed + v.limited)
    assert.ok(v.p95_ms >= 0)
  }
  const metrics = ({ passed, limited, orders, order_success, errors, p95_ms }) => ({
    passed,
    limited,
    orders,
    order_success,
    errors,
    p95_ms,
  })
  return { window_ms: Number(width) / 1e6, before: metrics(b), after: metrics(a) }
}

export async function revokeReview(lab, caseID) {
  const analyst = api(lab, 'analyst')
  const issue = await analyst(shop + '/cases/' + caseID)
  await analyst(
    '/cases/' + caseID,
    { version: issue.case.version, note: 'Synthetic review marker', disposition: 'investigating' },
    200,
    'PATCH',
  )
  const pending = await proposal(lab, caseID)
  await analyst(protection + '/approve', confirm(pending), 403)
  await api(lab, 'viewer')(protection + '/approve', confirm(pending), 403)
  await api(lab, 'admin')(protection + '/approve', confirm(pending), 403)
  await changeGrant(lab, 'analyst', 'revoked')
  await analyst(shop + '/report?case=' + caseID, undefined, 403)
  await changeGrant(lab, 'analyst', 'analyst')
  await api(lab, 'approver')(protection + '/approve', confirm(pending), 409)
  const now = await analyst(protection)
  assert.equal(now.proposal.status, 'stale')
  assert.equal(now.policy.version, pending.policy_version)
}

// Require a matched order as well as a fresh observation interval. Capture
// the iteration's actual sample separation, including UI review time.
export async function manualJourney(
  lab,
  caseID,
  record,
  capture = noop,
  viewport = {},
  reviewCase = noop,
) {
  const admin = api(lab),
    analyst = api(lab, 'analyst'),
    approver = api(lab, 'approver')
  const second = await realRead(lab, 'second', '/api/orders')
  assert.deepEqual([second.mode, second.status], ['observe', 200])
  const dry = await admin(protection + '/observe', {})
  assert.ok(dry.preview.enough && dry.preview.would_limit > 0)
  assert.equal(dry.policy.mode, 'observe')
  let pending
  await withBrowser(async (browser) => {
    const { width, height } = viewport
    const options = { id: 'shop', caseID, browser, width, height }
    await browse(
      lab,
      'analyst',
      async (ui) => {
        const { page, button, service } = ui
        const dialog = page.getByRole('dialog')
        await button('Review protection', dialog).waitFor()
        await capture('case', ui)
        await reviewCase(ui)
        await button('Review protection', dialog).click()
        await button('Propose limit').waitFor()
        await capture('observation', ui)
        await clickDecision(ui, 'Propose limit', () => capture('proposal', ui))
        await service.getByText('Awaiting approval', { exact: true }).first().waitFor()
        assert.equal(await button('Approve and apply').count(), 0)
        pending = (await analyst(protection)).proposal
        assert.equal(pending.case_id, caseID)
        assert.equal(pending.proposer, lab.team ? 'analyst' : 'local')
        assert.equal(pending.status, 'pending')
        record('A05', {
          actor: pending.proposer,
          distinctApprover: Boolean(lab.team),
          profile: pending.profile,
          route: pending.route,
          seconds: pending.duration_seconds,
        })
        await capture('pending', ui)
      },
      options,
    )
    await browse(
      lab,
      'approver',
      async (ui) => {
        const { page, button, service } = ui
        await button('Review protection', page.getByRole('dialog')).click()
        await button('Approve and apply').waitFor()
        await capture('approval', ui)
        // A separate pair immediately before review puts observation rows
        // inside the measured interval, even on a slow browser startup.
        await admin(protection + '/observe', {})
        await delay(1150)
        const t0 = await clickDecision(ui, 'Approve and apply', capture)
        await service.getByRole('heading', { name: /Limit verified ·/ }).waitFor()
        const elapsed = performance.now() - t0
        const current = await approver(protection)
        checkGateway(current.policy, true, second.version)
        assert.equal(current.proposal.operation_id, pending.operation_id)
        assert.equal(current.proposal.approver, 'approver')
        assert.notEqual(current.proposal.proposer, current.proposal.approver)
        const check = await lab.inspectGateway()
        checkGateway(check, true, second.version)
        assert.equal(check.version, current.policy.version)
        const once = await approver(protection + '/approve', confirm(pending))
        assert.equal(once.policy.version, check.version)
        assert.equal(once.policy.expires_at, check.expires_at)
        const order = await realRead(lab, 'shop', '/api/orders')
        assert.deepEqual([order.status, order.mode, order.version], [200, 'active', check.version])
        const peer = await realRead(lab, 'second', '/api/orders')
        assert.deepEqual(peer, second)
        const effect = await until(
          async () => {
            const v = (await analyst(protection)).effect
            return (
              v.comparable &&
              v.before.passed >= 2 &&
              v.after.passed >= 1 &&
              v.after.limited >= 1 &&
              v.before.orders > 0 &&
              v.after.orders > 0 &&
              v
            )
          },
          'paired gateway intervals',
          12000,
        )
        record('A06', {
          verifiedByExecutor: true,
          login: check.controls.login,
          decision: check.controls.decision,
          fromClickToHeadingMs: elapsed,
          effect: effectResult(effect),
        })
        record('A07', { order: order.status, second: peer.status, sameSecondVersion: true })
        await capture('active', ui)
        await capture('effect', ui)
        const t1 = await clickDecision(ui, 'Roll back limit', () => capture('rollback', ui))
        await service.getByRole('heading', { name: /Observation restored ·/ }).waitFor()
        const rollbackMs = performance.now() - t1
        const stopped = await approver(protection + '/rollback', confirm(pending))
        checkGateway(stopped.policy, false, second.version)
        assert.equal(stopped.proposal.status, 'rolled_back')
        assert.equal(stopped.proposal.end_reason, 'manual')
        const after = await realRead(lab, 'shop', '/api/login')
        assert.equal(after.status, 200)
        assert.equal(after.mode, 'observe')
        await capture('restored', ui)
        const report = await until(async () => {
          const r = await analyst(shop + '/report?case=' + caseID)
          return r.operation?.status === 'rolled_back' && r.effect.comparable && r
        }, 'completed operation snapshot')
        assert.equal(report.operation.operation_id, pending.operation_id)
        assert.ok(report.history.some((v) => v.action === 'analyst_edit' && v.actor === 'analyst'))
        assert.ok(!JSON.stringify(report).includes('Synthetic review marker'))
        assert.ok(report.deliveries[0].accepted_at && report.deliveries[0].acknowledged_at)
        for (const action of ['approved', 'rollback_requested', 'rolled_back']) {
          assert.equal(
            report.history.filter((v) => v.action === action && v.operation_id === pending.operation_id)
              .length,
            1,
          )
        }
        record('manual', {
          status: stopped.proposal.status,
          fromClickToHeadingMs: rollbackMs,
          restored: after.status,
          effect: effectResult(report.effect),
        })
      },
      options,
    )
  })
  return second.version
}
