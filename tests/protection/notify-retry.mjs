// Opt-in Team exercise using real retry timers, one synthetic Linux stream,
// a temporary 507 fixture and the unmodified loopback webhook receiver.
import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { once } from 'node:events'
import {
  appendFileSync,
  closeSync,
  constants,
  createReadStream,
  existsSync,
  fstatSync,
  lstatSync,
  openSync,
  realpathSync,
} from 'node:fs'
import { createServer } from 'node:http'
import { join } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { until } from '../../ops/protection/processes.mjs'
import { Lab } from '../../ops/protection/runtime.mjs'
import { browse } from './browser.mjs'
import { api, createService, notices, shop } from './client.mjs'
import { realRead } from './journey.mjs'
import { revision } from './revision.mjs'
import { eventID } from './workload.mjs'

if (process.argv.length !== 2) throw new Error('Usage: node tests/protection/notify-retry.mjs')
process.umask(0o077)
const start = performance.now()
const gaps = [1, 2, 4, 8, 16, 32, 60, 60, 60, 60, 60]
const reason = 'receiver_storage_unavailable'
const source = 'stream-linux'
const unit = 'retry-demo.service'
const setting = { receiver: 'duty', min_severity: 'medium' }
const stop = new AbortController()
const result = {
  profile: 'team-notification-retry-v1',
  source: { start: revision() },
  started: new Date().toISOString(),
  platform: [process.platform, process.arch, process.version],
  status: 'FAIL',
  required_gaps_seconds: gaps,
  simulated_http_507: [],
  trace: [],
  cleaned: false,
}
let stage = 'start'
const elapsed = () => Math.round(performance.now() - start)
const cancel = () => stop.abort()
for (const signal of ['SIGINT', 'SIGTERM']) process.once(signal, cancel)

function step(name) {
  stop.signal.throwIfAborted()
  stage = name
  result.trace.push({ stage, ms: elapsed() })
  process.stderr.write('Team retry · ' + stage + ' · ' + elapsed() + ' ms\n')
}

function failure(err) {
  // Never include tokens, request bodies, private directories or delivery IDs.
  const sites = [...String(err?.stack || '').matchAll(/\/([\w-]+\.mjs:\d+:\d+)/g)]
  const kind = stop.signal.aborted
    ? 'interrupted'
    : err?.code === 'ERR_ASSERTION'
      ? 'mismatch'
      : err?.name === 'TimeoutError' || /^Timed out waiting for /.test(err?.message)
        ? 'timeout'
        : 'error'
  const http = String(err?.message || '').match(/expected (\d{3}) received (\d{3})/)
  return {
    stage,
    kind,
    sites: sites.slice(0, 5).map((s) => s[1]),
    expected_status: http ? Number(http[1]) : undefined,
    received_status: http ? Number(http[2]) : undefined,
  }
}

async function hashes(lab) {
  const digest = {}
  for (const name of ['panel', 'gateway', 'nginx']) {
    const hash = createHash('sha256')
    for await (const block of createReadStream(lab.commands[name])) hash.update(block)
    digest[name] = hash.digest('hex')
  }
  return digest
}

// Hold the only writer open. No host process, log, collector or user path
// supplies these synthetic observations. Heartbeats continue across restarts.
function stream(lab) {
  const path = lab.stream.linux
  assert.equal(path, join(lab.root, 'guest', source + '.jsonl'))
  assert.equal(realpathSync(path), path)
  const info = lstatSync(path)
  assert.ok(info.isFile() && info.uid === process.getuid() && (info.mode & 0o777) === 0o600)
  assert.equal(info.nlink, 1)
  assert.equal(info.size, 0)
  const fd = openSync(path, constants.O_APPEND | constants.O_WRONLY | constants.O_NOFOLLOW)
  let count = 0
  let timer
  function emit(kind) {
    const current = fstatSync(fd)
    assert.equal(current.dev, info.dev)
    assert.equal(current.ino, info.ino)
    assert.equal(current.nlink, 1)
    const id = 'retry-' + ++count
    const item = { id, ts: new Date().toISOString(), kind }
    if (kind !== 'heartbeat') item.unit = unit
    appendFileSync(fd, JSON.stringify(item) + '\n')
    return eventID('linux', id)
  }
  return {
    emit,
    begin() {
      emit('heartbeat')
      timer = setInterval(() => {
        try {
          emit('heartbeat')
        } catch (err) {
          result.failure ??= failure(err)
          cancel()
          clearInterval(timer)
        }
      }, 8000)
    },
    finish() {
      clearInterval(timer)
      return count
    },
    close() {
      clearInterval(timer)
      closeSync(fd)
    },
  }
}

