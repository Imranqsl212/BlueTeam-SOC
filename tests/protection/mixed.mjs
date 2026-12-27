// Run with the local, prebuilt protection tools. The measured workload
// appends three synthetic streams. No host collector or external integrations.
import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { readFileSync } from 'node:fs'
import { parseArgs } from 'node:util'
import { setTimeout as delay } from 'node:timers/promises'
import { Lab } from '../../ops/protection/runtime.mjs'
import { api, configure, createService, notices, shop } from './client.mjs'
import { browse } from './browser.mjs'
import { Metrics, monitorLab } from './metrics.mjs'
import { normalizedLine, createWorkload, eventID, mixedProfile, mixPlan } from './workload.mjs'

const {
  values: { smoke },
} = parseArgs({ options: { smoke: { type: 'boolean', default: false } } })
const groups = smoke ? 3 : mixedProfile.groups
const start = 'stop batch synced to the three lab files'
const restored = 'start and late batch synced to the three lab files'
const m = new Metrics({
  lag: ['scheduled group start', 'driver begins group'],
  feed: ['first write of a phase', 'all three files synced'],
  browser_wait: [start, 'matching log request begins in the browser'],
  browser_read: ['matching log request begins', 'matching record decoded by Playwright'],
  browser_data: [start, 'matching record decoded by Playwright'],
  ui: [start, 'corresponding visible Log Explorer row and two animation frames'],
  opened: [start, 'open case and exact trigger visible through service API'],
  receipt: [start, 'matching receipt in local journal and accepted status through service API'],
  recovered: [restored, 'same case reported recovered at the new start timestamp'],
  recovery_receipt: [restored, 'matching recovery receipt and accepted status through service API'],
  search: ['request ID lookup submitted', 'both expected source records validated'],
})
const result = {
  profile: 'mixed-files-v1',
  platform: process.platform,
  arch: process.arch,
  node: process.version,
  trial: smoke ? 'smoke' : 'full',
  groups,
  period_ms: mixedProfile.periodMs,
  completed: 0,
  observations: [],
  phase: 'starting',
  status: 'FAIL',
  poll_ms: 75,
}
const prior = new Set()
const ledger = new Map()
const sha = (path) => createHash('sha256').update(readFileSync(path)).digest('hex')
function check(condition, label) {
  if (!condition) {
    result.check ??= label
    throw new assert.AssertionError({ message: label })
  }
}

async function observations(tasks) {
  const settled = await Promise.allSettled(tasks)
  const failure = settled.find((t) => t.status === 'rejected')
  if (failure) throw failure.reason
  return settled.map((t) => t.value)
}
async function waitFor(probe, label, limit = 15000) {
  const deadline = performance.now() + limit
  while (performance.now() < deadline) {
    const outcome = await probe()
    if (outcome) return outcome
    await delay(result.poll_ms)
  }
  result.check ??= label
  throw new DOMException(label, 'TimeoutError')
}

