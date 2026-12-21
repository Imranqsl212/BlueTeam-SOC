#!/usr/bin/env node

import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import {
  chmodSync,
  closeSync,
  constants,
  fstatSync,
  lstatSync,
  mkdirSync,
  mkdtempSync,
  openSync,
  readFileSync,
  realpathSync,
  rmSync,
  writeFileSync,
} from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { TextDecoder } from 'node:util'
import { fileURLToPath } from 'node:url'
import { gunzipSync } from 'node:zlib'
import { buildDocument, writeDocumentAtomic } from './sbom.mjs'

const MAX_ARCHIVE_BYTES = 64 * 1024 * 1024
const MAX_EXPANDED_BYTES = 128 * 1024 * 1024
const MAX_MEMBER_BYTES = 32 * 1024 * 1024
const MAX_MEMBERS = 5_000
const TAR_BLOCK_BYTES = 512
const REVISION_MEMBER = 'SOURCE_REVISION'
const REQUIRED_MANIFESTS = [
  'go.mod',
  'go.sum',
  'package.json',
  'package-lock.json',
  'endpoint/Cargo.toml',
  'endpoint/Cargo.lock',
]
const utf8 = new TextDecoder('utf-8', { fatal: true })
const SNAPSHOT_SCRIPT = String.raw`
import fcntl
import os
import stat
import sys

lock_path, archive_path, checksum_path, archive_copy, checksum_copy, archive_limit, checksum_limit = sys.argv[1:]
archive_limit = int(archive_limit)
checksum_limit = int(checksum_limit)

lock_flags = os.O_RDWR | os.O_CREAT
if hasattr(os, "O_NOFOLLOW"):
    lock_flags |= os.O_NOFOLLOW
lock = os.open(lock_path, lock_flags, 0o600)
try:
    lock_metadata = os.fstat(lock)
    if (
        not stat.S_ISREG(lock_metadata.st_mode)
        or lock_metadata.st_nlink != 1
        or lock_metadata.st_uid != os.getuid()
        or lock_metadata.st_mode & 0o077
    ):
        raise RuntimeError("source package lock is not one private ordinary file")
    fcntl.flock(lock, fcntl.LOCK_SH)

    def copy_bounded(source_path, target_path, maximum):
        source_flags = os.O_RDONLY
        if hasattr(os, "O_NOFOLLOW"):
            source_flags |= os.O_NOFOLLOW
        source = os.open(source_path, source_flags)
        target = None
        try:
            metadata = os.fstat(source)
            if (
                not stat.S_ISREG(metadata.st_mode)
                or metadata.st_nlink != 1
                or metadata.st_size <= 0
                or metadata.st_size > maximum
            ):
                raise RuntimeError("candidate input is not one bounded ordinary file")
            target = os.open(target_path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
            copied = 0
            while True:
                chunk = os.read(source, min(1024 * 1024, maximum - copied + 1))
                if not chunk:
                    break
                copied += len(chunk)
                if copied > maximum:
                    raise RuntimeError("candidate input exceeds its byte limit")
                view = memoryview(chunk)
                while view:
                    written = os.write(target, view)
                    if written <= 0:
                        raise RuntimeError("candidate snapshot write made no progress")
                    view = view[written:]
            if copied != metadata.st_size:
                raise RuntimeError("candidate input changed while it was copied")
            os.fsync(target)
        finally:
            os.close(source)
            if target is not None:
                os.close(target)

    copy_bounded(archive_path, archive_copy, archive_limit)
    copy_bounded(checksum_path, checksum_copy, checksum_limit)
finally:
    os.close(lock)
`

function fail(message) {
  throw new Error(message)
}

function parseArguments(argv) {
  const values = new Map()
  for (let index = 0; index < argv.length; index += 2) {
    const flag = argv[index]
    const value = argv[index + 1]
    if (
      !['--archive', '--output', '--root', '--revision', '--created-at'].includes(flag) ||
      value === undefined
    ) {
      fail(
        'Usage: node ops/local/candidate-sbom.mjs --archive PATH --output PATH [--root PATH] [--revision REV --created-at RFC3339]',
      )
    }
    if (values.has(flag)) fail(`duplicate ${flag}`)
    values.set(flag, value)
  }
  if (!values.has('--archive') || !values.has('--output')) fail('archive and output are required')
  if (values.has('--revision') !== values.has('--created-at')) {
    fail('revision and created-at must be supplied together')
  }
  return {
    archive: values.get('--archive'),
    output: values.get('--output'),
    root: values.get('--root') ?? '.',
    revision: values.get('--revision'),
    createdAt: values.get('--created-at'),
  }
}

