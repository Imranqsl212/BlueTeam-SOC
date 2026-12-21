import { test } from 'node:test'
import assert from 'node:assert/strict'
import { countLabel, kindName, label, visibleView, findingText } from './presentation.ts'

test('display names distinguish the baseline from a process start without changing the original', () => {
  const e = {
    kind: 'process_observed',
    product: 'bluesoc-endpoint',
    proc: 'sensor:14:931',
    attrs: { name: 'lab-name' },
  }
  assert.equal(label(e, true), 'lab-name')
  assert.notEqual(kindName(e.kind, true), kindName('process_start', true))
  assert.equal(label({ ...e, attrs: { name: '<unavailable>' } }, true), e.proc)
  assert.equal(label({ kind: 'login', attrs: { result: 'failure' } }, true), 'Вход · отказ')
  assert.equal(label({ kind: 'login', attrs: { result: 'raw-output' } }, true), 'Вход · raw-output')
  for (const [n, want] of [
    [1, 'событие'],
    [2, 'события'],
    [5, 'событий'],
    [11, 'событий'],
    [21, 'событие'],
    [112, 'событий'],
  ])
    assert.equal(countLabel(n, 'event', true), n + ' ' + want)
})

test('findings translate only with visible corresponding links, including negative qualifications', () => {
  const nodes = ['process_start', 'process_start', 'file_create', 'dns_query'].map((kind, i) => ({
    id: 'node-' + i,
    event_id: 'e' + i,
    kind,
    label: 'lab-name-' + i,
  }))
  const edges = nodes
    .slice(1)
    .map((node, i) => ({ from: i ? 'node-1' : 'node-0', to: node.id, event_id: node.event_id }))
  const events = nodes.map((n, i) => ({
    id: n.event_id,
    kind: n.kind,
    workspace: 'lab',
    proc: i ? 'two' : 'one',
    parent: i === 1 ? 'one' : '',
  }))
  const finding = { claim: 'Original observation text', event_ids: events.map((e) => e.id) }
  const view = { alerts: [], nodes, edges, events, findings: [finding] }
  const report = findingText(view, true)(finding)
  for (const name of nodes.map((n) => n.label)) assert(report.includes(name))
  assert.match(report, /Установление соединения и передача файла не подтверждены/)
  assert.equal(findingText(view, false)(finding), finding.claim)
  const before = visibleView({ ...view, events: events.slice(0, 3) }, 'lab')
  assert.equal(before.findings.length, 0)
  assert.equal(before.edges.length, 2)
  assert.equal(findingText(before, true)(finding), finding.claim)
  assert.equal(visibleView(view, 'other').events.length, 0)
})