// Arm both observers before the writer appends anything. The UI end does
// not wait for the network observer, another polling cycle or a case read.
async function armUI(page, { stopID, unit, stopTime }) {
  const marker = { stopID, unit, stopTime }
  const handle = await page.evaluateHandle((target) => {
    // Keep the browser's promise on this temporary handle. The driver times
    // its completion using the same clock as the disk writer.
    const shown = new Promise((resolve) => {
      let settling = false
      const observer = new MutationObserver(look)
      function finish(value) {
        observer.disconnect()
        clearTimeout(timeout)
        resolve(value)
      }
      function look() {
        if (settling) return
        const rows = document.querySelectorAll('.svc-records li')
        for (const row of rows) {
          if (
            row.querySelector('code')?.textContent !== target.unit ||
            !row.textContent.includes('service_stop') ||
            Date.parse(row.querySelector('time')?.dateTime) !== Date.parse(target.stopTime)
          )
            continue
          settling = true
          requestAnimationFrame(() =>
            requestAnimationFrame(() => {
              if (!row.isConnected) {
                settling = false
                look()
                return
              }
              const box = row.getBoundingClientRect(),
                style = getComputedStyle(row)
              if (!box.width || !box.height || style.visibility !== 'visible' || style.opacity === '0')
                return finish({ error: true })
              finish({
                bound: row.getAttribute('data-event-id'),
                inViewport:
                  box.bottom > 0 && box.top < innerHeight && box.left < innerWidth && box.right > 0,
              })
            }),
          )
          return
        }
      }
      const timeout = setTimeout(() => finish(null), 15000)
      observer.observe(document.body, {
        childList: true,
        subtree: true,
        attributes: true,
        characterData: true,
      })
      look()
    })
    return { shown }
  }, marker)
  const requests = new Map()
  const isLog = (url) => new URL(url).pathname === '/api/v1' + shop + '/events'
  function started(req) {
    if (isLog(req.url())) requests.set(req, m.now())
  }
  page.on('request', started)
  const body = page
    .waitForResponse(
      async (response) => {
        if (response.status() !== 200 || !isLog(response.url())) return false
        try {
          const event = (await response.json()).events?.find((e) => e.id === stopID)
          return (
            event?.kind === 'service_stop' &&
            event.attrs.unit === unit &&
            event.attrs.source_id === 'stream-linux' &&
            Date.parse(event.ts) === Date.parse(stopTime)
          )
        } catch {
          return false
        }
      },
      { timeout: 15000 },
    )
    .then((response) => ({ started: requests.get(response.request()), at: m.now() }))
  const rendered = handle
    .evaluate((h) => h.shown)
    .then((row) => {
      if (!row) throw new DOMException('log row', 'TimeoutError')
      check(!row.error && row.inViewport, 'record outside visible log area')
      if (row.bound !== null) check(row.bound === stopID, 'wrong rendered event ID')
      return { at: m.now(), bound: row.bound }
    })
  // If file preparation fails, closing the page cancels both observers.
  body.catch(() => {})
  rendered.catch(() => {})
  return async function measure(batch) {
    const start = batch.writtenAt
    try {
      const [row, reply] = await observations([
        m.time('ui', () => rendered, start),
        m.time('browser_data', () => body, start),
      ])
      if (reply.started !== undefined) {
        if (reply.started >= start) m.record('browser_wait', start, reply.started)
        m.record('browser_read', reply.started, reply.at)
      }
      result.observations.push({
        group: batch.index + 1,
        matching_request_ms: reply.started === undefined ? null : Math.round(reply.started - start),
        response_ms: Math.round(reply.at - start),
        visible_ms: Math.round(row.at - start),
      })
      return row.bound === null
        ? 'browser record ID plus unique visible unit and time'
        : 'browser and rendered event IDs'
    } finally {
      page.off('request', started)
      await handle.dispose()
    }
  }
}

async function receipt(lab, send, kind, rule = 'service_stopped') {
  return waitFor(async () => {
    const state = await send(notices)
    check(state.failed === 0 && state.dropped === 0, 'failed or dropped notice')
    const fresh = state.deliveries.filter((d) => !prior.has(d.id))
    if (!fresh.length) return false
    check(fresh.length === 1, 'unexpected notification count')
    const [entry] = fresh
    check(
      entry.kind === kind && entry.rule === rule && entry.receiver === 'duty',
      'unexpected notification scope',
    )
    if (entry.status !== 'accepted') return false
    check(
      entry.attempts === 1 && entry.accepted_at && !entry.acknowledged_at,
      'unexpected receipt state',
    )
    const matches = lab.receipts().filter((row) => row.delivery_id === entry.id)
    const row = matches[0]
    check(
      matches.length === 1 &&
        row.kind === kind &&
        row.case_id === entry.case_id &&
        row.workspace === 'svc-lab' &&
        row.service === 'shop' &&
        row.receiver === 'duty' &&
        row.rule === rule,
      'receipt did not match accepted delivery',
    )
    prior.add(entry.id)
    return entry.case_id
  }, 'notification')
}