// A fixed response reproduces recipient storage pressure without filling the
// host disk. Compare each request in memory and publish only relative times.
function unavailable(port) {
  let incident
  let previous
  const calls = result.simulated_http_507
  const server = createServer({ requestTimeout: 3000 }, async (request, response) => {
    const now = performance.now()
    try {
      assert.equal(request.socket.remoteAddress, '127.0.0.1')
      assert.equal(request.headers.host, '127.0.0.1:' + port)
      assert.equal(request.method, 'POST')
      assert.equal(request.url, '/notify')
      assert.equal(request.headers['content-type'], 'application/json')
      const size = Number(request.headers['content-length'])
      assert.ok(Number.isInteger(size) && size > 0 && size <= 4096)
      let body = ''
      for await (const part of request) {
        body += part.toString('utf8')
        assert.ok(Buffer.byteLength(body) <= size)
      }
      assert.equal(Buffer.byteLength(body), size)
      const receipt = JSON.parse(body)
      assert.equal(receipt.delivery_id, request.headers['idempotency-key'])
      assert.match(receipt.delivery_id, /^[0-9a-f]{64}$/)
      assert.match(receipt.case_id, /^case-[0-9a-f]{24}$/)
      assert.ok(Number.isFinite(Date.parse(receipt.created_at)))
      incident ??= {
        version: 1,
        delivery_id: receipt.delivery_id,
        workspace: 'svc-lab',
        service: 'shop',
        receiver: setting.receiver,
        kind: 'incident',
        case_id: receipt.case_id,
        rule: 'service_stopped',
        route: '',
        severity: 'medium',
        created_at: receipt.created_at,
        summary: 'The service reported a stop. Check maintenance and current availability.',
      }
      assert.deepEqual(receipt, incident)
      const gap = previous === undefined ? 0 : now - previous
      const attempt = calls.length + 1
      calls.push({ attempt, ms: Math.round(now - start), gap_ms: Math.floor(gap) })
      assert.ok(attempt <= 12)
      if (previous !== undefined) assert.ok(gap >= 1000 * gaps[attempt - 2])
      previous = now
      response.writeHead(507, { Connection: 'close' }).end()
    } catch (err) {
      result.failure ??= failure(err)
      cancel()
      response.destroy()
    }
  })
  return {
    async start() {
      server.listen(port, '127.0.0.1')
      await once(server, 'listening')
      assert.equal(server.address().port, port)
    },
    async wait(n) {
      return until(
        () => {
          stop.signal.throwIfAborted()
          return calls.length >= n && incident
        },
        'ordered local delivery ' + n,
        90000,
      )
    },
    async close() {
      if (!server.listening) return
      const closed = once(server, 'close')
      server.close()
      server.closeAllConnections()
      await closed
    },
  }
}

async function checkRecipient(lab, received) {
  const r = await fetch('http://127.0.0.1:' + lab.ports.receiver + '/health', {
    signal: AbortSignal.timeout(3000),
    redirect: 'error',
  })
  assert.equal(r.status, 200)
  assert.deepEqual(await r.json(), { ready: true, received })
}

async function review(send, enabled, pending) {
  const route = { ...setting, enabled }
  const plan = await send(notices + '/preview', route)
  assert.equal(plan.workspace, 'svc-lab')
  assert.equal(plan.service, 'shop')
  assert.deepEqual(plan.proposed, { ...route, channel: 'webhook' })
  assert.equal(plan.current.enabled, !enabled)
  assert.match(plan.revision, /^[0-9a-f]{64}$/)
  assert.deepEqual([plan.pending, plan.waiting, plan.sending], [pending, pending, 0])
  assert.equal(plan.rules.find((r) => r.rule === 'service_stopped').eligible, enabled)
  return { ...route, revision: plan.revision }
}

