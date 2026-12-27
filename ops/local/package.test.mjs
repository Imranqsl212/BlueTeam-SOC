import assert from 'node:assert/strict'
import { spawn, spawnSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import {
  chmodSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  utimesSync,
  writeFileSync,
} from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { after, test } from 'node:test'
import { fileURLToPath } from 'node:url'

const repository = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..')
const scratch = mkdtempSync(path.join(os.tmpdir(), 'bluesoc-package-'))
after(() => rmSync(scratch, { recursive: true, force: true }))

const packageFiles = [
  'bin/bluesoc',
  'bin/soc-observe',
  'LICENSE',
  'NOTICE',
  'RUN.md',
  ...['go', 'go-sqlite3', 'lib-pq', 'react', 'react-dom', 'scheduler', 'lucide-react', 'yaml'].map(
    (name) => `third_party/${name}.LICENSE`,
  ),
  'third_party/yaml.NOTICE',
]

function writeSyntheticPackageRoot(root) {
  for (const relative of packageFiles) {
    const target = path.join(root, relative)
    mkdirSync(path.dirname(target), { recursive: true })
    writeFileSync(target, `synthetic ${relative}\n`, { mode: 0o600 })
  }
}

async function holdKernelLock(lock) {
  const child = spawn(
    'python3',
    [
      '-I',
      '-B',
      '-c',
      'import fcntl, os, signal, sys; fd=os.open(sys.argv[1], os.O_RDWR|os.O_CREAT, 0o600); os.fchmod(fd, 0o600); fcntl.flock(fd, fcntl.LOCK_EX); print("ready", flush=True); signal.pause()',
      lock,
    ],
    { stdio: ['ignore', 'pipe', 'pipe'] },
  )
  await new Promise((resolve, reject) => {
    let output = ''
    const timeout = setTimeout(() => reject(new Error('package lock holder timed out')), 5_000)
    child.stdout.on('data', (chunk) => {
      output += chunk.toString('utf8')
      if (output.includes('ready')) {
        clearTimeout(timeout)
        resolve()
      }
    })
    child.once('error', (error) => {
      clearTimeout(timeout)
      reject(error)
    })
    child.once('exit', (code) => {
      if (!output.includes('ready')) {
        clearTimeout(timeout)
        reject(new Error(`package lock holder exited early with ${code}`))
      }
    })
  })
  return child
}

async function stopLockHolder(child) {
  if (child.exitCode === null && child.signalCode === null) child.kill('SIGTERM')
  if (child.exitCode !== null || child.signalCode !== null) return
  await new Promise((resolve) => {
    const timeout = setTimeout(resolve, 5_000)
    child.once('close', () => {
      clearTimeout(timeout)
      resolve()
    })
  })
}

test('a failed tar build cannot truncate the previous candidate', () => {
  const root = mkdtempSync(path.join(scratch, 'failure-'))
  writeSyntheticPackageRoot(root)
  const release = path.join(root, 'release')
  mkdirSync(release, { mode: 0o700 })

  const go = spawnSync('go', ['env', 'GOOS', 'GOARCH'], {
    encoding: 'utf8',
    timeout: 15_000,
  })
  assert.equal(go.status, 0, go.stderr)
  const target = go.stdout.trim().split(/\s+/u).join('-')
  const archive = path.join(release, `blue-soc-lite-${target}.tar.gz`)
  const checksum = archive + '.sha256'
  const knownGood = 'known-good-archive\n'
  const digest = createHash('sha256').update(knownGood).digest('hex')
  writeFileSync(archive, knownGood, { mode: 0o600 })
  writeFileSync(checksum, `${digest}  release/blue-soc-lite-${target}.tar.gz\n`, { mode: 0o600 })

  const fakeBin = path.join(root, 'fake-bin')
  mkdirSync(fakeBin, { mode: 0o700 })
  const fakeTar = path.join(fakeBin, 'tar')
  writeFileSync(fakeTar, '#!/bin/sh\nprintf partial > "$2"\nexit 71\n', { mode: 0o700 })
  chmodSync(fakeTar, 0o700)

  const run = spawnSync(process.execPath, [path.join(repository, 'ops/local/package.mjs')], {
    cwd: root,
    encoding: 'utf8',
    timeout: 15_000,
    maxBuffer: 1024 * 1024,
    env: { ...process.env, PATH: `${fakeBin}${path.delimiter}${process.env.PATH ?? ''}` },
  })
  assert.notEqual(run.status, 0, 'injected tar failure unexpectedly succeeded')
  assert.equal(readFileSync(archive, 'utf8'), 'known-good-archive\n')
  assert.equal(readFileSync(checksum, 'utf8'), `${digest}  release/blue-soc-lite-${target}.tar.gz\n`)
  assert.deepEqual(
    readdirSync(release).filter((name) => name.startsWith('.blue-soc-package-')),
    [],
  )
})

test('a failure between pair replacements restores the previous candidate', () => {
  const root = mkdtempSync(path.join(scratch, 'pair-failure-'))
  writeSyntheticPackageRoot(root)
  const release = path.join(root, 'release')
  mkdirSync(release, { mode: 0o700 })

  const go = spawnSync('go', ['env', 'GOOS', 'GOARCH'], {
    encoding: 'utf8',
    timeout: 15_000,
  })
  assert.equal(go.status, 0, go.stderr)
  const target = go.stdout.trim().split(/\s+/u).join('-')
  const archive = path.join(release, `blue-soc-lite-${target}.tar.gz`)
  const checksum = archive + '.sha256'
  const knownGood = 'known-good-archive\n'
  const digest = createHash('sha256').update(knownGood).digest('hex')
  writeFileSync(archive, knownGood, { mode: 0o600 })
  writeFileSync(checksum, `${digest}  release/blue-soc-lite-${target}.tar.gz\n`, { mode: 0o600 })

  const run = spawnSync(process.execPath, [path.join(repository, 'ops/local/package.mjs')], {
    cwd: root,
    encoding: 'utf8',
    timeout: 15_000,
    maxBuffer: 1024 * 1024,
    env: { ...process.env, BLUESOC_TEST_FAIL_AFTER_ARCHIVE_REPLACE: '1' },
  })
  assert.notEqual(run.status, 0, 'injected pair replacement failure unexpectedly succeeded')
  assert.equal(readFileSync(archive, 'utf8'), 'known-good-archive\n')
  assert.equal(readFileSync(checksum, 'utf8'), `${digest}  release/blue-soc-lite-${target}.tar.gz\n`)
  assert.deepEqual(
    readdirSync(release).filter((name) => name.startsWith('.blue-soc-package-')),
    [],
  )
})

test('a later run recovers an interrupted pair from the preserved candidate', () => {
  const root = mkdtempSync(path.join(scratch, 'recovery-'))
  writeSyntheticPackageRoot(root)
  const release = path.join(root, 'release')
  mkdirSync(release, { mode: 0o700 })

  const go = spawnSync('go', ['env', 'GOOS', 'GOARCH'], {
    encoding: 'utf8',
    timeout: 15_000,
  })
  assert.equal(go.status, 0, go.stderr)
  const target = go.stdout.trim().split(/\s+/u).join('-')
  const relativeArchive = `release/blue-soc-lite-${target}.tar.gz`
  const archive = path.join(root, relativeArchive)
  const checksum = archive + '.sha256'
  const knownGood = 'preserved-known-good-archive\n'
  const digest = createHash('sha256').update(knownGood).digest('hex')
  const checksumText = `${digest}  ${relativeArchive}\n`
  const previous = path.join(release, `.blue-soc-previous-${target}-${digest}`)
  mkdirSync(previous, { mode: 0o700 })
  writeFileSync(path.join(previous, path.basename(archive)), knownGood, { mode: 0o600 })
  writeFileSync(path.join(previous, path.basename(checksum)), checksumText, { mode: 0o600 })
  writeFileSync(archive, 'interrupted-new-archive\n', { mode: 0o600 })
  writeFileSync(checksum, checksumText, { mode: 0o600 })

  const fakeBin = path.join(root, 'fake-bin')
  mkdirSync(fakeBin, { mode: 0o700 })
  const fakeTar = path.join(fakeBin, 'tar')
  writeFileSync(fakeTar, '#!/bin/sh\nexit 72\n', { mode: 0o700 })
  chmodSync(fakeTar, 0o700)
  const run = spawnSync(process.execPath, [path.join(repository, 'ops/local/package.mjs')], {
    cwd: root,
    encoding: 'utf8',
    timeout: 15_000,
    maxBuffer: 1024 * 1024,
    env: { ...process.env, PATH: `${fakeBin}${path.delimiter}${process.env.PATH ?? ''}` },
  })
  assert.notEqual(run.status, 0, 'injected post-recovery tar failure unexpectedly succeeded')
  assert.equal(readFileSync(archive, 'utf8'), knownGood)
  assert.equal(readFileSync(checksum, 'utf8'), checksumText)
})

test('the first build discards an unverifiable interrupted pair and rebuilds it', () => {
  const root = mkdtempSync(path.join(scratch, 'first-interrupted-'))
  writeSyntheticPackageRoot(root)
  const release = path.join(root, 'release')
  mkdirSync(release, { mode: 0o700 })
  const go = spawnSync('go', ['env', 'GOOS', 'GOARCH'], {
    encoding: 'utf8',
    timeout: 15_000,
  })
  assert.equal(go.status, 0, go.stderr)
  const target = go.stdout.trim().split(/\s+/u).join('-')
  const relativeArchive = `release/blue-soc-lite-${target}.tar.gz`
  const archive = path.join(root, relativeArchive)
  writeFileSync(archive, 'unverifiable first-build archive\n', { mode: 0o600 })

  const run = spawnSync(process.execPath, [path.join(repository, 'ops/local/package.mjs')], {
    cwd: root,
    encoding: 'utf8',
    timeout: 15_000,
    maxBuffer: 1024 * 1024,
  })
  assert.equal(run.status, 0, run.stderr)
  const bytes = readFileSync(archive)
  const digest = createHash('sha256').update(bytes).digest('hex')
  assert.equal(readFileSync(archive + '.sha256', 'utf8'), `${digest}  ${relativeArchive}\n`)
})

test('an active package lock rejects a concurrent build', async () => {
  const root = mkdtempSync(path.join(scratch, 'locked-'))
  writeSyntheticPackageRoot(root)
  const release = path.join(root, 'release')
  mkdirSync(release, { mode: 0o700 })
  const holder = await holdKernelLock(path.join(release, '.blue-soc-package.lock'))
  try {
    const run = spawnSync(process.execPath, [path.join(repository, 'ops/local/package.mjs')], {
      cwd: root,
      encoding: 'utf8',
      timeout: 15_000,
      maxBuffer: 1024 * 1024,
    })
    assert.notEqual(run.status, 0)
    assert.match(run.stderr, /already running/u)
  } finally {
    await stopLockHolder(holder)
  }
})

test('an unlocked partial package lock is safely reused after a crash', () => {
  const root = mkdtempSync(path.join(scratch, 'initializing-lock-'))
  writeSyntheticPackageRoot(root)
  const release = path.join(root, 'release')
  mkdirSync(release, { mode: 0o700 })
  const lock = path.join(release, '.blue-soc-package.lock')
  writeFileSync(lock, '', { mode: 0o600 })
  const run = spawnSync(process.execPath, [path.join(repository, 'ops/local/package.mjs')], {
    cwd: root,
    encoding: 'utf8',
    timeout: 15_000,
    maxBuffer: 1024 * 1024,
  })
  assert.equal(run.status, 0, run.stderr)
  assert.match(readFileSync(lock, 'utf8'), /^[0-9]+\n$/u)
})

test('recovery prefers the durable latest marker over backup timestamps', () => {
  const root = mkdtempSync(path.join(scratch, 'latest-marker-'))
  writeSyntheticPackageRoot(root)
  const release = path.join(root, 'release')
  mkdirSync(release, { mode: 0o700 })
  const go = spawnSync('go', ['env', 'GOOS', 'GOARCH'], {
    encoding: 'utf8',
    timeout: 15_000,
  })
  assert.equal(go.status, 0, go.stderr)
  const target = go.stdout.trim().split(/\s+/u).join('-')
  const relativeArchive = `release/blue-soc-lite-${target}.tar.gz`
  const archive = path.join(root, relativeArchive)
  const checksum = archive + '.sha256'
  const writePrevious = (bytes) => {
    const digest = createHash('sha256').update(bytes).digest('hex')
    const directory = path.join(release, `.blue-soc-previous-${target}-${digest}`)
    mkdirSync(directory, { mode: 0o700 })
    writeFileSync(path.join(directory, path.basename(archive)), bytes, { mode: 0o600 })
    writeFileSync(path.join(directory, path.basename(checksum)), `${digest}  ${relativeArchive}\n`, {
      mode: 0o600,
    })
    return { digest, directory }
  }
  const expected = writePrevious('latest-logical-candidate\n')
  const newerByTime = writePrevious('newer-mtime-but-not-latest\n')
  const future = new Date(Date.now() + 60_000)
  utimesSync(newerByTime.directory, future, future)
  writeFileSync(path.join(release, `.blue-soc-previous-${target}-latest`), `${expected.digest}\n`, {
    mode: 0o600,
  })
  writeFileSync(archive, 'interrupted-current\n', { mode: 0o600 })
  writeFileSync(checksum, `${expected.digest}  ${relativeArchive}\n`, { mode: 0o600 })

  const fakeBin = path.join(root, 'fake-bin')
  mkdirSync(fakeBin, { mode: 0o700 })
  const fakeTar = path.join(fakeBin, 'tar')
  writeFileSync(fakeTar, '#!/bin/sh\nexit 73\n', { mode: 0o700 })
  chmodSync(fakeTar, 0o700)
  const run = spawnSync(process.execPath, [path.join(repository, 'ops/local/package.mjs')], {
    cwd: root,
    encoding: 'utf8',
    timeout: 15_000,
    maxBuffer: 1024 * 1024,
    env: { ...process.env, PATH: `${fakeBin}${path.delimiter}${process.env.PATH ?? ''}` },
  })
  assert.notEqual(run.status, 0, 'injected post-recovery tar failure unexpectedly succeeded')
  assert.equal(readFileSync(archive, 'utf8'), 'latest-logical-candidate\n')
  assert.equal(readFileSync(checksum, 'utf8'), `${expected.digest}  ${relativeArchive}\n`)
})

test('two builds omit account names, host IDs, local timestamps and extended headers', () => {
  const root = mkdtempSync(path.join(scratch, 'portable-'))
  writeSyntheticPackageRoot(root)
  function build() {
    const env = { ...process.env }
    delete env.BLUE_SOC_PACKAGE_REVISION
    const run = spawnSync(process.execPath, [path.join(repository, 'ops/local/package.mjs')], {
      cwd: root,
      env,
      encoding: 'utf8',
      timeout: 15_000,
    })
    assert.equal(run.status, 0, run.stderr)
    const dist = path.join(root, 'release')
    const files = readdirSync(dist).filter((name) => name.endsWith('.tar.gz'))
    assert.equal(files.length, 1)
    return path.join(dist, files[0])
  }
  const archive = build()
  const inspect = spawnSync(
    'python3',
    [
      '-I',
      '-B',
      '-c',
      `import sys,tarfile
with tarfile.open(sys.argv[1]) as t:
    assert t.getnames() == sys.argv[2:]
    for member in t:
        assert member.isfile() and not member.pax_headers
        assert (member.uid, member.gid, member.uname, member.gname, member.mtime) == (0,0,'','',0)
        assert member.mode == (0o755 if member.name.startswith('bin/') else 0o644)
        assert t.extractfile(member).read() == open(member.name,'rb').read()`,
      archive,
      ...packageFiles,
    ],
    { cwd: root, encoding: 'utf8', timeout: 15_000 },
  )
  assert.equal(inspect.status, 0, 'archive metadata or contents differ from the portable format')
  const before = readFileSync(archive)
  utimesSync(path.join(root, 'RUN.md'), 946684800, 946684800)
  assert.deepEqual(readFileSync(build()), before)
})

test('a package cannot claim an unverified source revision', () => {
  const root = mkdtempSync(path.join(scratch, 'unverified-'))
  writeSyntheticPackageRoot(root)
  const r = spawnSync(process.execPath, [path.join(repository, 'ops/local/package.mjs')], {
    cwd: root,
    env: { ...process.env, BLUE_SOC_PACKAGE_REVISION: 'a'.repeat(40) },
    encoding: 'utf8',
    timeout: 15_000,
  })
  assert.notEqual(r.status, 0)
})
test('host paths in either executable abort publication without changing a previous pair', () => {
  const root = mkdtempSync(path.join(scratch, 'private-path-'))
  writeSyntheticPackageRoot(root)
  const env = { ...process.env }
  delete env.BLUE_SOC_PACKAGE_REVISION
  const build = () =>
    spawnSync(process.execPath, [path.join(repository, 'ops/local/package.mjs')], {
      cwd: root,
      env,
      encoding: 'utf8',
      timeout: 15_000,
    })
  assert.equal(build().status, 0)
  const dist = path.join(root, 'release')
  const pairs = readdirSync(dist)
    .filter((n) => n.endsWith('.tar.gz') || n.endsWith('.sha256'))
    .map((n) => path.join(dist, n))
  assert.equal(pairs.length, 2)
  const contents = pairs.map((file) => readFileSync(file))
  for (const [exe, prefix] of [
    ['bluesoc', '/' + 'Us' + 'ers/'],
    ['soc-observe', '/private/' + 'tmp/'],
    ['bluesoc', 'C:' + '\\Users' + '\\'],
    ['soc-observe', root + path.sep],
  ]) {
    const file = path.join(root, 'bin', exe)
    const previous = readFileSync(file)
    // Crossing a streaming comparison boundary must still block the package.
    writeFileSync(
      file,
      Buffer.concat([Buffer.alloc(1048573), Buffer.from(prefix + 'synthetic-builder/cc.c')]),
    )
    const failure = build()
    assert.notEqual(failure.status, 0)
    assert.match(failure.stderr, /Host path in packaged executable/)
    assert.ok(!failure.stderr.includes('synthetic-builder'))
    writeFileSync(file, previous)
    assert.deepEqual(
      pairs.map((name) => readFileSync(name)),
      contents,
    )
    assert.equal(readdirSync(dist).filter((n) => n.startsWith('.blue-soc-package-')).length, 0)
  }
})
