import test from 'node:test'
import assert from 'node:assert/strict'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { build } from 'esbuild'
import { fileURLToPath } from 'node:url'
import { createRequire } from 'node:module'
import { citations, related, previousRevisions, evidenceDiff, revisionDiff } from './comparison.ts'

test('historical case comparison isolates workspace, rule, time and re-enrollment', () => {
  const sample = {
    id: 'latest',
    workspace: 'fleet-lab',
    source: 'authenticated-endpoint',
    user: '',
    host: 'edge',
    alerts: [{ event_id: 'device:3', rule_id: 'sample', revision: 'A' }],
    start: '2026-03-12T01:00:00Z',
  }
  const earlier = { ...sample, id: 'prior', start: '2026-03-12T00:55:00Z' }
  const other = { ...earlier, id: 'another' }
  const group = related(sample, [
    sample,
    earlier,
    { ...other, workspace: 'fleet-next' },
    { ...other, source: 'local' },
    { ...other, start: '2026-03-12T01:05:00Z' },
    { ...other, alerts: [{ ...sample.alerts[0], event_id: 'replacement:1' }] },
    { ...other, alerts: [{ ...sample.alerts[0], rule_id: 'different' }] },
    { ...other, alerts: [{ ...sample.alerts[0], revision: 'B' }] },
  ])
  assert.deepEqual(group, [earlier])
})

const enrollment = 'bb'.repeat(16)
function incident(id, minute, sequence, revision = 'A') {
  const stamp = (n) => '2026-03-12T01:' + String(n).padStart(2, '0') + ':00Z'
  const event_ids = [0, 1, 2].map((n) => enrollment + ':' + (sequence + n))
  return {
    id,
    workspace: 'fleet-training',
    source: 'authenticated-endpoint',
    host: 'shared-name',
    user: '',
    start: stamp(minute),
    end: stamp(minute + 5),
    version: 1,
    event_ids,
    disposition: 'open',
    notes: [],
    alerts: [
      {
        id: id + '-alert',
        event_id: event_ids[1],
        rule_id: 'test-policy',
        revision,
        evidence_ids: event_ids.slice(0, 2),
      },
    ],
  }
}
function replay(c) {
  return {
    alerts: structuredClone(c.alerts),
    events: c.event_ids.map((id, i) => ({
      id,
      workspace: c.workspace,
      host: c.host,
      source: c.source,
      user: c.user,
      hash: 'digest-' + id,
      ts: c.start,
      product: 'bluesoc-endpoint',
      kind: 'process_start',
      attrs: {
        device_id: enrollment,
        name: i === 2 ? 'context-only' : 'same-tool',
        CommandLine: 'never-render',
      },
    })),
  }
}
const prior = incident('prior', 5, 1)
const current = incident('current', 10, 4)
const revised = incident('alternate', 0, 7, 'B')

test('keep five distinct non-overlapping cases and a separate same-rule revision group', () => {
  const latest = incident('active', 45, 400)
  const rows = Array.from({ length: 8 }, (_, i) => incident('row-' + i, i * 5, 100 + i * 10))
  assert.deepEqual(related(latest, [...rows, rows[7], revised]), rows.slice(-5).reverse())
  assert.deepEqual(previousRevisions(latest, [...rows, revised]), [revised])
  const conflicting = [
    { ...prior, user: 'different' },
    { ...prior, host: 'different' },
    { ...prior, start: 'invalid' },
    { ...prior, end: '2026-03-12T01:11:00Z' },
    { ...prior, alerts: [] },
    { ...prior, event_ids: [...prior.event_ids, 'new-device:20'] },
    { ...prior, alerts: [{ ...prior.alerts[0], evidence_ids: ['new-device:8'] }] },
    { ...prior, alerts: [prior.alerts[0], { ...prior.alerts[0], rule_id: 'other' }] },
    { ...prior, alerts: [{ ...prior.alerts[0], event_id: 'unscoped' }] },
    { ...revised, workspace: 'other' },
    { ...revised, source: 'other' },
    { ...revised, alerts: [{ ...revised.alerts[0], rule_id: 'other' }] },
  ]
  assert.deepEqual(related(current, conflicting), [])
  assert.deepEqual(previousRevisions(current, conflicting), [])
})

test('compare only cited fields and keep typed values, products and event kinds separate', () => {
  const now = replay(current),
    then = replay(prior)
  const old = then.events[0].attrs,
    latest = now.events[0].attrs
  old.Image = 'same-string'
  latest.ParentImage = 'same-string'
  old.dst_port = 443
  latest.dst_port = '443'
  const diff = evidenceDiff(current, prior, now, then)
  assert.deepEqual([...citations(prior)].sort(), prior.event_ids.slice(0, 2))
  assert.deepEqual(
    diff.shared.map((f) => f.field),
    ['kind', 'attrs.name'],
  )
  assert.deepEqual(diff.shared[1].prior, prior.event_ids.slice(0, 2))
  assert.deepEqual(diff.shared[1].current, current.event_ids.slice(0, 2))
  assert.deepEqual(
    diff.previousOnly.map((f) => f.value),
    ['same-string', 443],
  )
  assert.deepEqual(
    diff.currentOnly.map((f) => f.value),
    ['same-string', '443'],
  )
  assert.doesNotMatch(JSON.stringify(diff), /context-only|never-render|CommandLine/)
  now.events[0].kind = 'process_exit'
  now.events[1].kind = 'process_exit'
  assert.equal(evidenceDiff(current, prior, now, then).shared.length, 0)
  const local = { source: 'local-file', workspace: 'local-lab' }
  const left = { ...current, ...local },
    right = { ...prior, ...local }
  const v = replay(left)
  v.events.forEach((e) => (e.product = 'alternative'))
  assert.equal(evidenceDiff(left, right, v, replay(right)).shared.length, 0)
})