async function pausedRestart(lab, send, id) {
  step('check_scheduled_retry')
  const due = await until(async () => {
    const q = await send(notices + '?state=unavailable')
    return q.unavailable === 1 && q.deliveries[0]?.attempts === 5 && q.deliveries[0]
  }, 'scheduled fifth failure')
  assert.equal(due.id, id)
  assert.equal(due.reason, reason)
  assert.equal(due.status, 'retrying')
  assert.ok(!due.accepted_at && !due.acknowledged_at && !due.retryable)
  const next = Date.parse(due.next_at)
  assert.ok(next > Date.now() && next <= Date.now() + 60000)
  step('pause')
  const off = await review(send, false, 1)
  const state = await send(notices + '/configure', off)
  assert.deepEqual([state.pending, state.paused, state.unavailable], [1, 1, 0])
  // A pause hides the due time. Resuming must reveal the original deadline.
  const held = { ...due, reason: 'paused', next_at: '' }
  assert.deepEqual(state.deliveries, [held])
  const previous = await review(send, true, 1)
  step('restart_during_pause')
  await lab.stop('panel')
  await lab.startPanel()
  await send(notices + '/configure', previous, 409)
  const remaining = next + 900 - Date.now()
  assert.ok(remaining <= 60900)
  await delay(Math.max(0, remaining), undefined, { signal: stop.signal })
  const paused = await send(notices + '?state=paused')
  assert.deepEqual(paused.deliveries, [held])
  assert.deepEqual([paused.pending, paused.paused, paused.unavailable], [1, 1, 0])
  assert.equal(result.simulated_http_507.length, 5)
  result.paused_past_due_ms = Date.now() - next
  assert.ok(result.paused_past_due_ms > 0)
  step('resume_fresh_review')
  const fresh = await review(send, true, 1)
  assert.notEqual(fresh.revision, previous.revision)
  const resumed = await send(notices + '/configure', fresh)
  assert.deepEqual([resumed.pending, resumed.paused, resumed.unavailable], [1, 0, 1])
  assert.deepEqual(resumed.deliveries, [due])
}

async function readOnlyReview(lab, id) {
  step('viewer_checks_pending')
  await browse(
    lab,
    'viewer',
    async ({ service, button }) => {
      await button('Notifications').click()
      await service.getByRole('combobox', { name: 'Delivery state' }).selectOption('unavailable')
      const row = service.locator('[data-delivery-id="' + id + '"]')
      await row.getByText('Retry scheduled', { exact: true }).waitFor()
      await row.getByText(/Check free space and local inbox capacity/).waitFor()
      for (const name of ['Review retry', 'Send test notification', 'Acknowledge'])
        assert.equal(await button(name).count(), 0)
    },
    { id: 'shop' },
  )
}

async function permissions(lab, send, incident) {
  step('check_exhaustion')
  const q = await until(async () => {
    const state = await send(notices + '?state=failed')
    return state.failed === 1 && state
  }, 'failed notification')
  assert.deepEqual([q.total, q.failed, q.pending, q.accepted, q.dropped], [1, 1, 0, 0, 0])
  const [d] = q.deliveries
  assert.equal(d.id, incident.delivery_id)
  assert.equal(d.case_id, incident.case_id)
  assert.equal(d.created_at, incident.created_at)
  assert.equal(d.reason, reason)
  assert.ok(d.retryable && !d.accepted_at && !d.acknowledged_at && !d.next_at)
  assert.equal(d.attempts, 12)
  assert.equal(d.retry_count, 0)
  assert.deepEqual(lab.receipts(), [])

  step('check_roles_and_scope')
  const body = { id: d.id, attempts: d.attempts }
  const denied = ['viewer', 'approver', 'analyst']
  for (const role of denied) {
    const read = api(lab, role)
    assert.deepEqual((await read(notices)).deliveries, [{ ...d, retryable: false }])
    await read(notices + '/retry', body, 403)
  }
  await api(lab, 'other', 'svc-lab')(notices, undefined, 403)
  const other = api(lab, 'other')
  assert.equal((await other(notices)).total, 0)
  await other(notices + '/retry', body, 409)
  await send('/services/second/notifications/retry', body, 409)
  await send(notices + '/retry', { ...body, attempts: 11 }, 409)
  assert.deepEqual((await send(notices)).deliveries, [d])
  result.denied_retry_roles = denied
  return d
}

