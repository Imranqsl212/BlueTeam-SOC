import { test } from 'node:test'
import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { fileURLToPath } from 'node:url'
import { build } from 'esbuild'

const { outputFiles } = await build({
  stdin: {
    contents: 'export * from "./evidence"; export * from "./window"; export * from "./model"',
    resolveDir: fileURLToPath(new URL('.', import.meta.url)),
  },
  write: false,
  bundle: true,
  platform: 'node',
  format: 'esm',
})
const {
  parseEvidenceLink,
  evidenceHref,
  verifyOriginal,
  recentEvents,
  DeliveryWindow,
  projectEvent,
  cursorPosition,
} = await import('data:text/javascript;base64,' + Buffer.from(outputFiles[0].text).toString('base64'))
const sha = (value) => createHash('sha256').update(value).digest('hex')
const workspace = 'synthetic-observer'
const reference = { workspace, event: 'lab:31 #?&+=Ж', hash: sha('fixture') }

test('a fragment preserves the exact event ID and excludes everything outside its scope', () => {
  const href = evidenceHref({ ...reference, token: 'synthetic', body: 'private' })
  assert.match(
    href,
    /^#operations\?workspace=synthetic-observer&event=lab%3A31\+%23%3F%26%2B%3D%D0%96&hash=/,
  )
  assert.deepEqual(parseEvidenceLink(href), reference)
  for (const bad of [
    href + '&workspace=other',
    href + '&token=test',
    href + '#overflow',
    '#start',
    '#operations?event=%EA',
    ...[
      { event: '' },
      { event: '  ' },
      { event: 'x\n' },
      { event: '../x' },
      { event: 'ю'.repeat(257) },
      { event: '..' },
      { workspace: '.private' },
      { workspace: 'a#b' },
      { hash: 'f'.repeat(63) },
      { hash: 'F'.repeat(64) },
    ].map((v) => evidenceHref({ ...reference, ...v })),
  ])
    assert.equal(parseEvidenceLink(bad), undefined)
})

function fixture(attrs = {}) {
  const raw = JSON.stringify({ id: reference.event, kind: 'process_observed', ...attrs })
  const event = { id: reference.event, workspace, source: 'fixture', hash: sha(raw), attrs }
  const link = { ...reference, hash: event.hash }
  return { event, raw, link }
}

test('original evidence requires the linked workspace, ID, stored bytes and digest', async () => {
  const f = fixture({ message: '<synthetic>' })
  const stored = await verifyOriginal(f.link, f)
  assert.equal(stored.text, f.raw)
  assert.equal(stored.hash, f.link.hash)
  for (const patch of [{ workspace: 'other' }, { id: 'same-source' }, { hash: sha('different') }]) {
    assert.equal(await verifyOriginal(f.link, { ...f, event: { ...f.event, ...patch } }), undefined)
  }
  assert.equal(await verifyOriginal(f.link, { ...f, raw: f.raw + ' ' }), undefined)
})

test('reader records preserve the exact original line and validate both digests', async () => {
  const original = ' {"sequence":31,"name":"тест"} '
  const attrs = { reader: 'endpoint/1', original, original_sha256: sha(original) }
  const f = fixture(attrs)
  f.event.source = 'authenticated-endpoint'
  const verified = await verifyOriginal(f.link, f)
  assert.equal(verified.text, original)
  assert.equal(verified.hash, attrs.original_sha256)
  assert.notEqual(verified.hash, f.event.hash)
  const changed = fixture({ ...attrs, original: original.trim() })
  assert.equal(await verifyOriginal(changed.link, changed), undefined)
  f.event.attrs = { ...attrs, original: 'different' }
  assert.equal(await verifyOriginal(f.link, f), undefined)
})

const row = {
  workspace,
  id: 'record-2',
  source: 'synthetic',
  host: 'fixture-node',
  kind: 'process_observed',
  hash: sha('record-2'),
  ts: '2026-03-10T10:00:00.10000Z',
  ingested: '2026-03-10T10:00:00.250010Z',
  observed: '2026-03-10T10:00:00.180Z',
  attrs: { name: 'process-2', original: 'unreviewed-content' },
}
const cursor = (n) => n + '.' + sha(String(n))
const health = {
  workspace,
  event_count: 2,
  cursor: cursor(2),
  recent: [row, { ...row, id: 'record-1', hash: sha('record-1'), ts: '2026-03-10T11:00:00Z' }],
}

test('the initial list preserves receipt order, projects minimal fields and distinguishes two delays', () => {
  const list = recentEvents(health)
  assert.deepEqual(
    list.map((v) => v.id),
    ['record-2', 'record-1'],
  )
  assert.doesNotMatch(JSON.stringify(list), /unreviewed-content/)
  assert.equal(list[0].processName, 'process-2')
  assert.equal(list[0].delay_ms, 150)
  assert.equal(list[0].received_ms, null)
  assert(list[1].delay_ms < 0)
  const live = projectEvent(row, workspace, Date.parse('2026-03-10T10:00:01.260Z'))
  assert.equal(live.received_ms, 1010)
  assert.equal(live.stored, false)
  assert.throws(() => recentEvents({ ...health, workspace: 'foreign' }))
  assert.throws(() => recentEvents({ ...health, recent: [row, row] }))
  assert.throws(() => projectEvent({ ...row, hash: '' }, workspace))
})

test('resumed delivery avoids duplicate snapshot rows and receives rows counted by a concurrent refresh', () => {
  const window = new DeliveryWindow(health, '0')
  assert.equal(window.advance(cursor(1)), 'snapshot')
  assert.equal(window.advance(cursor(2)), 'snapshot')
  assert.equal(window.advance(cursor(2)), 'duplicate')
  assert.equal(window.advance(cursor(4)), 'new')
  assert.equal(window.reconcile(cursor(2)), false)
  assert.equal(window.reconcile(cursor(8)), true)
  assert.equal(window.advance(cursor(6)), 'counted')
  assert.equal(window.advance(cursor(8)), 'counted')
  assert.equal(window.advance(cursor(9)), 'new')
  assert.throws(() => window.advance(cursor(8)))
  assert.throws(() => window.advance('9.' + sha('other')))
})

test('retain exact cursor precision, reject invalid positions and support servers without recent rows', () => {
  const current = new DeliveryWindow({ ...health, recent: undefined }, '0')
  assert.equal(current.advance(cursor(1)), 'counted')
  for (const s of ['01', '-5', '9223372036854775808']) assert.equal(cursorPosition(cursor(s)), undefined)
  const huge = new DeliveryWindow(
    { ...health, cursor: cursor('9007199254740992') },
    cursor('9007199254740992'),
  )
  assert.equal(huge.advance(cursor('9007199254740993')), 'new')
})