function resolveCandidateBelow(root, candidate, label) {
  const absolute = path.resolve(root, candidate)
  const relative = path.relative(root, absolute)
  if (!relative || relative.startsWith(`..${path.sep}`) || path.isAbsolute(relative)) {
    fail(`${label} must be below the repository root`)
  }
  let current = path.dirname(absolute)
  while (current !== root) {
    const metadata = lstatSync(current)
    if (metadata.isSymbolicLink() || !metadata.isDirectory()) {
      fail(`${label} parent must be one real directory`)
    }
    current = path.dirname(current)
  }
  return { absolute, relative: relative.split(path.sep).join('/') }
}

function readRegularFile(candidate, label, maximumBytes) {
  const descriptor = openSync(candidate.absolute, constants.O_RDONLY | constants.O_NOFOLLOW)
  try {
    const metadata = fstatSync(descriptor)
    if (
      !metadata.isFile() ||
      metadata.nlink !== 1 ||
      metadata.size === 0 ||
      metadata.size > maximumBytes
    ) {
      fail(`${label} must be one nonempty regular file`)
    }
    const bytes = readFileSync(descriptor)
    if (bytes.length !== metadata.size) fail(`${label} changed while it was being read`)
    return bytes
  } finally {
    closeSync(descriptor)
  }
}

function createImmutableCandidateSnapshot(root, archive, checksum) {
  const release = path.join(root, 'release')
  const releaseMetadata = lstatSync(release)
  if (releaseMetadata.isSymbolicLink() || !releaseMetadata.isDirectory()) {
    fail('release directory must be one real directory')
  }
  const directory = mkdtempSync(path.join(os.tmpdir(), 'blue-soc-candidate-pair-'))
  chmodSync(directory, 0o700)
  const archiveCopy = path.join(directory, 'archive.tar.gz')
  const checksumCopy = path.join(directory, 'archive.tar.gz.sha256')
  try {
    execFileSync(
      'python3',
      [
        '-I',
        '-B',
        '-c',
        SNAPSHOT_SCRIPT,
        path.join(release, '.blue-soc-source.lock'),
        archive.absolute,
        checksum.absolute,
        archiveCopy,
        checksumCopy,
        String(MAX_ARCHIVE_BYTES),
        '1024',
      ],
      {
        cwd: root,
        encoding: 'utf8',
        stdio: ['ignore', 'pipe', 'pipe'],
        timeout: 60_000,
        maxBuffer: 1024 * 1024,
      },
    )
    return {
      directory,
      archive: { absolute: archiveCopy },
      checksum: { absolute: checksumCopy },
    }
  } catch {
    rmSync(directory, { recursive: true, force: true })
    fail('could not take an immutable candidate snapshot under the source package lock')
  }
}

function tarString(block, offset, length, label) {
  const field = block.subarray(offset, offset + length)
  const zero = field.indexOf(0)
  const end = zero === -1 ? field.length : zero
  if (zero !== -1 && !field.subarray(zero).every((byte) => byte === 0)) {
    fail(`${label} has nonzero data after its NUL terminator`)
  }
  try {
    return utf8.decode(field.subarray(0, end))
  } catch {
    fail(`${label} is not valid UTF-8`)
  }
}

function tarOctal(block, offset, length, label) {
  const field = block.subarray(offset, offset + length)
  if ((field[0] & 0x80) !== 0) fail(`${label} uses an unsupported base-256 number`)
  const text = field
    .toString('ascii')
    .replace(/[\0 ]+$/u, '')
    .replace(/^ +/u, '')
  if (text === '') return 0
  if (!/^[0-7]+$/u.test(text)) fail(`${label} is not canonical octal`)
  const value = Number.parseInt(text, 8)
  if (!Number.isSafeInteger(value)) fail(`${label} exceeds the safe integer range`)
  return value
}

function tarHeaderChecksum(block) {
  let sum = 0
  for (let index = 0; index < block.length; index += 1) {
    sum += index >= 148 && index < 156 ? 0x20 : block[index]
  }
  return sum
}

function validateMemberPath(name) {
  if (
    name.length === 0 ||
    Buffer.byteLength(name, 'utf8') > 255 ||
    name.startsWith('/') ||
    name.startsWith('\\') ||
    /^[A-Za-z]:/u.test(name) ||
    name.includes('\\') ||
    /\p{Cc}/u.test(name) ||
    path.posix.normalize(name) !== name
  ) {
    fail(`unsafe source archive member path: ${name}`)
  }
  const components = name.split('/')
  if (components.some((component) => component === '' || component === '.' || component === '..')) {
    fail(`unsafe source archive member path: ${name}`)
  }
}

