import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  availableReaders,
  canSample,
  caseLink,
  chartBuckets,
  coverageSources,
  eventLink,
  fileCheck,
  fileSnapshot,
  summary,
  eventsPath,
  filterProblem,
  filterTime,
  inScope,
  inputTime,
  intervalRate,
  observation,
  serviceProblem,
  sourceProblem,
  stamp,
  startView,
  translate,
  urgentCases,
} from './model.ts'
import { canWatch, changesPath, currentWindow, detailDelay, isFrozen, recentRange } from './watch.ts'
import { checkFile, example, fileLimit } from './import.ts'
import { explain, openQuestion, ruleName } from './signals.ts'

const t = translate(false)
const ru = translate(true)
const service = {
  id: 'shop',
  environment: 'production',
  name: 'Магазин',
  owner: 'on-call',
  domain: 'shop.test',
  routes: ['/', '/api/login'],
}
const connector = {
  service: 'shop',
  environment: 'production',
  source: 'proxy',
  format: 'nginx',
  resource: 'web-1',
  lab: true,
}
const proxy = {
  id: 'proxy',
  resource: 'web-1',
  format: 'nginx',
  mode: 'live',
  status: 'healthy',
  accepted: 1,
  trusted_request_id: true,
}
const catalog = {
  services: [{ ...service, sources: [proxy] }],
  connectors: [connector],
  capabilities: { lab: true, manage: true },
}
const period = { from: '2026-01-10T10:15:20.123456789Z', to: '2026-01-10T10:15:25.123456789Z' }
const row = { ts: period.from, method: 'POST', route: '/api/login', status: 200, request_time: 0.05 }
const json = (obj) => JSON.stringify(obj)
const validID = '9ac01a43edd179f5d30921112ad7cba9'

test('definitions support localized names and explicit routes, aliases and environment', () => {
  assert.equal(serviceProblem(service, t), undefined)
  for (const patch of [
    { id: 'Upper' },
    { environment: '' },
    { environment: 'a'.repeat(41) },
    { name: '\n' },
    { owner: 'someone@example.invalid' },
    { domain: 'https://shop.test' },
    { domain: 'shop..test' },
    { domain: 'shop.test:9999' },
    { domain: 's'.repeat(64) + '.test' },
    { routes: ['/a?argument=1'] },
    { routes: ['/a', '/a'] },
    { routes: ['/a//b'] },
    { routes: ['/a/..'] },
    { routes: [] },
  ])
    assert.ok(serviceProblem({ ...service, ...patch }, t))
  assert.match(serviceProblem({ ...service, name: '' }, ru), /название/)
  assert.equal(sourceProblem(proxy, t), undefined)
  assert.ok(sourceProblem({ ...proxy, resource: 'bad/path' }, t))
  assert.ok(sourceProblem({ ...proxy, id: 'A&B' }, t))
})

test('a live reader belongs to an exact environment and source, including revoked source IDs', () => {
  assert.deepEqual(availableReaders({ ...catalog, services: [] }), [connector])
  assert.deepEqual(availableReaders(catalog), [])
  for (const patch of [
    { environment: 'staging', sources: [] },
    { sources: [{ ...proxy, status: 'revoked' }] },
  ])
    assert.deepEqual(availableReaders({ ...catalog, services: [{ ...service, ...patch }] }), [])
  assert.equal(canSample(catalog, catalog.services[0]), true)
  for (const patch of [
    { id: 'second' },
    { environment: 'prod' },
    { sources: [{ ...proxy, mode: 'import' }] },
    { sources: [{ ...proxy, status: 'paused' }] },
    { sources: [{ ...proxy, resource: 'other' }] },
  ])
    assert.equal(canSample(catalog, { ...catalog.services[0], ...patch }), false)
  assert.equal(
    canSample({ ...catalog, capabilities: { manage: true, lab: false } }, catalog.services[0]),
    false,
  )
})

