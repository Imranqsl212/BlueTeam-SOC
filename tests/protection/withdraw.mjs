// Each withdrawal gets a fresh private Team lab. Grant and reader changes
// are made through ordinary APIs, after a verified Nginx transition.
import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { createReadStream, existsSync } from 'node:fs'
import { setTimeout as delay } from 'node:timers/promises'
import { until } from '../../ops/protection/processes.mjs'
import { Lab } from '../../ops/protection/runtime.mjs'
import { browse } from './browser.mjs'
import { api, changeGrant, confirm, createService, proposal, protection, shop } from './client.mjs'
import { checkGateway, clickDecision, effectResult, realRead } from './journey.mjs'
import { revision } from './revision.mjs'

if (process.argv.length !== 2) throw new Error('Usage: node tests/protection/withdraw.mjs')
process.umask(0o077)
const duration = 35
const login = '/api/login'
const order = '/api/orders'
const profile = 'shop-login-1rps-v1'
const cases = ['analyst', 'nginx', 'approver']
const result = {
  profile: 'team-withdraw-v1',
  source: { start: revision() },
  started: new Date().toISOString(),
  platform: [process.platform, process.arch, process.version],
  duration_seconds: duration,
  status: 'FAIL',
  trials: [],
}
const start = performance.now()
let stage = 'setup'
const stop = new AbortController()
const interrupt = () => stop.abort()
for (const signal of ['SIGINT', 'SIGTERM']) process.once(signal, interrupt)

function step(name) {
  stage = name
  stop.signal.throwIfAborted()
}

function failure(error) {
  // Do not retain role tokens, response bodies, private paths or case IDs.
  const sites = [...String(error?.stack || '').matchAll(/\/([\w-]+\.mjs:\d+:\d+)/g)]
  const kind = stop.signal.aborted
    ? 'interrupted'
    : error?.name === 'TimeoutError' || /^Timed out waiting for /.test(error?.message)
      ? 'timeout'
      : error?.code === 'ERR_ASSERTION'
        ? 'mismatch'
        : 'error'
  return { stage, kind, sites: sites.slice(0, 5).map((m) => m[1]) }
}

async function binaries(lab) {
  const sha = {}
  for (const key of ['panel', 'gateway', 'nginx']) {
    const hash = createHash('sha256')
    for await (const bytes of createReadStream(lab.commands[key])) hash.update(bytes)
    sha[key] = hash.digest('hex')
  }
  return sha
}

function ns(stamp) {
  assert.match(stamp, /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d{1,9})?Z$/)
  const [whole, part = ''] = stamp.slice(0, -1).split('.')
  return BigInt(Date.parse(whole + 'Z')) * 1000000n + BigInt(part.padEnd(9, '0'))
}

// Fresh requests verify the data plane separately from a cached control set.
async function controls(lab, second, mode, version) {
  const pair = mode === 'active' ? [429, 'REJECTED'] : [200, 'REJECTED_DRY_RUN']
  for (let i = 0; i < 2; ++i) {
    const v = await realRead(lab, 'shop', login)
    assert.deepEqual([v.mode, v.version], [mode, version])
    if (!i && v.status === 200 && v.decision === 'PASSED') continue
    assert.deepEqual([v.status, v.decision], pair)
  }
  assert.deepEqual(await realRead(lab, 'shop', order), { mode, version, status: 200, decision: '' })
  for (const path of [login, order]) assert.deepEqual(await realRead(lab, 'second', path), second)
  return { repeated_login: pair[0], decision: pair[1], order: 200, second: 200, same_peer: true }
}

