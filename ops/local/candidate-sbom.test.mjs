import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import path from 'node:path'
import { after, test } from 'node:test'
import { fileURLToPath } from 'node:url'
import { gzipSync } from 'node:zlib'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..')
const work = path.join(root, '.work')
const fixtureRevision = 'a'.repeat(40)
const manifestNames = [
  'go.mod',
  'go.sum',
  'package.json',
  'package-lock.json',
  'endpoint/Cargo.toml',
  'endpoint/Cargo.lock',
]
mkdirSync(work, { recursive: true, mode: 0o700 })
const scratch = mkdtempSync(path.join(work, 'candidate-sbom-test-'))
after(() => rmSync(scratch, { recursive: true, force: true }))

function sha256(bytes) {
  return createHash('sha256').update(bytes).digest('hex')
}

function writeTarString(header, value, offset, length) {
  const bytes = Buffer.from(value, 'utf8')
  assert(bytes.length <= length, `test tar field is too long: ${value}`)
  bytes.copy(header, offset)
}

function writeTarOctal(header, value, offset, length) {
  const encoded = `${value.toString(8).padStart(length - 1, '0')}\0`
  assert.equal(Buffer.byteLength(encoded, 'ascii'), length)
  header.write(encoded, offset, length, 'ascii')
}

function tarHeader(entry) {
  const header = Buffer.alloc(512)
  const data = entry.data ?? Buffer.alloc(0)
  const size = entry.declaredSize ?? data.length
  writeTarString(header, entry.name, 0, 100)
  writeTarOctal(header, 0o644, 100, 8)
  writeTarOctal(header, 0, 108, 8)
  writeTarOctal(header, 0, 116, 8)
  writeTarOctal(header, size, 124, 12)
  writeTarOctal(header, 0, 136, 12)
  header.fill(0x20, 148, 156)
  header[156] = (entry.type ?? '0').charCodeAt(0)
  writeTarString(header, entry.linkName ?? '', 157, 100)
  header.write('ustar\0', 257, 6, 'ascii')
  header.write('00', 263, 2, 'ascii')
  let checksum = 0
  for (const byte of header) checksum += byte
  header.write(`${checksum.toString(8).padStart(6, '0')}\0 `, 148, 8, 'ascii')
  return header
}

function makeArchive(entries) {
  const blocks = []
  for (const entry of entries) {
    const data = entry.data ?? Buffer.alloc(0)
    blocks.push(tarHeader(entry), data)
    const padding = (512 - (data.length % 512)) % 512
    if (padding > 0) blocks.push(Buffer.alloc(padding))
  }
  blocks.push(Buffer.alloc(1024))
  return gzipSync(Buffer.concat(blocks), { level: 9, mtime: 0 })
}

function manifests({ archiveIdentity = false } = {}) {
  const values = new Map(
    manifestNames.map((name) => [name, Buffer.from(readFileSync(path.join(root, name)))]),
  )
  if (archiveIdentity) {
    const packageJSON = JSON.parse(values.get('package.json').toString('utf8'))
    packageJSON.name = 'blue-soc-archive-fixture'
    packageJSON.version = '9.8.7-archive'
    values.set('package.json', Buffer.from(`${JSON.stringify(packageJSON, null, 2)}\n`))

    const packageLock = JSON.parse(values.get('package-lock.json').toString('utf8'))
    packageLock.name = packageJSON.name
    packageLock.version = packageJSON.version
    packageLock.packages[''].name = packageJSON.name
    packageLock.packages[''].version = packageJSON.version
    values.set('package-lock.json', Buffer.from(`${JSON.stringify(packageLock, null, 2)}\n`))
  }
  return values
}

function regularEntries(values = manifests(), revision = fixtureRevision) {
  return [
    ...manifestNames.map((name) => ({ name, data: values.get(name) })),
    { name: 'SOURCE_REVISION', data: Buffer.from(`${revision}\n`) },
  ]
}

