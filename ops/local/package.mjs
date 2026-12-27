// Package only the two executables, usage guide and attribution files.
import { createHash, randomBytes } from 'node:crypto'
import { execFileSync, spawn } from 'node:child_process'
import {
  copyFileSync,
  closeSync,
  existsSync,
  fsyncSync,
  lstatSync,
  mkdirSync,
  mkdtempSync,
  openSync,
  readFileSync,
  readdirSync,
  renameSync,
  rmSync,
  writeFileSync,
} from 'node:fs'
import path from 'node:path'
import assert from 'node:assert/strict'
const target = execFileSync('go', ['env', 'GOOS', 'GOARCH'], { encoding: 'utf8' })
  .trim()
  .split(/\s+/)
  .join('-')
const files = [
  'bin/bluesoc',
  'bin/soc-observe',
  'LICENSE',
  'NOTICE',
  'RUN.md',
  ...['go', 'go-sqlite3', 'lib-pq', 'react', 'react-dom', 'scheduler', 'lucide-react', 'yaml'].map(
    (n) => 'third_party/' + n + '.LICENSE',
  ),
  'third_party/yaml.NOTICE',
]
for (const path of files) assert(lstatSync(path).isFile() && lstatSync(path).size > 0, path)
const archive = 'release/blue-soc-lite-' + target + '.tar.gz'
mkdirSync('release', { recursive: true })
assert(lstatSync('release').isDirectory() && !lstatSync('release').isSymbolicLink(), 'release')
const checksumPath = archive + '.sha256'
const latestPreviousPath = path.join('release', `.blue-soc-previous-${target}-latest`)
const PACKAGE_LOCK_SCRIPT = String.raw`
import fcntl
import os
import stat
import sys

lock_path = sys.argv[1]
flags = os.O_RDWR | os.O_CREAT
if hasattr(os, "O_NOFOLLOW"):
    flags |= os.O_NOFOLLOW
descriptor = os.open(lock_path, flags, 0o600)
try:
    metadata = os.fstat(descriptor)
    if (
        not stat.S_ISREG(metadata.st_mode)
        or metadata.st_nlink != 1
        or metadata.st_uid != os.getuid()
        or metadata.st_mode & 0o077
    ):
        raise RuntimeError("package lock must be one private ordinary file")
    try:
        fcntl.flock(descriptor, fcntl.LOCK_EX | fcntl.LOCK_NB)
    except BlockingIOError:
        raise RuntimeError("package build already running")
    os.ftruncate(descriptor, 0)
    os.write(descriptor, f"{os.getpid()}\n".encode("ascii"))
    os.fsync(descriptor)
    print("READY", flush=True)
    sys.stdin.buffer.read()
finally:
    os.close(descriptor)
`

function syncPath(candidate, allowUnsupported = false) {
  let descriptor
  try {
    descriptor = openSync(candidate, 'r')
    fsyncSync(descriptor)
  } catch (error) {
    if (!allowUnsupported || !['EINVAL', 'ENOTSUP', 'EBADF', 'EISDIR'].includes(error.code)) throw error
  } finally {
    if (descriptor !== undefined) closeSync(descriptor)
  }
}

async function acquirePackageLock() {
  const lock = path.join('release', '.blue-soc-package.lock')
  const child = spawn('python3', ['-I', '-B', '-c', PACKAGE_LOCK_SCRIPT, lock], {
    stdio: ['pipe', 'pipe', 'pipe'],
  })
  let stdout = ''
  let stderr = ''
  await new Promise((resolve, reject) => {
    let settled = false
    let timeout
    const finish = (callback, value) => {
      if (settled) return
      settled = true
      clearTimeout(timeout)
      callback(value)
    }
    timeout = setTimeout(() => {
      child.kill('SIGKILL')
      finish(reject, new Error('package lock helper timed out'))
    }, 10_000)
    child.stdout.on('data', (chunk) => {
      stdout = (stdout + chunk.toString('utf8')).slice(0, 4096)
      if (stdout.includes('READY\n')) finish(resolve)
    })
    child.stderr.on('data', (chunk) => {
      stderr = (stderr + chunk.toString('utf8')).slice(0, 4096)
    })
    child.once('error', (error) => finish(reject, error))
    child.once('exit', (code) => {
      if (!stdout.includes('READY\n')) {
        finish(reject, new Error(stderr.trim() || `package lock helper exited ${code}`))
      }
    })
  })
  syncPath('release', true)
  return async () => {
    if (child.exitCode === null && child.signalCode === null) child.stdin.end()
    await new Promise((resolve, reject) => {
      if (child.exitCode !== null) {
        if (child.exitCode === 0) resolve()
        else reject(new Error(`package lock helper exited ${child.exitCode}`))
        return
      }
      if (child.signalCode !== null) {
        reject(new Error(`package lock helper exited on ${child.signalCode}`))
        return
      }
      const timeout = setTimeout(() => {
        child.kill('SIGKILL')
        reject(new Error('package lock helper did not exit'))
      }, 10_000)
      child.once('close', (code) => {
        clearTimeout(timeout)
        if (code === 0) resolve()
        else reject(new Error(`package lock helper exited ${code}`))
      })
    })
  }
}