async function manualRollback(lab, pending, active) {
  return browse(
    lab,
    'approver',
    async (ui) => {
      const { button, page, service } = ui
      const dialog = page.getByRole('dialog')
      await button('Review protection', dialog).click()
      await service.getByRole('heading', { name: /Limit verified ·/ }).waitFor()
      const statuses = service.locator('.svc-controls dd')
      assert.deepEqual(await statuses.allTextContents(), ['429 REJECTED', '200', '200'])
      const summary = service.getByText('Versions and operation', { exact: true })
      await summary.click()
      const revisions = service
        .locator('details')
        .filter({ has: page.getByText('Versions and operation', { exact: true }) })
      for (const value of [pending.operation_id, active.version, active.controls.second_version]) {
        await revisions.getByText(value, { exact: true }).waitFor()
      }
      assert.ok(await button('Roll back limit').isEnabled())
      const writes = []
      page.on('request', (request) => {
        if (
          request.method() === 'POST' &&
          new URL(request.url()).pathname.startsWith('/api/v1' + protection + '/')
        ) {
          writes.push(new URL(request.url()).pathname)
        }
      })
      step('confirm_in_browser')
      const click = await clickDecision(ui, 'Roll back limit', async () => {
        for (const value of [pending.case_id, pending.operation_id, active.version, profile]) {
          await dialog.getByText(value, { exact: true }).first().waitFor()
        }
        step('submit_in_browser')
      })
      await service.getByRole('heading', { name: /Observation restored ·/ }).waitFor()
      const elapsed = performance.now() - click
      assert.deepEqual(await statuses.allTextContents(), ['200 REJECTED_DRY_RUN', '200', '200'])
      assert.equal(await button('Roll back limit').count(), 0)
      assert.deepEqual(writes, ['/api/v1' + protection + '/rollback'])
      return { role: 'approver', confirmed: true, writes: 1, click_to_heading_ms: Math.round(elapsed) }
    },
    { id: 'shop', caseID: pending.case_id },
  )
}

async function localExpiry(lab, active, peer) {
  step('stop_panel')
  await lab.stop('panel')
  assert.ok(!lab.children.has('panel'))
  assert.deepEqual(await realRead(lab, 'shop', order), {
    mode: 'active',
    version: active.version,
    status: 200,
    decision: '',
  })
  assert.deepEqual(await realRead(lab, 'second', login), peer)
  step('wait_without_panel')
  const remaining = Date.parse(active.expires_at) - Date.now()
  assert.ok(remaining > 0 && remaining <= duration * 1000)
  await delay(remaining, undefined, { signal: stop.signal })
  // A status request can process overdue expiry. Read both actual listeners
  // first, across the reload overlap, without consulting the executor.
  let candidate
  let since
  const readings = { pairs: 0, resets: 0 }
  const deadline = Date.parse(active.expires_at)
  const restored = await until(
    async () => {
      step('observe_without_panel')
      const v = await realRead(lab, 'shop', order)
      assert.deepEqual(await realRead(lab, 'second', login), peer)
      assert.deepEqual([v.status, v.decision], [200, ''])
      readings.pairs++
      if (v.mode === 'active') {
        assert.equal(v.version, active.version)
        if (candidate) readings.resets++
        readings.last_active_ms = Date.now() - deadline
        candidate = undefined
        return false
      }
      assert.equal(v.mode, 'observe')
      assert.notEqual(v.version, active.version)
      if (candidate !== v.version) {
        candidate = v.version
        since = performance.now()
        readings.first_observe_ms ??= Date.now() - deadline
      }
      if (performance.now() - since < 150) return false
      readings.stable_observe_ms = Date.now() - deadline
      return v
    },
    'stable automatic return with no panel',
    10000,
  )
  const probes = await controls(lab, peer, restored.mode, restored.version)
  const observed = await lab.inspectGateway()
  checkGateway(observed, false, peer.version)
  assert.equal(observed.version, restored.version)
  assert.equal(observed.end_reason, 'expired')
  assert.ok(ns(observed.ended_at) >= ns(active.expires_at))
  step('restart_panel')
  await lab.startPanel()
  await api(lab, 'approver')(protection, undefined, 403)
  return { probes, observed, readings }
}

async function withdrawn(admin, kind) {
  if (kind === 'nginx') {
    const sources = (await admin(shop)).service.sources
    const reader = sources.find((v) => v.id === 'nginx')
    assert.equal(reader.status, 'revoked')
    assert.equal(reader.format, 'nginx')
    assert.ok(reader.accepted > 0)
    return reader.accepted
  }
  const grants = await admin('/team/grants')
  const user = grants.find((m) => m.actor === kind)
  assert.equal(user.policy, kind)
  assert.equal(user.role, '')
  assert.ok(Number(user.revision) > 0)
  return user.revision
}

