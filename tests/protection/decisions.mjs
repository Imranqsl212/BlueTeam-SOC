// Measure fixed, explicitly reviewed Team decisions in the disposable
// two-site lab. Never take a target, role, duration, route or policy as input.
import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { existsSync, lstatSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { parseArgs } from 'node:util'
import { until } from '../../ops/protection/processes.mjs'
import { Lab } from '../../ops/protection/runtime.mjs'
import { api, confirm, createService, proposal, protection, shop } from './client.mjs'
import { checkGateway, effectResult, realRead } from './journey.mjs'
import { Metrics } from './metrics.mjs'

process.umask(0o077)
const {
  values: { smoke },
} = parseArgs({ options: { smoke: { type: 'boolean' } } })
const cycles = smoke ? 2 : 10
const login = '/api/login',
  orders = '/api/orders'
const profile = 'shop-login-1rps-v1'
const metrics = new Metrics(
  Object.fromEntries(
    ['apply', 'rollback'].flatMap((verb) => {
      const begin = 'before approver POST ' + (verb === 'apply' ? '/approve' : '/rollback')
      const accepted = 'matching proposal, state and controls checked in API response'
      const observed = 'fresh gateway status and both running revisions checked via local CLI'
      const end = 'five fresh HTTP reads checked across both sites'
      return [
        [verb, [begin, end]],
        [verb + '_response', [begin, accepted]],
        [verb + '_readback', [accepted, observed]],
        [verb + '_controls', [observed, end]],
      ]
    }),
  ),
)

const started = metrics.now()
const result = {
  profile: 'team-decisions-v1',
  status: 'FAIL',
  trial: smoke ? 'smoke' : 'full',
  started: new Date().toISOString(),
  platform: process.platform,
  arch: process.arch,
  node: process.version,
  team: true,
  gateway_profile: profile,
  duration_seconds: 600,
  cycles,
  completed: 0,
  observations: [],
  cleanup: { stopped: false, removed: false },
}
let phase = 'startup',
  cycle = 0,
  interrupted = false
let lab, pending, second, issue, approver, analyst, admin
const operations = new Map()
const ids = new Set(),
  revisions = new Set(),
  versions = new Set()
for (const sig of ['SIGINT', 'SIGTERM'])
  process.on(sig, () => {
    interrupted = true
  })

function step(name) {
  phase = name
  if (interrupted) throw new Error('Interrupted')
}

function failure(error) {
  // Never persist request bodies, credentials, paths or command diagnostics.
  const locations = [...String(error?.stack ?? '').matchAll(/\/([\w-]+\.mjs:\d+:\d+)/g)]
    .slice(0, 4)
    .map((m) => m[1])
  const kind = interrupted
    ? 'interrupted'
    : error?.code === 'ERR_ASSERTION'
      ? 'mismatch'
      : error?.name === 'TimeoutError' || /^Timed out waiting for /.test(error?.message)
        ? 'timeout'
        : 'error'
  return { cycle, phase, kind, locations }
}

function digests() {
  return Object.fromEntries(
    ['panel', 'gateway', 'nginx'].map((key) => [
      key,
      createHash('sha256').update(readFileSync(lab.commands[key])).digest('hex'),
    ]),
  )
}

function remember(seen, value, pattern = /^[0-9a-f]{64}$/) {
  assert.match(value, pattern)
  assert.ok(!seen.has(value))
  seen.add(value)
}

// Compare UTC event-time intervals at nanosecond precision. Their width
// describes the report only. All latency samples use the driver clock.
function ns(stamp) {
  assert.match(stamp, /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d{1,9})?Z$/)
  const [whole, fraction = ''] = stamp.slice(0, -1).split('.')
  return BigInt(Date.parse(whole + 'Z')) * 1000000n + BigInt(fraction.padEnd(9, '0'))
}

