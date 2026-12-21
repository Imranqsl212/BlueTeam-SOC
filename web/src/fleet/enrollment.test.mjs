import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { test } from 'node:test'
import {
  grantMessage,
  grantDigest,
  confirmGrantDownload,
  grantStage,
  grantWindow,
  pendingGrant,
  changeMessage,
  labelProblem,
  formatTags,
  readLabels,
  enrollmentStage,
  canInstall,
} from './enrollment.ts'

test('enrollment distinguishes duplicate, invalid input, unavailable registry and failed audit', () => {
  for (const [code, en, ru] of [
    ['alias_conflict', /choose a different alias/, /выберите другое имя/],
    ['grant_invalid', /16 distinct tags/, /16 разных меток/],
    ['registry_unavailable', /receiver and its storage/, /приёмник и его хранилище/],
    ['grant_audit_unavailable', /replacement for the same alias/, /для того же псевдонима/],
    [undefined, /previous unused one/, /предыдущее неиспользованное/],
  ]) {
    assert.match(grantMessage(code, false), en)
    assert.match(grantMessage(code, true), ru)
  }
})

test('unrecognized replies stay private and never promise an issued grant', () => {
  for (const ru of [true, false]) {
    for (const code of ['sensitive token example', 'alias_conflict\n', '__proto__', 'toString', '']) {
      assert.equal(grantMessage(code, ru), grantMessage(undefined, ru))
    }
  }
})

test('labels count UTF-8 bytes and accept the registry boundary', () => {
  const full = Array.from({ length: 16 }, (_, i) => 'node-' + i)
  assert.equal(labelProblem('ф'.repeat(32), full, false), '')
  for (const ru of [true, false]) {
    assert.match(labelProblem('ф'.repeat(33), full, ru), /64/)
    assert.match(labelProblem('', ['a\u0085b'], ru), /64/)
    assert.match(labelProblem('', ['a'.repeat(65)], ru), /64/)
    assert.match(labelProblem('', [...full, 'extra'], ru), /16/)
    assert.equal(labelProblem('', [], ru), '')
  }
})

test('uncertain updates do not disclose internal details or imply rollback', () => {
  for (const ru of [true, false]) {
    assert.match(changeMessage('device_audit_unavailable', ru), ru ? /уже изменён/ : /already changed/)
    assert.match(changeMessage('registry_unavailable', ru), ru ? /реестр/i : /registry/i)
    assert.match(changeMessage('device_revoked', ru), ru ? /отозван/ : /revoked/)
    assert.match(changeMessage('device_invalid', ru), ru ? /метки/ : /tags/)
    assert.equal(changeMessage('private error', ru), changeMessage(undefined, ru))
  }
})

test('a group-only edit retains every exact API tag in both locales', () => {
  const boundary = [
    'zone,a',
    'b',
    'восток, запад',
    'выгрузка "склад"',
    '"',
    '""',
    ',',
    'A',
    'a',
    'тихий  склад',
    'а'.repeat(32),
    'я'.repeat(31) + ',a',
    '"'.repeat(64),
    ','.repeat(64),
    '\uFEFFnorth\uFEFF',
    'C:\\lab\\node',
  ]
  assert.equal(boundary.length, 16)
  assert.equal(formatTags(['zone,a', 'b']), '"zone,a", b')
  assert.equal(formatTags(['a"b,c']), '"a""b,c"')
  for (const ru of [false, true]) {
    for (const tags of [[], ['zone,a', 'b'], boundary]) {
      const labels = readLabels('  Южная группа  ', formatTags(tags), ru)
      assert.deepEqual(labels, { issue: '', value: { group: 'Южная группа', tags } })
    }
    const tooMany = readLabels('', formatTags([...boundary, 'extra']), ru)
    assert.equal(tooMany.value, undefined)
    assert.match(tooMany.issue, /16/)
    assert.match(readLabels('', formatTags(['я'.repeat(32) + ',']), ru).issue, /64/)
    assert.match(readLabels('', '"a,\u0000"', ru).issue, /64/)
  }
})