function checkCounts(detail, batch) {
  const { traffic } = detail
  const expected = batch.totals
  check(
    !detail.truncated && traffic.requests === expected.requests && traffic.paired === expected.paired,
    'logical request totals',
  )
  check(
    traffic.success === traffic.requests && traffic.errors + traffic.denied + traffic.limited === 0,
    'unexpected HTTP outcomes',
  )
  check(
    traffic.by_route['/api/orders'] === (batch.index + 1) * 96 &&
      traffic.by_route['/api/login'] === (batch.index + 1) * 24,
    'route totals',
  )
  for (const [id, stats] of Object.entries(expected.bySource)) {
    const source = detail.service.sources.find((s) => s.id === id)
    check(
      source &&
        source.accepted === stats.accepted &&
        source.duplicates === stats.duplicates &&
        source.conflicts === 0 &&
        source.invalid === 0,
      'source counters',
    )
  }
}

async function caseState(send, batch, previous) {
  return waitFor(async () => {
    const detail = await send(shop)
    const issue = detail.cases.find((c) => c.subject === 'stream-linux/' + batch.unit)
    if (!issue || issue.status !== (previous ? 'recovered' : 'open')) return false
    check(
      detail.cases.length === batch.index + 1 &&
        issue.rule === 'service_stopped' &&
        !issue.example &&
        !issue.truncated,
      'unexpected case set',
    )
    check(issue.case?.event_ids.includes(batch.stopID), 'missing trigger ID')
    check(
      issue.severity === (previous ? 'low' : 'medium') &&
        Date.parse(issue.evidence_at) === Date.parse(previous ? batch.startTime : batch.stopTime),
      'case evidence or importance changed',
    )
    if (previous) check(previous === issue.id, 'recovery opened a different case')
    return { id: issue.id, detail }
  }, 'case state')
}

async function settleSources(send, detail, batch) {
  const ready = (state) =>
    Object.entries(batch.totals.bySource).every(([id, stats]) => {
      const src = state.service.sources.find((s) => s.id === id)
      return src && src.accepted >= stats.accepted && src.duplicates >= stats.duplicates
    })
  if (!ready(detail)) {
    detail = await waitFor(async () => {
      const current = await send(shop)
      return ready(current) && current
    }, 'files committed')
  }
  checkCounts(detail, batch)
}

async function search(send, batch) {
  const response = await send(shop + '/events?request_id=' + batch.lateRequestID)
  check(response.events?.length === 2 && !response.next && !response.truncated, 'lookup count')
  for (const reader of ['nginx', 'app']) {
    const item = response.events.find((e) => e.attrs.source_id === 'stream-' + reader)
    check(
      item?.id === eventID(reader, batch.lateRequestID) && item.attrs.request_id === batch.lateRequestID,
      'lookup counterpart',
    )
  }
}

function expectedRows(epoch) {
  for (let i = 0; i < groups; i++) {
    const g = mixPlan(i, epoch)
    for (const batch of [g.begin, g.recover])
      for (const [reader, records] of Object.entries(batch)) {
        for (const row of records) ledger.set(eventID(reader, row.id), { row, reader })
      }
  }
}

