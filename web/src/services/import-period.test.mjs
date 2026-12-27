import { test } from 'node:test'
import assert from 'node:assert/strict'
import { example } from './import.ts'
import { importPeriod, summarizeImport } from './import-period.ts'
import { recordInstant, preciseUTC } from './snapshot-time.ts'

const source = { format: 'cloudflare', id: 'approved', mode: 'import', trusted_request_id: false }
const accepted = { accepted: 1, duplicates: 0, invalid: 0, conflicts: 0 }
const at = '2026-03-10T11:00:09.123456789Z'
const edge = example('cloudflare', '/', at)
const link = { source_id: 'approved', kind: 'edge_decision', from: at, to: at }
const submit = (lines, receipt = accepted, format = 'cloudflare') =>
  importPeriod({ ...source, format }, lines.join('\n'), receipt)

test('A single accepted observation and a known duplicate open exactly the same UTC instant', () => {
  assert.deepEqual(submit([edge]), link)
  assert.deepEqual(submit([edge], { ...accepted, accepted: 0, duplicates: 1 }), link)
  assert.deepEqual(submit([edge, edge], { ...accepted, duplicates: 1 }), link)
})

test('A partial receipt excludes rejected rows at both ends before calculating the interval', () => {
  const earlier = edge.replace(at, '2021-01-01T00:00:00Z')
  const later = edge.replace(at, '2026-04-01T00:00:00Z')
  const adjacent = edge.replace('123456789Z', '123456788Z').replace('c'.repeat(64), 'd'.repeat(64))
  const events = [later, edge, edge, earlier, adjacent].join('\n')
  const receipt = {
    ...accepted,
    accepted: 2,
    duplicates: 1,
    conflicts: 1,
    invalid: 1,
    issues: [
      { line: 1, kind: 'conflict', message: 'Ignored text from source' },
      { line: 4, kind: 'invalid', message: 'Discard this message' },
    ],
  }
  const summary = summarizeImport(source, events, receipt)
  assert.deepEqual(summary, {
    accepted: 2,
    duplicates: 1,
    conflicts: 1,
    invalid: 1,
    period: { ...link, from: '2026-03-10T11:00:09.123456788Z' },
  })
  assert.doesNotMatch(JSON.stringify(summary), /Ignored|Discard|cccc|earlier|later|block|waf/)
})

test('Omit the window if the response omits, repeats or miscounts any rejected line', () => {
  const invalid = { line: 1, kind: 'invalid' }
  for (const issues of [
    undefined,
    [],
    [invalid, invalid],
    [invalid, { line: 3, kind: 'invalid' }],
    [invalid, { line: 0, kind: 'conflict' }],
    [invalid, { line: 4, kind: 'conflict' }],
    [invalid, null],
    [invalid, { line: 2, kind: 'other' }],
  ]) {
    assert.equal(
      submit([edge, edge, edge], { ...accepted, invalid: 1, conflicts: 1, issues }),
      undefined,
    )
  }
  assert.equal(
    submit(Array(102).fill(edge), {
      ...accepted,
      invalid: 101,
      issues: Array.from({ length: 100 }, (_, i) => ({ line: i + 1, kind: 'invalid' })),
    }),
    undefined,
  )
  assert.equal(submit([edge], { ...accepted, accepted: 0, invalid: 1, issues: [invalid] }), undefined)
  assert.equal(submit([edge], { ...accepted, accepted: 2 }), undefined)
  assert.equal(submit([edge], { ...accepted, duplicates: -1 }), undefined)
})

test('Docker timeNano uses its original token even at the signed 64-bit boundary', () => {
  const docker = example('docker', '/', at)
  const atNs = (ns) => docker.replace(/"timeNano":\d+/, '"timeNano":' + ns)
  assert.deepEqual(
    submit(
      [atNs('9223372036854775807'), atNs('9223372036854775806')],
      { ...accepted, accepted: 2 },
      'docker',
    ),
    {
      source_id: source.id,
      kind: 'container_start',
      from: '2262-04-11T23:47:16.854775806Z',
      to: '2262-04-11T23:47:16.854775807Z',
    },
  )
  assert.equal(submit([atNs('9223372036854775808')], accepted, 'docker'), undefined)
})