test('simple input remains compatible and quotes never silently split malformed tags', () => {
  for (const ru of [false, true]) {
    assert.equal(readLabels('я'.repeat(33), 'ok', ru).invalid, 'group')
    assert.equal(readLabels('ok', 'я'.repeat(33), ru).invalid, 'tags')
    assert.deepEqual(readLabels('', 'isolated, telemetry, , isolated,', ru).value.tags, [
      'isolated',
      'telemetry',
    ])
    assert.deepEqual(readLabels('lab', ' "zone,a" ,  b, "zone,a", "a""b"', ru).value.tags, [
      'zone,a',
      'b',
      'a"b',
    ])
    for (const invalid of ['"zone,a', 'z"one,a', '"zone,a"x, b', '"a""', 'b, "x" "y"']) {
      const labels = readLabels('group', invalid, ru)
      assert.equal(labels.value, undefined)
      assert.equal(labels.invalid, 'tags')
      assert.match(labels.issue, ru ? /кавычки/ : /double quotes/)
    }
  }
})

test('adjacent separators and quoted Unicode fields round-trip without changing order', () => {
  const fragments = [',', '"', 'а', '東京', '📦', '\\', ', ']
  for (const left of fragments) {
    for (const middle of fragments) {
      for (const right of fragments) {
        const tags = [left + middle + right + 'я', 'юг,склад']
        const { value } = readLabels('\uFEFFархив', formatTags(tags), true)
        assert.deepEqual(value, { group: '\uFEFFархив', tags })
      }
    }
  }
})

const now = '2026-12-01T00:00:00Z'
const expected = 'a1'.repeat(16)
const replacement = 'b2'.repeat(16)
const target = { alias: 'test-device', os: 'linux', arch: 'arm64', profile: 'minimal' }
const grant = { ...target, expected_device_id: expected, expires_at: '2026-12-01T00:10:00Z' }
const observed = {
  ...target,
  id: expected,
  verified_at: '',
  readings: [],
  events: 0,
  revoked: false,
  status: 'online',
}
const live = { ...observed, verified_at: now, readings: [{}], events: 1 }
const snapshot = (...devices) => ({ at: now, devices, grant_pending: devices.length === 0 })

test('the status digest matches the registry hash of the UTF-8 token text', async () => {
  const token = '0b1f'.repeat(16)
  const actual = await grantDigest(token)
  const expected = createHash('sha256').update(token, 'utf8').digest('hex')
  assert(actual === expected)
  assert(actual !== token)
})

test('download checks the current invitation even after a successful poll', async () => {
  const valid = { ...grant, expires_at: new Date(Date.now() + 60000).toISOString() }
  const pending = { devices: [], at: new Date().toISOString(), grant_pending: true }
  for (const [response, allowed] of [
    [pending, true],
    [{ ...pending, grant_pending: false }, false],
    [{ ...pending, grant_pending: undefined }, false],
    [{ ...pending, at: valid.expires_at }, false],
    [{ ...pending, at: 'invalid' }, false],
    [{ ...pending, devices: [observed], grant_pending: false }, false],
    [{ ...pending, devices: [{ ...live, id: replacement }] }, false],
    [undefined, false],
  ]) {
    let current = { stage: 'waiting', deadline: performance.now() + 60000 }
    let calls = 0
    const update = (stage, sample) => {
      current = grantWindow(stage, valid.expires_at, current.deadline, sample)
    }
    const outcome = await confirmGrantDownload(valid, {
      token: () => '12'.repeat(32),
      current: () => current,
      update,
      refresh: async () => {
        calls++
        assert.equal(current.stage, 'checking')
        const next = enrollmentStage(valid, '', response)
        update(next, response && { at: response.at, started: performance.now() })
        return response && next
      },
    })
    assert.equal(calls, 1)
    assert.equal(outcome, allowed)
  }
})

test('a second click, cancelled response or elapsed local deadline cannot release a download', async () => {
  const valid = { ...grant, expires_at: new Date(Date.now() + 60000).toISOString() }
  for (const result of [undefined, 'waiting']) {
    let current = { stage: 'waiting', deadline: performance.now() + 60000 }
    let release
    let calls = 0
    const checks = {
      token: () => '12'.repeat(32),
      current: () => current,
      update: (stage) => {
        current = { ...current, stage }
      },
      refresh: () => {
        calls++
        return new Promise((resolve) => {
          release = resolve
        })
      },
    }
    const first = confirmGrantDownload(valid, checks)
    assert.equal(current.stage, 'checking')
    assert.equal(await confirmGrantDownload(valid, checks), false)
    assert.equal(calls, 1)
    current = { stage: 'waiting', deadline: result ? 0 : Infinity }
    release(result)
    assert.equal(await first, false)
    if (result) assert.equal(current.stage, 'expired')
  }
})

