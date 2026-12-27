import assert from 'node:assert/strict'
import test from 'node:test'
import { edgeAction, edgeActions, edgeEvent, edgeModule, edgeSources, validEdge } from './edge.ts'
import { checkFile, example } from './import.ts'
import {
  availableReaders,
  eventsPath,
  filterProblem,
  sourceProblem,
  summary,
  translate,
} from './model.ts'
import { reportNotes, reportScope } from './report-model.ts'
import { missingHTTP, recentLiveResponse, trafficCoverage } from './traffic.ts'

const en = translate(false)
const ru = translate(true)
const source = {
  id: 'front',
  resource: 'store',
  format: 'cloudflare',
  mode: 'import',
  trusted_request_id: false,
  status: 'imported',
}
const ts = '2026-03-10T11:00:00.000000001Z'
const line = example(source.format, '/', ts)
const sample = JSON.parse(line)
const record = (patch) => JSON.stringify({ ...sample, ...patch })
const check = (value, patch = {}) => checkFile(value, { ...source, ...patch }, ['/'], en)

test('Cloudflare accepts a prepared import only and can never become a linked live reader', () => {
  assert.equal(sourceProblem(source, en), undefined)
  assert.deepEqual(check(line), { count: 1, data: line })
  assert.deepEqual(sample, {
    kind: 'edge_decision',
    id: 'c'.repeat(64),
    ts,
    edge_source: 'waf',
    match_index: 0,
    action: 'block',
  })
  for (const patch of [{ mode: 'live' }, { trusted_request_id: true }]) {
    assert.ok(sourceProblem({ ...source, ...patch }, en))
    assert.equal(check(line, patch).data, undefined)
  }
  const fake = { ...source, service: 'shop', environment: 'production', source: 'bad', lab: true }
  assert.deepEqual(availableReaders({ connectors: [fake, { ...fake, via: 'local-check' }] }), [])
  for (const format of ['docker', 'cloudtrail', 'app', 'linux', 'nginx', 'availability']) {
    assert.equal(check(line, { format }).data, undefined)
  }
})

test('A file with an original Logpush row, a duplicate or an extra field stays local', () => {
  const unsupported = [
    '{"Source":"waf","Action":"block","Datetime":"2026-03-10T11:00:00Z","ClientRequestHost":"private.test"}',
    record({ client: 'private.test' }),
    record({ request_id: 'a'.repeat(32) }),
    record({ id: undefined }),
    record({ kind: 'http_request' }),
    record({ match_index: null }),
    record({ edge_source: 'WAF' }),
    record({ edge_source: 'network' }),
    record({ action: 'LOG' }),
    record({ action: 'unmapped' }),
    record({ id: 'A'.repeat(64) }),
    record({ id: 'a'.repeat(63) }),
    line.replace('"id":', '"id":"private.test","id":'),
    line.replace('"id":', '"\\u0069d":"private.test","id":'),
    line.replace('"id":', '"ID":"private.test","id":'),
  ]
  for (const invalid of unsupported) {
    const result = check([line, invalid].join('\n'))
    assert.equal(result.data, undefined)
    assert.match(result.error, /Check line 2.*prepare-export/)
    assert.doesNotMatch(result.error, /private\.test/)
  }
})

test('The match index must be a canonical integer from zero through 65535', () => {
  const index = (value) => line.replace('"match_index":0', '"match_index":' + value)
  for (const valid of ['0', '1', '65535', '   51   ']) assert.equal(check(index(valid)).count, 1)
  for (const invalid of ['-1', '-0', '0.0', '1e0', '65535.000', '65536', '"1"', 'false', '0.125']) {
    assert.equal(check(index(invalid)).data, undefined)
  }
  assert.equal(check(index('2').replace('match_index', 'match_\\u0069ndex')).count, 1)
})

test('UTC dates and nanoseconds survive review without repair or rounding', () => {
  for (const time of [
    ts,
    '2024-02-29T14:59:59Z',
    '0001-01-01T00:00:00.000Z',
    '9999-12-31T23:59:59.999999999Z',
  ]) {
    const original = record({ ts: time })
    assert.deepEqual(check(original), { data: original, count: 1 })
  }
  for (const time of [
    '2026-02-29T00:00:00Z',
    '0000-01-01T00:00:00Z',
    '2026-01-01T11:24:17+00:00',
    '2026-01-01T00:00:00.0123456789Z',
    '2026-01-01T24:00:00Z',
  ]) {
    assert.equal(check(record({ ts: time })).data, undefined)
  }
})

