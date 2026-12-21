import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { mkdtempSync, mkdirSync, readFileSync, rmSync, symlinkSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { spawnSync } from 'node:child_process'
import test from 'node:test'
import { fileURLToPath } from 'node:url'

import {
  buildDocument,
  parseCargoLock,
  parseJSONSequence,
  parsePackageLock,
  validateOutputPath,
  writeDocumentAtomic,
} from './sbom.mjs'

const repositoryRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..')
const createdAt = '2026-12-18T20:00:00Z'
const revision = '7ad588f387d6ce54c2e2838ccb4b707f1d003c38'
const candidateDigest = `sha256:${createHash('sha256').update('Blue SOC test candidate').digest('hex')}`

function temporaryDirectory(t, parent = tmpdir()) {
  mkdirSync(parent, { recursive: true })
  const directory = mkdtempSync(path.join(parent, 'blue-soc-sbom-'))
  t.after(() => rmSync(directory, { recursive: true, force: true }))
  return directory
}

function findPackageByPurl(document, purl) {
  return document.packages.find((packageEntry) =>
    packageEntry.externalRefs?.some((reference) => reference.referenceLocator === purl),
  )
}

function hasDependency(document, source, target) {
  return document.relationships.some(
    (relationship) =>
      relationship.spdxElementId === source &&
      relationship.relationshipType === 'DEPENDS_ON' &&
      relationship.relatedSpdxElement === target,
  )
}

test('builds a deterministic offline SPDX document with direct dependencies and relative evidence', () => {
  const first = buildDocument({ root: repositoryRoot, createdAt, candidateDigest, revision })
  const second = buildDocument({ root: repositoryRoot, createdAt, candidateDigest, revision })
  assert.equal(first.serialized, second.serialized)

  const { document } = first
  assert.equal(document.spdxVersion, 'SPDX-2.3')
  assert.equal(document.creationInfo.created, createdAt)
  assert.match(document.documentNamespace, /7ad588f387d6ce54c2e2838ccb4b707f1d003c38/)
  assert.match(document.documentNamespace, /sha256%3A[0-9a-f]{64}$/)

  const identifiers = [
    document.SPDXID,
    ...document.packages.map((packageEntry) => packageEntry.SPDXID),
    ...document.files.map((file) => file.SPDXID),
  ]
  assert.equal(new Set(identifiers).size, identifiers.length)
  assert.ok(
    document.relationships.some(
      (relationship) =>
        relationship.spdxElementId === document.SPDXID &&
        relationship.relationshipType === 'DESCRIBES' &&
        relationship.relatedSpdxElement === 'SPDXRef-Package-Blue-SOC-Candidate',
    ),
  )

  const goRoot = findPackageByPurl(document, `pkg:golang/bluesoc@${revision}`)
  const npmRoot = findPackageByPurl(document, 'pkg:npm/blue-soc-lite@0.2.0')
  const cargoRoot = findPackageByPurl(document, 'pkg:cargo/bluesoc-endpoint@0.2.0')
  assert.ok(goRoot)
  assert.ok(npmRoot)
  assert.ok(cargoRoot)

  const goDirect = [
    ['golang.org/x/sys', 'v0.39.0'],
    ['github.com/lib/pq', 'v1.10.9'],
    ['github.com/mattn/go-sqlite3', 'v1.14.32'],
    ['go.yaml.in/yaml/v3', 'v3.0.4'],
  ]
  for (const [name, version] of goDirect) {
    const dependency = findPackageByPurl(document, `pkg:golang/${name}@${version}`)
    assert.ok(dependency, `${name}@${version} is present`)
    assert.ok(hasDependency(document, goRoot.SPDXID, dependency.SPDXID))
    assert.equal(dependency.licenseDeclared, 'NOASSERTION')
  }

  const packageLock = JSON.parse(readFileSync(path.join(repositoryRoot, 'package-lock.json'), 'utf8'))
  const directNpmNames = new Set([
    ...Object.keys(packageLock.packages[''].dependencies ?? {}),
    ...Object.keys(packageLock.packages[''].devDependencies ?? {}),
    ...Object.keys(packageLock.packages[''].optionalDependencies ?? {}),
    ...Object.keys(packageLock.packages[''].peerDependencies ?? {}),
  ])
  for (const name of directNpmNames) {
    const lockEntry = packageLock.packages[`node_modules/${name}`]
    assert.ok(lockEntry, `${name} has a top-level lock entry`)
    const escapedName = name
      .split('/')
      .map((part) => encodeURIComponent(part))
      .join('/')
    const dependency = findPackageByPurl(document, `pkg:npm/${escapedName}@${lockEntry.version}`)
    assert.ok(dependency, `${name}@${lockEntry.version} is present`)
    assert.ok(hasDependency(document, npmRoot.SPDXID, dependency.SPDXID))
  }
  assert.equal(first.directDependencyCount, goDirect.length + directNpmNames.size)

  const expectedFiles = [
    './endpoint/Cargo.lock',
    './endpoint/Cargo.toml',
    './go.mod',
    './go.sum',
    './package-lock.json',
    './package.json',
  ]
  assert.deepEqual(
    document.files.map((file) => file.fileName),
    expectedFiles,
  )
  for (const file of document.files) {
    const bytes = readFileSync(path.join(repositoryRoot, file.fileName.slice(2)))
    assert.deepEqual(file.checksums, [
      { algorithm: 'SHA256', checksumValue: createHash('sha256').update(bytes).digest('hex') },
    ])
  }
  assert.ok(!first.serialized.includes(repositoryRoot))
  assert.doesNotMatch(first.serialized, /(?:\/Users\/|\/home\/|[A-Za-z]:\\Users\\)/)
})

test('CLI writes byte-identical documents atomically and prints a bounded summary', (t) => {
  const directory = temporaryDirectory(t, path.join(repositoryRoot, '.work'))
  const firstPath = path.join(directory, 'first.spdx.json')
  const secondPath = path.join(directory, 'second.spdx.json')
  const baseArguments = [
    path.join(repositoryRoot, 'ops/local/sbom.mjs'),
    '--root',
    repositoryRoot,
    '--created-at',
    createdAt,
    '--candidate-digest',
    candidateDigest,
    '--revision',
    revision,
  ]
  const first = spawnSync(process.execPath, [...baseArguments, '--output', firstPath], {
    cwd: repositoryRoot,
    encoding: 'utf8',
  })
  const second = spawnSync(process.execPath, [...baseArguments, '--output', secondPath], {
    cwd: repositoryRoot,
    encoding: 'utf8',
  })
  assert.equal(first.status, 0, first.stderr)
  assert.equal(second.status, 0, second.stderr)
  assert.deepEqual(readFileSync(firstPath), readFileSync(secondPath))

  const summary = JSON.parse(first.stdout)
  assert.deepEqual(Object.keys(summary), [
    'output',
    'packages',
    'files',
    'relationships',
    'directDependencies',
    'candidateDigest',
    'revision',
  ])
  assert.equal(summary.output, 'first.spdx.json')
  assert.equal(summary.candidateDigest, candidateDigest)
  assert.equal(summary.revision, revision)
  assert.ok(summary.packages > summary.directDependencies)
})

test('rejects malformed versioned locks and JSON streams', () => {
  assert.throws(() => parseCargoLock('version = 4\n'), /format must be version 3/)
  assert.throws(
    () => parseCargoLock('version = 3\n\n[[package]]\nname = "missing-version"\n'),
    /require name and version/,
  )
  assert.throws(
    () =>
      parseCargoLock(
        'version = 3\n\n[[package]]\nname = "same"\nversion = "1"\n\n[[package]]\nname = "same"\nversion = "1"\n',
      ),
    /repeats package/,
  )
  assert.throws(
    () =>
      parseCargoLock(
        'version = 3\n\n[[package]]\nname = "root"\nversion = "1"\ndependencies = ["one",, "two"]\n',
      ),
    /only basic TOML strings/,
  )
  assert.throws(() => parseJSONSequence('{"ok":true}\nnot-json'), /outside a JSON object/)
  assert.throws(
    () =>
      parsePackageLock({
        lockfileVersion: 2,
        packages: { '': { name: 'fixture', version: '1.0.0' } },
      }),
    /lockfileVersion must be 3/,
  )
  assert.throws(
    () =>
      parsePackageLock({
        lockfileVersion: 3,
        packages: {
          '': { name: 'fixture', version: '1.0.0' },
          'node_modules/../outside': { version: '1.0.0' },
        },
      }),
    /unsafe package path/,
  )
  assert.throws(
    () =>
      parsePackageLock({
        lockfileVersion: 3,
        packages: {
          '': { name: 'fixture', version: '1.0.0' },
          'node_modules/package/unexpected': { version: '1.0.0' },
        },
      }),
    /invalid npm package path/,
  )
})

test('rejects traversal, symlink parents, symlink targets, and input overwrite', (t) => {
  const directory = temporaryDirectory(t)
  const realParent = path.join(directory, 'real-parent')
  mkdirSync(realParent)
  assert.throws(() => validateOutputPath(`${realParent}/../escaped.spdx.json`), /traversal/)

  const linkedParent = path.join(directory, 'linked-parent')
  symlinkSync(realParent, linkedParent, 'dir')
  assert.throws(
    () => validateOutputPath(path.join(linkedParent, 'output.spdx.json')),
    /output parent.*symlink/,
  )

  const realTarget = path.join(realParent, 'real.spdx.json')
  const linkedTarget = path.join(realParent, 'linked.spdx.json')
  writeFileSync(realTarget, '{}\n')
  symlinkSync(realTarget, linkedTarget, 'file')
  assert.throws(() => validateOutputPath(linkedTarget), /existing output.*symlink/)
  assert.throws(() => validateOutputPath(realTarget, [realTarget]), /must not overwrite an input/)

  const output = path.join(realParent, 'atomic.spdx.json')
  writeDocumentAtomic(output, '{"first":true}\n')
  writeDocumentAtomic(output, '{"second":true}\n')
  assert.equal(readFileSync(output, 'utf8'), '{"second":true}\n')
})