test('replacement ends waiting before a new device registers, while a matched redemption succeeds', () => {
  const wall = Date.parse(now)
  const empty = { at: now, devices: [] }
  assert.equal(enrollmentStage(grant, '', snapshot(), wall), 'waiting')
  for (const grant_pending of [false, null, undefined, 'true', 1]) {
    const next = enrollmentStage(grant, '', { ...empty, grant_pending }, wall)
    assert.equal(next, 'lost')
    assert.equal(canInstall(next), false)
    assert.equal(pendingGrant(next), false)
  }
  assert.equal(enrollmentStage(grant, '', empty, wall), 'lost')
  assert.equal(enrollmentStage(grant, '', snapshot(observed), wall), 'enrolled')
  assert.equal(enrollmentStage(grant, expected, { at: now, devices: [live] }, wall), 'received')
  assert.equal(
    enrollmentStage(grant, '', { ...empty, grant_pending: false, at: grant.expires_at }, wall),
    'expired',
  )
})

test('a replacement grant cannot claim success for the same alias and platform', () => {
  for (const known of ['', expected]) {
    for (const id of [replacement, '', undefined, expected.toUpperCase()]) {
      assert.equal(enrollmentStage(grant, known, snapshot({ ...live, id })), 'lost')
    }
    for (const id of [undefined, null, '', 'a'.repeat(31), expected.toUpperCase(), expected + '\n']) {
      const missing = { ...grant, expected_device_id: id }
      assert.equal(enrollmentStage(missing, known, snapshot({ ...live, id })), 'lost')
      assert.equal(enrollmentStage(missing, known), 'lost')
    }
    for (const changed of [
      { revoked: true },
      { os: 'macos' },
      { arch: 'amd64' },
      { profile: 'custom' },
      { alias: 'other' },
    ]) {
      assert.equal(enrollmentStage(grant, known, snapshot({ ...live, ...changed })), 'lost')
    }
    assert.equal(enrollmentStage(grant, known, snapshot(live, { ...live, id: replacement })), 'lost')
    assert.equal(enrollmentStage(grant, known, snapshot(live)), 'received')
  }
  assert.equal(enrollmentStage(grant, replacement, snapshot(live)), 'lost')
  for (const page of [
    { devices: null },
    snapshot(null),
    { at: 'invalid', devices: [] },
    snapshot({ ...live, revoked: undefined }),
  ]) {
    assert.equal(enrollmentStage(grant, '', page), 'lost')
  }
})

test('a grant must still be valid when creating the download', () => {
  const fixture = '01'.repeat(32)
  const expiry = Date.parse(grant.expires_at)
  assert.equal(grantStage(grant, fixture, expiry - 1), 'checking')
  for (const time of [expiry, expiry + 1]) {
    assert.equal(grantStage(grant, fixture, time), 'expired')
    assert.equal(enrollmentStage(grant, '', undefined, time), 'expired')
    assert.equal(enrollmentStage(grant, '', snapshot(), time), 'expired')
    // A consumed grant's deadline does not invalidate the device.
    assert.equal(enrollmentStage(grant, expected, undefined, time), 'reconnecting')
    assert.equal(enrollmentStage(grant, expected, snapshot(live), time), 'received')
  }
  for (const bad of [undefined, '', 'short', 'a'.repeat(63), 'z'.repeat(64), fixture + '\n']) {
    assert.equal(grantStage(grant, bad, expiry - 1), 'lost')
  }
  for (const invalid of [{ expires_at: 'unknown' }, { expected_device_id: '' }]) {
    const g = { ...grant, ...invalid }
    assert.equal(grantStage(g, fixture, expiry - 1), 'lost')
    assert.equal(enrollmentStage(g, '', undefined, expiry - 1), 'lost')
  }
})

test('pending grants require complete timestamps even when the server reports pending', () => {
  const wall = Date.parse(now)
  const token = '05'.repeat(32)
  const precise = '2026-12-01T00:00:00.123456789Z'
  assert.equal(enrollmentStage(grant, '', { ...snapshot(), at: precise }, wall), 'waiting')
  for (const at of [[now], 2026, '2026-12-01', '2026-12-01T00:00:00', '2026-02-30T00:00:00Z']) {
    assert.equal(enrollmentStage(grant, '', { ...snapshot(), at }, wall), 'lost')
    const sample = { at, started: 0 }
    assert.equal(grantWindow('waiting', grant.expires_at, Infinity, sample, wall, 1).stage, 'lost')
  }
  for (const expires_at of [[grant.expires_at], 2030, '2030-01-01', '2030-02-30T00:00:00Z']) {
    assert.equal(grantStage({ ...grant, expires_at }, token, wall), 'lost')
  }
})