function initializeGit(fixtureRoot) {
  const environment = {
    ...process.env,
    GIT_AUTHOR_DATE: '2026-12-18T00:00:00Z',
    GIT_COMMITTER_DATE: '2026-12-18T00:00:00Z',
  }
  writeFileSync(path.join(fixtureRoot, 'tracked.txt'), 'synthetic Git provenance fixture\n')
  for (const arguments_ of [
    ['init', '--quiet'],
    ['add', 'tracked.txt'],
    [
      '-c',
      'user.name=Blue SOC Test',
      '-c',
      'user.email=test@blue-soc.invalid',
      'commit',
      '--quiet',
      '-m',
      'synthetic provenance',
    ],
  ]) {
    const result = spawnSync('git', arguments_, {
      cwd: fixtureRoot,
      encoding: 'utf8',
      env: environment,
    })
    assert.equal(result.status, 0, result.stderr)
  }
  const revision = spawnSync('git', ['rev-parse', '--verify', 'HEAD'], {
    cwd: fixtureRoot,
    encoding: 'utf8',
  })
  assert.equal(revision.status, 0, revision.stderr)
  return revision.stdout.trim()
}

function run(
  entries,
  { checksumOverride, revision = fixtureRevision, defaultFromGit = false, sourceRevision } = {},
) {
  const directory = mkdtempSync(path.join(scratch, 'case-'))
  const fixtureRoot = path.join(directory, 'root')
  mkdirSync(path.join(fixtureRoot, 'release'), { recursive: true, mode: 0o700 })
  mkdirSync(path.join(fixtureRoot, '.work'), { recursive: true, mode: 0o700 })
  writeFileSync(path.join(fixtureRoot, 'package.json'), readFileSync(path.join(root, 'package.json')))
  const gitRevision = defaultFromGit ? initializeGit(fixtureRoot) : undefined
  const archivedRevision = sourceRevision ?? gitRevision
  if (archivedRevision !== undefined) {
    entries = entries.map((entry) =>
      entry.name === 'SOURCE_REVISION'
        ? { ...entry, data: Buffer.from(`${archivedRevision}\n`) }
        : entry,
    )
  }
  const archive = path.join(fixtureRoot, 'release/candidate.tar.gz')
  const relative = 'release/candidate.tar.gz'
  const bytes = makeArchive(entries)
  const digest = sha256(bytes)
  writeFileSync(archive, bytes, { mode: 0o600 })
  writeFileSync(archive + '.sha256', checksumOverride ?? `${digest}  ${relative}\n`, {
    mode: 0o600,
  })
  const output = path.join(fixtureRoot, '.work/candidate.spdx.json')
  const arguments_ = [
    path.join(root, 'ops/local/candidate-sbom.mjs'),
    '--root',
    fixtureRoot,
    '--archive',
    relative,
    '--output',
    output,
  ]
  if (!defaultFromGit) {
    arguments_.push('--revision', revision, '--created-at', '2026-12-18T00:00:00Z')
  }
  const result = spawnSync(process.execPath, arguments_, {
    cwd: root,
    encoding: 'utf8',
    timeout: 45_000,
    maxBuffer: 2 * 1024 * 1024,
    env: { ...process.env, GOENV: 'off', GOPROXY: 'off', GOSUMDB: 'off', GOVCS: '*:off' },
  })
  return { result, output, digest, directory, fixtureRoot }
}

test('binds an offline SPDX document to the exact archive, revision, and creation time', () => {
  const { result, output, digest } = run(regularEntries())
  assert.equal(result.status, 0, result.stderr)
  const document = JSON.parse(readFileSync(output, 'utf8'))
  assert(document.comment.includes(`sha256:${digest}`))
  assert.match(document.comment, new RegExp(`Candidate revision: ${fixtureRevision}\\.`, 'u'))
  assert.equal(document.creationInfo.created, '2026-12-18T00:00:00Z')
})

