// Keep the approved product bytes separate from the local dashboard helper.
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import {
  closeSync,
  constants,
  fstatSync,
  fsyncSync,
  lstatSync,
  mkdirSync,
  openSync,
  readSync,
  readdirSync,
  realpathSync,
  rmdirSync,
  unlinkSync,
  writeFileSync,
} from 'node:fs'
import { join, resolve } from 'node:path'

export const products = Object.freeze(['bluesoc', 'bluesoc-agent', 'bluesoc-endpoint'])
const flags = ['--server-sha256', '--agent-sha256', '--endpoint-sha256']
const digest = /^[0-9a-f]{64}$/i
const label = /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/
export const sha256 = (bytes) => createHash('sha256').update(bytes).digest('hex')

export function options(argv) {
  const args = [...argv]
  const context = ['desktop-linux', 'default'].includes(args[0]) ? args.shift() : 'desktop-linux'
  if (!args.length) return { context, mode: 'build' }
  if (args[0] === '--save') {
    assert(args.length === 2 && label.test(args[1]), 'Use --save NAME with a new simple name')
    return { context, mode: 'save', name: args[1] }
  }
  assert(
    args.shift() === '--from' && args.length === 7,
    'Use --from DIR --server-sha256 HEX --agent-sha256 HEX --endpoint-sha256 HEX',
  )
  const directory = args.shift()
  assert(directory && !directory.startsWith('-'), 'Provide a local directory of approved files')
  const expected = {}
  while (args.length) {
    const product = products[flags.indexOf(args.shift())]
    const value = args.shift()
    assert(product && !expected[product] && digest.test(value), 'Provide three distinct digest flags')
    expected[product] = value.toLowerCase()
  }
  return { context, mode: 'from', directory, expected }
}

// Snapshot the exact bytes once. No path is re-opened between digest approval
// and the pipe into Docker, even if the extracted directory changes.
export function snapshot(file, limit = 96 << 20) {
  const info = lstatSync(file)
  assert(
    info.isFile() && info.nlink === 1 && info.size > 0 && info.size <= limit,
    'Expected a bounded regular file without links',
  )
  const fd = openSync(file, constants.O_RDONLY | constants.O_NOFOLLOW | constants.O_NONBLOCK)
  try {
    const current = fstatSync(fd)
    assert(
      current.dev === info.dev && current.ino === info.ino && current.size === info.size,
      'Build input changed during selection',
    )
    const bytes = Buffer.alloc(info.size)
    for (let offset = 0; offset < info.size; ) {
      const n = readSync(fd, bytes, offset, info.size - offset)
      assert(n > 0, 'Truncated build input')
      offset += n
    }
    assert.equal(fstatSync(fd).size, info.size, 'Build input changed during verification')
    return bytes
  } finally {
    closeSync(fd)
  }
}

export function verifyBinary(name, bytes, expected) {
  assert(products.includes(name) || name === 'dashboard')
  assert(Buffer.isBuffer(bytes) && bytes.length >= 64 && bytes.length <= 96 << 20)
  assert(digest.test(expected) && sha256(bytes) === expected, 'SHA-256 mismatch for ' + name)
  assert(
    bytes.subarray(0, 7).equals(Buffer.from('7f454c46020101', 'hex')) &&
      [0, 3].includes(bytes[7]) &&
      [2, 3].includes(bytes.readUInt16LE(16)) &&
      bytes.readUInt16LE(18) === 183,
    'Expected Linux ARM64 ELF for ' + name,
  )
}

export function approved({ directory, expected }) {
  const folder = resolve(directory)
  assert(lstatSync(folder).isDirectory(), 'Expected a local directory without links')
  const real = realpathSync.native(folder)
  return Object.fromEntries(
    products.map((name) => {
      const data = snapshot(join(real, name))
      verifyBinary(name, data, expected[name])
      return [name, data]
    }),
  )
}