function parseSourceArchive(archiveBytes) {
  if (
    archiveBytes.length < 3 ||
    archiveBytes[0] !== 0x1f ||
    archiveBytes[1] !== 0x8b ||
    archiveBytes[2] !== 0x08
  ) {
    fail('candidate archive is not a supported gzip stream')
  }
  let expanded
  try {
    expanded = gunzipSync(archiveBytes, { maxOutputLength: MAX_EXPANDED_BYTES })
  } catch (error) {
    fail(`candidate archive cannot be decompressed safely: ${error.message}`)
  }
  if (expanded.length === 0 || expanded.length % TAR_BLOCK_BYTES !== 0) {
    fail('candidate tar is empty or not block aligned')
  }

  const manifests = new Map()
  const names = new Set()
  let revisionBytes
  let memberCount = 0
  let memberBytes = 0
  let offset = 0
  let ended = false
  while (offset + TAR_BLOCK_BYTES <= expanded.length) {
    const header = expanded.subarray(offset, offset + TAR_BLOCK_BYTES)
    if (header.every((byte) => byte === 0)) {
      if (
        offset + TAR_BLOCK_BYTES * 2 > expanded.length ||
        !expanded
          .subarray(offset + TAR_BLOCK_BYTES, offset + TAR_BLOCK_BYTES * 2)
          .every((byte) => byte === 0) ||
        !expanded.subarray(offset).every((byte) => byte === 0)
      ) {
        fail('candidate tar has an invalid end-of-archive marker')
      }
      ended = true
      break
    }

    if (tarString(header, 257, 6, 'tar magic') !== 'ustar') {
      fail('candidate archive member is not USTAR')
    }
    if (tarString(header, 263, 2, 'tar version') !== '00') {
      fail('candidate archive member uses an unsupported USTAR version')
    }
    if (tarOctal(header, 148, 8, 'tar checksum') !== tarHeaderChecksum(header)) {
      fail('candidate archive member has an invalid header checksum')
    }
    const namePart = tarString(header, 0, 100, 'tar member name')
    const prefix = tarString(header, 345, 155, 'tar member prefix')
    const name = prefix === '' ? namePart : `${prefix}/${namePart}`
    validateMemberPath(name)
    if (names.has(name)) fail(`candidate archive repeats member: ${name}`)
    names.add(name)

    const type = header[156]
    if (type !== 0 && type !== 0x30) {
      fail(`candidate archive contains a link or non-regular member: ${name}`)
    }
    if (tarString(header, 157, 100, 'tar link target') !== '') {
      fail(`candidate archive regular member has a link target: ${name}`)
    }
    const size = tarOctal(header, 124, 12, `tar member size for ${name}`)
    if (size > MAX_MEMBER_BYTES) fail(`candidate archive member exceeds its size bound: ${name}`)
    const contentStart = offset + TAR_BLOCK_BYTES
    const contentEnd = contentStart + size
    const paddedEnd = contentStart + Math.ceil(size / TAR_BLOCK_BYTES) * TAR_BLOCK_BYTES
    if (paddedEnd > expanded.length) fail(`candidate archive member is truncated: ${name}`)
    if (!expanded.subarray(contentEnd, paddedEnd).every((byte) => byte === 0)) {
      fail(`candidate archive member has nonzero padding: ${name}`)
    }
    memberCount += 1
    memberBytes += size
    if (memberCount > MAX_MEMBERS) fail('candidate archive has too many members')
    if (memberBytes > MAX_EXPANDED_BYTES) fail('candidate archive payload exceeds its size bound')
    if (REQUIRED_MANIFESTS.includes(name)) {
      manifests.set(name, Buffer.from(expanded.subarray(contentStart, contentEnd)))
    }
    if (name === REVISION_MEMBER) {
      revisionBytes = Buffer.from(expanded.subarray(contentStart, contentEnd))
    }
    offset = paddedEnd
  }
  if (!ended) fail('candidate tar has no end-of-archive marker')
  for (const name of REQUIRED_MANIFESTS) {
    if (!manifests.has(name)) fail(`candidate archive is missing required manifest: ${name}`)
  }
  if (revisionBytes === undefined) {
    fail(`candidate archive is missing required provenance member: ${REVISION_MEMBER}`)
  }
  const revisionText = revisionBytes.toString('utf8')
  if (!/^(?:[0-9a-f]{40}|[0-9a-f]{64})\n$/u.test(revisionText)) {
    fail(`${REVISION_MEMBER} must contain one full lowercase Git object ID and a newline`)
  }
  return { manifests, revision: revisionText.slice(0, -1) }
}