function storedReceipts(lab, messages) {
  const rows = lab.receipts()
  assert.equal(rows.length, messages.length)
  for (const [i, row] of rows.entries()) {
    const { received_at, ...message } = row
    assert.equal(new Date(received_at).toISOString(), received_at)
    assert.deepEqual(message, messages[i])
  }
  return rows
}

async function submit(lab, send, d, incident) {
  step('administrator_review')
  const body = { id: d.id, attempts: d.attempts }
  await browse(
    lab,
    'admin',
    async ({ page, service, button }) => {
      await button('Notifications').click()
      const row = service.locator('[data-delivery-id="' + d.id + '"]')
      await row.getByText('Delivery failed', { exact: true }).waitFor()
      await row.getByText(/Check free space and local inbox capacity/).waitFor()
      await row.getByText('No human acknowledgement', { exact: true }).waitFor()
      assert.equal(await button('Acknowledge', row).count(), 0)
      const writes = []
      page.on('request', (r) => {
        if (r.method() === 'POST' && new URL(r.url()).pathname.startsWith('/api/v1' + notices + '/'))
          writes.push(r)
      })
      const dialog = page.getByRole('dialog', { name: 'Retry delivery' })
      const review = button('Review retry', row)
      await review.click()
      for (const text of [d.id, d.case_id, '12', '1 / 3'])
        await dialog.getByText(text, { exact: true }).waitFor()
      await button('Cancel', dialog).click()
      await dialog.waitFor({ state: 'detached' })
      assert.equal(writes.length, 0)
      assert.deepEqual((await send(notices)).deliveries, [d])
      step('confirm_once')
      await review.click()
      await dialog.getByText(d.id, { exact: true }).waitFor()
      const clicked = performance.now()
      await button('Confirm retry', dialog).click()
      await page.getByText(/retry request was recorded/).waitFor()
      await row.getByText('Accepted by channel', { exact: true }).waitFor({ timeout: 20000 })
      result.click_to_visible_acceptance_ms = Math.round(performance.now() - clicked)
      assert.equal(writes.length, 1)
      assert.equal(new URL(writes[0].url()).pathname, '/api/v1' + notices + '/retry')
      assert.deepEqual(writes[0].postDataJSON(), body)
      const response = await writes[0].response()
      assert.equal(response.status(), 200)
      const queued = await response.json()
      assert.deepEqual([queued.pending, queued.failed, queued.accepted], [1, 0, 0])
      const next = queued.deliveries[0].next_at
      assert.ok(Date.parse(next) >= Date.parse(d.created_at))
      assert.deepEqual(queued.deliveries, [
        { ...d, status: 'queued', reason: '', next_at: next, retryable: false, retry_count: 1 },
      ])
      await row.getByText('No human acknowledgement', { exact: true }).waitFor()
      assert.equal(await review.count(), 0)
    },
    { id: 'shop' },
  )
  const [sent] = (await send(notices)).deliveries
  assert.ok(sent.accepted_at && !sent.acknowledged_at)
  assert.deepEqual(sent, {
    ...d,
    attempts: 13,
    status: 'accepted',
    reason: '',
    accepted_at: sent.accepted_at,
    retryable: false,
    retry_count: 1,
  })
  await send(notices + '/retry', body, 409)
  const [recorded] = storedReceipts(lab, [incident])
  return { sent, recorded }
}

