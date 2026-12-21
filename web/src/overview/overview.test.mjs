import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { test } from 'node:test'
import { build } from 'esbuild'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import {
  rowsFor,
  summarize,
  related,
  priority,
  timeline,
  clearFilters,
  parseLayout,
  defaultLayout,
} from './model.ts'

const workspace = 'fleet-lab'
const deviceA = 'a'.repeat(32)
const deviceB = 'b'.repeat(32)
function example(id, device, weight, minute, disposition = 'open') {
  const event = device + ':' + id
  return {
    workspace,
    id,
    disposition,
    source: 'authenticated-endpoint',
    host: 'edge-lab',
    start: '2026-04-01T10:' + String(minute).padStart(2, '0') + ':00Z',
    alerts: [{ id, event_id: event, rule_id: 'lab-rule-' + id, weight }],
    event_ids: [event],
  }
}
const cases = [
  example('1', deviceA, 30, 0),
  example('2', deviceA, 20, 5, 'escalated'),
  example('3', deviceB, 10, 15, 'investigating'),
  example('4', deviceB, 30, 15, 'closed'),
  example('5', deviceB, 30, 15, 'benign'),
  example('6', deviceB, undefined, 5),
]
const state = { workspace, fleet_workspace: workspace, cases, minutes: 5 }
const rows = rowsFor(state)

test('review priority is explicit and unweighted matches have no inferred score', () => {
  assert.deepEqual([undefined, 0, 10, 19, 20, 29, 30].map(priority), [
    'unweighted',
    'unweighted',
    'low',
    'low',
    'medium',
    'medium',
    'high',
  ])
  assert.equal(summarize(rows, { ...clearFilters, band: 'unweighted' }).assets[0].risk, null)
  assert.equal(summarize(rows, { ...clearFilters, status: 'closed' }).assets[0].risk, null)
})

test('risk separates authenticated devices sharing aliases and omits closed and benign weights', () => {
  const { assets, counts, incidents } = summarize(rows, clearFilters)
  assert.deepEqual(
    assets.map((a) => [a.id, a.risk, a.alerts]),
    [
      [deviceA, 50, 2],
      [deviceB, 10, 4],
    ],
  )
  assert.deepEqual(counts, { high: 3, medium: 1, low: 1, unweighted: 1 })
  assert.equal(incidents, 6)
  const full = rowsFor({ ...state, cases: [1, 2, 3, 4].map((i) => example(String(i), deviceA, 30, 0)) })
  assert.equal(summarize(full, clearFilters).assets[0].risk, 100)
  const local = rowsFor({ ...state, fleet_workspace: '' })
  assert.equal(summarize(local, clearFilters).assets.length, 1)
})

test('filters combine and UTC chart preserves empty windows and exclusive upper bounds', () => {
  const bins = timeline(rows, 5)
  assert.deepEqual(
    bins.map((b) => b.total),
    [1, 2, 0, 3],
  )
  assert.equal(bins[0].end, bins[1].start)
  const result = summarize(rows, {
    text: 'RULE',
    asset: deviceA,
    status: 'active',
    period: bins[1],
    band: 'medium',
  })
  assert.deepEqual(
    result.alerts.map((r) => r.alert.id),
    ['2'],
  )
  assert.equal(result.assets[0].risk, 20)
  assert.equal(result.matches.length, 2)
  assert.equal(summarize(rows, { ...clearFilters, status: 'active' }).alerts.length, 4)
  assert.deepEqual(timeline([], 1), [])
  assert.deepEqual(timeline([{ start: NaN }], 1), [])
  const large = timeline(
    Array.from({ length: 10000 }, (_, i) => ({ ...rows[0], start: i * 60000 })),
    1,
  )
  assert(large.length <= 16)
  assert.equal(
    large.reduce((sum, b) => sum + b.total, 0),
    10000,
  )
})

test('only shared evidence in this workspace links incidents', () => {
  const linked = { ...cases[1], event_ids: [...cases[1].event_ids, ...cases[0].event_ids] }
  const other = { ...linked, id: 'unrelated', workspace: 'fleet-other' }
  const all = [cases[0], linked, other, cases[2]]
  assert.equal(rowsFor({ ...state, cases: all }).length, 3)
  assert.deepEqual(related(cases[0], all), [{ incident: linked, shared: cases[0].event_ids }])
})

test('layout stores only a permutation and a safe subset of panel names', () => {
  const order = [...defaultLayout.order].reverse()
  assert.deepEqual(parseLayout(JSON.stringify({ order, hidden: ['alerts'], private: 'ignored' })), {
    order,
    hidden: ['alerts'],
  })
  for (const raw of [
    null,
    '{',
    '{}',
    JSON.stringify({ order, hidden: order }),
    JSON.stringify({ order, hidden: ['unknown'] }),
    JSON.stringify({ order: ['alerts', 'alerts'], hidden: [] }),
  ]) {
    assert.deepEqual(parseLayout(raw), defaultLayout)
  }
})