test('Mixed Docker lifecycle and log events share a source without an incorrect kind filter', () => {
  const action = example('docker', '/', at)
  const log = JSON.stringify({
    time: '2026-03-10T16:00:09.123000003+05:00',
    stream: 'stdout',
    log: '{"level":"info"}',
  })
  assert.deepEqual(submit([log], accepted, 'docker'), {
    source_id: source.id,
    kind: 'container_log',
    from: '2026-03-10T11:00:09.123000003Z',
    to: '2026-03-10T11:00:09.123000003Z',
  })
  assert.deepEqual(submit([log, action], { ...accepted, accepted: 2 }, 'docker'), {
    source_id: source.id,
    from: '2026-03-10T11:00:09.123000000Z',
    to: '2026-03-10T11:00:09.123000003Z',
  })
})

test('CloudTrail offsets retain submillisecond precision across midnight', () => {
  const time = '2026-01-11T00:00:00.000000012+03:30'
  const point = '2026-01-10T20:30:00.000000012Z'
  assert.deepEqual(submit([example('cloudtrail', '/', time)], accepted, 'cloudtrail'), {
    source_id: source.id,
    from: point,
    to: point,
    kind: 'cloud_management',
  })
  assert.equal(
    preciseUTC(recordInstant('1969-12-31T23:59:59.999999999Z')),
    '1969-12-31T23:59:59.999999999Z',
  )
  assert.equal(preciseUTC(recordInstant('0001-01-01T00:00:00Z')), '0001-01-01T00:00:00.000000000Z')
  for (const value of ['2025-02-29T00:00:00Z', '2026-04-01T00:00:00+25:00', '9999-12-31T23:59:59-05:00'])
    assert.equal(recordInstant(value), undefined)
})

test('Only a recognizable manual export can supply a link to the file period', () => {
  for (const patch of [
    { mode: 'live' },
    { trusted_request_id: true },
    { id: '' },
    { format: 'nginx' },
    { format: 'app' },
    { format: 'linux' },
    { format: 'availability' },
  ])
    assert.equal(importPeriod({ ...source, ...patch }, edge, accepted), undefined)
  assert.equal(submit(['{']), undefined)
  assert.equal(submit([edge.replace('block', 'unknown')]), undefined)
  assert.equal(submit(Array(501).fill(edge), { ...accepted, accepted: 501 }), undefined)
})

const httpRoutes = ['/api/orders']
const requestID = '11112222333344445555666677778888'
const proxy = { ...source, format: 'nginx', trusted_request_id: true }
const application = { ...proxy, format: 'app' }
const request = {
  ts: '2026-01-01T06:00:00+06:00',
  method: 'GET',
  route: httpRoutes[0],
  status: 200,
  request_id: requestID,
}
const gateway = { ...request, request_time: 0.024 }
const app = { ...request, latency_ms: 18 }
const proxyLine = (ts, msec, key = 'msec') =>
  JSON.stringify({ ...gateway, ts }).slice(0, -1) + ',"' + key + '":' + msec + '}'
const withClock = '2026-01-01T00:00:00.007000000Z'
const single = (ts, kind = 'http_request') => ({ source_id: source.id, from: ts, to: ts, kind })
const httpPeriod = (line) => importPeriod(proxy, line, accepted, httpRoutes)

test('Nginx uses the exact UTC fraction from the JSON number token and never rounds ts', () => {
  for (const ts of [
    request.ts,
    '2026-01-01T00:00:00.000000000Z',
    '2026-01-01T00:00:00.007Z',
    '2025-12-31T23:30:00.007000000-00:30',
  ]) {
    assert.deepEqual(httpPeriod(proxyLine(ts, '1767225600.007')), single(withClock))
    assert.deepEqual(httpPeriod(proxyLine(ts, '1767225600.007', 'm\\u0073ec')), single(withClock))
  }
  assert.deepEqual(
    httpPeriod(proxyLine(request.ts, '1767225600.120')),
    single('2026-01-01T00:00:00.120000000Z'),
  )
  const exact = '2026-01-01T00:00:00.007000001Z'
  assert.deepEqual(httpPeriod(JSON.stringify({ ...gateway, ts: exact, kind: 'http' })), single(exact))
  for (const value of [
    '"1767225600.007"',
    '1767225600.07',
    '1767225600.0070',
    '1767225600.007e0',
    '1767225601.007',
    'null',
    '-0.007',
  ])
    assert.equal(httpPeriod(proxyLine(request.ts, value)), undefined)
  assert.equal(httpPeriod(proxyLine(exact, '1767225600.007')), undefined)
  assert.equal(httpPeriod(proxyLine('2026-02-29T00:00:00Z', '1772323200.000')), undefined)
  const same = proxyLine(request.ts, '1767225600.007')
  assert.equal(httpPeriod(same.slice(0, -1) + ',"m\\u0073ec":1767225600.007}'), undefined)
  for (const value of ['0.0240', '1e-3', '86400.001', '-1', '"0.024"'])
    assert.equal(httpPeriod(same.replace('0.024', value)), undefined)
  for (const value of ['"200"', '200.0', '2e2', '099', '600'])
    assert.equal(httpPeriod(same.replace('"status":200', '"status":' + value)), undefined)
})