function writeManifestSnapshot(manifests) {
  const directory = mkdtempSync(path.join(os.tmpdir(), 'blue-soc-candidate-sbom-'))
  chmodSync(directory, 0o700)
  try {
    for (const name of REQUIRED_MANIFESTS) {
      const destination = path.join(directory, ...name.split('/'))
      mkdirSync(path.dirname(destination), { recursive: true, mode: 0o700 })
      writeFileSync(destination, manifests.get(name), { flag: 'wx', mode: 0o600 })
    }
    return directory
  } catch (error) {
    rmSync(directory, { recursive: true, force: true })
    throw error
  }
}

function hasGitMetadata(root) {
  let metadata
  try {
    metadata = lstatSync(path.join(root, '.git'))
  } catch (error) {
    if (error.code === 'ENOENT') return false
    throw error
  }
  if (metadata.isSymbolicLink() || (!metadata.isDirectory() && !metadata.isFile())) {
    fail('repository Git metadata must not be a symlink or special file')
  }
  return true
}

export function run(argv) {
  const options = parseArguments(argv)
  const root = realpathSync(path.resolve(options.root))
  const archive = resolveCandidateBelow(root, options.archive, 'candidate archive')
  const checksum = resolveCandidateBelow(root, options.archive + '.sha256', 'candidate checksum')
  let candidateSnapshot
  try {
    candidateSnapshot = createImmutableCandidateSnapshot(root, archive, checksum)
    const bytes = readRegularFile(
      candidateSnapshot.archive,
      'candidate archive snapshot',
      MAX_ARCHIVE_BYTES,
    )
    const digest = createHash('sha256').update(bytes).digest('hex')
    if (
      readRegularFile(candidateSnapshot.checksum, 'candidate checksum snapshot', 1024).toString(
        'ascii',
      ) !== `${digest}  ${archive.relative}\n`
    ) {
      fail('candidate checksum does not match the exact archive snapshot')
    }
    const parsed = parseSourceArchive(bytes)
    if (options.revision !== undefined && options.revision !== parsed.revision) {
      fail(`--revision does not match ${REVISION_MEMBER} in the candidate archive`)
    }
    const revision = parsed.revision
    const gitAvailable = hasGitMetadata(root)
    if (options.revision === undefined && gitAvailable) {
      const head = execFileSync('git', ['rev-parse', '--verify', 'HEAD'], {
        cwd: root,
        encoding: 'utf8',
      }).trim()
      if (head !== revision) fail(`current Git HEAD does not match candidate ${REVISION_MEMBER}`)
    }
    let createdAt = options.createdAt
    if (createdAt === undefined) {
      if (!gitAvailable) {
        fail('--revision and --created-at are required when Git metadata is unavailable')
      }
      const commitSeconds = execFileSync('git', ['show', '-s', '--format=%ct', revision], {
        cwd: root,
        encoding: 'utf8',
      }).trim()
      if (!/^[0-9]{1,12}$/u.test(commitSeconds)) fail('Git returned an invalid commit timestamp')
      createdAt = new Date(Number(commitSeconds) * 1000).toISOString().replace('.000Z', 'Z')
    }

    let manifestSnapshot
    try {
      manifestSnapshot = writeManifestSnapshot(parsed.manifests)
      const result = buildDocument({
        root: manifestSnapshot,
        createdAt,
        candidateDigest: `sha256:${digest}`,
        revision,
      })
      const output = writeDocumentAtomic(options.output, result.serialized, result.inputPaths, root)
      console.log(
        JSON.stringify({
          output: path.basename(output),
          packages: result.document.packages.length,
          files: result.document.files.length,
          relationships: result.document.relationships.length,
          directDependencies: result.directDependencyCount,
          candidateDigest: `sha256:${digest}`,
          revision,
        }),
      )
    } finally {
      if (manifestSnapshot !== undefined) {
        rmSync(manifestSnapshot, { recursive: true, force: true })
      }
    }
  } finally {
    if (candidateSnapshot !== undefined) {
      rmSync(candidateSnapshot.directory, { recursive: true, force: true })
    }
  }
}

const invokedPath = process.argv[1] === undefined ? undefined : path.resolve(process.argv[1])
if (invokedPath === fileURLToPath(import.meta.url)) {
  try {
    run(process.argv.slice(2))
  } catch (error) {
    console.error(`Candidate SBOM generation failed: ${error.message}`)
    process.exitCode = 1
  }
}