export function destination(name, root = '.') {
  assert(label.test(name), 'Invalid directory name')
  const work = join(root, '.work')
  const base = join(work, 'fleetdirect')
  const dir = join(base, name)
  for (const path of [work, base]) {
    const info = lstatSync(path, { throwIfNoEntry: false })
    if (info) {
      assert(
        info.isDirectory() &&
          info.uid === process.getuid() &&
          !(info.mode & (path === work ? 0o022 : 0o077)),
        'Unsafe output parent',
      )
    }
  }
  assert(!lstatSync(dir, { throwIfNoEntry: false }), 'Output already exists. Choose a fresh name')
  return dir
}

export function saveVerified(name, binaries, expected, root = '.') {
  for (const file of products) verifyBinary(file, binaries[file], expected[file])
  const dir = destination(name, root)
  mkdirSync(join(root, '.work', 'fleetdirect'), { recursive: true, mode: 0o700 })
  destination(name, root)
  mkdirSync(dir, { mode: 0o700 })
  const created = []
  try {
    for (const file of products) {
      const path = join(dir, file)
      const fd = openSync(path, 'wx', 0o500)
      created.push(path)
      try {
        writeFileSync(fd, binaries[file])
        fsyncSync(fd)
      } finally {
        closeSync(fd)
      }
      verifyBinary(file, snapshot(path), expected[file])
    }
  } catch (err) {
    for (const path of created) unlinkSync(path)
    rmdirSync(dir)
    throw err
  }
}

// These are the only non-source embedded fixtures. Read their committed bytes,
// even when a local developer has other or modified files in these directories.
export const embedded = Object.freeze([
  'internal/app/lessons/authentication.jsonl',
  'internal/app/lessons/keys.json',
  'internal/app/lessons/maintenance.jsonl',
  'internal/app/lessons/questions.json',
  'testdata/third-export/events.jsonl',
  'testdata/third-export/rule-a.yml',
  'testdata/third-export/rule-b.yml',
])

export function committedFixtures(revision) {
  assert(/^[a-f0-9]{40,64}$/.test(revision))
  return embedded.map((name) => [
    name,
    execFileSync('git', ['cat-file', 'blob', revision + ':' + name], {
      maxBuffer: 2 << 20,
      env: { ...process.env, GIT_NO_LAZY_FETCH: '1' },
    }),
  ])
}

export function isSource(path) {
  if (
    path.includes('/testdata/') ||
    path.startsWith('internal/app/lessons/') ||
    path.endsWith('_test.go')
  )
    return false
  return (
    /^(?:internal\/(?:[a-zA-Z0-9_-]+\/)+|cmd\/bluesoc-agent\/)?[a-zA-Z0-9][a-zA-Z0-9_-]*\.go$/.test(
      path,
    ) || /^endpoint\/src\/(?:[a-zA-Z0-9_-]+\/)*[a-zA-Z0-9_][a-zA-Z0-9_-]*\.rs$/.test(path)
  )
}

export function productSources() {
  const source = execFileSync('git', [
    'ls-files',
    '-z',
    '--cached',
    '--others',
    '--exclude-standard',
    '--',
    'internal',
    'cmd/bluesoc-agent',
    'endpoint/src',
  ])
    .toString()
    .split('\0')
    .filter(isSource)
  return [
    ...source,
    ...readdirSync('.').filter(isSource),
    'go.mod',
    'go.sum',
    'endpoint/Cargo.toml',
    'endpoint/Cargo.lock',
    'web/dist/index.html',
    'web/dist/app.js',
    'web/dist/app.css',
    'web/dist/app.js.LEGAL.txt',
  ].sort()
}

export function validateInputs(dir, names) {
  const base = realpathSync.native(dir)
  for (const name of names) {
    assert(/^[a-zA-Z0-9_.@/-]+$/.test(name) && !name.includes('..') && !name.startsWith('/'))
    const info = lstatSync(join(dir, name))
    assert(
      info.isFile() && info.nlink === 1 && realpathSync.native(join(dir, name)) === join(base, name),
      'Expected regular build input without links',
    )
  }
}
