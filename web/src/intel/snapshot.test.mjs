import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { test } from 'node:test'
import { build } from 'esbuild'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { check, observed } from './snapshot.ts'

const now = Date.parse('2026-03-10T09:10:00Z')
const domain = 'reports.example.invalid'
const row = {
  kind: 'domain',
  value: domain,
  source: 'Test inventory',
  retrieved_at: '2026-03-10T09:05:00Z',
  expires_at: '2026-03-10T10:00:00Z',
  confidence: 90,
  signal: 'expected',
}
const hash = 'a0'.repeat(32)
const digest = { ...row, kind: 'sha256', value: hash }
const opposite = { ...row, source: 'Test plan', signal: 'unexpected', confidence: 0 }
const snapshot = (...entries) => new Blob([JSON.stringify({ version: 1, entries })])
const compare = (file, attrs = { domain }, clock = now) => check(file, observed({ attrs }), clock)
const load = (path) => readFileSync(new URL(path, import.meta.url), 'utf8')

test('fixture cross-check preserves conflicting source claims and their original timestamps', async () => {
  const events = load('../../../testdata/third-export/events.jsonl')
    .trim()
    .split('\n')
    .map((line) => JSON.parse(line))
  const dns = events.find((e) => e.id === 'e08')
  const result = await compare(new Blob([load('./illustrative.json')]), dns)
  assert.equal(result.entryCount, 2)
  assert.equal(result.trainingEntries, 2)
  assert.equal(result.checked, '2026-03-10T09:10:00.000Z')
  assert.equal(result.results.length, 1)
  const [match] = result.results
  assert.equal(match.status, 'Conflicting signals')
  assert.equal(match.value, dns.domain)
  assert.deepEqual(
    match.matches.map((m) => [m.source, m.confidence, m.signal, m.ageSeconds]),
    [
      ['Illustrative training inventory', 80, 'expected', 300],
      ['Illustrative training review', 40, 'unexpected', 0],
    ],
  )
})

test('offline labels distinguish a demo event, training rows, empty files and unrelated snapshots in both languages', async () => {
  const { outputFiles } = await build({
    stdin: {
      contents:
        "export { Intel, SnapshotResults } from './index'; export { Language } from '../language'",
      resolveDir: import.meta.dirname,
    },
    bundle: true,
    write: false,
    platform: 'node',
    format: 'cjs',
    loader: { '.css': 'empty' },
    external: ['react'],
  })
  const mod = { exports: {} }
  new Function('module', 'exports', 'require', outputFiles[0].text)(
    mod,
    mod.exports,
    createRequire(import.meta.url),
  )
  const { Intel, SnapshotResults, Language } = mod.exports
  const render = (language, component, props) =>
    renderToStaticMarkup(
      createElement(Language.Provider, { value: language }, createElement(component, props)),
    )
  const event = { workspace: 'demo-third-export', id: 'e08', attrs: { domain } }
  const indicators = observed(event)
  const initial = render('en', Intel, { event })
  assert.match(initial, /No live feeds are queried/)
  assert.match(initial, /Synthetic demo event/)
  assert.match(initial, /No snapshot loaded/)
  assert.doesNotMatch(initial, /Conflicting signals|Demo entries|Illustrative training/)
  const local = render('ru', Intel, { event: { ...event, workspace: 'local-lab' } })
  assert.match(local, /Внешние источники не опрашиваются/)
  assert.match(local, /Снимок не загружен/)
  assert.doesNotMatch(local, /Учебное событие|Демонстрационные записи/)
  const unavailable = render('ru', Intel, { event: { ...event, attrs: {} } })
  assert.match(unavailable, /нет подходящего домена/)
  assert.doesNotMatch(unavailable, /type="file"/)

  const exercise = JSON.parse(load('./illustrative.json')).entries
  const sample = snapshot(...exercise.map((e) => ({ ...e, retrieved_at: row.retrieved_at })))
  const example = await compare(sample)
  const en = render('en', SnapshotResults, { indicators, report: example })
  assert.match(en, /Demo entries · 2 \/ 2/)
  assert.match(en, /Conflicting signals/)
  const mixed = await compare(snapshot(exercise[0], opposite))
  const ru = render('ru', SnapshotResults, { indicators, report: mixed })
  assert.match(ru, /Демонстрационные записи · 1 \/ 2/)
  assert.match(ru, /Источники расходятся/)
  assert.match(ru, /Illustrative training inventory · учебный пример/)
  assert.doesNotMatch(ru, /Test plan · учебный пример/)
  const empty = render('en', SnapshotResults, { indicators, report: await compare(snapshot()) })
  assert.match(empty, /The snapshot is empty/)
  assert.doesNotMatch(empty, /No exact match|Demo entries/)
  const unmatched = render('ru', SnapshotResults, {
    indicators,
    report: await compare(snapshot(digest)),
  })
  assert.match(unmatched, /Нет точных совпадений/)
  assert.doesNotMatch(unmatched, /Снимок пуст|Демонстрационные записи/)
  const other = await compare(snapshot(row, { ...exercise[0], value: 'another.example.invalid' }))
  const actual = render('en', SnapshotResults, { indicators, report: other })
  assert.match(actual, /Exact match/)
  assert.doesNotMatch(actual, /Demo entries/)
})

