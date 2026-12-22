// A private projection and journal text. No server or installed agent.
import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { checkLedger } from './ledger.mjs'

const hash = (data) => createHash('sha256').update(data).digest('hex')
function fixture(t) {
  const root = mkdtempSync(join(tmpdir(), 'fleet-ledger-'))
  const path = join(root, 'projection.db')
  const db = new DatabaseSync(path)
  t.after(() => {
    db.close()
    rmSync(root, { recursive: true, force: true })
  })
  db.exec(`
    CREATE TABLE team_projection(w,position);
    CREATE TABLE events(w,id,ts,hash,data);
    CREATE TABLE originals(w,id,raw);
    INSERT INTO team_projection VALUES('fleet-lab',3);
  `)
  const receipts = [
    { id: '1'.repeat(32), alias: 'iris', process: true, ack: 4 },
    { id: '2'.repeat(32), alias: 'lily', process: false, ack: 1 },
  ]
  const journal = []
  function record(device, sequence, kind) {
    const position = journal.length + 1
    const id = device.id + ':' + sequence
    const observed_unix_ms = 1700000000000 + position
    const ts = new Date(observed_unix_ms).toISOString()
    const original = JSON.stringify({
      device_id: device.id,
      host_alias: device.alias,
      sequence,
      kind,
      observed_unix_ms,
    })
    const attrs = { original, original_sha256: hash(original) }
    const raw = Buffer.from(
      JSON.stringify({ id, kind, reader: 'endpoint/1', ts, observed_unix_ms, ...attrs }),
    )
    const digest = hash(raw)
    const event = { id, kind, source: 'authenticated-endpoint', attrs, hash: digest }
    db.prepare("INSERT INTO events VALUES('fleet-lab',?,?,?,?)").run(
      id,
      ts,
      digest,
      JSON.stringify(event),
    )
    db.prepare("INSERT INTO originals VALUES('fleet-lab',?,?)").run(id, raw)
    journal.push(['fleet-lab', position, device.id, id, digest, digest].join('|'))
  }
  record(receipts[0], 1, 'endpoint_health')
  record(receipts[1], 1, 'endpoint_health')
  // A reservation can be skipped on restart. Compare actual IDs and the
  // final acknowledged sequence, never infer row counts from that sequence.
  record(receipts[0], 4, 'process_start')
  const query = (sql) => (sql.includes('bluesoc_live.workspaces') ? 'fleet-lab|3|3' : journal.join('\n'))
  return { db, receipts, journal, check: () => checkLedger(query, path, 'fleet-lab', receipts) }
}

test('reconciles interleaved receipts and distinguishes starts from heartbeats', (t) => {
  const { receipts, check } = fixture(t)
  assert.equal(check(), 3)
  receipts[1].process = true
  assert.throws(check, /process coverage/)
  receipts[1].process = false
  receipts[0].ack++
  assert.throws(check, /receipt/)
})

test('rejects reordered, repeated and truncated journal rows', (t) => {
  const { journal, check } = fixture(t)
  journal.reverse()
  assert.throws(check, assert.AssertionError)
  journal.reverse()
  journal[1] = journal[0]
  assert.throws(check, assert.AssertionError)
  journal.pop()
  assert.throws(check, assert.AssertionError)
})

test('rejects changed SQLite timestamps, raw bytes and missing originals', (t) => {
  const { db, check } = fixture(t)
  const previous = db.prepare('SELECT ts FROM events WHERE rowid = 1').get().ts
  db.exec("UPDATE events SET ts = '2020-02-03T01:01:01Z' WHERE rowid = 1")
  assert.throws(check, assert.AssertionError)
  db.prepare('UPDATE events SET ts = ? WHERE rowid = 1').run(previous)
  assert.equal(check(), 3)
  db.exec("UPDATE originals SET raw = CAST(raw || ' ' AS BLOB) WHERE rowid = 3")
  assert.throws(check, assert.AssertionError)
  db.exec('DELETE FROM originals WHERE rowid = 3')
  assert.throws(check, assert.AssertionError)
})

test('rejects a duplicate sequence even if both stores contain the same repetition', (t) => {
  const { db, journal, check } = fixture(t)
  db.exec('UPDATE events SET id=(SELECT id FROM events WHERE rowid = 1) WHERE rowid = 3')
  db.exec('DELETE FROM originals WHERE rowid = 3')
  db.exec("INSERT INTO originals VALUES('fleet-lab','orphan',X'00')")
  journal[2] = journal[0].replace('|1|', '|3|')
  assert.throws(check, /duplicate or reversed sequence/)
})
