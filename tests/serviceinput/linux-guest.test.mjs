import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import {
  closeSync,
  linkSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  statSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'
import { openLabOutput, project } from '../../ops/service-input/linux-guest.mjs'

const run = '12345678-90ab-4dce-8888-110011223344'
function sample() {
  const core = {
    schema: 1,
    device_id: 'SYNTHETIC_PRIVATE',
    observed_unix_ms: 1767225600007,
    host_alias: 'lab-worker',
  }
  return [
    {
      ...core,
      sequence: 2,
      kind: 'endpoint_health',
      os: 'linux',
      collection_profile: 'custom',
      process_scope: 'single',
      metrics_visibility: 'disabled',
      network_visibility: 'disabled',
      security_event_visibility: 'polling',
      process_visibility: 'polling',
      process_error: null,
      process_count: 1,
      logical_cpus: 11,
      collector_version: '0.2.0',
    },
    { ...core, sequence: 3, kind: 'service_change', service: 'fixture-api.service', change: 'started' },
    { ...core, sequence: 4, kind: 'process_observed', name: 'sleep', pid: 1, proc: 'SYNTHETIC_PRIVATE' },
  ]
}

test('The lab projects only the approved heartbeat, process and sample unit', () => {
  const got = project(sample(), run, 0)
  const ts = '2026-01-01T00:00:00.007Z'
  assert.deepEqual(got, {
    sequence: 4,
    events: [
      { id: 'lab-node-' + run + '-2', ts, kind: 'heartbeat' },
      { id: 'lab-node-' + run + '-3', ts, kind: 'service_start', unit: 'fixture-api.service' },
      { id: 'lab-node-' + run + '-4', ts, kind: 'process_observed', process: 'sleep' },
    ],
  })
  const next = sample()
    .filter((e) => e.kind !== 'service_change')
    .map((e, i) => ({ ...e, sequence: 5 + i }))
  assert.deepEqual(project(next, run, 4), {
    sequence: 6,
    events: [{ id: 'lab-node-' + run + '-5', ts, kind: 'heartbeat' }],
  })
})

test('A failed poll or a changed collection scope cannot become a healthy sample', () => {
  for (const change of [
    (s) => s.shift(),
    (s) => s.pop(),
    (s) => s.splice(1, 1),
    (s) => (s[0].process_error = 'SYNTHETIC_PRIVATE'),
    (s) => (s[0].process_scope = 'all'),
    (s) => (s[0].network_visibility = 'polling'),
    (s) => (s[0].security_event_visibility = 'error'),
    (s) => (s[2].sequence = 3),
    (s) => (s[2].device_id = 'other'),
    (s) => (s[2].pid = 2),
    (s) => (s[0].observed_unix_ms = 0),
    (s) => (s[2].name = 'unrelated'),
  ]) {
    const s = sample()
    change(s)
    assert.throws(
      () => project(s, run, 0),
      (err) => !err.message.includes('SYNTHETIC_PRIVATE'),
    )
  }
  assert.throws(() => project(sample(), run, 4))
})

test('Units may precede their own heartbeat only within the measured poll', () => {
  const input = sample()
  input[1].observed_unix_ms--
  const poll = project(input, run, 0, 1)
  assert.equal(poll.events[0].ts, '2026-01-01T00:00:00.007Z')
  assert.equal(poll.events[1].ts, '2026-01-01T00:00:00.006Z')
  assert.equal(poll.events[2].ts, poll.events[0].ts)
  assert.throws(() => project(input, run, 0, 0))
  assert.throws(() => project(input, run, 0, 20001))
  for (const change of [
    (s) => s[1].observed_unix_ms--,
    (s) => (s[1].observed_unix_ms += 2),
    (s) => s[2].observed_unix_ms--,
    (s) => s[2].sequence++,
    (s) => s.push({ ...s[2], sequence: 5 }),
    (s) => (s[1].device_id = 'previous-poll'),
  ]) {
    const changed = structuredClone(input)
    change(changed)
    assert.throws(() => project(changed, run, 0, 1))
  }
})

function privateDir(t) {
  const dir = mkdtempSync(join(tmpdir(), 'blue-guest-test-'))
  t.after(() => rmSync(dir, { force: true, recursive: true }))
  return dir
}

test('A restart appends only to a private, single-link and complete lab file', (t) => {
  const dir = privateDir(t)
  const file = join(dir, 'linux.jsonl')
  const fd = openLabOutput(file)
  assert.equal(statSync(file).mode & 0o777, 0o600)
  const data = project(sample(), run, 0)
    .events.map((e) => JSON.stringify(e) + '\n')
    .join('')
  writeFileSync(fd, data)
  closeSync(fd)
  closeSync(openLabOutput(file))
  assert.equal(readFileSync(file, 'utf8'), data)
  writeFileSync(file, data.trimEnd())
  assert.throws(() => openLabOutput(file))
  writeFileSync(file, '{"unrelated":true}\n')
  assert.throws(() => openLabOutput(file))
  assert.equal(readFileSync(file, 'utf8'), '{"unrelated":true}\n')
  writeFileSync(file, '')
  const linked = join(dir, 'link.jsonl')
  symlinkSync(file, linked)
  assert.throws(() => openLabOutput(linked))
  linkSync(file, join(dir, 'alias.jsonl'))
  assert.throws(() => openLabOutput(file))
})

test('A host executable is refused before opening the output or using Docker', (t) => {
  const dir = privateDir(t)
  const file = join(dir, 'linux.jsonl')
  const collector = join(dir, 'not-a-collector')
  writeFileSync(collector, 'not an ELF executable\n'.repeat(8))
  const result = spawnSync(
    process.execPath,
    ['ops/service-input/linux-guest.mjs', '--once', '--output', file, '--collector', collector],
    { encoding: 'utf8', timeout: 5000 },
  )
  assert.equal(result.status, 1)
  assert.match(result.stderr, /Linux ELF64/)
  assert.throws(() => statSync(file), { code: 'ENOENT' })
})