test('the latest grant status blocks a stale button before the DOM updates', () => {
  const token = '03'.repeat(32)
  const wall = Date.parse(now)
  const until = grant.expires_at
  const first = grantWindow(grantStage(grant, token, wall), until, Infinity, undefined, wall, 100)
  assert.equal(pendingGrant(first.stage), true)
  assert.equal(canInstall(first.stage), false)
  assert.equal(grantStage(grant, token, wall, first, 101), 'checking')
  const sample = { at: now, started: 101 }
  const ready = grantWindow('waiting', until, first.deadline, sample, wall, 110)
  assert.equal(grantStage(grant, token, wall, ready, 120), 'waiting')
  const retry = grantWindow('retry', until, ready.deadline, undefined, wall, 130)
  assert.equal(grantStage(grant, token, wall, retry, 131), 'retry')
  assert.equal(canInstall(retry.stage), false)
  assert.equal(pendingGrant(retry.stage), true)
  const expired = grantWindow('expired', until, retry.deadline)
  assert.equal(pendingGrant(expired.stage), false)
  assert.equal(grantStage(grant, token, wall, expired, 140), 'expired')
})

test('an earlier server deadline survives delayed polls, retries and client clock rollback', () => {
  const token = '04'.repeat(32)
  const until = grant.expires_at
  const wall = Date.parse(now)
  const at = new Date(Date.parse(until) - 5000).toISOString()
  const sample = { at, started: 1000 }
  // Five seconds left at the server. The response arrives two seconds later.
  const ready = grantWindow('waiting', until, Infinity, sample, wall, 3000)
  assert.deepEqual(ready, { stage: 'waiting', deadline: 6000 })
  const retry = grantWindow('retry', until, ready.deadline, undefined, wall, 4000)
  const stale = { at: now, started: 4500 }
  const again = grantWindow('waiting', until, retry.deadline, stale, wall - 1000, 5000)
  assert.deepEqual(again, ready)
  assert.equal(grantStage(grant, token, wall, again, 5999), 'waiting')
  assert.equal(grantStage(grant, token, wall, again, 6000), 'expired')
  assert.equal(grantStage(grant, token, Date.parse(until), again, 5500), 'expired')
  assert.equal(grantWindow('waiting', until, Infinity, sample, wall, 6000).stage, 'expired')
  assert.equal(grantWindow('retry', until, ready.deadline, undefined, wall, 6000).stage, 'expired')
  assert.equal(grantWindow('waiting', until, Infinity, undefined, wall, 3000).stage, 'checking')
  const malformed = { at: 'invalid', started: 1000 }
  assert.equal(grantWindow('waiting', until, Infinity, malformed, wall, 3000).stage, 'lost')
})

test('unconfirmed status hides the grant and installation until a fresh check', () => {
  const before = Date.parse(now)
  const pending = enrollmentStage(grant, '', snapshot(), before)
  assert.equal(pending, 'waiting')
  assert.equal(canInstall(pending), true)
  const outage = enrollmentStage(grant, '', undefined, before)
  assert.equal(outage, 'retry')
  assert.equal(canInstall(outage), false)
  assert.equal(enrollmentStage(grant, '', snapshot(), before + 100), 'waiting')
  assert.equal(enrollmentStage(grant, '', { at: grant.expires_at, devices: [] }, before), 'expired')
})

test('network retries after registration never offer the grant or installation again', () => {
  assert.equal(enrollmentStage(grant, '', snapshot(observed)), 'enrolled')
  assert.equal(enrollmentStage(grant, expected), 'reconnecting')
  assert.equal(enrollmentStage(grant, expected, snapshot({ ...observed, verified_at: now })), 'verified')
  assert.equal(enrollmentStage(grant, expected), 'reconnecting')
  assert.equal(enrollmentStage(grant, expected, snapshot(live)), 'received')
  assert.equal(enrollmentStage(grant, expected, snapshot()), 'lost')
  for (const stage of ['enrolled', 'verified', 'received', 'reconnecting', 'expired', 'lost']) {
    assert.equal(canInstall(stage), false)
  }
})