function rows(dir, site) {
  const file = join(dir, site + '.jsonl')
  const info = lstatSync(file)
  assert.ok(info.isFile() && info.uid === process.getuid() && info.size <= 1024 * 1024)
  const body = readFileSync(file, 'utf8')
  assert.ok(body.endsWith('\n'))
  return body
    .trimEnd()
    .split('\n')
    .map((line) => JSON.parse(line))
}

// Match the entire prefix, including setup and controls, by the gateway's
// request ID. Every admitted read must reach exactly one app, every 429 none.
function reconcileLogs() {
  const all = new Set(),
    snapshot = {}
  for (const site of ['shop', 'second']) {
    const access = rows(lab.gateway, site),
      app = rows(lab.root, site)
    const upstream = new Map(app.map((r) => [r.id, r]))
    assert.equal(upstream.size, app.length)
    const expected = site === 'shop' ? 1 + 18 * cycle : 2 + 9 * cycle
    assert.equal(access.length, expected)
    for (const r of access) {
      remember(all, r.id, /^[0-9a-f]{32}$/)
      assert.equal(r.request_id, r.id)
      assert.equal(r.method, 'GET')
      assert.ok([login, orders].includes(r.route))
      assert.ok(Number.isFinite(r.msec) && Number.isFinite(r.request_time) && r.request_time >= 0)
      const decision = site === 'shop' && r.route === login
      assert.ok(
        decision ? ['PASSED', 'REJECTED_DRY_RUN', 'REJECTED'].includes(r.decision) : r.decision === '',
      )
      if (r.decision === 'REJECTED') {
        assert.equal(r.status, 429)
        assert.ok(!upstream.has(r.id))
      } else {
        assert.equal(r.status, 200)
        const a = upstream.get(r.id)
        assert.ok(a)
        assert.deepEqual([a.request_id, a.method, a.route, a.status], [r.id, r.method, r.route, 200])
        upstream.delete(r.id)
      }
    }
    assert.equal(upstream.size, 0)
    snapshot[site] = { access, paired: app.length }
  }
  return snapshot
}

function compareWindow(access, reported, active) {
  const from = ns(reported.from),
    to = ns(reported.to)
  const group = access.filter((r) => {
    const t = BigInt(Math.round(r.msec * 1000)) * 1000000n
    return from <= t && t < to
  })
  const reads = group.filter((r) => r.route === login)
  const orderRows = group.filter((r) => r.route === orders)
  assert.deepEqual([reads.length, orderRows.length], [4, 2])
  assert.ok(
    reads.every(
      (r) => r.decision === 'PASSED' || r.decision === (active ? 'REJECTED' : 'REJECTED_DRY_RUN'),
    ),
  )
  const limited = reads.filter((r) => r.status === 429).length
  const latencies = reads.map((r) => Math.round(r.request_time * 1000)).sort((a, b) => a - b)
  assert.deepEqual(reported, {
    from: reported.from,
    to: reported.to,
    requests: reads.length,
    orders: orderRows.length,
    order_success: orderRows.filter((r) => r.status === 200).length,
    passed: reads.length - limited,
    limited,
    success: reads.filter((r) => r.status === 200).length,
    errors: 0,
    p95_ms: latencies[Math.ceil(0.95 * reads.length) - 1],
  })
  return group
}

function checkHistory(history, record) {
  const expected = [...record.expected]
  if (history.length === 6) expected.push(['effect_confirmed', 'reader', record.restored])
  assert.ok(history.length >= record.initial)
  assert.ok(history.every((h) => h.case_id === issue.id))
  assert.deepEqual(
    history.map((h) => [h.action, h.actor, h.version]),
    expected,
  )
}

async function finalHistory() {
  const report = await analyst(shop + '/report?case=' + issue.id)
  const actions = report.history.filter((h) => h.operation_id)
  assert.ok(actions.every((h) => operations.has(h.operation_id)))
  let index = 0
  for (const [id, record] of operations) {
    const history = actions.filter((h) => h.operation_id === id).reverse()
    checkHistory(history, record)
    result.observations[index++].reader_confirmation = history.length === 6
  }
  result.history_entries = actions.length
}