test('A mixed application file skips every rejected row and keeps no request or file identifiers', () => {
  const before = '2026-01-01T00:00:00.000000001Z'
  const after = '2026-01-01T00:00:00.000000002Z'
  const deployment = JSON.stringify({ kind: 'deploy', ts: before })
  const operation = JSON.stringify({ ...app, id: 'transient-id', ts: after })
  const earlier = JSON.stringify({ ...app, ts: '2020-02-01T00:00:00Z' })
  const later = JSON.stringify({ ...app, ts: '2030-02-01T00:00:00Z' })
  const response = {
    ...accepted,
    duplicates: 1,
    invalid: 1,
    conflicts: 1,
    issues: [
      { line: 2, kind: 'conflict', message: 'ignore-this-text' },
      { line: 4, kind: 'invalid' },
    ],
  }
  const inputs = [operation, earlier, deployment, later].join('\n')
  const summary = summarizeImport(application, inputs, response, httpRoutes)
  assert.deepEqual(summary, {
    ...accepted,
    duplicates: 1,
    invalid: 1,
    conflicts: 1,
    period: { source_id: application.id, from: before, to: after },
  })
  assert.doesNotMatch(
    JSON.stringify(summary),
    /ignore-this-text|transient-id|request_id|11112222|orders/,
  )
  assert.equal(importPeriod(application, inputs, { ...response, issues: [] }, httpRoutes), undefined)
  assert.deepEqual(importPeriod(application, deployment, accepted, httpRoutes), single(before, 'deploy'))
  assert.deepEqual(importPeriod(application, operation, accepted, httpRoutes), single(after))
  assert.equal(importPeriod(application, operation, accepted, ['/']), undefined)
  assert.equal(
    importPeriod({ ...application, trusted_request_id: false }, operation, accepted, httpRoutes),
    undefined,
  )
  assert.equal(
    importPeriod({ ...application, mode: 'live' }, operation, accepted, httpRoutes),
    undefined,
  )
  assert.equal(importPeriod(application, 'plain log text', accepted, httpRoutes), undefined)
  const untrusted = JSON.stringify({ ...app, ts: after, request_id: undefined })
  assert.deepEqual(
    importPeriod({ ...application, trusted_request_id: false }, untrusted, accepted, httpRoutes),
    single(after),
  )
})

test('Linux snapshots preserve login and service events without assuming a single kind', () => {
  const one = JSON.stringify({ kind: 'login', ts: at, auth: 'denied' })
  const later = '2026-03-10T11:00:09.123456790Z'
  const two = JSON.stringify({ kind: 'service_failed', ts: later, unit: 'orders.service' })
  assert.deepEqual(submit([one], accepted, 'linux'), single(at, 'login'))
  assert.deepEqual(submit([two, one], { ...accepted, accepted: 2 }, 'linux'), {
    source_id: source.id,
    from: at,
    to: later,
  })
  assert.deepEqual(submit([one, one], { ...accepted, duplicates: 1 }, 'linux'), single(at, 'login'))
  assert.equal(submit(['<system log>'], accepted, 'linux'), undefined)
  assert.equal(submit([one.replace('login', 'http_request')], accepted, 'linux'), undefined)
  assert.equal(
    importPeriod({ ...source, format: 'linux', trusted_request_id: true }, one, accepted),
    undefined,
  )
})