async function checkReport(admin, pending, active, restored, manual) {
  const expected = manual ? 'rolled_back' : 'expired'
  const report = await until(
    async () => {
      const r = await admin(shop + '/report?case=' + pending.case_id)
      return r.operation?.status === expected && r
    },
    'recorded operation after withdrawal',
    15000,
  )
  const op = report.operation
  assert.equal(op.operation_id, pending.operation_id)
  assert.equal(op.case_id, pending.case_id)
  assert.equal(op.original_version, pending.policy_version)
  assert.equal(op.active_version, active.version)
  assert.equal(op.last_version, restored.version)
  assert.equal(op.second_version, active.controls.second_version)
  assert.equal(op.duration_seconds, duration)
  assert.equal(op.end_reason, restored.end_reason)
  assert.equal(ns(op.started_at), ns(active.started_at))
  assert.equal(ns(op.ended_at), ns(restored.ended_at))
  const events = report.history.filter((v) => v.operation_id === pending.operation_id).reverse()
  const actions = [
    ['proposed', 'analyst', pending.policy_version],
    ['approved', 'approver', pending.policy_version],
    ['active', 'gateway', active.version],
    ...(manual ? [['rollback_requested', 'approver', active.version]] : []),
    [expected, 'gateway', restored.version],
  ]
  if (events.at(-1)?.action === 'effect_confirmed')
    actions.push(['effect_confirmed', 'reader', restored.version])
  assert.deepEqual(
    events.map((v) => [v.action, v.actor, v.version]),
    actions,
  )
  return { history: events.map((v) => v.action), final_comparable: report.effect.comparable }
}