test('expiry is exclusive, expired matches stay visible and cannot create conflicts', async () => {
  const file = snapshot(row, { ...opposite, expires_at: '2026-03-10T09:10:00Z' })
  assert.equal((await compare(file, { domain }, now - 1)).results[0].status, 'Conflicting signals')
  const [atBoundary] = (await compare(file)).results
  assert.equal(atBoundary.status, 'Exact match')
  assert.deepEqual(
    atBoundary.matches.map((m) => m.expired),
    [false, true],
  )
  assert.equal(
    (await compare(file, { domain }, Date.parse(row.expires_at))).results[0].status,
    'All matches expired',
  )
})

test('no supported indicators or no coverage stays unavailable', async () => {
  const attrs = {
    host: domain,
    note: domain,
    nested: { domain },
    rule_sha256: hash,
    original_sha256: hash,
    raw: hash,
    domain: ['example.invalid'],
    sha256: hash.slice(1),
  }
  assert.deepEqual(observed({ attrs, hash, host: domain }), [])
  assert.deepEqual((await compare(snapshot(row, digest), attrs)).results, [])
  const [result] = (await compare(snapshot())).results
  assert.equal(result.status, 'No exact match')
  assert.deepEqual(result.matches, [])
})

test('only exact ASCII indicators match and conflicts never cross fields', async () => {
  const file = snapshot(row, { ...digest, signal: 'unexpected' })
  const results = (
    await compare(file, {
      domain: domain.toUpperCase(),
      artifact_sha256: hash.toUpperCase(),
      sha256: 'b'.repeat(64),
    })
  ).results
  assert.deepEqual(
    results.map((r) => [r.field, r.value, r.status]),
    [
      ['domain', domain.toUpperCase(), 'Exact match'],
      ['artifact_sha256', hash.toUpperCase(), 'Exact match'],
      ['sha256', 'b'.repeat(64), 'No exact match'],
    ],
  )
  assert.equal(results[0].matches[0].value, domain)
  assert.equal((await compare(file, { sha256: hash })).results[0].matches.length, 1)
  for (const other of ['example.invalid', 'x.' + domain, domain + '.example']) {
    assert.equal((await compare(file, { domain: other })).results[0].status, 'No exact match')
  }
})

test('reject malformed snapshots, duplicate keys and duplicate source claims atomically', async () => {
  for (const text of [
    '{',
    '[]',
    'null',
    '{"version":"1","entries":[]}',
    '{"version":2,"entries":[]}',
    '{"version":1,"entries":{},"meta":null}',
    '{"version":2,"vers\\u0069on":1,"entries":[]}',
    JSON.stringify({ version: 1, entries: [row] }).replace('"source":', '"source":"old","source":'),
  ]) {
    await assert.rejects(() => compare(new Blob([text])))
  }
  await assert.rejects(() => compare(new Blob([new Uint8Array([0xff])])), /UTF-8/)
  await assert.rejects(
    () => compare(snapshot(row, { ...row, value: domain.toUpperCase() })),
    /one entry/,
  )
  for (const invalid of [
    null,
    [],
    {},
    ...[
      { source: '' },
      { source: 'x'.repeat(81) },
      { source: 'a\n' },
      { source: 'x\u202e' },
      { kind: 'url' },
      { value: 'http://' + domain },
      { value: '*.example.invalid' },
      { value: '127.0.0.1' },
      { value: 'а.example.invalid' },
      { value: domain + '.' },
      { kind: 'sha256', value: 'G'.repeat(64) },
      { kind: 'sha256', value: hash + '0' },
      { retrieved_at: '2026-02-29T00:00:00Z' },
      { retrieved_at: '2026-03-10T00:00:00+00:00' },
      { expires_at: row.retrieved_at },
      { expires_at: '2026-02-10T00:00:00Z' },
      { confidence: '10' },
      { confidence: 101 },
      { confidence: -1 },
      { confidence: 0.1 },
      { signal: 'other' },
      { extra: 'unexpected' },
    ].map((change) => ({ ...opposite, ...change })),
  ]) {
    await assert.rejects(() => compare(snapshot(row, invalid)), /entry 2/)
  }
  await assert.rejects(
    () => compare(snapshot(row), { domain }, Date.parse(row.retrieved_at) - 1),
    /future/,
  )
})

test('enforce file size before reading and bound row counts', async () => {
  const limit = 64 * 1024
  const json = JSON.stringify({ version: 1, entries: [row] })
  await compare(new Blob([json.padEnd(limit)]))
  await assert.rejects(
    () =>
      compare({
        size: limit + 1,
        arrayBuffer() {
          assert.fail()
        },
      }),
    /64 KiB/,
  )
  await assert.rejects(() => compare(new Blob([])), /nonempty/)
  const entries = Array.from({ length: 129 }, (_, i) => ({ ...row, source: 'Ref ' + i }))
  await assert.rejects(() => compare(snapshot(...entries)), /128/)
  assert.equal((await compare(snapshot(...entries.slice(1)))).results[0].matches.length, 128)
})