const { outputFiles } = await build({
  stdin: {
    contents:
      "export { Overview } from './index'; export { Availability, Telemetry } from './sources'; export { Priority } from './panels'",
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
new Function('module', 'exports', 'require', 'localStorage', outputFiles[0].text)(
  mod,
  mod.exports,
  createRequire(import.meta.url),
  { getItem: () => null },
)
const { Overview, Availability, Telemetry, Priority } = mod.exports
const render = (component, props) => renderToStaticMarkup(createElement(component, props))
test('priority distinguishes empty results, unweighted alerts and a selected band without assuming source severity', () => {
  const source = 'suricata'
  const imported = { ...state, source, fleet_workspace: '', cases: [{ ...cases[5], source }] }
  const html = render(Overview, { state: imported, ru: false })
  assert.match(html, /No matching alert has a review weight/)
  assert.doesNotMatch(html, /source does not assign severity|No alerts to group by priority/)
  assert.match(html, /<span>Unweighted<\/span><small>—<\/small><b>1<\/b>/)
  const ru = render(Overview, { state: imported, ru: true })
  assert.match(ru, /У найденных оповещений нет веса/)
  assert.doesNotMatch(ru, /Критичность источником не указана/)
  const empty = render(Overview, { state: { ...imported, cases: [] }, ru: false })
  assert.match(empty, /No alerts to group by priority/)
  assert.doesNotMatch(empty, /class="ov-ring"|No matching alert has a review weight/)
  const { counts, alerts } = summarize(rows, { ...clearFilters, band: 'high' })
  const filtered = render(Priority, { counts, selected: 'high', ru: false })
  assert.equal(alerts.length, 3)
  assert.match(filtered, /High · 3 \/ 6/)
  assert.match(filtered, /Alerts with a review weight · 5 \/ 6/)
})

test('a secondary Team view keeps the same device risks as the receiver after an alias is reused', () => {
  const primary = { ...state, profile: 'team', team_live: true }
  const secondary = { ...primary, fleet_workspace: '' }
  const result = summarize(rowsFor(secondary), clearFilters)
  assert.deepEqual(
    result.assets.map(({ id, risk, alerts }) => [id, risk, alerts]),
    [
      [deviceA, 50, 2],
      [deviceB, 10, 4],
    ],
  )
  assert.deepEqual(result.assets, summarize(rowsFor(primary), clearFilters).assets)
  assert.equal(summarize(rowsFor(secondary), { ...clearFilters, asset: deviceB }).alerts.length, 4)
  const en = render(Overview, { state: secondary, ru: false })
  assert.match(en, /Highest asset risk<\/dt><dd>50 /)
  assert.match(en, /Check availability on the server running the receiver/)
  assert.doesNotMatch(en, /No receiver is connected|Risk 60/)
  const ru = render(Overview, { state: secondary, ru: true })
  assert.match(ru, /Проверьте доступность устройств на сервере с приёмником/)
  const snapshot = { ...secondary, team_live: false }
  assert.equal(summarize(rowsFor(snapshot), clearFilters).assets.length, 1)
  const imported = { ...secondary, cases: cases.map((c) => ({ ...c, source: 'sample-import' })) }
  assert.equal(summarize(rowsFor(imported), clearFilters).assets.length, 1)
})

test('overview renders real case values, Russian strings, and accessible empty states', () => {
  const html = render(Overview, { state, ru: false })
  assert.match(html, /lab-rule-1/)
  assert.match(html, /Risk 50/)
  assert.match(html, /Priority by weight/)
  assert.match(html, /aria-label="Relationships and evidence/)
  const empty = render(Overview, { state: { ...state, cases: [], fleet_workspace: '' }, ru: true })
  assert.match(empty, /Нет совпадений/)
  assert.match(empty, /нет подключённого приёмника/)
  assert.doesNotMatch(empty, /NaN|undefined|lab-rule-1/)
})

test('fleet data and health distinguish unknown samples, unavailability and zero delivery lag', () => {
  const online = { id: deviceA, alias: 'edge-lab', status: 'online', alerts: 2, readings: [] }
  const offline = { ...online, id: deviceB, status: 'offline' }
  const fleet = { at: '2026-04-01T10:00:00Z', devices: [online, offline] }
  const html = render(Availability, { active: true, fleet, ru: false })
  assert.match(html, /1<\/b> Online/)
  assert.match(html, /1<\/b> Offline/)
  assert.match(html, /Latest health sample · —/)
  assert.doesNotMatch(render(Availability, { active: false, fleet, ru: false }), /edge-lab/)
  assert.match(render(Availability, { active: true, fleet: null }), /Data unavailable/)
  const health = { source: 'fixture', event_count: 1, transport_latency_ms: 0 }
  assert.match(render(Telemetry, { health }), /0 ms/)
  assert.doesNotMatch(
    render(Telemetry, { health: { ...health, transport_latency_ms: null } }),
    /0 ms|NaN/,
  )
})