async function reconcile(send, epoch, final) {
  expectedRows(epoch)
  check(ledger.size === final.totals.accepted, 'unexpected plan size')
  let next = '',
    pages = 0,
    priorTS = Infinity,
    lastID = ''
  do {
    const data = await send(shop + '/events' + (next ? '?cursor=' + encodeURIComponent(next) : ''))
    check(!data.truncated && data.events.length > 0, 'missing search page')
    pages++
    for (const event of data.events) {
      const expected = ledger.get(event.id)
      check(expected, 'unexpected or duplicate event ID')
      const { row, reader } = expected
      const ts = Date.parse(event.ts)
      check(ts < priorTS || (ts === priorTS && event.id < lastID), 'search order')
      priorTS = ts
      lastID = event.id
      check(
        event.kind === (row.kind || 'http_request') &&
          ts === Date.parse(row.ts) &&
          event.attrs.source_id === 'stream-' + reader &&
          event.attrs.service === 'shop' &&
          event.attrs.environment === 'production',
        'changed event metadata',
      )
      for (const key of [
        'method',
        'route',
        'status',
        'auth',
        'request_id',
        'unit',
        'process',
        'decision',
      ]) {
        const value = key === 'decision' && row[key] === '-' ? undefined : row[key]
        check(value === event.attrs[key], 'changed event detail ' + key)
      }
      if (reader !== 'linux')
        check(event.attrs.latency_ms === (reader === 'app' ? 18 : 21), 'changed latency')
      check(
        createHash('sha256').update(normalizedLine(reader, row)).digest('hex') === event.hash,
        'normalized event digest',
      )
      ledger.delete(event.id)
    }
    next = data.next
  } while (next)
  check(ledger.size === 0, 'missing event ID')
  const detail = await send(shop)
  checkCounts(detail, final)
  check(
    detail.cases.length === groups &&
      detail.cases.every((c) => c.status === 'recovered' && c.rule === 'service_stopped'),
    'case reconciliation',
  )
  const queue = await send(notices)
  check(
    queue.failed + queue.pending + queue.dropped === 0 &&
      queue.deliveries.length === 2 * groups &&
      prior.size === 2 * groups,
    'notification reconciliation',
  )
  return {
    pages,
    verified_events: final.totals.accepted,
    cases: detail.cases.length,
    confirmed_notifications: prior.size,
    totals: final.totals,
  }
}

async function cycleSource(lab, writer, send) {
  // Reader observations belong to the journal and must never increase the
  // synthetic source's accepted count or masquerade as fresh telemetry.
  const source = (detail) => detail.service.sources.find((s) => s.id === 'stream-linux')
  const initial = source(await send(shop))
  check(initial?.status === 'healthy' && initial.last_at, 'unexpected initial source state')
  let visibilityCase
  async function observe(status) {
    const detail = await waitFor(async () => {
      const state = await send(shop)
      return source(state)?.status === status && state
    }, 'Linux source status')
    const current = source(detail)
    check(
      current.accepted === initial.accepted &&
        current.duplicates === initial.duplicates &&
        current.last_at === initial.last_at &&
        current.invalid + current.conflicts === 0,
      'reader changed source counters',
    )
    const offline = status === 'offline'
    check(current.reason === (offline ? 'reader_unavailable' : ''), 'unexpected reader transition')
    const problem = detail.cases.find(
      (c) => c.rule === 'visibility_lost' && c.subject === 'stream-linux',
    )
    check(
      detail.cases.length === groups + 1 && problem?.status === (offline ? 'open' : 'recovered'),
      'visibility case state',
    )
    const page = await send(shop + '/events?kind=reader_status&source_id=stream-linux')
    const states = offline ? ['offline'] : ['restored', 'offline']
    check(page.events.length === states.length && !page.next, 'missing or duplicate reader transition')
    for (const [index, expected] of states.entries()) {
      const event = page.events[index]
      check(
        event.kind === 'reader_status' &&
          event.attrs.origin === 'reader' &&
          event.attrs.source_id === 'stream-linux' &&
          event.attrs.state === expected,
        'reader transition identity or order',
      )
    }
    check(
      problem.case?.event_ids.includes(page.events.at(-1).id),
      'missing original visibility evidence',
    )
    if (offline) visibilityCase = problem.id
    else check(visibilityCase === problem.id, 'visibility recovery opened a new case')
    const delivered = await receipt(lab, send, offline ? 'incident' : 'recovery', 'visibility_lost')
    check(delivered === problem.id, 'visibility receipt belongs to another case')
    return {
      status,
      reason: current.reason,
      accepted: current.accepted,
      duplicates: current.duplicates,
      markers: states.length,
      case_status: problem.status,
    }
  }
  const absent = await writer.outage(() => observe('offline'))
  const after = await observe('healthy')
  const queue = await send(notices)
  check(
    prior.size === groups * 2 + 2 &&
      lab.receipts().length === prior.size &&
      queue.deliveries.length === prior.size &&
      queue.pending + queue.failed + queue.dropped === 0,
    'unexpected queue after recovery',
  )
  return { before: initial.status, absent, after, same_case: true, additional_receipts: 2 }
}

