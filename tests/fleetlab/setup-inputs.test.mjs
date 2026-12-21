// Inert bytes only. Never execute a setup program or open a Docker connection.
import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import {
  linkSync,
  mkdtempSync,
  rmSync,
  symlinkSync,
  truncateSync,
  unlinkSync,
  writeFileSync,
} from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'
import { pinnedInstaller } from './linux.mjs'

const hash = (data) => createHash('sha256').update(data).digest('hex')

function fixture(t, arch = 'amd64') {
  const root = mkdtempSync(join(tmpdir(), 'fleet-setup-input-'))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  const path = join(root, 'synthetic setup')
  // ELF64 identification and machine fields, no program headers or code.
  const setup = Buffer.alloc(128)
  Buffer.from('7f454c46020101', 'hex').copy(setup)
  setup.writeUInt16LE(arch === 'amd64' ? 2 : 3, 16)
  setup.writeUInt16LE(arch === 'amd64' ? 62 : 183, 18)
  setup.writeUInt32LE(1, 20)
  setup.writeUInt16LE(64, 52)
  setup.write('inert installer fixture', 64)
  writeFileSync(path, setup, { mode: 0o600, flag: 'wx' })
  const transport = hash('synthetic transport ' + arch)
  const companion = hash('synthetic companion ' + arch)
  const args = Object.freeze(['--linux-setup', arch, path, hash(setup), transport, companion])
  return { root, path, setup, args, transport, companion }
}

for (const arch of ['amd64', 'arm64']) {
  test('selects the exact setup bytes and both payload pins for ' + arch, (t) => {
    const { setup, args, transport, companion } = fixture(t, arch)
    assert.deepEqual(pinnedInstaller(args), { setup, arch, transport, companion })
    assert.throws(() => pinnedInstaller(args.with(1, arch === 'amd64' ? 'arm64' : 'amd64')))
  })
}

test('rejects ambiguous flags, unsupported architectures and wrong argument counts', (t) => {
  const { args } = fixture(t)
  for (const invalid of [
    ...args.map((_, i) => args.slice(0, i)),
    [...args, '--smoke'],
    args.with(0, '--linux-amd64'),
    args.with(0, '--from'),
    ...['', 'AMD64', 'x86_64', 'aarch64', '386', 'linux-amd64'].map((arch) => args.with(1, arch)),
  ])
    assert.throws(() => pinnedInstaller(invalid))
})

test('all three pins require exactly 64 lowercase hexadecimal digits', (t) => {
  const { args } = fixture(t)
  for (const index of [3, 4, 5]) {
    const pin = args[index]
    for (const invalid of [
      '',
      pin.slice(1),
      pin + '0',
      pin.toUpperCase(),
      'g' + pin.slice(1),
      ' ' + pin,
      pin + '\n',
      'sha256:' + pin,
    ])
      assert.throws(() => pinnedInstaller(args.with(index, invalid)))
  }
  assert.throws(() => pinnedInstaller(args.with(3, args[4])))
})

test('a matching digest cannot authorize an invalid ELF header or CPU', (t) => {
  const { path, setup, args } = fixture(t)
  for (const [offset, value] of [
    [0, 0],
    [3, 0],
    [4, 1],
    [5, 2],
    [16, 1],
    [17, 1],
    [18, 40],
    [19, 1],
    [20, 0],
    [23, 1],
  ]) {
    const changed = Buffer.from(setup)
    changed[offset] = value
    writeFileSync(path, changed)
    assert.throws(() => pinnedInstaller(args.with(3, hash(changed))), 'ELF byte ' + offset)
  }
})

test('rejects truncation, incomplete ELF headers with fresh digests and oversized files', (t) => {
  const { path, setup, args } = fixture(t)
  for (const length of [127, 64, 63, 24, 20, 19, 5, 3, 0]) {
    truncateSync(path, length)
    assert.throws(() => pinnedInstaller(args))
    const repinned = args.with(3, hash(setup.subarray(0, length)))
    if (length < 64) assert.throws(() => pinnedInstaller(repinned))
    else assert.deepEqual(pinnedInstaller(repinned).setup, setup.subarray(0, length))
  }
  // Sparse length only. The reader must refuse it before allocating a buffer.
  truncateSync(path, (96 << 20) + 1)
  assert.throws(() => pinnedInstaller(args), /bounded regular file/)
})

test('rejects directories, missing names and hard links even when the bytes match', (t) => {
  const { root, path, args } = fixture(t)
  const other = join(root, 'other')
  assert.throws(() => pinnedInstaller(args.with(2, root)), /regular file/)
  assert.throws(() => pinnedInstaller(args.with(2, other)), { code: 'ENOENT' })
  linkSync(path, other)
  assert.throws(() => pinnedInstaller(args), /links/)
  assert.throws(() => pinnedInstaller(args.with(2, other)), /links/)
})

test('rejects a symlink to a correctly pinned installer and a dangling symlink', (t) => {
  const { root, path, args } = fixture(t)
  const alias = join(root, 'alias')
  try {
    symlinkSync(path, alias, 'file')
  } catch (err) {
    if (process.platform === 'win32' && err.code === 'EPERM')
      return t.skip('Symlink privilege unavailable')
    throw err
  }
  assert.throws(() => pinnedInstaller(args.with(2, alias)), /links/)
  unlinkSync(path)
  assert.throws(() => pinnedInstaller(args.with(2, alias)), /links/)
})

test('snapshots remain independent after a file is changed, replaced or removed', (t) => {
  const { path, setup, args } = fixture(t)
  const first = pinnedInstaller(args)
  const changed = Buffer.from(setup)
  changed[80] ^= 1
  writeFileSync(path, changed)
  assert.throws(() => pinnedInstaller(args))
  assert.deepEqual(first.setup, setup)
  unlinkSync(path)
  writeFileSync(path, changed, { flag: 'wx', mode: 0o600 })
  const second = pinnedInstaller(args.with(3, hash(changed)))
  unlinkSync(path)
  assert.deepEqual(second.setup, changed)
  assert.deepEqual(first.setup, setup)
  assert.equal(hash(first.setup), args[3])
})
