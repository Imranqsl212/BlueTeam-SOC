import test from 'node:test'
import assert from 'node:assert/strict'
import { example, checkFile } from './import.ts'
import {
  availableReaders,
  filterProblem,
  summary,
  sourceProblem,
  trainingSource,
  translate,
} from './model.ts'
import { countLabel, explain, signalName } from './signals.ts'

const ts = '2026-03-10T11:00:09.123Z'
const t = translate(false)
const ru = translate(true)
const docker = example('docker', '/', ts).replace('1773140409123000000', '1773140409123456789')
const cloud = example('cloudtrail', '/', ts)
const input = (format, line, trust = false) =>
  checkFile(line, { format, trusted_request_id: trust }, ['/'], t)
const source = (format) => ({ format, id: 'file', mode: 'import', resource: 'host' })

test('Prepared export examples pass preflight and preserve the original Docker nanoseconds', () => {
  assert.ok(docker.endsWith('1773140409123456789}'))
  for (const [format, line] of [
    ['docker', docker],
    ['cloudtrail', cloud],
  ]) {
    const item = source(format)
    assert.equal(sourceProblem(item, t), undefined)
    assert.ok(sourceProblem({ ...item, trusted_request_id: true }, t))
    assert.equal(availableReaders({ connectors: [item] }).length, 1)
    assert.deepEqual(input(format, line), { count: 1, data: line })
    assert.equal(input(format, line, true).data, undefined)
  }
  assert.equal(input('docker', docker.replace('"timeNano":', '"time":1773140409,"timeNano":')).count, 1)
  for (const wrong of [
    docker.replace('"timeNano":', '"time":1773140408,"timeNano":'),
    docker.replace('"timeNano":', '"timeNano":0,"timeNano":'),
    docker.replace('1773140409123456789', '9223372036854775808'),
    docker.replace('1773140409123456789', '1.77314e18'),
    docker.replace('"ID":', '"ID":"unreviewed","ID":'),
    docker.replace('"ID":', '"Name":"unreviewed","ID":'),
    docker.replace('start', 'rename'),
    docker.replace('container', 'image'),
  ])
    assert.equal(input('docker', wrong).data, undefined)
})

test('Docker supports a bounded exit status and reviewed level-only log exports', () => {
  const life = docker
    .replace('start', 'die')
    .replace('"Actor":{', '"Actor":{"Attributes":{"exitCode":"0"},')
  const log = JSON.stringify({
    time: ts,
    stream: 'stdout',
    container_id: 'a'.repeat(64),
    log: '{"level":"info"}\n',
  })
  assert.equal(input('docker', life + '\n' + log).count, 2)
  for (const line of [
    life.replace('"0"', '"256"'),
    life.replace('"exitCode"', '"label"'),
    log.replace('info', 'text'),
    log.replace('stdout', 'source'),
    log.replace('info\\\"', 'info\\\",\\\"message\\\":\\\"unreviewed\\\"'),
    JSON.stringify({ time: ts, stream: 'stdout', log: 'unreviewed' }),
  ])
    assert.equal(input('docker', line).data, undefined)
})

test('CloudTrail manual review allows only selected management metadata', () => {
  const sample = JSON.parse(cloud)
  const withActor = {
    ...sample,
    userIdentity: { type: 'AssumedRole', principalId: 'AROATEST0000000000001' },
    resources: [{ ARN: 'arn:aws:iam::000000000000:role/example' }],
  }
  assert.equal(input('cloudtrail', JSON.stringify(withActor)).count, 1)
  for (const patch of [
    { eventVersion: '1.06' },
    { eventCategory: 'Data' },
    { managementEvent: false },
    { readOnly: 'false' },
    { eventID: '00000000-0000-0000-0000-000000000000' },
    { eventSource: 'example.invalid' },
    { eventName: 'unknown' },
    { awsRegion: 'none' },
    { requestParameters: {} },
    { sourceIPAddress: 'unreviewed' },
    { userIdentity: { type: 'IAMUser', userName: 'unreviewed' } },
    { userIdentity: { ...withActor.userIdentity, principalId: 'AROA000000000000:session' } },
    { resources: [{ ARN: 'arn:aws:iam::000000000000:role/example', name: 'unreviewed' }] },
  ]) {
    const outcome = input('cloudtrail', JSON.stringify({ ...sample, ...patch }))
    assert.equal(outcome.data, undefined)
    assert.ok(outcome.error && !outcome.error.includes('unreviewed'))
  }
  assert.equal(input('cloudtrail', cloud.replace('"type":', '"type":"unknown","type":')).data, undefined)
})

test('Export filters use exact actions, regions and pseudonymous references', () => {
  const id = '42'.repeat(16)
  for (const action of ['UpdateRole', 'start', 'restart', 'log'])
    assert.equal(filterProblem({ action }, t), undefined)
  assert.equal(
    filterProblem({ region: 'us-east-1', actor_ref: id, resource_ref: id, container_ref: id }, t),
    undefined,
  )
  for (const bad of [
    { action: 'name with whitespace' },
    { region: 'cloud' },
    { container_ref: 'any' },
    { actor_ref: 'role' },
    { resource_ref: 'example' },
  ])
    assert.ok(filterProblem(bad, t))
  assert.equal(
    summary({ kind: 'container_start', attrs: { container_ref: id } }),
    'container_start · ' + id.slice(0, 12),
  )
  assert.equal(
    summary({ kind: 'cloud_management', attrs: { action: 'UpdateRole', region: 'us-east-1' } }),
    'UpdateRole · us-east-1',
  )
})

test('Only the lab journal IDs are reserved and training remains visible in both languages', () => {
  for (const id of ['example-app', 'example-nginx']) assert.ok(trainingSource(id))
  assert.ok(!trainingSource('example-other'))
  const issue = {
    example: true,
    rule: 'auth_denials',
    reason:
      'Training records. The application and proxy confirm 6 refusals among 8 requests to this route in 60 seconds. The preceding minute had 0 of 16.',
    next: 'Review',
    status: 'open',
  }
  assert.equal(signalName(issue, t), 'Training · Sign-in refusals')
  assert.equal(signalName(issue, ru), 'Учебный пример · Отказы входа')
  assert.match(explain(issue, true).reason, /6 из 8.+0 из 16/)
  assert.equal(countLabel('auth_denials', t), 'Requests')
  assert.equal(countLabel('service_stopped', t), 'Events')
})