test('quiet and stopped inputs are distinct, imports and zero receipts cannot prove monitoring', () => {
  assert.equal(observation([{ ...proxy, status: 'quiet' }], t).tone, 'ok')
  assert.equal(observation([{ ...proxy, accepted: 0 }], t).tone, 'pending')
  assert.equal(observation([{ ...proxy, mode: 'import' }], t).tone, 'pending')
  assert.equal(observation([{ ...proxy, status: 'revoked' }], t).tone, 'pending')
  for (const status of ['delayed', 'paused', 'error', 'waiting', 'offline', 'unknown']) {
    const result = observation([proxy, { ...proxy, id: 'unknown', status }], t)
    assert.equal(result.tone, 'warn')
    assert.equal(result.active, 1)
    assert.equal(result.failed[0].status, status)
  }
})

test('case references carry only service scope and case identity, and never request a write', () => {
  const id = 'case-' + 'a'.repeat(24)
  const href = caseLink('svc-lab', 'shop', id)
  assert.equal(href, '#services?workspace=svc-lab&service=shop&case=' + id)
  assert.equal(startView(href, 'svc-lab').incident, id)
  assert.equal(startView(href, 'svc-other').incident, undefined)
  for (const hash of [
    '#services?service=shop&confirm=yes',
    href + '&case=' + id,
    href + '&workspace=svc-lab',
    href + '&token=field',
    '#services?service=shop&case=../unknown',
    '#services?service=shop&case=arbitrary',
    '#services?service=shop&case=' + id.toUpperCase(),
    '#services?service=shop&case=' + id.slice(0, -1),
  ])
    assert.deepEqual(startView(hash, 'svc-lab'), startView(''))
  assert.equal(startView('#services?service=shop').selected, 'shop')
})

test('time pivots preserve original precision, cursor and exact query, without inherited unrelated bounds', () => {
  const filters = { route: '/api/login', status: '200', request_id: validID, process: 'my+proc' }
  const path = eventsPath(
    'shop',
    { filters, frozen: period, cursors: ['ignored', 'opaque+cursor'] },
    { from: 'now', to: 'later' },
  )
  const parsed = new URL(path, 'http://127.0.0.1')
  assert.equal(parsed.pathname, '/services/shop/events')
  assert.deepEqual(Object.fromEntries(parsed.searchParams), {
    ...period,
    ...filters,
    cursor: 'opaque+cursor',
  })
  assert.equal(
    eventsPath('shop', { filters: { from: period.from } }, period),
    '/services/shop/events?from=' + encodeURIComponent(period.from),
  )
  assert.equal(inputTime(period.from), '2026-01-10T10:15:20')
  assert.equal(filterTime('2026-01-10T10:15'), '2026-01-10T10:15:00Z')
  assert.equal(stamp(period.from), '2026-01-10 10:15:20 UTC')
  assert.equal(stamp(''), '—')
  assert.equal(filterProblem(filters, t), undefined)
  for (const patch of [
    { from: period.to, to: period.from },
    { request_id: 'anonymous' },
    { status: '2' },
    { status: '700' },
  ])
    assert.ok(filterProblem(patch, ru))
})

test('chart aggregation preserves interval bounds, request counts and gaps', () => {
  const buckets = Array.from({ length: 60 }, (_, i) => ({
    from: String(i),
    to: String(i + 1),
    requests: i < 3 ? 0 : 1,
    errors: i === 4 ? 1 : 0,
    limited: i === 21 ? 1 : 0,
  }))
  const collapsed = chartBuckets(buckets)
  assert.equal(collapsed.length, 20)
  assert.deepEqual(collapsed[0], { from: '0', to: '3', requests: 0, errors: 0, limited: 0 })
  assert.equal(collapsed.at(-1).to, '60')
  for (const key of ['requests', 'errors', 'limited']) {
    const sum = (list) => list.reduce((n, b) => n + b[key], 0)
    assert.equal(sum(buckets), sum(collapsed))
  }
  assert.equal(intervalRate({ requests: 5 }, period), 1)
  assert.equal(intervalRate({ requests: 0 }, period), null)
})

test('scope requires the exact workspace, service and environment and active issues keep their order', () => {
  const event = { workspace: 'svc-lab', attrs: { service: 'shop', environment: 'production' } }
  assert.ok(inScope(event, 'svc-lab', service))
  assert.equal(inScope(event, 'svc-other', service), false)
  assert.equal(inScope(event, 'svc-lab', { ...service, id: 'second' }), false)
  assert.equal(inScope(event, 'svc-lab', { ...service, environment: 'staging' }), false)
  const items = ['low', 'high', 'medium'].map((severity, i) => ({ severity, status: 'open', id: i }))
  items.push(
    { severity: 'high', id: 3, status: 'recovered' },
    { severity: 'high', id: 4, status: 'closed' },
  )
  assert.deepEqual(
    urgentCases(items).map((c) => c.id),
    [1, 2, 0],
  )
  assert.equal(items[0].id, 0)
})