test('derives packages and manifest checksums from the archive when the live root differs', () => {
  const archived = manifests({ archiveIdentity: true })
  const { result, output } = run(regularEntries(archived))
  assert.equal(result.status, 0, result.stderr)
  const document = JSON.parse(readFileSync(output, 'utf8'))
  const candidate = document.packages.find(
    (entry) => entry.SPDXID === 'SPDXRef-Package-Blue-SOC-Candidate',
  )
  assert.equal(candidate.name, 'blue-soc-archive-fixture')
  assert.equal(candidate.versionInfo, '9.8.7-archive')
  const packageManifest = document.files.find((entry) => entry.fileName === './package.json')
  assert.equal(packageManifest.checksums[0].checksumValue, sha256(archived.get('package.json')))
  assert.notEqual(
    packageManifest.checksums[0].checksumValue,
    sha256(readFileSync(path.join(root, 'package.json'))),
  )
})

test('rejects a checksum that is not bound to the candidate archive', () => {
  const { result } = run(regularEntries(), {
    checksumOverride: `${'0'.repeat(64)}  release/wrong.tar.gz\n`,
  })
  assert.notEqual(result.status, 0)
  assert.match(result.stderr, /checksum does not match/u)
})

test('rejects an explicit revision that differs from archive provenance', () => {
  const { result } = run(regularEntries(), { revision: 'b'.repeat(40) })
  assert.notEqual(result.status, 0)
  assert.match(result.stderr, /--revision does not match SOURCE_REVISION/u)
})

test('requires one full SHA-1 or SHA-256 SOURCE_REVISION member', () => {
  const values = manifests()
  const withoutRevision = run(manifestNames.map((name) => ({ name, data: values.get(name) })))
  assert.notEqual(withoutRevision.result.status, 0)
  assert.match(withoutRevision.result.stderr, /missing required provenance member/u)

  const malformed = run(regularEntries(values, 'c'.repeat(41)), {
    revision: 'c'.repeat(41),
  })
  assert.notEqual(malformed.result.status, 0)
  assert.match(malformed.result.stderr, /one full lowercase Git object ID/u)
})

test('uses archive provenance by default and requires it to match current Git HEAD', () => {
  const accepted = run(regularEntries(), { defaultFromGit: true })
  assert.equal(accepted.result.status, 0, accepted.result.stderr)
  const document = JSON.parse(readFileSync(accepted.output, 'utf8'))
  assert.match(document.comment, /Candidate revision: [0-9a-f]{40,64}\./u)
  assert.equal(document.creationInfo.created, '2026-12-18T00:00:00Z')

  const rejected = run(regularEntries(), {
    defaultFromGit: true,
    sourceRevision: 'b'.repeat(40),
  })
  assert.notEqual(rejected.result.status, 0)
  assert.match(rejected.result.stderr, /current Git HEAD does not match candidate SOURCE_REVISION/u)
})

test('rejects traversal, links, and oversized archive members', () => {
  const cases = [
    {
      name: 'parent traversal',
      entry: { name: '../escape', data: Buffer.from('blocked') },
      expected: /unsafe source archive member path/u,
    },
    {
      name: 'symbolic link',
      entry: { name: 'link', type: '2', linkName: 'package.json' },
      expected: /link or non-regular member/u,
    },
    {
      name: 'hard link',
      entry: { name: 'hardlink', type: '1', linkName: 'package.json' },
      expected: /link or non-regular member/u,
    },
    {
      name: 'oversized member',
      entry: { name: 'oversized.bin', declaredSize: 32 * 1024 * 1024 + 1 },
      expected: /exceeds its size bound/u,
    },
  ]
  for (const candidate of cases) {
    const { result } = run([...regularEntries(), candidate.entry])
    assert.notEqual(result.status, 0, `${candidate.name} was accepted`)
    assert.match(result.stderr, candidate.expected, candidate.name)
  }
})