function validatePair(candidateArchive, candidateChecksum) {
  for (const candidate of [candidateArchive, candidateChecksum]) {
    const metadata = lstatSync(candidate)
    assert(
      metadata.isFile() && !metadata.isSymbolicLink() && metadata.nlink === 1 && metadata.size > 0,
      `package member must be one nonempty ordinary file: ${candidate}`,
    )
  }
  const digest = createHash('sha256').update(readFileSync(candidateArchive)).digest('hex')
  assert.equal(
    readFileSync(candidateChecksum, 'ascii'),
    `${digest}  ${archive}\n`,
    `package checksum does not match ${candidateArchive}`,
  )
  return digest
}

function readLatestPrevious() {
  const metadata = lstatSync(latestPreviousPath, { throwIfNoEntry: false })
  if (metadata === undefined) return undefined
  assert(
    metadata.isFile() && !metadata.isSymbolicLink() && metadata.nlink === 1,
    'latest previous package marker must be one ordinary file',
  )
  const marker = readFileSync(latestPreviousPath, 'ascii')
  assert.match(marker, /^[0-9a-f]{64}\n$/u, 'latest previous package marker is invalid')
  return marker.slice(0, -1)
}

function writeLatestPrevious(digest) {
  const existing = lstatSync(latestPreviousPath, { throwIfNoEntry: false })
  if (existing !== undefined) {
    assert(
      existing.isFile() && !existing.isSymbolicLink() && existing.nlink === 1,
      'latest previous package marker must be one ordinary file',
    )
  }
  const temporary = path.join(
    'release',
    `.blue-soc-previous-${target}-latest-${process.pid}-${randomBytes(8).toString('hex')}.tmp`,
  )
  let descriptor
  try {
    descriptor = openSync(temporary, 'wx', 0o600)
    writeFileSync(descriptor, `${digest}\n`, 'ascii')
    fsyncSync(descriptor)
    closeSync(descriptor)
    descriptor = undefined
    renameSync(temporary, latestPreviousPath)
    syncPath('release', true)
  } finally {
    if (descriptor !== undefined) closeSync(descriptor)
    if (existsSync(temporary)) rmSync(temporary, { force: true })
  }
}

function recoverInterruptedPair() {
  const hasArchive = existsSync(archive)
  const hasChecksum = existsSync(checksumPath)
  if (!hasArchive && !hasChecksum) return
  try {
    assert.equal(hasArchive, hasChecksum, 'current package pair is incomplete')
    validatePair(archive, checksumPath)
    return
  } catch (currentError) {
    const prefix = `.blue-soc-previous-${target}-`
    let candidates = readdirSync('release', { withFileTypes: true })
      .filter(
        (entry) =>
          entry.isDirectory() &&
          entry.name.startsWith(prefix) &&
          /^[0-9a-f]{64}$/u.test(entry.name.slice(prefix.length)),
      )
      .map((entry) => path.join('release', entry.name))
      .toSorted((left, right) => {
        const modified = lstatSync(right).mtimeMs - lstatSync(left).mtimeMs
        return modified || right.localeCompare(left)
      })
    const latestDigest = readLatestPrevious()
    if (latestDigest !== undefined) {
      const latestDirectory = path.join('release', `${prefix}${latestDigest}`)
      candidates = [latestDirectory, ...candidates.filter((entry) => entry !== latestDirectory)]
    }
    for (const directory of candidates) {
      const previousArchive = path.join(directory, path.basename(archive))
      const previousChecksum = previousArchive + '.sha256'
      try {
        validatePair(previousArchive, previousChecksum)
        rmSync(archive, { force: true })
        rmSync(checksumPath, { force: true })
        copyFileSync(previousArchive, archive)
        copyFileSync(previousChecksum, checksumPath)
        syncPath(archive)
        syncPath(checksumPath)
        syncPath('release', true)
        validatePair(archive, checksumPath)
        return
      } catch {
        // Try the next independently validated previous candidate.
      }
    }
    // No verified candidate exists yet (for example, the first build was
    // killed after its archive rename). Discard only the explicit generated
    // pair and rebuild it below.
    rmSync(archive, { force: true })
    rmSync(checksumPath, { force: true })
    syncPath('release', true)
    if (existsSync(archive) || existsSync(checksumPath)) throw currentError
    return
  }
}