function validateReport(report, previous, active, restored, snapshot) {
  const op = report.operation
  assert.deepEqual(
    [
      op.operation_id,
      op.case_id,
      op.route,
      op.profile,
      op.duration_seconds,
      op.proposer,
      op.approver,
      op.status,
      op.end_reason,
      op.original_version,
      op.active_version,
      op.last_version,
      op.second_version,
    ],
    [
      pending.operation_id,
      issue.id,
      login,
      profile,
      600,
      'analyst',
      'approver',
      'rolled_back',
      'manual',
      previous.version,
      active.version,
      restored.version,
      second.version,
    ],
  )
  assert.equal(ns(op.started_at), ns(active.started_at))
  assert.equal(ns(op.ended_at), ns(restored.ended_at))
  const history = report.history.filter((h) => h.operation_id === pending.operation_id).reverse()
  // Preserve only whitelisted state labels on a failed operation. Never
  // emit credentials, case identifiers or the raw policy revisions.
  const labels = new Set([
    'proposed',
    'approved',
    'active',
    'rollback_requested',
    'rolled_back',
    'effect_confirmed',
    'unconfirmed',
    'stale',
    'conflict',
    'expired',
    'cancelled',
  ])
  const actors = new Set(['analyst', 'approver', 'gateway', 'reader'])
  result.last_history = history.map((h) => ({
    action: labels.has(h.action) ? h.action : 'other',
    actor: actors.has(h.actor) ? h.actor : 'other',
    version:
      h.version === previous.version
        ? 'before'
        : h.version === active.version
          ? 'active'
          : h.version === restored.version
            ? 'restored'
            : 'other',
    at_ms: Number(ns(h.at) - ns(op.started_at)) / 1e6,
  }))
  // A reader checkpoint after rollback can add a single trailing
  // effect confirmation when the closed window becomes observable.
  const expected = [
    ['proposed', 'analyst', previous.version],
    ['approved', 'approver', previous.version],
    ['active', 'gateway', active.version],
    ['rollback_requested', 'approver', active.version],
    ['rolled_back', 'gateway', restored.version],
  ]
  const record = { expected, restored: restored.version, initial: history.length }
  checkHistory(history, record)
  operations.set(pending.operation_id, record)
  const { before, after } = report.effect
  const effect = effectResult(report.effect)
  assert.equal(ns(after.from), ns(op.started_at))
  assert.ok(ns(after.to) <= ns(op.ended_at))
  if (previous.ended_at) assert.ok(ns(before.from) > ns(previous.ended_at))
  const access = snapshot.shop.access
  const prior = compareWindow(access, before, false)
  const applied = compareWindow(access, after, true)
  // Exclude the restored observation reads and all earlier cycles, even
  // if their counts could coincidentally fill a missing sample.
  assert.deepEqual(prior, access.slice(-18, -12))
  assert.deepEqual(applied, access.slice(-12, -6))
  const tail = access.slice(-6)
  assert.deepEqual(
    tail.map((r) => r.route),
    [login, login, orders, login, login, orders],
  )
  assert.ok(tail.every((r) => r.status === 200))
  assert.deepEqual(
    snapshot.second.access.slice(-9).map((r) => r.route),
    Array.from({ length: 3 }, () => [login, login, orders]).flat(),
  )
  return effect
}

// The CLI verifies current worker versions. New ordinary GETs separately
// verify that both sites still serve the expected application and route.
async function controls(state) {
  const active = state.mode === 'active'
  const limit = active ? [429, 'REJECTED'] : [200, 'REJECTED_DRY_RUN']
  const expected = { version: state.version, mode: state.mode, status: 200, decision: '' }
  for (let i = 0; i < 2; i++) {
    const r = await realRead(lab, 'shop', login)
    assert.deepEqual([r.mode, r.version], [state.mode, state.version])
    assert.deepEqual(
      [r.status, r.decision],
      i === 0 && r.status === 200 && r.decision === 'PASSED' ? [200, 'PASSED'] : limit,
    )
  }
  assert.deepEqual(await realRead(lab, 'shop', orders), expected)
  for (const route of [login, orders]) assert.deepEqual(await realRead(lab, 'second', route), second)
}