test('file preview validates each approved format and preserves numerical spelling', () => {
  for (const format of ['nginx', 'app', 'linux']) {
    const data = example(format, '/')
    assert.deepEqual(checkFile(data, { ...proxy, format }, service.routes, t), { count: 1, data })
  }
  const precise =
    json({ ...row, ts: '2026-01-10T10:15:20.123000000Z' }).slice(0, -1) + ',"msec":1768040120.123}'
  assert.deepEqual(checkFile(precise + '\r\n' + precise + '\n', proxy, service.routes, t), {
    count: 2,
    data: precise + '\n' + precise,
  })
  assert.equal(checkFile(json({ ...row, request_id: validID }), proxy, service.routes, t).count, 1)
  assert.equal(
    checkFile(
      json({ ts: row.ts, kind: 'login', auth: 'success' }),
      { format: 'linux' },
      service.routes,
      t,
    ).count,
    1,
  )
  assert.equal(
    checkFile(json({ ts: row.ts, kind: 'deploy' }), { format: 'app' }, service.routes, t).count,
    1,
  )
})

test('incompatible files stay local and diagnostics do not reproduce file content', () => {
  for (const content of [
    '',
    json({ ...row, extra: 'private-example' }),
    json(row).slice(0, -1) + ',"msec":1768040120.123}',
    json({ ...row, route: '/api/login?name=private-example' }),
    json({ ...row, method: 'invalid' }),
    json({ ...row, status: '200' }),
    json({ ...row, decision: 'private-example' }),
    json({ ...row, request_id: 'private-example' }),
    json(row).slice(0, -1) + ',"status":401}',
    json(row).slice(0, -1) + ',"s\\u0074atus":401}',
    'x'.repeat(fileLimit + 1),
    ' '.repeat(65536) + json(row),
    Array(501).fill(json(row)).join('\n'),
    json(row) + '\nnull',
  ]) {
    const result = checkFile(content, proxy, service.routes, ru)
    assert.equal(result.data, undefined)
    assert.ok(result.error && !result.error.includes('private-example'))
  }
  assert.ok(
    checkFile(
      json({ ...row, request_id: validID }),
      { ...proxy, trusted_request_id: false },
      service.routes,
      t,
    ).error,
  )
})

test('event links select a scoped paused context without adding filters or actions', () => {
  const id = 'a'.repeat(32) + ':svc-' + 'f'.repeat(64)
  const href = eventLink('svc-lab', 'shop', id)
  const view = startView(href, 'svc-lab')
  assert.equal(view.section, 'logs')
  assert.equal(view.selected, 'shop')
  assert.deepEqual(view.query, { filters: {}, focused: id })
  assert.equal(isFrozen(view.query), true)
  assert.equal(eventLink('svc-lab', 'shop', id.slice(1)), undefined)
  assert.deepEqual(startView(href, 'svc-other'), startView(''))
  assert.deepEqual(startView(href + '&action=attempt', 'svc-lab'), startView(''))
})

test('live hints retain precise UTC bounds and use the opaque revision only for the next page', () => {
  const revision = 'ab'.repeat(32)
  const hint = { ...period, revision }
  assert.ok(canWatch(hint) && currentWindow(hint))
  assert.equal(detailDelay(hint), 12000)
  assert.equal(detailDelay({}), 3000)
  assert.equal(changesPath('shop', 60), '/services/shop/changes?minutes=60')
  assert.equal(changesPath('shop', 60, revision), '/services/shop/changes?minutes=60&since=' + revision)
  assert.equal(changesPath('shop', 60, 'other'), changesPath('shop', 60))
  for (const patch of [
    { from: period.to },
    { to: period.from },
    { from: 'yesterday' },
    { to: period.to.slice(0, -1) },
    { revision: 'a' },
    { revision: revision.toUpperCase() },
  ])
    assert.equal(currentWindow({ ...hint, ...patch }), false)
  const current = eventsPath('shop', { filters: { decision: 'PASSED' } }, hint)
  assert.deepEqual(Object.fromEntries(new URL(current, 'http://127.0.0.1').searchParams), {
    ...period,
    decision: 'PASSED',
  })
})

