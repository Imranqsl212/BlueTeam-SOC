import assert from 'node:assert/strict'
import test from 'node:test'
import { playlist, withRecording } from './film.mjs'
import { titles, subtitles, stops, gallery } from './tour.mjs'

test('Frame and subtitle offsets share a monotonic clock without per-frame rounding drift', () => {
  const frames = Array.from({ length: 700 }, (_, n) => ({ at: 91.5 * n, name: 'frame-' + n + '.jpg' }))
  const ff = playlist(frames, 64123)
  const lines = ff.split('\n')
  const duration = lines
    .filter((line) => line.startsWith('duration '))
    .reduce((sum, line) => sum + Number(line.slice(9)), 0)
  assert.ok(Math.abs(1000 * duration - 64123) < 20)
  assert.ok(ff.endsWith('file frame-699.jpg\n'))
  const text = subtitles(
    [
      { id: 'connect', at: 0 },
      { id: 'restored', at: 61502 },
    ],
    64123,
    'ru',
  )
  assert.match(text, /00:01:01\.502 --> 00:01:04\.123/)
  assert.match(text, /Nginx/)
})

test('The local encoder accepts only bounded generated stills and increasing offsets', () => {
  const frame = { name: 'frame-1.jpg', at: 0 }
  for (const name of [
    'http://example.invalid',
    '../asset.png',
    'frame-1.jpg\nduration 3',
    'x.wav',
    'frame.png/../x.png',
  ]) {
    assert.throws(() => playlist([{ name, at: 0 }], 1000))
  }
  for (const list of [[], [{ ...frame, at: 25 }], [frame, frame], [frame, { ...frame, at: 1100 }]]) {
    assert.throws(() => playlist(list, 1000))
  }
  assert.throws(() => playlist([frame], 120001))
  assert.throws(() => playlist([frame], NaN))
  assert.throws(() => titles('other'))
})

function recording() {
  return {
    video: { captured_ms: 40000 },
    chapters: Object.keys(titles('en')).map((id, i) => ({ id, at: 2000 * i })),
    source: { start: { sha: null } },
    measured: {
      A03: { refused: 6, signIns: 8, duplicates: 20 },
      A04: { accepted: 1, pending: 0 },
      A06: {
        login: 429,
        fromClickToHeadingMs: 850.8,
        effect: {
          before: { passed: 2, limited: 0, errors: 0, orders: 1, order_success: 1, p95_ms: 2 },
          after: { passed: 1, limited: 1, errors: 0, orders: 2, order_success: 2, p95_ms: 3 },
          window_ms: 4321.124,
        },
      },
      A07: { order: 200, second: 200 },
      manual: { restored: 200, fromClickToHeadingMs: 722.4, effect: { window_ms: 15555 } },
    },
  }
}
test('Both offline tours reference all seven real frames, chapter labels and measured controls', () => {
  assert.deepEqual(Object.keys(titles('en')), Object.keys(titles('ru')))
  assert.equal(stops.length, 7)
  const meta = recording()
  for (const locale of ['en', 'ru']) {
    const html = gallery(meta, locale)
    for (const fact of ['722', '429', '851', '4321', '2 / 2', '00:40']) assert.ok(html.includes(fact))
    assert.ok(!html.includes('15555'))
    assert.equal((html.match(/<li>/g) || []).length, meta.chapters.length)
    for (const { id } of meta.chapters) assert.ok(html.includes(titles(locale)[id].title))
    const anchors = Array.from(html.matchAll(/ id="([^"]+)"/g), ([, id]) => id)
    assert.equal(new Set(anchors).size, anchors.length)
    for (const [, name] of html.matchAll(/href="#([^"]+)"/g)) assert.ok(anchors.includes(name))
    assert.equal((html.match(/<figcaption>/g) || []).length, 7)
    assert.doesNotMatch(html, /https?:|<script|undefined|NaN|\$\{/)
    for (const id of stops) {
      assert.ok(html.includes('href="#' + id + '"'))
      assert.ok(html.includes('-' + id + '.png'))
    }
  }
})
test('A missing chapter, mismatched clocks or incomplete result cannot generate an owner tour', () => {
  for (const corrupt of [
    (m) => m.chapters.splice(4, 1),
    (m) => (m.chapters[1].id = 'unexpected'),
    (m) => (m.chapters[7].at = m.chapters[6].at),
    (m) => (m.chapters[3].at = Infinity),
    (m) => (m.video.captured_ms = m.chapters.at(-1).at),
    (m) => (m.video.captured_ms = 120001),
    (m) => (m.source.start.sha = '../private-path'),
    (m) => (m.measured.A06.effect.after.order_success = 3),
    (m) => (m.measured.A06.effect.window_ms = 60001),
    (m) => (m.measured.A07.order = undefined),
    (m) => (m.measured.A04.accepted = 0),
    (m) => (m.measured.manual.fromClickToHeadingMs = NaN),
    (m) => (m.measured.A06.fromClickToHeadingMs = null),
  ]) {
    const meta = recording()
    corrupt(meta)
    assert.throws(() => gallery(meta, 'en'))
  }
  for (const chapters of [
    [],
    [{ id: 'unknown', at: 0 }],
    [
      { id: 'connect', at: 0 },
      { id: 'consent', at: 0.1 },
    ],
    [
      { id: 'consent', at: 0 },
      { id: 'connect', at: 1200 },
    ],
  ])
    assert.throws(() => subtitles(chapters, 5000, 'ru'))
})
test('Recording always stops and closes the lab without replacing the first failed step', async () => {
  for (let faults = 0; faults < 8; faults++) {
    const result = { cleaned: false }
    const order = []
    const failure = [new Error('page step'), new Error('sample'), new Error('lab')]
    const step = (i) => async () => {
      order.push(i)
      if (faults & (1 << i)) throw failure[i]
    }
    const session = withRecording(step(0), { stop: step(1) }, { close: step(2) }, result)
    if (faults) await assert.rejects(session, (e) => e === failure.find((_, n) => faults & (1 << n)))
    else await session
    assert.deepEqual(order, [0, 1, 2])
    assert.equal(result.cleaned, !(faults & 4))
    assert.deepEqual(
      result.cleanupFailures ?? [],
      ['stop-recording', 'close-lab'].filter((_, i) => faults & (2 << i)),
    )
  }
})
