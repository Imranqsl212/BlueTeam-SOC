import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { readFileSync, appendFileSync } from 'node:fs'
import { join } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { api, shop, notices, protection, confirm, proposal } from './client.mjs'
import { checkGateway, realRead } from './journey.mjs'
import { until } from '../../ops/protection/processes.mjs'

function plannedLinuxIDs(path) {
  const scope = ['svc-lab', 'shop', 'production']
  const hash = (parts) => createHash('sha256').update(JSON.stringify(parts)).digest('hex')
  const prefix = hash(['bluesoc/service/1', ...scope]).slice(0, 32) + ':svc-'
  const ids = readFileSync(path, 'utf8')
    .trim()
    .split('\n')
    .map((row) => prefix + hash([...scope, 'linux', JSON.parse(row).id]))
  assert.equal(new Set(ids).size, ids.length)
  return ids
}

async function readLinux(send) {
  const ids = [],
    markers = []
  let next = ''
  do {
    const page = await send(
      shop + '/events?source_id=linux' + (next ? '&cursor=' + encodeURIComponent(next) : ''),
    )
    assert.ok(!page.truncated)
    for (const e of page.events) {
      assert.equal(e.attrs.source_id, 'linux')
      if (e.kind === 'reader_status') markers.push(e.attrs.state)
      else ids.push(e.id)
    }
    next = page.next
    assert.ok(ids.length + markers.length <= 1000)
  } while (next)
  return { ids, markers }
}

export async function stopSource(lab) {
  await lab.stop('guest')
  const plan = plannedLinuxIDs(lab.linux)
  const send = api(lab)
  return until(async () => {
    const src = (await send(shop)).service.sources.find((v) => v.id === 'linux')
    return src.accepted === plan.length && { plan, received: src.last_at, stopped: performance.now() }
  }, 'initial guest receipts')
}

export async function restoreSource(lab, initial) {
  const send = api(lab)
  const source = (d) => d.service.sources.find((s) => s.id === 'linux')
  const gap = (d) => d.cases.find((c) => c.rule === 'visibility_lost' && c.subject === 'linux')
  const outage = await until(
    async () => {
      const d = await send(shop)
      if (source(d).status === 'offline' && gap(d)?.status === 'open') return d
      await delay(500)
    },
    'stale heartbeat and a visibility case',
    45000,
  )
  const elapsed = performance.now() - initial.stopped
  assert.equal(source(outage).reason, 'heartbeat_overdue')
  assert.equal(source(outage).accepted, initial.plan.length)
  assert.equal(source(outage).last_at, initial.received)
  const prefix = await readLinux(send)
  assert.deepEqual(prefix.ids.sort(), [...initial.plan].sort())
  assert.deepEqual(prefix.markers, ['offline'])
  const started = performance.now()
  await lab.startGuest()
  const restored = await until(
    async () => {
      const d = await send(shop)
      const fresh = source(d)
      return (
        fresh.status === 'healthy' &&
        fresh.accepted >= initial.plan.length + 3 &&
        gap(d)?.status === 'recovered' &&
        d
      )
    },
    'fresh Linux heartbeat and recovery',
    18000,
  )
  const recoveryMs = performance.now() - started
  assert.equal(gap(restored).id, gap(outage).id)
  assert.equal(gap(restored).case.disposition, 'open')
  const expected = plannedLinuxIDs(lab.linux)
  assert.deepEqual(expected.slice(0, initial.plan.length), initial.plan)
  const { ids, markers } = await until(async () => {
    const rows = await readLinux(send)
    return rows.ids.length >= expected.length && rows
  }, 'restored source prefix')
  assert.deepEqual(markers, ['restored', 'offline'])
  assert.equal(ids.length, new Set(ids).size)
  for (const e of expected) assert.ok(ids.includes(e), 'missing guest receipt after restart')
  const after = source(restored)
  assert.equal(after.duplicates + after.invalid + after.conflicts, 0)
  const q = await until(
    async () => {
      const status = await send(notices)
      return status.pending + status.failed + status.dropped === 0 && status
    },
    'incident and recovery queue',
    20000,
  )
  const deliveries = q.deliveries.filter((d) => d.case_id === gap(restored).id)
  assert.deepEqual(deliveries.map((d) => d.kind).sort(), ['incident', 'recovery'])
  for (const d of deliveries) {
    assert.equal(d.status, 'accepted')
    assert.equal(lab.receipts().filter((v) => v.delivery_id === d.id).length, 1)
  }
  return {
    confirmedBefore: initial.plan.length,
    confirmedAfter: expected.length,
    reconciled: expected.length,
    markers,
    observedLossMs: elapsed,
    observedRecoveryMs: recoveryMs,
    notifications: deliveries.length,
    pending: q.pending,
    duplicateIDs: 0,
  }
}

