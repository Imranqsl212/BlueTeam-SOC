// File and CLI contract only. No Docker calls or product execution.
import assert from 'node:assert/strict'
import { execFileSync, spawnSync } from 'node:child_process'
import {
  chmodSync,
  linkSync,
  lstatSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  symlinkSync,
  unlinkSync,
  writeFileSync,
} from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'
import {
  approved,
  committedFixtures,
  destination,
  embedded,
  isSource,
  options,
  productSources,
  products,
  saveVerified,
  sha256,
  validateInputs,
  verifyBinary,
} from './inputs.mjs'

function synthetic(name) {
  // ELF identification fields followed by a label, with no runnable code.
  const bytes = Buffer.alloc(128)
  Buffer.from('7f454c46020101', 'hex').copy(bytes)
  bytes.writeUInt16LE(2, 16)
  bytes.writeUInt16LE(183, 18)
  bytes.write(name, 64)
  return bytes
}

function fixture(t) {
  const root = mkdtempSync(join(tmpdir(), 'fleet-fixture-'))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  const directory = join(root, 'local input')
  mkdirSync(directory)
  const binaries = {}
  const expected = {}
  for (const name of products) {
    binaries[name] = synthetic(name)
    expected[name] = sha256(binaries[name])
    writeFileSync(join(directory, name), binaries[name])
  }
  const args = [
    '--from',
    directory,
    '--agent-sha256',
    expected['bluesoc-agent'],
    '--server-sha256',
    expected.bluesoc.toUpperCase(),
    '--endpoint-sha256',
    expected['bluesoc-endpoint'],
  ]
  return { root, directory, binaries, expected, args }
}

test('each mode has one unambiguous local input contract', (t) => {
  const { args, directory, expected } = fixture(t)
  assert.deepEqual(options([]), { context: 'desktop-linux', mode: 'build' })
  assert.deepEqual(options(['default', '--save', 'A03_1']), {
    context: 'default',
    mode: 'save',
    name: 'A03_1',
  })
  assert.deepEqual(options(args), { context: 'desktop-linux', mode: 'from', directory, expected })
  for (const bad of [
    ['--from', directory],
    ['--save'],
    ['--save', '..'],
    ['--save', '../outside'],
    ['--save', 'name', ...args],
    [...args, '--save', 'name'],
    ['remote', ...args],
    args.slice(0, -2),
    [...args.slice(0, -2), '--server-sha256', expected.bluesoc],
    [...args.slice(0, -1), 'bad'],
    ['--save', '/tmp/name'],
  ])
    assert.throws(() => options(bad))
})

test('a private new output contains precisely the three checked byte strings', (t) => {
  const { root, binaries, expected } = fixture(t)
  const out = destination('trial', root)
  const all = { ...binaries, dashboard: synthetic('dashboard'), policy: Buffer.from('not a program') }
  saveVerified('trial', all, expected, root)
  assert.deepEqual(readdirSync(out).sort(), [...products].sort())
  assert.equal(lstatSync(out).mode & 0o777, 0o700)
  for (const name of products) {
    assert.equal(lstatSync(join(out, name)).mode & 0o777, 0o500)
    assert.deepEqual(readFileSync(join(out, name)), binaries[name])
  }
  assert.deepEqual(approved({ directory: out, expected }), binaries)
  assert.throws(() => saveVerified('trial', binaries, expected, root), /already exists/)
  assert.throws(
    () => saveVerified('bad', { ...binaries, bluesoc: synthetic('altered') }, expected, root),
    /mismatch/,
  )
  assert(!lstatSync(destination('bad', root), { throwIfNoEntry: false }))
})

test('the approved snapshot ignores unrelated members and survives later changes', (t) => {
  const { directory, binaries, expected, args } = fixture(t)
  writeFileSync(join(directory, 'dashboard'), 'untrusted helper')
  writeFileSync(join(directory, 'extra.json'), 'unrelated data')
  const selected = approved(options(args))
  writeFileSync(join(directory, 'bluesoc'), synthetic('modified'))
  assert.deepEqual(selected, binaries)
  assert.throws(() => approved(options(args)), /mismatch/)
  const wrong = synthetic('linux-x64')
  wrong.writeUInt16LE(62, 18)
  assert.throws(() => verifyBinary('bluesoc', wrong, sha256(wrong)), /ARM64/)
  for (const name of products)
    assert.throws(() => verifyBinary(name, binaries[name], '0'.repeat(64)), /mismatch/)
  assert.throws(() => verifyBinary('other', binaries.bluesoc, expected.bluesoc))
  const run = spawnSync(process.execPath, ['tests/fleetdirect/run.mjs', ...args], {
    encoding: 'utf8',
    env: { PATH: '' },
  })
  assert.notEqual(run.status, 0)
  assert.match(run.stderr, /SHA-256 mismatch for bluesoc/)
})

test('local links and writable output parents are refused', (t) => {
  const { root, directory, args } = fixture(t)
  const agent = join(directory, 'bluesoc-agent')
  const copy = join(root, 'alias')
  linkSync(agent, copy)
  assert.throws(() => approved(options(args)), /links/)
  unlinkSync(agent)
  symlinkSync(copy, agent)
  assert.throws(() => approved(options(args)), /links/)
  symlinkSync(directory, join(root, '.work'))
  assert.throws(() => destination('trial', root), /Unsafe/)
  assert.throws(() => validateInputs(root, ['.work/bluesoc']), /without links/)
  unlinkSync(join(root, '.work'))
  const base = join(root, '.work', 'fleetdirect')
  mkdirSync(base, { recursive: true })
  chmodSync(base, 0o755)
  assert.throws(() => destination('trial', root), /Unsafe/)
})

test('the source allowlist excludes private data, test packages and stray embedded inputs', () => {
  for (const name of [
    'start.go',
    'main.go',
    'internal/app/api.go',
    'cmd/bluesoc-agent/main.go',
    'endpoint/src/poll.rs',
    'endpoint/src/sub/module.rs',
  ])
    assert(isSource(name))
  for (const name of [
    'start_test.go',
    'internal/app/api_test.go',
    'internal/app/lessons/draft.jsonl',
    'internal/app/lessons/untracked.go',
    'internal/app/lessons/keys.json',
    'internal/app/notes.md',
    'internal/readers/testdata/private.go',
    'tests/fleetdirect/main.go',
    'cmd/other/main.go',
    'endpoint/src/.env',
    'endpoint/src/local.go',
    'internal/tmp/scratch.rs',
    '.work/data.go',
    '../outside.go',
    'telemetry.jsonl',
    'testdata/raw.jsonl',
  ])
    assert(!isSource(name), name)
  const inputs = productSources()
  assert(inputs.includes('start.go') && inputs.includes('endpoint/src/main.rs'))
  assert.deepEqual(
    inputs.filter((p) => !isSource(p)),
    [
      'go.mod',
      'go.sum',
      'endpoint/Cargo.toml',
      'endpoint/Cargo.lock',
      'web/dist/app.js',
      'web/dist/app.css',
      'web/dist/app.js.LEGAL.txt',
      'web/dist/index.html',
    ].sort(),
  )
  const head = execFileSync('git', ['rev-parse', 'HEAD']).toString().trim()
  const data = committedFixtures(head)
  assert.equal(data.length, 7)
  assert.deepEqual(
    data.map(([name]) => name),
    embedded,
  )
  assert(data.every(([, bytes]) => bytes.length > 0))
  for (const name of products)
    execFileSync('git', ['check-ignore', '--quiet', '--', join('.work/fleetdirect/trial', name)])
})
