import { test } from 'node:test'
import assert from 'node:assert/strict'
import { parseClock, position, timestamps, treeRows } from './model.ts'

const time = (s) => '2026-03-10T09:00:' + s + 'Z'

test('steps and seeks are inclusive on the UTC event clock', () => {
  const times = timestamps(
    ['00', '05', '10', '20', '40', '30', '45', '50'].map((s) => ({ ts: time(s) })),
  )
  const all = position(times, '')
  assert.equal(all.before, time('45'))
  assert.equal(all.offset, 50)
  assert.equal(all.atOffset(35), time('35'))
  assert.equal(all.atOffset(50), '')
  assert.equal(all.cutoff(time('50')), '')
  assert.equal(all.cutoff(time('51')), '')
  for (const [clock, prior, next] of [
    ['35', '30', '40'],
    ['42', '40', '45'],
    ['40', '30', '45'],
  ]) {
    const until = parseClock('09:00:' + clock, times[0])
    assert.equal(until, time(clock))
    const { before, after } = position(times, until)
    assert.equal(before, time(prior))
    assert.equal(after, time(next))
  }
  for (const clock of ['', '24:00:00', '00:59:60', 'a', '00:00:00.1234567890']) {
    assert.equal(parseClock(clock, times[0]), null)
  }
})

test('simultaneous events share a step and adjacent nanoseconds stay separate', () => {
  const times = timestamps(['00.000000002', '00.000000001', '00', '00'].map((s) => ({ ts: time(s) })))
  assert.deepEqual(times, ['00', '00.000000001', '00.000000002'].map(time))
  const p = position(times, parseClock('09:00:00.000000001', times[0]))
  assert.equal(p.before, times[0])
  assert.equal(p.after, times[2])
})

test('rewound tree excludes future events and edges even with stale graph data', () => {
  const nodes = ['parent', 'child', 'file', 'query'].map((id) => ({ id, event_id: id, label: id }))
  const edges = nodes.slice(1).map(({ id }) => ({
    from: id === 'child' ? 'parent' : 'child',
    to: id,
    event_id: id,
    reason: 'scoped',
  }))
  const events = nodes.map(({ id }) => ({ id }))
  const full = treeRows({ events, nodes, edges })
  assert.deepEqual(
    full.map((r) => r.depth),
    [0, 1, 2, 2],
  )
  assert.equal(full[3].parent.id, 'child')
  const rewound = treeRows({ events: events.slice(0, 2), nodes, edges })
  assert.deepEqual(rewound, full.slice(0, 2))
  assert.deepEqual(treeRows({ events: [], nodes, edges }), [])
})

test('seek uses the chosen calendar day and equivalent UTC instants share one step', () => {
  const midnight = '2026-03-11T00:00:00Z'
  const times = timestamps([
    { ts: midnight },
    { ts: '2026-03-10T23:59:59.999999999Z' },
    { ts: '2026-03-11T00:00:00.000Z' },
    { ts: '2026-03-11T00:00:00.000000001Z' },
  ])
  assert.equal(times.length, 3)
  assert.equal(times[1], midnight)
  assert.equal(parseClock('00:00:00', '2026-03-11'), midnight)
  assert.equal(parseClock('23:59:59.999999999', '2026-03-10'), times[0])
  for (const day of ['', 'bad', '2026-02-29', '2026-13-01'])
    assert.equal(parseClock('00:00:00', day), null)
  const p = position(times, midnight)
  assert.equal(p.before, times[0])
  assert.equal(p.after, times[2])
})

test('the replay graph ignores stale, reversed, mismatched and conflicting links', () => {
  const parent = {
    id: 'start',
    kind: 'process_start',
    proc: 'one',
    source: 'source',
    workspace: 'space',
    host: 'lab',
    user: 'test',
    attrs: { device_id: 'device' },
  }
  const child = { ...parent, id: 'child', proc: 'two', parent: 'one' }
  const edge = { from: parent.id, to: child.id, event_id: child.id, reason: 'instance' }
  function rows(events, edges = [edge]) {
    return treeRows({
      events,
      nodes: events.map((e) => ({ id: e.id, event_id: e.id, kind: e.kind, label: e.id })),
      edges,
    })
  }
  assert.equal(rows([parent, child])[1].parent.event_id, parent.id)
  for (const patch of [
    { workspace: 'other' },
    { source: 'other' },
    { host: 'other' },
    { user: 'other' },
    { attrs: { device_id: 'other' } },
    { parent: 'older' },
  ]) {
    assert.equal(rows([parent, { ...child, ...patch }])[1].parent, undefined)
  }
  assert.equal(rows([child, parent])[0].parent, undefined)
  const conflict = { ...parent, id: 'conflict' }
  const all = rows([parent, conflict, child], [edge, { ...edge, from: 'conflict' }])
  assert.equal(all.length, 3)
  assert.equal(all[2].parent, undefined)
})