function preservePreviousPair(digest) {
  const directory = path.join('release', `.blue-soc-previous-${target}-${digest}`)
  const previousArchive = path.join(directory, path.basename(archive))
  const previousChecksum = previousArchive + '.sha256'
  if (existsSync(directory)) {
    const directoryMetadata = lstatSync(directory)
    assert(
      directoryMetadata.isDirectory() && !directoryMetadata.isSymbolicLink(),
      'previous package directory must be one ordinary directory',
    )
    assert.equal(
      validatePair(previousArchive, previousChecksum),
      digest,
      'preserved package digest changed',
    )
    writeLatestPrevious(digest)
    return
  }
  const staging = mkdtempSync(path.join('release', `.blue-soc-previous-${target}-stage-${digest}-`))
  try {
    const stagedArchive = path.join(staging, path.basename(archive))
    const stagedChecksum = stagedArchive + '.sha256'
    copyFileSync(archive, stagedArchive)
    copyFileSync(checksumPath, stagedChecksum)
    assert.equal(validatePair(stagedArchive, stagedChecksum), digest, 'preserved package digest changed')
    syncPath(stagedArchive)
    syncPath(stagedChecksum)
    syncPath(staging, true)
    renameSync(staging, directory)
    syncPath('release', true)
    writeLatestPrevious(digest)
  } finally {
    if (existsSync(staging)) rmSync(staging, { recursive: true, force: true })
  }
}

// Build headers from the member allowlist. Copying metadata from disk would
// publish the builder's user name, group, timestamps and possibly xattrs.
const ARCHIVE_SCRIPT = String.raw`
import gzip
import io
import os
import stat
import sys
import tarfile

output, revision, *files = sys.argv[1:]

# A C linker can retain local source paths in DWARF even if the Go
# compiler reports -trimpath. Check the actual staged bytes before publish.
markers = (
    b"/" + b"users/", b"/" + b"home/", b"/" + b"root/", b"/var/" + b"folders/",
    b"/private/" + b"tmp/", b"/private/" + b"var/", b":\\users" + b"\\", b":/users" + b"/",
    os.fsencode(os.getcwd() + os.sep).lower(),
)
overlap = max(map(len, markers)) - 1

def member(name, size):
    info = tarfile.TarInfo(name)
    info.mode = 0o755 if name.startswith("bin/") else 0o644
    info.size = size
    return info

with open(output, "xb") as dest:
    with gzip.GzipFile(filename="", fileobj=dest, mode="wb", mtime=0) as compressed:
        with tarfile.open(fileobj=compressed, mode="w", format=tarfile.USTAR_FORMAT) as archive:
            for name in files:
                with os.fdopen(os.open(name, os.O_RDONLY | os.O_NOFOLLOW), "rb") as src:
                    meta = os.fstat(src.fileno())
                    if not stat.S_ISREG(meta.st_mode) or not meta.st_size:
                        raise ValueError("expected a nonempty regular file")
                    archive.addfile(member(name, meta.st_size), src)
            if revision:
                raw = (revision + "\n").encode("ascii")
                archive.addfile(member("SOURCE_REVISION", len(raw)), io.BytesIO(raw))

# Check the payload from disk before either half of the pair becomes visible.
with tarfile.open(output, mode="r:gz") as archive:
    if archive.getnames() != files + (["SOURCE_REVISION"] if revision else []):
        raise ValueError("unexpected archive members")
    for info in archive:
        if not info.isfile() or info.pax_headers or info.uid or info.gid or info.uname or info.gname or info.mtime:
            raise ValueError("unexpected archive metadata")
        with archive.extractfile(info) as data:
            if info.name == "SOURCE_REVISION":
                if data.read() != raw:
                    raise ValueError("revision changed")
                continue
            with open(info.name, "rb") as original:
                tail = b""
                while True:
                    block = original.read(1048576)
                    if data.read(1048576) != block:
                        raise ValueError("archive contents differ from " + info.name)
                    if not block:
                        break
                    if info.name.startswith("bin/"):
                        sample = tail + block.lower()
                        if any(marker in sample for marker in markers):
                            raise ValueError("Host path in packaged executable. Check compiler and linker debug information.")
                        tail = sample[-overlap:]
`

