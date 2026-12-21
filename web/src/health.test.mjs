import { test } from 'node:test'
import assert from 'node:assert/strict'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { build } from 'esbuild'
import { fileURLToPath } from 'node:url'
import { createRequire } from 'node:module'

const { outputFiles } = await build({
  entryPoints: [fileURLToPath(new URL('./health.tsx', import.meta.url))],
  write: false,
  bundle: true,
  platform: 'node',
  format: 'cjs',
  loader: { '.css': 'empty' },
  external: ['react'],
})
const module = { exports: {} }
new Function('module', 'exports', 'require', 'localStorage', outputFiles[0].text)(
  module,
  module.exports,
  createRequire(import.meta.url),
  { getItem: () => null },
)
const { HealthReport, freshness } = module.exports
const checked = Date.parse('2026-03-20T14:00:00Z')
const state = {
  workspace: 'local-example',
  count: 8,
  summary: { invalid: 0, conflicts: 0, duplicates: 0, issues: [] },
}
const metrics = {
  raw_bytes: 4321,
  database_bytes: 131072,
  last_event: '2026-03-20T12:56:40Z',
  observed: '2026-03-20T12:56:40.123456789Z',
  ingested: '2026-03-20T13:00:00Z',
  lag_seconds: 200,
  kinds: [{ kind: 'login', count: 8 }],
  parent: '',
}
const ingestion = {
  workspace: 'local-example',
  source: 'fixture',
  state: 'checkpointed',
  event_count: 8,
  alert_count: 3,
  cursor: '8',
  source_lines: 8,
  commit_count: 1,
  last_commit: '2026-03-20T13:00:00Z',
}
function report(changes = {}, scope = {}, ingestionChanges = {}) {
  const view = createElement(HealthReport, {
    state: { ...state, ...scope },
    metrics: { ...metrics, ...changes },
    ingestion: { ...ingestion, ...ingestionChanges },
    checked,
  })
  return renderToStaticMarkup(view).replace(/\s+/g, ' ')
}

test('age, import delay and storage use distinct clocks and scopes', () => {
  const html = report()
  assert.match(html, /1 h 3 min/)
  assert.match(html, /3 min 20 s/)
  assert.match(html, /200 s/)
  assert.match(html, /12:56:40\.123456789 UTC/)
  assert.match(html, /4,321/)
  assert.match(html, /131,072 bytes of database pages across all workspaces/)
  assert.match(html, /Persisted ingestion state · checkpointed · cursor 8 · 1 committed batches/)
  assert.match(html, /Runtime stream connection and retries appear in Operations/)
  assert.match(html, /queue depth, drops and disk limits remain unavailable/)
  assert.match(html, /durable checkpoint, not a claim that the source is currently connected/)
  assert.match(html, /aria-describedby="health-freshness"/)
})

test('apply a freshness threshold only when provided and usable', () => {
  assert.match(freshness(999999, ''), /Choose a limit/)
  for (const value of ['0', '-1', '1.5', 'NaN']) assert.match(freshness(30, value), /positive whole/)
  assert.match(freshness(60, '1'), /Within/)
  assert.match(freshness(60.01, '1'), /Stale/)
  assert.match(freshness(-1, '1'), /ahead/)
  assert.match(freshness(NaN, '1'), /unavailable/)
})

test('empty scope and missing lag are unavailable, never zero or stale', () => {
  const html = report(
    { last_event: '', observed: '', ingested: '', lag_seconds: null, raw_bytes: 0, kinds: [] },
    { count: 0 },
    {
      state: 'empty',
      event_count: 0,
      alert_count: 0,
      cursor: '0',
      source_lines: null,
      commit_count: 0,
      last_commit: null,
    },
  )
  assert.match(html, /No stored events/)
  assert.doesNotMatch(html, /<time |NaN|Event kinds|Timing and freshness|0 s<|Stale/)
  assert.match(report({ lag_seconds: null }), /Event to import<\/dt><dd>Unavailable/)
  assert.match(report({ lag_seconds: 0 }), /Event to import<\/dt><dd>0 s/)
})

test('future timestamps and negative delay trigger a clock check', () => {
  const html = report({ last_event: '2026-03-20T14:01:00Z', lag_seconds: -3660 })
  assert.match(html, /1 min 0 s ahead/)
  assert.match(html, /−1 h 1 min/)
  assert.match(html, /Check the source clock/)
})

test('label synthetic, copied and portable evidence separately', () => {
  assert.match(report({}, { workspace: 'demo-third-export' }), /Synthetic demo fixture/)
  assert.match(report({ parent: 'demo-third-export' }), /Copy of demo fixture/)
  assert.match(report({}, { workspace: 'review-1' }), /Sanitized case bundle/)
  assert.match(report(), /Local snapshot/)
})

test('warn about capacity and truncated rejections, escape event kinds and show list cap', () => {
  const kinds = Array.from({ length: 20 }, (_, i) => ({ kind: '<em>' + i + '</em>', count: 500 }))
  const html = report(
    { kinds },
    { count: 10000, summary: { invalid: 100, conflicts: 2, duplicates: 30, issues: Array(100) } },
  )
  assert.match(html, /Rejected rows · 102/)
  assert.match(html, /first 100 issues/)
  assert.match(html, /Workspace limit reached/)
  assert.match(html, /top 20/)
  assert.match(html, /&lt;em&gt;/)
  assert.doesNotMatch(html, /<em>/)
  assert.match(report({ raw_bytes: 16 * 1024 * 1024 }), /Workspace limit reached/)
})