test('Every prepared action and module has exact filters in both languages', () => {
  assert.equal(new Set(edgeActions).size, 19)
  assert.equal(new Set(edgeSources).size, 23)
  const lines = []
  for (const action of edgeActions) {
    assert.ok(edgeAction(action, en))
    assert.ok(edgeAction(action, ru))
    for (const edge_source of edgeSources) {
      assert.ok(edgeModule(edge_source, en))
      assert.ok(edgeModule(edge_source, ru))
      assert.equal(filterProblem({ edge_source, action, kind: 'edge_decision' }, ru), undefined)
      lines.push(record({ action, edge_source, id: lines.length.toString(16).padStart(64, '0') }))
    }
  }
  const data = lines.join('\n')
  assert.deepEqual(check(data), { count: 437, data })
  for (const patch of [{ action: 'UpdateRole' }, { action: 'die' }, { edge_source: 'WAF' }])
    assert.ok(filterProblem({ kind: 'edge_decision', ...patch }, en))
  for (const action of ['UpdateRole', 'die', 'log', 'block'])
    assert.equal(filterProblem({ action }, en), undefined)
})

const event = {
  kind: 'edge_decision',
  attrs: {
    action: 'block',
    edge_source: 'waf',
    match_index: 0,
    reader: 'cloudflare/1',
    source_id: source.id,
    resource: source.resource,
  },
}
test('Imported decisions remain separate from HTTP counts and response state', () => {
  assert.equal(edgeEvent(event), true)
  assert.equal(summary(event, en), 'Cloudflare · Block · waf')
  assert.equal(summary(event, ru), 'Cloudflare · Блокировка · waf')
  const invalid = { ...event, attrs: { ...event.attrs, action: 'other private value' } }
  assert.equal(edgeEvent(invalid), false)
  assert.doesNotMatch(summary(invalid, en), /private value/)
  const stored = { service: { sources: [source] }, events: [event] }
  assert.equal(missingHTTP([source], 0), true)
  assert.equal(trafficCoverage(stored), 'stored')
  assert.equal(recentLiveResponse(stored), false)
})

const edge = { decisions: 3, by_action: { block: 2, log: 1 }, by_source: { waf: 2, ratelimit: 1 } }
const period = { from: ts, to: '2026-03-10T11:14:59.999999999Z' }
const report = {
  ...period,
  workspace: 'svc-shop',
  service: 'shop',
  environment: 'production',
  sources: [source],
  edge,
  history: [],
  limitations: ['Cloudflare WAF records'],
  limitation_codes: ['edge_import'],
}

test('An edge drill-down keeps the reviewed interval even as the service window moves', () => {
  const filters = { kind: 'edge_decision', edge_source: 'waf', action: 'block', ...period }
  const range = { from: '2026-03-10T12:00:00Z', to: '2026-03-10T12:14:59Z' }
  const path = eventsPath('shop', { filters, frozen: range }, range)
  assert.deepEqual(Object.fromEntries(new URLSearchParams(path.split('?')[1])), filters)
  assert.ok(!path.includes('decision='))
})

test('Both independent groupings must sum to the imported total, including an empty period', () => {
  const allowed = (data) => reportScope(data, 'svc-shop', 'shop', 'production', '')
  assert.equal(validEdge(report), true)
  assert.equal(allowed(report), true)
  assert.equal(allowed({ ...report, edge: undefined }), true)
  assert.equal(allowed({ ...report, sources: [{ ...source, status: 'revoked' }] }), true)
  assert.equal(allowed({ ...report, edge: { decisions: 0, by_action: {}, by_source: {} } }), true)
  assert.equal(allowed({ ...report, sources: [] }), false)
  assert.equal(allowed({ ...report, from: '2026-03-10T11:00:00.000000002Z', to: ts }), false)
  for (const patch of [
    { decisions: 2 },
    { decisions: -1 },
    { decisions: 1.5 },
    { decisions: Number.MAX_SAFE_INTEGER + 1 },
    { by_action: { unknown: 3 } },
    { by_action: { block: 2, allow: 1.5, log: -0.5 } },
    { by_action: { block: 3, allow: 0 } },
    { by_source: { waf: 2 } },
    { by_source: { WAF: 3 } },
    { by_source: null },
    { by_source: [] },
    { domain: 'private.test' },
  ])
    assert.equal(allowed({ ...report, edge: { ...edge, ...patch } }), false)
  assert.equal(
    reportScope({ ...report, incident: { id: 'example' } }, 'svc-shop', 'shop', 'production', 'example'),
    true,
  )
  assert.match(reportNotes(report, true)[0].text, /Cloudflare.*HTTP/)
  assert.equal(reportNotes(report, false)[0].text, report.limitations[0])
})