async function runProfile(lab, view) {
  const send = api(lab)
  await view.button('Log Explorer').click()
  await view.service.getByRole('heading', { name: 'Live records', exact: true }).waitFor()
  const writerEpoch = Date.now()
  const writer = await createWorkload(lab, { epochMs: writerEpoch })
  let final
  try {
    const monitor = await monitorLab(lab)
    try {
      const start = m.now()
      for (let i = 0; i < groups; i++) {
        const planned = start + i * mixedProfile.periodMs
        while (m.now() < planned) await delay(Math.max(1, planned - m.now()))
        const measureUI = await armUI(view.page, mixPlan(i, writerEpoch))
        result.phase = 'opening'
        const active = await writer.begin(i)
        m.record('lag', planned, active.writingAt)
        m.record('feed', active.writingAt, active.writtenAt)
        const [method, issue, id] = await observations([
          measureUI(active),
          m.time('opened', () => caseState(send, active), active.writtenAt),
          m.time('receipt', () => receipt(lab, send, 'incident'), active.writtenAt),
        ])
        check(id === issue.id, 'incident receipt belongs to another case')
        await settleSources(send, issue.detail, active)
        result.ui_method = method
        result.phase = 'recovery'
        final = await writer.recover(i)
        m.record('feed', final.writingAt, final.writtenAt)
        const [recovered, delivered] = await observations([
          m.time('recovered', () => caseState(send, final, issue.id), final.writtenAt),
          m.time('recovery_receipt', () => receipt(lab, send, 'recovery'), final.writtenAt),
        ])
        check(recovered.id === delivered, 'recovery receipt belongs to another case')
        await settleSources(send, recovered.detail, final)
        result.phase = 'search'
        await m.time('search', () => search(send, final))
        result.completed++
      }
    } finally {
      result.resources = await monitor.stop()
    }
    check(result.resources.complete, 'incomplete panel resource measurements')
    result.phase = 'reconciliation'
    result.verified = await reconcile(send, writerEpoch, final)
    check(lab.receipts().length === prior.size, 'unmatched notification receipts')
    result.phase = 'visibility'
    result.visibility = await cycleSource(lab, writer, send)
  } finally {
    await writer.close()
  }
}

async function main() {
  const lab = new Lab({ mixed: true })
  try {
    result.panel_sha256 = sha(lab.commands.panel)
    result.gateway_sha256 = sha(lab.commands.gateway)
    result.nginx_sha256 = sha(lab.commands.nginx)
    await lab.start()
    result.phase = 'setup'
    await createService(lab, 'shop', ['stream-nginx', 'stream-app', 'stream-linux'])
    await configure(lab)
    result.phase = 'browser'
    await browse(lab, 'admin', (view) => runProfile(lab, view), {
      id: 'shop',
      width: 1600,
      height: 1000,
    })
    result.phase = 'cleanup'
  } finally {
    await lab.close()
  }
  result.phase = 'complete'
  result.status = 'PASS'
}

try {
  await main()
} catch (error) {
  const location = String(error?.stack || '').match(
    /(?:mixed|client|browser|metrics|workload|runtime)\.mjs:\d+:\d+/,
  )
  if (location) result.location = location[0]
  result.outcome =
    error?.name === 'TimeoutError' ? 'timeout' : error?.code === 'ERR_ASSERTION' ? 'mismatch' : 'error'
  process.exitCode = 1
} finally {
  result.timings = m.report()
  console.log(JSON.stringify(result))
}