export async function automaticRestore(lab, id, peerVersion, progress = () => {}) {
  const send = api(lab, 'approver')
  const pending = await proposal(lab, id)
  const active = await send(protection + '/approve', confirm(pending))
  checkGateway(active.policy, true, peerVersion)
  const { expires_at, started_at, version, operation_id } = active.policy
  assert.equal(Date.parse(expires_at) - Date.parse(started_at), lab.duration * 1000)
  await lab.stop('panel')
  const disconnected = await realRead(lab, 'shop', '/api/orders')
  assert.equal(disconnected.status, 200)
  assert.equal(disconnected.version, version)
  assert.equal((await realRead(lab, 'second', '/api/login')).version, peerVersion)
  // Restart only the isolated gateway and its owned Nginx. The retained
  // deadline is compared precisely, not just rounded to a second.
  await lab.stop('gateway')
  await lab.startGateway()
  const recovered = await lab.inspectGateway()
  checkGateway(recovered, true, peerVersion)
  for (const k of ['version', 'operation_id', 'started_at', 'expires_at'])
    assert.equal(recovered[k], active.policy[k])
  progress('restarted', {
    policy: 'active',
    unchangedDeadline: true,
    seconds: lab.duration,
    panel: 'stopped',
  })
  const times = lab.duration === 600 ? [300, 590] : [Math.floor(lab.duration / 2)]
  for (const at of times) {
    await delay(Math.max(0, Date.parse(started_at) + 1000 * at - Date.now()))
    const state = await lab.inspectGateway()
    checkGateway(state, true, peerVersion)
    assert.equal(state.expires_at, expires_at)
    assert.equal(state.operation_id, operation_id)
    const a = await realRead(lab, 'shop', '/api/orders')
    const b = await realRead(lab, 'second', '/api/login')
    assert.deepEqual([a.status, a.version, b.status, b.version], [200, version, 200, peerVersion])
    progress('lease_check', { seconds: at, active: true, order: a.status, second: b.status })
  }
  await delay(Math.max(0, Date.parse(expires_at) - Date.now()))
  const ended = await until(
    async () => {
      const v = await lab.inspectGateway()
      return v?.mode === 'observe' && v.verified && v
    },
    'automatic return to observation',
    10000,
  )
  checkGateway(ended, false, peerVersion)
  assert.equal(ended.end_reason, 'expired')
  assert.equal(ended.operation_id, operation_id)
  assert.equal(ended.started_at, started_at)
  assert.equal(ended.expires_at, expires_at)
  assert.notEqual(ended.version, version)
  const endOffset = Date.parse(ended.ended_at) - Date.parse(expires_at)
  assert.ok(endOffset >= 0)
  const normal = await realRead(lab, 'shop', '/api/login')
  assert.deepEqual([normal.status, normal.mode, normal.version], [200, 'observe', ended.version])
  await lab.startPanel()
  const report = await until(
    async () => {
      const result = await send(shop + '/report?case=' + id)
      return result.operation?.status === 'expired' && result
    },
    'background reconciliation without a protection visit',
    15000,
  )
  assert.equal(report.operation.operation_id, operation_id)
  assert.equal(report.operation.end_reason, 'expired')
  assert.equal(report.operation.last_version, ended.version)
  const again = await send(protection + '/approve', confirm(pending))
  assert.equal(again.proposal.status, 'expired')
  assert.equal(again.policy.version, ended.version)
  return {
    manual: true,
    seconds: lab.duration,
    panelStopped: true,
    executorRestarted: true,
    deadlineUnchanged: true,
    activationCount: report.history.filter(
      (v) => v.operation_id === operation_id && v.action === 'approved',
    ).length,
    expiryVerifiedOffsetMs: endOffset,
    mode: normal.mode,
    login: normal.status,
    panelRecorded: true,
  }
}

// Keep the data plane in observation mode. Simulate a later administrator
// edit by adding an inert comment only to this freshly generated lab file.
// Neither the old proposal nor the control service may overwrite that edit.
export async function preserveAdminChange(lab, id) {
  const before = await lab.inspectGateway()
  assert.equal(before.mode, 'observe')
  const pending = await proposal(lab, id)
  const file = join(lab.gateway, 'nginx.conf')
  appendFileSync(file, '\n# Later local operator review in the disposable lab.\n')
  const edited = readFileSync(file)
  const approver = api(lab, 'approver')
  await approver(protection + '/approve', confirm(pending), 409)
  const result = await approver(protection)
  assert.equal(result.policy.mode, 'conflict')
  assert.equal(result.proposal.status, 'conflict')
  assert.equal(result.can_rollback, false)
  assert.ok(readFileSync(file).equals(edited))
  const running = await realRead(lab, 'shop', '/api/orders')
  assert.deepEqual([running.version, running.status, running.mode], [before.version, 200, 'observe'])
  return { approval: 409, preserved: true, runningMode: running.mode, unchangedPolicy: true }
}
