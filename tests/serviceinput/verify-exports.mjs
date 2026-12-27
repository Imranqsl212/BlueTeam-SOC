// Exercise the ready CLI and the same local preflight as the upload form.
// Run with node tests/serviceinput/verify-exports.mjs bin/bluesoc.
import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { mkdtempSync, readdirSync, readFileSync, rmSync, statSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { gzipSync } from 'node:zlib'
import { edgeActions, edgeSources } from '../../web/src/services/edge.ts'
import { checkFile } from '../../web/src/services/import.ts'

assert.equal(process.argv.length, 3, 'Supply the local Blue SOC CLI path')
assert(
  ['darwin', 'linux'].includes(process.platform),
  'This fixture uses POSIX private file permissions',
)
const cli = resolve(process.argv[2])
assert(statSync(cli).isFile())
const dir = mkdtempSync(join(resolve(tmpdir()), 'blue-export-'))

function call(args, status = 0) {
  const result = spawnSync(cli, ['prepare-export', ...args], {
    cwd: dir,
    env: { HOME: dir, TMPDIR: dir, LC_ALL: 'C', GOMAXPROCS: '1' },
    encoding: 'utf8',
    timeout: 10000,
    maxBuffer: 16384,
  })
  assert.ifError(result.error)
  assert.equal(result.status, status, result.stderr)
  const report = result.stdout + result.stderr
  assert(!report.includes(dir))
  assert.doesNotMatch(
    report,
    /OMIT|AROATEST|arn:aws|001122334455|07f46df8|0123456789abcdef|omit\.invalid|192\.0\.2\.17/,
  )
  if (status !== 0) {
    assert.equal(result.stdout, '')
    return
  }
  assert.equal(result.stderr, '')
  return JSON.parse(result.stdout)
}

function check(text, format) {
  return checkFile(text, { format, mode: 'import', trusted_request_id: false }, [], (en) => en)
}

function fixture(format) {
  return readFileSync(
    new URL('../../internal/serviceinput/testdata/' + format + '.jsonl', import.meta.url),
    'utf8',
  )
}

function cloudflareGuide(name) {
  const page = readFileSync(new URL('../../docs/' + name, import.meta.url), 'utf8')
  const sample = page.match(/^```jsonl\n([^\n]+)\n```$/m)[1]
  const commands = [...page.matchAll(/^```sh\n([^\n]+)\n```$/gm)].map((m) => m[1])
  const first = 'bluesoc prepare-export -format cloudflare -file "$PWD/firewall.jsonl"'
  assert.deepEqual(commands, [first, first + ' -out "$PWD/ready.jsonl" -confirm REVIEW_SHA256'])
  return sample + '\n'
}

function verifyCloudflareGuide() {
  const raw = cloudflareGuide('service-input-cloudflare.md')
  assert.equal(raw, cloudflareGuide('service-input-cloudflare.ru.md'))
  const source = join(dir, 'firewall.jsonl')
  const dest = join(dir, 'ready.jsonl')
  writeFileSync(source, raw, { mode: 0o600, flag: 'wx' })
  const args = ['-format', 'cloudflare', '-file', source]
  const summary = call(args)
  assert.equal(summary.gzip, false)
  assert.equal(summary.rows, 1)
  assert.deepEqual(summary.edge_actions, { block: 1 })
  assert.equal(call([...args, '-out', dest, '-confirm', summary.review_sha256]).mode, 'written')
  const record = readFileSync(dest, 'utf8')
  assert.equal(check(record, 'cloudflare').count, 1)
  assert.equal(record, readFileSync(join(dir, 'cloudflare-ready.jsonl'), 'utf8').split('\n')[0] + '\n')
  assert.equal(readFileSync(source, 'utf8'), raw)
}

function exercise(format, source, { name = format, refs, otherDigest, rows = 3 } = {}) {
  const suffix = { docker: '.jsonl', cloudtrail: '.json.gz', cloudflare: '.jsonl.gz' }
  const path = join(dir, name + suffix[format])
  const dest = join(dir, name + '-ready.jsonl')
  const args = ['-format', format, '-file', path]
  writeFileSync(path, source, { mode: 0o600, flag: 'wx' })
  if (refs) {
    const list = join(dir, 'refs.json')
    writeFileSync(list, refs, { mode: 0o600, flag: 'wx' })
    args.push('-refs', list)
  }
  const before = readdirSync(dir).sort()
  const review = call(args)
  assert.equal(review.mode, 'review')
  assert.equal(review.format, format)
  assert.equal(review.rows, format === 'docker' ? source.trim().split('\n').length : rows)
  assert.match(review.review_sha256, /^[a-f0-9]{64}$/)
  if (otherDigest) {
    assert.notEqual(review.review_sha256, otherDigest)
    call([...args, '-out', dest, '-confirm', otherDigest], 2)
  }
  assert.deepEqual(readdirSync(dir).sort(), before)
  const approve = [...args, '-out', dest, '-confirm', review.review_sha256]
  const written = call(approve)
  assert.equal(written.mode, 'written')
  assert.equal(written.review_sha256, review.review_sha256)
  assert.equal(statSync(dest).mode & 0o777, 0o600)
  const text = readFileSync(dest, 'utf8')
  const selection = check(text, format)
  assert.equal(selection.count, review.rows, selection.error)
  assert.equal(selection.data + '\n', text)
  assert.doesNotMatch(text, /OMIT|:example|:review|ValidationError/)
  if (format === 'docker') {
    const tokens = (s) => [...s.matchAll(/"timeNano":(\d+)/g)].map((m) => m[1])
    assert.deepEqual(tokens(selection.data), tokens(source))
    if (name === 'containers') {
      assert.equal(tokens(selection.data).length, 4)
      assert.equal(review.kinds.container_log, undefined)
    } else {
      assert.equal(review.kinds.container_log, 2)
      const [known, unknown] = selection.data.split('\n').map((line) => JSON.parse(line))
      assert.equal(known.container_id.length, 64)
      assert.equal(unknown.container_id, undefined)
      assert.equal(known.log, '{"level":"info"}')
      assert.equal(unknown.log, known.log)
    }
  } else if (format === 'cloudflare') {
    assert(review.gzip && !review.records_envelope)
    assert.equal(review.kinds.edge_decision, rows)
    assert.equal(review.repeated_rows, 0)
    assert.doesNotMatch(
      text,
      /0123456789abcdef|omit\.invalid|192\.0\.2\.17|RayID|Client|ZoneName|Metadata/,
    )
    const decisions = selection.data.split('\n').map((row) => JSON.parse(row))
    assert.equal(new Set(decisions.map((d) => d.id)).size, rows)
    for (const item of decisions) {
      assert.deepEqual(Object.keys(item), ['action', 'edge_source', 'id', 'kind', 'match_index', 'ts'])
      assert.match(item.id, /^[0-9a-f]{64}$/)
      assert.equal(item.kind, 'edge_decision')
    }
    if (name === 'cloudflare') {
      assert.deepEqual(review.edge_actions, { block: 2, log: 1 })
      assert.deepEqual(
        decisions.map((d) => d.ts),
        [
          '2026-03-10T11:00:00.000000001Z',
          '2026-03-10T11:00:00.000000002Z',
          '2026-03-10T11:00:00.000000001Z',
        ],
      )
      const one = JSON.stringify(decisions[0])
      for (const line of [
        JSON.stringify({ ...decisions[0], ClientIP: '192.0.2.17' }),
        one.replace('{', '{"\\u0069d":"OMIT",'),
        one.replace('"match_index":0', '"match_index":0.0'),
        one.replace('"match_index":0', '"match_index":-0'),
        one.replace('"match_index":0', '"match_index":0e0'),
        one.replace('"block"', '"unknown"'),
        one.replace('"waf"', '"OMIT"'),
      ]) {
        assert(check(line, format).error, 'an unapproved field or shape was accepted in the form')
      }
      assert(checkFile(text, { format, mode: 'live', trusted_request_id: false }, [], (en) => en).error)
      assert(checkFile(text, { format, mode: 'import', trusted_request_id: true }, [], (en) => en).error)
    } else {
      assert.deepEqual(
        decisions.map((d) => d.edge_source),
        edgeSources,
      )
      assert.deepEqual(Object.keys(review.edge_actions).sort(), [...edgeActions].sort())
    }
  } else {
    assert(review.gzip && review.records_envelope)
    assert.equal(review.write_requests, 2)
    assert.equal(review.reported_errors, 1)
    assert.equal(review.with_principal_id, refs ? 2 : 0)
    assert.equal(review.with_resource_arn, refs ? 3 : 0)
    assert.equal(text.includes('principalId'), Boolean(refs))
    assert.equal(text.includes('resources'), Boolean(refs))
    assert.match(text, /"errorCode":"ErrorReported"/)
  }
  call(approve, 2)
  assert.equal(readFileSync(dest, 'utf8'), text)
  assert.deepEqual(readFileSync(path), Buffer.from(source))
  if (refs) assert.equal(readFileSync(args.at(-1), 'utf8'), refs)
  assert.deepEqual(readdirSync(dir).sort(), [...before, name + '-ready.jsonl'].sort())
  return review.review_sha256
}

try {
  // Split the two producer files without converting numeric nanoseconds to Number.
  const docker = fixture('docker').trim().split('\n')
  const events = docker
    .filter((row) => row.includes('"timeNano"'))
    .join('\n')
    .replace('"ID":', '"Attributes":{"image":"OMIT"},"ID":')
  const known = JSON.parse(docker.find((row) => row.includes('"log"')))
  known.log = '{"level":"info","message":"OMIT"}'
  const unknown = { ...known }
  delete unknown.container_id
  const logs = [known, unknown].map((line) => JSON.stringify(line)).join('\n')
  const cloud = fixture('cloudtrail')
  assert(check(events, 'docker').error)
  assert(check(logs, 'docker').error)
  assert(check(cloud, 'cloudtrail').error)
  const records = cloud
    .trim()
    .split('\n')
    .map((row) => ({ ...JSON.parse(row), requestParameters: { note: 'OMIT' } }))
  const packed = gzipSync(JSON.stringify({ Records: records }, null, 2))
  const otherDigest = exercise('docker', events, { name: 'containers' })
  exercise('docker', logs, { name: 'container-logs', otherDigest })
  exercise('cloudtrail', packed)
  exercise('cloudtrail', packed, {
    name: 'approved',
    refs: JSON.stringify({
      principal_ids: ['AROATEST0000000000001'],
      resource_arns: ['arn:aws:iam::000000000000:role/example'],
    }),
  })
  const firewall = fixture('cloudflare')
  assert(check(firewall, 'cloudflare').error)
  exercise('cloudflare', gzipSync(firewall), { otherDigest })
  verifyCloudflareGuide()
  // Enumerate supported labels across both parsers. This synthetic list
  // does not imply that every product emits every action.
  assert.equal(edgeSources.length, 23)
  assert.equal(edgeActions.length, 19)
  const labels = edgeSources.map((Source, MatchIndex) =>
    JSON.stringify({
      Kind: 'firewall',
      Datetime: '2026-03-10T11:00:00Z',
      RayID: '0123456789abcdef',
      Action: edgeActions[MatchIndex % edgeActions.length],
      Source,
      MatchIndex,
    }),
  )
  exercise('cloudflare', gzipSync(labels.join('\n')), { name: 'firewall-codes', rows: labels.length })
  console.log(
    'Offline CLI and upload preflight passed for separate Docker files, mismatched approvals, both CloudTrail reference modes and 23 Cloudflare products with 19 result codes.',
  )
} finally {
  rmSync(dir, { recursive: true, force: true })
}
