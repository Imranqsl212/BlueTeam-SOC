import assert from 'node:assert/strict'
import { api, shop, notices, protection, changeGrant } from './client.mjs'

// Exercise the same authenticated SSE endpoint used by the console.
// Read only the retained synthetic prefix needed for this check.
async function stream(lab, user, workspace, after = '', status = 200) {
  const headers = {
    'X-Workspace': workspace,
    Origin: lab.origin,
    Authorization: 'Bearer ' + lab.team.tokens.get(user),
  }
  if (after) headers['Last-Event-ID'] = after
  const response = await fetch(lab.origin + '/api/v1/live', {
    headers,
    signal: AbortSignal.timeout(20000),
    redirect: 'error',
  })
  assert.equal(response.status, status)
  if (status !== 200) {
    await response.body.cancel()
    return
  }
  assert.match(response.headers.get('content-type'), /^text\/event-stream/)
  const reader = response.body.getReader()
  const decoder = new TextDecoder()
  let pending = ''
  return {
    async next() {
      for (;;) {
        const index = pending.indexOf('\n\n')
        if (index >= 0) {
          const frame = pending.slice(0, index)
          pending = pending.slice(index + 2)
          if (frame.startsWith('retry:') || frame.startsWith(':')) continue
          const lines = frame.split('\n')
          const field = (name) => lines.find((l) => l.startsWith(name + ': '))?.slice(name.length + 2)
          const data = JSON.parse(field('data'))
          if (field('event') === 'telemetry') {
            assert.equal(data.cursor, field('id'))
            assert.equal(data.event.workspace, workspace)
          }
          return { kind: field('event'), data }
        }
        const { value, done } = await reader.read()
        assert.ok(!done, 'SSE closed before its expected terminal frame')
        pending += decoder.decode(value, { stream: true })
        assert.ok(pending.length < 1024 * 1024, 'too many incomplete SSE bytes')
      }
    },
    close: () => reader.cancel(),
  }
}