async function exercise(lab, trial) {
  await lab.start()
  assert.deepEqual([...lab.children.keys()].sort(), ['gateway', 'panel', 'postgres', 'receiver'])
  step('connect')
  const admin = api(lab)
  const approver = api(lab, 'approver')
  for (const site of ['shop', 'second']) await createService(lab, site, ['nginx', 'app'])
  assert.equal((await admin(shop + '/exercise', { set: 'incident' })).accepted, 20)
  const { cases: incidents } = await admin(shop)
  assert.equal(incidents.length, 1)
  const [issue] = incidents
  assert.deepEqual(
    [issue.rule, issue.confidence, issue.example, issue.status],
    ['auth_denials', 'paired', true, 'open'],
  )
  const peer = await realRead(lab, 'second', order)
  assert.deepEqual([peer.mode, peer.status, peer.decision], ['observe', 200, ''])
  step('review')
  const dry = await admin(protection + '/observe', {})
  assert.ok(dry.preview.enough && dry.preview.would_limit > 0)
  const pending = await proposal(lab, issue.id)
  const review = await approver(protection + '?case=' + issue.id)
  assert.ok(review.can_approve && review.preview.enough)
  assert.deepEqual(review.proposal, pending)
  assert.deepEqual(
    [
      pending.service,
      pending.environment,
      pending.route,
      pending.profile,
      pending.duration_seconds,
      pending.evidence_version,
      pending.policy_version,
    ],
    ['shop', 'production', login, profile, duration, issue.case.version, dry.policy.version],
  )
  await delay(1150, undefined, { signal: stop.signal })
  step('activate')
  const approved = await approver(protection + '/approve', confirm(pending))
  const active = approved.policy
  checkGateway(active, true, peer.version)
  assert.equal(active.operation_id, pending.operation_id)
  assert.notEqual(active.version, pending.policy_version)
  assert.equal(ns(active.expires_at) - ns(active.started_at), BigInt(duration) * 1000000000n)
  assert.equal(approved.proposal.status, 'active')
  assert.equal(approved.proposal.approver, 'approver')
  assert.deepEqual(await lab.inspectGateway(), active)
  const once = await approver(protection + '/approve', confirm(pending))
  assert.deepEqual(once.policy, active)
  trial.active = await controls(lab, peer, 'active', active.version)
  step('effect_before_withdrawal')
  const visible = await until(async () => {
    const { effect } = await approver(protection)
    return (
      effect.comparable &&
      effect.before.orders &&
      effect.after.orders &&
      effect.before.passed >= 2 &&
      effect.after.passed >= 1 &&
      effect.after.limited >= 1 &&
      effect
    )
  }, 'equal windows before the permission change')
  trial.effect = effectResult(visible)

  step('withdraw')
  const kind = trial.withdraw
  const manual = kind !== 'approver'
  if (kind === 'nginx') await admin(shop + '/sources/nginx/revoke', {})
  else {
    await changeGrant(lab, kind, 'revoked')
    await api(lab, kind)(protection, undefined, 403)
  }
  const stored = await withdrawn(admin, kind)
  step('role_checks')
  const denied = ['viewer', 'admin', 'analyst']
  if (!manual) denied.push('approver')
  for (const role of denied) await api(lab, role)(protection + '/rollback', confirm(pending), 403)
  trial.denied_roles = denied
  const current = await (manual ? approver : admin)(protection + '?case=' + pending.case_id)
  assert.equal(current.can_rollback, manual)
  assert.equal(current.proposal.status, 'active')
  assert.deepEqual(current.policy, active)
  assert.deepEqual(await lab.inspectGateway(), active)
  let restored
  if (manual) {
    step('review_in_browser')
    trial.ui = await manualRollback(lab, pending, active)
    restored = await lab.inspectGateway()
    checkGateway(restored, false, peer.version)
    assert.equal(restored.end_reason, 'manual')
    trial.restored = await controls(lab, peer, 'observe', restored.version)
    const again = await approver(protection + '/rollback', confirm(pending))
    assert.deepEqual(again.policy, restored)
  } else {
    const { probes, observed, readings } = await localExpiry(lab, active, peer)
    trial.listener_samples = readings
    restored = observed
    trial.restored = probes
    trial.panel_stopped_until_restored = true
    trial.expiry_confirmation_ms = Number(ns(restored.ended_at) - ns(active.expires_at)) / 1e6
  }
  assert.equal(restored.operation_id, pending.operation_id)
  assert.equal(restored.started_at, active.started_at)
  assert.equal(restored.expires_at, active.expires_at)
  assert.notEqual(restored.version, active.version)
  assert.notEqual(restored.version, pending.policy_version)

  step('audit')
  trial.report = await checkReport(admin, pending, active, restored, manual)
  const final = await admin(protection)
  assert.equal(final.can_rollback, false)
  assert.equal(final.proposal.status, manual ? 'rolled_back' : 'expired')
  assert.deepEqual(final.policy, restored)
  assert.equal(await withdrawn(admin, kind), stored)
  if (kind === 'nginx') {
    assert.equal(trial.report.final_comparable, false)
    assert.equal((await api(lab, 'analyst')(protection)).can_propose, false)
  }
  assert.deepEqual(await lab.inspectGateway(), restored)
  step('binary_identity')
  assert.deepEqual(await binaries(lab), result.sha256)
}

for (const withdraw of cases) {
  const trial = { withdraw, status: 'FAIL', cleaned: false }
  result.trials.push(trial)
  const begin = performance.now()
  let lab
  try {
    step('startup')
    lab = new Lab({ team: true, mixed: true, duration })
    const hashes = await binaries(lab)
    result.sha256 ??= hashes
    assert.deepEqual(hashes, result.sha256)
    await exercise(lab, trial)
  } catch (err) {
    trial.failure = failure(err)
  } finally {
    // The whole disposable lab is always retired. A failed observation
    // cannot authorize an extra decision or a change of role.
    stage = 'cleanup'
    try {
      if (lab) {
        await lab.close()
        assert.ok(lab.children.size === 0 && !existsSync(lab.root))
        trial.cleaned = true
      }
    } catch (err) {
      trial.cleanup_failure = failure(err)
    }
    trial.elapsed_ms = Math.round(performance.now() - begin)
  }
  if (trial.failure || !trial.cleaned || stop.signal.aborted) break
  trial.status = 'PASS'
  process.stderr.write('Withdrawal checked: ' + withdraw + '\n')
}
result.source.end = revision()
result.elapsed_ms = Math.round(performance.now() - start)
if (result.trials.length === cases.length && result.trials.every((v) => v.status === 'PASS'))
  result.status = 'PASS'
else process.exitCode = 1
console.log(JSON.stringify(result))