test('refuse partial, stale and misattributed replay responses', () => {
  for (const change of [
    (v) => v.events.pop(),
    (v) => (v.events[1] = v.events[0]),
    (v) => (v.events[0].workspace = 'other'),
    (v) => (v.events[0].attrs.device_id = 'ff'.repeat(16)),
    (v) => (v.events[0].user = 'another'),
    (v) => (v.events[0].host = 'other'),
    (v) => (v.events[0].ts = current.end),
    (v) => (v.alerts[0].revision = 'B'),
    (v) => (v.alerts[0].rule_id = 'other'),
    (v) => (v.alerts[0].evidence_ids = []),
  ]) {
    const now = replay(current)
    change(now)
    assert.equal(evidenceDiff(current, prior, now, replay(prior)), null)
  }
  // A temporal rule can cite a previous observation, but its evidence hash
  // must agree when the same row participates in both replays.
  const accumulated = structuredClone(current)
  accumulated.event_ids.unshift(prior.event_ids[0])
  accumulated.alerts[0].evidence_ids.unshift(prior.event_ids[0])
  const now = replay(accumulated),
    then = replay(prior)
  now.events[0] = structuredClone(then.events[0])
  assert.ok(evidenceDiff(accumulated, prior, now, then))
  now.events[0].hash = 'changed'
  assert.equal(evidenceDiff(accumulated, prior, now, then), null)
})

test('only accept A/B changes from the same complete evidence snapshot', () => {
  const [added, removed, rest] = current.event_ids
  const run = (matches, digest, field) => ({
    matches,
    digest,
    snapshot: 'same',
    engine: 'unit',
    mapping: 'one',
    traces: Object.fromEntries(
      current.event_ids.map((id) => [
        id,
        {
          match: matches.includes(id),
          predicates: [{ field, op: 'eq', expected: 'name', state: 'pass' }],
        },
      ]),
    ),
  })
  const preview = {
    base: run([removed], 'old', 'Image'),
    candidate: run([added], 'new', 'ParentImage'),
    retained: [],
    added: [added],
    removed: [removed],
  }
  assert.deepEqual(revisionDiff(current, preview), {
    before: 'old',
    after: 'new',
    removed: [removed],
    retained: [],
    added: [added],
    changedFields: ['Image', 'ParentImage'],
  })
  for (const change of [
    (p) => (p.base.snapshot = 'unrelated'),
    (p) => (p.candidate.mapping = 'other'),
    (p) => delete p.base.traces[rest],
    (p) => (p.candidate.traces[removed].match = true),
    (p) => p.added.push(added),
    (p) => (p.removed = ['foreign']),
    (p) => (p.retained = [rest]),
  ]) {
    const altered = structuredClone(preview)
    change(altered)
    assert.equal(revisionDiff(current, altered), null)
  }
  assert.equal(revisionDiff(revised, preview), null)
})

test('the bilingual disclosure preserves review context without calling a backend on mount', async () => {
  const { outputFiles } = await build({
    entryPoints: [fileURLToPath(new URL('./history.tsx', import.meta.url))],
    write: false,
    bundle: true,
    platform: 'node',
    format: 'cjs',
    loader: { '.css': 'empty' },
    external: ['react', '../api'],
  })
  const mod = { exports: {} }
  const load = createRequire(import.meta.url)
  const imports = (id) =>
    id === '../api' ? { request: () => assert.fail('unexpected request') } : load(id)
  new Function('module', 'exports', 'require', outputFiles[0].text)(mod, mod.exports, imports)
  const reviewed = { ...prior, disposition: 'benign', notes: ['<analyst note>'] }
  const render = (ru) =>
    renderToStaticMarkup(
      createElement(mod.exports.CaseHistory, {
        current,
        cases: [
          current,
          reviewed,
          { ...revised, disposition: 'benign' },
          { ...prior, id: 'other', workspace: 'other', notes: ['hidden'] },
        ],
        ru,
        busy: true,
        select: () => {},
        candidate: 'synthetic',
      }),
    )
  const english = render(false)
  assert.match(english, /Compare previous cases · 2/)
  assert.match(english, /Analysts marked 1 of 1/)
  assert.match(english, /Other revisions/)
  assert.match(english, /&lt;analyst note&gt;/)
  assert.doesNotMatch(english, /hidden|<analyst note>/)
  assert.match(english, /disabled="">Compare evidence fields/)
  assert.match(english, /Compare A and B on this case/)
  const russian = render(true)
  assert.match(russian, /Проверка ложных срабатываний/)
  assert.match(russian, /Сравнить поля событий/)
  assert.match(russian, /Открыть прошлое дело/)
})