async function transition(active, prior) {
  const key = active ? 'apply' : 'rollback'
  const endpoint = protection + (active ? '/approve' : '/rollback')
  const decision = confirm(pending)
  step(key + '_response')
  const start = metrics.now()
  return metrics.time(
    key,
    async () => {
      const state = await metrics.time(
        key + '_response',
        async () => {
          const res = await approver(endpoint, decision)
          const { policy, proposal: p } = res
          checkGateway(policy, active, second.version)
          assert.equal(policy.operation_id, pending.operation_id)
          assert.equal(ns(policy.expires_at) - ns(policy.started_at), 600000000000n)
          assert.deepEqual(
            [p.id, p.revision, p.operation_id, p.proposer, p.approver, p.status, res.can_rollback],
            [
              pending.id,
              pending.revision,
              pending.operation_id,
              'analyst',
              'approver',
              active ? 'active' : 'rolled_back',
              active,
            ],
          )
          assert.equal(ns(p.started_at), ns(policy.started_at))
          if (!active) {
            assert.deepEqual(
              [p.end_reason, policy.end_reason, policy.started_at, policy.expires_at],
              ['manual', 'manual', prior.started_at, prior.expires_at],
            )
            assert.equal(ns(p.ended_at), ns(policy.ended_at))
          }
          remember(versions, policy.version)
          return policy
        },
        start,
      )
      step(key + '_readback')
      await metrics.time(key + '_readback', async () => {
        const current = await lab.inspectGateway()
        assert.ok(current)
        checkGateway(current, active, second.version)
        assert.deepEqual(current, state)
      })
      step(key + '_controls')
      await metrics.time(key + '_controls', () => controls(state))
      return state
    },
    start,
  )
}

async function runCycle(previous) {
  step('separate_windows')
  await delay(3000)
  step('observe')
  const view = await admin(protection + '/observe', {})
  assert.ok(view.preview.enough && view.preview.would_limit > 0)
  assert.deepEqual(view.policy, previous)
  await controls(previous)

  step('review')
  pending = await proposal(lab, issue.id)
  for (const id of [pending.id, pending.operation_id]) remember(ids, id, /^[a-f0-9]{24}$/)
  remember(revisions, pending.revision)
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
    ['shop', 'production', login, profile, 600, issue.case.version, previous.version],
  )
  const review = await approver(protection + '?case=' + issue.id)
  assert.ok(review.can_approve && review.preview.enough && review.preview.would_limit > 0)
  assert.deepEqual(review.proposal, pending)
  await delay(1150)

  const active = await transition(true, previous)
  step('live_effect')
  await until(
    async () => {
      step('live_effect')
      const v = (await analyst(protection)).effect
      assert.ok(!['source_gap', 'mixed_modes'].includes(v.reason))
      if (
        !v.comparable ||
        v.before.requests < 4 ||
        v.before.orders < 2 ||
        v.after.requests < 4 ||
        v.after.orders < 2
      )
        return false
      effectResult(v)
      return true
    },
    'complete live windows',
    8000,
  )

  const restored = await transition(false, active)
  step('report')
  const report = await until(async () => {
    const r = await analyst(shop + '/report?case=' + issue.id)
    return r.operation?.status === 'rolled_back' && r.effect.comparable && r
  }, 'completed operation report')
  step('raw_logs')
  const snapshot = reconcileLogs()
  const effect = validateReport(report, previous, active, restored, snapshot)
  result.observations.push({ cycle, effect, decisions: 5, shop_orders: 6, second_reads: 9 })
  delete result.last_history
  result.completed++
  pending = undefined
  return restored
}