test('frozen bounds survive an open-start search, cursor or record inspection', () => {
  const filters = { from: period.from }
  assert.equal(isFrozen({ filters }), false)
  for (const patch of [
    { focused: 'record' },
    { frozen: period },
    { cursors: ['p'] },
    { filters: { ...filters, to: period.to } },
  ])
    assert.equal(isFrozen({ filters, ...patch }), true)
  const paused = eventsPath('shop', { filters, frozen: period }, { from: 'other', to: 'future' })
  assert.deepEqual(Object.fromEntries(new URL(paused, 'http://127.0.0.1').searchParams), period)
})

test('Linux evidence permits a named service failure and reserves reader messages to the server', () => {
  const input = (patch) =>
    checkFile(
      json({ ts: row.ts, kind: 'service_failed', unit: 'demo-api.service', ...patch }),
      { format: 'linux' },
      service.routes,
      t,
    )
  assert.equal(input({}).count, 1)
  assert.ok(input({ unit: 'demo-api.socket' }).error)
  assert.ok(input({ kind: 'reader_status' }).error)
})

test('A delayed update retains the most recent complete server interval, even within a millisecond', () => {
  const previous = { from: '2026-01-14T11:45:00.000000001Z', to: '2026-01-14T12:00:00.000000001Z' }
  const values = ['2026-01-14T12:00:00Z', '2026-01-14T12:00:00.000Z', '2026-01-14T11:59:59.999999999Z']
  for (const to of values) {
    const earlier = { from: '2026-01-14T11:45:00Z', to }
    assert.equal(recentRange(earlier), earlier)
    assert.equal(recentRange(earlier, previous), previous)
    assert.equal(recentRange(previous, earlier), previous)
  }
  const later = { from: '2026-01-14T11:45:00.001Z', to: '2026-01-14T12:00:00.001Z' }
  assert.equal(recentRange(later, previous), later)
  assert.equal(recentRange(later, { ...previous, to: 'broken' }), later)
})

test('Coverage prioritizes interrupted readers, preserves active counts and keeps history reachable', () => {
  const sources = Object.freeze([
    { ...proxy, id: 'retired', status: 'revoked' },
    { ...proxy, id: 'upload', mode: 'import', status: 'imported' },
    { ...proxy, id: 'retired-file', mode: 'import', status: 'revoked' },
    { ...proxy, id: 'stopped', status: 'paused' },
    { ...proxy, id: 'old', status: 'quiet' },
    { ...proxy, id: 'newer', status: 'healthy' },
    { ...proxy, id: 'first', status: 'waiting', accepted: 0 },
    { ...proxy, id: 'stale', status: 'offline', reason: 'reader_stopped' },
    { ...proxy, id: 'monitor', format: 'availability', status: 'offline' },
    { ...proxy, id: 'late', status: 'delayed', lag_ms: 61000 },
    { ...proxy, id: 'unknown', status: 'unknown' },
    { ...proxy, id: 'fault', status: 'error' },
  ])
  const ranked = coverageSources(sources)
  assert.deepEqual(
    ranked.map((s) => s.id),
    [
      'stale',
      'late',
      'unknown',
      'fault',
      'first',
      'newer',
      'old',
      'stopped',
      'upload',
      'retired',
      'retired-file',
    ],
  )
  assert.equal(observation(ranked, t).active, 2)
  assert.equal(observation(ranked, ru).tone, 'warn')
  assert.equal(sources[0].id, 'retired')
})