export async function verifyIsolation(lab, caseID) {
  const other = api(lab, 'other')
  const admin = api(lab)
  const analyst = api(lab, 'analyst')
  for (const actor of ['admin', 'viewer', 'analyst', 'approver', 'other']) {
    const session = await api(lab, actor)('/session')
    assert.deepEqual(session, {
      actor,
      workspace: actor === 'other' ? 'svc-other' : 'svc-lab',
      role: actor === 'other' ? 'admin' : actor,
    })
  }
  await other('/services', {
    id: 'shop',
    name: 'Other sample',
    owner: 'ops',
    environment: 'staging',
    routes: ['/api/orders'],
    domain: 'other.test',
  })
  await other(shop + '/sources', {
    id: 'app',
    mode: 'import',
    resource: 'other-app',
    format: 'app',
    trusted_request_id: true,
  })
  const sample = {
    id: '00000000000000000000000000000001',
    ts: new Date().toISOString(),
    method: 'GET',
    route: '/api/orders',
    status: 200,
    latency_ms: 6,
  }
  sample.request_id = sample.id
  const result = await other(shop + '/sources/app/import', { data: JSON.stringify(sample) + '\n' })
  assert.equal(result.accepted, 1)
  const foreign = await other(shop + '/events')
  assert.equal(foreign.events.length, 1)
  assert.equal(foreign.events[0].workspace, 'svc-other')
  const shift = '/services/workspaces/current/shift'
  const own = await api(lab, 'viewer')(shift + '?minutes=60&environment=production')
  assert.equal(own.workspace, 'svc-lab')
  assert.deepEqual(
    own.services.map((r) => r.service),
    ['second', 'shop'],
  )
  const duty = own.services[1]
  assert.equal(duty.cases.open, 0)
  assert.equal(duty.training.first_case_id, caseID)
  assert.equal(duty.training.high, 1)
  assert.equal(duty.training.pending + duty.training.failed + duty.training.unacknowledged, 0)
  assert.equal(duty.live_readers, 3)
  const separateShift = await other(shift)
  assert.equal(separateShift.workspace, 'svc-other')
  assert.equal(separateShift.services.length, 1)
  assert.equal(separateShift.services[0].environment, 'staging')
  assert.equal(separateShift.services[0].training.open, 0)
  assert.ok(!JSON.stringify(separateShift).includes(caseID))
  assert.deepEqual((await other(shift + '?environment=production')).services, [])
  await api(lab, 'analyst', 'svc-other')(shift, undefined, 403)
  const report = await other(shop + '/report')
  assert.equal(report.environment, 'staging')
  assert.equal(report.traffic.requests, 1)
  assert.equal(report.sources.length, 1)
  assert.equal(report.open_cases + report.history.length + report.deliveries.length, 0)
  assert.ok(!report.operation)
  assert.equal((await other(protection)).available, false)
  const otherNotices = await other(notices)
  assert.equal(otherNotices.routes.length + otherNotices.deliveries.length, 0)
  await other(shop + '/report?case=' + caseID, undefined, 404)
  await other(shop + '/cases/' + caseID, undefined, 404)
  await admin('/services/second/report?case=' + caseID, undefined, 404)
  await admin(shop + '/events?context=' + encodeURIComponent(foreign.events[0].id), undefined, 404)
  const storage = await admin(shop + '/storage')
  assert.equal(storage.profile, 'team')
  assert.equal(storage.manage, false)
  assert.equal(storage.hours, 0)
  assert.equal(storage.paused, 'profile')
  assert.ok(storage.protected >= 18)
  assert.equal((await other(shop + '/storage')).records, 1)
  await admin(shop + '/storage/preview', { hours: 1 }, 403)
  await admin(shop + '/storage/apply', { hours: 1, confirm: true, preview_id: 'a'.repeat(64) }, 403)
  const original = await analyst(shop + '/report?case=' + caseID)
  assert.equal(original.incident.id, caseID)
  const sampleCases = await analyst(shop + '/cases?state=open&scope=training')
  assert.equal(sampleCases.total, 1)
  assert.equal(sampleCases.cases[0].id, caseID)
  assert.equal(sampleCases.cases[0].case.workspace, 'svc-lab')
  assert.equal((await analyst(shop + '/cases?state=open&scope=service')).total, 0)
  assert.equal((await other(shop + '/cases')).total, 0)
  await api(lab, 'analyst', 'svc-other')(shop + '/cases', undefined, 403)
  await analyst(shop + '/cases?scope=training&scope=service', undefined, 400)
  assert.equal(original.incident.evidence_ids.length, 18)
  const eventID = encodeURIComponent(original.incident.evidence_ids[0])
  assert.deepEqual((await analyst(shop + '/events?context=' + eventID)).related, {
    case_ids: [caseID],
    total: 1,
  })
  assert.equal((await analyst(shop + '/cases?event_id=' + eventID)).cases[0].id, caseID)
  await other(shop + '/cases?event_id=' + eventID, undefined, 404)
  const analysis = shop + '/cases/' + caseID + '/analysis'
  const summary = await api(lab, 'viewer')(analysis)
  assert.equal(summary.provider, 'built-in')
  assert.equal(summary.model, undefined)
  assert.equal(summary.version, sampleCases.cases[0].case.version)
  assert.equal(summary.case_id, caseID)
  assert.equal(summary.training, true)
  assert.ok(summary.unknowns.includes('cause'))
  assert.deepEqual(
    summary.facts.find((f) => f.kind === 'records').event_ids,
    original.incident.evidence_ids,
  )
  const refusals = summary.facts.find((f) => f.kind === 'paired_denials')
  assert.equal(refusals.count, 6)
  assert.equal(refusals.event_ids.length, 12)
  assert.ok(refusals.event_ids.every((id) => original.incident.evidence_ids.includes(id)))
  const input = { question: 'lineage', version: summary.version, snapshot: summary.snapshot }
  await api(lab, 'viewer')(analysis, input, 403)
  await analyst(analysis, input, 403)
  await other(analysis, undefined, 404)
  await admin('/services/second/cases/' + caseID + '/analysis', undefined, 404)
  assert.equal(original.deliveries.length, 1)
  await other(
    shop + '/events?context=' + encodeURIComponent(original.incident.evidence_ids[0]),
    undefined,
    404,
  )
  await api(lab, 'analyst', 'svc-other')(shop + '/events', undefined, 403)
  await api(lab, 'other', 'svc-lab')(notices, undefined, 403)
  await api(lab, 'viewer')(shop + '/rules/preview', {}, 403)
  await api(lab, 'viewer')(shop + '/cases/' + caseID + '/regression', undefined, 403)
  await stream(lab, 'other', 'svc-lab', '', 403)
  const peer = await stream(lab, 'other', 'svc-other')
  let foreignCursor
  try {
    const { kind, data } = await peer.next()
    assert.equal(kind, 'telemetry')
    assert.equal(data.event.id, foreign.events[0].id)
    foreignCursor = data.cursor
  } finally {
    await peer.close()
  }
  await stream(lab, 'viewer', 'svc-lab', foreignCursor, 409)
  const first = await stream(lab, 'viewer', 'svc-lab')
  let cursor, firstID
  try {
    const { kind, data } = await first.next()
    assert.equal(kind, 'telemetry')
    cursor = data.cursor
    firstID = data.event.id
  } finally {
    await first.close()
  }
  const resumed = await stream(lab, 'viewer', 'svc-lab', cursor)
  let frames = 0
  try {
    const next = await resumed.next()
    assert.equal(next.kind, 'telemetry')
    assert.notEqual(next.data.event.id, firstID)
    assert.notEqual(next.data.cursor, cursor)
    await changeGrant(lab, 'viewer', 'revoked')
    // The response may contain frames written before the grant commit.
    // Require the terminal event and refuse delivery through a fresh call.
    for (;;) {
      const { kind } = await resumed.next()
      if (kind === 'access-revoked') break
      assert.equal(kind, 'telemetry')
      assert.ok(++frames <= 256)
    }
    await stream(lab, 'viewer', 'svc-lab', '', 403)
    await api(lab, 'viewer')(shift, undefined, 403)
  } finally {
    await resumed.close()
    await changeGrant(lab, 'viewer', 'viewer')
  }
  return {
    shiftServices: own.services.length,
    shiftRevocation: 403,
    evidenceBacklink: true,
    separateCasePages: true,
    teamJournalExpiryDenied: true,
    builtInSummaryLinks: refusals.event_ids.length,
    sameServiceName: true,
    workspaces: 2,
    foreignCases: 0,
    foreignDeliveries: 0,
    sourceCount: 1,
    streamResume: true,
    foreignCursor: 409,
    revocationFrame: true,
    viewerRestored: true,
    revokedReview: 409,
  }
}

export async function verifyRuleReview(lab) {
  const send = api(lab)
  const path = shop + '/rules'
  const initial = (await send(path)).tuning
  assert.ok(initial.can_change)
  let last = initial
  for (const [min_denied, min_errors] of [
    [7, 5],
    [4, 3],
  ]) {
    const req = { min_denied, min_errors, revision: last.revision }
    const preview = await send(path + '/preview', req)
    assert.ok(preview.observations >= 60)
    const demo = preview.rows.find(
      (v) => v.training && v.rule === 'auth_denials' && v.route === '/api/login',
    )
    assert.ok(demo?.before && demo?.after)
    const confirm = { ...req, confirm: true, preview_id: preview.preview_id }
    await send(path + '/apply', { ...confirm, confirm: false }, 400)
    const { tuning } = await send(path + '/apply', confirm)
    assert.notEqual(tuning.revision, last.revision)
    assert.deepEqual([tuning.min_denied, tuning.min_errors], [min_denied, min_errors])
    await send(path + '/apply', confirm, 409)
    last = tuning
  }
  assert.notEqual(initial.revision, last.revision)
  return {
    steps: [
      [4, 3],
      [7, 5],
      [4, 3],
    ],
    sameTrainingDecision: true,
    replay: 409,
  }
}
