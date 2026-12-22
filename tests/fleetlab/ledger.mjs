// Called only after both disposable agents have stopped. Check each receipt
// against its own sequence space, including after restoring the paired copy.
import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { DatabaseSync } from 'node:sqlite'

const hash = (data) => createHash('sha256').update(data).digest('hex')

export function checkLedger(query, projection, workspace, receipts) {
  const db = new DatabaseSync(projection, { readOnly: true })
  try {
    const rows = db
      .prepare(
        'SELECT e.id,e.ts,e.hash,e.data,o.raw FROM events e JOIN originals o USING(w,id) WHERE w=? ORDER BY e.rowid',
      )
      .all(workspace)
    const count = rows.length
    assert(count > 0)
    assert.equal(db.prepare('SELECT count(*) AS n FROM events WHERE w=?').get(workspace).n, count)
    assert.equal(db.prepare('SELECT count(*) AS n FROM originals WHERE w=?').get(workspace).n, count)
    assert.equal(
      db.prepare('SELECT position FROM team_projection WHERE w=?').get(workspace).position,
      count,
    )
    assert.equal(
      query('SELECT workspace,head,published FROM bluesoc_live.workspaces'),
      [workspace, count, count].join('|'),
    )
    // Compute the digest from the journal bytes as well as reading the
    // recorded digest. Never print or send raw records to an external tool.
    const journal = query(
      "SELECT workspace,position,device,event_id,encode(digest,'hex'),encode(sha256(raw),'hex') FROM bluesoc_live.events ORDER BY position",
    ).split('\n')
    assert.equal(journal.length, count)
    const devices = new Map(receipts.map((r) => [r.id, { ...r, last: 0, beats: 0, starts: 0 }]))
    assert.equal(devices.size, receipts.length)
    for (const [i, row] of rows.entries()) {
      const envelope = JSON.parse(Buffer.from(row.raw).toString())
      const source = JSON.parse(envelope.original)
      const device = devices.get(source.device_id)
      assert(device && device.alias === source.host_alias, 'unexpected source device')
      assert(
        Number.isSafeInteger(source.sequence) && source.sequence > device.last,
        'duplicate or reversed sequence',
      )
      device.last = source.sequence
      assert.equal(source.device_id + ':' + source.sequence, row.id)
      const digest = hash(row.raw)
      assert.equal(row.hash, digest)
      assert.equal(journal[i], [workspace, i + 1, device.id, row.id, digest, digest].join('|'))
      assert.equal(envelope.reader, 'endpoint/1')
      assert.equal(envelope.id, row.id)
      assert.equal(envelope.kind, source.kind)
      assert.equal(envelope.original_sha256, hash(envelope.original))
      assert.equal(envelope.observed_unix_ms, source.observed_unix_ms)
      assert.equal(envelope.ts, new Date(source.observed_unix_ms).toISOString())
      assert.equal(Date.parse(row.ts), source.observed_unix_ms)
      const event = JSON.parse(row.data)
      assert.equal(event.source, 'authenticated-endpoint')
      assert.equal(event.id, row.id)
      assert.equal(event.kind, source.kind)
      assert.equal(event.hash, digest)
      assert.equal(event.attrs.original_sha256, envelope.original_sha256)
      assert(event.attrs.original === envelope.original, 'projected source differs')
      if (source.kind === 'endpoint_health') device.beats++
      if (source.kind === 'process_start') device.starts++
    }
    for (const d of devices.values()) {
      assert.equal(d.last, d.ack, 'last stored sequence disagrees with the receipt')
      assert(d.beats > 0, 'missing heartbeat')
      assert.equal(d.starts > 0, d.process, 'unexpected process coverage')
    }
    return count
  } finally {
    db.close()
  }
}