test('Require atomic registration and an explicit Linux Fleet source for a file comparison', () => {
  const input = {
    ...connector,
    source: 'reader-a',
    format: 'linux',
    via: 'fleet',
    lab: false,
    file_label: 'release',
  }
  const candidate = {
    connectors: [input],
    atomic_connect: true,
    services: [],
    capabilities: { manage: true },
  }
  assert.deepEqual(availableReaders(candidate), [input])
  for (const atomic_connect of [undefined, false])
    assert.deepEqual(availableReaders({ ...candidate, atomic_connect }), [])
  assert.deepEqual(availableReaders({ ...candidate, capabilities: { manage: false } }), [])
  for (const change of [
    { file_label: '' },
    { file_label: '../other' },
    { file_label: null },
    { format: 'app' },
    { via: undefined },
    { resource: 'node/path' },
    { source: 'bad id' },
    { environment: '' },
    { service: 'other name' },
  ]) {
    assert.deepEqual(availableReaders({ ...candidate, connectors: [{ ...input, ...change }] }), [])
  }
})

test('A file result belongs to the observed instant, independent of device heartbeat and reader state', () => {
  const input = {
    ...proxy,
    format: 'linux',
    file_label: 'release',
    checked_at: period.to,
    last_at: period.to,
  }
  assert.equal(fileSnapshot(input, t).result, 'Waiting for the first file check')
  assert.equal(fileSnapshot({ ...input, status: 'paused' }, t).result, 'No file result recorded')
  assert.equal(fileSnapshot({ ...input, file_label: 'invalid label' }, t), undefined)
  assert.equal(fileSnapshot({ ...input, mode: 'import' }, t), undefined)
  const result = { ...input, file_integrity: 'match', file_observed_at: period.from }
  assert.deepEqual(fileSnapshot(result, t), {
    label: 'release',
    historical: false,
    observed: period.from,
    result: 'Matches approved value',
  })
  for (const status of ['paused', 'revoked']) {
    const prior = fileSnapshot({ ...result, status }, ru)
    assert.ok(prior.historical)
    assert.equal(prior.observed, period.from)
  }
  for (const change of [
    { file_observed_at: '' },
    { file_observed_at: 'unknown' },
    { file_integrity: 'unknown' },
    { file_integrity: undefined },
  ]) {
    const incomplete = fileSnapshot({ ...result, ...change }, t)
    assert.equal(incomplete.observed, undefined)
    assert.equal(incomplete.result, 'File result unconfirmed')
  }
})

test('Render only approved file observations and distinguish missing evidence from a difference', () => {
  const event = {
    kind: 'file_check',
    workspace: 'svc-store',
    id: 'record',
    source: 'service-journal',
    host: 'shop',
    product: 'bluesoc-service',
    attrs: {
      service: 'shop',
      environment: 'production',
      source_id: 'linux',
      reader: 'linux/1',
      resource: 'worker',
      file_label: 'release',
      integrity: 'unavailable',
    },
  }
  assert.deepEqual(fileCheck(event, t), { label: 'release', result: 'File check unavailable' })
  assert.equal(summary(event, ru), 'release · Проверить файл не удалось')
  assert.equal(
    summary({ ...event, attrs: { ...event.attrs, integrity: 'different' } }, t),
    'release · Differs from approved value',
  )
  assert.equal(
    summary({ ...event, attrs: { ...event.attrs, integrity: 'match' } }, ru),
    'release · Совпадает с эталоном',
  )
  for (const change of [
    { integrity: 'unknown' },
    { integrity: 1 },
    { file_label: 'Other' },
    { resource: 'other/file' },
    { source_id: '' },
    { reader: 'app/1' },
  ]) {
    assert.equal(summary({ ...event, attrs: { ...event.attrs, ...change } }, t), 'Unverified file check')
  }
  for (const change of [
    { workspace: '' },
    { host: 'other' },
    { product: 'other' },
    { kind: 'heartbeat' },
  ]) {
    assert.equal(fileCheck({ ...event, ...change }, t), undefined)
  }
  assert.equal(ruleName('file_review', t), 'File review')
  assert.match(openQuestion('file_review', ru), /не доказывает изменение/)
  for (const [reason, status, translation] of [
    [
      'The observed file digest differs from the approved value.',
      'open',
      /отличается от согласованного/,
    ],
    ['The approved file could not be checked.', 'open', /Состояние файла неизвестно/],
    ['A later file observation matched the approved digest.', 'recovered', /подтвердила совпадение/],
  ]) {
    const signal = { rule: 'file_review', reason, next: 'Review', status }
    assert.equal(explain(signal, false).reason, reason)
    assert.match(explain(signal, true).reason, translation)
  }
})
