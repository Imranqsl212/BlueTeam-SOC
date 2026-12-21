import { test } from 'node:test'
import assert from 'node:assert/strict'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { build } from 'esbuild'
import { fileURLToPath } from 'node:url'
import { createRequire } from 'node:module'

const { outputFiles } = await build({
  entryPoints: [fileURLToPath(new URL('./Hunt.tsx', import.meta.url))],
  write: false,
  bundle: true,
  platform: 'node',
  format: 'cjs',
  external: ['react'],
  mainFields: ['module', 'main'],
})
const module = { exports: {} }
new Function('module', 'exports', 'require', 'localStorage', outputFiles[0].text)(
  module,
  module.exports,
  createRequire(import.meta.url),
  { getItem: () => null },
)
const { clean, summarize, HuntScope, HuntReport } = module.exports
const filters = {
  q: ' Exact  + text ',
  id: '',
  user: undefined,
  from: '2026-03-09T23:59:59.999999999-01:00',
  cursor: 'cursor-value',
  unrecognized: 'unwanted',
}
const page = {
  received: '2026-03-10T01:00:10Z',
  events: [
    {
      kind: 'file_create',
      ts: '2026-03-10T01:00:00Z',
      id: 'private-id',
      host: 'private-host',
      attrs: { raw: 'raw-value' },
    },
    { kind: '__proto__', ts: '2026-03-10T01:00:00.000000001Z' },
    { kind: 'file_create', ts: '2026-03-10T01:00:00.000000002Z' },
  ],
  next: 'next-value',
}
const state = {
  workspace: 'testing',
  source: 'lab',
  role: 'local',
  cases: [{ notes: ['private-note'] }],
}
const scope = { page, state, filters, pageNumber: 2 }
const render = (props) => renderToStaticMarkup(createElement(HuntReport, props))

test('saved order and exact scope survive a hunt summary without a cursor', () => {
  const applied = { order: 'desc', source: 'lab', device: 'synthetic', rule: 'review-only' }
  assert.deepEqual(summarize({ ...scope, filters: { ...applied, cursor: 'other' } }).filters, applied)
})

test('include only applied query fields and scope, preserving spaces, offsets and nanoseconds', () => {
  const report = summarize(scope)
  assert.equal(report.source, state.source)
  assert.equal(report.workspace, state.workspace)
  assert.equal(report.received_at, page.received)
  assert.deepEqual(clean(filters), { q: filters.q, from: filters.from })
  assert.deepEqual(report.filters, clean(filters))
  assert.deepEqual(report.interval, { from: filters.from, to: null, inclusive: true })
  assert.equal(report.privacy, 'private')
  assert.doesNotMatch(
    JSON.stringify(report),
    /cursor|next-value|private-id|unwanted|private-host|private-note|raw-value/,
  )
})

test('middle and final pages count only returned rows, including untrusted kind names', () => {
  const report = summarize(scope)
  assert.equal(report.page.has_previous, true)
  assert.equal(report.page.has_more, true)
  assert.equal(report.page.returned, 3)
  assert.equal(report.page.first_event_time, page.events[0].ts)
  assert.equal(report.page.last_event_time, page.events[2].ts)
  assert.deepEqual(report.page.kinds, [
    { kind: 'file_create', count: 2 },
    { kind: '__proto__', count: 1 },
  ])
  assert.match(render(scope), /Use Next page/)
  const final = render({ ...scope, page: { ...page, next: '' } })
  assert.match(final, /Partial results/)
  assert.match(final, /Earlier pages are excluded/)
  assert.doesNotMatch(final, /Use Next page|All matching rows/)
})

test('empty scope has no observed times or invented totals', () => {
  const empty = { ...scope, filters: {}, pageNumber: 1, page: { ...page, events: [], next: '' } }
  const report = summarize(empty)
  assert.equal(report.page.first_event_time, null)
  assert.equal(report.page.last_event_time, null)
  assert.deepEqual(report.page.kinds, [])
  const html = render(empty)
  assert.match(html, /No matching events/)
  assert.match(html, /No lower bound/)
  assert.match(html, /No upper bound/)
  assert.match(html, /Missing records/)
  assert.doesNotMatch(html, /Partial results|Event times on this page|NaN|undefined/)
})

test('keep summary closed until requested, escape untrusted text and restrict downloads to local and admin', () => {
  const closed = renderToStaticMarkup(createElement(HuntScope, scope))
  assert.match(closed, /aria-haspopup="dialog"/)
  assert.doesNotMatch(closed, /Download private JSON|file_create|Applied filters/)
  for (const role of ['local', 'admin', 'analyst', 'approver', 'viewer']) {
    const html = render({ ...scope, state: { ...state, role }, filters: { q: '<b>untrusted</b>' } })
    assert.match(html, /&lt;b&gt;untrusted/)
    assert.doesNotMatch(html, /<b>untrusted/)
    assert.equal(html.includes('Download private JSON'), role === 'local' || role === 'admin')
  }
})