async function verifyIngestion() {
  step('reader_totals')
  const totals = {}
  for (const [site, { access, paired }] of Object.entries(reconcileLogs())) {
    const counts = { nginx: access.length, app: paired }
    const detail = await until(async () => {
      const v = await admin('/services/' + site)
      for (const [id, n] of Object.entries(counts)) {
        const source = v.service.sources.find((s) => s.id === id)
        assert.deepEqual([source.invalid, source.conflicts, source.duplicates], [0, 0, 0])
        assert.ok(source.accepted <= n)
        if (source.accepted < n) return false
      }
      return v
    }, 'matched source totals')
    const examples = site === 'shop' ? 10 : 0
    assert.deepEqual(
      [detail.traffic.requests, detail.traffic.paired],
      [counts.nginx + examples, counts.app + examples],
    )
    totals[site] = { ...counts, limited: counts.nginx - counts.app }
  }
  result.live_rows = totals
}

async function run() {
  lab = new Lab({ team: true, mixed: true, duration: 600 })
  result.sha256 = digests()
  await lab.start()
  assert.ok(!lab.children.has('guest'))
  step('services')
  admin = api(lab)
  analyst = api(lab, 'analyst')
  approver = api(lab, 'approver')
  for (const site of ['shop', 'second']) await createService(lab, site, ['nginx', 'app'])
  assert.equal((await admin(shop + '/exercise', { set: 'incident' })).accepted, 20)
  const detail = await admin(shop)
  assert.equal(detail.cases.length, 1)
  issue = detail.cases[0]
  assert.deepEqual(
    [issue.rule, issue.confidence, issue.severity, issue.count, issue.example, issue.status],
    ['auth_denials', 'paired', 'high', 8, true, 'open'],
  )
  second = await realRead(lab, 'second', orders)
  assert.deepEqual([second.mode, second.status, second.decision], ['observe', 200, ''])
  let state = await lab.inspectGateway()
  assert.ok(state.verified && state.mode === 'observe' && !state.operation_id)
  remember(versions, state.version)
  reconcileLogs()
  while (cycle < cycles) {
    cycle++
    state = await runCycle(state)
  }
  await verifyIngestion()
  step('final_history')
  await finalHistory()
  step('final_state')
  assert.deepEqual(await lab.inspectGateway(), state)
  assert.deepEqual(digests(), result.sha256)
  assert.deepEqual([ids.size, revisions.size, versions.size], [2 * cycles, cycles, 2 * cycles + 1])
  for (const stat of Object.values(metrics.report().intervals))
    assert.deepEqual([stat.attempts, stat.n], [cycles, cycles])
  assert.equal(operations.size, cycles)
  result.unique_operations = operations.size
  result.unique_gateway_versions = versions.size
}

try {
  await run()
} catch (error) {
  result.failure = failure(error)
} finally {
  if (lab && pending) {
    phase = 'restore_on_failure'
    try {
      const current = await lab.inspectGateway()
      if (
        current?.verified &&
        current.mode === 'active' &&
        current.operation_id === pending.operation_id
      ) {
        await approver(protection + '/rollback', confirm(pending))
        const checked = await lab.inspectGateway()
        checkGateway(checked, false, second.version)
        assert.equal(checked.operation_id, pending.operation_id)
        result.cleanup.restored = true
      } else result.cleanup.observing = Boolean(current?.verified && current.mode === 'observe')
    } catch (error) {
      result.cleanup.restore_error = failure(error)
    }
  }
  if (lab) {
    phase = 'cleanup'
    try {
      await lab.close()
      result.cleanup.stopped = lab.children.size === 0
      result.cleanup.removed = !existsSync(lab.root)
      assert.ok(result.cleanup.stopped && result.cleanup.removed)
    } catch (error) {
      result.cleanup.error = failure(error)
    }
  }
  result.timings = metrics.report()
  result.cleaned = result.cleanup.stopped && result.cleanup.removed
  result.elapsed_ms = Math.round(metrics.now() - started)
  if (interrupted && !result.failure) result.failure = failure()
  if (result.failure || result.cleanup.error || result.completed !== cycles) process.exitCode = 1
  else result.status = 'PASS'
  console.log(JSON.stringify(result))
}