async function verifyCase(send, id, status, stopID) {
  const issue = await until(async () => {
    const detail = await send(shop)
    assert.equal(detail.cases.length, 1)
    const [c] = detail.cases
    return c.status === status && c
  }, 'observed unit state')
  assert.equal(issue.id, id)
  assert.equal(issue.rule, 'service_stopped')
  assert.equal(issue.subject, source + '/' + unit)
  assert.equal(issue.severity, status === 'open' ? 'medium' : 'low')
  assert.equal(issue.case.disposition, 'open')
  assert.ok(issue.case.event_ids.includes(stopID) && !issue.example && !issue.truncated)
}

async function verifyHistory(send, deliveries) {
  const id = deliveries[0].case_id
  const r = await send(shop + '/report?case=' + id)
  assert.equal(r.incident.id, id)
  assert.equal(r.incident.status, 'recovered')
  assert.equal(r.delivery_total, 2)
  assert.deepEqual(
    r.deliveries,
    deliveries.map((d) => ({
      case_id: id,
      kind: d.kind,
      status: d.status,
      attempts: d.attempts,
      created_at: d.created_at,
      accepted_at: d.accepted_at,
      acknowledged_at: d.acknowledged_at,
      acknowledged_by: d.acknowledged_by,
    })),
  )
  const actions = r.history.filter((entry) => entry.action === 'delivery_retry')
  assert.equal(actions.length, 1)
  assert.equal(actions[0].actor, 'admin')
  assert.equal(actions[0].case_id, id)
}

async function recover(lab, send, stream, incident, { sent, recorded }, stopID) {
  step('separate_recovery')
  stream.emit('service_start')
  await verifyCase(send, incident.case_id, 'recovered', stopID)
  const pair = await until(async () => {
    const status = await send(notices)
    return status.accepted === 2 && status
  }, 'separate recovery receipt')
  assert.deepEqual([pair.total, pair.pending, pair.failed, pair.dropped], [2, 0, 0, 0])
  const [back, first] = pair.deliveries
  assert.deepEqual(first, sent)
  assert.notEqual(back.id, first.id)
  assert.equal(back.kind, 'recovery')
  assert.equal(back.case_id, first.case_id)
  assert.equal(back.attempts, 1)
  assert.ok(back.accepted_at && !back.acknowledged_at && !first.acknowledged_at)
  const receipts = [
    incident,
    {
      ...incident,
      kind: 'recovery',
      severity: 'low',
      delivery_id: back.id,
      created_at: back.created_at,
      summary: 'The observed condition has cleared. Review the case before closure.',
    },
  ]
  const rows = storedReceipts(lab, receipts)
  assert.deepEqual(rows[0], recorded)
  await verifyHistory(send, pair.deliveries)

  step('explicit_acknowledgement')
  const ack = { id: first.id }
  await api(lab, 'viewer')(notices + '/acknowledge', ack, 403)
  await browse(
    lab,
    'analyst',
    async ({ service, button }) => {
      await button('Notifications').click()
      const row = service.locator('[data-delivery-id="' + first.id + '"]')
      await row.getByText('No human acknowledgement', { exact: true }).waitFor()
      await button('Acknowledge', row).click()
      await row.getByText(/Acknowledged by analyst/).waitFor()
      const recovery = service.locator('[data-delivery-id="' + back.id + '"]')
      await recovery.getByText('No human acknowledgement', { exact: true }).waitFor()
    },
    { id: 'shop' },
  )
  const marked = await send(notices)
  const at = marked.deliveries[1].acknowledged_at
  assert.ok(at)
  assert.deepEqual(marked.deliveries, [
    back,
    { ...first, acknowledged_by: 'analyst', acknowledged_at: at },
  ])
  const written = stream.finish()
  await until(async () => {
    const [s] = (await send(shop)).service.sources
    assert.equal(s.id, source)
    assert.equal(s.invalid + s.duplicates + s.conflicts, 0)
    return s.accepted === written && s.status === 'healthy'
  }, 'all synthetic Linux rows')
  result.linux_rows = written

  step('restart_and_reconcile')
  await lab.stop('panel')
  await lab.stop('receiver')
  await lab.startReceiver()
  await checkRecipient(lab, 2)
  await lab.startPanel()
  assert.deepEqual((await send(notices)).deliveries, marked.deliveries)
  assert.equal((await send('/services/second/notifications')).total, 0)
  assert.equal((await api(lab, 'other')(notices)).total, 0)
  await verifyHistory(send, marked.deliveries)
  assert.deepEqual(lab.receipts(), rows)
  result.deliveries = marked.deliveries.map((d) => ({
    kind: d.kind,
    attempts: d.attempts,
    manual_cycles: d.retry_count,
    accepted: !!d.accepted_at,
    acknowledged: !!d.acknowledged_at,
  }))
}