function checkedRevision() {
  const revision = process.env.BLUE_SOC_PACKAGE_REVISION
  if (revision === undefined) return ''
  assert.match(revision, /^[0-9a-f]{40}$/u)
  const git = (...args) => execFileSync('git', args, { encoding: 'utf8' }).trim()
  assert.equal(git('rev-parse', 'HEAD'), revision, 'unexpected source revision')
  assert.equal(git('status', '--porcelain', '--untracked-files=all').length, 0, 'expected clean sources')
  for (const name of files.filter((entry) => entry.startsWith('bin/'))) {
    const info = JSON.parse(execFileSync('go', ['version', '-m', '-json', name], { encoding: 'utf8' }))
    const settings = Object.fromEntries(info.Settings.map(({ Key, Value }) => [Key, Value]))
    assert.equal(settings['vcs.revision'], revision)
    assert.equal(settings['vcs.modified'], 'false')
    assert.equal(settings['-trimpath'], 'true')
    assert.equal(settings.GOOS + '-' + settings.GOARCH, target)
    assert.equal(
      info.Path,
      name === 'bin/bluesoc' ? info.Main.Path : info.Main.Path + '/cmd/soc-observe',
    )
  }
  return revision
}

const releaseLock = await acquirePackageLock()
let staging
let cleanupStaging = true
try {
  recoverInterruptedPair()
  const tar = (args) =>
    execFileSync('tar', args, {
      encoding: 'utf8',
      env: { ...process.env, COPYFILE_DISABLE: '1', LC_ALL: 'C' },
    })
  staging = mkdtempSync(path.join('release', '.blue-soc-package-'))
  const stagedArchive = path.join(staging, path.basename(archive))
  const stagedChecksum = stagedArchive + '.sha256'
  const revision = checkedRevision()
  execFileSync('python3', ['-I', '-B', '-c', ARCHIVE_SCRIPT, stagedArchive, revision, ...files])
  const expected = revision ? [...files, 'SOURCE_REVISION'] : files
  assert.deepEqual(tar(['-tzf', stagedArchive]).trim().split('\n').sort(), expected.toSorted())
  const digest = createHash('sha256').update(readFileSync(stagedArchive)).digest('hex')
  writeFileSync(stagedChecksum, digest + '  ' + archive + '\n', { mode: 0o600 })
  syncPath(stagedArchive)
  syncPath(stagedChecksum)
  syncPath(staging, true)

  const hadArchive = existsSync(archive)
  const hadChecksum = existsSync(checksumPath)
  assert.equal(hadArchive, hadChecksum, 'refusing to replace an incomplete previous package pair')
  const previousArchive = path.join(staging, path.basename(archive) + '.previous')
  const previousChecksum = previousArchive + '.sha256'
  if (hadArchive) {
    for (const previous of [archive, checksumPath]) {
      const metadata = lstatSync(previous)
      assert(
        metadata.isFile() && !metadata.isSymbolicLink() && metadata.nlink === 1,
        `previous package member must be one ordinary file: ${previous}`,
      )
    }
    copyFileSync(archive, previousArchive)
    copyFileSync(checksumPath, previousChecksum)
    preservePreviousPair(validatePair(archive, checksumPath))
  }

  // The filesystem cannot rename two paths as one operation. Keep recoverable
  // copies and restore the complete prior pair if either replacement fails.
  try {
    renameSync(stagedArchive, archive)
    if (process.env.BLUESOC_TEST_FAIL_AFTER_ARCHIVE_REPLACE === '1') {
      throw new Error('injected package pair replacement failure')
    }
    renameSync(stagedChecksum, checksumPath)
    syncPath(archive)
    syncPath(checksumPath)
    syncPath('release', true)
  } catch (error) {
    try {
      if (hadArchive) {
        renameSync(previousArchive, archive)
        renameSync(previousChecksum, checksumPath)
        syncPath(archive)
        syncPath(checksumPath)
      } else {
        rmSync(archive, { force: true })
        rmSync(checksumPath, { force: true })
      }
      syncPath('release', true)
    } catch (recoveryError) {
      cleanupStaging = false
      throw new AggregateError(
        [error, recoveryError],
        `package rollback failed; recovery files remain in ${staging}`,
      )
    }
    throw error
  }
  console.log('Verified package contents', archive, digest)
} finally {
  if (cleanupStaging && staging !== undefined) rmSync(staging, { recursive: true, force: true })
  await releaseLock()
}