async function observe(lab) {
  const state = await lab.inspectGateway()
  assert.ok(state?.verified && state.mode === 'observe' && !state.operation_id)
  assert.match(state.version, /^[0-9a-f]{64}$/)
  // There is no operation receipt. Check the application responses directly.
  const orders = await realRead(lab, 'shop', '/api/orders')
  const second = await realRead(lab, 'second', '/api/orders')
  assert.deepEqual(orders, { mode: 'observe', version: state.version, status: 200, decision: '' })
  assert.deepEqual([second.mode, second.status, second.decision], ['observe', 200, ''])
  return { orders, second }
}

let lab, feed, fixture
try {
  step('start_private_team')
  lab = new Lab({ team: true, mixed: true })
  result.sha256 = await hashes(lab)
  await lab.start()
  assert.ok(!lab.children.has('guest'))
  const baseline = await observe(lab)
  await lab.stop('receiver')
  fixture = unavailable(lab.ports.receiver)
  await fixture.start()
  step('prepare_isolated_services')
  const send = api(lab)
  feed = stream(lab)
  feed.begin()
  await createService(lab, 'shop', [source])
  await createService(lab, 'second', [])
  await api(lab, 'other')('/services', {
    id: 'shop',
    name: 'Other store',
    environment: 'production',
    domain: 'other.test',
    owner: 'platform',
    routes: ['/'],
  })
  const initial = await review(send, true, 0)
  assert.equal((await send(notices + '/configure', initial)).total, 0)

  step('observe_unavailable_receiver')
  const stopID = feed.emit('service_stop')
  const incident = await fixture.wait(1)
  await verifyCase(send, incident.case_id, 'open', stopID)
  for (let n = 2; n <= 5; n++) await fixture.wait(n)
  await pausedRestart(lab, send, incident.delivery_id)
  await fixture.wait(6)
  await readOnlyReview(lab, incident.delivery_id)
  step('automatic_retries_without_browser')
  for (let n = 7; n <= 12; n++) {
    await fixture.wait(n)
    step('observed_attempt_' + n)
  }
  await verifyCase(send, incident.case_id, 'open', stopID)
  const failed = await permissions(lab, send, incident)
  step('restore_original_receiver')
  await fixture.close()
  await lab.startReceiver()
  await checkRecipient(lab, 0)
  const accepted = await submit(lab, send, failed, incident)
  await recover(lab, send, feed, incident, accepted, stopID)
  step('check_unchanged_build')
  assert.deepEqual(await hashes(lab), result.sha256)
  assert.deepEqual(await observe(lab), baseline)
  result.gateway_observation_unchanged = true
  assert.equal(result.simulated_http_507.length, 12)
} catch (err) {
  result.failure ??= failure(err)
} finally {
  // Retire only owned handles. Preserve any earlier failure through cleanup.
  for (const [name, close] of [
    ['feed', () => feed?.close()],
    ['lab', () => lab?.close()],
    ['fixture', () => fixture?.close()],
  ]) {
    stage = 'close_' + name
    try {
      await close()
    } catch (err) {
      result.cleanup_failure ??= failure(err)
    }
  }
  result.cleaned = !result.cleanup_failure && !!lab && lab.children.size === 0 && !existsSync(lab.root)
}

result.source.end = revision()
result.elapsed_ms = elapsed()
if (result.cleaned && !result.failure && !stop.signal.aborted) result.status = 'PASS'
else process.exitCode = 1
console.log(JSON.stringify(result))
